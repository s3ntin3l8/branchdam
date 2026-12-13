package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/settings"
	"github.com/s3ntin3l8/branchdam/internal/sse"
)

func TestConfigReportsAssetListDefaults(t *testing.T) {
	// Load fills in the real defaults, which a hand-built Config lacks.
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte("authz:\n  groups: [dam-admins]\n"), 0o600))
	base, err := config.Load(path)
	require.NoError(t, err)

	database := newAuditWiredServer(t, false, false, nil).db
	store, err := settings.NewStore(context.Background(), database, base, settingsTestKey(t), nil)
	require.NoError(t, err)
	srv := New(Deps{Settings: store, DB: database, Hub: sse.New(), Version: "test"})

	get := func() AssetListConfigDTO {
		t.Helper()
		return getJSON[struct {
			AssetList AssetListConfigDTO `json:"assetList"`
		}](t, srv.Handler(), adminReq(http.MethodGet, "/api/v1/config", nil)).AssetList
	}
	assert.Equal(t, AssetListConfigDTO{DefaultView: "table", DefaultSections: "day", DefaultRowHeightPx: 180}, get())

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/settings", settingsGetJSON(map[string]any{"set": map[string]any{
		"assetList.defaultView":        "grid",
		"assetList.defaultSections":    "month",
		"assetList.defaultRowHeightPx": 260,
	}})))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Equal(t, AssetListConfigDTO{DefaultView: "grid", DefaultSections: "month", DefaultRowHeightPx: 260}, get())
}
