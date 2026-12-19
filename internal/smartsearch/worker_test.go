package smartsearch

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/faces"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/quality"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
)

// fakeEngine is an httptest immich-machine-learning that answers CLIP
// requests with a fixed vector per kind: 4 dims, or 6 for the multilingual
// XLM-Roberta model (its real vectors are 640, not 512); down makes it
// answer 503.
type fakeEngine struct {
	srv    *httptest.Server
	down   atomic.Bool
	images atomic.Int64
	mu     sync.Mutex
	models []string
}

func newFakeEngine(t *testing.T) *fakeEngine {
	t.Helper()
	f := &fakeEngine{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.down.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		if r.URL.Path == "/ping" {
			_, _ = io.WriteString(w, "pong")
			return
		}
		if err := r.ParseMultipartForm(1 << 22); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var entries map[string]map[string]map[string]string
		if err := json.Unmarshal([]byte(r.FormValue("entries")), &entries); err != nil {
			http.Error(w, "bad", http.StatusUnprocessableEntity)
			return
		}
		vec, pad := "[0.0,1.0,0.0,0.0", "]"
		for _, part := range entries["clip"] {
			if part["modelName"] == "XLM-Roberta-Large-Vit-B-16Plus" {
				pad = ",0.0,0.0]"
			}
		}
		if v, ok := entries["clip"]["visual"]; ok {
			f.images.Add(1)
			f.mu.Lock()
			f.models = append(f.models, v["modelName"])
			f.mu.Unlock()
			vec = "[1.0,0.0,0.0,0.0"
		}
		vec += pad
		_, _ = fmt.Fprintf(w, `{"clip":%q}`, vec)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

type env struct {
	t      *testing.T
	db     *db.DB
	root   string
	locID  int64
	expID  int64
	cfg    Config
	cfgMu  sync.Mutex
	engine *fakeEngine
	idx    *Index
	n      int
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "smart.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	root, _ := filepath.EvalSymlinks(t.TempDir())
	e := &env{t: t, db: database, root: root, engine: newFakeEngine(t), idx: NewIndex()}
	e.cfg = Config{Enabled: true, MLURL: e.engine.srv.URL, Model: "ViT-B-32__openai", MinScore: 0.18, MaxResults: 2000, FrameIntervalSec: 10, MaxFramesPerClip: 8}
	e.tx(func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "archive", RootPath: filepath.Join(root, "archive"), Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		exp, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "exports", RootPath: filepath.Join(root, "exports"), Tier: "TIER2_EXPORTS"})
		e.locID, e.expID = loc.ID, exp.ID
		return err
	})
	return e
}

func (e *env) config() Config {
	e.cfgMu.Lock()
	defer e.cfgMu.Unlock()
	return e.cfg
}

func (e *env) setModel(m string) {
	e.cfgMu.Lock()
	defer e.cfgMu.Unlock()
	e.cfg.Model = m
}

func (e *env) tx(fn func(q *sqlcgen.Queries) error) {
	e.t.Helper()
	if err := e.db.InTx(context.Background(), fn); err != nil {
		e.t.Fatal(err)
	}
}

// node registers path (which must exist) as a media node.
func (e *env) node(path string, loc int64) int64 {
	e.t.Helper()
	e.n++
	var id int64
	e.tx(func(q *sqlcgen.Queries) error {
		n, err := q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid: fmt.Sprintf("n-%d", e.n), StorageLocationID: loc, FilePath: path,
			FileName: filepath.Base(path), FileExt: filepath.Ext(path), SizeBytes: 100, MtimeUnix: 1000,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
		})
		id = n.ID
		return err
	})
	return id
}

func (e *env) worker() *Worker {
	prober := probe.New()
	guard := storage.NewGuard([]storage.Location{
		{ID: e.locID, Name: "archive", RootPath: filepath.Join(e.root, "archive"), Tier: "TIER3_MASTER_ARCHIVE"},
		{ID: e.expID, Name: "exports", RootPath: filepath.Join(e.root, "exports"), Tier: "TIER2_EXPORTS"},
	})
	cache := thumbs.New(e.t.TempDir(), guard, prober, 0)
	return NewWorker(e.db, guard, prober, cache, e.idx, e.config, 1, nil)
}

