package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/publish/dirty"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/fields"
	"github.com/s3ntin3l8/branchdam/internal/geotag"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/tags"
)

const (
	maxBulkNodeIDs         = 5000
	bulkTxBatchSize        = 200
	maxBulkFilterBatch     = 500
	maxBulkInheritBatch    = 50
	maxBulkInheritDuration = 5 * time.Second
	bulkAuditTimeout       = 5 * time.Second
)

// BulkAssetFilter mirrors ListAssetsInput's filter parameters (without
// paging or sort) for targeting assets by filter in POST /api/v1/assets/bulk.
type BulkAssetFilter struct {
	CameraMake           stringList `json:"cameraMake,omitempty"`
	CameraModel          stringList `json:"cameraModel,omitempty"`
	MediaType            stringList `json:"mediaType,omitempty"`
	MinDuration          *int64     `json:"minDuration,omitempty" minimum:"0"`
	MaxDuration          *int64     `json:"maxDuration,omitempty" minimum:"0"`
	GraphStatus          stringList `json:"graphStatus,omitempty"`
	StorageLocationID    int64List  `json:"storageLocationId,omitempty"`
	LifecycleState       stringList `json:"lifecycleState,omitempty"`
	UnlinkedOnly         bool       `json:"unlinkedOnly,omitempty"`
	IncludeCompanions    bool       `json:"includeCompanions,omitempty"`
	UploadedByUserID     int64      `json:"uploadedByUserId,omitempty"`
	Q                    string     `json:"q,omitempty" maxLength:"256"`
	Tag                  string     `json:"tag,omitempty" maxLength:"64"`
	Location             stringList `json:"location,omitempty"`
	Person               stringList `json:"person,omitempty"`
	CapturedFrom         string     `json:"capturedFrom,omitempty" maxLength:"64"`
	CapturedTo           string     `json:"capturedTo,omitempty" maxLength:"64"`
	AddedFrom            string     `json:"addedFrom,omitempty" maxLength:"64"`
	AddedTo              string     `json:"addedTo,omitempty" maxLength:"64"`
	MinRating            int64      `json:"minRating,omitempty" minimum:"0" maximum:"5"`
	Label                stringList `json:"label,omitempty"`
	Undescribed          bool       `json:"undescribed,omitempty"`
	HasMetadataConflicts bool       `json:"hasMetadataConflicts,omitempty"`
	EditedNotExported    bool       `json:"editedNotExported,omitempty"`
	Final                bool       `json:"final,omitempty"`
	EditOutdated         bool       `json:"editOutdated,omitempty"`
	Pick                 stringList `json:"pick,omitempty"`
	Origin               stringList `json:"origin,omitempty"`
	Device               stringList `json:"device,omitempty"`
	Published            stringList `json:"published,omitempty"`
	MinQuality           int64      `json:"minQuality,omitempty" minimum:"0" maximum:"100"`
	MinAltitude          *float64   `json:"minAltitude,omitempty"`
	MaxAltitude          *float64   `json:"maxAltitude,omitempty"`
	HDR                  stringList `json:"hdr,omitempty"`
	ColorProfile         stringList `json:"colorProfile,omitempty"`
	Orientation          string     `json:"orientation,omitempty" enum:"landscape,portrait,square"`
	FPS                  stringList `json:"fps,omitempty"`
	Smart                string     `json:"smart,omitempty" maxLength:"256"`
	// Collection applies a collection's hand-picked lists, as on
	// GET /api/v1/assets; CollectionPreview takes membership from this
	// filter instead of the stored query.
	Collection        int64 `json:"collection,omitempty" minimum:"0"`
	CollectionPreview bool  `json:"collectionPreview,omitempty"`
}

type BulkLocationOp struct {
	Lat float64 `json:"lat" minimum:"-90" maximum:"90"`
	Lon float64 `json:"lon" minimum:"-180" maximum:"180"`
}

