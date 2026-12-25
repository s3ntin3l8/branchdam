package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

const (
	readinessPath = "/readyz"
	// readinessTimeout bounds the whole GET /readyz request. It stays below
	// the -healthcheck client's timeout so a failing probe still gets its 503.
	// context deadlines run on real time, so a frozen demo clock is no issue.
	readinessTimeout = 2 * time.Second
)

var errNoActiveStorage = errors.New("no active storage location")

type readinessResponse struct {
	Status string            `json:"status"`
	Checks map[string]string `json:"checks"`
}

// readinessBypass serves GET and HEAD /readyz straight from the mux, ahead of
// the auth chain. The probe carries no credentials, and the chain can itself
// read or write the database (sessions, forward-JIT, the account gate), so a
// wedged writer would hang a request before it reached the handler.
func readinessBypass(mux, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == readinessPath && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			mux.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// handleReady answers whether the server can do its work, unlike /healthz,
// which only says the process is up. The body names the checks and nothing
// else: it is served to anonymous callers, so errors go to the log only.
func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), readinessTimeout)
	defer cancel()

	checks := []struct {
		name string
		run  func(context.Context) error
	}{
		{"reader", s.checkReader},
		{"writer", s.checkWriter},
		{"storage", s.checkStorage},
	}

	// Each check runs in its own goroutine because SQLite stuck in a syscall
	// or waiting on its busy_timeout does not return when ctx expires.
	// singleflight keeps one of each in flight, so repeated or concurrent
	// probes neither pile up goroutines nor queue for the writer.
	results := make([]<-chan singleflight.Result, len(checks))
	for i, c := range checks {
		results[i] = s.readinessFlights.DoChan(c.name, func() (any, error) {
			// Shared between callers, so not tied to one request's context.
			checkCtx, done := context.WithTimeout(context.WithoutCancel(ctx), readinessTimeout)
			defer done()
			return nil, c.run(checkCtx)
		})
	}

	resp := readinessResponse{Status: "ok", Checks: make(map[string]string, len(checks))}
	code := http.StatusOK
	for i, c := range checks {
		if err := awaitCheck(ctx, results[i]); err != nil {
			s.log.Warn("readiness check failed", "check", c.name, "err", err)
			resp.Status, resp.Checks[c.name], code = "unavailable", "failed", http.StatusServiceUnavailable
			continue
		}
		resp.Checks[c.name] = "ok"
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(resp)
}

// awaitCheck returns a finished check's error, or ctx's error if the check
// has not finished. A result that is already there wins over an expired ctx,
// which a slower check earlier in the list may have used up.
func awaitCheck(ctx context.Context, result <-chan singleflight.Result) error {
	select {
	case res := <-result:
		return res.Err
	default:
	}
	select {
	case res := <-result:
		return res.Err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Server) checkReader(ctx context.Context) error {
	_, err := s.db.Reader.PingDatabase(ctx)
	return err
}

// checkWriter proves the single writer connection can be acquired and can
// start a write transaction. It writes nothing.
func (s *Server) checkWriter(ctx context.Context) error {
	return s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.PingDatabase(ctx)
		return err
	})
}

// checkStorage reads the database only: touching a mount could hang the probe.
func (s *Server) checkStorage(ctx context.Context) error {
	n, err := s.db.Reader.CountActiveStorageLocations(ctx)
	if err != nil {
		return err
	}
	if n == 0 {
		return errNoActiveStorage
	}
	return nil
}
