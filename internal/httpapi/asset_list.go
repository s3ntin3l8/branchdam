package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
)

type ListAssetsInput struct {
	Limit             int64    `query:"limit" default:"50" minimum:"1" maximum:"500"`
	Offset            int64    `query:"offset" default:"0" minimum:"0"`
	CameraMake        []string `query:"cameraMake,explode"`
	CameraModel       []string `query:"cameraModel,explode"`
	GraphStatus       []string `query:"graphStatus,explode" enum:"UNLINKED,LINKED,NEEDS_REVIEW,ROOT"`
	StorageLocationID []int64  `query:"storageLocationId,explode"`
	LifecycleState    []string `query:"lifecycleState,explode" enum:"ACTIVE,MISSING,ARCHIVED,HIDDEN,TRASHED" doc:"lifecycle state filter; omitted lists every state but ARCHIVED and TRASHED"`
	UnlinkedOnly      bool     `query:"unlinkedOnly"`
	IncludeCompanions bool     `query:"includeCompanions" doc:"include companion files (.srt, .lrf, .xmp, .aac, frame-set frames, camera RAW+JPEG pairs) that are normally folded under a live parent"`

	MediaType   []string      `query:"mediaType,explode" enum:"photo,video,audio,timelapse,panorama"`
	MinDuration durationParam `query:"minDuration" minimum:"0" doc:"Minimum duration in seconds (inclusive)"`
	MaxDuration durationParam `query:"maxDuration" minimum:"0" doc:"Maximum duration in seconds (inclusive); greater than minDuration when both are set"`

	// UploadedByUserID, when > 0, restricts the list to assets the
	// given user uploaded (media_nodes.uploaded_by_user_id). The SPA's
	// "My uploads" filter pins it to the request's own id via the
	// /api/v1/me + /api/v1/users round-trip. 0 disables the filter.
	UploadedByUserID int64 `query:"uploadedByUserId" default:"0"`
	// Q searches filename, relative path, selected camera/project metadata,
	// tags and annotation text. Tokens are quoted FTS5 prefixes combined
	// with AND. Exact UUIDs also match; blank disables q.
	Q string `query:"q" maxLength:"256"`
	// Tag is an exact normalised tag. Blank disables the filter.
	// It combines with q and the other filters.
	Tag string `query:"tag" maxLength:"64"`
	// Location matches a resolved city, region, country (name or ISO
	// code) or named place, case-insensitively. Blank disables it.
	Location []string `query:"location,explode" maxLength:"128"`
	Person   []string `query:"person,explode" maxLength:"128"`
	// PersonID selects one named person by face cluster id (a stable alias
	// for the person name, which is unique), or "none" for the assets
	// without a named person. It replaces person when both are given. An id that no longer
	// names a person matches nothing. It is a view parameter of the person
	// sections (docs/asset-list.md): collections and bulk filters do not
	// store it.
	PersonID string `query:"personId" maxLength:"20" doc:"a named person's id, or none; replaces person"`
	// CapturedFrom and CapturedTo bound the capture time as RFC 3339
	// instants, half-open [from, to). The client turns a picked day into
	// instants in its own time zone; the server never guesses one. A node
	// without a capture time never matches a range. Blank disables a bound.
	CapturedFrom string `query:"capturedFrom" maxLength:"64"`
	CapturedTo   string `query:"capturedTo" maxLength:"64"`
	// AddedFrom and AddedTo bound when the node was indexed (created_at)
	// as RFC 3339 instants, half-open [from, to). Blank disables a bound.
	AddedFrom string `query:"addedFrom" maxLength:"64"`
	AddedTo   string `query:"addedTo" maxLength:"64"`
	// MinRating keeps files whose effective rating (asset_fields: a user
	// value outranks the file's own XMP:Rating) is at least this many
	// stars. 0 disables it.
	MinRating int64 `query:"minRating" default:"0" minimum:"0" maximum:"5"`
	// Label matches the effective colour label (a user value outranks the
	// file's XMP:Label, e.g. "Red"), case-insensitively. Blank disables it.
	Label []string `query:"label,explode" maxLength:"64"`
	// Undescribed keeps assets with no description from any source
	// (user or assistant). false disables it.
	Undescribed          bool `query:"undescribed"`
	HasMetadataConflicts bool `query:"hasMetadataConflicts" doc:"Only assets whose sidecar and embedded metadata disagree"`
	// EditedNotExported keeps live assets a desktop photo catalog marks as edited
	// (catalog_annotations.edited_at) that have no live child linked by a
	// FINAL_EXPORT or DERIVED_FROM edge that is not REJECTED (a CAMERA_PAIR camera JPEG is no export). false disables it.
	EditedNotExported bool `query:"editedNotExported" doc:"Only assets with edit settings and no export"`
	// Final keeps finished films (docs/curation.md 5.4). false disables it.
	Final bool `query:"final" doc:"Only finals: finished films"`
	// EditOutdated keeps live assets whose export is older than the latest
	// change of their develop settings or catalog edits.
	EditOutdated bool `query:"editOutdated" doc:"Only assets whose export is older than their latest edit settings"`
	// Pick keeps assets whose effective pick field (user > catalog > assistant
	// > embedded) matches any value
	// (pick or reject). Validated in metadataFilterParams so invalid values
	// return 400.
	Pick []string `query:"pick,explode" maxLength:"16" doc:"Effective pick/reject field (pick or reject); repeat for any-of"`
	// Origin and Device keep assets by where their file came from
	// (node_origins): the kind of source, and the agent id of the paired
	// device that created it. Both are any-of.
	Origin []string `query:"origin,explode" maxLength:"16" enum:"mobile,agent,browser,scan,inbox" doc:"Where the file came from (mobile, agent, browser, scan, inbox); repeat for any-of"`
	Device []string `query:"device,explode" maxLength:"128" doc:"Agent id of the device that created the asset; repeat for any-of"`
	// Published keeps assets by their publish state (v_publish_state).
	Published []string `query:"published,explode" maxLength:"16" enum:"yes,no,pending,conflict" doc:"Publish state: yes, no, pending or conflict; repeat for any-of"`
	// MinQuality keeps assets whose quality score (0-100, computed by the
	// smart-search worker; docs/smart-search.md "Quality scores") is at
	// least this. Unscored assets never match. 0 disables it.
	MinQuality int64 `query:"minQuality" default:"0" minimum:"0" maximum:"100"`
	// MinAltitude and MaxAltitude filter assets by their DJI flight track
	// max altitude in meters (DJISRT:MaxAltRel, falling back to MaxAltAbs).
	MinAltitude string `query:"minAltitude" maxLength:"32"`
	MaxAltitude string `query:"maxAltitude" maxLength:"32"`
	// HDR keeps videos whose dynamic range (node_metadata ffprobe:hdr,
	// docs/schema.md "Video production fields") is pq, hlg or none. Blank
	// disables it.
	HDR []string `query:"hdr,explode" enum:"pq,hlg,none"`
	// ColorProfile keeps videos whose camera-recorded colour profile
	// (node_metadata internal:color_profile) is log (any profile in
	// probe.LogColorProfiles), hlg or normal. Blank disables it.
	ColorProfile []string `query:"colorProfile,explode" enum:"log,hlg,normal"`
	// Orientation keeps assets whose displayed size (after video rotation
	// or EXIF orientation, matching probe.DisplaySize) is landscape,
	// portrait or square. Unknown sizes match none. Blank disables it.
	Orientation string `query:"orientation" enum:"landscape,portrait,square"`
	// FPS keeps videos whose frame rate (ffprobe:fps) equals this at 2
	// decimals, so 29.97 matches a stored 29.97 and 23.976 a stored 23.976
	// but 30 never matches 29.97. Blank disables it.
	FPS []string `query:"fps,explode" maxLength:"16"`
	// Smart is a semantic search (docs/smart-search.md): assets whose
	// frames look like the text, e.g. "red car on a bridge". It combines
	// with every other filter (only the filtered assets are ranked) and is
	// capped at smartSearch.maxResults matches. 503 while smart search is
	// off or the Immich ML service is unreachable. Blank disables it.
	Smart string `query:"smart" maxLength:"256"`
	// Sort picks the list order from a fixed whitelist; anything else is
	// a 422 from Huma's enum validation before the handler runs. The
	// default is relevance for smart, bm25 for q, otherwise id DESC;
	// explicit newest uses id DESC. relevance without smart is id DESC.
	// quality orders by quality score, best first, unscored assets last.
	// Every sort tiebreaks on id so paging stays stable.
	Sort string `query:"sort" enum:"newest,relevance,name_asc,name_desc,created_asc,created_desc,captured_asc,captured_desc,size_asc,size_desc,camera_asc,camera_desc,quality"`
	// Collection applies a collection's hand-picked lists on top of the
	// other filters: (matches them AND not excluded) OR included. It must
	// be visible to the caller. 0 disables it; it is never stored in a
	// collection's query (listParamsUnstored).
	Collection int64 `query:"collection" default:"0" minimum:"0" doc:"apply this collection's included and excluded assets to the list"`
	// CollectionPreview, with Collection set, computes membership as if
	// this request's own filters were the collection's stored query, so
	// the list previews what saving them would hold. Request-only, never
	// stored (listParamsUnstored); no effect without Collection.
	CollectionPreview bool `query:"collectionPreview" doc:"with collection: treat this request's filters as the collection's query (preview before saving)"`
	// GroupBy orders the list by group first, for a grid split into
	// sections (docs/asset-list.md); GET /api/v1/assets/groups returns the
	// groups. It cannot be combined with smart= or sort=relevance. Blank
	// leaves the order alone.
	GroupBy string `query:"groupBy" enum:"day,month,year,place,camera,person" doc:"order the list by group first; see GET /api/v1/assets/groups (person is groups only)"`
	// TzOffsetMin is the caller's current UTC offset in minutes. The day,
	// month and year groups break at that zone's midnight.
	TzOffsetMin int64 `query:"tzOffsetMin" default:"0" minimum:"-840" maximum:"840" doc:"caller's UTC offset in minutes, used by the day, month and year groups"`
	// Stack folds versions into one row per original (docs/schema.md
	// "Version stacks"). It is a view setting, never stored in a collection.
	// Huma's default applies to HTTP requests only: an input built in Go
	// lists every node unless it sets this.
	Stack bool `query:"stack" default:"true" doc:"fold each asset's versions into one row (stackCount)"`
}

