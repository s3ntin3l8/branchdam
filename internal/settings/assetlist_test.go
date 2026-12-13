package settings

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAssetListFieldValidation(t *testing.T) {
	for key, tc := range map[string]struct{ valid, invalid []any }{
		"assetList.defaultView": {
			valid:   []any{"table", "grid"},
			invalid: []any{"", "Grid", "list", 1},
		},
		"assetList.defaultSections": {
			valid:   []any{"day", "month", "year", "place", "camera", "none"},
			invalid: []any{"", "Day", "person", 1},
		},
		"assetList.defaultRowHeightPx": {
			valid:   []any{100, 180, 260, 400},
			invalid: []any{0, 80, 90, 190, 420, -20, "180"},
		},
	} {
		f, ok := Lookup(key)
		require.True(t, ok, key)
		assert.Equal(t, ApplyLive, f.Apply, key)
		assert.True(t, f.Editable, key)
		for _, v := range tc.valid {
			assert.NoError(t, f.Validate(v), "%s = %#v", key, v)
		}
		for _, v := range tc.invalid {
			assert.Error(t, f.Validate(v), "%s = %#v", key, v)
		}
	}
}
