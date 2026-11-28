package poly

import (
	"bytes"
	"testing"
)

// square builds a closed ring around the given corner, counter-clockwise.
func square(minLon, minLat, maxLon, maxLat float64) []Point {
	return []Point{
		{minLon, minLat}, {maxLon, minLat}, {maxLon, maxLat}, {minLon, maxLat}, {minLon, minLat},
	}
}

// squareReversed is the same square wound the other way, as the shapefile
// convention wants for a hole.
func squareReversed(minLon, minLat, maxLon, maxLat float64) []Point {
	return []Point{
		{minLon, minLat}, {minLon, maxLat}, {maxLon, maxLat}, {maxLon, minLat}, {minLon, minLat},
	}
}

func TestEncodeDecodeRoundTrip(t *testing.T) {
	countries := []Country{
		NewCountry("DE", [][]Point{square(5, 47, 15, 55)}),
		NewCountry("FR", [][]Point{square(-5, 42, 8, 51)}),
	}
	var buf bytes.Buffer
	if err := Encode(&buf, countries); err != nil {
		t.Fatal(err)
	}
	got, err := Decode(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(countries) {
		t.Fatalf("decoded %d countries, want %d", len(got), len(countries))
	}
	// The countries are written in code order, so the result does not
	// depend on the order they were built in.
	for i, want := range countries {
		if got[i].Code != want.Code {
			t.Fatalf("country %d = %q, want %q", i, got[i].Code, want.Code)
		}
		if len(got[i].Rings) != len(want.Rings) {
			t.Fatalf("%s: decoded %d rings, want %d", want.Code, len(got[i].Rings), len(want.Rings))
		}
		if got[i].Box != want.Box {
			t.Fatalf("%s: box = %+v, want %+v", want.Code, got[i].Box, want.Box)
		}
		for j := range want.Rings {
			if len(got[i].Rings[j].Points) != len(want.Rings[j].Points) {
				t.Fatalf("%s ring %d: decoded %d points, want %d",
					want.Code, j, len(got[i].Rings[j].Points), len(want.Rings[j].Points))
			}
			for k := range want.Rings[j].Points {
				if got[i].Rings[j].Points[k] != want.Rings[j].Points[k] {
					t.Fatalf("%s ring %d point %d: decoded %d, want %d",
						want.Code, j, k, got[i].Rings[j].Points[k], want.Rings[j].Points[k])
				}
			}
		}
	}
}

func TestEncodeIsDeterministic(t *testing.T) {
	a := []Country{
		NewCountry("FR", [][]Point{square(-5, 42, 8, 51)}),
		NewCountry("DE", [][]Point{square(5, 47, 15, 55)}),
	}
	b := []Country{
		NewCountry("DE", [][]Point{square(5, 47, 15, 55)}),
		NewCountry("FR", [][]Point{square(-5, 42, 8, 51)}),
	}
	var bufA, bufB bytes.Buffer
	if err := Encode(&bufA, a); err != nil {
		t.Fatal(err)
	}
	if err := Encode(&bufB, b); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(bufA.Bytes(), bufB.Bytes()) {
		t.Fatal("Encode is not deterministic")
	}
}

func TestContains(t *testing.T) {
	// A country with a hole in it: the hole is a ring wound the other way.
	outer := square(0, 0, 10, 10)
	hole := squareReversed(4, 4, 6, 6)
	countries := []Country{
		NewCountry("XX", [][]Point{outer, hole}),
	}
	for _, tc := range []struct {
		name     string
		lon, lat float64
		want     string
	}{
		{"inside", 1, 1, "XX"},
		{"on the hole", 5, 5, ""},
		{"outside", 20, 20, ""},
		{"other side", -1, 5, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := Contains(countries, tc.lon, tc.lat)
			if ok != (tc.want != "") || (ok && got != tc.want) {
				t.Fatalf("Contains(%v, %v) = %q, %v; want %q", tc.lon, tc.lat, got, ok, tc.want)
			}
		})
	}
}

func TestNewRingDropsTheClosingPoint(t *testing.T) {
	ring, ok := NewRing([]Point{{0, 0}, {1, 0}, {1, 1}, {0, 0}})
	if !ok {
		t.Fatal("ring rejected")
	}
	if got := len(ring.Points) / 2; got != 3 {
		t.Fatalf("%d points, want 3", got)
	}
	if _, ok := NewRing([]Point{{0, 0}, {1, 0}}); ok {
		t.Fatal("a two-point ring should be rejected")
	}
}

func TestDecodeRejectsGarbage(t *testing.T) {
	if _, err := Decode(bytes.NewReader([]byte("not a country dataset"))); err == nil {
		t.Fatal("expected an error for a foreign file")
	}
	if _, err := Decode(bytes.NewReader([]byte("GEP1\x02\x00\x00"))); err == nil {
		t.Fatal("expected an error for an unknown format version")
	}
}
