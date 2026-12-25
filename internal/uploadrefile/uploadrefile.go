// Package uploadrefile fixes two things about files the upload engine placed:
// a capture time that fell back to the upload time although the file name
// carries a date (pass 1, "re-date"), and a folder that no longer matches the
// capture time under the naming template (pass 2, "re-file").
//
// Only files the engine placed are moved. The marker is
// media_nodes.upload_captured_at_unix: the engine stores it only when it
// rendered the path itself (ApplyNamingTemplate, and not a companion placed
// beside its master), and a scan never does. uploaded_by_user_id is not a
// placement marker (a dedup'd upload stamps it on a pre-existing node), so it
// only widens who pass 1 may re-date.
//
// Plan is reader-only; Apply moves files through storage.Guard and updates the
// rows in one writer transaction per node, putting the files back if that
// transaction fails.
package uploadrefile

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/captureoffset"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/naming"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// Reasons a node is listed but left alone.
const (
	ReasonNoDate       = "no date in file name"
	ReasonFrameSet     = "member of a timelapse or panorama set; a set moves as one folder"
	ReasonSharedParent = "a companion file is shared with another asset"
	ReasonBlocked      = "storage location is busy (scan, re-path or watcher)"
)

const (
	// DefaultLimit bounds how many changes one run plans or applies.
	DefaultLimit = 200
	// MaxLimit is the largest limit a caller may ask for.
	MaxLimit = 1000
	// MaxSkippedListed bounds the skipped list; SkippedTotal counts every one.
	MaxSkippedListed = 200
	pageSize         = 500
	// uploadTimeSlack is how close captured_at_unix and created_at must be for
	// a node with no recorded source to count as dated at its upload time.
	uploadTimeSlack = 5
)

// FileMove is one file's move, as paths relative to the location root.
type FileMove struct {
	NodeID int64  `json:"nodeId"`
	From   string `json:"from"`
	To     string `json:"to"`
}

// Item is one node's planned change.
type Item struct {
	NodeID     int64
	LocationID int64
	FileName   string
	// Redate: the capture time and naming marker change.
	Redate           bool
	OldCapturedAt    int64 // unix, 0 if none
	NewCapturedAt    int64
	oldCapturedValid bool
	newMarker        int64
	markerSet        bool
	zone, zoneSource string
	// Move: the file and its companions change folder.
	Move  bool
	Moves []FileMove // master first, then companions
}

// OldCapturedValid reports whether the node had a capture time before.
func (it Item) OldCapturedValid() bool { return it.oldCapturedValid }

// Skipped is a node that was listed but left alone.
type Skipped struct {
	NodeID   int64
	FileName string
	Path     string
	Reason   string
}

// Plan is what a run would change.
type Plan struct {
	Items        []Item
	Skipped      []Skipped
	SkippedTotal int
	// More is true when the limit stopped planning before every candidate was
	// looked at; run again after applying.
	More bool
}

// Params configures Plan.
type Params struct {
	NamingTemplate string
	Zones          func() pipeline.ZoneSettings
	Limit          int
	// Blocked names a location this run must not touch ("" when it is free).
	Blocked func(ctx context.Context, locationID int64) string
}

func (p Params) limit() int {
	switch {
	case p.Limit <= 0:
		return DefaultLimit
	case p.Limit > MaxLimit:
		return MaxLimit
	}
	return p.Limit
}

// NamingTime is the time the naming template is rendered from: the time the
// engine used at upload (the marker) plus the node's clock offset.
func NamingTime(marker, offsetSeconds int64) time.Time {
	return time.Unix(marker+offsetSeconds, 0).UTC()
}

