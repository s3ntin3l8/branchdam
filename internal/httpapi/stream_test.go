package httpapi

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/sse"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

func streamTestServer(t *testing.T, dir string) (*Server, *db.DB, int64) {
	t.Helper()
	database := openThumbnailTestDB(t)

	var locID int64
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name: "exports", RootPath: dir, Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		locID = loc.ID
		return nil
	})
	if err != nil {
		t.Fatalf("CreateStorageLocation: %v", err)
	}

	guard := storage.NewGuard([]storage.Location{
		{ID: locID, Name: "exports", RootPath: dir, Tier: "TIER2_EXPORTS", ReadOnly: false},
	})

	srv := New(Deps{
		DB:      database,
		Engine:  graph.NewEngine(database, nil),
		Hub:     sse.New(),
		Version: "test",
		Guard:   guard,

		agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})
	return srv, database, locID
}

func TestStreamAssetSuccess(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	filePath := filepath.Join(dir, "sample.mp4")
	content := []byte("fake-mp4-video-content-stream-bytes-1234567890")
	if err := os.WriteFile(filePath, content, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	srv, database, locID := streamTestServer(t, dir)
	var node sqlcgen.MediaNode
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var err error
		node, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid:          "0198abcd-0000-7000-8000-000000000099",
			StorageLocationID: locID,
			FilePath:          filePath,
			FileName:          "sample.mp4",
			FileExt:           "mp4",
			IndexingStatus:    "INDEXED_FULL",
			GraphStatus:       "LINKED",
			LifecycleState:    "ACTIVE",
		})
		return err
	})
	if err != nil {
		t.Fatalf("InsertMediaNode: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/stream", node.ID), nil)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	if ct := rr.Header().Get("Content-Type"); ct != "video/mp4" {
		t.Errorf("Content-Type = %q, want video/mp4", ct)
	}
	if ar := rr.Header().Get("Accept-Ranges"); ar != "bytes" {
		t.Errorf("Accept-Ranges = %q, want bytes", ar)
	}
	if etag := rr.Header().Get("ETag"); etag == "" {
		t.Error("ETag is empty")
	}
	if rr.Body.String() != string(content) {
		t.Errorf("body = %q, want %q", rr.Body.String(), string(content))
	}
}

func TestStreamAssetWebMContentType(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	filePath := filepath.Join(dir, "clip.webm")
	if err := os.WriteFile(filePath, []byte("webm-bytes"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	srv, database, locID := streamTestServer(t, dir)
	var node sqlcgen.MediaNode
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var err error
		node, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid:          "0198abcd-0000-7000-8000-000000000095",
			StorageLocationID: locID,
			FilePath:          filePath,
			FileName:          "clip.webm",
			FileExt:           "webm",
			IndexingStatus:    "INDEXED_FULL",
			GraphStatus:       "LINKED",
			LifecycleState:    "ACTIVE",
		})
		return err
	})
	if err != nil {
		t.Fatalf("InsertMediaNode: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/stream", node.ID), nil)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	if ct := rr.Header().Get("Content-Type"); ct != "video/webm" {
		t.Errorf("Content-Type = %q, want video/webm (must not fall back to audio/webm)", ct)
	}
}

func TestStreamAssetRangeRequest(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	filePath := filepath.Join(dir, "video.mp4")
	content := []byte("0123456789abcdefghijklmnopqrstuvwxyz")
	if err := os.WriteFile(filePath, content, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	srv, database, locID := streamTestServer(t, dir)
	var node sqlcgen.MediaNode
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var err error
		node, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid:          "0198abcd-0000-7000-8000-000000000088",
			StorageLocationID: locID,
			FilePath:          filePath,
			FileName:          "video.mp4",
			FileExt:           "mp4",
			IndexingStatus:    "INDEXED_FULL",
			GraphStatus:       "LINKED",
			LifecycleState:    "ACTIVE",
		})
		return err
	})
	if err != nil {
		t.Fatalf("InsertMediaNode: %v", err)
	}

	// Byte range request: bytes=5-9
	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/stream", node.ID), nil)
	req.Header.Set("Range", "bytes=5-9")
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusPartialContent {
		t.Fatalf("status = %d, want 206 Partial Content", rr.Code)
	}
	expectedSlice := string(content[5:10]) // bytes 5,6,7,8,9
	if rr.Body.String() != expectedSlice {
		t.Errorf("range body = %q, want %q", rr.Body.String(), expectedSlice)
	}
	wantRange := fmt.Sprintf("bytes 5-9/%d", len(content))
	if cr := rr.Header().Get("Content-Range"); cr != wantRange {
		t.Errorf("Content-Range = %q, want %q", cr, wantRange)
	}
}

