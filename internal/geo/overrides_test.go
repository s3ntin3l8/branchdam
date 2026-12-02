package geo

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/geo/poly"
)

func gzipOverride(t *testing.T, rows string) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	if _, err := zw.Write([]byte(rows)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestParseOverrides(t *testing.T) {
	for _, tc := range []struct {
		name, row, wantErr string
	}{
		{"valid", "#header\n\nKonstanz\t47.6603\t9.1758\tDE\n", ""},
		{"custom radius", "Konstanz\t47.6603\t9.1758\tDE\t1.25", ""},
		{"maximum radius", "Konstanz\t47.6603\t9.1758\tDE\t5", ""},
		{"empty curated list", "#header\n", ""},
		{"bad columns", "Konstanz\t47.6603\t9.1758", "malformed override"},
		{"extra column", "Konstanz\t47.6603\t9.1758\tDE\t1.25\textra", "malformed override"},
		{"bad latitude", "Konstanz\tno\t9.1758\tDE", "invalid override"},
		{"NaN", "Konstanz\tNaN\t9.1758\tDE", "invalid override"},
		{"infinite longitude", "Konstanz\t47.6603\tInf\tDE", "invalid override"},
		{"out of range", "Konstanz\t91\t9.1758\tDE", "invalid override"},
		{"unknown country", "Konstanz\t47.6603\t9.1758\tZZ", "invalid override"},
		{"stale place", "Konstanz\t47.6604\t9.1758\tDE", "no matching place"},
		{"wrong country", "Konstanz\t47.6603\t9.1758\tCH", "no matching place"},
		{"empty radius", "Konstanz\t47.6603\t9.1758\tDE\t", "invalid override radius"},
		{"zero radius", "Konstanz\t47.6603\t9.1758\tDE\t0", "invalid override radius"},
		{"negative radius", "Konstanz\t47.6603\t9.1758\tDE\t-1", "invalid override radius"},
		{"radius above maximum", "Konstanz\t47.6603\t9.1758\tDE\t5.01", "invalid override radius"},
		{"NaN radius", "Konstanz\t47.6603\t9.1758\tDE\tNaN", "invalid override radius"},
		{"infinite radius", "Konstanz\t47.6603\t9.1758\tDE\tInf", "invalid override radius"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parse(placesGz, countriesGz, gzipOverride(t, tc.row))
			if tc.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want %q", err, tc.wantErr)
			}
		})
	}
	for _, data := range [][]byte{[]byte("not gzip"), overridesGz[:len(overridesGz)-4]} {
		if _, err := parse(placesGz, countriesGz, data); err == nil {
			t.Fatal("accepted broken override gzip")
		}
	}
}

func TestLookupOverrideRadiusAndTerritorialStance(t *testing.T) {
	lat, lon := destination(47.6603, 9.1758, 0, 250)
	for _, tc := range []struct {
		name, cc, city string
		lat, lon       float64
	}{
		{"near Konstanz", "DE", "Konstanz", lat, lon},
		{"Kreuzlingen outside correction", "CH", "Kreuzlingen", 47.6500, 9.1750},
		{"Crimea unchanged", "RU", "Taman", 45.3531, 36.4746},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, ok := Lookup(tc.lat, tc.lon)
			if !ok || p.CountryCode != tc.cc || p.City != tc.city {
				t.Fatalf("Lookup = %+v, %v; want %s/%s", p, ok, tc.cc, tc.city)
			}
		})
	}
}

func TestLookupDeepBorderOverrides(t *testing.T) {
	for _, tc := range []struct {
		name, cc string
		lat, lon float64
	}{
		{"Liubcova", "RO", 44.6589, 21.8956},
		{"Corabia", "RO", 43.7751, 24.5015},
		{"Islaz", "RO", 43.7201, 24.7644},
		{"Büsingen", "DE", 47.6964, 8.6876},
	} {
		t.Run(tc.name, func(t *testing.T) {
			check := func(t *testing.T, lat, lon float64) {
				t.Helper()
				p, ok := Lookup(lat, lon)
				if !ok || p.CountryCode != tc.cc || p.City != tc.name {
					t.Errorf("Lookup(%v, %v) = %+v, %v; want %s/%s", lat, lon, p, ok, tc.cc, tc.name)
				}
			}
			t.Run("centre", func(t *testing.T) {
				check(t, tc.lat, tc.lon)
			})
			for bearing := 0; bearing < 360; bearing += 45 {
				t.Run(fmt.Sprintf("1 km at %d degrees", bearing), func(t *testing.T) {
					lat, lon := destination(tc.lat, tc.lon, float64(bearing), 1000)
					check(t, lat, lon)
				})
			}
		})
	}
}

