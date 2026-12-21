package summarize

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/llm"
	"github.com/s3ntin3l8/branchdam/internal/secrets"
)

// fakeChat answers every chat call with reply (or err) and records the
// requests.
type fakeChat struct {
	mu       sync.Mutex
	reply    func(messages []llm.Message) string
	err      error
	down     bool
	pings    int
	requests [][]llm.Message
}

func (f *fakeChat) Ping(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pings++
	if f.down {
		return fmt.Errorf("ping: %w", llm.ErrUnavailable)
	}
	return nil
}

func (f *fakeChat) Chat(_ context.Context, _ string, messages []llm.Message, _ int) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, messages)
	if f.err != nil {
		return "", f.err
	}
	return f.reply(messages), nil
}

func (f *fakeChat) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests) + f.pings
}

const goodReply = "```json\n" + `{"summary":"Eine Begruessung und der Wetterbericht.","chapters":[` +
	`{"startMs":0,"title":"Begruessung"},{"startMs":3400,"title":"Wetter"},{"startMs":1234,"title":"Erfunden"},{"startMs":"3400","title":"String"}]}` + "\n```"

const weatherSegment = "Morgen regnet es, aber am Nachmittag scheint wieder die Sonne."

type env struct {
	t     *testing.T
	db    *db.DB
	locID int64
	n     int
	cfgMu sync.Mutex
	cfg   llm.Config
	chat  *fakeChat
}

func newEnv(t *testing.T) *env {
	t.Helper()
	database, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "summarize.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	e := &env{
		t: t, db: database,
		cfg:  llm.Config{Enabled: true, BaseURL: "http://ollama:11434", Model: "qwen2.5:7b", SummariesEnabled: true},
		chat: &fakeChat{reply: func([]llm.Message) string { return goodReply }},
	}
	e.tx(func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name: "archive", RootPath: "/srv/archive", Tier: "TIER3_MASTER_ARCHIVE",
		})
		e.locID = loc.ID
		return err
	})
	return e
}

func (e *env) config() llm.Config {
	e.cfgMu.Lock()
	defer e.cfgMu.Unlock()
	return e.cfg
}

