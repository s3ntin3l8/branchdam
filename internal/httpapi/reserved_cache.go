package httpapi

import (
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// A file cached from a node (thumbnail, preview clip, face crop) outlives the
// check that stops the server generating it, so a row recorded before agent
// paths were checked can still have one for a reserved path (see
// storage.ErrReservedPath). Such a file is neither served nor advertised.

// reservedCache reports whether nothing cached for the node at path may be
// served. path is always the node's recorded file_path.
// It resolves symlinks, so unlike the cache read it touches the media mount:
// that is the price of also catching a link that leads into the trash.
func (s *Server) reservedCache(path string) bool {
	return s.guard != nil && s.guard.IsReserved(path)
}

// reservedListing is reservedCache for DTOs, which are built per row on list
// routes. Only a path whose own spelling looks reserved reaches the Guard, so
// an ordinary row costs no filesystem I/O and a wedged mount cannot stall a
// listing. A symlink that hides a reserved file behind an ordinary name is
// still advertised; the serving routes refuse it.
func (s *Server) reservedListing(path string) bool {
	if !storage.HasTrashSegment(path) && !strings.HasSuffix(strings.ToLower(path), ".part") {
		return false
	}
	return s.reservedCache(path)
}

// listedThumb is the thumbnail state and cache-buster a DTO reports for the
// node at path.
func (s *Server) listedThumb(path, state string, updatedAt int64) (string, int64) {
	if s.reservedListing(path) {
		return "UNSUPPORTED", 0
	}
	return state, updatedAt
}

// assetDTOFor is toAssetDTO without the cached files of a reserved path.
func (s *Server) assetDTOFor(n sqlcgen.MediaNode) assetDTO {
	dto := toAssetDTO(n)
	if s.reservedListing(n.FilePath) {
		dto.ThumbState, dto.ThumbVersion, dto.ThumbUpdatedAt, dto.PreviewClip = "UNSUPPORTED", "", 0, false
	}
	return dto
}

// locationSuggestionDTOFor is toLocationSuggestionDTO without the thumbnails
// of reserved paths.
func (s *Server) locationSuggestionDTOFor(row sqlcgen.ListLocationSuggestionsRow) locationSuggestionDTO {
	dto := toLocationSuggestionDTO(row)
	nodes := []*locationSuggestionNodeDTO{&dto.Node, &dto.BasisNode}
	if dto.BasisAfterNode != nil {
		nodes = append(nodes, dto.BasisAfterNode)
	}
	for _, n := range nodes {
		n.ThumbState, n.ThumbUpdatedAt = s.listedThumb(n.FilePath, n.ThumbState, n.ThumbUpdatedAt)
	}
	return dto
}
