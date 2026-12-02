package httpapi

import (
	"errors"
	"io/fs"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"
)

var mediaMIMETypes = map[string]string{
	"webm": "video/webm",
	"mp4":  "video/mp4",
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
}

func (w *shutdownStreamWriter) Write(p []byte) (int, error) {
	select {
	case <-w.shutdown:
		return 0, errStreamShuttingDown
	default:
		return w.ResponseWriter.Write(p)
	}
}

// handleAssetStream serves an asset file with full HTTP Range request support
// (RFC 7233 byte ranges), allowing browser HTML5 video seeking, progressive streaming,
// and full-resolution image inspection. Gated identically to GET /thumbnail: any
// authenticated browser principal can stream it.
func (s *Server) handleAssetStream(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if s.guard == nil {
		http.NotFound(w, r)
		return
	}

	node, err := s.db.Reader.GetMediaNodeByID(r.Context(), id)
	if err != nil || node.LifecycleState == "ARCHIVED" || node.LifecycleState == "MISSING" {
		http.NotFound(w, r)
		return
	}

	f, err := s.guard.OpenRead(node.FilePath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			http.NotFound(w, r)
			return
		}
		s.log.Warn("stream open failed", "nodeID", node.ID, "path", node.FilePath, "err", err)
		http.Error(w, "failed to open media asset", http.StatusInternalServerError)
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
	if disposition != "" {
		w.Header().Set("Content-Disposition", disposition+"; filename=\""+dispositionFilename(node.FileName)+"\"")
	}
	w.Header().Set("ETag", `"`+node.NodeUuid+"-"+strconv.FormatInt(node.UpdatedAt, 10)+`"`)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("Accept-Ranges", "bytes")

	// Opt this streamed response out of http.Server.WriteTimeout
	// (cmd/branchdam/main.go, 15s by default). That timeout is one absolute
	// deadline for the whole response and flushing does not extend it, so a
	// large original on a slow link would be torn down mid-body. Same hazard,
	// same fix as the SSE handler (events.go) and the streamed exports
	// (clearExportWriteDeadline, metadata_export.go). Unlike those, this
	// response is a plain file copy, so the client going away (a failed
	// write) and s.shutdown (shutdownStreamWriter) are what bound it.
	// Tolerate a writer without deadline support (e.g. httptest's recorder):
	// there is nothing to clear in that case.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})

	http.ServeContent(&shutdownStreamWriter{ResponseWriter: w, shutdown: s.shutdown},
		r, node.FileName, time.Unix(node.UpdatedAt, 0), f)
}
