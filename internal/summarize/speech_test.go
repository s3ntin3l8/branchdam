package summarize

import (
	"context"
	"strings"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/llm"
)

func TestTooLittleSpeech(t *testing.T) {
	tests := []struct {
		name string
		text []string
		want bool
	}{
		{"eleven words", []string{"one two three four five six", "one two three four five"}, true},
		{"twelve words, six distinct", []string{"one two three four five six", "One, two! three? four. FIVE; six."}, false},
		{"thirty repeats", []string{strings.Repeat("yes ", 30)}, true},
		{"five distinct despite case and punctuation", []string{"One one! two TWO? three THREE. four FOUR, five FIVE… one two"}, true},
		{"contractions count as one word each", []string{"I'm we’re they've he’ll she'd you’re"}, true},
		{"apostrophes do not create distinct words", []string{"can't CAN’T cant two TWO three THREE four FOUR five FIVE two"}, true},
		{"Unicode case folding", []string{"Straße STRASSE eins zwei drei vier Straße eins zwei drei vier STRASSE"}, true},
		{"empty transcript", nil, true},
		{"punctuation only", []string{"?!.,", "… — ”"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var segments []sqlcgen.ListTranscriptSegmentsRow
			for _, text := range tt.text {
				segments = append(segments, sqlcgen.ListTranscriptSegmentsRow{Text: text})
			}
			if got := tooLittleSpeech(segments); got != tt.want {
				t.Errorf("tooLittleSpeech(%q) = %t, want %t", tt.text, got, tt.want)
			}
		})
	}
}

func (e *env) replaceSpeech(id int64, text, stamp string) {
	ctx := context.Background()
	e.tx(func(q *sqlcgen.Queries) error {
		if err := q.DeleteTranscriptSegments(ctx, id); err != nil {
			return err
		}
		if err := q.InsertTranscriptSegment(ctx, sqlcgen.InsertTranscriptSegmentParams{
			NodeID: id, StartMs: 0, EndMs: 3200, Text: text,
		}); err != nil {
			return err
		}
		return q.UpsertTranscript(ctx, sqlcgen.UpsertTranscriptParams{
			NodeID: id, Language: "de", Model: "whisper", Stamp: stamp, State: "DONE",
		})
	})
}

func TestWorkerSkipsShortSpeechUntilTranscriptChanges(t *testing.T) {
	e := newEnv(t)
	id := e.transcribed("/srv/archive/short.mp4")
	e.replaceSpeech(id, "Ja, ja!", "2000:100")
	e.chat.down = true
	if stats := e.run(); stats != (Stats{}) || e.chat.calls() != 0 {
		t.Fatalf("short transcript touched the LLM: stats=%+v calls=%d", stats, e.chat.calls())
	}
	skipped, ok := e.summary(id)
	if !ok || skipped.State != "SKIPPED" || skipped.Stamp != e.stamp(id) ||
		skipped.Summary != "" || skipped.Chapters != "[]" || skipped.Error == "" || skipped.Attempts != 0 {
		t.Fatalf("skipped row = %+v", skipped)
	}
	e.setConfig(func(c *llm.Config) { c.Model = "new-model" })
	e.run()
	if row, _ := e.summary(id); row != skipped || e.chat.calls() != 0 {
		t.Fatalf("model change revisited skipped transcript: row=%+v calls=%d", row, e.chat.calls())
	}
	e.chat.down = false
	e.replaceSpeech(id, "Guten Tag. "+weatherSegment, "3000:100")
	if stats := e.run(); stats.Done != 1 || len(e.chat.requests) != 1 {
		t.Fatalf("replacement was not summarised: stats=%+v chats=%d", stats, len(e.chat.requests))
	}
	if row, _ := e.summary(id); row.State != "DONE" || row.Stamp != e.stamp(id) {
		t.Errorf("replacement summary = %+v", row)
	}
}

func TestWorkerChecksLegacySummariesOnce(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	short := e.transcribed("/srv/archive/short.mp4")
	long := e.transcribed("/srv/archive/long.mp4")
	deleted := e.transcribed("/srv/archive/deleted.mp4")
	e.replaceSpeech(short, "Ja, ja!", "2000:100")
	e.replaceSpeech(deleted, "Oh!", "2000:100")
	shortStamp, longStamp, deletedStamp := e.stamp(short), e.stamp(long), e.stamp(deleted)

	e.tx(func(q *sqlcgen.Queries) error {
		for id, stamp := range map[int64]string{short: shortStamp, long: longStamp} {
			if _, err := q.UpsertTranscriptSummary(ctx, sqlcgen.UpsertTranscriptSummaryParams{
				NodeID: id, Stamp: stamp, Summary: "Old summary",
				Chapters: `[{"startMs":0,"title":"Old chapter"}]`, Model: e.config().Model, State: "DONE",
			}); err != nil {
				return err
			}
		}
		return q.MarkTranscriptSummaryDeleted(ctx, sqlcgen.MarkTranscriptSummaryDeletedParams{NodeID: deleted, Stamp: deletedStamp})
	})
	longBefore, _ := e.summary(long)
	tombstone, _ := e.summary(deleted)
	notified := 0
	w := NewWorker(e.db, e.config, nil,
		WithChatter(func(llm.Config) Chatter { return e.chat }),
		WithNotify(func() { notified++ }))
	for range 2 {
		if stats, err := w.Run(ctx); err != nil || stats != (Stats{}) {
			t.Fatalf("legacy check stats=%+v err=%v", stats, err)
		}
	}
	if row, _ := e.summary(short); row.State != "SKIPPED" || row.Stamp != shortStamp || row.Summary != "" || row.Chapters != "[]" {
		t.Errorf("short legacy summary = %+v", row)
	}
	longBefore.SpeechChecked = 1
	if row, _ := e.summary(long); row != longBefore {
		t.Errorf("long legacy summary changed: got %+v, want %+v", row, longBefore)
	}
	if row, _ := e.summary(deleted); row != tombstone || row.State != "DELETED" {
		t.Errorf("tombstone changed: %+v", row)
	}
	backlog, err := e.db.Reader.CountSummaryBacklog(ctx, sqlcgen.CountSummaryBacklogParams{
		Model: e.config().Model, MaxAttempts: MaxAttempts,
	})
	if err != nil || backlog != 0 || notified != 1 || e.chat.calls() != 0 {
		t.Errorf("backlog=%d err=%v notifications=%d LLM requests=%d", backlog, err, notified, e.chat.calls())
	}
}
