package inbox

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/metadata"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// countingLinker counts the files the sweep matched, one per indexed file.
type countingLinker struct {
	pipeline.EditLinker
	calls int
}

func (c *countingLinker) MatchEdit(ctx context.Context, r pipeline.Result) (pipeline.EditLink, error) {
	c.calls++
	return c.EditLinker.MatchEdit(ctx, r)
}

type sweepEnv struct {
	*editEnv
	sweeper *pipeline.EditSweeper
	linker  *countingLinker
}

func newSweepEnv(t *testing.T) *sweepEnv {
	t.Helper()
	e := newEditEnv(t)
	linker := &countingLinker{EditLinker: e.p}
	deps := e.deps
	deps.EditLinker = linker
	deps.AutoInheritFn = func() bool { return true } // the pass must turn it off
	return &sweepEnv{editEnv: e, linker: linker, sweeper: pipeline.NewEditSweeper(deps,
		storage.Location{ID: e.archiveID, RootPath: e.archive, Tier: "TIER3_MASTER_ARCHIVE"})}
}

// settle runs the two passes a new or changed file needs.
func (e *sweepEnv) settle() {
	e.sweeper.Pass(context.Background())
	e.sweeper.Pass(context.Background())
}

func (e *sweepEnv) jobs(t *testing.T) int {
	t.Helper()
	jobs, err := e.db.Reader.ListRecentScanJobs(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	return len(jobs)
}

func (e *sweepEnv) node(t *testing.T, path string) sqlcgen.MediaNode {
	t.Helper()
	n, err := e.db.Reader.GetLiveNodeByPath(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func (e *sweepEnv) wantNoVersion(t *testing.T, id int64) {
	t.Helper()
	if v, err := e.db.Reader.GetEditVersion(context.Background(), id); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("edit version = %+v, %v; want none", v, err)
	}
}

func TestArchiveSweepFilesAnExportBesideItsOriginal(t *testing.T) {
	e := newSweepEnv(t)
	orig := e.original(t, "IMG_1.jpg", camera("R5", shot)...)
	path := filepath.Join(e.archive, "IMG_1_bw.jpg")
	e.photo(t, path, camera("R5", shot)...)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	e.sweeper.Pass(context.Background())
	if e.linker.calls != 0 || e.jobs(t) != 0 {
		t.Fatalf("a file seen once was taken (matches %d, jobs %d)", e.linker.calls, e.jobs(t))
	}
	e.sweeper.Pass(context.Background())

	node := e.node(t, path)
	edge := e.edge(t, orig.ID, node.ID)
	if edge.Resolver != "edit_inbox" || edge.ReviewState != "AUTO_ACCEPTED" {
		t.Errorf("edge = %s %s", edge.Resolver, edge.ReviewState)
	}
	v, err := e.db.Reader.GetEditVersion(context.Background(), node.ID)
	if err != nil || v.OriginalNodeID != orig.ID || v.ExportName != "img_1_bw.jpg" {
		t.Errorf("edit version = %+v, %v", v, err)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(before) {
		t.Errorf("the pass wrote to the file (%v)", err)
	}
	if got := e.files(t, e.archive); len(got) != 2 {
		t.Errorf("archive = %v, want the two files", got)
	}

	jobs := e.jobs(t)
	e.settle()
	if e.linker.calls != 1 || e.jobs(t) != jobs {
		t.Errorf("an unchanged tree was worked on: matches %d, jobs %d", e.linker.calls, e.jobs(t))
	}
}

func TestArchiveSweepGuessesNothing(t *testing.T) {
	e := newSweepEnv(t)
	e.original(t, "IMG_1.jpg", camera("R5", shot)...)
	e.original(t, "IMG_1.tif", camera("R5", shot)...)
	ambiguous := filepath.Join(e.archive, "IMG_1_bw.jpg")
	e.photo(t, ambiguous, camera("R5", shot)...)
	unrelated := filepath.Join(e.archive, "holiday.jpg")
	e.photo(t, unrelated)
	e.settle()
	for _, path := range []string{ambiguous, unrelated} {
		e.wantNoVersion(t, e.node(t, path).ID)
	}
}

// An export that sorts before its original still finds it, and a proxy is
// not an edit.
func TestArchiveSweepTakesOriginalsFirst(t *testing.T) {
	e := newSweepEnv(t)
	orig := filepath.Join(e.archive, "IMG_1.jpg")
	export := filepath.Join(e.archive, "IMG_1-bw.jpg")
	proxy := filepath.Join(e.archive, "IMG_1_proxy.jpg")
	for _, path := range []string{orig, export, proxy} {
		e.photo(t, path, camera("R5", shot)...)
	}
	e.settle()
	origID := e.node(t, orig).ID
	e.edge(t, origID, e.node(t, export).ID)
	e.wantNoVersion(t, origID)
	e.wantNoVersion(t, e.node(t, proxy).ID)
}

func TestArchiveSweepLeavesACameraJPEGAlone(t *testing.T) {
	e := newSweepEnv(t)
	e.original(t, "IMG_1.arw", camera("R5", shot)...)
	path := filepath.Join(e.archive, "IMG_1.jpg")
	e.photo(t, path, camera("R5", shot)...)
	e.settle()
	e.wantNoVersion(t, e.node(t, path).ID)
}

func TestArchiveSweepChangesNothingWithoutTheShare(t *testing.T) {
	e := newSweepEnv(t)
	orig := e.original(t, "IMG_1.jpg", camera("R5", shot)...)
	away := e.archive + ".away"
	if err := os.Rename(e.archive, away); err != nil {
		t.Fatal(err)
	}
	e.settle() // unmounted: no folder
	if err := os.Mkdir(e.archive, 0o755); err != nil {
		t.Fatal(err)
	}
	e.settle() // an empty mount point
	if got, err := e.db.Reader.GetMediaNodeByID(context.Background(), orig.ID); err != nil || got.LifecycleState != "ACTIVE" {
		t.Errorf("node = %s, %v; want ACTIVE", got.LifecycleState, err)
	}
	if e.jobs(t) != 0 {
		t.Errorf("jobs = %d, want 0", e.jobs(t))
	}
}

func TestArchiveSweepSidecars(t *testing.T) {
	e := newSweepEnv(t)
	orig := e.original(t, "IMG_1.jpg", camera("R5", shot)...)
	sidecar := orig.FilePath + ".xmp"
	rating := func() string {
		v, err := e.db.Reader.GetNodeMetadataValue(context.Background(), sqlcgen.GetNodeMetadataValueParams{
			NodeID: orig.ID, Source: "exiftool", Key: "XMP:Rating",
		})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
		return v
	}

	// branchDAM's own write: no job, nothing indexed, nothing refreshed.
	own := metadata.Sidecar{NodeID: orig.ID, NodeUUID: orig.NodeUuid, Rating: "2", Owned: true}.XMP()
	write(t, sidecar, string(own))
	e.settle()
	if e.jobs(t) != 0 || e.linker.calls != 0 || rating() != "" {
		t.Fatalf("own sidecar caused work: jobs %d, rating %q", e.jobs(t), rating())
	}

	if out, err := exec.Command("exiftool", "-overwrite_original", "-XMP-xmp:Rating=5", sidecar).CombinedOutput(); err != nil {
		t.Fatalf("exiftool: %v: %s", err, out)
	}
	e.settle()
	if got := rating(); got != "5" {
		t.Errorf("rating = %q, want 5", got)
	}
	e.node(t, sidecar)
	jobs := e.jobs(t)
	e.settle()
	if e.jobs(t) != jobs {
		t.Errorf("an unchanged tree made a job")
	}
}

// Equal stems give no order by name: the file written first is the original,
// and between files written together neither is guessed to be.
func TestArchiveSweepOrdersEqualStems(t *testing.T) {
	for _, tc := range []struct {
		name, first, second string
		apart               time.Duration
	}{
		{"tiff original", "IMG_1.tif", "IMG_1.jpg", time.Hour},
		{"jpeg original", "IMG_1.jpg", "IMG_1.tif", time.Hour},
		{"jpeg and tiff together", "IMG_1.jpg", "IMG_1.tif", 0},
		{"tiff and png together", "IMG_1.tif", "IMG_1.png", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newSweepEnv(t)
			first := filepath.Join(e.archive, tc.first)
			second := filepath.Join(e.archive, tc.second)
			written := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
			for i, path := range []string{first, second} {
				// exiftool goes by content, so both can be JPEGs.
				e.photo(t, path+".jpg", camera("R5", shot)...)
				if err := os.Rename(path+".jpg", path); err != nil {
					t.Fatal(err)
				}
				mtime := written.Add(time.Duration(i) * tc.apart)
				if err := os.Chtimes(path, mtime, mtime); err != nil {
					t.Fatal(err)
				}
			}
			e.settle()
			firstID, secondID := e.node(t, first).ID, e.node(t, second).ID
			e.wantNoVersion(t, firstID)
			if tc.apart == 0 {
				e.wantNoVersion(t, secondID)
				return
			}
			e.edge(t, firstID, secondID)
		})
	}
}

// A pair written in the same second stays unguessed when the sweep records its
// two files in different passes: the second one arrives later, or the first
// read of one of them fails.
func TestArchiveSweepGuessesNothingAcrossPasses(t *testing.T) {
	for _, tc := range []struct {
		name       string
		unreadable bool
	}{{name: "arrives later"}, {name: "read fails", unreadable: true}} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.unreadable && os.Geteuid() == 0 {
				t.Skip("root reads a mode 0 file")
			}
			e := newSweepEnv(t)
			written := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
			put := func(path string) {
				t.Helper()
				e.photo(t, path+".jpg", camera("R5", shot)...)
				if err := os.Rename(path+".jpg", path); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(path, written, written); err != nil {
					t.Fatal(err)
				}
			}
			jpg := filepath.Join(e.archive, "IMG_1.jpg")
			tif := filepath.Join(e.archive, "IMG_1.tif")
			put(jpg)
			if tc.unreadable {
				put(tif)
				if err := os.Chmod(jpg, 0); err != nil {
					t.Fatal(err)
				}
				e.settle()
				if err := os.Chmod(jpg, 0o644); err != nil {
					t.Fatal(err)
				}
				e.sweeper.Pass(context.Background())
			} else {
				e.settle()
				put(tif)
				e.settle()
			}
			e.wantNoVersion(t, e.node(t, jpg).ID)
			e.wantNoVersion(t, e.node(t, tif).ID)
		})
	}
}

