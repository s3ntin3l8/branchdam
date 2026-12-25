package transcribe

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// fakeEngine records the requests and answers with a fixed German
// transcript. down makes Ping and Transcribe report ErrUnavailable;
// transcribeErr is a plain per-file failure; pingOnly is an outage that starts
// mid-pass: Transcribe fails, and so does every Ping after it.
type fakeEngine struct {
	mu            sync.Mutex
	down          bool
	pingOnly      bool
	transcribeErr error
	calls         int
	models        []string
	languages     []string
	filenames     []string
	wordsAsked    []bool
	filtersAsked  []bool
	bytesRead     []int64
	// wordless makes the engine answer without words even when asked.
	wordless bool
	// refuseWords makes the engine answer 4xx to a request asking for words.
	refuseWords bool
	// lingerRefused makes the refusal return while a goroutine still holds
	// the reader, as a real client does after a 4xx answered mid-upload; the
	// goroutine drains it when the next request starts, before that request
	// reads its own audio.
	lingerRefused bool
	release       chan struct{}
	lingerDone    chan struct{}
	// dropAll marks every returned segment as repetitive decoder output.
	dropAll bool
}

func (f *fakeEngine) Ping(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down || (f.pingOnly && f.calls > 0) {
		return fmt.Errorf("ping: %w", ErrUnavailable)
	}
	return nil
}

func (f *fakeEngine) Transcribe(_ context.Context, audio io.Reader, filename, model, language string, words, speechFilter bool) (Result, error) {
	f.mu.Lock()
	f.calls++
	f.wordsAsked = append(f.wordsAsked, words)
	f.filtersAsked = append(f.filtersAsked, speechFilter)
	f.models = append(f.models, model)
	f.languages = append(f.languages, language)
	f.filenames = append(f.filenames, filename)
	down, transcribeErr := f.down || f.pingOnly, f.transcribeErr
	f.mu.Unlock()
	if down {
		return Result{}, fmt.Errorf("engine: %w", ErrUnavailable)
	}
	if transcribeErr != nil {
		return Result{}, transcribeErr
	}
	if words && f.refuseWords && f.lingerRefused {
		release, done := make(chan struct{}), make(chan struct{})
		f.mu.Lock()
		f.release, f.lingerDone = release, done
		f.mu.Unlock()
		go func() {
			defer close(done)
			<-release
			_, _ = io.Copy(io.Discard, audio)
		}()
		return Result{}, fmt.Errorf("transcribe status 422: unsupported timestamp_granularities")
	}
	f.mu.Lock()
	release, done := f.release, f.lingerDone
	f.release, f.lingerDone = nil, nil
	f.mu.Unlock()
	if release != nil {
		close(release)
		<-done
	}
	n, err := io.Copy(io.Discard, audio)
	if err != nil {
		return Result{}, err
	}
	f.mu.Lock()
	f.bytesRead = append(f.bytesRead, n)
	f.mu.Unlock()
	if words && f.refuseWords {
		return Result{}, fmt.Errorf("transcribe status 400: unsupported timestamp_granularities")
	}
	res := Result{
		Language: "german",
		Text:     "Guten Tag. Morgen regnet es.",
		Segments: []Segment{
			{StartMs: 0, EndMs: 3200, Text: "Guten Tag."},
			{StartMs: 3400, EndMs: 6100, Text: "Morgen regnet es."},
		},
	}
	if f.dropAll {
		for i := range res.Segments {
			res.Segments[i].CompressionRatio = new(3.0)
		}
	}
	if words && !f.wordless {
		res.Words = []Word{
			{StartMs: 0, EndMs: 1500, Word: "Guten"}, {StartMs: 1600, EndMs: 3200, Word: "Tag."},
			{StartMs: 3400, EndMs: 4400, Word: "Morgen"}, {StartMs: 4500, EndMs: 5200, Word: "regnet"},
			{StartMs: 5300, EndMs: 6100, Word: "es."},
		}
	}
	return res, nil
}

func (f *fakeEngine) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type fakeProbe struct {
	infos map[string]MediaInfo
	errs  map[string]error
}

func (p fakeProbe) Probe(_ context.Context, path string) (MediaInfo, error) {
	if err := p.errs[path]; err != nil {
		return MediaInfo{}, err
	}
	return p.infos[path], nil
}

// fakeAudio writes a "wav" next to the test's temp dir and returns it, so a
// test can assert the worker removed it again.
type fakeAudio struct {
	dir   string
	calls int
	err   error
}

func (a *fakeAudio) ExtractAudio(_ context.Context, path string) (string, error) {
	a.calls++
	if a.err != nil {
		return "", a.err
	}
	f, err := os.CreateTemp(a.dir, "audio-*.wav")
	if err != nil {
		return "", err
	}
	_, _ = f.WriteString("RIFF....WAVEfmt ")
	_ = f.Close()
	return f.Name(), nil
}

type env struct {
	t        *testing.T
	db       *db.DB
	dbPath   string
	root     string
	locID    int64
	cfg      Config
	cfgMu    sync.Mutex
	engine   *fakeEngine
	probe    fakeProbe
	audio    *fakeAudio
	n        int
	notified int
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "transcribe.db")
	database, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	root, _ := filepath.EvalSymlinks(t.TempDir())
	e := &env{
		t: t, db: database, dbPath: dbPath, root: root,
		engine: &fakeEngine{},
		probe:  fakeProbe{infos: map[string]MediaInfo{}, errs: map[string]error{}},
		audio:  &fakeAudio{dir: t.TempDir()},
	}
	e.cfg = Config{Enabled: true, URL: "http://whisper.invalid:8000", Model: DefaultModel, MaxDurationMin: 120}
	e.tx(func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "archive", RootPath: filepath.Join(root, "archive"), Tier: "TIER3_MASTER_ARCHIVE",
		})
		e.locID = loc.ID
		return err
	})
	return e
}

