package httpapi

import (
	"container/heap"
	"context"
	"database/sql"
	"errors"
	"slices"
	"sort"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/hashing"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
)

const (
	// SimilarDefaultLimit and SimilarMaxLimit are the page size for
	// GET /api/v1/assets/{id}/similar. The huma tags on
	// SimilarAssetsInput repeat these numbers; TestSimilarBoundsMatchHandlerTags
	// fails if they drift. A struct tag cannot reference a const.
	SimilarDefaultLimit = 20
	SimilarMaxLimit     = 100
	// SimilarDefaultDistance and SimilarMaxDistance bound the Hamming
	// filter. 0 is a real value (identical hashes only), so the HTTP
	// default has to live in the tag, not in a zero-value check.
	SimilarDefaultDistance = 12
	SimilarMaxDistance     = 64

	noPerceptualHashReason = "no_perceptual_hash"
	// noSmartVectorsReason is the semantic mode's empty answer for a
	// source the smart-search worker has no frame vectors for (yet).
	noSmartVectorsReason = "no_smart_vectors"

	similarModePerceptual = "perceptual"
	similarModeSemantic   = "semantic"
)

// SimilarAssetsInput is GET /api/v1/assets/{id}/similar.
type SimilarAssetsInput struct {
	ID          int64 `path:"id"`
	Limit       int64 `query:"limit" default:"20" minimum:"1" maximum:"100"`
	MaxDistance int64 `query:"maxDistance" default:"12" minimum:"0" maximum:"64"`
	// Mode picks the ranking: perceptual (perceptual-hash Hamming
	// distance, the default) or semantic (CLIP frame vectors,
	// docs/smart-search.md). maxDistance applies to perceptual only.
	Mode string `query:"mode" enum:"perceptual,semantic" default:"perceptual"`
	// The filters narrow the candidates before ranking and limit, with the
	// asset list's meaning (similar_fields.go).
	MediaType    []string `query:"mediaType,explode" enum:"photo,video"`
	CapturedFrom string   `query:"capturedFrom" maxLength:"64"`
	CapturedTo   string   `query:"capturedTo" maxLength:"64"`
	Location     []string `query:"location,explode" maxLength:"128"`
}

type similarAssetDTO struct {
	ID         int64  `json:"id"`
	NodeUUID   string `json:"nodeUuid"`
	FilePath   string `json:"filePath"`
	FileName   string `json:"fileName"`
	ThumbState string `json:"thumbState"`
	// ThumbUpdatedAt moves when the thumbnail is regenerated (cache-buster).
	ThumbUpdatedAt int64 `json:"thumbUpdatedAt,omitempty"`
	// Distance is the perceptual-hash Hamming distance (perceptual mode
	// only; 0 is a real value, hence the pointer).
	Distance *int `json:"distance,omitempty"`
	// SmartMatch is set in semantic mode: the best frame-to-frame cosine
	// similarity to the source, and this asset's frame of that pair.
	SmartMatch *smartMatchDTO `json:"smartMatch,omitempty"`
	// The rest is read from the asset (fillSimilarFields); omitted when
	// unknown. Width and Height are the size as shown.
	MediaType           string              `json:"mediaType,omitempty"`
	CapturedAtUnix      *int64              `json:"capturedAtUnix,omitempty"`
	CaptureUtcOffsetMin *int64              `json:"captureUtcOffsetMin,omitempty"`
	DurationSeconds     *float64            `json:"durationSeconds,omitempty"`
	Width               int                 `json:"width,omitempty"`
	Height              int                 `json:"height,omitempty"`
	Location            *similarLocationDTO `json:"location,omitempty"`
}

type SimilarAssetsOutput struct {
	Body struct {
		Assets []similarAssetDTO `json:"assets"`
		Reason string            `json:"reason,omitempty"`
	}
}

