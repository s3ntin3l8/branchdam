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

// The curated corrections name the place they correct, and their circle
// reaches across the border to the twin town: the twin town keeps its own
// country and names itself. A correction must not re-label the place the
// polygon already gives the right country to.
func TestLookupOverrideKeepsTwinTownCountry(t *testing.T) {
	cases := []struct {
		name     string
		lat, lon float64
		wantCC   string
		wantCity string
	}{
		// Wervik faces Wervicq-Sud across the Franco-Belgian border.
		{"Wervik (Belgian twin of Wervicq-Sud)", 50.7807, 3.0385, "BE", "Wervik"},
		// Rheinfelden (AG) faces Rheinfelden (Baden) across the Rhine.
		{"Rheinfelden AG (Swiss twin of Rheinfelden)", 47.5544, 7.7940, "CH", "Rheinfelden"},
		// Gradiška and Stara Gradiška are one town split by the Sava.
		{"Gradiška (Bosnian twin of Stara Gradiška)", 45.1448, 17.2545, "BA", "Gradiška"},
		// Kleinblittersdorf faces Grosbliederstroff across the Saar.
		{"Kleinblittersdorf (German twin of Grosbliederstroff)", 49.1578, 7.0373, "DE", "Kleinblittersdorf"},
		// Palzem lies on the Luxembourg border, next to Stadtbredimus.
		{"Palzem (twin of Stadtbredimus)", 49.5667, 6.3667, "DE", "Palzem"},
		// Novazzano faces Ronago across the Ticino.
		{"Novazzano (Swiss twin of Ronago)", 45.8407, 8.9824, "CH", "Novazzano"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, ok := Lookup(tc.lat, tc.lon)
			if !ok {
				t.Fatalf("Lookup(%v, %v) found nothing", tc.lat, tc.lon)
			}
			if p.CountryCode != tc.wantCC {
				t.Fatalf("country = %s (%s), want %s (city %q)", p.CountryCode, p.Country, tc.wantCC, p.City)
			}
			if p.City != tc.wantCity {
				t.Fatalf("city = %q, want %q", p.City, tc.wantCity)
			}
		})
	}
}

// The country comes from the boundary polygon, not from the place that
// happens to be nearest: the towns on both sides of the Rhine and of the
// Rio Grande must each keep their own country. The coordinates are the
// GeoNames centres of the towns, so each one must also name itself.
func TestLookupNearBorderUsesNearestPlace(t *testing.T) {
	cases := []struct {
		name     string
		lat, lon float64
		wantCC   string
		wantCity string
	}{
		// Kehl and Strasbourg face each other across the Rhine.
		{"Kehl", 48.5730, 7.8152, "DE", "Kehl"},
		{"Strasbourg centre", 48.5839, 7.7455, "FR", "Strasbourg"},
		// Basel and Weil am Rhein face each other across the Rhine.
		{"Basel", 47.5584, 7.5733, "CH", "Basel"},
		{"Weil am Rhein", 47.5933, 7.6208, "DE", "Weil am Rhein"},
		// El Paso and Ciudad Juarez face each other across the Rio Grande.
		{"El Paso", 31.7587, -106.4869, "US", "El Paso"},
		{"Ciudad Juarez", 31.7202, -106.4608, "MX", "Ciudad Juárez"}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, ok := Lookup(tc.lat, tc.lon)
			if !ok {
				t.Fatalf("Lookup(%v, %v) found nothing", tc.lat, tc.lon)
			}
			if p.CountryCode != tc.wantCC {
				t.Fatalf("country = %s (%s), want %s (city %q)", p.CountryCode, p.Country, tc.wantCC, p.City)
			}
			if p.City != tc.wantCity {
				t.Fatalf("city = %q, want %q", p.City, tc.wantCity)
			}
		})
	}
}

