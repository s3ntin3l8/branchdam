package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	auditPkg "github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/naming"
	"github.com/s3ntin3l8/branchdam/internal/repath"
)

const (
	defaultRepathPlanLimit = 100
	maxRepathPlanLimit     = 1000
	// defaultRepathPlanBudget caps planning when WriteTimeoutSecs is 0 or large;
	// large archives should scope requests with pathPrefix.
	defaultRepathPlanBudget = 10 * time.Second
)

func repathPlanBudget(cfg *config.Config) time.Duration {
	if cfg == nil || cfg.HTTP.WriteTimeoutSecs <= 0 {
		return defaultRepathPlanBudget
	}
	writeTimeout := time.Duration(cfg.HTTP.WriteTimeoutSecs) * time.Second
	if writeTimeout <= 2*time.Second {
		return writeTimeout / 2
	}
	return min(defaultRepathPlanBudget, writeTimeout-2*time.Second)
}

func mapRepathContextErr(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return huma.NewError(http.StatusGatewayTimeout, "repath plan timed out; scope the request with pathPrefix")
	}
	if errors.Is(err, context.Canceled) {
		return huma.NewError(499, "request canceled")
	}
	return nil
}

type RepathPlanInput struct {
	Body struct {
		StorageLocationID int64  `json:"storageLocationId"`
		PathPrefix        string `json:"pathPrefix,omitempty"`
		Limit             int    `json:"limit,omitempty"`
		Offset            int    `json:"offset,omitempty"`
	}
}

type RepathPlanItemDTO struct {
	NodeID            int64  `json:"nodeId,omitempty"`
	From              string `json:"from"`
	To                string `json:"to"`
	Status            string `json:"status"`
	Reason            string `json:"reason,omitempty"`
	SourceFingerprint string `json:"sourceFingerprint,omitempty"`
}

type RepathPlanCountsDTO struct {
	Move      int `json:"move"`
	Collision int `json:"collision"`
	ReadOnly  int `json:"read_only"`
	Skipped   int `json:"skipped"`
}

type RepathPlanOutput struct {
	Body struct {
		Items       []RepathPlanItemDTO `json:"items"`
		Counts      RepathPlanCountsDTO `json:"counts"`
		Fingerprint string              `json:"fingerprint"`
	}
}