// Files written together are still edits of an original already recorded.
func TestArchiveSweepFilesExportsWrittenTogether(t *testing.T) {
	e := newSweepEnv(t)
	orig := e.original(t, "IMG_1.jpg", camera("R5", shot)...)
	written := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	paths := []string{filepath.Join(e.archive, "IMG_1-bw.jpg"), filepath.Join(e.archive, "IMG_1-bw.tif")}
	for _, path := range paths {
		e.photo(t, path+".jpg", camera("R5", shot)...)
		if err := os.Rename(path+".jpg", path); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, written, written); err != nil {
			t.Fatal(err)
		}
	}
	e.settle()
	for _, path := range paths {
		e.edge(t, orig.ID, e.node(t, path).ID)
	}
}

// proposeParent offers one parent for every other node, so auto-inherit would
// write into each file the engine resolves.
type proposeParent struct{ parent int64 }

func (p proposeParent) Name() string { return "test_parent" }
func (p proposeParent) Tier() int    { return 1 }
func (p proposeParent) Resolve(_ context.Context, child graph.Node, _ graph.Lookup) ([]graph.Candidate, error) {
	if child.ID == p.parent {
		return nil, nil
	}
	return []graph.Candidate{{
		ParentID: p.parent, ChildID: child.ID, Rel: "DERIVED_FROM",
		Confidence: 1, Tier: 1, Resolver: p.Name(),
	}}, nil
}