// Points that lie inside a country but within reach of a place in the
// neighbour: the place must not lend its country to them. These are the
// cases the boundary polygon fixes and the nearest-place rule got wrong.
//
// The complement is a point no country covers: there the nearest place
// names it, and its country with it.
func TestLookupNearBorderIgnoresNeighbouringPlace(t *testing.T) {
	cases := []struct {
		name     string
		lat, lon float64
		wantCC   string
		wantCity string // empty: any city in that country is fine
	}{
		// Inside Germany, but Strasbourg's coverage radius reaches here.
		{"Germany under Strasbourg", 48.5434, 7.8240, "DE", ""},
		// Inside Switzerland, but a German town is closer.
		{"Switzerland next to Germany", 47.4833, 7.5088, "CH", ""},
		// Inside Mexico, but El Paso's coverage radius reaches here.
		{"Mexico under El Paso", 31.7387, -106.5009, "MX", ""},
		// Open sea off Biarritz: no polygon covers the point, so the
		// nearest place names it, country included.
		{"sea near Biarritz", 43.60, -1.70, "FR", "Biarritz"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, ok := Lookup(tc.lat, tc.lon)
			if !ok {
				t.Fatalf("Lookup(%v, %v) found nothing", tc.lat, tc.lon)
			}
			if p.CountryCode != tc.wantCC {
				t.Fatalf("country = %s (%s, city %q), want %s", p.CountryCode, p.Country, p.City, tc.wantCC)
			}
			if tc.wantCity != "" && p.City != tc.wantCity {
				t.Fatalf("city = %q, want %q", p.City, tc.wantCity)
			}
		})
	}
}

// Konstanz's GeoNames centre falls in the simplified Swiss polygon.
// The curated override corrects the country without changing city coverage.
func TestLookupKnownLimitBoundaryAccuracy(t *testing.T) {
	p, ok := Lookup(47.6603, 9.1758) // Konstanz
	if !ok {
		t.Fatal("nothing found near Konstanz")
	}
	if p.CountryCode != "DE" {
		t.Fatalf("country = %s (%s), want DE", p.CountryCode, p.Country)
	}
	if p.City != "Konstanz" {
		t.Fatalf("city = %q, want Konstanz", p.City)
	}
}

