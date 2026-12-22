package httpapi

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

func TestCameraPairFoldingAndBadge(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	handler := srv.Handler()
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")
	ctx := t.Context()

	ids := map[string]int64{}
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "camera-pair-list", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		seq := 0
		for _, f := range [][3]string{
			{"DSC01001.ARW", "arw", "ACTIVE"},
			{"DSC01001.JPG", "jpg", "ACTIVE"},
			{"DSC01002.ARW", "arw", "ACTIVE"},
			{"DSC01002.JPG", "jpg", "ACTIVE"},
			{"DSC01003.ARW", "arw", "ACTIVE"},
			{"DSC01003.JPG", "jpg", "ACTIVE"},
			{"DSC01004.ARW", "arw", "ACTIVE"},
			{"DSC01004.HEIC", "heic", "TRASHED"},
		} {
			seq++
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          fmt.Sprintf("0198cccc-0000-7000-8000-%012d", seq),
				StorageLocationID: loc.ID, FilePath: "/storage/" + f[0], FileName: f[0], FileExt: f[1],
				IndexingStatus: "INDEXED_FULL", GraphStatus: "LINKED", LifecycleState: f[2],
			})
			if err != nil {
				return err
			}
			ids[f[0]] = n.ID
		}
		for _, e := range [][3]string{
			{"DSC01001.ARW", "DSC01001.JPG", "AUTO_ACCEPTED"},
			{"DSC01002.ARW", "DSC01002.JPG", "NEEDS_REVIEW"},
			{"DSC01003.ARW", "DSC01003.JPG", "NEEDS_REVIEW"},
			{"DSC01004.ARW", "DSC01004.HEIC", "CONFIRMED"},
		} {
			state := e[2]
			if state == "CONFIRMED" {
				state = "NEEDS_REVIEW"
			}
			edge, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
				SourceNodeID: ids[e[0]], TargetNodeID: ids[e[1]], RelationshipType: "CAMERA_PAIR",
				Confidence: 0.9, Tier: 2, Resolver: "filename_stem", EvidenceJson: "{}",
				ReviewState: state,
			})
			if err != nil {
				return err
			}
			switch {
			case e[2] == "CONFIRMED":
				if _, err := q.ConfirmMediaEdge(ctx, sqlcgen.ConfirmMediaEdgeParams{
					ID: edge.ID, ReviewedBy: sql.NullString{String: "admin", Valid: true},
					ReviewSource: sql.NullString{String: "human", Valid: true},
				}); err != nil {
					return err
				}
			case e[0] == "DSC01003.ARW":
				if _, err := q.RejectMediaEdge(ctx, sqlcgen.RejectMediaEdgeParams{
					ID: edge.ID, ReviewedBy: sql.NullString{String: "admin", Valid: true},
					ReviewSource: sql.NullString{String: "human", Valid: true},
				}); err != nil {
					return err
				}
			}
		}
		return nil
	}))

	getList := func(query string) (map[string]assetDTO, int64) {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/assets?limit=50"+query, cookie, nil))
		require.Equal(t, http.StatusOK, rr.Code, "body: %s", rr.Body.String())
		var body struct {
			Assets []assetDTO `json:"assets"`
			Total  int64      `json:"total"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &body))
		byName := make(map[string]assetDTO, len(body.Assets))
		for _, a := range body.Assets {
			byName[a.FileName] = a
		}
		return byName, body.Total
	}

	// Default list folds only DSC01001.JPG (AUTO_ACCEPTED).
	// NEEDS_REVIEW (DSC01002.JPG) and REJECTED (DSC01003.JPG) remain visible.
	// TRASHED target (DSC01004.HEIC) is excluded and does not set cameraPair.
	defaultList, defaultTotal := getList("")
	assert.Equal(t, int64(6), defaultTotal)
	assert.Contains(t, defaultList, "DSC01001.ARW")
	assert.NotContains(t, defaultList, "DSC01001.JPG")
	assert.True(t, defaultList["DSC01001.ARW"].CameraPair)
	assert.Equal(t, int64(1), defaultList["DSC01001.ARW"].CompanionCount)

	assert.Contains(t, defaultList, "DSC01002.ARW")
	assert.Contains(t, defaultList, "DSC01002.JPG")
	assert.False(t, defaultList["DSC01002.ARW"].CameraPair)

	assert.Contains(t, defaultList, "DSC01003.ARW")
	assert.Contains(t, defaultList, "DSC01003.JPG")
	assert.False(t, defaultList["DSC01003.ARW"].CameraPair)

	assert.Contains(t, defaultList, "DSC01004.ARW")
	assert.NotContains(t, defaultList, "DSC01004.HEIC")
	assert.False(t, defaultList["DSC01004.ARW"].CameraPair)

	// includeCompanions=true returns the folded camera JPEG too.
	withCompanions, withCompanionsTotal := getList("&includeCompanions=true")
	assert.Equal(t, int64(7), withCompanionsTotal)
	assert.Contains(t, withCompanions, "DSC01001.ARW")
	assert.Contains(t, withCompanions, "DSC01001.JPG")
	assert.True(t, withCompanions["DSC01001.ARW"].CameraPair)

	// Direct lineage read for DSC01001.ARW includes its camera JPEG and CAMERA_PAIR edge.
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/lineage", ids["DSC01001.ARW"]), cookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, "body: %s", rr.Body.String())
	var lineage struct {
		Nodes []assetDTO `json:"nodes"`
		Edges []struct {
			SourceNodeID     int64  `json:"sourceNodeId"`
			TargetNodeID     int64  `json:"targetNodeId"`
			RelationshipType string `json:"relationshipType"`
		} `json:"edges"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &lineage))
	nodeIDs := make(map[int64]bool, len(lineage.Nodes))
	for _, n := range lineage.Nodes {
		nodeIDs[n.ID] = true
	}
	assert.True(t, nodeIDs[ids["DSC01001.JPG"]], "lineage should include camera JPEG")
	found := false
	for _, e := range lineage.Edges {
		if e.SourceNodeID == ids["DSC01001.ARW"] && e.TargetNodeID == ids["DSC01001.JPG"] && e.RelationshipType == "CAMERA_PAIR" {
			found = true
		}
	}
	assert.True(t, found, "lineage should include CAMERA_PAIR edge")
}
