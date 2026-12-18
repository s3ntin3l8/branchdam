package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
)

// LUTEntry describes a configurable display LUT profile in the settings UI.
type LUTEntry struct {
	Profile string `json:"profile"`
	Label   string `json:"label"`
	// Camera is the camera name the LUT is for; empty for a profile's default LUT.
	Camera     string `json:"camera"`
	Configured bool   `json:"configured"`
	FileName   string `json:"fileName,omitempty"`
	SizeBytes  int64  `json:"sizeBytes,omitempty"`
	UpdatedAt  int64  `json:"updatedAt,omitempty"`
}

// ListLUTsOutput is the response for GET /api/v1/settings/luts.
type ListLUTsOutput struct {
	Body struct {
		// LUTs holds each profile's default LUT (camera empty) followed by its
		// camera LUTs.
		LUTs []LUTEntry `json:"luts"`
		// Footage lists, per profile, the cameras with live footage in it.
		Footage []LUTProfileFootage `json:"footage"`
	}
}

// LUTProfileFootage lists the cameras with live footage in one colour profile.
type LUTProfileFootage struct {
	Profile string             `json:"profile"`
	Cameras []LUTFootageCamera `json:"cameras"`
}

// LUTFootageCamera is one camera's live footage in a profile.
type LUTFootageCamera struct {
	Camera string `json:"camera"`
	Count  int64  `json:"count"`
	// Configured reports whether the camera has a LUT of its own for the profile.
	Configured bool `json:"configured"`
}

// DeleteLUTInput is the request for DELETE /api/v1/settings/luts/{profile}.
type DeleteLUTInput struct {
	Profile string `path:"profile"`
	// Camera selects a camera's LUT; empty or absent means the default LUT.
	Camera string `query:"camera"`
}

// DeleteLUTOutput is the response for DELETE /api/v1/settings/luts/{profile}.
type DeleteLUTOutput struct {
	Body LUTEntry
}

func lutEntryFromStatus(st thumbs.LUTStatus) LUTEntry {
	return LUTEntry{
		Profile:    st.Profile,
		Label:      st.Label,
		Camera:     st.Camera,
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
		return out, s.fillLUTFootage(ctx, out, nil)
	}
	statuses := s.thumbs.ListLUTs()
	out.Body.LUTs = make([]LUTEntry, 0, len(statuses))
	configured := map[string]map[string]bool{}
	for _, st := range statuses {
		out.Body.LUTs = append(out.Body.LUTs, lutEntryFromStatus(st))
		if st.Camera != "" {
			if configured[st.Profile] == nil {
				configured[st.Profile] = map[string]bool{}
			}
			configured[st.Profile][st.Camera] = true
		}
	}
	return out, s.fillLUTFootage(ctx, out, configured)
}

