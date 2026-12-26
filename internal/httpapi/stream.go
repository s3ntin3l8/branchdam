package httpapi

import (
	"database/sql"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/apierr"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

var mediaMIMETypes = map[string]string{
	"webm": "video/webm",
	"mp4":  "video/mp4",
	// DJI's low-resolution H.264 proxy is an MP4.
	"lrf":  "video/mp4",
	"m4v":  "video/x-m4v",
	"mov":  "video/quicktime",
	"mkv":  "video/x-matroska",
	"ogv":  "video/ogg",
	"mp3":  "audio/mpeg",
	"wav":  "audio/wav",
	"ogg":  "audio/ogg",
	"flac": "audio/flac",
	"aac":  "audio/aac",
	"m4a":  "audio/mp4",
	"jpg":  "image/jpeg",
	"jpeg": "image/jpeg",
	"png":  "image/png",
	"webp": "image/webp",
	"gif":  "image/gif",
	"svg":  "image/svg+xml",
	"avif": "image/avif",
}

func assetContentType(ext string) string {
	extClean := strings.ToLower(strings.TrimPrefix(ext, "."))
	if ct, ok := mediaMIMETypes[extClean]; ok {
		return ct
	}
	if ct := mime.TypeByExtension("." + extClean); ct != "" {
		return ct
	}
	return "application/octet-stream"
}

// scriptCapableContentType reports types a browser will render as a document,
// execute, or interpret as active content when served from the app's own
// origin. text/css is included not because CSS runs script but because
// attacker-controlled CSS applied to an app page can exfiltrate attribute
// values via selectors/url(); serving it as an opaque download costs nothing.
func scriptCapableContentType(ct string) bool {
	base, _, _ := strings.Cut(ct, ";")
	switch strings.ToLower(strings.TrimSpace(base)) {
	case "text/html", "application/xhtml+xml", "text/xml", "application/xml",
		"text/javascript", "application/javascript", "application/x-javascript",
		"text/ecmascript", "application/ecmascript", "text/css", "application/wasm",
		"application/x-shockwave-flash":
		return true
	}
	return false
}

// inlineSafeContentType allowlists what may render inline: passive media.
func inlineSafeContentType(ct string) bool {
	base, _, _ := strings.Cut(ct, ";")
	base = strings.ToLower(strings.TrimSpace(base))
	return strings.HasPrefix(base, "image/") || strings.HasPrefix(base, "video/") || strings.HasPrefix(base, "audio/")
}

// dispositionFilename strips characters that could break out of the quoted
// Content-Disposition filename or inject headers.
func dispositionFilename(name string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '"', '\\', ';', '\r', '\n', 0:
			return -1
		}
		return r
	}, name)
}

// errStreamShuttingDown ends the asset stream's copy loop when the server
// begins shutting down. http.ServeContent's io.CopyN discards the error (the
// status and headers are already on the wire, so there is nothing left to
// report), but it stops copying, which is the point: the download ends instead
// of holding a restart open.
var errStreamShuttingDown = errors.New("asset stream: server shutting down")

const (
	// streamShutdownWindow bounds how much of the file one ReadFrom window
	// copies. The copy checks s.shutdown between windows, so a restart is
	// noticed after at most one window instead of after the whole file.
	streamShutdownWindow = 256 << 10 // 256 KiB

	// streamWriteIdleTimeout is the rolling write deadline re-armed before
	// every window. The handler clears http.Server.WriteTimeout so a slow
	// link can finish a large original, but a write that makes no progress
	// at all (a peer that stopped reading: TCP zero-window) still has to be
	// cut off rather than pinning the goroutine, the connection and the open
	// file until TCP keepalive gives up.
	streamWriteIdleTimeout = 2 * time.Minute
)

// shutdownStreamWriter aborts the body once the server begins shutting down.
// Clearing the write deadline below lets a download outlive
// http.Server.WriteTimeout, and http.Server.Shutdown does not cancel in-flight
// request contexts -- it only waits for connections to go idle -- so without
// this a restart during a large original's download would sit out the whole
// shutdown budget and then have the reader pool closed underneath it mid-body.
// A nil shutdown channel (a server built without Deps.Shutdown) never aborts.
// Same hazard, same fix as the SSE handler (events.go) and the streamed
// metadata exports (forEachExportPage, metadata_export.go).
type shutdownStreamWriter struct {
	http.ResponseWriter
	shutdown <-chan struct{}
	// rc re-arms the rolling write deadline on the underlying connection.
	// Set by the handler from the unwrapped writer; nil in tests that build
	// the wrapper directly.
	rc *http.ResponseController
}

func (w *shutdownStreamWriter) Write(p []byte) (int, error) {
	select {
	case <-w.shutdown:
		return 0, errStreamShuttingDown
	default:
	}
	w.armWriteDeadline()
	return w.ResponseWriter.Write(p)
}

