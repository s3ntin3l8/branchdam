package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// --- /api/v1/assets ---

type assetDTO struct {
	ID                 int64   `json:"id"`
	NodeUUID           string  `json:"nodeUuid"`
	FilePath           string  `json:"filePath"`
	FileName           string  `json:"fileName"`
	FileExt            string  `json:"fileExt"`
	SizeBytes          int64   `json:"sizeBytes"`
	FastHash           *string `json:"fastHash,omitempty"`
	FullHash           *string `json:"fullHash,omitempty"`
	IndexingStatus     string  `json:"indexingStatus"`
	GraphStatus        string  `json:"graphStatus"`
	LifecycleState     string  `json:"lifecycleState"`
	StorageLocationID  int64   `json:"storageLocationId"`
	OriginalDocumentID string  `json:"originalDocumentId,omitempty"`
	CameraMake         string  `json:"cameraMake,omitempty"`
	CameraModel        string  `json:"cameraModel,omitempty"`
	CameraSerial       string  `json:"cameraSerial,omitempty"`
	CapturedAtUnix     *int64  `json:"capturedAtUnix,omitempty"`
	CapturedAtRawUnix  *int64  `json:"capturedAtRawUnix,omitempty"`
	// CaptureUtcOffsetMin is the UTC offset, in minutes, of the local time at
	// the place and moment of capture; omitted when unknown (including 0 is a
	// real offset, so this is a pointer). capturedAtUnix stays an instant.
	CaptureUtcOffsetMin *int64 `json:"captureUtcOffsetMin,omitempty"`
	IndexedAtUnix       int64  `json:"indexedAtUnix"`
	ThumbState          string `json:"thumbState"`
	// ThumbVersion is the generation version of the cached thumbnail, empty
	// until there is one. It changes when the thumbnail is regenerated.
	ThumbVersion string `json:"thumbVersion,omitempty"`
	// ThumbUpdatedAt is the node's updated_at in unix seconds. Every thumbnail
	// write (SetThumbState, StampReadyThumbVersion) bumps it, so it moves when
	// the cached JPEG is rewritten even if thumbVersion and the hash do not
	// (LUT upload/removal requeue, InvalidateThumbnail, a GenerationVersion
	// stale sweep, a manual retry). It is the shared updated_at, so unrelated
	// node writes move it too; that only costs a revalidation. The SPA folds it
	// into the thumbnail URL's cache-buster. Omitted until there is a thumbnail.
	ThumbUpdatedAt int64 `json:"thumbUpdatedAt,omitempty"`
	// PreviewClip is true when GET /api/v1/assets/{id}/preview-clip has a
	// clip to serve (never for an ARCHIVED asset).
	PreviewClip bool `json:"previewClip,omitempty"`
	// UploadedByUserID is the nullable attribution FK
	// (media_nodes.uploaded_by_user_id, migration 00020). NULL = no
	// resolved attribution (legacy rows, background scans, system
	// writes). The SPA renders this via the /api/v1/users lookup when
	// non-null; the "My uploads" filter pins it to the request's own
	// resolved id.
	UploadedByUserID *int64 `json:"uploadedByUserId,omitempty"`
	SupersededBy     *int64 `json:"supersededBy,omitempty"`
	// SmartMatch is set on a smart (semantic) search result: the cosine
	// similarity of the query to the asset's best frame, and that frame's
	// offset in milliseconds (0 for a still).
	SmartMatch *smartMatchDTO `json:"smartMatch,omitempty"`
	// Purged is set by GET /api/v1/assets/{id} on a TRASHED asset that was
	// permanently deleted (node_purges): its bytes are gone and restore
	// refuses it. Lists never contain purged assets.
	Purged bool `json:"purged,omitempty"`
	// PublishState is "yes", "pending" or "conflict" (v_publish_state); omitted
	// when the file is not published.
	PublishState string `json:"publishState,omitempty" enum:"yes,pending,conflict"`
	// QualityScore is the node's combined culling score (0-100, the internal
	// quality:score metadata row written by the smart-search worker), set by
	// GET /api/v1/assets and GET /api/v1/assets/{id}; omitted when the node
	// is unscored.
	QualityScore *float64 `json:"qualityScore,omitempty"`
	// CaptureTimeSource names the tag that produced capturedAtUnix (the
	// probe.CaptureTimeSourceMetadataKey metadata row), set by
	// GET /api/v1/assets and GET /api/v1/assets/{id}; omitted when absent.
	CaptureTimeSource string `json:"captureTimeSource,omitempty"`
	// ColorProfile is the camera-recorded colour profile (the
	// probe.ColorProfileMetadataKey metadata row: normal, hlg, dlog_m), set
	// by the asset list; omitted when absent.
	ColorProfile string `json:"colorProfile,omitempty"`
	// DisplayLut says which display LUT the browser grades this node's video
	// with (GET /api/v1/luts/{profile}); null when none applies. Set by the
	// asset list, GET /api/v1/assets/{id} and the lineage nodes.
	DisplayLut *displayLutDTO `json:"displayLut,omitempty"`
	// TranscriptMatch is set on a list result the spoken-word search found:
	// the earliest matching segment's offset in milliseconds and its text
	// (docs/transcription.md).
	TranscriptMatch *transcriptMatchDTO `json:"transcriptMatch,omitempty"`
	// OcrMatch is set on a list result the on-screen-text search found: the
	// earliest matching line's frame offset in milliseconds and its text
	// (docs/ocr.md).
	OcrMatch *ocrMatchDTO `json:"ocrMatch,omitempty"`
	// PersonMatch is set on a list result filtered by person: when that
	// person appears in the clip, from their visible face appearance
	// (docs/people.md). Omitted without the filter or without a visible
	// appearance.
	PersonMatch *personMatchDTO `json:"personMatch,omitempty"`
	// OrphanedCompanion is true when a companion has no live (ACTIVE/HIDDEN)
	// parent. Companion edges are active and non-rejected: PROXY_OF for
	// .srt/.lrf, PROJECT_SIDECAR for .xmp, DERIVED_FROM from a video for .aac,
	// FRAME_OF for set frames, and CAMERA_PAIR for camera JPEG/HEIC pairs.
	OrphanedCompanion bool `json:"orphanedCompanion"`
	// FrameSet is set on a timelapse or panorama set's first frame, by the
	// asset list and the single asset read.
	FrameSet *frameSetDTO `json:"frameSet,omitempty"`
	// DisplayWidth and DisplayHeight are the size as shown (orientation and
	// rotation applied), and DurationSec a video's or audio file's length.
	// Filled by the asset list only; omitted when unknown.
	DisplayWidth  int     `json:"displayWidth,omitempty"`
	DisplayHeight int     `json:"displayHeight,omitempty"`
	DurationSec   float64 `json:"durationSec,omitempty"`
	// HasMetadataConflicts is true when the file and its sidecar disagree on
	// a value, CompanionCount is the number of companion files folded
	// under the asset, and CameraPair is true when the node is the source of
	// an active, accepted/confirmed CAMERA_PAIR whose target is live. Filled
	// by the asset list only; omitted when false/zero.
	HasMetadataConflicts bool  `json:"hasMetadataConflicts,omitempty"`
	CompanionCount       int64 `json:"companionCount,omitempty"`
	CameraPair           bool  `json:"cameraPair,omitempty"`
	// StackCount is the number of versions folded under this row: descendants
	// in the list's result set (docs/schema.md "Version stacks"). Filled by the
	// asset list only; omitted when zero or when the list is not stacked.
	StackCount int64 `json:"stackCount,omitempty"`
	// PreviewNodeID is the live (ACTIVE/HIDDEN) video child over a CONFIRMED
	// or AUTO_ACCEPTED PROXY_OF edge, which a preview plays instead of the
	// original, and LensModel the lens's name. Filled by the asset list only;
	// omitted when none.
	PreviewNodeID int64  `json:"previewNodeId,omitempty"`
	LensModel     string `json:"lensModel,omitempty"`
	// Set by the asset list only (fillAssetListFields).
	*AssetListFields
}

