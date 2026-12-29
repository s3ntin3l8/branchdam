package publish

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"image/jpeg"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/decodebudget"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

// A RAW with no camera JPEG is published as its embedded preview
// (docs/curation.md 3.3): a new .jpg with the asset's capture date, camera,
// orientation and position written into it. The RAW is only read.

const (
	previewExt     = "jpg"
	previewTimeout = 2 * time.Minute

	awaitingPrefix = "awaiting export: "
)

var errNoExiftool = errors.New("cannot publish a RAW preview: exiftool is not installed")

// previewInputs is what a preview is made from. hash changes when the written
// file would.
type previewInputs struct {
	tags  map[string]string
	size  int64
	mtime time.Time
	hash  string
}

func (w *Worker) minPreviewEdge() int {
	if w.minEdge != nil {
		if edge := w.minEdge(); edge > 0 {
			return edge
		}
	}
	return config.DefaultMinPreviewEdge
}

func copyExt(row sqlcgen.PublishedCopy, source sqlcgen.MediaNode) string {
	if row.Method == MethodPreview {
		return previewExt
	}
	return source.FileExt
}

// previewTags is the metadata written into a preview: the corrected capture
// time on the wall clock of the shot (UTC when the offset is unknown), the
// camera and the asset's position.
func (w *Worker) previewTags(ctx context.Context, node sqlcgen.MediaNode) (map[string]string, error) {
	tags := map[string]string{}
	if node.CapturedAtCorrectedUnix.Valid {
		var offset int64
		if node.CaptureUtcOffsetMin.Valid {
			offset = node.CaptureUtcOffsetMin.Int64
		}
		zone := time.FixedZone("", int(offset)*60)
		at := time.Unix(node.CapturedAtCorrectedUnix.Int64, 0).In(zone)
		tags["EXIF:DateTimeOriginal"] = at.Format("2006:01:02 15:04:05")
		tags["EXIF:OffsetTimeOriginal"] = at.Format("-07:00")
	}
	if node.CameraMake.Valid && node.CameraMake.String != "" {
		tags["EXIF:Make"] = node.CameraMake.String
	}
	if node.CameraModel.Valid && node.CameraModel.String != "" {
		tags["EXIF:Model"] = node.CameraModel.String
	}

	lat, lon, ok, err := w.position(ctx, node.ID)
	if err != nil {
		return nil, err
	}
	if ok {
		tags["Composite:GPSLatitude"] = strconv.FormatFloat(lat, 'f', -1, 64)
		tags["Composite:GPSLongitude"] = strconv.FormatFloat(lon, 'f', -1, 64)
	}
	return tags, nil
}

// position is the asset's location, or the file's own GPS tags while the
// geotag worker has not recorded one yet.
func (w *Worker) position(ctx context.Context, nodeID int64) (lat, lon float64, ok bool, err error) {
	loc, err := w.db.Reader.GetNodeLocation(ctx, nodeID)
	if err == nil {
		return loc.Lat, loc.Lon, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, 0, false, fmt.Errorf("get location: %w", err)
	}
	var values [2]float64
	for i, key := range []string{"Composite:GPSLatitude", "Composite:GPSLongitude"} {
		value, err := w.db.Reader.GetNodeMetadataValue(ctx, sqlcgen.GetNodeMetadataValueParams{
			NodeID: nodeID, Source: "exiftool", Key: key,
		})
		if errors.Is(err, sql.ErrNoRows) {
			return 0, 0, false, nil
		}
		if err != nil {
			return 0, 0, false, fmt.Errorf("get %s: %w", key, err)
		}
		if values[i], err = strconv.ParseFloat(value, 64); err != nil {
			return 0, 0, false, nil //nolint:nilerr // an unreadable tag is no position
		}
	}
	return values[0], values[1], values[0] != 0 || values[1] != 0, nil
}