func (e *env) states() map[int64]sqlcgen.ClipScanState {
	e.t.Helper()
	rows, err := e.db.Reader.ListClipScanStatesForTest(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	out := map[int64]sqlcgen.ClipScanState{}
	for _, r := range rows {
		out[r.NodeID] = r
	}
	return out
}

func writePNG(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 64, 48))
	for y := 0; y < 48; y++ {
		for x := 0; x < 64; x++ {
			img.Set(x, y, color.RGBA{uint8(x * 4), uint8(y * 5), 90, 255})
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

func makeClip(t *testing.T, path string, seconds int) {
	t.Helper()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(ffmpeg, "-v", "error", "-y", "-f", "lavfi", "-i", fmt.Sprintf("testsrc=size=320x180:rate=5:duration=%d", seconds),
		"-pix_fmt", "yuv420p", "-c:v", "libx264", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("make clip: %v %s", err, out)
	}
}

func TestWorkerScansMastersAndExportsSkipsProxies(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	master := filepath.Join(e.root, "archive", "a.mp4")
	proxy := filepath.Join(e.root, "archive", "a_proxy.mp4")
	export := filepath.Join(e.root, "exports", "still.png")
	makeClip(t, master, 25)
	makeClip(t, proxy, 2)
	writePNG(t, export)
	masterID, proxyID, exportID := e.node(master, e.locID), e.node(proxy, e.locID), e.node(export, e.expID)
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: masterID, TargetNodeID: proxyID, RelationshipType: "PROXY_OF",
			Confidence: 0.95, Tier: 2, Resolver: "filename_stem", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	})
	w := e.worker()

	// Engine down: nothing written, the error says so.
	e.engine.down.Store(true)
	if _, err := w.Run(ctx); err == nil {
		t.Fatal("run with the engine down succeeded")
	}
	if st := e.states(); len(st) != 0 {
		t.Fatalf("engine down wrote %v", st)
	}
	e.engine.down.Store(false)

	s, err := w.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if s.Done != 2 {
		t.Fatalf("stats %+v, want master and export", s)
	}
	st := e.states()
	if st[masterID].State != "DONE" || st[exportID].State != "DONE" {
		t.Fatalf("states %v", st)
	}
	if _, ok := st[proxyID]; ok {
		t.Fatal("proxy scanned")
	}
	// 25 s at one frame per 10 s: two frames from the master, one still.
	if st[masterID].Frames != 2 || st[exportID].Frames != 1 {
		t.Fatalf("frames master %d export %d", st[masterID].Frames, st[exportID].Frames)
	}
	if e.idx.Len() != 2 || e.idx.Model() != "ViT-B-32__openai" {
		t.Fatalf("index len %d model %q", e.idx.Len(), e.idx.Model())
	}
	// The proxy is found through its master.
	got, err := e.idx.Search(Query{Model: "ViT-B-32__openai", Vec: []float32{1, 0, 0, 0}, IDs: []int64{proxyID}, Masters: map[int64][]int64{proxyID: {masterID}}})
	if err != nil || len(got) != 1 || got[0].Score < 0.99 {
		t.Fatalf("proxy search = %v %v", got, err)
	}

	// Nothing left: a second pass does no work.
	before := e.engine.images.Load()
	if s, err := w.Run(ctx); err != nil || s.Done != 0 || e.engine.images.Load() != before {
		t.Fatalf("second pass %+v %v", s, err)
	}

	// A fresh index (restart) loads the stored vectors.
	fresh := NewIndex()
	w2 := NewWorker(e.db, nil, nil, nil, fresh, e.config, 1, nil)
	if err := w2.LoadIndex(ctx, "ViT-B-32__openai"); err != nil || fresh.Len() != 2 {
		t.Fatalf("reload: %v len %d", err, fresh.Len())
	}

	// A model change drops the old vectors and rescans everything.
	e.setModel("ViT-L-14__openai")
	s, err = w.Run(ctx)
	if err != nil || s.Done != 2 {
		t.Fatalf("rescan %+v %v", s, err)
	}
	if e.idx.Model() != "ViT-L-14__openai" || e.idx.Len() != 2 {
		t.Fatalf("index after model change: %q %d", e.idx.Model(), e.idx.Len())
	}
	e.engine.mu.Lock()
	last := e.engine.models[len(e.engine.models)-1]
	e.engine.mu.Unlock()
	if last != "ViT-L-14__openai" {
		t.Fatalf("encoded with %q", last)
	}
	rows, err := e.db.Reader.ListClipFrames(ctx, "ViT-B-32__openai")
	if err != nil || len(rows) != 0 {
		t.Fatalf("old model frames left: %d %v", len(rows), err)
	}
}

