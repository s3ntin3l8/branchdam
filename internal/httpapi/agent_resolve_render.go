package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/s3ntin3l8/branchdam/internal/apierr"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/publish/dirty"
)

// Resolve render jobs (docs/curation.md 5.4): the file a job wrote is a
// finished film, made from the clips of its timeline. The film is found by fast
// hash and size and is, as a matched clip, never named in a response.

const (
	resolveRenderResolver = "resolve_render"
	// resolveRenderDurationSlack is how far a film's length may be from the
	// job's frame range. A clip from an "individual clips" export is shorter.
	resolveRenderDurationSlack = 0.2
)

// ResolveSnapshotRender is one job of Resolve's render queue. The fields are
// optional in the schema so that a missing one is a 400, checked here.
type ResolveSnapshotRender struct {
	JobID           string   `json:"jobId" required:"false"`
	TimelineID      string   `json:"timelineId" required:"false"`
	FastHash        string   `json:"fastHash" required:"false"`
	SizeBytes       int64    `json:"sizeBytes" required:"false"`
	RenderedAtUnix  int64    `json:"renderedAtUnix" required:"false"`
	DurationSeconds float64  `json:"durationSeconds" required:"false"`
	MediaFilePaths  []string `json:"mediaFilePaths" required:"false"`
}

// validateResolveRenders checks and normalizes renders in place.
func validateResolveRenders(renders []ResolveSnapshotRender, timelines map[string]ResolveSnapshotTimeline) error {
	invalid := func(msg string) error {
		return apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, msg)
	}
	paths := 0
	for _, r := range renders {
		paths += len(r.MediaFilePaths)
	}
	if len(renders) > maxResolveSnapshotMemberships || paths > maxResolveSnapshotMemberships {
		return apierr.New(http.StatusRequestEntityTooLarge, apierr.CodePayloadTooLarge, "Resolve snapshot exceeds 10000 render entries or paths; no edges changed")
	}
	jobs := make(map[string]bool, len(renders))
	for i := range renders {
		r := &renders[i]
		jobID, err := uuid.Parse(r.JobID)
		if err != nil {
			return invalid("invalid Resolve render jobId")
		}
		r.JobID = jobID.String()
		if jobs[r.JobID] {
			return invalid("duplicate Resolve render jobId")
		}
		jobs[r.JobID] = true
		if _, ok := timelines[r.TimelineID]; !ok {
			return invalid("render references an unknown timeline")
		}
		r.FastHash = strings.ToLower(strings.TrimSpace(r.FastHash))
		if !isHexChars(r.FastHash, 16) {
			return invalid("render fastHash must be 16 hexadecimal characters")
		}
		if r.SizeBytes <= 0 || r.RenderedAtUnix <= 0 || r.DurationSeconds <= 0 {
			return invalid("render sizeBytes, renderedAtUnix and durationSeconds must be above 0")
		}
		if slices.Contains(r.MediaFilePaths, "") {
			return invalid("render mediaFilePaths must not hold an empty path")
		}
		r.MediaFilePaths = sortedUnique(append([]string{}, r.MediaFilePaths...))
	}
	return nil
}

// storeResolveRenders keeps the first version of each job. targets maps the
// request's timeline nodes to their timeline ids.
func storeResolveRenders(ctx context.Context, q *sqlcgen.Queries, agentID, scopeID string, renders []ResolveSnapshotRender, targets map[int64]string) error {
	nodes := make(map[string]int64, len(targets))
	for nodeID, timelineID := range targets {
		nodes[timelineID] = nodeID
	}
	for _, r := range renders {
		paths, err := json.Marshal(r.MediaFilePaths)
		if err != nil {
			return err
		}
		if err := q.InsertResolveRender(ctx, sqlcgen.InsertResolveRenderParams{
			AgentID: agentID, ScopeID: scopeID, JobID: r.JobID, TimelineID: r.TimelineID, TimelineNodeID: nodes[r.TimelineID],
			FastHash: r.FastHash, SizeBytes: r.SizeBytes, RenderedAt: r.RenderedAtUnix,
			DurationSeconds: r.DurationSeconds, MediaFilePaths: string(paths),
		}); err != nil {
			return fmt.Errorf("store render job: %w", err)
		}
	}
	return nil
}

