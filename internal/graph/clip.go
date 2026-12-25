package graph

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/hashing"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
)

// ClipSimilarityResolverName is the resolver column of a CLIP-assisted
// lineage proposal.
const ClipSimilarityResolverName = "clip_similarity"

const (
	// ClipLineageMaxConfidence is the hard cap on a CLIP proposal's
	// confidence: below the Tier-3 auto-accept threshold (0.85), so every
	// CLIP-only edge lands in NEEDS_REVIEW and none ever authorises a prune
	// before a human confirms it.
	ClipLineageMaxConfidence = 0.84
	// clipLineageTier is the tier a CLIP proposal is stored at: heuristic.
	clipLineageTier = 3
	// clipLineageBaseSpan is how far the cosine alone lifts confidence
	// above NeedsReviewFloor (score == minScore -> 0.50, score == 1 -> 0.75);
	// the agreement bonuses supply the rest, up to the cap.
	clipLineageBaseSpan = 0.25
	// DefaultClipLineageMinScorePercent and DefaultClipLineageMaxCandidates
	// are the graph.clipLineage defaults (k = 5 in the issue).
	DefaultClipLineageMinScorePercent = 90
	DefaultClipLineageMaxCandidates   = 5
	// maxClipLineageCandidates bounds graph.clipLineage.maxCandidates.
	maxClipLineageCandidates = 20
)

// ClipLineageConfig is the live graph.clipLineage configuration, read
// before every proposal.
type ClipLineageConfig struct {
	// Enabled is graph.clipLineage.enabled (default off).
	Enabled bool
	// SmartSearchUsable is smartsearch.Config.Usable(): the vectors the
	// resolver scores against only exist while smart search runs.
	SmartSearchUsable bool
	// MinScore is the minimum best frame-to-frame cosine (0..1).
	MinScore float64
	// MaxCandidates is k: the most proposals for one child.
	MaxCandidates int
}

func (c ClipLineageConfig) active() bool {
	return c.Enabled && c.SmartSearchUsable && c.MinScore > 0 && c.MinScore < 1
}

func (c ClipLineageConfig) k() int {
	switch {
	case c.MaxCandidates <= 0:
		return DefaultClipLineageMaxCandidates
	case c.MaxCandidates > maxClipLineageCandidates:
		return maxClipLineageCandidates
	}
	return c.MaxCandidates
}

// ClipMatch is one candidate's best frame pair against the child.
type ClipMatch struct {
	NodeID int64
	// Score is the best cosine over every (child frame, candidate frame).
	Score float64
	// FrameMs is the child's frame of that pair, CandFrameMs the
	// candidate's.
	FrameMs, CandFrameMs int64
}

// ClipIndex is the smart-search frame index as the resolver sees it
// (smartsearch.Index behind an adapter in main; a fake in tests).
type ClipIndex interface {
	// Has reports whether the node has frame vectors.
	Has(nodeID int64) bool
	// SimilarTo returns the k candidates best matching source, best first.
	// A candidate without vectors is left out.
	SimilarTo(source int64, candidates []int64, k int) ([]ClipMatch, error)
}

// ClipChild is what the candidate filters need to know about the child.
type ClipChild struct {
	GraphStatus string
	// RefUnix is the corrected capture time, else the file mtime.
	RefUnix int64
	// DurationSec is 0 when unknown (a still).
	DurationSec float64
	Tier        string
}

// ClipCandidate is a live master the filters let through.
type ClipCandidate struct {
	ID          int64
	FileExt     string
	CameraModel string
	PHash       *int64
	DurationSec float64
}

// ClipLookup is the read side of the resolver: db.Reader in production.
type ClipLookup interface {
	// ClipChild returns the child's facts; ok is false for a node that is
	// no longer live.
	ClipChild(ctx context.Context, id int64) (ClipChild, bool, error)
	// ClipMasters returns the live masters captured no later than
	// childUnix, no shorter than 90 percent of childDuration, and with no
	// edge of any kind or state to or from the child.
	ClipMasters(ctx context.Context, childID, childUnix int64, childDuration float64) ([]ClipCandidate, error)
}

// ClipSimilarityResolver proposes a master for an export the deterministic
// tiers could not link (renamed, re-encoded, XMP dropped, re-timed) by the
// best frame-to-frame CLIP cosine in the smart-search index. It runs only
// for a node still UNLINKED after Tiers 1-3, only while
// graph.clipLineage.enabled and smart search are on, and only when the
// index holds vectors for the child (candidates without vectors drop out
// of the scoring). Every proposal is capped at ClipLineageMaxConfidence,
// so it is always NEEDS_REVIEW; a human decision on the pair, and any
// other edge between the two nodes, keeps it from being proposed at all.
type ClipSimilarityResolver struct {
	index  ClipIndex
	config func() ClipLineageConfig
}

// NewClipSimilarityResolver builds the resolver over index with the live
// config cfg.
func NewClipSimilarityResolver(index ClipIndex, cfg func() ClipLineageConfig) *ClipSimilarityResolver {
	return &ClipSimilarityResolver{index: index, config: cfg}
}

