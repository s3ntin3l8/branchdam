package geotag

// Location suggestions: a location proposed for an asset that has none of
// its own, matched by capture time against the clips shot alongside it.
//
// The owner's footage comes from two devices that never meet on disk: a
// mirrorless or cinema camera with no GPS at all, and a phone that has
// GPS. They sit in separate folders, so a folder rule cannot pair them,
// but they were shot minutes apart. The worker proposes the phone's point
// for the camera's clip; a person confirms or rejects it in the review
// queue.
//
// The rule, in full:
//
//  1. A live photo or video node N (mediatype.LocatableExtensions -- never
//     sidecars, audio or project files) with no node_locations row, no
//     lineage parent, a captured_at_unix and no own GPS fix is a candidate
//     -- but only while some clip shot alongside it carries a point of its
//     own. An asset whose neighbours never arrive leaves the candidate set
//     instead of being examined on every pass forever.
//     A lineage parent is the source of an edge targeting N (active,
//     AUTO_ACCEPTED/CONFIRMED, tier 1-2,
//     DERIVED_FROM/FINAL_EXPORT/CAMERA_PAIR/PROXY_OF/FRAME_OF) that is
//     itself a locatable photo or video. One that is trashed, archived or
//     superseded counts only if it has a location.
//  2. The neighbours are the located live nodes whose own point is
//     first-hand (source exif, dji_srt or user -- never lineage, whose
//     point belongs to a parent; never a confirmed suggestion's point,
//     which is itself an estimate; never a published copy, whose GPS tags
//     were written from its source's location) and whose capture time (plus any
//     configured per-camera clock offset) is within 30 minutes of N's
//     (plus N's own offset).
//  3. If N was uploaded by a person and any neighbour was uploaded by the
//     same person, only those neighbours count: two shoots on the same
//     afternoon by different people must not cross-match.
//  4. With t N's adjusted capture time, the "before" clip is the matched
//     neighbour with the latest adjusted capture time <= t and the "after"
//     clip the one with the earliest >= t (ties: lowest id).
//     a. If both exist and differ, and the speed needed to travel between
//     them in the time between them is at most MaxInterpolationSpeedKmh,
//     the proposal is the point interpolated linearly by time between
//     the two. The 2 km agreement is not checked and the other
//     neighbours are ignored.
//     b. Otherwise (one side only, or too fast): all remaining neighbours
//     must agree on a place, within 2 km of each other, pairwise. The
//     proposed point is the closest one in time, ties going to the
//     lowest id.
//  5. A (node, point) a person rejected is never proposed again. Nor is any
//     other point, unless a clip closer in time than the rejected ones gives
//     it, or the rejected evidence was corrected since: the location of one
//     of its clips, or a capture time (see rejectionHolds).
//
// Before scanning candidates, any pending (NEEDS_REVIEW, non-expired)
// proposal whose node now has a node_locations row, or a lineage parent as
// in rule 1, is expired (expired_at set). So is one whose clips are no
// longer within the window of its node because a capture time changed
// since, or no longer have a first-hand point; that node is a candidate
// again. A node with a pending proposal stays a candidate: when the rule now
// gives another point or other clips (a closer clip arrived, a clip's
// location was corrected), the proposal is replaced, and when it gives none
// (the clips disagree now), it is expired. CONFIRMED and REJECTED rows are
// never expired.
//
// The catalogue projects per-camera clock offsets onto both sides of the
// comparison before the suggestion pass uses the indexed corrected values.
//
// This step never writes node_locations. Only a person's confirm does
// that (SetUserLocationTx), which is why a proposal can sit in the queue
// without changing anything about the asset.

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/geo"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
)

