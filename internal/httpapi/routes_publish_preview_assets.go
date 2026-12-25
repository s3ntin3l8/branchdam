package httpapi

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
)

// The files behind each count of an activation preview (docs/curation.md 7.2).

type PublishPreviewAssetsInput struct {
	Set        string `query:"set" required:"true" enum:"published,removed,rejected"`
	Token      string `query:"token" required:"true" maxLength:"64"`
	PhotosRule bool   `query:"photosRule"`
	Limit      int64  `query:"limit" default:"50" minimum:"1" maximum:"500"`
	Offset     int64  `query:"offset" default:"0" minimum:"0"`
}

// handlePublishPreviewAssets decides the library again, the same way the
// preview did, and lists one of its sets, newest first. A set is listed by id
// with no list filter, so it holds exactly the files that were counted.
func (s *Server) handlePublishPreviewAssets(ctx context.Context, in *PublishPreviewAssetsInput) (*ListAssetsOutput, error) {
	userID, err := s.requirePublishAdmin(ctx)
	if err != nil {
		return nil, err
	}
	p, err := s.previewActivation(ctx, publishActivation{PhotosRule: in.PhotosRule}, userID)
	if err != nil {
		return nil, err
	}
	if p.token != in.Token {
		return nil, huma.Error409Conflict(msgLibraryChanged)
	}
	var ids []int64
	switch in.Set {
	case "published":
		ids = p.toPublish
	case "removed":
		ids = p.toUnpublish
	case "rejected":
		ids = p.rejected
	default:
		return nil, huma.Error422UnprocessableEntity("set must be published, removed or rejected")
	}

	out := &ListAssetsOutput{}
	out.Body.Total = int64(len(ids))
	out.Body.Assets = []assetDTO{}
	// The sets are in ascending id order.
	page := slices.Clone(ids)
	slices.Reverse(page)
	page = page[min(in.Offset, int64(len(page))):]
	page = page[:min(in.Limit, int64(len(page)))]
	if len(page) == 0 {
		return out, nil
	}
	raw, err := json.Marshal(page)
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
		return nil, huma.Error500InternalServerError("list preview files", err)
	}
	slices.SortFunc(found, func(a, b sqlcgen.ListStackNodesRow) int { return int(b.MediaNode.ID - a.MediaNode.ID) })
	rows := make([]sqlcgen.MediaNode, len(found))
	columns := make(map[int64]pageColumns, len(found))
	for i, r := range found {
		rows[i] = r.MediaNode
		columns[r.MediaNode.ID] = pageColumns{display: r.DisplayMetadata, previewNodeID: r.PreviewNodeID}
	}
	out.Body.Assets, err = s.assetListDTOs(ctx, assetFilters{}, nil, "", rows, columns)
	if err != nil {
		return nil, err
	}
	return out, nil
}