// ReadFrom keeps the copy on the inner writer's ReadFrom path. net/http's
// ResponseWriter implements it (and forwards to the connection's ReadFrom, the
// sendfile fast path for an *os.File source); embedding only the
// http.ResponseWriter interface hides it, which would silently turn every
// asset download into a 32 KiB Write loop. Copying in bounded windows still
// lets the shutdown channel be checked between them.
func (w *shutdownStreamWriter) ReadFrom(r io.Reader) (int64, error) {
	var total int64
	for {
		select {
		case <-w.shutdown:
			return total, errStreamShuttingDown
		default:
		}
		w.armWriteDeadline()
		n, err := w.copyWindow(r)
		total += n
		if err != nil {
			if errors.Is(err, io.EOF) {
				return total, nil
			}
			return total, err
		}
		if n == 0 {
			return total, nil
		}
	}
}

// copyWindow copies at most streamShutdownWindow bytes from r. http.ServeContent
// hands io.CopyN its own *io.LimitedReader, so shrinking that window as a nested
// LimitedReader over the same source preserves the inner ReadFrom/sendfile path;
// a double-wrapped reader would not be recognised as an *os.File.
func (w *shutdownStreamWriter) copyWindow(r io.Reader) (int64, error) {
	rf, ok := w.ResponseWriter.(io.ReaderFrom)
	if !ok {
		// No ReadFrom on the inner writer (tests, unusual wrappers): copy
		// through Write, which checks shutdown and re-arms the deadline on
		// every chunk.
		return io.CopyN(writeOnly{w}, r, streamShutdownWindow)
	}
	lr, ok := r.(*io.LimitedReader)
	if !ok {
		return io.CopyN(writeOnly{w}, r, streamShutdownWindow)
	}
	if lr.N <= streamShutdownWindow {
		return rf.ReadFrom(lr)
	}
	sub := &io.LimitedReader{R: lr.R, N: streamShutdownWindow}
	n, err := rf.ReadFrom(sub)
	lr.N -= n
	return n, err
}

// writeOnly exposes just Write, so io.Copy cannot pick up ReadFrom again and
// recurse back into the wrapper.
type writeOnly struct{ io.Writer }

// armWriteDeadline reinstates a generous rolling deadline so a stalled write is
// eventually aborted. Ignored when the writer has no deadline support (a test
// recorder) -- there is nothing to arm in that case.
func (w *shutdownStreamWriter) armWriteDeadline() {
	if w.rc != nil {
		_ = w.rc.SetWriteDeadline(clock.Real().Add(streamWriteIdleTimeout))
	}
}

// rfc5987Escape percent-encodes every byte outside RFC 5987's attr-char set,
// for a Content-Disposition filename* value (UTF-8 bytes, so any name is safe
// from header injection).
func rfc5987Escape(name string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9',
			strings.IndexByte("!#$&+-.^_`|~", c) >= 0:
			b.WriteByte(c)
		default:
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&0xf])
		}
	}
	return b.String()
}

// handleAgentAssetContent serves GET /api/v1/agent/assets/{nodeUuid}/content:
// the stored master of a node the agent asset list would list, to a paired
// device. Only machine principals pass; the agent chain has already
// authenticated and signature-checked the request. The node is resolved by
// UUID and its recorded path is opened through the guard (serveMasterFile).
func (s *Server) handleAgentAssetContent(w http.ResponseWriter, r *http.Request) {
	if p, ok := auth.From(r.Context()); !ok || p.Kind != auth.KindMachine {
		apierr.Write(w, apierr.New(http.StatusForbidden, apierr.CodeAuthForbidden, "agent machine principal required"))
		return
	}
	if s.db == nil || s.db.Reader == nil {
		apierr.Write(w, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "database not available"))
		return
	}
	node, err := s.db.Reader.GetAgentServableNodeByUUID(r.Context(), r.PathValue("nodeUuid"))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			apierr.Write(w, apierr.New(http.StatusNotFound, apierr.CodeNotFound, "asset not found"))
			return
		}
		s.log.Error("asset lookup failed", "nodeUUID", sanitizeForLog(r.PathValue("nodeUuid")), "err", sanitizeForLog(err.Error()))
		apierr.Write(w, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "asset lookup failed"))
		return
	}
	s.serveMasterFile(w, r, node, true)
}