// Build plans a run. It reads the database and the disk and writes nothing.
func Build(ctx context.Context, database *db.DB, guard *storage.Guard, p Params) (*Plan, error) {
	locs, err := database.Reader.ListStorageLocations(ctx)
	if err != nil {
		return nil, fmt.Errorf("list storage locations: %w", err)
	}
	roots := make(map[int64]string, len(locs))
	for _, l := range locs {
		roots[l.ID] = filepath.Clean(l.RootPath)
	}
	tpl := p.NamingTemplate
	if tpl == "" {
		tpl = naming.DefaultPathTemplate
	}
	var zs pipeline.ZoneSettings
	if p.Zones != nil {
		zs = p.Zones()
	}

	plan := &Plan{}
	claimed := map[string]bool{} // absolute targets already taken by this plan
	blocked := map[int64]string{}
	skip := func(row sqlcgen.ListUploadRefileCandidatesRow, reason string) {
		plan.SkippedTotal++
		if len(plan.Skipped) < MaxSkippedListed {
			plan.Skipped = append(plan.Skipped, Skipped{NodeID: row.ID, FileName: row.FileName, Path: row.FilePath, Reason: reason})
		}
	}

	limit := p.limit()
	var after int64
	for {
		rows, err := database.Reader.ListUploadRefileCandidates(ctx, sqlcgen.ListUploadRefileCandidatesParams{AfterID: after, PageSize: pageSize})
		if err != nil {
			return nil, fmt.Errorf("list candidates: %w", err)
		}
		if len(rows) == 0 {
			return plan, nil
		}
		for _, row := range rows {
			after = row.ID
			if len(plan.Items) >= limit {
				plan.More = true
				return plan, nil
			}
			root, ok := roots[row.StorageLocationID]
			if !ok || row.IsCompanion != 0 {
				continue // a companion moves with its parent
			}
			reason, seen := blocked[row.StorageLocationID]
			if !seen && p.Blocked != nil {
				reason = p.Blocked(ctx, row.StorageLocationID)
				blocked[row.StorageLocationID] = reason
			}
			item := Item{NodeID: row.ID, LocationID: row.StorageLocationID, FileName: row.FileName}

			// Pass 1: re-date.
			marker := row.UploadCapturedAtUnix.Int64
			// placed: the engine put the file where the template said. The
			// marker is the proof; a legacy upload without one counts only
			// while its folder is what the template renders for its old time.
			placed := row.UploadCapturedAtUnix.Valid && marker != 0
			if !placed && row.CapturedAtUnix.Valid {
				// The engine rendered the folder from the stored capture time
				// with no clock offset, so compare against that, whatever the
				// node's offset or capture source is now.
				placed = legacyPlaced(root, tpl, row, NamingTime(row.CapturedAtUnix.Int64, 0))
			}
			var noDate bool
			if datedAtUpload(row) {
				if wall, ok := naming.CaptureTimeFromFilename(row.FileName); ok {
					res := &pipeline.Result{
						CapturedAt: &wall, CapturedAtSource: probe.CaptureSourceExifLocal,
						CameraModel: row.CameraModel.String, SerialNumber: row.CameraSerial.String,
						CameraModelRaw: row.CameraModelRaw,
					}
					// The same evidence the engine's own call sees: the file's
					// own GPS and the camera model it reported.
					if lat, lon, ok := ownGPS(row); ok {
						res.GPSLatitude, res.GPSLongitude = &lat, &lon
					}
					pipeline.ResolveCaptureZone(res, zs, pipeline.ZoneInput{})
					item.Redate = true
					item.OldCapturedAt, item.oldCapturedValid = row.CapturedAtUnix.Int64, row.CapturedAtUnix.Valid
					item.NewCapturedAt = res.CapturedAt.Unix()
					item.newMarker = wall.Unix()
					item.zone, item.zoneSource = res.CaptureTZ, res.CaptureTZSource
					// Only a template-placed file gets (or keeps) the naming
					// marker; a custom-path upload stays unmarked, so no later
					// run mistakes it for one the engine filed.
					item.markerSet = placed
					if placed {
						marker = item.newMarker
					}
				} else {
					noDate = true
				}
			}
			if placed && marker == 0 && row.CapturedAtUnix.Valid {
				marker = row.CapturedAtUnix.Int64 // legacy upload: the stored time is the engine's
			}
			if reason != "" {
				if item.Redate || noDate || placed {
					skip(row, ReasonBlocked+": "+reason)
				}
				continue
			}

			// Pass 2: re-file. Only a file the engine placed (it has the
			// marker, possibly just set by pass 1) is ever moved.
			if placed && marker != 0 {
				moves, skipReason, err := planMove(ctx, database, guard, root, tpl, row, NamingTime(marker, row.CaptureClockOffsetSeconds), claimed)
				if err != nil {
					return nil, err
				}
				if skipReason != "" {
					skip(row, skipReason)
					if !item.Redate {
						continue
					}
				} else if len(moves) > 0 {
					item.Move, item.Moves = true, moves
				}
			}
			if noDate && !item.Move {
				skip(row, ReasonNoDate)
				continue
			}
			if item.Redate || item.Move {
				plan.Items = append(plan.Items, item)
			}
		}
	}
}

