package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/geo"
	"github.com/s3ntin3l8/branchdam/internal/geotag"
)

const (
	placeNameMaxRunes   = 64
	cityFacetLimit      = 200
	maxLocationClusters = 2000
	maxLocationRows     = 10000
	defaultMapZoom      = 2
	maxMapZoom          = 22
)

// isLocationReadAPI reports the location routes an MCP read token may GET
// (PAT group tags-read, like tags). Writes are not listed: they fall
// through to the admin group, and the handlers refuse assistants.
func isLocationReadAPI(method, path string) bool {
	if method != http.MethodGet && method != http.MethodHead {
		return false
	}
	if path == "/api/v1/locations" || path == "/api/v1/locations/points" || path == "/api/v1/places" || path == "/api/v1/location-suggestions" {
		return true
	}
	rest, ok := strings.CutPrefix(path, "/api/v1/assets/")
	if !ok {
		return false
	}
	parts := strings.Split(rest, "/")
	return len(parts) == 2 && parts[0] != "" && (parts[1] == "location" || parts[1] == "location-suggestion" || parts[1] == "track")
}

// isLocationWriteAPI reports the paths whose writes a non-admin person
// may make: their manual location and hand-set capture time on an asset,
// the named places, and the location suggestions they review.
func isLocationWriteAPI(path string) bool {
	if path == "/api/v1/places" || path == "/api/v1/location-suggestions/bulk" {
		return true
	}
	if rest, ok := strings.CutPrefix(path, "/api/v1/places/"); ok {
		return rest != "" && !strings.Contains(rest, "/")
	}
	if rest, ok := strings.CutPrefix(path, "/api/v1/location-suggestions/"); ok {
		parts := strings.Split(rest, "/")
		if len(parts) == 2 && parts[0] != "" {
			return parts[1] == "confirm" || parts[1] == "reject"
		}
		return false
	}
	rest, ok := strings.CutPrefix(path, "/api/v1/assets/")
	if !ok {
		return false
	}
	parts := strings.Split(rest, "/")
	return len(parts) == 2 && parts[0] != "" && (parts[1] == "location" || parts[1] == "capture-time")
}

type placeRefDTO struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type locationDTO struct {
	Lat         float64 `json:"lat"`
	Lon         float64 `json:"lon"`
	Source      string  `json:"source"`
	SourceNode  *int64  `json:"sourceNodeId,omitempty"`
	CountryCode string  `json:"countryCode"`
	Country     string  `json:"country"`
	Admin1      string  `json:"admin1"`
	City        string  `json:"city"`
	SetByUserID *int64  `json:"setByUserId,omitempty"`
	UpdatedAt   int64   `json:"updatedAt"`
	// Estimated reports a point nobody measured or placed: a suggestion
	// confirmed as proposed, or a lineage copy of one. EstimatedFrom are the
	// clips shot nearby in time it was taken from (two when interpolated).
	Estimated     bool    `json:"estimated"`
	EstimatedFrom []int64 `json:"estimatedFromNodeIds,omitempty"`
	// AltitudeM is the height above sea level the file's own GPS (or a DJI
	// photo's absolute altitude) states; RelativeAltitudeM is a DJI photo's
	// height above take-off. Both are omitted when not stored.
	AltitudeM         *float64 `json:"altitudeM,omitempty"`
	RelativeAltitudeM *float64 `json:"relativeAltitudeM,omitempty"`
	// Places are the named places whose radius contains the point.
	Places []placeRefDTO `json:"places"`
}

type placeDTO struct {
	ID              int64   `json:"id"`
	Name            string  `json:"name"`
	Lat             float64 `json:"lat"`
	Lon             float64 `json:"lon"`
	RadiusM         float64 `json:"radiusM"`
	CreatedByUserID int64   `json:"createdByUserId"`
	CreatedAt       int64   `json:"createdAt"`
	UpdatedAt       int64   `json:"updatedAt"`
}

func toPlaceDTO(p sqlcgen.Place) placeDTO {
	return placeDTO{
		ID: p.ID, Name: p.Name, Lat: p.Lat, Lon: p.Lon, RadiusM: p.RadiusM,
		CreatedByUserID: p.CreatedByUserID, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
	}
}