// tileMarkers returns, for the given nodes, which have a metadata conflict,
// how many companions each has, and which are the source of a live camera
// RAW+JPEG/HEIC pair, in three batched queries.
func tileMarkers(ctx context.Context, q *sqlcgen.Queries, ids []int64) (map[int64]bool, map[int64]int64, map[int64]bool, error) {
	if len(ids) == 0 {
		return nil, nil, nil, nil
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, nil, nil, err
	}
	conflictIDs, err := q.ListMetadataConflictIDs(ctx, string(raw))
	if err != nil {
		return nil, nil, nil, err
	}
	conflicts := make(map[int64]bool, len(conflictIDs))
	for _, id := range conflictIDs {
		conflicts[id] = true
	}
	rows, err := q.ListCompanionCounts(ctx, string(raw))
	if err != nil {
		return nil, nil, nil, err
	}
	companions := make(map[int64]int64, len(rows))
	for _, r := range rows {
		companions[r.ParentID] = r.Companions
	}
	pairIDs, err := q.ListCameraPairSourceIDs(ctx, string(raw))
	if err != nil {
		return nil, nil, nil, err
	}
	cameraPairs := make(map[int64]bool, len(pairIDs))
	for _, id := range pairIDs {
		cameraPairs[id] = true
	}
	return conflicts, companions, cameraPairs, nil
}

