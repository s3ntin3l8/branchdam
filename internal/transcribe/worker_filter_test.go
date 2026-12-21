package transcribe

import (
	"context"
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

func TestWorkerSpeechFilterFallback(t *testing.T) {
	type options struct{ vad, words bool }
	for _, tc := range []struct {
		name       string
		rejectWord bool
		want       []options
	}{
		{name: "engine rejects VAD", want: []options{{true, true}, {false, true}}},
		{name: "engine rejects VAD and words", rejectWord: true, want: []options{{true, true}, {false, true}, {false, false}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			id := wordsClip(t, e)
			requests := make(chan options, 3)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/models" {
					w.WriteHeader(http.StatusOK)
					return
				}
				if err := r.ParseMultipartForm(1 << 20); err != nil {
					t.Errorf("parse form: %v", err)
					http.Error(w, "bad form", http.StatusBadRequest)
					return
				}
				opt := options{
					vad:   r.FormValue("vad_filter") == "true",
					words: slices.Contains(r.MultipartForm.Value["timestamp_granularities[]"], "word"),
				}
				select {
				case requests <- opt:
				default:
					t.Error("more than three transcription requests")
				}
				if opt.vad || (opt.words && tc.rejectWord) {
					http.Error(w, "unsupported option", http.StatusUnprocessableEntity)
					return
				}
				if opt.words {
					_, _ = io.WriteString(w, `{"segments":[{"text":"Hello","start":0,"end":1}],"words":[{"word":"Hello","start":0,"end":1}]}`)
					return
				}
				_, _ = io.WriteString(w, `{"segments":[{"text":"Hello","start":0,"end":1}]}`)
			}))
			defer srv.Close()
			e.setConfig(func(c *Config) {
				c.URL, c.SpeechFilter, c.WordTimestamps = srv.URL, true, true
			})
			worker := e.worker()
			worker.engine = func(c Config) Transcriber { return New(c.URL) }
			stats, err := worker.Run(context.Background())
			if err != nil || stats.Done != 1 {
				t.Fatalf("Run = %+v, %v", stats, err)
			}
			var got []options
			for len(requests) > 0 {
				got = append(got, <-requests)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("requests = %+v, want %+v", got, tc.want)
			}
			tr := e.transcripts()[id]
			if tr.State != "DONE" || tr.FilterVersion != FilterVersion || tr.WordsRequested != 1 || tr.WordsReturned != boolInt(!tc.rejectWord) {
				t.Fatalf("unexpected transcript %+v", tr)
			}
		})
	}
}

func TestWorkerRescansOldFilterVersionOnce(t *testing.T) {
	for _, tc := range []struct {
		name, state, reason string
		dropAll, tooLong    bool
		engineCalls         int
	}{
		{name: "speech remains", state: "DONE", engineCalls: 1},
		{name: "all segments dropped", state: "SKIPPED", reason: "no speech detected", dropAll: true, engineCalls: 1},
		{name: "duration cap prevents rescan", state: "SKIPPED", reason: "longer than 2 minutes", tooLong: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			e := newEnv(t)
			id := wordsClip(t, e)
			e.tx(func(q *sqlcgen.Queries) error {
				if err := q.InsertTranscriptSegment(ctx, sqlcgen.InsertTranscriptSegmentParams{
					NodeID: id, EndMs: 1000, Text: "hallucination",
				}); err != nil {
					return err
				}
				if err := q.InsertTranscriptWord(ctx, sqlcgen.InsertTranscriptWordParams{
					NodeID: id, EndMs: 1000, Word: "hallucination",
				}); err != nil {
					return err
				}
				return q.UpsertTranscript(ctx, sqlcgen.UpsertTranscriptParams{
					NodeID: id, Model: DefaultModel, State: "DONE", Stamp: "1000:100",
					WordsRequested: 1, WordsReturned: 1, FilterVersion: 0,
				})
			})
			reader, err := sql.Open("sqlite3", "file:"+e.dbPath+"?mode=ro")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = reader.Close() }()
			ftsRows := func() int {
				t.Helper()
				var count int
				err := reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM transcript_fts WHERE rowid = ?", id).Scan(&count)
				if err != nil {
					t.Fatal(err)
				}
				return count
			}
			if ftsRows() != 1 {
				t.Fatal("legacy transcript missing from FTS")
			}
			e.engine.dropAll = tc.dropAll
			if tc.tooLong {
				e.probe.infos[filepath.Join(e.root, "archive", "talk.mp4")] = MediaInfo{HasAudio: true, DurationSeconds: 180}
				e.setConfig(func(c *Config) { c.MaxDurationMin = 2 })
			}
			w := e.worker()
			if _, err := w.Run(ctx); err != nil {
				t.Fatal(err)
			}
			tr := e.transcripts()[id]
			if tr.State != tc.state || tr.FilterVersion != FilterVersion {
				t.Fatalf("transcript = %+v, want %s at version %d", tr, tc.state, FilterVersion)
			}
			if tc.state == "SKIPPED" {
				if tr.Error != tc.reason || len(e.segments(id)) != 0 || len(e.words(id)) != 0 || ftsRows() != 0 {
					t.Fatalf("the skipped result left transcript data behind or has the wrong reason: %+v", tr)
				}
			} else if segments := e.segments(id); len(segments) != 2 || segments[0].Text != "Guten Tag." {
				t.Fatalf("rescan segments = %+v", segments)
			}
			if s, err := w.Run(ctx); err != nil || s != (Stats{}) || e.engine.callCount() != tc.engineCalls {
				t.Fatalf("second pass = %+v, %v, engine calls = %d", s, err, e.engine.callCount())
			}
		})
	}
}

func TestWorkerSpeechFilterChangeStopsActivePass(t *testing.T) {
	e := newEnv(t)
	wordsClip(t, e)
	second := filepath.Join(e.root, "archive", "second.mp4")
	if err := os.WriteFile(second, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.node(second, MediaInfo{HasAudio: true})
	e.setConfig(func(c *Config) { c.SpeechFilter = true })
	w := e.worker()
	w.notify = func() { e.setConfig(func(c *Config) { c.SpeechFilter = false }) }

	ctx := context.Background()
	if stats, err := w.Run(ctx); err != nil || stats.Done != 1 {
		t.Fatalf("first pass = %+v, %v; want one clip before the setting changed", stats, err)
	}
	if stats, err := w.Run(ctx); err != nil || stats.Done != 1 {
		t.Fatalf("second pass = %+v, %v; want remaining clip with VAD disabled", stats, err)
	}
	if got := e.engine.filtersAsked; !slices.Equal(got, []bool{true, false}) {
		t.Errorf("VAD requested per clip = %v, want [true false]", got)
	}
}
