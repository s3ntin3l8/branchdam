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
//  1. A live node N with no node_locations row, a captured_at_unix and no
//     own GPS fix is a candidate -- but only while some clip shot alongside
//     it carries a point of its own. An asset whose neighbours never
//     arrive leaves the candidate set instead of being examined on every
//     pass forever.
//  2. The neighbours are the located live nodes whose own point is
//     first-hand (source exif, dji_srt or user -- never lineage, whose
//     point belongs to a parent) and whose capture time (plus any
//     configured per-camera clock offset) is within 30 minutes of N's
//     (plus N's own offset).
//  3. If N was uploaded by a person and any neighbour was uploaded by the
//     same person, only those neighbours count: two shoots on the same
//     afternoon by different people must not cross-match.
//  4. All remaining neighbours must agree on a place: within 2 km of each
//     other, pairwise. The proposed point is the closest one in time,
//     ties going to the lowest id.
//  5. A (node, point) a person rejected is never proposed again.
//
// Per-camera clock offsets (cameraClockOffsets, keyed by camera_serial
// falling back to camera_model) are synced into camera_clock_offsets
// before the pass and applied to both sides of the window comparison so
// a camera whose clock has no timezone still matches phone clips and
// still matches its own clips symmetrically.
//
// This step never writes node_locations. Only a person's confirm does
// that (SetUserLocationTx), which is why a proposal can sit in the queue
// without changing anything about the asset.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/geo"
)

const (
	// SuggestionWindow is how far apart two capture times may be and
	// still count as "shot alongside".
	SuggestionWindow = 30 * time.Minute

	// SuggestionSpreadKm is how far apart the matched clips may be and
	// still agree on a place.
	SuggestionSpreadKm = 2.0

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
	// Candidates is the number of assets examined.
	Candidates int
}

