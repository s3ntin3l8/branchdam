package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/mcp"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
)

// mcpBackend adapts the existing Huma handlers to the MCP Backend
// interface. The handlers are unexported and return Huma output
// types, so the adapter lives in this package rather than internal/mcp
// (which would import-cycle through the mount in server.go).
type mcpBackend struct {
	s *Server
}

func singleStringSlice(v string) []string {
	if v == "" {
		return nil
	}
	return []string{v}
}

func singleInt64Slice(v int64) []int64 {
	if v <= 0 {
		return nil
	}
	return []int64{v}
}

// listFilters maps the filters shared by search_assets and group_assets onto
// a ListAssetsInput and validates them.
func listFilters(f mcp.AssetFilterInput) (*ListAssetsInput, error) {
	l := &ListAssetsInput{
		CameraMake:           singleStringSlice(f.CameraMake),
		CameraModel:          singleStringSlice(f.CameraModel),
		MediaType:            singleStringSlice(f.MediaType),
		MinDuration:          durationFromPointer(f.MinDuration),
		MaxDuration:          durationFromPointer(f.MaxDuration),
		GraphStatus:          singleStringSlice(f.GraphStatus),
		StorageLocationID:    singleInt64Slice(f.StorageLocationID),
		LifecycleState:       singleStringSlice(f.LifecycleState),
		UnlinkedOnly:         f.UnlinkedOnly,
		IncludeCompanions:    f.IncludeCompanions,
		UploadedByUserID:     f.UploadedByUserID,
		Q:                    f.Q,
		Tag:                  f.Tag,
		Location:             singleStringSlice(f.Location),
		Person:               singleStringSlice(f.Person),
		CapturedFrom:         f.CapturedFrom,
		CapturedTo:           f.CapturedTo,
		AddedFrom:            f.AddedFrom,
		AddedTo:              f.AddedTo,
		MinRating:            f.MinRating,
		Label:                singleStringSlice(f.Label),
		Undescribed:          f.Undescribed,
		HasMetadataConflicts: f.HasMetadataConflicts,
		EditedNotExported:    f.EditedNotExported,
		EditOutdated:         f.EditOutdated,
		Pick:                 f.Pick,
		Origin:               f.Origin,
		Device:               f.Device,
		Published:            f.Published,
		MinQuality:           f.MinQuality,
		HDR:                  singleStringSlice(f.HDR),
		ColorProfile:         singleStringSlice(f.ColorProfile),
		Orientation:          f.Orientation,
		FPS:                  singleStringSlice(f.FPS),
		Smart:                f.Smart,
	}
	if f.MinAltitude != nil {
		l.MinAltitude = strconv.FormatFloat(*f.MinAltitude, 'f', -1, 64)
	}
	if f.MaxAltitude != nil {
		l.MaxAltitude = strconv.FormatFloat(*f.MaxAltitude, 'f', -1, 64)
	}
	if err := checkListFilters(l); err != nil {
		return nil, err
	}
	return l, nil
}

func (b mcpBackend) SearchAssets(ctx context.Context, in mcp.SearchAssetsInput) (any, error) {
	limit, err := pageLimit(in.Limit, 50, 500)
	if err != nil {
		return nil, err
	}
	if in.Offset < 0 {
		return nil, fmt.Errorf("offset must be >= 0")
	}
	if !knownAssetSort(in.Sort) {
		return nil, fmt.Errorf("unknown sort %q", in.Sort)
	}
	listIn, err := listFilters(in.AssetFilterInput)
	if err != nil {
		return nil, err
	}
	listIn.Limit, listIn.Offset, listIn.Sort = limit, in.Offset, in.Sort
	out, err := b.s.handleListAssets(ctx, listIn)
	if err != nil {
		return nil, err
	}
	if in.Compact {
		rows := make([]compactAssetDTO, len(out.Body.Assets))
		for i, a := range out.Body.Assets {
			rows[i] = toCompactAssetDTO(a)
		}
		return struct {
			Assets []compactAssetDTO `json:"assets"`
			Total  int64             `json:"total"`
		}{Assets: rows, Total: out.Body.Total}, nil
	}
	return out.Body, nil
}

