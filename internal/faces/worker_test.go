package faces

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
)

// The fake world: each node path maps to frames, each frame to the people
// (and sample numbers) visible in it. The frame source encodes
// (node, frame) into the frame image's size; the fake engine decodes it
// back. No ffmpeg, no network.
type world struct {
	mu      sync.Mutex
	frames  map[string][][]int // path -> frames -> person ids
	byIndex map[int]string     // image width-100 -> path
	still   map[string]bool    // path is a still image
	unsup   map[string]bool    // still that cannot be decoded
	down    bool               // engine unavailable
	reject  bool               // engine answers 4xx
	calls   int
}

func newWorld() *world {
	return &world{frames: map[string][][]int{}, byIndex: map[int]string{}, still: map[string]bool{}, unsup: map[string]bool{}}
}

func (w *world) add(path string, frames ...[]int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.frames[path] = frames
	w.byIndex[len(w.byIndex)] = path
}

func (w *world) index(path string) int {
	for i, p := range w.byIndex {
		if p == path {
			return i
		}
	}
	return -1
}

func frameImage(node, frame int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, 100+node, 100+frame))
	for x := 0; x < img.Bounds().Dx(); x++ {
		for y := 0; y < img.Bounds().Dy(); y++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 128, 255})
		}
	}
	return img
}

func (w *world) Duration(_ context.Context, path string) float64 {
	return float64(len(w.frames[path])) * 10
}

func (w *world) VideoFrame(_ context.Context, path string, sec float64) ([]byte, error) {
	i := int(sec / 10)
	if i >= len(w.frames[path]) {
		return nil, nil
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, frameImage(w.index(path), i), nil); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (w *world) Still(_ context.Context, path string) (image.Image, error) {
	if w.unsup[path] {
		return nil, thumbs.ErrUnsupported
	}
	return frameImage(w.index(path), 0), nil
}

func (w *world) Ping(context.Context) error {
	if w.down {
		return ErrUnavailable
	}
	return nil
}

func (w *world) Detect(_ context.Context, data []byte) ([]Detection, error) {
	w.mu.Lock()
	w.calls++
	w.mu.Unlock()
	if w.down {
		return nil, ErrUnavailable
	}
	if w.reject {
		return nil, errors.New("faces: predict status 422")
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	path := w.byIndex[cfg.Width-100]
	people := w.frames[path][cfg.Height-100]
	out := make([]Detection, 0, len(people))
	for k, p := range people {
		out = append(out, Detection{
			Box:   Box{X1: float64(10 + 20*k), Y1: 10, X2: float64(25 + 20*k), Y2: 40},
			Score: 0.9, Embedding: person(p, cfg.Height+7*cfg.Width),
		})
	}
	return out, nil
}

type env struct {
	path  string // the database file, for raw counts
	t     *testing.T
	db    *db.DB
	world *world
	crops *Crops
	cfg   Config
	locID int64
	expID int64
	n     int
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "faces.db")
	database, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	e := &env{t: t, db: database, path: path, world: newWorld(), crops: NewCrops(t.TempDir()), cfg: Config{
		Enabled: true, MLURL: "http://ml.invalid:3003", Model: "buffalo_l", MinScore: 0.7, AutoAssign: 0.6,
		FrameIntervalSec: 10, MaxFramesPerClip: 20, FrameMaxPx: 1600,
	}}
	e.tx(func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "archive", RootPath: "/archive", Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		exp, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "exports", RootPath: "/exports", Tier: "TIER2_EXPORTS"})
		e.locID, e.expID = loc.ID, exp.ID
		return err
	})
	return e
}

func (e *env) tx(fn func(q *sqlcgen.Queries) error) {
	e.t.Helper()
	if err := e.db.InTx(context.Background(), fn); err != nil {
		e.t.Fatal(err)
	}
}

// node inserts a media node; frames lists the people in each frame (a
// still has one frame).
func (e *env) node(ext string, loc int64, frames ...[]int) (int64, string) {
	e.t.Helper()
	e.n++
	root := "/archive"
	if loc == e.expID {
		root = "/exports"
	}
	path := fmt.Sprintf("%s/clip%d%s", root, e.n, ext)
	var id int64
	e.tx(func(q *sqlcgen.Queries) error {
		n, err := q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid: fmt.Sprintf("n-%d", e.n), StorageLocationID: loc, FilePath: path,
			FileName: filepath.Base(path), FileExt: ext, SizeBytes: 100, MtimeUnix: 1000,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
		})
		id = n.ID
		return err
	})
	e.world.add(path, frames...)
	return id, path
}

func (e *env) worker(opts ...Option) *Worker {
	all := append([]Option{
		WithDetector(func(Config) Detector { return e.world }),
		WithFrameSource(e.world),
	}, opts...)
	return NewWorker(e.db, nil, nil, nil, e.crops, func() Config { return e.cfg }, 1, nil, all...)
}

func (e *env) run() Stats {
	e.t.Helper()
	s, err := e.worker().Run(context.Background())
	if err != nil {
		e.t.Fatalf("Run: %v", err)
	}
	e.checkSums()
	return s
}

func (e *env) people(nodeID int64) map[string]string {
	e.t.Helper()
	rows, err := e.db.Reader.ListNodePeople(context.Background(), nodeID)
	if err != nil {
		e.t.Fatal(err)
	}
	out := map[string]string{}
	for _, r := range rows {
		out[r.PersonName] = r.Source
	}
	return out
}

func (e *env) appearances(nodeID int64) []sqlcgen.ListNodeFaceAppearancesRow {
	e.t.Helper()
	rows, err := e.db.Reader.ListNodeFaceAppearances(context.Background(), nodeID)
	if err != nil {
		e.t.Fatal(err)
	}
	return rows
}

// clusterOf returns the cluster holding person p's appearance on nodeID.
func (e *env) clusterOf(nodeID int64, idx int) int64 {
	e.t.Helper()
	a := e.appearances(nodeID)
	if idx >= len(a) || !a[idx].ClusterID.Valid {
		e.t.Fatalf("node %d has %d appearances, want index %d with a cluster", nodeID, len(a), idx)
	}
	return a[idx].ClusterID.Int64
}

