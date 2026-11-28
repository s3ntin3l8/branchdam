package main

import (
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/geo/poly"
)

// writeShapefile writes a minimal shapefile holding the given records and
// returns its path.
func writeShapefile(t *testing.T, contents ...[]byte) string {
	t.Helper()
	buf := make([]byte, 100)
	binary.BigEndian.PutUint32(buf[0:4], 9994)
	binary.LittleEndian.PutUint32(buf[28:32], 1000)
	binary.LittleEndian.PutUint32(buf[32:36], shapeTypePolygon)
	for _, content := range contents {
		record := make([]byte, 8+len(content))
		binary.BigEndian.PutUint32(record[4:8], uint32(len(content)/2))
		copy(record[8:], content)
		buf = append(buf, record...)
	}
	binary.BigEndian.PutUint32(buf[24:28], uint32(len(buf)/2))
	path := filepath.Join(t.TempDir(), "countries.shp")
	if err := os.WriteFile(path, buf, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// polygonContent builds the content of a polygon record with the given
// rings, the way a shapefile stores them.
func polygonContent(rings ...[]poly.Point) []byte {
	numPoints := 0
	for _, ring := range rings {
		numPoints += len(ring)
	}
	content := make([]byte, 44+4*len(rings)+16*numPoints)
	binary.LittleEndian.PutUint32(content[0:4], shapeTypePolygon)
	binary.LittleEndian.PutUint32(content[36:40], uint32(len(rings)))
	binary.LittleEndian.PutUint32(content[40:44], uint32(numPoints))
	at := 44
	for i := range rings {
		offset := 0
		for j := 0; j < i; j++ {
			offset += len(rings[j])
		}
		binary.LittleEndian.PutUint32(content[at:], uint32(offset))
		at += 4
	}
	for _, ring := range rings {
		for _, p := range ring {
			binary.LittleEndian.PutUint64(content[at:], math.Float64bits(p.Lon))
			binary.LittleEndian.PutUint64(content[at+8:], math.Float64bits(p.Lat))
			at += 16
		}
	}
	return content
}

func square(lon, lat, size float64) []poly.Point {
	return []poly.Point{
		{Lon: lon, Lat: lat},
		{Lon: lon + size, Lat: lat},
		{Lon: lon + size, Lat: lat + size},
		{Lon: lon, Lat: lat + size},
		{Lon: lon, Lat: lat},
	}
}

// A record that is not a polygon (a null shape is just its four-byte
// type) is skipped, not fatal: the polygons after it are still read.
func TestReadShapesSkipsNonPolygonRecords(t *testing.T) {
	nullShape := make([]byte, 4) // shape type 0
	path := writeShapefile(t, nullShape, polygonContent(square(7.0, 47.0, 0.5)))

	shapes, err := readShapes(path)
	if err != nil {
		t.Fatalf("readShapes: %v", err)
	}
	if len(shapes) != 1 {
		t.Fatalf("got %d shapes, want 1", len(shapes))
	}
	if len(shapes[0].rings) != 1 {
		t.Fatalf("got %d rings, want 1", len(shapes[0].rings))
	}
	ring := shapes[0].rings[0]
	if len(ring) != 5 {
		t.Fatalf("got %d points, want 5", len(ring))
	}
	if ring[0] != (poly.Point{Lon: 7.0, Lat: 47.0}) {
		t.Fatalf("first point = %+v, want {7 47}", ring[0])
	}
}

// A polygon with a hole keeps both rings.
func TestReadShapesKeepsEveryRing(t *testing.T) {
	path := writeShapefile(t, polygonContent(
		square(7.0, 47.0, 1.0),
		square(7.2, 47.2, 0.2),
	))

	shapes, err := readShapes(path)
	if err != nil {
		t.Fatalf("readShapes: %v", err)
	}
	if len(shapes) != 1 {
		t.Fatalf("got %d shapes, want 1", len(shapes))
	}
	if len(shapes[0].rings) != 2 {
		t.Fatalf("got %d rings, want 2", len(shapes[0].rings))
	}
}

// A polygon record that is cut short is an error, not a silent skip.
func TestReadShapesRejectsTruncatedPolygon(t *testing.T) {
	content := polygonContent(square(7.0, 47.0, 0.5))
	path := writeShapefile(t, content[:40])

	if _, err := readShapes(path); err == nil {
		t.Fatal("readShapes accepted a truncated polygon record")
	}
}