const (
	// SuggestionWindow is how far apart two capture times may be and
	// still count as "shot alongside".
	SuggestionWindow = 30 * time.Minute

	// SuggestionSpreadKm is how far apart the matched clips may be and
	// still agree on a place.
	SuggestionSpreadKm = 2.0

	// MaxInterpolationSpeedKmh is the fastest the clips shot before and
	// after an asset may be apart, per hour between them, for the proposal
	// to be interpolated between them.
	MaxInterpolationSpeedKmh = 200.0

	// Suggestion modes recorded in the evidence.
	suggestionModeNearest      = "nearest"
	suggestionModeInterpolated = "interpolated"

	// suggestionBatch bounds the candidates one writer transaction
	// covers, like DefaultBatchSize for the location pass.
	suggestionBatch = 200
)

// suggestionEvidence is the JSON stored in node_location_suggestions.
// evidence_json: what the pass saw.
type suggestionEvidence struct {
	// WindowMinutes is the capture-time window that was searched.
	WindowMinutes int `json:"windowMinutes"`
	// NeighbourCount is how many clips were matched.
	NeighbourCount int `json:"neighbourCount"`
	// SpreadKm is the largest distance between two of them.
	SpreadKm float64 `json:"spreadKm"`
	// OffsetSeconds is the clock offset (in seconds) applied to the
	// candidate's capture time, when non-zero.
	OffsetSeconds int64 `json:"offsetSeconds,omitempty"`
	// BasisOffsetSeconds is the clock offset (in seconds) applied to the
	// basis neighbour's capture time, when non-zero.
	BasisOffsetSeconds int64 `json:"basisOffsetSeconds,omitempty"`
	// BasisAfterOffsetSeconds is the clock offset (in seconds) applied to
	// the clip shot after, for an interpolated proposal, when non-zero.
	BasisAfterOffsetSeconds int64 `json:"basisAfterOffsetSeconds,omitempty"`
	// Mode is "nearest" (the point of the closest clip in time) or
	// "interpolated" (a point between the clips shot before and after).
	Mode string `json:"mode"`
	// Fraction is how far from the before clip to the after clip the point
	// lies (0..1), for an interpolated proposal.
	Fraction float64 `json:"fraction,omitempty"`
	// SpeedKmh is the speed implied between the two clips, for an
	// interpolated proposal.
	SpeedKmh float64 `json:"speedKmh,omitempty"`
	// Before and After are the points of the two clips an interpolated
	// proposal lies between, so the review can draw them.
	Before *suggestionPoint `json:"before,omitempty"`
	After  *suggestionPoint `json:"after,omitempty"`
}

// suggestionPoint is a clip's point in a suggestion's evidence.
type suggestionPoint struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

// suggestionNeighbour is one matched clip.
type suggestionNeighbour struct {
	nodeID        int64
	lat, lon      float64
	capturedAt    int64
	offsetSeconds int64
	uploader      sql.NullInt64
}

// Stats fields for the suggestion pass are reported separately: a
// suggestion is a proposal, not a location, and must not be counted as a
// written location.

// SuggestionStats summarizes one suggestion pass.
type SuggestionStats struct {
	// Suggested is the number of proposals written.
	Suggested int
	// Expired is the number of pending proposals expired because their
	// asset now has a location or a parent to take it from, or their clips
	// no longer support it.
	Expired int
	// Candidates is the number of assets without a proposal examined.
	Candidates int
}

// LocatableExtensionsJSON is the exts argument of the location queries.
func LocatableExtensionsJSON() string {
	// json.Marshal cannot fail for a []string.
	raw, _ := json.Marshal(mediatype.LocatableExtensions())
	return string(raw)
}

