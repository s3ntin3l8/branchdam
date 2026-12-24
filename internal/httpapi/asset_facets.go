package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
	"github.com/s3ntin3l8/branchdam/internal/tags"
)

// --- /api/v1/assets/facets ---

type facetOptionDTO struct {
	Value string `json:"value"`
	Label string `json:"label"`
	Count int64  `json:"count"`
}

type AssetFacetsOutput struct {
	Body struct {
		// Legacy global lists kept for backward compatibility.
		CameraMakes  []string `json:"cameraMakes"`
		CameraModels []string `json:"cameraModels"`
		HasAltitude  bool     `json:"hasAltitude"`
		// Filter-aware facet counts (each excludes its own filter).
		CameraMake      []facetOptionDTO `json:"cameraMake"`
		CameraModel     []facetOptionDTO `json:"cameraModel"`
		Person          []facetOptionDTO `json:"person"`
		Location        []facetOptionDTO `json:"location"`
		Label           []facetOptionDTO `json:"label"`
		Rating          []facetOptionDTO `json:"rating"`
		Flag            []facetOptionDTO `json:"flag"`
		Origin          []facetOptionDTO `json:"origin"`
		Device          []facetOptionDTO `json:"device"`
		FPS             []facetOptionDTO `json:"fps"`
		HDR             []facetOptionDTO `json:"hdr"`
		ColorProfile    []facetOptionDTO `json:"colorProfile"`
		StorageLocation []facetOptionDTO `json:"storageLocation"`
		LifecycleState  []facetOptionDTO `json:"lifecycleState"`
		GraphStatus     []facetOptionDTO `json:"graphStatus"`
		MediaType       []facetOptionDTO `json:"mediaType"`
	}
}

