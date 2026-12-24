package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/config"
)

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// accessLines returns the access-log records written so far.
func accessLines(t *testing.T, buf *lockedBuffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		if rec["msg"] == "http request" {
			out = append(out, rec)
		}
	}
	return out
}

func accessLogServer(t *testing.T, enabled bool) (*Server, *lockedBuffer) {
	t.Helper()
	srv, _ := fullTestServer(t)
	buf := &lockedBuffer{}
	srv.log = slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	srv.cfgProvider = staticConfigProvider{cfg: &config.Config{HTTP: config.HTTP{AccessLog: enabled}}}
	return srv, buf
}

func assertLine(t *testing.T, got map[string]any, want map[string]any) {
	t.Helper()
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %v, want %v (line %v)", k, got[k], v, got)
		}
	}
}

func TestAccessLogLine(t *testing.T) {
	t.Parallel()
	srv, buf := accessLogServer(t, true)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/me?token=sekrit", nil)
	req.Header.Set("X-Authentik-Username", "alice")
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	lines := accessLines(t, buf)
	if len(lines) != 1 {
		t.Fatalf("got %d access lines, want 1: %s", len(lines), buf.String())
	}
	assertLine(t, lines[0], map[string]any{
		"level": "INFO", "method": "GET", "pattern": "GET /api/v1/me",
		"status": float64(rr.Code), "bytes": float64(rr.Body.Len()), "principal": "user",
	})
	if _, ok := lines[0]["duration"].(float64); !ok {
		t.Errorf("duration missing: %v", lines[0])
	}
	for _, secret := range []string{"sekrit", "token", "alice"} {
		if strings.Contains(buf.String(), secret) {
			t.Errorf("log contains %q: %s", secret, buf.String())
		}
	}
}

func TestAccessLogPrincipalAndLevel(t *testing.T) {
	t.Parallel()
	srv, buf := accessLogServer(t, true)
	h := srv.Handler()

	for _, tc := range []struct {
		method, path, key string
		want              map[string]any
	}{
		{http.MethodGet, "/healthz", "", map[string]any{"level": "DEBUG", "pattern": "GET /healthz", "principal": "anonymous", "status": float64(200)}},
		{http.MethodGet, "/assets/app.js", "", map[string]any{"level": "DEBUG", "pattern": "GET /"}},
		{http.MethodGet, "/api/v1/nope", "", map[string]any{"level": "INFO", "pattern": "GET /"}},
		// Rejected by the agent chain, before the mux: still logged.
		{http.MethodGet, "/api/v1/agent/handshake", "wrong", map[string]any{"level": "INFO", "status": float64(401), "principal": "anonymous"}},
		{http.MethodGet, "/api/v1/agent/collections", routeTestAgentKey, map[string]any{"principal": "machine"}},
		{"BREW", "/api/v1/me", "", map[string]any{"method": "OTHER"}},
	} {
		before := len(accessLines(t, buf))
		req := httptest.NewRequest(tc.method, tc.path, nil)
		if tc.key != "" {
			req.Header.Set("X-API-Key", tc.key)
		}
		h.ServeHTTP(httptest.NewRecorder(), req)
		lines := accessLines(t, buf)[before:]
		if len(lines) != 1 {
			t.Fatalf("%s %s: got %d access lines, want 1", tc.method, tc.path, len(lines))
		}
		assertLine(t, lines[0], tc.want)
	}
}

func TestAccessLogPATPrincipal(t *testing.T) {
	t.Parallel()
	srv, _, patSvc, userID := newPATTestServer(t)
	buf := &lockedBuffer{}
	srv.log = slog.New(slog.NewJSONHandler(buf, nil))
	srv.cfgProvider = staticConfigProvider{cfg: &config.Config{HTTP: config.HTTP{AccessLog: true}}}
	token, _, err := patSvc.Mint(context.Background(), userID, "access-log", []string{"*"}, 0)
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/users/me/pats", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	srv.Handler().ServeHTTP(httptest.NewRecorder(), req)

	lines := accessLines(t, buf)
	if len(lines) != 1 {
		t.Fatalf("got %d access lines, want 1: %s", len(lines), buf.String())
	}
	assertLine(t, lines[0], map[string]any{"principal": "pat", "status": float64(200)})
}

func TestAccessLogDisabled(t *testing.T) {
	t.Parallel()
	srv, buf := accessLogServer(t, false)
	srv.Handler().ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/me", nil))
	if lines := accessLines(t, buf); len(lines) != 0 {
		t.Errorf("accessLog: false still logged %v", lines)
	}
}