// nameQueryParam normalises literal asset/user search input into
// the nullable name_query the sqlc queries take: NULL when blank.
func nameQueryParam(q string) sql.NullString {
	q = strings.TrimSpace(q)
	if q == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: q, Valid: true}
}

// assetFTSQuery quotes each user term so operators, quotes and punctuation
// cannot become FTS query syntax. The only syntax we add is AND and prefix *.
// Always return valid MATCH syntax, even when no searchable terms remain.
func assetFTSQuery(q string) sql.NullString {
	// Mirror unicode61 word categories, plus our explicit % token character.
	// Splitting punctuation here ensures EVERY token receives a prefix marker,
	// rather than only the final token in a quoted multi-token phrase.
	terms := strings.FieldsFunc(q, func(r rune) bool {
		return r != '%' && !unicode.IsLetter(r) && !unicode.IsNumber(r) &&
			!unicode.IsMark(r) && !unicode.Is(unicode.Co, r)
	})
	if len(terms) == 0 {
		// An empty quoted phrase matches nothing; NULL/empty MATCH is invalid.
		return sql.NullString{String: `""`, Valid: true}
	}
	for i, term := range terms {
		terms[i] = `"` + strings.ReplaceAll(term, `"`, `""`) + `"*`
	}
	return sql.NullString{String: strings.Join(terms, " AND "), Valid: true}
}

// metadataFilters holds the metadata filters in the nullable form the list queries take.
type metadataFilters struct {
	minDuration, maxDuration sql.NullInt64
	capturedFrom, capturedTo sql.NullInt64
	addedFrom, addedTo       sql.NullInt64
	minRating                sql.NullInt64
	label                    sql.NullString
	undescribed              sql.NullInt64
	hasMetadataConflicts     bool
	editedNotExported        bool
	final                    bool
	editOutdated             bool
	pick                     sql.NullString
	origin, device           sql.NullString
	published                sql.NullString
	minQuality               sql.NullFloat64
	minAltitude, maxAltitude sql.NullFloat64
	hdr                      sql.NullString
	colorProfiles            sql.NullString
	orientation              sql.NullString
	videoExtensions          sql.NullString
	photoExtensions          sql.NullString
	fps                      sql.NullString
}

// metadataFilterParams validates and converts the capture-range, rating
// and label inputs. It runs in the handler, not only through Huma's tags,
// because the MCP backend calls handleListAssets directly.
func metadataFilterParams(in *ListAssetsInput) (metadataFilters, error) {
	f := metadataFilters{hasMetadataConflicts: in.HasMetadataConflicts, editedNotExported: in.EditedNotExported, final: in.Final, editOutdated: in.EditOutdated}
	f.minDuration, f.maxDuration = sql.NullInt64(in.MinDuration), sql.NullInt64(in.MaxDuration)
	if (f.minDuration.Valid && f.minDuration.Int64 < 0) || (f.maxDuration.Valid && f.maxDuration.Int64 < 0) {
		return f, huma.Error422UnprocessableEntity("duration bounds must be >= 0")
	}
	if f.minDuration.Valid && f.maxDuration.Valid && f.maxDuration.Int64 <= f.minDuration.Int64 {
		return f, huma.Error422UnprocessableEntity("maxDuration must be greater than minDuration")
	}
	parse := func(name, v string) (sql.NullInt64, error) {
		v = strings.TrimSpace(v)
		if v == "" {
			return sql.NullInt64{}, nil
		}
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return sql.NullInt64{}, huma.Error422UnprocessableEntity(name + " must be an RFC 3339 date-time, e.g. 2025-06-01T00:00:00+02:00")
		}
		return sql.NullInt64{Int64: t.Unix(), Valid: true}, nil
	}
	var err error
	if f.capturedFrom, err = parse("capturedFrom", in.CapturedFrom); err != nil {
		return f, err
	}
	if f.capturedTo, err = parse("capturedTo", in.CapturedTo); err != nil {
		return f, err
	}
	if f.capturedFrom.Valid && f.capturedTo.Valid && f.capturedTo.Int64 <= f.capturedFrom.Int64 {
		return f, huma.Error422UnprocessableEntity("capturedTo must be after capturedFrom")
	}
	if f.addedFrom, err = parse("addedFrom", in.AddedFrom); err != nil {
		return f, err
	}
	if f.addedTo, err = parse("addedTo", in.AddedTo); err != nil {
		return f, err
	}
	if f.addedFrom.Valid && f.addedTo.Valid && f.addedTo.Int64 <= f.addedFrom.Int64 {
		return f, huma.Error422UnprocessableEntity("addedTo must be after addedFrom")
	}
	if in.MinRating < 0 || in.MinRating > 5 {
		return f, huma.Error422UnprocessableEntity("minRating must be between 0 and 5")
	}
	if in.MinRating > 0 {
		f.minRating = sql.NullInt64{Int64: in.MinRating, Valid: true}
	}
	labels, err := normalizeStringFilterList("label", in.Label, 64, nil)
	if err != nil {
		return f, err
	}
	if f.label, err = encodeStringFilterJSON(labels); err != nil {
		return f, err
	}
	if in.Undescribed {
		f.undescribed = sql.NullInt64{Int64: 1, Valid: true}
	}
	if err := checkMultiFilterCap("pick", len(in.Pick)); err != nil {
		return f, err
	}
	var picks []string
	for _, raw := range in.Pick {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		if v != "pick" && v != "reject" {
			return f, huma.Error400BadRequest("pick must be pick or reject")
		}
		if !slices.Contains(picks, v) {
			picks = append(picks, v)
		}
	}
	if f.pick, err = encodeStringFilterJSON(picks); err != nil {
		return f, err
	}
	if f.origin, f.device, err = originFilterParams(in); err != nil {
		return f, err
	}
	if f.published, err = publishedFilterParam(in); err != nil {
		return f, err
	}
	if in.MinQuality < 0 || in.MinQuality > 100 {
		return f, huma.Error422UnprocessableEntity("minQuality must be between 0 and 100")
	}
	if in.MinQuality > 0 {
		f.minQuality = sql.NullFloat64{Float64: float64(in.MinQuality), Valid: true}
	}
	parseAlt := func(name, raw string) (sql.NullFloat64, error) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return sql.NullFloat64{}, nil
		}
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return sql.NullFloat64{}, huma.Error422UnprocessableEntity(name + " must be a finite number")
		}
		return sql.NullFloat64{Float64: v, Valid: true}, nil
	}
	if f.minAltitude, err = parseAlt("minAltitude", in.MinAltitude); err != nil {
		return f, err
	}
	if f.maxAltitude, err = parseAlt("maxAltitude", in.MaxAltitude); err != nil {
		return f, err
	}
	if f.minAltitude.Valid && f.maxAltitude.Valid && f.maxAltitude.Float64 < f.minAltitude.Float64 {
		return f, huma.Error422UnprocessableEntity("maxAltitude must be at least minAltitude")
	}
	// hdr, colorProfile and fps are checked here as well as by Huma's tags:
	// the bulk filter and the MCP backend reach this without query validation.
	hdrVals, err := normalizeStringFilterList("hdr", in.HDR, 0, []string{"pq", "hlg", "none"})
	if err != nil {
		return f, err
	}
	if f.hdr, err = encodeStringFilterJSON(hdrVals); err != nil {
		return f, err
	}
	cpInputs, err := normalizeStringFilterList("colorProfile", in.ColorProfile, 0, []string{"log", probe.ColorProfileHLG, probe.ColorProfileNormal})
	if err != nil {
		return f, err
	}
	var colorProfiles []string
	for _, cp := range cpInputs {
		var expanded []string
		if cp == "log" {
			expanded = probe.LogColorProfiles
		} else {
			expanded = []string{cp}
		}
		for _, e := range expanded {
			if !slices.Contains(colorProfiles, e) {
				colorProfiles = append(colorProfiles, e)
			}
		}
	}
	if f.colorProfiles, err = encodeStringFilterJSON(colorProfiles); err != nil {
		return f, err
	}
	switch in.Orientation {
	case "":
	case "landscape", "portrait", "square":
		f.orientation = sql.NullString{String: in.Orientation, Valid: true}
		f.videoExtensions = sql.NullString{String: previewExtensionsJSON, Valid: true}
		f.photoExtensions = sql.NullString{String: photoExtensionsJSON, Valid: true}
	default:
		return f, huma.Error422UnprocessableEntity("orientation must be one of landscape, portrait, square")
	}
	fpsInputs, err := normalizeStringFilterList("fps", in.FPS, 16, nil)
	if err != nil {
		return f, err
	}
	var fpsVals []float64
	for _, raw := range fpsInputs {
		// A plain decimal only: ParseFloat alone would also take 1e1, +30
		// and 0x1p-2, which the SPA's fpsFromParams rejects.
		if !fpsDecimalRe.MatchString(raw) {
			return f, huma.Error422UnprocessableEntity(fpsInvalidMsg)
		}
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || v <= 0 || v > 1000 {
			return f, huma.Error422UnprocessableEntity(fpsInvalidMsg)
		}
		fpsVals = append(fpsVals, v)
	}
	if f.fps, err = encodeFloat64FilterList(fpsVals); err != nil {
		return f, err
	}
	return f, nil
}