func TestOverrideNearestAndRadius(t *testing.T) {
	makeEntry := func(lon float64, cc string) entry {
		return entry{lat: 10, lon: lon, cc: cc, latRads: 10 * math.Pi / 180,
			cosLat: math.Cos(10 * math.Pi / 180), lonRads: lon * math.Pi / 180}
	}
	idx := &index{overrides: []override{
		{entry: makeEntry(20, "DE"), radiusKm: defaultOverrideRadiusKm},
		{entry: makeEntry(20.005, "CH"), radiusKm: 1.25},
	}}
	if cc := idx.overrideCountry(10, 20.004, "PL"); cc != "CH" {
		t.Fatalf("overlapping overrides = %q, want nearest CH", cc)
	}
	idx.overrides[1].entry = makeEntry(20, "CH")
	if cc := idx.overrideCountry(10, 20, "PL"); cc != "DE" {
		t.Fatalf("tie = %q, want first DE", cc)
	}
	for _, tc := range []struct {
		metres float64
		wantCC string
	}{
		{999, "DE"},
		{1001, "CH"},
		{1249, "CH"},
		{1251, ""},
	} {
		lat, lon := destination(10, 20, 90, tc.metres)
		cc := idx.overrideCountry(lat, lon, "PL")
		if cc != tc.wantCC {
			t.Errorf("%v m: country = %q, want %q", tc.metres, cc, tc.wantCC)
		}
	}
}

// An override that agrees with the polygon country changes nothing, and one
// that would re-label the polygon country stands down where that country
// has a place of its own nearby.
func TestOverrideStandsDownForNeighbourPlace(t *testing.T) {
	// Wervicq-Sud (FR) sits 734 m from Wervik (BE); Wervik's own centre
	// must stay Belgian.
	p, ok := Lookup(50.7807, 3.0385)
	if !ok || p.CountryCode != "BE" || p.City != "Wervik" {
		t.Fatalf("Lookup(Wervik) = %+v, %v; want BE/Wervik", p, ok)
	}
	// The curated place itself keeps its correction.
	p, ok = Lookup(50.7745, 3.0421)
	if !ok || p.CountryCode != "FR" || p.City != "Wervicq-Sud" {
		t.Fatalf("Lookup(Wervicq-Sud) = %+v, %v; want FR/Wervicq-Sud", p, ok)
	}
}

// A curated correction names the place it corrects. Its circle must not
// re-label the centre of a place the polygon already gives the right
// country to: the twin town across the border keeps its own country and
// names itself. This walks every curated place and every neighbour inside
// its circle, so the table cannot grow a row that swallows a twin town.
func TestOverrideDoesNotRelabelNeighbourPlace(t *testing.T) {
	idx, err := load()
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range idx.overrides {
		// The stand-down must never silence a curated correction: the
		// polygon country has no place of its own that close to the
		// curated place.
		polyCC, _ := poly.Contains(idx.boundaries, o.lon, o.lat)
		for _, e := range nearbyEntries(idx, o.lat, o.lon) {
			if e.cc != polyCC {
				continue
			}
			if km := DistanceKm(o.lat, o.lon, e.lat, e.lon); km <= overrideSkipKm {
				t.Errorf("override %q stands down at its own centre: %q is %.0f m away",
					o.name, e.name, km*1000)
			}
		}
		for _, e := range nearbyEntries(idx, o.lat, o.lon) {
			if e.cc == o.cc {
				continue
			}
			if DistanceKm(o.lat, o.lon, e.lat, e.lon) > o.radiusKm {
				continue
			}
			polyCC, _ := poly.Contains(idx.boundaries, e.lon, e.lat)
			if polyCC != e.cc {
				// The polygon itself names another country here: that is
				// the report's business, not the override's.
				continue
			}
			p, ok := Lookup(e.lat, e.lon)
			if !ok {
				t.Fatalf("Lookup(%v, %v) found nothing", e.lat, e.lon)
			}
			if p.CountryCode != e.cc || p.City != e.name {
				t.Errorf("override %q re-labels %q: got %s/%s, want %s/%s",
					o.name, e.name, p.CountryCode, p.City, e.cc, e.name)
			}
		}
	}
}

// nearbyEntries returns the places in the cells around a point.
func nearbyEntries(idx *index, lat, lon float64) []entry {
	c := cellOf(lat, lon)
	out := []entry{}
	for dLa := -1; dLa <= 1; dLa++ {
		for dLo := -1; dLo <= 1; dLo++ {
			for _, i := range idx.cells[cell{c.lat + dLa, wrapLonCell(c.lon + dLo)}] {
				out = append(out, idx.entries[i])
			}
		}
	}
	return out
}
