package db

import (
	"context"
	"fmt"
)

// livePhashesSQL is the candidate set for GET /api/v1/assets/{id}/similar.
// It is not a sqlc :many query: that would materialise every live hash
// before ranking. ForEachLivePhash streams one row at a time. Companions,
// folded or orphaned (companion_nodes: set frames, .lrf/.srt proxies,
// .xmp, .aac), are excluded in SQL regardless of parent liveness.
const livePhashesSQL = `
SELECT id, node_uuid, file_path, file_name, thumb_state, thumb_version, updated_at, phash
FROM media_nodes
WHERE lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND phash IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM companion_nodes c WHERE c.node_id = media_nodes.id)
`

// LivePhash is one candidate row for a similar-asset scan.
type LivePhash struct {
	ID         int64
	NodeUUID   string
	FilePath   string
	FileName   string
	ThumbState string
	// ThumbVersion and UpdatedAt feed the regeneration stamp.
	ThumbVersion string
	UpdatedAt    int64
	Phash        int64
}

// ForEachLivePhash calls fn for each live node that has a perceptual
// hash. It does not buffer the result set.
func (d *DB) ForEachLivePhash(ctx context.Context, fn func(LivePhash) error) error {
	rows, err := d.reader.QueryContext(ctx, livePhashesSQL)
	if err != nil {
		return fmt.Errorf("list live phashes: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var row LivePhash
		if err := rows.Scan(&row.ID, &row.NodeUUID, &row.FilePath, &row.FileName, &row.ThumbState, &row.ThumbVersion, &row.UpdatedAt, &row.Phash); err != nil {
			return fmt.Errorf("scan live phash: %w", err)
		}
		if err := fn(row); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("list live phashes: %w", err)
	}
	return nil
}

// liveNodeIDsSQL is the candidate set for the semantic similar-asset
// lookup: the same lifecycle and companion exclusions as livePhashesSQL,
// without the hash.
const liveNodeIDsSQL = `
SELECT id FROM media_nodes
WHERE lifecycle_state IN ('ACTIVE', 'HIDDEN')
  AND NOT EXISTS (SELECT 1 FROM companion_nodes c WHERE c.node_id = media_nodes.id)
ORDER BY id
`

// LiveNodeIDs lists every live (ACTIVE or HIDDEN), non-companion node id, ascending.
func (d *DB) LiveNodeIDs(ctx context.Context) ([]int64, error) {
	rows, err := d.reader.QueryContext(ctx, liveNodeIDsSQL)
	if err != nil {
		return nil, fmt.Errorf("list live node ids: %w", err)
	}
	defer func() { _ = rows.Close() }()
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan live node id: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list live node ids: %w", err)
	}
	return ids, nil
}
