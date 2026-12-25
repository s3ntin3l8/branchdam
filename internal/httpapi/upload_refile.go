package httpapi

import (
	"context"
	"database/sql"

	"github.com/danielgtaylor/huma/v2"

	auditPkg "github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/uploadrefile"
)

// UploadRefileInput asks for a dry run unless apply is true; a dry run changes
// nothing on disk or in the database.
type UploadRefileInput struct {
	Body struct {
		Apply bool `json:"apply,omitempty"`
		Limit int  `json:"limit,omitempty"`
	}
}

type UploadRefileMoveDTO struct {
	NodeID int64  `json:"nodeId"`
	From   string `json:"from"`
	To     string `json:"to"`
}

type UploadRefileItemDTO struct {
	NodeID   int64  `json:"nodeId"`
	FileName string `json:"fileName"`
	// Capture times are unix seconds; the old one is omitted when the node had
	// none. Both are omitted when the capture time does not change.
	Redated       bool                  `json:"redated"`
	OldCapturedAt *int64                `json:"oldCapturedAtUnix,omitempty"`
	NewCapturedAt *int64                `json:"newCapturedAtUnix,omitempty"`
	Moves         []UploadRefileMoveDTO `json:"moves"`
}

type UploadRefileSkippedDTO struct {
	NodeID   int64  `json:"nodeId"`
	FileName string `json:"fileName"`
	Path     string `json:"path,omitempty"`
	Reason   string `json:"reason"`
}

type UploadRefileOutput struct {
	Body struct {
		Applied bool                     `json:"applied"`
		Items   []UploadRefileItemDTO    `json:"items"`
		Skipped []UploadRefileSkippedDTO `json:"skipped"`
		// SkippedTotal counts every skipped node, listed or not.
		SkippedTotal int `json:"skippedTotal"`
		Redated      int `json:"redated"`
		// Moved counts files, companions included.
		Moved  int                      `json:"moved"`
		Failed []UploadRefileSkippedDTO `json:"failed"`
		// More is true when the batch limit stopped the run early; run again.
		More bool `json:"more"`
	}
}

// handleUploadRefile re-dates uploads that were dated at their upload time
// although their file name carries a date, and moves uploads whose folder no
// longer matches their capture time. Only files the upload engine placed are
// moved. It works in bounded batches and is safe to run again.
func (s *Server) handleUploadRefile(ctx context.Context, in *UploadRefileInput) (*UploadRefileOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	if in.Body.Limit < 0 {
		return nil, huma.Error422UnprocessableEntity("limit must be non-negative")
	}
	if in.Body.Apply && s.audit == nil {
		return nil, huma.Error503ServiceUnavailable("fixing upload dates requires an audit service")
	}
	if !s.uploadRefileMu.TryLock() {
		return nil, huma.Error409Conflict("a run is already in progress")
	}
	defer s.uploadRefileMu.Unlock()

	plan, err := uploadrefile.Build(ctx, s.db, s.guard, uploadrefile.Params{
		NamingTemplate: s.repathNamingTemplate(),
		Zones:          s.captureZones,
		Limit:          in.Body.Limit,
		Blocked:        s.uploadRefileBlocked,
	})
	if err != nil {
		if ctxErr := mapRepathContextErr(err); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, huma.Error500InternalServerError("plan upload re-file", err)
	}

	out := &UploadRefileOutput{}
	out.Body.More = plan.More
	out.Body.SkippedTotal = plan.SkippedTotal
	out.Body.Items = make([]UploadRefileItemDTO, 0, len(plan.Items))
	out.Body.Failed = []UploadRefileSkippedDTO{}
	for _, it := range plan.Items {
		dto := UploadRefileItemDTO{NodeID: it.NodeID, FileName: it.FileName, Redated: it.Redate, Moves: []UploadRefileMoveDTO{}}
		if it.Redate {
			newAt := it.NewCapturedAt
			dto.NewCapturedAt = &newAt
			if it.OldCapturedValid() {
				oldAt := it.OldCapturedAt
				dto.OldCapturedAt = &oldAt
			}
		}
		for _, m := range it.Moves {
			dto.Moves = append(dto.Moves, UploadRefileMoveDTO(m))
		}
		out.Body.Items = append(out.Body.Items, dto)
	}
	out.Body.Skipped = make([]UploadRefileSkippedDTO, len(plan.Skipped))
	for i, sk := range plan.Skipped {
		out.Body.Skipped[i] = UploadRefileSkippedDTO{NodeID: sk.NodeID, FileName: sk.FileName, Path: sk.Path, Reason: sk.Reason}
	}
	if !in.Body.Apply {
		return out, nil
	}

	runner := &uploadrefile.Runner{DB: s.db, Guard: s.guard, Fault: s.uploadRefileFault, Blocked: s.uploadRefileBlocked, Log: s.log}
	res, err := runner.Apply(ctx, plan)
	out.Body.Applied = true
	out.Body.Redated, out.Body.Moved = res.Redated, res.Moved
	for _, f := range res.Failed {
		out.Body.Failed = append(out.Body.Failed, UploadRefileSkippedDTO{NodeID: f.NodeID, FileName: f.FileName, Reason: f.Reason})
	}
	if res.Redated > 0 || res.Moved > 0 {
		s.hub.Broadcast()
	}
	details := map[string]any{
		"redated":      res.Redated,
		"moved":        res.Moved,
		"skipped":      plan.SkippedTotal,
		"failed":       len(res.Failed),
		"more":         plan.More,
		"interrupted":  err != nil,
		"nodesChecked": len(plan.Items),
	}
	if aerr := s.audit.WriteActorAudit(context.WithoutCancel(ctx), principalFromCtx(ctx), auditPkg.EventUploadsRefiled, "uploads", "", details); aerr != nil {
		s.log.Warn("audit: uploads.refiled write failed", "err", aerr)
	}
	if err != nil {
		if ctxErr := mapRepathContextErr(err); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, huma.Error500InternalServerError("apply upload re-file", err)
	}
	return out, nil
}

// uploadRefileBlocked says why a location must not be touched now ("" if free):
// a running scan, a re-path run or unfinished re-path moves, or a watcher.
func (s *Server) uploadRefileBlocked(ctx context.Context, locationID int64) string {
	if n, err := s.db.Reader.CountRunningScanJobsForLocation(ctx, sql.NullInt64{Int64: locationID, Valid: true}); err != nil || n > 0 {
		return "a scan is running"
	}
	if n, err := s.db.Reader.CountRepathBlocks(ctx, locationID); err != nil || n > 0 {
		return "an archive re-path is unfinished"
	}
	if s.watcher != nil {
		for _, w := range s.watcher.Health() {
			if w.LocationID == locationID {
				return "the location is being watched"
			}
		}
	}
	return ""
}