func TestAccessLogNoInjection(t *testing.T) {
	t.Parallel()
	srv, _ := accessLogServer(t, true)
	buf := &lockedBuffer{}
	srv.log = slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	h := srv.Handler()
	startup := len(buf.String()) // Handler() warns about the empty authz.groups

	for _, target := range []string{
		"/api/v1/me%0d%0alevel=ERROR%20msg=forged",
		"/api/v1/me?q=%0d%0alevel=ERROR%20msg=forged",
		"/api//v1/%0d%0aforged",
	} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, target, nil))
	}
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodConnect, "/api/v1/forged", nil))

	out := buf.String()[startup:]
	if strings.Contains(out, "forged") {
		t.Errorf("request-controlled text reached the log: %s", out)
	}
	if got := strings.Count(out, "\n"); got != strings.Count(out, `msg="http request"`) {
		t.Errorf("unexpected extra log lines: %s", out)
	}
}

func TestAccessLogSSEFlushes(t *testing.T) {
	t.Parallel()
	srv, buf := accessLogServer(t, true)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Authentik-Username", "alice")
	res, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	// The first event arrives while the handler is still running only if the
	// wrapped writer flushes.
	line, err := bufio.NewReader(res.Body).ReadString('\n')
	if err != nil {
		t.Fatalf("read first event: %v", err)
	}
	if line != "event: progress\n" {
		t.Errorf("first line = %q", line)
	}
	cancel()
	ts.Close() // waits for the handler, and so for its access line

	lines := accessLines(t, buf)
	if len(lines) != 1 {
		t.Fatalf("got %d access lines, want 1: %s", len(lines), buf.String())
	}
	assertLine(t, lines[0], map[string]any{"level": "DEBUG", "pattern": "GET /api/v1/events", "status": float64(200)})
}

// The stream handler and net/http's sendfile path both depend on ReadFrom
// being offered exactly when the wrapped writer has it.
func TestAccessLogKeepsReaderFrom(t *testing.T) {
	t.Parallel()
	buf := &lockedBuffer{}
	log := slog.New(slog.NewJSONHandler(buf, nil))
	var has bool
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, has = w.(io.ReaderFrom)
		_, _ = io.Copy(w, io.LimitReader(strings.NewReader("hello"), 5))
	})
	h := accessLogMiddleware(log, http.NewServeMux(), next)

	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	if has {
		t.Error("wrapper offers ReadFrom over a writer without it")
	}

	ts := httptest.NewServer(h)
	defer ts.Close()
	res, err := ts.Client().Get(ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	ts.Close()
	if !has {
		t.Error("wrapper hides the server writer's ReadFrom")
	}
	for _, line := range accessLines(t, buf) {
		assertLine(t, line, map[string]any{"bytes": float64(5), "status": float64(200)})
	}
}

func TestStatusWriterHijack(t *testing.T) {
	t.Parallel()
	buf := &lockedBuffer{}
	log := slog.New(slog.NewJSONHandler(buf, nil))
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Errorf("Hijack: %v", err)
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\n\r\n")
		_ = rw.Flush()
	})
	ts := httptest.NewServer(accessLogMiddleware(log, http.NewServeMux(), next))
	defer ts.Close()

	res, err := ts.Client().Get(ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	ts.Close()
	if res.StatusCode != http.StatusSwitchingProtocols {
		t.Errorf("status = %d", res.StatusCode)
	}
}

func TestAccessLogPanic(t *testing.T) {
	t.Parallel()
	buf := &lockedBuffer{}
	log := slog.New(slog.NewJSONHandler(buf, nil))
	next := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") })
	h := recoverMiddleware(slog.New(slog.DiscardHandler), accessLogMiddleware(log, http.NewServeMux(), next))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	lines := accessLines(t, buf)
	if len(lines) != 1 {
		t.Fatalf("got %d access lines, want 1", len(lines))
	}
	assertLine(t, lines[0], map[string]any{"status": float64(500), "pattern": "unmatched"})
}

// errHandler records the state of the context each record is logged with.
type errHandler struct {
	slog.Handler
	errs *[]error
}

func (h errHandler) Handle(ctx context.Context, r slog.Record) error {
	*h.errs = append(*h.errs, ctx.Err())
	return h.Handler.Handle(ctx, r)
}

// A handler may drop records whose context is done, so a client that goes away
// must not cancel the context the access line is logged with.
func TestAccessLogClientCancelled(t *testing.T) {
	t.Parallel()
	buf := &lockedBuffer{}
	var errs []error
	log := slog.New(errHandler{slog.NewJSONHandler(buf, nil), &errs})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	next := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { cancel() })
	h := accessLogMiddleware(log, http.NewServeMux(), next)
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil))

	if lines := accessLines(t, buf); len(lines) != 1 {
		t.Fatalf("got %d access lines, want 1", len(lines))
	}
	if len(errs) != 1 || errs[0] != nil {
		t.Errorf("log context errors = %v, want one nil", errs)
	}
}
