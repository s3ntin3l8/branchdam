package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/publish/dirty"
)

// Films found by a timeline's name (docs/curation.md 5.4). A name is weak
// proof, so it only suggests one edge from the timeline to the film. The clips
// are linked after a person confirms it.

const (
	resolveNameResolver    = "resolve_timeline_name"
	resolveNameConfidence  = 0.60
	resolveDisplayPrefix   = "Resolve: "
	resolveNameLinkedEvKey = "clipsLinkedAtUnix"
)

var (
	// defaultTimelineName is a name Resolve makes up, which says nothing.
	defaultTimelineName = regexp.MustCompile(`^timeline( \d+)?$`)
	// exportCounter is the run of exactly 8 digits some exports append.
	exportCounter = regexp.MustCompile(`(^|\D)\d{8}$`)
)

// resolveTimelineNameKey is the name a timeline is compared by, "" for none.
func resolveTimelineNameKey(displayName string) string {
	name := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(displayName, resolveDisplayPrefix)))
	if defaultTimelineName.MatchString(name) {
		return ""
	}
	return name
}

// resolveFilmNameKeys are the names a video file is compared by.
func resolveFilmNameKeys(fileName string) []string {
	stem := strings.ToLower(strings.TrimSpace(strings.TrimSuffix(fileName, filepath.Ext(fileName))))
	keys := []string{stem}
	if exportCounter.MatchString(stem) {
		if short := strings.TrimSpace(stem[:len(stem)-8]); short != "" {
			keys = append(keys, short)
		}
	}
	return keys
}

// applyResolveNames runs after the snapshot is reconciled and its render jobs
// linked, in the same transaction, for the request's timelines. It reports
// whether it changed anything.
func applyResolveNames(ctx context.Context, q *sqlcgen.Queries, targets map[int64]string, stats *ResolveSnapshotResult) (bool, error) {
	if len(targets) == 0 {
		return false, nil
	}
	ids := slices.Sorted(maps.Keys(targets))
	encoded, err := json.Marshal(ids)
	if err != nil {
		return false, err
	}
	linked, err := linkConfirmedResolveNames(ctx, q, string(encoded), targets, stats)
	if err != nil {
		return false, err
	}
	suggested, err := suggestResolveFilms(ctx, q, string(encoded), ids, targets, stats)
	return linked || suggested, err
}

// linkConfirmedResolveNames marks the film of each confirmed suggestion and
// links the clips of the timeline's current edges to it. The edge's evidence
// records that it was done, so a later edit of the timeline changes nothing. It
// waits while the timeline has no accepted clip.
func linkConfirmedResolveNames(ctx context.Context, q *sqlcgen.Queries, encodedIDs string, targets map[int64]string, stats *ResolveSnapshotResult) (bool, error) {
	edges, err := q.ListConfirmedResolveNameEdges(ctx, encodedIDs)
	if err != nil {
		return false, fmt.Errorf("list confirmed film names: %w", err)
	}
	changed := false
	for _, edge := range edges {
		evidence := map[string]any{}
		if err := json.Unmarshal([]byte(edge.EvidenceJson), &evidence); err != nil {
			continue // unreadable evidence cannot say whether it was done
		}
		if _, done := evidence[resolveNameLinkedEvKey]; done {
			continue
		}
		film := edge.TargetNodeID
		renderedAt := edge.MtimeUnix
		if renderedAt <= 0 {
			renderedAt = clock.Unix()
		}
		marked, err := markResolveFilm(ctx, q, film, renderedAt)
		if err != nil {
			return false, err
		}
		changed = changed || marked
		// A film that got its clips otherwise keeps them: once per film.
		done, err := resolveFilmAlreadyLinked(ctx, q, edge.SourceNodeID, film)
		if err != nil {
			return false, err
		}
		var clips map[string][]int64
		if !done {
			if clips, err = resolveTimelineClips(ctx, q, edge.SourceNodeID); err != nil {
				return false, err
			}
			if len(clips) == 0 {
				continue
			}
		}
		added := false
		// A clip recorded under several paths is linked by the first one.
		for _, path := range slices.Sorted(maps.Keys(clips)) {
			for _, clip := range clips[path] {
				ok, err := linkResolveClip(ctx, q, resolveNameResolver, clip, film, map[string]any{
					"matchedBy": "timeline_name", "timelineId": targets[edge.SourceNodeID], "mediaFilePath": path,
				})
				if err != nil {
					return false, err
				}
				if ok {
					stats.UsedInCreated++
					added = true
				}
			}
		}
		if added {
			if err := graph.RecomputeStatusFromPersistedEdges(ctx, q, film); err != nil {
				return false, err
			}
		}
		evidence[resolveNameLinkedEvKey] = clock.Unix()
		updated, err := json.Marshal(evidence)
		if err != nil {
			return false, err
		}
		if err := q.SetResolveNameEvidence(ctx, sqlcgen.SetResolveNameEvidenceParams{ID: edge.ID, EvidenceJson: string(updated)}); err != nil {
			return false, err
		}
		changed = true
	}
	return changed, nil
}