func TestArchiveSweepNeverAutoInherits(t *testing.T) {
	e := newSweepEnv(t)
	orig := e.original(t, "IMG_1.jpg", camera("R5", shot)...)
	deps := e.deps
	deps.EditLinker = e.linker
	deps.AutoInheritFn = func() bool { return true }
	deps.Engine = graph.NewEngine(e.db, nil, proposeParent{orig.ID})
	e.sweeper = pipeline.NewEditSweeper(deps,
		storage.Location{ID: e.archiveID, RootPath: e.archive, Tier: "TIER3_MASTER_ARCHIVE"})

	path := filepath.Join(e.archive, "holiday.jpg")
	e.photo(t, path)
	stamp := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	e.settle()
	e.edge(t, orig.ID, e.node(t, path).ID) // eligible to inherit from
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(before) {
		t.Errorf("the pass wrote to the file (%v)", err)
	}
	if info, err := os.Stat(path); err != nil || !info.ModTime().Equal(stamp) {
		t.Errorf("mtime changed (%v)", err)
	}
}

// A sidecar given up on gets its retries again when it changes.
func TestArchiveSweepRetriesAChangedSidecar(t *testing.T) {
	e := newSweepEnv(t)
	orig := e.original(t, "IMG_1.jpg", camera("R5", shot)...)
	info, err := os.Stat(orig.FilePath)
	if err != nil {
		t.Fatal(err)
	}
	bytes, err := os.ReadFile(orig.FilePath)
	if err != nil {
		t.Fatal(err)
	}
	// Other bytes under the same size and mtime make the refresh skip.
	replace := func(content []byte) {
		t.Helper()
		write(t, orig.FilePath, string(content))
		if err := os.Chtimes(orig.FilePath, info.ModTime(), info.ModTime()); err != nil {
			t.Fatal(err)
		}
	}
	sidecar := orig.FilePath + ".xmp"
	rate := func(r string) {
		t.Helper()
		write(t, sidecar, `<x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">`+
			`<rdf:Description xmlns:xmp="http://ns.adobe.com/xap/1.0/" xmp:Rating="`+r+`"/></rdf:RDF></x:xmpmeta>`+
			strings.Repeat(" ", len(r)))
	}
	pass := func() { e.sweeper.Pass(context.Background()) }

	other := slices.Clone(bytes)
	other[len(other)-3] ^= 0xff
	replace(other)
	rate("3")
	for range 5 {
		pass()
	}
	jobs := e.jobs(t)
	pass()
	if e.jobs(t) != jobs {
		t.Fatal("the sidecar was not given up on")
	}

	rate("55")
	pass()
	pass() // skipped once more
	replace(bytes)
	pass()
	v, err := e.db.Reader.GetNodeMetadataValue(context.Background(), sqlcgen.GetNodeMetadataValueParams{
		NodeID: orig.ID, Source: "exiftool", Key: "XMP:Rating",
	})
	if err != nil || v != "55" {
		t.Errorf("rating = %q, %v; want 55", v, err)
	}
}