// fpsDecimalRe is the fps filter's accepted spelling: digits with an
// optional fractional part, no sign, exponent or hex.
var fpsDecimalRe = regexp.MustCompile(`^\d+(\.\d+)?$`)

const fpsInvalidMsg = "fps must be a decimal greater than 0 and at most 1000, e.g. 29.97"

type ListAssetsOutput struct {
	Body struct {
		Assets []assetDTO `json:"assets"`
		Total  int64      `json:"total"`
	}
}

func (s *Server) handleListAssets(ctx context.Context, in *ListAssetsInput) (*ListAssetsOutput, error) {
	f, smartBy, err := s.prepareAssetSearch(ctx, in)
	if err != nil {
		return nil, err
	}

	rows, columns, total, err := s.listPageAndTotal(ctx, f, in.Limit, in.Offset)
	if err != nil {
		return nil, err
	}

	out := &ListAssetsOutput{}
	out.Body.Assets, err = s.assetListDTOs(ctx, f, smartBy, in.Q, rows, columns)
	if err != nil {
		return nil, err
	}
	if f.stack {
		ids := make([]int64, len(rows))
		for i, r := range rows {
			ids[i] = r.ID
		}
		counts, err := s.stackCounts(ctx, f, ids)
		if err != nil {
			return nil, huma.Error500InternalServerError("count version stacks", err)
		}
		for i := range out.Body.Assets {
			out.Body.Assets[i].StackCount = counts[out.Body.Assets[i].ID]
		}
	}
	out.Body.Total = total
	return out, nil
}

var (
	assetListInternalMetaKeys = []string{
		qualityScoreMetadataKey,
		probe.CaptureTimeSourceMetadataKey,
		probe.ColorProfileMetadataKey,
	}
	// previewExtensionsJSON and photoExtensionsJSON are the JSON arrays of
	// extensions accepted by list queries, computed once at init to match
	// ocr.CandidateExtensionsJSON.
	previewExtensionsJSON = func() string {
		// json.Marshal cannot fail for a []string.
		raw, _ := json.Marshal(mediatype.VideoExtensions())
		return string(raw)
	}()
	photoExtensionsJSON = func() string {
		// json.Marshal cannot fail for a []string.
		raw, _ := json.Marshal(mediatype.PhotoExtensions())
		return string(raw)
	}()
)

// assetListDTOs decorates list rows with everything the asset list shows
// beside the node, in the rows' order. q and smartBy annotate search matches.
func (s *Server) assetListDTOs(ctx context.Context, f assetFilters, smartBy map[int64]smartsearch.Match, q string, rows []sqlcgen.MediaNode, columns map[int64]pageColumns) ([]assetDTO, error) {
	ids := make([]int64, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}

	var (
		metaByKey         map[string]map[int64]string
		orphans           map[int64]bool
		conflicts         map[int64]bool
		companions        map[int64]int64
		cameraPairs       map[int64]bool
		transcriptMatches map[int64]transcriptMatchDTO
		ocrMatches        map[int64]ocrMatchDTO
		personMatchByID   map[int64]personMatchDTO
	)
	assets := make([]assetDTO, len(rows))
	for i, r := range rows {
		assets[i] = s.assetDTOFor(r)
		setDisplayMetadata(&assets[i], columns[r.ID].display)
		assets[i].PreviewNodeID = columns[r.ID].previewNodeID
		assets[i].LensModel = r.LensModel.String
	}
	listed := make([]*assetDTO, len(assets))
	for i := range assets {
		listed[i] = &assets[i]
	}

	if err := s.db.ReadTx(ctx, func(rq *sqlcgen.Queries) error {
		var err error
		metaByKey, err = internalMetadataByKeys(ctx, rq, ids, assetListInternalMetaKeys)
		if err != nil {
			return huma.Error500InternalServerError("list internal asset metadata", err)
		}
		orphans, err = orphanedCompanionIDs(ctx, rq, ids)
		if err != nil {
			return huma.Error500InternalServerError("list orphaned companions", err)
		}
		conflicts, companions, cameraPairs, err = tileMarkers(ctx, rq, ids)
		if err != nil {
			return huma.Error500InternalServerError("list asset markers", err)
		}
		if err := fillAssetListFields(ctx, rq, assets); err != nil {
			return huma.Error500InternalServerError("list asset fields", err)
		}
		if err := fillPublishStates(ctx, rq, assets); err != nil {
			return huma.Error500InternalServerError("list publish states", err)
		}
		if err := fillFrameSets(ctx, rq, listed...); err != nil {
			return huma.Error500InternalServerError("list frame sets", err)
		}
		transcriptMatches, err = s.annotateTranscriptMatches(ctx, rq, rows, f.transcriptSources, q)
		if err != nil {
			return err
		}
		ocrMatches, err = s.annotateOcrMatches(ctx, rq, rows, f.ocrSources, q)
		if err != nil {
			return err
		}
		personMatchByID, err = s.personMatches(ctx, rq, f.person, ids)
		if err != nil {
			return err
		}
		return nil
	}); err != nil {
		return nil, err
	}

	captureSources := metaByKey[probe.CaptureTimeSourceMetadataKey]
	colorProfiles := metaByKey[probe.ColorProfileMetadataKey]
	qualityMeta := metaByKey[qualityScoreMetadataKey]

	// One LUT resolution (file stats) per distinct profile and camera, kept
	// outside the read transaction.
	lutHints := map[[2]string]*displayLutDTO{}
	lutHint := func(profile, camera string) *displayLutDTO {
		key := [2]string{profile, camera}
		hint, seen := lutHints[key]
		if !seen {
			hint = s.displayLutFor(profile, camera)
			lutHints[key] = hint
		}
		return hint
	}
	for i, r := range rows {
		assets[i].OrphanedCompanion = orphans[r.ID]
		assets[i].CaptureTimeSource = captureSources[r.ID]
		assets[i].ColorProfile = colorProfiles[r.ID]
		assets[i].DisplayLut = lutHint(colorProfiles[r.ID], r.CameraModel.String)
		assets[i].HasMetadataConflicts = conflicts[r.ID]
		assets[i].CompanionCount = companions[r.ID]
		assets[i].CameraPair = cameraPairs[r.ID]
		if m, ok := smartBy[r.ID]; ok {
			assets[i].SmartMatch = &smartMatchDTO{Score: m.Score, FrameMs: m.FrameMs}
		}
		if m, ok := transcriptMatches[r.ID]; ok {
			assets[i].TranscriptMatch = &m
		}
		if m, ok := ocrMatches[r.ID]; ok {
			assets[i].OcrMatch = &m
		}
		if m, ok := personMatchByID[r.ID]; ok {
			assets[i].PersonMatch = &m
		}
		if raw, ok := qualityMeta[r.ID]; ok {
			if v, ok := parseQualityScore(raw); ok {
				assets[i].QualityScore = &v
			}
		}
	}
	return assets, nil
}

// latestIngestMaxGap is the maximum gap between consecutive indexed assets
// in the newest ingest burst.
const latestIngestMaxGap = 30 * time.Minute

type LatestIngestBody struct {
	From  string `json:"from,omitempty" doc:"RFC 3339 start of the newest ingest burst"`
	To    string `json:"to,omitempty" doc:"RFC 3339 exclusive end of the newest ingest burst"`
	Count int64  `json:"count" doc:"Number of live non-folded assets in the newest ingest burst"`
}

