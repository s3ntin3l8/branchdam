package main

// A minimal reader for the two files a Natural Earth shapefile ships with:
// the geometry (.shp) and the attributes (.dbf). Only what the admin-0
// countries file needs is implemented, so the generator needs no dependency.

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/geo/poly"
)

// shapeTypePolygon is the ESRI shape type of a polygon record.
const shapeTypePolygon = 5

// shape is one polygon record: its rings, each a closed sequence of points.
type shape struct {
	rings [][]poly.Point
}

// readShapes reads every polygon record of an ESRI shapefile.
func readShapes(path string) ([]shape, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) < 100 {
		return nil, fmt.Errorf("%s: too short to be a shapefile", path)
	}
	if binary.BigEndian.Uint32(data[0:4]) != 9994 {
		return nil, fmt.Errorf("%s: not a shapefile", path)
	}
	fileLen := int(binary.BigEndian.Uint32(data[24:28])) * 2
	if fileLen > len(data) {
		fileLen = len(data)
	}
	var shapes []shape
	for off := 100; off+8 <= fileLen; {
		contentLen := int(binary.BigEndian.Uint32(data[off+4:off+8])) * 2
		start := off + 8
		end := start + contentLen
		if end > len(data) {
			return nil, fmt.Errorf("%s: truncated record at %d", path, off)
		}
		off = end
		content := data[start:end]
		// The shape type comes first: a record that is not a polygon
		// (a null shape is four bytes long) is skipped, not fatal.
		if len(content) < 4 {
			return nil, fmt.Errorf("%s: short record at %d", path, start)
		}
		if binary.LittleEndian.Uint32(content[0:4]) != shapeTypePolygon {
			continue
		}
		if len(content) < 44 {
			return nil, fmt.Errorf("%s: short record at %d", path, start)
		}
		numParts := int(int32(binary.LittleEndian.Uint32(content[36:40])))
		numPoints := int(int32(binary.LittleEndian.Uint32(content[40:44])))
		partsAt := 44
		pointsAt := partsAt + 4*numParts
		if numParts < 0 || numPoints < 0 || pointsAt+16*numPoints > len(content) {
			return nil, fmt.Errorf("%s: record at %d overruns its content", path, start)
		}
		parts := make([]int, numParts)
		for i := range parts {
			parts[i] = int(int32(binary.LittleEndian.Uint32(content[partsAt+4*i:])))
		}
		s := shape{}
		for i, from := range parts {
			to := numPoints
			if i+1 < numParts {
				to = parts[i+1]
			}
			ring := make([]poly.Point, 0, to-from)
			for p := from; p < to; p++ {
				at := pointsAt + 16*p
				ring = append(ring, poly.Point{
					Lon: math.Float64frombits(binary.LittleEndian.Uint64(content[at : at+8])),
					Lat: math.Float64frombits(binary.LittleEndian.Uint64(content[at+8 : at+16])),
				})
			}
			s.rings = append(s.rings, ring)
		}
		shapes = append(shapes, s)
	}
	if len(shapes) == 0 {
		return nil, fmt.Errorf("%s: no polygon records", path)
	}
	return shapes, nil
}

// dbfField is one column of a dBASE attribute table.
type dbfField struct {
	name   string
	length int
}

// readDBF reads the attribute table of a dBASE file. It returns the columns
// and one slice of values per record, in file order.
func readDBF(path string) ([]dbfField, [][]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	if len(data) < 32 {
		return nil, nil, fmt.Errorf("%s: too short to be a dbf file", path)
	}
	numRecords := int(int32(binary.LittleEndian.Uint32(data[4:8])))
	headerLen := int(binary.LittleEndian.Uint16(data[8:10]))
	recordLen := int(binary.LittleEndian.Uint16(data[10:12]))
	if numRecords < 0 || headerLen < 33 || recordLen < 1 || headerLen > len(data) {
		return nil, nil, fmt.Errorf("%s: broken header", path)
	}
	var fields []dbfField
	for pos := 32; pos+32 <= headerLen && data[pos] != 0x0D; pos += 32 {
		fields = append(fields, dbfField{
			name:   strings.TrimRight(string(data[pos:pos+11]), "\x00 "),
			length: int(data[pos+16]),
		})
	}
	if len(fields) == 0 {
		return nil, nil, fmt.Errorf("%s: no columns", path)
	}
	records := make([][]string, 0, numRecords)
	for i := 0; i < numRecords; i++ {
		start := headerLen + i*recordLen
		end := start + recordLen
		if end > len(data) {
			return nil, nil, fmt.Errorf("%s: truncated record %d", path, i)
		}
		rec := data[start:end]
		values := make([]string, 0, len(fields))
		at := 1 // the first byte of a record is the deletion flag
		for _, f := range fields {
			if at+f.length > len(rec) {
				return nil, nil, fmt.Errorf("%s: record %d overruns its columns", path, i)
			}
			values = append(values, strings.TrimRight(string(rec[at:at+f.length]), "\x00 "))
			at += f.length
		}
		records = append(records, values)
	}
	return fields, records, nil
}

// column returns the index of the named column.
func column(fields []dbfField, name string) (int, bool) {
	for i, f := range fields {
		if strings.EqualFold(f.name, name) {
			return i, true
		}
	}
	return 0, false
}