func TestStreamAssetNotFoundOrArchived(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	srv, database, locID := streamTestServer(t, dir)

	t.Run("unknown id 404s", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/assets/999999/stream", nil)
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, req)
		if rr.Code != http.StatusNotFound {
			t.Errorf("unknown id status = %d, want 404", rr.Code)
		}
	})

	t.Run("archived asset 404s", func(t *testing.T) {
		var node sqlcgen.MediaNode
		err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			var err error
			node, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
				NodeUuid:          "0198abcd-0000-7000-8000-000000000077",
				StorageLocationID: locID,
				FilePath:          filepath.Join(dir, "archived.jpg"),
				FileName:          "archived.jpg",
				FileExt:           "jpg",
				IndexingStatus:    "INDEXED_FULL",
				GraphStatus:       "LINKED",
				LifecycleState:    "ARCHIVED",
			})
			return err
		})
		if err != nil {
			t.Fatalf("InsertMediaNode: %v", err)
		}

		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/stream", node.ID), nil)
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, req)
		if rr.Code != http.StatusNotFound {
			t.Errorf("archived asset status = %d, want 404", rr.Code)
		}
	})

	t.Run("missing asset 404s", func(t *testing.T) {
		var node sqlcgen.MediaNode
		err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			var err error
			node, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
				NodeUuid:          "0198abcd-0000-7000-8000-000000000078",
				StorageLocationID: locID,
				FilePath:          filepath.Join(dir, "missing.jpg"),
				FileName:          "missing.jpg",
				FileExt:           "jpg",
				IndexingStatus:    "INDEXED_FULL",
				GraphStatus:       "LINKED",
				LifecycleState:    "MISSING",
			})
			return err
		})
		if err != nil {
			t.Fatalf("InsertMediaNode: %v", err)
		}

		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/stream", node.ID), nil)
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, req)
		if rr.Code != http.StatusNotFound {
			t.Errorf("missing asset status = %d, want 404", rr.Code)
		}
	})
}

func TestStreamAssetSVGContentDisposition(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	filePath := filepath.Join(dir, "graphic.svg")
	content := []byte("<svg xmlns=\"http://www.w3.org/2000/svg\"><circle cx=\"5\" cy=\"5\" r=\"5\"/></svg>")
	if err := os.WriteFile(filePath, content, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	srv, database, locID := streamTestServer(t, dir)
	var node sqlcgen.MediaNode
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var err error
		node, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid:          "0198abcd-0000-7000-8000-000000000079",
			StorageLocationID: locID,
			FilePath:          filePath,
			FileName:          "graphic.svg",
			FileExt:           "svg",
			IndexingStatus:    "INDEXED_FULL",
			GraphStatus:       "LINKED",
			LifecycleState:    "ACTIVE",
		})
		return err
	})
	if err != nil {
		t.Fatalf("InsertMediaNode: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/stream", node.ID), nil)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	if ct := rr.Header().Get("Content-Type"); ct != "image/svg+xml" {
		t.Errorf("Content-Type = %q, want image/svg+xml", ct)
	}
	wantCD := "attachment; filename=\"graphic.svg\""
	if cd := rr.Header().Get("Content-Disposition"); cd != wantCD {
		t.Errorf("Content-Disposition = %q, want %q", cd, wantCD)
	}
}

// Files that a browser would render or execute from the app origin (HTML,
// JS, XML...) must never be served inline with a script-capable type: an
// ingested x.html opened from the SPA would otherwise run with the admin's
// session. They are downloads, typed as opaque bytes.
func TestStreamAssetActiveContentIsAttachmentOctetStream(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, ext, content string
	}{
		{"page.html", "html", "<script>window.pwned=1</script>"},
		{"app.js", "js", "alert(1)"},
		{"feed.xml", "xml", "<x/>"},
		{"doc.xhtml", "xhtml", "<html/>"},
	}
	for _, tc := range cases {
		t.Run(tc.ext, func(t *testing.T) {
			dir := t.TempDir()
			filePath := filepath.Join(dir, tc.name)
			if err := os.WriteFile(filePath, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			srv, database, locID := streamTestServer(t, dir)
			var node sqlcgen.MediaNode
			if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
				var err error
				node, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
					NodeUuid: "0198abcd-0000-7000-8000-0000000000a" + tc.ext[:1], StorageLocationID: locID,
					FilePath: filePath, FileName: tc.name, FileExt: tc.ext,
					IndexingStatus: "INDEXED_FULL", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
				})
				return err
			}); err != nil {
				t.Fatal(err)
			}

			rr := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/stream", node.ID), nil))
			if rr.Code != http.StatusOK {
				t.Fatalf("status = %d", rr.Code)
			}
			if ct := rr.Header().Get("Content-Type"); ct != "application/octet-stream" {
				t.Errorf("Content-Type = %q, want application/octet-stream", ct)
			}
			if cd := rr.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment") {
				t.Errorf("Content-Disposition = %q, want attachment", cd)
			}
			if rr.Header().Get("X-Content-Type-Options") != "nosniff" {
				t.Errorf("missing nosniff")
			}
		})
	}
}

