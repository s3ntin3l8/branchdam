package geotag

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/captureoffset"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/geo"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
)

type zoneChange struct {
	row     sqlcgen.ListDefaultCaptureTZCandidatesRow
	newUnix int64
	zone    string
	source  string
}

// defaultZoneMarginSeconds widens the EXISTS neighbour check enough to cover
// any valid applied_tz offset (up to UTC+/-14) plus pipeline.NeighbourQueryMargin.
const defaultZoneMarginSeconds = int64((pipeline.NeighbourQueryMargin + 14*time.Hour) / time.Second)

func (w *Worker) zoneResumePoint() int64 {
	w.zoneMu.Lock()
	defer w.zoneMu.Unlock()
	return w.zoneCursor
}

func (w *Worker) setZoneResumePoint(nodeID int64) {
	w.zoneMu.Lock()
	defer w.zoneMu.Unlock()
	w.zoneCursor = nodeID
}

// resolveDefaultZones re-checks live exif_local nodes whose capture zone fell
// back to the default, now that the location pass may have written first-hand
// geotagged neighbours. It reads only the database (no file I/O, no DJI .srt
// re-read) and runs synchronously before suggest() so any node whose instant
// moves is immediately revisited under its corrected time.
//
// Each Run is bounded by zoneBudget and resumes from zoneCursor so a large
// library spreads the work across passes without starving suggest().
func (w *Worker) resolveDefaultZones(ctx context.Context) (int, error) {
	if w.captureZones == nil {
		return 0, nil
	}
	zs := w.captureZones()
	budget := w.zoneBudget
	if budget <= 0 {
		budget = DefaultZoneBudget
	}
	after := w.zoneResumePoint()
	examined := 0
	var changed int
	for examined < budget {
		if err := ctx.Err(); err != nil {
			return changed, err
		}
		lim := w.batchSize
		if lim <= 0 {
			lim = DefaultBatchSize
		}
		if remaining := budget - examined; remaining < lim {
			lim = remaining
		}
		rows, err := w.db.Reader.ListDefaultCaptureTZCandidates(ctx, sqlcgen.ListDefaultCaptureTZCandidatesParams{
			AfterID:       after,
			MarginSeconds: sql.NullInt64{Int64: defaultZoneMarginSeconds, Valid: true},
			PageSize:      int64(lim),
		})
		if err != nil {
			return changed, fmt.Errorf("list default capture tz candidates: %w", err)
		}
		if len(rows) == 0 {
			w.setZoneResumePoint(0)
			return changed, nil
		}
		after = rows[len(rows)-1].ID
		examined += len(rows)

		var updates []zoneChange
		for _, row := range rows {
			if !row.CapturedAtUnix.Valid {
				continue
			}
			// Leave nodes with valid own EXIF GPS to the full backfill pass.
			if row.OwnLat != "" && row.OwnLon != "" {
				lat, latErr := strconv.ParseFloat(row.OwnLat, 64)
				lon, lonErr := strconv.ParseFloat(row.OwnLon, 64)
				if latErr == nil && lonErr == nil && geo.Valid(lat, lon) {
					continue
				}
			}
			stored := time.Unix(row.CapturedAtUnix.Int64, 0).UTC()
			wall := stored
			if row.AppliedTz != "" {
				wall = pipeline.InstantToWall(stored, row.AppliedTz)
			}
			ns, err := pipeline.LoadZoneNeighbours(ctx, w.db.Reader, wall, row.ID)
			if err != nil {
				return changed, fmt.Errorf("load zone neighbours for node %d: %w", row.ID, err)
			}
			in := pipeline.ZoneInput{
				CameraSerial:   row.CameraSerial.String,
				CameraModel:    row.CameraModel.String,
				CameraModelRaw: row.CameraModelRaw,
				Wall:           wall,
				Uploader:       row.UploadedByUserID.Int64,
				Neighbours:     ns,
			}
			zone, source := pipeline.ChooseCaptureZone(zs, in)
			if source != pipeline.CaptureTZNeighbours {
				continue
			}
			updates = append(updates, zoneChange{
				row:     row,
				newUnix: pipeline.WallToInstant(wall, zone).Unix(),
				zone:    zone,
				source:  source,
			})
		}

		if len(updates) > 0 {
			var n int
			var moved []string
			err = w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
				for _, u := range updates {
					cur, err := q.GetNodeCapturedAt(ctx, u.row.ID)
					if err != nil {
						return fmt.Errorf("re-read node %d: %w", u.row.ID, err)
					}
					if !cur.Valid || cur.Int64 != u.row.CapturedAtUnix.Int64 {
						continue
					}
					if u.newUnix != cur.Int64 {
						if err := q.SetNodeCapturedAt(ctx, sqlcgen.SetNodeCapturedAtParams{
							ID:             u.row.ID,
							CapturedAtUnix: sql.NullInt64{Int64: u.newUnix, Valid: true},
						}); err != nil {
							return fmt.Errorf("set capture time of node %d: %w", u.row.ID, err)
						}
						if err := q.ExpirePendingSuggestionForNode(ctx, u.row.ID); err != nil {
							return fmt.Errorf("expire pending suggestion of node %d: %w", u.row.ID, err)
						}
						moved = append(moved, u.row.FilePath)
					}
					for key, val := range map[string]string{
						pipeline.CaptureTZMetadataKey:       u.zone,
						pipeline.CaptureTZSourceMetadataKey: u.source,
					} {
						if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
							NodeID: u.row.ID, Source: "internal", Key: key, Value: val,
						}); err != nil {
							return fmt.Errorf("record zone of node %d: %w", u.row.ID, err)
						}
					}
					if err := captureoffset.Enqueue(ctx, q, u.row.ID); err != nil {
						return fmt.Errorf("queue capture offset of node %d: %w", u.row.ID, err)
					}
					n++
				}
				return nil
			})
			if err != nil {
				return changed, err
			}
			changed += n
			if w.zoneReresolve != nil {
				for _, path := range moved {
					w.zoneReresolve(ctx, path)
				}
			}
		}
		if len(rows) < lim {
			w.setZoneResumePoint(0)
			return changed, nil
		}
	}
	w.setZoneResumePoint(after)
	if ctx.Err() == nil {
		w.Kick()
	}
	return changed, nil
}
