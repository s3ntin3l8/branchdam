package ocr

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/faces"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
)

// fakeRecognizer answers every frame with the same lines and records how it
// was built, so a test can prove a changed ocr.url is used by the next
// pass.
type fakeRecognizer struct {
	mu            sync.Mutex
	down          bool
	recognizeDown bool
	err           error
	lines         []Line
	calls         int
	usedURL       string
	recognize     int
}

func (f *fakeRecognizer) Ping(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	// recognizeDown is an outage that starts mid-pass: the health check
	// fails too once a recognition call has failed.
	if f.down || (f.recognizeDown && f.recognize > 0) {
		return fmt.Errorf("ping: %w", ErrUnavailable)
	}
	return nil
}

func (f *fakeRecognizer) Recognize(_ context.Context, _ []byte) ([]Line, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recognize++
	if f.down || f.recognizeDown {
		return nil, fmt.Errorf("engine: %w", ErrUnavailable)
	}
	if f.err != nil {
		return nil, f.err
	}
	return append([]Line(nil), f.lines...), nil
}

// fakeFrames serves a valid JPEG for every requested video frame and a
// 1x1 still for images, recording the video timestamps it was asked for.
type fakeFrames struct {
	mu         sync.Mutex
	durations  map[string]float64
	videoTimes []float64
	hasFFmpeg  bool
	jpeg       []byte
}

func (f *fakeFrames) Duration(_ context.Context, path string) float64 { return f.durations[path] }

func (f *fakeFrames) VideoFrame(_ context.Context, path string, sec float64, _ int) ([]byte, error) {
	f.mu.Lock()
	f.videoTimes = append(f.videoTimes, sec)
	f.mu.Unlock()
	if _, ok := f.durations[path]; !ok {
		return nil, nil
	}
	return f.jpeg, nil
}

func (f *fakeFrames) Still(context.Context, string, int) (thumbs.Still, error) {
	return thumbs.Still{Image: image.NewRGBA(image.Rect(0, 0, 4, 4))}, nil
}

func (f *fakeFrames) HasFFmpeg() bool { return f.hasFFmpeg }

// unsupportedStill mimics a RAW file the thumbnail decoder cannot read.
type unsupportedStill struct{ *fakeFrames }

func (unsupportedStill) Still(context.Context, string, int) (thumbs.Still, error) {
	return thumbs.Still{}, thumbs.ErrUnsupported
}

type ocrEnv struct {
	t       *testing.T
	db      *db.DB
	root    string
	locID   int64
	cfg     Config
	cfgMu   sync.Mutex
	frames  *fakeFrames
	engine  *fakeRecognizer
	factory []string
	notify  int
	n       int
}

func newOcrEnv(t *testing.T) *ocrEnv {
	t.Helper()
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "ocr.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	root, _ := filepath.EvalSymlinks(t.TempDir())

	src := image.NewRGBA(image.Rect(0, 0, 8, 8))
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, src, nil); err != nil {
		t.Fatal(err)
	}

	e := &ocrEnv{
		t: t, db: database, root: root,
		frames: &fakeFrames{durations: map[string]float64{}, hasFFmpeg: true, jpeg: buf.Bytes()},
		engine: &fakeRecognizer{lines: []Line{
			{Text: "SZENE 12 TAKE 3", Confidence: 0.92},
			{Text: "AUSSENAUFNAHME HAFEN", Confidence: 0.30},
		}},
	}
	e.cfg = Config{Enabled: true, URL: "http://ocr.invalid:8080", MinConfidencePercent: 60, MaxFramesPerClip: 20}
	e.tx(func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "archive", RootPath: filepath.Join(root, "archive"), Tier: "TIER3_MASTER_ARCHIVE",
		})
		e.locID = loc.ID
		return err
	})
	return e
}

func (e *ocrEnv) config() Config {
	e.cfgMu.Lock()
	defer e.cfgMu.Unlock()
	return e.cfg
}

func (e *ocrEnv) setConfig(fn func(*Config)) {
	e.cfgMu.Lock()
	defer e.cfgMu.Unlock()
	fn(&e.cfg)
}

