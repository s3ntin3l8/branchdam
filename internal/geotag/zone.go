package geotag

import (
	"context"
	"crypto/sha256"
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

// zoneState fingerprints everything a default-zone sweep's answer depends on:
// the usable neighbours, the candidates and the zone settings. The tz dataset
// and the rules are fixed for the life of the process.
func zoneState(ctx context.Context, q *sqlcgen.Queries, zs pipeline.ZoneSettings) (string, error) {
	row, err := q.GetCaptureZoneState(ctx)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%q\x00%s\x00%s\x00%q", zs.Default, row.Neighbours, row.Candidates, zs.Cameras)
	return string(h.Sum(nil)), nil
}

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
// library spreads the work across passes without starving suggest(). Once a
// whole sweep has found nothing to change, later sweeps are skipped until
// zoneState differs from what that sweep saw.
func (w *Worker) resolveDefaultZones(ctx context.Context) (int, error) {
	if w.captureZones == nil {
		return 0, nil
	}
	zs := w.captureZones()
	budget := w.zoneBudget
	if budget <= 0 {
		budget = DefaultZoneBudget
	}
	lim := w.batchSize
	if lim <= 0 {
		lim = DefaultBatchSize
	}
	after := w.zoneResumePoint()

	var changed, examined int
	for examined < budget {
		if err := ctx.Err(); err != nil {
			return changed, err
		}
		size := min(lim, budget-examined)
		// One read transaction per page: the fingerprint and the rows it
		// stands for come from the same snapshot, so a change made and undone
		// during a sweep cannot pass unnoticed. Each page is written before
		// the next is read, to keep decisions from going stale.
		var page []sqlcgen.ListDefaultCaptureTZCandidatesRow
		var updates []zoneChange
		var skipped bool
		err := w.db.ReadTx(ctx, func(q *sqlcgen.Queries) error {
			state, err := zoneState(ctx, q, zs)
			if err != nil {
				return fmt.Errorf("read capture zone state: %w", err)
			}
			if skipped = w.beginZonePage(after, state); skipped {
				return nil
			}
			page, err = q.ListDefaultCaptureTZCandidates(ctx, sqlcgen.ListDefaultCaptureTZCandidatesParams{
				AfterID:       after,
				MarginSeconds: sql.NullInt64{Int64: defaultZoneMarginSeconds, Valid: true},
				PageSize:      int64(size),
			})
			if err != nil {
				return fmt.Errorf("list default capture tz candidates: %w", err)
			}
			var lister pipeline.ZoneNeighbourLister = q
			if w.zoneLister != nil {
				lister = w.zoneLister(q)
			}
			updates, err = zoneChanges(ctx, lister, zs, page)
			return err
		})
		if err != nil || skipped {
			return changed, err
		}
		if len(updates) > 0 {
			n, moved, err := w.applyZoneChanges(ctx, updates)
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
		if len(page) < size {
			w.finishZoneSweep()
			return changed, nil
		}
		after = page[len(page)-1].ID
		examined += len(page)
	}
	w.setZoneResumePoint(after)
	if ctx.Err() == nil {
		w.Kick()
	}
	return changed, nil
}

// beginZonePage records the state a page reads and reports whether to skip it:
// only a new sweep (cursor 0) over a state already swept clean is skipped.
func (w *Worker) beginZonePage(after int64, state string) bool {
	w.zoneMu.Lock()
	defer w.zoneMu.Unlock()
	if after == 0 {
		if state == w.zoneClean {
			return true
		}
		w.zoneSweep, w.zoneDirty = state, false
	} else if state != w.zoneSweep {
		w.zoneDirty = true
	}
	return false
}

// finishZoneSweep rewinds the cursor and, when every page of the sweep read
// one state and proposed no change, records that state as clean.
func (w *Worker) finishZoneSweep() {
	w.zoneMu.Lock()
	defer w.zoneMu.Unlock()
	w.zoneCursor = 0
	w.zoneClean = ""
	if !w.zoneDirty {
		w.zoneClean = w.zoneSweep
	}
}

func (w *Worker) markZoneSweepDirty() {
	w.zoneMu.Lock()
	defer w.zoneMu.Unlock()
	w.zoneDirty = true
}

// zoneChanges returns the candidates the neighbour rule now resolves.
func zoneChanges(ctx context.Context, q pipeline.ZoneNeighbourLister, zs pipeline.ZoneSettings, rows []sqlcgen.ListDefaultCaptureTZCandidatesRow) ([]zoneChange, error) {
	var picked []sqlcgen.ListDefaultCaptureTZCandidatesRow
	var windows []pipeline.ZoneWindow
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
		wall := time.Unix(row.CapturedAtUnix.Int64, 0).UTC()
		if row.AppliedTz != "" {
			wall = pipeline.InstantToWall(wall, row.AppliedTz)
		}
		picked = append(picked, row)
		windows = append(windows, pipeline.ZoneWindow{Wall: wall, ExcludeID: row.ID})
	}
	neighbours, err := pipeline.LoadZoneNeighboursBatch(ctx, q, windows)
	if err != nil {
		return nil, fmt.Errorf("load zone neighbours: %w", err)
	}
	var updates []zoneChange
	for i, row := range picked {
		wall := windows[i].Wall
		zone, source := pipeline.ChooseCaptureZone(zs, pipeline.ZoneInput{
			CameraSerial:   row.CameraSerial.String,
			CameraModel:    row.CameraModel.String,
			CameraModelRaw: row.CameraModelRaw,
			Wall:           wall,
			Uploader:       row.UploadedByUserID.Int64,
			Neighbours:     neighbours[i],
		})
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
	return updates, nil
}

// applyZoneChanges writes one batch in one writer transaction. It returns how
// many nodes it updated and the paths of those whose instant moved.
func (w *Worker) applyZoneChanges(ctx context.Context, updates []zoneChange) (int, []string, error) {
	// A sweep that found work, written or not, has not proved its state clean.
	w.markZoneSweepDirty()
	var n int
	var moved []string
	err := w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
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
		return 0, nil, err
	}
	return n, moved, nil
}