// TestWorkerModelSwitchChangesDimension switches from the default model to
// the multilingual one, whose vectors are longer: the worker drops the old
// model's vectors from the index, re-embeds everything at the new
// dimension, and a query is answered only under the new model.
func TestWorkerModelSwitchChangesDimension(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	still := filepath.Join(e.root, "exports", "still.png")
	writePNG(t, still)
	id := e.node(still, e.expID)
	w := e.worker()
	if s, err := w.Run(ctx); err != nil || s.Done != 1 {
		t.Fatalf("first pass %+v %v", s, err)
	}
	if e.idx.Model() != DefaultModel || e.idx.Len() != 1 {
		t.Fatalf("index %q len %d", e.idx.Model(), e.idx.Len())
	}

	const multi = "XLM-Roberta-Large-Vit-B-16Plus"
	e.setModel(multi)
	if s, err := w.Run(ctx); err != nil || s.Done != 1 {
		t.Fatalf("rescan %+v %v", s, err)
	}
	if e.idx.Model() != multi || e.idx.Len() != 1 {
		t.Fatalf("index after switch: %q len %d", e.idx.Model(), e.idx.Len())
	}
	// The index now holds 6-dim vectors: a 4-dim query is refused.
	if _, err := e.idx.Search(Query{Model: multi, Vec: []float32{0, 1, 0, 0}}); !errors.Is(err, ErrDimension) {
		t.Fatalf("old-dimension query = %v", err)
	}
	searcher := NewSearcher(e.idx, e.config, NewEncoder)
	q, err := searcher.EncodeText(ctx, e.config(), "Sonnenuntergang am Strand")
	if err != nil || len(q) != 6 {
		t.Fatalf("query %v %v", q, err)
	}
	got, err := e.idx.Search(Query{Model: multi, Vec: q, MinScore: -1})
	if err != nil || len(got) != 1 || got[0].NodeID != id {
		t.Fatalf("search = %v %v", got, err)
	}
	if _, err := e.idx.Search(Query{Model: DefaultModel, Vec: []float32{0, 1, 0, 0}}); !errors.Is(err, ErrModel) {
		t.Fatalf("old-model query = %v", err)
	}
	if rows, err := e.db.Reader.ListClipFrames(ctx, DefaultModel); err != nil || len(rows) != 0 {
		t.Fatalf("old model frames left: %d %v", len(rows), err)
	}
}

func TestWorkerFailedIsRetriedThenStops(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	// A file the guard refuses to open (outside every storage location):
	// FAILED, retried until the third attempt, then left alone.
	stray := filepath.Join(e.root, "elsewhere", "stray.png")
	writePNG(t, stray)
	id := e.node(stray, e.locID)
	w := e.worker()
	for i := 1; i <= 4; i++ {
		if _, err := w.Run(ctx); err != nil {
			t.Fatal(err)
		}
		st := e.states()[id]
		want := int64(i)
		if want > 3 {
			want = 3
		}
		if st.State != "FAILED" || st.Attempts != want {
			t.Fatalf("pass %d: state %s attempts %d, want FAILED %d", i, st.State, st.Attempts, want)
		}
	}
	if e.idx.Len() != 0 {
		t.Fatal("failed node indexed")
	}
}