// ownGPS reads the node's own exiftool GPS position.
func ownGPS(row sqlcgen.ListUploadRefileCandidatesRow) (lat, lon float64, ok bool) {
	lat, err1 := strconv.ParseFloat(row.OwnLat, 64)
	lon, err2 := strconv.ParseFloat(row.OwnLon, 64)
	return lat, lon, row.OwnLat != "" && row.OwnLon != "" && err1 == nil && err2 == nil
}

// templateDir renders the folder the template gives a node for a time.
func templateDir(root, tpl string, row sqlcgen.ListUploadRefileCandidatesRow, when time.Time) (rel string, ok bool) {
	cur, err := filepath.Rel(root, row.FilePath)
	if err != nil || !filepath.IsLocal(cur) {
		return "", false
	}
	cameraModel := row.CameraModel.String
	if row.UploadCameraModel.Valid && row.UploadCameraModel.String != "" {
		cameraModel = row.UploadCameraModel.String
	}
	rendered := naming.RenderPath(tpl, naming.TemplateVars{
		CapturedAt:   when,
		CameraMake:   row.CameraMake.String,
		CameraModel:  cameraModel,
		LensModel:    row.LensModel.String,
		OriginalName: filepath.Base(cur),
	})
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(rendered)))
	if !filepath.IsLocal(filepath.FromSlash(clean)) {
		return "", false
	}
	d := path.Dir(clean)
	if d == "." {
		d = ""
	}
	return d, true
}

// legacyPlaced reports whether a node without the naming marker sits in the
// folder the template renders for its pre-redate time: an upload from before
// the marker existed, as opposed to a custom path chosen by the uploader.
func legacyPlaced(root, tpl string, row sqlcgen.ListUploadRefileCandidatesRow, old time.Time) bool {
	want, ok := templateDir(root, tpl, row, old)
	if !ok {
		return false
	}
	cur, err := filepath.Rel(root, filepath.Dir(row.FilePath))
	if err != nil {
		return false
	}
	cur = filepath.ToSlash(cur)
	if cur == "." {
		cur = ""
	}
	return cur == want
}

// datedAtUpload reports whether a node's capture time is the upload time, or
// has no recorded source and looks like it.
func datedAtUpload(row sqlcgen.ListUploadRefileCandidatesRow) bool {
	switch row.CaptureTimeSource {
	case probe.CaptureSourceUploadTime:
		return true
	case "":
		d := row.CapturedAtUnix.Int64 - row.CreatedAt
		return row.CapturedAtUnix.Valid && d >= -uploadTimeSlack && d <= uploadTimeSlack
	}
	return false
}