// checkSums asserts every cluster's n and embedding_sum equal its counted
// members, the invariant every store operation must keep.
func (e *env) checkSums() {
	e.t.Helper()
	ctx := context.Background()
	clusters, err := e.db.Reader.ListFaceClusters(ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, c := range clusters {
		members, err := e.db.Reader.ListFaceAppearanceIDsForCluster(ctx, sql.NullInt64{Int64: c.ID, Valid: true})
		if err != nil {
			e.t.Fatal(err)
		}
		want, n := Zero(), int64(0)
		for _, m := range members {
			if counted(m.State) {
				v, _ := Decode(m.Embedding)
				want, n = want.Add(v), n+1
			}
		}
		got, _ := Decode(c.EmbeddingSum)
		if c.N != n {
			e.t.Fatalf("cluster %d n = %d, members %d", c.ID, c.N, n)
		}
		for i := range got {
			if math.Abs(float64(got[i]-want[i])) > 1e-3 {
				e.t.Fatalf("cluster %d sum drifted at %d: %v vs %v", c.ID, i, got[i], want[i])
			}
		}
	}
}

func TestScanGroupsAndNamesPeople(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	// Anna (1) and Bob (2) in a clip; Anna alone in a still.
	clip, _ := e.node(".mp4", e.locID, []int{1, 2}, []int{1}, []int{2, 1})
	still, _ := e.node(".jpg", e.locID, []int{1})

	s := e.run()
	if s.Done != 2 {
		t.Fatalf("stats = %+v", s)
	}
	app := e.appearances(clip)
	if len(app) != 2 || app[0].Frames != 3 || app[1].Frames != 2 {
		t.Fatalf("clip appearances = %+v", app)
	}
	for _, a := range app {
		if a.State != StateUnnamed {
			t.Fatalf("unnamed people tagged: %+v", a)
		}
		if _, err := os.Stat(e.crops.Path(a.ID)); err != nil {
			t.Fatalf("crop missing: %v", err)
		}
	}
	if got := e.people(clip); len(got) != 0 {
		t.Fatalf("tags before naming: %v", got)
	}
	// The still's Anna joined the clip's Anna cluster.
	annaCluster := e.clusterOf(clip, 0)
	if e.clusterOf(still, 0) != annaCluster {
		t.Fatal("anna in the still is a different cluster")
	}

	// Naming tags every clip with that person.
	e.tx(func(q *sqlcgen.Queries) error { _, err := NameClusterTx(ctx, q, annaCluster, "  Anna "); return err })
	e.checkSums()
	if got := e.people(clip); got["Anna"] != "faces" || len(got) != 1 {
		t.Fatalf("clip people = %v", got)
	}
	if got := e.people(still); got["Anna"] != "faces" {
		t.Fatalf("still people = %v", got)
	}

	// A new clip with Anna is tagged automatically.
	later, _ := e.node(".mov", e.locID, []int{1})
	e.run()
	if got := e.people(later); got["Anna"] != "faces" {
		t.Fatalf("auto-assign: %v (appearances %+v)", got, e.appearances(later))
	}
	if a := e.appearances(later)[0]; a.State != StateAssigned || a.AssignedBy.String != "auto" {
		t.Fatalf("later appearance = %+v", a)
	}
	// An idle pass scans nothing.
	if s := e.run(); s.Done+s.Skipped+s.Failed != 0 {
		t.Fatalf("idle pass scanned %+v", s)
	}
}

func TestProxiesInheritAndExportsAreSkipped(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	master, _ := e.node(".mov", e.locID, []int{1})
	proxy, _ := e.node(".mp4", e.locID, []int{9})
	export, _ := e.node(".mp4", e.expID, []int{9})
	final, _ := e.node(".mp4", e.locID, []int{9})
	e.tx(func(q *sqlcgen.Queries) error {
		for _, ed := range []struct {
			child int64
			rel   string
		}{{proxy, "PROXY_OF"}, {final, "FINAL_EXPORT"}} {
			if _, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
				SourceNodeID: master, TargetNodeID: ed.child, RelationshipType: ed.rel,
				Confidence: 0.95, Tier: 2, Resolver: "filename_stem", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if s := e.run(); s.Done != 1 {
		t.Fatalf("scanned %+v, want only the master", s)
	}
	for _, id := range []int64{proxy, export, final} {
		if len(e.appearances(id)) != 0 {
			t.Fatalf("node %d scanned", id)
		}
	}
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := NameClusterTx(ctx, q, e.clusterOf(master, 0), "Anna")
		return err
	})
	if got := e.people(proxy); got["Anna"] != "faces_proxy" {
		t.Fatalf("proxy people = %v", got)
	}
	if got := e.people(final); len(got) != 0 {
		t.Fatalf("export inherited faces: %v", got)
	}
}

// A frame set's rendered result hangs off the set by FINAL_EXPORT but is a
// camera original, not an export.
func TestFrameSetResultIsScanned(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	first, _ := e.node(".jpg", e.locID, []int{1})
	result, _ := e.node(".mp4", e.locID, []int{2})
	export, _ := e.node(".mp4", e.locID, []int{3})
	e.tx(func(q *sqlcgen.Queries) error {
		for _, ed := range []struct {
			child    int64
			resolver string
		}{{result, "frame_set_result"}, {export, "filename_stem"}} {
			if _, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
				SourceNodeID: first, TargetNodeID: ed.child, RelationshipType: "FINAL_EXPORT",
				Confidence: 0.95, Tier: 3, Resolver: ed.resolver, EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
			}); err != nil {
				return err
			}
		}
		return nil
	})
	e.run()
	if len(e.appearances(result)) == 0 {
		t.Fatal("rendered result not scanned")
	}
	if len(e.appearances(export)) != 0 {
		t.Fatal("export scanned")
	}
}

func TestRemovedTagStaysRemovedAndRejectionsStick(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a, _ := e.node(".jpg", e.locID, []int{1})
	b, _ := e.node(".jpg", e.locID, []int{1})
	e.run()
	e.tx(func(q *sqlcgen.Queries) error { _, err := NameClusterTx(ctx, q, e.clusterOf(a, 0), "Anna"); return err })

	// A person removes Anna from node a (the #681 people route does this).
	e.tx(func(q *sqlcgen.Queries) error {
		if err := q.HideNodePerson(ctx, sqlcgen.HideNodePersonParams{NodeID: a, PersonName: "Anna"}); err != nil {
			return err
		}
		if err := q.DeleteNodePerson(ctx, sqlcgen.DeleteNodePersonParams{NodeID: a, PersonName: "Anna"}); err != nil {
			return err
		}
		_, err := RefreshPeopleTx(ctx, q)
		return err
	})
	if got := e.people(a); len(got) != 0 {
		t.Fatalf("hidden name re-added: %v", got)
	}

	// "Not Anna" on node b: the tag goes, the face becomes its own cluster.
	app := e.appearances(b)[0]
	e.tx(func(q *sqlcgen.Queries) error { _, err := RejectTx(ctx, q, app.ID); return err })
	e.checkSums()
	if got := e.people(b); len(got) != 0 {
		t.Fatalf("rejected tag kept: %v", got)
	}
	after := e.appearances(b)[0]
	if after.State != StateUnnamed || after.ClusterID == app.ClusterID {
		t.Fatalf("after reject = %+v", after)
	}
	rej, err := e.db.Reader.ListFaceRejectionsForAppearance(ctx, app.ID)
	if err != nil || len(rej) != 1 || rej[0] != app.ClusterID.Int64 {
		t.Fatalf("rejections = %v %v", rej, err)
	}
	// Moving it back by hand is allowed (a person can change their mind).
	e.tx(func(q *sqlcgen.Queries) error { _, err := MoveTx(ctx, q, app.ID, app.ClusterID.Int64); return err })
	e.checkSums()
	if got := e.people(b); got["Anna"] != "faces" {
		t.Fatalf("after move back: %v", got)
	}
}

func TestReviewProposalConfirm(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a, _ := e.node(".jpg", e.locID, []int{1})
	e.run()
	e.tx(func(q *sqlcgen.Queries) error { _, err := NameClusterTx(ctx, q, e.clusterOf(a, 0), "Anna"); return err })
	// Raise auto-assign above any real similarity: the next Anna is a proposal.
	e.cfg.AutoAssign = 0.999
	b, _ := e.node(".jpg", e.locID, []int{1})
	e.run()
	app := e.appearances(b)[0]
	if app.State != StateNeedsReview || len(e.people(b)) != 0 {
		t.Fatalf("proposal = %+v people %v", app, e.people(b))
	}
	n, err := e.db.Reader.CountFaceReviewQueue(ctx)
	if err != nil || n != 1 {
		t.Fatalf("review queue = %d %v", n, err)
	}
	e.tx(func(q *sqlcgen.Queries) error { return ConfirmTx(ctx, q, app.ID) })
	e.checkSums()
	if got := e.people(b); got["Anna"] != "faces" {
		t.Fatalf("confirmed people = %v", got)
	}
	var err2 error
	e.tx(func(q *sqlcgen.Queries) error { err2 = ConfirmTx(ctx, q, app.ID); return nil })
	if !errors.Is(err2, ErrNotAProposal) {
		t.Fatalf("second confirm = %v", err2)
	}
}

func TestNamingAnExistingNameMerges(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a, _ := e.node(".jpg", e.locID, []int{1})
	b, _ := e.node(".jpg", e.locID, []int{2})
	e.run()
	ca, cb := e.clusterOf(a, 0), e.clusterOf(b, 0)
	e.tx(func(q *sqlcgen.Queries) error { _, err := NameClusterTx(ctx, q, ca, "Anna"); return err })
	var kept int64
	e.tx(func(q *sqlcgen.Queries) (err error) { kept, err = NameClusterTx(ctx, q, cb, "anna"); return err })
	e.checkSums()
	if kept != ca {
		t.Fatalf("merged into %d, want %d", kept, ca)
	}
	if got := e.people(b); got["Anna"] != "faces" {
		t.Fatalf("merged people = %v", got)
	}
	if _, err := e.db.Reader.GetFaceCluster(ctx, cb); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("merged cluster still exists: %v", err)
	}
}

