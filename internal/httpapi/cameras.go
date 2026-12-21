package httpapi

import (
	"context"
	"sort"

	"github.com/danielgtaylor/huma/v2"
)

// CameraDTO is one camera model among the live assets: the model a file
// reported (RawModel), the name it is stored under (Name), where that name
// came from (Source: "default", "user" or "none") and how many live assets
// carry it. Mirrored by CameraSummary in web/src/api/types/settings.ts.
type CameraDTO struct {
	Make     string `json:"make"`
	RawModel string `json:"rawModel"`
	Name     string `json:"name"`
	Source   string `json:"source"`
	Count    int64  `json:"count"`
}

// ListCamerasOutput is the GET /api/v1/cameras response.
type ListCamerasOutput struct {
	Body struct {
		Cameras []CameraDTO `json:"cameras"`
	}
}

// handleListCameras lists one item per distinct (make, raw model) among live
// assets, ordered by name then raw model. Same authorization as
// GET /api/v1/settings: the names are what the settings page edits.
func (s *Server) handleListCameras(ctx context.Context, _ *struct{}) (*ListCamerasOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	rows, err := s.db.Reader.ListCameraModelCounts(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("list cameras", err)
	}
	names := s.cameraNames()
	out := &ListCamerasOutput{}
	out.Body.Cameras = make([]CameraDTO, 0, len(rows))
	for _, r := range rows {
		out.Body.Cameras = append(out.Body.Cameras, CameraDTO{
			Make:     r.CameraMake,
			RawModel: r.RawModel,
			Name:     names.Name(r.CameraMake, r.RawModel),
			Source:   names.Source(r.CameraMake, r.RawModel),
			Count:    r.NodeCount,
		})
	}
	sort.Slice(out.Body.Cameras, func(i, j int) bool {
		a, b := out.Body.Cameras[i], out.Body.Cameras[j]
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		if a.RawModel != b.RawModel {
			return a.RawModel < b.RawModel
		}
		return a.Make < b.Make
	})
	return out, nil
}
