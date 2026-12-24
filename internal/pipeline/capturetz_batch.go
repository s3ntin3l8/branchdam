package pipeline

import (
	"cmp"
	"context"
	"database/sql"
	"slices"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// ZoneWindow names one candidate of a batched neighbour read.
type ZoneWindow struct {
	// Wall is the candidate's zone-less wall time.
	Wall time.Time
	// ExcludeID is the candidate itself (0 for a file not yet stored).
	ExcludeID int64
}

// LoadZoneNeighboursBatch is LoadZoneNeighbours for many candidates at once:
// overlapping query windows are read once. The result has the same neighbours
// per candidate, in the order of windows, but sorted by capture instant
// rather than id (the neighbour rule does not depend on the order). The
// slices share memory and must not be modified.
func LoadZoneNeighboursBatch(ctx context.Context, q ZoneNeighbourLister, windows []ZoneWindow) ([][]ZoneNeighbour, error) {
	from := func(i int) int64 { return windows[i].Wall.Add(-NeighbourQueryMargin).Unix() }
	to := func(i int) int64 { return windows[i].Wall.Add(NeighbourQueryMargin).Unix() }

	order := make([]int, len(windows))
	for i := range order {
		order[i] = i
	}
	slices.SortFunc(order, func(a, b int) int { return cmp.Compare(from(a), from(b)) })

	out := make([][]ZoneNeighbour, len(windows))
	for start := 0; start < len(order); {
		lo, hi := from(order[start]), to(order[start])
		end := start + 1
		for ; end < len(order) && from(order[end]) <= hi; end++ {
			hi = max(hi, to(order[end]))
		}
		rows, err := q.ListCaptureZoneNeighbours(ctx, sqlcgen.ListCaptureZoneNeighboursParams{
			FromUnix: sql.NullInt64{Int64: lo, Valid: true},
			ToUnix:   sql.NullInt64{Int64: hi, Valid: true},
		})
		if err != nil {
			return nil, err
		}
		ns := zoneNeighbours(rows)
		slices.SortStableFunc(ns, func(a, b ZoneNeighbour) int { return a.Instant.Compare(b.Instant) })
		atOrAfter := func(unix int64) int {
			n, _ := slices.BinarySearchFunc(ns, unix, func(z ZoneNeighbour, t int64) int {
				if z.Instant.Unix() < t {
					return -1
				}
				return 1
			})
			return n
		}
		for _, i := range order[start:end] {
			first, last := atOrAfter(from(i)), atOrAfter(to(i)+1)
			sub := ns[first:last:last]
			self := func(z ZoneNeighbour) bool { return z.ID == windows[i].ExcludeID }
			if slices.ContainsFunc(sub, self) {
				sub = slices.DeleteFunc(slices.Clone(sub), self)
			}
			out[i] = sub
		}
		start = end
	}
	return out, nil
}