func (s *Server) handleListSimilar(ctx context.Context, in *SimilarAssetsInput) (*SimilarAssetsOutput, error) {
	node, err := s.db.Reader.GetMediaNodeByID(ctx, in.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("asset not found")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("get asset", err)
	}
	// Same as the other /assets/{id} sub-resources: an ARCHIVED node is
	// not a live asset to search from.
	if node.LifecycleState == "ARCHIVED" {
		return nil, huma.Error404NotFound("asset not found")
	}
	filters, err := similarFilters(in)
	if err != nil {
		return nil, err
	}
	switch in.Mode {
	case "", similarModePerceptual:
	case similarModeSemantic:
		return s.listSimilarSemantic(ctx, node.ID, int(in.Limit), filters)
	default:
		return nil, huma.Error422UnprocessableEntity("mode must be perceptual or semantic")
	}
	out := &SimilarAssetsOutput{}
	out.Body.Assets = []similarAssetDTO{}
	if !node.Phash.Valid {
		out.Body.Reason = noPerceptualHashReason
		return out, nil
	}
	exclude, err := s.similarExcludedIDs(ctx, node.ID)
	if err != nil {
		return nil, huma.Error500InternalServerError("list frame set parents", err)
	}
	allowed, err := s.similarCandidates(ctx, filters)
	if err != nil {
		return nil, err
	}
	best := &similarHeap{}
	heap.Init(best)
	err = s.db.ForEachLivePhash(ctx, func(row db.LivePhash) error {
		if exclude[row.ID] || (allowed != nil && !allowed[row.ID]) {
			return nil
		}
		dist := hashing.HammingDistance(node.Phash.Int64, row.Phash)
		if dist > int(in.MaxDistance) {
			return nil
		}
		thumbState, thumbUpdated := s.listedThumb(row.FilePath, row.ThumbState, thumbStamp(row.ThumbVersion, row.UpdatedAt))
		considerSimilar(best, similarAssetDTO{
			ID:             row.ID,
			NodeUUID:       row.NodeUUID,
			FilePath:       row.FilePath,
			FileName:       row.FileName,
			ThumbState:     thumbState,
			ThumbUpdatedAt: thumbUpdated,
			Distance:       &dist,
		}, int(in.Limit))
		return nil
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("list similar", err)
	}
	out.Body.Assets = best.sorted()
	if err := fillSimilarFields(ctx, s.db.Reader, out.Body.Assets); err != nil {
		return nil, huma.Error500InternalServerError("list similar fields", err)
	}
	return out, nil
}

// considerSimilar keeps at most limit nearest candidates. The heap's
// root is the worst of those, so a closer row replaces it.
func considerSimilar(h *similarHeap, row similarAssetDTO, limit int) {
	if limit < 1 {
		return
	}
	if h.Len() < limit {
		heap.Push(h, row)
		return
	}
	worst := (*h)[0]
	if *row.Distance < *worst.Distance || (*row.Distance == *worst.Distance && row.ID < worst.ID) {
		heap.Pop(h)
		heap.Push(h, row)
	}
}

// similarHeap is a max-heap of the nearest matches: higher distance,
// then higher id, is worse and sits at the root.
type similarHeap []similarAssetDTO

func (h similarHeap) Len() int { return len(h) }
func (h similarHeap) Less(i, j int) bool {
	if *h[i].Distance != *h[j].Distance {
		return *h[i].Distance > *h[j].Distance
	}
	return h[i].ID > h[j].ID
}
func (h similarHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *similarHeap) Push(x any)   { *h = append(*h, x.(similarAssetDTO)) }
func (h *similarHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}

func (h similarHeap) sorted() []similarAssetDTO {
	out := append([]similarAssetDTO(nil), h...)
	sort.Slice(out, func(i, j int) bool {
		if *out[i].Distance != *out[j].Distance {
			return *out[i].Distance < *out[j].Distance
		}
		return out[i].ID < out[j].ID
	})
	if out == nil {
		return []similarAssetDTO{}
	}
	return out
}

// similarExcludedIDs returns the node IDs excluded from similar-asset
// results for sourceID: the source itself and, if sourceID is a folded
// frame of a set, its own set's first frame (via active, accepted FRAME_OF).
func (s *Server) similarExcludedIDs(ctx context.Context, sourceID int64) (map[int64]bool, error) {
	exclude := map[int64]bool{sourceID: true}
	parents, err := s.db.Reader.ListFrameSetParentIDs(ctx, sourceID)
	if err != nil {
		return nil, err
	}
	for _, p := range parents {
		exclude[p] = true
	}
	return exclude, nil
}

// listSimilarSemantic ranks every live non-companion asset by its best
// frame-to-frame cosine similarity to the source's CLIP frame vectors
// (a proxy's: its master's). The source's proxy family (the source, its
// masters, and every proxy of either) and its own set's first frame (when
// the source is a folded frame) are excluded. All reads finish before
// scoring, and scoring runs on the in-memory index with no transaction open.
func (s *Server) listSimilarSemantic(ctx context.Context, sourceID int64, limit int, filters assetFilters) (*SimilarAssetsOutput, error) {
	if s.smartSearch == nil {
		return nil, huma.Error503ServiceUnavailable("smart search is not available on this server")
	}
	cfg := s.smartSearch.Config()
	if !cfg.Usable() {
		return nil, huma.Error503ServiceUnavailable("smart search is off: enable smartSearch.enabled and set faces.mlUrl (the Immich ML service)")
	}
	exclude, err := s.similarExcludedIDs(ctx, sourceID)
	if err != nil {
		return nil, huma.Error500InternalServerError("list frame set parents", err)
	}
	pairs, err := s.db.Reader.ListProxyMasters(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("list proxies", err)
	}
	masters := make(map[int64][]int64, len(pairs))
	proxies := make(map[int64][]int64, len(pairs))
	for _, p := range pairs {
		masters[p.ProxyID] = append(masters[p.ProxyID], p.MasterID)
		proxies[p.MasterID] = append(proxies[p.MasterID], p.ProxyID)
	}
	family := append([]int64{sourceID}, masters[sourceID]...)
	for _, id := range family {
		exclude[id] = true
		for _, p := range proxies[id] {
			exclude[p] = true
		}
	}
	ids, err := s.db.LiveNodeIDs(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("list live assets", err)
	}
	allowed, err := s.similarCandidates(ctx, filters)
	if err != nil {
		return nil, err
	}
	if allowed != nil {
		ids = slices.DeleteFunc(ids, func(id int64) bool { return !allowed[id] })
	}

	out := &SimilarAssetsOutput{}
	out.Body.Assets = []similarAssetDTO{}
	matches, err := s.smartSearch.Index().Similar(smartsearch.SimilarQuery{
		Model: cfg.Model, Source: sourceID, IDs: ids, Masters: masters, Exclude: exclude, Max: limit,
	})
	switch {
	case errors.Is(err, smartsearch.ErrNoVectors):
		out.Body.Reason = noSmartVectorsReason
		return out, nil
	case errors.Is(err, smartsearch.ErrModel):
		return nil, huma.Error503ServiceUnavailable("smart search is loading its index for model " + cfg.Model + "; try again shortly")
	case err != nil:
		return nil, huma.Error500InternalServerError("similar assets", err)
	}
	for _, m := range matches {
		n, err := s.db.Reader.GetMediaNodeByID(ctx, m.NodeID)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, huma.Error500InternalServerError("get asset", err)
		}
		thumbState, thumbUpdated := s.listedThumb(n.FilePath, n.ThumbState, thumbUpdatedAt(n))
		out.Body.Assets = append(out.Body.Assets, similarAssetDTO{
			ID:             n.ID,
			NodeUUID:       n.NodeUuid,
			FilePath:       n.FilePath,
			FileName:       n.FileName,
			ThumbState:     thumbState,
			ThumbUpdatedAt: thumbUpdated,
			SmartMatch:     &smartMatchDTO{Score: m.Score, FrameMs: m.FrameMs},
		})
	}
	if err := fillSimilarFields(ctx, s.db.Reader, out.Body.Assets); err != nil {
		return nil, huma.Error500InternalServerError("list similar fields", err)
	}
	return out, nil
}