type LatestIngestOutput struct {
	Body LatestIngestBody `json:"body"`
}

func (s *Server) handleLatestIngest(ctx context.Context, _ *struct{}) (*LatestIngestOutput, error) {
	row, err := s.db.Reader.GetLatestIngestBurst(ctx, int64(latestIngestMaxGap.Seconds()))
	if err != nil {
		return nil, huma.Error500InternalServerError("latest ingest burst", err)
	}
	if row.NodeCount == 0 {
		return &LatestIngestOutput{Body: LatestIngestBody{Count: 0}}, nil
	}
	return &LatestIngestOutput{
		Body: LatestIngestBody{
			From:  time.Unix(row.MinCreatedAt, 0).UTC().Format(time.RFC3339),
			To:    time.Unix(row.MaxCreatedAt+1, 0).UTC().Format(time.RFC3339),
			Count: row.NodeCount,
		},
	}, nil
}

// prepareAssetSearch builds the list filters and, when in.Smart is set,
// ranks the assets the other filters let through and folds the ranking into
// the filters as an encoded match list. It returns the match map for
// annotating results (nil without a smart search). The asset list,
// collection count and metadata export share it.
func (s *Server) prepareAssetSearch(ctx context.Context, in *ListAssetsInput) (assetFilters, map[int64]smartsearch.Match, error) {
	f, err := buildAssetFilters(in)
	if err != nil {
		return f, nil, err
	}
	if err := s.applyPersonID(ctx, in.PersonID, &f); err != nil {
		return f, nil, err
	}
	if in.Collection > 0 {
		var preview *ListAssetsInput
		if in.CollectionPreview {
			preview = in
		}
		if err := s.applyCollectionMembership(ctx, in.Collection, &f, preview); err != nil {
			return f, nil, err
		}
	}

	// Spoken words and on-screen text are part of q=: both auxiliary FTS
	// indexes contribute hits to the list's own match list, so a word only
	// said or only shown in a clip finds it. A node found through both
	// indexes appears once in the merged list.
	if strings.TrimSpace(in.Q) != "" {
		transcriptHits, transcriptSources, err := s.transcriptHits(ctx, f.ftsQuery.String)
		if err != nil {
			return f, nil, err
		}
		ocrHits, ocrSources, err := s.ocrHits(ctx, f.ftsQuery.String)
		if err != nil {
			return f, nil, err
		}
		if f.transcript, err = encodeTranscriptMatches(mergeSearchHits(transcriptHits, ocrHits)); err != nil {
			return f, nil, huma.Error500InternalServerError("encode text matches", err)
		}
		f.transcriptSources = transcriptSources
		f.ocrSources = ocrSources
	}

	var smartBy map[int64]smartsearch.Match
	if text := strings.TrimSpace(in.Smart); text != "" {
		var pairs [][2]float64
		smartBy, pairs, err = s.scoreSmartFilter(ctx, text, f)
		if err != nil {
			return f, nil, err
		}
		raw, err := json.Marshal(pairs)
		if err != nil {
			return f, nil, huma.Error500InternalServerError("encode smart matches", err)
		}
		// An empty match list still has to select nothing, so it is
		// encoded too: a NULL smart param would mean "no smart filter".
		f.smart = sql.NullString{String: string(raw), Valid: true}
	}
	return f, smartBy, nil
}

// scoreSmartFilter ranks the assets allowed by f (unstacked, with a
// collection's hand-picked included assets scored separately so they never
// consume a maxResults slot) and returns the match map and encoded score pairs.
func (s *Server) scoreSmartFilter(ctx context.Context, text string, f assetFilters) (map[int64]smartsearch.Match, [][2]float64, error) {
	// Score only the assets the list's other filters let through, so
	// smart=beach&person=Anna ranks all of Anna's clips rather than
	// intersecting with a global top-N. With no other filter this is
	// every live asset: the maxResults cap then counts only assets the
	// list can show (never a trashed or superseded one).
	// Ranking sees every node: stacking applies to what matched.
	unstacked := f
	unstacked.stack = false
	ids, err := s.listAssetIDs(ctx, unstacked)
	if err != nil {
		return nil, nil, err
	}
	// A collection's included assets are listed whatever they score, so
	// they are ranked apart and never take a maxResults slot from an
	// asset that has to match the filter.
	var included []int64
	if f.collection.Valid {
		picked, err := s.db.Reader.ListSavedSearchIncludedIDs(ctx, f.collection.Int64)
		if err != nil {
			return nil, nil, huma.Error500InternalServerError("list included assets", err)
		}
		ids, included = splitIDs(ids, picked)
	}
	matches, err := s.smartSearchMatches(ctx, text, ids)
	if err != nil {
		return nil, nil, err
	}
	if len(included) > 0 {
		extra, err := s.smartSearchMatches(ctx, text, included)
		if err != nil {
			return nil, nil, err
		}
		matches = append(matches, extra...)
	}
	smartBy := make(map[int64]smartsearch.Match, len(matches))
	pairs := make([][2]float64, len(matches))
	for i, m := range matches {
		smartBy[m.NodeID] = m
		pairs[i] = [2]float64{float64(m.NodeID), m.Score}
	}
	return smartBy, pairs, nil
}