func TestHideAndForget(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a, _ := e.node(".jpg", e.locID, []int{1})
	e.run()
	c := e.clusterOf(a, 0)
	e.tx(func(q *sqlcgen.Queries) error { _, err := NameClusterTx(ctx, q, c, "Anna"); return err })
	e.tx(func(q *sqlcgen.Queries) error { return SetHiddenTx(ctx, q, c, true) })
	if got := e.people(a); len(got) != 0 {
		t.Fatalf("hidden person still tags: %v", got)
	}
	// A hidden person absorbs new faces instead of a new unnamed cluster.
	b, _ := e.node(".jpg", e.locID, []int{1})
	e.run()
	if e.clusterOf(b, 0) != c || len(e.people(b)) != 0 {
		t.Fatalf("hidden absorb: %+v %v", e.appearances(b), e.people(b))
	}
	e.tx(func(q *sqlcgen.Queries) error { return SetHiddenTx(ctx, q, c, false) })
	if got := e.people(a); got["Anna"] != "faces" {
		t.Fatalf("unhidden: %v", got)
	}
	// The face absorbed while hidden is hers too.
	if got := e.people(b); got["Anna"] != "faces" {
		t.Fatalf("absorbed face not tagged after unhide: %v (%+v)", got, e.appearances(b))
	}

	crop := e.crops.Path(e.appearances(a)[0].ID)
	var ids []int64
	e.tx(func(q *sqlcgen.Queries) (err error) { ids, err = ForgetClusterTx(ctx, q, c); return err })
	_ = e.crops.Delete(ids...)
	if len(ids) != 2 || len(e.appearances(a)) != 0 || len(e.people(a)) != 0 || len(e.people(b)) != 0 {
		t.Fatalf("forget: ids %v appearances %v people %v", ids, e.appearances(a), e.people(a))
	}
	if _, err := os.Stat(crop); !os.IsNotExist(err) {
		t.Fatalf("crop survived forget: %v", err)
	}
}

func TestRescanOnChangeAndModel(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a, _ := e.node(".mp4", e.locID, []int{1}, []int{1})
	e.run()
	first := e.appearances(a)
	// The only clip of a named person: a rescan must keep the name.
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := NameClusterTx(ctx, q, first[0].ClusterID.Int64, "Anna")
		return err
	})
	e.tx(func(q *sqlcgen.Queries) error {
		hash := "0123456789abcdef"
		return q.RefreshMediaNodeAfterInPlaceWrite(ctx, sqlcgen.RefreshMediaNodeAfterInPlaceWriteParams{ID: a, SizeBytes: 200, MtimeUnix: 2000, FastHash: &hash})
	})
	if s := e.run(); s.Done != 1 {
		t.Fatalf("changed file not rescanned: %+v", s)
	}
	second := e.appearances(a)
	if len(second) != 1 || second[0].ID == first[0].ID {
		t.Fatalf("appearances not replaced: %+v -> %+v", first, second)
	}
	if _, err := os.Stat(e.crops.Path(first[0].ID)); !os.IsNotExist(err) {
		t.Fatal("old crop kept")
	}
	if got := e.people(a); got["Anna"] != "faces" || second[0].ClusterID != first[0].ClusterID {
		t.Fatalf("rescan lost the person: people %v, cluster %v -> %v", got, first[0].ClusterID, second[0].ClusterID)
	}
	// Another model's embeddings are not comparable: nothing is scanned
	// (and nothing lost) until the old face data is wiped.
	e.cfg.Model = "antelopev2"
	if _, err := e.worker().Run(ctx); !errors.Is(err, ErrModelMismatch) {
		t.Fatalf("model switch with old data: %v", err)
	}
	if got := e.people(a); got["Anna"] != "faces" {
		t.Fatalf("model switch touched tags: %v", got)
	}
	e.tx(func(q *sqlcgen.Queries) error { _, err := WipeTx(ctx, q); return err })
	if s := e.run(); s.Done != 1 {
		t.Fatalf("not rescanned after wipe: %+v", s)
	}
}

// A rescan that fails (engine refuses the frame, file unreadable) keeps
// what the last good scan found.
func TestFailedRescanKeepsFaces(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a, _ := e.node(".jpg", e.locID, []int{1})
	e.run()
	e.tx(func(q *sqlcgen.Queries) error { _, err := NameClusterTx(ctx, q, e.clusterOf(a, 0), "Anna"); return err })
	e.tx(func(q *sqlcgen.Queries) error {
		hash := "0123456789abcdef"
		return q.RefreshMediaNodeAfterInPlaceWrite(ctx, sqlcgen.RefreshMediaNodeAfterInPlaceWriteParams{ID: a, SizeBytes: 300, MtimeUnix: 3000, FastHash: &hash})
	})
	e.world.reject = true
	if s := e.run(); s.Failed != 1 {
		t.Fatalf("stats = %+v", s)
	}
	if len(e.appearances(a)) != 1 || e.people(a)["Anna"] != "faces" {
		t.Fatalf("failed rescan erased faces: %+v %v", e.appearances(a), e.people(a))
	}
}

// Turning faces off stops a running pass before the next asset.
func TestDisablingStopsAPass(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 4; i++ {
		e.node(".jpg", e.locID, []int{1})
	}
	w := e.worker(WithNotify(func() { e.cfg.Enabled = false }))
	s, err := w.Run(context.Background())
	if err != nil || s.Done != 1 {
		t.Fatalf("scanned %+v (%v), want to stop after the first asset", s, err)
	}
}

// Merging a named person into an unnamed one keeps the name.
func TestMergeNamedIntoUnnamedKeepsName(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a, _ := e.node(".jpg", e.locID, []int{1})
	b, _ := e.node(".jpg", e.locID, []int{2})
	e.run()
	ca, cb := e.clusterOf(a, 0), e.clusterOf(b, 0)
	e.tx(func(q *sqlcgen.Queries) error { _, err := NameClusterTx(ctx, q, ca, "Anna"); return err })
	var kept int64
	e.tx(func(q *sqlcgen.Queries) (err error) { kept, err = MergeClustersTx(ctx, q, ca, cb); return err })
	e.checkSums()
	if kept != ca || e.people(b)["Anna"] != "faces" || e.people(a)["Anna"] != "faces" {
		t.Fatalf("kept %d (want %d), people a %v b %v", kept, ca, e.people(a), e.people(b))
	}
}

// Forgetting a person keeps faces that were only proposed for them: they
// may be someone else.
func TestForgetKeepsProposals(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a, _ := e.node(".jpg", e.locID, []int{1})
	e.run()
	c := e.clusterOf(a, 0)
	e.tx(func(q *sqlcgen.Queries) error { _, err := NameClusterTx(ctx, q, c, "Anna"); return err })
	e.cfg.AutoAssign = 0.999
	b, _ := e.node(".jpg", e.locID, []int{1})
	e.run()
	if e.appearances(b)[0].State != StateNeedsReview {
		t.Fatalf("setup: %+v", e.appearances(b))
	}
	e.tx(func(q *sqlcgen.Queries) error { _, err := ForgetClusterTx(ctx, q, c); return err })
	e.checkSums()
	got := e.appearances(b)
	if len(got) != 1 || got[0].State != StateUnnamed || got[0].ClusterID.Int64 == c {
		t.Fatalf("proposal after forget: %+v", got)
	}
}

func TestEngineDownAndFailures(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a, _ := e.node(".jpg", e.locID, []int{1})
	e.world.down = true
	if _, err := e.worker().Run(ctx); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("down: %v", err)
	}
	if n, _ := e.db.Reader.CountFaceScanStates(ctx); len(n) != 0 {
		t.Fatalf("state written while down: %v", n)
	}
	e.world.down = false
	e.world.reject = true
	for i := 1; i <= 4; i++ {
		s := e.run()
		want := 1
		if i > maxAttempts {
			want = 0
		}
		if s.Failed != want {
			t.Fatalf("pass %d failed = %d, want %d", i, s.Failed, want)
		}
	}
	e.world.reject = false
	unsup, path := e.node(".heic", e.locID, []int{1})
	e.world.unsup[path] = true
	if s := e.run(); s.Skipped != 1 {
		t.Fatalf("unsupported still: %+v", s)
	}
	_ = a
	_ = unsup
}

func TestDisabledDoesNothing(t *testing.T) {
	e := newEnv(t)
	e.node(".jpg", e.locID, []int{1})
	e.cfg.Enabled = false
	if s, err := e.worker().Run(context.Background()); err != nil || s != (Stats{}) {
		t.Fatalf("disabled run: %+v %v", s, err)
	}
	if e.world.calls != 0 {
		t.Fatal("engine called while disabled")
	}
}