func (e *env) setConfig(fn func(*llm.Config)) {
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

// transcribed registers a live node at path with a DONE German transcript
// of two segments (starts 0 and 3400).
func (e *env) transcribed(path string) int64 {
	e.t.Helper()
	e.n++
	var id int64
	ctx := context.Background()
	e.tx(func(q *sqlcgen.Queries) error {
		n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: fmt.Sprintf("n-%d", e.n), StorageLocationID: e.locID, FilePath: path,
			FileName: filepath.Base(path), FileExt: filepath.Ext(path), SizeBytes: 100, MtimeUnix: 1000,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		id = n.ID
		for _, s := range []sqlcgen.InsertTranscriptSegmentParams{
			{NodeID: id, StartMs: 0, EndMs: 3200, Text: "Guten Tag."},
			{NodeID: id, StartMs: 3400, EndMs: 6100, Text: weatherSegment},
		} {
			if err := q.InsertTranscriptSegment(ctx, s); err != nil {
				return err
			}
		}
		return q.UpsertTranscript(ctx, sqlcgen.UpsertTranscriptParams{
			NodeID: id, Language: "de", Model: "whisper", Stamp: "1000:100", State: "DONE",
		})
	})
	return id
}

func (e *env) retranscribe(id int64, stamp, model string) {
	e.tx(func(q *sqlcgen.Queries) error {
		return q.UpsertTranscript(context.Background(), sqlcgen.UpsertTranscriptParams{
			NodeID: id, Language: "de", Model: model, Stamp: stamp, State: "DONE",
		})
	})
}

// stamp is the node's current summary stamp (transcript version).
func (e *env) stamp(id int64) string {
	e.t.Helper()
	cur, err := e.db.Reader.GetTranscriptStamp(context.Background(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	return cur.Stamp
}

func (e *env) worker() *Worker {
	return NewWorker(e.db, e.config, nil, WithChatter(func(llm.Config) Chatter { return e.chat }))
}

func (e *env) run() Stats {
	e.t.Helper()
	stats, err := e.worker().Run(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	return stats
}

func (e *env) summary(id int64) (sqlcgen.TranscriptSummary, bool) {
	e.t.Helper()
	s, err := e.db.Reader.GetTranscriptSummary(context.Background(), id)
	if err != nil {
		return s, false
	}
	return s, true
}

func TestWorkerWritesSummaryAndValidChapters(t *testing.T) {
	e := newEnv(t)
	id := e.transcribed("/srv/archive/2024/clip.mp4")
	notified := 0
	w := NewWorker(e.db, e.config, nil,
		WithChatter(func(llm.Config) Chatter { return e.chat }),
		WithNotify(func() { notified++ }))
	stats, err := w.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats.Done != 1 || notified != 1 {
		t.Fatalf("stats = %+v notified = %d", stats, notified)
	}
	s, ok := e.summary(id)
	if !ok || s.State != "DONE" || s.Model != "qwen2.5:7b" || s.Stamp != e.stamp(id) || !strings.HasPrefix(s.Stamp, "1000:100|whisper|") {
		t.Fatalf("summary row = %+v", s)
	}
	if s.Summary != "Eine Begruessung und der Wetterbericht." {
		t.Errorf("summary = %q", s.Summary)
	}
	var chapters []Chapter
	if err := json.Unmarshal([]byte(s.Chapters), &chapters); err != nil {
		t.Fatal(err)
	}
	// 1234 is not a segment start and "3400" is not an integer: both dropped.
	want := []Chapter{{StartMs: 0, Title: "Begruessung"}, {StartMs: 3400, Title: "Wetter"}}
	if fmt.Sprint(chapters) != fmt.Sprint(want) {
		t.Errorf("chapters = %+v, want %+v", chapters, want)
	}
	// The German transcript asks for a German summary.
	if !strings.Contains(e.chat.requests[0][0].Content, "in German") {
		t.Errorf("system prompt does not ask for German: %q", e.chat.requests[0][0].Content)
	}
	// Done: a second pass sends nothing more.
	before := len(e.chat.requests)
	e.run()
	if len(e.chat.requests) != before {
		t.Error("second pass re-summarised a current summary")
	}
}

func TestWorkerSendsNothingUnlessBothSwitchesOn(t *testing.T) {
	for name, fn := range map[string]func(*llm.Config){
		"llm.enabled off":           func(c *llm.Config) { c.Enabled = false },
		"llm.summaries.enabled off": func(c *llm.Config) { c.SummariesEnabled = false },
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			id := e.transcribed("/srv/archive/clip.mp4")
			e.setConfig(fn)
			e.run()
			if e.chat.calls() != 0 {
				t.Errorf("%d calls reached the endpoint", e.chat.calls())
			}
			if _, ok := e.summary(id); ok {
				t.Error("a summary row was written")
			}
		})
	}
}

func TestWorkerStopsWhenSwitchedOffMidPass(t *testing.T) {
	e := newEnv(t)
	first := e.transcribed("/srv/archive/a.mp4")
	second := e.transcribed("/srv/archive/b.mp4")
	e.chat.reply = func([]llm.Message) string {
		// The owner turns summaries off while the first call runs.
		e.setConfig(func(c *llm.Config) { c.SummariesEnabled = false })
		return goodReply
	}
	e.run()
	if len(e.chat.requests) != 1 {
		t.Errorf("%d chat calls, want 1 (nothing after the switch went off)", len(e.chat.requests))
	}
	// Nothing is written once the switch is off, not even the reply that
	// was already under way.
	for _, id := range []int64{first, second} {
		if _, ok := e.summary(id); ok {
			t.Errorf("node %d: summary written after the switch went off", id)
		}
	}
}

func TestWorkerFailedIsRetriedThenStops(t *testing.T) {
	e := newEnv(t)
	id := e.transcribed("/srv/archive/clip.mp4")
	e.chat.reply = func([]llm.Message) string { return "Sorry, I cannot do that." }
	for i := 1; i <= MaxAttempts; i++ {
		if stats := e.run(); stats.Failed != 1 {
			t.Fatalf("run %d: stats = %+v", i, stats)
		}
		s, _ := e.summary(id)
		if s.State != "FAILED" || s.Attempts != int64(i) || s.Error == "" {
			t.Fatalf("run %d: row = %+v", i, s)
		}
	}
	before := len(e.chat.requests)
	e.run()
	if len(e.chat.requests) != before {
		t.Error("retried past MaxAttempts")
	}
	// A new transcript stamp gives it fresh attempts.
	e.chat.reply = func([]llm.Message) string { return goodReply }
	e.retranscribe(id, "2000:100", "whisper")
	e.run()
	if s, _ := e.summary(id); s.State != "DONE" || s.Attempts != 0 {
		t.Errorf("after retranscription: row = %+v", s)
	}
}

// pingDownAfterFirst passes the pass-start health check and fails every
// later one: the endpoint went down during the pass.
type pingDownAfterFirst struct {
	*fakeChat
	n int
}

func (p *pingDownAfterFirst) Ping(ctx context.Context) error {
	p.n++
	if p.n > 1 {
		return fmt.Errorf("ping: %w", llm.ErrUnavailable)
	}
	return nil
}

func TestWorkerUnavailableRecordsNothing(t *testing.T) {
	e := newEnv(t)
	id := e.transcribed("/srv/archive/clip.mp4")
	e.chat.err = fmt.Errorf("x: %w", llm.ErrUnavailable)
	down := &pingDownAfterFirst{fakeChat: e.chat}
	w := NewWorker(e.db, e.config, nil, WithChatter(func(llm.Config) Chatter { return down }))
	if _, err := w.Run(context.Background()); !errors.Is(err, llm.ErrUnavailable) {
		t.Fatalf("Run err = %v, want ErrUnavailable", err)
	}
	if _, ok := e.summary(id); ok {
		t.Error("an unavailable endpoint recorded a row")
	}
}

// A timeout or 5xx on one transcript while the endpoint stays healthy is
// that transcript's FAILED, so it cannot stall the nodes after it.
func TestWorkerPerTranscriptFailureDoesNotStallPass(t *testing.T) {
	e := newEnv(t)
	first := e.transcribed("/srv/archive/long.mp4")
	second := e.transcribed("/srv/archive/short.mp4")
	e.chat.reply = func(m []llm.Message) string { return goodReply }
	calls := 0
	failFirst := &failingFirstChat{fakeChat: e.chat, calls: &calls}
	w := NewWorker(e.db, e.config, nil, WithChatter(func(llm.Config) Chatter { return failFirst }))
	stats, err := w.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats.Failed != 1 || stats.Done != 1 {
		t.Errorf("stats = %+v, want 1 failed and 1 done", stats)
	}
	if s, _ := e.summary(first); s.State != "FAILED" || s.Attempts != 1 {
		t.Errorf("first row = %+v", s)
	}
	if s, _ := e.summary(second); s.State != "DONE" {
		t.Errorf("second row = %+v", s)
	}
}

// A busy endpoint (a model swap, a queueing proxy shedding load) records
// nothing and uses no attempt; a later pass summarises the transcript.
func TestWorkerBusyEndpointKeepsAttempts(t *testing.T) {
	e := newEnv(t)
	id := e.transcribed("/srv/archive/clip.mp4")
	e.chat.err = fmt.Errorf("%w: %w: chat status 400: Model unloaded.", llm.ErrUnavailable, llm.ErrBusy)
	for i := 0; i < MaxAttempts+1; i++ {
		if _, err := e.worker().Run(context.Background()); !errors.Is(err, llm.ErrBusy) {
			t.Fatalf("run %d: err = %v, want ErrBusy", i, err)
		}
	}
	if s, ok := e.summary(id); ok {
		t.Errorf("a busy endpoint recorded %+v", s)
	}
	e.chat.err = nil
	e.run()
	if s, _ := e.summary(id); s.State != "DONE" || s.Attempts != 0 {
		t.Errorf("after the endpoint recovered: row = %+v", s)
	}
}

// A rate limit (or a bad key) while /v1/models still answers is not the
// transcript's fault: nothing is recorded and no retry is used up.
func TestWorkerRateLimitBurnsNoRetries(t *testing.T) {
	e := newEnv(t)
	id := e.transcribed("/srv/archive/clip.mp4")
	e.chat.err = fmt.Errorf("%w: %w: chat status 429", llm.ErrUnavailable, llm.ErrRejected)
	for i := 0; i < MaxAttempts+1; i++ {
		if _, err := e.worker().Run(context.Background()); !errors.Is(err, llm.ErrRejected) {
			t.Fatalf("run %d: err = %v, want ErrRejected", i, err)
		}
	}
	if s, ok := e.summary(id); ok {
		t.Errorf("a rate limit recorded %+v", s)
	}
	e.chat.err = nil
	e.run()
	if s, _ := e.summary(id); s.State != "DONE" {
		t.Errorf("after the limit lifted: row = %+v", s)
	}
}

type failingFirstChat struct {
	*fakeChat
	calls *int
}

func (f *failingFirstChat) Chat(ctx context.Context, model string, m []llm.Message, n int) (string, error) {
	*f.calls++
	if *f.calls == 1 {
		return "", fmt.Errorf("%w: context deadline exceeded", llm.ErrUnavailable)
	}
	return f.fakeChat.Chat(ctx, model, m, n)
}

func TestWorkerRequeuesAfterTranscriptChanges(t *testing.T) {
	e := newEnv(t)
	id := e.transcribed("/srv/archive/clip.mp4")
	e.run()
	for _, step := range []struct{ stamp, model string }{
		{"2000:100", "whisper"},       // the file changed
		{"2000:100", "whisper-large"}, // retranscribed by another engine model
	} {
		e.retranscribe(id, step.stamp, step.model)
		before := len(e.chat.requests)
		e.run()
		s, _ := e.summary(id)
		if len(e.chat.requests) != before+1 || s.Stamp != e.stamp(id) || !strings.HasPrefix(s.Stamp, step.stamp+"|"+step.model+"|") {
			t.Errorf("after %v: calls %d->%d, row = %+v", step, before, len(e.chat.requests), s)
		}
	}
	// Another LLM model also regenerates.
	e.setConfig(func(c *llm.Config) { c.Model = "llama3.1:8b" })
	e.run()
	if s, _ := e.summary(id); s.Model != "llama3.1:8b" {
		t.Errorf("after model change: row = %+v", s)
	}
}

func TestWorkerDoesNotRegenerateDeletedSummary(t *testing.T) {
	e := newEnv(t)
	id := e.transcribed("/srv/archive/clip.mp4")
	e.run()
	e.tx(func(q *sqlcgen.Queries) error {
		return q.MarkTranscriptSummaryDeleted(context.Background(), sqlcgen.MarkTranscriptSummaryDeletedParams{
			NodeID: id, Stamp: e.stamp(id),
		})
	})
	before := len(e.chat.requests)
	e.run()
	e.setConfig(func(c *llm.Config) { c.Model = "llama3.1:8b" })
	e.run()
	if len(e.chat.requests) != before {
		t.Error("a deleted summary was regenerated for the same transcript")
	}
	if s, _ := e.summary(id); s.State != "DELETED" || s.Summary != "" {
		t.Errorf("row = %+v", s)
	}
	// A new transcript lifts the tombstone.
	e.retranscribe(id, "2000:100", "whisper")
	e.run()
	if s, _ := e.summary(id); s.State != "DONE" {
		t.Errorf("after retranscription: row = %+v", s)
	}
}

func TestDeleteDuringCallWins(t *testing.T) {
	e := newEnv(t)
	id := e.transcribed("/srv/archive/clip.mp4")
	e.chat.reply = func([]llm.Message) string {
		// The user removes the (pending) summary while the call runs.
		if err := e.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			return q.MarkTranscriptSummaryDeleted(context.Background(), sqlcgen.MarkTranscriptSummaryDeletedParams{
				NodeID: id, Stamp: e.stamp(id),
			})
		}); err != nil {
			t.Error(err)
		}
		return goodReply
	}
	e.run()
	if s, _ := e.summary(id); s.State != "DELETED" {
		t.Errorf("row = %+v, want the DELETED tombstone kept", s)
	}
}

