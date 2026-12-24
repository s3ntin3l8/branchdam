package pipeline

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// withdrawUnreadVouch handles a node matched on its path by fast_hash alone,
// on a pass that computed no full hash. fast_hash samples only three windows,
// so the match does not show that the bytes are the ones the server hashed.
// The stored full_hash goes back to AGENT (was_server keeps the memory that
// the server computed it) until internal/rehash has read the file, when:
//
//   - the node was MISSING: the file at its path went away and came back;
//   - size or mtime differ from the node's: the file was written since;
//   - fullHashPolicy is "never": no pass will ever compare the bytes.
//
// An unchanged live node under any other policy keeps its status: its stored
// full hash is still valid (fullHashStillValid). node is the row as read
// before this pass touched it.
func withdrawUnreadVouch(ctx context.Context, q *sqlcgen.Queries, node sqlcgen.MediaNode, r Result) error {
	rewritten := node.LifecycleState == "MISSING" ||
		node.MtimeUnix != r.ModTime.Unix() || node.SizeBytes != r.Size
	if !rewritten {
		if !r.FullHashDisabled {
			return nil
		}
		// Same file as far as stat can tell: only a standing SERVER vouch
		// needs withdrawing. Marking an AGENT row again would reset the
		// re-hash worker's mismatch record and backoff on every scan.
		prov, err := q.GetFullHashProvenance(ctx, node.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read full_hash provenance: %w", err)
		}
		if prov.Source != db.HashSourceServer {
			return nil
		}
	}
	if err := q.MarkFullHashUnverified(ctx, node.ID); err != nil {
		return fmt.Errorf("mark full_hash unverified: %w", err)
	}
	return nil
}
