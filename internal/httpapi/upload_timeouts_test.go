package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/hashing"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

// testUploadIdle is what the configured 1 s upload timeouts shrink to here. It
// stays above the server's own testServerTimeout, so only the upload handling
// can explain a request that lasts longer than that. The server timeout also
// bounds the TLS handshake and the header read, so it must leave a busy runner
// room for both; ten chunks at testUploadPace outlast both deadlines.
const (
	testUploadIdle    = 750 * time.Millisecond
	testServerTimeout = 500 * time.Millisecond
	testUploadPace    = 100 * time.Millisecond
)

func shortenUploadTimeouts(srv *Server) {
	srv.cfg().HTTP.ReadTimeoutSecs = 1
	srv.cfg().HTTP.WriteTimeoutSecs = 1
	srv.uploadTimeoutUnit = testUploadIdle
}

func uploadTimeoutServer(t *testing.T, http2 bool) (*httptest.Server, string) {
	t.Helper()
	return uploadTimeoutServerClosedBy(t, t, http2)
}

// uploadTimeoutServerClosedBy closes the server when closer finishes, not t.
// With an ancestor closer, the server keeps listening after t's cleanups have
// closed its DB and removed its archive, so ts must not be used once t returns.
func uploadTimeoutServerClosedBy(t, closer *testing.T, http2 bool) (*httptest.Server, string) {
	t.Helper()
	srv, database, _, _, _, _ := serverWithGuard(t)
	archive := t.TempDir()
	_, err := database.ExecInTx(context.Background(), `INSERT INTO storage_locations
		(name, root_path, tier, read_only, prunable) VALUES (?, ?, 'TIER3_MASTER_ARCHIVE', 0, 0)`, "UploadArchive", archive)
	require.NoError(t, err)
	syncGuardFromDB(t, srv, database)
	shortenUploadTimeouts(srv)
	// Probing the fake footage is not under test and costs a process per step.
	srv.prober = &probe.Prober{}

	ts := httptest.NewUnstartedServer(srv.Handler())
	// Short whole-request deadlines reproduce the production 15-second
	// failure without uploading a large file or slowing down the test suite.
	ts.Config.ReadTimeout = testServerTimeout
	ts.Config.WriteTimeout = testServerTimeout
	ts.EnableHTTP2 = http2
	if http2 {
		ts.StartTLS()
	} else {
		ts.Start()
	}
	closer.Cleanup(ts.Close)
	return ts, archive
}

func uploadTimeoutRequest(t *testing.T, web bool, content []byte) (*http.Request, []byte) {
	t.Helper()
	if web {
		req, _ := createMultipartUploadRequest(t, "vacation.mp4", content, nil)
		body, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		require.NoError(t, req.Body.Close())
		return req, body
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", nil)
	req.Header.Set("X-API-Key", routeTestAgentKey)
	req.Header.Set("X-Filename", "vacation.mp4")
	req.Header.Set("X-Blake3-Hash", uploadTestHash(t, content))
	return req, content
}

// Use real TCP connections: ResponseRecorder cannot reproduce server deadlines.
// These tests rely on real sub-second deadlines over TCP, so they stay
// serial: CPU starvation from parallel tests could fire the deadlines early.
func TestUploadsOutlastServerTimeouts(t *testing.T) {
	for _, protocol := range []string{"HTTP1", "HTTP2"} {
		for _, route := range []string{"agent", "web"} {
			t.Run(protocol+"/"+route, func(t *testing.T) {
				ts, archive := uploadTimeoutServer(t, protocol == "HTTP2")
				// About ten paced chunks: longer in total than one idle deadline.
				content := bytes.Repeat([]byte("vacation footage"), 640)
				template, body := uploadTimeoutRequest(t, route == "web", content)
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+template.URL.Path,
					&pacedUploadReader{reader: bytes.NewReader(body)})
				require.NoError(t, err)
				req.Header = template.Header
				req.ContentLength = int64(len(body))
				resp, err := ts.Client().Do(req)
				require.NoError(t, err)
				defer resp.Body.Close() //nolint:errcheck // read-only response
				require.Equal(t, http.StatusCreated, resp.StatusCode)
				if protocol == "HTTP2" {
					require.Equal(t, 2, resp.ProtoMajor)
				}
				var result AgentUploadResponse // shared response fields
				require.NoError(t, json.NewDecoder(resp.Body).Decode(&result))
				require.Equal(t, uploadTestHash(t, content), result.Blake3Hash)
				require.Equal(t, int64(len(content)), result.BytesWritten)
				stored, err := os.ReadFile(filepath.Join(archive, result.RelativePath))
				require.NoError(t, err)
				require.Equal(t, content, stored)
			})
		}
	}
}

