package httpapi

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/s3ntin3l8/branchdam/internal/apierr"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// --- /api/v1/agent/removals ---
//
// A server trash that applies everywhere queues one device_removals row per
// device that holds a copy. A device reads only its own pending rows (the
// caller's agent_id comes from the authenticated principal, never from the
// request) and reports what it did with each.

const agentRemovalsMaxLimit = 500

// Removal results a device may report. Anything else is a validation error.
const (
	removalResultRemoved      = "removed"
	removalResultDeclined     = "declined"
	removalResultNotFound     = "not_found"
	removalResultKeptModified = "kept_modified"
)

// AgentListRemovalsInput is GET /api/v1/agent/removals' query.
type AgentListRemovalsInput struct {
	Limit  int    `query:"limit" default:"100" doc:"Page size, 1-500 (default 100)"`
	Cursor string `query:"cursor" doc:"Opaque nextCursor from the previous page; empty for the first page"`
}

// AgentRemovalItem is one pending removal. NodeUUID is the uuid the device
// knows the node by; TrashedAt is Unix seconds.
type AgentRemovalItem struct {
	ID        int64  `json:"id"`
	NodeUUID  string `json:"nodeUuid"`
	FileName  string `json:"fileName"`
	TrashedAt int64  `json:"trashedAt"`
}

type AgentListRemovalsResult struct {
	Items      []AgentRemovalItem `json:"items"`
	NextCursor string             `json:"nextCursor"`
}

type AgentListRemovalsOutput struct {
	Body AgentListRemovalsResult
}

func encodeAgentRemovalsCursor(id int64) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(id, 10)))
}

func decodeAgentRemovalsCursor(c string) (int64, error) {
	raw, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return 0, err
	}
	id, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil || id <= 0 {
		return 0, errors.New("malformed cursor")
	}
	return id, nil
}

func (s *Server) handleAgentListRemovals(ctx context.Context, in *AgentListRemovalsInput) (*AgentListRemovalsOutput, error) {
	p, ok := auth.From(ctx)
	if !ok || p.Kind != auth.KindMachine || p.Name == "" {
		return nil, apierr.New(http.StatusForbidden, apierr.CodeAuthForbidden, "agent machine principal required")
	}
	if in.Limit < 1 || in.Limit > agentRemovalsMaxLimit {
		return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, fmt.Sprintf("limit must be between 1 and %d", agentRemovalsMaxLimit))
	}
	var afterID int64
	if in.Cursor != "" {
		var err error
		if afterID, err = decodeAgentRemovalsCursor(in.Cursor); err != nil {
			return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "cursor is invalid")
		}
	}
	if s.db == nil || s.db.Reader == nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "database not available")
	}
	// One extra row tells whether another page follows.
	rows, err := s.db.Reader.ListPendingDeviceRemovals(ctx, sqlcgen.ListPendingDeviceRemovalsParams{
		AgentID:  p.Name,
		AfterID:  afterID,
		RowLimit: int64(in.Limit) + 1,
	})
	if err != nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "removal list query failed", err)
	}
	out := &AgentListRemovalsOutput{Body: AgentListRemovalsResult{Items: make([]AgentRemovalItem, 0, min(len(rows), in.Limit))}}
	if len(rows) > in.Limit {
		rows = rows[:in.Limit]
		out.Body.NextCursor = encodeAgentRemovalsCursor(rows[len(rows)-1].ID)
	}
	for _, r := range rows {
		out.Body.Items = append(out.Body.Items, AgentRemovalItem{
			ID:        r.ID,
			NodeUUID:  r.DeviceNodeUuid,
			FileName:  r.FileName,
			TrashedAt: r.TrashedAt,
		})
	}
	return out, nil
}

// --- /api/v1/agent/removals/ack ---

// AgentRemovalResult is one entry of the ack body.
type AgentRemovalResult struct {
	ID     int64  `json:"id"`
	Result string `json:"result" enum:"removed,declined,not_found,kept_modified"`
}

type AgentAckRemovalsInput struct {
	Body struct {
		Results []AgentRemovalResult `json:"results" maxItems:"500"`
	}
}

// AgentAckRemovalsResult reports what was recorded. Ignored lists the ids that
// were not the caller's pending rows (someone else's, unknown, or already
// resolved or cancelled); they are left unchanged.
type AgentAckRemovalsResult struct {
	Recorded int64   `json:"recorded"`
	Ignored  []int64 `json:"ignored"`
}

type AgentAckRemovalsOutput struct {
	Body AgentAckRemovalsResult
}

func (s *Server) handleAgentAckRemovals(ctx context.Context, in *AgentAckRemovalsInput) (*AgentAckRemovalsOutput, error) {
	p, ok := auth.From(ctx)
	if !ok || p.Kind != auth.KindMachine || p.Name == "" {
		return nil, apierr.New(http.StatusForbidden, apierr.CodeAuthForbidden, "agent machine principal required")
	}
	for _, r := range in.Body.Results {
		switch r.Result {
		case removalResultRemoved, removalResultDeclined, removalResultNotFound, removalResultKeptModified:
		default:
			return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "result must be removed, declined, not_found or kept_modified")
		}
	}
	if s.db == nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "database not available")
	}
	out := &AgentAckRemovalsOutput{Body: AgentAckRemovalsResult{Ignored: []int64{}}}
	err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		out.Body.Recorded = 0
		out.Body.Ignored = out.Body.Ignored[:0]
		for _, r := range in.Body.Results {
			// agent_id is part of the WHERE: another device's id changes nothing.
			n, err := q.ResolveDeviceRemoval(ctx, sqlcgen.ResolveDeviceRemovalParams{
				State:   r.Result,
				ID:      r.ID,
				AgentID: p.Name,
			})
			if err != nil {
				return err
			}
			if n == 0 {
				out.Body.Ignored = append(out.Body.Ignored, r.ID)
			} else {
				out.Body.Recorded++
			}
		}
		return nil
	})
	if err != nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "record removal results", err)
	}
	return out, nil
}
