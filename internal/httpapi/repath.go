package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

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
	NodeID int64  `json:"nodeId,omitempty"`
	From   string `json:"from"`
	To     string `json:"to"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

type RepathPlanCountsDTO struct {
	Move      int `json:"move"`
	Collision int `json:"collision"`
	ReadOnly  int `json:"read_only"`
	Skipped   int `json:"skipped"`
}

type RepathPlanOutput struct {
	Body struct {
		Items  []RepathPlanItemDTO `json:"items"`
		Counts RepathPlanCountsDTO `json:"counts"`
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

	namingTpl := naming.DefaultPathTemplate
	if cfg := s.cfg(); cfg != nil && cfg.Ingest.NamingTemplate != "" {
		namingTpl = cfg.Ingest.NamingTemplate
	}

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
	}
	return out, nil
}
