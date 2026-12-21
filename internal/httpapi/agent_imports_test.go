package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/apierr"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/sse"
)

func sampleSnapshot(state string, startedAt time.Time) ImportSnapshot {
	curDone := int64(100)
	curTotal := int64(200)
	return ImportSnapshot{
		Source:            "/Users/me/Videos/card-01",
		State:             state,
		StartedAt:         startedAt,
		FilesDone:         1,
		FilesTotal:        10,
		FilesFailed:       0,
		FilesQueued:       9,
		BytesDone:         1000,
		BytesTotal:        10000,
		CurrentFile:       "DJI_0001.MP4",
		CurrentPhase:      "uploading",
		CurrentBytesDone:  &curDone,
		CurrentBytesTotal: &curTotal,
	}
}

func TestImportRegistryLifecycleAndEviction(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 9, 23, 0, 0, 0, time.UTC)
	realNow := time.Date(2026, 12, 9, 23, 0, 0, 0, time.UTC)
	reg := newImportRegistry(
		func() time.Time { return now },
		func() time.Time { return realNow },
	)

	// 1. Insert running and paused runs; neither is stalled yet.
	running := sampleSnapshot("running", now)
	running.Source += "-running"
	nudge, err := reg.Upsert("agent-1", "run-running", running)
	require.NoError(t, err)
	assert.True(t, nudge)

	now = now.Add(10 * time.Second)
	realNow = realNow.Add(10 * time.Second)
	paused := sampleSnapshot("paused", now)
	paused.Source += "-paused"
	nudge, err = reg.Upsert("agent-1", "run-paused", paused)
	require.NoError(t, err)
	assert.True(t, nudge)

	now = now.Add(10 * time.Second)
	realNow = realNow.Add(10 * time.Second)
	nudge, err = reg.Upsert("agent-1", "run-finished", sampleSnapshot("finished", now))
	require.NoError(t, err)
	assert.True(t, nudge)

	list := reg.List()
	require.Len(t, list, 3)
	// Newest-first order: run-finished, run-paused, run-running.
	assert.Equal(t, "run-finished", list[0].RunID)
	assert.Equal(t, "run-paused", list[1].RunID)
	assert.Equal(t, "run-running", list[2].RunID)
	for _, item := range list {
		assert.False(t, item.Stalled)
	}

	// 2. Advance 2 minutes from run-paused/run-running: both running and paused
	// become stalled, while finished does not.
	now = now.Add(2 * time.Minute)
	list = reg.List()
	require.Len(t, list, 3)
	stalledByID := map[string]bool{}
	for _, item := range list {
		stalledByID[item.RunID] = item.Stalled
	}
	assert.True(t, stalledByID["run-running"])
	assert.True(t, stalledByID["run-paused"])
	assert.False(t, stalledByID["run-finished"])

	// 3. Advance to 1 hour after run-finished: finished run is dropped,
	// running and paused remain.
	now = now.Add(58 * time.Minute)
	list = reg.List()
	require.Len(t, list, 2)
	assert.Equal(t, "run-paused", list[0].RunID)
	assert.Equal(t, "run-running", list[1].RunID)

	// Cancelled and failed runs are also dropped after 1 hour.
	_, err = reg.Upsert("agent-1", "run-cancelled", sampleSnapshot("cancelled", now))
	require.NoError(t, err)
	_, err = reg.Upsert("agent-1", "run-failed", sampleSnapshot("failed", now))
	require.NoError(t, err)
	require.Len(t, reg.List(), 4)

	now = now.Add(1 * time.Hour)
	list = reg.List()
	require.Len(t, list, 2)

	// 4. At six hours since its last update, the paused run expires.
	now = paused.StartedAt.Add(6*time.Hour - time.Second)
	require.Len(t, reg.List(), 2)
	now = now.Add(time.Second)
	list = reg.List()
	require.Len(t, list, 1)
	assert.Equal(t, "run-running", list[0].RunID)

	// 5. The running import retains its 24-hour ceiling.
	now = running.StartedAt.Add(24 * time.Hour)
	assert.Empty(t, reg.List())
}