type BulkOperations struct {
	AddTags         []string        `json:"addTags,omitempty"`
	RemoveTags      []string        `json:"removeTags,omitempty"`
	Rating          *string         `json:"rating,omitempty"`
	Pick            *string         `json:"pick,omitempty"`
	Label           *string         `json:"label,omitempty"`
	Caption         *string         `json:"caption,omitempty"`
	Title           *string         `json:"title,omitempty"`
	Creator         *string         `json:"creator,omitempty"`
	Copyright       *string         `json:"copyright,omitempty"`
	Location        *BulkLocationOp `json:"location,omitempty"`
	InheritMetadata bool            `json:"inheritMetadata,omitempty"`
}

type BulkAssetsInput struct {
	Body struct {
		NodeIDs    []int64          `json:"nodeIds,omitempty"`
		Filter     *BulkAssetFilter `json:"filter,omitempty"`
		AfterID    int64            `json:"afterId,omitempty" minimum:"0"`
		Operations BulkOperations   `json:"operations"`
	}
}

type BulkAssetError struct {
	NodeID int64  `json:"nodeId"`
	Error  string `json:"error"`
}

type BulkAssetsOutput struct {
	Body struct {
		Total       int              `json:"total"`
		Succeeded   int              `json:"succeeded"`
		Failed      int              `json:"failed"`
		Errors      []BulkAssetError `json:"errors"`
		HasMore     bool             `json:"hasMore"`
		NextAfterID int64            `json:"nextAfterId,omitempty"`
	}
}

type normalizedBulkOps struct {
	addTags         []string
	removeTags      []string
	rating          *string
	pick            *string
	label           *string
	caption         *string
	title           *string
	creator         *string
	copyright       *string
	location        *BulkLocationOp
	inheritMetadata bool
}

func normalizeBulkOps(op BulkOperations) (normalizedBulkOps, error) {
	var out normalizedBulkOps
	out.inheritMetadata = op.InheritMetadata

	seenAdd := make(map[string]struct{}, len(op.AddTags))
	for _, raw := range op.AddTags {
		t, err := tags.Normalize(raw)
		if err != nil {
			return normalizedBulkOps{}, huma.Error422UnprocessableEntity(err.Error())
		}
		if _, ok := seenAdd[t]; !ok {
			seenAdd[t] = struct{}{}
			out.addTags = append(out.addTags, t)
		}
	}

	seenRem := make(map[string]struct{}, len(op.RemoveTags))
	for _, raw := range op.RemoveTags {
		t, err := tags.Normalize(raw)
		if err != nil {
			return normalizedBulkOps{}, huma.Error422UnprocessableEntity(err.Error())
		}
		if _, ok := seenRem[t]; !ok {
			seenRem[t] = struct{}{}
			out.removeTags = append(out.removeTags, t)
		}
	}

	if op.Rating != nil {
		v, err := fields.Normalize(fields.Rating, *op.Rating)
		if err != nil {
			return normalizedBulkOps{}, huma.Error422UnprocessableEntity(err.Error())
		}
		out.rating = &v
	}
	if op.Pick != nil {
		v, err := fields.Normalize(fields.Pick, *op.Pick)
		if err != nil {
			return normalizedBulkOps{}, huma.Error422UnprocessableEntity(err.Error())
		}
		out.pick = &v
	}
	if op.Label != nil {
		v, err := fields.Normalize(fields.Label, *op.Label)
		if err != nil {
			return normalizedBulkOps{}, huma.Error422UnprocessableEntity(err.Error())
		}
		out.label = &v
	}
	if op.Caption != nil {
		v, err := fields.Normalize(fields.Caption, *op.Caption)
		if err != nil {
			return normalizedBulkOps{}, huma.Error422UnprocessableEntity(err.Error())
		}
		out.caption = &v
	}
	if op.Title != nil {
		v, err := fields.Normalize(fields.Title, *op.Title)
		if err != nil {
			return normalizedBulkOps{}, huma.Error422UnprocessableEntity(err.Error())
		}
		out.title = &v
	}
	if op.Creator != nil {
		v, err := fields.Normalize(fields.Creator, *op.Creator)
		if err != nil {
			return normalizedBulkOps{}, huma.Error422UnprocessableEntity(err.Error())
		}
		out.creator = &v
	}
	if op.Copyright != nil {
		v, err := fields.Normalize(fields.Copyright, *op.Copyright)
		if err != nil {
			return normalizedBulkOps{}, huma.Error422UnprocessableEntity(err.Error())
		}
		out.copyright = &v
	}
	if op.Location != nil {
		if err := validCoordinate(op.Location.Lat, op.Location.Lon); err != nil {
			return normalizedBulkOps{}, huma.Error422UnprocessableEntity(err.Error())
		}
		out.location = op.Location
	}

	if !out.hasDBWrites() && !out.inheritMetadata {
		return normalizedBulkOps{}, huma.Error422UnprocessableEntity("at least one operation is required")
	}
	return out, nil
}

