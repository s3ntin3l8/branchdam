package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/naming"
)

// frameSetDTO marks a timelapse or panorama set's first frame.
type frameSetDTO struct {
	Kind string `json:"kind" enum:"timelapse,panorama"`
	// FrameCount counts the first frame and the frames under it.
	FrameCount int `json:"frameCount"`
}

// loadFrameSets reads, in one query, the frames of every set whose first frame
// is one of ids: the ones that trashing it, or restoring it once trashed,
// moves. The map is keyed by first frame and omits the other ids.
//
// For a live first frame this replays pipeline's trashLinkedCompanions over the
// rows, which come in the same order. A companion that another live parent
// holds is left behind, and that parent may itself have been trashed earlier in
// the walk, so the order decides the set.
func loadFrameSets(ctx context.Context, q *sqlcgen.Queries, ids []int64) (map[int64][]sqlcgen.MediaNode, error) {
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := q.ListFrameSetMembers(ctx, string(raw))
	if err != nil {
		return nil, err
	}
	type companion struct{ first, id int64 }
	trashed := map[companion]bool{}
	out := map[int64][]sqlcgen.MediaNode{}
	for _, r := range rows {
		state := r.MediaNode.LifecycleState
		if r.FirstTrashed != 0 {
			if r.IsFrame != 0 && r.Cascaded != 0 && state == "TRASHED" {
				out[r.FirstID] = append(out[r.FirstID], r.MediaNode)
			}
			continue
		}
		if state != "ACTIVE" && state != "HIDDEN" {
			continue
		}
		var holders []int64
		if err := json.Unmarshal([]byte(r.Holders), &holders); err != nil {
			return nil, fmt.Errorf("parents of node %d: %w", r.MediaNode.ID, err)
		}
		if slices.ContainsFunc(holders, func(id int64) bool { return !trashed[companion{r.FirstID, id}] }) {
			continue
		}
		trashed[companion{r.FirstID, r.MediaNode.ID}] = true
		if r.IsFrame != 0 {
			out[r.FirstID] = append(out[r.FirstID], r.MediaNode)
		}
	}
	return out, nil
}

// frameSetIDs is the frames that trashing or restoring id takes along as a
// set, for that action's one audit entry. It is empty for any other asset.
func (s *Server) frameSetIDs(ctx context.Context, id int64) ([]int64, error) {
	sets, err := loadFrameSets(ctx, s.db.Reader, []int64{id})
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(sets[id]))
	for i, n := range sets[id] {
		ids[i] = n.ID
	}
	return ids, nil
}

// fillFrameSets sets frameSet on the first frames among dtos.
func fillFrameSets(ctx context.Context, q *sqlcgen.Queries, dtos ...*assetDTO) error {
	ids := make([]int64, len(dtos))
	for i, dto := range dtos {
		ids[i] = dto.ID
	}
	sets, err := loadFrameSets(ctx, q, ids)
	if err != nil {
		return err
	}
	for _, dto := range dtos {
		frames := sets[dto.ID]
		if kind, _, ok := naming.FrameFile(dto.FileName); ok && len(frames) > 0 {
			dto.FrameSet = &frameSetDTO{Kind: kind, FrameCount: 1 + len(frames)}
		}
	}
	return nil
}

// --- GET /api/v1/assets/{id}/frames ---

type ListAssetFramesInput struct {
	ID     int64 `path:"id"`
	Limit  int   `query:"limit" default:"60" minimum:"1" maximum:"500"`
	Offset int   `query:"offset" default:"0" minimum:"0"`
}

type assetFrameDTO struct {
	ID             int64  `json:"id"`
	FileName       string `json:"fileName"`
	ThumbnailURL   string `json:"thumbnailUrl"`
	CapturedAtUnix *int64 `json:"capturedAtUnix,omitempty"`
}

type ListAssetFramesOutput struct {
	Body struct {
		Frames []assetFrameDTO `json:"frames"`
		Total  int             `json:"total"`
	}
}

// handleListAssetFrames lists a set's frames in frame-number order, the first
// frame leading. Any other id is a 404.
func (s *Server) handleListAssetFrames(ctx context.Context, in *ListAssetFramesInput) (*ListAssetFramesOutput, error) {
	var first sqlcgen.MediaNode
	var frames []sqlcgen.MediaNode
	err := s.db.ReadTx(ctx, func(q *sqlcgen.Queries) error {
		node, err := q.GetMediaNodeByID(ctx, in.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return huma.Error404NotFound("asset not found")
		}
		if err != nil {
			return huma.Error500InternalServerError("get asset", err)
		}
		sets, err := loadFrameSets(ctx, q, []int64{node.ID})
		if err != nil {
			return huma.Error500InternalServerError("list frames", err)
		}
		first, frames = node, sets[node.ID]
		return nil
	})
	if err != nil {
		return nil, err
	}
	if _, _, ok := naming.FrameFile(first.FileName); !ok || len(frames) == 0 {
		return nil, huma.Error404NotFound("asset is not the first frame of a set")
	}

	order := func(n sqlcgen.MediaNode) graph.FrameOrder {
		_, number, _ := naming.FrameFile(n.FileName)
		return graph.FrameOrder{Number: number, Ext: n.FileExt, Name: n.FileName, ID: n.ID}
	}
	slices.SortFunc(frames, func(a, b sqlcgen.MediaNode) int { return graph.CompareFrameOrder(order(a), order(b)) })
	frames = slices.Insert(frames, 0, first)

	out := &ListAssetFramesOutput{}
	out.Body.Total = len(frames)
	start := min(in.Offset, len(frames))
	page := frames[start:min(start+in.Limit, len(frames))]
	out.Body.Frames = make([]assetFrameDTO, len(page))
	for i, n := range page {
		dto := toAssetDTO(n)
		// The same cache-buster the SPA puts on an asset's thumbnail URL.
		out.Body.Frames[i] = assetFrameDTO{
			ID: n.ID, FileName: n.FileName, CapturedAtUnix: dto.CapturedAtUnix,
			ThumbnailURL: frameThumbnailURL(dto),
		}
	}
	return out, nil
}

// frameThumbnailURL is the asset's thumbnail URL with the same cache-buster the
// SPA builds (web/src/lib/thumbnailVersion.ts).
func frameThumbnailURL(a assetDTO) string {
	hash := a.FullHash
	if hash == nil {
		hash = a.FastHash
	}
	var parts []string
	if hash != nil && *hash != "" {
		parts = append(parts, *hash)
	}
	if a.ThumbVersion != "" {
		parts = append(parts, a.ThumbVersion)
	}
	u := fmt.Sprintf("/api/v1/assets/%d/thumbnail", a.ID)
	if len(parts) > 0 {
		u += "?v=" + url.QueryEscape(strings.Join(parts, "-"))
	}
	return u
}