// listAssetIDs is every id the list's filters let through, unordered and
// ignoring f.smart. Smart search ranks these and the group summary
// aggregates them. It is never nil.
func (s *Server) listAssetIDs(ctx context.Context, f assetFilters) ([]int64, error) {
	var ids []int64
	var err error
	if !f.hasFilters() {
		params := sqlcgen.ListMediaNodeIDsSearchParams{
			Stack:     f.stack,
			NameQuery: f.nameQuery, FtsQuery: f.ftsQuery, Tag: f.tag, Location: f.location, Person: f.person,
			Transcript: f.transcript, IncludeCompanions: f.includeCompanions,
			MediaExtensions: f.mediaExtensions, PhotoExtensions: f.photoExtensions, FrameKind: f.frameKind, MinDuration: f.meta.minDuration, MaxDuration: f.meta.maxDuration,
			Collection: f.collection, HandPickedOnly: f.handPickedOnly,
			CapturedFrom: f.meta.capturedFrom, CapturedTo: f.meta.capturedTo, AddedFrom: f.meta.addedFrom, AddedTo: f.meta.addedTo, MinRating: f.meta.minRating, Label: f.meta.label, Undescribed: f.meta.undescribed, HasMetadataConflicts: f.meta.hasMetadataConflicts, EditedNotExported: f.meta.editedNotExported, EditOutdated: f.meta.editOutdated, FinalOnly: f.meta.final, Pick: f.meta.pick, Origin: f.meta.origin, Device: f.meta.device, Published: f.meta.published, MinQuality: f.meta.minQuality, MinAltitude: f.meta.minAltitude, MaxAltitude: f.meta.maxAltitude, Hdr: f.meta.hdr, ColorProfiles: f.meta.colorProfiles, Orientation: f.meta.orientation, VideoExtensions: f.meta.videoExtensions, OrientationPhotoExtensions: f.meta.photoExtensions, Fps: f.meta.fps,
		}
		if !f.stack {
			ids, err = s.db.Reader.ListMediaNodeIDsSearchUnstacked(ctx, sqlcgen.ListMediaNodeIDsSearchUnstackedParams{
				NameQuery: f.nameQuery, FtsQuery: f.ftsQuery, Tag: f.tag, Location: f.location, Person: f.person,
				Transcript: f.transcript, IncludeCompanions: f.includeCompanions,
				MediaExtensions: f.mediaExtensions, PhotoExtensions: f.photoExtensions, FrameKind: f.frameKind, MinDuration: f.meta.minDuration, MaxDuration: f.meta.maxDuration,
				Collection: f.collection, HandPickedOnly: f.handPickedOnly,
				CapturedFrom: f.meta.capturedFrom, CapturedTo: f.meta.capturedTo, AddedFrom: f.meta.addedFrom, AddedTo: f.meta.addedTo, MinRating: f.meta.minRating, Label: f.meta.label, Undescribed: f.meta.undescribed, HasMetadataConflicts: f.meta.hasMetadataConflicts, EditedNotExported: f.meta.editedNotExported, EditOutdated: f.meta.editOutdated, FinalOnly: f.meta.final, Pick: f.meta.pick, Origin: f.meta.origin, Device: f.meta.device, Published: f.meta.published, MinQuality: f.meta.minQuality, MinAltitude: f.meta.minAltitude, MaxAltitude: f.meta.maxAltitude, Hdr: f.meta.hdr, ColorProfiles: f.meta.colorProfiles, Orientation: f.meta.orientation, VideoExtensions: f.meta.videoExtensions, OrientationPhotoExtensions: f.meta.photoExtensions, Fps: f.meta.fps,
			})
		} else {
			ids, err = s.db.Reader.ListMediaNodeIDsSearch(ctx, params)
		}
	} else {
		params := sqlcgen.ListMediaNodeIDsFilteredParams{
			Stack:     f.stack,
			NameQuery: f.nameQuery, FtsQuery: f.ftsQuery, Tag: f.tag, Location: f.location, Person: f.person,
			Transcript: f.transcript, IncludeCompanions: f.includeCompanions,
			MediaExtensions: f.mediaExtensions, PhotoExtensions: f.photoExtensions, FrameKind: f.frameKind, MinDuration: f.meta.minDuration, MaxDuration: f.meta.maxDuration,
			Collection: f.collection, HandPickedOnly: f.handPickedOnly,
			LifecycleState: f.lifecycleState, CameraMake: f.cameraMake, CameraModel: f.cameraModel, GraphStatus: f.graphStatus,
			StorageLocationID: f.storageLocationID, UploadedByUserID: f.uploadedByUserID,
			CapturedFrom: f.meta.capturedFrom, CapturedTo: f.meta.capturedTo, AddedFrom: f.meta.addedFrom, AddedTo: f.meta.addedTo, MinRating: f.meta.minRating, Label: f.meta.label, Undescribed: f.meta.undescribed, HasMetadataConflicts: f.meta.hasMetadataConflicts, EditedNotExported: f.meta.editedNotExported, EditOutdated: f.meta.editOutdated, FinalOnly: f.meta.final, Pick: f.meta.pick, Origin: f.meta.origin, Device: f.meta.device, Published: f.meta.published, MinQuality: f.meta.minQuality, MinAltitude: f.meta.minAltitude, MaxAltitude: f.meta.maxAltitude, Hdr: f.meta.hdr, ColorProfiles: f.meta.colorProfiles, Orientation: f.meta.orientation, VideoExtensions: f.meta.videoExtensions, OrientationPhotoExtensions: f.meta.photoExtensions, Fps: f.meta.fps,
		}
		if !f.stack {
			ids, err = s.db.Reader.ListMediaNodeIDsFilteredUnstacked(ctx, sqlcgen.ListMediaNodeIDsFilteredUnstackedParams{
				NameQuery: f.nameQuery, FtsQuery: f.ftsQuery, Tag: f.tag, Location: f.location, Person: f.person,
				Transcript: f.transcript, IncludeCompanions: f.includeCompanions,
				MediaExtensions: f.mediaExtensions, PhotoExtensions: f.photoExtensions, FrameKind: f.frameKind, MinDuration: f.meta.minDuration, MaxDuration: f.meta.maxDuration,
				Collection: f.collection, HandPickedOnly: f.handPickedOnly,
				LifecycleState: f.lifecycleState, CameraMake: f.cameraMake, CameraModel: f.cameraModel, GraphStatus: f.graphStatus,
				StorageLocationID: f.storageLocationID, UploadedByUserID: f.uploadedByUserID,
				CapturedFrom: f.meta.capturedFrom, CapturedTo: f.meta.capturedTo, AddedFrom: f.meta.addedFrom, AddedTo: f.meta.addedTo, MinRating: f.meta.minRating, Label: f.meta.label, Undescribed: f.meta.undescribed, HasMetadataConflicts: f.meta.hasMetadataConflicts, EditedNotExported: f.meta.editedNotExported, EditOutdated: f.meta.editOutdated, FinalOnly: f.meta.final, Pick: f.meta.pick, Origin: f.meta.origin, Device: f.meta.device, Published: f.meta.published, MinQuality: f.meta.minQuality, MinAltitude: f.meta.minAltitude, MaxAltitude: f.meta.maxAltitude, Hdr: f.meta.hdr, ColorProfiles: f.meta.colorProfiles, Orientation: f.meta.orientation, VideoExtensions: f.meta.videoExtensions, OrientationPhotoExtensions: f.meta.photoExtensions, Fps: f.meta.fps,
			})
		} else {
			ids, err = s.db.Reader.ListMediaNodeIDsFiltered(ctx, params)
		}
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("list asset ids", err)
	}
	if ids == nil {
		ids = []int64{}
	}
	return ids, nil
}

// splitIDs partitions ids into those not in picked and those in it. Neither
// result is nil.
func splitIDs(ids, picked []int64) (rest, in []int64) {
	set := make(map[int64]bool, len(picked))
	for _, id := range picked {
		set[id] = true
	}
	rest, in = []int64{}, []int64{}
	for _, id := range ids {
		if set[id] {
			in = append(in, id)
		} else {
			rest = append(rest, id)
		}
	}
	return rest, in
}

func collectPageRows[R any](rows []R, unpack func(R) (sqlcgen.MediaNode, string, int64)) ([]sqlcgen.MediaNode, map[int64]pageColumns) {
	nodes := make([]sqlcgen.MediaNode, len(rows))
	columns := make(map[int64]pageColumns, len(rows))
	for i, r := range rows {
		n, disp, preview := unpack(r)
		nodes[i] = n
		columns[n.ID] = pageColumns{display: disp, previewNodeID: preview}
	}
	return nodes, columns
}

// isDefaultIDDescSort reports whether f's ORDER BY reduces to media_nodes.id DESC.
func (f assetFilters) isDefaultIDDescSort() bool {
	return f.groupBy == "" && !f.ftsQuery.Valid && (f.sortKey == "" || f.sortKey == "newest")
}

