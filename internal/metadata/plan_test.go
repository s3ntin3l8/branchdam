package metadata

import (
	"reflect"
	"slices"
	"testing"
)

func fptr(f float64) *float64 { return &f }

func TestPlan(t *testing.T) {
	parent := TagSet{
		DateTimeOriginal: "2023:05:01 12:34:56", OffsetTimeOriginal: "+02:00",
		GPSLatitude: fptr(-33.9151), GPSLongitude: fptr(18.4115),
		Make: "SONY", Model: "ILCE-7M4", LensModel: "FE 24-70mm F2.8 GM", SerialNumber: "1234567",
		Identifier: "uuid-parent", DerivedFrom: "uuid-grandparent",
	}
	// A child that HAS a parent: the endpoint pre-fills DerivedFrom with the
	// parent's node_uuid, and Identifier with the child's own uuid.
	childWithParent := TagSet{Identifier: "uuid-child", DerivedFrom: "uuid-parent"}
	// A child with NO parent: DerivedFrom is empty (nothing to inject it from).
	childNoParent := TagSet{Identifier: "uuid-child"}

	t.Run("full inheritance into an empty child", func(t *testing.T) {
		got := Plan(parent, childWithParent)
		want := map[string]string{
			"EXIF:DateTimeOriginal":           "2023:05:01 12:34:56",
			"EXIF:OffsetTimeOriginal":         "+02:00",
			"Composite:GPSLatitude":           "-33.9151",
			"Composite:GPSLongitude":          "18.4115",
			"EXIF:Make":                       "SONY",
			"EXIF:Model":                      "ILCE-7M4",
			"EXIF:LensModel":                  "FE 24-70mm F2.8 GM",
			"EXIF:SerialNumber":               "1234567",
			"XMP-dc:Identifier":               "uuid-child",
			"XMP-xmpMM:DerivedFromDocumentID": "uuid-parent",
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("Plan = %v, want %v", got, want)
		}
	})

	t.Run("partial parent inherits only what it has", func(t *testing.T) {
		partial := TagSet{Make: "SONY", Model: "ILCE-7M4", Identifier: "uuid-parent", DerivedFrom: "gp"}
		got := Plan(partial, childWithParent)
		if _, ok := got["EXIF:Make"]; !ok {
			t.Errorf("expected EXIF:Make to be inherited, got %v", got)
		}
		if _, ok := got["EXIF:DateTimeOriginal"]; ok {
			t.Errorf("did not expect EXIF:DateTimeOriginal (absent on parent), got %v", got)
		}
		if got["XMP-xmpMM:DerivedFromDocumentID"] != "uuid-parent" {
			t.Errorf("DerivedFrom = %q, want parent's uuid", got["XMP-xmpMM:DerivedFromDocumentID"])
		}
	})

	t.Run("child already populated is never overwritten", func(t *testing.T) {
		child := TagSet{
			DateTimeOriginal: "2019:01:01 00:00:00", OffsetTimeOriginal: "-05:00",
			GPSLatitude: fptr(40.0), GPSLongitude: fptr(-74.0),
			Make: "Canon", Model: "EOS R5", LensModel: "RF 50mm", SerialNumber: "998877",
			Identifier: "uuid-child", DerivedFrom: "uuid-parent",
		}
		got := Plan(parent, child)
		for _, tag := range []string{"EXIF:DateTimeOriginal", "EXIF:OffsetTimeOriginal", "Composite:GPSLatitude", "Composite:GPSLongitude", "EXIF:Make", "EXIF:Model", "EXIF:LensModel", "EXIF:SerialNumber"} {
			if _, ok := got[tag]; ok {
				t.Errorf("tag %q should NOT be overwritten, got %v", tag, got)
			}
		}
		// Identity tags are still (re)written.
		if got["XMP-dc:Identifier"] != "uuid-child" {
			t.Errorf("Identifier = %q, want child's uuid", got["XMP-dc:Identifier"])
		}
		if got["XMP-xmpMM:DerivedFromDocumentID"] != "uuid-parent" {
			t.Errorf("DerivedFrom = %q, want parent's uuid", got["XMP-xmpMM:DerivedFromDocumentID"])
		}
	})

	t.Run("offset is not inherited alone onto a child with its own timestamp", func(t *testing.T) {
		child := TagSet{
			DateTimeOriginal: "2019:01:01 00:00:00", // own time, no offset
			Identifier:       "uuid-child", DerivedFrom: "uuid-parent",
		}
		got := Plan(parent, child)
		if _, ok := got["EXIF:DateTimeOriginal"]; ok {
			t.Errorf("child's own DateTimeOriginal must not be overwritten, got %v", got)
		}
		if _, ok := got["EXIF:OffsetTimeOriginal"]; ok {
			t.Errorf("parent's OffsetTimeOriginal must not be written without DateTimeOriginal (misinterprets the child's time), got %v", got)
		}
	})

	// GPSLatitude/GPSLongitude are a coupled pair, the same way
	// DateTimeOriginal/OffsetTimeOriginal are: a lone coordinate is not a
	// position, so Plan must never emit one without the other.
	t.Run("a lone parent coordinate is not inherited", func(t *testing.T) {
		latOnly := TagSet{GPSLatitude: fptr(48.858222), Identifier: "uuid-parent", DerivedFrom: "gp"}
		got := Plan(latOnly, childWithParent)
		if _, ok := got["Composite:GPSLatitude"]; ok {
			t.Errorf("a parent with only latitude must not inherit it alone, got %v", got)
		}
		if _, ok := got["Composite:GPSLongitude"]; ok {
			t.Errorf("did not expect a longitude tag at all, got %v", got)
		}
	})

	t.Run("child with only one coordinate of its own still blocks inheritance", func(t *testing.T) {
		child := TagSet{GPSLatitude: fptr(40.0), Identifier: "uuid-child", DerivedFrom: "uuid-parent"}
		got := Plan(parent, child)
		if _, ok := got["Composite:GPSLatitude"]; ok {
			t.Errorf("child already has a latitude, must not be overwritten, got %v", got)
		}
		if _, ok := got["Composite:GPSLongitude"]; ok {
			t.Errorf("pairing the parent's longitude with the child's own latitude would fabricate a location, got %v", got)
		}
	})

	t.Run("missing parent writes only injected tags", func(t *testing.T) {
		noParent := TagSet{Identifier: "uuid-parent", DerivedFrom: ""}
		got := Plan(noParent, childNoParent)
		if len(got) != 1 || got["XMP-dc:Identifier"] != "uuid-child" {
			t.Errorf("Plan = %v, want only XMP-dc:Identifier", got)
		}
	})

	t.Run("both empty yields empty map", func(t *testing.T) {
		got := Plan(TagSet{}, TagSet{})
		if len(got) != 0 {
			t.Errorf("Plan = %v, want empty", got)
		}
	})
}

