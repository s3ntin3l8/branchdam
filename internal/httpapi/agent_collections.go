package httpapi

import (
	"context"
	"net/http"

	"github.com/s3ntin3l8/branchdam/internal/apierr"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// AgentCollectionItem is one collection as a paired device sees it: the
// name and the capture range the device can apply on its own.
type AgentCollectionItem struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Shared bool   `json:"shared"`
	// CapturedFrom and CapturedTo are the stored query's capturedFrom and
	// capturedTo strings verbatim (RFC 3339, half-open [from, to)); "" when
	// that bound is absent.
	CapturedFrom string `json:"capturedFrom"`
	CapturedTo   string `json:"capturedTo"`
	// HasOtherFilters is true when the stored query carries any key besides
	// the capture bounds, or the collection has hand-picked INCLUDE/EXCLUDE
	// items: a device that applies only the range then sees an approximation.
	HasOtherFilters bool `json:"hasOtherFilters"`
	// QueryValid is false when the stored query no longer decodes or
	// validates, as in collectionDTO.
	QueryValid bool `json:"queryValid"`
}

type AgentCollectionsResult struct {
	Items []AgentCollectionItem `json:"items"`
}

type AgentCollectionsOutput struct {
	Body AgentCollectionsResult
}

// agentCollectionItem derives the device-facing view from the same DTO the
// web list builds, so decoding and validity stay in one place.
func agentCollectionItem(r sqlcgen.GetVisibleSavedSearchRow) AgentCollectionItem {
	dto := toCollectionDTO(r)
	item := AgentCollectionItem{
		ID: dto.ID, Name: dto.Name, Shared: dto.Shared, QueryValid: dto.QueryValid,
		// An empty stored query is the hand-picked-only case (it matches only
		// INCLUDE items), never a filter-defined collection, so the range
		// alone is not its definition.
		HasOtherFilters: len(dto.Query) == 0 || dto.IncludedCount > 0 || dto.ExcludedCount > 0,
	}
	if !dto.QueryValid {
		// A stored query that no longer validates yields no usable range, and
		// the (blank) range is never the whole definition: it may still carry
		// other keys, so never let a device read it as "matches everything".
		item.HasOtherFilters = true
		return item
	}
	for k, v := range dto.Query {
		switch k {
		case "capturedFrom":
			item.CapturedFrom, _ = v.(string)
		case "capturedTo":
			item.CapturedTo, _ = v.(string)
		default:
			item.HasOtherFilters = true
		}
	}
	return item
}

// handleAgentListCollections lists the collections the pairing's owner sees
// in the web app (their own plus shared ones), through the same visibility
// query as GET /api/v1/collections. An unowned or revoked pairing resolves to
// user 0, which owns nothing, so it sees shared collections only.
func (s *Server) handleAgentListCollections(ctx context.Context, _ *struct{}) (*AgentCollectionsOutput, error) {
	p, ok := auth.From(ctx)
	if !ok || p.Kind != auth.KindMachine {
		return nil, apierr.New(http.StatusForbidden, apierr.CodeAuthForbidden, "agent machine principal required")
	}
	if s.db == nil || s.db.Reader == nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "database not available")
	}
	rows, err := s.db.Reader.ListVisibleSavedSearches(ctx, s.resolveAgentUploadUserID(ctx, p.Name))
	if err != nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "collection list query failed", err)
	}
	out := &AgentCollectionsOutput{Body: AgentCollectionsResult{Items: make([]AgentCollectionItem, len(rows))}}
	for i, r := range rows {
		out.Body.Items[i] = agentCollectionItem(sqlcgen.GetVisibleSavedSearchRow(r))
	}
	return out, nil
}