// A video with a render manifest beside it is a finished film, not an edit.
func TestMatchEditLeavesAVideoWithAManifestAlone(t *testing.T) {
	e := newEditEnv(t)
	ctx := context.Background()
	e.original(t, "clip.mp4", camera("R5", shot)...)
	path := filepath.Join(e.archive, "clip_edit.mp4")
	// A tagged JPEG under a video name: exiftool will not write a stand-in video.
	e.photo(t, path+".jpg", camera("R5", shot)...)
	if err := os.Rename(path+".jpg", path); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	loc, err := e.guard.Resolve(path)
	if err != nil {
		t.Fatal(err)
	}
	r, err := pipeline.ProcessFile(ctx, e.deps, loc,
		indexer.Record{Path: path, Size: info.Size(), ModTime: info.ModTime()})
	if err != nil {
		t.Fatal(err)
	}
	match := func() pipeline.EditLink {
		t.Helper()
		link, err := e.p.MatchEdit(ctx, *r)
		if err != nil {
			t.Fatal(err)
		}
		return link
	}
	if match() == nil {
		t.Fatal("without a manifest: no link, want one")
	}
	for _, name := range []string{"clip_edit.mp4.dam.json", "clip_edit.dam.json"} {
		manifest := filepath.Join(e.archive, name)
		write(t, manifest, `{}`)
		if match() != nil {
			t.Errorf("%s: got a link, want none", name)
		}
		if err := os.Remove(manifest); err != nil {
			t.Fatal(err)
		}
	}
}

func TestArchiveSweepLinksNothingFromACappedPage(t *testing.T) {
	e := newSweepEnv(t)
	e.p.candidateCap = 1
	e.original(t, "IMG_1.jpg", camera("R5", shot)...)
	path := filepath.Join(e.archive, "IMG_1_bw.jpg")
	e.photo(t, path, camera("R5", shot)...)
	e.settle()
	e.wantNoVersion(t, e.node(t, path).ID)
}