// TestPlanPlaceNames covers the IPTC/XMP location fields (#673): the place
// the geocoder resolved for the asset is written into the child's file, and
// a field the child's file already carries is never overwritten.
func TestPlanPlaceNames(t *testing.T) {
	located := TagSet{
		Identifier:  "uuid-parent",
		DerivedFrom: "uuid-grandparent",
		Place: Place{
			City:        "Berlin",
			Admin1:      "Berlin",
			Country:     "Germany",
			CountryCode: "DE",
		},
	}
	child := TagSet{Identifier: "uuid-child", DerivedFrom: "uuid-parent"}

	t.Run("the parent's place is written when the child has none", func(t *testing.T) {
		got := Plan(located, child)
		want := map[string]string{
			"XMP-iptcExt:LocationShownCity": "Berlin",
			"XMP-photoshop:City":            "Berlin",
			"XMP-photoshop:State":           "Berlin",
			"XMP-photoshop:Country":         "Germany",
			"XMP-iptcCore:CountryCode":      "DE",
		}
		for tag, value := range want {
			if got[tag] != value {
				t.Errorf("%s = %q, want %q (plan %v)", tag, got[tag], value, got)
			}
		}
	})

	t.Run("the child's own place wins over the parent's", func(t *testing.T) {
		own := child
		own.Place = Place{City: "Potsdam", Country: "Germany", CountryCode: "DE"}
		got := Plan(located, own)
		if got["XMP-photoshop:City"] != "Potsdam" {
			t.Errorf("XMP-photoshop:City = %q, want the child's own city", got["XMP-photoshop:City"])
		}
		if got["XMP-iptcExt:LocationShownCity"] != "Potsdam" {
			t.Errorf("XMP-iptcExt:LocationShownCity = %q, want the child's own city", got["XMP-iptcExt:LocationShownCity"])
		}
		if got["XMP-photoshop:Country"] != "Germany" {
			t.Errorf("XMP-photoshop:Country = %q, want the child's own country", got["XMP-photoshop:Country"])
		}
		// The place is taken as a WHOLE from one source: the parent resolved
		// no region for the child, and the parent's own region (Berlin)
		// must not be filled in -- Potsdam is in Brandenburg.
		if _, ok := got["XMP-photoshop:State"]; ok {
			t.Errorf("the parent's region must not be mixed into the child's own place, got %v", got)
		}
	})

	// The parent's place names where the PARENT was. A child that has
	// coordinates of its own is somewhere else entirely, so the parent's
	// place must never be written onto it -- the geocoder resolves the
	// child's own place separately.
	t.Run("the parent's place is not written onto a child with its own coordinates", func(t *testing.T) {
		own := child
		own.GPSLatitude = fptr(48.8566)
		own.GPSLongitude = fptr(2.3522)
		got := Plan(located, own)
		for _, tag := range LocationTags {
			if _, ok := got[tag]; ok {
				t.Errorf("tag %q must not name the parent's place on a child with its own coordinates, got %v", tag, got)
			}
		}
	})

	t.Run("the child's own place is written when it has its own coordinates", func(t *testing.T) {
		own := child
		own.GPSLatitude = fptr(48.8566)
		own.GPSLongitude = fptr(2.3522)
		own.Place = Place{City: "Paris", Admin1: "Ile-de-France", Country: "France", CountryCode: "FR"}
		got := Plan(located, own)
		if got["XMP-photoshop:City"] != "Paris" {
			t.Errorf("XMP-photoshop:City = %q, want the child's own city", got["XMP-photoshop:City"])
		}
		if got["XMP-photoshop:Country"] != "France" {
			t.Errorf("XMP-photoshop:Country = %q, want the child's own country", got["XMP-photoshop:Country"])
		}
		if got["XMP-iptcCore:CountryCode"] != "FR" {
			t.Errorf("XMP-iptcCore:CountryCode = %q, want FR", got["XMP-iptcCore:CountryCode"])
		}
	})

	t.Run("the parent's place is the fallback for a child without coordinates", func(t *testing.T) {
		// The child has neither coordinates nor a resolved place of its
		// own: it inherits the parent's coordinates, so it is at the
		// parent's place.
		got := Plan(located, child)
		if got["XMP-photoshop:City"] != "Berlin" {
			t.Errorf("XMP-photoshop:City = %q, want the parent's city", got["XMP-photoshop:City"])
		}
		if got["XMP-photoshop:State"] != "Berlin" {
			t.Errorf("XMP-photoshop:State = %q, want the parent's region", got["XMP-photoshop:State"])
		}
	})

	t.Run("a child that already has a city keeps it", func(t *testing.T) {
		named := child
		named.FilePlace = Place{City: "Berlin"}
		got := Plan(located, named)
		if _, ok := got["XMP-photoshop:City"]; ok {
			t.Errorf("the child's own city must not be overwritten, got %v", got)
		}
		if _, ok := got["XMP-iptcExt:LocationShownCity"]; ok {
			t.Errorf("the child already names its place, no city tag may be written, got %v", got)
		}
		// The fields the child does not carry yet are still written.
		if got["XMP-photoshop:Country"] != "Germany" {
			t.Errorf("XMP-photoshop:Country = %q, want Germany", got["XMP-photoshop:Country"])
		}
		if got["XMP-iptcCore:CountryCode"] != "DE" {
			t.Errorf("XMP-iptcCore:CountryCode = %q, want DE", got["XMP-iptcCore:CountryCode"])
		}
	})

	t.Run("every field the file already carries is kept", func(t *testing.T) {
		named := child
		named.FilePlace = Place{
			City:        "Berlin",
			Admin1:      "Berlin",
			Country:     "Germany",
			CountryCode: "DE",
		}
		got := Plan(located, named)
		for _, tag := range []string{
			"XMP-iptcExt:LocationShownCity", "XMP-photoshop:City",
			"XMP-photoshop:State", "XMP-photoshop:Country", "XMP-iptcCore:CountryCode",
		} {
			if _, ok := got[tag]; ok {
				t.Errorf("tag %q must not be written over, got %v", tag, got)
			}
		}
	})

	// A file that carries the IPTC extension's LocationShown STRUCTURE names
	// its whole place at once. Its region and country must survive the
	// inheritance like its city does -- a resolved Berlin region written
	// over the file's Bavaria would be a second, conflicting region.
	t.Run("a child whose file carries the LocationShown struct keeps its region and country", func(t *testing.T) {
		named := child
		named.FilePlace = Place{
			City:        "Munich",
			Admin1:      "Bavaria",
			Country:     "Germany",
			CountryCode: "DE",
		}
		got := Plan(located, named)
		for _, tag := range []string{
			"XMP-iptcExt:LocationShownCity", "XMP-photoshop:City",
			"XMP-photoshop:State", "XMP-photoshop:Country", "XMP-iptcCore:CountryCode",
		} {
			if _, ok := got[tag]; ok {
				t.Errorf("tag %q must not be written over the file's own place, got %v", tag, got)
			}
		}
	})

	t.Run("an unresolved place writes no location tags", func(t *testing.T) {
		got := Plan(TagSet{Identifier: "uuid-parent"}, child)
		for _, tag := range []string{
			"XMP-iptcExt:LocationShownCity", "XMP-photoshop:City",
			"XMP-photoshop:State", "XMP-photoshop:Country", "XMP-iptcCore:CountryCode",
		} {
			if _, ok := got[tag]; ok {
				t.Errorf("tag %q must not be invented, got %v", tag, got)
			}
		}
	})
}

