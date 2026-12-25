package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/publish/dirty"

	"github.com/danielgtaylor/huma/v2"

	auditPkg "github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

// --- /api/v1/assets/{id} ---

type AssetPathInput struct {
	ID int64 `path:"id"`
}

type duplicateCopyDTO struct {
	StorageLocation string `json:"storageLocation"`
	Path            string `json:"path"`
	LastSeen        int64  `json:"lastSeen"`
}

// AssetDTO is embedded under an exported name so Huma includes its fields.
type AssetDTO = assetDTO

type metadataConflictDTO struct {
	Key      string `json:"key"`
	Embedded string `json:"embedded"`
	Sidecar  string `json:"sidecar"`
}

// catalogEditDTO is one desktop photo catalog's edit state of an asset
// (catalog_annotations.edited_at, edit_tools_json).
type catalogEditDTO struct {
	// App is the catalog application's key, e.g. "luminar-neo".
	App string `json:"app"`
	// EditedAt is when the catalog last saw the edit, in unix seconds.
	EditedAt int64 `json:"editedAt"`
	// Tools are the raw tool names the catalog recorded; the SPA makes them readable.
	Tools []string `json:"tools"`
}

type GetAssetOutput struct {
	Body struct {
		AssetDTO
		// CatalogEdits has one entry per catalog that marks the asset as edited.
		CatalogEdits      []catalogEditDTO      `json:"catalogEdits"`
		CaptureTz         string                `json:"captureTz,omitempty"`
		CaptureTzSource   string                `json:"captureTzSource,omitempty"`
		ColorProfile      string                `json:"colorProfile,omitempty"`
		DuplicateCopies   []duplicateCopyDTO    `json:"duplicateCopies"`
		MetadataConflicts []metadataConflictDTO `json:"metadataConflicts"`
		// LocationSuggestion is the pending, unconfirmed place of an asset
		// with no location; omitted otherwise.
		LocationSuggestion *locationSuggestionHintDTO `json:"locationSuggestion,omitempty"`
	}
}