func TestImportRegistrySupersedesBySource(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"paused", "running"} {
		t.Run(state, func(t *testing.T) {
			now := time.Date(2026, 12, 9, 23, 0, 0, 0, time.UTC)
			reg := newImportRegistry(func() time.Time { return now }, func() time.Time { return now })
			upsert := func(agentID, runID string, snap ImportSnapshot) {
				t.Helper()
				nudge, err := reg.Upsert(agentID, runID, snap)
				require.NoError(t, err)
				require.True(t, nudge)
			}

			upsert("agent-1", "finished", sampleSnapshot("finished", now))
			upsert("agent-1", "old", sampleSnapshot(state, now))
			upsert("agent-2", "other-agent", sampleSnapshot("paused", now))
			otherSource := sampleSnapshot("running", now)
			otherSource.Source += "/"
			upsert("agent-1", "other-source", otherSource)

			upsert("agent-1", "replacement", sampleSnapshot("running", now))

			var runIDs []string
			for _, run := range reg.List() {
				runIDs = append(runIDs, run.RunID)
			}
			assert.ElementsMatch(t, []string{"finished", "other-agent", "other-source", "replacement"}, runIDs)
			assert.NotContains(t, reg.lastNudge, importRunKey{agentID: "agent-1", runID: "old"})
		})
	}
}

func TestImportRegistryCapAndEviction(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 9, 23, 0, 0, 0, time.UTC)
	realNow := now
	reg := newImportRegistry(
		func() time.Time { return now },
		func() time.Time { return realNow },
	)
	upsert := func(runID, state string) error {
		snap := sampleSnapshot(state, now)
		snap.Source += "/" + runID
		_, err := reg.Upsert("agent-a", runID, snap)
		return err
	}

	// Fill 8 runs for agent-a: 6 running, 2 non-running (oldest is nr-1, newer is nr-2).
	require.NoError(t, upsert("nr-1", "finished"))
	now = now.Add(time.Second)
	require.NoError(t, upsert("nr-2", "paused"))
	for i := 1; i <= 6; i++ {
		now = now.Add(time.Second)
		require.NoError(t, upsert(fmt.Sprintf("run-%d", i), "running"))
	}
	require.Len(t, reg.List(), 8)

	// Adding a 9th run evicts the oldest non-running run (nr-1).
	now = now.Add(time.Second)
	require.NoError(t, upsert("run-7", "running"))

	ids := map[string]bool{}
	for _, item := range reg.List() {
		ids[item.RunID] = true
	}
	assert.False(t, ids["nr-1"], "oldest non-running run should be evicted")
	assert.True(t, ids["nr-2"], "newer non-running run should remain")
	assert.True(t, ids["run-7"])

	// Adding a 10th run evicts the remaining non-running run (nr-2).
	now = now.Add(time.Second)
	require.NoError(t, upsert("run-8", "running"))

	// Now all 8 are running; a 9th running run is refused with errTooManyImports.
	now = now.Add(time.Second)
	require.ErrorIs(t, upsert("run-9", "running"), errTooManyImports)

	// Updating an existing run still succeeds even when 8 are running.
	snap := sampleSnapshot("running", now)
	snap.Source += "/run-8"
	snap.FilesDone = 5
	_, err := reg.Upsert("agent-a", "run-8", snap)
	require.NoError(t, err)

	// Another agent has its own independent 8-run cap.
	_, err = reg.Upsert("agent-b", "other-1", sampleSnapshot("running", now))
	require.NoError(t, err)
}

func TestImportRegistryNudgeThrottle(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 9, 23, 0, 0, 0, time.UTC)
	realNow := now
	reg := newImportRegistry(
		func() time.Time { return now },
		func() time.Time { return realNow },
	)

	snap := sampleSnapshot("running", now)
	nudge, err := reg.Upsert("agent-1", "run-1", snap)
	require.NoError(t, err)
	assert.True(t, nudge)

	// Change within 2s real time -> throttled (no nudge).
	realNow = realNow.Add(1 * time.Second)
	snap.FilesDone = 2
	nudge, err = reg.Upsert("agent-1", "run-1", snap)
	require.NoError(t, err)
	assert.False(t, nudge)

	// Identical snapshot after 3s -> no change, no nudge.
	realNow = realNow.Add(2 * time.Second)
	nudge, err = reg.Upsert("agent-1", "run-1", snap)
	require.NoError(t, err)
	assert.False(t, nudge)

	// Changed snapshot after >=2s since last nudge -> nudges again.
	snap.FilesDone = 3
	nudge, err = reg.Upsert("agent-1", "run-1", snap)
	require.NoError(t, err)
	assert.True(t, nudge)
}

func newImportsRouteTestServer(t *testing.T) (http.Handler, *db.DB, *sse.Hub) {
	t.Helper()
	root := t.TempDir()
	database, err := db.Open(context.Background(), filepath.Join(root, "imports.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })

	ctx := context.Background()
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.CreateDevicePairing(ctx, sqlcgen.CreateDevicePairingParams{
			AgentID:       "test-device",
			FriendlyLabel: "Field MacBook",
			CreatedAt:     1700000000,
			CreatedBy:     "alice",
		})
		return err
	}))

	hub := sse.New()
	srv := New(Deps{
		Config:         &config.Config{Authz: config.Authz{Groups: []string{"admins"}}},
		DB:             database,
		Hub:            hub,
		Version:        "test",
		agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey),
	})
	return srv.Handler(), database, hub
}

