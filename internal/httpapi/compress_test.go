package httpapi

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/testutil"
)

var compressibleJS = strings.Repeat("export const answer = 42;\n", 400)

func compressTestServer(t *testing.T) *Server {
	t.Helper()
	srv, database := fullTestServer(t)
	srv.spa = fstest.MapFS{
		"index.html":           {Data: []byte("<!doctype html>__BRANCHDAM_ORIGIN__" + strings.Repeat("<p>shell</p>", 200))},
		"assets/app-abc123.js": {Data: []byte(compressibleJS)},
		"theme-init.js":        {Data: []byte("//x")},
	}
	ctx := context.Background()
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "gzip-test", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		for i := range 20 {
			if _, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: uuid.NewString(), StorageLocationID: loc.ID,
				FilePath: fmt.Sprintf("/tmp/gzip/photo-%02d.jpg", i), FileName: fmt.Sprintf("photo-%02d.jpg", i), FileExt: "jpg",
				IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	return srv
}

func get(h http.Handler, method, path, acceptEncoding string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("X-Authentik-Username", "alice")
	if acceptEncoding != "" {
		req.Header.Set("Accept-Encoding", acceptEncoding)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func gunzip(t *testing.T, data []byte) []byte {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("gunzip: %v", err)
	}
	return out
}

func TestCompressThroughHandler(t *testing.T) {
	t.Parallel()
	h := compressTestServer(t).Handler()

	for _, tc := range []struct{ name, path, cacheControl string }{
		{"asset list", "/api/v1/assets?limit=100", ""},
		{"hashed js", "/assets/app-abc123.js", "public, max-age=31536000, immutable"},
		{"shell", "/", "no-cache"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plain := get(h, http.MethodGet, tc.path, "")
			if plain.Code != http.StatusOK || plain.Header().Get("Content-Encoding") != "" {
				t.Fatalf("plain: status %d, Content-Encoding %q", plain.Code, plain.Header().Get("Content-Encoding"))
			}
			if plain.Body.Len() < gzipMinSize {
				t.Fatalf("fixture too small: %d bytes", plain.Body.Len())
			}
			for _, accept := range []string{"", "gzip;q=0", "br", "*;q=0"} {
				rr := get(h, http.MethodGet, tc.path, accept)
				if got := rr.Header().Get("Content-Encoding"); got != "" {
					t.Errorf("Accept-Encoding %q: Content-Encoding = %q", accept, got)
				}
				if got := rr.Header().Get("Vary"); got != "Accept-Encoding" {
					t.Errorf("Accept-Encoding %q: Vary = %q", accept, got)
				}
				if !bytes.Equal(rr.Body.Bytes(), plain.Body.Bytes()) {
					t.Errorf("Accept-Encoding %q: body differs", accept)
				}
			}
			// Twice: the second hit on a SPA file comes from the cache.
			for range 2 {
				rr := get(h, http.MethodGet, tc.path, "br, gzip;q=0.8")
				if got := rr.Header().Get("Content-Encoding"); got != "gzip" {
					t.Fatalf("Content-Encoding = %q, want gzip", got)
				}
				if got := rr.Header().Values("Vary"); len(got) != 1 || got[0] != "Accept-Encoding" {
					t.Errorf("Vary = %q", got)
				}
				if got := rr.Header().Get("Cache-Control"); got != tc.cacheControl {
					t.Errorf("Cache-Control = %q, want %q", got, tc.cacheControl)
				}
				if got := rr.Header().Get("Content-Type"); got != plain.Header().Get("Content-Type") {
					t.Errorf("Content-Type = %q, want %q", got, plain.Header().Get("Content-Type"))
				}
				if got := rr.Header().Get("Content-Length"); got != "" && got != fmt.Sprint(rr.Body.Len()) {
					t.Errorf("Content-Length = %s for %d bytes", got, rr.Body.Len())
				}
				if rr.Header().Get("ETag") != "" {
					t.Error("unexpected ETag")
				}
				if rr.Body.Len() >= plain.Body.Len() {
					t.Errorf("not smaller: %d vs %d", rr.Body.Len(), plain.Body.Len())
				}
				if !bytes.Equal(gunzip(t, rr.Body.Bytes()), plain.Body.Bytes()) {
					t.Error("decoded body differs from the plain one")
				}
			}
		})
	}

	t.Run("small file", func(t *testing.T) {
		rr := get(h, http.MethodGet, "/theme-init.js", "gzip")
		if rr.Header().Get("Content-Encoding") != "" || rr.Body.String() != "//x" {
			t.Errorf("Content-Encoding %q, body %q", rr.Header().Get("Content-Encoding"), rr.Body.String())
		}
	})
}

// Every kind that must stay uncompressed, each with a body and headers that
// would otherwise qualify.
func TestCompressExclusions(t *testing.T) {
	t.Parallel()
	body := strings.Repeat(`{"a":"b"}`, 500)
	type kind struct {
		name, method, path string
		reqHeader          map[string]string
		respHeader         map[string]string
		status             int
	}
	kinds := []kind{
		{name: "HEAD", method: http.MethodHead},
		{name: "204", status: http.StatusNoContent},
		{name: "304", status: http.StatusNotModified},
		{name: "206", status: http.StatusPartialContent},
		{name: "range request", reqHeader: map[string]string{"Range": "bytes=0-"}},
		{name: "content range", respHeader: map[string]string{"Content-Range": "bytes 0-1/2"}},
		{name: "already encoded", respHeader: map[string]string{"Content-Encoding": "br"}},
		{name: "strong etag", respHeader: map[string]string{"ETag": `"abc"`}},
		{name: "cookie", respHeader: map[string]string{"Set-Cookie": "session=secret"}},
		{name: "thumbnail", respHeader: map[string]string{"Content-Type": "image/jpeg"}},
		{name: "preview clip", respHeader: map[string]string{"Content-Type": "video/mp4"}},
		{name: "audio", respHeader: map[string]string{"Content-Type": "audio/mpeg"}},
		{name: "download", respHeader: map[string]string{"Content-Type": "application/zip"}},
	}
	for _, path := range []string{
		"/api/v1/events", "/mcp", "/mcp/", "/.well-known/oauth-protected-resource",
		"/api/v1/assets/1/stream", "/api/v1/agent/assets/u/content",
		"/api/v1/assets/1/thumbnail", "/api/v1/agent/assets/u/thumbnail",
		"/api/v1/assets/1/preview-clip", "/api/v1/assets/1/segment", "/api/v1/faces/appearances/1/crop",
		"/api/v1/setup/admin", "/api/v1/login", "/api/v1/session",
		"/api/v1/mfa/setup", "/api/v1/password-reset/confirm",
		"/api/v1/admin/users/1/reset-password", "/api/v1/users/me/pats",
		"/api/v1/companion/pairings", "/api/v1/companion/pairings/1/credentials",
		"/api/v1/companion/pairings/1/qr.svg", "/api/v1/agent/handshake",
		"/api/v1/publish/preview", "/api/v1/publish/activate", "/api/v1/publish/apply-rules",
		"/api/v1/config", "/api/v1/settings",
		"/api/v1/upload", "/api/v1/uploads/tus/x", "/api/v1/agent/upload",
		"/api/v1/agent/uploads/tus/x", "/api/v1/backup",
	} {
		kinds = append(kinds, kind{name: path, path: path})
	}
	kinds = append(kinds,
		kind{name: "inbox upload", method: http.MethodPost, path: "/api/v1/agent/inbox"},
		kind{name: "LUT upload", method: http.MethodPut, path: "/api/v1/settings/luts/dlog"})

	for _, k := range kinds {
		t.Run(k.name, func(t *testing.T) {
			t.Parallel()
			h := compressMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				for name, v := range k.respHeader {
					w.Header().Set(name, v)
				}
				if k.status != 0 {
					w.WriteHeader(k.status)
				}
				_, _ = io.WriteString(w, body)
			}))
			method, path := k.method, k.path
			if method == "" {
				method = http.MethodGet
			}
			if path == "" {
				path = "/api/v1/things"
			}
			req := httptest.NewRequest(method, path, nil)
			req.Header.Set("Accept-Encoding", "gzip")
			for name, v := range k.reqHeader {
				req.Header.Set(name, v)
			}
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if got := rr.Header().Get("Content-Encoding"); got != k.respHeader["Content-Encoding"] {
				t.Errorf("Content-Encoding = %q", got)
			}
			if rr.Body.String() != body {
				t.Errorf("body changed: %d bytes", rr.Body.Len())
			}
		})
	}
}

