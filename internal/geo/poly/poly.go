// Package poly reads and writes the packed country-boundary dataset that
// internal/geo embeds as data/countries.bin.gz.
//
// The boundaries are the Natural Earth 1:10m admin-0 countries (public
// domain). The packed format stores every coordinate as an integer scaled by
// Scale and stores each ring as deltas from the previous point, so the whole
// world fits in about two megabytes.
//
// The same format is written by scripts/geo-data, so the encoder and the
// decoder cannot drift apart.
package poly

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
)

// Scale is how many integer units make one degree. 1e5 is about 1 m, far
// finer than the detail a 1:10m boundary actually resolves, and it keeps
// the packed dataset small.
const Scale = 1e5

// magic identifies the packed format, formatVersion its revision.
var magic = [4]byte{'G', 'E', 'P', '1'}

const formatVersion = 1

// maxPointsPerRing bounds a ring in a decoded dataset, so that a corrupt
// file cannot make the decoder allocate wildly. The longest ring in the
// dataset has about 16,000 points.
const maxPointsPerRing = 1 << 22

// Point is a coordinate in degrees.
type Point struct {
	Lon, Lat float64
}

// Box is a bounding box in scaled units.
type Box struct {
	MinLon, MinLat, MaxLon, MaxLat int64
}

// Contains reports whether a scaled point lies inside the box.
func (b Box) Contains(lon, lat int64) bool {
	return lon >= b.MinLon && lon <= b.MaxLon && lat >= b.MinLat && lat <= b.MaxLat
}

// Ring is one closed boundary ring. Points are longitude/latitude pairs in
// scaled units, the last point not repeating the first.
type Ring struct {
	Box    Box
	Points []int32
}

// Country is one country's boundary: its code and its rings.
//
// The rings keep the winding of the source data, which follows the
// shapefile convention: the outer rings of a country are wound one way and
// the holes in it (Lesotho inside South Africa) the other way. That is what
// lets Contains tell a hole from solid ground.
type Country struct {
	Code  string
	Box   Box
	Rings []Ring
}

// NewRing quantizes a closed ring given in degrees. A shapefile ring repeats
// its first point at the end; the duplicate is dropped. It reports false for
// a ring with fewer than three distinct points, which encloses nothing.
func NewRing(points []Point) (Ring, bool) {
	if len(points) > 1 && points[0] == points[len(points)-1] {
		points = points[:len(points)-1]
	}
	if len(points) < 3 {
		return Ring{}, false
	}
	r := Ring{Points: make([]int32, 0, len(points)*2)}
	for i, p := range points {
		lon, lat := scaleCoord(p.Lon), scaleCoord(p.Lat)
		r.Points = append(r.Points, int32(lon), int32(lat))
		if i == 0 {
			r.Box = Box{MinLon: lon, MinLat: lat, MaxLon: lon, MaxLat: lat}
			continue
		}
		r.Box.MinLon = min(r.Box.MinLon, lon)
		r.Box.MinLat = min(r.Box.MinLat, lat)
		r.Box.MaxLon = max(r.Box.MaxLon, lon)
		r.Box.MaxLat = max(r.Box.MaxLat, lat)
	}
	return r, true
}

// NewCountry builds a country from rings given in degrees, dropping rings
// that are too short to enclose anything. The rings keep their order and
// winding: the outer rings of a country and the holes in it must be wound
// the opposite way round, as the shapefile convention has it.
func NewCountry(code string, rings [][]Point) Country {
	c := Country{Code: code}
	for _, points := range rings {
		r, ok := NewRing(points)
		if !ok {
			continue
		}
		if len(c.Rings) == 0 {
			c.Box = r.Box
		} else {
			c.Box.MinLon = min(c.Box.MinLon, r.Box.MinLon)
			c.Box.MinLat = min(c.Box.MinLat, r.Box.MinLat)
			c.Box.MaxLon = max(c.Box.MaxLon, r.Box.MaxLon)
			c.Box.MaxLat = max(c.Box.MaxLat, r.Box.MaxLat)
		}
		c.Rings = append(c.Rings, r)
	}
	return c
}

// Contains reports which country holds the point given in degrees. It
// reports false when the point is in no country (open sea).
//
// A point can only be in one country: the Natural Earth boundaries do not
// overlap. The first match wins, so the answer does not depend on the order
// the countries were built in.
func Contains(countries []Country, lon, lat float64) (string, bool) {
	slon, slat := scaleCoord(lon), scaleCoord(lat)
	for i := range countries {
		c := &countries[i]
		if !c.Box.Contains(slon, slat) {
			continue
		}
		if c.contains(slon, slat) {
			return c.Code, true
		}
	}
	return "", false
}

