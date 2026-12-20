package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
)

// setThumbStamp stands in for a thumbnail (re)generation: it records a
// thumb_version and moves the node's updated_at, which is what the worker's
// write does.
func setThumbStamp(t *testing.T, database *db.DB, id, updatedAt int64) {
	t.Helper()
	_, err := database.ExecInTx(context.Background(),
		`UPDATE media_nodes SET thumb_version = '1', updated_at = ? WHERE id = ?`, updatedAt, id)
	require.NoError(t, err)
}

// An asset with no thumbnail yet carries no stamp, and one that regenerates
// moves it, on every view that renders a thumbnail from its own DTO.
func TestAuditQueueNodesCarryThumbUpdatedAt(t *testing.T) {
	t.Parallel()
	srv, database, _ := newReviewTestServer(t)
	locID := seedAuditLocation(t, database)
	parent, child, _ := seedAuditQueueEntry(t, database, locID, 0.9, 2, "stem")

	read := func() (src, tgt int64) {
		rr := serve(srv, adminReq(http.MethodGet, "/api/v1/edges/audit?"+url.Values{"limit": {"10"}}.Encode(), nil))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var body struct {
			Entries []struct {
				SourceNode auditNodeDTO `json:"sourceNode"`
				TargetNode auditNodeDTO `json:"targetNode"`
			} `json:"entries"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &body))
		require.Len(t, body.Entries, 1)
		return body.Entries[0].SourceNode.ThumbUpdatedAt, body.Entries[0].TargetNode.ThumbUpdatedAt
	}
	src, tgt := read()
	assert.Zero(t, src)
	assert.Zero(t, tgt)

	setThumbStamp(t, database, parent, 1000)
	setThumbStamp(t, database, child, 2000)
	src, tgt = read()
	assert.EqualValues(t, 1000, src)
	assert.EqualValues(t, 2000, tgt)

	setThumbStamp(t, database, parent, 1001)
	setThumbStamp(t, database, child, 2001)
	src, tgt = read()
	assert.EqualValues(t, 1001, src, "source stamp moves on regeneration")
	assert.EqualValues(t, 2001, tgt, "target stamp moves on regeneration")
}

func TestSimilarAssetsCarryThumbUpdatedAt(t *testing.T) {
	t.Parallel()
	srv, database, _, userSvc, _ := newMCPReadServer(t, true)
	cookie, _ := mintSessionForUser(t, database, userSvc, "stamp-admin", true, "local")
	ids := seedSimilarNodes(t, database)
	handler := srv.Handler()

	find := func() int64 {
		body := getSimilar(t, handler, cookie, ids.source, "?maxDistance=0")
		require.Len(t, body.Assets, 1)
		require.Equal(t, ids.exact, body.Assets[0].ID)
		return body.Assets[0].ThumbUpdatedAt
	}
	assert.Zero(t, find())
	setThumbStamp(t, database, ids.exact, 5000)
	assert.EqualValues(t, 5000, find())
	setThumbStamp(t, database, ids.exact, 5001)
	assert.EqualValues(t, 5001, find(), "stamp moves on regeneration")
}

func TestLocationSuggestionNodesCarryThumbUpdatedAt(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "stamp-admin", true, "local")

	var basisID, nodeID int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "stamp", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS"})
		if err != nil {
			return err
		}
		for i, name := range []string{"phone.mov", "camera.mp4"} {
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          fmt.Sprintf("0198ffff-1111-7000-8000-00000000000%d", i+1),
				StorageLocationID: loc.ID, FilePath: "/archive/" + name, FileName: name,
				FileExt: "mov", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			if i == 0 {
				basisID = node.ID
			} else {
				nodeID = node.ID
			}
		}
		return nil
	}))
	seedLocationSuggestion(t, database, nodeID, basisID, 38.7223, -9.1393)

	read := func() (node, basis int64) {
		got := getJSON[struct {
			Suggestions []locationSuggestionDTO `json:"suggestions"`
		}](t, handler, withSessionCookie(http.MethodGet, "/api/v1/location-suggestions", cookie, nil))
		require.Len(t, got.Suggestions, 1)
		return got.Suggestions[0].Node.ThumbUpdatedAt, got.Suggestions[0].BasisNode.ThumbUpdatedAt
	}
	n, b := read()
	assert.Zero(t, n)
	assert.Zero(t, b)
	setThumbStamp(t, database, nodeID, 3000)
	setThumbStamp(t, database, basisID, 4000)
	n, b = read()
	assert.EqualValues(t, 3000, n)
	assert.EqualValues(t, 4000, b)
	setThumbStamp(t, database, nodeID, 3001)
	setThumbStamp(t, database, basisID, 4001)
	n, b = read()
	assert.EqualValues(t, 3001, n, "asset stamp moves on regeneration")
	assert.EqualValues(t, 4001, b, "basis stamp moves on regeneration")
}

func TestTagRulePreviewMatchesCarryThumbUpdatedAt(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "stamp-rules", true, "local")
	const model = "ViT-B-32__openai"
	cfg := smartsearch.Config{Enabled: true, MLURL: "http://ml.invalid:3003", Model: model, MinScore: 0.18, MaxResults: 3}
	idx := smartsearch.NewIndex()
	idx.Reset(model)
	srv.smartSearch = smartsearch.NewSearcher(idx, func() smartsearch.Config { return cfg }, func(smartsearch.Config) smartsearch.Encoder { return &fakeCLIP{} })

	var id int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "stamp-rules", RootPath: "/stamp-rules", Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "stamp-rule-clip", StorageLocationID: loc.ID, FilePath: "/stamp-rules/a.mp4", FileName: "a.mp4",
			FileExt: ".mp4", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		id = n.ID
		return err
	}))
	require.NoError(t, idx.Set(model, id, []smartsearch.Frame{{Ms: 0, Vec: scoreVec(0.5)}}))

	read := func() int64 {
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, withSessionCookie(http.MethodPost, "/api/v1/tag-rules/preview", cookie,
			[]byte(`{"prompt":"anything","threshold":0.2}`)))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var body struct {
			Matches []tagRuleMatchDTO `json:"matches"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &body))
		require.Len(t, body.Matches, 1)
		return body.Matches[0].ThumbUpdatedAt
	}
	assert.Zero(t, read())
	setThumbStamp(t, database, id, 7000)
	assert.EqualValues(t, 7000, read())
	setThumbStamp(t, database, id, 7001)
	assert.EqualValues(t, 7001, read(), "stamp moves on regeneration")
}
