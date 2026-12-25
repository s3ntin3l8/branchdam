package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/auth/session"
	"github.com/s3ntin3l8/branchdam/internal/auth/users"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/httpapi"
	"github.com/s3ntin3l8/branchdam/internal/sse"
)

// The HEALTHCHECK carries no credential, so it must pass in auth.mode local.
func TestRunHealthcheckLocalAuthMode(t *testing.T) {
	database, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "health.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		_, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name: "archive", RootPath: "/storage/archive", Tier: "TIER3_MASTER_ARCHIVE",
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	userService := users.NewService(database, "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", users.ServiceOptions{
		CookieKey: []byte("test-cookie-key-must-be-32-bytes!"),
	})
	api := httpapi.New(httpapi.Deps{
		Config:  &config.Config{Auth: config.Auth{Mode: string(auth.AuthModeLocal)}},
		DB:      database,
		Hub:     sse.New(),
		Version: "test",
		LocalAuth: &httpapi.LocalAuthDeps{
			Users:     userService,
			SessionMw: session.New(userService, session.Config{CookieName: "branchdam_session"}),
			AuthMode:  auth.AuthModeLocal,
		},
	})
	srv := httptest.NewServer(api.Handler())
	defer srv.Close()

	if got := runHealthcheck(srv.Listener.Addr().String()); got != 0 {
		t.Errorf("runHealthcheck = %d, want 0", got)
	}
	resp, err := http.Get(srv.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("GET /healthz = %d, want 200", resp.StatusCode)
	}
}