func (s *Server) handleGetAsset(ctx context.Context, in *AssetPathInput) (*GetAssetOutput, error) {
	out := &GetAssetOutput{}
	var camera string
	err := s.db.ReadTx(ctx, func(q *sqlcgen.Queries) error {
		node, err := q.GetMediaNodeByID(ctx, in.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return huma.Error404NotFound("asset not found")
		}
		if err != nil {
			return huma.Error500InternalServerError("get asset", err)
		}
		copies, err := q.ListAssetDuplicateCopies(ctx, node.ID)
		if err != nil {
			return huma.Error500InternalServerError("list duplicate copies", err)
		}
		conflicts, err := q.ListNodeMetadataConflicts(ctx, node.ID)
		if err != nil {
			return huma.Error500InternalServerError("list metadata conflicts", err)
		}
		out.Body.MetadataConflicts = make([]metadataConflictDTO, 0, len(conflicts))
		for _, conflict := range conflicts {
			out.Body.MetadataConflicts = append(out.Body.MetadataConflicts, metadataConflictDTO{
				Key:      strings.TrimPrefix(conflict.Key, probe.ConflictMetadataPrefix),
				Embedded: conflict.EmbeddedValue,
				Sidecar:  conflict.SidecarValue,
			})
		}
		out.Body.AssetDTO = s.assetDTOFor(node)
		edits, err := q.ListCatalogEditsForNode(ctx, node.ID)
		if err != nil {
			return huma.Error500InternalServerError("list catalog edits", err)
		}
		out.Body.CatalogEdits = make([]catalogEditDTO, 0, len(edits))
		for _, e := range edits {
			tools := []string{}
			if e.EditToolsJson.Valid {
				// The column's CHECK guarantees valid JSON; a non-array is shown as no tools.
				_ = json.Unmarshal([]byte(e.EditToolsJson.String), &tools)
			}
			if tools == nil {
				tools = []string{}
			}
			out.Body.CatalogEdits = append(out.Body.CatalogEdits, catalogEditDTO{App: e.App, EditedAt: e.EditedAt.Int64, Tools: tools})
		}
		for _, field := range []struct {
			key   string
			value *string
		}{
			{probe.CaptureTimeSourceMetadataKey, &out.Body.CaptureTimeSource},
			{pipeline.CaptureTZMetadataKey, &out.Body.CaptureTz},
			{pipeline.CaptureTZSourceMetadataKey, &out.Body.CaptureTzSource},
			{probe.ColorProfileMetadataKey, &out.Body.ColorProfile},
		} {
			value, err := q.GetNodeMetadataValue(ctx, sqlcgen.GetNodeMetadataValueParams{
				NodeID: node.ID, Source: "internal", Key: field.key,
			})
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return huma.Error500InternalServerError("get capture time metadata", err)
			}
			*field.value = value
		}
		camera = node.CameraModel.String
		hint, err := pendingLocationSuggestion(ctx, q, node.ID)
		if err != nil {
			return huma.Error500InternalServerError("get location suggestion", err)
		}
		out.Body.LocationSuggestion = hint
		published := []assetDTO{out.Body.AssetDTO}
		if err := fillPublishStates(ctx, q, published); err != nil {
			return huma.Error500InternalServerError("get publish state", err)
		}
		out.Body.PublishState = published[0].PublishState
		scores, err := qualityScores(ctx, q, []int64{node.ID})
		if err != nil {
			return huma.Error500InternalServerError("get quality score", err)
		}
		if v, ok := scores[node.ID]; ok {
			out.Body.QualityScore = &v
		}
		orphans, err := orphanedCompanionIDs(ctx, q, []int64{node.ID})
		if err != nil {
			return huma.Error500InternalServerError("check orphaned companion", err)
		}
		out.Body.OrphanedCompanion = orphans[node.ID]
		if err := fillFrameSets(ctx, q, &out.Body.AssetDTO); err != nil {
			return huma.Error500InternalServerError("get frame set", err)
		}
		if node.LifecycleState == "TRASHED" {
			purged, err := q.IsNodePurged(ctx, node.ID)
			if err != nil {
				return huma.Error500InternalServerError("check purge record", err)
			}
			out.Body.Purged = purged
		}
		out.Body.DuplicateCopies = make([]duplicateCopyDTO, 0, len(copies))
		for _, copy := range copies {
			out.Body.DuplicateCopies = append(out.Body.DuplicateCopies, duplicateCopyDTO{
				StorageLocation: copy.StorageLocation, Path: copy.FilePath, LastSeen: copy.LastSeenUnix,
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// File stats, so outside the read transaction.
	out.Body.DisplayLut = s.displayLutFor(out.Body.ColorProfile, camera)
	return out, nil
}

type DeleteAssetOutput struct {
	Body struct {
		OK bool `json:"ok"`
	}
}

// handleDeleteAsset trashes the asset's master file and its linked Tier-2
// exports (keepExports=false; reviewed FINAL_EXPORT/immich_export edges
// only, never a frame set's camera-rendered result unless created with
// resolver "manual", see pipeline.TrashAssetQueueRemovals): the bytes
// are moved to <root>/.trash/<rel> and the row's lifecycle_state becomes
// TRASHED. Media node rows are never removed from SQLite (Invariant 1: No
// CASCADE, rows are never deleted) -- the row remains, restorable via
// POST /api/v1/assets/{id}/restore for 30 days.
func (s *Server) handleDeleteAsset(ctx context.Context, in *AssetPathInput) (*DeleteAssetOutput, error) {
	return s.doTrashAsset(ctx, in.ID, false, nil)
}

// TrashAssetInput is POST /api/v1/assets/{id}/trash's body.
type TrashAssetInput struct {
	ID   int64 `path:"id"`
	Body struct {
		// KeepExports=false (default) trashes both master and linked Tier-2
		// export files (destructive). KeepExports=true moves only the master
		// to .trash/, leaving Tier-2 exports live on disk -- the cloud
		// gallery stays intact ("Free Up Space" semantics).
		KeepExports bool `json:"keepExports"`
		// RemoveFromDevices=true queues a removal on every paired device
		// that holds a copy of each node this call trashes; false queues
		// none. Omitted: the trash.removeFromDevicesDefault setting decides.
		RemoveFromDevices *bool `json:"removeFromDevices,omitempty"`
	}
}

type TrashAssetOutput struct {
	Body struct {
		OK bool `json:"ok"`
	}
}

// handleTrashAsset is the explicit trash endpoint with keepExports control.
// DELETE /api/v1/assets/{id} is the shorthand for {keepExports: false}.
func (s *Server) handleTrashAsset(ctx context.Context, in *TrashAssetInput) (*TrashAssetOutput, error) {
	out, err := s.doTrashAsset(ctx, in.ID, in.Body.KeepExports, in.Body.RemoveFromDevices)
	if err != nil {
		return nil, err
	}
	return &TrashAssetOutput{Body: out.Body}, nil
}

// removeFromDevices nil means "not said": the trash.removeFromDevicesDefault
// setting decides.
func (s *Server) doTrashAsset(ctx context.Context, assetID int64, keepExports bool, removeFromDevices *bool) (*DeleteAssetOutput, error) {
	// Pre-flight load: needed only to (a) translate ErrNoRows into 404 before
	// opening a tx, and (b) populate the audit-event details with file
	// metadata. Idempotency for already-TRASHED nodes is handled inside
	// pipeline.TrashAssetQueueRemovals (the tx returns the existing row unchanged).
	prior, err := s.db.Reader.GetMediaNodeByID(ctx, assetID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("asset not found")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("get asset", err)
	}

	removeDefault := false
	if cfg := s.cfg(); cfg != nil {
		removeDefault = cfg.Trash.RemoveFromDevicesDefault
	}
	removeFromDevicesNow := removeDefault
	if removeFromDevices != nil {
		removeFromDevicesNow = *removeFromDevices
	}
	// The removals are queued inside the trash's own writer transaction.
	trashed, trashErr := pipeline.TrashAssetQueueRemovals(ctx, s.db, s.guard, s.log, assetID, keepExports, removeFromDevicesNow)
	if trashErr != nil {
		if errors.Is(trashErr, pipeline.ErrAssetNotTrashed) {
			return nil, huma.Error409Conflict(trashErr.Error())
		}
		return nil, huma.Error500InternalServerError("trash asset", trashErr)
	}

	// Skip the audit on a no-op idempotent re-trash so we don't flood the
	// actor_audit log with one row per repeat click.
	if trashed.LifecycleState == "TRASHED" && prior.LifecycleState != "TRASHED" && s.audit != nil {
		details := map[string]any{
			"assetId":           assetID,
			"filePath":          prior.FilePath,
			"fileName":          prior.FileName,
			"keepExports":       keepExports,
			"removeFromDevices": removeFromDevicesNow,
		}
		// Read after the trash, so the list is what its cascade recorded.
		if frameIDs, err := s.frameSetIDs(ctx, assetID); err != nil {
			s.log.Warn("failed to list trashed frames for audit", "assetID", assetID, "error", err)
		} else if len(frameIDs) > 0 {
			details["frameAssetIds"] = frameIDs
		}
		if err := s.audit.WriteActorAudit(ctx, principalFromCtx(ctx), auditPkg.EventAssetTrashed, "asset", strconv.FormatInt(assetID, 10), details); err != nil {
			s.log.Warn("failed to write actor audit for asset trash", "error", err)
		}
	}

	if s.hub != nil {
		s.hub.Broadcast()
	}

	out := &DeleteAssetOutput{}
	out.Body.OK = true
	return out, nil
}

type RestoreAssetOutput struct {
	Body struct {
		OK bool `json:"ok"`
	}
}

// handleRestoreAsset transitions an ARCHIVED or TRASHED media node back to
// ACTIVE. If another live node currently occupies the file path, returns 409
// Conflict. For TRASHED nodes, the file is moved back from <root>/.trash/<rel>
// to its original path by pipeline.RestoreTrashedAsset, along with the exports
// that node's own trash cascaded (never exports trashed on their own).
func (s *Server) handleRestoreAsset(ctx context.Context, in *AssetPathInput) (*RestoreAssetOutput, error) {
	node, err := s.db.Reader.GetMediaNodeByID(ctx, in.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("asset not found")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("get asset", err)
	}

	if node.LifecycleState != "ARCHIVED" && node.LifecycleState != "TRASHED" && node.LifecycleState != "ACTIVE" {
		return nil, huma.Error409Conflict(fmt.Sprintf("cannot restore asset: asset lifecycle state is %s (expected ARCHIVED or TRASHED)", node.LifecycleState))
	}

	switch node.LifecycleState {
	case "TRASHED":
		frameIDs, err := s.frameSetIDs(ctx, node.ID)
		if err != nil {
			return nil, huma.Error500InternalServerError("list frames", err)
		}
		if _, restoreErr := pipeline.RestoreTrashedAsset(ctx, s.db, s.guard, s.log, in.ID); restoreErr != nil {
			switch {
			case errors.Is(restoreErr, pipeline.ErrAssetNotTrashed):
				return nil, huma.Error409Conflict(restoreErr.Error())
			case errors.Is(restoreErr, pipeline.ErrAssetHasSuperseded):
				return nil, huma.Error409Conflict(restoreErr.Error())
			case errors.Is(restoreErr, pipeline.ErrAssetPurged):
				return nil, huma.Error409Conflict(restoreErr.Error())
			case errors.Is(restoreErr, pipeline.ErrAssetTrashFileMissing):
				return nil, huma.Error409Conflict(restoreErr.Error())
			case errors.Is(restoreErr, pipeline.ErrAssetPathCollision):
				return nil, huma.Error409Conflict(restoreErr.Error())
			case errors.Is(restoreErr, pipeline.ErrAssetAlreadyExists):
				return nil, huma.Error409Conflict(restoreErr.Error())
			default:
				return nil, huma.Error500InternalServerError("restore trashed asset", restoreErr)
			}
		}
		writeAssetRestoredAudit(s, ctx, node, frameIDs)
		if s.hub != nil {
			s.hub.Broadcast()
		}

	case "ARCHIVED":
		if node.SupersededBy.Valid && node.SupersededBy.Int64 != 0 {
			return nil, huma.Error409Conflict(fmt.Sprintf("cannot restore asset: asset has been superseded by asset ID %d", node.SupersededBy.Int64))
		}

		isCopy, err := s.db.Reader.IsPublishedCopyNode(ctx, sql.NullInt64{Int64: node.ID, Valid: true})
		if err != nil {
			return nil, huma.Error500InternalServerError("check published copy", err)
		}
		if isCopy != 0 {
			return nil, huma.Error409Conflict("cannot restore a published copy: publish its source instead")
		}

		if s.guard != nil {
			exists, err := s.guard.Exists(node.FilePath)
			if err != nil {
				return nil, huma.Error500InternalServerError("check file on disk", err)
			}
			if !exists {
				return nil, huma.Error409Conflict(fmt.Sprintf("cannot restore asset: file %s does not exist on disk", node.FilePath))
			}
		}

		if err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			live, err := q.GetLiveNodeByPath(ctx, node.FilePath)
			if err == nil && live.ID != node.ID {
				return huma.Error409Conflict(fmt.Sprintf("cannot restore asset: another live asset (ID %d) already occupies %s", live.ID, node.FilePath))
			} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return huma.Error500InternalServerError("check live node by path", err)
			}
			if err := q.UnarchiveMediaNode(ctx, in.ID); err != nil {
				return err
			}
			return dirty.MarkTx(ctx, q, in.ID)
		}); err != nil {
			var hErr huma.StatusError
			if errors.As(err, &hErr) {
				return nil, hErr
			}
			if strings.Contains(err.Error(), "UNIQUE constraint failed") {
				return nil, huma.Error409Conflict(fmt.Sprintf("cannot restore asset: another live asset already occupies %s", node.FilePath))
			}
			return nil, huma.Error500InternalServerError("restore asset", err)
		}

		writeAssetRestoredAudit(s, ctx, node, nil)
		if s.hub != nil {
			s.hub.Broadcast()
		}
	}

	out := &RestoreAssetOutput{}
	out.Body.OK = true
	return out, nil
}

func writeAssetRestoredAudit(s *Server, ctx context.Context, node sqlcgen.MediaNode, frameIDs []int64) {
	if s.audit == nil {
		return
	}
	details := map[string]any{
		"assetId":  node.ID,
		"filePath": node.FilePath,
		"fileName": node.FileName,
	}
	if len(frameIDs) > 0 {
		details["frameAssetIds"] = frameIDs
	}
	if err := s.audit.WriteActorAudit(ctx, principalFromCtx(ctx), auditPkg.EventAssetRestored, "asset", strconv.FormatInt(node.ID, 10), details); err != nil {
		s.log.Warn("failed to write actor audit for asset restore", "error", err)
	}
}

type nodeMetadatumDTO struct {
	NodeID int64  `json:"nodeId"`
	Source string `json:"source"`
	Key    string `json:"key"`
	Value  string `json:"value"`
}

type GetAssetMetadataOutput struct {
	Body struct {
		Metadata []nodeMetadatumDTO `json:"metadata"`
	}
}

func (s *Server) handleGetAssetMetadata(ctx context.Context, in *AssetPathInput) (*GetAssetMetadataOutput, error) {
	_, err := s.db.Reader.GetMediaNodeByID(ctx, in.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("asset not found")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("get asset", err)
	}

	rows, err := s.db.Reader.ListNodeMetadata(ctx, in.ID)
	if err != nil {
		return nil, huma.Error500InternalServerError("list node metadata", err)
	}

	out := &GetAssetMetadataOutput{}
	out.Body.Metadata = make([]nodeMetadatumDTO, len(rows))
	for i, r := range rows {
		out.Body.Metadata[i] = nodeMetadatumDTO{
			NodeID: r.NodeID,
			Source: r.Source,
			Key:    r.Key,
			Value:  r.Value,
		}
	}
	return out, nil
}

// --- /api/v1/assets/{id}/graph ---

type edgeDTO struct {
	ID               int64   `json:"id"`
	SourceNodeID     int64   `json:"sourceNodeId"`
	TargetNodeID     int64   `json:"targetNodeId"`
	RelationshipType string  `json:"relationshipType"`
	Confidence       float64 `json:"confidence"`
	ReviewState      string  `json:"reviewState"`
	Resolver         string  `json:"resolver"`
	// ReviewSource is human, assistant, or empty when a resolver wrote the
	// edge or the decision was reset.
	ReviewSource string `json:"reviewSource,omitempty"`
}

func toEdgeDTO(e sqlcgen.MediaEdge) edgeDTO {
	return edgeDTO{
		ID: e.ID, SourceNodeID: e.SourceNodeID, TargetNodeID: e.TargetNodeID,
		RelationshipType: e.RelationshipType, Confidence: e.Confidence,
		ReviewState: e.ReviewState, Resolver: e.Resolver,
		ReviewSource: reviewSourceString(e.ReviewSource),
	}
}

type AssetGraphOutput struct {
	Body struct {
		// One hop only in increment 1: direct parents (edges where this
		// node is the target) and direct children (edges where it's the
		// source). Deeper bounded traversal is a follow-up -- the SPA's
		// graph canvas can walk further by re-querying per node it renders.
		Parents  []edgeDTO `json:"parents"`
		Children []edgeDTO `json:"children"`
	}
}

func (s *Server) handleAssetGraph(ctx context.Context, in *AssetPathInput) (*AssetGraphOutput, error) {
	parents, err := s.db.Reader.ListEdgesByTarget(ctx, in.ID)
	if err != nil {
		return nil, huma.Error500InternalServerError("list parent edges", err)
	}
	children, err := s.db.Reader.ListEdgesBySource(ctx, in.ID)
	if err != nil {
		return nil, huma.Error500InternalServerError("list child edges", err)
	}
	out := &AssetGraphOutput{}
	out.Body.Parents = make([]edgeDTO, len(parents))
	for i, e := range parents {
		out.Body.Parents[i] = toEdgeDTO(e)
	}
	out.Body.Children = make([]edgeDTO, 0, len(children))
	for _, e := range children {
		if e.RelationshipType == "FRAME_OF" {
			continue
		}
		out.Body.Children = append(out.Body.Children, toEdgeDTO(e))
	}
	return out, nil
}

// --- /api/v1/assets/{id}/lineage ---

// Deprecated: handleAssetGraph returns direct parents/children only (one hop).
// Use /api/v1/assets/{id}/lineage for bounded multi-hop lineage traversal.

type AssetLineageInput struct {
	ID    int64 `path:"id" doc:"Asset node ID"`
	Depth int   `query:"depth" default:"2" minimum:"1" maximum:"5" doc:"Lineage traversal depth (1-5)"`
}

type AssetLineageOutput struct {
	Body struct {
		RootID int64      `json:"rootId"`
		Nodes  []assetDTO `json:"nodes"`
		Edges  []edgeDTO  `json:"edges"`
	}
}

func (s *Server) handleAssetLineage(ctx context.Context, in *AssetLineageInput) (*AssetLineageOutput, error) {
	node, err := s.db.Reader.GetMediaNodeByID(ctx, in.ID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, huma.Error404NotFound("asset not found")
		}
		return nil, huma.Error500InternalServerError("get root asset", err)
	}
	if node.LifecycleState == "ARCHIVED" {
		return nil, huma.Error404NotFound("asset not found")
	}

	depth := in.Depth
	if depth < 1 {
		depth = 2
	} else if depth > 5 {
		depth = 5
	}

	nodeIDs := make(map[int64]bool)
	nodeIDs[in.ID] = true

	currentLevel := []int64{in.ID}

	for d := 0; d < depth; d++ {
		if len(currentLevel) == 0 {
			break
		}
		levelJSON, err := json.Marshal(currentLevel)
		if err != nil {
			return nil, huma.Error500InternalServerError("marshal level node ids", err)
		}
		levelStr := string(levelJSON)

		parents, err := s.db.Reader.ListEdgesByMultipleTargets(ctx, levelStr)
		if err != nil {
			return nil, huma.Error500InternalServerError("list parent edges", err)
		}
		children, err := s.db.Reader.ListEdgesByMultipleSources(ctx, levelStr)
		if err != nil {
			return nil, huma.Error500InternalServerError("list child edges", err)
		}

		var nextLevel []int64
		// REJECTED edges are already excluded by the batch queries
		// (AND review_state <> 'REJECTED'), matching ListEdgesForNodes
		// -- no Go-side filter needed.
		for _, p := range parents {
			if !nodeIDs[p.SourceNodeID] {
				nodeIDs[p.SourceNodeID] = true
				nextLevel = append(nextLevel, p.SourceNodeID)
			}
		}
		for _, c := range children {
			if c.RelationshipType == "FRAME_OF" {
				continue
			}
			if !nodeIDs[c.TargetNodeID] {
				nodeIDs[c.TargetNodeID] = true
				nextLevel = append(nextLevel, c.TargetNodeID)
			}
		}
		currentLevel = nextLevel
	}

	var idList []int64
	for id := range nodeIDs {
		idList = append(idList, id)
	}

	jsonBytes, err := json.Marshal(idList)
	if err != nil {
		return nil, huma.Error500InternalServerError("marshal node ids", err)
	}

	nodes, err := s.db.Reader.ListNodesByIDs(ctx, string(jsonBytes))
	if err != nil {
		return nil, huma.Error500InternalServerError("list lineage nodes", err)
	}

	lineageProfiles, err := internalMetadataByKey(ctx, s.db.Reader, idList, probe.ColorProfileMetadataKey)
	if err != nil {
		return nil, huma.Error500InternalServerError("list lineage color profiles", err)
	}
	validNodes := make(map[int64]bool, len(nodes))
	outNodes := make([]assetDTO, 0, len(nodes))
	for _, n := range nodes {
		if n.LifecycleState == "ARCHIVED" {
			continue
		}
		validNodes[n.ID] = true
		dto := s.assetDTOFor(n)
		dto.DisplayLut = s.displayLutFor(lineageProfiles[n.ID], n.CameraModel.String)
		outNodes = append(outNodes, dto)
	}
	if len(outNodes) > 0 {
		nodePtrs := make([]*assetDTO, len(outNodes))
		for i := range outNodes {
			nodePtrs[i] = &outNodes[i]
		}
		if err := fillFrameSets(ctx, s.db.Reader, nodePtrs...); err != nil {
			return nil, huma.Error500InternalServerError("fill frame sets", err)
		}
	}

	edges, err := s.db.Reader.ListEdgesForNodes(ctx, string(jsonBytes))
	if err != nil {
		return nil, huma.Error500InternalServerError("list lineage edges", err)
	}

	outEdges := make([]edgeDTO, 0, len(edges))
	for _, e := range edges {
		if !validNodes[e.SourceNodeID] || !validNodes[e.TargetNodeID] {
			continue
		}
		outEdges = append(outEdges, edgeDTO{
			ID:               e.ID,
			SourceNodeID:     e.SourceNodeID,
			TargetNodeID:     e.TargetNodeID,
			RelationshipType: e.RelationshipType,
			Confidence:       e.Confidence,
			ReviewState:      e.ReviewState,
			Resolver:         e.Resolver,
			ReviewSource:     reviewSourceString(e.ReviewSource),
		})
	}

	out := &AssetLineageOutput{}
	out.Body.RootID = in.ID
	out.Body.Nodes = outNodes
	out.Body.Edges = outEdges

	return out, nil
}