func (w *Worker) previewInputs(ctx context.Context, node sqlcgen.MediaNode) (previewInputs, error) {
	info, err := lstatFile(node.FilePath)
	if err == nil && info == nil {
		err = fs.ErrNotExist
	}
	if err == nil && !info.Mode().IsRegular() {
		err = errors.New("not a regular file")
	}
	if err != nil {
		return previewInputs{}, fmt.Errorf("source %s: %w", node.FilePath, err)
	}
	tags, err := w.previewTags(ctx, node)
	if err != nil {
		return previewInputs{}, err
	}
	keys := make([]string, 0, len(tags))
	for k := range tags {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	sum := sha256.New()
	_, _ = fmt.Fprintf(sum, "%d\n%d\n", info.Size(), info.ModTime().UnixNano())
	for _, k := range keys {
		_, _ = fmt.Fprintf(sum, "%s=%q\n", k, tags[k])
	}
	return previewInputs{tags: tags, size: info.Size(), mtime: info.ModTime(), hash: hex.EncodeToString(sum.Sum(nil))}, nil
}

// publishPreview makes the preview at a RAW's stored path match the RAW and
// its metadata, finishing an interrupted write on the way.
func (w *Worker) publishPreview(ctx context.Context, row sqlcgen.PublishedCopy, found bool, node sqlcgen.MediaNode) error {
	if !found {
		var err error
		if row, err = w.reservePreview(ctx, node); err != nil {
			return err
		}
		if err := w.interrupted("reserved"); err != nil {
			return err
		}
	}
	if err := w.removePart(row); err != nil {
		return w.fail(ctx, row, err)
	}
	info, err := lstatFile(row.Path)
	if err != nil {
		return w.fail(ctx, row, err)
	}
	if info != nil {
		if foreign(row) || row.SourceHash == "" {
			return w.foreignConflict(ctx, row)
		}
		ours, err := w.matchesRecord(row, info)
		if err != nil {
			return w.fail(ctx, row, err)
		}
		if !ours {
			if row.State == StatePending {
				return w.foreignConflict(ctx, row)
			}
			return w.conflict(ctx, row, msgChanged)
		}
	}
	in, err := w.previewInputs(ctx, node)
	if err != nil {
		return w.fail(ctx, row, err)
	}
	if info != nil && row.InputHash == in.hash {
		edge, err := w.longEdge(row.Path)
		if err != nil {
			return w.fail(ctx, row, err)
		}
		if minEdge := w.minPreviewEdge(); edge < minEdge {
			return w.await(ctx, row, node, tooSmall(edge, minEdge))
		}
		if row.State == StatePublished {
			return w.clearError(ctx, row)
		}
		return w.commit(ctx, row, node, MethodPreview, fileID{hash: row.SourceHash, size: row.SizeBytes, mtime: row.MtimeUnix})
	}
	return w.writePreview(ctx, row, node, in, info != nil)
}

func (w *Worker) reservePreview(ctx context.Context, node sqlcgen.MediaNode) (sqlcgen.PublishedCopy, error) {
	var row sqlcgen.PublishedCopy
	stem := strings.TrimSuffix(node.FileName, filepath.Ext(node.FileName))
	path, err := w.freePath(ctx, node, stem+"."+previewExt)
	if err != nil {
		return row, err
	}
	err = w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		row, err = q.ReservePublishedCopy(ctx, sqlcgen.ReservePublishedCopyParams{
			SourceNodeID: node.ID, Path: path, Method: MethodPreview, State: StatePending,
		})
		return err
	})
	if err != nil {
		return row, fmt.Errorf("reserve %s: %w", path, err)
	}
	return row, nil
}

// writePreview stages a new preview with its metadata, then swaps it in. The
// old one, if any, stays until the new one is ready.
func (w *Worker) writePreview(ctx context.Context, row sqlcgen.PublishedCopy, node sqlcgen.MediaNode, in previewInputs, replacing bool) error {
	if w.prober == nil || !w.prober.HasExiftool() {
		return w.fail(ctx, row, errNoExiftool)
	}
	// The timeout bounds the tools only: a preview that times out must still
	// be recorded, so it backs off.
	toolCtx, cancel := decodebudget.WithTimeout(decodebudget.Background(ctx), previewTimeout)
	defer cancel()

	// Through the guard first, like every read a probe tool makes.
	f, err := w.guard.OpenRead(node.FilePath)
	if err != nil {
		return w.fail(ctx, row, err)
	}
	_ = f.Close()
	preview, err := w.prober.ExtractLargestPreviewJPEG(toolCtx, node.FilePath)
	switch minEdge := w.minPreviewEdge(); {
	case errors.Is(err, probe.ErrPreviewOverLimit):
		return w.await(ctx, row, node, "the embedded preview is too large to read")
	case err != nil:
		return w.fail(ctx, row, err)
	case preview == nil:
		return w.await(ctx, row, node, "the RAW has no embedded preview")
	case max(preview.Width, preview.Height) < minEdge:
		return w.await(ctx, row, node, tooSmall(max(preview.Width, preview.Height), minEdge))
	}
	orientation, err := w.prober.ExifOrientation(toolCtx, node.FilePath)
	if err != nil {
		return w.fail(ctx, row, err)
	}
	tags := map[string]string{"EXIF:Orientation#": strconv.Itoa(previewOrientation(preview, orientation))}
	for k, v := range in.tags {
		tags[k] = v
	}

	part := partPath(row)
	written, err := w.stagePreview(toolCtx, row.Path, part, preview.Data, tags)
	if err != nil {
		if removeErr := w.removePart(row); removeErr != nil {
			w.log.Warn("publish: remove staged preview", "path", part, "err", removeErr)
		}
		return w.fail(ctx, row, err)
	}
	if after, err := os.Lstat(node.FilePath); err != nil || after.Size() != in.size || !after.ModTime().Equal(in.mtime) {
		if removeErr := w.removePart(row); removeErr != nil {
			w.log.Warn("publish: remove staged preview", "path", part, "err", removeErr)
		}
		return w.fail(ctx, row, fmt.Errorf("source %s changed while its preview was made", node.FilePath))
	}
	if replacing {
		removed, err := w.remove(ctx, row, node)
		if err != nil || !removed {
			return errors.Join(err, w.removePart(row))
		}
	}
	if err := w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.SetPublishedCopyPending(ctx, sqlcgen.SetPublishedCopyPendingParams{
			ID: row.ID, SourceHash: written.hash, SizeBytes: written.size, MtimeUnix: written.mtime, InputHash: in.hash,
		})
	}); err != nil {
		return fmt.Errorf("reserve %s: %w", row.Path, err)
	}
	row.State, row.Error = StatePending, ""
	row.SourceHash, row.SizeBytes, row.MtimeUnix, row.InputHash = written.hash, written.size, written.mtime, in.hash
	if err := w.interrupted("staged"); err != nil {
		return err
	}
	err = w.moveIntoPlace(part, row.Path)
	if errors.Is(err, os.ErrExist) {
		return errors.Join(w.conflict(ctx, row, msgForeign), w.removePart(row))
	}
	if err != nil {
		return w.fail(ctx, row, err)
	}
	w.changed = true
	if err := w.interrupted("placed"); err != nil {
		return err
	}
	return w.commit(ctx, row, node, MethodPreview, written)
}