func (o normalizedBulkOps) hasDBWrites() bool {
	return len(o.addTags) > 0 || len(o.removeTags) > 0 ||
		o.rating != nil || o.pick != nil || o.label != nil || o.caption != nil || o.hasTextFields() || o.location != nil
}

func (o normalizedBulkOps) hasTextFields() bool {
	return o.title != nil || o.creator != nil || o.copyright != nil
}

func (o normalizedBulkOps) auditSummary() map[string]any {
	summary := map[string]any{}
	if len(o.addTags) > 0 {
		summary["addTags"] = o.addTags
	}
	if len(o.removeTags) > 0 {
		summary["removeTags"] = o.removeTags
	}
	if o.rating != nil {
		summary["rating"] = *o.rating
	}
	if o.pick != nil {
		summary["pick"] = *o.pick
	}
	if o.label != nil {
		summary["label"] = *o.label
	}
	if o.caption != nil {
		summary["caption"] = *o.caption
	}
	if o.title != nil {
		summary["title"] = *o.title
	}
	if o.creator != nil {
		summary["creator"] = *o.creator
	}
	if o.copyright != nil {
		summary["copyright"] = *o.copyright
	}
	if o.location != nil {
		summary["location"] = map[string]float64{"lat": o.location.Lat, "lon": o.location.Lon}
	}
	if o.inheritMetadata {
		summary["inheritMetadata"] = true
	}
	return summary
}

func paginateSortedIDs(ids []int64, afterID int64, batchLimit int) ([]int64, bool, int64) {
	if afterID > 0 {
		idx := 0
		for idx < len(ids) && ids[idx] <= afterID {
			idx++
		}
		ids = ids[idx:]
	}
	if len(ids) > batchLimit {
		batch := ids[:batchLimit]
		return batch, true, batch[len(batch)-1]
	}
	return ids, false, 0
}

