package summarize

import (
	"regexp"
	"strings"

	"golang.org/x/text/cases"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// Require enough speech and vocabulary to avoid summarising stray or repeated words.
const (
	minSpeechWords   = 12
	minDistinctWords = 6
)

// Keep combining marks and internal apostrophes with the word.
var speechWord = regexp.MustCompile(`[\p{L}\p{N}](?:[\p{L}\p{N}\p{M}]|['’][\p{L}\p{N}])*`)
var speechApostrophes = strings.NewReplacer("'", "", "’", "")

func tooLittleSpeech(segments []sqlcgen.ListTranscriptSegmentsRow) bool {
	fold := cases.Fold()
	distinct := make(map[string]struct{})
	total := 0
	for _, segment := range segments {
		for _, word := range speechWord.FindAllString(segment.Text, -1) {
			total++
			distinct[fold.String(speechApostrophes.Replace(word))] = struct{}{}
			if total >= minSpeechWords && len(distinct) >= minDistinctWords {
				return false
			}
		}
	}
	return true
}
