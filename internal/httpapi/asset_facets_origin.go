package httpapi

import (
	"context"

	"github.com/danielgtaylor/huma/v2"
)

// originLabels names node_origins.kind values for people.
var originLabels = map[string]string{
	"mobile":  "Phone",
	"agent":   "Desktop agent",
	"browser": "Browser upload",
	"scan":    "Scan",
	"inbox":   "Inbox",
}

func (s *Server) originFacets(ctx context.Context, ids string) ([]facetOptionDTO, error) {
	rows, err := s.db.Reader.CountAssetOriginFacets(ctx, ids)
	if err != nil {
		return nil, huma.Error500InternalServerError("count origin facets", err)
	}
	opts := make([]facetOptionDTO, 0, len(rows))
	for _, r := range rows {
		opts = append(opts, facetOptionDTO{Value: r.Value, Label: originLabels[r.Value], Count: r.Count})
	}
	return opts, nil
}

// deviceFacets counts assets per creating device, labelled with its pairing
// label (the agent id when it has none).
func (s *Server) deviceFacets(ctx context.Context, ids string) ([]facetOptionDTO, error) {
	rows, err := s.db.Reader.CountAssetDeviceFacets(ctx, ids)
	if err != nil {
		return nil, huma.Error500InternalServerError("count device facets", err)
	}
	opts := make([]facetOptionDTO, 0, len(rows))
	for _, r := range rows {
		label := r.Label
		if label == "" {
			label = r.Value
		}
		opts = append(opts, facetOptionDTO{Value: r.Value, Label: label, Count: r.Count})
	}
	return opts, nil
}
