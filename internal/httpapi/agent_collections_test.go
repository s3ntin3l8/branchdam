package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

const (
	agentCollFrom = "2026-08-10T00:00:00+02:00"
	agentCollTo   = "2026-08-25T00:00:00+02:00"
)

func agentCollectionsGet(t *testing.T, srv *Server, key string) (int, AgentCollectionsResult, []byte) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/agent/collections", nil)
	req.Header.Set("X-API-Key", key)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	var res AgentCollectionsResult
	if rec.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &res))
	}
	return rec.Code, res, rec.Body.Bytes()
}

func agentCollUser(t *testing.T, database *db.DB, name string) int64 {
	t.Helper()
	var id int64
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var err error
		id, err = q.CreateAttributionUser(context.Background(), sqlcgen.CreateAttributionUserParams{
			AuthProvider: "authentik", ExternalUid: name + "-uid", Username: name,
		})
		return err
	}))
	return id
}

func agentCollCreate(t *testing.T, database *db.DB, userID int64, name, query string, shared bool) int64 {
	t.Helper()
	var sh int64
	if shared {
		sh = 1
	}
	var id int64
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		row, err := q.CreateSavedSearch(context.Background(), sqlcgen.CreateSavedSearchParams{
			UserID: userID, Name: name, QueryJson: query, Shared: sh,
		})
		id = row.ID
		return err
	}))
	return id
}

func agentCollNames(res AgentCollectionsResult) []string {
	names := []string{}
	for _, it := range res.Items {
		names = append(names, it.Name)
	}
	return names
}

func TestAgentCollections_Visibility(t *testing.T) {
	t.Parallel()
	srv, database, pairSvc, _ := newPairingUploadTestServer(t)
	ctx := context.Background()
	userA := agentCollUser(t, database, "alice")
	userB := agentCollUser(t, database, "bob")
	agentCollCreate(t, database, userA, "B mine", `{}`, false)
	agentCollCreate(t, database, userA, "A shared by A", `{}`, true)
	agentCollCreate(t, database, userB, "C bobs private", `{}`, false)
	agentCollCreate(t, database, userB, "D shared by B", `{}`, true)

	_, keyA, err := pairSvc.CreatePairing(ctx, "A phone", "admin", userA, stubQRPayloadForAttrTest)
	require.NoError(t, err)
	code, res, _ := agentCollectionsGet(t, srv, keyA.Plaintext)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, []string{"A shared by A", "B mine", "D shared by B"}, agentCollNames(res))

	// An unowned pairing sees shared collections only.
	_, keyNone, err := pairSvc.CreatePairing(ctx, "Unowned", "admin", 0, stubQRPayloadForAttrTest)
	require.NoError(t, err)
	code, res, _ = agentCollectionsGet(t, srv, keyNone.Plaintext)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, []string{"A shared by A", "D shared by B"}, agentCollNames(res))
}