// contains reports whether the point lies inside the country.
func (c *Country) contains(lon, lat int64) bool {
	winding := 0
	for i := range c.Rings {
		r := &c.Rings[i]
		if !r.Box.Contains(lon, lat) {
			// The ring cannot enclose the point, so it adds nothing to
			// the winding number.
			continue
		}
		winding += ringWinding(r.Points, lon, lat)
	}
	return winding != 0
}

// ringWinding returns the winding number of the closed ring around the
// point. Natural Earth winds outer rings one way and holes the other, so a
// point in a hole cancels out and counts as outside.
func ringWinding(points []int32, lon, lat int64) int {
	n := len(points) / 2
	winding := 0
	j := n - 1
	for i := 0; i < n; i++ {
		xi, yi := int64(points[2*i]), int64(points[2*i+1])
		xj, yj := int64(points[2*j]), int64(points[2*j+1])
		if yi <= lat {
			if yj > lat && isLeft(xi, yi, xj, yj, lon, lat) > 0 {
				winding++
			}
		} else {
			if yj <= lat && isLeft(xi, yi, xj, yj, lon, lat) < 0 {
				winding--
			}
		}
		j = i
	}
	return winding
}

// isLeft returns the sign of the cross product of the edge (xi,yi)-(xj,yj)
// with the vector to (px,py).
func isLeft(xi, yi, xj, yj, px, py int64) int {
	cross := (xj-xi)*(py-yi) - (px-xi)*(yj-yi)
	switch {
	case cross > 0:
		return 1
	case cross < 0:
		return -1
	default:
		return 0
	}
}

// Encode writes the packed dataset. The output is deterministic: the same
// countries always produce the same bytes.
func Encode(w io.Writer, countries []Country) error {
	sorted := make([]Country, len(countries))
	copy(sorted, countries)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Code < sorted[j].Code })
	if len(sorted) > math.MaxUint16 {
		return fmt.Errorf("poly: too many countries: %d", len(sorted))
	}
	buf := make([]byte, 0, 1<<20)
	buf = append(buf, magic[:]...)
	buf = append(buf, formatVersion)
	buf = binary.LittleEndian.AppendUint16(buf, uint16(len(sorted)))
	var err error
	for _, c := range sorted {
		if len(c.Code) > math.MaxUint8 {
			return fmt.Errorf("poly: country code too long: %q", c.Code)
		}
		buf = append(buf, byte(len(c.Code)))
		buf = append(buf, c.Code...)
		buf, err = appendBox(buf, c.Box)
		if err != nil {
			return fmt.Errorf("poly: country %q: %w", c.Code, err)
		}
		if len(c.Rings) > math.MaxUint16 {
			return fmt.Errorf("poly: too many rings for %q: %d", c.Code, len(c.Rings))
		}
		buf = binary.LittleEndian.AppendUint16(buf, uint16(len(c.Rings)))
		for _, r := range c.Rings {
			buf, err = appendBox(buf, r.Box)
			if err != nil {
				return fmt.Errorf("poly: country %q: %w", c.Code, err)
			}
			buf = binary.LittleEndian.AppendUint32(buf, uint32(len(r.Points)/2))
			var prevLon, prevLat int32
			for i := 0; i < len(r.Points); i += 2 {
				lon, lat := r.Points[i], r.Points[i+1]
				buf = appendVarint(buf, zigzag(int64(lon)-int64(prevLon)))
				buf = appendVarint(buf, zigzag(int64(lat)-int64(prevLat)))
				prevLon, prevLat = lon, lat
			}
		}
	}
	_, err = w.Write(buf)
	return err
}

// Decode reads a packed dataset.
func Decode(r io.Reader) ([]Country, error) {
	br := bufio.NewReader(r)
	head := make([]byte, 7)
	if _, err := io.ReadFull(br, head); err != nil {
		return nil, fmt.Errorf("poly: read header: %w", err)
	}
	if !bytes.Equal(head[:4], magic[:]) {
		return nil, errors.New("poly: not a country dataset")
	}
	if head[4] != formatVersion {
		return nil, fmt.Errorf("poly: unsupported format version %d", head[4])
	}
	count := int(binary.LittleEndian.Uint16(head[5:7]))
	countries := make([]Country, 0, count)
	for i := 0; i < count; i++ {
		c, err := decodeCountry(br)
		if err != nil {
			return nil, fmt.Errorf("poly: country %d: %w", i, err)
		}
		countries = append(countries, c)
	}
	return countries, nil
}

