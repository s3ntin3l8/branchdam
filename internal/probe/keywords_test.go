package probe

import (
	"encoding/json"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/metadata"

	"github.com/stretchr/testify/assert"
)

func TestFlattenKeywordsAsJSONArray(t *testing.T) {
	var row map[string]any
	// What exiftool -j -n -G reports: an array for several keywords, a
	// bare scalar (string or number) for one.
	assert.NoError(t, json.Unmarshal([]byte(`{
		"XMP:Subject": ["seagull", "old town", 2025, "B&W", "a<b"],
		"IPTC:Keywords": "lighthouse",
		"XMP:HierarchicalSubject": 1999,
		"XMP:Rating": 5,
		"EXIF:Make": "Fujifilm"
	}`), &row))
	got := flattenToStrings(row)
	// No HTML escaping, so FTS indexes "B&W" as b and w.
	assert.Equal(t, `["seagull","old town","2025","B&W","a<b"]`, got["XMP:Subject"])
	assert.Equal(t, []string{"seagull", "old town", "2025", "B&W", "a<b"}, ParseKeywords(got["XMP:Subject"]))
	assert.Equal(t, `["lighthouse"]`, got["IPTC:Keywords"])
	assert.Equal(t, `["1999"]`, got["XMP:HierarchicalSubject"])
	// Other keys keep their fmt.Sprint form.
	assert.Equal(t, "5", got["XMP:Rating"])
	assert.Equal(t, "Fujifilm", got["EXIF:Make"])
}

func TestFlattenCreatorList(t *testing.T) {
	var row map[string]any
	assert.NoError(t, json.Unmarshal([]byte(`{
		"XMP:Creator": ["Jane Doe", " ", "John Roe"],
		"XMP:Title": "Harbour"
	}`), &row))
	got := flattenToStrings(row)
	// A list of authors keeps its boundaries; a single one stays as is.
	assert.Equal(t, "Jane Doe; John Roe", got["XMP:Creator"])
	assert.Equal(t, "Harbour", got["XMP:Title"])
	assert.NoError(t, json.Unmarshal([]byte(`{"XMP:Creator": "Solo"}`), &row))
	assert.Equal(t, "Solo", flattenToStrings(row)["XMP:Creator"])
}

func TestParseKeywords(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []string
	}{
		{`["seagull","old town"]`, []string{"seagull", "old town"}},
		{`[]`, []string{}},
		{"lighthouse", []string{"lighthouse"}},
		// Legacy fmt.Sprint form: boundaries are lost, so nothing.
		{"[seagull old town]", nil},
		{"", nil},
		{"  ", nil},
		// A single keyword that merely starts with a bracket.
		{"[draft", []string{"[draft"}},
	} {
		assert.Equal(t, tc.want, ParseKeywords(tc.in), tc.in)
	}
}

func TestFlattenLtcChangeKeepsFirstEntry(t *testing.T) {
	var row map[string]any
	// A Sony clip with two LtcChange entries (start and a later jump):
	// exiftool -j reports the repeated elements as arrays.
	assert.NoError(t, json.Unmarshal([]byte(`{
		"XML:LtcChangeTableTcFps": 25,
		"XML:LtcChangeTableLtcChangeValue": ["08160000", "11480100"],
		"XML:LtcChangeTableLtcChangeFrameCount": [0, 1499],
		"XML:LtcChangeTableLtcChangeStatus": "increment"
	}`), &row))
	got := flattenToStrings(row)
	assert.Equal(t, "08160000", got["XML:LtcChangeTableLtcChangeValue"])
	assert.Equal(t, "0", got["XML:LtcChangeTableLtcChangeFrameCount"])
	assert.Equal(t, "increment", got["XML:LtcChangeTableLtcChangeStatus"])
	assert.Equal(t, "25", got["XML:LtcChangeTableTcFps"])
}

func TestOwnedSidecarKeywordsDoNotShadowTheFilesOwn(t *testing.T) {
	row := map[string]any{"XMP:Subject": []any{"cat"}}
	sidecar := map[string]any{"XMP:Subject": []any{"river", "lake"}, "XMP:Rating": 3.0}
	dropOwnedValues(sidecar, metadata.Ownership{Fields: []string{"rating"}, Tags: []string{"river"}})
	mergeSidecarRow(row, sidecar)
	assert.Equal(t, []string{"cat", "lake"}, ParseKeywords(keywordsJSON(row["XMP:Subject"])))
	assert.NotContains(t, row, "XMP:Rating")
	assert.NotContains(t, row, ownedRowKey)
}