func (s *Server) resolveBulkTargets(ctx context.Context, nodeIDs []int64, filter *BulkAssetFilter, afterID int64, batchLimit int) ([]int64, string, bool, int64, error) {
	if len(nodeIDs) > maxBulkNodeIDs {
		return nil, "", false, 0, huma.Error422UnprocessableEntity("at most 5000 nodeIds allowed")
	}
	if len(nodeIDs) > 0 && filter != nil {
		return nil, "", false, 0, huma.Error422UnprocessableEntity("specify either nodeIds or filter, not both")
	}
	if len(nodeIDs) == 0 && filter == nil {
		return nil, "", false, 0, huma.Error422UnprocessableEntity("specify either nodeIds or filter")
	}

	if len(nodeIDs) > 0 {
		seen := make(map[int64]struct{}, len(nodeIDs))
		ids := make([]int64, 0, len(nodeIDs))
		for _, id := range nodeIDs {
			if id <= 0 {
				return nil, "", false, 0, huma.Error422UnprocessableEntity("nodeIds must be positive integers")
			}
			if _, ok := seen[id]; !ok {
				seen[id] = struct{}{}
				ids = append(ids, id)
			}
		}
		slices.Sort(ids)
		batch, hasMore, nextAfterID := paginateSortedIDs(ids, afterID, batchLimit)
		return batch, "ids", hasMore, nextAfterID, nil
	}

	listIn := ListAssetsInput{
		CameraMake:           filter.CameraMake,
		CameraModel:          filter.CameraModel,
		MediaType:            filter.MediaType,
		MinDuration:          durationFromPointer(filter.MinDuration),
		MaxDuration:          durationFromPointer(filter.MaxDuration),
		GraphStatus:          filter.GraphStatus,
		StorageLocationID:    filter.StorageLocationID,
		LifecycleState:       filter.LifecycleState,
		UnlinkedOnly:         filter.UnlinkedOnly,
		IncludeCompanions:    filter.IncludeCompanions,
		UploadedByUserID:     filter.UploadedByUserID,
		Q:                    filter.Q,
		Tag:                  filter.Tag,
		Location:             filter.Location,
		Person:               filter.Person,
		CapturedFrom:         filter.CapturedFrom,
		CapturedTo:           filter.CapturedTo,
		AddedFrom:            filter.AddedFrom,
		AddedTo:              filter.AddedTo,
		MinRating:            filter.MinRating,
		Label:                filter.Label,
		Undescribed:          filter.Undescribed,
		HasMetadataConflicts: filter.HasMetadataConflicts,
		EditedNotExported:    filter.EditedNotExported, EditOutdated: filter.EditOutdated,
		Final:        filter.Final,
		Pick:         filter.Pick,
		Origin:       filter.Origin,
		Device:       filter.Device,
		Published:    filter.Published,
		MinQuality:   filter.MinQuality,
		HDR:          filter.HDR,
		ColorProfile: filter.ColorProfile,
		Orientation:  filter.Orientation,
		FPS:          filter.FPS,
		Smart:        filter.Smart,
	}
	// ListAssetsInput carries the altitude bounds as query strings; format them
	// the way the MCP backend does so a bulk filter reads them identically.
	if filter.MinAltitude != nil {
		listIn.MinAltitude = strconv.FormatFloat(*filter.MinAltitude, 'f', -1, 64)
	}
	if filter.MaxAltitude != nil {
		listIn.MaxAltitude = strconv.FormatFloat(*filter.MaxAltitude, 'f', -1, 64)
	}
	// The list's own resolution: collection membership (visibility checked
	// here, before any write), transcript and on-screen text hits for q, and
	// the smart ranking. Stacking stays off: a bulk edit covers folded
	// versions too.
	listIn.Stack = false
	listIn.Collection = filter.Collection
	listIn.CollectionPreview = filter.CollectionPreview
	f, smartBy, err := s.prepareAssetSearch(ctx, &listIn)
	if err != nil {
		return nil, "", false, 0, err
	}
	f.stack = false

	var ids []int64
	if strings.TrimSpace(filter.Smart) != "" {
		// The matches are the ranked assets; a collection's hand-picked
		// assets are listed whatever they score (or whether they are
		// indexed), so those the filters let through join them.
		ids = make([]int64, 0, len(smartBy))
		for id := range smartBy {
			ids = append(ids, id)
		}
		if f.collection.Valid {
			all, err := s.listAssetIDs(ctx, f)
			if err != nil {
				return nil, "", false, 0, err
			}
			picked, err := s.db.Reader.ListSavedSearchIncludedIDs(ctx, f.collection.Int64)
			if err != nil {
				return nil, "", false, 0, huma.Error500InternalServerError("list included assets", err)
			}
			_, included := splitIDs(all, picked)
			for _, id := range included {
				if _, ok := smartBy[id]; !ok {
					ids = append(ids, id)
				}
			}
		}
	} else {
		ids, err = s.listAssetIDs(ctx, f)
		if err != nil {
			return nil, "", false, 0, err
		}
	}
	slices.Sort(ids)
	batch, hasMore, nextAfterID := paginateSortedIDs(ids, afterID, batchLimit)
	return batch, "filter", hasMore, nextAfterID, nil
}