func planMove(ctx context.Context, database *db.DB, guard *storage.Guard, root, tpl string, row sqlcgen.ListUploadRefileCandidatesRow, when time.Time, claimed map[string]bool) ([]FileMove, string, error) {
	relFrom, err := filepath.Rel(root, row.FilePath)
	if err != nil || !filepath.IsLocal(relFrom) {
		return nil, "", nil //nolint:nilerr // a file outside the root is left where it is
	}
	relFrom = filepath.ToSlash(relFrom)
	dir, name := path.Dir(relFrom), path.Base(relFrom)
	if dir == "." {
		dir = ""
	}
	if _, isSet := naming.FrameSet(path.Base(dir), name); isSet || naming.IsRenderedFrameSetFolder(dir, name) {
		return nil, ReasonFrameSet, nil
	}
	cameraModel := row.CameraModel.String
	if row.UploadCameraModel.Valid && row.UploadCameraModel.String != "" {
		cameraModel = row.UploadCameraModel.String
	}
	rendered := naming.RenderPath(tpl, naming.TemplateVars{
		CapturedAt:   when,
		CameraMake:   row.CameraMake.String,
		CameraModel:  cameraModel,
		LensModel:    row.LensModel.String,
		OriginalName: name,
	})
	cleanRel := filepath.ToSlash(filepath.Clean(filepath.FromSlash(rendered)))
	if !filepath.IsLocal(filepath.FromSlash(cleanRel)) {
		return nil, "", nil
	}
	targetDir := path.Dir(cleanRel)
	if targetDir == "." {
		targetDir = ""
	}
	if targetDir == dir {
		return nil, "", nil
	}

	comps, err := database.Reader.ListLiveCompanionsForRefile(ctx, row.ID)
	if err != nil {
		return nil, "", fmt.Errorf("list companions: %w", err)
	}
	type file struct {
		nodeID int64
		from   string
	}
	files := []file{{row.ID, relFrom}}
	for _, c := range comps {
		if c.ParentCount > 1 {
			return nil, ReasonSharedParent, nil
		}
		rel, err := filepath.Rel(root, c.FilePath)
		if err != nil || !filepath.IsLocal(rel) || c.StorageLocationID != row.StorageLocationID {
			return nil, "", nil //nolint:nilerr // a companion outside the root means no move
		}
		files = append(files, file{c.ID, filepath.ToSlash(rel)})
	}
	sort.SliceStable(files[1:], func(i, j int) bool { return files[1+i].from < files[1+j].from })

	// One collision suffix for the whole group, applied to the master's name
	// and carried onto each companion relative to it, so a master and its
	// companions keep sharing a stem. Never overwrite: a target that exists on
	// disk, is indexed, or is taken earlier in this plan advances the suffix.
	masterBase := path.Base(relFrom)
	masterExt := path.Ext(masterBase)
	masterStem := strings.TrimSuffix(masterBase, masterExt)
	for n := 0; n < 10000; n++ {
		moves := make([]FileMove, 0, len(files))
		free := true
		for _, f := range files {
			base := path.Base(f.from)
			if n > 0 {
				newMaster := fmt.Sprintf("%s_%d%s", masterStem, n, masterExt)
				switch {
				case base == masterBase:
					base = newMaster
				case strings.HasPrefix(base, masterBase):
					// VID.mp4.xmp -> VID_1.mp4.xmp
					base = newMaster + base[len(masterBase):]
				case strings.HasPrefix(base, masterStem+"."):
					// VID.lrf -> VID_1.lrf
					base = fmt.Sprintf("%s_%d", masterStem, n) + base[len(masterStem):]
				default:
					ext := path.Ext(base)
					base = fmt.Sprintf("%s_%d%s", strings.TrimSuffix(base, ext), n, ext)
				}
			}
			to := path.Join(targetDir, base)
			abs := filepath.Join(root, filepath.FromSlash(to))
			if claimed[abs] {
				free = false
				break
			}
			if _, err := os.Lstat(abs); err == nil {
				free = false
				break
			} else if !errors.Is(err, fs.ErrNotExist) {
				return nil, "", fmt.Errorf("target %s: %w", to, err)
			}
			if cnt, err := database.Reader.CountNodesAtPathForRepath(ctx, abs); err != nil {
				return nil, "", err
			} else if cnt > 0 {
				free = false
				break
			}
			moves = append(moves, FileMove{NodeID: f.nodeID, From: f.from, To: to})
		}
		if free {
			for _, m := range moves {
				claimed[filepath.Join(root, filepath.FromSlash(m.To))] = true
			}
			return moves, "", nil
		}
	}
	return nil, "no free target name", nil
}

// Result counts what Apply did.
type Result struct {
	Redated int
	Moved   int // files, companions included
	Failed  []Skipped
}

