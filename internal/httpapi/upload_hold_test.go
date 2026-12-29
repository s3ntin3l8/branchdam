package httpapi

import (
	"bytes"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/testutil"
	"github.com/s3ntin3l8/branchdam/internal/uploadhold"
)

// Every upload entry point holds background analysis while its body is still
// arriving, and an aborted body releases it.
func TestUploadEntryPointsHoldAnalysis(t *testing.T) {
	t.Parallel()

	// abort sends the start of a body, checks the hold while the rest is
	// outstanding, then cuts the request off and checks it is released.
	abort := func(t *testing.T, srv *Server, method, url string, start []byte, header map[string]string) {
		t.Helper()
		clock := testutil.NewFakeClock()
		srv.uploadHold = uploadhold.NewWithClock(clock)
		ts := httptest.NewServer(srv.Handler())
		t.Cleanup(ts.Close)

		body, write := io.Pipe()
		req, err := http.NewRequest(method, ts.URL+url, body)
		require.NoError(t, err)
		req.ContentLength = 1 << 20
		for k, v := range header {
			req.Header.Set(k, v)
		}
		finished := make(chan struct{})
		go func() {
			defer close(finished)
			resp, err := http.DefaultClient.Do(req)
			if err == nil {
				_ = resp.Body.Close()
			}
		}()
		_, err = write.Write(start)
		require.NoError(t, err)

		testutil.WaitFor(t, "the hold", srv.uploadHold.Held)
		// However long one upload takes, it counts while it runs.
		clock.Advance(10 * uploadhold.Quiet)
		assert.True(t, srv.uploadHold.Held())

		require.NoError(t, write.CloseWithError(errors.New("connection lost")))
		<-finished
		testutil.WaitFor(t, "the release", func() bool {
			clock.Advance(uploadhold.Quiet)
			return !srv.uploadHold.Held()
		})
	}

	t.Run("agent upload", func(t *testing.T) {
		e := newInboxEnv(t, false)
		abort(t, e.srv, http.MethodPost, "/api/v1/agent/upload", []byte("half a file"),
			map[string]string{"X-API-Key": inboxKeyA, "X-Filename": "a.jpg"})
	})

	t.Run("agent inbox", func(t *testing.T) {
		e := newInboxEnv(t, true)
		abort(t, e.srv, http.MethodPost, "/api/v1/agent/inbox", []byte("half a file"),
			map[string]string{"X-API-Key": inboxKeyA, "X-Filename": "a.mp4", "X-File-Mtime": "1760000000"})
	})

	t.Run("web upload", func(t *testing.T) {
		srv, _, _ := setupUploadTestArchive(t)
		var start bytes.Buffer
		mw := multipart.NewWriter(&start)
		part, err := mw.CreateFormFile("file", "a.jpg")
		require.NoError(t, err)
		_, err = part.Write([]byte("half a file"))
		require.NoError(t, err)
		abort(t, srv, http.MethodPost, "/api/v1/upload", start.Bytes(),
			map[string]string{"X-Authentik-Username": "alice", "Content-Type": mw.FormDataContentType()})
	})

	t.Run("resumable chunk", func(t *testing.T) {
		srv, loc, _ := setupTUSUploadServer(t)
		clock := testutil.NewFakeClock()
		srv.uploadHold = uploadhold.NewWithClock(clock)
		creator := httptest.NewServer(srv.Handler())
		t.Cleanup(creator.Close)
		location := tusCreateUpload(t, creator.URL+tusBrowserBasePath, "alice", 1<<20,
			tusMeta("filename", "a.jpg", "storageLocationId", strconv.FormatInt(loc.ID, 10)))

		// A client polling the offset is not activity.
		clock.Advance(uploadhold.Quiet)
		_, status := tusHeadOffset(t, location, "alice")
		require.Equal(t, http.StatusOK, status)
		assert.False(t, srv.uploadHold.Held())

		abort(t, srv, http.MethodPatch, location[len(creator.URL):], []byte("half a chunk"), map[string]string{
			"X-Authentik-Username": "alice", "Tus-Resumable": "1.0.0", "Upload-Offset": "0",
			"Content-Type": "application/offset+octet-stream",
		})
	})

	t.Run("unauthenticated request does not hold", func(t *testing.T) {
		srv, _, _ := setupUploadTestArchive(t)
		srv.uploadHold = uploadhold.NewWithClock(testutil.NewFakeClock())
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/upload", nil))
		assert.NotEqual(t, http.StatusOK, rec.Code)
		assert.False(t, srv.uploadHold.Held())
	})
}
