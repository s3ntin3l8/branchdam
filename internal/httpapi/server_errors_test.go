package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/apierr"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

const closedDBText = "sql: database is closed"

func closedConn(t *testing.T) *sql.DB {
	t.Helper()
	conn, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	require.NoError(t, conn.Close())
	return conn
}

// closedForQuery sends the sqlc query named name to a closed database and
// every other query to open, so authentication (which shares the reader) still
// works and the handler's own read is the one that fails.
type closedForQuery struct {
	sqlcgen.DBTX
	closed sqlcgen.DBTX
	name   string
}

func (c closedForQuery) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if strings.HasPrefix(query, "-- name: "+c.name+" ") {
		return c.closed.QueryContext(ctx, query, args...)
	}
	return c.DBTX.QueryContext(ctx, query, args...)
}

type errorBody struct {
	Detail string            `json:"detail"`
	Code   string            `json:"code"`
	Errors []json.RawMessage `json:"errors"`
}

func serveErrorBody(t *testing.T, h http.Handler, req *http.Request) (*httptest.ResponseRecorder, errorBody) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var body errorBody
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), rec.Body.String())
	return rec, body
}

func TestServerErrorsAreRedacted(t *testing.T) {
	t.Parallel()

	t.Run("browser route", func(t *testing.T) {
		t.Parallel()
		dbPath := filepath.Join(t.TempDir(), "server-errors.db")
		srv, database, _, _ := newMCPReviewServerAt(t, dbPath)
		open, err := sql.Open("sqlite3", dbPath)
		require.NoError(t, err)
		t.Cleanup(func() { _ = open.Close() })
		logs := &lockedBuffer{}
		srv.log = slog.New(slog.NewTextHandler(logs, nil))
		handler := srv.Handler()
		cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "alice", false, "local")
		database.Reader = sqlcgen.New(closedForQuery{DBTX: open, closed: closedConn(t), name: "ListSavedAssetFilters"})

		rec, body := serveErrorBody(t, handler, withSessionCookie(http.MethodGet, "/api/v1/saved-filters", cookie, nil))
		require.Equal(t, http.StatusInternalServerError, rec.Code, rec.Body.String())
		assert.Equal(t, "list saved filters", body.Detail)
		assert.Empty(t, body.Errors)
		assert.NotContains(t, rec.Body.String(), closedDBText)
		assert.Contains(t, logs.String(), closedDBText)
	})

	t.Run("agent route keeps its code", func(t *testing.T) {
		t.Parallel()
		srv, database, _, _, _, _ := serverWithGuard(t)
		logs := &lockedBuffer{}
		srv.log = slog.New(slog.NewTextHandler(logs, nil))
		handler := srv.Handler()
		database.Reader = sqlcgen.New(closedConn(t))

		req := httptest.NewRequest(http.MethodGet, "/api/v1/agent/assets", nil)
		req.Header.Set("X-API-Key", routeTestAgentKey)
		rec, body := serveErrorBody(t, handler, req)
		require.Equal(t, http.StatusInternalServerError, rec.Code, rec.Body.String())
		assert.Equal(t, apierr.CodeInternal, body.Code)
		assert.NotEmpty(t, body.Detail)
		assert.Empty(t, body.Errors)
		assert.NotContains(t, rec.Body.String(), closedDBText)
		assert.Contains(t, logs.String(), closedDBText)
	})

	t.Run("validation errors are kept", func(t *testing.T) {
		t.Parallel()
		srv, database, _, _ := newMCPReviewServer(t)
		handler := srv.Handler()
		cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "alice", false, "local")

		rec, body := serveErrorBody(t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?limit=0", cookie, nil))
		require.Equal(t, http.StatusUnprocessableEntity, rec.Code, rec.Body.String())
		assert.NotEmpty(t, body.Errors)
	})
}

func TestWriteJSONServerError(t *testing.T) {
	t.Parallel()
	logs := &lockedBuffer{}
	srv := &Server{log: slog.New(slog.NewTextHandler(logs, nil))}
	rec := httptest.NewRecorder()

	srv.writeJSONServerError(rec, "count users", errors.New("driver text\nforged line"))

	require.Equal(t, http.StatusInternalServerError, rec.Code)
	var body errorBody
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), rec.Body.String())
	assert.Equal(t, "count users", body.Detail)
	assert.Empty(t, body.Errors)
	assert.NotContains(t, rec.Body.String(), "driver text")
	// The text handler escapes the literal backslash sanitizeForLog leaves.
	assert.Contains(t, logs.String(), `driver text\\nforged line`)
}