func TestStreamAssetMediaStaysInlineAndFilenameCannotInjectHeaders(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	filePath := filepath.Join(dir, "photo.jpg")
	if err := os.WriteFile(filePath, []byte("jpegbytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv, database, locID := streamTestServer(t, dir)
	var node sqlcgen.MediaNode
	if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var err error
		node, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid: "0198abcd-0000-7000-8000-0000000000b1", StorageLocationID: locID,
			FilePath: filePath, FileName: "photo.jpg", FileExt: "jpg",
			IndexingStatus: "INDEXED_FULL", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/stream", node.ID), nil))
	if ct := rr.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Errorf("Content-Type = %q, want image/jpeg", ct)
	}
	if cd := rr.Header().Get("Content-Disposition"); cd != "" {
		t.Errorf("images must stay inline, got Content-Disposition %q", cd)
	}

	if got := dispositionFilename("evil\"\r\nX-Injected: 1.svg"); strings.ContainsAny(got, "\"\r\n\\") {
		t.Errorf("dispositionFilename left unsafe characters: %q", got)
	}
}

// seedStreamAsset inserts the media-node row for a file the caller already
// wrote into its storage location.
func seedStreamAsset(t *testing.T, database *db.DB, locID int64, uuid, filePath, fileName, ext string) sqlcgen.MediaNode {
	t.Helper()
	var node sqlcgen.MediaNode
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var err error
		node, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid:          uuid,
			StorageLocationID: locID,
			FilePath:          filePath,
			FileName:          fileName,
			FileExt:           ext,
			IndexingStatus:    "INDEXED_FULL",
			GraphStatus:       "LINKED",
			LifecycleState:    "ACTIVE",
		})
		return err
	})
	if err != nil {
		t.Fatalf("InsertMediaNode: %v", err)
	}
	return node
}