func TestAgentImportsRouteEndToEnd(t *testing.T) {
	t.Parallel()
	h, _, hub := newImportsRouteTestServer(t)

	ch, unsub := hub.Subscribe()
	defer unsub()

	body := map[string]any{
		"source":            "/Users/me/Videos/card-01",
		"state":             "running",
		"startedAt":         "2026-12-09T23:11:27Z",
		"filesDone":         6,
		"filesTotal":        68,
		"filesFailed":       0,
		"filesQueued":       0,
		"bytesDone":         1300000000,
		"bytesTotal":        5600000000,
		"currentFile":       "DJI_20260808074156_0259_D.MP4",
		"currentPhase":      "uploading",
		"currentBytesDone":  138000000,
		"currentBytesTotal": 193000000,
	}

	// 1. Agent PUT returns 204 and publishes SSE nudge.
	rec := agentRequest(t, h, http.MethodPut, "/api/v1/agent/imports/run-01", routeTestAgentKey, body)
	require.Equal(t, http.StatusNoContent, rec.Code, "body: %s", rec.Body.String())

	select {
	case <-ch:
	default:
		t.Fatal("expected SSE nudge after agent import PUT")
	}

	// 2. Browser GET returns the snapshot with friendly device label.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/imports", nil)
	req.Header.Set("X-Authentik-Username", "alice")
	req.Header.Set("X-Authentik-Groups", "admins")
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, req)
	require.Equal(t, http.StatusOK, getRec.Code, "body: %s", getRec.Body.String())

	var got struct {
		Imports []AgentImportDTO `json:"imports"`
	}
	require.NoError(t, json.Unmarshal(getRec.Body.Bytes(), &got))
	require.Len(t, got.Imports, 1)
	assert.Equal(t, "run-01", got.Imports[0].RunID)
	assert.Equal(t, "test-device", got.Imports[0].AgentID)
	assert.Equal(t, "Field MacBook", got.Imports[0].Device)
	assert.Equal(t, "/Users/me/Videos/card-01", got.Imports[0].Source)
	assert.Equal(t, "running", got.Imports[0].State)
	assert.Equal(t, int64(6), got.Imports[0].FilesDone)
	assert.Equal(t, int64(68), got.Imports[0].FilesTotal)
	assert.False(t, got.Imports[0].Stalled)
	require.NotNil(t, got.Imports[0].CurrentBytesDone)
	assert.Equal(t, int64(138000000), *got.Imports[0].CurrentBytesDone)

	// 3. Second PUT with same runId replaces snapshot (idempotent).
	body["filesDone"] = 12
	body["state"] = "finished"
	rec2 := agentRequest(t, h, http.MethodPut, "/api/v1/agent/imports/run-01", routeTestAgentKey, body)
	require.Equal(t, http.StatusNoContent, rec2.Code)

	getRec2 := httptest.NewRecorder()
	h.ServeHTTP(getRec2, req)
	require.Equal(t, http.StatusOK, getRec2.Code)
	require.NoError(t, json.Unmarshal(getRec2.Body.Bytes(), &got))
	require.Len(t, got.Imports, 1)
	assert.Equal(t, int64(12), got.Imports[0].FilesDone)
	assert.Equal(t, "finished", got.Imports[0].State)
}

