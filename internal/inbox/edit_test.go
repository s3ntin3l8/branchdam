package inbox

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/publish"
)

const shot = "2026:05:04 10:11:12"

type editEnv struct {
	*env
	prober *probe.Prober
	deps   pipeline.ScanDeps
	userID int64
	shade  int
}

func newEditEnv(t *testing.T) *editEnv {
	t.Helper()
	prober := probe.New()
	if !prober.HasExiftool() {
		t.Skip("exiftool not installed")
	}
	e := &editEnv{env: newEnv(t), prober: prober}
	if err := e.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		id, err := q.EnsureSystemUser(context.Background())
		e.userID = id
		return err
	}); err != nil {
		t.Fatal(err)
	}
	e.deps = pipeline.ScanDeps{DB: e.db, Guard: e.guard, Prober: prober}
	e.p = NewPoller(e.db, e.guard, nil, WithFiling(e.deps, e.userID))
	return e
}

// photo writes a small JPEG of its own colour with the given exiftool tags.
func (e *editEnv) photo(t *testing.T, path string, tags ...string) {
	t.Helper()
	e.shade += 23
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for x := range 32 {
		for y := range 32 {
			img.Set(x, y, color.RGBA{R: uint8(e.shade), G: uint8(x * 7), B: uint8(y * 3), A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	write(t, path, buf.String())
	if len(tags) > 0 {
		args := append([]string{"-overwrite_original"}, tags...)
		if out, err := exec.Command("exiftool", append(args, path)...).CombinedOutput(); err != nil {
			t.Fatalf("exiftool: %v: %s", err, out)
		}
	}
}

func camera(model, when string) []string {
	tags := []string{"-EXIF:Make=Canon", "-EXIF:Model=" + model}
	if when != "" {
		tags = append(tags, "-EXIF:DateTimeOriginal="+when)
	}
	return tags
}

// original puts a photo in the archive and indexes it as a scan does.
func (e *editEnv) original(t *testing.T, name string, tags ...string) sqlcgen.MediaNode {
	t.Helper()
	path := filepath.Join(e.archive, name)
	// Tagged as a JPEG first: exiftool will not write a stand-in RAW.
	e.photo(t, path+".jpg", tags...)
	if err := os.Rename(path+".jpg", path); err != nil {
		t.Fatal(err)
	}
	return e.scan(t, path)
}

func (e *editEnv) scan(t *testing.T, path string) sqlcgen.MediaNode {
	t.Helper()
	ctx := context.Background()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	loc, err := e.guard.Resolve(path)
	if err != nil {
		t.Fatal(err)
	}
	r, err := pipeline.ProcessFile(ctx, e.deps, loc, indexer.Record{Path: path, Size: info.Size(), ModTime: info.ModTime()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pipeline.Commit(ctx, e.db, e.archiveID, []pipeline.Result{*r}, e.userID); err != nil {
		t.Fatal(err)
	}
	n, err := e.db.Reader.GetLiveNodeByPath(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// export drops a camera-tagged photo into the inbox and polls until it is
// processed.
func (e *editEnv) export(t *testing.T, name string, tags ...string) sqlcgen.InboxItem {
	t.Helper()
	path := filepath.Join(e.box, name)
	e.photo(t, path, tags...)
	e.poll(t, 2)
	return e.latest(t)
}

func (e *editEnv) latest(t *testing.T) sqlcgen.InboxItem {
	t.Helper()
	items := e.items(t)
	if len(items) == 0 {
		t.Fatal("no inbox item")
	}
	return slices.MaxFunc(items, func(a, b sqlcgen.InboxItem) int { return int(a.ID - b.ID) })
}

func (e *editEnv) filed(t *testing.T, item sqlcgen.InboxItem) sqlcgen.MediaNode {
	t.Helper()
	if item.State != StateFiled || !item.FiledNodeID.Valid {
		t.Fatalf("item = %s %s, want filed", item.State, item.Reason.String)
	}
	n, err := e.db.Reader.GetMediaNodeByID(context.Background(), item.FiledNodeID.Int64)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func (e *editEnv) edge(t *testing.T, source, target int64) sqlcgen.MediaEdge {
	t.Helper()
	edge, err := e.db.Reader.GetMediaEdgeBySourceTargetRel(context.Background(), sqlcgen.GetMediaEdgeBySourceTargetRelParams{
		SourceNodeID: source, TargetNodeID: target, RelationshipType: "DERIVED_FROM",
	})
	if err != nil {
		t.Fatal(err)
	}
	return edge
}

func (e *editEnv) files(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func (e *editEnv) wantHeld(t *testing.T, item sqlcgen.InboxItem, reason string) {
	t.Helper()
	if item.State != StateHeld || item.Reason.String != reason {
		t.Fatalf("item = %s %q, want HELD %q", item.State, item.Reason.String, reason)
	}
	if _, err := os.Stat(item.Path); err != nil {
		t.Fatalf("inbox file: %v", err)
	}
}

func TestEditMatchByXMPDocumentID(t *testing.T) {
	e := newEditEnv(t)
	orig := e.original(t, "IMG_1.jpg", camera("R5", shot)...)
	// No shared name, time or camera: only the document id says where it is from.
	// Drop the scan's mark, so only filing can put the original back.
	if err := e.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		return q.ClearAllPublishDirty(context.Background())
	}); err != nil {
		t.Fatal(err)
	}
	node := e.filed(t, e.export(t, "beach.jpg", "-XMP-xmpMM:DerivedFromDocumentID="+orig.NodeUuid))
	marks, err := e.db.Reader.ListPublishDirty(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var marked []int64
	for _, m := range marks {
		marked = append(marked, m.NodeID)
	}
	if !slices.Contains(marked, orig.ID) || !slices.Contains(marked, node.ID) {
		t.Fatalf("publish_dirty = %v, want %d and %d", marked, orig.ID, node.ID)
	}
	if node.FileName != "IMG_1_edit_1.jpg" {
		t.Fatalf("name = %s", node.FileName)
	}
}

func TestEditMatchByNameTimeCamera(t *testing.T) {
	e := newEditEnv(t)
	orig := e.original(t, "IMG_1.jpg", camera("R5", shot)...)
	before, err := os.ReadFile(orig.FilePath)
	if err != nil {
		t.Fatal(err)
	}
	beforeInfo, err := os.Stat(orig.FilePath)
	if err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(e.box, "IMG_1.jpg")
	e.photo(t, path, camera("R5", shot)...)
	arrived, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	e.poll(t, 2)
	node := e.filed(t, e.latest(t))

	if node.FilePath != filepath.Join(e.archive, "IMG_1_edit_1.jpg") {
		t.Fatalf("path = %s", node.FilePath)
	}
	if node.IngestFullHash == nil || *node.IngestFullHash != hashOf(t, string(arrived)) || node.FullHash == nil ||
		*node.FullHash == *node.IngestFullHash {
		t.Fatalf("hashes: full %v ingest %v", node.FullHash, node.IngestFullHash)
	}
	out, err := exec.Command("exiftool", "-s3", "-XMP-xmpMM:DerivedFromDocumentID",
		"-XMP-xmpMM:OriginalDocumentID", node.FilePath).Output()
	if err != nil || strings.TrimSpace(string(out)) != orig.NodeUuid+"\n"+orig.NodeUuid {
		t.Fatalf("tags = %q, %v", out, err)
	}
	edge := e.edge(t, orig.ID, node.ID)
	if edge.Resolver != "edit_inbox" || edge.ReviewState != "AUTO_ACCEPTED" {
		t.Fatalf("edge = %+v", edge)
	}
	origin, err := e.db.Reader.GetNodeOrigin(context.Background(), node.ID)
	if err != nil || origin.Kind.String != "inbox" {
		t.Fatalf("origin = %+v, %v", origin, err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("inbox file still there: %v", err)
	}
	after, err := os.ReadFile(orig.FilePath)
	if err != nil {
		t.Fatal(err)
	}
	afterInfo, err := os.Stat(orig.FilePath)
	if err != nil || !bytes.Equal(before, after) || !afterInfo.ModTime().Equal(beforeInfo.ModTime()) {
		t.Fatal("the original changed")
	}

	// The same exported file again files nothing.
	write(t, path, string(arrived))
	e.poll(t, 2)
	again := e.latest(t)
	if again.State != StateFiled || again.Reason.String != ReasonDuplicate || again.FiledNodeID.Int64 != node.ID {
		t.Fatalf("second send = %+v", again)
	}
	if got := e.files(t, e.archive); len(got) != 2 {
		t.Fatalf("archive = %v", got)
	}
}

func TestEditSuffixMatchAndCameraPair(t *testing.T) {
	e := newEditEnv(t)
	raw := e.original(t, "IMG_1.dng", camera("R5", shot)...)
	jpg := e.original(t, "IMG_1.jpg", camera("R5", shot)...)
	if err := e.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		_, err := q.CreateMediaEdge(context.Background(), sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: raw.ID, TargetNodeID: jpg.ID, RelationshipType: "CAMERA_PAIR",
			Confidence: 1, Tier: 1, Resolver: "camera_pair", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// A linked RAW+JPEG is one original, and an edit of an edit is its edit.
	for i, name := range []string{"IMG_1_bw.jpg", "IMG_1_edit_1 crop.jpg"} {
		node := e.filed(t, e.export(t, name, camera("R5", shot)...))
		if want := []string{"IMG_1_edit_1.jpg", "IMG_1_edit_2.jpg"}[i]; node.FileName != want {
			t.Fatalf("name = %s, want %s", node.FileName, want)
		}
		e.edge(t, raw.ID, node.ID)
	}
}

func TestEditHeld(t *testing.T) {
	e := newEditEnv(t)
	a := e.original(t, "IMG_1.jpg", camera("R5", shot)...)
	sub := filepath.Join(e.archive, "other")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	b := e.original(t, "other/IMG_1.jpg", camera("R5", shot)...)

	two := e.export(t, "IMG_1.jpg", camera("R5", shot)...)
	e.wantHeld(t, two, ReasonSeveralMatches)
	for _, n := range []sqlcgen.MediaNode{a, b} {
		if !strings.Contains(two.CandidatesJson.String, n.FilePath) {
			t.Errorf("candidates = %s", two.CandidatesJson.String)
		}
	}
	e.wantHeld(t, e.export(t, "IMG_12.jpg", camera("R5", shot)...), ReasonNoMatch)
	e.wantHeld(t, e.export(t, "IMG_1_time.jpg", camera("R5", "2026:05:04 10:11:13")...), ReasonNoMatch)
	e.wantHeld(t, e.export(t, "IMG_1_model.jpg", camera("R6", shot)...), ReasonNoMatch)
	e.wantHeld(t, e.export(t, "IMG_1_notime.jpg", camera("R5", "")...), ReasonMissingCapture)
	e.wantHeld(t, e.export(t, "IMG_1_nocam.jpg", "-EXIF:DateTimeOriginal="+shot), ReasonMissingCapture)

	if got := e.files(t, e.archive); len(got) != 2 {
		t.Fatalf("archive = %v", got)
	}

	// A person settles it; the lineage is then confirmed.
	if err := e.p.FileByHand(context.Background(), two.ID, b.ID, "admin", "human"); err != nil {
		t.Fatal(err)
	}
	items := e.items(t)
	i := slices.IndexFunc(items, func(it sqlcgen.InboxItem) bool { return it.ID == two.ID })
	node := e.filed(t, items[i])
	if node.FilePath != filepath.Join(sub, "IMG_1_edit_1.jpg") {
		t.Fatalf("path = %s", node.FilePath)
	}
	edge := e.edge(t, b.ID, node.ID)
	if edge.ReviewState != "CONFIRMED" || edge.ReviewedBy.String != "admin" || edge.Resolver != "edit_inbox" {
		t.Fatalf("edge = %+v", edge)
	}
	if err := e.p.FileByHand(context.Background(), two.ID, b.ID, "admin", "human"); !errors.Is(err, ErrNotHeld) {
		t.Fatalf("filing twice = %v", err)
	}
}

// visible lists the files publish shows for the group of a published original.
func (e *editEnv) visible(t *testing.T, root int64) []string {
	t.Helper()
	group, err := publish.LoadGroup(context.Background(), e.db.Reader, root, false)
	if err != nil {
		t.Fatal(err)
	}
	for i := range group.Members {
		if group.Members[i].Original {
			group.Members[i].Action = publish.ActionPublish
		}
	}
	var names []string
	for _, d := range publish.Decide(group.Members, nil).Files {
		if d.Published {
			n, err := e.db.Reader.GetMediaNodeByID(context.Background(), d.NodeID)
			if err != nil {
				t.Fatal(err)
			}
			names = append(names, n.FileName)
		}
	}
	slices.Sort(names)
	return names
}

func (e *editEnv) setState(t *testing.T, id int64, state string) {
	t.Helper()
	if err := e.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		if state == "TRASHED" {
			return q.MarkNodeTrashed(context.Background(), id)
		}
		return q.UntrashNode(context.Background(), id)
	}); err != nil {
		t.Fatal(err)
	}
}

func TestEditVersions(t *testing.T) {
	e := newEditEnv(t)
	orig := e.original(t, "IMG_1.jpg", camera("R5", shot)...)
	var nodes []sqlcgen.MediaNode
	for _, step := range []struct {
		export, filed string
		visible       []string
	}{
		{"IMG_1.jpg", "IMG_1_edit_1.jpg", []string{"IMG_1_edit_1.jpg"}},
		{"img_1.JPG", "IMG_1_edit_2.JPG", []string{"IMG_1_edit_2.JPG"}},
		{"IMG_1_bw.jpg", "IMG_1_edit_3.jpg", []string{"IMG_1_edit_2.JPG", "IMG_1_edit_3.jpg"}},
	} {
		node := e.filed(t, e.export(t, step.export, camera("R5", shot)...))
		nodes = append(nodes, node)
		if node.FileName != step.filed {
			t.Fatalf("name = %s, want %s", node.FileName, step.filed)
		}
		if got := e.visible(t, orig.ID); !slices.Equal(got, step.visible) {
			t.Fatalf("visible = %v, want %v", got, step.visible)
		}
	}

	// Trashing the latest version brings back the previous one; restoring it
	// takes over again. (Hiding is covered in internal/publish.)
	e.setState(t, nodes[1].ID, "TRASHED")
	if got := e.visible(t, orig.ID); !slices.Equal(got, []string{"IMG_1_edit_1.jpg", "IMG_1_edit_3.jpg"}) {
		t.Fatalf("trashed: %v", got)
	}
	e.setState(t, nodes[1].ID, "ACTIVE")
	if got := e.visible(t, orig.ID); !slices.Equal(got, []string{"IMG_1_edit_2.JPG", "IMG_1_edit_3.jpg"}) {
		t.Fatalf("restored: %v", got)
	}

	// A re-saved edit and a re-saved original keep their version rows.
	ctx := context.Background()
	e.photo(t, nodes[2].FilePath)
	edit := e.scan(t, nodes[2].FilePath)
	e.photo(t, orig.FilePath, camera("R5", shot)...)
	successor := e.scan(t, orig.FilePath)
	v, err := e.db.Reader.GetEditVersion(ctx, edit.ID)
	if err != nil || edit.ID == nodes[2].ID || v.Sequence != 3 || v.OriginalNodeID != successor.ID || successor.ID == orig.ID {
		t.Fatalf("version = %+v, %v", v, err)
	}
	if _, err := e.db.Reader.GetEditVersion(ctx, nodes[2].ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("superseded row remains: %v", err)
	}

	// So does a file saved over an archived row.
	if err := e.db.InTx(ctx, func(q *sqlcgen.Queries) error { return q.ArchiveMediaNode(ctx, successor.ID) }); err != nil {
		t.Fatal(err)
	}
	e.photo(t, orig.FilePath, camera("R5", shot)...)
	next := e.scan(t, orig.FilePath)
	v, err = e.db.Reader.GetEditVersion(ctx, edit.ID)
	if err != nil || next.ID == successor.ID || v.OriginalNodeID != next.ID {
		t.Fatalf("version after archived row = %+v, %v", v, err)
	}
}

func TestEditFailureLeavesNothingHalfFiled(t *testing.T) {
	for _, step := range []string{"copy", "tags", "hash", "rename", "commit"} {
		t.Run(step, func(t *testing.T) {
			e := newEditEnv(t)
			e.original(t, "IMG_1.jpg", camera("R5", shot)...)
			e.p.failStep = func(s string) error {
				if s == step {
					return errors.New("injected")
				}
				return nil
			}
			item := e.export(t, "IMG_1.jpg", camera("R5", shot)...)
			if item.State != StateFailed || item.Reason.String != ReasonFilingFailed {
				t.Fatalf("item = %+v", item)
			}
			if _, err := os.Stat(item.Path); err != nil {
				t.Fatalf("inbox file: %v", err)
			}
			if got := e.files(t, e.archive); !slices.Equal(got, []string{"IMG_1.jpg"}) {
				t.Fatalf("archive = %v", got)
			}
			paths, err := e.db.Reader.ListNodePathsBetween(context.Background(), sqlcgen.ListNodePathsBetweenParams{
				Low: e.archive, High: e.archive + "0",
			})
			if err != nil || len(paths) != 1 {
				t.Fatalf("nodes = %v, %v", paths, err)
			}
		})
	}
	t.Run("remove", func(t *testing.T) {
		e := newEditEnv(t)
		e.original(t, "IMG_1.jpg", camera("R5", shot)...)
		e.p.failStep = func(s string) error {
			if s == "remove" {
				return errors.New("injected")
			}
			return nil
		}
		item := e.export(t, "IMG_1.jpg", camera("R5", shot)...)
		if item.State != StateFailed || item.Reason.String != ReasonRemoveFailed {
			t.Fatalf("item = %+v", item)
		}
		if _, err := os.Stat(item.Path); err != nil {
			t.Fatalf("inbox file: %v", err)
		}
		if got := e.files(t, e.archive); len(got) != 2 {
			t.Fatalf("archive = %v", got)
		}
	})
}

func TestEditLeftoversAndShutdown(t *testing.T) {
	e := newEditEnv(t)
	orig := e.original(t, "IMG_1.jpg", camera("R5", shot)...)
	e.wantHeld(t, e.export(t, "a.jpg"), ReasonMissingCapture)
	item := e.latest(t)
	// What a killed process leaves behind does not block the next attempt.
	stale := filepath.Join(e.archive, fmt.Sprintf(".inbox-%d.part", item.ID))
	write(t, stale, "half")
	write(t, stale+"_exiftool_tmp", "half")
	if err := e.p.FileByHand(context.Background(), item.ID, orig.ID, "admin", "human"); err != nil {
		t.Fatal(err)
	}
	if got := e.files(t, e.archive); !slices.Equal(got, []string{"IMG_1.jpg", "IMG_1_edit_1.jpg"}) {
		t.Fatalf("archive = %v", got)
	}
	e.p.Wait()
	if err := e.p.FileByHand(context.Background(), item.ID, orig.ID, "admin", "human"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("after shutdown = %v", err)
	}
}

func TestEditNumbersDoNotCollide(t *testing.T) {
	e := newEditEnv(t)
	orig := e.original(t, "IMG_1.jpg", camera("R5", shot)...)
	// A file on disk the database does not know keeps its number.
	write(t, filepath.Join(e.archive, "img_1_EDIT_4.tif"), "someone's")
	var ids []int64
	for _, name := range []string{"a.jpg", "b.jpg"} {
		e.wantHeld(t, e.export(t, name), ReasonMissingCapture)
		ids = append(ids, e.latest(t).ID)
	}
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Go(func() {
			if err := e.p.FileByHand(context.Background(), id, orig.ID, "admin", "human"); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	got := e.files(t, e.archive)
	want := []string{"IMG_1.jpg", "IMG_1_edit_5.jpg", "IMG_1_edit_6.jpg", "img_1_EDIT_4.tif"}
	if !slices.Equal(got, want) {
		t.Fatalf("archive = %v, want %v", got, want)
	}
}

func TestEditByHandUnprovenDuplicate(t *testing.T) {
	e := newEditEnv(t)
	orig := e.original(t, "IMG_1.jpg", camera("R5", shot)...)
	path := filepath.Join(e.box, "copy.jpg")
	e.photo(t, path)
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// A row records these bytes, but its file does not hold them.
	e.node(t, "broken.jpg", "damaged", string(content))
	e.poll(t, 2)
	item := e.latest(t)
	e.wantHeld(t, item, ReasonDuplicateUnverified)
	if err := e.p.FileByHand(context.Background(), item.ID, orig.ID, "admin", "human"); err != nil {
		t.Fatal(err)
	}
	if node := e.filed(t, e.latest(t)); node.FileName != "IMG_1_edit_1.jpg" {
		t.Fatalf("name = %s", node.FileName)
	}
}

func TestEditByHandItemDismissedWhileFiling(t *testing.T) {
	e := newEditEnv(t)
	ctx := context.Background()
	orig := e.original(t, "IMG_1.jpg", camera("R5", shot)...)
	item := e.export(t, "other.jpg", camera("R6", shot)...)
	e.p.failStep = func(step string) error {
		if step != "rename" {
			return nil
		}
		return e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			_, err := q.DismissInboxItem(ctx, item.ID)
			return err
		})
	}
	if err := e.p.FileByHand(ctx, item.ID, orig.ID, "admin", "human"); !errors.Is(err, ErrItemChanged) {
		t.Fatalf("err = %v, want ErrItemChanged", err)
	}
	if got := e.files(t, e.archive); len(got) != 1 {
		t.Fatalf("archive = %v", got)
	}
}

func TestEditHeldWhenCandidatesReachTheCap(t *testing.T) {
	e := newEditEnv(t)
	e.p.candidateCap = 1
	orig := e.original(t, "IMG_1.jpg", camera("R5", shot)...)
	// One candidate is listed, but a second may have been cut off.
	listed := func(item sqlcgen.InboxItem) {
		t.Helper()
		e.wantHeld(t, item, ReasonSeveralMatches)
		if !strings.Contains(item.CandidatesJson.String, orig.FilePath) {
			t.Fatalf("candidates = %q", item.CandidatesJson.String)
		}
	}
	listed(e.export(t, "IMG_1.jpg", camera("R5", shot)...))
	listed(e.export(t, "beach.jpg", "-XMP-xmpMM:DerivedFromDocumentID="+orig.NodeUuid))

	// A full page with no name match has nothing to list.
	item := e.export(t, "other.jpg", camera("R5", shot)...)
	e.wantHeld(t, item, ReasonTooManyCandidates)
	if item.CandidatesJson.Valid {
		t.Fatalf("candidates = %q", item.CandidatesJson.String)
	}

	// A full id page whose only row is of the other class has nothing to list.
	video, err := e.db.Reader.GetMediaNodeByID(context.Background(), e.node(t, "m.mov", "video", "video"))
	if err != nil {
		t.Fatal(err)
	}
	item = e.export(t, "still.jpg", "-XMP-xmpMM:DerivedFromDocumentID="+video.NodeUuid)
	e.wantHeld(t, item, ReasonTooManyCandidates)
	if item.CandidatesJson.Valid {
		t.Fatalf("candidates = %q", item.CandidatesJson.String)
	}
	if got := e.files(t, e.archive); !slices.Equal(got, []string{"IMG_1.jpg", "m.mov"}) {
		t.Fatalf("archive = %v", got)
	}
}
