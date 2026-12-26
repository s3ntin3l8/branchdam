package httpapi

import (
	"compress/gzip"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
)

// gzipMinSize is the smallest body worth compressing: below about one packet
// gzip saves nothing.
const gzipMinSize = 1024

// gzipTypes is the allow-list of response content types that are compressed.
// Everything else, images, video and audio included, goes out as it is;
// SVG is the one text format among the image types.
var gzipTypes = map[string]bool{
	"application/json":          true,
	"application/problem+json":  true,
	"application/manifest+json": true,
	"application/javascript":    true,
	"text/javascript":           true,
	"text/html":                 true,
	"text/css":                  true,
	"text/plain":                true,
	"text/csv":                  true,
	"image/svg+xml":             true,
}

func gzipType(contentType string) bool {
	mt, _, err := mime.ParseMediaType(contentType)
	return err == nil && gzipTypes[mt]
}

// uncompressedRoots are paths whose responses are never compressed, each
// matching itself and everything below it.
var uncompressedRoots = []string{
	// Streams.
	"/api/v1/events", "/mcp",
	// Responses that carry a credential: compressed next to attacker-chosen
	// input, a secret can be guessed from the length (BREACH). A new route
	// that returns a token, key or cookie belongs here.
	"/.well-known",
	"/api/v1/setup", "/api/v1/login", "/api/v1/session", "/api/v1/mfa",
	"/api/v1/password-reset", "/api/v1/admin", "/api/v1/users/me/pats",
	"/api/v1/companion/pairings", "/api/v1/agent/handshake",
	"/api/v1/publish/preview", "/api/v1/publish/activate", "/api/v1/publish/apply-rules",
	// Uploads and backups.
	"/api/v1/upload", "/api/v1/uploads/tus",
	"/api/v1/agent/upload", "/api/v1/agent/uploads/tus",
	"/api/v1/backup",
}

// uncompressedPath reports whether responses for p must reach the client
// untouched. Such requests are not wrapped at all, so streaming handlers keep
// the writer (and its sendfile support) they had.
func uncompressedPath(method, p string) bool {
	for _, root := range uncompressedRoots {
		if p == root || strings.HasPrefix(p, root+"/") {
			return true
		}
	}
	// The multipart LUT upload; GET /api/v1/settings/luts stays compressible.
	if method == http.MethodPut && strings.HasPrefix(p, "/api/v1/settings/luts/") {
		return true
	}
	switch p {
	// The Mapbox token and tile URL keys. Exact: their sub-routes carry none.
	case "/api/v1/config", "/api/v1/settings":
		return true
	case "/api/v1/agent/inbox":
		return method == http.MethodPost
	}
	// Original media, whatever its type (a sidecar can be text), and the
	// derived images and clips.
	if !strings.HasPrefix(p, "/api/v1/") {
		return false
	}
	switch path.Base(p) {
	case "stream", "content", "thumbnail", "preview-clip", "segment", "crop":
		return true
	}
	return false
}

// acceptsGzip reports whether the request's Accept-Encoding allows gzip. An
// explicit gzip entry beats "*", and q=0 refuses.
func acceptsGzip(r *http.Request) bool {
	gzipQ, anyQ := -1.0, -1.0
	for _, header := range r.Header.Values("Accept-Encoding") {
		for _, part := range strings.Split(header, ",") {
			coding, params, _ := strings.Cut(part, ";")
			q := 1.0
			if name, value, ok := strings.Cut(params, "="); ok && strings.EqualFold(strings.TrimSpace(name), "q") {
				parsed, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
				if err != nil {
					parsed = 0
				}
				q = parsed
			}
			switch strings.ToLower(strings.TrimSpace(coding)) {
			case "gzip", "x-gzip":
				gzipQ = q
			case "*":
				anyQ = q
			}
		}
	}
	if gzipQ >= 0 {
		return gzipQ > 0
	}
	return anyQ > 0
}

func addVaryAcceptEncoding(h http.Header) {
	for _, v := range h.Values("Vary") {
		for _, field := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(field), "Accept-Encoding") {
				return
			}
		}
	}
	h.Add("Vary", "Accept-Encoding")
}

var gzipWriters = sync.Pool{New: func() any { return gzip.NewWriter(io.Discard) }}