// stagePreview writes the preview and its tags to the staging file and returns
// what is in it. The file keeps the time it was written: Immich notices a
// rewrite at the same path by its mtime.
func (w *Worker) stagePreview(ctx context.Context, path, part string, data []byte, tags map[string]string) (fileID, error) {
	if err := w.checkExportPath(path); err != nil {
		return fileID{}, err
	}
	if err := w.guard.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fileID{}, err
	}
	out, err := w.guard.CreateExcl(part, 0o644)
	if err != nil {
		return fileID{}, fmt.Errorf("create staged preview: %w", err)
	}
	_, err = bytes.NewReader(data).WriteTo(out)
	if err == nil {
		err = out.Sync()
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fileID{}, fmt.Errorf("write staged preview: %w", err)
	}
	if err := w.guard.CheckWrite(part); err != nil {
		return fileID{}, err
	}
	if err := w.prober.WriteTags(ctx, part, tags); err != nil {
		return fileID{}, fmt.Errorf("write preview metadata: %w", err)
	}
	hash, err := w.fullHash(part)
	if err != nil {
		return fileID{}, err
	}
	info, err := os.Lstat(part)
	if err != nil {
		return fileID{}, err
	}
	return fileID{hash: hash, size: info.Size(), mtime: info.ModTime().Unix()}, nil
}

func tooSmall(edge, minEdge int) string {
	return fmt.Sprintf("the embedded preview is %d px on its long edge, below the minimum of %d px", edge, minEdge)
}

// longEdge is the longer side, in pixels, of the image at path.
func (w *Worker) longEdge(path string) (int, error) {
	f, err := w.guard.OpenRead(path)
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	cfg, err := jpeg.DecodeConfig(f)
	if err != nil {
		return 0, fmt.Errorf("read preview size of %s: %w", path, err)
	}
	return max(cfg.Width, cfg.Height), nil
}

// IsAwaitingExport reports whether a row's error says its preview cannot be
// shown, rather than that writing it failed.
func IsAwaitingExport(msg string) bool { return strings.HasPrefix(msg, awaitingPrefix) }

// await leaves a RAW whose preview cannot be shown out of exports, with the
// reason on its row. An earlier preview is removed.
func (w *Worker) await(ctx context.Context, row sqlcgen.PublishedCopy, node sqlcgen.MediaNode, why string) error {
	msg := awaitingPrefix + why
	if row.State == StateRemoved && row.Error == msg {
		return nil
	}
	if row.State != StateRemoved {
		removed, err := w.remove(ctx, row, node)
		if err != nil || !removed {
			return err
		}
	}
	w.changed = true
	return w.setState(ctx, row.ID, StateRemoved, msg, 0, 0)
}

// previewOrientation is the EXIF orientation to write into a preview, so that
// it shows upright exactly once. A preview that states a turn of its own keeps
// it. One that does not takes the RAW's, unless its pixels are already
// portrait while the RAW asks for a quarter turn: then the camera has turned
// them.
func previewOrientation(preview *probe.PreviewJPEG, raw int) int {
	if own := probe.ReadExifOrientation(bytes.NewReader(preview.Data)); own > 1 {
		return own
	}
	if raw < 1 || raw > 8 || (raw >= 5 && preview.Height > preview.Width) {
		return 1
	}
	return raw
}