// suggest proposes locations for the assets that have none, in node-id
// order, one writer transaction per batch. It is deterministic (node-id
// order, ties by lowest id) and idempotent: a pending proposal is only
// replaced when its point or clips differ, so a second pass writes nothing.
//
// It never writes node_locations, and does no filesystem I/O.
//
// The pass is bounded per Run (suggestBudget) and resumes where the
// previous one stopped, so a catalogue with many assets to examine is
// swept over several passes instead of being examined in full on every
// interval. A pass that reaches the end of the candidate set starts over
// at the first id, so every candidate is examined once per sweep.
func (w *Worker) suggest(ctx context.Context) (SuggestionStats, error) {
	var stats SuggestionStats
	if w.db == nil {
		return stats, fmt.Errorf("geotag: database not configured")
	}
	window := int64(SuggestionWindow / time.Second)
	extsJSON := LocatableExtensionsJSON()
	var located, outdated int64
	if err := w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		if located, err = q.ExpireLocatedPendingSuggestions(ctx, extsJSON); err != nil {
			return fmt.Errorf("expire located location suggestions: %w", err)
		}
		if outdated, err = q.ExpireOutdatedPendingSuggestions(ctx, window); err != nil {
			return fmt.Errorf("expire outdated location suggestions: %w", err)
		}
		return nil
	}); err != nil {
		return stats, err
	}
	stats.Expired = int(located + outdated)
	if w.rewindSuggest.Swap(false) {
		w.setSuggestResumePoint(0)
	}
	after := w.suggestResumePoint()
	budget := w.suggestBudget
	if budget <= 0 {
		budget = DefaultSuggestBudget
	}
	examined := 0
	for examined < budget {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		// The batch never reads past the budget, so a pass examines at
		// most `budget` candidates.
		lim := int64(suggestionBatch)
		if remaining := int64(budget - examined); remaining < lim {
			lim = remaining
		}
		var candidates []sqlcgen.ListLocationSuggestionCandidatesRow
		var neighbours []sqlcgen.ListLocationSuggestionNeighboursRow
		var rejections []sqlcgen.ListRejectedLocationSuggestionsRow
		var maxID int64
		err := w.db.ReadTx(ctx, func(q *sqlcgen.Queries) error {
			var err error
			candidates, err = q.ListLocationSuggestionCandidates(ctx, sqlcgen.ListLocationSuggestionCandidatesParams{
				AfterID:       after,
				Exts:          extsJSON,
				WindowSeconds: sql.NullInt64{Int64: window, Valid: true},
				Lim:           lim,
			})
			if err != nil {
				return fmt.Errorf("list location suggestion candidates: %w", err)
			}
			if len(candidates) == 0 {
				return nil
			}
			maxID = candidates[len(candidates)-1].NodeID
			neighbours, err = q.ListLocationSuggestionNeighbours(ctx, sqlcgen.ListLocationSuggestionNeighboursParams{
				AfterID:       after,
				MaxID:         maxID,
				Exts:          extsJSON,
				WindowSeconds: sql.NullInt64{Int64: window, Valid: true},
			})
			if err != nil {
				return fmt.Errorf("list location suggestion neighbours: %w", err)
			}
			rejections, err = q.ListRejectedLocationSuggestions(ctx, sqlcgen.ListRejectedLocationSuggestionsParams{
				AfterID: after, MaxID: maxID,
			})
			if err != nil {
				return fmt.Errorf("list rejected location suggestions: %w", err)
			}
			return nil
		})
		if err != nil {
			return stats, err
		}
		if len(candidates) == 0 {
			// The end of the candidate set: the next sweep starts over.
			w.setSuggestResumePoint(0)
			return stats, nil
		}
		examined += len(candidates)
		for _, c := range candidates {
			if c.PendingID == 0 {
				stats.Candidates++
			}
		}
		proposals, outdated := reconcileSuggestions(candidates,
			dropRejected(buildSuggestions(candidates, neighbours), rejections))
		if len(proposals)+len(outdated) > 0 {
			// The count is only added once the transaction committed: a
			// rolled-back batch wrote nothing.
			var written, expired int
			err = w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
				for _, id := range outdated {
					n, err := q.ExpirePendingSuggestion(ctx, id)
					if err != nil {
						return err
					}
					expired += int(n)
				}
				for _, p := range proposals {
					if p.replacesID != 0 {
						n, err := q.ExpirePendingSuggestion(ctx, p.replacesID)
						if err != nil {
							return err
						}
						if n == 0 {
							continue // decided since it was read
						}
						expired++
					}
					_, err := q.InsertLocationSuggestion(ctx, sqlcgen.InsertLocationSuggestionParams{
						NodeID: p.nodeID, Lat: p.lat, Lon: p.lon,
						BasisNodeID: p.basisNodeID, EvidenceJson: p.evidenceJSON,
						BasisAfterNodeID: p.basisAfterNodeID,
					})
					if err != nil {
						// No row comes back when the statement declines
						// to write one: the partial unique index refuses
						// a second pending proposal for the same asset,
						// and the statement refuses a point a person
						// rejected. Neither is a failure.
						if errors.Is(err, sql.ErrNoRows) {
							continue
						}
						return err
					}
					written++
				}
				return nil
			})
			if err != nil {
				return stats, fmt.Errorf("insert location suggestions: %w", err)
			}
			stats.Suggested += written
			stats.Expired += expired
		}
		after = maxID
		if len(candidates) < int(lim) {
			// The end of the candidate set: the next sweep starts over.
			w.setSuggestResumePoint(0)
			return stats, nil
		}
	}
	// The budget ran out before the end of the candidate set: the next
	// pass resumes here, so the sweep covers the whole set over several
	// passes.
	w.setSuggestResumePoint(after)
	return stats, nil
}

