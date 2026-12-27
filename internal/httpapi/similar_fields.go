package httpapi

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// similarLocationDTO is get_asset's location without the parts that take
// more than the page's one query (altitudes, source and basis node ids, who
// set it and when); the field names are locationDTO's.
type similarLocationDTO struct {
	Lat         float64       `json:"lat"`
	Lon         float64       `json:"lon"`
	Source      string        `json:"source"`
	CountryCode string        `json:"countryCode"`
	Country     string        `json:"country"`
	Admin1      string        `json:"admin1"`
	City        string        `json:"city"`
	Estimated   bool          `json:"estimated"`
	Places      []placeRefDTO `json:"places"`
}

// similarCandidates returns the nodes the request's filters let through,
// using the asset list's own filter code, or nil when no filter is set. It
// also validates the filters.
func (s *Server) similarCandidates(ctx context.Context, f assetFilters) (map[int64]bool, error) {
	if !f.frameKind.Valid && !f.location.Valid && !f.meta.capturedFrom.Valid && !f.meta.capturedTo.Valid {
		return nil, nil
	}
	ids, err := s.listAssetIDs(ctx, f)
	if err != nil {
		return nil, err
	}
	allowed := make(map[int64]bool, len(ids))
	for _, id := range ids {
		allowed[id] = true
	}
	return allowed, nil
}

// similarFilters parses the narrowing inputs as the asset list does, except
// that mediaType takes only photo and video.
func similarFilters(in *SimilarAssetsInput) (assetFilters, error) {
	// Checked here as well as by Huma's tags: the MCP backend reaches this
	// without query validation.
	if _, err := normalizeStringFilterList("mediaType", in.MediaType, 0, []string{"photo", "video"}); err != nil {
		return assetFilters{}, err
	}
	return buildAssetFilters(&ListAssetsInput{
		MediaType:    in.MediaType,
		CapturedFrom: in.CapturedFrom,
		CapturedTo:   in.CapturedTo,
		Location:     in.Location,
	})
}

// fillSimilarFields sets the media type, capture time, size, duration and
// place of one page of results with a single query.
func fillSimilarFields(ctx context.Context, q *sqlcgen.Queries, assets []similarAssetDTO) error {
	if len(assets) == 0 {
		return nil
	}
	ids := make([]int64, len(assets))
	byID := make(map[int64]*similarAssetDTO, len(assets))
	for i := range assets {
		ids[i], byID[assets[i].ID] = assets[i].ID, &assets[i]
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	rows, err := q.ListSimilarAssetFields(ctx, string(raw))
	if err != nil {
		return err
	}
	for _, r := range rows {
		a := byID[r.ID]
		if mt := compactMediaType(r.FileExt); mt != "other" {
			a.MediaType = mt
		}
		if r.CapturedAtCorrectedUnix.Valid {
			a.CapturedAtUnix = &r.CapturedAtCorrectedUnix.Int64
		}
		if r.CaptureUtcOffsetMin.Valid {
			a.CaptureUtcOffsetMin = &r.CaptureUtcOffsetMin.Int64
		}
		display := assetDTO{FileExt: r.FileExt}
		setDisplayMetadata(&display, r.DisplayMetadata)
		a.Width, a.Height = display.DisplayWidth, display.DisplayHeight
		if display.DurationSec > 0 {
			a.DurationSeconds = &display.DurationSec
		}
		if !r.Lat.Valid || !r.Lon.Valid {
			continue
		}
		places := []placeRefDTO{}
		if err := json.Unmarshal([]byte(r.Places), &places); err != nil {
			return err
		}
		// get_asset's order: ORDER BY name COLLATE NOCASE, id.
		slices.SortFunc(places, func(x, y placeRefDTO) int {
			return cmp.Or(cmp.Compare(nocase(x.Name), nocase(y.Name)), cmp.Compare(x.ID, y.ID))
		})
		a.Location = &similarLocationDTO{
			Lat: r.Lat.Float64, Lon: r.Lon.Float64, Source: r.Source.String,
			CountryCode: r.CountryCode.String, Country: r.Country.String,
			Admin1: r.Admin1.String, City: r.City.String,
			Estimated: r.Estimated, Places: places,
		}
	}
	return nil
}

// nocase folds as SQLite's NOCASE collation does: ASCII letters only.
func nocase(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, s)
}
