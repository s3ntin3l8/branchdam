package httpapi

import (
	"context"

	"github.com/danielgtaylor/huma/v2"
)

func (s *Server) registerImmichRoutes(api huma.API) {
	huma.Get(api, "/api/v1/immich/people/status", s.handlePeopleSyncStatus)
}

type immichPeopleStatusDTO struct {
	Configured     bool   `json:"configured"`
	Running        bool   `json:"running"`
	LastStartedAt  int64  `json:"lastStartedAt"`
	LastFinishedAt int64  `json:"lastFinishedAt"`
	LastError      string `json:"lastError"`
	Imported       int    `json:"imported"`
	Unmatched      int    `json:"unmatched"`
}

type PeopleSyncStatusOutput struct {
	Body immichPeopleStatusDTO
}

// handlePeopleSyncStatus carries the same gate as the sync route. It must
// check itself: auth.RequireAdmin lets every GET through.
func (s *Server) handlePeopleSyncStatus(ctx context.Context, _ *struct{}) (*PeopleSyncStatusOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	out := &PeopleSyncStatusOutput{}
	if s.immichPeople != nil {
		out.Body = immichPeopleStatusDTO(s.immichPeople.PeopleSyncStatus())
	}
	return out, nil
}
