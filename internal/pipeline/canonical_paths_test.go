package pipeline_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/agent"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

type repairEnv struct {
	db    *db.DB
	guard *storage.Guard
	root  string
	locID int64
	log   *slog.Logger
	logs  *bytes.Buffer
}

func newRepairEnv(t *testing.T) *repairEnv {
	t.Helper()
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "repair.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	var loc sqlcgen.StorageLocation
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err = q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "archive", RootPath: root, Tier: "TIER3_MASTER_ARCHIVE",
		})
		return err
	}))
	logs := &bytes.Buffer{}
	return &repairEnv{
		db: database, root: root, locID: loc.ID, logs: logs,
		log:   slog.New(slog.NewTextHandler(logs, nil)),
		guard: storage.NewGuard([]storage.Location{{ID: loc.ID, Name: "archive", RootPath: root, Tier: loc.Tier}}),
	}
}

// node inserts a row whose path is stored exactly as root+rel spells it.
func (e *repairEnv) node(t *testing.T, rel, state string) sqlcgen.MediaNode {
	t.Helper()
	ctx := context.Background()
	var n sqlcgen.MediaNode
	require.NoError(t, e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		n, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: uuid.NewString(), StorageLocationID: e.locID,
			FilePath: e.root + rel, FileName: filepath.Base(rel), FileExt: filepath.Ext(rel),
			FilenameStem:   sql.NullString{String: "stem-" + filepath.Base(rel), Valid: true},
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: state,
		})
		return err
	}))
	return n
}

func (e *repairEnv) history(t *testing.T, nodeID int64, path string) {
	t.Helper()
	require.NoError(t, e.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		return db.RecordNodePathHistory(context.Background(), q, nodeID, path, "", db.PathOriginAgent, true)
	}))
}

func (e *repairEnv) historyPaths(t *testing.T) []string {
	t.Helper()
	rows, err := e.db.Reader.ListPathHistoryForRepair(context.Background(), sqlcgen.ListPathHistoryForRepairParams{BatchSize: 100})
	require.NoError(t, err)
	var paths []string
	for _, r := range rows {
		paths = append(paths, r.FilePath)
	}
	return paths
}

func (e *repairEnv) get(t *testing.T, id int64) sqlcgen.MediaNode {
	t.Helper()
	n, err := e.db.Reader.GetMediaNodeByID(context.Background(), id)
	require.NoError(t, err)
	return n
}

func (e *repairEnv) repair(t *testing.T, incomplete bool) pipeline.PathRepairStats {
	t.Helper()
	stats, err := pipeline.RepairNonCanonicalPaths(context.Background(), e.db, e.guard, e.log, incomplete)
	require.NoError(t, err)
	return stats
}

func TestRepairNonCanonicalPaths(t *testing.T) {
	e := newRepairEnv(t)
	ctx := context.Background()
	require.NoError(t, os.MkdirAll(filepath.Join(e.root, "a", "x"), 0o755))
	live := e.node(t, "/a/./b.mov", "ACTIVE")
	missing := e.node(t, "/a//c.mov", "MISSING")
	archived := e.node(t, "/a/x/../b.mov", "ARCHIVED")
	e.history(t, live.ID, e.root+"/old//b.mov")
	e.history(t, live.ID, e.root+"/old/./d.mov")
	e.history(t, live.ID, e.root+"/old/d.mov") // the clean spelling is already recorded
	var edge sqlcgen.MediaEdge
	require.NoError(t, e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		edge, err = q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: live.ID, TargetNodeID: missing.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 0.9, Tier: 2, Resolver: "manual", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	}))

	stats := e.repair(t, false)
	assert.Equal(t, pipeline.PathRepairStats{Rewritten: 4, Skipped: 1}, stats)

	for _, tc := range []struct {
		before sqlcgen.MediaNode
		want   string
	}{{live, "/a/b.mov"}, {missing, "/a/c.mov"}, {archived, "/a/b.mov"}} {
		got := e.get(t, tc.before.ID)
		assert.Equal(t, e.root+tc.want, got.FilePath)
		assert.Equal(t, tc.before.NodeUuid, got.NodeUuid)
		assert.Equal(t, tc.before.LifecycleState, got.LifecycleState)
		assert.Equal(t, tc.before.FileName, got.FileName, "cleaning never alters the last segment")
		assert.Equal(t, tc.before.FilenameStem, got.FilenameStem)
		assert.Equal(t, tc.before.StorageLocationID, got.StorageLocationID)
	}
	after, err := e.db.Reader.GetMediaEdge(ctx, edge.ID)
	require.NoError(t, err)
	assert.Equal(t, edge, after)
	assert.ElementsMatch(t, []string{e.root + "/old/b.mov", e.root + "/old/./d.mov", e.root + "/old/d.mov"}, e.historyPaths(t))

	// A second run does not even look, and logs nothing.
	later := e.node(t, "/later//e.mov", "ACTIVE")
	e.logs.Reset()
	assert.Zero(t, e.repair(t, false))
	assert.Empty(t, e.logs.String())
	assert.Equal(t, e.root+"/later//e.mov", e.get(t, later.ID).FilePath)
}