func TestWorkerChunksLongTranscript(t *testing.T) {
	e := newEnv(t)
	id := e.transcribed("/srv/archive/long.mp4")
	ctx := context.Background()
	e.tx(func(q *sqlcgen.Queries) error {
		long := strings.Repeat("Wort ", 400)
		for i := 1; i <= 80; i++ {
			if err := q.InsertTranscriptSegment(ctx, sqlcgen.InsertTranscriptSegmentParams{
				NodeID: id, StartMs: int64(10000 * i), EndMs: int64(10000*i + 5000), Text: long,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	e.chat.reply = func(m []llm.Message) string {
		if strings.Contains(m[0].Content, "combine") {
			return `{"summary":"Gesamt."}`
		}
		return `{"summary":"Teil.","chapters":[{"startMs":10000,"title":"Eins"}]}`
	}
	e.run()
	s, _ := e.summary(id)
	if s.State != "DONE" || s.Summary != "Gesamt." {
		t.Fatalf("row = %+v", s)
	}
	if n := len(e.chat.requests); n < 3 {
		t.Errorf("%d calls, want several chunks plus a combine call", n)
	}
	for _, req := range e.chat.requests {
		if len(req[1].Content) > ChunkChars+500 {
			t.Errorf("request of %d chars exceeds the chunk budget", len(req[1].Content))
		}
	}
}

// A chunk whose reply carries no summary fails the whole transcript: the
// first chunk's summary must never be stored as the recording's.
func TestWorkerChunkWithoutSummaryFails(t *testing.T) {
	e := newEnv(t)
	id := e.transcribed("/srv/archive/long.mp4")
	ctx := context.Background()
	e.tx(func(q *sqlcgen.Queries) error {
		long := strings.Repeat("Wort ", 400)
		for i := 1; i <= 80; i++ {
			if err := q.InsertTranscriptSegment(ctx, sqlcgen.InsertTranscriptSegmentParams{
				NodeID: id, StartMs: int64(10000 * i), EndMs: int64(10000*i + 5000), Text: long,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	first := true
	e.chat.reply = func(m []llm.Message) string {
		if strings.Contains(m[0].Content, "combine") {
			t.Error("combine call issued although a chunk had no summary")
			return `{"summary":"Gesamt."}`
		}
		if first {
			first = false
			return `{"summary":"Nur der erste Teil."}`
		}
		return `{"chapters":[{"startMs":10000,"title":"Eins"}]}`
	}
	e.run()
	s, _ := e.summary(id)
	if s.State != "FAILED" || s.Summary != "" || !strings.Contains(s.Error, "has no summary") {
		t.Fatalf("row = %+v, want FAILED for the chunk without a summary", s)
	}
}

// The request body holds only transcript text, segment start times and the
// file name: no directory path (here naming a family), no person names, no
// other metadata. Every line of the user message must be one of those.
func TestRequestBodyCarriesOnlyAllowedData(t *testing.T) {
	e := newEnv(t)
	id := e.transcribed("/srv/archive/Private Folder/Familie Mueller/clip.mp4")
	_ = id
	ctx := context.Background()
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if r.URL.Path == "/v1/models" {
			_, _ = io.WriteString(w, `{"data":[]}`)
			return
		}
		bodies = append(bodies, string(raw))
		resp, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": goodReply}}}})
		_, _ = w.Write(resp)
	}))
	defer srv.Close()
	e.setConfig(func(c *llm.Config) { c.BaseURL = srv.URL })
	w := NewWorker(e.db, e.config, nil) // the production client
	if _, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 1 {
		t.Fatalf("%d requests, want 1", len(bodies))
	}
	var req struct {
		Model    string        `json:"model"`
		Messages []llm.Message `json:"messages"`
	}
	if err := json.Unmarshal([]byte(bodies[0]), &req); err != nil {
		t.Fatal(err)
	}
	for _, banned := range []string{"Private Folder", "Familie Mueller", "/srv/archive"} {
		if strings.Contains(bodies[0], banned) {
			t.Errorf("request body contains %q", banned)
		}
	}
	if len(req.Messages) != 2 || req.Messages[0].Role != "system" || req.Messages[1].Role != "user" {
		t.Fatalf("messages = %+v", req.Messages)
	}
	allowed := regexp.MustCompile(`^(File name: clip\.mp4|Transcript:|\[0\] Guten Tag\.|\[3400\] ` + regexp.QuoteMeta(weatherSegment) + `)$`)
	for _, line := range strings.Split(strings.TrimSpace(req.Messages[1].Content), "\n") {
		if !allowed.MatchString(line) {
			t.Errorf("user message line %q is not transcript text, a segment time or the file name", line)
		}
	}
}

func TestChunksRespectBudget(t *testing.T) {
	segs := []sqlcgen.ListTranscriptSegmentsRow{
		{StartMs: 0, Text: "aaaa"}, {StartMs: 10, Text: "bbbb"}, {StartMs: 20, Text: strings.Repeat("c", 50)},
	}
	got := Chunks(segs, 22)
	if len(got) != 2 || got[0] != "[0] aaaa\n[10] bbbb\n" {
		t.Errorf("chunks = %q", got)
	}
}

func testSecretBox(t *testing.T) *secrets.Box {
	t.Helper()
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	box, err := secrets.NewBox(base64.StdEncoding.EncodeToString(raw))
	if err != nil {
		t.Fatal(err)
	}
	return box
}

func TestFingerprintRequeuesOnURLAndKeyChange(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	id := e.transcribed("/archive/clip.mp4")

	// Disabled worker writes nothing.
	e.setConfig(func(c *llm.Config) { c.Enabled = false })
	var logBuf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logBuf, nil))
	box := testSecretBox(t)
	w := NewWorker(e.db, e.config, log,
		WithChatter(func(llm.Config) Chatter { return e.chat }),
		WithSecretBox(box))
	if _, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Reader.GetWorkerFingerprint(ctx, db.WorkerSummaries); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("disabled worker GetWorkerFingerprint err = %v, want sql.ErrNoRows", err)
	}

	// Enable with secret key "sk-wrong-secret" and fail to MaxAttempts.
	const wrongKey = "sk-wrong-secret-value"
	const rightKey = "sk-right-secret-value"
	e.setConfig(func(c *llm.Config) {
		c.Enabled = true
		c.APIKey = wrongKey
	})
	e.chat.err = errors.New("http 401 unauthorized")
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
	e.chat.pings = 0
	e.chat.requests = nil
	wRestart := NewWorker(e.db, e.config, log,
		WithChatter(func(llm.Config) Chatter { return e.chat }),
		WithSecretBox(box))
	if stats, err := wRestart.Run(ctx); err != nil {
		t.Fatal(err)
	} else if stats.Done != 0 || stats.Failed != 0 || len(e.chat.requests) != 0 {
		t.Fatalf("restart with unchanged config ran engine: stats=%+v reqs=%d", stats, len(e.chat.requests))
	}

	// With secret box configured, changing ONLY the API key re-queues and succeeds.
	e.chat.err = nil
	e.setConfig(func(c *llm.Config) { c.APIKey = rightKey })
	stats, err := wRestart.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Done != 1 {
		t.Fatalf("stats.Done = %d after API key change, want 1", stats.Done)
	}
	if s, ok := e.summary(id); !ok || s.State != "DONE" {
		t.Fatalf("summary = %+v ok=%v, want DONE", s, ok)
	}

	// Neither worker_fingerprints nor logs may contain any key or unkeyed SHA-256 of it.
	storedFP, err := e.db.Reader.GetWorkerFingerprint(ctx, db.WorkerSummaries)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{wrongKey, rightKey} {
		sum := sha256.Sum256([]byte(secret))
		plainHash := hex.EncodeToString(sum[:])
		for _, hay := range []string{storedFP, logBuf.String()} {
			if strings.Contains(hay, secret) || strings.Contains(hay, plainHash) {
				t.Fatalf("secret material or unkeyed hash leaked into %q", hay)
			}
		}
	}
}

func TestFingerprintWithoutSecretBoxTracksKeyPresenceOnly(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	id := e.transcribed("/archive/clip2.mp4")

	e.setConfig(func(c *llm.Config) { c.APIKey = "sk-first" })
	w := NewWorker(e.db, e.config, nil, WithChatter(func(llm.Config) Chatter { return e.chat }))
	e.chat.err = errors.New("http 401 unauthorized")
	for range MaxAttempts {
		if _, err := w.Run(ctx); err != nil {
			t.Fatal(err)
		}
	}

	// Without a secret box, rotating between two non-empty keys does NOT re-queue.
	e.chat.err = nil
	e.setConfig(func(c *llm.Config) { c.APIKey = "sk-second" })
	if stats, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	} else if stats.Done != 0 {
		t.Fatalf("stats.Done = %d without secret box on key rotation, want 0", stats.Done)
	}

	// Removing the key changes presence state ("set" -> "none") and DOES re-queue.
	e.setConfig(func(c *llm.Config) { c.APIKey = "" })
	stats, err := w.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Done != 1 {
		t.Fatalf("stats.Done = %d after removing API key, want 1", stats.Done)
	}
	if s, ok := e.summary(id); !ok || s.State != "DONE" {
		t.Fatalf("summary = %+v ok=%v, want DONE", s, ok)
	}

	// Changing BaseURL also re-queues.
	id2 := e.transcribed("/archive/clip3.mp4")
	e.chat.err = errors.New("http 404")
	for range MaxAttempts {
		if _, err := w.Run(ctx); err != nil {
			t.Fatal(err)
		}
	}
	e.chat.err = nil
	e.setConfig(func(c *llm.Config) { c.BaseURL = "http://llm-fixed.invalid:8000" })
	stats, err = w.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Done != 1 {
		t.Fatalf("stats.Done = %d after BaseURL change, want 1", stats.Done)
	}
	if s, ok := e.summary(id2); !ok || s.State != "DONE" {
		t.Fatalf("summary = %+v ok=%v, want DONE", s, ok)
	}
}

// gateChat blocks every Chat call until released and tracks how many are in
// flight at once.
type gateChat struct {
	fakeChat
	inflight, peak int
	started        chan struct{}
	release        chan struct{}
	onChat         func(n int) error
	count          int
}

func newGateChat() *gateChat {
	g := &gateChat{started: make(chan struct{}, 64), release: make(chan struct{})}
	g.reply = func([]llm.Message) string { return goodReply }
	return g
}

func (g *gateChat) Chat(ctx context.Context, _ string, _ []llm.Message, _ int) (string, error) {
	g.mu.Lock()
	g.count++
	n := g.count
	g.inflight++
	if g.inflight > g.peak {
		g.peak = g.inflight
	}
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		g.inflight--
		g.mu.Unlock()
	}()
	g.started <- struct{}{}
	if g.onChat != nil {
		if err := g.onChat(n); err != nil {
			return "", err
		}
	}
	select {
	case <-g.release:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	return goodReply, nil
}

func (g *gateChat) peakInflight() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.peak
}

func (e *env) gatedWorker(g *gateChat) *Worker {
	return NewWorker(e.db, e.config, nil, WithChatter(func(llm.Config) Chatter { return g }))
}

func waitStarted(t *testing.T, g *gateChat, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		select {
		case <-g.started:
		case <-time.After(5 * time.Second):
			t.Fatalf("only %d of %d chat calls started", i, n)
		}
	}
}

func runAsync(w *Worker) chan error {
	done := make(chan error, 1)
	go func() {
		_, err := w.Run(context.Background())
		done <- err
	}()
	return done
}

func TestWorkerConcurrencyBoundsInFlightCalls(t *testing.T) {
	e := newEnv(t)
	e.setConfig(func(c *llm.Config) { c.SummaryConcurrency = 3 })
	ids := make([]int64, 6)
	for i := range ids {
		ids[i] = e.transcribed(fmt.Sprintf("/srv/archive/c%d.mp4", i))
	}
	g := newGateChat()
	done := runAsync(e.gatedWorker(g))
	waitStarted(t, g, 3)
	// A fourth call must not start while three are held.
	select {
	case <-g.started:
		t.Fatal("a fourth call started with concurrency 3")
	case <-time.After(150 * time.Millisecond):
	}
	close(g.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if p := g.peakInflight(); p != 3 {
		t.Errorf("peak in flight = %d, want 3", p)
	}
	for _, id := range ids {
		if s, _ := e.summary(id); s.State != "DONE" {
			t.Errorf("node %d state = %q, want DONE", id, s.State)
		}
	}
}

func TestWorkerConcurrencyOneIsSequential(t *testing.T) {
	e := newEnv(t)
	e.setConfig(func(c *llm.Config) { c.SummaryConcurrency = 1 })
	for i := 0; i < 4; i++ {
		e.transcribed(fmt.Sprintf("/srv/archive/s%d.mp4", i))
	}
	g := newGateChat()
	close(g.release)
	if _, err := e.gatedWorker(g).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if p := g.peakInflight(); p != 1 {
		t.Errorf("peak in flight = %d, want 1", p)
	}
	if g.count != 4 {
		t.Errorf("%d chat calls, want 4", g.count)
	}
}

func TestWorkerConfigChangeStopsConcurrentPass(t *testing.T) {
	e := newEnv(t)
	e.setConfig(func(c *llm.Config) { c.SummaryConcurrency = 2 })
	ids := make([]int64, 6)
	for i := range ids {
		ids[i] = e.transcribed(fmt.Sprintf("/srv/archive/m%d.mp4", i))
	}
	g := newGateChat()
	done := runAsync(e.gatedWorker(g))
	waitStarted(t, g, 2)
	e.setConfig(func(c *llm.Config) { c.SummariesEnabled = false })
	close(g.release)
	if err := <-done; err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	if g.count != 2 {
		t.Errorf("%d chat calls, want 2 (nothing new after the switch went off)", g.count)
	}
	for _, id := range ids {
		if _, ok := e.summary(id); ok {
			t.Errorf("node %d: summary written after the switch went off", id)
		}
	}
}

// A config stop ends the whole pass: later batches are never listed or
// processed, even if the switch reads as on again.
func TestWorkerConfigChangeStopsLaterBatches(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 3; i++ {
		e.transcribed(fmt.Sprintf("/srv/archive/c%d.mp4", i))
	}
	g := newGateChat()
	close(g.release)
	var trip atomic.Bool
	g.onChat = func(n int) error {
		if n == 1 {
			trip.Store(true)
		}
		return nil
	}
	cfgFn := func() llm.Config {
		c := e.config()
		if trip.CompareAndSwap(true, false) {
			c.SummariesEnabled = false // read once: the post-call check
		}
		return c
	}
	w := NewWorker(e.db, cfgFn, nil, WithBatchSize(1), WithChatter(func(llm.Config) Chatter { return g }))
	if _, err := w.Run(context.Background()); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	if g.count != 1 {
		t.Errorf("%d chat calls, want 1 (no later batch after the config stop)", g.count)
	}
}

func TestWorkerBusyFromOneConcurrentCallRecordsNothing(t *testing.T) {
	e := newEnv(t)
	e.setConfig(func(c *llm.Config) { c.SummaryConcurrency = 3 })
	ids := make([]int64, 3)
	for i := range ids {
		ids[i] = e.transcribed(fmt.Sprintf("/srv/archive/b%d.mp4", i))
	}
	g := newGateChat()
	busy := fmt.Errorf("%w: %w: model unloaded", llm.ErrUnavailable, llm.ErrBusy)
	g.onChat = func(n int) error {
		if n == 3 {
			// Wait until the other two are in flight, then fail.
			for {
				g.mu.Lock()
				in := g.inflight
				g.mu.Unlock()
				if in == 3 {
					return busy
				}
				time.Sleep(time.Millisecond)
			}
		}
		return nil
	}
	_, err := e.gatedWorker(g).Run(context.Background())
	if !errors.Is(err, llm.ErrBusy) {
		t.Fatalf("Run = %v, want ErrBusy", err)
	}
	for _, id := range ids {
		if s, ok := e.summary(id); ok {
			t.Errorf("node %d recorded %+v", id, s)
		}
	}
}

// openAIServer answers every chat request with reply and finish reason and
// records the decoded request bodies.
func openAIServer(t *testing.T, finish func(n int) string) (*httptest.Server, *[]map[string]any) {
	t.Helper()
	var mu sync.Mutex
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			_, _ = io.WriteString(w, `{"data":[]}`)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var b map[string]any
		_ = json.Unmarshal(raw, &b)
		mu.Lock()
		bodies = append(bodies, b)
		n := len(bodies)
		mu.Unlock()
		resp, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{
			"message":       map[string]any{"role": "assistant", "content": goodReply},
			"finish_reason": finish(n),
		}}})
		_, _ = w.Write(resp)
	}))
	t.Cleanup(srv.Close)
	return srv, &bodies
}

