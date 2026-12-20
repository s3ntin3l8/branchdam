package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/google/uuid"

	"github.com/s3ntin3l8/branchdam/internal/apierr"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/catalog"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// CatalogRef identifies one catalog: App is on catalog.Apps, Key is chosen
// by the agent (a stable hash of the catalog path).
type CatalogRef struct {
	App string `json:"app"`
	Key string `json:"key"`
}

// CatalogSnapshotEdit is the edit state of one image.
type CatalogSnapshotEdit struct {
	EditedAt *int64   `json:"editedAt,omitempty"`
	Tools    []string `json:"tools,omitempty"`
}

// CatalogSnapshotItem is one image's annotations. Every field except
// NodeUUID is optional.
type CatalogSnapshotItem struct {
	NodeUUID   string               `json:"nodeUuid"`
	Rating     *int                 `json:"rating,omitempty"`
	Pick       *string              `json:"pick,omitempty"`
	ColorLabel *string              `json:"colorLabel,omitempty"`
	Edit       *CatalogSnapshotEdit `json:"edit,omitempty"`
}

// CatalogSnapshotRequest is the body of POST /api/v1/agent/catalog-snapshot.
type CatalogSnapshotRequest struct {
	Catalog  CatalogRef            `json:"catalog"`
	Complete bool                  `json:"complete"`
	Items    []CatalogSnapshotItem `json:"items"`
}

// CatalogSnapshotInput takes the body as raw JSON, with no schema: the
// envelope is checked here, so a bad envelope is a 400 with a stable code,
// and one bad item skips that item instead of failing the request.
type CatalogSnapshotInput struct {
	Body json.RawMessage
}

type CatalogSnapshotResult struct {
	Applied            int `json:"applied"`
	SkippedUnknownNode int `json:"skippedUnknownNode"`
	SkippedInvalid     int `json:"skippedInvalid"`
	Removed            int `json:"removed"`
}

type CatalogSnapshotOutput struct {
	Body CatalogSnapshotResult
}

// MaxCatalogSnapshotBodyBytes overrides huma's 1 MiB default body cap: 50,000
// items with several edit tools each exceed it.
const MaxCatalogSnapshotBodyBytes = 64 * 1024 * 1024

func catalogBadRequest(msg string, cause ...error) error {
	return apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, msg, cause...)
}

// handleCatalogSnapshot takes the full set of annotations one desktop photo
// catalog holds and writes it, with its field and tag projections, in one
// writer transaction (internal/catalog).
func (s *Server) handleCatalogSnapshot(ctx context.Context, in *CatalogSnapshotInput) (*CatalogSnapshotOutput, error) {
	p, ok := auth.From(ctx)
	if !ok || p.Kind != auth.KindMachine {
		return nil, apierr.New(http.StatusForbidden, apierr.CodeAuthForbidden, "agent machine principal required")
	}
	var env struct {
		Catalog  *CatalogRef       `json:"catalog"`
		Complete *bool             `json:"complete"`
		Items    []json.RawMessage `json:"items"`
	}
	dec := json.NewDecoder(bytes.NewReader(in.Body))
	if err := dec.Decode(&env); err != nil {
		return nil, catalogBadRequest("malformed catalog snapshot JSON", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, catalogBadRequest("catalog snapshot has trailing data")
	}
	if env.Catalog == nil || env.Complete == nil || env.Items == nil {
		return nil, catalogBadRequest("catalog, complete and items are required")
	}
	if !catalog.ValidApp(env.Catalog.App) {
		return nil, catalogBadRequest("unsupported catalog.app")
	}
	if !catalog.ValidKey(env.Catalog.Key) {
		return nil, catalogBadRequest("catalog.key must be 1 to 128 printable characters")
	}
	if len(env.Items) > catalog.MaxItems {
		return nil, apierr.New(http.StatusRequestEntityTooLarge, apierr.CodePayloadTooLarge, "catalog snapshot exceeds 50000 items; nothing changed")
	}

	var out CatalogSnapshotResult
	items := make([]catalog.Annotation, 0, len(env.Items))
	named := make([]string, 0, len(env.Items))
	seen := make(map[string]bool, len(env.Items))
	for _, raw := range env.Items {
		var it CatalogSnapshotItem
		if err := json.Unmarshal(raw, &it); err != nil {
			out.SkippedInvalid++
			// The envelope's nodeUuid may still be readable: a bad value in
			// another field must not drop the node's existing annotation.
			var id struct {
				NodeUUID string `json:"nodeUuid"`
			}
			if json.Unmarshal(raw, &id) == nil {
				if u, perr := uuid.Parse(id.NodeUUID); perr == nil {
					named = append(named, u.String())
				}
			}
			continue
		}
		u, err := uuid.Parse(it.NodeUUID)
		if err != nil {
			out.SkippedInvalid++
			continue
		}
		it.NodeUUID = u.String()
		named = append(named, it.NodeUUID)
		var editedAt *int64
		var tools []string
		if it.Edit != nil {
			editedAt, tools = it.Edit.EditedAt, it.Edit.Tools
		}
		a, err := catalog.Validate(it.Rating, it.Pick, it.ColorLabel, editedAt, tools)
		if err != nil || seen[it.NodeUUID] {
			// A repeated node is ambiguous: the first item wins.
			out.SkippedInvalid++
			continue
		}
		seen[it.NodeUUID] = true
		a.NodeUUID = it.NodeUUID
		items = append(items, a)
	}

	changed, tagsChanged := false, false
	err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		res, err := catalog.ApplyTx(ctx, q, env.Catalog.App, env.Catalog.Key, *env.Complete, items, named)
		out.Applied, out.SkippedUnknownNode, out.Removed = res.Applied, res.SkippedUnknownNode, res.Removed
		changed, tagsChanged = res.Changed, res.TagsChanged
		return err
	})
	if err != nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "apply catalog snapshot", err)
	}
	if tagsChanged && s.tagRules != nil {
		// A catalog pick or reject displaces an auto tag, and removing it
		// frees the tag again: a rule sweep re-derives the auto rows. A
		// rating, label or edit-only change moves no tag row.
		s.tagRules.RequestRuleSweep()
	}
	if changed {
		if s.hub != nil {
			s.hub.Broadcast()
		}
	}
	return &CatalogSnapshotOutput{Body: out}, nil
}
