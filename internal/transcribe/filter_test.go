package transcribe

import (
	"slices"
	"testing"
)

func TestFilterSpeech(t *testing.T) {
	for _, tc := range []struct {
		name     string
		segments []Segment
		want     []string
	}{
		{
			name:     "silence and low confidence",
			segments: []Segment{{Text: "invented", NoSpeechProb: new(0.61), AvgLogprob: new(-1.01)}},
		},
		{
			name:     "high compression",
			segments: []Segment{{Text: "invented", CompressionRatio: new(2.41)}},
		},
		{
			name: "strict thresholds and required fields",
			segments: []Segment{
				{Text: "no probability", AvgLogprob: new(-2.0)},
				{Text: "no log probability", NoSpeechProb: new(0.9)},
				{Text: "zero log probability", NoSpeechProb: new(0.9), AvgLogprob: new(0.0)},
				{Text: "probability at threshold", NoSpeechProb: new(0.6), AvgLogprob: new(-2.0)},
				{Text: "log probability at threshold", NoSpeechProb: new(0.9), AvgLogprob: new(-1.0)},
				{Text: "compression at threshold", CompressionRatio: new(2.4)},
			},
			want: []string{"no probability", "no log probability", "zero log probability",
				"probability at threshold", "log probability at threshold", "compression at threshold"},
		},
		{
			name: "five identical lines keep two and a different line resets the run",
			segments: []Segment{{Text: "Nö."}, {Text: "  nö? "}, {Text: "NÖ!"}, {Text: "…nö"}, {Text: "nö"},
				{Text: "Actually"}, {Text: "nö"}},
			want: []string{"Nö.", "  nö? ", "Actually", "nö"},
		},
		{
			name:     "two speakers saying the same word",
			segments: []Segment{{Text: "Yes."}, {Text: "Yes!"}},
			want:     []string{"Yes.", "Yes!"},
		},
		{
			name:     "low quality line leaves the previous kept line in place",
			segments: []Segment{{Text: "Yes"}, {Text: "Yes"}, {Text: "No", CompressionRatio: new(3.0)}, {Text: "Yes"}},
			want:     []string{"Yes", "Yes"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			segments, _ := filterSpeech(tc.segments, nil)
			var got []string
			for _, seg := range segments {
				got = append(got, seg.Text)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("kept %q, want %q", got, tc.want)
			}
		})
	}
}

func TestFilterSpeechDropsWordsByStart(t *testing.T) {
	compression := 3.0
	segments := []Segment{
		{StartMs: 200, EndMs: 300, Text: "nested", CompressionRatio: &compression},
		{StartMs: 100, EndMs: 400, Text: "suspect", CompressionRatio: &compression},
		{StartMs: 0, EndMs: 100, Text: "valid"},
		{StartMs: 400, EndMs: 500, Text: "also valid"},
	}
	words := []Word{
		{StartMs: 99, EndMs: 110, Word: "before"},
		{StartMs: 400, EndMs: 420, Word: "after"},
		{StartMs: 100, EndMs: 110, Word: "at start"},
		{StartMs: 350, EndMs: 410, Word: "inside"},
	}
	kept, keptWords := filterSpeech(segments, words)
	if !slices.Equal(kept, segments[2:]) || !slices.Equal(keptWords, words[:2]) {
		t.Fatalf("kept segments %+v and words %+v", kept, keptWords)
	}
	if segments[0].StartMs != 200 || segments[0].EndMs != 300 {
		t.Fatalf("filter modified input spans: %+v", segments)
	}
}
