package httpapi

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/fields"
	"github.com/s3ntin3l8/branchdam/internal/geo"
)

// AssetListFields are the assetDTO fields only the asset list fills (the
// collection assets endpoint and MCP listing share it). assetDTO embeds it
// as a pointer, so every other response omits them altogether. It is exported
// only so that encoding/json can decode into the embedded pointer.
type AssetListFields struct {
	// DurationSeconds is ffprobe's duration_seconds; null for a still and
	// when unknown.
	DurationSeconds *float64 `json:"durationSeconds"`
	// Rating and Label are the effective values, as GET
	// /api/v1/assets/{id}/fields resolves them; omitted when no source has
	// one.
	Rating string `json:"rating,omitempty"`
	Label  string `json:"label,omitempty"`
	// Tags are the tag names, sorted.
	Tags []string `json:"tags"`
	// Place is "city, country" of the asset's location, empty when
	// unlocated.
	Place string `json:"place"`
	// SuggestedPlace is "city, country" of the pending location suggestion
	// of an asset with no location: an unconfirmed inference from files shot
	// nearby in time. Omitted when there is no pending suggestion; present
	// but empty when one exists whose point the offline geocoder cannot name
	// (as locationSuggestion.place on the detail). Place stays confirmed-only.
	SuggestedPlace *string `json:"suggestedPlace,omitempty"`
	// Width and Height repeat displayWidth and displayHeight; FPS is
	// ffprobe's frame rate. Omitted when unknown.
	Width  int     `json:"width,omitempty"`
	Height int     `json:"height,omitempty"`
	FPS    float64 `json:"fps,omitempty"`
}

// fillAssetListFields sets the list-only fields of one page, with one query
// per source whatever the page size. dtos must already carry their display
// metadata (setDisplayMetadata).
func fillAssetListFields(ctx context.Context, q *sqlcgen.Queries, dtos []assetDTO) error {
	if len(dtos) == 0 {
		return nil
	}
	ids := make([]int64, len(dtos))
	byID := make(map[int64]*assetDTO, len(dtos))
	for i := range dtos {
		dto := &dtos[i]
		ids[i], byID[dto.ID] = dto.ID, dto
		dto.AssetListFields = &AssetListFields{Tags: []string{}, Width: dto.DisplayWidth, Height: dto.DisplayHeight}
		if dto.DurationSec > 0 {
			d := dto.DurationSec
			dto.DurationSeconds = &d
		}
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	page := string(raw)

	values, err := q.ListRatingLabelFields(ctx, page)
	if err != nil {
		return err
	}
	type key struct {
		node  int64
		field string
	}
	grouped := map[key][]sqlcgen.AssetField{}
	for _, v := range values {
		k := key{v.NodeID, v.Field}
		grouped[k] = append(grouped[k], v)
	}
	for k, rows := range grouped {
		eff, ok := fields.Effective(rows)
		if !ok {
			continue
		}
		switch k.field {
		case fields.Rating:
			byID[k.node].Rating = eff.Value
		case fields.Label:
			byID[k.node].Label = eff.Value
		}
	}

	tagRows, err := q.ListAssetTagNames(ctx, page)
	if err != nil {
		return err
	}
	for _, t := range tagRows {
		byID[t.NodeID].Tags = append(byID[t.NodeID].Tags, t.Tag)
	}

	places, err := q.ListAssetPlaceNames(ctx, page)
	if err != nil {
		return err
	}
	for _, p := range places {
		byID[p.NodeID].Place = shortPlace(p.City, p.Country, p.CountryCode)
	}

	suggested, err := q.ListAssetSuggestedPlaces(ctx, page)
	if err != nil {
		return err
	}
	for _, sg := range suggested {
		name := suggestedPlaceName(sg.Lat, sg.Lon)
		byID[sg.NodeID].SuggestedPlace = &name
	}

	rates, err := q.ListAssetFrameRates(ctx, page)
	if err != nil {
		return err
	}
	for _, r := range rates {
		if v, err := strconv.ParseFloat(r.Value, 64); err == nil && v > 0 && v <= 1000 {
			byID[r.NodeID].FPS = v
		}
	}
	return nil
}

// suggestedPlaceName names a suggested point with the offline geocoder, in
// shortPlace's form; empty when nothing is near enough.
func suggestedPlaceName(lat, lon float64) string {
	p, ok := geo.Lookup(lat, lon)
	if !ok {
		return ""
	}
	return shortPlace(p.City, p.Country, p.CountryCode)
}

// shortPlace is "city, country", leaving out a part the location lacks. A
// country without a name shows as its code.
func shortPlace(city, country, countryCode string) string {
	if country == "" {
		country = countryCode
	}
	parts := slices.DeleteFunc([]string{city, country}, func(s string) bool { return s == "" })
	return strings.Join(parts, ", ")
}
