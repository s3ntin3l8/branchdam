package httpapi

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/hashing"
)

// --- /api/v1/edges/audit ---

type AuditQueueInput struct {
	// Limit caps the page size. 50 by default matches the UI's
	// PAGE_SIZE constant in web/src/pages/auditQueue/constants.ts.
	Limit int64 `query:"limit" default:"50" minimum:"1" maximum:"500"`
	// BeforeID is a keyset cursor: when non-zero, only rows ordered
	// strictly after this edge are returned. The query reads that edge's
	// sort key, so the keyset is (capture gap, id) for sort=delta and
	// (confidence, id) otherwise.
	// 0 means "first page". The select-all walk follows this cursor
	// because offset drifts when confirm/reject mutates the queue while
	// the user is on page N; Offset below is for jumping to a page.
	BeforeID int64 `query:"beforeId" default:"0" minimum:"0"`
	// Offset skips that many rows of the same order, for jumping to a page
	// number. It is used only when BeforeID is 0; sending both is a 422.
	Offset int64 `query:"offset" default:"0" minimum:"0"`
	// Server-side filters, applied to both the page and Total (so Total
	// is the size of the filtered queue, and the SPA's batch actions and
	// keyset paging see the same set). Zero values mean "no filter".
	Tier             int64   `query:"tier" default:"0" minimum:"0" maximum:"3"`
	Resolver         string  `query:"resolver" maxLength:"128"`
	RelationshipType string  `query:"relationshipType"`
	MinConfidence    float64 `query:"minConfidence" default:"0" minimum:"0" maximum:"1"`
	// ReviewSource, when "assistant", lists assistant-reviewed edges
	// instead of the NEEDS_REVIEW queue. Those edges are CONFIRMED or
	// REJECTED, so they are not in the queue. Empty keeps the queue.
	ReviewSource string `query:"reviewSource"`
	// Sort orders the queue: "confidence" (default) is confidence DESC;
	// "delta" is the capture-time gap between the two assets, smallest
	// first, edges with an undated end last. BeforeID pages either order.
	Sort string `query:"sort" default:"confidence" enum:"confidence,delta"`
}

type auditNodeDTO struct {
	ID             int64  `json:"id"`
	NodeUUID       string `json:"nodeUuid"`
	FileName       string `json:"fileName"`
	FilePath       string `json:"filePath"`
	CapturedAtUnix *int64 `json:"capturedAtUnix,omitempty"`
	// CaptureUtcOffsetMin is the UTC offset at the place of capture, in
	// minutes east; absent when unknown.
	CaptureUtcOffsetMin *int64  `json:"captureUtcOffsetMin,omitempty"`
	CameraModel         *string `json:"cameraModel,omitempty"`
	// Phash is the 64-bit perceptual hash as 16 lowercase hex digits. A
	// JSON number would be rounded by JavaScript clients.
	Phash      *string `json:"phash,omitempty"`
	ThumbState string  `json:"thumbState"`
	// ThumbUpdatedAt moves when the thumbnail is regenerated; the client
	// folds it into the thumbnail URL as a cache-buster.
	ThumbUpdatedAt int64 `json:"thumbUpdatedAt,omitempty"`
}

type auditEntryDTO struct {
	ID                  int64        `json:"id"`
	SourceNodeID        int64        `json:"sourceNodeId"`
	TargetNodeID        int64        `json:"targetNodeId"`
	RelationshipType    string       `json:"relationshipType"`
	Confidence          float64      `json:"confidence"`
	Tier                int64        `json:"tier"`
	Resolver            string       `json:"resolver"`
	EvidenceJSON        string       `json:"evidenceJson"`
	ParentAlive         bool         `json:"parentAlive"`
	ParentMissing       bool         `json:"parentMissing"`
	ReviewSource        string       `json:"reviewSource,omitempty"`
	SourceNode          auditNodeDTO `json:"sourceNode"`
	TargetNode          auditNodeDTO `json:"targetNode"`
	CaptureDeltaSeconds *int64       `json:"captureDeltaSeconds,omitempty"`
	PhashDistance       *int         `json:"phashDistance,omitempty"`
}

type AuditQueueOutput struct {
	Body struct {
		Entries []auditEntryDTO `json:"entries"`
		Total   int64           `json:"total"`
		// Resolvers lists every resolver with a NEEDS_REVIEW edge, for
		// the filter dropdown -- independent of the current filter/page.
		Resolvers []string `json:"resolvers"`
	}
}

// phashHex renders the bit pattern of a stored (signed) perceptual hash.
func phashHex(v int64) *string {
	h := fmt.Sprintf("%016x", uint64(v))
	return &h
}