// loadLocation reads a node's location and place memberships. nil, nil
// means the node has no location.
func (s *Server) loadLocation(ctx context.Context, q *sqlcgen.Queries, nodeID int64) (*locationDTO, error) {
	row, err := q.GetNodeLocation(ctx, nodeID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	places, err := q.ListNodePlaces(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	dto := &locationDTO{
		Lat: row.Lat, Lon: row.Lon, Source: row.Source,
		CountryCode: row.CountryCode, Country: row.Country, Admin1: row.Admin1, City: row.City,
		UpdatedAt: row.UpdatedAt, Places: make([]placeRefDTO, len(places)),
	}
	if row.SourceNodeID.Valid {
		v := row.SourceNodeID.Int64
		dto.SourceNode = &v
	}
	if row.SetByUserID.Valid {
		v := row.SetByUserID.Int64
		dto.SetByUserID = &v
	}
	for i, p := range places {
		dto.Places[i] = placeRefDTO{ID: p.ID, Name: p.Name}
	}
	switch est, err := q.GetLocationEstimate(ctx, nodeID); {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return nil, err
	default:
		dto.Estimated = true
		dto.EstimatedFrom = []int64{est.BasisNodeID}
		if est.BasisAfterNodeID.Valid {
			dto.EstimatedFrom = append(dto.EstimatedFrom, est.BasisAfterNodeID.Int64)
		}
	}
	// The stored heights belong to the file's own GPS fix: a person's manual
	// location, or one copied down the lineage, may be somewhere else.
	if row.Source == "exif" {
		if dto.AltitudeM, err = loadAltitude(ctx, q, nodeID, "Composite:GPSAltitude", "DJI:AbsoluteAltitude"); err != nil {
			return nil, err
		}
		if dto.RelativeAltitudeM, err = loadAltitude(ctx, q, nodeID, "DJI:RelativeAltitude"); err != nil {
			return nil, err
		}
	}
	return dto, nil
}

// loadAltitude returns the first of the node's own exiftool metadata keys
// holding a finite number, or nil when none does.
func loadAltitude(ctx context.Context, q *sqlcgen.Queries, nodeID int64, keys ...string) (*float64, error) {
	for _, key := range keys {
		v, err := q.GetNodeMetadataValue(ctx, sqlcgen.GetNodeMetadataValueParams{NodeID: nodeID, Source: "exiftool", Key: key})
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if f, perr := strconv.ParseFloat(v, 64); perr == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return &f, nil
		}
	}
	return nil, nil
}

// locationEditor resolves the person behind a location or place write.
// Assistants (OAuth MCP sessions, mcp:* tokens) may read locations but
// never set them: a manual location outranks GPS evidence.
func (s *Server) locationEditor(ctx context.Context) (int64, error) {
	actor, err := s.enrichmentActor(ctx)
	if err != nil {
		return 0, err
	}
	if actor.Source != "user" {
		return 0, huma.Error403Forbidden("locations and places are set by a person")
	}
	return actor.UserID, nil
}

// validCoordinate rejects out-of-range points and (0, 0): geo.Valid treats
// it as "no fix", and a manual (0, 0) would pin an asset to an unnamed
// point in the sea, outranking its real GPS until cleared.
func validCoordinate(lat, lon float64) error {
	if !geo.Valid(lat, lon) {
		return huma.Error400BadRequest("lat must be -90..90 and lon -180..180, and not 0,0")
	}
	return nil
}

type AssetLocationOutput struct {
	Body struct {
		Location *locationDTO `json:"location"`
	}
}

func (s *Server) handleGetAssetLocation(ctx context.Context, in *AssetPathInput) (*AssetLocationOutput, error) {
	if err := s.enrichmentNode(ctx, in.ID); err != nil {
		return nil, err
	}
	loc, err := s.loadLocation(ctx, s.db.Reader, in.ID)
	if err != nil {
		return nil, huma.Error500InternalServerError("get location", err)
	}
	out := &AssetLocationOutput{}
	out.Body.Location = loc
	return out, nil
}

type trackPointDTO struct {
	TMs         int64    `json:"tMs"`
	Lat         float64  `json:"lat"`
	Lon         float64  `json:"lon"`
	AltRel      *float64 `json:"altRel,omitempty"`
	AltAbs      *float64 `json:"altAbs,omitempty"`
	Roll        *float64 `json:"roll,omitempty"`
	Pitch       *float64 `json:"pitch,omitempty"`
	Yaw         *float64 `json:"yaw,omitempty"`
	GimbalPitch *float64 `json:"gimbalPitch,omitempty"`
	GimbalYaw   *float64 `json:"gimbalYaw,omitempty"`
	GimbalRoll  *float64 `json:"gimbalRoll,omitempty"`
}

type trackGeometryDTO struct {
	Type        string `json:"type"`
	Coordinates any    `json:"coordinates"`
}

type trackPropertiesDTO struct {
	NodeID     int64           `json:"nodeId"`
	PointCount int             `json:"pointCount"`
	MaxAltRel  *float64        `json:"maxAltRel,omitempty"`
	MaxAltAbs  *float64        `json:"maxAltAbs,omitempty"`
	DistanceM  float64         `json:"distanceM"`
	Points     []trackPointDTO `json:"points"`
}

type trackFeatureDTO struct {
	Type       string             `json:"type"`
	Geometry   trackGeometryDTO   `json:"geometry"`
	Properties trackPropertiesDTO `json:"properties"`
}

// AssetTrackOutput is a GeoJSON FeatureCollection representing a video asset's
// downsampled DJI flight track.
type AssetTrackOutput struct {
	Body struct {
		Type     string            `json:"type"`
		BBox     []float64         `json:"bbox,omitempty"`
		Features []trackFeatureDTO `json:"features"`
	}
}

func (s *Server) handleGetAssetTrack(ctx context.Context, in *AssetPathInput) (*AssetTrackOutput, error) {
	if err := s.enrichmentNode(ctx, in.ID); err != nil {
		return nil, err
	}
	rows, err := s.db.Reader.ListNodeTrack(ctx, in.ID)
	if err != nil {
		return nil, huma.Error500InternalServerError("get track", err)
	}
	out := &AssetTrackOutput{}
	out.Body.Type = "FeatureCollection"
	if len(rows) == 0 {
		out.Body.Features = []trackFeatureDTO{}
		return out, nil
	}

	points := make([]trackPointDTO, len(rows))
	coords := make([][]float64, len(rows))
	minLat, maxLat := rows[0].Lat, rows[0].Lat
	minLon, maxLon := rows[0].Lon, rows[0].Lon
	var maxAltRel, maxAltAbs *float64
	var distanceM float64

	for i, r := range rows {
		if r.Lat < minLat {
			minLat = r.Lat
		}
		if r.Lat > maxLat {
			maxLat = r.Lat
		}
		if r.Lon < minLon {
			minLon = r.Lon
		}
		if r.Lon > maxLon {
			maxLon = r.Lon
		}
		if i > 0 {
			distanceM += geo.DistanceKm(rows[i-1].Lat, rows[i-1].Lon, r.Lat, r.Lon) * 1000.0
		}
		pt := trackPointDTO{
			TMs: r.TMs,
			Lat: r.Lat,
			Lon: r.Lon,
		}
		if r.AltRel.Valid {
			v := r.AltRel.Float64
			pt.AltRel = &v
			if maxAltRel == nil || v > *maxAltRel {
				c := v
				maxAltRel = &c
			}
			coords[i] = []float64{r.Lon, r.Lat, v}
		} else {
			coords[i] = []float64{r.Lon, r.Lat}
		}
		if r.AltAbs.Valid {
			v := r.AltAbs.Float64
			pt.AltAbs = &v
			if maxAltAbs == nil || v > *maxAltAbs {
				c := v
				maxAltAbs = &c
			}
		}
		pt.Roll = optFloat64(r.Roll)
		pt.Pitch = optFloat64(r.Pitch)
		pt.Yaw = optFloat64(r.Yaw)
		pt.GimbalPitch = optFloat64(r.GimbalPitch)
		pt.GimbalYaw = optFloat64(r.GimbalYaw)
		pt.GimbalRoll = optFloat64(r.GimbalRoll)
		points[i] = pt
	}

	geom := trackGeometryDTO{
		Type:        "LineString",
		Coordinates: coords,
	}
	if len(coords) == 1 {
		geom = trackGeometryDTO{
			Type:        "Point",
			Coordinates: coords[0],
		}
	}

	out.Body.BBox = []float64{minLon, minLat, maxLon, maxLat}
	out.Body.Features = []trackFeatureDTO{{
		Type:     "Feature",
		Geometry: geom,
		Properties: trackPropertiesDTO{
			NodeID:     in.ID,
			PointCount: len(rows),
			MaxAltRel:  maxAltRel,
			MaxAltAbs:  maxAltAbs,
			DistanceM:  math.Round(distanceM*100) / 100,
			Points:     points,
		},
	}}
	return out, nil
}

func optFloat64(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	c := v.Float64
	return &c
}

type PutAssetLocationInput struct {
	ID   int64 `path:"id"`
	Body struct {
		Lat float64 `json:"lat" minimum:"-90" maximum:"90"`
		Lon float64 `json:"lon" minimum:"-180" maximum:"180"`
	}
}

func (s *Server) handlePutAssetLocation(ctx context.Context, in *PutAssetLocationInput) (*AssetLocationOutput, error) {
	if err := validCoordinate(in.Body.Lat, in.Body.Lon); err != nil {
		return nil, err
	}
	if err := s.enrichmentNode(ctx, in.ID); err != nil {
		return nil, err
	}
	userID, err := s.locationEditor(ctx)
	if err != nil {
		return nil, err
	}
	var loc *locationDTO
	err = s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		if err := geotag.SetUserLocationTx(ctx, q, in.ID, in.Body.Lat, in.Body.Lon, userID); err != nil {
			return err
		}
		loc, err = s.loadLocation(ctx, q, in.ID)
		return err
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("set location", err)
	}
	if err := s.writeEnrichmentAudit(ctx, audit.EventLocationSet, in.ID, map[string]any{
		"lat": in.Body.Lat, "lon": in.Body.Lon, "city": loc.City, "countryCode": loc.CountryCode,
	}); err != nil {
		return nil, err
	}
	s.autoInherit(ctx, in.ID)
	out := &AssetLocationOutput{}
	out.Body.Location = loc
	return out, nil
}