// TestPlaceFromRaw covers the names a file can carry its place under. A
// file that names its place under ANY of them already names it, so the
// resolved place is never written over it.
func TestPlaceFromRaw(t *testing.T) {
	t.Run("reads the XMP names", func(t *testing.T) {
		got := PlaceFromRaw(map[string]string{
			"XMP:City":              "Berlin",
			"XMP:LocationShownCity": "Berlin",
			"XMP:State":             "Berlin",
			"XMP:Country":           "Germany",
			"XMP:CountryCode":       "DE",
		})
		want := Place{City: "Berlin", Admin1: "Berlin", Country: "Germany", CountryCode: "DE"}
		if got != want {
			t.Errorf("PlaceFromRaw = %+v, want %+v", got, want)
		}
	})

	t.Run("reads the IPTC-IIM names", func(t *testing.T) {
		got := PlaceFromRaw(map[string]string{
			"IPTC:City":                        "Unser Garten",
			"IPTC:Province-State":              "Brandenburg",
			"IPTC:Country-PrimaryLocationName": "Deutschland",
			"IPTC:Country-PrimaryLocationCode": "DEU",
		})
		want := Place{City: "Unser Garten", Admin1: "Brandenburg", Country: "Deutschland", CountryCode: "DEU"}
		if got != want {
			t.Errorf("PlaceFromRaw = %+v, want %+v", got, want)
		}
	})

	// The IPTC extension's "LocationShown" is a STRUCTURE: exiftool
	// reports each member under its own name. An editor that writes the
	// struct (Lightroom, Capture One) names all four parts of its place at
	// once, and every one of them must be recognised -- otherwise the plan
	// writes a resolved region and country over the ones the file has.
	t.Run("reads the IPTC extension's LocationShown struct", func(t *testing.T) {
		got := PlaceFromRaw(map[string]string{
			"XMP:LocationShownCity":          "Munich",
			"XMP:LocationShownProvinceState": "Bavaria",
			"XMP:LocationShownCountryName":   "Germany",
			"XMP:LocationShownCountryCode":   "DE",
		})
		want := Place{City: "Munich", Admin1: "Bavaria", Country: "Germany", CountryCode: "DE"}
		if got != want {
			t.Errorf("PlaceFromRaw = %+v, want %+v", got, want)
		}
	})

	t.Run("ignores tags that are not a place", func(t *testing.T) {
		got := PlaceFromRaw(map[string]string{
			"EXIF:Make":         "SONY",
			"XMP:Creator":       "someone",
			"IPTC:Keywords":     "none",
			"XMP:City":          "",
			"XMP:Country":       "Germany",
			"XMP:CountryCode":   "DE",
			"XMP:LocationShown": "not a place",
		})
		want := Place{Country: "Germany", CountryCode: "DE"}
		if got != want {
			t.Errorf("PlaceFromRaw = %+v, want %+v", got, want)
		}
	})

	t.Run("IsPlaceKey knows the place keys", func(t *testing.T) {
		for _, key := range []string{
			"XMP:City", "XMP:LocationShownCity", "XMP:LocationShownProvinceState",
			"XMP:LocationShownCountryName", "XMP:LocationShownCountryCode",
			"XMP:State", "XMP:Country", "XMP:CountryCode",
			"IPTC:City", "IPTC:Province-State",
		} {
			if !IsPlaceKey(key) {
				t.Errorf("IsPlaceKey(%q) = false, want true", key)
			}
		}
		for _, key := range []string{"EXIF:Make", "XMP:Creator", "IPTC:Keywords"} {
			if IsPlaceKey(key) {
				t.Errorf("IsPlaceKey(%q) = true, want false", key)
			}
		}
	})
}