func (s *Server) handleListAssetFacets(ctx context.Context, in *ListAssetsInput) (*AssetFacetsOutput, error) {
	if in == nil {
		in = &ListAssetsInput{Stack: true}
	}
	base, smartBy, err := s.prepareAssetSearch(ctx, in)
	if err != nil {
		return nil, err
	}

	smartText := strings.TrimSpace(in.Smart)

	// Request-scoped helper: computes the matching node ID JSON array for f.
	// Uses the given match map when smart search is active (nil without smart search).
	idsJSON := func(f assetFilters, matches map[int64]smartsearch.Match) (string, error) {
		ids, err := s.listAssetIDs(ctx, f)
		if err != nil {
			return "", err
		}
		if matches != nil {
			filtered := make([]int64, 0, len(ids))
			for _, id := range ids {
				if _, ok := matches[id]; ok {
					filtered = append(filtered, id)
				}
			}
			ids = filtered
		}
		raw, err := json.Marshal(ids)
		if err != nil {
			return "", huma.Error500InternalServerError("encode asset ids", err)
		}
		return string(raw), nil
	}

	baseJSON, err := idsJSON(base, smartBy)
	if err != nil {
		return nil, err
	}

	// Reuse baseJSON whenever a facet's own filter is not active.
	// When smart search is active and a facet's own filter is active, re-score
	// over the cleared filter set so self-exclusion works under MaxResults and
	// collection-included rules (EncodeText is cached, so ML is not re-run).
	excluding := func(active bool, clear func(*assetFilters)) (string, error) {
		if !active {
			return baseJSON, nil
		}
		f := base
		clear(&f)
		matches := smartBy
		if smartText != "" {
			var err error
			matches, _, err = s.scoreSmartFilter(ctx, smartText, f)
			if err != nil {
				return "", err
			}
		}
		return idsJSON(f, matches)
	}

	makes, err := s.db.Reader.ListCameraMakeFacets(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("list camera make facets", err)
	}
	models, err := s.db.Reader.ListCameraModelFacets(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("list camera model facets", err)
	}
	hasAltitude, err := s.db.Reader.HasAssetAltitudeFacet(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("check altitude facet", err)
	}

	out := &AssetFacetsOutput{}
	out.Body.CameraMakes = nonNilStrings(makes)
	out.Body.CameraModels = nonNilStrings(models)
	out.Body.HasAltitude = hasAltitude

	// cameraMake
	{
		ids, err := excluding(base.cameraMake.Valid, func(f *assetFilters) { f.cameraMake = sql.NullString{} })
		if err != nil {
			return nil, err
		}
		rows, err := s.db.Reader.CountAssetCameraMakeFacets(ctx, ids)
		if err != nil {
			return nil, huma.Error500InternalServerError("count camera make facets", err)
		}
		opts := make([]facetOptionDTO, 0, len(rows))
		for _, r := range rows {
			opts = append(opts, facetOptionDTO{Value: r.Value, Label: r.Value, Count: r.Count})
		}
		out.Body.CameraMake = opts
	}

	// cameraModel
	{
		ids, err := excluding(base.cameraModel.Valid, func(f *assetFilters) { f.cameraModel = sql.NullString{} })
		if err != nil {
			return nil, err
		}
		rows, err := s.db.Reader.CountAssetCameraModelFacets(ctx, ids)
		if err != nil {
			return nil, huma.Error500InternalServerError("count camera model facets", err)
		}
		opts := make([]facetOptionDTO, 0, len(rows))
		for _, r := range rows {
			opts = append(opts, facetOptionDTO{Value: r.Value, Label: r.Value, Count: r.Count})
		}
		out.Body.CameraModel = opts
	}

	// person
	{
		ids, err := excluding(base.person.Valid, func(f *assetFilters) { f.person = sql.NullString{} })
		if err != nil {
			return nil, err
		}
		rows, err := s.db.Reader.CountAssetPersonFacets(ctx, ids)
		if err != nil {
			return nil, huma.Error500InternalServerError("count person facets", err)
		}
		opts := make([]facetOptionDTO, 0, len(rows))
		for _, r := range rows {
			opts = append(opts, facetOptionDTO{Value: r.Value, Label: r.Value, Count: r.Count})
		}
		out.Body.Person = opts
	}

	// location
	{
		ids, err := excluding(base.location.Valid, func(f *assetFilters) { f.location = sql.NullString{} })
		if err != nil {
			return nil, err
		}
		rows, err := s.db.Reader.CountAssetLocationFacets(ctx, ids)
		if err != nil {
			return nil, huma.Error500InternalServerError("count location facets", err)
		}
		opts := make([]facetOptionDTO, 0, len(rows))
		for _, r := range rows {
			opts = append(opts, facetOptionDTO{Value: r.Value, Label: r.Value, Count: r.Count})
		}
		out.Body.Location = opts
	}

	// label
	{
		ids, err := excluding(base.meta.label.Valid, func(f *assetFilters) { f.meta.label = sql.NullString{} })
		if err != nil {
			return nil, err
		}
		rows, err := s.db.Reader.CountAssetLabelFacets(ctx, ids)
		if err != nil {
			return nil, huma.Error500InternalServerError("count label facets", err)
		}
		opts := make([]facetOptionDTO, 0, len(rows))
		for _, r := range rows {
			opts = append(opts, facetOptionDTO{Value: r.Value, Label: r.Value, Count: r.Count})
		}
		out.Body.Label = opts
	}

	// rating (cumulative count per star threshold: 1+ .. 5+)
	{
		ids, err := excluding(base.meta.minRating.Valid, func(f *assetFilters) { f.meta.minRating = sql.NullInt64{} })
		if err != nil {
			return nil, err
		}
		rows, err := s.db.Reader.CountAssetRatingFacets(ctx, ids)
		if err != nil {
			return nil, huma.Error500InternalServerError("count rating facets", err)
		}
		var cumulative int64
		counts := [6]int64{}
		for _, r := range rows {
			if r.Rating >= 5 {
				cumulative += r.Count
			}
		}
		counts[5] = cumulative
		for star := 4; star >= 1; star-- {
			for _, r := range rows {
				if r.Rating == int64(star) {
					counts[star] += r.Count
				}
			}
			counts[star] += counts[star+1]
		}
		opts := make([]facetOptionDTO, 0, 5)
		for star := 1; star <= 5; star++ {
			if counts[star] > 0 {
				v := strconv.Itoa(star)
				opts = append(opts, facetOptionDTO{Value: v, Label: v + "+", Count: counts[star]})
			}
		}
		out.Body.Rating = opts
	}

	// flag (effective pick / reject field)
	{
		ids, err := excluding(base.meta.pick.Valid, func(f *assetFilters) {
			f.meta.pick = sql.NullString{}
		})
		if err != nil {
			return nil, err
		}
		rows, err := s.db.Reader.CountAssetFlagFacets(ctx, ids)
		if err != nil {
			return nil, huma.Error500InternalServerError("count flag facets", err)
		}
		opts := make([]facetOptionDTO, 0, len(rows))
		for _, r := range rows {
			label := r.Value
			switch r.Value {
			case tags.TagPick:
				label = "Pick"
			case tags.TagReject:
				label = "Reject"
			}
			opts = append(opts, facetOptionDTO{Value: r.Value, Label: label, Count: r.Count})
		}
		out.Body.Flag = opts
	}

	// origin and device (node_origins)
	{
		ids, err := excluding(base.meta.origin.Valid, func(f *assetFilters) { f.meta.origin = sql.NullString{} })
		if err != nil {
			return nil, err
		}
		if out.Body.Origin, err = s.originFacets(ctx, ids); err != nil {
			return nil, err
		}
		ids, err = excluding(base.meta.device.Valid, func(f *assetFilters) { f.meta.device = sql.NullString{} })
		if err != nil {
			return nil, err
		}
		if out.Body.Device, err = s.deviceFacets(ctx, ids); err != nil {
			return nil, err
		}
	}

	// fps
	{
		ids, err := excluding(base.meta.fps.Valid, func(f *assetFilters) { f.meta.fps = sql.NullString{} })
		if err != nil {
			return nil, err
		}
		rows, err := s.db.Reader.CountAssetFPSFacets(ctx, ids)
		if err != nil {
			return nil, huma.Error500InternalServerError("count fps facets", err)
		}
		opts := make([]facetOptionDTO, 0, len(rows))
		for _, r := range rows {
			v := strconv.FormatFloat(r.Fps, 'f', -1, 64)
			opts = append(opts, facetOptionDTO{Value: v, Label: v + " fps", Count: r.Count})
		}
		out.Body.FPS = opts
	}

	// hdr
	{
		ids, err := excluding(base.meta.hdr.Valid, func(f *assetFilters) { f.meta.hdr = sql.NullString{} })
		if err != nil {
			return nil, err
		}
		rows, err := s.db.Reader.CountAssetHDRFacets(ctx, ids)
		if err != nil {
			return nil, huma.Error500InternalServerError("count hdr facets", err)
		}
		opts := make([]facetOptionDTO, 0, len(rows))
		for _, r := range rows {
			label := r.Value
			switch r.Value {
			case "pq":
				label = "PQ (HDR10)"
			case "hlg":
				label = "HLG"
			case "none":
				label = "SDR"
			}
			opts = append(opts, facetOptionDTO{Value: r.Value, Label: label, Count: r.Count})
		}
		out.Body.HDR = opts
	}

	// colorProfile (collapses probe.LogColorProfiles into "log")
	{
		ids, err := excluding(base.meta.colorProfiles.Valid, func(f *assetFilters) { f.meta.colorProfiles = sql.NullString{} })
		if err != nil {
			return nil, err
		}
		rows, err := s.db.Reader.CountAssetColorProfileFacets(ctx, ids)
		if err != nil {
			return nil, huma.Error500InternalServerError("count color profile facets", err)
		}
		buckets := map[string]int64{}
		for _, r := range rows {
			key := r.Value
			if slices.Contains(probe.LogColorProfiles, key) {
				key = "log"
			}
			buckets[key] += r.Count
		}
		opts := make([]facetOptionDTO, 0, len(buckets))
		for _, key := range []string{"normal", "hlg", "log"} {
			if c := buckets[key]; c > 0 {
				label := key
				switch key {
				case "normal":
					label = "Normal"
				case "hlg":
					label = "HLG"
				case "log":
					label = "Log"
				}
				opts = append(opts, facetOptionDTO{Value: key, Label: label, Count: c})
				delete(buckets, key)
			}
		}
		extra := make([]string, 0, len(buckets))
		for k := range buckets {
			extra = append(extra, k)
		}
		sort.Strings(extra)
		for _, k := range extra {
			if c := buckets[k]; c > 0 {
				opts = append(opts, facetOptionDTO{Value: k, Label: k, Count: c})
			}
		}
		out.Body.ColorProfile = opts
	}

	// storageLocation
	{
		ids, err := excluding(base.storageLocationID.Valid, func(f *assetFilters) { f.storageLocationID = sql.NullString{} })
		if err != nil {
			return nil, err
		}
		rows, err := s.db.Reader.CountAssetStorageLocationFacets(ctx, ids)
		if err != nil {
			return nil, huma.Error500InternalServerError("count storage location facets", err)
		}
		opts := make([]facetOptionDTO, 0, len(rows))
		for _, r := range rows {
			opts = append(opts, facetOptionDTO{Value: strconv.FormatInt(r.ID, 10), Label: r.Label, Count: r.Count})
		}
		out.Body.StorageLocation = opts
	}

	// lifecycleState (clearing reverts to the default hide ARCHIVED/TRASHED)
	{
		ids, err := excluding(base.lifecycleState.Valid, func(f *assetFilters) { f.lifecycleState = sql.NullString{} })
		if err != nil {
			return nil, err
		}
		rows, err := s.db.Reader.CountAssetLifecycleStateFacets(ctx, ids)
		if err != nil {
			return nil, huma.Error500InternalServerError("count lifecycle state facets", err)
		}
		opts := make([]facetOptionDTO, 0, len(rows))
		for _, r := range rows {
			opts = append(opts, facetOptionDTO{Value: r.Value, Label: r.Value, Count: r.Count})
		}
		out.Body.LifecycleState = opts
	}

	// graphStatus (also cleared when unlinkedOnly was set)
	{
		ids, err := excluding(base.graphStatus.Valid, func(f *assetFilters) { f.graphStatus = sql.NullString{} })
		if err != nil {
			return nil, err
		}
		rows, err := s.db.Reader.CountAssetGraphStatusFacets(ctx, ids)
		if err != nil {
			return nil, huma.Error500InternalServerError("count graph status facets", err)
		}
		opts := make([]facetOptionDTO, 0, len(rows))
		for _, r := range rows {
			opts = append(opts, facetOptionDTO{Value: r.Value, Label: r.Value, Count: r.Count})
		}
		out.Body.GraphStatus = opts
	}

	// mediaType
	{
		ids, err := excluding(base.frameKind.Valid, func(f *assetFilters) {
			f.frameKind = sql.NullString{}
			f.mediaExtensions = sql.NullString{}
			f.photoExtensions = sql.NullString{}
		})
		if err != nil {
			return nil, err
		}
		videoExt, err := json.Marshal(mediatype.VideoExtensions())
		if err != nil {
			return nil, huma.Error500InternalServerError("encode video extensions", err)
		}
		audioExt, err := json.Marshal(mediatype.AudioExtensions())
		if err != nil {
			return nil, huma.Error500InternalServerError("encode audio extensions", err)
		}
		photoExt, err := json.Marshal(mediatype.PhotoExtensions())
		if err != nil {
			return nil, huma.Error500InternalServerError("encode photo extensions", err)
		}
		row, err := s.db.Reader.CountAssetMediaTypeFacets(ctx, sqlcgen.CountAssetMediaTypeFacetsParams{
			VideoExtensions:   string(videoExt),
			AudioExtensions:   string(audioExt),
			PhotoExtensions:   string(photoExt),
			IncludeCompanions: base.includeCompanions,
			Ids:               ids,
		})
		if err != nil {
			return nil, huma.Error500InternalServerError("count media type facets", err)
		}
		candidates := []facetOptionDTO{
			{Value: "photo", Label: "Photos", Count: row.PhotoCount},
			{Value: "video", Label: "Videos", Count: row.VideoCount},
			{Value: "audio", Label: "Audio", Count: row.AudioCount},
			{Value: "timelapse", Label: "Timelapses", Count: row.TimelapseCount},
			{Value: "panorama", Label: "Panoramas", Count: row.PanoramaCount},
		}
		opts := make([]facetOptionDTO, 0, len(candidates))
		for _, c := range candidates {
			if c.Count > 0 {
				opts = append(opts, c)
			}
		}
		out.Body.MediaType = opts
	}

	return out, nil
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