// TestStreamAssetStreamsOutliveWriteTimeout pins the fix for downloads being
// cut off at http.Server.WriteTimeout (15s by default: one absolute deadline
// for the whole response that flushing does not extend). A large original on a
// slow link runs longer than that, so the handler must clear the connection's
// write deadline before its first body write. Uses the same deadline-recording
// writer as the streamed-export test, which proves the deadline was cleared
// without waiting for a real connection to time out.
func TestStreamAssetStreamsOutliveWriteTimeout(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	filePath := filepath.Join(dir, "large.mp4")
	if err := os.WriteFile(filePath, []byte("fake-mp4-video-content"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	srv, database, locID := streamTestServer(t, dir)
	node := seedStreamAsset(t, database, locID, "0198abcd-0000-7000-8000-0000000000c1", filePath, "large.mp4", "mp4")

	w := &deadlineRecordingWriter{ResponseWriter: httptest.NewRecorder()}
	srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/stream", node.ID), nil))

	if len(w.deadlines) == 0 {
		t.Fatal("the stream handler did not touch the write deadline")
	}
	// The window copy re-arms a rolling deadline afterwards, so check the first
	// entry: it must be the cleared one, and it must be cleared before the first
	// body byte. ServeContent writes the headers and only then copies the file,
	// so a clear issued after the copy is too late to save a large download.
	if !w.deadlines[0].IsZero() {
		t.Fatalf("first write deadline = %v, want it cleared", w.deadlines[0])
	}
	if w.deadlineBytes[0] != 0 {
		t.Errorf("write deadline cleared after %d body bytes, want before the first", w.deadlineBytes[0])
	}
}

// readerFromRecorder is a ResponseWriter that also implements io.ReaderFrom,
// like net/http's own writer, and records which path the copy took.
type readerFromRecorder struct {
	http.ResponseWriter
	readFromCalls int
	readFromBytes int64
}

func (r *readerFromRecorder) ReadFrom(src io.Reader) (int64, error) {
	r.readFromCalls++
	n, err := io.Copy(r.ResponseWriter, src)
	r.readFromBytes += n
	return n, err
}

// TestShutdownStreamWriterReadFromKeepsZeroCopyPath guards the performance half
// of the shutdown bound: the wrapper must forward to the inner writer's
// ReadFrom (the sendfile fast path on a real connection) and still check the
// shutdown channel between bounded windows.
func TestShutdownStreamWriterReadFromKeepsZeroCopyPath(t *testing.T) {
	t.Parallel()
	content := bytes.Repeat([]byte("0123456789abcdef"), streamShutdownWindow/8+8)
	inner := &readerFromRecorder{ResponseWriter: httptest.NewRecorder()}
	w := &shutdownStreamWriter{ResponseWriter: inner}

	n, err := w.ReadFrom(&io.LimitedReader{R: bytes.NewReader(content), N: int64(len(content))})
	if err != nil {
		t.Fatalf("ReadFrom: %v", err)
	}
	if n != int64(len(content)) {
		t.Errorf("ReadFrom copied %d bytes, want %d", n, len(content))
	}
	if inner.readFromCalls < 2 {
		t.Errorf("inner ReadFrom called %d times, want the copy split into windows", inner.readFromCalls)
	}
	if inner.readFromBytes != int64(len(content)) {
		t.Errorf("inner ReadFrom copied %d bytes, want %d", inner.readFromBytes, len(content))
	}
}

// shutdownAfterFirstWriteWriter closes the server's shutdown channel during the
// first body write, so the handler is genuinely mid-download when the restart
// begins.
type shutdownAfterFirstWriteWriter struct {
	http.ResponseWriter
	shutdown chan struct{}
	wrote    bool
}

func (w *shutdownAfterFirstWriteWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	if !w.wrote {
		w.wrote = true
		close(w.shutdown)
	}
	return n, err
}

// TestStreamAssetStopsOnShutdown backs the same hazard handleEvents and the
// streamed metadata exports cover: http.Server.Shutdown does not cancel
// in-flight request contexts, so a large download would keep copying until the
// shutdown budget expired and then read from a closing pool. The stream must
// end when s.shutdown closes, leaving an ordinary truncated response (the
// Content-Length no longer matches) rather than holding the restart open.
func TestStreamAssetStopsOnShutdown(t *testing.T) {
	t.Parallel()
	t.Run("before the body starts", func(t *testing.T) {
		dir := t.TempDir()
		filePath := filepath.Join(dir, "large.mp4")
		content := bytes.Repeat([]byte("0123456789abcdef"), 1024)
		if err := os.WriteFile(filePath, content, 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		srv, database, locID := streamTestServer(t, dir)
		node := seedStreamAsset(t, database, locID, "0198abcd-0000-7000-8000-0000000000c2", filePath, "large.mp4", "mp4")

		shutdown := make(chan struct{})
		close(shutdown)
		srv.shutdown = shutdown

		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/stream", node.ID), nil))
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rr.Code)
		}
		if got := rr.Body.Len(); got != 0 {
			t.Errorf("body = %d bytes after shutdown closed, want none", got)
		}
	})

	t.Run("mid-body", func(t *testing.T) {
		dir := t.TempDir()
		content := bytes.Repeat([]byte("0123456789abcdef"), 16*1024) // larger than one copy buffer
		filePath := filepath.Join(dir, "huge.mp4")
		if err := os.WriteFile(filePath, content, 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		srv, database, locID := streamTestServer(t, dir)
		node := seedStreamAsset(t, database, locID, "0198abcd-0000-7000-8000-0000000000c3", filePath, "huge.mp4", "mp4")

		shutdown := make(chan struct{})
		srv.shutdown = shutdown

		rr := httptest.NewRecorder()
		w := &shutdownAfterFirstWriteWriter{ResponseWriter: rr, shutdown: shutdown}
		done := make(chan struct{})
		go func() {
			defer close(done)
			srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/stream", node.ID), nil))
		}()

		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("the stream did not end within 2s of the shutdown channel closing")
		}

		if rr.Body.Len() == 0 {
			t.Fatal("no bytes were streamed before shutdown, so this proves nothing")
		}
		if rr.Body.Len() >= len(content) {
			t.Errorf("streamed the whole %d-byte body after shutdown closed", len(content))
		}
		if got, want := rr.Body.Bytes(), content[:rr.Body.Len()]; !bytes.Equal(got, want) {
			t.Error("streamed bytes are not a prefix of the original")
		}
	})
}