// Runner applies plans.
type Runner struct {
	DB    *db.DB
	Guard *storage.Guard
	// Fault, if set, is called inside the writer transaction after the rows
	// are updated; an error rolls the transaction back (a test seam).
	Fault func(stage string) error
	// Blocked, if set, is asked again before each node ("" when its location
	// is free), so a scan started after planning stops the run.
	Blocked func(ctx context.Context, locationID int64) string
	// Log receives what cannot be returned to the caller; nil means
	// slog.Default().
	Log *slog.Logger
}

func (r *Runner) log() *slog.Logger {
	if r.Log != nil {
		return r.Log
	}
	return slog.Default()
}

// sanitizeForLog keeps a path from forging log lines (CodeQL
// go/log-injection).
func sanitizeForLog(s string) string {
	s = strings.ReplaceAll(s, "\r", `\r`)
	return strings.ReplaceAll(s, "\n", `\n`)
}

// Apply carries out a plan, one node at a time. A node whose files cannot be
// moved or whose rows cannot be updated stays as it was and is reported in
// Failed; the rest still run.
func (r *Runner) Apply(ctx context.Context, p *Plan) (Result, error) {
	var res Result
	locs, err := r.DB.Reader.ListStorageLocations(ctx)
	if err != nil {
		return res, fmt.Errorf("list storage locations: %w", err)
	}
	roots := make(map[int64]string, len(locs))
	for _, l := range locs {
		roots[l.ID] = filepath.Clean(l.RootPath)
	}
	for _, it := range p.Items {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		root := roots[it.LocationID]
		if r.Blocked != nil {
			if reason := r.Blocked(ctx, it.LocationID); reason != "" {
				res.Failed = append(res.Failed, Skipped{NodeID: it.NodeID, FileName: it.FileName, Reason: ReasonBlocked + ": " + reason})
				continue
			}
		}
		if err := r.applyItem(ctx, root, it); err != nil {
			res.Failed = append(res.Failed, Skipped{NodeID: it.NodeID, FileName: it.FileName, Reason: err.Error()})
			continue
		}
		if it.Redate {
			res.Redated++
		}
		if it.Move {
			res.Moved += len(it.Moves)
		}
	}
	return res, nil
}

type placed struct{ from, to string }