// RewindSuggestions asks the next pass to revisit candidates under the
// projected capture times, even if an earlier pass swept past them.
func (w *Worker) RewindSuggestions() {
	w.rewindSuggest.Store(true)
	w.Kick()
}

// suggestResumePoint is the node id the next suggestion pass resumes
// after, so a budgeted pass sweeps the candidate set over several passes
// instead of restarting at the first id every time.
func (w *Worker) suggestResumePoint() int64 {
	w.suggestMu.Lock()
	defer w.suggestMu.Unlock()
	return w.suggestCursor
}

// setSuggestResumePoint records where the next suggestion pass resumes.
func (w *Worker) setSuggestResumePoint(nodeID int64) {
	w.suggestMu.Lock()
	defer w.suggestMu.Unlock()
	w.suggestCursor = nodeID
}

// suggestionProposal is one proposal, ready to be written.
type suggestionProposal struct {
	nodeID      int64
	lat, lon    float64
	basisNodeID int64
	// basisAfterNodeID is set for an interpolated proposal.
	basisAfterNodeID sql.NullInt64
	evidenceJSON     string
	// replacesID is the pending proposal this one replaces, 0 for none.
	replacesID int64
	// gapSeconds is the time to the closest clip the point comes from.
	gapSeconds int64
}

// reconcileSuggestions compares what the rule gives now with the proposals
// already pending: it drops the unchanged ones, marks the others as
// replacements, and lists the pending proposals the rule no longer gives.
// Only the point and the clips count, so a changed neighbour count alone does
// not swap a proposal out under its reviewer.
func reconcileSuggestions(
	candidates []sqlcgen.ListLocationSuggestionCandidatesRow,
	proposals []suggestionProposal,
) (write []suggestionProposal, outdated []int64) {
	byNode := make(map[int64]suggestionProposal, len(proposals))
	for _, p := range proposals {
		byNode[p.nodeID] = p
	}
	for _, c := range candidates {
		p, ok := byNode[c.NodeID]
		switch {
		case !ok && c.PendingID != 0:
			outdated = append(outdated, c.PendingID)
		case !ok:
		case c.PendingID != 0 && p.lat == c.PendingLat && p.lon == c.PendingLon &&
			p.basisNodeID == c.PendingBasisNodeID && p.basisAfterNodeID.Int64 == c.PendingBasisAfterNodeID:
		default:
			p.replacesID = c.PendingID
			write = append(write, p)
		}
	}
	return write, outdated
}