func TestAgentImportsRouteValidationAndAuth(t *testing.T) {
	t.Parallel()
	h, _, _ := newImportsRouteTestServer(t)

	valid := func() map[string]any {
		return map[string]any{
			"source":      "/Users/me/Videos/card-01",
			"state":       "running",
			"startedAt":   "2026-12-09T23:11:27Z",
			"filesDone":   1,
			"filesTotal":  10,
			"filesFailed": 0,
			"filesQueued": 9,
			"bytesDone":   100,
			"bytesTotal":  1000,
		}
	}

	// Bad state -> VALIDATION_FAILED
	b := valid()
	b["state"] = "bogus"
	rec := agentRequest(t, h, http.MethodPut, "/api/v1/agent/imports/run-1", routeTestAgentKey, b)
	requireAgentProblem(t, rec, http.StatusBadRequest, apierr.CodeValidationFailed)

	// Negative count -> VALIDATION_FAILED
	b = valid()
	b["filesDone"] = -1
	rec = agentRequest(t, h, http.MethodPut, "/api/v1/agent/imports/run-1", routeTestAgentKey, b)
	requireAgentProblem(t, rec, http.StatusBadRequest, apierr.CodeValidationFailed)

	// Too-long source -> VALIDATION_FAILED
	b = valid()
	b["source"] = strings.Repeat("a", 1025)
	rec = agentRequest(t, h, http.MethodPut, "/api/v1/agent/imports/run-1", routeTestAgentKey, b)
	requireAgentProblem(t, rec, http.StatusBadRequest, apierr.CodeValidationFailed)

	// Bad runId (special characters) -> VALIDATION_FAILED
	rec = agentRequest(t, h, http.MethodPut, "/api/v1/agent/imports/bad.run!id", routeTestAgentKey, valid())
	requireAgentProblem(t, rec, http.StatusBadRequest, apierr.CodeValidationFailed)

	// Too-long runId (>64 chars) -> VALIDATION_FAILED
	rec = agentRequest(t, h, http.MethodPut, "/api/v1/agent/imports/"+strings.Repeat("x", 65), routeTestAgentKey, valid())
	requireAgentProblem(t, rec, http.StatusBadRequest, apierr.CodeValidationFailed)

	// Too-long currentPhase (>32 chars) -> VALIDATION_FAILED
	b = valid()
	b["currentPhase"] = strings.Repeat("p", 33)
	rec = agentRequest(t, h, http.MethodPut, "/api/v1/agent/imports/run-1", routeTestAgentKey, b)
	requireAgentProblem(t, rec, http.StatusBadRequest, apierr.CodeValidationFailed)

	// Browser principal calling the agent route is refused.
	raw, err := json.Marshal(valid())
	require.NoError(t, err)
	browserReq := httptest.NewRequest(http.MethodPut, "/api/v1/agent/imports/run-1", strings.NewReader(string(raw)))
	browserReq.Header.Set("Content-Type", "application/json")
	browserReq.Header.Set("X-Authentik-Username", "alice")
	browserReq.Header.Set("X-Authentik-Groups", "admins")
	browserRec := httptest.NewRecorder()
	h.ServeHTTP(browserRec, browserReq)
	assert.Equal(t, http.StatusUnauthorized, browserRec.Code)

	// 8 running imports succeed; 9th returns 429 TOO_MANY_IMPORTS.
	for i := 1; i <= 8; i++ {
		b := valid()
		b["source"] = fmt.Sprintf("/Volumes/Card-%d", i)
		rec = agentRequest(t, h, http.MethodPut, fmt.Sprintf("/api/v1/agent/imports/r-%d", i), routeTestAgentKey, b)
		require.Equal(t, http.StatusNoContent, rec.Code)
	}
	rec = agentRequest(t, h, http.MethodPut, "/api/v1/agent/imports/r-9", routeTestAgentKey, valid())
	requireAgentProblem(t, rec, http.StatusTooManyRequests, apierr.CodeTooManyImports)
}

func TestBrowserDismissImportRoute(t *testing.T) {
	t.Parallel()
	h, _, hub := newImportsRouteTestServer(t)

	const putPath = "/api/v1/agent/imports/run-01"
	const deletePath = "/api/v1/imports/test-device/run-01"
	snap := sampleSnapshot("paused", time.Date(2026, 12, 9, 23, 0, 0, 0, time.UTC))
	put := agentRequest(t, h, http.MethodPut, putPath, routeTestAgentKey, snap)
	require.Equal(t, http.StatusNoContent, put.Code, "body: %s", put.Body.String())

	request := func(method, path, username string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		if username != "" {
			req.Header.Set("X-Authentik-Username", username)
			req.Header.Set("X-Authentik-Groups", "viewers")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	list := func() []AgentImportDTO {
		rec := request(http.MethodGet, "/api/v1/imports", "alice")
		require.Equal(t, http.StatusOK, rec.Code, "body: %s", rec.Body.String())
		var got ListImportsOutput
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got.Body))
		return got.Body.Imports
	}
	ch, unsub := hub.Subscribe()
	defer unsub()

	assert.Equal(t, http.StatusForbidden, request(http.MethodDelete, deletePath, "").Code)
	require.Len(t, list(), 1)

	rec := request(http.MethodDelete, deletePath, "alice")
	require.Equal(t, http.StatusNoContent, rec.Code, "body: %s", rec.Body.String())
	select {
	case <-ch:
	default:
		t.Fatal("expected SSE nudge after import dismissal")
	}
	assert.Empty(t, list())
	assert.Equal(t, http.StatusNotFound, request(http.MethodDelete, deletePath, "alice").Code)

	put = agentRequest(t, h, http.MethodPut, putPath, routeTestAgentKey, snap)
	require.Equal(t, http.StatusNoContent, put.Code, "body: %s", put.Body.String())
	require.Len(t, list(), 1)
}
