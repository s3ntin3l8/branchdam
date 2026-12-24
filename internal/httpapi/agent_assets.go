package httpapi

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/apierr"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

// --- /api/v1/agent/assets ---

// The default page size (100) is the `default` tag on AgentListAssetsInput.Limit.
const agentAssetsMaxLimit = 500

// AgentListAssetsInput is the asset-list query. limit is validated in the
// handler (not by schema tags) so an out-of-range integer is a 400
// VALIDATION_FAILED like the other agent routes. A non-integer limit is
// rejected earlier by the framework's own parsing (422 VALIDATION_FAILED).
type AgentListAssetsInput struct {
	Limit  int    `query:"limit" default:"100" doc:"Page size, 1-500 (default 100)"`
	Cursor string `query:"cursor" doc:"Opaque nextCursor from the previous page; empty for the first page"`
	Q      string `query:"q" doc:"Case-insensitive substring of the file name"`
}

// AgentAssetItem is one live asset. FullHash is empty while the node has no
// full hash yet; CapturedAtUnix is 0 when the capture time is unknown.
type AgentAssetItem struct {
	NodeUUID       string `json:"nodeUuid"`
	FullHash       string `json:"fullHash"`
	FileName       string `json:"fileName"`
	SizeBytes      int64  `json:"sizeBytes"`
	MimeType       string `json:"mimeType"`
	CapturedAtUnix int64  `json:"capturedAtUnix"`
	IndexedAtUnix  int64  `json:"indexedAtUnix"`
	LifecycleState string `json:"lifecycleState"`
	Verified       bool   `json:"verified"`
	Tier           string `json:"tier"`
}

type AgentListAssetsResult struct {
	Items      []AgentAssetItem `json:"items"`
	NextCursor string           `json:"nextCursor"`
}

type AgentListAssetsOutput struct {
	Body AgentListAssetsResult
}

// encodeAgentAssetsCursor packs the (created_at, id) key of the last row of a
// page. It is opaque to clients; the server re-derives nothing from it but the
// keyset position, so a forged cursor can only move the window, never widen
// what the query returns.
func encodeAgentAssetsCursor(createdAt, id int64) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(createdAt, 10) + ":" + strconv.FormatInt(id, 10)))
}

func decodeAgentAssetsCursor(c string) (createdAt, id int64, err error) {
	raw, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return 0, 0, err
	}
	a, b, ok := strings.Cut(string(raw), ":")
	if !ok {
		return 0, 0, errors.New("malformed cursor")
	}
	if createdAt, err = strconv.ParseInt(a, 10, 64); err != nil {
		return 0, 0, err
	}
	if id, err = strconv.ParseInt(b, 10, 64); err != nil {
		return 0, 0, err
	}
	// encodeAgentAssetsCursor only emits created_at >= 0 and id > 0.
	if createdAt < 0 || id <= 0 {
		return 0, 0, errors.New("malformed cursor")
	}
	return createdAt, id, nil
}

func (s *Server) handleAgentListAssets(ctx context.Context, in *AgentListAssetsInput) (*AgentListAssetsOutput, error) {
	if p, ok := auth.From(ctx); !ok || p.Kind != auth.KindMachine {
		return nil, apierr.New(http.StatusForbidden, apierr.CodeAuthForbidden, "agent machine principal required")
	}
	if in.Limit < 1 || in.Limit > agentAssetsMaxLimit {
		return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, fmt.Sprintf("limit must be between 1 and %d", agentAssetsMaxLimit))
	}
	afterCreatedAt, afterID := int64(math.MaxInt64), int64(math.MaxInt64)
	if in.Cursor != "" {
		var err error
		if afterCreatedAt, afterID, err = decodeAgentAssetsCursor(in.Cursor); err != nil {
			return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "cursor is invalid")
		}
	}
	if s.db == nil || s.db.Reader == nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "database not available")
	}

	// One extra row tells whether another page follows.
	rows, err := s.db.Reader.ListAgentAssets(ctx, sqlcgen.ListAgentAssetsParams{
		NameQuery:      strings.TrimSpace(in.Q),
		AfterCreatedAt: afterCreatedAt,
		AfterID:        afterID,
		RowLimit:       int64(in.Limit) + 1,
	})
	if err != nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "asset list query failed", err)
	}

	out := &AgentListAssetsOutput{Body: AgentListAssetsResult{Items: make([]AgentAssetItem, 0, min(len(rows), in.Limit))}}
	if len(rows) > in.Limit {
		rows = rows[:in.Limit]
		last := rows[len(rows)-1]
		out.Body.NextCursor = encodeAgentAssetsCursor(last.CreatedAt, last.ID)
	}
	for _, r := range rows {
		item := AgentAssetItem{
			NodeUUID:       r.NodeUuid,
			FileName:       r.FileName,
			SizeBytes:      r.SizeBytes,
			MimeType:       assetContentType(r.FileExt),
			IndexedAtUnix:  r.CreatedAt,
			LifecycleState: r.LifecycleState,
			Verified:       r.FullHash != nil && len(*r.FullHash) == 64 && r.HashServerVerified != 0,
		}
		if r.FullHash != nil {
			item.FullHash = *r.FullHash
		}
		if r.CapturedAtUnix.Valid {
			item.CapturedAtUnix = r.CapturedAtUnix.Int64
		}
		if r.Tier.Valid {
			item.Tier = r.Tier.String
		}
		out.Body.Items = append(out.Body.Items, item)
	}
	return out, nil
}

