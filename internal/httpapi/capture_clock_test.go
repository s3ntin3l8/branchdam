package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/captureclock"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

func TestCaptureClockReferenceRoute(t *testing.T) {
	srv := newAuditWiredServer(t, true, true, nil)
	ctx := context.Background()
	locID := seedTestStorageLocation(t, srv, "clips", t.TempDir(), "TIER2_EXPORTS", false)
	start := time.Date(2026, 9, 6, 23, 58, 0, 0, time.UTC)
	seed := func(name, serial string, captured time.Time) sqlcgen.MediaNode {
		t.Helper()
		var node sqlcgen.MediaNode
		require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			var err error
			node, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: name, FileName: name + ".mp4", FilePath: "/" + name + ".mp4",
				FileExt: "mp4", StorageLocationID: locID, IndexingStatus: "INDEXED_SHALLOW",
				GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
				CameraSerial:   sql.NullString{String: serial, Valid: true},
				CapturedAtUnix: sql.NullInt64{Int64: captured.Unix(), Valid: true},
			})
			return err
		}))
		return node
	}
	target := seed("target", "A", start)
	sibling := seed("sibling", "A", start.Add(-time.Hour))
	basis := seed("reference", "B", start.Add(3*time.Minute))
	aligned := seed("aligned", "C", start)
	var edge sqlcgen.MediaEdge
	require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		edge, err = q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: aligned.ID, TargetNodeID: target.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 0.79, Tier: 3, Resolver: "heuristic_spatial_temporal", ReviewState: "NEEDS_REVIEW",
		})
		return err
	}))
	proposal := seedLocationSuggestion(t, srv.db, target.ID, basis.ID, 48, 11)
	require.NoError(t, srv.settingsStore.Apply(ctx, map[string]any{
		"cameraClockOffsets": []config.CameraClockOffset{{Camera: "B", OffsetSeconds: 15}},
	}, nil, "test"))

	path := fmt.Sprintf("/api/v1/assets/%d/capture-clock-offset", target.ID)
	body := fmt.Appendf(nil, `{"frameMs":5000,"referenceNodeId":%d,"referenceFrameMs":12000}`, basis.ID)
	handler := srv.Handler()
	call := func(req *http.Request) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		return rr
	}
	require.Equal(t, http.StatusForbidden, call(httptest.NewRequest(http.MethodPost, path, nil)).Code)
	for _, invalid := range [][]byte{
		[]byte(`{}`),
		fmt.Appendf(nil, `{"referenceNodeId":%d,"trueTimeMs":0}`, basis.ID),
		fmt.Appendf(nil, `{"referenceNodeId":%d}`, sibling.ID),
		[]byte(`{"trueTimeMs":0}`),
	} {
		require.Equal(t, http.StatusUnprocessableEntity, call(adminReq(http.MethodPost, path, invalid)).Code)
	}

	// Reference uses the desired offset even while its own older rows are
	// still queued, and the two frame positions need not be the same.
	rr := call(adminReq(http.MethodPost, path, body))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var saved config.CameraClockOffset
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &saved))
	require.Equal(t, config.CameraClockOffset{Camera: "A", OffsetSeconds: 202}, saved)
	confirm := fmt.Sprintf("/api/v1/location-suggestions/%d/confirm", proposal)
	require.Equal(t, http.StatusConflict, call(adminReq(http.MethodPost, confirm, nil)).Code,
		"a pending correction invalidates the old proposal immediately")
	confirmEdge := fmt.Sprintf("/api/v1/edges/%d/confirm", edge.ID)
	require.Equal(t, http.StatusConflict, call(adminReq(http.MethodPost, confirmEdge, nil)).Code,
		"a pending correction prevents confirmation against the old projected times")
	require.NoError(t, captureclock.Process(ctx, srv.db, nil, func() {}))
	require.Equal(t, http.StatusConflict, call(adminReq(http.MethodPost, confirmEdge, nil)).Code,
		"a retired edge cannot be confirmed from an old review queue")
	expired, err := srv.db.Reader.GetLocationSuggestion(ctx, proposal)
	require.NoError(t, err)
	require.True(t, expired.ExpiredAt.Valid)

	// Crossed midnight only after correction. The read and count use the
	// corrected half-open range, as does capture-time order.
	query := url.Values{
		"capturedFrom": {"2026-09-07T00:00:00Z"},
		"capturedTo":   {"2026-09-08T00:00:00Z"},
		"sort":         {"captured_asc"},
	}
	var listed struct {
		Assets []assetDTO `json:"assets"`
		Total  int64      `json:"total"`
	}
	for _, filtered := range []bool{false, true} {
		if filtered {
			query.Set("lifecycleState", "ACTIVE")
		}
		rr := call(adminReq(http.MethodGet, "/api/v1/assets?"+query.Encode(), nil))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &listed))
		require.EqualValues(t, 2, listed.Total)
		require.Len(t, listed.Assets, 2)
		require.Equal(t, basis.ID, listed.Assets[0].ID)
		require.Equal(t, target.ID, listed.Assets[1].ID)
		require.Equal(t, start.Unix(), *listed.Assets[1].CapturedAtRawUnix)
		require.Equal(t, start.Unix()+202, *listed.Assets[1].CapturedAtUnix)
	}

	rr = call(adminReq(http.MethodPost, path, fmt.Appendf(nil,
		`{"frameMs":5000,"trueTimeMs":%d}`, start.Add(-time.Minute).UnixMilli()+4500)))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &saved))
	require.Equal(t, config.CameraClockOffset{Camera: "A", OffsetSeconds: -61}, saved)
	require.NoError(t, captureclock.Process(ctx, srv.db, nil, func() {}))
	for _, tc := range []struct {
		node   sqlcgen.MediaNode
		offset int64
	}{{target, -61}, {sibling, -61}, {basis, 15}} {
		node, err := srv.db.Reader.GetMediaNodeByID(ctx, tc.node.ID)
		require.NoError(t, err)
		require.Equal(t, tc.node.CapturedAtUnix, node.CapturedAtUnix)
		require.Equal(t, tc.node.CapturedAtUnix.Int64+tc.offset, node.CapturedAtCorrectedUnix.Int64)
	}
	entries, total, err := srv.audit.ListActivity(ctx, audit.Filter{}, 10, 0)
	require.NoError(t, err)
	require.EqualValues(t, 2, total)
	require.Equal(t, audit.EventSettingsUpdated, entries[0].Event)
	require.Equal(t, "camera_clock_offset", entries[0].ResourceType)
}