func TestStartWaitWithPool(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 5; i++ {
		e.node(".jpg", e.locID, []int{i % 2})
	}
	notified := make(chan struct{}, 16)
	w := NewWorker(e.db, nil, nil, nil, e.crops, func() Config { return e.cfg }, 3, nil,
		WithDetector(func(Config) Detector { return e.world }), WithFrameSource(e.world),
		WithNotify(func() { notified <- struct{}{} }))
	ctx, cancel := context.WithCancel(context.Background())
	w.Start(ctx, time.Hour)
	deadline := time.After(10 * time.Second)
	for got := 0; got < 5; got++ {
		select {
		case <-notified:
		case <-deadline:
			t.Fatalf("only %d of 5 nodes committed", got)
		}
	}
	cancel()
	done := make(chan struct{})
	go func() { w.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Wait did not return")
	}
	e.checkSums()
	rows, _ := e.db.Reader.CountFaceScanStates(context.Background())
	sort.Slice(rows, func(i, j int) bool { return rows[i].State < rows[j].State })
	if len(rows) != 1 || rows[0].State != "DONE" || rows[0].Count != 5 {
		t.Fatalf("states = %+v", rows)
	}
}

// Cluster counts cover live assets only; a trashed clip does not count.
func TestClusterCountsSkipTrashedAssets(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a, _ := e.node(".jpg", e.locID, []int{1})
	b, _ := e.node(".jpg", e.locID, []int{1})
	e.run()
	count := func() int64 {
		rows, err := e.db.Reader.ListFaceClusterSummaries(ctx, sqlcgen.ListFaceClusterSummariesParams{Named: -1, Lim: 10})
		if err != nil || len(rows) != 1 {
			t.Fatalf("summaries = %+v %v", rows, err)
		}
		return rows[0].Count
	}
	if count() != 2 {
		t.Fatal("setup")
	}
	e.tx(func(q *sqlcgen.Queries) error { return q.MarkNodeTrashed(ctx, b) })
	if got := count(); got != 1 {
		t.Fatalf("count with a trashed clip = %d, want 1", got)
	}
	_ = a
}

// A named person whose only face is rejected is removed, not stranded:
// their next face starts an unnamed person that can be named again.
func TestNamedClusterWithoutFacesIsRemoved(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a, _ := e.node(".jpg", e.locID, []int{1})
	e.run()
	c := e.clusterOf(a, 0)
	e.tx(func(q *sqlcgen.Queries) error { _, err := NameClusterTx(ctx, q, c, "Anna"); return err })
	e.tx(func(q *sqlcgen.Queries) error { _, err := RejectTx(ctx, q, e.appearances(a)[0].ID); return err })
	e.checkSums()
	if _, err := e.db.Reader.GetFaceCluster(ctx, c); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("empty named cluster kept: %v", err)
	}
	b, _ := e.node(".jpg", e.locID, []int{1})
	e.run()
	if e.appearances(b)[0].State != StateUnnamed && e.appearances(b)[0].State != StateAssigned {
		t.Fatalf("next face = %+v", e.appearances(b)[0])
	}
}

// "Not this person" survives a rescan of the asset.
func TestRejectionSurvivesRescan(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a, _ := e.node(".jpg", e.locID, []int{1})
	b, _ := e.node(".jpg", e.locID, []int{1})
	e.run()
	anna := e.clusterOf(a, 0)
	e.tx(func(q *sqlcgen.Queries) error { _, err := NameClusterTx(ctx, q, anna, "Anna"); return err })
	e.tx(func(q *sqlcgen.Queries) error { _, err := RejectTx(ctx, q, e.appearances(b)[0].ID); return err })
	e.tx(func(q *sqlcgen.Queries) error {
		hash := "0123456789abcdef"
		return q.RefreshMediaNodeAfterInPlaceWrite(ctx, sqlcgen.RefreshMediaNodeAfterInPlaceWriteParams{ID: b, SizeBytes: 300, MtimeUnix: 3000, FastHash: &hash})
	})
	if s := e.run(); s.Done != 1 {
		t.Fatalf("not rescanned: %+v", s)
	}
	e.checkSums()
	after := e.appearances(b)[0]
	if after.ClusterID.Int64 == anna || e.people(b)["Anna"] != "" {
		t.Fatalf("rejected person re-assigned after rescan: %+v %v", after, e.people(b))
	}
	rej, err := e.db.Reader.ListFaceRejectionsForAppearance(ctx, after.ID)
	if err != nil || len(rej) != 1 || rej[0] != anna {
		t.Fatalf("rejection not carried over: %v %v", rej, err)
	}
}

func TestMergeTwoDifferentNamesIsRefused(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a, _ := e.node(".jpg", e.locID, []int{1})
	b, _ := e.node(".jpg", e.locID, []int{2})
	e.run()
	ca, cb := e.clusterOf(a, 0), e.clusterOf(b, 0)
	e.tx(func(q *sqlcgen.Queries) error { _, err := NameClusterTx(ctx, q, ca, "Anna"); return err })
	e.tx(func(q *sqlcgen.Queries) error { _, err := NameClusterTx(ctx, q, cb, "Bob"); return err })
	var err error
	e.tx(func(q *sqlcgen.Queries) error { _, err = MergeClustersTx(ctx, q, ca, cb); return nil })
	if !errors.Is(err, ErrNamesDiffer) {
		t.Fatalf("merge Anna into Bob = %v", err)
	}
}

type noFFmpeg struct{ *world }

func (noFFmpeg) HasFFmpeg() bool { return false }
func (noFFmpeg) VideoFrame(context.Context, string, float64) ([]byte, error) {
	return nil, nil
}

// Without ffmpeg a video fails (retried, with the reason) rather than being
// skipped for good.
func TestMissingFFmpegIsAFailureNotASkip(t *testing.T) {
	e := newEnv(t)
	a, _ := e.node(".mp4", e.locID, []int{1})
	w := e.worker(WithFrameSource(noFFmpeg{e.world}))
	s, err := w.Run(context.Background())
	if err != nil || s.Failed != 1 {
		t.Fatalf("stats = %+v %v", s, err)
	}
	rows, _ := e.db.Reader.ListFaceScanCandidates(context.Background(), sqlcgen.ListFaceScanCandidatesParams{Model: e.cfg.Model, Lim: 10})
	if len(rows) != 1 || rows[0].ID != a {
		t.Fatalf("a failed scan must be retried: %+v", rows)
	}
}

// A rescan that no longer finds a named person's face does not delete the
// person: they stay, with no faces, until a person forgets them.
func TestRescanNeverRemovesANamedPerson(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a, path := e.node(".jpg", e.locID, []int{1})
	e.run()
	c := e.clusterOf(a, 0)
	e.tx(func(q *sqlcgen.Queries) error { _, err := NameClusterTx(ctx, q, c, "Anna"); return err })
	e.world.frames[path] = [][]int{{}} // the face is no longer detected
	e.tx(func(q *sqlcgen.Queries) error {
		hash := "0123456789abcdef"
		return q.RefreshMediaNodeAfterInPlaceWrite(ctx, sqlcgen.RefreshMediaNodeAfterInPlaceWriteParams{ID: a, SizeBytes: 300, MtimeUnix: 3000, FastHash: &hash})
	})
	e.run()
	if _, err := e.db.Reader.GetFaceCluster(ctx, c); err != nil {
		t.Fatalf("named person removed by a rescan: %v", err)
	}
	rows, err := e.db.Reader.ListFaceClusterSummaries(ctx, sqlcgen.ListFaceClusterSummariesParams{Named: -1, MinCount: 2, Lim: 10})
	if err != nil || len(rows) != 1 || rows[0].PersonName.String != "Anna" || rows[0].Count != 0 {
		t.Fatalf("named person with no faces must stay listed: %+v %v", rows, err)
	}
	// Naming the person again when they reappear joins the old name.
	b, _ := e.node(".jpg", e.locID, []int{1})
	e.run()
	var kept int64
	e.tx(func(q *sqlcgen.Queries) (err error) {
		kept, err = NameClusterTx(ctx, q, e.clusterOf(b, 0), "anna")
		return err
	})
	e.checkSums()
	if kept != c || e.people(b)["Anna"] != "faces" {
		t.Fatalf("rename into empty named person: kept %d want %d, people %v", kept, c, e.people(b))
	}
}

