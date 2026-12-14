package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
)

// LUTEntry describes a configurable display LUT profile in the settings UI.
type LUTEntry struct {
	Profile    string `json:"profile"`
	Label      string `json:"label"`
	Configured bool   `json:"configured"`
	FileName   string `json:"fileName,omitempty"`
	SizeBytes  int64  `json:"sizeBytes,omitempty"`
	UpdatedAt  int64  `json:"updatedAt,omitempty"`
}

// ListLUTsOutput is the response for GET /api/v1/settings/luts.
type ListLUTsOutput struct {
	Body struct {
		LUTs []LUTEntry `json:"luts"`
	}
}

// DeleteLUTInput is the request for DELETE /api/v1/settings/luts/{profile}.
type DeleteLUTInput struct {
	Profile string `path:"profile"`
}

// DeleteLUTOutput is the response for DELETE /api/v1/settings/luts/{profile}.
type DeleteLUTOutput struct {
	Body LUTEntry
}

func lutEntryFromStatus(st thumbs.LUTStatus) LUTEntry {
	return LUTEntry{
		Profile:    st.Profile,
		Label:      st.Label,
		Configured: st.Configured,
		FileName:   st.FileName,
		SizeBytes:  st.SizeBytes,
		UpdatedAt:  st.UpdatedAt,
	}
}

func (s *Server) handleListSettingsLUTs(ctx context.Context, _ *struct{}) (*ListLUTsOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	out := &ListLUTsOutput{}
	if s.thumbs == nil {
		label, _ := thumbs.SupportedLUTProfile("dlog_m")
		out.Body.LUTs = []LUTEntry{{Profile: "dlog_m", Label: label}}
		return out, nil
	}
	statuses := s.thumbs.ListLUTs()
	out.Body.LUTs = make([]LUTEntry, 0, len(statuses))
	for _, st := range statuses {
		out.Body.LUTs = append(out.Body.LUTs, lutEntryFromStatus(st))
	}
	return out, nil
}