// fillLUTFootage adds, per profile, the cameras with live footage and the
// cameras that have a LUT but no footage any more (count 0).
func (s *Server) fillLUTFootage(ctx context.Context, out *ListLUTsOutput, configured map[string]map[string]bool) error {
	out.Body.Footage = []LUTProfileFootage{}
	for _, st := range out.Body.LUTs {
		if st.Camera != "" {
			continue
		}
		pf := LUTProfileFootage{Profile: st.Profile, Cameras: []LUTFootageCamera{}}
		seen := map[string]bool{}
		if s.db != nil {
			rows, err := s.db.Reader.ListLUTProfileCameras(ctx, st.Profile)
			if err != nil {
				return huma.Error500InternalServerError("could not list cameras")
			}
			for _, r := range rows {
				seen[r.CameraModel] = true
				pf.Cameras = append(pf.Cameras, LUTFootageCamera{
					Camera: r.CameraModel, Count: r.NodeCount, Configured: configured[st.Profile][r.CameraModel],
				})
			}
		}
		for cam := range configured[st.Profile] {
			if !seen[cam] {
				pf.Cameras = append(pf.Cameras, LUTFootageCamera{Camera: cam, Configured: true})
			}
		}
		sort.Slice(pf.Cameras, func(i, j int) bool { return pf.Cameras[i].Camera < pf.Cameras[j].Camera })
		out.Body.Footage = append(out.Body.Footage, pf)
	}
	return nil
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
	camera := ""
	if raw := r.URL.Query().Get("camera"); raw != "" {
		var camErr error
		if camera, camErr = thumbs.ValidateLUTCamera(raw); camErr != nil {
			writeProblemDetail(w, http.StatusUnprocessableEntity, camErr.Error())
			return
		}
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
		data       []byte
		uploadName string
		foundFile  bool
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
			uploadName = part.FileName()
			break
		}
		_ = part.Close()
	}
	if !foundFile {
		writeProblemDetail(w, http.StatusUnprocessableEntity, "missing file field")
		return
	}

	// The cameras whose own LUT shields them from a default change, read
	// before the file moves.
	own := s.cameraLUTNames(profile)
	var staged *thumbs.StagedLUTChange
	if camera == "" {
		staged, err = s.thumbs.StageSaveLUT(profile, data)
	} else {
		staged, err = s.thumbs.StageSaveCameraLUT(profile, camera, uploadName, data)
	}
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
	if err := s.requeueLUTProfileAndAudit(ctx, profile, camera, own, audit.EventLUTUploaded, map[string]any{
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
	camera := ""
	if in.Camera != "" {
		var camErr error
		if camera, camErr = thumbs.ValidateLUTCamera(in.Camera); camErr != nil {
			return nil, huma.Error422UnprocessableEntity(camErr.Error())
		}
	}
	own := s.cameraLUTNames(in.Profile)
	var (
		staged  *thumbs.StagedLUTChange
		removed bool
		err     error
	)
	if camera == "" {
		staged, removed, err = s.thumbs.StageRemoveLUT(in.Profile)
	} else {
		staged, removed, err = s.thumbs.StageRemoveCameraLUT(in.Profile, camera)
	}
	if err != nil {
		s.log.Error("remove LUT", "profile", sanitizeForLog(in.Profile), "err", sanitizeForLog(err.Error()))
		return nil, huma.Error500InternalServerError("could not remove LUT")
	}
	if !removed {
		return nil, huma.Error404NotFound("LUT not configured")
	}

	if err := s.requeueLUTProfileAndAudit(ctx, in.Profile, camera, own, audit.EventLUTRemoved, map[string]any{}); err != nil {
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
			Camera:     camera,
			Configured: false,
		},
	}, nil
}

// cameraLUTNames returns the cameras that have a LUT of their own for profile.
func (s *Server) cameraLUTNames(profile string) []string {
	names := []string{}
	if s.thumbs == nil {
		return names
	}
	for _, st := range s.thumbs.ListLUTs() {
		if st.Profile == profile && st.Camera != "" {
			names = append(names, st.Camera)
		}
	}
	return names
}

// requeueLUTProfileAndAudit requeues, and audits, the nodes a LUT change
// affects. For a camera LUT (camera != "") those are the nodes of profile
// recorded by that camera; for the default LUT they are the nodes of profile
// whose camera is not in ownLUT (it has a LUT of its own).
func (s *Server) requeueLUTProfileAndAudit(ctx context.Context, profile, camera string, ownLUT []string, event string, details map[string]any) error {
	entry, err := s.audit.PrepareActorAudit(ctx, principalFromCtx(ctx), event, "lut", profile, nil)
	if err != nil {
		return err
	}
	excluded, err := json.Marshal(ownLUT)
	if err != nil {
		return err
	}
	if camera != "" {
		details["camera"] = camera
	}
	return s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		var requeuedThumbs, requeuedClips int64
		if camera == "" {
			if requeuedThumbs, err = q.RequeueColorProfileThumbnails(ctx, sqlcgen.RequeueColorProfileThumbnailsParams{
				ColorProfile: profile, ExcludedCameras: string(excluded),
			}); err != nil {
				return err
			}
			if requeuedClips, err = q.RequeueColorProfilePreviewClips(ctx, sqlcgen.RequeueColorProfilePreviewClipsParams{
				ColorProfile: profile, ExcludedCameras: string(excluded),
			}); err != nil {
				return err
			}
		} else {
			cam := sql.NullString{String: camera, Valid: true}
			if requeuedThumbs, err = q.RequeueColorProfileCameraThumbnails(ctx, sqlcgen.RequeueColorProfileCameraThumbnailsParams{
				ColorProfile: profile, CameraModel: cam,
			}); err != nil {
				return err
			}
			if requeuedClips, err = q.RequeueColorProfileCameraPreviewClips(ctx, sqlcgen.RequeueColorProfileCameraPreviewClipsParams{
				ColorProfile: profile, CameraModel: cam,
			}); err != nil {
				return err
			}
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