func TestWorkerShutdownJoin(t *testing.T) {
	e := newEnv(t)
	export := filepath.Join(e.root, "exports", "still.png")
	writePNG(t, export)
	e.node(export, e.expID)
	w := e.worker()
	ctx, cancel := context.WithCancel(context.Background())
	w.Start(ctx, time.Hour)
	deadline := time.Now().Add(10 * time.Second)
	for e.idx.Len() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if e.idx.Len() != 1 {
		t.Fatal("first pass did not index the still")
	}
	cancel()
	done := make(chan struct{})
	go func() { w.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Wait did not return after cancel")
	}
	// Start after shutdown began starts nothing.
	w3 := e.worker()
	w3.Start(ctx, time.Hour)
	w3.Wait()
}

// TestWorkerIndexedHook: the WithIndexed callback runs once per node whose
// fresh vectors reached the index (CLIP lineage proposals hang off it), and
// not for a node already current.
func TestWorkerIndexedHook(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	export := filepath.Join(e.root, "exports", "still.png")
	writePNG(t, export)
	exportID := e.node(export, e.expID)
	prober := probe.New()
	guard := storage.NewGuard([]storage.Location{
		{ID: e.expID, Name: "exports", RootPath: filepath.Join(e.root, "exports"), Tier: "TIER2_EXPORTS"},
	})
	var got []int64
	w := NewWorker(e.db, guard, prober, thumbs.New(t.TempDir(), guard, prober, 0), e.idx, e.config, 1, nil,
		WithIndexed(func(_ context.Context, id int64) {
			if !e.idx.Has(id) {
				t.Errorf("hook ran for node %d before it was indexed", id)
			}
			got = append(got, id)
		}))
	if _, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != exportID {
		t.Fatalf("hook calls = %v, want [%d]", got, exportID)
	}
	if _, err := w.Run(ctx); err != nil || len(got) != 1 {
		t.Fatalf("second pass: calls %v, err %v", got, err)
	}
}

type failingEncoder struct {
	calls atomic.Int64
	err   error
}

func (f *failingEncoder) Ping(context.Context) error { return nil }
func (f *failingEncoder) EncodeImage(context.Context, []byte) ([]float32, error) {
	f.calls.Add(1)
	return nil, f.err
}
func (f *failingEncoder) EncodeText(context.Context, string) ([]float32, error) {
	return nil, f.err
}

func TestFingerprintRequeuesOnURLChangeAndRestart(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p := filepath.Join(e.root, "archive", "still.png")
	writePNG(t, p)
	id := e.node(p, e.locID)

	// Disabled worker writes nothing.
	e.cfgMu.Lock()
	e.cfg.Enabled = false
	e.cfgMu.Unlock()
	w := e.worker()
	if _, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Reader.GetWorkerFingerprint(ctx, db.WorkerSmartSearch); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("disabled worker GetWorkerFingerprint err = %v, want sql.ErrNoRows", err)
	}

	// Enable with a failing encoder and hit MaxAttempts.
	e.cfgMu.Lock()
	e.cfg.Enabled = true
	e.cfg.MLURL = "http://wrong-ml.invalid:3003"
	e.cfgMu.Unlock()
	failEnc := &failingEncoder{err: errors.New("http 401 unauthorized")}
	prober := probe.New()
	guard := storage.NewGuard([]storage.Location{
		{ID: e.locID, Name: "archive", RootPath: filepath.Join(e.root, "archive"), Tier: "TIER3_MASTER_ARCHIVE"},
	})
	cache := thumbs.New(t.TempDir(), guard, prober, 0)
	wFail := NewWorker(e.db, guard, prober, cache, e.idx, e.config, 1, nil,
		WithEncoder(func(Config) Encoder { return failEnc }))
	for range 3 {
		stats, err := wFail.Run(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if stats.Failed != 1 {
			t.Fatalf("stats.Failed = %d, want 1", stats.Failed)
		}
	}

	// Unchanged config on a fresh Worker (restart) re-queues nothing.
	failEnc.calls.Store(0)
	wRestart := NewWorker(e.db, guard, prober, cache, e.idx, e.config, 1, nil,
		WithEncoder(func(Config) Encoder { return failEnc }))
	if stats, err := wRestart.Run(ctx); err != nil {
		t.Fatal(err)
	} else if stats.Done != 0 || stats.Failed != 0 || failEnc.calls.Load() != 0 {
		t.Fatalf("restart with unchanged config ran engine: stats=%+v calls=%d", stats, failEnc.calls.Load())
	}

	// Change MLURL to the working fakeEngine: Run re-queues and indexes the node.
	e.cfgMu.Lock()
	e.cfg.MLURL = e.engine.srv.URL
	e.cfgMu.Unlock()
	wFixed := e.worker()
	stats, err := wFixed.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Done != 1 {
		t.Fatalf("stats.Done = %d after URL change, want 1", stats.Done)
	}
	if st := e.states()[id]; st.State != "DONE" {
		t.Fatalf("state = %q, want DONE", st.State)
	}
}