func TestCompressWriter(t *testing.T) {
	t.Parallel()
	serve := func(handler http.HandlerFunc) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/things", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rr := httptest.NewRecorder()
		compressMiddleware(handler).ServeHTTP(rr, req)
		return rr
	}

	t.Run("small writes add up", func(t *testing.T) {
		want := strings.Repeat("0123456789", 300)
		rr := serve(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Length", fmt.Sprint(len(want)))
			w.WriteHeader(http.StatusCreated)
			for i := 0; i < len(want); i += 10 {
				_, _ = io.WriteString(w, want[i:i+10])
			}
		})
		if rr.Code != http.StatusCreated || rr.Header().Get("Content-Encoding") != "gzip" || rr.Header().Get("Content-Length") != "" {
			t.Fatalf("status %d, headers %v", rr.Code, rr.Header())
		}
		if got := string(gunzip(t, rr.Body.Bytes())); got != want {
			t.Errorf("decoded %d bytes, want %d", len(got), len(want))
		}
	})

	t.Run("below the minimum", func(t *testing.T) {
		rr := serve(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{}`)
		})
		if rr.Code != http.StatusNotFound || rr.Header().Get("Content-Encoding") != "" || rr.Body.String() != `{}` {
			t.Errorf("status %d, headers %v, body %q", rr.Code, rr.Header(), rr.Body.String())
		}
	})

	t.Run("flush reaches the client", func(t *testing.T) {
		big := strings.Repeat("x", 2*gzipMinSize)
		for _, first := range []string{"a", big} {
			var seen int
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/things", nil)
			req.Header.Set("Accept-Encoding", "gzip")
			compressMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/plain")
				_, _ = io.WriteString(w, first)
				if err := http.NewResponseController(w).Flush(); err != nil {
					t.Errorf("Flush: %v", err)
				}
				seen = rec.Body.Len()
			})).ServeHTTP(rec, req)
			if seen == 0 || !rec.Flushed {
				t.Errorf("%d bytes: nothing on the wire after Flush", len(first))
			}
		}
	})
}

func TestCompressLeavesEventsAlone(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), testutil.Timeout(t, 30*time.Second))
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Authentik-Username", "alice")
	req.Header.Set("Accept-Encoding", "gzip")
	res, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if got := res.Header.Get("Content-Encoding"); got != "" {
		t.Fatalf("Content-Encoding = %q", got)
	}
	lines := bufio.NewReader(res.Body)
	for i := range 3 {
		if i > 0 {
			srv.hub.Broadcast()
		}
		for {
			line, err := lines.ReadString('\n')
			if err != nil {
				t.Fatalf("event %d: %v", i, err)
			}
			if line == "event: progress\n" {
				break
			}
		}
	}
	cancel()
}

// countingFS counts how often each file is opened.
type countingFS struct {
	fs.FS
	opens *atomic.Int32
}

func (c countingFS) Open(name string) (fs.File, error) {
	c.opens.Add(1)
	return c.FS.Open(name)
}

func TestSPAGzipCache(t *testing.T) {
	t.Parallel()
	// Random bytes do not shrink: the stored form must be served all the same.
	random := make([]byte, 4*gzipMinSize)
	_, _ = rand.NewChaCha8([32]byte{1}).Read(random)
	for name, data := range map[string][]byte{"text": []byte(compressibleJS), "incompressible": random} {
		t.Run(name, func(t *testing.T) {
			var opens atomic.Int32
			c := &spaGzipCache{fsys: countingFS{fstest.MapFS{"assets/a.js": {Data: data}}, &opens}}
			first := c.gzipped("assets/a.js")
			afterFirst := opens.Load()
			second := c.gzipped("assets/a.js")
			if len(first) == 0 || &first[0] != &second[0] {
				t.Fatal("second call did not return the stored bytes")
			}
			if got := opens.Load(); got != afterFirst {
				t.Errorf("file reopened: %d opens, then %d", afterFirst, got)
			}
			if !bytes.Equal(gunzip(t, first), data) {
				t.Error("decoded bytes differ")
			}

			req := httptest.NewRequest(http.MethodGet, "/assets/a.js", nil)
			req.Header.Set("Accept-Encoding", "gzip")
			rr := httptest.NewRecorder()
			if !c.serve(rr, req, "assets/a.js") || !bytes.Equal(rr.Body.Bytes(), first) {
				t.Error("serve did not answer with the stored bytes")
			}
		})
	}
}