// TestLocationReadKeys pins the write-tag -> family-0 read-key mapping that
// the never-overwrite rule rests on, WITHOUT exiftool.
//
// The plan writes a location field under one name ("XMP-photoshop:City") and
// PlaceFromRaw reads the same field back under the family-0 name exiftool
// reports it as ("XMP:City"). If the two drift apart -- a write tag renamed,
// or an alias dropped from placeAliases -- PlaceFromRaw returns an empty
// Place for a file that does carry its place, and Plan then writes the
// resolved place over the name the file already has. That is unrecoverable:
// the file is the source of truth.
//
// The round trip against a real exiftool is proven by
// internal/probe's TestWriteTagsLocationRoundTrip, but that test needs
// exiftool and ffmpeg installed (CI installs both through
// .github/ci-probe-tools.sh). This test is pure and always runs.
//
// The mapping is exiftool's own (family 0 collapses the XMP namespaces into
// the "XMP" group), verified against exiftool 12.76 with a real write and a
// "-j -n -G" read.
func TestLocationReadKeys(t *testing.T) {
	// The mapping, written out: the tag the plan writes, the family-0 key
	// exiftool reports the same field under, and the part of the place that
	// field is.
	want := map[string]struct {
		readKey string
		field   func(Place) string
	}{
		"XMP-iptcExt:LocationShownCity": {"XMP:LocationShownCity", func(p Place) string { return p.City }},
		"XMP-photoshop:City":            {"XMP:City", func(p Place) string { return p.City }},
		"XMP-photoshop:State":           {"XMP:State", func(p Place) string { return p.Admin1 }},
		"XMP-photoshop:Country":         {"XMP:Country", func(p Place) string { return p.Country }},
		"XMP-iptcCore:CountryCode":      {"XMP:CountryCode", func(p Place) string { return p.CountryCode }},
	}

	// Every tag the plan can write must have a read key: a location tag
	// without one is a field the plan can write but never see again.
	for _, tag := range LocationTags {
		if _, ok := want[tag]; !ok {
			t.Errorf("LocationTags contains %q, which the read-key table does not cover", tag)
		}
	}
	// And the table must not name a tag the plan never writes.
	for tag := range want {
		if !slices.Contains(LocationTags, tag) {
			t.Errorf("the read-key table covers %q, which is not in LocationTags", tag)
		}
	}

	for tag, w := range want {
		readKey := w.readKey
		// The read key must be one PlaceFromRaw recognises, otherwise the
		// file's own place is invisible to the plan.
		if _, ok := placeAliases[readKey]; !ok {
			t.Errorf("read key %q (for %q) is not in placeAliases", readKey, tag)
			continue
		}
		// And it must be read into the SAME part of the place the tag
		// writes: a city written under the region tag would put a city in
		// the region's field.
		got := PlaceFromRaw(map[string]string{readKey: "value"})
		if w.field(got) != "value" {
			t.Errorf("PlaceFromRaw({%q: value}) = %+v, want the value in the field %q writes", readKey, got, tag)
		}
	}
}
