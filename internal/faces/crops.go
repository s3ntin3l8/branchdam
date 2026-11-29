package faces

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/thumbs"
)

// CropEdgePx is the longest edge of a stored face crop.
const CropEdgePx = 256

// Crops stores face crops as JPEG files under <thumbnail cache>/faces,
// sharded by appearance id. Like the thumbnail cache this is app state on
// the /data volume, outside storage.Guard; source media is only ever read.
type Crops struct {
	root string
}

// NewCrops returns a crop store rooted at dir (normally
// filepath.Join(thumbnails.cacheDir, "faces")).
func NewCrops(dir string) *Crops { return &Crops{root: dir} }

// Path is where the crop of appearance id lives.
func (c *Crops) Path(id int64) string {
	return filepath.Join(c.root, fmt.Sprintf("%02x", id%256), strconv.FormatInt(id, 10)+".jpg")
}

// Write stores a crop atomically (temp file, rename).
func (c *Crops) Write(id int64, data []byte) error {
	p := c.Path(id)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), "crop-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	return os.Rename(name, p)
}

// Delete removes crops; a missing file is fine. It tries every id and
// returns the other failures joined, for the caller to log (a crop the
// startup sweep will retry).
func (c *Crops) Delete(ids ...int64) error {
	var errs []error
	for _, id := range ids {
		if err := os.Remove(c.Path(id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// List returns the appearance ids that have a crop on disk.
func (c *Crops) List() ([]int64, error) {
	var ids []int64
	err := filepath.WalkDir(c.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() || filepath.Ext(p) != ".jpg" {
			return nil
		}
		if id, err := strconv.ParseInt(strings.TrimSuffix(d.Name(), ".jpg"), 10, 64); err == nil {
			ids = append(ids, id)
		}
		return nil
	})
	return ids, err
}

// DeleteAll removes the whole crop directory (wipe).
func (c *Crops) DeleteAll() error { return os.RemoveAll(c.root) }

// Crop cuts the face in box (fractions of img) out of img with a margin
// of half the face size on each side, square, scaled to CropEdgePx, as JPEG.
func Crop(img image.Image, box NormBox) ([]byte, error) {
	b := img.Bounds()
	w, h := float64(b.Dx()), float64(b.Dy())
	x1, y1, x2, y2 := box.X1*w, box.Y1*h, box.X2*w, box.Y2*h
	side := max(x2-x1, y2-y1) * 2
	cx, cy := (x1+x2)/2, (y1+y2)/2
	r := image.Rect(int(cx-side/2), int(cy-side/2), int(cx+side/2), int(cy+side/2)).Add(b.Min).Intersect(b)
	if r.Empty() {
		return nil, errors.New("faces: empty crop")
	}
	sub, ok := img.(interface {
		SubImage(image.Rectangle) image.Image
	})
	if !ok {
		return nil, errors.New("faces: image cannot be cropped")
	}
	scaled := thumbs.ScaleToMaxEdge(sub.SubImage(r), CropEdgePx)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, scaled, &jpeg.Options{Quality: 85}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