type pacedUploadReader struct {
	reader *bytes.Reader
}

func (r *pacedUploadReader) Read(p []byte) (int, error) {
	if r.reader.Len() > 0 {
		time.Sleep(testUploadPace)
	}
	return r.reader.Read(p[:min(len(p), 1024)])
}

func TestStalledUploadsTimeOutAndRemovePartialFiles(t *testing.T) {
	parent := t
	for _, route := range []string{"agent", "web"} {
		t.Run(route, func(t *testing.T) {
			// net/http sleeps 500 ms before closing a connection whose body it
			// did not read, and Close waits for that. Closing from the parent
			// lets the sleep overlap the next subtest.
			ts, archive := uploadTimeoutServerClosedBy(t, parent, false)
			content := bytes.Repeat([]byte("footage"), 1024)
			template, body := uploadTimeoutRequest(t, route == "web", content)
			// A raw connection leaves the body unfinished without blocking a
			// client's body-copy goroutine while it receives the error response.
			conn, err := net.DialTimeout("tcp", ts.Listener.Addr().String(), time.Second)
			require.NoError(t, err)
			defer conn.Close() //nolint:errcheck // test cleanup
			require.NoError(t, conn.SetDeadline(time.Now().Add(5*time.Second)))
			// Taken before the first write: the server may arm its deadline
			// while the client is still sending.
			started := time.Now()
			_, err = fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: %s\r\nContent-Length: %d\r\n", template.URL.Path, ts.Listener.Addr(), len(body))
			require.NoError(t, err)
			require.NoError(t, template.Header.Write(conn))
			_, err = conn.Write(append([]byte("\r\n"), body[:len(body)/2]...))
			require.NoError(t, err)
			resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodPost})
			if err == nil {
				defer resp.Body.Close() //nolint:errcheck // read-only response
				require.Equal(t, http.StatusInternalServerError, resp.StatusCode)
			} else {
				// HTTP/1 may close rather than flush an error while the
				// unfinished request body is being discarded.
				require.True(t, errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF), "server must close before the client's deadline: %v", err)
			}
			require.GreaterOrEqual(t, time.Since(started), testUploadIdle, "request must reach the upload idle deadline")
			require.NoError(t, filepath.WalkDir(archive, func(_ string, entry fs.DirEntry, err error) error {
				require.NoError(t, err)
				require.True(t, entry.IsDir(), "partial upload must be removed")
				return nil
			}))
		})
	}
}

// Processing after the body is read must not inherit its idle deadline.
func TestUploadProcessingOutlastsReadTimeout(t *testing.T) {
	srv, _, _, _, _, _ := serverWithGuard(t)
	shortenUploadTimeouts(srv)
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w, finishUpload := srv.uploadTimeouts(w, r)
		defer finishUpload()
		_, err := io.Copy(io.Discard, r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		time.Sleep(testUploadIdle + testServerTimeout)
		_, _ = w.Write([]byte("stored"))
	}))
	ts.Config.ReadTimeout = testServerTimeout
	ts.Config.WriteTimeout = testServerTimeout
	ts.Start()
	defer ts.Close()
	client := ts.Client()
	client.Timeout = 5 * time.Second
	resp, err := client.Post(ts.URL, "application/octet-stream", bytes.NewReader([]byte("footage")))
	require.NoError(t, err)
	defer resp.Body.Close() //nolint:errcheck // read-only response
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, "stored", string(body))
}

