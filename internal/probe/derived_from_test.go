package probe

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestExifResultFromRowDerivedFrom(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "field", exifResultFromRow(map[string]any{
		"XMP:DerivedFromDocumentID": "field",
		"XMP:DerivedFrom":           "plain",
	}).DerivedFromID)
	assert.Equal(t, "plain", exifResultFromRow(map[string]any{"XMP:DerivedFrom": "plain"}).DerivedFromID)
	assert.Empty(t, exifResultFromRow(map[string]any{}).DerivedFromID)
}
