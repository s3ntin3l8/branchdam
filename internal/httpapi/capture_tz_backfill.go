package httpapi

import (
	"context"
	"errors"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/tzbackfill"
)

// RunCaptureTZBackfillOutput is the started job.
type RunCaptureTZBackfillOutput struct {
	Body struct {
		// JobID is the scan_jobs id of the started job (GET /api/v1/jobs).
		JobID int64 `json:"jobId"`
	}
}

// handleRunCaptureTZBackfill starts the one-off job that re-reads every
// zone-less capture time in the zone it was taken in (GPS, camera, default).
// A state change, so POST and an admin's only: RequireAdmin lets machines
// through, so the handler checks for itself (requireSettingsAdmin).
func (s *Server) handleRunCaptureTZBackfill(ctx context.Context, _ *struct{}) (*RunCaptureTZBackfillOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	if s.captureTZ == nil {
		return nil, huma.Error503ServiceUnavailable("the capture-time backfill is not available on this server")
	}
	userID := resolveActorUserID(ctx, s.attribution, s.log)
	jobID, err := s.captureTZ.StartBackfill(ctx, userID)
	switch {
	case errors.Is(err, tzbackfill.ErrRunning):
		return nil, huma.Error409Conflict("a capture-time backfill job is already running")
	case errors.Is(err, tzbackfill.ErrOff):
		return nil, huma.Error503ServiceUnavailable("the server is shutting down")
	case err != nil:
		return nil, huma.Error500InternalServerError("start capture-time backfill job", err)
	}
	if s.audit != nil {
		if err := s.audit.WriteActorAudit(ctx, principalFromCtx(ctx), audit.EventCaptureTZBackfillRun, "scan_job",
			strconv.FormatInt(jobID, 10), map[string]any{"jobId": jobID}); err != nil {
			return nil, huma.Error500InternalServerError("write audit", err)
		}
	}
	if s.hub != nil {
		s.hub.Broadcast()
	}
	out := &RunCaptureTZBackfillOutput{}
	out.Body.JobID = jobID
	return out, nil
}