type OKOutput struct {
	Body struct {
		OK bool `json:"ok"`
	}
}

func okOutput() *OKOutput {
	out := &OKOutput{}
	out.Body.OK = true
	return out
}

// handleDeleteAssetLocation clears a manual location. The automatic one
// (if the asset has GPS evidence) comes back on the geotag worker's next
// pass, which this kicks.
func (s *Server) handleDeleteAssetLocation(ctx context.Context, in *AssetPathInput) (*OKOutput, error) {
	if err := s.enrichmentNode(ctx, in.ID); err != nil {
		return nil, err
	}
	if _, err := s.locationEditor(ctx); err != nil {
		return nil, err
	}
	var cleared bool
	err := s.db.InTx(ctx, func(q *sqlcgen.Queries) (err error) {
		cleared, err = geotag.ClearUserLocationTx(ctx, q, in.ID)
		return err
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("clear location", err)
	}
	if !cleared {
		return nil, huma.Error404NotFound("asset has no manual location")
	}
	if err := s.writeEnrichmentAudit(ctx, audit.EventLocationCleared, in.ID, nil); err != nil {
		return nil, err
	}
	s.geotag.Kick()
	return okOutput(), nil
}

type countryFacetDTO struct {
	CountryCode string `json:"countryCode"`
	Country     string `json:"country"`
	Count       int64  `json:"count"`
}

type cityFacetDTO struct {
	City        string `json:"city"`
	Admin1      string `json:"admin1"`
	CountryCode string `json:"countryCode"`
	Country     string `json:"country"`
	Count       int64  `json:"count"`
}

type placeFacetDTO struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Count int64  `json:"count"`
}

