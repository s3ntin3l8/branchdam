// Package metadata decides which EXIF/XMP tags to write into a child asset
// so it carries its parent's identity metadata (spec Pillar 4). Pure logic --
// no filesystem, no database, no exiftool. The endpoint in internal/httpapi
// assembles TagSets from the DB and hands the result to probe.WriteTags.
package metadata

import "strconv"

// Place is a resolved place: the city, region and country names the geocoder
// resolved for an asset's coordinates, plus the ISO country code. An empty
// field means "not resolved" -- Plan never invents a value for it.
type Place struct {
	City        string // node_locations.city
	Admin1      string // node_locations.admin1 -- the region/state
	Country     string // node_locations.country
	CountryCode string // node_locations.country_code -- ISO 3166-1 alpha-2
}

// Empty reports whether no part of the place is set.
func (p Place) Empty() bool {
	return p.City == "" && p.Admin1 == "" && p.Country == "" && p.CountryCode == ""
}

// LocationTags are the exiftool tags the resolved place is written as: the
// city under the two names editors read it as, the region, the country and
// the ISO country code.
var LocationTags = []string{
	"XMP-iptcExt:LocationShownCity",
	"XMP-photoshop:City",
	"XMP-photoshop:State",
	"XMP-photoshop:Country",
	"XMP-iptcCore:CountryCode",
}

// HasLocationTag reports whether a planned tag set writes a location field.
func HasLocationTag(tags map[string]string) bool {
	for _, tag := range LocationTags {
		if _, ok := tags[tag]; ok {
			return true
		}
	}
	return false
}

// locationReadKeys maps every tag in LocationTags to the family-0 exiftool
// key the SAME field is reported under when the file is read back
// ("XMP-photoshop:City" comes back as "XMP:City"). The two names are one
// field: the plan writes the left-hand side, PlaceFromRaw reads the
// right-hand one, and the right-hand one must be in placeAliases -- a file
// that already carries the tag is then seen as naming its place, so the
// resolved place is never written over it.
//
// The mapping is exiftool's own (family 0 collapses the XMP namespaces
// into the "XMP" group), so it is a fact about exiftool rather than a
// choice: verified against exiftool 12.76 with a real write and a
// "-j -n -G" read.
var locationReadKeys = map[string]string{
	"XMP-iptcExt:LocationShownCity": "XMP:LocationShownCity",
	"XMP-photoshop:City":            "XMP:City",
	"XMP-photoshop:State":           "XMP:State",
	"XMP-photoshop:Country":         "XMP:Country",
	"XMP-iptcCore:CountryCode":      "XMP:CountryCode",
}

// LocationReadKey returns the family-0 exiftool key the given location
// write tag is read back under, and whether the tag is a known location
// write tag at all.
func LocationReadKey(writeTag string) (string, bool) {
	key, ok := locationReadKeys[writeTag]
	return key, ok
}

// placeField is the part of a place a raw exiftool tag key carries.
type placeField int

const (
	placeCity placeField = iota
	placeAdmin1
	placeCountry
	placeCountryCode
)

// placeAliases maps every exiftool tag key that carries a part of the place
// to that part. A file names its city under more than one name -- the IPTC
// extension's LocationShownCity, the legacy Photoshop City, the IPTC-IIM
// City -- and any of them means the file already names its place, so the
// resolved place is never written over it.
//
// The keys are the family-0 group names exiftool reports them under, which
// is not the group the inherit writes them as: "XMP-photoshop:City" comes
// back as "XMP:City", and the IPTC-IIM names come back under the "IPTC"
// group.
//
// The IPTC extension's "LocationShown" is a STRUCTURE: exiftool reports each
// of its members under its own name ("XMP:LocationShownCity",
// "XMP:LocationShownProvinceState", "XMP:LocationShownCountryName",
// "XMP:LocationShownCountryCode"), so an editor that writes the struct (as
// Lightroom and Capture One do) names all four parts of its place in one
// go. Missing the three siblings of LocationShownCity would let the plan
// write a resolved region and country over the ones the file already
// carries -- the same conflict the alias table exists to prevent.
var placeAliases = map[string]placeField{
	"XMP:City":                         placeCity,
	"XMP:LocationShownCity":            placeCity,
	"XMP:LocationShownProvinceState":   placeAdmin1,
	"XMP:LocationShownCountryName":     placeCountry,
	"XMP:LocationShownCountryCode":     placeCountryCode,
	"XMP:State":                        placeAdmin1,
	"XMP:Country":                      placeCountry,
	"XMP:CountryCode":                  placeCountryCode,
	"IPTC:City":                        placeCity,
	"IPTC:Province-State":              placeAdmin1,
	"IPTC:Country-PrimaryLocationName": placeCountry,
	"IPTC:Country-PrimaryLocationCode": placeCountryCode,
}