// listAssetPage runs one page of the asset list query for f, in the list's
// order. It is the list handler's only definition of "the filtered assets",
// shared with the metadata export's paging loop. The map holds each node's
// per-row columns by id (see pageColumns).
func (s *Server) listAssetPage(ctx context.Context, f assetFilters, limit, offset int64) ([]sqlcgen.MediaNode, map[int64]pageColumns, error) {
	previewExtensions := sql.NullString{String: previewExtensionsJSON, Valid: true}
	if !f.hasFilters() {
		params := sqlcgen.ListMediaNodesParams{
			Stack:             f.stack,
			PreviewExtensions: previewExtensions,
			Limit:             limit, Offset: offset, NameQuery: f.nameQuery, FtsQuery: f.ftsQuery, Tag: f.tag, Location: f.location, Person: f.person, Smart: f.smart, Transcript: f.transcript, IncludeCompanions: f.includeCompanions, Sort: f.sortKey, GroupBy: f.groupBy, TzSeconds: f.tzOffsetSec,
			MediaExtensions: f.mediaExtensions, PhotoExtensions: f.photoExtensions, FrameKind: f.frameKind, MinDuration: f.meta.minDuration, MaxDuration: f.meta.maxDuration,
			Collection: f.collection, HandPickedOnly: f.handPickedOnly,
			CapturedFrom: f.meta.capturedFrom, CapturedTo: f.meta.capturedTo, AddedFrom: f.meta.addedFrom, AddedTo: f.meta.addedTo, MinRating: f.meta.minRating, Label: f.meta.label, Undescribed: f.meta.undescribed, HasMetadataConflicts: f.meta.hasMetadataConflicts, EditedNotExported: f.meta.editedNotExported, EditOutdated: f.meta.editOutdated, FinalOnly: f.meta.final, Pick: f.meta.pick, Origin: f.meta.origin, Device: f.meta.device, Published: f.meta.published, MinQuality: f.meta.minQuality, MinAltitude: f.meta.minAltitude, MaxAltitude: f.meta.maxAltitude, Hdr: f.meta.hdr, ColorProfiles: f.meta.colorProfiles, Orientation: f.meta.orientation, VideoExtensions: f.meta.videoExtensions, OrientationPhotoExtensions: f.meta.photoExtensions, Fps: f.meta.fps,
		}
		if !f.stack {
			if f.isDefaultIDDescSort() {
				rows, err := s.db.Reader.ListMediaNodesUnstackedDefault(ctx, sqlcgen.ListMediaNodesUnstackedDefaultParams{
					PreviewExtensions: previewExtensions,
					Limit:             limit, Offset: offset, NameQuery: f.nameQuery, FtsQuery: f.ftsQuery, Tag: f.tag, Location: f.location, Person: f.person, Smart: f.smart, Transcript: f.transcript, IncludeCompanions: f.includeCompanions,
					MediaExtensions: f.mediaExtensions, PhotoExtensions: f.photoExtensions, FrameKind: f.frameKind, MinDuration: f.meta.minDuration, MaxDuration: f.meta.maxDuration,
					Collection: f.collection, HandPickedOnly: f.handPickedOnly,
					CapturedFrom: f.meta.capturedFrom, CapturedTo: f.meta.capturedTo, AddedFrom: f.meta.addedFrom, AddedTo: f.meta.addedTo, MinRating: f.meta.minRating, Label: f.meta.label, Undescribed: f.meta.undescribed, HasMetadataConflicts: f.meta.hasMetadataConflicts, EditedNotExported: f.meta.editedNotExported, EditOutdated: f.meta.editOutdated, FinalOnly: f.meta.final, Pick: f.meta.pick, Origin: f.meta.origin, Device: f.meta.device, Published: f.meta.published, MinQuality: f.meta.minQuality, MinAltitude: f.meta.minAltitude, MaxAltitude: f.meta.maxAltitude, Hdr: f.meta.hdr, ColorProfiles: f.meta.colorProfiles, Orientation: f.meta.orientation, VideoExtensions: f.meta.videoExtensions, OrientationPhotoExtensions: f.meta.photoExtensions, Fps: f.meta.fps,
				})
				if err != nil {
					return nil, nil, huma.Error500InternalServerError("list assets", err)
				}
				nodes, columns := collectPageRows(rows, func(r sqlcgen.ListMediaNodesUnstackedDefaultRow) (sqlcgen.MediaNode, string, int64) {
					return r.MediaNode, r.DisplayMetadata, r.PreviewNodeID
				})
				return nodes, columns, nil
			}
			rows, err := s.db.Reader.ListMediaNodesUnstacked(ctx, sqlcgen.ListMediaNodesUnstackedParams{
				PreviewExtensions: previewExtensions,
				Limit:             limit, Offset: offset, NameQuery: f.nameQuery, FtsQuery: f.ftsQuery, Tag: f.tag, Location: f.location, Person: f.person, Smart: f.smart, Transcript: f.transcript, IncludeCompanions: f.includeCompanions, Sort: f.sortKey, GroupBy: f.groupBy, TzSeconds: f.tzOffsetSec,
				MediaExtensions: f.mediaExtensions, PhotoExtensions: f.photoExtensions, FrameKind: f.frameKind, MinDuration: f.meta.minDuration, MaxDuration: f.meta.maxDuration,
				Collection: f.collection, HandPickedOnly: f.handPickedOnly,
				CapturedFrom: f.meta.capturedFrom, CapturedTo: f.meta.capturedTo, AddedFrom: f.meta.addedFrom, AddedTo: f.meta.addedTo, MinRating: f.meta.minRating, Label: f.meta.label, Undescribed: f.meta.undescribed, HasMetadataConflicts: f.meta.hasMetadataConflicts, EditedNotExported: f.meta.editedNotExported, EditOutdated: f.meta.editOutdated, FinalOnly: f.meta.final, Pick: f.meta.pick, Origin: f.meta.origin, Device: f.meta.device, Published: f.meta.published, MinQuality: f.meta.minQuality, MinAltitude: f.meta.minAltitude, MaxAltitude: f.meta.maxAltitude, Hdr: f.meta.hdr, ColorProfiles: f.meta.colorProfiles, Orientation: f.meta.orientation, VideoExtensions: f.meta.videoExtensions, OrientationPhotoExtensions: f.meta.photoExtensions, Fps: f.meta.fps,
			})
			if err != nil {
				return nil, nil, huma.Error500InternalServerError("list assets", err)
			}
			nodes, columns := collectPageRows(rows, func(r sqlcgen.ListMediaNodesUnstackedRow) (sqlcgen.MediaNode, string, int64) {
				return r.MediaNode, r.DisplayMetadata, r.PreviewNodeID
			})
			return nodes, columns, nil
		}
		rows, err := s.db.Reader.ListMediaNodes(ctx, params)
		if err != nil {
			return nil, nil, huma.Error500InternalServerError("list assets", err)
		}
		nodes, columns := collectPageRows(rows, func(r sqlcgen.ListMediaNodesRow) (sqlcgen.MediaNode, string, int64) {
			return r.MediaNode, r.DisplayMetadata, r.PreviewNodeID
		})
		return nodes, columns, nil
	}
	params := sqlcgen.ListMediaNodesFilteredParams{
		Stack:                f.stack,
		PreviewExtensions:    previewExtensions,
		Limit:                limit,
		Offset:               offset,
		NameQuery:            f.nameQuery,
		FtsQuery:             f.ftsQuery,
		Tag:                  f.tag,
		Location:             f.location,
		Person:               f.person,
		Smart:                f.smart,
		Transcript:           f.transcript,
		IncludeCompanions:    f.includeCompanions,
		MediaExtensions:      f.mediaExtensions,
		PhotoExtensions:      f.photoExtensions,
		FrameKind:            f.frameKind,
		MinDuration:          f.meta.minDuration,
		MaxDuration:          f.meta.maxDuration,
		Collection:           f.collection,
		HandPickedOnly:       f.handPickedOnly,
		Sort:                 f.sortKey,
		GroupBy:              f.groupBy,
		TzSeconds:            f.tzOffsetSec,
		CapturedFrom:         f.meta.capturedFrom,
		CapturedTo:           f.meta.capturedTo,
		AddedFrom:            f.meta.addedFrom,
		AddedTo:              f.meta.addedTo,
		MinRating:            f.meta.minRating,
		Label:                f.meta.label,
		Undescribed:          f.meta.undescribed,
		HasMetadataConflicts: f.meta.hasMetadataConflicts,
		EditedNotExported:    f.meta.editedNotExported, EditOutdated: f.meta.editOutdated,
		FinalOnly:                  f.meta.final,
		Pick:                       f.meta.pick,
		Origin:                     f.meta.origin,
		Device:                     f.meta.device,
		Published:                  f.meta.published,
		MinQuality:                 f.meta.minQuality,
		MinAltitude:                f.meta.minAltitude,
		MaxAltitude:                f.meta.maxAltitude,
		Hdr:                        f.meta.hdr,
		ColorProfiles:              f.meta.colorProfiles,
		Orientation:                f.meta.orientation,
		VideoExtensions:            f.meta.videoExtensions,
		OrientationPhotoExtensions: f.meta.photoExtensions,
		Fps:                        f.meta.fps,
		LifecycleState:             f.lifecycleState,
		CameraMake:                 f.cameraMake,
		CameraModel:                f.cameraModel,
		GraphStatus:                f.graphStatus,
		StorageLocationID:          f.storageLocationID,
		UploadedByUserID:           f.uploadedByUserID,
	}
	if !f.stack {
		if f.isDefaultIDDescSort() {
			rows, err := s.db.Reader.ListMediaNodesFilteredUnstackedDefault(ctx, sqlcgen.ListMediaNodesFilteredUnstackedDefaultParams{
				PreviewExtensions:    params.PreviewExtensions,
				Limit:                params.Limit,
				Offset:               params.Offset,
				NameQuery:            params.NameQuery,
				FtsQuery:             params.FtsQuery,
				Tag:                  params.Tag,
				Location:             params.Location,
				Person:               params.Person,
				Smart:                f.smart,
				Transcript:           f.transcript,
				IncludeCompanions:    params.IncludeCompanions,
				MediaExtensions:      params.MediaExtensions,
				PhotoExtensions:      params.PhotoExtensions,
				FrameKind:            params.FrameKind,
				MinDuration:          params.MinDuration,
				MaxDuration:          params.MaxDuration,
				Collection:           params.Collection,
				HandPickedOnly:       params.HandPickedOnly,
				CapturedFrom:         params.CapturedFrom,
				CapturedTo:           params.CapturedTo,
				MinRating:            params.MinRating,
				Label:                params.Label,
				Undescribed:          params.Undescribed,
				HasMetadataConflicts: params.HasMetadataConflicts,
				EditedNotExported:    params.EditedNotExported, EditOutdated: params.EditOutdated,
				FinalOnly:                  params.FinalOnly,
				MinQuality:                 params.MinQuality,
				MinAltitude:                params.MinAltitude,
				MaxAltitude:                params.MaxAltitude,
				Hdr:                        params.Hdr,
				ColorProfiles:              params.ColorProfiles,
				Orientation:                params.Orientation,
				VideoExtensions:            params.VideoExtensions,
				OrientationPhotoExtensions: params.OrientationPhotoExtensions,
				Fps:                        params.Fps,
				LifecycleState:             params.LifecycleState,
				CameraMake:                 params.CameraMake,
				CameraModel:                params.CameraModel,
				GraphStatus:                params.GraphStatus,
				StorageLocationID:          params.StorageLocationID,
				UploadedByUserID:           params.UploadedByUserID,
			})
			if err != nil {
				return nil, nil, huma.Error500InternalServerError("list filtered assets", err)
			}
			nodes, columns := collectPageRows(rows, func(r sqlcgen.ListMediaNodesFilteredUnstackedDefaultRow) (sqlcgen.MediaNode, string, int64) {
				return r.MediaNode, r.DisplayMetadata, r.PreviewNodeID
			})
			return nodes, columns, nil
		}
		rows, err := s.db.Reader.ListMediaNodesFilteredUnstacked(ctx, sqlcgen.ListMediaNodesFilteredUnstackedParams{
			PreviewExtensions:    params.PreviewExtensions,
			Limit:                params.Limit,
			Offset:               params.Offset,
			NameQuery:            params.NameQuery,
			FtsQuery:             params.FtsQuery,
			Tag:                  params.Tag,
			Location:             params.Location,
			Person:               params.Person,
			Smart:                f.smart,
			Transcript:           f.transcript,
			IncludeCompanions:    params.IncludeCompanions,
			MediaExtensions:      params.MediaExtensions,
			PhotoExtensions:      params.PhotoExtensions,
			FrameKind:            params.FrameKind,
			MinDuration:          params.MinDuration,
			MaxDuration:          params.MaxDuration,
			Collection:           params.Collection,
			HandPickedOnly:       params.HandPickedOnly,
			Sort:                 params.Sort,
			GroupBy:              params.GroupBy,
			TzSeconds:            params.TzSeconds,
			CapturedFrom:         params.CapturedFrom,
			CapturedTo:           params.CapturedTo,
			AddedFrom:            params.AddedFrom,
			AddedTo:              params.AddedTo,
			MinRating:            params.MinRating,
			Label:                params.Label,
			Undescribed:          params.Undescribed,
			HasMetadataConflicts: params.HasMetadataConflicts,
			EditedNotExported:    params.EditedNotExported, EditOutdated: params.EditOutdated,
			FinalOnly:                  params.FinalOnly,
			Pick:                       params.Pick,
			Origin:                     params.Origin,
			Device:                     params.Device,
			Published:                  params.Published,
			MinQuality:                 params.MinQuality,
			MinAltitude:                params.MinAltitude,
			MaxAltitude:                params.MaxAltitude,
			Hdr:                        params.Hdr,
			ColorProfiles:              params.ColorProfiles,
			Orientation:                params.Orientation,
			VideoExtensions:            params.VideoExtensions,
			OrientationPhotoExtensions: params.OrientationPhotoExtensions,
			Fps:                        params.Fps,
			LifecycleState:             params.LifecycleState,
			CameraMake:                 params.CameraMake,
			CameraModel:                params.CameraModel,
			GraphStatus:                params.GraphStatus,
			StorageLocationID:          params.StorageLocationID,
			UploadedByUserID:           params.UploadedByUserID,
		})
		if err != nil {
			return nil, nil, huma.Error500InternalServerError("list filtered assets", err)
		}
		nodes, columns := collectPageRows(rows, func(r sqlcgen.ListMediaNodesFilteredUnstackedRow) (sqlcgen.MediaNode, string, int64) {
			return r.MediaNode, r.DisplayMetadata, r.PreviewNodeID
		})
		return nodes, columns, nil
	}
	rows, err := s.db.Reader.ListMediaNodesFiltered(ctx, params)
	if err != nil {
		return nil, nil, huma.Error500InternalServerError("list filtered assets", err)
	}
	nodes, columns := collectPageRows(rows, func(r sqlcgen.ListMediaNodesFilteredRow) (sqlcgen.MediaNode, string, int64) {
		return r.MediaNode, r.DisplayMetadata, r.PreviewNodeID
	})
	return nodes, columns, nil
}