type ListLocationsOutput struct {
	Body struct {
		Countries []countryFacetDTO `json:"countries"`
		Cities    []cityFacetDTO    `json:"cities"`
		Places    []placeFacetDTO   `json:"places"`
	}
}

// handleListLocations returns location facets with live-asset counts,
// for the asset list's location filter and MCP list_locations. Cities are
// the most common cityFacetLimit.
func (s *Server) handleListLocations(ctx context.Context, _ *struct{}) (*ListLocationsOutput, error) {
	countries, err := s.db.Reader.ListCountryFacets(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("list countries", err)
	}
	cities, err := s.db.Reader.ListCityFacets(ctx, cityFacetLimit)
	if err != nil {
		return nil, huma.Error500InternalServerError("list cities", err)
	}
	places, err := s.db.Reader.ListPlaceFacets(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("list places", err)
	}
	out := &ListLocationsOutput{}
	out.Body.Countries = make([]countryFacetDTO, len(countries))
	for i, r := range countries {
		out.Body.Countries[i] = countryFacetDTO{CountryCode: r.CountryCode, Country: r.Country, Count: r.Count}
	}
	out.Body.Cities = make([]cityFacetDTO, len(cities))
	for i, r := range cities {
		out.Body.Cities[i] = cityFacetDTO{City: r.City, Admin1: r.Admin1, CountryCode: r.CountryCode, Country: r.Country, Count: r.Count}
	}
	out.Body.Places = make([]placeFacetDTO, len(places))
	for i, r := range places {
		out.Body.Places[i] = placeFacetDTO{ID: r.ID, Name: r.Name, Count: r.Count}
	}
	return out, nil
}