func decodeCountry(r *bufio.Reader) (Country, error) {
	codeLen, err := r.ReadByte()
	if err != nil {
		return Country{}, fmt.Errorf("read code length: %w", err)
	}
	code := make([]byte, codeLen)
	if _, err := io.ReadFull(r, code); err != nil {
		return Country{}, fmt.Errorf("read code: %w", err)
	}
	c := Country{Code: string(code)}
	if c.Box, err = readBox(r); err != nil {
		return Country{}, err
	}
	ringCount, err := readUint16(r)
	if err != nil {
		return Country{}, err
	}
	for i := 0; i < int(ringCount); i++ {
		var ring Ring
		if ring.Box, err = readBox(r); err != nil {
			return Country{}, err
		}
		pointCount, err := readUint32(r)
		if err != nil {
			return Country{}, err
		}
		if pointCount > maxPointsPerRing {
			return Country{}, fmt.Errorf("ring with %d points is not a country boundary", pointCount)
		}
		ring.Points = make([]int32, 0, 2*int(pointCount))
		var prevLon, prevLat int32
		for j := 0; j < int(pointCount); j++ {
			dLon, err := readVarint(r)
			if err != nil {
				return Country{}, err
			}
			dLat, err := readVarint(r)
			if err != nil {
				return Country{}, err
			}
			lon := prevLon + int32(unzigzag(dLon))
			lat := prevLat + int32(unzigzag(dLat))
			ring.Points = append(ring.Points, lon, lat)
			prevLon, prevLat = lon, lat
		}
		c.Rings = append(c.Rings, ring)
	}
	return c, nil
}

// appendBox appends a bounding box in the packed format.
func appendBox(buf []byte, b Box) ([]byte, error) {
	for _, v := range []int64{b.MinLon, b.MinLat, b.MaxLon, b.MaxLat} {
		if v < math.MinInt32 || v > math.MaxInt32 {
			return nil, fmt.Errorf("box value %d does not fit the packed format", v)
		}
	}
	buf = binary.LittleEndian.AppendUint32(buf, uint32(b.MinLon))
	buf = binary.LittleEndian.AppendUint32(buf, uint32(b.MinLat))
	buf = binary.LittleEndian.AppendUint32(buf, uint32(b.MaxLon))
	buf = binary.LittleEndian.AppendUint32(buf, uint32(b.MaxLat))
	return buf, nil
}

func readBox(r *bufio.Reader) (Box, error) {
	buf := make([]byte, 16)
	if _, err := io.ReadFull(r, buf); err != nil {
		return Box{}, fmt.Errorf("read box: %w", err)
	}
	return Box{
		MinLon: int64(int32(binary.LittleEndian.Uint32(buf[0:4]))),
		MinLat: int64(int32(binary.LittleEndian.Uint32(buf[4:8]))),
		MaxLon: int64(int32(binary.LittleEndian.Uint32(buf[8:12]))),
		MaxLat: int64(int32(binary.LittleEndian.Uint32(buf[12:16]))),
	}, nil
}

func readUint16(r *bufio.Reader) (uint16, error) {
	buf := make([]byte, 2)
	if _, err := io.ReadFull(r, buf); err != nil {
		return 0, fmt.Errorf("read uint16: %w", err)
	}
	return binary.LittleEndian.Uint16(buf), nil
}

func readUint32(r *bufio.Reader) (uint32, error) {
	buf := make([]byte, 4)
	if _, err := io.ReadFull(r, buf); err != nil {
		return 0, fmt.Errorf("read uint32: %w", err)
	}
	return binary.LittleEndian.Uint32(buf), nil
}

// readVarint reads one unsigned base-128 varint.
func readVarint(r *bufio.Reader) (uint64, error) {
	var v uint64
	for shift := uint(0); ; shift += 7 {
		b, err := r.ReadByte()
		if err != nil {
			return 0, fmt.Errorf("read varint: %w", err)
		}
		v |= uint64(b&0x7f) << shift
		if b < 0x80 {
			return v, nil
		}
		if shift > 63 {
			return 0, errors.New("poly: varint overflows")
		}
	}
}

// appendVarint appends one unsigned base-128 varint.
func appendVarint(buf []byte, v uint64) []byte {
	for v >= 0x80 {
		buf = append(buf, byte(v)|0x80)
		v >>= 7
	}
	return append(buf, byte(v))
}

// zigzag maps a signed value to an unsigned one, so small negatives stay
// small when they are varint encoded.
func zigzag(v int64) uint64 {
	return uint64(v<<1) ^ uint64(v>>63)
}

// unzigzag is the inverse of zigzag.
func unzigzag(v uint64) int64 {
	return int64(v>>1) ^ -int64(v&1)
}

// scaleCoord converts degrees to scaled integer units.
func scaleCoord(deg float64) int64 {
	return int64(math.Round(deg * Scale))
}
