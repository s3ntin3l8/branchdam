package thumbs

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLayoutSheet(t *testing.T) {
	cases := []struct {
		n          int
		cols, rows int
	}{{1, 1, 1}, {3, 3, 1}, {4, 4, 1}, {5, 4, 2}, {9, 4, 3}, {12, 4, 3}}
	for _, tc := range cases {
		l := LayoutSheet(tc.n, 100, 50)
		assert.Equal(t, tc.cols, l.Cols, "n=%d", tc.n)
		assert.Equal(t, tc.rows, l.Rows, "n=%d", tc.n)
		assert.Equal(t, tc.cols*100, l.Width)
		assert.Equal(t, tc.rows*50, l.Height)
		require.Len(t, l.Cells, tc.n)
	}
	l := LayoutSheet(6, 100, 50)
	assert.Equal(t, image.Rect(0, 0, 100, 50), l.Cells[0])
	assert.Equal(t, image.Rect(300, 0, 400, 50), l.Cells[3])
	assert.Equal(t, image.Rect(0, 50, 100, 100), l.Cells[4], "fifth cell wraps to the second row")
	assert.Equal(t, image.Rect(100, 50, 200, 100), l.Cells[5])
	assert.Empty(t, LayoutSheet(0, 100, 50).Cells)
}

func TestLabelStripInsideCellBottom(t *testing.T) {
	cell := image.Rect(100, 50, 200, 150)
	strip := labelStrip(cell)
	assert.True(t, strip.In(cell), "strip %v must stay inside cell %v", strip, cell)
	assert.Equal(t, cell.Max.Y, strip.Max.Y, "strip hugs the cell's bottom edge")
	assert.Equal(t, cell.Dx(), strip.Dx())
	assert.GreaterOrEqual(t, strip.Dy(), labelFace.Metrics().Height.Ceil())
	origin := labelOrigin(strip)
	assert.True(t, origin.In(strip), "baseline origin %v inside strip %v", origin, strip)

	tiny := image.Rect(0, 0, 10, 4)
	assert.True(t, labelStrip(tiny).In(tiny), "strip is clipped to a small cell")
}

func TestFormatSheetTime(t *testing.T) {
	assert.Equal(t, "0:00.0", FormatSheetTime(0))
	assert.Equal(t, "0:01.5", FormatSheetTime(1500))
	assert.Equal(t, "0:59.9", FormatSheetTime(59999))
	assert.Equal(t, "1:23.4", FormatSheetTime(83450))
	assert.Equal(t, "12:00.0", FormatSheetTime(720000))
	assert.Equal(t, "0:00.0", FormatSheetTime(-5))
}

func solid(w, h int, c color.Color) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), image.NewUniform(c), image.Point{}, draw.Src)
	return img
}

func TestComposeSheet(t *testing.T) {
	frames := []SheetFrame{
		{Image: solid(768, 432, color.RGBA{R: 255, A: 255}), Ms: 0},
		{Image: solid(768, 432, color.RGBA{G: 255, A: 255}), Ms: 1500},
		{Image: solid(768, 432, color.RGBA{B: 255, A: 255}), Ms: 3000},
		{Image: solid(768, 432, color.RGBA{R: 255, G: 255, A: 255}), Ms: 4500},
		{Image: solid(768, 432, color.RGBA{R: 255, B: 255, A: 255}), Ms: 6000},
	}
	data, err := ComposeSheet(frames)
	require.NoError(t, err)
	img, err := jpeg.Decode(bytes.NewReader(data))
	require.NoError(t, err)

	// 768x432 scales to 384x216; four columns, two rows.
	assert.Equal(t, image.Rect(0, 0, 4*384, 2*216), img.Bounds())

	layout := LayoutSheet(len(frames), 384, 216)
	strip := labelStrip(layout.Cells[1])
	// Away from the strip a cell keeps its frame's colour (green).
	mid := img.At(layout.Cells[1].Min.X+192, layout.Cells[1].Min.Y+50)
	_, g, _, _ := mid.RGBA()
	assert.Greater(t, g>>8, uint32(200), "frame pixel preserved above the strip")
	// The strip is dark with bright label pixels drawn into it.
	var dark, bright int
	for y := strip.Min.Y; y < strip.Max.Y; y++ {
		for x := strip.Min.X; x < strip.Max.X; x++ {
			r, gg, b, _ := img.At(x, y).RGBA()
			lum := (r + gg + b) / 3 >> 8
			if lum < 80 {
				dark++
			}
			if lum > 180 {
				bright++
			}
		}
	}
	assert.Greater(t, dark, strip.Dx()*strip.Dy()/2, "strip is a dark band")
	assert.Greater(t, bright, 10, "label text is drawn inside the strip")
	// The unused slot after the last frame (second row, column 2) stays black.
	r, gg, b, _ := img.At(384+190, 216+100).RGBA()
	assert.Less(t, (r+gg+b)/3>>8, uint32(20))
}

func TestComposeSheetMixedSizes(t *testing.T) {
	data, err := ComposeSheet([]SheetFrame{
		{Image: solid(100, 50, color.White), Ms: 0},
		{Image: solid(50, 100, color.White), Ms: 10},
	})
	require.NoError(t, err)
	img, err := jpeg.Decode(bytes.NewReader(data))
	require.NoError(t, err)
	assert.Equal(t, image.Rect(0, 0, 200, 100), img.Bounds(), "cells grow to the largest frame")

	_, err = ComposeSheet(nil)
	assert.Error(t, err)
}