// linkResolveRenders looks at every stored job of the agent's scope, so a film
// or clip that arrived since is linked too. It runs after the timelines are
// reconciled, in the same transaction, and reports whether it changed anything.
func linkResolveRenders(ctx context.Context, q *sqlcgen.Queries, agentID, scopeID string, stats *ResolveSnapshotResult) (bool, error) {
	renders, err := q.ListResolveRenders(ctx, sqlcgen.ListResolveRendersParams{AgentID: agentID, ScopeID: scopeID})
	if err != nil {
		return false, fmt.Errorf("list render jobs: %w", err)
	}
	// Timeline node -> recorded path -> clips behind an accepted edge.
	timelines := make(map[int64]map[string][]int64)
	changed := false
	for _, r := range renders {
		film, ok, err := matchResolveFilm(ctx, q, r)
		if err != nil {
			return false, err
		}
		if !ok {
			continue
		}
		stats.FilmsLinked++
		marked, err := markResolveFilm(ctx, q, film, r.RenderedAt)
		if err != nil {
			return false, err
		}
		changed = changed || marked
		clips, ok := timelines[r.TimelineNodeID]
		if !ok {
			if clips, err = resolveTimelineClips(ctx, q, r.TimelineNodeID); err != nil {
				return false, err
			}
			timelines[r.TimelineNodeID] = clips
		}
		var paths []string
		if err := json.Unmarshal([]byte(r.MediaFilePaths), &paths); err != nil {
			return false, fmt.Errorf("decode render job paths: %w", err)
		}
		linked := false
		for _, path := range paths {
			for _, clip := range clips[path] {
				added, err := linkResolveClip(ctx, q, resolveRenderResolver, clip, film, map[string]any{
					"jobId": r.JobID, "timelineId": r.TimelineID, "mediaFilePath": path,
				})
				if err != nil {
					return false, err
				}
				if added {
					stats.UsedInCreated++
					linked, changed = true, true
				}
			}
		}
		if linked {
			if err := graph.RecomputeStatusFromPersistedEdges(ctx, q, film); err != nil {
				return false, err
			}
		}
	}
	unlinked, err := unlinkRejectedResolveClips(ctx, q, agentID, scopeID)
	return changed || unlinked, err
}

// matchResolveFilm is the node a job wrote: the one live video with its bytes
// whose length is the job's.
func matchResolveFilm(ctx context.Context, q *sqlcgen.Queries, r sqlcgen.ResolveRender) (int64, bool, error) {
	nodeUUID, err := matchResolveFastHash(ctx, q, ResolveSnapshotMembership{FastHash: r.FastHash, SizeBytes: r.SizeBytes})
	if err != nil || nodeUUID == "" {
		return 0, false, err
	}
	node, err := q.GetMediaNodeByUUID(ctx, nodeUUID)
	if err != nil {
		return 0, false, fmt.Errorf("read film: %w", err)
	}
	if !mediatype.IsVideo(node.FileExt) {
		return 0, false, nil
	}
	value, err := q.GetNodeMetadataValue(ctx, sqlcgen.GetNodeMetadataValueParams{NodeID: node.ID, Source: "ffprobe", Key: "duration_seconds"})
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("read film duration: %w", err)
	}
	seconds, err := strconv.ParseFloat(value, 64)
	if err != nil || !(math.Abs(seconds-r.DurationSeconds) <= resolveRenderDurationSlack) {
		return 0, false, nil //nolint:nilerr // an unreadable length is unknown
	}
	return node.ID, true, nil
}

// markResolveFilm records the node as a finished film unless it is one, in the
// order of the inbox's commitFinal, and reports whether it did. The file is not
// moved.
func markResolveFilm(ctx context.Context, q *sqlcgen.Queries, film, renderedAt int64) (bool, error) {
	final, err := q.IsFinal(ctx, film)
	if err != nil || final {
		return false, err
	}
	// The files the film stops being a version of change publish groups too.
	edges, err := q.ListEdgesByTarget(ctx, film)
	if err != nil {
		return false, err
	}
	changed := []int64{film}
	for _, edge := range edges {
		changed = append(changed, edge.SourceNodeID)
	}
	if err := q.RetireFinalVersionEdges(ctx, film); err != nil {
		return false, err
	}
	if err := graph.RecomputeStatusFromPersistedEdges(ctx, q, film); err != nil {
		return false, err
	}
	if err := q.InsertFinal(ctx, sqlcgen.InsertFinalParams{NodeID: film, RenderedAt: renderedAt}); err != nil {
		return false, err
	}
	return true, dirty.MarkTx(ctx, q, changed...)
}