// Moving a rejected face back into the person clears the rejection, so the
// next rescan does not undo the correction.
func TestMoveBackClearsRejection(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a, _ := e.node(".jpg", e.locID, []int{1})
	b, _ := e.node(".jpg", e.locID, []int{1})
	e.run()
	anna := e.clusterOf(a, 0)
	e.tx(func(q *sqlcgen.Queries) error { _, err := NameClusterTx(ctx, q, anna, "Anna"); return err })
	app := e.appearances(b)[0]
	e.tx(func(q *sqlcgen.Queries) error { _, err := RejectTx(ctx, q, app.ID); return err })
	e.tx(func(q *sqlcgen.Queries) error { _, err := MoveTx(ctx, q, app.ID, anna); return err })
	e.tx(func(q *sqlcgen.Queries) error {
		hash := "0123456789abcdef"
		return q.RefreshMediaNodeAfterInPlaceWrite(ctx, sqlcgen.RefreshMediaNodeAfterInPlaceWriteParams{ID: b, SizeBytes: 300, MtimeUnix: 3000, FastHash: &hash})
	})
	e.run()
	e.checkSums()
	if got := e.people(b); got["Anna"] != "faces" {
		t.Fatalf("correction undone by rescan: %v %+v", got, e.appearances(b))
	}
}

// Renaming a person to another person's name merges them, even when the
// renamed one already had a different name.
func TestRenameIntoAnotherNameMerges(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a, _ := e.node(".jpg", e.locID, []int{1})
	b, _ := e.node(".jpg", e.locID, []int{2})
	e.run()
	ca, cb := e.clusterOf(a, 0), e.clusterOf(b, 0)
	e.tx(func(q *sqlcgen.Queries) error { _, err := NameClusterTx(ctx, q, ca, "Alice"); return err })
	e.tx(func(q *sqlcgen.Queries) error { _, err := NameClusterTx(ctx, q, cb, "Alicia"); return err })
	var kept int64
	e.tx(func(q *sqlcgen.Queries) (err error) { kept, err = NameClusterTx(ctx, q, cb, "Alice"); return err })
	e.checkSums()
	if kept != ca || e.people(b)["Alice"] != "faces" || e.people(b)["Alicia"] != "" {
		t.Fatalf("kept %d want %d, people %v", kept, ca, e.people(b))
	}
}

type failingDetector struct {
	calls int
	err   error
}

func (f *failingDetector) Ping(context.Context) error { return nil }
func (f *failingDetector) Detect(context.Context, []byte) ([]Detection, error) {
	f.calls++
	return nil, f.err
}

func TestFingerprintRequeuesOnURLChangeAndRestart(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id, _ := e.node(".jpg", e.locID, []int{1})

	// Disabled worker writes nothing.
	e.cfg.Enabled = false
	w := e.worker()
	if _, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Reader.GetWorkerFingerprint(ctx, db.WorkerFaces); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("disabled worker GetWorkerFingerprint err = %v, want sql.ErrNoRows", err)
	}

	// Enable with a failing detector and hit maxAttempts.
	e.cfg.Enabled = true
	failDet := &failingDetector{err: errors.New("http 401 unauthorized")}
	wFail := e.worker(WithDetector(func(Config) Detector { return failDet }))
	for range maxAttempts {
		stats, err := wFail.Run(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if stats.Failed != 1 {
			t.Fatalf("stats.Failed = %d, want 1", stats.Failed)
		}
	}

	// Unchanged config on a fresh Worker (restart) re-queues nothing.
	failDet.calls = 0
	wRestart := e.worker(WithDetector(func(Config) Detector { return failDet }))
	if stats, err := wRestart.Run(ctx); err != nil {
		t.Fatal(err)
	} else if stats.Done != 0 || stats.Failed != 0 || failDet.calls != 0 {
		t.Fatalf("restart with unchanged config ran engine: stats=%+v calls=%d", stats, failDet.calls)
	}

	// Change MLURL and switch to working detector: Run re-queues and scans the node.
	e.cfg.MLURL = "http://ml-fixed.invalid:3003"
	wFixed := e.worker()
	stats, err := wFixed.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Done != 1 {
		t.Fatalf("stats.Done = %d after URL change, want 1", stats.Done)
	}
	if apps := e.appearances(id); len(apps) != 1 {
		t.Fatalf("appearances = %d, want 1", len(apps))
	}
}

func TestRematchTx(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	// Helper to insert a standalone unnamed appearance in its own cluster with a
	// controlled embedding, so we can test separate unnamed clusters of the same
	// synthetic person, rejections, hidden clusters, and already-decided faces.
	seedUnnamed := func(nodeID int64, emb Vec, hidden bool) (clusterID, appID int64) {
		e.tx(func(q *sqlcgen.Queries) error {
			var err error
			clusterID, err = q.InsertFaceCluster(ctx, sqlcgen.InsertFaceClusterParams{
				EmbeddingSum: Zero().Encode(), N: 0,
			})
			if err != nil {
				return err
			}
			if hidden {
				if _, err := q.SetFaceClusterHidden(ctx, sqlcgen.SetFaceClusterHiddenParams{ID: clusterID, Hidden: 1}); err != nil {
					return err
				}
			}
			appID, err = q.InsertFaceAppearance(ctx, sqlcgen.InsertFaceAppearanceParams{
				NodeID: nodeID, ClusterID: sql.NullInt64{Int64: clusterID, Valid: true},
				Embedding: emb.Encode(), BestScore: 0.9, BestFrameMs: 1000,
				X1: 0.1, Y1: 0.1, X2: 0.3, Y2: 0.3, FirstMs: 0, LastMs: 2000, Frames: 1,
				State: StateUnnamed, Model: e.cfg.Model,
			})
			if err != nil {
				return err
			}
			return adjustCluster(ctx, q, clusterID, emb, +1)
		})
		return clusterID, appID
	}

	// Build a unit vector with exact cosine similarity to base.
	withSim := func(base, other Vec, sim float64) Vec {
		dot := other.Dot(base)
		orth := make(Vec, Dim)
		for i := range orth {
			orth[i] = other[i] - float32(dot)*base[i]
		}
		orth = orth.Normalize()
		c := math.Sqrt(1 - sim*sim)
		out := make(Vec, Dim)
		for i := range out {
			out[i] = float32(sim)*base[i] + float32(c)*orth[i]
		}
		return out.Normalize()
	}

	// Seven media nodes (node[6] will be trashed).
	var nodes [7]int64
	for i := range nodes {
		nodes[i], _ = e.node(".jpg", e.locID, []int{1})
	}
	e.tx(func(q *sqlcgen.Queries) error { return q.MarkNodeTrashed(ctx, nodes[6]) })
	base := person(1, 0)
	other := person(2, 0)
	orth := person(3, 0)

	// Three unnamed clusters of the same synthetic person (sim >= 0.60),
	// plus one clearly different unnamed cluster.
	c1, _ := seedUnnamed(nodes[0], base, false)
	c2, a2 := seedUnnamed(nodes[1], withSim(base, orth, 0.85), false)
	c3, a3 := seedUnnamed(nodes[2], withSim(base, orth, 0.80), false)
	cDiff, aDiff := seedUnnamed(nodes[3], other, false)
	// A face in an unnamed cluster that already rejected c1, a face in a
	// hidden unnamed cluster, and a face on a trashed node.
	cRej, aRej := seedUnnamed(nodes[4], withSim(base, orth, 0.90), false)
	cHidden, aHidden := seedUnnamed(nodes[5], withSim(base, orth, 0.90), true)
	cTrashed, aTrashed := seedUnnamed(nodes[6], withSim(base, orth, 0.92), false)
	e.tx(func(q *sqlcgen.Queries) error {
		return q.InsertFaceRejection(ctx, sqlcgen.InsertFaceRejectionParams{AppearanceID: aRej, ClusterID: c1})
	})

	// Also add an already-assigned face (auto) and an existing NEEDS_REVIEW
	// proposal for another person, to verify rematch never touches them.
	var cBob, aAssignedAuto, aExistingReview int64
	e.tx(func(q *sqlcgen.Queries) error {
		var err error
		cBob, err = q.InsertFaceCluster(ctx, sqlcgen.InsertFaceClusterParams{
			PersonName:   sql.NullString{String: "Bob", Valid: true},
			EmbeddingSum: Zero().Encode(), N: 0,
		})
		if err != nil {
			return err
		}
		aAssignedAuto, err = q.InsertFaceAppearance(ctx, sqlcgen.InsertFaceAppearanceParams{
			NodeID: nodes[3], ClusterID: sql.NullInt64{Int64: cBob, Valid: true},
			Embedding: base.Encode(), BestScore: 0.9, BestFrameMs: 1000,
			X1: 0.1, Y1: 0.1, X2: 0.3, Y2: 0.3, FirstMs: 0, LastMs: 2000, Frames: 1,
			State: StateAssigned, AssignedBy: sql.NullString{String: "auto", Valid: true}, Similarity: 0.75, Model: e.cfg.Model,
		})
		if err != nil {
			return err
		}
		if err := adjustCluster(ctx, q, cBob, base, +1); err != nil {
			return err
		}
		aExistingReview, err = q.InsertFaceAppearance(ctx, sqlcgen.InsertFaceAppearanceParams{
			NodeID: nodes[4], ClusterID: sql.NullInt64{Int64: cBob, Valid: true},
			Embedding: withSim(base, orth, 0.95).Encode(), BestScore: 0.9, BestFrameMs: 1000,
			X1: 0.1, Y1: 0.1, X2: 0.3, Y2: 0.3, FirstMs: 0, LastMs: 2000, Frames: 1,
			State: StateNeedsReview, Similarity: 0.50, Model: e.cfg.Model,
		})
		return err
	})

	// Name c1 -> Anna, then rematch c1.
	var res RematchResult
	e.tx(func(q *sqlcgen.Queries) error {
		kept, err := NameClusterTx(ctx, q, c1, "Anna")
		if err != nil {
			return err
		}
		res, err = RematchTx(ctx, q, []int64{kept}, 0.60)
		return err
	})
	e.checkSums()

	if res.Assigned != 2 || res.Proposed != 0 || res.RemovedClusters != 2 {
		t.Fatalf("RematchResult = %+v, want Assigned=2 Proposed=0 RemovedClusters=2", res)
	}

	// c2 and c3 faces are ASSIGNED by auto to c1; c2 and c3 are gone.
	for _, id := range []int64{a2, a3} {
		a, err := e.db.Reader.GetFaceAppearance(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if a.State != StateAssigned || a.AssignedBy.String != "auto" || a.ClusterID.Int64 != c1 {
			t.Fatalf("appearance %d = %+v, want ASSIGNED auto in %d", id, a, c1)
		}
	}
	for _, cid := range []int64{c2, c3} {
		if _, err := e.db.Reader.GetFaceCluster(ctx, cid); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("cluster %d still exists (err=%v)", cid, err)
		}
	}

	// Different cluster, rejected face, hidden cluster, and trashed node are untouched.
	for _, tc := range []struct {
		appID     int64
		clusterID int64
	}{
		{aDiff, cDiff},
		{aRej, cRej},
		{aHidden, cHidden},
		{aTrashed, cTrashed},
	} {
		a, err := e.db.Reader.GetFaceAppearance(ctx, tc.appID)
		if err != nil {
			t.Fatal(err)
		}
		if a.State != StateUnnamed || a.ClusterID.Int64 != tc.clusterID {
			t.Fatalf("appearance %d changed: %+v", tc.appID, a)
		}
	}

	// Already-assigned and existing NEEDS_REVIEW proposal are unchanged.
	gotAuto, err := e.db.Reader.GetFaceAppearance(ctx, aAssignedAuto)
	if err != nil {
		t.Fatal(err)
	}
	if gotAuto.State != StateAssigned || gotAuto.ClusterID.Int64 != cBob || gotAuto.Similarity != 0.75 {
		t.Fatalf("already-assigned face changed: %+v", gotAuto)
	}
	gotRev, err := e.db.Reader.GetFaceAppearance(ctx, aExistingReview)
	if err != nil {
		t.Fatal(err)
	}
	if gotRev.State != StateNeedsReview || gotRev.ClusterID.Int64 != cBob || gotRev.Similarity != 0.50 {
		t.Fatalf("existing review face changed: %+v", gotRev)
	}
}