// The curated overrides fix the border places whose GeoNames centre the
// simplified boundary runs through. One centre per curated country pair: the
// country and the city must both come right at that centre.
func TestLookupCuratedBorderOverrides(t *testing.T) {
	cases := []struct {
		name     string
		lat, lon float64
		wantCC   string
		wantCity string
	}{
		{"DE->CH Büsingen (German enclave)", 47.6964, 8.6876, "DE", "Büsingen"},
		{"FR->BE Wervicq-Sud", 50.7745, 3.0421, "FR", "Wervicq-Sud"},
		{"RO->BG Corabia", 43.7751, 24.5015, "RO", "Corabia"},
		{"CI->GH Noé", 5.2939, -2.7848, "CI", "Noé"},
		{"HR->BA Metković", 43.0542, 17.6483, "HR", "Metković"},
		{"FR->DE Chalampé", 47.8202, 7.5411, "FR", "Chalampé"},
		{"LU->DE Vianden", 49.9350, 6.2089, "LU", "Vianden"},
		{"IT->CH Campione (Italian exclave)", 45.9682, 8.9718, "IT", "Campione"},
		{"RO->RS Drobeta-Turnu Severin", 44.6269, 22.6529, "RO", "Drobeta-Turnu Severin"},
		{"MX->GT Ciudad Hidalgo", 14.6797, -92.1508, "MX", "Ciudad Hidalgo"},
		{"UA->RO Vanchikivtsi", 48.2157, 26.4492, "UA", "Vanchikivtsi"},
		{"FR->CH Ferney-Voltaire", 46.2586, 6.1106, "FR", "Ferney-Voltaire"},
		{"IN->BD Karīmganj", 24.8692, 92.3554, "IN", "Karīmganj"},
		{"DE->PL Görlitz", 51.1552, 14.9885, "DE", "Görlitz"},
		{"DE->CZ Bayerisch Eisenstein", 49.1167, 13.2000, "DE", "Bayerisch Eisenstein"},
		{"RS->RO Jaša Tomić", 45.4472, 20.8555, "RS", "Jaša Tomić"},
		{"RO->UA Vicovu de Sus", 47.9333, 25.6833, "RO", "Vicovu de Sus"},
		{"NL->DE Vaals", 50.7708, 6.0181, "NL", "Vaals"},
		{"FR->LU Audun-le-Tiche", 49.4722, 5.9555, "FR", "Audun-le-Tiche"},
		{"CZ->PL Český Těšín", 49.7461, 18.6261, "CZ", "Český Těšín"},
		{"AR->BR Bernardo de Irigoyen", -26.2554, -53.6468, "AR", "Bernardo de Irigoyen"},
		{"VN->CN Móng Cái", 21.5247, 107.9662, "VN", "Móng Cái"},
		{"US->MX Eagle Pass", 28.7091, -100.4995, "US", "Eagle Pass"},
		{"MD->UA Otaci", 48.4400, 27.7900, "MD", "Otaci"},
		{"DE->AT Laufen", 47.9357, 12.9286, "DE", "Laufen"},
		{"CI->LR Toyébli", 6.6197, -8.4806, "CI", "Toyébli"},
		{"BE->NL Baarle-Hertog", 51.4050, 4.8923, "BE", "Baarle-Hertog"},
		{"BE->DE La Calamine", 50.7181, 6.0111, "BE", "La Calamine"},
		{"EE->RU Narva", 59.3772, 28.1903, "EE", "Narva"},
		{"VA->IT Vatican City", 41.9027, 12.4541, "VA", "Vatican City"},
		{"IN->MM Moreh", 24.2508, 94.3007, "IN", "Moreh"},
		{"CD->RW Goma", -1.6741, 29.2284, "CD", "Goma"},
		{"US->CA Blaine", 48.9937, -122.7471, "US", "Blaine"},
		{"CO->BR Leticia", -4.2108, -69.9394, "CO", "Leticia"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, ok := Lookup(tc.lat, tc.lon)
			if !ok {
				t.Fatalf("Lookup(%v, %v) found nothing", tc.lat, tc.lon)
			}
			if p.CountryCode != tc.wantCC {
				t.Fatalf("country = %s (%s), want %s (city %q)", p.CountryCode, p.Country, tc.wantCC, p.City)
			}
			if p.City != tc.wantCity {
				t.Fatalf("city = %q, want %q", p.City, tc.wantCity)
			}
		})
	}
}

// Which country Grabovci, Gornji Vinjani and Otrić-Seoci belong to is a
// territorial disagreement, not a simplification error: the Croatia-BiH
// border is fixed by the Treaty on the State Border of 30 July 1999, which
// neither parliament has ratified and which is therefore only provisionally
// applied, so the line there stays unsettled. The curated table leaves them
// on the polygon country, as it leaves Crimea to Natural Earth.
func TestLookupDisputedBorderKeepsPolygonCountry(t *testing.T) {
	for _, tc := range []struct {
		name     string
		lat, lon float64
		wantCC   string
	}{
		{"Grabovci", 43.4928, 17.2011, "BA"},
		{"Gornji Vinjani", 43.4836, 17.2358, "BA"},
		{"Otrić-Seoci", 43.1586, 17.4508, "BA"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, ok := Lookup(tc.lat, tc.lon)
			if !ok {
				t.Fatalf("Lookup(%v, %v) found nothing", tc.lat, tc.lon)
			}
			if p.CountryCode != tc.wantCC {
				t.Fatalf("country = %s (%s), want %s (city %q)", p.CountryCode, p.Country, tc.wantCC, p.City)
			}
		})
	}
}

// A country that has a hole in it: Lesotho sits inside South Africa, and
// both must name themselves.
func TestLookupCountryWithHole(t *testing.T) {
	p, ok := Lookup(-29.3151, 27.4869) // Maseru, Lesotho
	if !ok {
		t.Fatal("nothing found near Maseru")
	}
	if p.CountryCode != "LS" {
		t.Fatalf("country = %s (%s), want LS", p.CountryCode, p.Country)
	}
	if p.City != "Maseru" {
		t.Fatalf("city = %q, want Maseru", p.City)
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