func applyBulkFieldTx(ctx context.Context, q *sqlcgen.Queries, nodeID int64, field, value string, userID int64) error {
	if value == "" {
		n, err := q.DeleteUserAssetField(ctx, sqlcgen.DeleteUserAssetFieldParams{NodeID: nodeID, Field: field})
		if err != nil || n == 0 {
			return err
		}
		return dirty.MarkTx(ctx, q, nodeID)
	}
	rows, err := q.ListAssetFields(ctx, nodeID)
	if err != nil {
		return err
	}
	if _, err := q.UpsertUserAssetField(ctx, sqlcgen.UpsertUserAssetFieldParams{
		NodeID: nodeID, Field: field, Value: value,
		UserID: sql.NullInt64{Int64: userID, Valid: true},
	}); err != nil {
		return err
	}
	same := slices.ContainsFunc(rows, func(r sqlcgen.AssetField) bool {
		return r.Field == field && r.Source == fields.SourceUser && r.Value == value
	})
	if same {
		return nil
	}
	return dirty.MarkTx(ctx, q, nodeID)
}

func inheritErrorMessage(err error) string {
	switch {
	case errors.Is(err, pipeline.ErrNodeNotFound):
		return "asset not found"
	case errors.Is(err, pipeline.ErrIsProjectFile):
		return "cannot inherit metadata into a project file"
	case errors.Is(err, pipeline.ErrIsCompanionFile):
		return "cannot inherit metadata into a camera companion file"
	case errors.Is(err, pipeline.ErrChildMissing):
		return "asset is MISSING: its file is not on disk"
	case errors.Is(err, pipeline.ErrChildTrashed):
		return "asset is TRASHED: restore it before inheriting metadata"
	case errors.Is(err, pipeline.ErrChildFileNotFound):
		return "asset's file is not on disk at its recorded path"
	case errors.Is(err, pipeline.ErrChildFileUnreadable):
		return "asset's file cannot be opened at its recorded path"
	case errors.Is(err, pipeline.ErrIneligibleParent):
		return "cannot inherit from a Tier-3-resolved or non-ancestry parent edge"
	case errors.Is(err, pipeline.ErrNoParent):
		return "asset has no resolved parent edge to inherit from"
	case errors.Is(err, probe.ErrToolUnavailable):
		return "exiftool not available"
	}
	var roErr *storage.ErrReadOnlyTier
	if errors.As(err, &roErr) {
		return "cannot inherit metadata into a read-only location (tier " + roErr.Tier + ")"
	}
	var unkErr *storage.ErrUnknownLocation
	if errors.As(err, &unkErr) {
		return unkErr.Error()
	}
	var parentErr *pipeline.ErrParentUnavailable
	if errors.As(err, &parentErr) {
		return "parent asset is " + parentErr.State + ", not a usable identity source"
	}
	return err.Error()
}

func (s *Server) willAutoInherit() bool {
	if cfg := s.cfg(); cfg != nil && !cfg.Metadata.AutoInherit {
		return false
	}
	return s.prober != nil && s.prober.HasExiftool()
}

func (s *Server) bulkInheritBudget() time.Duration {
	if s.bulkInheritTimeBudget > 0 {
		return s.bulkInheritTimeBudget
	}
	return maxBulkInheritDuration
}

func (s *Server) bulkInheritClock() time.Time {
	if s.bulkInheritNow != nil {
		return s.bulkInheritNow()
	}
	return clock.Real()
}