func TestSnapshotReusedAcrossPass(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 6; i++ {
		p := (i % 3) + 1
		e.node(".mp4", e.locID, []int{p})
	}
	w := e.worker(WithBatchSize(2))
	stats, err := w.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats.Done != 6 {
		t.Fatalf("Done = %d, want 6", stats.Done)
	}
	if got := w.clusterLoads.Load(); got != 1 {
		t.Fatalf("clusterLoads = %d, want 1 (reused across all batches of the pass)", got)
	}
}

type hookDetector struct {
	inner  Detector
	before func(ctx context.Context) error
}

func (d hookDetector) Ping(ctx context.Context) error { return d.inner.Ping(ctx) }
func (d hookDetector) Detect(ctx context.Context, jpeg []byte) ([]Detection, error) {
	if d.before != nil {
		if err := d.before(ctx); err != nil {
			return nil, err
		}
	}
	return d.inner.Detect(ctx, jpeg)
}

func TestSnapshotInvalidatedOnMergeBetweenAssets(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a, _ := e.node(".mp4", e.locID, []int{1})
	b, _ := e.node(".mp4", e.locID, []int{2})
	if stats := e.run(); stats.Done != 2 {
		t.Fatalf("initial run Done = %d, want 2", stats.Done)
	}
	ca := e.clusterOf(a, 0)
	cb := e.clusterOf(b, 0)
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := NameClusterTx(ctx, q, cb, "Alice")
		return err
	})

	// Queue two more assets: c (person 3) and d (person 1).
	// Between c and d in the same pass, merge ca into cb ("Alice").
	// d must see the merge and be assigned to Alice, not the old unnamed ca.
	e.node(".mp4", e.locID, []int{3})
	d, _ := e.node(".mp4", e.locID, []int{1})

	var calls int
	w := e.worker(WithDetector(func(Config) Detector {
		return hookDetector{
			inner: e.world,
			before: func(ctx context.Context) error {
				calls++
				if calls == 2 {
					e.tx(func(q *sqlcgen.Queries) error {
						_, err := MergeClustersTx(ctx, q, ca, cb)
						return err
					})
				}
				return nil
			},
		}
	}))
	stats, err := w.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Done != 2 {
		t.Fatalf("Done = %d, want 2", stats.Done)
	}
	if got := w.clusterLoads.Load(); got != 2 {
		t.Fatalf("clusterLoads = %d, want 2 (reloaded after merge)", got)
	}
	apps := e.appearances(d)
	if len(apps) != 1 || apps[0].ClusterID.Int64 != cb || apps[0].State != StateAssigned {
		t.Fatalf("node d appearances = %+v, want 1 ASSIGNED in cluster %d", apps, cb)
	}
}

func TestSnapshotInvalidatedOnRescanRollback(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	b, _ := e.node(".mp4", e.locID, []int{2})
	c, _ := e.node(".mp4", e.locID, []int{2})

	w := e.worker()
	w.afterRescanHook = func(nodeID int64) error {
		if nodeID == b {
			return errors.New("simulated rollback")
		}
		return nil
	}
	stats, err := w.Run(ctx)
	if err == nil {
		t.Fatal("expected error from rolled-back rescan")
	}
	if stats.Done != 1 {
		t.Fatalf("Done = %d, want 1 (node c succeeded after node b rolled back)", stats.Done)
	}
	if got := w.clusterLoads.Load(); got != 2 {
		t.Fatalf("clusterLoads = %d, want 2 (reloaded after rollback)", got)
	}
	if apps := e.appearances(b); len(apps) != 0 {
		t.Fatalf("rolled-back node b has %d appearances, want 0", len(apps))
	}
	appsC := e.appearances(c)
	if len(appsC) != 1 {
		t.Fatalf("node c has %d appearances, want 1", len(appsC))
	}
	// If node c had matched the rolled-back snapshot's cluster, GetFaceCluster would fail.
	if _, err := e.db.Reader.GetFaceCluster(ctx, appsC[0].ClusterID.Int64); err != nil {
		t.Fatalf("node c cluster %d missing from DB: %v", appsC[0].ClusterID.Int64, err)
	}
}