// --- /api/v1/agent/assets/{nodeUuid} ---

type AgentGetAssetInput struct {
	NodeUUID string `path:"nodeUuid" doc:"Node UUID from the asset list"`
}

// AgentAssetDetail is one live asset with the metadata a detail screen shows.
// It deliberately carries no location, people or faces. CapturedAt is ""
// when the capture time is unknown; Width, Height and DurationMs are 0 when
// unknown (DurationMs is 0 for anything but video and audio).
type AgentAssetDetail struct {
	AgentAssetItem
	CapturedAt        string   `json:"capturedAt"`
	CaptureTimeSource string   `json:"captureTimeSource"`
	CameraMake        string   `json:"cameraMake"`
	CameraModel       string   `json:"cameraModel"`
	LensModel         string   `json:"lensModel"`
	Width             int      `json:"width"`
	Height            int      `json:"height"`
	DurationMs        int64    `json:"durationMs"`
	ThumbState        string   `json:"thumbState"`
	Tags              []string `json:"tags"`
}

type AgentGetAssetOutput struct {
	Body AgentAssetDetail
}

func (s *Server) handleAgentGetAsset(ctx context.Context, in *AgentGetAssetInput) (*AgentGetAssetOutput, error) {
	if p, ok := auth.From(ctx); !ok || p.Kind != auth.KindMachine {
		return nil, apierr.New(http.StatusForbidden, apierr.CodeAuthForbidden, "agent machine principal required")
	}
	if s.db == nil || s.db.Reader == nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "database not available")
	}
	r, err := s.db.Reader.GetAgentAsset(ctx, in.NodeUUID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apierr.New(http.StatusNotFound, apierr.CodeNodeNotFound, "asset not found")
	}
	if err != nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "asset query failed", err)
	}

	d := AgentAssetDetail{
		AgentAssetItem: AgentAssetItem{
			NodeUUID:       r.NodeUuid,
			FileName:       r.FileName,
			SizeBytes:      r.SizeBytes,
			MimeType:       assetContentType(r.FileExt),
			IndexedAtUnix:  r.CreatedAt,
			LifecycleState: r.LifecycleState,
			Verified:       r.FullHash != nil && len(*r.FullHash) == 64 && r.HashServerVerified != 0,
		},
		CameraMake:  r.CameraMake.String,
		CameraModel: r.CameraModel.String,
		LensModel:   r.LensModel.String,
		ThumbState:  r.ThumbState,
		Tags:        []string{},
	}
	node, err := s.db.Reader.GetMediaNodeByID(ctx, r.ID)
	if err != nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "asset query failed", err)
	}
	d.ThumbState, _ = s.listedThumb(node.FilePath, d.ThumbState, 0)
	if r.FullHash != nil {
		d.FullHash = *r.FullHash
	}
	if r.CapturedAtUnix.Valid {
		d.CapturedAtUnix = r.CapturedAtUnix.Int64
	}
	if r.Tier.Valid {
		d.Tier = r.Tier.String
	}

	// The metadata route's rows: the capture-time provenance, the zone the
	// capture time is shown in, and the size and duration the asset list's
	// display columns are built from.
	meta, err := s.db.Reader.ListNodeMetadata(ctx, r.ID)
	if err != nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "list node metadata", err)
	}
	display := make(map[string]string, len(meta))
	var captureTz string
	for _, m := range meta {
		display[m.Source+"/"+m.Key] = m.Value
		if m.Source != "internal" {
			continue
		}
		switch m.Key {
		case probe.CaptureTimeSourceMetadataKey:
			d.CaptureTimeSource = m.Value
		case pipeline.CaptureTZMetadataKey:
			captureTz = m.Value
		}
	}
	raw, err := json.Marshal(display)
	if err != nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "encode display metadata", err)
	}
	dto := assetDTO{FileExt: r.FileExt}
	setDisplayMetadata(&dto, string(raw))
	d.Width, d.Height = dto.DisplayWidth, dto.DisplayHeight
	d.DurationMs = int64(math.Round(dto.DurationSec * 1000))

	// The corrected time is what the web shows; shown in the capture zone
	// when one is recorded (a stored IANA name), else in UTC.
	captured := r.CapturedAtCorrectedUnix
	if !captured.Valid {
		captured = r.CapturedAtUnix
	}
	if captured.Valid {
		loc := time.UTC
		if captureTz != "" {
			if l, err := time.LoadLocation(captureTz); err == nil {
				loc = l
			}
		}
		d.CapturedAt = time.Unix(captured.Int64, 0).In(loc).Format(time.RFC3339)
	}

	tags, err := s.db.Reader.ListAssetTags(ctx, r.ID)
	if err != nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "list asset tags", err)
	}
	for _, t := range tags {
		d.Tags = append(d.Tags, t.Tag)
	}
	return &AgentGetAssetOutput{Body: d}, nil
}