// compactAssetDTO is the reduced search_assets row returned when compact is
// true. Built explicitly from assetDTO so a field added to the full row later
// stays out of compact responses unless added here on purpose.
type compactAssetDTO struct {
	ID                  int64               `json:"id"`
	FileName            string              `json:"fileName"`
	MediaType           string              `json:"mediaType"`
	CameraModel         string              `json:"cameraModel,omitempty"`
	CapturedAtUnix      *int64              `json:"capturedAtUnix,omitempty"`
	CaptureUtcOffsetMin *int64              `json:"captureUtcOffsetMin,omitempty"`
	DurationSeconds     *float64            `json:"durationSeconds,omitempty"`
	Width               int                 `json:"width,omitempty"`
	Height              int                 `json:"height,omitempty"`
	FPS                 float64             `json:"fps,omitempty"`
	Place               string              `json:"place,omitempty"`
	SuggestedPlace      *string             `json:"suggestedPlace,omitempty"`
	Tags                []string            `json:"tags,omitempty"`
	QualityScore        *float64            `json:"qualityScore,omitempty"`
	ColorProfile        string              `json:"colorProfile,omitempty"`
	PreviewNodeID       int64               `json:"previewNodeId,omitempty"`
	CompanionCount      int64               `json:"companionCount,omitempty"`
	SmartMatch          *smartMatchDTO      `json:"smartMatch,omitempty"`
	PersonMatch         *personMatchDTO     `json:"personMatch,omitempty"`
	TranscriptMatch     *transcriptMatchDTO `json:"transcriptMatch,omitempty"`
	OcrMatch            *ocrMatchDTO        `json:"ocrMatch,omitempty"`
}

func compactMediaType(ext string) string {
	switch {
	case mediatype.IsImage(ext):
		return "photo"
	case mediatype.IsVideo(ext):
		return "video"
	case mediatype.IsAudio(ext):
		return "audio"
	default:
		return "other"
	}
}

func toCompactAssetDTO(a assetDTO) compactAssetDTO {
	c := compactAssetDTO{
		ID:                  a.ID,
		FileName:            a.FileName,
		MediaType:           compactMediaType(a.FileExt),
		CameraModel:         a.CameraModel,
		CapturedAtUnix:      a.CapturedAtUnix,
		CaptureUtcOffsetMin: a.CaptureUtcOffsetMin,
		QualityScore:        a.QualityScore,
		ColorProfile:        a.ColorProfile,
		PreviewNodeID:       a.PreviewNodeID,
		CompanionCount:      a.CompanionCount,
		SmartMatch:          a.SmartMatch,
		PersonMatch:         a.PersonMatch,
		TranscriptMatch:     a.TranscriptMatch,
		OcrMatch:            a.OcrMatch,
	}
	if a.AssetListFields != nil {
		c.DurationSeconds = a.DurationSeconds
		c.Width = a.Width
		c.Height = a.Height
		c.FPS = a.FPS
		c.Place = a.Place
		c.SuggestedPlace = a.SuggestedPlace
		c.Tags = a.Tags
	}
	return c
}

// GroupAssets is handleListAssetGroups without the list offsets, which
// describe the grid's paging and mean nothing to an agent.
func (b mcpBackend) GroupAssets(ctx context.Context, in mcp.GroupAssetsInput) (any, error) {
	if in.GroupBy == "" || !slices.Contains(append([]string{"person"}, assetGroupBys...), in.GroupBy) {
		return nil, fmt.Errorf("groupBy must be one of person, %s", strings.Join(assetGroupBys, ", "))
	}
	listIn, err := listFilters(in.AssetFilterInput)
	if err != nil {
		return nil, err
	}
	listIn.GroupBy, listIn.TzOffsetMin = in.GroupBy, in.TzOffsetMin
	out, err := b.s.handleListAssetGroups(ctx, listIn)
	if err != nil {
		return nil, err
	}
	type group struct {
		Key   string `json:"key"`
		Label string `json:"label"`
		Count int64  `json:"count"`
		Place string `json:"place,omitempty"`
	}
	groups := make([]group, 0, len(out.Body.Groups))
	var total int64
	for _, g := range out.Body.Groups {
		groups = append(groups, group{Key: g.Key, Label: g.Label, Count: g.Count, Place: g.Place})
		total += g.Count
	}
	if out.Body.Total != nil {
		total = *out.Body.Total
	}
	// A truncated list sums only the groups returned, so no total is
	// reported unless the route supplied the true asset count.
	var totalOut *int64
	if out.Body.Total != nil || !out.Body.Truncated {
		totalOut = &total
	}
	return struct {
		Groups    []group `json:"groups"`
		Truncated bool    `json:"truncated,omitempty"`
		Total     *int64  `json:"total,omitempty"`
	}{groups, out.Body.Truncated, totalOut}, nil
}