// buildSuggestions applies the rule to one batch. It is pure: the same
// rows always yield the same proposals.
func buildSuggestions(
	candidates []sqlcgen.ListLocationSuggestionCandidatesRow,
	neighbours []sqlcgen.ListLocationSuggestionNeighboursRow,
) []suggestionProposal {
	byCandidate := map[int64][]suggestionNeighbour{}
	for _, row := range neighbours {
		if !row.NeighbourCapturedAt.Valid {
			continue
		}
		byCandidate[row.CandidateID] = append(byCandidate[row.CandidateID], suggestionNeighbour{
			nodeID:        row.NeighbourID,
			lat:           row.Lat,
			lon:           row.Lon,
			capturedAt:    row.NeighbourCapturedAt.Int64,
			offsetSeconds: row.NeighbourOffsetSeconds,
			uploader:      row.NeighbourUploader,
		})
	}
	var proposals []suggestionProposal
	for _, candidate := range candidates {
		if !candidate.CapturedAtCorrectedUnix.Valid {
			continue
		}
		matched := byCandidate[candidate.NodeID]
		if len(matched) == 0 {
			continue
		}
		// The same uploader wins over everyone else, so two shoots on
		// the same afternoon by different people do not cross-match.
		if candidate.UploadedByUserID.Valid {
			var sameUploader []suggestionNeighbour
			for _, n := range matched {
				if n.uploader.Valid && n.uploader.Int64 == candidate.UploadedByUserID.Int64 {
					sameUploader = append(sameUploader, n)
				}
			}
			if len(sameUploader) > 0 {
				matched = sameUploader
			}
		}
		if p, ok := interpolateSuggestion(candidate, matched); ok {
			proposals = append(proposals, p)
			continue
		}
		// All of them must agree on a place.
		spread, ok := agreementKm(matched)
		if !ok {
			continue
		}
		// The point of the clip closest in time (with offsets applied); ties
		// go to the lowest id, which the sorted-by-id order below settles.
		candAdjusted := candidate.CapturedAtCorrectedUnix.Int64
		basis := matched[0]
		bestDelta := deltaSeconds(basis.capturedAt, candAdjusted)
		for _, n := range matched[1:] {
			if d := deltaSeconds(n.capturedAt, candAdjusted); d < bestDelta {
				basis = n
				bestDelta = d
			}
		}
		evidence, err := json.Marshal(suggestionEvidence{
			WindowMinutes:      int(SuggestionWindow / time.Minute),
			NeighbourCount:     len(matched),
			SpreadKm:           math.Round(spread*1000) / 1000,
			OffsetSeconds:      candidate.OffsetSeconds,
			BasisOffsetSeconds: basis.offsetSeconds,
			Mode:               suggestionModeNearest,
		})
		if err != nil {
			continue
		}
		proposals = append(proposals, suggestionProposal{
			nodeID:       candidate.NodeID,
			lat:          basis.lat,
			lon:          basis.lon,
			basisNodeID:  basis.nodeID,
			evidenceJSON: string(evidence),
			gapSeconds:   bestDelta,
		})
	}
	return proposals
}

// agreementKm reports the largest distance between two of the matched
// clips, and whether they agree at all: every pair must be within
// SuggestionSpreadKm.
//
// It runs on every pass for every asset awaiting review, so a burst of
// hundreds of clips must not cost a comparison of every pair. Two clips are
// never further apart than their distances to a common pivot added up, so
// with the clips sorted by that distance, the pairs left once the sum is no
// more than the spread found so far cannot raise it.
func agreementKm(matched []suggestionNeighbour) (float64, bool) {
	if len(matched) < 2 {
		return 0, true
	}
	// Any pivot is correct; the middle of the clips prunes best.
	var pivotLat, pivotLon float64
	for _, n := range matched {
		pivotLat += n.lat / float64(len(matched))
		pivotLon += n.lon / float64(len(matched))
	}
	type point struct{ lat, lon, toPivot float64 }
	points := make([]point, len(matched))
	for i, n := range matched {
		points[i] = point{n.lat, n.lon, geo.DistanceKm(pivotLat, pivotLon, n.lat, n.lon)}
	}
	slices.SortFunc(points, func(a, b point) int { return cmp.Compare(b.toPivot, a.toPivot) })
	// A millimetre absorbs rounding, so clips at one point need no pairs.
	const roundingKm = 1e-6
	spread := 0.0
	for i, a := range points {
		if 2*a.toPivot <= spread+roundingKm {
			break
		}
		for _, b := range points[i+1:] {
			if a.toPivot+b.toPivot <= spread+roundingKm {
				break
			}
			spread = max(spread, geo.DistanceKm(a.lat, a.lon, b.lat, b.lon))
			if spread > SuggestionSpreadKm {
				return spread, false
			}
		}
	}
	return spread, true
}

