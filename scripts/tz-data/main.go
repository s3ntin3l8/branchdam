// Command tz-data packs the timezone-boundary-builder release
// (https://github.com/evansiroky/timezone-boundary-builder, ODbL 1.0) into
// internal/tz/data/timezones.bin.gz, which internal/tz embeds to find the IANA
// zone at a coordinate offline:
//
//	go run ./scripts/tz-data -in combined-with-oceans.json -out internal/tz/data/timezones.bin.gz
//
// -in is the unzipped combined-with-oceans.json of the
// timezones-with-oceans.geojson.zip release asset (the "with oceans" build
// also covers open water with the Etc/GMT±N zones, so a clip shot at sea still
// resolves). Every ring is simplified with Douglas-Peucker to -tolerance
// degrees (default 0.01, about a kilometre, the same detail as the embedded
// country boundaries) and rings smaller than that are dropped. The output is the
// internal/geo/poly packed format, a zone's IANA name standing in for the
// country code. A rebuild from the same input is byte-identical.
// Run `make tz-data` and bump tz.Version when the data changes.
package main

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"

	"github.com/s3ntin3l8/branchdam/internal/geo/poly"
)

type featureCollection struct {
	Features []struct {
		Properties struct {
			TZID string `json:"tzid"`
		} `json:"properties"`
		Geometry struct {
			Type        string          `json:"type"`
			Coordinates json.RawMessage `json:"coordinates"`
		} `json:"geometry"`
	} `json:"features"`
}

func main() {
	in := flag.String("in", "", "combined-with-oceans.json from the timezone-boundary-builder release")
	out := flag.String("out", "internal/tz/data/timezones.bin.gz", "output path")
	tol := flag.Float64("tolerance", 0.01, "simplification tolerance in degrees")
	flag.Parse()
	if *in == "" {
		fmt.Fprintln(os.Stderr, "tz-data: -in is required")
		os.Exit(2)
	}
	if err := run(*in, *out, *tol); err != nil {
		fmt.Fprintln(os.Stderr, "tz-data:", err)
		os.Exit(1)
	}
}

func run(in, out string, tol float64) error {
	f, err := os.Open(in)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	var fc featureCollection
	if err := json.NewDecoder(bufio.NewReaderSize(f, 1<<20)).Decode(&fc); err != nil {
		return fmt.Errorf("decode %s: %w", in, err)
	}
	var zones []poly.Country
	totalRings := 0
	for _, ft := range fc.Features {
		if ft.Properties.TZID == "" {
			return fmt.Errorf("feature without tzid")
		}
		var polys [][][][2]float64
		switch ft.Geometry.Type {
		case "Polygon":
			var p [][][2]float64
			if err := json.Unmarshal(ft.Geometry.Coordinates, &p); err != nil {
				return fmt.Errorf("%s: %w", ft.Properties.TZID, err)
			}
			polys = [][][][2]float64{p}
		case "MultiPolygon":
			if err := json.Unmarshal(ft.Geometry.Coordinates, &polys); err != nil {
				return fmt.Errorf("%s: %w", ft.Properties.TZID, err)
			}
		default:
			return fmt.Errorf("%s: unsupported geometry %q", ft.Properties.TZID, ft.Geometry.Type)
		}
		var rings [][]poly.Point
		for _, p := range polys {
			for _, ring := range p {
				pts := make([]poly.Point, len(ring))
				for i, c := range ring {
					pts[i] = poly.Point{Lon: c[0], Lat: c[1]}
				}
				if s, ok := simplifyRing(pts, tol); ok {
					rings = append(rings, s)
				}
			}
		}
		z := poly.NewCountry(ft.Properties.TZID, rings)
		if len(z.Rings) == 0 {
			continue
		}
		totalRings += len(z.Rings)
		zones = append(zones, z)
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return err
	}
	o, err := os.Create(out)
	if err != nil {
		return err
	}
	defer func() { _ = o.Close() }()
	zw, err := gzip.NewWriterLevel(o, gzip.BestCompression)
	if err != nil {
		return err
	}
	bw := bufio.NewWriter(zw)
	if err := poly.Encode(bw, zones); err != nil {
		return err
	}
	if err := bw.Flush(); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "tz-data: %d zones, %d rings -> %s\n", len(zones), totalRings, out)
	return o.Close()
}

// simplifyRing reduces a closed ring with Douglas-Peucker. A ring whose
// bounding box is smaller than tol in both directions is dropped (reported as
// false), as is one that collapses below three points.
func simplifyRing(pts []poly.Point, tol float64) ([]poly.Point, bool) {
	if len(pts) > 1 && pts[0] == pts[len(pts)-1] {
		pts = pts[:len(pts)-1]
	}
	if len(pts) < 3 {
		return nil, false
	}
	minLon, maxLon, minLat, maxLat := pts[0].Lon, pts[0].Lon, pts[0].Lat, pts[0].Lat
	far := 0
	for i, p := range pts {
		minLon, maxLon = math.Min(minLon, p.Lon), math.Max(maxLon, p.Lon)
		minLat, maxLat = math.Min(minLat, p.Lat), math.Max(maxLat, p.Lat)
		if dist(p, pts[0]) > dist(pts[far], pts[0]) {
			far = i
		}
	}
	if maxLon-minLon < tol && maxLat-minLat < tol {
		return nil, false
	}
	// Split the closed ring at the point farthest from the first, then simplify
	// the two open halves.
	keep := make([]bool, len(pts))
	keep[0], keep[far] = true, true
	dp(pts, 0, far, tol, keep)
	second := append(append([]poly.Point{}, pts[far:]...), pts[0])
	keep2 := make([]bool, len(second))
	keep2[0], keep2[len(second)-1] = true, true
	dp(second, 0, len(second)-1, tol, keep2)
	var res []poly.Point
	for i, p := range pts[:far] {
		if keep[i] {
			res = append(res, p)
		}
	}
	for i, p := range second[:len(second)-1] {
		if keep2[i] {
			res = append(res, p)
		}
	}
	if len(res) < 3 {
		return nil, false
	}
	return res, true
}

func dist(a, b poly.Point) float64 { return math.Hypot(a.Lon-b.Lon, a.Lat-b.Lat) }

// dp marks the points of pts[lo..hi] a simplified polyline must keep.
func dp(pts []poly.Point, lo, hi int, tol float64, keep []bool) {
	type span struct{ lo, hi int }
	stack := []span{{lo, hi}}
	for len(stack) > 0 {
		s := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if s.hi <= s.lo+1 {
			continue
		}
		idx, maxD := -1, tol
		for i := s.lo + 1; i < s.hi; i++ {
			if d := segDist(pts[i], pts[s.lo], pts[s.hi]); d > maxD {
				idx, maxD = i, d
			}
		}
		if idx < 0 {
			continue
		}
		keep[idx] = true
		stack = append(stack, span{s.lo, idx}, span{idx, s.hi})
	}
}

// segDist is the distance of p from the segment a-b, in degrees.
func segDist(p, a, b poly.Point) float64 {
	dx, dy := b.Lon-a.Lon, b.Lat-a.Lat
	l2 := dx*dx + dy*dy
	if l2 == 0 {
		return dist(p, a)
	}
	t := math.Max(0, math.Min(1, ((p.Lon-a.Lon)*dx+(p.Lat-a.Lat)*dy)/l2))
	return math.Hypot(p.Lon-(a.Lon+t*dx), p.Lat-(a.Lat+t*dy))
}
