package pipeline

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// TestInheritMetadataStampsDerivedFromWithRealExiftool runs a real exiftool,
// not the double: exiftool silently skips a tag it cannot set (#1670), which
// only the real binary shows. In a child inherited before the fix,
// derived_from_id names the parent and the file does not.
func TestInheritMetadataStampsDerivedFromWithRealExiftool(t *testing.T) {
	t.Parallel()
	prober := probe.New()
	if !prober.HasExiftool() {
		t.Skip("exiftool not installed")
	}
	for name, stripped := range map[string]bool{"fresh child": false, "inherited before the fix": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			testStampsDerivedFrom(t, prober, stripped)
		})
	}
}

func testStampsDerivedFrom(t *testing.T, prober *probe.Prober, stripped bool) {
	ctx := context.Background()
	database := openTestDB(t)
	locID := seedLocation(t, database, "TIER2_EXPORTS", false)

	var img bytes.Buffer
	require.NoError(t, jpeg.Encode(&img, image.NewGray(image.Rect(0, 0, 8, 8)), nil))
	childPath := filepath.Join(t.TempDir(), "child.jpg")
	require.NoError(t, os.WriteFile(childPath, img.Bytes(), 0o644))
	parent, child := seedPlaceFixture(t, database, locID, filepath.Dir(childPath), childPath, nil)
	guard := storage.NewGuard([]storage.Location{{ID: locID, Name: "test", RootPath: filepath.Dir(childPath), Tier: "TIER2_EXPORTS"}})
	deps := InheritDeps{DB: database, Guard: guard, Prober: prober}
	if stripped {
		// Leave everything else inherited, so only the identity tags are
		// planned and the short circuit is what decides.
		_, err := InheritMetadata(ctx, deps, child.ID)
		require.NoError(t, err)
		out, err := exec.Command("exiftool", "-overwrite_original", "-XMP-xmpMM:DerivedFromDocumentID=", childPath).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	tags, err := InheritMetadata(ctx, deps, child.ID)
	require.NoError(t, err)
	parentUUID := tags["XMP-xmpMM:DerivedFromDocumentID"]
	require.Equal(t, parent.NodeUuid, parentUUID)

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