type locationPointDTO struct {
	Lat      float64 `json:"lat"`
	Lon      float64 `json:"lon"`
	Count    int64   `json:"count"`
	AssetID  *int64  `json:"assetId,omitempty"`
	HasTrack bool    `json:"hasTrack"`
}

type ListLocationPointsInput struct {
	BBox string `query:"bbox" doc:"Bounding box minLon,minLat,maxLon,maxLat"`
	Zoom string `query:"zoom" doc:"Map zoom level (0..22)"`

	CameraMake           []string      `query:"cameraMake,explode"`
	CameraModel          []string      `query:"cameraModel,explode"`
	GraphStatus          []string      `query:"graphStatus,explode" enum:"UNLINKED,LINKED,NEEDS_REVIEW,ROOT"`
	StorageLocationID    []int64       `query:"storageLocationId,explode"`
	LifecycleState       []string      `query:"lifecycleState,explode" enum:"ACTIVE,MISSING,ARCHIVED,HIDDEN,TRASHED"`
	UnlinkedOnly         bool          `query:"unlinkedOnly"`
	IncludeCompanions    bool          `query:"includeCompanions"`
	MediaType            []string      `query:"mediaType,explode" enum:"photo,video,audio,timelapse,panorama"`
	MinDuration          durationParam `query:"minDuration" minimum:"0"`
	MaxDuration          durationParam `query:"maxDuration" minimum:"0"`
	UploadedByUserID     int64         `query:"uploadedByUserId" default:"0"`
	Q                    string        `query:"q" maxLength:"256"`
	Tag                  string        `query:"tag" maxLength:"64"`
	Location             []string      `query:"location,explode" maxLength:"128"`
	Person               []string      `query:"person,explode" maxLength:"128"`
	CapturedFrom         string        `query:"capturedFrom" maxLength:"64"`
	CapturedTo           string        `query:"capturedTo" maxLength:"64"`
	AddedFrom            string        `query:"addedFrom" maxLength:"64"`
	AddedTo              string        `query:"addedTo" maxLength:"64"`
	MinRating            int64         `query:"minRating" default:"0" minimum:"0" maximum:"5"`
	Label                []string      `query:"label,explode" maxLength:"64"`
	Undescribed          bool          `query:"undescribed"`
	HasMetadataConflicts bool          `query:"hasMetadataConflicts"`
	EditedNotExported    bool          `query:"editedNotExported"`
	Final                bool          `query:"final"`
	EditOutdated         bool          `query:"editOutdated"`
	Pick                 []string      `query:"pick,explode" maxLength:"16"`
	Origin               []string      `query:"origin,explode" maxLength:"16" enum:"mobile,agent,browser,scan,inbox"`
	Device               []string      `query:"device,explode" maxLength:"128"`
	Published            []string      `query:"published,explode" maxLength:"16" enum:"yes,no,pending,conflict"`
	MinQuality           int64         `query:"minQuality" default:"0" minimum:"0" maximum:"100"`
	MinAltitude          string        `query:"minAltitude" maxLength:"32"`
	MaxAltitude          string        `query:"maxAltitude" maxLength:"32"`
	HDR                  []string      `query:"hdr,explode" enum:"pq,hlg,none"`
	ColorProfile         []string      `query:"colorProfile,explode" enum:"log,hlg,normal"`
	Orientation          string        `query:"orientation" enum:"landscape,portrait,square"`
	FPS                  []string      `query:"fps,explode" maxLength:"16"`
	Smart                string        `query:"smart" maxLength:"256"`
	Collection           int64         `query:"collection" default:"0" minimum:"0"`
}