func (e *ocrEnv) tx(fn func(q *sqlcgen.Queries) error) {
	e.t.Helper()
	if err := e.db.InTx(context.Background(), fn); err != nil {
		e.t.Fatal(err)
	}
}

// node registers a live media node at path and gives its video a duration.
func (e *ocrEnv) node(path string, duration float64) int64 {
	e.t.Helper()
	e.n++
	var id int64
	e.tx(func(q *sqlcgen.Queries) error {
		n, err := q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid: fmt.Sprintf("n-%d", e.n), StorageLocationID: e.locID, FilePath: path,
			FileName: filepath.Base(path), FileExt: filepath.Ext(path), SizeBytes: 100, MtimeUnix: 1000,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
		})
		id = n.ID
		return err
	})
	if duration > 0 {
		e.frames.durations[path] = duration
	}
	return id
}

func (e *ocrEnv) write(path string) {
	e.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("media"), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func (e *ocrEnv) worker(fs faces.FrameSource, opts ...Option) *Worker {
	guard := storage.NewGuard([]storage.Location{
		{ID: e.locID, Name: "archive", RootPath: filepath.Join(e.root, "archive"), Tier: "TIER3_MASTER_ARCHIVE"},
	})
	opts = append(opts,
		WithRecognizer(func(c Config) Recognizer {
			e.factory = append(e.factory, c.URL)
			e.engine.mu.Lock()
			e.engine.usedURL = c.URL
			e.engine.mu.Unlock()
			return e.engine
		}),
		WithNotify(func() { e.notify++ }))
	return NewWorker(e.db, guard, fs, e.config, 1, nil, opts...)
}

func (e *ocrEnv) scans() map[int64]sqlcgen.OcrScan {
	e.t.Helper()
	rows, err := e.db.Reader.ListOcrScansForTest(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	out := map[int64]sqlcgen.OcrScan{}
	for _, r := range rows {
		out[r.NodeID] = r
	}
	return out
}

func (e *ocrEnv) lines(id int64) []sqlcgen.ListOcrLinesRow {
	e.t.Helper()
	rows, err := e.db.Reader.ListOcrLines(context.Background(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	return rows
}

func TestWorkerStoresLinesRespectingThreshold(t *testing.T) {
	e := newOcrEnv(t)
	ctx := context.Background()
	clip := filepath.Join(e.root, "archive", "slate.mp4")
	e.write(clip)
	// A very short clip samples one opening frame, so the assertions below
	// are about one recognised frame rather than five.
	id := e.node(clip, 0.4)

	s, err := e.worker(e.frames).Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if s.Done != 1 {
		t.Fatalf("stats %+v", s)
	}
	sc := e.scans()[id]
	if sc.State != "DONE" || sc.Stamp != "1000:100" {
		t.Fatalf("scan row %+v", sc)
	}
	lines := e.lines(id)
	// The 0.30 line is below the 60% threshold; only the 0.92 line is stored.
	if len(lines) != 1 || lines[0].Text != "SZENE 12 TAKE 3" || lines[0].Confidence != 0.92 {
		t.Fatalf("lines %+v", lines)
	}
	if lines[0].FrameMs != 0 {
		t.Errorf("frame_ms = %d, want the opening frame 0", lines[0].FrameMs)
	}
	hits, err := e.db.Reader.ListOcrFTSHits(ctx, `"SZENE"*`)
	if err != nil || len(hits) != 1 || hits[0].NodeID != id {
		t.Fatalf("FTS hits = %+v %v", hits, err)
	}
	if e.notify == 0 {
		t.Error("no SSE notify after an OCR scan")
	}

	// The slate proposes Scene/Take under the low-precedence source.
	meta, err := e.db.Reader.ListNodeMetadata(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, row := range meta {
		got[row.Source+"|"+row.Key] = row.Value
	}
	if got["ocr_evidence|XMP:Scene"] != "12" || got["ocr_evidence|XMP:TakeNumber"] != "3" {
		t.Fatalf("slate metadata = %v", got)
	}
}

func TestWorkerSamplesFirstFiveSecondsThenEveryThirty(t *testing.T) {
	e := newOcrEnv(t)
	clip := filepath.Join(e.root, "archive", "long.mp4")
	e.write(clip)
	e.node(clip, 70)

	if _, err := e.worker(e.frames).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := []float64{0.5, 1.5, 2.5, 3.5, 4.5, 30, 60}
	e.frames.mu.Lock()
	got := append([]float64(nil), e.frames.videoTimes...)
	e.frames.mu.Unlock()
	if len(got) != len(want) {
		t.Fatalf("sampled %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("sampled %v, want %v", got, want)
		}
	}
}

func TestWorkerRunsOnAStillImage(t *testing.T) {
	e := newOcrEnv(t)
	img := filepath.Join(e.root, "archive", "title.jpg")
	e.write(img)
	id := e.node(img, 0)

	if s, err := e.worker(e.frames).Run(context.Background()); err != nil || s.Done != 1 {
		t.Fatalf("stats %+v %v", s, err)
	}
	lines := e.lines(id)
	if len(lines) != 1 || lines[0].FrameMs != 0 {
		t.Fatalf("still lines %+v", lines)
	}
}

func TestWorkerPagesThroughCandidatesInBatches(t *testing.T) {
	e := newOcrEnv(t)
	ctx := context.Background()
	ids := make([]int64, 0, 3)
	for _, name := range []string{"a.jpg", "b.jpg", "c.jpg"} {
		img := filepath.Join(e.root, "archive", name)
		e.write(img)
		ids = append(ids, e.node(img, 0))
	}

	// A batch of two forces the second page of one candidate.
	s, err := e.worker(e.frames, WithBatchSize(2)).Run(ctx)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if s.Done != len(ids) {
		t.Fatalf("stats %+v, want %d done", s, len(ids))
	}
	scans := e.scans()
	for _, id := range ids {
		if scans[id].State != "DONE" {
			t.Fatalf("node %d scan %+v", id, scans[id])
		}
		if len(e.lines(id)) != 1 {
			t.Fatalf("node %d lines %+v", id, e.lines(id))
		}
	}
	e.engine.mu.Lock()
	recognized := e.engine.recognize
	e.engine.mu.Unlock()
	if recognized != len(ids) {
		t.Fatalf("recognized %d frames, want %d", recognized, len(ids))
	}
}

func TestWorkerWritesNothingWhenEngineIsDown(t *testing.T) {
	e := newOcrEnv(t)
	clip := filepath.Join(e.root, "archive", "slate.mp4")
	e.write(clip)
	id := e.node(clip, 8)
	e.engine.mu.Lock()
	e.engine.down = true
	e.engine.mu.Unlock()

	if _, err := e.worker(e.frames).Run(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	if len(e.scans()) != 0 {
		t.Fatal("an unreachable engine wrote a scan row")
	}
	if len(e.lines(id)) != 0 {
		t.Fatal("an unreachable engine wrote lines")
	}

	// An outage that starts mid-pass (the recognition call fails, then the
	// health check does too) must also leave every line and scan row
	// unwritten.
	e.engine.mu.Lock()
	e.engine.down = false
	e.engine.recognizeDown = true
	e.engine.mu.Unlock()
	if _, err := e.worker(e.frames).Run(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("mid-pass err = %v, want ErrUnavailable", err)
	}
	if len(e.scans()) != 0 || len(e.lines(id)) != 0 {
		t.Fatal("a recognition failure wrote rows")
	}
}

func TestWorkerRecordsNoTextAndRequeuesWhenThresholdDrops(t *testing.T) {
	e := newOcrEnv(t)
	clip := filepath.Join(e.root, "archive", "sign.mp4")
	e.write(clip)
	id := e.node(clip, 8)
	e.engine.mu.Lock()
	e.engine.lines = []Line{{Text: "HARBOR STREET", Confidence: 0.42}}
	e.engine.mu.Unlock()

	if s, err := e.worker(e.frames).Run(context.Background()); err != nil || s.Skipped != 1 {
		t.Fatalf("stats %+v %v", s, err)
	}
	sc := e.scans()[id]
	if sc.State != "SKIPPED" || sc.Error != "no text above the confidence threshold" || sc.MinConfidence != 0.60 {
		t.Fatalf("scan row %+v", sc)
	}
	if len(e.lines(id)) != 0 {
		t.Fatal("skipped scan stored below-threshold lines")
	}

	// Lowering the live threshold makes the skipped asset eligible again.
	e.setConfig(func(c *Config) { c.MinConfidencePercent = 30 })
	if s, err := e.worker(e.frames).Run(context.Background()); err != nil || s.Done != 1 {
		t.Fatalf("lowered-threshold pass %+v %v", s, err)
	}
	if lines := e.lines(id); len(lines) != 5 || lines[0].Text != "HARBOR STREET" {
		t.Fatalf("lines after lowering = %+v", lines)
	}
}

func TestWorkerRequeuesSkippedClipWhenFrameCapRises(t *testing.T) {
	e := newOcrEnv(t)
	clip := filepath.Join(e.root, "archive", "late-text.mp4")
	e.write(clip)
	id := e.node(clip, 90)
	e.engine.mu.Lock()
	e.engine.lines = nil
	e.engine.mu.Unlock()
	e.setConfig(func(c *Config) { c.MaxFramesPerClip = 5 })

	if s, err := e.worker(e.frames).Run(context.Background()); err != nil || s.Skipped != 1 {
		t.Fatalf("stats %+v %v", s, err)
	}
	if sc := e.scans()[id]; sc.State != "SKIPPED" || sc.MaxFrames != 5 {
		t.Fatalf("scan row %+v", sc)
	}

	e.setConfig(func(c *Config) { c.MaxFramesPerClip = 10 })
	e.engine.mu.Lock()
	e.engine.lines = []Line{{Text: "LATE TITLE CARD", Confidence: 0.9}}
	e.engine.mu.Unlock()
	if s, err := e.worker(e.frames).Run(context.Background()); err != nil || s.Done != 1 {
		t.Fatalf("raised-cap pass %+v %v", s, err)
	}
	if lines := e.lines(id); len(lines) == 0 {
		t.Fatal("raised-cap pass stored no lines")
	}
}

// TestWorkerUsesChangedURLNextPass is the live ocr.url setting: the worker
// builds its engine from the current config on every pass, so a changed URL
// is used without a restart.
func TestWorkerUsesChangedURLNextPass(t *testing.T) {
	e := newOcrEnv(t)
	first := filepath.Join(e.root, "archive", "one.mp4")
	second := filepath.Join(e.root, "archive", "two.mp4")
	e.write(first)
	e.write(second)
	e.node(first, 3)

	// One long-lived worker, as in production: Run builds the engine from
	// the config it reads at the start of each pass.
	w := e.worker(e.frames)
	if _, err := w.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.setConfig(func(c *Config) { c.URL = "http://ocr2.invalid:8080" })
	e.node(second, 3)
	if _, err := w.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.engine.mu.Lock()
	used := e.engine.usedURL
	e.engine.mu.Unlock()
	if used != "http://ocr2.invalid:8080" {
		t.Fatalf("engine built for %q, want the changed URL", used)
	}
	if len(e.factory) != 2 || e.factory[1] != "http://ocr2.invalid:8080" {
		t.Fatalf("engine factories = %v", e.factory)
	}
}

func TestWorkerSkipsUndecodableStill(t *testing.T) {
	e := newOcrEnv(t)
	raw := filepath.Join(e.root, "archive", "shot.dng")
	e.write(raw)
	id := e.node(raw, 0)

	if s, err := e.worker(unsupportedStill{e.frames}).Run(context.Background()); err != nil || s.Skipped != 1 {
		t.Fatalf("stats %+v %v", s, err)
	}
	if sc := e.scans()[id]; sc.State != "SKIPPED" || sc.MaxFrames != 20 || sc.MinConfidence != 0.60 {
		// The decode-level skip keeps the live settings so a later change
		// re-queues it like any other skip.
		t.Fatalf("scan row %+v", sc)
	}
}

func TestPlanTimestamps(t *testing.T) {
	cases := []struct {
		duration float64
		max      int
		want     []float64
	}{
		{0, 20, []float64{0}},
		{0.2, 20, []float64{0}},
		{3, 20, []float64{0.5, 1.5, 2.5}},
		{70, 20, []float64{0.5, 1.5, 2.5, 3.5, 4.5, 30, 60}},
		{70, 3, []float64{0.5, 1.5, 2.5}},
		{700, 8, []float64{0.5, 1.5, 2.5, 3.5, 4.5, 30, 60, 90}},
	}
	for _, tc := range cases {
		got := PlanTimestamps(tc.duration, tc.max)
		if len(got) != len(tc.want) {
			t.Fatalf("PlanTimestamps(%v,%d) = %v, want %v", tc.duration, tc.max, got, tc.want)
		}
		for i := range tc.want {
			if got[i] != tc.want[i] {
				t.Fatalf("PlanTimestamps(%v,%d) = %v, want %v", tc.duration, tc.max, got, tc.want)
			}
		}
	}
}

func TestSlateSceneTake(t *testing.T) {
	cases := []struct {
		text  string
		scene string
		take  string
		ok    bool
	}{
		{"Scene 12 Take 3", "12", "3", true},
		{"SZENE 7 TAKE 02", "7", "02", true},
		{"Scene: 4, Take: 5", "4", "5", true},
		{"SCENE #12 - TAKE #3", "12", "3", true},
		{"Scene 12", "", "", false},
		{"Take 3", "", "", false},
		{"Harbor Street Coffee", "", "", false},
		{"takeover sign", "", "", false},
	}
	for _, tc := range cases {
		scene, take, ok := SlateSceneTake([]string{tc.text})
		if ok != tc.ok || scene != tc.scene || take != tc.take {
			t.Errorf("SlateSceneTake(%q) = %q, %q, %v; want %q, %q, %v", tc.text, scene, take, ok, tc.scene, tc.take, tc.ok)
		}
	}
}

func TestFingerprintRequeuesOnURLChangeAndRestart(t *testing.T) {
	ctx := context.Background()
	e := newOcrEnv(t)
	p := filepath.Join(e.root, "archive", "slate.mp4")
	e.write(p)
	id := e.node(p, 5)

	// Disabled worker writes nothing.
	e.setConfig(func(c *Config) { c.Enabled = false })
	w := e.worker(e.frames)
	if _, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Reader.GetWorkerFingerprint(ctx, db.WorkerOCR); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("disabled worker GetWorkerFingerprint err = %v, want sql.ErrNoRows", err)
	}

	// Enable and fail the node to MaxAttempts.
	e.setConfig(func(c *Config) { c.Enabled = true })
	e.engine.err = errors.New("http 401 unauthorized")
	for range MaxAttempts {
		stats, err := w.Run(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if stats.Failed != 1 {
			t.Fatalf("stats.Failed = %d, want 1", stats.Failed)
		}
	}

	// Unchanged config on a fresh Worker (restart) re-queues nothing.
	e.engine.recognize = 0
	w2 := e.worker(e.frames)
	if stats, err := w2.Run(ctx); err != nil {
		t.Fatal(err)
	} else if stats.Done != 0 || stats.Failed != 0 || e.engine.recognize != 0 {
		t.Fatalf("restart with unchanged config ran engine: stats=%+v recognize=%d", stats, e.engine.recognize)
	}

	// Fix engine URL and response: Run re-queues and scans the node.
	e.engine.err = nil
	e.setConfig(func(c *Config) { c.URL = "http://ocr-fixed.invalid:8080" })
	stats, err := w2.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Done != 1 {
		t.Fatalf("stats.Done = %d after URL change, want 1", stats.Done)
	}
	scan, err := e.db.Reader.GetOcrScan(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if scan.State != "DONE" {
		t.Fatalf("state = %q, want DONE", scan.State)
	}
}