// resolveFilmAlreadyLinked reports whether the film has its clips, or one of
// the timeline's render jobs wrote it and so names them.
func resolveFilmAlreadyLinked(ctx context.Context, q *sqlcgen.Queries, timelineNode, film int64) (bool, error) {
	linked, err := q.FilmHasLinkedClips(ctx, film)
	if err != nil || linked {
		return linked, err
	}
	renders, err := q.ListResolveRendersOfTimeline(ctx, timelineNode)
	if err != nil {
		return false, err
	}
	for _, r := range renders {
		id, ok, err := matchResolveFilm(ctx, q, r)
		if err != nil || (ok && id == film) {
			return err == nil, err
		}
	}
	return false, nil
}

// reachedThroughTimelineFilm reports whether node is a film linked from the
// timeline or descends from one.
func reachedThroughTimelineFilm(ctx context.Context, q *sqlcgen.Queries, timelineNode, node int64) (bool, error) {
	films, err := q.ListTimelineFilmIDs(ctx, timelineNode)
	if err != nil {
		return false, err
	}
	for _, film := range films {
		found, err := q.WouldCreateCycle(ctx, sqlcgen.WouldCreateCycleParams{ParentNodeID: node, ChildNodeID: film})
		if err != nil || found {
			return found, err
		}
	}
	return false, nil
}

// suggestResolveFilms proposes a film for each timeline of the request that has
// none: exactly one timeline and one video must have the name.
func suggestResolveFilms(ctx context.Context, q *sqlcgen.Queries, encodedIDs string, ids []int64, targets map[int64]string, stats *ResolveSnapshotResult) (bool, error) {
	timelines, err := q.ListResolveTimelineNames(ctx, encodedIDs)
	if err != nil {
		return false, fmt.Errorf("list timeline names: %w", err)
	}
	nameOf := make(map[int64]string, len(timelines))
	sameName := make(map[string]int, len(timelines))
	for _, tl := range timelines {
		if key := resolveTimelineNameKey(tl.FileName); key != "" {
			nameOf[tl.ID] = key
			sameName[key]++
		}
	}
	// wanted holds the timelines still in need of a film.
	var wanted []int64
	for _, id := range ids {
		if key := nameOf[id]; key == "" || sameName[key] != 1 {
			continue
		}
		has, err := resolveTimelineHasFilm(ctx, q, id)
		if err != nil {
			return false, err
		}
		if !has {
			wanted = append(wanted, id)
		}
	}
	if len(wanted) == 0 {
		return false, nil
	}
	exts, err := json.Marshal(mediatype.VideoExtensions())
	if err != nil {
		return false, err
	}
	videos, err := q.ListResolveNameFilmCandidates(ctx, string(exts))
	if err != nil {
		return false, fmt.Errorf("list film candidates: %w", err)
	}
	byName := make(map[string][]int64)
	for _, video := range videos {
		for _, key := range resolveFilmNameKeys(video.FileName) {
			byName[key] = append(byName[key], video.ID)
		}
	}
	changed := false
	for _, id := range wanted {
		films := byName[nameOf[id]]
		if len(films) != 1 {
			continue
		}
		ok, err := suggestResolveFilm(ctx, q, id, films[0], targets[id], nameOf[id])
		if err != nil {
			return false, err
		}
		if ok {
			stats.FilmsSuggested++
			changed = true
		}
	}
	return changed, nil
}

// resolveTimelineHasFilm reports whether a film is linked to the timeline in
// any review state, or one of its render jobs wrote a known film.
func resolveTimelineHasFilm(ctx context.Context, q *sqlcgen.Queries, timelineNode int64) (bool, error) {
	linked, err := q.TimelineHasUsedInEdge(ctx, timelineNode)
	if err != nil || linked {
		return linked, err
	}
	renders, err := q.ListResolveRendersOfTimeline(ctx, timelineNode)
	if err != nil {
		return false, err
	}
	for _, r := range renders {
		if _, ok, err := matchResolveFilm(ctx, q, r); err != nil || ok {
			return ok, err
		}
	}
	return false, nil
}

func suggestResolveFilm(ctx context.Context, q *sqlcgen.Queries, timelineNode, film int64, timelineID, name string) (bool, error) {
	cycle, err := q.WouldCreateCycle(ctx, sqlcgen.WouldCreateCycleParams{ParentNodeID: timelineNode, ChildNodeID: film})
	if err != nil || cycle {
		return false, err
	}
	evidence, err := json.Marshal(map[string]any{"matchedBy": "timeline_name", "timelineId": timelineID, "name": name})
	if err != nil {
		return false, err
	}
	if _, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
		SourceNodeID: timelineNode, TargetNodeID: film, RelationshipType: "USED_IN",
		Confidence: resolveNameConfidence, Tier: 3, Resolver: resolveNameResolver,
		EvidenceJson: string(evidence), ReviewState: "NEEDS_REVIEW",
	}); err != nil {
		return false, fmt.Errorf("suggest film: %w", err)
	}
	if err := graph.RecomputeStatusFromPersistedEdges(ctx, q, film); err != nil {
		return false, err
	}
	return true, dirty.MarkTx(ctx, q, timelineNode, film)
}