func (in *ListLocationPointsInput) toListAssetsInput() ListAssetsInput {
	return ListAssetsInput{
		CameraMake:           in.CameraMake,
		CameraModel:          in.CameraModel,
		GraphStatus:          in.GraphStatus,
		StorageLocationID:    in.StorageLocationID,
		LifecycleState:       in.LifecycleState,
		UnlinkedOnly:         in.UnlinkedOnly,
		IncludeCompanions:    in.IncludeCompanions,
		MediaType:            in.MediaType,
		MinDuration:          in.MinDuration,
		MaxDuration:          in.MaxDuration,
		UploadedByUserID:     in.UploadedByUserID,
		Q:                    in.Q,
		Tag:                  in.Tag,
		Location:             in.Location,
		Person:               in.Person,
		CapturedFrom:         in.CapturedFrom,
		CapturedTo:           in.CapturedTo,
		AddedFrom:            in.AddedFrom,
		AddedTo:              in.AddedTo,
		MinRating:            in.MinRating,
		Label:                in.Label,
		Undescribed:          in.Undescribed,
		HasMetadataConflicts: in.HasMetadataConflicts,
		EditedNotExported:    in.EditedNotExported, EditOutdated: in.EditOutdated,
		Final:        in.Final,
		Pick:         in.Pick,
		Origin:       in.Origin,
		Device:       in.Device,
		Published:    in.Published,
		MinQuality:   in.MinQuality,
		MinAltitude:  in.MinAltitude,
		MaxAltitude:  in.MaxAltitude,
		HDR:          in.HDR,
		ColorProfile: in.ColorProfile,
		Orientation:  in.Orientation,
		FPS:          in.FPS,
		Smart:        in.Smart,
		Collection:   in.Collection,
	}
}

type ListLocationPointsOutput struct {
	Body []locationPointDTO `json:"body"`
}

func parseBBox(raw string) (minLon, minLat, maxLon, maxLat float64, err error) {
	parts := strings.Split(strings.TrimSpace(raw), ",")
	if len(parts) != 4 {
		return 0, 0, 0, 0, huma.Error400BadRequest("bbox must be minLon,minLat,maxLon,maxLat")
	}
	vals := make([]float64, 4)
	for i, p := range parts {
		v, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, 0, 0, 0, huma.Error400BadRequest("bbox coordinates must be finite numbers")
		}
		vals[i] = v
	}
	minLon, minLat, maxLon, maxLat = vals[0], vals[1], vals[2], vals[3]
	if minLat < -90 || maxLat > 90 || minLat > maxLat {
		return 0, 0, 0, 0, huma.Error400BadRequest("bbox latitude must satisfy -90 <= minLat <= maxLat <= 90")
	}
	if minLon < -180 || minLon > 180 || maxLon < -180 || maxLon > 180 {
		return 0, 0, 0, 0, huma.Error400BadRequest("bbox longitude must be in -180..180")
	}
	return minLon, minLat, maxLon, maxLat, nil
}

func parseZoom(raw string) (int, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return defaultMapZoom, nil
	}
	z, err := strconv.Atoi(s)
	if err != nil {
		return 0, huma.Error400BadRequest("zoom must be an integer")
	}
	if z < 0 {
		z = 0
	} else if z > maxMapZoom {
		z = maxMapZoom
	}
	return z, nil
}

func clusterPointsByGrid(rows []sqlcgen.ListLocationsInBBoxRow, zoom, maxClusters int) []locationPointDTO {
	if len(rows) == 0 {
		return make([]locationPointDTO, 0)
	}
	// Divide each web-mercator tile width (360 / 2^zoom) into 8 grid cells.
	cellDeg := 360.0 / (math.Pow(2, float64(zoom)) * 8.0)
	type cellKey struct {
		x int64
		y int64
	}
	type acc struct {
		sumLat   float64
		sumLon   float64
		count    int64
		lastID   int64
		hasTrack bool
	}
	cells := make(map[cellKey]*acc)
	for _, r := range rows {
		k := cellKey{
			x: int64(math.Floor((r.Lon + 180.0) / cellDeg)),
			y: int64(math.Floor((r.Lat + 90.0) / cellDeg)),
		}
		a := cells[k]
		if a == nil {
			a = &acc{}
			cells[k] = a
		}
		a.sumLat += r.Lat
		a.sumLon += r.Lon
		a.count++
		a.lastID = r.NodeID
		a.hasTrack = r.HasTrack
	}

	out := make([]locationPointDTO, 0, len(cells))
	for _, a := range cells {
		dto := locationPointDTO{
			Lat:   a.sumLat / float64(a.count),
			Lon:   a.sumLon / float64(a.count),
			Count: a.count,
		}
		if a.count == 1 {
			id := a.lastID
			dto.AssetID = &id
			dto.HasTrack = a.hasTrack
		}
		out = append(out, dto)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		if out[i].Lat != out[j].Lat {
			return out[i].Lat < out[j].Lat
		}
		return out[i].Lon < out[j].Lon
	})
	if len(out) > maxClusters {
		out = out[:maxClusters]
	}
	return out
}