// --- /api/v1/agent/source-status ---

// AgentSourceStatusInput defines query parameters for the pre-flight source status check.
// sourcePathHash is the primary parameter; sourcePath is supported as an alias for
// backwards compatibility. Both must be the 64-character lowercase SHA-256 hex digest
// of the original workstation file path.
//
// Note: source_path_hash is client-asserted and advisory for pre-flight dedup. Pre-migration
// media nodes (prior to migration 00015) have NULL source_path_hash and will report
// tracked=false until re-ingested.
type AgentSourceStatusInput struct {
	SourcePathHash string `query:"sourcePathHash" doc:"SHA-256 hex (64 chars) of original workstation-side file path" pattern:"^[0-9a-fA-F]{64}$"`
	SourcePath     string `query:"sourcePath" doc:"Alias for sourcePathHash (must match sourcePathHash if both are provided)" pattern:"^[0-9a-fA-F]{64}$"`
}

type AgentSourceStatusResult struct {
	Tracked        bool   `json:"tracked"`
	NodeUUID       string `json:"nodeUuid,omitempty"`
	FilePath       string `json:"filePath,omitempty"`
	IndexingStatus string `json:"indexingStatus,omitempty"`
	LifecycleState string `json:"lifecycleState,omitempty"`
}

type AgentSourceStatusOutput struct {
	Body AgentSourceStatusResult
}

func (s *Server) handleAgentSourceStatus(ctx context.Context, in *AgentSourceStatusInput) (*AgentSourceStatusOutput, error) {
	if p, ok := auth.From(ctx); !ok || p.Kind != auth.KindMachine {
		return nil, apierr.New(http.StatusForbidden, apierr.CodeAuthForbidden, "agent machine principal required")
	}

	sph := strings.ToLower(strings.TrimSpace(in.SourcePathHash))
	sp := strings.ToLower(strings.TrimSpace(in.SourcePath))
	if sph != "" && sp != "" && sph != sp {
		return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "conflicting sourcePath and sourcePathHash query parameters")
	}

	sourceHash := sph
	if sourceHash == "" {
		sourceHash = sp
	}
	if !isHexChars(sourceHash, 64) {
		return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "sourcePathHash (or sourcePath) query parameter must be 64 hexadecimal characters (SHA-256)")
	}

	if s.db == nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "database not available")
	}

	node, err := s.db.Reader.GetMediaNodeBySourcePathHash(ctx, &sourceHash)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return &AgentSourceStatusOutput{
				Body: AgentSourceStatusResult{Tracked: false},
			}, nil
		}
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "source path hash query failed", err)
	}

	return &AgentSourceStatusOutput{
		Body: AgentSourceStatusResult{
			Tracked:        true,
			NodeUUID:       node.NodeUuid,
			FilePath:       node.FilePath,
			IndexingStatus: node.IndexingStatus,
			LifecycleState: node.LifecycleState,
		},
	}, nil
}
