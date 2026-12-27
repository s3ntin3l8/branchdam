package sync

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestAssetAPIConfiguredAndPathMapping(t *testing.T) {
	sv := NewSupervisor(nil, nil)
	client, _, configured := sv.AssetAPI()
	assert.Nil(t, client)
	assert.False(t, configured)

	sv.running = immichParams{apiURL: "http://immich:2283", apiKey: "k", exportPath: "/storage/exports/immich", libraryPathPrefix: "/mnt/lib"}
	_, path, configured := sv.AssetAPI()
	assert.True(t, configured)
	got, ok := path("/storage/exports/immich/2025/a.jpg")
	assert.True(t, ok)
	assert.Equal(t, "/mnt/lib/2025/a.jpg", got)
	_, ok = path("/storage/archive/a.jpg")
	assert.False(t, ok)

	sv.running = immichParams{apiURL: "http://immich:2283", apiKey: "${IMMICH_API_KEY}"}
	_, path, configured = sv.AssetAPI()
	assert.False(t, configured)
	got, _ = path("/storage/exports/immich/a.jpg")
	assert.Equal(t, "/storage/exports/immich/a.jpg", got)
}