func (e *env) config() Config {
	e.cfgMu.Lock()
	defer e.cfgMu.Unlock()
	return e.cfg
}

func (e *env) setConfig(fn func(*Config)) {
	e.cfgMu.Lock()
	defer e.cfgMu.Unlock()
	fn(&e.cfg)
}

func (e *env) tx(fn func(q *sqlcgen.Queries) error) {
	e.t.Helper()
	if err := e.db.InTx(context.Background(), fn); err != nil {
		e.t.Fatal(err)
	}
}

// node registers path as a live media node and gives it a media probe
// answer (a video with audio unless the test overrides it).
func (e *env) node(path string, info MediaInfo) int64 {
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
	e.probe.infos[path] = info
	return id
}

func (e *env) worker() *Worker {
	guard := storage.NewGuard([]storage.Location{
		{ID: e.locID, Name: "archive", RootPath: filepath.Join(e.root, "archive"), Tier: "TIER3_MASTER_ARCHIVE"},
	})
	return NewWorker(e.db, guard, nil, e.config, 1, nil,
		WithTranscriber(func(Config) Transcriber { return e.engine }),
		WithMediaProbe(e.probe),
		WithAudioExtractor(e.audio),
		WithNotify(func() { e.notified++ }))
}

func (e *env) transcripts() map[int64]sqlcgen.Transcript {
	e.t.Helper()
	rows, err := e.db.Reader.ListTranscriptsForTest(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	out := map[int64]sqlcgen.Transcript{}
	for _, r := range rows {
		out[r.NodeID] = r
	}
	return out
}

func (e *env) segments(id int64) []sqlcgen.ListTranscriptSegmentsRow {
	e.t.Helper()
	rows, err := e.db.Reader.ListTranscriptSegments(context.Background(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	return rows
}

func TestWorkerTranscribesVideoWithAudio(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	clip := filepath.Join(e.root, "archive", "talk.mp4")
	if err := os.MkdirAll(filepath.Dir(clip), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(clip, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	id := e.node(clip, MediaInfo{DurationSeconds: 8, HasAudio: true})
	e.setConfig(func(c *Config) { c.Language = "de" })

	s, err := e.worker().Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if s.Done != 1 {
		t.Fatalf("stats %+v", s)
	}
	tr := e.transcripts()[id]
	if tr.State != "DONE" || tr.Language != "german" || tr.Model != DefaultModel || tr.Stamp != "1000:100" {
		t.Fatalf("transcript %+v", tr)
	}
	segs := e.segments(id)
	if len(segs) != 2 || segs[0].StartMs != 0 || segs[0].EndMs != 3200 || segs[1].Text != "Morgen regnet es." {
		t.Fatalf("segments %+v", segs)
	}
	e.engine.mu.Lock()
	gotLanguage, gotModel := e.engine.languages[0], e.engine.models[0]
	e.engine.mu.Unlock()
	if gotLanguage != "de" || gotModel != DefaultModel {
		t.Fatalf("engine got language %q model %q", gotLanguage, gotModel)
	}
	// The spoken words are searchable through the transcript FTS index.
	hits, err := e.db.Reader.ListTranscriptFTSHits(ctx, `"Guten"*`)
	if err != nil || len(hits) != 1 || hits[0].NodeID != id {
		t.Fatalf("FTS hits = %+v %v", hits, err)
	}
	if e.notified == 0 {
		t.Error("no SSE notify after a transcript")
	}

	// Nothing left: a second pass does no work.
	if s, err := e.worker().Run(ctx); err != nil || s.Done != 0 || e.engine.callCount() != 1 {
		t.Fatalf("second pass %+v %v calls %d", s, err, e.engine.callCount())
	}
}

func TestWorkerSkipsVideoWithoutAudio(t *testing.T) {
	e := newEnv(t)
	silent := filepath.Join(e.root, "archive", "silent.mp4")
	if err := os.MkdirAll(filepath.Dir(silent), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(silent, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	id := e.node(silent, MediaInfo{DurationSeconds: 5, HasAudio: false})

	s, err := e.worker().Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if s.Skipped != 1 || s.Done != 0 {
		t.Fatalf("stats %+v", s)
	}
	tr := e.transcripts()[id]
	if tr.State != "SKIPPED" || tr.Error != "no audio stream" {
		t.Fatalf("transcript %+v", tr)
	}
	if e.engine.callCount() != 0 || e.audio.calls != 0 {
		t.Fatalf("engine calls %d, extractor calls %d", e.engine.callCount(), e.audio.calls)
	}
	if len(e.segments(id)) != 0 {
		t.Fatal("skipped clip has segments")
	}
}

func TestWorkerSkipsLongClip(t *testing.T) {
	e := newEnv(t)
	long := filepath.Join(e.root, "archive", "long.mp4")
	if err := os.MkdirAll(filepath.Dir(long), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(long, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	id := e.node(long, MediaInfo{DurationSeconds: 3 * 3600, HasAudio: true})

	if s, err := e.worker().Run(context.Background()); err != nil || s.Skipped != 1 {
		t.Fatalf("stats %+v %v", s, err)
	}
	tr := e.transcripts()[id]
	if tr.State != "SKIPPED" || tr.Error != "longer than 120 minutes" {
		t.Fatalf("transcript %+v", tr)
	}
	if tr.MaxDurationMin != 120 {
		t.Fatalf("max_duration_min = %d, want the cap that skipped it (120)", tr.MaxDurationMin)
	}
	if e.audio.calls != 0 || e.engine.callCount() != 0 {
		t.Fatal("long clip was extracted or transcribed")
	}
}

// TestWorkerRerunsLongClipAfterCapRaised is the regression test for the live
// maxDurationMin setting: a clip skipped for length must become a candidate
// again once the configured cap grows past the cap recorded on the skip.
func TestWorkerRerunsLongClipAfterCapRaised(t *testing.T) {
	e := newEnv(t)
	long := filepath.Join(e.root, "archive", "long.mp4")
	if err := os.MkdirAll(filepath.Dir(long), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(long, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	id := e.node(long, MediaInfo{DurationSeconds: 150 * 60, HasAudio: true})

	if s, err := e.worker().Run(context.Background()); err != nil || s.Skipped != 1 {
		t.Fatalf("first pass %+v %v", s, err)
	}
	if tr := e.transcripts()[id]; tr.State != "SKIPPED" || tr.MaxDurationMin != 120 {
		t.Fatalf("skip row %+v", tr)
	}

	// Raising the cap re-queues exactly the length skip.
	e.setConfig(func(c *Config) { c.MaxDurationMin = 240 })
	if s, err := e.worker().Run(context.Background()); err != nil || s.Done != 1 {
		t.Fatalf("raised-cap pass %+v %v", s, err)
	}
	if tr := e.transcripts()[id]; tr.State != "DONE" || tr.MaxDurationMin != 0 {
		t.Fatalf("transcript after raised cap %+v", tr)
	}

	// A skip that was not about length does not come back with the cap.
	e.setConfig(func(c *Config) { c.MaxDurationMin = 480 })
	silent := filepath.Join(e.root, "archive", "silent.mp4")
	if err := os.WriteFile(silent, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	silentID := e.node(silent, MediaInfo{DurationSeconds: 5, HasAudio: false})
	if s, err := e.worker().Run(context.Background()); err != nil || s.Skipped != 1 {
		t.Fatalf("silent pass %+v %v", s, err)
	}
	if tr := e.transcripts()[silentID]; tr.MaxDurationMin != 0 {
		t.Fatalf("no-audio skip recorded a duration cap: %+v", tr)
	}
	e.setConfig(func(c *Config) { c.MaxDurationMin = 960 })
	if s, err := e.worker().Run(context.Background()); err != nil || s.Skipped != 0 || s.Done != 0 {
		t.Fatalf("cap raise re-ran a non-length skip: %+v %v", s, err)
	}
}

func TestTranscribeTimeoutScalesWithClip(t *testing.T) {
	short, long := transcribeTimeout(5*time.Minute), transcribeTimeout(90*time.Minute)
	if long <= short {
		t.Fatalf("timeout did not grow with the clip: %v vs %v", short, long)
	}
	if long <= 90*time.Minute {
		t.Fatalf("timeout %v cannot cover a 90-minute clip", long)
	}
	if unknown := transcribeTimeout(0); unknown <= 0 {
		t.Fatalf("unknown-length timeout = %v", unknown)
	}
}

func TestWorkerRerunsOnModelChange(t *testing.T) {
	e := newEnv(t)
	clip := filepath.Join(e.root, "archive", "talk.mp4")
	if err := os.MkdirAll(filepath.Dir(clip), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(clip, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	id := e.node(clip, MediaInfo{DurationSeconds: 8, HasAudio: true})
	if _, err := e.worker().Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.setConfig(func(c *Config) { c.Model = "Systran/faster-whisper-small" })
	if s, err := e.worker().Run(context.Background()); err != nil || s.Done != 1 {
		t.Fatalf("model-change pass %+v %v", s, err)
	}
	if got := e.transcripts()[id].Model; got != "Systran/faster-whisper-small" {
		t.Fatalf("model after rescan = %q", got)
	}
	if e.engine.callCount() != 2 {
		t.Fatalf("engine calls = %d, want 2", e.engine.callCount())
	}
}

func TestWorkerEngineUnavailableWritesNothing(t *testing.T) {
	e := newEnv(t)
	clip := filepath.Join(e.root, "archive", "talk.mp4")
	if err := os.MkdirAll(filepath.Dir(clip), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(clip, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.node(clip, MediaInfo{DurationSeconds: 8, HasAudio: true})

	e.engine.down = true
	if _, err := e.worker().Run(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	if len(e.transcripts()) != 0 {
		t.Fatalf("engine down wrote %v", e.transcripts())
	}

	// The same holds when the engine dies during the upload, after the ping.
	// An unavailable engine must not trigger either optional-field retry.
	e.setConfig(func(c *Config) { c.SpeechFilter, c.WordTimestamps = true, true })
	e.engine.down = false
	e.engine.pingOnly = true
	if _, err := e.worker().Run(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("upload-down err = %v, want ErrUnavailable", err)
	}
	if len(e.transcripts()) != 0 {
		t.Fatalf("upload down wrote %v", e.transcripts())
	}
	if calls := e.engine.callCount(); calls != 1 {
		t.Errorf("engine calls = %d, want 1", calls)
	}
}

func TestWorkerRemovesTempAudio(t *testing.T) {
	e := newEnv(t)
	clip := filepath.Join(e.root, "archive", "talk.mp4")
	if err := os.MkdirAll(filepath.Dir(clip), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(clip, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.node(clip, MediaInfo{DurationSeconds: 8, HasAudio: true})

	// Success: the extractor's file is gone afterwards.
	if _, err := e.worker().Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertEmptyDir(t, e.audio.dir)

	// Failure: a plain engine error is a FAILED scan, still cleaned up.
	e.engine.mu.Lock()
	e.engine.transcribeErr = errors.New("unsupported audio")
	e.engine.mu.Unlock()
	// Force the node to be retried by changing the model.
	e.setConfig(func(c *Config) { c.Model = "Systran/faster-whisper-small" })
	if s, err := e.worker().Run(context.Background()); err != nil || s.Failed != 1 {
		t.Fatalf("failure pass %+v %v", s, err)
	}
	assertEmptyDir(t, e.audio.dir)
}

func TestWorkerFailedIsRetriedThenStops(t *testing.T) {
	e := newEnv(t)
	clip := filepath.Join(e.root, "archive", "stray.mp4")
	if err := os.MkdirAll(filepath.Dir(clip), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(clip, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	id := e.node(clip, MediaInfo{DurationSeconds: 8, HasAudio: true})
	e.engine.mu.Lock()
	e.engine.transcribeErr = errors.New("unsupported audio")
	e.engine.mu.Unlock()
	w := e.worker()
	for i := 1; i <= 4; i++ {
		if _, err := w.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
		tr := e.transcripts()[id]
		want := int64(i)
		if want > MaxAttempts {
			want = MaxAttempts
		}
		if tr.State != "FAILED" || tr.Attempts != want || tr.FilterVersion != FilterVersion {
			t.Fatalf("pass %d: %+v, want FAILED attempts %d", i, tr, want)
		}
	}
	if e.engine.callCount() != MaxAttempts {
		t.Fatalf("engine called %d times, want %d", e.engine.callCount(), MaxAttempts)
	}
}

func TestWorkerSkipsProxy(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	master := filepath.Join(e.root, "archive", "master.mp4")
	proxy := filepath.Join(e.root, "archive", "master_proxy.mp4")
	for _, p := range []string{master, proxy} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("video"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	masterID := e.node(master, MediaInfo{DurationSeconds: 8, HasAudio: true})
	proxyID := e.node(proxy, MediaInfo{DurationSeconds: 2, HasAudio: true})
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: masterID, TargetNodeID: proxyID, RelationshipType: "PROXY_OF",
			Confidence: 0.95, Tier: 2, Resolver: "filename_stem", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	})
	if s, err := e.worker().Run(ctx); err != nil || s.Done != 1 {
		t.Fatalf("stats %+v %v", s, err)
	}
	tr := e.transcripts()
	if _, ok := tr[proxyID]; ok {
		t.Fatal("proxy transcribed on its own")
	}
	if tr[masterID].State != "DONE" {
		t.Fatalf("master %+v", tr[masterID])
	}
}

func TestAudioCompanionRemainsTranscriptionCandidate(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	videoID := e.node(filepath.Join(e.root, "archive", "DJI_0001.MP4"), MediaInfo{})
	audioID := e.node(filepath.Join(e.root, "archive", "DJI_0001.AAC"), MediaInfo{HasAudio: true})
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: videoID, TargetNodeID: audioID, RelationshipType: "DERIVED_FROM",
			Confidence: 0.90, Tier: 2, Resolver: "filename_stem",
			EvidenceJson: `{"filename_stem":{"audio_companion":true}}`, ReviewState: "AUTO_ACCEPTED",
		})
		return err
	})
	rows, err := e.db.Reader.ListTranscribeScanCandidates(ctx, sqlcgen.ListTranscribeScanCandidatesParams{
		Model: DefaultModel, Exts: CandidateExtensionsJSON(), MaxAttempts: MaxAttempts, Lim: 10,
		AllowedLangs: "[]",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ID == audioID {
			return
		}
	}
	t.Fatalf("ListTranscribeScanCandidates = %+v, missing AAC %d", rows, audioID)
}

func assertEmptyDir(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("%s still holds %d temp files", dir, len(entries))
	}
}

// TestTranscriptFTSIsIndependentOfMetadata is the regression test for the
// separate transcript index: an EXIF/tag write rewrites media_nodes_fts, and
// must never carry the spoken words off with it.
func TestTranscriptFTSIsIndependentOfMetadata(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	clip := filepath.Join(e.root, "archive", "talk.mp4")
	id := e.node(clip, MediaInfo{DurationSeconds: 8, HasAudio: true})
	e.tx(func(q *sqlcgen.Queries) error {
		if err := q.InsertTranscriptSegment(ctx, sqlcgen.InsertTranscriptSegmentParams{
			NodeID: id, StartMs: 0, EndMs: 1000, Text: "Morgen regnet es im Hafen.",
		}); err != nil {
			return err
		}
		// The transcripts triggers build the FTS row from the segments, so
		// the upsert follows their inserts, as in the worker.
		return q.UpsertTranscript(ctx, sqlcgen.UpsertTranscriptParams{
			NodeID: id, Language: "german", Model: DefaultModel, Stamp: "1000:100", State: "DONE",
		})
	})
	hits := func(query string) int64 {
		t.Helper()
		rows, err := e.db.Reader.ListTranscriptFTSHits(ctx, query)
		if err != nil {
			t.Fatal(err)
		}
		var n int64
		for _, r := range rows {
			if r.NodeID == id {
				n++
			}
		}
		return n
	}
	if hits(`"Hafen"*`) != 1 {
		t.Fatal("transcript not searchable after insert")
	}
	// A metadata write fires the media_nodes_fts triggers.
	e.tx(func(q *sqlcgen.Queries) error {
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: id, Source: "exiftool", Key: "EXIF:Make", Value: "SONY",
		})
	})
	if hits(`"Hafen"*`) != 1 {
		t.Fatal("metadata write dropped the transcript from its index")
	}
	e.tx(func(q *sqlcgen.Queries) error { return q.DeleteTranscriptSegments(ctx, id) })
	if hits(`"Hafen"*`) != 0 {
		t.Fatal("deleted segments still match")
	}
}

func TestFingerprintRequeuesOnURLChangeAndRestart(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	p := filepath.Join(e.root, "archive", "clip.mp4")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("mp4"), 0o644); err != nil {
		t.Fatal(err)
	}
	id := e.node(p, MediaInfo{DurationSeconds: 10, HasAudio: true})

	// Disabled worker writes nothing.
	e.setConfig(func(c *Config) { c.Enabled = false })
	w := e.worker()
	if _, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Reader.GetWorkerFingerprint(ctx, db.WorkerTranscription); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("disabled worker GetWorkerFingerprint err = %v, want sql.ErrNoRows", err)
	}

	// Enable and fail the node to MaxAttempts.
	e.setConfig(func(c *Config) { c.Enabled = true })
	e.engine.transcribeErr = errors.New("http 401 unauthorized")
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
	e.engine.calls = 0
	w2 := e.worker()
	if stats, err := w2.Run(ctx); err != nil {
		t.Fatal(err)
	} else if stats.Done != 0 || stats.Failed != 0 || e.engine.calls != 0 {
		t.Fatalf("restart with unchanged config ran engine: stats=%+v calls=%d", stats, e.engine.calls)
	}

	// Fix engine URL and response: Run re-queues and transcribes the node.
	e.engine.transcribeErr = nil
	e.setConfig(func(c *Config) { c.URL = "http://whisper-fixed.invalid:8000" })
	stats, err := w2.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Done != 1 {
		t.Fatalf("stats.Done = %d after URL change, want 1", stats.Done)
	}
	tr, err := e.db.Reader.GetTranscript(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if tr.State != "DONE" {
		t.Fatalf("state = %q, want DONE", tr.State)
	}
}

// wordsClip registers a transcribable clip and returns its node id.
func wordsClip(t *testing.T, e *env) int64 {
	t.Helper()
	clip := filepath.Join(e.root, "archive", "talk.mp4")
	if err := os.MkdirAll(filepath.Dir(clip), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(clip, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	return e.node(clip, MediaInfo{DurationSeconds: 8, HasAudio: true})
}

func (e *env) words(id int64) []sqlcgen.ListTranscriptWordsRow {
	e.t.Helper()
	rows, err := e.db.Reader.ListTranscriptWords(context.Background(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	return rows
}

func TestWorkerWordTimestampsRerunDoneTranscriptOnce(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id := wordsClip(t, e)

	// Setting off: a DONE transcript without words, and the request does not
	// ask for words.
	if s, err := e.worker().Run(ctx); err != nil || s.Done != 1 {
		t.Fatalf("first pass %+v %v", s, err)
	}
	if tr := e.transcripts()[id]; tr.WordsRequested != 0 || tr.WordsReturned != 0 || len(e.words(id)) != 0 {
		t.Fatalf("off: transcript %+v words %v", tr, e.words(id))
	}
	if e.engine.wordsAsked[0] {
		t.Fatal("asked for words with the setting off")
	}
	// Still nothing to do while off.
	if s, err := e.worker().Run(ctx); err != nil || s.Done != 0 || e.engine.callCount() != 1 {
		t.Fatalf("idle pass %+v %v calls %d", s, err, e.engine.callCount())
	}

	// On: the DONE transcript is re-run once and gets its words.
	e.setConfig(func(c *Config) { c.WordTimestamps = true })
	if s, err := e.worker().Run(ctx); err != nil || s.Done != 1 {
		t.Fatalf("words pass %+v %v", s, err)
	}
	tr := e.transcripts()[id]
	if tr.State != "DONE" || tr.WordsRequested != 1 || tr.WordsReturned != 1 {
		t.Fatalf("transcript %+v", tr)
	}
	if got := e.words(id); len(got) != 5 || got[0].Word != "Guten" || got[4].EndMs != 6100 {
		t.Fatalf("words %+v", got)
	}
	if !e.engine.wordsAsked[1] {
		t.Fatal("did not ask for words with the setting on")
	}
	if s, err := e.worker().Run(ctx); err != nil || s.Done != 0 || e.engine.callCount() != 2 {
		t.Fatalf("third pass %+v %v calls %d", s, err, e.engine.callCount())
	}

	// Off again: the stored words stay, and nothing is re-run.
	e.setConfig(func(c *Config) { c.WordTimestamps = false })
	if s, err := e.worker().Run(ctx); err != nil || s.Done != 0 || len(e.words(id)) != 5 {
		t.Fatalf("off again %+v %v words %d", s, err, len(e.words(id)))
	}

	// A later re-transcription with the setting off replaces the segments, so
	// it drops the words that belonged to the old ones.
	e.setConfig(func(c *Config) { c.Model = "Systran/faster-whisper-small" })
	if s, err := e.worker().Run(ctx); err != nil || s.Done != 1 {
		t.Fatalf("model change %+v %v", s, err)
	}
	if tr := e.transcripts()[id]; tr.WordsRequested != 0 || len(e.words(id)) != 0 {
		t.Fatalf("after model change: transcript %+v words %d", tr, len(e.words(id)))
	}
}

func TestWorkerWordTimestampsEngineWithoutWordsDoesNotLoop(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id := wordsClip(t, e)
	e.engine.wordless = true
	if _, err := e.worker().Run(ctx); err != nil {
		t.Fatal(err)
	}
	e.setConfig(func(c *Config) { c.WordTimestamps = true })
	for pass := 0; pass < 3; pass++ {
		if _, err := e.worker().Run(ctx); err != nil {
			t.Fatal(err)
		}
	}
	// One run without the setting, one asking for words, then nothing.
	if e.engine.callCount() != 2 {
		t.Fatalf("engine calls = %d, want 2", e.engine.callCount())
	}
	tr := e.transcripts()[id]
	if tr.State != "DONE" || tr.WordsRequested != 1 || tr.WordsReturned != 0 || len(e.words(id)) != 0 {
		t.Fatalf("transcript %+v words %v", tr, e.words(id))
	}
	if len(e.segments(id)) != 2 {
		t.Fatalf("segments lost: %+v", e.segments(id))
	}
}

func TestWorkerWordTimestampsRefusedFallsBackToPlainRequest(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id := wordsClip(t, e)
	if _, err := e.worker().Run(ctx); err != nil {
		t.Fatal(err)
	}
	e.engine.refuseWords = true
	e.setConfig(func(c *Config) { c.WordTimestamps = true })
	for pass := 0; pass < 3; pass++ {
		if _, err := e.worker().Run(ctx); err != nil {
			t.Fatal(err)
		}
	}
	// first run, the refused words request, its plain retry; no more.
	if e.engine.callCount() != 3 {
		t.Fatalf("engine calls = %d, want 3", e.engine.callCount())
	}
	tr := e.transcripts()[id]
	if tr.State != "DONE" || tr.WordsRequested != 1 || tr.WordsReturned != 0 {
		t.Fatalf("transcript %+v, want DONE without words", tr)
	}
	// The retry reads the whole audio from its own descriptor.
	e.engine.mu.Lock()
	defer e.engine.mu.Unlock()
	n := len(e.engine.bytesRead)
	if n < 3 || e.engine.bytesRead[n-1] != e.engine.bytesRead[n-2] || e.engine.bytesRead[n-1] == 0 {
		t.Fatalf("bytes read per call = %v, retry must read the full audio", e.engine.bytesRead)
	}
}

func TestWorkerWordTimestampsRetryIgnoresLingeringReader(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id := wordsClip(t, e)
	if _, err := e.worker().Run(ctx); err != nil {
		t.Fatal(err)
	}
	e.engine.refuseWords = true
	e.engine.lingerRefused = true
	e.setConfig(func(c *Config) { c.WordTimestamps = true })
	if _, err := e.worker().Run(ctx); err != nil {
		t.Fatal(err)
	}
	if tr := e.transcripts()[id]; tr.State != "DONE" {
		t.Fatalf("transcript %+v, want DONE", tr)
	}
	// The refused request's goroutine still reads its descriptor while the
	// retry starts; the retry must have its own and see every byte.
	e.engine.mu.Lock()
	defer e.engine.mu.Unlock()
	n := len(e.engine.bytesRead)
	if n < 2 || e.engine.bytesRead[n-1] != e.engine.bytesRead[0] || e.engine.bytesRead[n-1] == 0 {
		t.Fatalf("bytes read per call = %v, retry must read the full audio", e.engine.bytesRead)
	}
}

type scriptEngine struct {
	mu        sync.Mutex
	languages []string
	bytesRead []int64
	reply     func(call int, language string) Result
}

func (s *scriptEngine) Ping(context.Context) error { return nil }

func (s *scriptEngine) Transcribe(_ context.Context, audio io.Reader, _, _, language string, _, _ bool) (Result, error) {
	n, err := io.Copy(io.Discard, audio)
	if err != nil {
		return Result{}, err
	}
	s.mu.Lock()
	call := len(s.languages)
	s.languages = append(s.languages, language)
	s.bytesRead = append(s.bytesRead, n)
	reply := s.reply
	s.mu.Unlock()
	return reply(call, language), nil
}

func (s *scriptEngine) langs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.languages...)
}

func (e *env) workerWith(eng Transcriber) *Worker {
	guard := storage.NewGuard([]storage.Location{
		{ID: e.locID, Name: "archive", RootPath: filepath.Join(e.root, "archive"), Tier: "TIER3_MASTER_ARCHIVE"},
	})
	return NewWorker(e.db, guard, nil, e.config, 1, nil,
		WithTranscriber(func(Config) Transcriber { return eng }),
		WithMediaProbe(e.probe),
		WithAudioExtractor(e.audio),
		WithNotify(func() { e.notified++ }))
}

func (e *env) clipFile(name string) int64 {
	e.t.Helper()
	clip := filepath.Join(e.root, "archive", name)
	if err := os.MkdirAll(filepath.Dir(clip), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(clip, []byte("video"), 0o644); err != nil {
		e.t.Fatal(err)
	}
	return e.node(clip, MediaInfo{DurationSeconds: 6, HasAudio: true})
}

func (e *env) ftsHits(query string) []sqlcgen.ListTranscriptFTSHitsRow {
	e.t.Helper()
	rows, err := e.db.Reader.ListTranscriptFTSHits(context.Background(), query)
	if err != nil {
		e.t.Fatal(err)
	}
	return rows
}

func TestWorkerAllowedLanguagesRetriesWithMainLanguage(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id := wordsClip(t, e)
	e.setConfig(func(c *Config) {
		c.Language = "auto"
		c.Languages = []string{"DE", "en", "de"}
	})
	eng := &scriptEngine{reply: func(call int, lang string) Result {
		if call == 0 {
			return Result{
				Language: "fr",
				Segments: []Segment{{StartMs: 0, EndMs: 1000, Text: "Bonjour le monde."}},
			}
		}
		return Result{
			Language: "de",
			Segments: []Segment{{StartMs: 0, EndMs: 1000, Text: "Hallo Welt."}},
		}
	}}
	if _, err := e.workerWith(eng).Run(ctx); err != nil {
		t.Fatal(err)
	}
	langs := eng.langs()
	if len(langs) != 2 || langs[0] != "" || langs[1] != "de" {
		t.Fatalf("engine languages = %v, want [\"\" \"de\"]", langs)
	}
	if len(eng.bytesRead) != 2 || eng.bytesRead[0] == 0 || eng.bytesRead[0] != eng.bytesRead[1] {
		t.Fatalf("bytes read per call = %v, retry must read full audio", eng.bytesRead)
	}
	tr := e.transcripts()[id]
	if tr.State != "DONE" || tr.Language != "de" {
		t.Fatalf("transcript = %+v, want DONE with language de", tr)
	}
	segs := e.segments(id)
	if len(segs) != 1 || segs[0].Text != "Hallo Welt." {
		t.Fatalf("segments = %+v, want Hallo Welt.", segs)
	}
}

func TestWorkerAllowedLanguagesNoRetryCases(t *testing.T) {
	cases := []struct {
		name      string
		hint      string
		allowed   []string
		reported  string
		wantCalls int
		wantHint  string
		wantLang  string
	}{
		{name: "reported inside list", hint: "auto", allowed: []string{"de", "en"}, reported: "en", wantCalls: 1, wantHint: "", wantLang: "en"},
		{name: "empty allowed list", hint: "auto", allowed: nil, reported: "fr", wantCalls: 1, wantHint: "", wantLang: "fr"},
		{name: "fixed language hint", hint: "en", allowed: []string{"de"}, reported: "fr", wantCalls: 1, wantHint: "en", wantLang: "fr"},
		{name: "empty reported language", hint: "auto", allowed: []string{"de", "en"}, reported: "", wantCalls: 1, wantHint: "", wantLang: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			ctx := context.Background()
			id := wordsClip(t, e)
			e.setConfig(func(c *Config) {
				c.Language = tc.hint
				c.Languages = tc.allowed
			})
			eng := &scriptEngine{reply: func(int, string) Result {
				return Result{
					Language: tc.reported,
					Segments: []Segment{{StartMs: 0, EndMs: 1000, Text: "Hello."}},
				}
			}}
			if _, err := e.workerWith(eng).Run(ctx); err != nil {
				t.Fatal(err)
			}
			langs := eng.langs()
			if len(langs) != tc.wantCalls || langs[0] != tc.wantHint {
				t.Fatalf("engine languages = %v, want %d call(s) starting with %q", langs, tc.wantCalls, tc.wantHint)
			}
			if got := e.transcripts()[id].Language; got != tc.wantLang {
				t.Fatalf("stored language = %q, want %q", got, tc.wantLang)
			}
		})
	}
}

func TestWorkerAllowedLanguagesSecondAnswerEmptySkipsAndClearsOld(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id := wordsClip(t, e)
	eng1 := &scriptEngine{reply: func(int, string) Result {
		return Result{
			Language: "fr",
			Segments: []Segment{{StartMs: 0, EndMs: 1000, Text: "Vent bruyant."}},
		}
	}}
	if _, err := e.workerWith(eng1).Run(ctx); err != nil {
		t.Fatal(err)
	}
	if hits := e.ftsHits("bruyant"); len(hits) != 1 || hits[0].NodeID != id {
		t.Fatalf("expected initial FTS hit, got %+v", hits)
	}

	e.setConfig(func(c *Config) {
		c.Language = "auto"
		c.Languages = []string{"de", "en"}
	})
	eng2 := &scriptEngine{reply: func(call int, _ string) Result {
		if call == 0 {
			return Result{
				Language: "fr",
				Segments: []Segment{{StartMs: 0, EndMs: 1000, Text: "Vent bruyant."}},
			}
		}
		return Result{Language: "de"}
	}}
	if _, err := e.workerWith(eng2).Run(ctx); err != nil {
		t.Fatal(err)
	}
	tr := e.transcripts()[id]
	if tr.State != "SKIPPED" || tr.Error != "no speech detected" || tr.Language != "de" {
		t.Fatalf("transcript = %+v, want SKIPPED no speech detected", tr)
	}
	if segs := e.segments(id); len(segs) != 0 {
		t.Fatalf("segments = %+v, want empty", segs)
	}
	if hits := e.ftsHits("bruyant"); len(hits) != 0 {
		t.Fatalf("FTS hits = %+v, want empty", hits)
	}
}

func TestWorkerAllowedLanguagesRescansExistingOutsideListOnce(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	frID := e.clipFile("a_fr.mp4")
	deID := e.clipFile("b_de.mp4")
	eng1 := &scriptEngine{reply: func(call int, _ string) Result {
		if call == 0 {
			return Result{Language: "fr", Segments: []Segment{{StartMs: 0, EndMs: 1000, Text: "Bonjour."}}}
		}
		return Result{Language: "de", Segments: []Segment{{StartMs: 0, EndMs: 1000, Text: "Guten Tag."}}}
	}}
	if _, err := e.workerWith(eng1).Run(ctx); err != nil {
		t.Fatal(err)
	}
	if e.transcripts()[frID].Language != "fr" || e.transcripts()[deID].Language != "de" {
		t.Fatalf("unexpected initial transcripts: %+v", e.transcripts())
	}

	e.setConfig(func(c *Config) {
		c.Language = "auto"
		c.Languages = []string{"de", "en"}
	})
	// Even if the second answer still reports "fr", store main language "de"
	// so the row cannot match the candidate query again.
	eng2 := &scriptEngine{reply: func(int, string) Result {
		return Result{Language: "fr", Segments: []Segment{{StartMs: 0, EndMs: 1000, Text: "Fallback."}}}
	}}
	w := e.workerWith(eng2)
	if _, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if got := eng2.langs(); len(got) != 2 || got[0] != "" || got[1] != "de" {
		t.Fatalf("first rescan engine languages = %v, want [\"\" \"de\"]", got)
	}
	if got := e.transcripts()[frID].Language; got != "de" {
		t.Fatalf("frID language = %q, want main language de", got)
	}
	if segs := e.segments(deID); len(segs) != 1 || segs[0].Text != "Guten Tag." {
		t.Fatalf("deID should be untouched, got %+v", segs)
	}

	// Next Run must not rescan either clip.
	if _, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if got := len(eng2.langs()); got != 2 {
		t.Fatalf("second rescan caused extra calls: %d, want 2", got)
	}
}

func TestWorkerAllowedLanguagesNormalizesStoredLanguage(t *testing.T) {
	t.Run("first call padded allowed language stored normalized without loop", func(t *testing.T) {
		e := newEnv(t)
		ctx := context.Background()
		id := wordsClip(t, e)
		e.setConfig(func(c *Config) {
			c.Language = "auto"
			c.Languages = []string{"de", "en"}
		})
		eng := &scriptEngine{reply: func(int, string) Result {
			return Result{
				Language: " DE ",
				Segments: []Segment{{StartMs: 0, EndMs: 1000, Text: "Hallo."}},
			}
		}}
		w := e.workerWith(eng)
		if _, err := w.Run(ctx); err != nil {
			t.Fatal(err)
		}
		if got := eng.langs(); len(got) != 1 || got[0] != "" {
			t.Fatalf("engine languages = %v, want single auto call", got)
		}
		if got := e.transcripts()[id].Language; got != "de" {
			t.Fatalf("stored language = %q, want %q", got, "de")
		}
		// Second Run must not re-select the normalized row.
		if _, err := w.Run(ctx); err != nil {
			t.Fatal(err)
		}
		if got := len(eng.langs()); got != 1 {
			t.Fatalf("second Run caused extra calls: %d, want 1", got)
		}
	})

	t.Run("second call padded allowed language stored normalized", func(t *testing.T) {
		e := newEnv(t)
		ctx := context.Background()
		id := wordsClip(t, e)
		e.setConfig(func(c *Config) {
			c.Language = "auto"
			c.Languages = []string{"de", "en"}
		})
		eng := &scriptEngine{reply: func(call int, _ string) Result {
			if call == 0 {
				return Result{Language: "fr", Segments: []Segment{{StartMs: 0, EndMs: 1000, Text: "Bonjour."}}}
			}
			return Result{Language: " en ", Segments: []Segment{{StartMs: 0, EndMs: 1000, Text: "Hello."}}}
		}}
		w := e.workerWith(eng)
		if _, err := w.Run(ctx); err != nil {
			t.Fatal(err)
		}
		if got := e.transcripts()[id].Language; got != "en" {
			t.Fatalf("stored language = %q, want %q", got, "en")
		}
		if _, err := w.Run(ctx); err != nil {
			t.Fatal(err)
		}
		if got := len(eng.langs()); got != 2 {
			t.Fatalf("second Run caused extra calls: %d, want 2", got)
		}
	})

	t.Run("candidate queries trim stored language", func(t *testing.T) {
		e := newEnv(t)
		ctx := context.Background()
		frID := e.clipFile("pad_fr.mp4")
		deID := e.clipFile("pad_de.mp4")
		e.tx(func(q *sqlcgen.Queries) error {
			if err := q.UpsertTranscript(ctx, sqlcgen.UpsertTranscriptParams{
				NodeID: frID, Language: " FR ", Model: e.cfg.Model, Stamp: "1000:100", State: "DONE",
			}); err != nil {
				return err
			}
			return q.UpsertTranscript(ctx, sqlcgen.UpsertTranscriptParams{
				NodeID: deID, Language: " DE ", Model: e.cfg.Model, Stamp: "1000:100", State: "DONE",
			})
		})
		args := sqlcgen.ListTranscribeScanCandidatesParams{
			AfterID: 0, Model: e.cfg.Model, Exts: CandidateExtensionsJSON(),
			MaxAttempts: MaxAttempts, MaxDuration: DefaultMaxDurationMin,
			AllowedLangs: `["de","en"]`, Lim: 10,
		}
		rows, err := e.db.Reader.ListTranscribeScanCandidates(ctx, args)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 1 || rows[0].ID != frID {
			t.Fatalf("candidates = %+v, want only frID=%d", rows, frID)
		}
		cnt, err := e.db.Reader.CountTranscribeScanBacklog(ctx, sqlcgen.CountTranscribeScanBacklogParams{
			Model: e.cfg.Model, Exts: CandidateExtensionsJSON(),
			MaxAttempts: MaxAttempts, MaxDuration: DefaultMaxDurationMin,
			AllowedLangs: `["de","en"]`,
		})
		if err != nil {
			t.Fatal(err)
		}
		if cnt != 1 {
			t.Fatalf("backlog count = %d, want 1", cnt)
		}
	})
}

type deadlineEngine struct {
	mu        sync.Mutex
	deadlines []time.Time
}

func (d *deadlineEngine) Ping(context.Context) error { return nil }

func (d *deadlineEngine) Transcribe(ctx context.Context, audio io.Reader, _, _, _ string, _, _ bool) (Result, error) {
	if _, err := io.Copy(io.Discard, audio); err != nil {
		return Result{}, err
	}
	dl, ok := ctx.Deadline()
	if !ok {
		return Result{}, errors.New("missing deadline")
	}
	d.mu.Lock()
	call := len(d.deadlines)
	d.deadlines = append(d.deadlines, dl)
	d.mu.Unlock()
	if call == 0 {
		time.Sleep(25 * time.Millisecond)
		return Result{Language: "fr", Segments: []Segment{{StartMs: 0, EndMs: 1000, Text: "Bonjour."}}}, nil
	}
	return Result{Language: "de", Segments: []Segment{{StartMs: 0, EndMs: 1000, Text: "Hallo."}}}, nil
}

func TestWorkerAllowedLanguagesRetryGetsFreshDeadline(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	wordsClip(t, e)
	e.setConfig(func(c *Config) {
		c.Language = "auto"
		c.Languages = []string{"de", "en"}
	})
	eng := &deadlineEngine{}
	if _, err := e.workerWith(eng).Run(ctx); err != nil {
		t.Fatal(err)
	}
	eng.mu.Lock()
	defer eng.mu.Unlock()
	if len(eng.deadlines) != 2 {
		t.Fatalf("calls = %d, want 2", len(eng.deadlines))
	}
	if !eng.deadlines[1].After(eng.deadlines[0]) {
		t.Fatalf("retry deadline %v is not after first deadline %v", eng.deadlines[1], eng.deadlines[0])
	}
}