// pageColumns are the per-row columns the list queries read beside the node:
// display_metadata (setDisplayMetadata) and the live video proxy's id, 0
// for none.
type pageColumns struct {
	display       string
	previewNodeID int64
}

// assetFilters is ListAssetsInput's filter params in the nullable shape
// the list and count queries take.
type assetFilters struct {
	lifecycleState, graphStatus, cameraMake, cameraModel sql.NullString
	storageLocationID                                    sql.NullString
	uploadedByUserID                                     sql.NullInt64
	nameQuery, ftsQuery, tag, location                   sql.NullString
	person                                               sql.NullString
	// smart is the encoded [[nodeID, score], ...] matches of a smart
	// search, set by prepareAssetSearch after ranking; NULL otherwise.
	smart sql.NullString
	// transcript is the query's auxiliary text matches encoded as
	// [[nodeID, score], ...]: spoken-word and on-screen-text FTS hits merged
	// (a proxy already resolved to its master), NULL when q is blank or
	// nothing matched. transcriptSources maps a spoken-word hit to the node
	// whose transcript matched it, for the page annotation; the SQL
	// parameter keeps its original name because it predates OCR.
	transcript        sql.NullString
	transcriptSources map[int64]int64
	// ocrSources maps an on-screen-text hit to the node whose OCR matched
	// it, for the page annotation. The hit itself is merged into transcript
	// above, so the list query needs no second match parameter.
	ocrSources        map[int64]int64
	includeCompanions bool
	// stack keeps only the roots of each version stack (docs/schema.md
	// "Version stacks").
	stack           bool
	mediaExtensions sql.NullString
	photoExtensions sql.NullString
	frameKind       sql.NullString
	sortKey         string
	// groupBy is the list's group dimension, "" for none. With it set,
	// sortKey is the order within a group.
	groupBy     string
	tzOffsetSec int64
	// collection is the collection whose hand-picked lists apply, NULL for
	// none; handPickedOnly turns the filter part off for a collection with
	// an empty stored query. Both are set by applyCollectionMembership.
	collection     sql.NullInt64
	handPickedOnly bool
	// meta is the capture-range, rating and label filters; they apply on
	// both paths, like q.
	meta metadataFilters
}

// hasFilters picks the query. Both paths hide ARCHIVED and TRASHED rows
// unless lifecycleState names one, so adding a structured filter never
// widens the lifecycle states listed; q and sort apply on both paths.
func (f assetFilters) hasFilters() bool {
	return f.lifecycleState.Valid || f.graphStatus.Valid || f.cameraMake.Valid || f.cameraModel.Valid || f.storageLocationID.Valid || f.uploadedByUserID.Valid
}

func buildAssetFilters(in *ListAssetsInput) (assetFilters, error) {
	var f assetFilters
	f.includeCompanions = in.IncludeCompanions
	f.stack = in.Stack
	mediaTypes, err := normalizeStringFilterList("mediaType", in.MediaType, 0, []string{"photo", "video", "audio", "timelapse", "panorama"})
	if err != nil {
		return f, err
	}
	var extensions, photoExtensions []string
	for _, mt := range mediaTypes {
		switch mt {
		case "photo":
			photoExtensions = mediatype.PhotoExtensions()
		case "video":
			extensions = append(extensions, mediatype.VideoExtensions()...)
		case "audio":
			extensions = append(extensions, mediatype.AudioExtensions()...)
		}
	}
	if f.frameKind, err = encodeStringFilterJSON(mediaTypes); err != nil {
		return f, err
	}
	if f.mediaExtensions, err = encodeStringFilterJSON(extensions); err != nil {
		return f, err
	}
	if f.photoExtensions, err = encodeStringFilterJSON(photoExtensions); err != nil {
		return f, err
	}
	// Checked here as well as by Huma's tags, like hdr: the bulk
	// filter and the MCP backend reach this without query validation.
	lifecycleStates, err := normalizeStringFilterList("lifecycleState", in.LifecycleState, 0, listFilterFields["lifecycleState"].enum)
	if err != nil {
		return f, err
	}
	if f.lifecycleState, err = encodeStringFilterJSON(lifecycleStates); err != nil {
		return f, err
	}
	graphStatuses, err := normalizeStringFilterList("graphStatus", in.GraphStatus, 0, listFilterFields["graphStatus"].enum)
	if err != nil {
		return f, err
	}
	graphStatus, err := encodeStringFilterJSON(graphStatuses)
	if err != nil {
		return f, err
	}
	if in.UnlinkedOnly {
		if f.graphStatus, err = encodeStringFilterJSON([]string{"UNLINKED"}); err != nil {
			return f, err
		}
	} else {
		f.graphStatus = graphStatus
	}
	if f.cameraMake, err = encodeExactStringFilterList("cameraMake", in.CameraMake); err != nil {
		return f, err
	}
	if f.cameraModel, err = encodeExactStringFilterList("cameraModel", in.CameraModel); err != nil {
		return f, err
	}
	if f.storageLocationID, err = encodeInt64FilterList("storageLocationId", in.StorageLocationID); err != nil {
		return f, err
	}
	if in.UploadedByUserID > 0 {
		f.uploadedByUserID = sql.NullInt64{Int64: in.UploadedByUserID, Valid: true}
	}
	f.nameQuery = nameQueryParam(in.Q)
	f.ftsQuery = assetFTSQuery(in.Q)
	locations, err := normalizeStringFilterList("location", in.Location, 128, nil)
	if err != nil {
		return f, err
	}
	if f.location, err = encodeStringFilterJSON(locations); err != nil {
		return f, err
	}
	persons, err := normalizeStringFilterList("person", in.Person, 128, nil)
	if err != nil {
		return f, err
	}
	if f.person, err = encodeStringFilterJSON(persons); err != nil {
		return f, err
	}
	tag, err := tagQueryParam(in.Tag)
	if err != nil {
		return assetFilters{}, err
	}
	f.tag = tag
	if f.meta, err = metadataFilterParams(in); err != nil {
		return assetFilters{}, err
	}
	f.sortKey = in.Sort
	if f.sortKey == "" && strings.TrimSpace(in.Smart) != "" {
		f.sortKey = "relevance"
	}
	if f.sortKey == "" && !f.nameQuery.Valid {
		f.sortKey = "newest"
	}
	// Checked here as well as by Huma's tags, like hdr and fps.
	if in.TzOffsetMin < -maxTzOffsetMin || in.TzOffsetMin > maxTzOffsetMin {
		return assetFilters{}, huma.Error422UnprocessableEntity("tzOffsetMin must be between -840 and 840")
	}
	if in.GroupBy != "" {
		if !slices.Contains(assetGroupBys, in.GroupBy) {
			return assetFilters{}, huma.Error422UnprocessableEntity("groupBy must be one of " + strings.Join(assetGroupBys, ", "))
		}
		if strings.TrimSpace(in.Smart) != "" || in.Sort == "relevance" {
			return assetFilters{}, huma.Error422UnprocessableEntity("groupBy cannot be combined with smart search or a relevance sort")
		}
		f.groupBy = in.GroupBy
		f.tzOffsetSec = in.TzOffsetMin * 60
		// Within a group the newest capture comes first, whatever sort
		// (or q) asked for; only the date groups can run oldest first.
		if f.sortKey != "captured_asc" || !isDateGroup(in.GroupBy) {
			f.sortKey = "captured_desc"
		}
	}
	return f, nil
}

