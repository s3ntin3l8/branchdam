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

// Most corrections need only a small circle around the place centre.
const defaultOverrideRadiusKm = 1.0

// Cap curated radii to catch typos that would relabel a large area.
const maxOverrideRadiusKm = 5.0

// overrideSkipKm is how close a place of the country the polygon gives a
// point must be for a curated override to stand down. An override names the
// place it corrects; it must not re-label the centre of the twin town
// across the border, which keeps the country the polygon gives it. In the
// current dataset the nearest place of the polygon country is 464 m from the
// closest curated place, so 250 m stands down for a twin town's own centre
// and never for a curated one.
const overrideSkipKm = 0.25

//go:embed data/overrides.tsv.gz
var overridesGz []byte

type override struct {
	entry
	radiusKm float64
}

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
		if len(f) != 4 && len(f) != 5 {
			return fmt.Errorf("geo: malformed override %q", line)
		}
		lat, err1 := strconv.ParseFloat(f[1], 64)
		lon, err2 := strconv.ParseFloat(f[2], 64)
		if err1 != nil || err2 != nil || !Valid(lat, lon) || idx.countries[f[3]] == "" {
			return fmt.Errorf("geo: invalid override %q", line)
		}
		radiusKm := defaultOverrideRadiusKm
		if len(f) == 5 {
			radiusKm, err = strconv.ParseFloat(f[4], 64)
			if err != nil || radiusKm <= 0 || radiusKm > maxOverrideRadiusKm || math.IsNaN(radiusKm) {
				return fmt.Errorf("geo: invalid override radius %q", line)
			}
		}
		// Curated rows must still identify a place in this dataset after
		// a rebuild; a stale coordinate should fail Ready, not move a border.
		found := false
		for _, i := range idx.cells[cellOf(lat, lon)] {
			e := idx.entries[i]
			if e.name == f[0] && e.lat == lat && e.lon == lon && e.cc == f[3] {
				idx.overrides = append(idx.overrides, override{entry: e, radiusKm: radiusKm})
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

// overrideCountry returns the curated country code for a point, or "" to keep
// the country the polygon gives it. The nearest override whose circle
// contains the point wins; equal distances retain the curated table order.
//
// An override stands down where the polygon country has a place of its own
// within overrideSkipKm: the curated correction names the place it lists and
// corrects that place's country, so it must not re-label the centre of the
// twin town across the border, which keeps the country the polygon gives it.
func (idx *index) overrideCountry(lat, lon float64, polyCC string) string {
	latR, lonR := lat*math.Pi/180, lon*math.Pi/180
	cosLat := math.Cos(latR)
	cc, nearest := "", math.MaxFloat64
	for _, e := range idx.overrides {
		km := haversineRad(latR, cosLat, lonR, e.latRads, e.cosLat, e.lonRads)
		// Equal distances retain curated table order, deterministically.
		if km <= e.radiusKm && km < nearest {
			cc, nearest = e.cc, km
		}
	}
	if cc == "" || cc == polyCC {
		return cc
	}
	if idx.hasPlaceOfCountry(lat, lon, polyCC, overrideSkipKm) {
		return ""
	}
	return cc
}

// hasPlaceOfCountry reports whether a place of the given country lies within
// maxKm of the point. The cells are a degree wide, so the neighbourhood
// scanned is generous and the distance test decides.
func (idx *index) hasPlaceOfCountry(lat, lon float64, cc string, maxKm float64) bool {
	latR, lonR := lat*math.Pi/180, lon*math.Pi/180
	cosLat := math.Cos(latR)
	// A bounding box around the point keeps the distance test cheap: the
	// longitude is wrapped, so the antimeridian does not hide a neighbour.
	dLat := maxKm / 111.0
	dLon := maxKm / (111.32 * math.Max(math.Cos(lat*math.Pi/180), 0.01))
	c := cellOf(lat, lon)
	for dLa := -1; dLa <= 1; dLa++ {
		for dLo := -1; dLo <= 1; dLo++ {
			for _, i := range idx.cells[cell{c.lat + dLa, wrapLonCell(c.lon + dLo)}] {
				e := &idx.entries[i]
				if e.cc != cc {
					continue
				}
				d := math.Abs(e.lon - lon)
				if d > 180 {
					d = 360 - d
				}
				if math.Abs(e.lat-lat) > dLat || d > dLon {
					continue
				}
				if haversineRad(latR, cosLat, lonR, e.latRads, e.cosLat, e.lonRads) <= maxKm {
					return true
				}
			}
		}
	}
	return false
}