func TestSnapshotMatchesFreshLoadRandomized(t *testing.T) {
	withSim := func(base, other Vec, sim float64) Vec {
		// base and other are orthogonal unit vectors, so sim*base + sqrt(1-sim^2)*other
		// is unit length with dot product sim against base.
		scale := math.Sqrt(1 - sim*sim)
		out := make(Vec, Dim)
		for i := range out {
			out[i] = float32(sim)*base[i] + float32(scale)*other[i]
		}
		return out.Normalize()
	}
	runSequence := func(forceFresh bool) ([]sqlcgen.FaceAppearance, []sqlcgen.ListFaceClustersRow) {
		e := newEnv(t)
		ctx := context.Background()
		rng := rand.New(rand.NewPCG(42, 99))

		// Base embeddings for 5 people, plus an orthogonal direction for perturbations.
		bases := make([]Vec, 5)
		for i := range bases {
			bases[i] = person(i+1, 0)
		}
		orth := person(99, 0)

		// Seed two named people (one visible, one hidden) and one unnamed cluster.
		s1, _ := e.node(".mp4", e.locID, []int{1})
		s2, _ := e.node(".mp4", e.locID, []int{2})
		s3, _ := e.node(".mp4", e.locID, []int{3})
		if stats := e.run(); stats.Done != 3 {
			t.Fatalf("seed run Done = %d, want 3", stats.Done)
		}
		e.tx(func(q *sqlcgen.Queries) error {
			if _, err := NameClusterTx(ctx, q, e.clusterOf(s1, 0), "Alice"); err != nil {
				return err
			}
			if _, err := NameClusterTx(ctx, q, e.clusterOf(s2, 0), "Bob"); err != nil {
				return err
			}
			if err := SetHiddenTx(ctx, q, e.clusterOf(s2, 0), true); err != nil {
				return err
			}
			// Mark s3's appearance as user-assigned on Alice to exercise the user-assigned own-face rule on rescan.
			_, err := MoveTx(ctx, q, e.appearances(s3)[0].ID, e.clusterOf(s1, 0))
			return err
		})

		// Build 20 randomised assets, with 1-3 faces each, using perturbed embeddings
		// that exercise Assign, Review, Join, and NewCluster.
		type customWorld struct {
			*world
			vecs map[string][][]Vec
		}
		cw := &customWorld{world: e.world, vecs: map[string][][]Vec{}}
		for i := 0; i < 20; i++ {
			id, path := e.node(".mp4", e.locID, []int{1})
			_ = id
			nFaces := 1 + rng.IntN(3)
			frameVecs := make([]Vec, nFaces)
			for f := 0; f < nFaces; f++ {
				b := bases[rng.IntN(len(bases))]
				// Mix of high similarity (>=0.6), review range (~0.52), and distant (~0.2).
				sims := []float64{0.92, 0.72, 0.52, 0.25}
				sim := sims[rng.IntN(len(sims))]
				frameVecs[f] = withSim(b, orth, sim)
			}
			cw.vecs[path] = [][]Vec{frameVecs}
		}

		// Custom detector that returns cw.vecs[path] and optionally bumps clusterGen
		// before each asset to force a fresh DB load in the baseline run.
		det := &randWorldDetector{
			world:      e.world,
			vecs:       cw.vecs,
			forceFresh: forceFresh,
		}
		w := e.worker(WithDetector(func(Config) Detector { return det }), WithBatchSize(7))
		if _, err := w.Run(ctx); err != nil {
			t.Fatal(err)
		}
		if !forceFresh && w.clusterLoads.Load() != 1 {
			t.Fatalf("snapshot run clusterLoads = %d, want 1", w.clusterLoads.Load())
		}

		// Also rescan a few existing nodes (including s1 and s3) in a second pass.
		e.tx(func(q *sqlcgen.Queries) error {
			for _, nid := range []int64{s1, s3} {
				if _, err := q.DeleteFaceScanState(ctx, nid); err != nil {
					return err
				}
			}
			return nil
		})
		cw.vecs["/archive/clip1.mp4"] = [][]Vec{{withSim(bases[0], orth, 0.85)}}
		cw.vecs["/archive/clip3.mp4"] = [][]Vec{{withSim(bases[0], orth, 0.85)}}
		if _, err := w.Run(ctx); err != nil {
			t.Fatal(err)
		}

		var allApps []sqlcgen.FaceAppearance
		var allClusters []sqlcgen.ListFaceClustersRow
		e.tx(func(q *sqlcgen.Queries) error {
			var err error
			allClusters, err = q.ListFaceClusters(ctx)
			if err != nil {
				return err
			}
			nodes, err := q.ListFaceScanCandidates(ctx, sqlcgen.ListFaceScanCandidatesParams{AfterID: 0, Model: "none", Lim: 1000})
			if err != nil {
				return err
			}
			for _, n := range nodes {
				apps, err := q.ListFaceAppearancesForNode(ctx, n.ID)
				if err != nil {
					return err
				}
				for _, app := range apps {
					full, err := q.GetFaceAppearance(ctx, app.ID)
					if err != nil {
						return err
					}
					allApps = append(allApps, full)
				}
			}
			return nil
		})
		return allApps, allClusters
	}

	snapApps, snapClusters := runSequence(false)
	freshApps, freshClusters := runSequence(true)

	if len(snapApps) != len(freshApps) {
		t.Fatalf("appearances count: snapshot=%d, fresh=%d", len(snapApps), len(freshApps))
	}
	for i := range snapApps {
		a, b := snapApps[i], freshApps[i]
		if a.NodeID != b.NodeID || a.ClusterID != b.ClusterID || a.State != b.State ||
			a.AssignedBy != b.AssignedBy || math.Abs(a.Similarity-b.Similarity) > 1e-12 {
			t.Fatalf("appearance[%d] mismatch:\n  snapshot: %+v\n  fresh:    %+v", i, a, b)
		}
	}
	if len(snapClusters) != len(freshClusters) {
		t.Fatalf("clusters count: snapshot=%d, fresh=%d", len(snapClusters), len(freshClusters))
	}
	for i := range snapClusters {
		a, b := snapClusters[i], freshClusters[i]
		if a.ID != b.ID || a.PersonName != b.PersonName || a.Hidden != b.Hidden || a.N != b.N {
			t.Fatalf("cluster[%d] mismatch: snapshot=%+v fresh=%+v", i, a, b)
		}
	}
}

type randWorldDetector struct {
	world      *world
	vecs       map[string][][]Vec
	forceFresh bool
}