// countAssets is the asset list's total for f. Unlike the list handler,
// which falls back to the page length, it returns the query's error.
func (s *Server) countAssets(ctx context.Context, f assetFilters) (int64, error) {
	if !f.hasFilters() {
		params := sqlcgen.CountMediaNodesSearchParams{
			Stack:     f.stack,
			NameQuery: f.nameQuery, FtsQuery: f.ftsQuery, Tag: f.tag, Location: f.location, Person: f.person, Smart: f.smart, Transcript: f.transcript, IncludeCompanions: f.includeCompanions,
			MediaExtensions: f.mediaExtensions, PhotoExtensions: f.photoExtensions, FrameKind: f.frameKind, MinDuration: f.meta.minDuration, MaxDuration: f.meta.maxDuration,
			Collection: f.collection, HandPickedOnly: f.handPickedOnly,
			CapturedFrom: f.meta.capturedFrom, CapturedTo: f.meta.capturedTo, AddedFrom: f.meta.addedFrom, AddedTo: f.meta.addedTo, MinRating: f.meta.minRating, Label: f.meta.label, Undescribed: f.meta.undescribed, HasMetadataConflicts: f.meta.hasMetadataConflicts, EditedNotExported: f.meta.editedNotExported, EditOutdated: f.meta.editOutdated, FinalOnly: f.meta.final, Pick: f.meta.pick, Origin: f.meta.origin, Device: f.meta.device, Published: f.meta.published, MinQuality: f.meta.minQuality, MinAltitude: f.meta.minAltitude, MaxAltitude: f.meta.maxAltitude, Hdr: f.meta.hdr, ColorProfiles: f.meta.colorProfiles, Orientation: f.meta.orientation, VideoExtensions: f.meta.videoExtensions, OrientationPhotoExtensions: f.meta.photoExtensions, Fps: f.meta.fps,
		}
		if !f.stack {
			return s.db.Reader.CountMediaNodesSearchUnstacked(ctx, sqlcgen.CountMediaNodesSearchUnstackedParams{
				NameQuery: f.nameQuery, FtsQuery: f.ftsQuery, Tag: f.tag, Location: f.location, Person: f.person, Smart: f.smart, Transcript: f.transcript, IncludeCompanions: f.includeCompanions,
				MediaExtensions: f.mediaExtensions, PhotoExtensions: f.photoExtensions, FrameKind: f.frameKind, MinDuration: f.meta.minDuration, MaxDuration: f.meta.maxDuration,
				Collection: f.collection, HandPickedOnly: f.handPickedOnly,
				CapturedFrom: f.meta.capturedFrom, CapturedTo: f.meta.capturedTo, AddedFrom: f.meta.addedFrom, AddedTo: f.meta.addedTo, MinRating: f.meta.minRating, Label: f.meta.label, Undescribed: f.meta.undescribed, HasMetadataConflicts: f.meta.hasMetadataConflicts, EditedNotExported: f.meta.editedNotExported, EditOutdated: f.meta.editOutdated, FinalOnly: f.meta.final, Pick: f.meta.pick, Origin: f.meta.origin, Device: f.meta.device, Published: f.meta.published, MinQuality: f.meta.minQuality, MinAltitude: f.meta.minAltitude, MaxAltitude: f.meta.maxAltitude, Hdr: f.meta.hdr, ColorProfiles: f.meta.colorProfiles, Orientation: f.meta.orientation, VideoExtensions: f.meta.videoExtensions, OrientationPhotoExtensions: f.meta.photoExtensions, Fps: f.meta.fps,
			})
		}
		return s.db.Reader.CountMediaNodesSearch(ctx, params)
	}
	params := sqlcgen.CountMediaNodesFilteredParams{
		Stack:                f.stack,
		NameQuery:            f.nameQuery,
		FtsQuery:             f.ftsQuery,
		Tag:                  f.tag,
		Location:             f.location,
		Person:               f.person,
		Smart:                f.smart,
		Transcript:           f.transcript,
		IncludeCompanions:    f.includeCompanions,
		MediaExtensions:      f.mediaExtensions,
		PhotoExtensions:      f.photoExtensions,
		FrameKind:            f.frameKind,
		MinDuration:          f.meta.minDuration,
		MaxDuration:          f.meta.maxDuration,
		Collection:           f.collection,
		HandPickedOnly:       f.handPickedOnly,
		CapturedFrom:         f.meta.capturedFrom,
		CapturedTo:           f.meta.capturedTo,
		AddedFrom:            f.meta.addedFrom,
		AddedTo:              f.meta.addedTo,
		MinRating:            f.meta.minRating,
		Label:                f.meta.label,
		Undescribed:          f.meta.undescribed,
		HasMetadataConflicts: f.meta.hasMetadataConflicts,
		EditedNotExported:    f.meta.editedNotExported, EditOutdated: f.meta.editOutdated,
		FinalOnly:                  f.meta.final,
		Pick:                       f.meta.pick,
		Origin:                     f.meta.origin,
		Device:                     f.meta.device,
		Published:                  f.meta.published,
		MinQuality:                 f.meta.minQuality,
		MinAltitude:                f.meta.minAltitude,
		MaxAltitude:                f.meta.maxAltitude,
		Hdr:                        f.meta.hdr,
		ColorProfiles:              f.meta.colorProfiles,
		Orientation:                f.meta.orientation,
		VideoExtensions:            f.meta.videoExtensions,
		OrientationPhotoExtensions: f.meta.photoExtensions,
		Fps:                        f.meta.fps,
		LifecycleState:             f.lifecycleState,
		CameraMake:                 f.cameraMake,
		CameraModel:                f.cameraModel,
		GraphStatus:                f.graphStatus,
		StorageLocationID:          f.storageLocationID,
		UploadedByUserID:           f.uploadedByUserID,
	}
	if !f.stack {
		return s.db.Reader.CountMediaNodesFilteredUnstacked(ctx, sqlcgen.CountMediaNodesFilteredUnstackedParams{
			NameQuery:            params.NameQuery,
			FtsQuery:             params.FtsQuery,
			Tag:                  params.Tag,
			Location:             params.Location,
			Person:               params.Person,
			Smart:                f.smart,
			Transcript:           f.transcript,
			IncludeCompanions:    params.IncludeCompanions,
			MediaExtensions:      params.MediaExtensions,
			PhotoExtensions:      params.PhotoExtensions,
			FrameKind:            params.FrameKind,
			MinDuration:          params.MinDuration,
			MaxDuration:          params.MaxDuration,
			Collection:           params.Collection,
			HandPickedOnly:       params.HandPickedOnly,
			CapturedFrom:         params.CapturedFrom,
			CapturedTo:           params.CapturedTo,
			AddedFrom:            params.AddedFrom,
			AddedTo:              params.AddedTo,
			MinRating:            params.MinRating,
			Label:                params.Label,
			Undescribed:          params.Undescribed,
			HasMetadataConflicts: params.HasMetadataConflicts,
			EditedNotExported:    params.EditedNotExported, EditOutdated: params.EditOutdated,
			FinalOnly:                  params.FinalOnly,
			Pick:                       params.Pick,
			Origin:                     params.Origin,
			Device:                     params.Device,
			Published:                  params.Published,
			MinQuality:                 params.MinQuality,
			MinAltitude:                params.MinAltitude,
			MaxAltitude:                params.MaxAltitude,
			Hdr:                        params.Hdr,
			ColorProfiles:              params.ColorProfiles,
			Orientation:                params.Orientation,
			VideoExtensions:            params.VideoExtensions,
			OrientationPhotoExtensions: params.OrientationPhotoExtensions,
			Fps:                        params.Fps,
			LifecycleState:             params.LifecycleState,
			CameraMake:                 params.CameraMake,
			CameraModel:                params.CameraModel,
			GraphStatus:                params.GraphStatus,
			StorageLocationID:          params.StorageLocationID,
			UploadedByUserID:           params.UploadedByUserID,
		})
	}
	return s.db.Reader.CountMediaNodesFiltered(ctx, params)
}