func (b mcpBackend) ListFacets(ctx context.Context) (any, error) {
	out, err := b.s.handleListAssetFacets(ctx, &ListAssetsInput{Stack: true})
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}

// getAssetResult is get_asset's body. Every part but asset is a pointer, so
// that a part that was not asked for is absent from the JSON while a part
// that was asked for keeps its null or empty array.
type getAssetResult struct {
	Asset       assetDTO            `json:"asset"`
	Metadata    *[]nodeMetadatumDTO `json:"metadata,omitempty"`
	Sync        *[]syncStateDTO     `json:"sync,omitempty"`
	Tags        *[]tagDTO           `json:"tags,omitempty"`
	Annotations *[]annotationDTO    `json:"annotations,omitempty"`
	Location    **locationDTO       `json:"location,omitempty"`
	// LocationSuggestion: see GetAssetOutput.
	LocationSuggestion *locationSuggestionHintDTO `json:"locationSuggestion,omitempty"`
	Faces              *[]mcpFaceDTO              `json:"faces,omitempty"`
	Fields             *[]assetFieldDTO           `json:"fields,omitempty"`
	Transcript         **transcriptExcerptDTO     `json:"transcript,omitempty"`
}

// GetAsset returns the asset plus the parts named in include (every part when
// include is empty). The handler of a part that is left out is not called.
// faceBoxes adds seenBoxes to the faces part.
func (b mcpBackend) GetAsset(ctx context.Context, id int64, include []string, faceBoxes bool) (any, error) {
	// First, so a missing or hidden asset is a 404 whatever include names.
	asset, err := b.s.handleGetAsset(ctx, &AssetPathInput{ID: id})
	if err != nil {
		return nil, err
	}
	for _, part := range include {
		if !slices.Contains(mcp.AssetParts, part) {
			return nil, fmt.Errorf("unknown include part %q: valid parts are %s", part, strings.Join(mcp.AssetParts, ", "))
		}
	}
	want := func(part string) bool { return len(include) == 0 || slices.Contains(include, part) }

	out := getAssetResult{Asset: asset.Body.AssetDTO}
	if want("metadata") {
		meta, err := b.s.handleGetAssetMetadata(ctx, &AssetPathInput{ID: id})
		if err != nil {
			return nil, err
		}
		out.Metadata = &meta.Body.Metadata
	}
	if want("sync") {
		syncStatus, err := b.s.handleAssetSyncStatus(ctx, &AssetSyncStatusInput{ID: id})
		if err != nil {
			return nil, err
		}
		out.Sync = &syncStatus.Body.Sync
	}
	if want("tags") {
		tags, err := b.s.handleListAssetTags(ctx, &AssetPathInput{ID: id})
		if err != nil && !humaNotFound(err) {
			return nil, err
		}
		rows := []tagDTO{}
		if tags != nil {
			rows = tags.Body.Tags
		}
		out.Tags = &rows
	}
	if want("annotations") {
		notes, err := b.s.handleListAssetAnnotations(ctx, &AssetPathInput{ID: id})
		if err != nil && !humaNotFound(err) {
			return nil, err
		}
		rows := []annotationDTO{}
		if notes != nil {
			rows = notes.Body.Annotations
		}
		out.Annotations = &rows
	}
	if want("location") {
		location, err := b.s.handleGetAssetLocation(ctx, &AssetPathInput{ID: id})
		if err != nil && !humaNotFound(err) {
			return nil, err
		}
		var loc *locationDTO
		if location != nil {
			loc = location.Body.Location
		}
		out.Location = &loc
		out.LocationSuggestion = asset.Body.LocationSuggestion
	}
	if want("faces") {
		faceList, err := b.s.handleAssetFaces(ctx, &AssetPathInput{ID: id})
		if err != nil && !humaNotFound(err) {
			return nil, err
		}
		rows := []mcpFaceDTO{}
		if faceList != nil {
			if rows, err = b.s.mcpFaces(ctx, faceList.Body.Faces, faceBoxes); err != nil {
				return nil, err
			}
		}
		out.Faces = &rows
	}
	if want("fields") {
		fieldList, err := b.s.handleGetAssetFields(ctx, &AssetPathInput{ID: id})
		if err != nil && !humaNotFound(err) {
			return nil, err
		}
		rows := []assetFieldDTO{}
		if fieldList != nil {
			rows = fieldList.Body.Fields
		}
		out.Fields = &rows
	}
	if want("transcript") {
		excerpt, err := b.s.transcriptExcerpt(ctx, id)
		if err != nil {
			return nil, err
		}
		out.Transcript = &excerpt
	}
	return out, nil
}

