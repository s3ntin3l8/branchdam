package httpapi

import (
	"log/slog"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/apierr"
)

// redactServerErrorTransformer removes errors[] from every 5xx Huma response:
// those entries carry raw Go error text (driver messages, storage paths). The
// originals are logged instead, once per response. 4xx errors[] are part of
// the contract and pass through.
//
// Like agentErrorCodeTransformer it must run before Huma's schema-link
// transformer (see Handler). It keeps the value's type, so the order of the
// two does not matter.
func redactServerErrorTransformer(log *slog.Logger) huma.Transformer {
	return func(ctx huma.Context, _ string, v any) (any, error) {
		switch e := v.(type) {
		case *huma.ErrorModel:
			if e == nil || e.Status < http.StatusInternalServerError || len(e.Errors) == 0 {
				return v, nil
			}
			logRedactedErrors(log, ctx, e)
			redacted := *e
			redacted.Errors = nil
			return &redacted, nil
		case *apierr.Problem:
			if e == nil || e.Status < http.StatusInternalServerError || len(e.Errors) == 0 {
				return v, nil
			}
			logRedactedErrors(log, ctx, &e.ErrorModel)
			redacted := *e
			redacted.Errors = nil
			return &redacted, nil
		}
		return v, nil
	}
}

func logRedactedErrors(log *slog.Logger, ctx huma.Context, e *huma.ErrorModel) {
	if log == nil {
		return
	}
	messages := make([]string, 0, len(e.Errors))
	for _, d := range e.Errors {
		if d != nil {
			messages = append(messages, d.Message)
		}
	}
	u := ctx.URL()
	log.Error("request failed",
		"method", ctx.Method(),
		"path", sanitizeForLog(u.Path),
		"status", e.Status,
		"detail", sanitizeForLog(e.Detail),
		"err", sanitizeForLog(strings.Join(messages, "; ")))
}

// writeJSONServerError is writeJSONError for a 500 with a cause: the caller
// gets only what failed, the cause goes to the log.
func (s *Server) writeJSONServerError(w http.ResponseWriter, what string, err error) {
	if s.log != nil {
		s.log.Error("request failed", "detail", what, "err", sanitizeForLog(err.Error()))
	}
	writeJSONError(w, http.StatusInternalServerError, what)
}