func TestRequestsCapReplyTokens(t *testing.T) {
	e := newEnv(t)
	id := e.transcribed("/srv/archive/clip.mp4")
	// A transcript longer than one chunk, so Run sends chunk requests and a combine request.
	e.tx(func(q *sqlcgen.Queries) error {
		long := strings.Repeat("Wort ", 400)
		for i := 1; i <= 20; i++ {
			if err := q.InsertTranscriptSegment(context.Background(), sqlcgen.InsertTranscriptSegmentParams{
				NodeID: id, StartMs: int64(10000 * i), EndMs: int64(10000*i + 5000), Text: long,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	srv, bodies := openAIServer(t, func(int) string { return "stop" })
	e.setConfig(func(c *llm.Config) { c.BaseURL = srv.URL })
	if _, err := NewWorker(e.db, e.config, nil).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(*bodies) < 3 {
		t.Fatalf("%d chat requests, want several chunks plus a combine call", len(*bodies))
	}
	for i, b := range *bodies {
		if b["max_tokens"] != float64(MaxReplyTokens) || MaxReplyTokens != 4096 {
			t.Errorf("request %d: max_tokens = %v", i, b["max_tokens"])
		}
	}
}

func TestTruncatedAnswerFailsTranscriptOnly(t *testing.T) {
	e := newEnv(t)
	first := e.transcribed("/srv/archive/runaway.mp4")
	second := e.transcribed("/srv/archive/fine.mp4")
	srv, _ := openAIServer(t, func(n int) string {
		if n == 1 {
			return "length"
		}
		return "stop"
	})
	e.setConfig(func(c *llm.Config) { c.BaseURL = srv.URL })
	stats, err := NewWorker(e.db, e.config, nil).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats.Failed != 1 || stats.Done != 1 {
		t.Errorf("stats = %+v, want 1 failed and 1 done", stats)
	}
	s, _ := e.summary(first)
	if s.State != "FAILED" || s.Attempts != 1 || !strings.Contains(s.Error, "answer exceeded 4096 tokens") {
		t.Errorf("first row = %+v", s)
	}
	if s, _ := e.summary(second); s.State != "DONE" {
		t.Errorf("second row = %+v", s)
	}
}