// suggest proposes locations for the assets that have none, in node-id
// order, one writer transaction per batch. It is deterministic (node-id
// order, ties by lowest id) and idempotent: an asset with a pending
// proposal is not a candidate, so a second pass writes nothing.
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
	maxOffset, err := w.syncCameraClockOffsets(ctx)
	if err != nil {
		return stats, err
	}
	window := int64(SuggestionWindow / time.Second)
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
		candidates, err := w.db.Reader.ListLocationSuggestionCandidates(ctx, sqlcgen.ListLocationSuggestionCandidatesParams{
			AfterID:          after,
			WindowSeconds:    sql.NullInt64{Int64: window, Valid: true},
			MaxOffsetSeconds: sql.NullInt64{Int64: maxOffset, Valid: true},
			Lim:              lim,
		})
		if err != nil {
			return stats, fmt.Errorf("list location suggestion candidates: %w", err)
		}
		if len(candidates) == 0 {
			// The end of the candidate set: the next sweep starts over.
			w.setSuggestResumePoint(0)
			return stats, nil
		}
		examined += len(candidates)
		stats.Candidates += len(candidates)
		maxID := candidates[len(candidates)-1].NodeID
		neighbours, err := w.db.Reader.ListLocationSuggestionNeighbours(ctx, sqlcgen.ListLocationSuggestionNeighboursParams{
			WindowSeconds:    sql.NullInt64{Int64: window, Valid: true},
			MaxOffsetSeconds: sql.NullInt64{Int64: maxOffset, Valid: true},
			AfterID:          after,
			MaxID:            maxID,
		})
		if err != nil {
			return stats, fmt.Errorf("list location suggestion neighbours: %w", err)
		}
		proposals := buildSuggestions(candidates, neighbours)
		if len(proposals) > 0 {
			// The count is only added once the transaction committed: a
			// rolled-back batch wrote nothing.
			var written int
			err = w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
				for _, p := range proposals {
					_, err := q.InsertLocationSuggestion(ctx, sqlcgen.InsertLocationSuggestionParams{
						NodeID: p.nodeID, Lat: p.lat, Lon: p.lon,
						BasisNodeID: p.basisNodeID, EvidenceJson: p.evidenceJSON,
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

// syncCameraClockOffsets reconciles camera_clock_offsets with the worker's
// live offset list, writing only when the set actually changed. When it
// changes, the suggestion cursor resets to 0 so candidates skipped under the
// previous offsets are reconsidered on this pass. It returns the largest
// absolute offset in seconds (0 when empty) so the SQL queries can keep a
// bounded index range scan on captured_at_unix.
func (w *Worker) syncCameraClockOffsets(ctx context.Context) (int64, error) {
	var desired []config.CameraClockOffset
	if w.cameraOffsets != nil {
		desired = w.cameraOffsets()
	}
	want := make(map[string]int64, len(desired))
	var maxOffset int64
	for _, entry := range desired {
		cam := strings.TrimSpace(entry.Camera)
		if cam == "" {
			continue
		}
		off := int64(entry.OffsetSeconds)
		if off > config.MaxCameraClockOffsetSeconds {
			slog.Warn("geotag: clamping camera clock offset above maximum",
				"camera", cam, "offsetSeconds", off, "max", config.MaxCameraClockOffsetSeconds)
			off = config.MaxCameraClockOffsetSeconds
		} else if off < -config.MaxCameraClockOffsetSeconds {
			slog.Warn("geotag: clamping camera clock offset below minimum",
				"camera", cam, "offsetSeconds", off, "min", -config.MaxCameraClockOffsetSeconds)
			off = -config.MaxCameraClockOffsetSeconds
		}
		want[cam] = off
		abs := off
		if abs < 0 {
			abs = -abs
		}
		if abs > maxOffset {
			maxOffset = abs
		}
	}
	existing, err := w.db.Reader.ListCameraClockOffsets(ctx)
	if err != nil {
		return 0, fmt.Errorf("list camera clock offsets: %w", err)
	}
	if offsetsEqual(existing, want) {
		return maxOffset, nil
	}
	if err := w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		if err := q.ClearCameraClockOffsets(ctx); err != nil {
			return err
		}
		keys := make([]string, 0, len(want))
		for k := range want {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			if err := q.UpsertCameraClockOffset(ctx, sqlcgen.UpsertCameraClockOffsetParams{
				Camera:        k,
				OffsetSeconds: want[k],
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return 0, fmt.Errorf("sync camera clock offsets: %w", err)
	}
	w.setSuggestResumePoint(0)
	return maxOffset, nil
}

func offsetsEqual(existing []sqlcgen.CameraClockOffset, want map[string]int64) bool {
	if len(existing) != len(want) {
		return false
	}
	for _, row := range existing {
		v, ok := want[row.Camera]
		if !ok || v != row.OffsetSeconds {
			return false
		}
	}
	return true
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
	nodeID       int64
	lat, lon     float64
	basisNodeID  int64
	evidenceJSON string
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
		if !candidate.CapturedAtUnix.Valid {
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
		// All of them must agree on a place.
		spread, ok := agreementKm(matched)
		if !ok {
			continue
		}
		// The point of the clip closest in time (with offsets applied); ties
		// go to the lowest id, which the sorted-by-id order below settles.
		candAdjusted := candidate.CapturedAtUnix.Int64 + candidate.OffsetSeconds
		basis := matched[0]
		bestDelta := deltaSeconds(basis.capturedAt+basis.offsetSeconds, candAdjusted)
		for _, n := range matched[1:] {
			if d := deltaSeconds(n.capturedAt+n.offsetSeconds, candAdjusted); d < bestDelta {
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
		})
	}
	return proposals
}

// agreementKm reports the largest distance between two of the matched
// clips, and whether they agree at all: every pair must be within
// SuggestionSpreadKm.
func agreementKm(matched []suggestionNeighbour) (float64, bool) {
	spread := 0.0
	for i := 0; i < len(matched); i++ {
		for j := i + 1; j < len(matched); j++ {
			d := geo.DistanceKm(matched[i].lat, matched[i].lon, matched[j].lat, matched[j].lon)
			if d > spread {
				spread = d
			}
			if d > SuggestionSpreadKm {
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
