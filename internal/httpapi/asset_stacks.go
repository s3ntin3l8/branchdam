package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
)

// Version stacks (docs/schema.md "Version stacks"): with stack= on, the
// list queries keep only the roots of the filtered set. What they fold is
// counted and listed here, within that same set.

// --- GET /api/v1/assets/{id}/stack ---

// AssetStackInput takes the asset list's filters; paging, sort, grouping and
// stack are ignored.
type AssetStackInput struct {
	ID int64 `path:"id"`
	ListAssetsInput
}

type AssetStackOutput struct {
	Body struct {
		Assets []assetDTO `json:"assets"`
	}
}

// handleAssetStack lists the versions of asset id that match the filters,
// in capture order.
func (s *Server) handleAssetStack(ctx context.Context, in *AssetStackInput) (*AssetStackOutput, error) {
	if _, err := s.db.Reader.GetMediaNodeByID(ctx, in.ID); errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("asset not found")
	} else if err != nil {
		return nil, huma.Error500InternalServerError("get asset", err)
	}
	f, smartBy, err := s.prepareAssetSearch(ctx, &in.ListAssetsInput)
	if err != nil {
		return nil, err
	}
	pairs, err := s.stackPairs(ctx, f, []int64{in.ID})
	if err != nil {
		return nil, huma.Error500InternalServerError("walk version stack", err)
	}
	ids := make([]int64, len(pairs))
	for i, p := range pairs {
		ids[i] = p.nodeID
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, huma.Error500InternalServerError("encode asset ids", err)
	}
	extensions, err := json.Marshal(mediatype.VideoExtensions())
	if err != nil {
		return nil, huma.Error500InternalServerError("encode preview extensions", err)
	}
	found, err := s.db.Reader.ListStackNodes(ctx, sqlcgen.ListStackNodesParams{
		Ids: string(raw), PreviewExtensions: string(extensions),
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("list version stack", err)
	}
	rows := make([]sqlcgen.MediaNode, len(found))
	columns := make(map[int64]pageColumns, len(found))
	for i, r := range found {
		rows[i] = r.MediaNode
		columns[r.MediaNode.ID] = pageColumns{display: r.DisplayMetadata, previewNodeID: r.PreviewNodeID}
	}
	out := &AssetStackOutput{}
	out.Body.Assets, err = s.assetListDTOs(ctx, f, smartBy, in.Q, rows, columns)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// stackCounts is the number of versions under each of ids, within f's set.
// Ids without any are absent. ids must be roots of that set, as the rows of a
// stacked list are.
func (s *Server) stackCounts(ctx context.Context, f assetFilters, ids []int64) (map[int64]int64, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	// Most pages have no versions at all; skip evaluating the filters then.
	parents, err := s.db.Reader.ListVersionParentIDs(ctx, string(raw))
	if err != nil || len(parents) == 0 {
		return nil, err
	}
	pairs, err := s.stackPairs(ctx, f, parents)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]int64, len(parents))
	for _, p := range pairs {
		out[p.rootID]++
	}
	return out, nil
}

type stackPair struct{ rootID, nodeID int64 }

