package inbox

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/publish"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

var renderedAt = time.Date(2026, 5, 4, 12, 0, 0, 0, time.UTC)

func newFinalEnv(t *testing.T) *editEnv {
	t.Helper()
	e := newEditEnv(t)
	e.deps.Engine = graph.NewEngine(e.db, nil, graph.NewProjectSidecarResolver(nil, e.guard),
		graph.XMPOriginalDocumentIDResolver{}, graph.FilenameStemResolver{Guard: e.guard})
	e.p = NewPoller(e.db, e.guard, nil, WithFiling(e.deps, e.userID))
	return e
}

// clip puts a video in the archive and resolves it, as a scan does.
func (e *editEnv) clip(t *testing.T, name string) sqlcgen.MediaNode {
	t.Helper()
	path := filepath.Join(e.archive, name)
	write(t, path, "footage of "+name)
	n := e.scan(t, path)
	pipeline.ResolveNodeEdges(context.Background(), e.deps, path, nil)
	return n
}

func (e *editEnv) render(t *testing.T, name, content string) {
	t.Helper()
	path := filepath.Join(e.box, name)
	write(t, path, content)
	if err := os.Chtimes(path, renderedAt, renderedAt); err != nil {
		t.Fatal(err)
	}
}

func (e *editEnv) manifest(t *testing.T, name string, clips ...string) {
	t.Helper()
	// Workstation paths: the clips are found by file name.
	paths := make([]string, len(clips))
	for i, c := range clips {
		paths[i] = `D:\footage\` + c
	}
	data, err := json.Marshal(map[string]any{"version": "1", "project_name": "holiday", "files": paths})
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(e.box, name), string(data))
}

func (e *editEnv) archived(t *testing.T, parts ...string) sqlcgen.MediaNode {
	t.Helper()
	n, err := e.db.Reader.GetLiveNodeByPath(context.Background(), filepath.Join(append([]string{e.archive}, parts...)...))
	if err != nil {
		t.Fatalf("node %v: %v (items %+v)", parts, err, e.items(t))
	}
	return n
}

func (e *editEnv) film(t *testing.T, name string) sqlcgen.MediaNode {
	t.Helper()
	return e.archived(t, "finals", "2026", "2026-05-04", name)
}

// usedIn lists the clips joined to film by USED_IN.
func (e *editEnv) usedIn(t *testing.T, film int64) []int64 {
	t.Helper()
	edges, err := e.db.Reader.ListEdgesByTarget(context.Background(), film)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, edge := range edges {
		if edge.RelationshipType != "USED_IN" || edge.ReviewState != "AUTO_ACCEPTED" || edge.Confidence != 1 {
			t.Fatalf("edge into a film = %+v", edge)
		}
		ids = append(ids, edge.SourceNodeID)
	}
	slices.Sort(ids)
	return ids
}

func TestFinalFiledWithItsClipsInEitherOrder(t *testing.T) {
	for _, tc := range []struct {
		order    string
		manifest string
	}{
		{"together", "trip.mp4.dam.json"},
		{"render first", "trip.dam.json"},
		{"manifest first", "trip.mp4.dam.json"},
	} {
		t.Run(tc.order, func(t *testing.T) {
			e := newFinalEnv(t)
			a, b := e.clip(t, "A001.mp4"), e.clip(t, "A002.mp4")
			dropRender := func() { e.render(t, "trip.mp4", "the film") }
			dropManifest := func() { e.manifest(t, tc.manifest, "A001.mp4", "A002.mp4", "A003.mp4") }
			switch tc.order {
			case "together":
				dropRender()
				dropManifest()
			case "render first":
				dropRender()
				e.poll(t, 2)
				e.wantHeld(t, e.only(t), ReasonMissingCapture)
				dropManifest()
			case "manifest first":
				dropManifest()
				e.poll(t, 2)
				e.wantHeld(t, e.only(t), ReasonRenderMissing)
				dropRender()
			}
			e.poll(t, 4)

			film := e.film(t, "trip.mp4")
			filed := e.film(t, tc.manifest)
			if got := e.usedIn(t, film.ID); !slices.Equal(got, []int64{a.ID, b.ID}) {
				t.Fatalf("clips = %v, want %d and %d", got, a.ID, b.ID)
			}
			if left := e.files(t, e.box); len(left) != 0 {
				t.Fatalf("inbox = %v", left)
			}
			for _, item := range e.items(t) {
				if item.State != StateFiled || item.Reason.String != ReasonFinal {
					t.Fatalf("item = %+v", item)
				}
			}
			if final, err := e.db.Reader.IsFinal(context.Background(), film.ID); err != nil || !final || filed.ID == 0 {
				t.Fatalf("final = %v, %v", final, err)
			}

			// The third clip arrives after the film, which is LINKED already.
			late := e.clip(t, "A003.mp4")
			if got := e.usedIn(t, film.ID); !slices.Equal(got, []int64{a.ID, b.ID, late.ID}) {
				t.Fatalf("clips after the late one = %v", got)
			}
		})
	}
}

// publish runs one pass of the publish worker with node chosen, into a new
// exports location, and returns the copy's node id.
func (e *editEnv) publish(t *testing.T, node int64) int64 {
	t.Helper()
	ctx := context.Background()
	exports := realDir(t)
	var exportsID int64
	if err := e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "exports", RootPath: exports, Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		exportsID = loc.ID
		if err := q.SetPublishAction(ctx, sqlcgen.SetPublishActionParams{
			NodeID: node, Choice: sql.NullString{String: string(publish.ActionPublish), Valid: true}, UserID: e.userID,
		}); err != nil {
			return err
		}
		return q.MarkPublishDirty(ctx, node)
	}); err != nil {
		t.Fatal(err)
	}
	guard := storage.NewGuard([]storage.Location{
		{ID: e.archiveID, Name: "archive", RootPath: e.archive, Tier: "TIER3_MASTER_ARCHIVE"},
		{ID: exportsID, Name: "exports", RootPath: exports, Tier: "TIER2_EXPORTS"},
	})
	w := publish.NewWorker(e.db, guard, nil, func() bool { return true }, func() string { return exports })
	if err := w.Pass(ctx, false); err != nil {
		t.Fatal(err)
	}
	row, err := e.db.Reader.GetPublishedCopyBySource(ctx, node)
	if err != nil || !row.CopyNodeID.Valid {
		t.Fatalf("published copy = %+v, %v", row, err)
	}
	return row.CopyNodeID.Int64
}

func TestFinalLinksAPublishedClip(t *testing.T) {
	e := newFinalEnv(t)
	clip := e.clip(t, "A001.mp4")
	copyID := e.publish(t, clip.ID)
	made, err := e.db.Reader.GetMediaNodeByID(context.Background(), copyID)
	if err != nil || made.FileName != clip.FileName {
		t.Fatalf("copy = %+v, %v; want the clip's file name", made, err)
	}

	e.render(t, "trip.mp4", "the film")
	e.manifest(t, "trip.mp4.dam.json", "A001.mp4")
	e.poll(t, 4)

	if got := e.usedIn(t, e.film(t, "trip.mp4").ID); !slices.Equal(got, []int64{clip.ID}) {
		t.Fatalf("clips = %v, want %d", got, clip.ID)
	}
}

func TestFinalLeavesTwoArchiveClipsOfOneNameAmbiguous(t *testing.T) {
	e := newFinalEnv(t)
	for _, dir := range []string{"one", "two"} {
		if err := os.Mkdir(filepath.Join(e.archive, dir), 0o755); err != nil {
			t.Fatal(err)
		}
		e.clip(t, filepath.Join(dir, "A001.mp4"))
	}
	e.publish(t, e.archived(t, "one", "A001.mp4").ID)

	e.render(t, "trip.mp4", "the film")
	e.manifest(t, "trip.mp4.dam.json", "A001.mp4")
	e.poll(t, 4)

	if got := e.usedIn(t, e.film(t, "trip.mp4").ID); len(got) != 0 {
		t.Fatalf("clips = %v, want none", got)
	}
}

func TestFinalsAreNotVersionsOfTheirClips(t *testing.T) {
	e := newFinalEnv(t)
	ctx := context.Background()
	// The first film is named after the clip, which would make it a version
	// by name.
	clip := e.clip(t, "A001.mp4")
	for _, name := range []string{"A001_edit.mp4", "other.mp4"} {
		e.render(t, name, "film "+name)
		e.manifest(t, name+".dam.json", "A001.mp4")
		e.poll(t, 3)
	}
	first, second := e.film(t, "A001_edit.mp4"), e.film(t, "other.mp4")
	for _, film := range []sqlcgen.MediaNode{first, second} {
		pipeline.ResolveNodeEdges(ctx, e.deps, film.FilePath, nil)
		if got := e.usedIn(t, film.ID); !slices.Equal(got, []int64{clip.ID}) {
			t.Fatalf("clips of %s = %v", film.FileName, got)
		}
		if err := e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			parents, err := q.ListPublishParentEdges(ctx, fmt.Sprintf("[%d]", film.ID))
			if len(parents) != 0 {
				t.Errorf("publish parents of %s = %+v", film.FileName, parents)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Identical manifests: the later film points at the first one's node, and
	// still has its own copy beside it.
	if _, err := os.Stat(filepath.Join(filepath.Dir(second.FilePath), "other.mp4.dam.json")); err != nil {
		t.Fatal(err)
	}
	// The film is not a verified copy of its clip.
	if err := e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		masters, err := q.ListVerifiedTier3Ancestors(ctx, clip.ID)
		if len(masters) != 0 {
			t.Errorf("verified ancestors of the clip = %+v", masters)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}

	trash := func(id int64) {
		t.Helper()
		if _, err := pipeline.TrashAssetQueueRemovals(ctx, e.db, e.guard, slog.New(slog.DiscardHandler), id, false, false); err != nil {
			t.Fatal(err)
		}
	}
	state := func(id int64) string {
		t.Helper()
		n, err := e.db.Reader.GetMediaNodeByID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return n.LifecycleState
	}
	trash(first.ID)
	if got := state(clip.ID); got != "ACTIVE" {
		t.Fatalf("clip after trashing its film = %s", got)
	}
	trash(clip.ID)
	if got := state(second.ID); got != "ACTIVE" {
		t.Fatalf("film after trashing its clip = %s", got)
	}
}

func TestFinalNameCollisionAndByHand(t *testing.T) {
	e := newFinalEnv(t)
	ctx := context.Background()
	e.render(t, "trip.mp4", "first cut")
	e.manifest(t, "trip.dam.json", "nothing.mp4")
	e.poll(t, 3)
	e.render(t, "trip.mp4", "second cut")
	e.poll(t, 2)
	held := e.latest(t)
	e.wantHeld(t, held, ReasonMissingCapture)
	if err := e.p.FileFinalByHand(ctx, held.ID); err != nil {
		t.Fatal(err)
	}
	second := e.film(t, "trip_2.mp4")
	if got := e.usedIn(t, second.ID); len(got) != 0 {
		t.Fatalf("clips without a manifest = %v", got)
	}

	// A new version of a film is still a film with the same clips, and keeps
	// what a person decided about them.
	first := e.film(t, "trip.mp4")
	wrong := e.clip(t, "wrong.mp4")
	if err := e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.CreateManualMediaEdge(ctx, sqlcgen.CreateManualMediaEdgeParams{
			SourceNodeID: wrong.ID, TargetNodeID: first.ID, RelationshipType: "USED_IN",
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	write(t, first.FilePath, "first cut, rendered again")
	next := e.scan(t, first.FilePath)
	late := e.clip(t, "nothing.mp4")
	if next.ID == first.ID {
		t.Fatal("want a successor node")
	}
	edges, err := e.db.Reader.ListEdgesByTarget(ctx, next.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[int64]string{}
	for _, edge := range edges {
		got[edge.SourceNodeID] = edge.ReviewState
	}
	if len(got) != 2 || got[wrong.ID] != "CONFIRMED" || got[late.ID] != "AUTO_ACCEPTED" {
		t.Fatalf("clips of the new version = %v", got)
	}
}

func TestManifestPairingRecovers(t *testing.T) {
	e := newFinalEnv(t)
	// The video is waiting already and the manifest is half written: not read
	// in the pass that first sees it.
	e.render(t, "trip.mp4", "the film")
	e.poll(t, 1)
	write(t, filepath.Join(e.box, "trip.dam.json"), "{")
	e.poll(t, 1)
	for _, item := range e.items(t) {
		if item.State == StateFailed {
			t.Fatalf("read before it settled: %+v", item)
		}
	}
	// It stays bad, so the video fails; the corrected manifest files it.
	e.poll(t, 2)
	e.manifest(t, "trip.dam.json", "A001.mp4")
	e.poll(t, 4)
	e.film(t, "trip.mp4")

	// The server stopped before it removed the manifest: the leftover goes.
	left := e.film(t, "trip.dam.json")
	data, err := os.ReadFile(left.FilePath)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(e.box, "trip.dam.json")
	write(t, path, string(data))
	var mtime time.Time
	for _, item := range e.items(t) {
		if item.Path == path {
			mtime = time.Unix(0, item.MtimeNs)
		}
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	e.poll(t, 2)
	if exists(path) {
		t.Fatalf("leftover manifest kept: %+v", e.latest(t))
	}
}
