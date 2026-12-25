package httpapi

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/clock"
)

// The access log sits outside authentication, so requests the auth chains
// reject are logged too. It never writes a request's path, query, headers or
// user identifiers: every attribute is either server-defined or numeric
// (CodeQL go/log-injection).

type accessPrincipalKey struct{}

// accessPrincipal is filled in by noteAccessPrincipal, which runs after
// authentication on a copy of the request the access log never sees.
type accessPrincipal struct{ kind string }

const principalAnonymous = "anonymous"

// noteAccessPrincipal records the resolved principal's kind for the access
// log. It gates nothing.
func noteAccessPrincipal(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rec, ok := r.Context().Value(accessPrincipalKey{}).(*accessPrincipal); ok {
			rec.kind = principalKind(r.Context())
		}
		next.ServeHTTP(w, r)
	})
}

func principalKind(ctx context.Context) string {
	p, ok := auth.From(ctx)
	switch {
	case !ok:
		return principalAnonymous
	case p.Kind == auth.KindMachine:
		return "machine"
	case p.Kind != auth.KindUser || !p.Authenticated:
		return principalAnonymous
	case p.AuthProvider == auth.AuthProviderPAT:
		return "pat"
	default:
		return "user"
	}
}

// accessLogMiddleware logs one line per request. mux only supplies the
// matched route pattern, which works for requests rejected before reaching it.
func accessLogMiddleware(log *slog.Logger, mux *http.ServeMux, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := clock.Real()
		who := &accessPrincipal{kind: principalAnonymous}
		pattern := routePattern(mux, r)
		level := accessLogLevel(r, pattern)
		sw := &statusWriter{ResponseWriter: w}
		var out http.ResponseWriter = sw
		if _, ok := w.(io.ReaderFrom); ok {
			out = readerFromStatusWriter{sw}
		}
		returned := false
		// Deferred so a panicking handler still gets its line; the panic
		// carries on to recoverMiddleware.
		defer func(ctx context.Context) {
			status := sw.status
			switch {
			case status != 0:
			case returned:
				status = http.StatusOK
			default:
				status = http.StatusInternalServerError
			}
			log.LogAttrs(ctx, level, "http request",
				slog.String("method", logMethod(r.Method)),
				slog.String("pattern", pattern),
				slog.Int("status", status),
				slog.Int64("bytes", sw.bytes),
				slog.Duration("duration", time.Since(start)),
				slog.String("principal", who.kind))
		}(context.WithoutCancel(r.Context())) // keeps the request values; a client disconnect must not suppress the line
		next.ServeHTTP(out, r.WithContext(context.WithValue(r.Context(), accessPrincipalKey{}, who)))
		returned = true
	})
}

const patternUnmatched = "unmatched"

// routePattern returns the mux pattern matching r. CONNECT is skipped: for
// it ServeMux can answer with the request path in place of a pattern.
func routePattern(mux *http.ServeMux, r *http.Request) string {
	if r.Method == http.MethodConnect {
		return patternUnmatched
	}
	if _, pattern := mux.Handler(r); pattern != "" {
		return pattern
	}
	return patternUnmatched
}

// accessLogLevel keeps probes, the SSE stream and static SPA files out of the
// INFO log.
func accessLogLevel(r *http.Request, pattern string) slog.Level {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return slog.LevelInfo
	}
	switch r.URL.Path {
	case "/healthz", "/readyz", "/api/v1/events":
		return slog.LevelDebug
	}
	// "GET /" is the SPA catch-all, which also answers unknown API paths.
	if pattern == "GET /" && !strings.HasPrefix(r.URL.Path, "/api/") {
		return slog.LevelDebug
	}
	return slog.LevelInfo
}

// logMethod bounds the client-chosen method to the standard ones.
func logMethod(method string) string {
	for _, m := range []string{
		http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodOptions, http.MethodConnect, http.MethodTrace,
	} {
		if method == m {
			return m
		}
	}
	return "OTHER"
}

// statusWriter records the status and body size of a response. Flush and Hijack
// are forwarded and Unwrap serves http.ResponseController. ReadFrom lives on
// readerFromStatusWriter.
type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *statusWriter) WriteHeader(code int) {
	// 1xx responses are followed by the real one.
	if w.status == 0 && (code >= http.StatusOK || code == http.StatusSwitchingProtocols) {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += int64(n)
	return n, err
}

// readerFromStatusWriter is used only when the wrapped writer has ReadFrom, so
// sendfile survives. handleAssetStream picks its copy strategy by asserting
// io.ReaderFrom, so the wrapper must not claim it otherwise.
type readerFromStatusWriter struct{ *statusWriter }

func (w readerFromStatusWriter) ReadFrom(src io.Reader) (int64, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.(io.ReaderFrom).ReadFrom(src)
	w.bytes += n
	return n, err
}

func (w *statusWriter) Flush() { _ = w.FlushError() }

// FlushError is what http.ResponseController prefers over Flush, so a dead
// connection's error still reaches the caller.
func (w *statusWriter) FlushError() error {
	err := http.NewResponseController(w.ResponseWriter).Flush()
	if err == nil && w.status == 0 {
		w.status = http.StatusOK
	}
	return err
}

func (w *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err == nil && w.status == 0 {
		w.status = http.StatusSwitchingProtocols
	}
	return conn, rw, err
}
