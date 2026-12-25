package inbox

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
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