func TestEmbedVersionReembedsStaleNodes(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	stalePath := filepath.Join(e.root, "archive", "stale.png")
	currentPath := filepath.Join(e.root, "archive", "current.png")
	failedPath := filepath.Join(e.root, "archive", "failed.png")
	for _, p := range []string{stalePath, currentPath, failedPath} {
		writePNG(t, p)
	}
	staleID := e.node(stalePath, e.locID)
	currentID := e.node(currentPath, e.locID)
	failedID := e.node(failedPath, e.locID)

	oldVec := []float32{0, 0, 1, 0}
	e.tx(func(q *sqlcgen.Queries) error {
		// staleID: DONE for current model & stamp, but stale version '' and old vector.
		if err := q.InsertClipFrame(ctx, sqlcgen.InsertClipFrameParams{
			NodeID: staleID, FrameMs: 0, Embedding: EncodeVec(oldVec), Model: e.cfg.Model,
		}); err != nil {
			return err
		}
		if err := q.UpsertClipScanState(ctx, sqlcgen.UpsertClipScanStateParams{
			NodeID: staleID, State: "DONE", Attempts: 0, Model: e.cfg.Model, Stamp: "1000:100", Version: "", Frames: 1,
		}); err != nil {
			return err
		}
		if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: staleID, Source: "internal", Key: "quality:version", Value: quality.Version,
		}); err != nil {
			return err
		}
		// currentID: DONE with current version, model, stamp, and quality:version.
		if err := q.UpsertClipScanState(ctx, sqlcgen.UpsertClipScanStateParams{
			NodeID: currentID, State: "DONE", Attempts: 0, Model: e.cfg.Model, Stamp: "1000:100", Version: EmbedVersion, Frames: 1,
		}); err != nil {
			return err
		}
		if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: currentID, Source: "internal", Key: "quality:version", Value: quality.Version,
		}); err != nil {
			return err
		}
		// failedID: FAILED at max attempts (3) for an old version '0', with current quality:version.
		if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: failedID, Source: "internal", Key: "quality:version", Value: quality.Version,
		}); err != nil {
			return err
		}
		return q.UpsertClipScanState(ctx, sqlcgen.UpsertClipScanStateParams{
			NodeID: failedID, State: "FAILED", Reason: "old error", Attempts: 3, Model: e.cfg.Model, Stamp: "1000:100", Version: "0", Frames: 0,
		})
	})

	// CountClipScanBacklog counts staleID and failedID, but not currentID.
	backlog, err := e.db.Reader.CountClipScanBacklog(ctx, sqlcgen.CountClipScanBacklogParams{
		Model: e.cfg.Model, Version: EmbedVersion, QualityVersion: quality.Version,
	})
	if err != nil {
		t.Fatal(err)
	}
	if backlog != 2 {
		t.Fatalf("backlog before re-embed = %d, want 2", backlog)
	}

	// If re-embedding fails (does not complete), old vectors still serve search.
	failEnc := &failingEncoder{err: errors.New("transient error")}
	prober := probe.New()
	guard := storage.NewGuard([]storage.Location{
		{ID: e.locID, Name: "archive", RootPath: filepath.Join(e.root, "archive"), Tier: "TIER3_MASTER_ARCHIVE"},
	})
	cache := thumbs.New(t.TempDir(), guard, prober, 0)
	wFail := NewWorker(e.db, guard, prober, cache, e.idx, e.config, 1, nil,
		WithEncoder(func(Config) Encoder { return failEnc }))
	if _, err := wFail.Run(ctx); err != nil {
		t.Fatal(err)
	}
	matches, err := e.idx.Search(Query{Model: e.cfg.Model, Vec: oldVec, MinScore: 0.9, Max: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 || matches[0].NodeID != staleID {
		t.Fatalf("matches during incomplete re-embed = %+v, want staleID (%d)", matches, staleID)
	}
	// Failed attempt counter reset to 1 (not 4) because version changed.
	if st := e.states()[failedID]; st.Attempts != 1 || st.Version != EmbedVersion {
		t.Fatalf("failedID after retry = %+v, want attempts=1 version=%q", st, EmbedVersion)
	}

	// Now run with the working fakeEngine: staleID and failedID are embedded; currentID is untouched.
	e.engine.images.Store(0)
	w := e.worker()
	stats, err := w.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Done != 2 {
		t.Fatalf("stats.Done = %d, want 2 (stale + failed)", stats.Done)
	}
	if calls := e.engine.images.Load(); calls != 2 {
		t.Fatalf("encoder calls = %d, want 2 (currentID must not be re-embedded)", calls)
	}
	st := e.states()
	if st[staleID].Version != EmbedVersion || st[staleID].State != "DONE" {
		t.Fatalf("staleID state = %+v, want DONE with version %q", st[staleID], EmbedVersion)
	}
	if st[failedID].Version != EmbedVersion || st[failedID].State != "DONE" || st[failedID].Attempts != 0 {
		t.Fatalf("failedID state = %+v, want DONE with version %q and attempts=0", st[failedID], EmbedVersion)
	}

	// Backlog is now 0, and old vector is replaced by the new vector ([1,0,0,0]).
	backlog, err = e.db.Reader.CountClipScanBacklog(ctx, sqlcgen.CountClipScanBacklogParams{
		Model: e.cfg.Model, Version: EmbedVersion, QualityVersion: quality.Version,
	})
	if err != nil {
		t.Fatal(err)
	}
	if backlog != 0 {
		t.Fatalf("backlog after re-embed = %d, want 0", backlog)
	}
	oldMatches, err := e.idx.Search(Query{Model: e.cfg.Model, Vec: oldVec, MinScore: 0.9, Max: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(oldMatches) != 0 {
		t.Fatalf("old vector still matched after re-embed: %+v", oldMatches)
	}
	newMatches, err := e.idx.Search(Query{Model: e.cfg.Model, Vec: []float32{1, 0, 0, 0}, MinScore: 0.9, Max: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(newMatches) != 2 {
		t.Fatalf("new vector matches = %+v, want 2 nodes", newMatches)
	}
}

// TestSamplingChangeReembedsVideosOnly changes the frame interval after a
// video and a still were embedded: only the video is listed again, it keeps
// answering searches from its old vectors until the pass replaces them, it
// ends up with the new number of frames, and it is not listed a second time.
func TestSamplingChangeReembedsVideosOnly(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	video := filepath.Join(e.root, "archive", "long.mp4")
	still := filepath.Join(e.root, "archive", "still.png")
	if err := os.MkdirAll(filepath.Dir(video), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(video, []byte("not decoded: the frame source is fake"), 0o644); err != nil {
		t.Fatal(err)
	}
	writePNG(t, still)
	videoID, stillID := e.node(video, e.locID), e.node(still, e.locID)
	w := e.worker()
	w.frames = &countingFrames{} // 25 s clip

	oldFrames := len(faces.PlanTimestamps(25, e.cfg.FrameIntervalSec, e.cfg.MaxFramesPerClip))
	if s, err := w.Run(ctx); err != nil || s.Done != 2 {
		t.Fatalf("first pass %+v %v", s, err)
	}
	st := e.states()
	if st[videoID].Frames != int64(oldFrames) || st[videoID].Sampling != e.cfg.Sampling() || st[stillID].Frames != 1 {
		t.Fatalf("states after first pass: %+v", st)
	}
	candidates := func() []int64 {
		t.Helper()
		cfg := e.config()
		rows, err := e.db.Reader.ListClipScanCandidates(ctx, sqlcgen.ListClipScanCandidatesParams{
			Model: cfg.Model, Version: EmbedVersion, Sampling: cfg.Sampling(), QualityVersion: quality.Version, Lim: 100,
		})
		if err != nil {
			t.Fatal(err)
		}
		var ids []int64
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		return ids
	}
	if got := candidates(); len(got) != 0 {
		t.Fatalf("candidates after a clean pass = %v", got)
	}

	e.cfgMu.Lock()
	e.cfg.FrameIntervalSec = 5
	e.cfgMu.Unlock()
	newFrames := len(faces.PlanTimestamps(25, 5, e.cfg.MaxFramesPerClip))
	if newFrames <= oldFrames {
		t.Fatalf("test needs a denser sampling: %d -> %d", oldFrames, newFrames)
	}
	if got := candidates(); len(got) != 1 || got[0] != videoID {
		t.Fatalf("candidates after the interval change = %v, want only the video %d", got, videoID)
	}
	backlog, err := e.db.Reader.CountClipScanBacklog(ctx, sqlcgen.CountClipScanBacklogParams{
		Model: e.cfg.Model, Version: EmbedVersion, Sampling: e.cfg.Sampling(), QualityVersion: quality.Version,
	})
	if err != nil || backlog != 1 {
		t.Fatalf("backlog = %d, %v; want 1", backlog, err)
	}

	// Engine down: nothing is replaced and the old vectors still answer.
	e.engine.down.Store(true)
	if _, err := w.Run(ctx); err == nil {
		t.Fatal("run with the engine down succeeded")
	}
	e.engine.down.Store(false)
	q := Query{Model: e.cfg.Model, Vec: []float32{1, 0, 0, 0}, MinScore: 0.9, Max: 10}
	if got, err := e.idx.Search(q); err != nil || len(got) != 2 {
		t.Fatalf("search during re-embedding = %v, %v; want both assets", got, err)
	}
	if rows, err := e.db.Reader.ListClipFrames(ctx, e.cfg.Model); err != nil || len(rows) != oldFrames+1 {
		t.Fatalf("stored frames before re-embedding = %d, %v; want %d", len(rows), err, oldFrames+1)
	}

	before := e.engine.images.Load()
	s, err := w.Run(ctx)
	if err != nil || s.Done != 1 {
		t.Fatalf("re-embed pass %+v %v", s, err)
	}
	if n := e.engine.images.Load() - before; n != int64(newFrames) {
		t.Fatalf("encoder calls = %d, want %d (the still must not be re-embedded)", n, newFrames)
	}
	st = e.states()
	if st[videoID].Frames != int64(newFrames) || st[videoID].Sampling != "5:8" || st[stillID].Sampling != "10:8" {
		t.Fatalf("states after re-embedding: video %+v still %+v", st[videoID], st[stillID])
	}
	if rows, err := e.db.Reader.ListClipFrames(ctx, e.cfg.Model); err != nil || len(rows) != newFrames+1 {
		t.Fatalf("stored frames after re-embedding = %d, %v; want %d", len(rows), err, newFrames+1)
	}
	if got := candidates(); len(got) != 0 {
		t.Fatalf("candidates after re-embedding = %v", got)
	}
	if s, err := w.Run(ctx); err != nil || s.Done != 0 {
		t.Fatalf("pass after re-embedding %+v %v; want no work", s, err)
	}
}
