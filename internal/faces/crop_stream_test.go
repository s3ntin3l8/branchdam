package faces

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"os"
	"testing"
)

// shades returns one flat grey frame per call, brighter each time.
type shades struct{ *world }

func (shades) Duration(context.Context, string) float64 { return 30 }

func (shades) VideoFrame(_ context.Context, _ string, sec float64, _ int) ([]byte, error) {
	img := image.NewGray(image.Rect(0, 0, 100, 100))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.Gray{Y: uint8(40 + 6*int(sec))}), image.Point{}, draw.Src)
	var buf bytes.Buffer
	err := jpeg.Encode(&buf, img, nil)
	return buf.Bytes(), err
}

// scored finds one person whose score peaks in the second frame.
type scored struct {
	*world
	n *int
}

func (s scored) Detect(context.Context, []byte) ([]Detection, error) {
	score := []float64{0.8, 0.95, 0.9}[*s.n%3]
	*s.n++
	return []Detection{{Box: Box{X1: 20, Y1: 20, X2: 60, Y2: 60}, Score: score, Embedding: person(1, 0)}}, nil
}

func TestCropComesFromTheBestFrame(t *testing.T) {
	e := newEnv(t)
	id, _ := e.node(".mp4", e.locID, []int{1})
	n := 0
	w := e.worker(WithFrameSource(shades{e.world}), WithDetector(func(Config) Detector { return scored{e.world, &n} }))
	if _, err := w.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	ids, err := e.crops.List()
	if err != nil || len(ids) != 1 {
		t.Fatalf("crops %v, %v for node %d; want one", ids, err, id)
	}
	data, err := os.ReadFile(e.crops.Path(ids[0]))
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	// Frames are sampled 10 s apart from a 30 s clip; the middle one is
	// brighter than the first and darker than the last.
	ts := PlanTimestamps(30, 10, 20)
	want := 40 + 6*int(ts[1])
	got := int(color.GrayModel.Convert(img.At(img.Bounds().Dx()/2, img.Bounds().Dy()/2)).(color.Gray).Y)
	if got < want-4 || got > want+4 {
		t.Errorf("crop grey %d, want about %d (frames at %v)", got, want, ts)
	}
}
