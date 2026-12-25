package publish_test

import (
	"bytes"
	"context"
	"database/sql"
	"image"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/hashing"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/publish"
)

func requireExiftool(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("exiftool"); err != nil {
		if os.Getenv("BRANCHDAM_REQUIRE_PROBE_TOOLS") != "" {
			t.Fatal("exiftool not installed")
		}
		t.Skip("exiftool not installed")
	}
}

func exiftool(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "exiftool", args...).CombinedOutput()
	require.NoError(t, err, string(out))
	return strings.TrimSpace(string(out))
}

func jpegBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, w, h)), nil))
	return buf.Bytes()
}

type previewFixture struct {
	*fixture
	edge int
}

func newPreviewFixture(t *testing.T, prober *probe.Prober) *previewFixture {
	t.Helper()
	f := &previewFixture{fixture: newFixture(t), edge: 2000}
	f.w = publish.NewWorker(f.db, f.guard, nil,
		func() bool { return f.enabled }, func() string { return f.exports },
		publish.WithPreviews(prober, func() int { return f.edge }))
	return f
}

// raw writes a stand-in RAW: a small JPEG named .dng that carries a preview of
// the given size, and an orientation when one is given.
func (f *previewFixture) raw(name string, previewW, previewH int, orientation string) sqlcgen.MediaNode {
	f.t.Helper()
	dir := f.t.TempDir()
	preview := filepath.Join(dir, "preview.jpg")
	require.NoError(f.t, os.WriteFile(preview, jpegBytes(f.t, previewW, previewH), 0o644))
	// Written as a JPEG: exiftool refuses to edit a JPEG named .dng.
	staged := filepath.Join(dir, "raw.jpg")
	require.NoError(f.t, os.WriteFile(staged, jpegBytes(f.t, 32, 24), 0o644))
	args := []string{"-overwrite_original", "-ThumbnailImage<=" + preview}
	if orientation != "" {
		args = append(args, "-EXIF:Orientation#="+orientation)
	}
	exiftool(f.t, append(args, staged)...)
	path := filepath.Join(f.archive, name)
	require.NoError(f.t, os.Rename(staged, path))
	require.NoError(f.t, os.Chtimes(path, time.Unix(shot, 0), time.Unix(shot, 0)))
	return f.insert(path, "dng")
}

func (f *previewFixture) insert(path, ext string) sqlcgen.MediaNode {
	f.t.Helper()
	info, err := os.Stat(path)
	require.NoError(f.t, err)
	var node sqlcgen.MediaNode
	require.NoError(f.t, f.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		uuid, err := clock.NewV7()
		if err != nil {
			return err
		}
		node, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid: uuid.String(), StorageLocationID: f.archID, FilePath: path, FileName: filepath.Base(path),
			FileExt: ext, SizeBytes: info.Size(), MtimeUnix: shot,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			CapturedAtUnix: sql.NullInt64{Int64: shot, Valid: true},
			CameraMake:     sql.NullString{String: "Nikon", Valid: true},
			CameraModel:    sql.NullString{String: "Z 6", Valid: true},
		})
		if err != nil {
			return err
		}
		return q.SetNodeCaptureUTCOffset(context.Background(), sqlcgen.SetNodeCaptureUTCOffsetParams{
			ID: node.ID, CaptureUtcOffsetMin: sql.NullInt64{Int64: 120, Valid: true},
		})
	}))
	return f.node(node.ID)
}

func (f *previewFixture) locate(id int64, lat, lon float64) {
	f.t.Helper()
	require.NoError(f.t, f.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		return q.SetUserNodeLocation(context.Background(), sqlcgen.SetUserNodeLocationParams{
			NodeID: id, Lat: lat, Lon: lon, SetByUserID: sql.NullInt64{Int64: f.userID, Valid: true},
		})
	}))
}

func fileHash(t *testing.T, path string) string {
	t.Helper()
	file, err := os.Open(path)
	require.NoError(t, err)
	defer func() { _ = file.Close() }()
	hash, err := hashing.FullHash(file)
	require.NoError(t, err)
	return hash
}

