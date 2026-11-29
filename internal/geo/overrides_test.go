package geo

import (
	"bytes"
	"compress/gzip"
	"math"
	"strings"
	"testing"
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
		{"empty curated list", "#header\n", ""},
		{"bad columns", "Konstanz\t47.6603\t9.1758", "malformed override"},
		{"bad latitude", "Konstanz\tno\t9.1758\tDE", "invalid override"},
		{"NaN", "Konstanz\tNaN\t9.1758\tDE", "invalid override"},
		{"infinite longitude", "Konstanz\t47.6603\tInf\tDE", "invalid override"},
		{"out of range", "Konstanz\t91\t9.1758\tDE", "invalid override"},
		{"unknown country", "Konstanz\t47.6603\t9.1758\tZZ", "invalid override"},
		{"stale place", "Konstanz\t47.6604\t9.1758\tDE", "no matching place"},
		{"wrong country", "Konstanz\t47.6603\t9.1758\tCH", "no matching place"},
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

func TestOverrideNearestAndRadius(t *testing.T) {
	makeEntry := func(lon float64, cc string) entry {
		return entry{lat: 10, lon: lon, cc: cc, latRads: 10 * math.Pi / 180,
			cosLat: math.Cos(10 * math.Pi / 180), lonRads: lon * math.Pi / 180}
	}
	idx := &index{overrides: []entry{makeEntry(20, "DE"), makeEntry(20.005, "CH")}}
	if cc := idx.overrideCountry(10, 20.004); cc != "CH" {
		t.Fatalf("overlapping overrides = %q, want nearest CH", cc)
	}
	idx.overrides[1] = makeEntry(20, "CH")
	if cc := idx.overrideCountry(10, 20); cc != "DE" {
		t.Fatalf("tie = %q, want first DE", cc)
	}
	for _, metres := range []float64{999, 1001} {
		lat, lon := destination(10, 20, 90, metres)
		cc := idx.overrideCountry(lat, lon)
		if (cc == "DE") != (metres < 1000) {
			t.Fatalf("%v m: country = %q", metres, cc)
		}
	}
}