// transcriptExcerptDTO is get_asset's short view of an asset's transcript:
// the spoken words up to excerptChars, never the whole transcript.
type transcriptExcerptDTO struct {
	Language string `json:"language,omitempty"`
	Model    string `json:"model"`
	State    string `json:"state"`
	Segments int    `json:"segments"`
	Excerpt  string `json:"excerpt"`
}

// excerptChars bounds get_asset's transcript excerpt (get_transcript has
// the whole transcript).
const excerptChars = 500

// transcriptExcerpt returns nil when the asset has no transcript (not
// transcribed yet, or transcription off).
func (s *Server) transcriptExcerpt(ctx context.Context, id int64) (*transcriptExcerptDTO, error) {
	out, err := s.assetTranscript(ctx, id, nil, nil, false)
	if err != nil {
		if humaNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	var sb strings.Builder
	for _, seg := range out.Body.Segments {
		if sb.Len() > 0 {
			sb.WriteByte(' ')
		}
		sb.WriteString(seg.Text)
		if sb.Len() >= excerptChars {
			break
		}
	}
	excerpt := sb.String()
	if runes := []rune(excerpt); len(runes) > excerptChars {
		excerpt = string(runes[:excerptChars]) + "..."
	}
	return &transcriptExcerptDTO{
		Language: out.Body.Language, Model: out.Body.Model, State: out.Body.State,
		Segments: len(out.Body.Segments), Excerpt: excerpt,
	}, nil
}

func (b mcpBackend) GetTranscript(ctx context.Context, in mcp.GetTranscriptInput) (any, error) {
	out, err := b.s.assetTranscript(ctx, in.ID, in.FromMs, in.ToMs, in.Words)
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}

func (b mcpBackend) FindSimilar(ctx context.Context, in mcp.FindSimilarInput) (any, error) {
	limit, err := pageLimit(in.Limit, SimilarDefaultLimit, SimilarMaxLimit)
	if err != nil {
		return nil, err
	}
	dist := int64(SimilarDefaultDistance)
	if in.MaxDistance != nil {
		dist = *in.MaxDistance
	}
	if dist < 0 || dist > SimilarMaxDistance {
		return nil, fmt.Errorf("maxDistance must be between 0 and 64")
	}
	mode := in.Mode
	if mode == "" {
		mode = similarModePerceptual
	}
	if mode != similarModePerceptual && mode != similarModeSemantic {
		return nil, fmt.Errorf("mode must be perceptual or semantic")
	}
	out, err := b.s.handleListSimilar(ctx, &SimilarAssetsInput{
		ID:          in.ID,
		Limit:       limit,
		MaxDistance: dist,
		Mode:        mode,

		MediaType:    singleStringSlice(in.MediaType),
		CapturedFrom: in.CapturedFrom,
		CapturedTo:   in.CapturedTo,
		Location:     singleStringSlice(in.Location),
	})
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}

// FindMoments scores every sampled frame of one asset against a smart
// query. Visibility is GetAsset's (a missing id is a 404); the text is
// encoded through the same cache and errors as a smart search_assets query;
// only timestamps and scores leave the server.
func (b mcpBackend) FindMoments(ctx context.Context, in mcp.FindMomentsInput) (mcp.Moments, error) {
	if _, err := b.s.handleGetAsset(ctx, &AssetPathInput{ID: in.ID}); err != nil {
		return mcp.Moments{}, err
	}
	text := strings.TrimSpace(in.Smart)
	if text == "" {
		return mcp.Moments{}, fmt.Errorf("smart must not be empty")
	}
	cfg, vec, err := b.s.smartSearchVector(ctx, text)
	if err != nil {
		return mcp.Moments{}, err
	}
	pairs, err := b.s.db.Reader.ListClipInheritance(ctx)
	if err != nil {
		return mcp.Moments{}, huma.Error500InternalServerError("list proxies", err)
	}
	var masters []int64
	for _, p := range pairs {
		if p.NodeID == in.ID {
			masters = append(masters, p.MasterID)
		}
	}
	scores, err := b.s.smartSearch.Index().FrameScores(cfg.Model, in.ID, vec, masters)
	if errors.Is(err, smartsearch.ErrModel) {
		return mcp.Moments{}, huma.Error503ServiceUnavailable("smart search is loading its index for model " + cfg.Model + "; try again shortly")
	}
	if err != nil {
		return mcp.Moments{}, huma.Error500InternalServerError("smart search", err)
	}
	out := mcp.Moments{Frames: make([]mcp.MomentFrame, len(scores)), SampledFrames: len(scores)}
	if raw, err := b.s.db.Reader.GetNodeMetadataValue(ctx, sqlcgen.GetNodeMetadataValueParams{NodeID: in.ID, Source: "ffprobe", Key: "duration_seconds"}); err == nil {
		if d, perr := strconv.ParseFloat(raw, 64); perr == nil && d > 0 && !math.IsInf(d, 0) {
			out.DurationSeconds = &d
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return mcp.Moments{}, huma.Error500InternalServerError("read duration", err)
	}
	for i, f := range scores {
		out.Frames[i] = mcp.MomentFrame{Ms: f.Ms, Score: f.Score}
	}
	return out, nil
}

func (b mcpBackend) GetLineage(ctx context.Context, id int64, depth int) (any, error) {
	if depth == 0 {
		depth = 2
	}
	if depth < 1 || depth > 5 {
		return nil, fmt.Errorf("depth must be between 1 and 5")
	}
	out, err := b.s.handleAssetLineage(ctx, &AssetLineageInput{ID: id, Depth: depth})
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}

func (b mcpBackend) ViewAsset(ctx context.Context, id int64) ([]byte, bool, error) {
	asset, err := b.s.handleGetAsset(ctx, &AssetPathInput{ID: id})
	if err != nil {
		return nil, false, err
	}
	if b.s.thumbs == nil || asset.Body.NodeUUID == "" || b.s.reservedCache(asset.Body.FilePath) {
		return nil, false, nil
	}
	data, err := os.ReadFile(b.s.thumbs.Path(asset.Body.NodeUUID))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return data, true, nil
}

func (b mcpBackend) ListReviewQueue(ctx context.Context, limit, beforeID int64) (any, error) {
	limit, err := pageLimit(limit, 50, 500)
	if err != nil {
		return nil, err
	}
	if beforeID < 0 {
		return nil, fmt.Errorf("beforeId must be >= 0")
	}
	out, err := b.s.handleAuditQueue(ctx, &AuditQueueInput{Limit: limit, BeforeID: beforeID})
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}

func (b mcpBackend) ListJobs(ctx context.Context, kind, state string) (any, error) {
	out, err := b.s.handleListJobs(ctx, &ListJobsInput{Limit: 50, Kind: kind, State: state})
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}

func (b mcpBackend) GetScanProgress(ctx context.Context) (any, error) {
	out, err := b.s.handleProgress(ctx, &ProgressInput{Limit: 10})
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}

func (b mcpBackend) StorageHealth(ctx context.Context) (any, error) {
	health, err := b.s.handleStorageHealth(ctx, nil)
	if err != nil {
		return nil, err
	}
	agents, err := b.s.handleListAgentTelemetry(ctx, nil)
	if err != nil {
		return nil, err
	}
	return struct {
		Health storageHealthDTO        `json:"health"`
		Agents []agentScratchHealthDTO `json:"agents"`
	}{
		Health: health.Body,
		Agents: agents.Body.Agents,
	}, nil
}

func (b mcpBackend) ConfirmEdge(ctx context.Context, id int64) (any, error) {
	if err := b.s.confirmEdge(ctx, id, reviewSourceAssistant); err != nil {
		return nil, err
	}
	return struct {
		OK bool `json:"ok"`
	}{OK: true}, nil
}

func (b mcpBackend) RejectEdge(ctx context.Context, id int64) (any, error) {
	if err := b.s.rejectEdge(ctx, id, reviewSourceAssistant); err != nil {
		return nil, err
	}
	return struct {
		OK bool `json:"ok"`
	}{OK: true}, nil
}

func (b mcpBackend) ResetEdgeReview(ctx context.Context, id int64) (any, error) {
	out, err := b.s.resetEdgeReview(ctx, id, reviewSourceAssistant)
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}

func (b mcpBackend) CreateEdge(ctx context.Context, sourceNodeID, targetNodeID int64, relationshipType string) (any, error) {
	out, err := b.s.createManualEdge(ctx, sourceNodeID, targetNodeID, relationshipType, reviewSourceAssistant)
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}

func (b mcpBackend) TrashAsset(ctx context.Context, id int64, removeFromDevices *bool) (any, error) {
	out, err := b.s.doTrashAsset(ctx, id, false, removeFromDevices)
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}

func (b mcpBackend) RestoreAsset(ctx context.Context, id int64) (any, error) {
	out, err := b.s.handleRestoreAsset(ctx, &AssetPathInput{ID: id})
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}

func (b mcpBackend) RetrySync(ctx context.Context, id int64) (any, error) {
	out, err := b.s.handleSyncRetry(ctx, &SyncRetryInput{ID: id})
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}

func (b mcpBackend) ListLocations(ctx context.Context) (any, error) {
	out, err := b.s.handleListLocations(ctx, nil)
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}

func (b mcpBackend) ListTags(ctx context.Context) (any, error) {
	out, err := b.s.handleListTags(ctx, nil)
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}

func (b mcpBackend) TagAssets(ctx context.Context, in mcp.TagAssetsInput) (any, error) {
	ids, tags, err := prepareTagBatch(ctx, b.s, in)
	if err != nil {
		return nil, err
	}
	results, err := b.s.addAssetTags(ctx, tagPairs(ids, tags))
	if err != nil {
		return nil, err
	}
	tagged := make([]tagDTO, 0, len(results))
	skippedRows := make([]skippedTag, 0)
	for i, pair := range tagPairs(ids, tags) {
		if results[i].Action == "hidden" {
			skippedRows = append(skippedRows, skippedTag{ID: pair.NodeID, Tag: pair.Tag, Reason: "hidden"})
			continue
		}
		tagged = append(tagged, toTagDTO(results[i].Row))
	}
	return struct {
		Tags    []tagDTO     `json:"tags"`
		Skipped []skippedTag `json:"skipped"`
	}{Tags: tagged, Skipped: skippedRows}, nil
}

// skippedTag is one id-tag pair a batch tag tool left alone, and why.
type skippedTag struct {
	ID     int64  `json:"id"`
	Tag    string `json:"tag"`
	Reason string `json:"reason"`
}

// tagPairs is every id-tag pair of a batch, ids outer, in input order.
func tagPairs(ids []int64, tags []string) []tagPair {
	pairs := make([]tagPair, 0, len(ids)*len(tags))
	for _, id := range ids {
		for _, tag := range tags {
			pairs = append(pairs, tagPair{NodeID: id, Tag: tag})
		}
	}
	return pairs
}

func (b mcpBackend) UntagAssets(ctx context.Context, in mcp.TagAssetsInput) (any, error) {
	ids, tags, err := prepareTagBatch(ctx, b.s, in)
	if err != nil {
		return nil, err
	}
	pairs := tagPairs(ids, tags)
	reasons, err := b.s.removeAssetTags(ctx, pairs, true)
	if err != nil {
		return nil, err
	}
	removed := make([]tagDTO, 0)
	skippedRows := make([]skippedTag, 0)
	for i, pair := range pairs {
		if reasons[i] != "" {
			skippedRows = append(skippedRows, skippedTag{ID: pair.NodeID, Tag: pair.Tag, Reason: reasons[i]})
			continue
		}
		removed = append(removed, tagDTO{NodeID: pair.NodeID, Tag: pair.Tag})
	}
	return struct {
		Removed []tagDTO     `json:"removed"`
		Skipped []skippedTag `json:"skipped"`
	}{Removed: removed, Skipped: skippedRows}, nil
}

func (b mcpBackend) SetDescription(ctx context.Context, in mcp.SetDescriptionInput) (any, error) {
	var input PutDescriptionInput
	input.ID = in.ID
	input.Body.Text = in.Text
	input.Body.Model = in.Model
	out, err := b.s.handlePutAssetDescription(ctx, &input)
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}

func (b mcpBackend) SetNote(ctx context.Context, in mcp.SetNoteInput) (any, error) {
	return b.s.setAssetNote(ctx, in.ID, in.Text, in.Model)
}

// prepareTagBatch dedupes, then rejects an axis over TagBatchLimit or a
// product over TagPairLimit, then checks every id. A missing or archived
// asset fails the call before any write.
func prepareTagBatch(ctx context.Context, s *Server, in mcp.TagAssetsInput) ([]int64, []string, error) {
	ids := uniqueInt64(in.IDs)
	tags, err := uniqueTags(in.Tags)
	if err != nil {
		return nil, nil, err
	}
	if len(ids) < 1 || len(ids) > mcp.TagBatchLimit {
		return nil, nil, fmt.Errorf("ids must contain 1 to %d assets", mcp.TagBatchLimit)
	}
	if len(tags) < 1 || len(tags) > mcp.TagBatchLimit {
		return nil, nil, fmt.Errorf("tags must contain 1 to %d values", mcp.TagBatchLimit)
	}
	if len(ids)*len(tags) > mcp.TagPairLimit {
		return nil, nil, fmt.Errorf("ids and tags together must be at most %d pairs", mcp.TagPairLimit)
	}
	for _, id := range ids {
		if err := s.enrichmentNode(ctx, id); err != nil {
			return nil, nil, err
		}
	}
	return ids, tags, nil
}

func uniqueInt64(ids []int64) []int64 {
	seen := make(map[int64]struct{}, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func uniqueTags(raw []string) ([]string, error) {
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, tag := range raw {
		norm, err := normalizeTag(tag)
		if err != nil {
			return nil, err
		}
		if _, ok := seen[norm]; ok {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	return out, nil
}

func humaNotFound(err error) bool {
	var model *huma.ErrorModel
	return errors.As(err, &model) && model.Status == 404
}

func pageLimit(v, def, max int64) (int64, error) {
	if v == 0 {
		return def, nil
	}
	if v < 1 || v > max {
		return 0, fmt.Errorf("limit must be between 1 and %d", max)
	}
	return v, nil
}

func (b mcpBackend) ListPeople(ctx context.Context) (any, error) {
	out, err := b.s.handleListPeople(ctx, nil)
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}

func (b mcpBackend) ListCollections(ctx context.Context) (any, error) {
	out, err := b.s.handleListCollections(ctx, nil)
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}

func (b mcpBackend) GetCollectionAssets(ctx context.Context, in mcp.CollectionAssetsInput) (any, error) {
	limit, err := pageLimit(in.Limit, 50, 500)
	if err != nil {
		return nil, err
	}
	if in.Offset < 0 {
		return nil, fmt.Errorf("offset must be >= 0")
	}
	if !knownAssetSort(in.Sort) {
		return nil, fmt.Errorf("unknown sort %q", in.Sort)
	}
	out, err := b.s.handleCollectionAssets(ctx, &CollectionAssetsInput{
		ID: in.ID, Limit: limit, Offset: in.Offset, Sort: in.Sort,
	})
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}
