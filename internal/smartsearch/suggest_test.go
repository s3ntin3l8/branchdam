package smartsearch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/tags"
)

func basis(dim, k int) []float32 {
	v := make([]float32, dim)
	v[k] = 1
	return v
}

// TestSuggestBand scores a fake vocabulary against a 400-node index: a
// prompt is proposed when it matches 0.5% (2) to 30% (120) of the nodes,
// prompts that already have a rule are skipped, and a prompt the service
// refuses is skipped without failing the run.
func TestSuggestBand(t *testing.T) {
	const dim = 7
	idx := NewIndex()
	idx.Reset(testModel)
	// Nodes per basis direction: 0 in band, 1 too common, 2 too rare,
	// 3 exactly 30%, 4 exactly 0.5%, 5 filler; 6 matches nothing.
	sizes := []int{20, 150, 1, 120, 2, 107}
	id := int64(0)
	for k, n := range sizes {
		for range n {
			id++
			if err := idx.Set(testModel, id, []Frame{{Vec: basis(dim, k)}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if idx.Len() != 400 {
		t.Fatalf("index holds %d nodes", idx.Len())
	}
	vecs := map[string][]float32{
		"in band": basis(dim, 0), "too common": basis(dim, 1), "too rare": basis(dim, 2),
		"upper edge": basis(dim, 3), "lower edge": basis(dim, 4), "nothing": basis(dim, 6),
		"has a rule": basis(dim, 0),
	}
	vocab := []VocabEntry{
		{"in band", "im band"}, {"too common", "zu oft"}, {"too rare", "zu selten"},
		{"upper edge", "obere grenze"}, {"lower edge", "untere grenze"}, {"nothing", "nichts"},
		{"has a rule", "hat regel"}, {"refused", "abgelehnt"},
	}
	encode := func(_ context.Context, text string) ([]float32, error) {
		if v, ok := vecs[text]; ok {
			return v, nil
		}
		return nil, fmt.Errorf("refused %q", text)
	}
	res, err := Suggest(context.Background(), encode, idx, testModel, vocab,
		func(p string) bool { return p == "has a rule" }, 0.5)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range res.Suggestions {
		got = append(got, fmt.Sprintf("%s=%d", s.Prompt, s.MatchCount))
	}
	want := []string{"upper edge=120", "in band=20", "lower edge=2"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("suggestions %v, want %v", got, want)
	}
	if s := res.Suggestions[1]; s.Tag != "im band" || len(s.SampleNodeIDs) != SuggestSamples {
		t.Fatalf("in band: %+v", s)
	}
	if n := len(res.Suggestions[2].SampleNodeIDs); n != 2 {
		t.Fatalf("lower edge carries %d samples, want 2", n)
	}
	if res.Scored != 6 || res.Failed != 1 || res.Skipped != 1 || res.Indexed != 400 {
		t.Fatalf("result counts %+v", res)
	}

	// The service being down aborts the run.
	down := func(context.Context, string) ([]float32, error) { return nil, ErrUnavailable }
	if _, err := Suggest(context.Background(), down, idx, testModel, vocab, nil, 0.5); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("service down: %v", err)
	}
	// An index holding another model's vectors aborts too.
	if _, err := Suggest(context.Background(), encode, idx, "other", vocab, nil, 0.5); !errors.Is(err, ErrModel) {
		t.Fatalf("other model: %v", err)
	}
}

func TestInSuggestBandTinyLibrary(t *testing.T) {
	for _, c := range []struct {
		count, indexed int
		want           bool
	}{{0, 10, false}, {1, 10, true}, {3, 10, true}, {4, 10, false}, {1, 0, false}, {5, 1000, true}, {4, 1000, false}} {
		if got := InSuggestBand(c.count, c.indexed); got != c.want {
			t.Errorf("InSuggestBand(%d, %d) = %v", c.count, c.indexed, got)
		}
	}
}

var vocabPrompt = regexp.MustCompile(`^[a-z0-9][a-z0-9 -]*[a-z0-9]$`)

func TestVocabulary(t *testing.T) {
	vocab := Vocabulary()
	if len(vocab) < 250 || len(vocab) > 400 {
		t.Fatalf("vocabulary has %d entries, want about 300", len(vocab))
	}
	seen := map[string]bool{}
	for _, e := range vocab {
		if !vocabPrompt.MatchString(e.Prompt) {
			t.Errorf("prompt %q: want lowercase ASCII letters, digits, spaces and hyphens", e.Prompt)
		}
		if seen[e.Prompt] {
			t.Errorf("prompt %q listed twice", e.Prompt)
		}
		seen[e.Prompt] = true
		if tag, err := tags.Normalize(e.Tag); err != nil || tag != e.Tag {
			t.Errorf("tag %q for %q does not survive tags.Normalize (%q, %v)", e.Tag, e.Prompt, tag, err)
		}
	}
}

// vocabEncoder answers the prompts it knows and gives every other one a
// vector no node matches.
type vocabEncoder struct{ textEncoder }

func (v vocabEncoder) EncodeText(ctx context.Context, text string) ([]float32, error) {
	if vec, err := v.textEncoder.EncodeText(ctx, text); err == nil {
		return vec, nil
	}
	return []float32{0, 0, 0, 1}, nil
}

// TestSuggestionJob runs the job through the Worker: it is recorded in the
// jobs list, stores the in-band prompts with samples, leaves out prompts
// that already have a rule, and refuses a second job while one runs.
func TestSuggestionJob(t *testing.T) {
	e := newEnv(t)
	beach := []int64{e.indexed("b1.jpg", []float32{1, 0, 0, 0}), e.indexed("b2.jpg", []float32{1, 0, 0, 0})}
	for i := range 8 {
		e.indexed(fmt.Sprintf("s%d.jpg", i), []float32{0, 1, 0, 0})
	}
	enc := vocabEncoder{textEncoder{vecs: map[string][]float32{
		"beach":   {1, 0, 0, 0}, // 2 of 10: in band
		"snow":    {0, 1, 0, 0}, // 8 of 10: too common
		"sunset":  {1, 0, 0, 0}, // in band, but already has a (disabled) rule
		"glacier": {1, 0, 0, 0}, // in band, but a rule has it with stray spaces and capitals
	}}}
	sunset := e.addRule("sonnenuntergang", "sunset", 0.3)
	e.updateRule(sunset, "sonnenuntergang", "sunset", 0.3, 0)
	e.addRule("gletscher", "  Glacier ", 0.3)
	w := e.ruleWorker(enc)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Not started: refused.
	if _, err := w.StartSuggestions(ctx, 0); !errors.Is(err, ErrSuggestOff) {
		t.Fatalf("before start: %v", err)
	}
	w.suggest.ctx = ctx

	jobID, err := w.StartSuggestions(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	w.suggest.wg.Wait()

	job, err := e.db.Reader.GetScanJob(ctx, jobID)
	if err != nil {
		t.Fatal(err)
	}
	if job.Kind != SuggestJobKind || job.State != "COMPLETED" || job.StorageLocationID.Valid {
		t.Fatalf("job %+v", job)
	}
	if want := int64(len(Vocabulary()) - 2); job.FilesSeen != want {
		t.Fatalf("job scored %d prompts, want %d", job.FilesSeen, want)
	}
	rows, err := e.db.Reader.ListTagRuleSuggestions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Prompt != "beach" || rows[0].Tag != "strand" || rows[0].MatchCount != 2 ||
		rows[0].Threshold != DefaultRuleThreshold || rows[0].Model != testModel {
		t.Fatalf("suggestions %+v", rows)
	}
	var samples []int64
	if err := json.Unmarshal([]byte(rows[0].SampleNodeIds), &samples); err != nil {
		t.Fatal(err)
	}
	if len(samples) != 2 || samples[0] != beach[1] || samples[1] != beach[0] {
		t.Fatalf("samples %v, want %v (best first, ties by id descending)", samples, beach)
	}

	// A job already running: refused.
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := q.CreateScanJob(context.Background(), sqlcgen.CreateScanJobParams{Kind: SuggestJobKind})
		return err
	})
	if _, err := w.StartSuggestions(ctx, 0); !errors.Is(err, ErrSuggestRunning) {
		t.Fatalf("second job: %v", err)
	}

	// Shutdown began: refused.
	w.Wait()
	if _, err := w.StartSuggestions(ctx, 0); !errors.Is(err, ErrSuggestOff) {
		t.Fatalf("after Wait: %v", err)
	}
}

func TestPromptKeyMatchesSQLiteFolding(t *testing.T) {
	for in, want := range map[string]string{
		"  Beach ":   "beach",
		"NIGHT City": "night city",
		"\tsnow":     "\tsnow", // SQLite trim() strips spaces only
		"ÜBER":       "Über",   // SQLite lower() folds ASCII only
	} {
		if got := promptKey(in); got != want {
			t.Errorf("promptKey(%q) = %q, want %q", in, got, want)
		}
	}
}
