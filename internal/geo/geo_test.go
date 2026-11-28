package geo

import (
	"math"
	"testing"
)

func TestLookupKnownPlaces(t *testing.T) {
	cases := []struct {
		name          string
		lat, lon      float64
		wantCC        string
		wantCountry   string
		wantCity      string // empty: any city in that country is fine
		wantAdmin1Set bool
	}{
		{"Lisbon", 38.7223, -9.1393, "PT", "Portugal", "Lisbon", true},
		{"Berlin Mitte", 52.5200, 13.4050, "DE", "Germany", "Berlin", true},
		{"Sydney", -33.8688, 151.2093, "AU", "Australia", "Sydney", true},
		// A tiny locality ("Senhora do Porto") is nearer to this point
		// than Porto's own centroid; the city's coverage wins.
		{"Porto centre", 41.1579, -8.6291, "PT", "Portugal", "Porto", true},
		{"Munich Marienplatz", 48.1374, 11.5755, "DE", "Germany", "Munich", true},
		// GeoNames lists the borough itself as a large populated place.
		{"Manhattan", 40.7580, -73.9855, "US", "United States", "Manhattan", true},
		// A separate town next to a metropolis keeps its own name.
		{"Potsdam", 52.3906, 13.0645, "DE", "Germany", "Potsdam", true},
		// Just east of 180 in the Bering Sea: the nearest town,
		// Beringovskiy (179.35 E), sits across the antimeridian.
		{"across the antimeridian", 63.06, -179.95, "RU", "Russia", "Beringovskiy", false},
		{"Tromso (high latitude ring)", 69.6492, 18.9553, "NO", "Norway", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, ok := Lookup(tc.lat, tc.lon)
			if !ok {
				t.Fatalf("Lookup(%v, %v) found nothing", tc.lat, tc.lon)
			}
			if p.CountryCode != tc.wantCC || p.Country != tc.wantCountry {
				t.Fatalf("country = %s/%s, want %s/%s (city %q)", p.CountryCode, p.Country, tc.wantCC, tc.wantCountry, p.City)
			}
			if tc.wantCity != "" && p.City != tc.wantCity {
				t.Fatalf("city = %q, want %q", p.City, tc.wantCity)
			}
			if tc.wantAdmin1Set && p.Admin1 == "" {
				t.Fatalf("admin1 empty for %q", p.City)
			}
			if p.DistanceKm > MaxDistanceKm {
				t.Fatalf("distance %v beyond max", p.DistanceKm)
			}
		})
	}
}

func TestLookupNothingNear(t *testing.T) {
	for _, tc := range []struct {
		name     string
		lat, lon float64
	}{
		{"mid Atlantic", 30.0, -40.0},
		{"north pole", 90, 0},
		{"south pole", -90, 45},
		{"null island is no fix", 0, 0},
		{"out of range", 91, 0},
		{"NaN", math.NaN(), 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if p, ok := Lookup(tc.lat, tc.lon); ok {
				t.Fatalf("Lookup(%v, %v) = %+v, want nothing", tc.lat, tc.lon, p)
			}
		})
	}
}

// A point a few hundred metres inside Germany at Kehl/Strasbourg resolves to
// whichever town is nearest. This documents the known limit: near a border
// the country comes from the nearest place, not from a country polygon.
func TestLookupNearBorderUsesNearestPlace(t *testing.T) {
	p, ok := Lookup(48.5734, 7.8100) // Kehl, DE, across the Rhine from Strasbourg
	if !ok {
		t.Fatal("nothing found near Kehl")
	}
	if p.CountryCode != "DE" && p.CountryCode != "FR" {
		t.Fatalf("country = %s, want DE or FR", p.CountryCode)
	}
}

func TestLookupDeterministic(t *testing.T) {
	a, _ := Lookup(41.3874, 2.1686)
	for range 5 {
		if b, _ := Lookup(41.3874, 2.1686); b != a {
			t.Fatalf("Lookup not deterministic: %+v vs %+v", a, b)
		}
	}
}

func TestDistanceAndWithin(t *testing.T) {
	// Lisbon -> Porto is ~274 km.
	if d := DistanceKm(38.7223, -9.1393, 41.1579, -8.6291); math.Abs(d-274) > 5 {
		t.Fatalf("Lisbon-Porto = %v km", d)
	}
	// Antipodes: half the circumference.
	if d := DistanceKm(10, 20, -10, -160); math.Abs(d-math.Pi*earthRadiusKm) > 1 {
		t.Fatalf("antipodes = %v km", d)
	}
	if !Within(52.52, 13.405, 100, 52.5205, 13.405) { // ~55 m north
		t.Fatal("55 m should be within 100 m")
	}
	if Within(52.52, 13.405, 50, 52.5205, 13.405) {
		t.Fatal("55 m should not be within 50 m")
	}
	if !Within(0, 179.9995, 200, 0, -179.9995) { // ~111 m across the antimeridian
		t.Fatal("antimeridian neighbours should be within 200 m")
	}
}

func TestBoundingBoxContainsRadius(t *testing.T) {
	const r = 5000.0
	for _, c := range [][2]float64{{52.52, 13.405}, {-33.87, 151.21}, {89.99, 0}, {0, 179.99}} {
		minLat, maxLat, minLon, maxLon := BoundingBox(c[0], c[1], r)
		for bearing := 0.0; bearing < 360; bearing += 15 {
			lat, lon := destination(c[0], c[1], bearing, r*0.999)
			if lat < minLat || lat > maxLat || lon < minLon || lon > maxLon {
				t.Fatalf("centre %v: point %v,%v at bearing %v outside box [%v..%v, %v..%v]",
					c, lat, lon, bearing, minLat, maxLat, minLon, maxLon)
			}
		}
	}
}

// destination is the point radiusM away from (lat, lon) on a bearing.
func destination(lat, lon, bearingDeg, radiusM float64) (float64, float64) {
	d := radiusM / 1000 / earthRadiusKm
	φ1, λ1, θ := lat*math.Pi/180, lon*math.Pi/180, bearingDeg*math.Pi/180
	φ2 := math.Asin(math.Sin(φ1)*math.Cos(d) + math.Cos(φ1)*math.Sin(d)*math.Cos(θ))
	λ2 := λ1 + math.Atan2(math.Sin(θ)*math.Sin(d)*math.Cos(φ1), math.Cos(d)-math.Sin(φ1)*math.Sin(φ2))
	lon2 := math.Mod(λ2*180/math.Pi+540, 360) - 180
	return φ2 * 180 / math.Pi, lon2
}

func TestReady(t *testing.T) {
	if err := Ready(); err != nil {
		t.Fatal(err)
	}
}

func BenchmarkLookup(b *testing.B) {
	_ = Ready()
	for b.Loop() {
		Lookup(48.1351, 11.5820)
	}
}
