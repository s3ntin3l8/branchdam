package httpapi

import (
	"context"
	"errors"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/settings"
)

type setCaptureClockOffsetInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body struct {
		FrameMs          int64  `json:"frameMs,omitempty" minimum:"0"`
		ReferenceNodeID  *int64 `json:"referenceNodeId,omitempty" minimum:"1"`
		ReferenceFrameMs int64  `json:"referenceFrameMs,omitempty" minimum:"0"`
		TrueTimeMs       *int64 `json:"trueTimeMs,omitempty"`
	}
}

type setCaptureClockOffsetOutput struct {
	Body config.CameraClockOffset
}

func (s *Server) handleSetCaptureClockOffset(ctx context.Context, in *setCaptureClockOffsetInput) (*setCaptureClockOffsetOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	if s.settingsStore == nil {
		return nil, huma.Error500InternalServerError("settings store not configured")
	}

	if s.audit == nil {
		return nil, huma.Error503ServiceUnavailable("clock offset auditing is unavailable")
	}
	auditEntry, err := s.audit.PrepareActorAudit(ctx, principalFromCtx(ctx), audit.EventSettingsUpdated,
		"camera_clock_offset", strconv.FormatInt(in.ID, 10), nil)
	if err != nil {
		return nil, huma.Error500InternalServerError("prepare clock offset audit", err)
	}
	entry, err := s.settingsStore.ApplyCaptureClockReference(ctx, settings.CaptureClockReference{
		NodeID: in.ID, FrameMs: in.Body.FrameMs, ReferenceNodeID: in.Body.ReferenceNodeID,
		ReferenceFrameMs: in.Body.ReferenceFrameMs, TrueTimeMs: in.Body.TrueTimeMs,
	}, principalName(ctx), auditEntry)
	if errors.Is(err, settings.ErrInvalidInput) {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("apply camera clock offset", err)
	}
	if s.hub != nil {
		s.hub.Broadcast()
	}
	return &setCaptureClockOffsetOutput{Body: entry}, nil
}
