package tusupload

import (
	"context"
	"log/slog"

	xslog "golang.org/x/exp/slog"
)

// ExpLogger adapts branchDAM's *log/slog.Logger to the logger type tusd's
// handler.Config takes (golang.org/x/exp/slog, its own pre-standard-library
// implementation). tusd logs every request and every chunk at Info; forwarding
// it at Debug keeps that out of the default log level while still making a
// protocol-level failure diagnosable with LOG_LEVEL=debug.
func ExpLogger(log *slog.Logger) *xslog.Logger {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return xslog.New(&expSlogHandler{log: log})
}

// expSlogHandler forwards x/exp/slog records to a log/slog logger. tusd builds
// a per-request logger with With("method", ..., "path", ...), so WithAttrs must
// keep carrying those attributes or the records lose the upload they describe.
type expSlogHandler struct {
	log   *slog.Logger
	attrs []any
}

func (h *expSlogHandler) Enabled(ctx context.Context, _ xslog.Level) bool {
	return h.log.Enabled(ctx, slog.LevelDebug)
}

func (h *expSlogHandler) Handle(ctx context.Context, r xslog.Record) error {
	attrs := make([]any, len(h.attrs), len(h.attrs)+2*r.NumAttrs())
	copy(attrs, h.attrs)
	r.Attrs(func(a xslog.Attr) bool {
		attrs = append(attrs, a.Key, a.Value.Any())
		return true
	})
	h.log.DebugContext(ctx, r.Message, attrs...)
	return nil
}

func (h *expSlogHandler) WithAttrs(attrs []xslog.Attr) xslog.Handler {
	if len(attrs) == 0 {
		return h
	}
	next := make([]any, len(h.attrs), len(h.attrs)+2*len(attrs))
	copy(next, h.attrs)
	for _, a := range attrs {
		next = append(next, a.Key, a.Value.Any())
	}
	return &expSlogHandler{log: h.log, attrs: next}
}

func (h *expSlogHandler) WithGroup(string) xslog.Handler { return h }
