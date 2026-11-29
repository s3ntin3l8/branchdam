package geo

import (
	"bufio"
	"bytes"
	"compress/gzip"
	_ "embed"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// A fixed, small radius corrects polygon simplification without extending a
// large city's population-based coverage across the border.
const overrideRadiusKm = 1.0

//go:embed data/overrides.tsv.gz
var overridesGz []byte

func (idx *index) parseOverrides(data []byte) error {
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("geo: open overrides: %w", err)
	}
	defer func() { _ = zr.Close() }()
	sc := bufio.NewScanner(zr)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 4 {
			return fmt.Errorf("geo: malformed override %q", line)
		}
		lat, err1 := strconv.ParseFloat(f[1], 64)
		lon, err2 := strconv.ParseFloat(f[2], 64)
		if err1 != nil || err2 != nil || !Valid(lat, lon) || idx.countries[f[3]] == "" {
			return fmt.Errorf("geo: invalid override %q", line)
		}
		// Curated rows must still identify a place in this dataset after
		// a rebuild; a stale coordinate should fail Ready, not move a border.
		found := false
		for _, i := range idx.cells[cellOf(lat, lon)] {
			e := idx.entries[i]
			if e.name == f[0] && e.lat == lat && e.lon == lon && e.cc == f[3] {
				idx.overrides = append(idx.overrides, e)
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("geo: override has no matching place: %q", line)
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("geo: read overrides: %w", err)
	}
	return nil
}

func (idx *index) overrideCountry(lat, lon float64) string {
	latR, lonR := lat*math.Pi/180, lon*math.Pi/180
	cosLat := math.Cos(latR)
	cc, nearest := "", math.MaxFloat64
	for _, e := range idx.overrides {
		km := haversineRad(latR, cosLat, lonR, e.latRads, e.cosLat, e.lonRads)
		// Equal distances retain curated table order, deterministically.
		if km <= overrideRadiusKm && km < nearest {
			cc, nearest = e.cc, km
		}
	}
	return cc
}