func tags(t *testing.T, path string) string {
	t.Helper()
	return exiftool(t, "-n", "-s3", "-EXIF:DateTimeOriginal", "-EXIF:OffsetTimeOriginal",
		"-EXIF:Make", "-EXIF:Model", "-Composite:GPSLatitude", "-Composite:GPSLongitude", "-EXIF:Orientation", path)
}

func TestWorkerPublishesARawPreview(t *testing.T) {
	t.Parallel()
	requireExiftool(t)
	f := newPreviewFixture(t, probe.New())
	src := f.raw("a.dng", 2400, 1600, "6")
	f.locate(src.ID, -33.5, 18.4)
	before := fileHash(t, src.FilePath)

	f.choose(src.ID, publish.ActionPublish)
	f.pass()
	path := f.day("a.jpg")
	f.assertPublished(src.ID, path, "PREVIEW")
	assert.Equal(t, "2025:06:02 01:30:00\n+02:00\nNikon\nZ 6\n-33.5\n18.4\n6", tags(t, path))
	assert.Equal(t, "jpg", f.node(f.row(src.ID).CopyNodeID.Int64).FileExt)
	assert.Equal(t, before, fileHash(t, src.FilePath), "the RAW is unchanged")

	written := fileHash(t, path)
	require.NoError(t, f.w.Pass(context.Background(), true))
	assert.Equal(t, written, fileHash(t, path), "nothing changed, so nothing is rewritten")

	// A corrected location rewrites it at the same path.
	f.locate(src.ID, 48.1, 11.5)
	require.NoError(t, f.w.Pass(context.Background(), true))
	f.assertPublished(src.ID, path, "PREVIEW")
	assert.Contains(t, tags(t, path), "\n48.1\n11.5\n6")
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Greater(t, info.ModTime().Unix(), int64(shot), "a rewrite shows in the mtime")

	// So do a corrected camera and capture offset.
	require.NoError(t, f.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		if err := q.SetNodeCameraModel(context.Background(), sqlcgen.SetNodeCameraModelParams{
			ID: src.ID, CameraModel: sql.NullString{String: "Z 8", Valid: true},
		}); err != nil {
			return err
		}
		return q.SetNodeCaptureUTCOffset(context.Background(), sqlcgen.SetNodeCaptureUTCOffsetParams{
			ID: src.ID, CaptureUtcOffsetMin: sql.NullInt64{Int64: 60, Valid: true},
		})
	}))
	require.NoError(t, f.w.Pass(context.Background(), true))
	f.assertPublished(src.ID, path, "PREVIEW")
	assert.Equal(t, "2025:06:02 00:30:00\n+01:00\nNikon\nZ 8\n48.1\n11.5\n6", tags(t, path))

	f.choose(src.ID, publish.ActionUnpublish)
	f.pass()
	f.assertRemoved(src.ID)
	assert.Equal(t, before, fileHash(t, src.FilePath))
}

func TestWorkerDoesNotTurnAPreviewTwice(t *testing.T) {
	t.Parallel()
	requireExiftool(t)
	f := newPreviewFixture(t, probe.New())
	// The camera already turned the preview's pixels.
	src := f.raw("a.dng", 1600, 2400, "6")
	f.choose(src.ID, publish.ActionPublish)
	f.pass()
	assert.Equal(t, "1", exiftool(t, "-n", "-s3", "-EXIF:Orientation", f.day("a.jpg")))
}

