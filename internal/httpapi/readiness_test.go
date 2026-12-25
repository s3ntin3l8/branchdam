package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/testutil"
)

func addReadinessLocation(t *testing.T, database *db.DB) int64 {
	t.Helper()
	var id int64
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name: "ready", RootPath: "/storage/ready", Tier: "TIER3_MASTER_ARCHIVE",
		})
		id = loc.ID
		return err
	}))
	return id
}

func getReady(t *testing.T, h http.Handler) (int, readinessResponse) {
	t.Helper()
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	return decodeReady(t, rr)
}

func decodeReady(t *testing.T, rr *httptest.ResponseRecorder) (int, readinessResponse) {
	t.Helper()
	var body readinessResponse
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &body), rr.Body.String())
	return rr.Code, body
}

func TestReadyzHealthy(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	addReadinessLocation(t, srv.db)

	code, body := getReady(t, srv.Handler())
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, readinessResponse{Status: "ok", Checks: map[string]string{
		"reader": "ok", "writer": "ok", "storage": "ok",
	}}, body)
}

func TestReadyzWriterHeld(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	addReadinessLocation(t, srv.db)
	handler := srv.Handler()

	held := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- srv.db.InTx(context.Background(), func(*sqlcgen.Queries) error {
			close(held)
			<-release
			return nil
		})
	}()
	<-held
	defer func() {
		close(release)
		assert.NoError(t, <-done)
	}()

	// Served off the test goroutine, so a handler that ignores its deadline
	// fails here and not at the package timeout.
	limit := testutil.Timeout(t, 2*readinessTimeout)
	served := make(chan *httptest.ResponseRecorder, 1)
	start := clock.Real()
	go func() {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		served <- rr
	}()
	var rr *httptest.ResponseRecorder
	select {
	case rr = <-served:
	case <-time.After(limit):
		t.Fatalf("GET /readyz did not answer within %s", limit)
	}
	assert.Less(t, clock.Real().Sub(start), limit)
	code, body := decodeReady(t, rr)
	assert.Equal(t, http.StatusServiceUnavailable, code)
	assert.Equal(t, readinessResponse{Status: "unavailable", Checks: map[string]string{
		"reader": "ok", "writer": "failed", "storage": "ok",
	}}, body)
}

func TestReadyzNoActiveStorage(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	id := addReadinessLocation(t, srv.db)
	require.NoError(t, srv.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		return q.SetStorageLocationActive(context.Background(), sqlcgen.SetStorageLocationActiveParams{ID: id, IsActive: 0})
	}))

	code, body := getReady(t, srv.Handler())
	assert.Equal(t, http.StatusServiceUnavailable, code)
	assert.Equal(t, "failed", body.Checks["storage"])
	assert.Equal(t, "ok", body.Checks["reader"])
	assert.Equal(t, "ok", body.Checks["writer"])
}

func TestReadyzNeedsNoCredentials(t *testing.T) {
	t.Parallel()
	for _, mode := range []auth.AuthMode{auth.AuthModeForward, auth.AuthModeLocal, auth.AuthModeBoth} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()
			e := newGateEnv(t, mode)
			addReadinessLocation(t, e.db)
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				rr := httptest.NewRecorder()
				e.handler.ServeHTTP(rr, httptest.NewRequest(method, "/readyz", nil))
				assert.Equal(t, http.StatusOK, rr.Code, "%s: %s", method, rr.Body.String())
			}
		})
	}
}
