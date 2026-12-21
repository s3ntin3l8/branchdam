package captureoffset

import (
	"context"
	"database/sql"
	"errors"
	"strconv"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/geo"
)

// Capture time source and zone source values as stored in node_metadata. They
// mirror probe.CaptureSource* and pipeline.CaptureTZDefault, which this package
// cannot import (pipeline imports it).
const (
	sourceExifLocal  = "exif_local"
	sourceExifOffset = "exif_offset"
	sourceKeys       = "keys"
	zoneSourceDef    = "default"
)

// Load reads what the order needs for one node. The neighbours (a second read)
// are included only when withNeighbours is set. The row is returned too, for
// the stored offset and whether the node has a first-hand position.
func Load(ctx context.Context, q *sqlcgen.Queries, id int64, withNeighbours bool) (Input, sqlcgen.GetCaptureOffsetInputsRow, error) {
	row, err := q.GetCaptureOffsetInputs(ctx, id)
	if err != nil {
		return Input{}, row, err
	}
	in := Input{
		ClockOffsetApplies: row.CaptureClockOffsetSeconds != 0,
		HasUploader:        row.UploadedByUserID.Valid,
	}
	if !row.CapturedAtCorrectedUnix.Valid {
		return in, row, nil
	}
	in.Unix = row.CapturedAtCorrectedUnix.Int64
	if row.HasOwn && geo.Valid(row.OwnLat, row.OwnLon) {
		lat, lon := row.OwnLat, row.OwnLon
		in.Lat, in.Lon = &lat, &lon
	}
	// The default zone, UTC when none is configured, is a fallback and no
	// evidence about where the shot was taken.
	if row.CaptureTimeSource == sourceExifLocal && row.CaptureTz != "" && (row.CaptureTzSource != zoneSourceDef || row.CaptureTz != "UTC") {
		in.RecordedZone = row.CaptureTz
	}
	if row.CaptureTimeSource == sourceExifOffset || row.CaptureTimeSource == sourceKeys {
		if m, err := strconv.Atoi(row.FileOffsetMin); err == nil {
			in.FileOffsetMin = &m
		}
	}
	if withNeighbours {
		rows, err := q.ListCaptureOffsetNeighbours(ctx, sqlcgen.ListCaptureOffsetNeighboursParams{
			Instant:  in.Unix,
			Window:   int64(NeighbourWindow.Seconds()),
			SelfID:   id,
			Uploader: row.UploadedByUserID,
			MaxRows:  MaxNeighbours + 1,
		})
		if err != nil {
			return in, row, err
		}
		// One row past the bound says the read was cut short.
		if len(rows) > MaxNeighbours {
			in.Truncated = true
			in.TruncatedSame = rows[MaxNeighbours].SameUploader == 1
			rows = rows[:MaxNeighbours]
		}
		for _, n := range rows {
			in.Neighbours = append(in.Neighbours, Neighbour{
				Lat:          n.Lat,
				Lon:          n.Lon,
				EarliestUnix: n.MinCapturedAt,
				LatestUnix:   n.MaxCapturedAt,
				Count:        int(n.FileCount),
				SameUploader: n.SameUploader == 1,
			})
		}
	}
	return in, row, nil
}

// ApplyOwn resolves a node from its own data only (no neighbours) and stores
// the result, for the ingest path inside the writer transaction. It reports
// whether the node's own data gave an offset and whether the stored column
// changed. A node whose own data says nothing keeps what it has: the
// background pass owns the neighbour step. A node with a first-hand position
// that just changed also queues the position-less dated nodes around it, and
// a node still without an offset queues itself.
func ApplyOwn(ctx context.Context, q *sqlcgen.Queries, id int64) (resolved, changed bool, err error) {
	in, row, err := Load(ctx, q, id, false)
	if err != nil {
		return false, false, err
	}
	if !row.CapturedAtCorrectedUnix.Valid {
		// No instant, no local time: drop an offset an earlier time had.
		if row.CaptureUtcOffsetMin.Valid {
			return false, true, q.SetNodeCaptureUTCOffset(ctx, sqlcgen.SetNodeCaptureUTCOffsetParams{ID: id})
		}
		return false, false, nil
	}
	off, ok := ResolveOwn(in)
	if !ok {
		return false, false, q.QueueCaptureOffset(ctx, id)
	}
	want := sql.NullInt64{Int64: int64(off), Valid: true}
	changed = row.CaptureUtcOffsetMin != want
	if changed {
		if err := q.SetNodeCaptureUTCOffset(ctx, sqlcgen.SetNodeCaptureUTCOffsetParams{ID: id, CaptureUtcOffsetMin: want}); err != nil {
			return true, false, err
		}
	}
	// A node with a first-hand position may be new to its neighbours even when
	// its own offset did not change (it held a borrowed one that agrees), so
	// they are queued whenever ingest touches it. The pass queues nothing.
	if row.HasOwn {
		if err := QueueNeighbours(ctx, q, id, in.Unix); err != nil {
			return true, changed, err
		}
	}
	return true, changed, nil
}

// QueueNeighbours queues the dated nodes without a position of their own
// within the neighbour window of instant. It writes only queue rows.
func QueueNeighbours(ctx context.Context, q *sqlcgen.Queries, id, instant int64) error {
	return q.QueueCaptureOffsetNeighbours(ctx, sqlcgen.QueueCaptureOffsetNeighboursParams{
		Instant: instant, Window: int64(NeighbourWindow.Seconds()), SelfID: id,
	})
}

// Enqueue queues a node whose inputs changed (a location added or removed, a
// clock offset or zone changed) and, when it has a first-hand position, the
// nodes around it, which may take their offset from it.
func Enqueue(ctx context.Context, q *sqlcgen.Queries, id int64) error {
	if err := q.QueueCaptureOffset(ctx, id); err != nil {
		return err
	}
	_, row, err := Load(ctx, q, id, false)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if row.HasOwn && row.CapturedAtCorrectedUnix.Valid {
		return QueueNeighbours(ctx, q, id, row.CapturedAtCorrectedUnix.Int64)
	}
	return nil
}