// placeAliasOrder fixes the order the aliases are read in, so a file that
// carries the same place under two names always resolves to the same value.
var placeAliasOrder = []string{
	"IPTC:City",
	"IPTC:Country-PrimaryLocationCode",
	"IPTC:Country-PrimaryLocationName",
	"IPTC:Province-State",
	"XMP:City",
	"XMP:Country",
	"XMP:CountryCode",
	"XMP:LocationShownCity",
	"XMP:LocationShownCountryCode",
	"XMP:LocationShownCountryName",
	"XMP:LocationShownProvinceState",
	"XMP:State",
}

// IsPlaceKey reports whether an exiftool tag key carries a part of a place.
func IsPlaceKey(key string) bool {
	_, ok := placeAliases[key]
	return ok
}

// PlaceFromRaw reads the location a file carries out of an exiftool raw map
// (the family-0 group keys exiftool reports, e.g. "XMP:City"). The result is
// what the file already names, which is never written over.
func PlaceFromRaw(raw map[string]string) Place {
	var p Place
	for _, key := range placeAliasOrder {
		value := raw[key]
		if value == "" {
			continue
		}
		switch placeAliases[key] {
		case placeCity:
			p.City = value
		case placeAdmin1:
			p.Admin1 = value
		case placeCountry:
			p.Country = value
		case placeCountryCode:
			p.CountryCode = value
		}
	}
	return p
}

// TagSet holds the tag values Plan reasons about for one node. Empty fields
// mean "not present" -- Plan never invents a value for an absent field.
type TagSet struct {
	DateTimeOriginal   string   // EXIF:DateTimeOriginal as exiftool reports it, e.g. "2023:05:01 12:34:56"
	OffsetTimeOriginal string   // EXIF:OffsetTimeOriginal, e.g. "+02:00"
	GPSLatitude        *float64 // signed decimal degrees (Composite:GPSLatitude)
	GPSLongitude       *float64
	Make               string
	Model              string
	LensModel          string
	SerialNumber       string
	Identifier         string // XMP-dc:Identifier -- always the node's OWN node_uuid
	DerivedFrom        string // XMP-xmpMM:DerivedFrom -- the parent's node_uuid

	// Place is where this node was shot: the city, region and country the
	// geocoder resolved for its coordinates (node_locations). It is the
	// source of the IPTC/XMP location tags written into the file.
	Place Place

	// FilePlace is the IPTC/XMP location this node's OWN file already
	// carries. A field the file already has is never written over.
	FilePlace Place
}