// stackPairs walks the version edges below roots, stepping only to nodes f's
// filters let through, in one query.
func (s *Server) stackPairs(ctx context.Context, f assetFilters, roots []int64) ([]stackPair, error) {
	raw, err := json.Marshal(roots)
	if err != nil {
		return nil, err
	}
	var out []stackPair
	if f.unfiltered() {
		// Checks only the nodes the walk reaches, not the whole library.
		rows, err := s.db.Reader.ListStackPairsUnfiltered(ctx, sqlcgen.ListStackPairsUnfilteredParams{
			Roots: string(raw), IncludeCompanions: f.includeCompanions,
		})
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			out = append(out, stackPair{rootID: r.RootID, nodeID: r.NodeID})
		}
		return out, nil
	}
	if !f.hasFilters() {
		rows, err := s.db.Reader.ListStackPairsSearch(ctx, sqlcgen.ListStackPairsSearchParams{
			Roots:     string(raw),
			NameQuery: f.nameQuery, FtsQuery: f.ftsQuery, Tag: f.tag, Location: f.location, Person: f.person, Smart: f.smart, Transcript: f.transcript, IncludeCompanions: f.includeCompanions,
			MediaExtensions: f.mediaExtensions, PhotoExtensions: f.photoExtensions, FrameKind: f.frameKind, MinDuration: f.meta.minDuration, MaxDuration: f.meta.maxDuration,
			Collection: f.collection, HandPickedOnly: f.handPickedOnly,
			CapturedFrom: f.meta.capturedFrom, CapturedTo: f.meta.capturedTo, AddedFrom: f.meta.addedFrom, AddedTo: f.meta.addedTo, MinRating: f.meta.minRating, Label: f.meta.label, Undescribed: f.meta.undescribed, HasMetadataConflicts: f.meta.hasMetadataConflicts, EditedNotExported: f.meta.editedNotExported, EditOutdated: f.meta.editOutdated, FinalOnly: f.meta.final, Pick: f.meta.pick, Origin: f.meta.origin, Device: f.meta.device, Published: f.meta.published, MinQuality: f.meta.minQuality, MinAltitude: f.meta.minAltitude, MaxAltitude: f.meta.maxAltitude, Hdr: f.meta.hdr, ColorProfiles: f.meta.colorProfiles, Orientation: f.meta.orientation, VideoExtensions: f.meta.videoExtensions, OrientationPhotoExtensions: f.meta.photoExtensions, Fps: f.meta.fps,
		})
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			out = append(out, stackPair{rootID: r.RootID, nodeID: r.NodeID})
		}
		return out, nil
	}
	rows, err := s.db.Reader.ListStackPairsFiltered(ctx, sqlcgen.ListStackPairsFilteredParams{
		Roots:     string(raw),
		NameQuery: f.nameQuery, FtsQuery: f.ftsQuery, Tag: f.tag, Location: f.location, Person: f.person, Smart: f.smart, Transcript: f.transcript, IncludeCompanions: f.includeCompanions,
		MediaExtensions: f.mediaExtensions, PhotoExtensions: f.photoExtensions, FrameKind: f.frameKind, MinDuration: f.meta.minDuration, MaxDuration: f.meta.maxDuration,
		Collection: f.collection, HandPickedOnly: f.handPickedOnly,
		LifecycleState: f.lifecycleState, CameraMake: f.cameraMake, CameraModel: f.cameraModel, GraphStatus: f.graphStatus,
		StorageLocationID: f.storageLocationID, UploadedByUserID: f.uploadedByUserID,
		CapturedFrom: f.meta.capturedFrom, CapturedTo: f.meta.capturedTo, AddedFrom: f.meta.addedFrom, AddedTo: f.meta.addedTo, MinRating: f.meta.minRating, Label: f.meta.label, Undescribed: f.meta.undescribed, HasMetadataConflicts: f.meta.hasMetadataConflicts, EditedNotExported: f.meta.editedNotExported, EditOutdated: f.meta.editOutdated, FinalOnly: f.meta.final, Pick: f.meta.pick, Origin: f.meta.origin, Device: f.meta.device, Published: f.meta.published, MinQuality: f.meta.minQuality, MinAltitude: f.meta.minAltitude, MaxAltitude: f.meta.maxAltitude, Hdr: f.meta.hdr, ColorProfiles: f.meta.colorProfiles, Orientation: f.meta.orientation, VideoExtensions: f.meta.videoExtensions, OrientationPhotoExtensions: f.meta.photoExtensions, Fps: f.meta.fps,
	})
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out = append(out, stackPair{rootID: r.RootID, nodeID: r.NodeID})
	}
	return out, nil
}
