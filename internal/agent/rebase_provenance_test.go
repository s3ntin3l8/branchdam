package agent_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/agent"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/hashing"
	"github.com/s3ntin3l8/branchdam/internal/rehash"
)

// TestDrainer_PathChangeWithdrawsServerVerification: the server verified a
// master at one path; a device event that re-points the node, or reports new
// bytes at the same path, leaves the stored full_hash device-asserted until
// internal/rehash has read the reported file. A replay that changes nothing
// keeps the verification.
func TestDrainer_PathChangeWithdrawsServerVerification(t *testing.T) {
	const content = "the archived master"
	const mtime = int64(1_700_000_000)
	size := int64(len(content))
	for _, tc := range []struct {
		name string
		// event builds the device's report; a is the current path, b another.
		event        func(nodeUUID, a, b, hash string) (string, any)
		wantSource   string
		wantVerified int
		wantSize     int64
	}{
		{"node moved", func(u, _, b, _ string) (string, any) {
			return agent.EventNodeMoved, agent.NodeMovedPayload{NodeUUID: u, NewFilePath: b, MtimeUnix: mtime}
		}, db.HashSourceAgent, 0, size},
		{"node moved without mtime", func(u, _, b, _ string) (string, any) {
			return agent.EventNodeMoved, agent.NodeMovedPayload{NodeUUID: u, NewFilePath: b}
		}, db.HashSourceAgent, 0, size},
		{"path rebased", func(u, _, b, _ string) (string, any) {
			return agent.EventPathRebased, agent.PathRebasedPayload{NodeUUID: u, TargetFilePath: b, MtimeUnix: mtime}
		}, db.HashSourceAgent, 0, size},
		{"path rebased repeating the hash, with a new size", func(u, _, b, h string) (string, any) {
			return agent.EventPathRebased, agent.PathRebasedPayload{NodeUUID: u, TargetFilePath: b, MtimeUnix: mtime, FullHash: &h, SizeBytes: 77}
		}, db.HashSourceAgent, 0, 77},
		{"same path, new mtime", func(u, a, _, _ string) (string, any) {
			return agent.EventPathRebased, agent.PathRebasedPayload{NodeUUID: u, TargetFilePath: a, MtimeUnix: mtime + 60}
		}, db.HashSourceAgent, 0, size},
		{"replay that changes nothing", func(u, a, _, _ string) (string, any) {
			return agent.EventPathRebased, agent.PathRebasedPayload{NodeUUID: u, TargetFilePath: a, MtimeUnix: mtime, SizeBytes: size}
		}, db.HashSourceServer, 1, size},
		{"replay without mtime or size", func(u, a, _, _ string) (string, any) {
			return agent.EventPathRebased, agent.PathRebasedPayload{NodeUUID: u, TargetFilePath: a}
		}, db.HashSourceServer, 1, size},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := setupTestDB(t)
			drainer := agent.NewDrainer(env.db, env.guard, nil)
			ctx := context.Background()
			hash, err := hashing.FullHash(strings.NewReader(content))
			require.NoError(t, err)
			pathA, pathB := filepath.Join(env.archive, "a.mov"), filepath.Join(env.archive, "b.mov")
			require.NoError(t, os.WriteFile(pathA, []byte(content), 0o644))
			require.NoError(t, os.WriteFile(pathB, []byte(content), 0o644))
			drain := func() {
				t.Helper()
				stats, err := drainer.DrainAll(ctx)
				require.NoError(t, err)
				require.Equal(t, 0, stats.Failed)
			}

			master, proxy := uuid.New().String(), uuid.New().String()
			enqueueEvent(t, env.db, agent.EventPathRebased, agent.PathRebasedPayload{
				NodeUUID: master, TargetFilePath: pathA, FullHash: &hash, SizeBytes: size, MtimeUnix: mtime,
			})
			enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
				NodeUUID: proxy, FilePath: filepath.Join(env.exports, "a.proxy.mov"), SizeBytes: 5,
			})
			enqueueEvent(t, env.db, agent.EventEdgeAttached, agent.EdgeAttachedPayload{
				SourceNodeUUID: master, TargetNodeUUID: proxy, RelationshipType: "PROXY_OF", Confidence: 1.0, Tier: 1,
			})
			drain()
			worker := rehash.NewWorker(env.db, env.guard, nil)
			stats, err := worker.ProcessBatch(ctx)
			require.NoError(t, err)
			require.Equal(t, 1, stats.Matched)

			m, err := env.db.Reader.GetMediaNodeByUUID(ctx, master)
			require.NoError(t, err)
			p, err := env.db.Reader.GetMediaNodeByUUID(ctx, proxy)
			require.NoError(t, err)
			verified := func() []sqlcgen.ListVerifiedTier3AncestorsRow {
				t.Helper()
				rows, err := env.db.Reader.ListVerifiedTier3Ancestors(ctx, p.ID)
				require.NoError(t, err)
				return rows
			}
			require.Len(t, verified(), 1)

			eventType, payload := tc.event(master, pathA, pathB, hash)
			enqueueEvent(t, env.db, eventType, payload)
			drain()

			prov, err := env.db.Reader.GetFullHashProvenance(ctx, m.ID)
			require.NoError(t, err)
			require.Equal(t, tc.wantSource, prov.Source)
			require.Equal(t, hash, prov.FullHash)
			require.Len(t, verified(), tc.wantVerified)
			m, err = env.db.Reader.GetMediaNodeByUUID(ctx, master)
			require.NoError(t, err)
			require.Equal(t, tc.wantSize, m.SizeBytes)

			// Reading the reported file restores it.
			_, err = worker.ProcessBatch(ctx)
			require.NoError(t, err)
			require.Len(t, verified(), 1)
		})
	}
}

// TestDrainer_ClearedHashIsNotVouchedForAgain: an in-place write by the server
// clears full_hash but leaves its SERVER provenance row. A device that then
// reports the old hash at the unchanged path only asserts it.
func TestDrainer_ClearedHashIsNotVouchedForAgain(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()
	hash := strings.Repeat("a", 64)
	path := filepath.Join(env.archive, "a.mov")
	require.NoError(t, os.WriteFile(path, []byte("rewritten"), 0o644))
	node := uuid.New().String()
	report := agent.PathRebasedPayload{NodeUUID: node, TargetFilePath: path, FullHash: &hash, SizeBytes: 9, MtimeUnix: 1_700_000_000}

	enqueueEvent(t, env.db, agent.EventPathRebased, report)
	_, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	n, err := env.db.Reader.GetMediaNodeByUUID(ctx, node)
	require.NoError(t, err)
	require.NoError(t, env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		return db.RecordFullHashSource(ctx, q, n.ID, &hash, db.HashSourceServer)
	}))
	_, err = env.db.ExecInTx(ctx, `UPDATE media_nodes SET full_hash = NULL WHERE id = ?`, n.ID)
	require.NoError(t, err)

	enqueueEvent(t, env.db, agent.EventPathRebased, report)
	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 0, stats.Failed)
	n, err = env.db.Reader.GetMediaNodeByUUID(ctx, node)
	require.NoError(t, err)
	require.Equal(t, &hash, n.FullHash)
	prov, err := env.db.Reader.GetFullHashProvenance(ctx, n.ID)
	require.NoError(t, err)
	require.Equal(t, db.HashSourceAgent, prov.Source)
	require.Zero(t, prov.WasServer, "the server replaced those bytes itself")
}
