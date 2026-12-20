package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// TestListAssetsPreviewNodeID pins previewNodeId to a live video proxy over
// an accepted PROXY_OF edge, on both list queries (the structured filters use
// their own) and under q=.
func TestListAssetsPreviewNodeID(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	ids := map[string]int64{}
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "preview", RootPath: "/preview", Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		add := func(name, state string) error {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: "preview-" + name, StorageLocationID: loc.ID, FilePath: "/preview/" + name, FileName: "clip " + name,
				FileExt: filepath.Ext(name)[1:], IndexingStatus: "INDEXED_FULL", GraphStatus: "LINKED", LifecycleState: state,
			})
			ids[name] = n.ID
			return err
		}
		for _, master := range []string{"proxied.mp4", "confirmed.mp4", "rejected.mp4", "review.mp4", "trashed.mp4", "srt.mp4", "none.mp4"} {
			if err := add(master, "ACTIVE"); err != nil {
				return err
			}
		}
		for _, child := range []struct{ name, master, state, review string }{
			{"proxied.lrf", "proxied.mp4", "ACTIVE", "AUTO_ACCEPTED"},
			{"confirmed.lrf", "confirmed.mp4", "HIDDEN", "CONFIRMED"},
			{"rejected.lrf", "rejected.mp4", "ACTIVE", "REJECTED"},
			{"review.lrf", "review.mp4", "ACTIVE", "NEEDS_REVIEW"},
			{"trashed.lrf", "trashed.mp4", "TRASHED", "AUTO_ACCEPTED"},
			{"flight.srt", "srt.mp4", "ACTIVE", "AUTO_ACCEPTED"},
		} {
			if err := add(child.name, child.state); err != nil {
				return err
			}
			edge, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
				SourceNodeID: ids[child.master], TargetNodeID: ids[child.name], RelationshipType: "PROXY_OF",
				Confidence: 0.9, Tier: 1, Resolver: "test", EvidenceJson: "{}",
				ReviewState: map[bool]string{true: "AUTO_ACCEPTED", false: "NEEDS_REVIEW"}[child.review == "AUTO_ACCEPTED"],
			})
			if err != nil {
				return err
			}
			switch child.review {
			case "CONFIRMED":
				_, err = q.ConfirmMediaEdge(ctx, sqlcgen.ConfirmMediaEdgeParams{ID: edge.ID})
			case "REJECTED":
				_, err = q.RejectMediaEdge(ctx, sqlcgen.RejectMediaEdgeParams{ID: edge.ID})
			}
			if err != nil {
				return err
			}
		}
		return nil
	}))

	for _, path := range []string{
		"/api/v1/assets?limit=100",
		"/api/v1/assets?limit=100&q=clip",
		"/api/v1/assets?limit=100&graphStatus=LINKED",
		"/api/v1/assets?limit=100&graphStatus=LINKED&q=clip",
	} {
		t.Run(path, func(t *testing.T) {
			rr := doJSON(t, srv.Handler(), http.MethodGet, path, nil)
			require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
			var res struct {
				Assets []assetDTO `json:"assets"`
			}
			require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &res))
			got := map[string]int64{}
			for _, a := range res.Assets {
				got[strings.TrimPrefix(a.FileName, "clip ")] = a.PreviewNodeID
			}
			for name, want := range map[string]int64{
				"proxied.mp4": ids["proxied.lrf"], "confirmed.mp4": ids["confirmed.lrf"],
				"rejected.mp4": 0, "review.mp4": 0, "trashed.mp4": 0, "srt.mp4": 0, "none.mp4": 0,
			} {
				require.Contains(t, got, name)
				assert.Equal(t, want, got[name], name)
			}
		})
	}
}

func TestStreamAssetLRFIsMP4(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "clip.lrf")
	require.NoError(t, os.WriteFile(path, []byte("proxy"), 0o600))
	srv, database, locID := streamTestServer(t, dir)
	node := seedStreamAsset(t, database, locID, "0198abcd-0000-7000-8000-0000000000d1", path, "clip.LRF", "LRF")

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/stream", node.ID), nil))
	require.Equal(t, http.StatusOK, rr.Code)
	assert.Equal(t, "video/mp4", rr.Header().Get("Content-Type"))
	assert.Empty(t, rr.Header().Get("Content-Disposition"))
}