func TestWorkerHoldsBackASmallPreview(t *testing.T) {
	t.Parallel()
	requireExiftool(t)
	f := newPreviewFixture(t, probe.New())
	src := f.raw("a.dng", 1600, 1200, "")
	f.choose(src.ID, publish.ActionPublish)
	f.pass()
	row := f.row(src.ID)
	assert.Equal(t, publish.StateRemoved, row.State)
	assert.Equal(t, "awaiting export: the embedded preview is 1600 px on its long edge, below the minimum of 2000 px", row.Error)
	assert.Empty(t, f.files())
	assert.Zero(t, f.dirty())

	// Lowering the setting publishes it without anything else changing.
	f.edge = 1600
	f.pass()
	f.assertPublished(src.ID, f.day("a.jpg"), "PREVIEW")

	written := fileHash(t, f.day("a.jpg"))
	f.edge = 1500
	f.pass()
	assert.Equal(t, written, fileHash(t, f.day("a.jpg")), "a preview that still qualifies is not rewritten")

	f.edge = 2000
	f.pass()
	assert.Empty(t, f.files())
	assert.Contains(t, f.row(src.ID).Error, "awaiting export")
}

func TestWorkerCameraJPEGWins(t *testing.T) {
	t.Parallel()
	requireExiftool(t)
	f := newPreviewFixture(t, probe.New())
	src := f.raw("a.dng", 2400, 1600, "")
	f.choose(src.ID, publish.ActionPublish)
	f.pass()
	f.assertPublished(src.ID, f.day("a.jpg"), "PREVIEW")

	// A camera JPEG that appears later replaces the preview.
	shotJPEG := f.source("a-cam.jpg", "camera jpeg")
	f.edgeTo(src.ID, shotJPEG.ID, "CAMERA_PAIR")
	f.choose(src.ID, publish.ActionPublish)
	f.pass()
	assert.Equal(t, publish.StateRemoved, f.row(src.ID).State)
	f.assertPublished(shotJPEG.ID, f.day("a-cam.jpg"), "LINK")
}

func TestWorkerEditReplacesAPreview(t *testing.T) {
	t.Parallel()
	requireExiftool(t)
	f := newPreviewFixture(t, probe.New())
	src := f.raw("a.dng", 2400, 1600, "")
	f.choose(src.ID, publish.ActionPublish)
	f.pass()

	edit := f.source("a_edit_1.jpg", "edit")
	f.edgeTo(src.ID, edit.ID, "DERIVED_FROM")
	f.choose(src.ID, publish.ActionPublish)
	f.pass()
	assert.Equal(t, publish.StateRemoved, f.row(src.ID).State)
	f.assertPublished(edit.ID, f.day("a_edit_1.jpg"), "LINK")
}

func TestWorkerPreviewNeedsExiftool(t *testing.T) {
	t.Parallel()
	f := newPreviewFixture(t, &probe.Prober{})
	path := filepath.Join(f.archive, "a.dng")
	require.NoError(t, os.WriteFile(path, jpegBytes(t, 32, 24), 0o644))
	src := f.insert(path, "dng")
	f.choose(src.ID, publish.ActionPublish)
	f.pass()
	row := f.row(src.ID)
	assert.Equal(t, publish.StateFailed, row.State)
	assert.Equal(t, "cannot publish a RAW preview: exiftool is not installed", row.Error)
	assert.Empty(t, f.files())
}

func TestWorkerRecoversAPreviewFromACrash(t *testing.T) {
	t.Parallel()
	requireExiftool(t)
	for _, step := range []string{"reserved", "staged", "placed"} {
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			f := newPreviewFixture(t, probe.New())
			src := f.raw("a.dng", 2400, 1600, "")
			f.w.SetStep(func(name string) error {
				if name == step {
					return os.ErrDeadlineExceeded
				}
				return nil
			})
			f.choose(src.ID, publish.ActionPublish)
			require.Error(t, f.w.Pass(context.Background(), false))
			f.w.SetStep(func(string) error { return nil })
			f.pass()
			f.assertPublished(src.ID, f.day("a.jpg"), "PREVIEW")
		})
	}
}

func (f *previewFixture) edgeTo(source, target int64, relationship string) {
	f.t.Helper()
	require.NoError(f.t, f.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		_, err := q.CreateMediaEdge(context.Background(), sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: source, TargetNodeID: target, RelationshipType: relationship,
			Confidence: 1, Tier: 2, Resolver: "filename_stem", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	}))
}
