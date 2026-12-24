package pipeline

import (
	"context"
	"database/sql"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// recordNodeOrigin records where a freshly inserted node came from: the
// uploading device, a browser upload, or a scan (watch and sweep included).
// A successor a scan finds keeps the origin of the node it supersedes, so an
// uploaded file edited in place does not turn into a scanned one.
func recordNodeOrigin(ctx context.Context, q *sqlcgen.Queries, nodeID int64, r Result, predecessorID int64) error {
	switch {
	case r.CreatorAgentID != "":
		return q.SetDeviceNodeOrigin(ctx, sqlcgen.SetDeviceNodeOriginParams{NodeID: nodeID, AgentID: r.CreatorAgentID})
	case r.BrowserUpload:
		kind := sql.NullString{String: "browser", Valid: true}
		return q.SetNodeOrigin(ctx, sqlcgen.SetNodeOriginParams{NodeID: nodeID, Kind: kind})
	}
	if predecessorID != 0 {
		if err := q.CopyNodeOrigin(ctx, sqlcgen.CopyNodeOriginParams{ToNodeID: nodeID, FromNodeID: predecessorID}); err != nil {
			return err
		}
	}
	kind := sql.NullString{String: "scan", Valid: true}
	return q.SetNodeOrigin(ctx, sqlcgen.SetNodeOriginParams{NodeID: nodeID, Kind: kind})
}