func uploadTestHash(t *testing.T, content []byte) string {
	t.Helper()
	hash, err := hashing.FullHash(bytes.NewReader(content))
	require.NoError(t, err)
	return hash
}

func TestUploadEarlyResponseBoundsUnreadBody(t *testing.T) {
	srv, _, _, _, _, _ := serverWithGuard(t)
	srv.cfg().HTTP.ReadTimeoutSecs = 1
	srv.cfg().HTTP.WriteTimeoutSecs = 1
	done := make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		w, finishUpload := srv.uploadTimeouts(w, r)
		defer finishUpload()
		// A large dedup response can flush during JSON encoding before the
		// handler returns, while the incoming body has not been consumed.
		_, _ = w.Write(bytes.Repeat([]byte("response"), 1024))
	}))
	defer ts.Close()
	conn, err := net.DialTimeout("tcp", ts.Listener.Addr().String(), time.Second)
	require.NoError(t, err)
	defer conn.Close() //nolint:errcheck // test cleanup
	require.NoError(t, conn.SetDeadline(time.Now().Add(4*time.Second)))
	_, err = fmt.Fprint(conn, "POST / HTTP/1.1\r\nHost: localhost\r\nContent-Length: 16\r\n\r\nx")
	require.NoError(t, err)
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodPost})
	if err == nil {
		_ = resp.Body.Close()
	} else {
		require.True(t, errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF), "unread body must not hang the response: %v", err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("handler still blocked draining an unread body")
	}
}

func TestStalledHTTP2UploadsTimeOutAndRemovePartialFiles(t *testing.T) {
	for _, route := range []string{"agent", "web"} {
		t.Run(route, func(t *testing.T) {
			ts, archive := uploadTimeoutServer(t, true)
			template, body := uploadTimeoutRequest(t, route == "web", bytes.Repeat([]byte("footage"), 1024))
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			rd, wr := io.Pipe()
			defer rd.Close() //nolint:errcheck // test cleanup
			defer wr.Close() //nolint:errcheck // test cleanup
			stop := context.AfterFunc(ctx, func() { _ = rd.CloseWithError(ctx.Err()) })
			defer stop()
			go func() { _, _ = wr.Write(body[:len(body)/2]) }()
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+template.URL.Path, rd)
			require.NoError(t, err)
			req.Header = template.Header
			req.ContentLength = int64(len(body))
			started := time.Now()
			resp, err := ts.Client().Do(req)
			require.NoError(t, ctx.Err(), "server must stop a stalled HTTP/2 upload before the client deadline")
			require.GreaterOrEqual(t, time.Since(started), testUploadIdle)
			if err == nil {
				defer resp.Body.Close() //nolint:errcheck // read-only response
				require.Equal(t, 2, resp.ProtoMajor)
				require.Equal(t, http.StatusInternalServerError, resp.StatusCode)
			}
			// A stream-level timeout may reach the client just before the handler
			// has finished removing its partial file.
			require.Eventually(t, func() bool {
				err := filepath.WalkDir(archive, func(_ string, entry fs.DirEntry, err error) error {
					if err != nil {
						return err
					}
					if !entry.IsDir() {
						return fmt.Errorf("partial upload remains")
					}
					return nil
				})
				return err == nil
			}, time.Second, 10*time.Millisecond)
		})
	}
}

func TestUploadFlushRestoresDeadlines(t *testing.T) {
	for _, method := range []string{"Flush", "ResponseController"} {
		t.Run(method, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			finished := false
			w := &uploadResponseWriter{ResponseWriter: recorder, finish: func() { finished = true }}
			if method == "Flush" {
				w.Flush()
			} else {
				require.NoError(t, http.NewResponseController(w).Flush())
			}
			require.True(t, finished)
			require.True(t, recorder.Flushed)
		})
	}
}

func TestUploadWithoutConfigRetainsServerDeadlines(t *testing.T) {
	srv := &Server{}
	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader([]byte("footage")))
	originalBody := req.Body
	w, finish := srv.uploadTimeouts(recorder, req)
	defer finish()
	require.Same(t, recorder, w)
	require.Equal(t, originalBody, req.Body)
}