func (r *Runner) applyItem(ctx context.Context, root string, it Item) error {
	// No metadata or sidecar write may land on a file while it is renamed.
	pipeline.FileRewriteLock.Lock()
	defer pipeline.FileRewriteLock.Unlock()

	var done []placed
	undo := func() {
		for i := len(done) - 1; i >= 0; i-- {
			// Best effort: the rows still name the old path.
			if err := r.rename(done[i].to, done[i].from); err != nil {
				r.log().Error("uploadrefile: failed to undo file move; file remains at its moved path",
					"nodeID", it.NodeID, "from", sanitizeForLog(done[i].to), "to", sanitizeForLog(done[i].from),
					"err", sanitizeForLog(err.Error()))
			}
		}
	}

	if it.Move {
		for _, m := range it.Moves {
			from := filepath.Join(root, filepath.FromSlash(m.From))
			to := filepath.Join(root, filepath.FromSlash(m.To))
			for _, p := range []string{from, to} {
				loc, err := r.Guard.Resolve(p)
				if err != nil {
					undo()
					return err
				}
				if loc.ID != it.LocationID {
					undo()
					return fmt.Errorf("%s belongs to another storage location", p)
				}
			}
			info, err := os.Lstat(from)
			if err != nil || !info.Mode().IsRegular() {
				undo()
				return fmt.Errorf("source %s is not a regular file", m.From)
			}
			if err := r.Guard.MkdirAll(filepath.Dir(to), 0o755); err != nil {
				undo()
				return fmt.Errorf("create target directory: %w", err)
			}
			if err := r.rename(from, to); err != nil {
				undo()
				return fmt.Errorf("move %s: %w", m.From, err)
			}
			done = append(done, placed{from, to})
		}
	}

	err := r.DB.InTx(ctx, func(q *sqlcgen.Queries) error {
		if it.Redate {
			n, err := q.RedateUploadedNode(ctx, sqlcgen.RedateUploadedNodeParams{
				ID:                it.NodeID,
				OldCapturedAtUnix: sql.NullInt64{Int64: it.OldCapturedAt, Valid: it.oldCapturedValid},
				NewCapturedAtUnix: sql.NullInt64{Int64: it.NewCapturedAt, Valid: true},
				NewMarkerUnix:     sql.NullInt64{Int64: it.newMarker, Valid: it.markerSet},
			})
			if err != nil {
				return err
			}
			if n != 1 {
				return fmt.Errorf("node %d changed meanwhile", it.NodeID)
			}
			kv := map[string]string{probe.CaptureTimeSourceMetadataKey: probe.CaptureSourceFilename}
			if it.zone != "" {
				kv[pipeline.CaptureTZMetadataKey] = it.zone
				kv[pipeline.CaptureTZSourceMetadataKey] = it.zoneSource
			}
			for k, v := range kv {
				if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{NodeID: it.NodeID, Source: "internal", Key: k, Value: v}); err != nil {
					return err
				}
			}
			if err := captureoffset.Enqueue(ctx, q, it.NodeID); err != nil {
				return err
			}
		}
		if it.Move {
			for i, m := range it.Moves {
				oldAbs := done[i].from
				newAbs := done[i].to
				occupied, err := q.CountNodesAtPathForRepath(ctx, newAbs)
				if err != nil {
					return err
				}
				if occupied > 0 {
					return fmt.Errorf("target %s was indexed meanwhile", m.To)
				}
				newName := filepath.Base(newAbs)
				n, err := q.UpdateNodePathAndNameForUploadRefile(ctx, sqlcgen.UpdateNodePathAndNameForUploadRefileParams{
					NewPath: newAbs, NewName: newName,
					NewStem: sql.NullString{String: naming.Stem(newName), Valid: naming.Stem(newName) != ""},
					ID:      m.NodeID, OldPath: oldAbs, StorageLocationID: it.LocationID,
				})
				if err != nil {
					return err
				}
				if n != 1 {
					return fmt.Errorf("%s changed meanwhile", m.From)
				}
				if err := db.RecordNodePathHistory(ctx, q, m.NodeID, oldAbs, newAbs, db.PathOriginRefile, true); err != nil {
					return err
				}
			}
		}
		if r.Fault != nil {
			return r.Fault("commit")
		}
		return nil
	})
	if err != nil {
		undo()
		return err
	}
	return nil
}

// rename never replaces an existing file. Without renameat2 support it
// reserves the target name exclusively first, so the plain (overwriting)
// rename can only replace our own empty file.
func (r *Runner) rename(from, to string) error {
	err := r.Guard.RenameNoReplace(from, to)
	if !storage.IsRenameNoReplaceUnsupported(err) {
		return err
	}
	reserved, err := r.Guard.CreateExcl(to, 0o644)
	if err != nil {
		return err
	}
	mine, statErr := reserved.Stat()
	if err := errors.Join(statErr, reserved.Close()); err != nil {
		return err
	}
	if err := r.Guard.Rename(from, to); err != nil {
		// Remove the reservation only while it is still our empty file.
		if now, lerr := os.Lstat(to); lerr == nil && now.Size() == 0 && os.SameFile(mine, now) {
			err = errors.Join(err, r.Guard.Remove(to))
		}
		return err
	}
	return nil
}

// MoveResult is what MoveNode did for one node.
type MoveResult struct {
	// Moved is true when the master and its companions changed folder.
	Moved bool
	// FilePath is the master's absolute path after the move.
	FilePath string
	// Reason says why nothing moved when the node was a candidate but left
	// alone (a busy location, a set, a shared companion). Empty when the file
	// already sits in its folder or was never placed by the engine.
	Reason string
}