// handleBulkAssets applies metadata operations as the user source across a
// bounded batch of explicit nodeIds (at most 5000 total) or a list filter,
// in writer transactions of at most 200 nodes each, followed by one actor
// audit entry and one SSE broadcast. When more targets remain beyond the
// request batch, hasMore and nextAfterId allow the caller to continue.
func (s *Server) handleBulkAssets(ctx context.Context, in *BulkAssetsInput) (*BulkAssetsOutput, error) {
	actor, err := s.enrichmentActor(ctx)
	if err != nil {
		return nil, err
	}
	if actor.Source != fields.SourceUser {
		return nil, huma.Error403Forbidden("assistants may not perform bulk asset edits")
	}

	ops, err := normalizeBulkOps(in.Body.Operations)
	if err != nil {
		return nil, err
	}

	reqStart := s.bulkInheritClock()
	needsInheritBudget := ops.inheritMetadata || (ops.location != nil && s.willAutoInherit())
	inheritBudget := s.bulkInheritBudget()
	batchLimit := maxBulkFilterBatch
	if needsInheritBudget {
		batchLimit = maxBulkInheritBatch
	}

	targetIDs, mode, hasMore, nextAfterID, err := s.resolveBulkTargets(ctx, in.Body.NodeIDs, in.Body.Filter, in.Body.AfterID, batchLimit)
	if err != nil {
		return nil, err
	}

	var errs []BulkAssetError
	var inheritTargets []int64
	committedNodes := 0
	var stoppedAtID int64

	writeBulkAudit := func(partial bool, appliedTotal int) error {
		auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), bulkAuditTimeout)
		defer cancel()
		details := map[string]any{
			"mode":       mode,
			"total":      appliedTotal,
			"succeeded":  appliedTotal - len(errs),
			"failed":     len(errs),
			"operations": ops.auditSummary(),
		}
		if in.Body.AfterID > 0 {
			details["afterId"] = in.Body.AfterID
		}
		if partial {
			details["partial"] = true
		}
		return s.writeEnrichmentAudit(auditCtx, audit.EventAssetsBulkEdited, 0, details)
	}
	// The abort paths already return an error of their own, so a lost audit
	// row for the committed changes can only be logged.
	auditPartial := func(appliedTotal int) {
		if err := writeBulkAudit(true, appliedTotal); err != nil && s.log != nil {
			s.log.Error("bulk edit: audit row for committed changes lost", "event", audit.EventAssetsBulkEdited,
				"total", appliedTotal, "err", sanitizeForLog(err.Error()))
		}
	}

	if ops.hasDBWrites() {
		for start := 0; start < len(targetIDs); start += bulkTxBatchSize {
			if ctx.Err() != nil {
				if committedNodes > 0 {
					auditPartial(committedNodes)
				}
				return nil, huma.Error500InternalServerError("bulk edit assets", ctx.Err())
			}

			end := min(start+bulkTxBatchSize, len(targetIDs))
			chunk := targetIDs[start:end]

			var chunkErrs []BulkAssetError
			var chunkInherit []int64
			var locTouched []int64
			err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
				var tagTouched []int64
				for _, id := range chunk {
					node, err := q.GetMediaNodeByID(ctx, id)
					if errors.Is(err, sql.ErrNoRows) || (err == nil && node.LifecycleState == "ARCHIVED") {
						chunkErrs = append(chunkErrs, BulkAssetError{NodeID: id, Error: "asset not found"})
						continue
					}
					if err != nil {
						return err
					}

					for _, tag := range ops.addTags {
						var row sqlcgen.AssetTag
						var action string
						wrote, err := s.addAssetTagTx(ctx, q, id, tag, actor, &row, &action)
						if err != nil {
							return err
						}
						if wrote {
							tagTouched = append(tagTouched, id)
						}
					}

					for _, tag := range ops.removeTags {
						n, err := q.DeleteAssetTag(ctx, sqlcgen.DeleteAssetTagParams{NodeID: id, Tag: tag})
						if err != nil {
							return err
						}
						if n > 0 {
							tagTouched = append(tagTouched, id)
							if err := dirty.MarkTx(ctx, q, id); err != nil {
								return err
							}
							if err := q.HideAssetTag(ctx, sqlcgen.HideAssetTagParams{NodeID: id, Tag: tag}); err != nil {
								return err
							}
						}
					}

					if ops.rating != nil {
						if err := applyBulkFieldTx(ctx, q, id, fields.Rating, *ops.rating, actor.UserID); err != nil {
							return err
						}
					}
					if ops.pick != nil {
						if err := applyBulkFieldTx(ctx, q, id, fields.Pick, *ops.pick, actor.UserID); err != nil {
							return err
						}
					}
					if ops.label != nil {
						if err := applyBulkFieldTx(ctx, q, id, fields.Label, *ops.label, actor.UserID); err != nil {
							return err
						}
					}
					if ops.caption != nil {
						if err := applyBulkFieldTx(ctx, q, id, fields.Caption, *ops.caption, actor.UserID); err != nil {
							return err
						}
					}
					if ops.title != nil {
						if err := applyBulkFieldTx(ctx, q, id, fields.Title, *ops.title, actor.UserID); err != nil {
							return err
						}
					}
					if ops.creator != nil {
						if err := applyBulkFieldTx(ctx, q, id, fields.Creator, *ops.creator, actor.UserID); err != nil {
							return err
						}
					}
					if ops.copyright != nil {
						if err := applyBulkFieldTx(ctx, q, id, fields.Copyright, *ops.copyright, actor.UserID); err != nil {
							return err
						}
					}
					if ops.location != nil {
						if err := geotag.SetUserLocationTx(ctx, q, id, ops.location.Lat, ops.location.Lon, actor.UserID); err != nil {
							return err
						}
						locTouched = append(locTouched, id)
					}
					if ops.inheritMetadata {
						chunkInherit = append(chunkInherit, id)
					}
				}
				if len(tagTouched) > 0 {
					slices.Sort(tagTouched)
					if _, err := tags.RefreshTx(ctx, q, slices.Compact(tagTouched)); err != nil {
						return err
					}
				}
				return nil
			})
			if err != nil {
				if committedNodes > 0 {
					auditPartial(committedNodes)
				}
				return nil, huma.Error500InternalServerError("bulk edit assets", err)
			}
			committedNodes += len(chunk)
			if len(ops.addTags)+len(ops.removeTags) > 0 || ops.rating != nil || ops.label != nil || ops.caption != nil || ops.hasTextFields() {
				s.markSidecars(chunk...)
			}
			errs = append(errs, chunkErrs...)
			inheritTargets = append(inheritTargets, chunkInherit...)

			if !ops.inheritMetadata {
				for i, id := range locTouched {
					if ctx.Err() != nil {
						if committedNodes > 0 {
							auditPartial(committedNodes)
						}
						return nil, huma.Error500InternalServerError("bulk edit assets", ctx.Err())
					}
					if needsInheritBudget && i > 0 && s.bulkInheritClock().Sub(reqStart) >= inheritBudget {
						stoppedAtID = locTouched[i-1]
						break
					}
					s.autoInherit(ctx, id)
				}
			}
		}
	} else if ops.inheritMetadata {
		inheritTargets = targetIDs
	}

	if ops.inheritMetadata {
		inheritAttempted := 0
		// stoppedAtID is 0 on entry because the autoInherit loop above only runs when !ops.inheritMetadata.
		for i, id := range inheritTargets {
			if ctx.Err() != nil {
				appliedTotal := committedNodes
				if !ops.hasDBWrites() {
					appliedTotal = inheritAttempted
				}
				if appliedTotal > 0 {
					auditPartial(appliedTotal)
				}
				return nil, huma.Error500InternalServerError("bulk edit assets", ctx.Err())
			}
			if i > 0 && s.bulkInheritClock().Sub(reqStart) >= inheritBudget {
				if stoppedAtID == 0 || inheritTargets[i-1] < stoppedAtID {
					stoppedAtID = inheritTargets[i-1]
				}
				break
			}
			if _, err := pipeline.InheritMetadata(ctx, s.inheritDeps(), id); err != nil {
				errs = append(errs, BulkAssetError{NodeID: id, Error: inheritErrorMessage(err)})
			}
			inheritAttempted++
		}
	}

	if stoppedAtID > 0 {
		hasMore = true
		nextAfterID = stoppedAtID
		processed := 0
		for _, id := range targetIDs {
			if id <= stoppedAtID {
				processed++
			}
		}
		targetIDs = targetIDs[:processed]
		filteredErrs := errs[:0]
		for _, e := range errs {
			if e.NodeID <= stoppedAtID {
				filteredErrs = append(filteredErrs, e)
			}
		}
		errs = filteredErrs
	}

	if errs == nil {
		errs = []BulkAssetError{}
	}
	total := len(targetIDs)
	failed := len(errs)
	succeeded := total - failed

	if err := writeBulkAudit(false, total); err != nil {
		return nil, err
	}

	out := &BulkAssetsOutput{}
	out.Body.Total = total
	out.Body.Succeeded = succeeded
	out.Body.Failed = failed
	out.Body.Errors = errs
	out.Body.HasMore = hasMore
	out.Body.NextAfterID = nextAfterID
	return out, nil
}