func (d *randWorldDetector) Ping(ctx context.Context) error { return d.world.Ping(ctx) }
func (d *randWorldDetector) Detect(ctx context.Context, data []byte) ([]Detection, error) {
	if d.forceFresh {
		bumpClusterGen()
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	path := d.world.byIndex[cfg.Width-100]
	if frames, ok := d.vecs[path]; ok {
		embs := frames[cfg.Height-100]
		out := make([]Detection, 0, len(embs))
		for k, emb := range embs {
			out = append(out, Detection{
				Box:   Box{X1: float64(10 + 20*k), Y1: 10, X2: float64(25 + 20*k), Y2: 40},
				Score: 0.9, Embedding: emb,
			})
		}
		return out, nil
	}
	return d.world.Detect(ctx, data)
}

func TestWorkerRescanDropsOwnAutoMember(t *testing.T) {
	for _, otherFaces := range []int{1, 2, 8} {
		for _, ownFaces := range []int{1, 2} {
			t.Run(fmt.Sprintf("%d_other_%d_own", otherFaces, ownFaces), func(t *testing.T) {
				ctx := context.Background()
				e := newEnv(t)
				vecs := map[string][][]Vec{}
				det := &randWorldDetector{world: e.world, vecs: vecs}

				var annaNode int64
				for range otherFaces {
					var p string
					annaNode, p = e.node(".jpg", e.locID, []int{1})
					vecs[p] = [][]Vec{{axis(0)}}
				}
				w := e.worker(WithDetector(func(Config) Detector { return det }))
				if stats, err := w.Run(ctx); err != nil || stats.Done != otherFaces {
					t.Fatalf("seed Run = (%+v, %v), want Done=%d", stats, err, otherFaces)
				}
				anna := e.clusterOf(annaNode, 0)
				e.tx(func(q *sqlcgen.Queries) error {
					_, err := NameClusterTx(ctx, q, anna, "Anna")
					return err
				})

				// A stranger's face (similarity 0.2 to Anna) is wrongly auto-assigned
				// when AutoAssign is permissive (0.1) and never rejected.
				stranger := near(0, 1, 0.2)
				frame := make([]int, ownFaces)
				frameVecs := make([]Vec, ownFaces)
				for i := range ownFaces {
					frame[i] = 1
					frameVecs[i] = stranger
				}
				strangerNode, strangerPath := e.node(".jpg", e.locID, frame)
				vecs[strangerPath] = [][]Vec{frameVecs}
				e.cfg.AutoAssign = 0.1
				if stats, err := w.Run(ctx); err != nil || stats.Done != 1 {
					t.Fatalf("auto-assign Run = (%+v, %v), want Done=1", stats, err)
				}
				before := e.appearances(strangerNode)
				if len(before) != ownFaces {
					t.Fatalf("fixture: got %d appearances, want %d: %+v", len(before), ownFaces, before)
				}
				for _, app := range before {
					if app.ClusterID.Int64 != anna || app.State != StateAssigned || app.AssignedBy.String != "auto" {
						t.Fatalf("fixture: %+v, want auto-assigned to cluster %d", before, anna)
					}
				}

				// On worker rescan, the stranger's own old auto-assigned faces must not
				// pull it back into Anna's cluster (neither assigned nor proposed).
				e.tx(func(q *sqlcgen.Queries) error {
					_, err := q.DeleteFaceScanState(ctx, strangerNode)
					return err
				})
				e.cfg.AutoAssign = 0.6
				if stats, err := w.Run(ctx); err != nil || stats.Done != 1 {
					t.Fatalf("rescan Run = (%+v, %v), want Done=1", stats, err)
				}
				e.checkSums()
				after := e.appearances(strangerNode)
				if len(after) != ownFaces {
					t.Fatalf("after worker rescan = %d appearances, want %d: %+v", len(after), ownFaces, after)
				}
				for _, app := range after {
					if app.ClusterID.Int64 == anna || app.State != StateUnnamed {
						t.Fatalf("after worker rescan = %+v, want UNNAMED in a new cluster (not %d)", after, anna)
					}
				}
			})
		}
	}
}

func (e *env) scanState(nodeID int64) sqlcgen.FaceScanState {
	e.t.Helper()
	s, err := e.db.Reader.GetFaceScanState(context.Background(), nodeID)
	if err != nil {
		e.t.Fatal(err)
	}
	return s
}

// A change of interval or cap rescans the videos, once, with the new number
// of frames; a still image is never listed for it, and a row from before the
// sampling column (empty signature) counts as differing.
func TestSamplingChangeRescansVideosOnce(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	clip, _ := e.node(".mp4", e.locID, []int{1}, []int{1})
	still, _ := e.node(".jpg", e.locID, []int{1})
	if s := e.run(); s.Done != 2 {
		t.Fatalf("first pass = %+v", s)
	}
	if st := e.scanState(clip); st.Sampling != "2:10:20" || st.Frames != 2 {
		t.Fatalf("clip state = %+v", st)
	}
	if st := e.scanState(still); st.Sampling != "2:10:20" {
		t.Fatalf("still state = %+v", st)
	}
	if s := e.run(); s.Done+s.Skipped+s.Failed != 0 {
		t.Fatalf("idle pass scanned %+v", s)
	}

	e.cfg.FrameIntervalSec = 5
	backlog := func() int64 {
		n, err := e.db.Reader.CountFaceScanBacklog(ctx, sqlcgen.CountFaceScanBacklogParams{Model: e.cfg.Model, Sampling: e.cfg.Sampling()})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := backlog(); n != 1 {
		t.Fatalf("backlog after interval change = %d, want the video", n)
	}
	if s := e.run(); s.Done != 1 {
		t.Fatalf("interval change should rescan only the video: %+v", s)
	}
	if n := backlog(); n != 0 {
		t.Fatalf("backlog after the rescan = %d", n)
	}
	if st := e.scanState(clip); st.Sampling != "2:5:20" || st.Frames != 4 {
		t.Fatalf("clip state after interval change = %+v", st)
	}
	if st := e.scanState(still); st.Sampling != "2:10:20" {
		t.Fatalf("still was rescanned: %+v", st)
	}
	if s := e.run(); s.Done+s.Skipped+s.Failed != 0 {
		t.Fatalf("video queued again after one pass: %+v", s)
	}

	e.cfg.MaxFramesPerClip = 3
	if s := e.run(); s.Done != 1 {
		t.Fatalf("cap change should rescan the video: %+v", s)
	}
	if st := e.scanState(clip); st.Sampling != "2:5:3" || st.Frames != 3 {
		t.Fatalf("clip state after cap change = %+v", st)
	}
	if s := e.run(); s.Done+s.Skipped+s.Failed != 0 {
		t.Fatalf("video queued again after one pass: %+v", s)
	}

	// A row written before the column existed has an empty signature.
	e.tx(func(q *sqlcgen.Queries) error {
		st := e.scanState(clip)
		return q.UpsertFaceScanState(ctx, sqlcgen.UpsertFaceScanStateParams{
			NodeID: clip, State: st.State, Reason: st.Reason, Attempts: st.Attempts,
			Model: st.Model, Stamp: st.Stamp, Sampling: "", Frames: st.Frames,
		})
	})
	if s := e.run(); s.Done != 1 {
		t.Fatalf("legacy row not rescanned: %+v", s)
	}
	if s := e.run(); s.Done+s.Skipped+s.Failed != 0 {
		t.Fatalf("legacy row queued again: %+v", s)
	}
}

// Until a video is rescanned its faces stay; a rescan caused by sampling
// keeps what a person decided: a face moved to a named person stays that
// person's (by user), and a "not this person" still holds.
func TestSamplingRescanKeepsUserDecisions(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	clip, _ := e.node(".mp4", e.locID, []int{1, 2, 3}, []int{1, 2, 3})
	still, _ := e.node(".jpg", e.locID, []int{3})
	e.run()
	before := e.appearances(clip)
	if len(before) != 3 {
		t.Fatalf("appearances = %+v", before)
	}
	anna := before[0].ClusterID.Int64
	cara := e.clusterOf(still, 0)
	e.tx(func(q *sqlcgen.Queries) error { _, err := NameClusterTx(ctx, q, anna, "Anna"); return err })
	e.tx(func(q *sqlcgen.Queries) error { _, err := NameClusterTx(ctx, q, cara, "Cara"); return err })
	// The person in the second face is moved to Anna by hand; the third
	// face is Cara by name, then said not to be.
	e.tx(func(q *sqlcgen.Queries) error { _, err := MoveTx(ctx, q, before[1].ID, anna); return err })
	e.tx(func(q *sqlcgen.Queries) error { _, err := RejectTx(ctx, q, before[2].ID); return err })
	e.checkSums()

	// Changing the setting alone leaves the faces as they are.
	e.cfg.FrameIntervalSec = 5
	pre := e.appearances(clip)
	if len(pre) != 3 || pre[0].ID != before[0].ID || pre[1].ID != before[1].ID || pre[2].ID != before[2].ID {
		t.Fatalf("faces changed before the rescan: %+v", pre)
	}

	if s := e.run(); s.Done != 1 {
		t.Fatalf("rescan = %+v", s)
	}
	after := e.appearances(clip)
	if len(after) != 3 {
		t.Fatalf("appearances after rescan = %+v", after)
	}
	for i, a := range after {
		if a.ID == before[i].ID {
			t.Fatalf("face %d not replaced", i)
		}
	}
	for i := 0; i < 2; i++ {
		a := after[i]
		if a.ClusterID.Int64 != anna || a.State != StateAssigned || a.AssignedBy.String != "user" {
			t.Fatalf("face %d lost the person's decision: %+v", i, a)
		}
	}
	third := after[2]
	if third.ClusterID.Int64 == cara || third.State == StateAssigned {
		t.Fatalf("rejected person came back: %+v", third)
	}
	rej, err := e.db.Reader.ListFaceRejectionsForAppearance(ctx, third.ID)
	if err != nil || len(rej) != 1 || rej[0] != cara {
		t.Fatalf("rejection not carried over: %v %v", rej, err)
	}
	if got := e.people(clip); got["Anna"] != "faces" || got["Cara"] != "" {
		t.Fatalf("people after rescan = %v", got)
	}
	if st := e.scanState(clip); st.Sampling != "2:5:20" {
		t.Fatalf("state = %+v", st)
	}
	for _, id := range []int64{anna, cara} {
		if _, err := e.db.Reader.GetFaceCluster(ctx, id); err != nil {
			t.Fatalf("named person %d removed: %v", id, err)
		}
	}
}

// A face a person assigned that the denser scan no longer finds is not kept,
// but its named person is.
func TestSamplingRescanDropsUnmatchedAssignedFace(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	clip, path := e.node(".mp4", e.locID, []int{1}, []int{1})
	e.run()
	anna := e.clusterOf(clip, 0)
	e.tx(func(q *sqlcgen.Queries) error { _, err := NameClusterTx(ctx, q, anna, "Anna"); return err })
	e.world.frames[path] = [][]int{{2}, {2}}
	e.cfg.MaxFramesPerClip = 5
	if s := e.run(); s.Done != 1 {
		t.Fatalf("rescan = %+v", s)
	}
	app := e.appearances(clip)
	if len(app) != 1 || app[0].ClusterID.Int64 == anna || app[0].AssignedBy.String == "user" {
		t.Fatalf("unmatched face kept or misassigned: %+v", app)
	}
	if _, err := e.db.Reader.GetFaceCluster(ctx, anna); err != nil {
		t.Fatalf("named person removed: %v", err)
	}
}
