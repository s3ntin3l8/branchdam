package geotag

import (
	"database/sql"
	"encoding/json"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/geo"
)

// samePointKm is how far apart two readings of one location may be: rounding,
// not a correction.
const samePointKm = 0.001

// sameGapSeconds is how far apart two readings of one capture gap may be: a
// re-read that rounds a fraction of a second the other way.
const sameGapSeconds = 2

// dropRejected leaves out the proposals a person's earlier rejection of the
// same asset still answers. It reads the pass's snapshot: a rejection made
// while the pass runs only counts from the next pass on, which withdraws a
// proposal written in between.
func dropRejected(proposals []suggestionProposal, rejections []sqlcgen.ListRejectedLocationSuggestionsRow) []suggestionProposal {
	byNode := map[int64][]sqlcgen.ListRejectedLocationSuggestionsRow{}
	for _, r := range rejections {
		byNode[r.NodeID] = append(byNode[r.NodeID], r)
	}
	kept := proposals[:0]
	for _, p := range proposals {
		held := false
		for _, r := range byNode[p.nodeID] {
			held = held || rejectionHolds(r, p)
		}
		if !held {
			kept = append(kept, p)
		}
	}
	return kept
}

// rejectionHolds reports whether a rejected proposal rules p out. A rejection
// says that its evidence is wrong, not that its area is: it ends once that
// evidence was corrected, and never rules out a clip closer in time. (The
// rejected point itself stays blocked by InsertLocationSuggestion.)
func rejectionHolds(r sqlcgen.ListRejectedLocationSuggestionsRow, p suggestionProposal) bool {
	var ev struct {
		Before           *suggestionPoint `json:"before"`
		After            *suggestionPoint `json:"after"`
		RejectedGap      *int64           `json:"rejectedGapSeconds"`
		RejectedAfterGap *int64           `json:"rejectedAfterGapSeconds"`
	}
	// Unreadable evidence only loses the corrections it would show.
	_ = json.Unmarshal([]byte(r.EvidenceJson), &ev)

	basisPoint := ev.Before
	if !r.BasisAfterNodeID.Valid {
		basisPoint = &suggestionPoint{Lat: r.Lat, Lon: r.Lon}
	}
	gap, ok := rejectedGap(ev.RejectedGap, r.NodeCapturedAt, r.BasisCapturedAt)
	if !ok || pointMoved(basisPoint, r.BasisLat, r.BasisLon) {
		return false
	}
	if r.BasisAfterNodeID.Valid {
		afterGap, ok := rejectedGap(ev.RejectedAfterGap, r.NodeCapturedAt, r.AfterCapturedAt)
		if !ok || pointMoved(ev.After, r.AfterLat, r.AfterLon) {
			return false
		}
		gap = min(gap, afterGap)
	}
	return p.gapSeconds >= gap
}

// rejectedGap is the time between the asset and a rejected clip. It reports
// false when that is not what it was at the rejection, i.e. a capture time was
// corrected.
func rejectedGap(atRejection *int64, node, clip sql.NullInt64) (int64, bool) {
	if !node.Valid || !clip.Valid {
		return 0, false
	}
	now := node.Int64 - clip.Int64
	if atRejection != nil && deltaSeconds(*atRejection, now) > sameGapSeconds {
		return 0, false
	}
	return deltaSeconds(now, 0), true
}

// pointMoved reports whether a clip is no longer where the rejected proposal
// had it. A nil point was not recorded and shows nothing. Neither does a clip
// without a location: a new version of its file has none until the location
// pass reads it, and loses one that was set by hand.
func pointMoved(was *suggestionPoint, lat, lon sql.NullFloat64) bool {
	return was != nil && lat.Valid && lon.Valid && geo.DistanceKm(was.Lat, was.Lon, lat.Float64, lon.Float64) > samePointKm
}
