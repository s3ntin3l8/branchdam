package pipeline

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/probe"
)

// TestInheritMetadataStampsDerivedFromWithRealExiftool runs a real exiftool,
// not the double: exiftool silently skips a tag it cannot set (#1670), which
// only the real binary shows.
func TestInheritMetadataStampsDerivedFromWithRealExiftool(t *testing.T) {
	t.Parallel()
	prober := probe.New()
	if !prober.HasExiftool() {
		t.Skip("exiftool not installed")
	}
	ctx := context.Background()
	database := openTestDB(t)
	locID := seedLocation(t, database, "TIER2_EXPORTS", false)

	var img bytes.Buffer
	require.NoError(t, jpeg.Encode(&img, image.NewGray(image.Rect(0, 0, 8, 8)), nil))
	childPath := filepath.Join(t.TempDir(), "child.jpg")
	require.NoError(t, os.WriteFile(childPath, img.Bytes(), 0o644))
	_, child := seedPlaceFixture(t, database, locID, filepath.Dir(childPath), childPath, nil)

	deps := InheritDeps{DB: database, Prober: prober}
	tags, err := InheritMetadata(ctx, deps, child.ID)
	require.NoError(t, err)
	parentUUID := tags["XMP-xmpMM:DerivedFromDocumentID"]
	require.NotEmpty(t, parentUUID)

	exif, err := prober.Exif(ctx, childPath)
	require.NoError(t, err)
	assert.Equal(t, parentUUID, exif.DerivedFromID, "the file must carry the parent's uuid")
	node, err := database.Reader.GetMediaNodeByID(ctx, child.ID)
	require.NoError(t, err)
	assert.Equal(t, parentUUID, node.DerivedFromID.String)

	before, err := os.ReadFile(childPath)
	require.NoError(t, err)
	tags, err = InheritMetadata(ctx, deps, child.ID)
	require.NoError(t, err)
	assert.Empty(t, tags, "the second run must plan nothing")
	after, err := os.ReadFile(childPath)
	require.NoError(t, err)
	assert.Equal(t, before, after, "the second run must not rewrite the file")
}