// MoveNode moves one node and its companions to the folder the naming template
// renders for the node's current capture time, when the upload engine placed
// the node (it carries the naming marker) and the folder differs. A node a
// scan indexed is never moved. A failed move leaves the files and the rows as
// they were and returns the error.
func (r *Runner) MoveNode(ctx context.Context, nodeID int64, template string) (MoveResult, error) {
	rows, err := r.DB.Reader.ListUploadRefileCandidates(ctx, sqlcgen.ListUploadRefileCandidatesParams{AfterID: nodeID - 1, PageSize: 1})
	if err != nil {
		return MoveResult{}, fmt.Errorf("read candidate: %w", err)
	}
	if len(rows) == 0 || rows[0].ID != nodeID || rows[0].IsCompanion != 0 {
		return MoveResult{}, nil
	}
	row := rows[0]
	if !row.UploadCapturedAtUnix.Valid || row.UploadCapturedAtUnix.Int64 == 0 {
		return MoveResult{}, nil // not placed by the engine
	}
	locs, err := r.DB.Reader.ListStorageLocations(ctx)
	if err != nil {
		return MoveResult{}, fmt.Errorf("list storage locations: %w", err)
	}
	var root string
	for _, l := range locs {
		if l.ID == row.StorageLocationID {
			root = filepath.Clean(l.RootPath)
		}
	}
	if root == "" {
		return MoveResult{}, nil
	}
	if r.Blocked != nil {
		if reason := r.Blocked(ctx, row.StorageLocationID); reason != "" {
			return MoveResult{Reason: ReasonBlocked + ": " + reason}, nil
		}
	}
	if template == "" {
		template = naming.DefaultPathTemplate
	}
	moves, reason, err := planMove(ctx, r.DB, r.Guard, root, template, row,
		NamingTime(row.UploadCapturedAtUnix.Int64, row.CaptureClockOffsetSeconds), map[string]bool{})
	if err != nil {
		return MoveResult{}, err
	}
	if reason != "" {
		return MoveResult{Reason: reason}, nil
	}
	if len(moves) == 0 {
		return MoveResult{}, nil
	}
	item := Item{NodeID: row.ID, LocationID: row.StorageLocationID, FileName: row.FileName, Move: true, Moves: moves}
	if err := r.applyItem(ctx, root, item); err != nil {
		return MoveResult{}, err
	}
	return MoveResult{Moved: true, FilePath: filepath.Join(root, filepath.FromSlash(moves[0].To))}, nil
}

// StampLegacyMarker gives a legacy engine-placed upload (no naming marker, its
// folder still what the template renders for its stored capture time) the
// marker it lacks, so a capture-time change that follows can still find and
// move it. Call it before the capture time changes. Nodes that already carry a
// marker, are not candidates, or sit in a custom folder are left alone.
func StampLegacyMarker(ctx context.Context, database *db.DB, nodeID int64, template string) error {
	rows, err := database.Reader.ListUploadRefileCandidates(ctx, sqlcgen.ListUploadRefileCandidatesParams{AfterID: nodeID - 1, PageSize: 1})
	if err != nil {
		return fmt.Errorf("read candidate: %w", err)
	}
	if len(rows) == 0 || rows[0].ID != nodeID || rows[0].IsCompanion != 0 {
		return nil
	}
	row := rows[0]
	if (row.UploadCapturedAtUnix.Valid && row.UploadCapturedAtUnix.Int64 != 0) || !row.CapturedAtUnix.Valid {
		return nil
	}
	locs, err := database.Reader.ListStorageLocations(ctx)
	if err != nil {
		return fmt.Errorf("list storage locations: %w", err)
	}
	var root string
	for _, l := range locs {
		if l.ID == row.StorageLocationID {
			root = filepath.Clean(l.RootPath)
		}
	}
	if root == "" {
		return nil
	}
	if template == "" {
		template = naming.DefaultPathTemplate
	}
	if !legacyPlaced(root, template, row, NamingTime(row.CapturedAtUnix.Int64, 0)) {
		return nil
	}
	return database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.StampNodeUploadMarker(ctx, sqlcgen.StampNodeUploadMarkerParams{
			ID: nodeID, MarkerUnix: sql.NullInt64{Int64: row.CapturedAtUnix.Int64, Valid: true},
		})
		return err
	})
}