// resolveTimelineClips maps each path the timeline's active edges record to the
// clips behind the accepted ones.
func resolveTimelineClips(ctx context.Context, q *sqlcgen.Queries, timelineNode int64) (map[string][]int64, error) {
	edges, err := q.ListResolveEdgesForTimeline(ctx, timelineNode)
	if err != nil {
		return nil, err
	}
	clips := make(map[string][]int64)
	for _, edge := range edges {
		if edge.IsActive == 0 || (edge.ReviewState != "AUTO_ACCEPTED" && edge.ReviewState != "CONFIRMED") {
			continue
		}
		var ev struct {
			MediaFilePath  string   `json:"mediaFilePath"`
			MediaFilePaths []string `json:"mediaFilePaths"`
		}
		if json.Unmarshal([]byte(edge.EvidenceJson), &ev) != nil {
			continue // evidence that cannot be read names no path
		}
		for _, path := range sortedUnique(append(ev.MediaFilePaths, ev.MediaFilePath)) {
			clips[path] = append(clips[path], edge.SourceNodeID)
		}
	}
	return clips, nil
}

// linkResolveClip makes sure clip has a USED_IN edge to film and reports
// whether it added or restored one. A person's decision and another resolver's
// edge stay as they are, and a pair that a FINAL_EXPORT already joins gets no
// second relationship.
func linkResolveClip(ctx context.Context, q *sqlcgen.Queries, resolver string, clip, film int64, evidence map[string]any) (bool, error) {
	if clip == film {
		return false, nil
	}
	edge, err := q.GetUsedInEdge(ctx, sqlcgen.GetUsedInEdgeParams{SourceNodeID: clip, TargetNodeID: film})
	found := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	// Only an inactive render job link is ever restored.
	if found && (resolver != resolveRenderResolver || edge.IsActive != 0 || edge.Resolver != resolver ||
		edge.ReviewState == "CONFIRMED" || edge.ReviewState == "REJECTED") {
		return false, nil
	}
	rejected, err := q.IsResolveRenderLinkRejected(ctx, sqlcgen.IsResolveRenderLinkRejectedParams{ClipNodeID: clip, FilmNodeID: film})
	if err != nil || rejected {
		return false, err
	}
	blocked, err := q.PairHasBlockingFinalExport(ctx, sqlcgen.PairHasBlockingFinalExportParams{ParentID: clip, ChildID: film, RelationshipType: "USED_IN"})
	if err != nil || blocked {
		return false, err
	}
	cycle, err := q.WouldCreateCycle(ctx, sqlcgen.WouldCreateCycleParams{ParentNodeID: clip, ChildNodeID: film})
	if err != nil || cycle {
		return false, err
	}
	encoded, err := json.Marshal(evidence)
	if err != nil {
		return false, err
	}
	if found {
		err = q.ReactivateResolveRenderEdge(ctx, sqlcgen.ReactivateResolveRenderEdgeParams{ID: edge.ID, EvidenceJson: string(encoded)})
	} else {
		_, err = q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: clip, TargetNodeID: film, RelationshipType: "USED_IN",
			Confidence: 1, Tier: 1, Resolver: resolver, EvidenceJson: string(encoded),
			ReviewState: "AUTO_ACCEPTED",
		})
	}
	if err != nil {
		return false, fmt.Errorf("link clip to film: %w", err)
	}
	return true, dirty.MarkTx(ctx, q, clip, film)
}

// unlinkRejectedResolveClips deactivates unreviewed resolve_render edges whose
// clip a person rejected on a job's timeline.
func unlinkRejectedResolveClips(ctx context.Context, q *sqlcgen.Queries, agentID, scopeID string) (bool, error) {
	edges, err := q.ListRejectedResolveRenderEdges(ctx, sqlcgen.ListRejectedResolveRenderEdgesParams{AgentID: agentID, ScopeID: scopeID})
	if err != nil {
		return false, err
	}
	for _, e := range edges {
		if err := q.DeactivateResolveRenderEdge(ctx, e.ID); err != nil {
			return false, err
		}
		if err := graph.RecomputeStatusFromPersistedEdges(ctx, q, e.TargetNodeID); err != nil {
			return false, err
		}
		if err := dirty.MarkTx(ctx, q, e.SourceNodeID, e.TargetNodeID); err != nil {
			return false, err
		}
	}
	return len(edges) > 0, nil
}
