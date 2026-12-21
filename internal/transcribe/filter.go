package transcribe

import (
	"cmp"
	"slices"
	"sort"
	"strings"
	"unicode"
)

// FilterVersion identifies the speech filter applied to a transcript.
const FilterVersion = 1

const (
	// Whisper's silence heuristic requires both high no-speech probability
	// and low confidence in the decoded text.
	noSpeechThreshold = 0.6
	logprobThreshold  = -1.0
	// High text compression indicates repetitive decoder output.
	compressionThreshold = 2.4
	// Keep a possible spoken repetition, but discard further identical lines.
	maxIdenticalSegments = 2
)

// filterSpeech removes suspect segments and words starting in their time spans.
// It preserves the input order and leaves both input slices intact.
func filterSpeech(segments []Segment, words []Word) ([]Segment, []Word) {
	var kept, dropped []Segment
	var previous string
	var run int
	for _, seg := range segments {
		silence := seg.NoSpeechProb != nil && seg.AvgLogprob != nil &&
			*seg.NoSpeechProb > noSpeechThreshold && *seg.AvgLogprob < logprobThreshold
		repetitive := seg.CompressionRatio != nil && *seg.CompressionRatio > compressionThreshold
		line := strings.TrimSpace(strings.Map(func(r rune) rune {
			if unicode.IsPunct(r) {
				return -1
			}
			return r
		}, seg.Text))
		sameLine := strings.EqualFold(line, previous)
		if silence || repetitive || (sameLine && run >= maxIdenticalSegments) {
			dropped = append(dropped, seg)
			continue
		}
		if !sameLine {
			run = 0
		}
		run++
		previous = line
		kept = append(kept, seg)
	}
	if len(dropped) == 0 || len(words) == 0 {
		return kept, words
	}

	// Sort the dropped spans by start and accumulate their latest end.
	// This makes it possible to find the first span covering each word's
	// start in logarithmic time, even if engine spans overlap or are unsorted.
	slices.SortFunc(dropped, func(a, b Segment) int { return cmp.Compare(a.StartMs, b.StartMs) })
	for i := 1; i < len(dropped); i++ {
		dropped[i].EndMs = max(dropped[i].EndMs, dropped[i-1].EndMs)
	}
	var keptWords []Word
	for _, word := range words {
		i := sort.Search(len(dropped), func(i int) bool { return dropped[i].EndMs > word.StartMs })
		if i == len(dropped) || dropped[i].StartMs > word.StartMs {
			keptWords = append(keptWords, word)
		}
	}
	return kept, keptWords
}