// compressMiddleware gzips allow-listed responses of at least gzipMinSize for
// clients that accept it.
func compressMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if uncompressedPath(r.Method, r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		cw := &compressWriter{
			ResponseWriter: w,
			compress:       r.Method != http.MethodHead && r.Header.Get("Range") == "" && acceptsGzip(r),
		}
		// Not deferred: after a panic nothing held back may be sent, so that
		// recoverMiddleware can still answer 500.
		next.ServeHTTP(cw, r)
		cw.finish()
	})
}

// compressWriter holds a response back until it knows whether to gzip it:
// once the body reaches gzipMinSize, or the handler flushes or returns.
// Unwrap serves http.ResponseController (deadlines).
type compressWriter struct {
	http.ResponseWriter
	compress bool // the request allows a compressed answer

	status  int    // 0 until the handler sets or implies one
	decided bool   // the header has been sent on
	buf     []byte // body held back while undecided
	gz      *gzip.Writer
}

func (w *compressWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *compressWriter) WriteHeader(code int) {
	// 1xx responses are followed by the real one.
	if code < http.StatusOK && code != http.StatusSwitchingProtocols {
		w.ResponseWriter.WriteHeader(code)
		return
	}
	if w.status != 0 || w.decided {
		return
	}
	w.status = code
	h := w.Header()
	switch {
	case code == http.StatusSwitchingProtocols, code == http.StatusNoContent,
		code == http.StatusNotModified, code == http.StatusPartialContent,
		h.Get("Content-Encoding") != "", h.Get("Content-Range") != "",
		// A strong ETag names these exact bytes.
		h.Get("ETag") != "" && !strings.HasPrefix(h.Get("ETag"), "W/"),
		h.Get("Set-Cookie") != "",
		!gzipType(h.Get("Content-Type")):
		w.sendPlain()
		return
	}
	addVaryAcceptEncoding(h)
	if !w.compress {
		w.sendPlain()
		return
	}
	if n, err := strconv.Atoi(h.Get("Content-Length")); err == nil && n < gzipMinSize {
		w.sendPlain()
	}
}

// sendPlain sends the header as the handler left it; later writes pass through.
func (w *compressWriter) sendPlain() {
	w.decided = true
	w.ResponseWriter.WriteHeader(w.status)
}

func (w *compressWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	switch {
	case w.gz != nil:
		return w.gz.Write(b)
	case w.decided:
		return w.ResponseWriter.Write(b)
	}
	w.buf = append(w.buf, b...)
	if len(w.buf) >= gzipMinSize {
		if err := w.startGzip(); err != nil {
			return 0, err
		}
	}
	return len(b), nil
}

func (w *compressWriter) startGzip() error {
	h := w.Header()
	h.Del("Content-Length")
	h.Del("Accept-Ranges")
	h.Set("Content-Encoding", "gzip")
	w.decided = true
	w.ResponseWriter.WriteHeader(w.status)
	w.gz = gzipWriters.Get().(*gzip.Writer)
	w.gz.Reset(w.ResponseWriter)
	_, err := w.gz.Write(w.buf)
	w.buf = nil
	return err
}

// commitPlain sends a held-back response uncompressed.
func (w *compressWriter) commitPlain() error {
	if w.decided || w.status == 0 {
		return nil
	}
	w.sendPlain()
	if len(w.buf) == 0 {
		return nil
	}
	_, err := w.ResponseWriter.Write(w.buf)
	w.buf = nil
	return err
}

func (w *compressWriter) finish() {
	if w.gz != nil {
		// A failed close means the client is gone.
		_ = w.gz.Close()
		w.gz.Reset(io.Discard)
		gzipWriters.Put(w.gz)
		w.gz = nil
		return
	}
	_ = w.commitPlain()
}

func (w *compressWriter) Flush() { _ = w.FlushError() }

// FlushError is what http.ResponseController prefers over Flush. A handler
// that flushes wants its bytes on the wire now, so a response still below the
// threshold goes out plain.
func (w *compressWriter) FlushError() error {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	if w.gz != nil {
		if err := w.gz.Flush(); err != nil {
			return err
		}
	} else if err := w.commitPlain(); err != nil {
		return err
	}
	return http.NewResponseController(w.ResponseWriter).Flush()
}
