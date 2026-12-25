package agent

import (
	"context"
	"fmt"

	"github.com/s3ntin3l8/branchdam/internal/publish/dirty"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// NodeRebase is where a device says a node's file is now.
type NodeRebase struct {
	FilePath          string
	FileName          string
	StorageLocationID int64
	// MtimeUnix is the reported mtime. Zero means the device did not report
	// one: the stored value is kept at the same path, now is used otherwise.
	MtimeUnix int64
	// SizeBytes is the reported size. Zero or less means the device did not
	// report one, and the stored size is kept.
	SizeBytes int64
}

// RebaseNodeTx re-points existing at the file a device reported, inside the
// caller's writer transaction, and records its previous path. It is the only
// way a device changes a known node's path (EVENT_NODE_MOVED,
// EVENT_PATH_REBASED and POST /api/v1/agent/rebase). The caller has already
// checked ownership and lifecycle and derived the location from
// storage.Guard.
//
// The server has not read the bytes at the reported location, so whatever it
// verified before no longer vouches for them: unless the report changes
// nothing, the stored full_hash goes back to device-asserted until
// internal/rehash re-reads the file. A changed mtime or size at the same
// path counts too, because internal/prune compares the file on disk with
// exactly those stored values. So does a node without a stored full_hash: the
// provenance row of a hash the server cleared must not vouch for a value the
// device is about to supply.
func RebaseNodeTx(ctx context.Context, q *sqlcgen.Queries, existing sqlcgen.MediaNode, to NodeRebase) error {
	size := to.SizeBytes
	if size <= 0 {
		size = existing.SizeBytes
	}
	mtime := to.MtimeUnix
	if mtime == 0 {
		mtime = clock.Now().Unix()
		if existing.FilePath == to.FilePath {
			mtime = existing.MtimeUnix
		}
	}
	if err := q.RebaseNodePathByUUID(ctx, sqlcgen.RebaseNodePathByUUIDParams{
		NodeUuid:          existing.NodeUuid,
		FilePath:          to.FilePath,
		FileName:          to.FileName,
		StorageLocationID: to.StorageLocationID,
		MtimeUnix:         mtime,
		SizeBytes:         size,
	}); err != nil {
		return fmt.Errorf("rebase node path: %w", err)
	}
	if err := db.RecordNodePathHistory(ctx, q, existing.ID, existing.FilePath, to.FilePath, db.PathOriginAgent, false); err != nil {
		return fmt.Errorf("record node path history: %w", err)
	}
	unchanged := existing.FilePath == to.FilePath &&
		existing.MtimeUnix == mtime &&
		existing.SizeBytes == size &&
		existing.LifecycleState != "MISSING" &&
		existing.FullHash != nil && *existing.FullHash != ""
	if unchanged {
		return nil
	}
	// A move, or a MISSING file reported again.
	if existing.FilePath != to.FilePath || existing.LifecycleState == "MISSING" {
		if err := dirty.MarkTx(ctx, q, existing.ID); err != nil {
			return err
		}
	}
	if err := q.MarkFullHashUnverified(ctx, existing.ID); err != nil {
		return fmt.Errorf("mark full_hash unverified: %w", err)
	}
	return nil
}