func TestRepairNonCanonicalPathsLeavesCollisions(t *testing.T) {
	e := newRepairEnv(t)
	holder := e.node(t, "/a/b.mov", "ACTIVE")
	dup := e.node(t, "/a/./b.mov", "MISSING")
	// Two spellings of one path with no clean holder: neither may win.
	first := e.node(t, "/a//c.mov", "ACTIVE")
	second := e.node(t, "/a/./c.mov", "HIDDEN")
	other := e.node(t, "/a//d.mov", "ACTIVE")

	stats := e.repair(t, false)
	assert.Equal(t, pipeline.PathRepairStats{Rewritten: 1, Collisions: 2}, stats)
	for _, n := range []sqlcgen.MediaNode{holder, dup, first, second} {
		assert.Equal(t, n.FilePath, e.get(t, n.ID).FilePath)
	}
	assert.Equal(t, e.root+"/a/d.mov", e.get(t, other.ID).FilePath)
	logs := e.logs.String()
	assert.Contains(t, logs, "level=WARN")
	for _, pair := range [][2]sqlcgen.MediaNode{{dup, holder}, {second, first}} {
		assert.Contains(t, logs, "nodeId="+itoa(pair[0].ID)+" nodeUuid="+pair[0].NodeUuid+
			" otherNodeId="+itoa(pair[1].ID)+" otherNodeUuid="+pair[1].NodeUuid)
	}
	assert.Contains(t, logs, "collisions=2")
}

func TestRepairNonCanonicalPathsSkipsWhatMayBeAnotherFile(t *testing.T) {
	e := newRepairEnv(t)
	require.NoError(t, os.MkdirAll(filepath.Join(e.root, "deep", "dir"), 0o755))
	require.NoError(t, os.Symlink(filepath.Join(e.root, "deep", "dir"), filepath.Join(e.root, "link")))
	require.NoError(t, os.WriteFile(filepath.Join(e.root, "file"), nil, 0o600))
	var kept []sqlcgen.MediaNode
	for _, rel := range []string{
		"/link/../b.mov",       // names deep/b.mov, not b.mov
		"/gone/../f.mov",       // gone/ may have been a symlink
		"/file/../g.mov",       // never a directory
		"/file//h.mov",         // a file where a directory was: not retried
		"/.trash//c.mov",       // reserved
		"/../elsewhere//d.mov", // outside every location
		"/e.mov/.",             // cleaning would change the last segment
	} {
		kept = append(kept, e.node(t, rel, "ACTIVE"))
	}

	stats := e.repair(t, false)
	assert.Equal(t, pipeline.PathRepairStats{Skipped: len(kept)}, stats)
	for _, n := range kept {
		assert.Equal(t, n.FilePath, e.get(t, n.ID).FilePath)
	}
	// None of these is worth a retry, so the repair is recorded as done.
	assert.Zero(t, e.repair(t, false))
}

func TestRepairNonCanonicalPathsRunsAgainWhileIncomplete(t *testing.T) {
	e := newRepairEnv(t)
	e.repair(t, true)
	n := e.node(t, "/a//b.mov", "ACTIVE")
	assert.Equal(t, 1, e.repair(t, false).Rewritten)
	assert.Equal(t, e.root+"/a/b.mov", e.get(t, n.ID).FilePath)
}

func TestRepairNonCanonicalPathsStopsDeviceDuplicates(t *testing.T) {
	e := newRepairEnv(t)
	ctx := context.Background()
	stored := e.node(t, "/a/./b.mov", "ACTIVE")
	e.repair(t, false)

	id := uuid.NewString()
	payload, err := json.Marshal(agent.NodeCreatedPayload{NodeUUID: id, FilePath: e.root + "/a/b.mov"})
	require.NoError(t, err)
	require.NoError(t, e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.EnqueueAgentEvent(ctx, sqlcgen.EnqueueAgentEventParams{
			EventUuid: uuid.NewString(), AgentID: "ws-1", EventType: agent.EventNodeCreated, PayloadJson: string(payload),
		})
		return err
	}))
	_, err = agent.NewDrainer(e.db, e.guard, nil).DrainAll(ctx)
	require.NoError(t, err)

	rows, err := e.db.Reader.ListNodePathsForRepair(ctx, sqlcgen.ListNodePathsForRepairParams{BatchSize: 100})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, stored.ID, rows[0].ID)
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