// handleRepathPlan computes a read-only archive re-path plan for one
// TIER3_MASTER_ARCHIVE location without touching disk or the database.
func (s *Server) handleRepathPlan(ctx context.Context, in *RepathPlanInput) (*RepathPlanOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	if in.Body.Limit < 0 {
		return nil, huma.Error422UnprocessableEntity("limit must be non-negative")
	}
	if in.Body.Offset < 0 {
		return nil, huma.Error422UnprocessableEntity("offset must be non-negative")
	}
	limit := in.Body.Limit
	if limit == 0 {
		limit = defaultRepathPlanLimit
	} else if limit > maxRepathPlanLimit {
		limit = maxRepathPlanLimit
	}

	loc, err := s.db.Reader.GetStorageLocationByID(ctx, in.Body.StorageLocationID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("storage location not found")
	}
	if ctxErr := mapRepathContextErr(err); ctxErr != nil {
		return nil, ctxErr
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("get storage location", err)
	}

	namingTpl := s.repathNamingTemplate()

	planCtx, cancel := context.WithTimeout(ctx, repathPlanBudget(s.cfg()))
	defer cancel()

	plan, err := repath.Plan(planCtx, s.db.Reader, repath.PlanParams{
		Location:       loc,
		PathPrefix:     in.Body.PathPrefix,
		NamingTemplate: namingTpl,
	})
	if errors.Is(err, repath.ErrInvalidLocation) || errors.Is(err, repath.ErrInvalidPathPrefix) {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	if ctxErr := mapRepathContextErr(err); ctxErr != nil {
		return nil, ctxErr
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("plan repath", err)
	}

	out := &RepathPlanOutput{}
	out.Body.Fingerprint = plan.Fingerprint()
	out.Body.Counts = RepathPlanCountsDTO{
		Move:      plan.Counts.Move,
		Collision: plan.Counts.Collision,
		ReadOnly:  plan.Counts.ReadOnly,
		Skipped:   plan.Counts.Skipped,
	}

	offset := min(in.Body.Offset, len(plan.Items))
	end := min(offset+limit, len(plan.Items))
	slice := plan.Items[offset:end]
	out.Body.Items = make([]RepathPlanItemDTO, len(slice))
	for i, item := range slice {
		out.Body.Items[i] = RepathPlanItemDTO{
			NodeID: item.NodeID,
			From:   item.From,
			To:     item.To,
			Status: string(item.Status),
			Reason: item.Reason,
		}
		if item.Status == repath.StatusMove {
			out.Body.Items[i].SourceFingerprint = plan.SourceFingerprint(item.From)
		}
	}
	return out, nil
}

// maxRepathApplyBodyBytes allows an apply request to carry a large archive's
// whole move list.
const maxRepathApplyBodyBytes = 32 << 20

func (s *Server) repathNamingTemplate() string {
	if cfg := s.cfg(); cfg != nil && cfg.Ingest.NamingTemplate != "" {
		return cfg.Ingest.NamingTemplate
	}
	return naming.DefaultPathTemplate
}

// WaitRepath refuses further re-path runs and joins the one in progress; main
// calls it before closing the database.
func (s *Server) WaitRepath() { s.repath.Wait() }

// RepathApplyItemDTO is one previewed move. Status and Reason are accepted so
// plan items can be posted back unchanged; they are ignored.
type RepathApplyItemDTO struct {
	NodeID            int64  `json:"nodeId,omitempty"`
	From              string `json:"from"`
	To                string `json:"to"`
	Status            string `json:"status,omitempty"`
	Reason            string `json:"reason,omitempty"`
	SourceFingerprint string `json:"sourceFingerprint,omitempty"`
}

type RepathApplyInput struct {
	Body struct {
		StorageLocationID int64                `json:"storageLocationId"`
		PathPrefix        string               `json:"pathPrefix,omitempty"`
		Items             []RepathApplyItemDTO `json:"items"`
	}
}

type RepathSkippedDTO struct {
	NodeID int64  `json:"nodeId,omitempty"`
	From   string `json:"from"`
	To     string `json:"to"`
	Reason string `json:"reason"`
}

// RepathStatusDTO describes the running re-path, or the last one since the
// server started. Counts are files.
type RepathStatusDTO struct {
	Running           bool               `json:"running"`
	StorageLocationID int64              `json:"storageLocationId,omitempty"`
	PathPrefix        string             `json:"pathPrefix,omitempty"`
	Total             int                `json:"total"`
	Moved             int                `json:"moved"`
	Skipped           int                `json:"skipped"`
	SkippedItems      []RepathSkippedDTO `json:"skippedItems"`
	Error             string             `json:"error,omitempty"`
	StartedAtUnix     int64              `json:"startedAtUnix,omitempty"`
	FinishedAtUnix    int64              `json:"finishedAtUnix,omitempty"`
}

type RepathStatusOutput struct {
	Body RepathStatusDTO
}

func toRepathStatusDTO(st repath.RunStatus) RepathStatusDTO {
	dto := RepathStatusDTO{
		Running:           st.Running,
		StorageLocationID: st.StorageLocationID,
		PathPrefix:        st.PathPrefix,
		Total:             st.Total,
		Moved:             st.Moved,
		Skipped:           st.Skipped,
		SkippedItems:      make([]RepathSkippedDTO, len(st.SkippedItems)),
		Error:             st.Error,
		StartedAtUnix:     st.StartedAtUnix,
		FinishedAtUnix:    st.FinishedAtUnix,
	}
	for i, it := range st.SkippedItems {
		dto.SkippedItems[i] = RepathSkippedDTO{NodeID: it.NodeID, From: it.From, To: it.To, Reason: it.Reason}
	}
	return dto
}

// handleRepathApply starts moving the previewed files. Editing projects and
// other tools that point at the old paths are not updated.
func (s *Server) handleRepathApply(ctx context.Context, in *RepathApplyInput) (*RepathStatusOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	if len(in.Body.Items) == 0 {
		return nil, huma.Error422UnprocessableEntity("items must not be empty")
	}

	loc, err := s.db.Reader.GetStorageLocationByID(ctx, in.Body.StorageLocationID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("storage location not found")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("get storage location", err)
	}
	for _, w := range s.watcher.Health() {
		if w.LocationID == loc.ID {
			return nil, huma.Error409Conflict("storage location is being watched; disable its watcher to re-path it")
		}
	}

	items := make([]repath.ApplyItem, len(in.Body.Items))
	for i, it := range in.Body.Items {
		items[i] = repath.ApplyItem{NodeID: it.NodeID, From: it.From, To: it.To, SourceFingerprint: it.SourceFingerprint}
	}
	principal := principalFromCtx(ctx)
	err = s.repath.Start(ctx, repath.ApplyParams{
		Plan: repath.PlanParams{
			Location:       loc,
			PathPrefix:     in.Body.PathPrefix,
			NamingTemplate: s.repathNamingTemplate(),
		},
		Items: items,
		OnDone: func(doneCtx context.Context, st repath.RunStatus) {
			if s.audit == nil {
				return
			}
			details := map[string]any{
				"storageLocationId": st.StorageLocationID,
				"pathPrefix":        st.PathPrefix,
				"total":             st.Total,
				"moved":             st.Moved,
				"skipped":           st.Skipped,
				"error":             st.Error,
			}
			if err := s.audit.WriteActorAudit(doneCtx, principal, auditPkg.EventRepathApplied, "storage_location", strconv.FormatInt(st.StorageLocationID, 10), details); err != nil {
				s.log.Warn("audit: repath.applied write failed", "err", err)
			}
		},
	})
	switch {
	case errors.Is(err, repath.ErrInvalidLocation), errors.Is(err, repath.ErrInvalidPathPrefix), errors.Is(err, repath.ErrReadOnly):
		return nil, huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, repath.ErrRunInProgress), errors.Is(err, repath.ErrScanRunning):
		return nil, huma.Error409Conflict(err.Error())
	case errors.Is(err, repath.ErrShuttingDown):
		return nil, huma.Error503ServiceUnavailable(err.Error())
	case err != nil:
		return nil, huma.Error500InternalServerError("start repath", err)
	}
	return &RepathStatusOutput{Body: toRepathStatusDTO(s.repath.Status())}, nil
}

func (s *Server) handleRepathStatus(ctx context.Context, _ *struct{}) (*RepathStatusOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	return &RepathStatusOutput{Body: toRepathStatusDTO(s.repath.Status())}, nil
}