func TestAgentCollections_RangeAndOtherFilters(t *testing.T) {
	t.Parallel()
	srv, database, pairSvc, _ := newPairingUploadTestServer(t)
	ctx := context.Background()
	userA := agentCollUser(t, database, "alice")
	_, key, err := pairSvc.CreatePairing(ctx, "A phone", "admin", userA, stubQRPayloadForAttrTest)
	require.NoError(t, err)

	rangeOnly := `{"capturedFrom":"` + agentCollFrom + `","capturedTo":"` + agentCollTo + `"}`
	trip := agentCollCreate(t, database, userA, "1 trip", rangeOnly, false)
	agentCollCreate(t, database, userA, "2 tagged", `{"capturedFrom":"`+agentCollFrom+`","tag":"holiday"}`, false)
	agentCollCreate(t, database, userA, "3 from only", `{"capturedFrom":"`+agentCollFrom+`"}`, false)
	agentCollCreate(t, database, userA, "4 broken", `{"capturedFrom":"`+agentCollFrom+`","removedFilter":"x"}`, false)
	picked := agentCollCreate(t, database, userA, "5 picked", rangeOnly, false)
	agentCollCreate(t, database, userA, "6 empty", `{}`, false)

	nodes := seedCollectionNodes(t, database, "pick.jpg")
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.UpsertSavedSearchItem(ctx, sqlcgen.UpsertSavedSearchItemParams{
			SavedSearchID: picked, NodeID: nodes[0], Mode: "INCLUDE", AddedByUserID: userA,
		})
		return err
	}))

	code, res, _ := agentCollectionsGet(t, srv, key.Plaintext)
	require.Equal(t, http.StatusOK, code)
	require.Len(t, res.Items, 6)

	assert.Equal(t, AgentCollectionItem{
		ID: trip, Name: "1 trip", CapturedFrom: agentCollFrom, CapturedTo: agentCollTo, QueryValid: true,
	}, res.Items[0])
	assert.True(t, res.Items[1].HasOtherFilters)
	assert.Equal(t, agentCollFrom, res.Items[1].CapturedFrom)
	assert.Equal(t, "", res.Items[1].CapturedTo)
	assert.False(t, res.Items[2].HasOtherFilters)
	assert.Equal(t, "", res.Items[2].CapturedTo)
	assert.False(t, res.Items[3].QueryValid)
	assert.Equal(t, "", res.Items[3].CapturedFrom, "an invalid query reports no range")
	assert.Equal(t, "", res.Items[3].CapturedTo)
	assert.True(t, res.Items[3].HasOtherFilters, "an invalid query that still carries other keys is not range-only")
	assert.True(t, res.Items[4].HasOtherFilters, "a hand-picked INCLUDE item flips hasOtherFilters")
	assert.Equal(t, agentCollFrom, res.Items[4].CapturedFrom)
	assert.True(t, res.Items[5].HasOtherFilters, "an empty query is hand-picked-only")
	assert.True(t, res.Items[5].QueryValid)
}

func TestAgentCollections_RefusesNonDevices(t *testing.T) {
	t.Parallel()
	srv, _, _, _ := newPairingUploadTestServer(t)

	for _, hdr := range []map[string]string{
		nil,
		{"X-Authentik-Username": "operator"},
		{"X-API-Key": "not-a-device-key"},
		{"Authorization": "Bearer some-pat"},
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/agent/collections", nil)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		assert.Equal(t, http.StatusUnauthorized, rec.Code, "%v", hdr)
	}

	// Defence in depth: a non-machine principal that reaches the handler is refused.
	ctx := auth.WithPrincipal(context.Background(), auth.Principal{Kind: auth.KindUser, Authenticated: true, Name: "someone"})
	_, err := srv.handleAgentListCollections(ctx, nil)
	require.Error(t, err)
}

// TestAgentCollections_MatchesFixture renders the fixture's two collections
// through the real route and compares the body with the committed file.
func TestAgentCollections_MatchesFixture(t *testing.T) {
	t.Parallel()
	srv, database, pairSvc, _ := newPairingUploadTestServer(t)
	ctx := context.Background()
	userA := agentCollUser(t, database, "alice")
	_, key, err := pairSvc.CreatePairing(ctx, "A phone", "admin", userA, stubQRPayloadForAttrTest)
	require.NoError(t, err)

	trip := agentCollCreate(t, database, userA, "Lisbon trip",
		`{"capturedFrom":"`+agentCollFrom+`","capturedTo":"`+agentCollTo+`","tag":"lisbon"}`, true)
	fav := agentCollCreate(t, database, userA, "Family favourites",
		`{"capturedFrom":"2026-01-01T00:00:00+01:00","capturedTo":"2027-01-01T00:00:00+01:00","tag":"family"}`, true)
	require.Positive(t, trip)
	require.Positive(t, fav)

	code, res, body := agentCollectionsGet(t, srv, key.Plaintext)
	require.Equal(t, http.StatusOK, code)
	require.Len(t, res.Items, 2)
	// Fixture ids are fixed illustrative values; the rest must match exactly.
	var got, want AgentCollectionsResult
	require.NoError(t, json.Unmarshal(body, &got))
	raw, err := os.ReadFile(filepath.Join(contractFixtureDir, "collections_response.json"))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &want))
	require.Len(t, want.Items, 2)
	// Both are ordered by name: "Family favourites" then "Lisbon trip".
	for i := range want.Items {
		assert.Equal(t, want.Items[i], withID(got.Items[i], want.Items[i].ID))
	}
}

func withID(it AgentCollectionItem, id int64) AgentCollectionItem {
	it.ID = id
	return it
}