func (s *Server) handleListLocationPoints(ctx context.Context, in *ListLocationPointsInput) (*ListLocationPointsOutput, error) {
	minLon, minLat, maxLon, maxLat, err := parseBBox(in.BBox)
	if err != nil {
		return nil, err
	}
	zoom, err := parseZoom(in.Zoom)
	if err != nil {
		return nil, err
	}

	listIn := in.toListAssetsInput()
	var rows []sqlcgen.ListLocationsInBBoxRow
	if reflect.ValueOf(listIn).IsZero() {
		// Bounded by maxLocationRows so large libraries do not pull the full table
		// per pan; clusters are sampled from those rows.
		rows, err = s.db.Reader.ListLocationsInBBox(ctx, sqlcgen.ListLocationsInBBoxParams{
			MinLat: minLat,
			MaxLat: maxLat,
			MinLon: minLon,
			MaxLon: maxLon,
			Lim:    maxLocationRows,
		})
		if err != nil {
			return nil, huma.Error500InternalServerError("list location points", err)
		}
	} else {
		if err := checkListFilters(&listIn); err != nil {
			return nil, err
		}
		f, smartBy, err := s.prepareAssetSearch(ctx, &listIn)
		if err != nil {
			return nil, err
		}
		var ids []int64
		if smartBy != nil {
			ids = make([]int64, 0, len(smartBy))
			for id := range smartBy {
				ids = append(ids, id)
			}
		} else {
			ids, err = s.listAssetIDs(ctx, f)
			if err != nil {
				return nil, err
			}
		}
		if len(ids) > 0 {
			rawIDs, err := json.Marshal(ids)
			if err != nil {
				return nil, huma.Error500InternalServerError("encode asset ids", err)
			}
			filtered, err := s.db.Reader.ListFilteredLocationsInBBox(ctx, sqlcgen.ListFilteredLocationsInBBoxParams{
				Ids:    string(rawIDs),
				MinLat: minLat,
				MaxLat: maxLat,
				MinLon: minLon,
				MaxLon: maxLon,
				Lim:    maxLocationRows,
			})
			if err != nil {
				return nil, huma.Error500InternalServerError("list filtered location points", err)
			}
			rows = make([]sqlcgen.ListLocationsInBBoxRow, len(filtered))
			for i, r := range filtered {
				rows[i] = sqlcgen.ListLocationsInBBoxRow(r)
			}
		}
	}

	return &ListLocationPointsOutput{
		Body: clusterPointsByGrid(rows, zoom, maxLocationClusters),
	}, nil
}

type ListPlacesOutput struct {
	Body struct {
		Places []placeDTO `json:"places"`
	}
}

func (s *Server) handleListPlaces(ctx context.Context, _ *struct{}) (*ListPlacesOutput, error) {
	rows, err := s.db.Reader.ListPlaces(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("list places", err)
	}
	out := &ListPlacesOutput{}
	out.Body.Places = make([]placeDTO, len(rows))
	for i, r := range rows {
		out.Body.Places[i] = toPlaceDTO(r)
	}
	return out, nil
}

type placeBody struct {
	Name    string  `json:"name" maxLength:"256"`
	Lat     float64 `json:"lat" minimum:"-90" maximum:"90"`
	Lon     float64 `json:"lon" minimum:"-180" maximum:"180"`
	RadiusM float64 `json:"radiusM" minimum:"10" maximum:"50000"`
}

func (b placeBody) normalize() (placeBody, error) {
	b.Name = strings.TrimSpace(b.Name)
	if b.Name == "" || utf8.RuneCountInString(b.Name) > placeNameMaxRunes {
		return b, huma.Error400BadRequest("name must be 1 to 64 characters")
	}
	for _, r := range b.Name {
		if unicode.IsControl(r) {
			return b, huma.Error400BadRequest("name must not contain control characters")
		}
	}
	if err := validCoordinate(b.Lat, b.Lon); err != nil {
		return b, err
	}
	if b.RadiusM < 10 || b.RadiusM > 50000 {
		return b, huma.Error400BadRequest("radiusM must be 10 to 50000")
	}
	return b, nil
}