// handleAssetStream serves an asset file with full HTTP Range request support
// (RFC 7233 byte ranges), allowing browser HTML5 video seeking, progressive streaming,
// and full-resolution image inspection. Gated identically to GET /thumbnail: any
// authenticated browser principal can stream it.
func (s *Server) handleAssetStream(w http.ResponseWriter, r *http.Request) {
	node, ok := s.streamableNode(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	s.serveMasterFile(w, r, node, false)
}

// streamableNode resolves the {id} of a route that serves an asset's own
// media: which assets those are is one rule for /stream and /segment.
func (s *Server) streamableNode(r *http.Request) (sqlcgen.MediaNode, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || s.guard == nil {
		return sqlcgen.MediaNode{}, false
	}
	node, err := s.db.Reader.GetMediaNodeByID(r.Context(), id)
	if err != nil || node.LifecycleState == "ARCHIVED" || node.LifecycleState == "MISSING" {
		return sqlcgen.MediaNode{}, false
	}
	return node, true
}

// serveMasterFile streams node's stored master with Range support. The file is
// opened only through guard.OpenMedia on the node's recorded path -- never a
// path derived from the request -- and copied by http.ServeContent, so the body
// is never buffered in memory. agentDownload (the device-key route) always
// forces a download, names the file with an RFC 5987 filename* and adds
// X-Blake3-Hash; the browser route keeps its inline/attachment decision.
// Errors before the first byte use the plain-text form for the browser route and
// the agent problem+json envelope for the device route.
func (s *Server) serveMasterFile(w http.ResponseWriter, r *http.Request, node sqlcgen.MediaNode, agentDownload bool) {
	fail := func(status int, code, detail string) {
		if agentDownload {
			apierr.Write(w, apierr.New(status, code, detail))
			return
		}
		if status == http.StatusNotFound {
			http.NotFound(w, r)
			return
		}
		http.Error(w, detail, status)
	}
	if s.guard == nil {
		fail(http.StatusNotFound, apierr.CodeNotFound, "asset not found")
		return
	}
	f, err := s.guard.OpenMedia(node.FilePath)
	if err != nil {
		var reserved *storage.ErrReservedPath
		if errors.Is(err, fs.ErrNotExist) || errors.As(err, &reserved) {
			fail(http.StatusNotFound, apierr.CodeNotFound, "asset not found")
			return
		}
		s.log.Warn("stream open failed", "nodeID", node.ID, "path", node.FilePath, "err", err)
		fail(http.StatusInternalServerError, apierr.CodeInternal, "failed to open media asset")
		return
	}
	defer func() { _ = f.Close() }()

	contentType := assetContentType(node.FileExt)
	disposition := ""
	switch {
	case scriptCapableContentType(contentType):
		// Never hand the browser a type it will execute or render as a
		// document from the app origin: an ingested x.html/x.js would
		// otherwise run with the viewer's session. Opaque bytes + download.
		contentType = "application/octet-stream"
		disposition = "attachment"
	case contentType == "image/svg+xml":
		// SVG can carry script; keep its type but force a download.
		disposition = "attachment"
	case !inlineSafeContentType(contentType):
		disposition = "attachment"
	}
	w.Header().Set("Content-Type", contentType)
	switch {
	case agentDownload:
		w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+rfc5987Escape(node.FileName))
		if node.FullHash != nil && *node.FullHash != "" {
			w.Header().Set("X-Blake3-Hash", *node.FullHash)
		}
	case disposition != "":
		w.Header().Set("Content-Disposition", disposition+"; filename=\""+dispositionFilename(node.FileName)+"\"")
	}
	w.Header().Set("ETag", `"`+node.NodeUuid+"-"+strconv.FormatInt(node.UpdatedAt, 10)+`"`)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("Accept-Ranges", "bytes")

	s.serveFileBody(w, r, node.FileName, time.Unix(node.UpdatedAt, 0), f)
}

// serveFileBody copies f to the client with Range support, for as long as the
// client keeps reading and the server is not shutting down.
func (s *Server) serveFileBody(w http.ResponseWriter, r *http.Request, name string, modtime time.Time, f io.ReadSeeker) {
	// Opt this streamed response out of http.Server.WriteTimeout
	// (cmd/branchdam/main.go, 15s by default). That timeout is one absolute
	// deadline for the whole response and flushing does not extend it, so a
	// large original on a slow link would be torn down mid-body. Same hazard,
	// same fix as the SSE handler (events.go) and the streamed exports
	// (clearExportWriteDeadline, metadata_export.go). Unlike those, this
	// response is a plain file copy, so the client going away (a failed
	// write), a stalled write (shutdownStreamWriter's rolling deadline) and
	// s.shutdown (shutdownStreamWriter) are what bound it.
	// Tolerate a writer without deadline support (e.g. httptest's recorder):
	// there is nothing to clear in that case.
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	stream := &shutdownStreamWriter{ResponseWriter: w, shutdown: s.shutdown, rc: rc}
	// The copy loop notices shutdown between windows, but http.Server.Shutdown
	// does not interrupt a write that is already blocked on a peer that stopped
	// reading. Expire that write as soon as shutdown begins so the restart is
	// not held open for the response's remaining life (or the rolling write
	// deadline). It stays armed until the handler returns: the copy loop can
	// re-arm a future deadline in the instant after shutdown closes.
	if s.shutdown != nil {
		done := make(chan struct{})
		defer close(done)
		go func() {
			select {
			case <-s.shutdown:
			case <-done:
				return
			}
			ticker := time.NewTicker(50 * time.Millisecond)
			defer ticker.Stop()
			for {
				_ = rc.SetWriteDeadline(clock.Real())
				select {
				case <-done:
					return
				case <-ticker.C:
				}
			}
		}()
	}

	http.ServeContent(stream, r, name, modtime, f)
}