// deltaSeconds is the capture-time distance between two moments.
func deltaSeconds(a, b int64) int64 {
	if a >= b {
		return a - b
	}
	return b - a
}

// interpolateSuggestion proposes a point between the clip shot before the
// candidate and the one shot after it, by time. It reports false when
// there is no such pair (one side only, or a single clip at exactly the
// candidate's moment) or the clips are too far apart for the time between
// them (above MaxInterpolationSpeedKmh), so the nearest-clip rule applies.
func interpolateSuggestion(candidate sqlcgen.ListLocationSuggestionCandidatesRow, matched []suggestionNeighbour) (suggestionProposal, bool) {
	t := candidate.CapturedAtCorrectedUnix.Int64
	var before, after *suggestionNeighbour
	for i := range matched {
		n := &matched[i]
		if n.capturedAt <= t && (before == nil || n.capturedAt > before.capturedAt ||
			(n.capturedAt == before.capturedAt && n.nodeID < before.nodeID)) {
			before = n
		}
		if n.capturedAt >= t && (after == nil || n.capturedAt < after.capturedAt ||
			(n.capturedAt == after.capturedAt && n.nodeID < after.nodeID)) {
			after = n
		}
	}
	if before == nil || after == nil || before.nodeID == after.nodeID {
		return suggestionProposal{}, false
	}
	gap := after.capturedAt - before.capturedAt
	if gap <= 0 {
		return suggestionProposal{}, false
	}
	dist := geo.DistanceKm(before.lat, before.lon, after.lat, after.lon)
	speed := dist / (float64(gap) / 3600)
	if speed > MaxInterpolationSpeedKmh {
		return suggestionProposal{}, false
	}
	f := float64(t-before.capturedAt) / float64(gap)
	// The shorter way round the antimeridian.
	dLon := after.lon - before.lon
	if dLon > 180 {
		dLon -= 360
	} else if dLon < -180 {
		dLon += 360
	}
	lat := before.lat + f*(after.lat-before.lat)
	lon := before.lon + f*dLon
	if lon > 180 {
		lon -= 360
	} else if lon < -180 {
		lon += 360
	}
	evidence, err := json.Marshal(suggestionEvidence{
		WindowMinutes:           int(SuggestionWindow / time.Minute),
		NeighbourCount:          len(matched),
		SpreadKm:                math.Round(dist*1000) / 1000,
		OffsetSeconds:           candidate.OffsetSeconds,
		BasisOffsetSeconds:      before.offsetSeconds,
		BasisAfterOffsetSeconds: after.offsetSeconds,
		Mode:                    suggestionModeInterpolated,
		Fraction:                math.Round(f*10000) / 10000,
		SpeedKmh:                math.Round(speed*10) / 10,
		Before:                  &suggestionPoint{Lat: before.lat, Lon: before.lon},
		After:                   &suggestionPoint{Lat: after.lat, Lon: after.lon},
	})
	if err != nil {
		return suggestionProposal{}, false
	}
	return suggestionProposal{
		nodeID:           candidate.NodeID,
		lat:              lat,
		lon:              lon,
		basisNodeID:      before.nodeID,
		basisAfterNodeID: sql.NullInt64{Int64: after.nodeID, Valid: true},
		evidenceJSON:     string(evidence),
		gapSeconds:       min(t-before.capturedAt, after.capturedAt-t),
	}, true
}
