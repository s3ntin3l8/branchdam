package faces

import (
	"bytes"
	"context"
	"image/jpeg"
	"math"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
)

// patchDetector reports the white patch of an otherwise black frame as a face.
type patchDetector struct{ t *testing.T }

func (patchDetector) Ping(context.Context) error { return nil }

func (d patchDetector) Detect(_ context.Context, data []byte) ([]Detection, error) {
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	if b.Dx() != 240 || b.Dy() != 320 {
		d.t.Errorf("detected frame = %dx%d, want the displayed 240x320", b.Dx(), b.Dy())
	}
	box := Box{X1: math.Inf(1), Y1: math.Inf(1)}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if r, _, _, _ := img.At(x, y).RGBA(); r > 0x8000 {
				box.X1, box.Y1 = min(box.X1, float64(x)), min(box.Y1, float64(y))
				box.X2, box.Y2 = max(box.X2, float64(x+1)), max(box.Y2, float64(y+1))
			}
		}
	}
	return []Detection{{Box: box, Score: 0.9, Embedding: person(1, 1)}}, nil
}

// The stored boxes are fractions of the picture as displayed: a clip stored
// as 320x240 with a quarter turn is scanned as 240x320. get_asset's seenBoxes
// (internal/httpapi/mcp_face_boxes.go) passes them on unconverted.
func TestSightingBoxesAreInDisplayedOrientation(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not installed")
		}
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stored, rotated := filepath.Join(root, "stored.mp4"), filepath.Join(root, "rotated.mp4")
	// A patch near the stored top left: x 20..80, y 10..50.
	for _, args := range [][]string{
		{"-f", "lavfi", "-i", "color=black:size=320x240:rate=10:duration=1", "-vf", "drawbox=x=20:y=10:w=60:h=40:color=white:t=fill", "-pix_fmt", "yuv420p", stored},
		{"-display_rotation", "90", "-i", stored, "-c", "copy", rotated},
	} {
		if out, err := exec.Command("ffmpeg", append([]string{"-v", "error", "-y"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg %v: %v %s", args, err, out)
		}
	}

	e := newEnv(t)
	ctx := context.Background()
	var locID, id int64
	e.tx(func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "rot", RootPath: root, Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "rotated", StorageLocationID: loc.ID, FilePath: rotated, FileName: "rotated.mp4", FileExt: "mp4",
			SizeBytes: 1, MtimeUnix: 1, IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
		})
		locID, id = loc.ID, n.ID
		return err
	})
	guard := storage.NewGuard([]storage.Location{{ID: locID, Name: "rot", RootPath: root, Tier: "TIER3_MASTER_ARCHIVE"}})
	prober := probe.New()
	w := NewWorker(e.db, guard, prober, thumbs.New(t.TempDir(), guard, prober, 0), e.crops, func() Config { return e.cfg }, 1, nil,
		WithDetector(func(Config) Detector { return patchDetector{t} }))
	if s, err := w.Run(ctx); err != nil || s.Done != 1 {
		t.Fatalf("Run = %+v, %v", s, err)
	}
	a := e.appearances(id)
	if len(a) != 1 {
		t.Fatalf("appearances = %+v", a)
	}
	rows, err := e.db.Reader.ListFaceAppearanceFrameBoxes(ctx, "["+itoa(a[0].ID)+"]")
	if err != nil || len(rows) != 1 {
		t.Fatalf("frame boxes = %+v, %v", rows, err)
	}
	// Turned a quarter counterclockwise, the patch is near the bottom left:
	// x 10..50 of 240, y 240..300 of 320.
	got := [4]float64{rows[0].X1, rows[0].Y1, rows[0].X2, rows[0].Y2}
	want := [4]float64{10. / 240, 240. / 320, 50. / 240, 300. / 320}
	for i := range got {
		if math.Abs(got[i]-want[i]) > 0.02 {
			t.Fatalf("box = %v, want about %v", got, want)
		}
	}
}