func (*ClipSimilarityResolver) Name() string { return ClipSimilarityResolverName }
func (*ClipSimilarityResolver) Tier() int    { return clipLineageTier }

// isClipLineageChild reports whether n plays an export or derived role in
// the graph's role sets (exportExts) and is not itself a master or proxy.
func isClipLineageChild(n Node, tier string) bool {
	if !isExportExt(n.FileExt) || isProxyExt(n.FileExt) || strings.Contains(strings.ToLower(n.FileName), "_proxy") {
		return false
	}
	return !mediatype.IsRaw(n.FileExt) && !mediatype.IsCameraRawVideo(n.FileExt) && tier != "TIER3_MASTER_ARCHIVE"
}

// Propose scores child against its candidate masters. It only reads (the
// lookup and the in-memory index) and must run with no transaction open.
func (r *ClipSimilarityResolver) Propose(ctx context.Context, child Node, lookup ClipLookup) ([]Candidate, error) {
	if r == nil || r.index == nil || r.config == nil || lookup == nil {
		return nil, nil
	}
	cfg := r.config()
	if !cfg.active() || !isExportExt(child.FileExt) || isXMPFile(child.FileName, child.FileExt) || !r.index.Has(child.ID) {
		return nil, nil
	}
	info, ok, err := lookup.ClipChild(ctx, child.ID)
	if err != nil || !ok {
		return nil, err
	}
	if info.GraphStatus != "UNLINKED" || !isClipLineageChild(child, info.Tier) {
		return nil, nil
	}
	masters, err := lookup.ClipMasters(ctx, child.ID, info.RefUnix, info.DurationSec)
	if err != nil || len(masters) == 0 {
		return nil, err
	}
	byID := make(map[int64]ClipCandidate, len(masters))
	ids := make([]int64, 0, len(masters))
	for _, m := range masters {
		if r.index.Has(m.ID) {
			byID[m.ID] = m
			ids = append(ids, m.ID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	matches, err := r.index.SimilarTo(child.ID, ids, cfg.k())
	if err != nil {
		return nil, err
	}
	var out []Candidate
	for _, m := range matches {
		parent, ok := byID[m.NodeID]
		if !ok || m.Score < cfg.MinScore {
			continue
		}
		conf, evidence := clipConfidence(m, child, info, parent, cfg.MinScore)
		out = append(out, Candidate{
			ParentID:   parent.ID,
			ChildID:    child.ID,
			Rel:        inferRelationship(child.FileName, child.FileExt, parent.FileExt),
			Confidence: conf,
			Tier:       clipLineageTier,
			Resolver:   ClipSimilarityResolverName,
			Evidence:   evidence,
		})
	}
	return out, nil
}

// clipConfidence is the calibrated confidence of a match: the cosine maps
// linearly from minScore..1 onto 0.50..0.75, then agreement bonuses add up
// to 0.09 (same camera model +0.03, pHash within 10 bits +0.04 or within
// 20 bits +0.02, near-equal duration +0.02), and the result is capped at
// ClipLineageMaxConfidence. The evidence records the score, both frames and
// every bonus that fired.
func clipConfidence(m ClipMatch, child Node, info ClipChild, parent ClipCandidate, minScore float64) (float64, map[string]any) {
	evidence := map[string]any{
		"score":        math.Round(m.Score*10000) / 10000,
		"frameMs":      m.FrameMs,
		"cand_frameMs": m.CandFrameMs,
	}
	span := 1 - minScore
	frac := 0.0
	if span > 0 {
		frac = (m.Score - minScore) / span
	}
	frac = math.Max(0, math.Min(1, frac))
	conf := NeedsReviewFloor + clipLineageBaseSpan*frac

	if child.CameraModel != "" && strings.EqualFold(child.CameraModel, parent.CameraModel) {
		conf += 0.03
		evidence["camera_model"] = child.CameraModel
	}
	if child.PHash != nil && parent.PHash != nil {
		dist := hashing.HammingDistance(*child.PHash, *parent.PHash)
		evidence["hamming_distance"] = dist
		switch {
		case dist <= 10:
			conf += 0.04
		case dist <= 20:
			conf += 0.02
		}
	}
	if info.DurationSec > 0 && parent.DurationSec > 0 {
		ratio := info.DurationSec / parent.DurationSec
		evidence["duration_ratio"] = math.Round(ratio*1000) / 1000
		if ratio >= 0.95 && ratio <= 1.05 {
			conf += 0.02
		}
	}
	conf = math.Floor(conf*100) / 100
	if conf > ClipLineageMaxConfidence {
		conf = ClipLineageMaxConfidence
	}
	if conf < NeedsReviewFloor {
		conf = NeedsReviewFloor
	}
	return conf, evidence
}

// SetClipResolver turns CLIP-assisted lineage proposals on for this
// engine (nil turns them off). Call before the engine is shared.
func (e *Engine) SetClipResolver(r *ClipSimilarityResolver) { e.clip = r }

// withClipProposals is ResolveAndCommit's last phase: with the first
// phase's transaction closed, a child still UNLINKED gets CLIP proposals.
// A failure here is logged and never fails the resolve.
func (e *Engine) withClipProposals(ctx context.Context, child Node, committed []sqlcgen.MediaEdge, created int) ([]sqlcgen.MediaEdge, int, error) {
	edges, n, err := e.proposeClip(ctx, child)
	if err != nil {
		e.log.Warn("graph: clip lineage proposal failed", "node", child.ID, "err", err)
		return committed, created, nil
	}
	return append(committed, edges...), created + n, nil
}

// ProposeClipLineage proposes CLIP-assisted lineage for one node (the
// smart-search worker calls it once the node's vectors are indexed).
// Returns how many edges were newly created.
func (e *Engine) ProposeClipLineage(ctx context.Context, nodeID int64) (int, error) {
	if e.clip == nil || e.db == nil {
		return 0, nil
	}
	if cfg := e.clip.config; cfg == nil || !cfg().active() {
		return 0, nil
	}
	row, err := e.db.Reader.GetMediaNodeByID(ctx, nodeID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("get node %d: %w", nodeID, err)
	}
	_, n, err := e.proposeClip(ctx, ToNode(row))
	return n, err
}

// proposeClip scores child with no transaction open, then commits the
// proposals in one short writer transaction that first re-checks, on the
// writer, that the child is still UNLINKED and each pair still unrelated
// (both can change while the scoring ran).
func (e *Engine) proposeClip(ctx context.Context, child Node) ([]sqlcgen.MediaEdge, int, error) {
	// A film is cut from its clips, never derived from one of them.
	if e.db != nil {
		if final, err := e.db.Reader.IsFinal(ctx, child.ID); err != nil || final {
			return nil, 0, err
		}
	}
	if e.clip == nil || e.db == nil {
		return nil, 0, nil
	}
	cands, err := e.clip.Propose(ctx, child, dbClipLookup{q: e.db.Reader})
	if err != nil || len(cands) == 0 {
		return nil, 0, err
	}
	var committed []sqlcgen.MediaEdge
	var created int
	err = e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		status, err := q.GetMediaNodeGraphStatus(ctx, child.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("recheck graph_status: %w", err)
		}
		if status != "UNLINKED" {
			return nil
		}
		keep := make([]Candidate, 0, len(cands))
		for _, c := range cands {
			related, err := q.ClipLineagePairRelated(ctx, sqlcgen.ClipLineagePairRelatedParams{A: c.ParentID, B: c.ChildID})
			if err != nil {
				return fmt.Errorf("recheck pair %d-%d: %w", c.ParentID, c.ChildID, err)
			}
			if related {
				continue
			}
			// Belt and braces: never let a CLIP-only edge reach auto-accept.
			c.Confidence = math.Min(c.Confidence, ClipLineageMaxConfidence)
			keep = append(keep, c)
		}
		committed, created, err = e.upsertCandidates(ctx, q, mergeCandidates(keep))
		return err
	})
	if err != nil {
		return nil, 0, err
	}
	return committed, created, nil
}

// ClipMasterCandidateCap bounds ListClipLineageMasters' result set per
// resolved export, like ReferenceCandidateCap and FilenameStemCandidateCap:
// only masters with stored CLIP frames are listed, closest capture before
// the child first, so a large library cannot make every UNLINKED export
// materialise every master.
const ClipMasterCandidateCap = 1000

// dbClipLookup implements ClipLookup against db.Reader.
type dbClipLookup struct {
	q interface {
		GetClipLineageChild(ctx context.Context, id int64) (sqlcgen.GetClipLineageChildRow, error)
		ListClipLineageMasters(ctx context.Context, arg sqlcgen.ListClipLineageMastersParams) ([]sqlcgen.ListClipLineageMastersRow, error)
	}
}

func (l dbClipLookup) ClipChild(ctx context.Context, id int64) (ClipChild, bool, error) {
	row, err := l.q.GetClipLineageChild(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return ClipChild{}, false, nil
	}
	if err != nil {
		return ClipChild{}, false, err
	}
	return ClipChild{GraphStatus: row.GraphStatus, RefUnix: row.RefUnix, DurationSec: row.DurationSeconds, Tier: row.Tier}, true, nil
}

func (l dbClipLookup) ClipMasters(ctx context.Context, childID, childUnix int64, childDuration float64) ([]ClipCandidate, error) {
	rows, err := l.q.ListClipLineageMasters(ctx, sqlcgen.ListClipLineageMastersParams{
		ChildID: childID, ChildUnix: sql.NullInt64{Int64: childUnix, Valid: true}, ChildDuration: childDuration,
		Limit: ClipMasterCandidateCap,
	})
	if err != nil {
		return nil, err
	}
	out := make([]ClipCandidate, len(rows))
	for i, r := range rows {
		c := ClipCandidate{ID: r.ID, FileExt: r.FileExt, CameraModel: r.CameraModel.String, DurationSec: r.DurationSeconds}
		if r.Phash.Valid {
			ph := r.Phash.Int64
			c.PHash = &ph
		}
		out[i] = c
	}
	return out, nil
}