func (s *Server) handleAuditQueue(ctx context.Context, in *AuditQueueInput) (*AuditQueueOutput, error) {
	// Total via COUNT(*) OVER(): one query per page turn, total consistent
	// with the rows returned. beforeId stays the keyset cursor for the
	// select-all walk (offset drifts across mutations); offset is
	// supported again for jumping to a page, only with beforeId=0.
	params := sqlcgen.ListAuditQueueDetailedParams{
		Limit:    in.Limit,
		BeforeID: in.BeforeID,
		Offset:   in.Offset,
		Sort:     in.Sort,
	}
	if in.Offset > 0 && in.BeforeID != 0 {
		return nil, huma.Error422UnprocessableEntity("offset and beforeId cannot be combined")
	}
	if in.Tier > 0 {
		params.Tier = sql.NullInt64{Int64: in.Tier, Valid: true}
	}
	if r := strings.TrimSpace(in.Resolver); r != "" {
		params.Resolver = sql.NullString{String: r, Valid: true}
	}
	if in.RelationshipType != "" {
		// A relationshipType outside media_edges' CHECK set is a 422
		// rather than an empty page.
		if !graph.IsValidRelationshipType(in.RelationshipType) {
			return nil, huma.Error422UnprocessableEntity("unknown relationshipType " + strconv.Quote(in.RelationshipType))
		}
		params.RelationshipType = sql.NullString{String: in.RelationshipType, Valid: true}
	}
	if in.MinConfidence > 0 {
		params.MinConfidence = sql.NullFloat64{Float64: in.MinConfidence, Valid: true}
	}
	switch in.ReviewSource {
	case "":
	case reviewSourceAssistant:
		params.ReviewSource = sql.NullString{String: reviewSourceAssistant, Valid: true}
	default:
		return nil, huma.Error422UnprocessableEntity("unknown reviewSource " + strconv.Quote(in.ReviewSource))
	}
	rows, err := s.db.Reader.ListAuditQueueDetailed(ctx, params)
	if err != nil {
		return nil, huma.Error500InternalServerError("list audit queue", err)
	}
	// A page past the end has no row to carry the total; read it from the
	// first row so the client can clamp to the last page.
	var pastEndTotal int64
	if len(rows) == 0 && in.Offset > 0 {
		first := params
		first.Limit, first.Offset = 1, 0
		head, err := s.db.Reader.ListAuditQueueDetailed(ctx, first)
		if err != nil {
			return nil, huma.Error500InternalServerError("list audit queue", err)
		}
		if len(head) > 0 {
			pastEndTotal = head[0].Total
		}
	}
	resolvers, err := s.db.Reader.ListAuditQueueResolvers(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("list audit queue resolvers", err)
	}
	out := &AuditQueueOutput{}
	out.Body.Resolvers = resolvers
	out.Body.Total = pastEndTotal
	out.Body.Entries = make([]auditEntryDTO, len(rows))
	for i, r := range rows {
		if i == 0 {
			// Every row carries the same total (COUNT(*) OVER() is
			// computed over the full filter set, not the page).
			out.Body.Total = r.Total
		}
		sn := auditNodeDTO{
			ID:             r.SourceNodeID,
			NodeUUID:       r.SourceNodeUuid,
			FileName:       r.SourceFileName,
			FilePath:       r.SourceFilePath,
			ThumbState:     r.SourceThumbState,
			ThumbUpdatedAt: thumbStamp(r.SourceThumbVersion, r.SourceUpdatedAt),
		}
		if r.SourceCapturedAtUnix.Valid {
			sn.CapturedAtUnix = &r.SourceCapturedAtUnix.Int64
		}
		if r.SourceCaptureUtcOffsetMin.Valid {
			sn.CaptureUtcOffsetMin = &r.SourceCaptureUtcOffsetMin.Int64
		}
		if r.SourceCameraModel.Valid {
			sn.CameraModel = &r.SourceCameraModel.String
		}
		if r.SourcePhash.Valid {
			sn.Phash = phashHex(r.SourcePhash.Int64)
		}

		tn := auditNodeDTO{
			ID:             r.TargetNodeID,
			NodeUUID:       r.TargetNodeUuid,
			FileName:       r.TargetFileName,
			FilePath:       r.TargetFilePath,
			ThumbState:     r.TargetThumbState,
			ThumbUpdatedAt: thumbStamp(r.TargetThumbVersion, r.TargetUpdatedAt),
		}
		if r.TargetCapturedAtUnix.Valid {
			tn.CapturedAtUnix = &r.TargetCapturedAtUnix.Int64
		}
		if r.TargetCaptureUtcOffsetMin.Valid {
			tn.CaptureUtcOffsetMin = &r.TargetCaptureUtcOffsetMin.Int64
		}
		if r.TargetCameraModel.Valid {
			tn.CameraModel = &r.TargetCameraModel.String
		}
		if r.TargetPhash.Valid {
			tn.Phash = phashHex(r.TargetPhash.Int64)
		}

		var captureDelta *int64
		if r.SourceCapturedAtUnix.Valid && r.TargetCapturedAtUnix.Valid {
			d := r.SourceCapturedAtUnix.Int64 - r.TargetCapturedAtUnix.Int64
			if d < 0 {
				d = -d
			}
			captureDelta = &d
		}

		var phashDist *int
		if r.SourcePhash.Valid && r.TargetPhash.Valid {
			dist := hashing.HammingDistance(r.SourcePhash.Int64, r.TargetPhash.Int64)
			phashDist = &dist
		}

		sn.ThumbState, sn.ThumbUpdatedAt = s.listedThumb(sn.FilePath, sn.ThumbState, sn.ThumbUpdatedAt)
		tn.ThumbState, tn.ThumbUpdatedAt = s.listedThumb(tn.FilePath, tn.ThumbState, tn.ThumbUpdatedAt)

		out.Body.Entries[i] = auditEntryDTO{
			ID:                  r.ID,
			SourceNodeID:        r.SourceNodeID,
			TargetNodeID:        r.TargetNodeID,
			RelationshipType:    r.RelationshipType,
			Confidence:          r.Confidence,
			Tier:                r.Tier,
			Resolver:            r.Resolver,
			EvidenceJSON:        r.EvidenceJson,
			ParentAlive:         r.ParentAlive,
			ParentMissing:       r.ParentMissing,
			ReviewSource:        reviewSourceString(r.ReviewSource),
			SourceNode:          sn,
			TargetNode:          tn,
			CaptureDeltaSeconds: captureDelta,
			PhashDistance:       phashDist,
		}
	}
	return out, nil
}