// orphanedCompanionIDs returns the subset of ids that are orphaned companions
// in one batched query.
func orphanedCompanionIDs(ctx context.Context, q *sqlcgen.Queries, ids []int64) (map[int64]bool, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	orphanIDs, err := q.ListOrphanedCompanionIDs(ctx, string(raw))
	if err != nil {
		return nil, err
	}
	out := make(map[int64]bool, len(orphanIDs))
	for _, id := range orphanIDs {
		out[id] = true
	}
	return out, nil
}

const qualityScoreMetadataKey = "quality:score"

func parseQualityScore(raw string) (float64, bool) {
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

// qualityScores reads the quality:score of the given nodes in one query.
// Unscored nodes (and an unparseable value) are absent from the map.
func qualityScores(ctx context.Context, q *sqlcgen.Queries, ids []int64) (map[int64]float64, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := q.ListQualityScores(ctx, string(raw))
	if err != nil {
		return nil, err
	}
	out := make(map[int64]float64, len(rows))
	for _, r := range rows {
		if v, ok := parseQualityScore(r.Value); ok {
			out[r.NodeID] = v
		}
	}
	return out, nil
}

// internalMetadataByKeys reads the given internal node_metadata keys for the
// given nodes in one query, grouped by key then node id. Missing keys or nodes
// are absent.
func internalMetadataByKeys(ctx context.Context, q *sqlcgen.Queries, ids []int64, keys []string) (map[string]map[int64]string, error) {
	if len(ids) == 0 || len(keys) == 0 {
		return nil, nil
	}
	rawIDs, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rawKeys, err := json.Marshal(keys)
	if err != nil {
		return nil, err
	}
	rows, err := q.ListNodeMetadataValuesByKeys(ctx, sqlcgen.ListNodeMetadataValuesByKeysParams{
		NodeIds: string(rawIDs),
		Keys:    string(rawKeys),
	})
	if err != nil {
		return nil, err
	}
	out := make(map[string]map[int64]string, len(keys))
	for _, r := range rows {
		byNode := out[r.Key]
		if byNode == nil {
			byNode = make(map[int64]string)
			out[r.Key] = byNode
		}
		byNode[r.NodeID] = r.Value
	}
	return out, nil
}

// internalMetadataByKey reads one internal node_metadata value per node for
// the given nodes in one query. Nodes without that key are absent.
func internalMetadataByKey(ctx context.Context, q *sqlcgen.Queries, ids []int64, key string) (map[int64]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := q.ListNodeMetadataValuesByKey(ctx, sqlcgen.ListNodeMetadataValuesByKeyParams{
		Key: key, NodeIds: string(raw),
	})
	if err != nil {
		return nil, err
	}
	out := make(map[int64]string, len(rows))
	for _, r := range rows {
		out[r.NodeID] = r.Value
	}
	return out, nil
}

// personMatchDTO is when the filtered person appears in a list result.
type personMatchDTO struct {
	FirstMs     int64 `json:"firstMs"`
	LastMs      int64 `json:"lastMs"`
	BestFrameMs int64 `json:"bestFrameMs"`
	Frames      int64 `json:"frames"`
	// SeenMs lists the sampled times (ms, ascending, across the person's
	// appearances in the clip) at which the person was found; SampleStepMs is
	// the spacing between sampled frames in the clip. Samples: a gap between
	// two times is unseen, not absent. Omitted when no frame rows exist yet.
	SeenMs       []int64 `json:"seenMs,omitempty"`
	SampleStepMs int64   `json:"sampleStepMs,omitempty"`
}

// personMatches reads, in one query for the page, the visible appearances of
// the filtered person. Several appearances of one person in a clip merge into
// one span; the best frame is the best-scoring appearance's.
func (s *Server) personMatches(ctx context.Context, person sql.NullString, ids []int64) (map[int64]personMatchDTO, error) {
	if !person.Valid || len(ids) == 0 {
		return nil, nil
	}
	var names []string
	if err := json.Unmarshal([]byte(person.String), &names); err != nil {
		return nil, nil //nolint:nilerr // no match spans rather than failing the asset list
	}
	if len(names) != 1 || strings.HasPrefix(names[0], "\x00") {
		return nil, nil
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, huma.Error500InternalServerError("list person appearances", err)
	}
	rows, err := s.db.Reader.ListPersonAppearancesForNodes(ctx, sqlcgen.ListPersonAppearancesForNodesParams{
		PersonName: sql.NullString{String: names[0], Valid: true}, NodeIds: string(raw),
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("list person appearances", err)
	}
	appearanceIDs := make([]int64, len(rows))
	for i, r := range rows {
		appearanceIDs[i] = r.ID
	}
	seen, steps, err := s.faceSightings(ctx, appearanceIDs, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]personMatchDTO, len(rows))
	for _, r := range rows {
		m, ok := out[r.NodeID]
		if !ok {
			m = personMatchDTO{FirstMs: r.FirstMs, LastMs: r.LastMs, BestFrameMs: r.BestFrameMs, Frames: r.Frames}
		} else {
			m.FirstMs = min(m.FirstMs, r.FirstMs)
			m.LastMs = max(m.LastMs, r.LastMs)
			m.Frames += r.Frames
		}
		m.SeenMs = append(m.SeenMs, seen[r.ID]...)
		out[r.NodeID] = m
	}
	for id, m := range out {
		// Several appearances of one person in a clip merge into one list.
		slices.Sort(m.SeenMs)
		m.SeenMs = slices.Compact(m.SeenMs)
		if len(m.SeenMs) == 0 {
			m.SeenMs = nil
		} else {
			m.SampleStepMs = steps[id]
		}
		out[id] = m
	}
	return out, nil
}

type smartMatchDTO struct {
	Score   float64 `json:"score"`
	FrameMs int64   `json:"frameMs"`
}

func toAssetDTO(n sqlcgen.MediaNode) assetDTO {
	dto := assetDTO{
		ID:                n.ID,
		NodeUUID:          n.NodeUuid,
		FilePath:          n.FilePath,
		FileName:          n.FileName,
		FileExt:           n.FileExt,
		SizeBytes:         n.SizeBytes,
		FastHash:          n.FastHash,
		FullHash:          n.FullHash,
		IndexingStatus:    n.IndexingStatus,
		GraphStatus:       n.GraphStatus,
		LifecycleState:    n.LifecycleState,
		StorageLocationID: n.StorageLocationID,
		IndexedAtUnix:     n.CreatedAt,
		ThumbState:        n.ThumbState,
		ThumbVersion:      n.ThumbVersion,
		ThumbUpdatedAt:    thumbUpdatedAt(n),
		PreviewClip:       hasServablePreviewClip(n),
	}
	if n.SupersededBy.Valid {
		v := n.SupersededBy.Int64
		dto.SupersededBy = &v
	}
	if n.UploadedByUserID.Valid {
		v := n.UploadedByUserID.Int64
		dto.UploadedByUserID = &v
	}
	if n.OriginalDocumentID.Valid {
		dto.OriginalDocumentID = n.OriginalDocumentID.String
	}
	if n.CameraMake.Valid {
		dto.CameraMake = n.CameraMake.String
	}
	if n.CameraModel.Valid {
		dto.CameraModel = n.CameraModel.String
	}
	dto.CameraSerial = n.CameraSerial.String
	if n.CapturedAtCorrectedUnix.Valid {
		dto.CapturedAtUnix = &n.CapturedAtCorrectedUnix.Int64
		if n.CapturedAtUnix.Int64 != n.CapturedAtCorrectedUnix.Int64 {
			dto.CapturedAtRawUnix = &n.CapturedAtUnix.Int64
		}
	}
	if n.CaptureUtcOffsetMin.Valid {
		dto.CaptureUtcOffsetMin = &n.CaptureUtcOffsetMin.Int64
	}
	return dto
}

// durationParam lets Huma expose an optional integer query parameter and
// distinguish an omitted bound from an explicit zero.
type durationParam sql.NullInt64

func (p durationParam) Schema(r huma.Registry) *huma.Schema {
	return huma.SchemaFromType(r, reflect.TypeOf(p.Int64))
}

func (p *durationParam) Receiver() reflect.Value {
	return reflect.ValueOf(&p.Int64).Elem()
}

func (p *durationParam) OnParamSet(isSet bool, _ any) {
	p.Valid = isSet
}

func durationFromPointer(seconds *int64) durationParam {
	if seconds == nil {
		return durationParam{}
	}
	return durationParam{Int64: *seconds, Valid: true}
}
