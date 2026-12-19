package thumbs

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"

	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

// Contact sheet limits: at most SheetMaxColumns cells per row, each frame
// scaled to at most SheetCellMaxEdge on its long edge, JPEG quality
// SheetJPEGQuality.
const (
	SheetMaxColumns  = 4
	SheetCellMaxEdge = 384
	SheetJPEGQuality = 80
)

// SheetFrame is one frame of a contact sheet and the time it was taken at.
type SheetFrame struct {
	Image image.Image
	Ms    int64
}

// SheetLayout is the geometry of a contact sheet: Cells[i] is where frame i
// goes, in row-major order, and every cell is CellW by CellH.
type SheetLayout struct {
	Cols, Rows   int
	CellW, CellH int
	Width        int
	Height       int
	Cells        []image.Rectangle
}

// LayoutSheet places n cells of cellW by cellH in a grid of at most
// SheetMaxColumns columns, filled left to right then top to bottom. Fewer
// frames than SheetMaxColumns make a single row.
func LayoutSheet(n, cellW, cellH int) SheetLayout {
	if n < 1 || cellW < 1 || cellH < 1 {
		return SheetLayout{}
	}
	cols := min(n, SheetMaxColumns)
	rows := (n + cols - 1) / cols
	l := SheetLayout{
		Cols: cols, Rows: rows, CellW: cellW, CellH: cellH,
		Width: cols * cellW, Height: rows * cellH,
		Cells: make([]image.Rectangle, n),
	}
	for i := range n {
		x, y := (i%cols)*cellW, (i/cols)*cellH
		l.Cells[i] = image.Rect(x, y, x+cellW, y+cellH)
	}
	return l
}

// labelFace is the bitmap font the time labels are drawn in: no font files
// to load, legible at the 7x13 size.
var labelFace = basicfont.Face7x13

// labelStrip is the contrasting strip inside the bottom of cell that holds
// the time label: the font's line height plus a pixel of padding above and
// below, full cell width, clipped to the cell.
func labelStrip(cell image.Rectangle) image.Rectangle {
	h := labelFace.Metrics().Height.Ceil() + 2
	r := image.Rect(cell.Min.X, cell.Max.Y-h, cell.Max.X, cell.Max.Y)
	return r.Intersect(cell)
}

// labelOrigin is the text baseline start for label inside strip: left
// padded by 4 px, baseline one pixel above the strip's descent.
func labelOrigin(strip image.Rectangle) image.Point {
	return image.Pt(strip.Min.X+4, strip.Max.Y-1-labelFace.Descent)
}

// FormatSheetTime renders milliseconds as m:ss.s (minutes unpadded, tenths
// truncated), for example 83450 as 1:23.4. A negative value reads as zero.
func FormatSheetTime(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	return fmt.Sprintf("%d:%02d.%d", ms/60000, ms/1000%60, ms/100%10)
}

// ComposeSheet scales each frame to SheetCellMaxEdge, lays them out per
// LayoutSheet (cell size is the largest scaled frame, each frame centred on
// a black cell), draws each frame's time on a contrasting strip inside its
// cell and encodes the sheet as a JPEG.
func ComposeSheet(frames []SheetFrame) ([]byte, error) {
	if len(frames) == 0 {
		return nil, errors.New("thumbs: contact sheet needs at least one frame")
	}
	scaled := make([]image.Image, len(frames))
	cellW, cellH := 1, 1
	for i, f := range frames {
		if f.Image == nil {
			return nil, errors.New("thumbs: contact sheet frame has no image")
		}
		scaled[i] = scaleToMaxEdge(f.Image, SheetCellMaxEdge)
		b := scaled[i].Bounds()
		cellW, cellH = max(cellW, b.Dx()), max(cellH, b.Dy())
	}
	layout := LayoutSheet(len(frames), cellW, cellH)
	sheet := image.NewRGBA(image.Rect(0, 0, layout.Width, layout.Height))
	draw.Draw(sheet, sheet.Bounds(), image.NewUniform(color.Black), image.Point{}, draw.Src)
	for i, img := range scaled {
		cell := layout.Cells[i]
		b := img.Bounds()
		at := image.Pt(cell.Min.X+(cellW-b.Dx())/2, cell.Min.Y+(cellH-b.Dy())/2)
		draw.Draw(sheet, image.Rectangle{Min: at, Max: at.Add(b.Size())}, img, b.Min, draw.Src)
		strip := labelStrip(cell)
		draw.Draw(sheet, strip, image.NewUniform(color.RGBA{A: 200}), image.Point{}, draw.Over)
		d := font.Drawer{
			Dst:  sheet,
			Src:  image.NewUniform(color.White),
			Face: labelFace,
			Dot:  fixed.P(labelOrigin(strip).X, labelOrigin(strip).Y),
		}
		d.DrawString(FormatSheetTime(frames[i].Ms))
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, sheet, &jpeg.Options{Quality: SheetJPEGQuality}); err != nil {
		return nil, fmt.Errorf("thumbs: encode contact sheet: %w", err)
	}
	return buf.Bytes(), nil
}
