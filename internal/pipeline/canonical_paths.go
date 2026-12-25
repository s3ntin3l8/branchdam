package pipeline

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

const (
	// pathRepairMarker is the worker_fingerprints row recording that the
	// repair finished, so later boots do not rescan.
	pathRepairMarker  = "path_canonicalisation"
	pathRepairVersion = "1"
)

var pathRepairBatchSize int64 = 256

// PathRepairStats is what RepairNonCanonicalPaths did.
type PathRepairStats struct {
	// Rewritten counts media_nodes and node_path_history rows rewritten.
	Rewritten int
	// Collisions counts the pairs of live nodes that would share one path.
	Collisions int
	// Skipped counts non-canonical values left alone for any other reason.
	Skipped int
}

type pathRepairNode struct {
	id    int64
	uuid  string
	old   string
	clean string
	live  bool
}

// RepairNonCanonicalPaths rewrites media_nodes.file_path and
// node_path_history.file_path values stored before agent paths were cleaned
// (storage.Guard.ResolveUntrusted) to filepath.Clean(path), so lookups by the
// canonical path find them. file_name and filename_stem are not touched: they
// derive from the last segment, and a path whose last segment cleaning would
// change is skipped.
//
// Nothing is merged or deleted. Live nodes that would end up on one path are
// all left as they were and reported at WARN. The repair runs once; it is not
// recorded as done while incomplete is set (a configured location is not
// loaded) or while a path cannot be resolved, so a later boot tries again.
//
// Call it at startup, before anything else writes media_nodes.
func RepairNonCanonicalPaths(ctx context.Context, database *db.DB, guard *storage.Guard, log *slog.Logger, incomplete bool) (PathRepairStats, error) {
	var stats PathRepairStats
	done, err := database.Reader.GetWorkerFingerprint(ctx, pathRepairMarker)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return stats, fmt.Errorf("read path repair marker: %w", err)
	}
	if err == nil && done == pathRepairVersion {
		return stats, nil
	}

	// check returns the clean spelling of a stored path when it differs and is
	// safe to store instead. It does filesystem I/O: never call it inside a
	// transaction.
	check := func(path string) (string, bool) {
		clean := filepath.Clean(path)
		if clean == path {
			return "", false
		}
		if !filepath.IsAbs(path) {
			stats.Skipped++
			return "", false
		}
		loc, _, err := guard.ResolveUntrusted(path)
		if err != nil {
			var unknown *storage.ErrUnknownLocation
			var reserved *storage.ErrReservedPath
			// ENOTDIR (a file where a directory was) will not go away.
			if !errors.As(err, &unknown) && !errors.As(err, &reserved) && !errors.Is(err, syscall.ENOTDIR) {
				incomplete = true // an unreadable mount may work next boot
			}
			stats.Skipped++
			return "", false
		}
		if loc.IsVirtual || filepath.Base(clean) != filepath.Base(path) {
			stats.Skipped++
			return "", false
		}
		same, err := sameFileSpelling(path)
		if err != nil && !errors.Is(err, syscall.ENOTDIR) {
			incomplete = true
		}
		if !same {
			stats.Skipped++
			return "", false
		}
		return clean, true
	}

	// Collect first: two rows that clean to the same path must both stay.
	var nodes []pathRepairNode
	liveByClean := map[string][]pathRepairNode{}
	for after := int64(0); ; {
		rows, err := database.Reader.ListNodePathsForRepair(ctx, sqlcgen.ListNodePathsForRepairParams{AfterID: after, BatchSize: pathRepairBatchSize})
		if err != nil {
			return stats, fmt.Errorf("list node paths after %d: %w", after, err)
		}
		if len(rows) == 0 {
			break
		}
		after = rows[len(rows)-1].ID
		for _, row := range rows {
			clean, ok := check(row.FilePath)
			if !ok {
				continue
			}
			n := pathRepairNode{
				id: row.ID, uuid: row.NodeUuid, old: row.FilePath, clean: clean,
				// The states ux_media_nodes_live_path covers.
				live: row.LifecycleState != "ARCHIVED" && row.LifecycleState != "TRASHED",
			}
			nodes = append(nodes, n)
			if n.live {
				liveByClean[clean] = append(liveByClean[clean], n)
			}
		}
	}

	warn := func(a, b pathRepairNode, path string) {
		stats.Collisions++
		log.Warn("path repair: two live nodes are the same path, both left unchanged",
			"path", sanitizePathForLog(path),
			"nodeId", a.id, "nodeUuid", a.uuid,
			"otherNodeId", b.id, "otherNodeUuid", b.uuid)
	}

	for start := 0; start < len(nodes); start += int(pathRepairBatchSize) {
		batch := nodes[start:min(start+int(pathRepairBatchSize), len(nodes))]
		var rewritten int
		var collisions [][2]pathRepairNode
		err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
			for _, n := range batch {
				if n.live {
					holder, err := q.GetLiveNodeByPath(ctx, n.clean)
					if err == nil {
						collisions = append(collisions, [2]pathRepairNode{n, {id: holder.ID, uuid: holder.NodeUuid}})
						continue
					}
					if !errors.Is(err, sql.ErrNoRows) {
						return fmt.Errorf("look up holder of node %d's clean path: %w", n.id, err)
					}
					if group := liveByClean[n.clean]; len(group) > 1 {
						// Report each pair once, from the later node.
						for _, other := range group {
							if other.id == n.id {
								break
							}
							collisions = append(collisions, [2]pathRepairNode{n, other})
						}
						continue
					}
				}
				changed, err := q.RewriteNodeFilePath(ctx, sqlcgen.RewriteNodeFilePathParams{ID: n.id, OldPath: n.old, NewPath: n.clean})
				if err != nil {
					return fmt.Errorf("rewrite path of node %d: %w", n.id, err)
				}
				rewritten += int(changed)
			}
			return nil
		})
		if err != nil {
			return stats, err
		}
		stats.Rewritten += rewritten
		for _, c := range collisions {
			warn(c[0], c[1], c[0].clean)
		}
	}

	for after := int64(0); ; {
		rows, err := database.Reader.ListPathHistoryForRepair(ctx, sqlcgen.ListPathHistoryForRepairParams{AfterID: after, BatchSize: pathRepairBatchSize})
		if err != nil {
			return stats, fmt.Errorf("list path history after %d: %w", after, err)
		}
		if len(rows) == 0 {
			break
		}
		after = rows[len(rows)-1].ID
		var changes []sqlcgen.RewritePathHistoryFilePathParams
		for _, row := range rows {
			if clean, ok := check(row.FilePath); ok {
				changes = append(changes, sqlcgen.RewritePathHistoryFilePathParams{ID: row.ID, NewPath: clean})
			}
		}
		if len(changes) == 0 {
			continue
		}
		var rewritten int
		err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
			rewritten = 0
			for _, c := range changes {
				n, err := q.RewritePathHistoryFilePath(ctx, c)
				if err != nil {
					return fmt.Errorf("rewrite path history %d: %w", c.ID, err)
				}
				rewritten += int(n)
			}
			return nil
		})
		if err != nil {
			return stats, err
		}
		stats.Rewritten += rewritten
		stats.Skipped += len(changes) - rewritten
	}

	log.Info("path repair: canonicalised stored paths",
		"rewritten", stats.Rewritten, "collisions", stats.Collisions, "skipped", stats.Skipped, "retryNextStart", incomplete)
	if incomplete {
		return stats, nil
	}
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.UpsertWorkerFingerprint(ctx, sqlcgen.UpsertWorkerFingerprintParams{Worker: pathRepairMarker, Fingerprint: pathRepairVersion})
	}); err != nil {
		return stats, fmt.Errorf("record path repair marker: %w", err)
	}
	return stats, nil
}

// sameFileSpelling reports whether path and filepath.Clean(path) surely name
// the same file. Dropping "." and repeated slashes always does; dropping
// "x/.." does only when x is a real directory now. An x that is gone may have
// been a symlink when the path was stored.
func sameFileSpelling(path string) (bool, error) {
	segments := strings.Split(path, string(filepath.Separator))
	for i, seg := range segments {
		if seg != ".." {
			continue
		}
		info, err := os.Lstat(filepath.Clean(strings.Join(segments[:i], string(filepath.Separator))))
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if !info.IsDir() {
			return false, nil
		}
	}
	return true, nil
}

// sanitizePathForLog strips line breaks from a path that a device sent.
func sanitizePathForLog(path string) string {
	return strings.NewReplacer("\n", "", "\r", "").Replace(path)
}