type CreatePlaceInput struct {
	Body placeBody
}

type PlaceOutput struct {
	Body placeDTO
}

func (s *Server) handleCreatePlace(ctx context.Context, in *CreatePlaceInput) (*PlaceOutput, error) {
	body, err := in.Body.normalize()
	if err != nil {
		return nil, err
	}
	userID, err := s.locationEditor(ctx)
	if err != nil {
		return nil, err
	}
	var place sqlcgen.Place
	err = s.db.InTx(ctx, func(q *sqlcgen.Queries) (err error) {
		place, err = q.InsertPlace(ctx, sqlcgen.InsertPlaceParams{
			Name: body.Name, Lat: body.Lat, Lon: body.Lon, RadiusM: body.RadiusM, CreatedByUserID: userID,
		})
		return err
	})
	if isUniqueViolation(err) {
		return nil, huma.Error409Conflict("a place with that name already exists")
	}
	if err == nil {
		err = geotag.RefreshPlace(ctx, s.db, place)
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("create place", err)
	}
	if err := s.writePlaceAudit(ctx, audit.EventPlaceCreated, place); err != nil {
		return nil, err
	}
	return &PlaceOutput{Body: toPlaceDTO(place)}, nil
}

type UpdatePlaceInput struct {
	ID   int64 `path:"id"`
	Body placeBody
}

func (s *Server) handleUpdatePlace(ctx context.Context, in *UpdatePlaceInput) (*PlaceOutput, error) {
	body, err := in.Body.normalize()
	if err != nil {
		return nil, err
	}
	if _, err := s.locationEditor(ctx); err != nil {
		return nil, err
	}
	var place sqlcgen.Place
	err = s.db.InTx(ctx, func(q *sqlcgen.Queries) (err error) {
		place, err = q.UpdatePlace(ctx, sqlcgen.UpdatePlaceParams{
			ID: in.ID, Name: body.Name, Lat: body.Lat, Lon: body.Lon, RadiusM: body.RadiusM,
		})
		if err != nil {
			return err
		}
		return q.DeleteNodePlacesForPlace(ctx, place.ID)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("place not found")
	}
	if isUniqueViolation(err) {
		return nil, huma.Error409Conflict("a place with that name already exists")
	}
	if err == nil {
		err = geotag.RefreshPlace(ctx, s.db, place)
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("update place", err)
	}
	if err := s.writePlaceAudit(ctx, audit.EventPlaceUpdated, place); err != nil {
		return nil, err
	}
	return &PlaceOutput{Body: toPlaceDTO(place)}, nil
}

type PlacePathInput struct {
	ID int64 `path:"id"`
}

func (s *Server) handleDeletePlace(ctx context.Context, in *PlacePathInput) (*OKOutput, error) {
	if _, err := s.locationEditor(ctx); err != nil {
		return nil, err
	}
	var place sqlcgen.Place
	var deleted bool
	err := s.db.InTx(ctx, func(q *sqlcgen.Queries) (err error) {
		place, err = q.GetPlace(ctx, in.ID)
		if err != nil {
			return err
		}
		deleted, err = geotag.DeletePlaceTx(ctx, q, in.ID)
		return err
	})
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !deleted) {
		return nil, huma.Error404NotFound("place not found")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("delete place", err)
	}
	if err := s.writePlaceAudit(ctx, audit.EventPlaceDeleted, place); err != nil {
		return nil, err
	}
	return okOutput(), nil
}

func (s *Server) writePlaceAudit(ctx context.Context, event string, p sqlcgen.Place) error {
	if s.audit != nil {
		if err := s.audit.WriteActorAudit(ctx, principalFromCtx(ctx), event, "place", strconv.FormatInt(p.ID, 10), map[string]any{
			"name": p.Name, "lat": p.Lat, "lon": p.Lon, "radiusM": p.RadiusM,
		}); err != nil {
			return huma.Error500InternalServerError("write audit", err)
		}
	}
	if s.hub != nil {
		s.hub.Broadcast()
	}
	return nil
}
