package httpapi

import (
	"context"
	"encoding/json"
	"math"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// mcpFaceDTO is one entry of get_asset's faces: the REST entry plus the
// boxes only the MCP tool returns.
type mcpFaceDTO struct {
	assetFaceDTO
	// SeenBoxes is index-aligned with SeenMs: x1, y1, x2, y2 as fractions of
	// the picture as displayed. Set only when asked for.
	SeenBoxes [][4]float64 `json:"seenBoxes,omitempty"`
}

// mcpFaces turns the REST faces of one asset into get_asset's, with
// seenBoxes when boxes is set.
//
// The stored boxes need no conversion: the face worker detects on frames
// ffmpeg has already rotated for display (stills: with EXIF orientation
// applied), so they are fractions of the displayed picture
// (TestSightingBoxesAreInDisplayedOrientation).
func (s *Server) mcpFaces(ctx context.Context, faces []assetFaceDTO, boxes bool) ([]mcpFaceDTO, error) {
	out := make([]mcpFaceDTO, len(faces))
	var ids []int64
	for i, f := range faces {
		out[i].assetFaceDTO = f
		// SeenMs is empty for a hidden person, so none of theirs is read.
		if len(f.SeenMs) > 0 {
			ids = append(ids, f.ID)
		}
	}
	if !boxes || len(ids) == 0 {
		return out, nil
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, huma.Error500InternalServerError("face boxes", err)
	}
	rows, err := s.db.Reader.ListFaceAppearanceFrameBoxes(ctx, string(raw))
	if err != nil {
		return nil, huma.Error500InternalServerError("face boxes", err)
	}

	// One box per person and time: the best-scoring one across the person's
	// appearances. A proposal in review may be someone else, and a face with
	// no cluster is nobody's, so each of those stands alone.
	type owner struct{ cluster, appearance int64 }
	type sample struct {
		owner owner
		ms    int64
	}
	owners := make(map[int64]owner, len(faces))
	for _, f := range faces {
		if f.ClusterID == 0 || f.State == "NEEDS_REVIEW" {
			owners[f.ID] = owner{appearance: f.ID}
		} else {
			owners[f.ID] = owner{cluster: f.ClusterID}
		}
	}
	best := make(map[sample]sqlcgen.FaceAppearanceFrame, len(rows))
	for _, r := range rows {
		k := sample{owners[r.AppearanceID], r.FrameMs}
		if b, ok := best[k]; !ok || r.Score > b.Score {
			best[k] = r
		}
	}
	for i := range out {
		f := &out[i]
		seen := make([][4]float64, 0, len(f.SeenMs))
		for _, ms := range f.SeenMs {
			if b, ok := best[sample{owners[f.ID], ms}]; ok {
				seen = append(seen, [4]float64{round3(b.X1), round3(b.Y1), round3(b.X2), round3(b.Y2)})
			}
		}
		// A rescan between the two reads can take rows away: leave the boxes
		// out rather than return them out of step with SeenMs.
		if len(seen) == len(f.SeenMs) {
			f.SeenBoxes = seen
		}
	}
	return out, nil
}

func round3(v float64) float64 { return math.Round(v*1000) / 1000 }