// Plan decides which exiftool tags to write into the child's file (spec
// Pillar 4). Rules:
//   - Inherit each of DateTimeOriginal / OffsetTimeOriginal / GPS / Make /
//     Model / LensModel / SerialNumber from parent ONLY when the child has no
//     non-empty value of its own -- an export that already carries the tag is
//     never overwritten.
//   - Write the IPTC/XMP location tags (city, region, country, country code)
//     from the place the asset was shot at: the child's own resolved place
//     when the geocoder has one, the parent's place as the fallback for a
//     child with neither coordinates nor a place of its own. The place is
//     taken as a whole from one source, never field by field. A field the
//     child's file already carries is never overwritten.
//   - XMP-dc:Identifier is always the child's node_uuid (identity).
//   - XMP-xmpMM:DerivedFrom is always the parent's node_uuid.
//   - A tag is only emitted when its source value is non-empty.
//
// Returns the tag->value map ready for exiftool's -TAG=value syntax. Returns
// an empty map when there is nothing to write.
func Plan(parent, child TagSet) map[string]string {
	tags := map[string]string{}

	inherit := func(tag, parentVal, childVal string) {
		if parentVal != "" && childVal == "" {
			tags[tag] = parentVal
		}
	}
	// DateTimeOriginal + OffsetTimeOriginal are a coupled pair: the offset is
	// only meaningful alongside the timestamp it modifies. Inherit them
	// together, and never write the parent's offset alone onto a child that
	// already carries its own DateTimeOriginal -- that would silently
	// reinterpret the child's capture time in the parent's timezone.
	if parent.DateTimeOriginal != "" && child.DateTimeOriginal == "" {
		tags["EXIF:DateTimeOriginal"] = parent.DateTimeOriginal
		if parent.OffsetTimeOriginal != "" && child.OffsetTimeOriginal == "" {
			tags["EXIF:OffsetTimeOriginal"] = parent.OffsetTimeOriginal
		}
	}
	inherit("EXIF:Make", parent.Make, child.Make)
	inherit("EXIF:Model", parent.Model, child.Model)
	inherit("EXIF:LensModel", parent.LensModel, child.LensModel)
	inherit("EXIF:SerialNumber", parent.SerialNumber, child.SerialNumber)

	// GPSLatitude and GPSLongitude are a coupled pair too, the same way
	// DateTimeOriginal+OffsetTimeOriginal are above: a single coordinate is
	// not a position. Only inherit when the parent has BOTH and the child
	// has NEITHER -- inheriting just one (e.g. because the child already
	// carries a longitude of its own) would pair a fresh latitude with the
	// child's unrelated longitude and fabricate a location neither asset was
	// actually at.
	if parent.GPSLatitude != nil && parent.GPSLongitude != nil && child.GPSLatitude == nil && child.GPSLongitude == nil {
		// Composite:GPS* is signed decimal degrees; writing it (not the raw
		// EXIF:GPS* magnitude) is what makes exiftool emit the correct
		// GPSLatitudeRef/GPSLongitudeRef hemisphere and preserve the sign.
		tags["Composite:GPSLatitude"] = formatFloat(*parent.GPSLatitude)
		tags["Composite:GPSLongitude"] = formatFloat(*parent.GPSLongitude)
	}

	// The place the child is written with, picked as a WHOLE from one
	// source -- never field by field, because a city from one place and a
	// region from another describe two different places (Potsdam is in
	// Brandenburg, not in Berlin).
	//
	// The child's OWN resolved place wins: its coordinates are its own,
	// and the parent's place would name a different place entirely. The
	// parent's place is the fallback for a child that has neither
	// coordinates of its own nor a place of its own -- such a child
	// inherits the parent's coordinates, so it is at the parent's place.
	// A child that HAS coordinates of its own but no resolved place of its
	// own gets no place names at all: the parent's place would name the
	// wrong place (Paris coordinates under a Berlin city), and the
	// geocoder resolves the child's own place on its own.
	place := Place{}
	switch {
	case !child.Place.Empty():
		place = child.Place
	case child.GPSLatitude == nil && child.GPSLongitude == nil:
		place = parent.Place
	}
	// The city is written under both names editors read it as: the IPTC
	// extension's LocationShownCity and the legacy Photoshop City. Both
	// are skipped when the child's file already carries a city under either
	// of them -- a file that names its place keeps the name it has.
	inherit("XMP-iptcExt:LocationShownCity", place.City, child.FilePlace.City)
	inherit("XMP-photoshop:City", place.City, child.FilePlace.City)
	inherit("XMP-photoshop:State", place.Admin1, child.FilePlace.Admin1)
	inherit("XMP-photoshop:Country", place.Country, child.FilePlace.Country)
	inherit("XMP-iptcCore:CountryCode", place.CountryCode, child.FilePlace.CountryCode)

	if child.Identifier != "" {
		tags["XMP-dc:Identifier"] = child.Identifier
	}
	if child.DerivedFrom != "" {
		tags["XMP-xmpMM:DerivedFrom"] = child.DerivedFrom
	}

	return tags
}

func formatFloat(f float64) string {
	return strconv.FormatFloat(f, 'f', -1, 64)
}
