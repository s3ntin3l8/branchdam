package httpapi

import (
	"bytes"
	"compress/gzip"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"sync"
)

// spaGzipCache holds the gzipped form of the embedded SPA files. They cannot
// change while the process runs, so each is compressed once, on first request.
type spaGzipCache struct {
	fsys  fs.FS
	files sync.Map // file name -> func() []byte
}

// gzipped returns name's compressed bytes, or nil when the file is below
// gzipMinSize or cannot be read.
func (c *spaGzipCache) gzipped(name string) []byte {
	load, ok := c.files.Load(name)
	if !ok {
		load, _ = c.files.LoadOrStore(name, sync.OnceValue(func() []byte { return gzipFile(c.fsys, name) }))
	}
	return load.(func() []byte)()
}

func gzipFile(fsys fs.FS, name string) []byte {
	data, err := fs.ReadFile(fsys, name)
	if err != nil || len(data) < gzipMinSize {
		return nil
	}
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil
	}
	if _, err := zw.Write(data); err != nil {
		return nil
	}
	// The result is kept even when it is no smaller: declining would hand the
	// file to compressMiddleware, which would gzip it again on every request.
	if err := zw.Close(); err != nil {
		return nil
	}
	return buf.Bytes()
}

// serve answers a plain GET for an existing SPA file with the stored gzip
// bytes. It reports false, writing nothing, when http.FileServer should answer.
func (c *spaGzipCache) serve(w http.ResponseWriter, r *http.Request, name string) bool {
	if r.Method != http.MethodGet || r.Header.Get("Range") != "" || !acceptsGzip(r) {
		return false
	}
	// FileServer redirects these rather than serving them.
	if r.URL.Path != "/"+name || path.Base(name) == "index.html" {
		return false
	}
	contentType := mime.TypeByExtension(path.Ext(name))
	if !gzipType(contentType) {
		return false
	}
	body := c.gzipped(name)
	if body == nil {
		return false
	}
	h := w.Header()
	h.Set("Content-Type", contentType)
	h.Set("Content-Encoding", "gzip")
	h.Set("Content-Length", strconv.Itoa(len(body)))
	addVaryAcceptEncoding(h)
	_, _ = w.Write(body)
	return true
}