func (s *Server) handlePutSettingsLUT(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := s.requireSettingsAdmin(ctx); err != nil {
		var statusErr huma.StatusError
		status := http.StatusForbidden
		if errors.As(err, &statusErr) {
			status = statusErr.GetStatus()
		}
		writeProblemDetail(w, status, err.Error())
		return
	}
	profile := r.PathValue("profile")
	if _, ok := thumbs.SupportedLUTProfile(profile); !ok {
		writeProblemDetail(w, http.StatusNotFound, "unsupported LUT profile")
		return
	}
	if s.thumbs == nil || s.thumbs.LUTDir() == "" {
		writeProblemDetail(w, http.StatusServiceUnavailable, "LUT storage is not configured")
		return
	}
	if s.audit == nil {
		writeProblemDetail(w, http.StatusServiceUnavailable, "LUT upload requires an audit service")
		return
	}

	// Allow multipart boundary/header overhead on top of the 4 MB LUT cap.
	r.Body = http.MaxBytesReader(w, r.Body, thumbs.MaxLUTBytes+(64<<10))
	mr, err := r.MultipartReader()
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeProblemDetail(w, http.StatusUnprocessableEntity, "LUT file exceeds 4 MB limit")
			return
		}
		writeProblemDetail(w, http.StatusUnprocessableEntity, "expected multipart/form-data upload")
		return
	}

	var (
		data      []byte
		foundFile bool
	)
	for {
		part, partErr := mr.NextPart()
		if errors.Is(partErr, io.EOF) {
			break
		}
		if partErr != nil {
			var maxErr *http.MaxBytesError
			if errors.As(partErr, &maxErr) {
				writeProblemDetail(w, http.StatusUnprocessableEntity, "LUT file exceeds 4 MB limit")
				return
			}
			writeProblemDetail(w, http.StatusUnprocessableEntity, "failed to read multipart upload")
			return
		}
		if part.FormName() == "file" || (part.FormName() == "" && part.FileName() != "") {
			foundFile = true
			raw, readErr := io.ReadAll(io.LimitReader(part, thumbs.MaxLUTBytes+1))
			_ = part.Close()
			if readErr != nil {
				var maxErr *http.MaxBytesError
				if errors.As(readErr, &maxErr) {
					writeProblemDetail(w, http.StatusUnprocessableEntity, "LUT file exceeds 4 MB limit")
					return
				}
				writeProblemDetail(w, http.StatusUnprocessableEntity, "failed to read LUT file")
				return
			}
			if len(raw) > thumbs.MaxLUTBytes {
				writeProblemDetail(w, http.StatusUnprocessableEntity, "LUT file exceeds 4 MB limit")
				return
			}
			data = raw
			break
		}
		_ = part.Close()
	}
	if !foundFile {
		writeProblemDetail(w, http.StatusUnprocessableEntity, "missing file field")
		return
	}

	staged, err := s.thumbs.StageSaveLUT(profile, data)
	if err != nil {
		if errors.Is(err, thumbs.ErrInvalidLUT) {
			writeProblemDetail(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		s.log.Error("save LUT", "profile", sanitizeForLog(profile), "err", sanitizeForLog(err.Error()))
		writeProblemDetail(w, http.StatusInternalServerError, "could not save LUT")
		return
	}

	st := staged.Status
	if err := s.requeueLUTProfileAndAudit(ctx, profile, audit.EventLUTUploaded, map[string]any{
		"fileName":  st.FileName,
		"sizeBytes": st.SizeBytes,
		"replaced":  staged.Replaced,
	}); err != nil {
		staged.Rollback()
		s.log.Error("requeue LUT nodes", "profile", sanitizeForLog(profile), "err", sanitizeForLog(err.Error()))
		writeProblemDetail(w, http.StatusInternalServerError, "could not requeue thumbnails")
		return
	}
	staged.Commit()
	s.hub.Broadcast()

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(lutEntryFromStatus(st))
}

func (s *Server) handleDeleteSettingsLUT(ctx context.Context, in *DeleteLUTInput) (*DeleteLUTOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	label, ok := thumbs.SupportedLUTProfile(in.Profile)
	if !ok {
		return nil, huma.Error404NotFound("unsupported LUT profile")
	}
	if s.thumbs == nil {
		return nil, huma.Error503ServiceUnavailable("LUT storage is not configured")
	}
	if s.audit == nil {
		return nil, huma.Error503ServiceUnavailable("LUT removal requires an audit service")
	}
	staged, removed, err := s.thumbs.StageRemoveLUT(in.Profile)
	if err != nil {
		s.log.Error("remove LUT", "profile", sanitizeForLog(in.Profile), "err", sanitizeForLog(err.Error()))
		return nil, huma.Error500InternalServerError("could not remove LUT")
	}
	if !removed {
		return nil, huma.Error404NotFound("LUT not configured")
	}

	if err := s.requeueLUTProfileAndAudit(ctx, in.Profile, audit.EventLUTRemoved, map[string]any{}); err != nil {
		staged.Rollback()
		s.log.Error("requeue LUT nodes after delete", "profile", sanitizeForLog(in.Profile), "err", sanitizeForLog(err.Error()))
		return nil, huma.Error500InternalServerError("could not requeue thumbnails")
	}
	staged.Commit()
	s.hub.Broadcast()

	return &DeleteLUTOutput{
		Body: LUTEntry{
			Profile:    in.Profile,
			Label:      label,
			Configured: false,
		},
	}, nil
}

func (s *Server) requeueLUTProfileAndAudit(ctx context.Context, profile, event string, details map[string]any) error {
	entry, err := s.audit.PrepareActorAudit(ctx, principalFromCtx(ctx), event, "lut", profile, nil)
	if err != nil {
		return err
	}
	return s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		requeuedThumbs, err := q.RequeueColorProfileThumbnails(ctx, profile)
		if err != nil {
			return err
		}
		requeuedClips, err := q.RequeueColorProfilePreviewClips(ctx, profile)
		if err != nil {
			return err
		}
		details["requeuedThumbnails"] = requeuedThumbs
		details["requeuedPreviewClips"] = requeuedClips
		raw, err := json.Marshal(details)
		if err != nil {
			return err
		}
		entry.DetailsJson = string(raw)
		return q.InsertActorAudit(ctx, entry)
	})
}

func writeProblemDetail(w http.ResponseWriter, statusCode int, detail string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	_ = json.NewEncoder(w).Encode(map[string]string{"detail": detail})
}
