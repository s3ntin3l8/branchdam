package agent_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/agent"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

func TestDrainer_NodeMovedRecordsPathHistory(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	nodeUUID := uuid.New().String()
	origPath := filepath.Join(env.staging, "clip.mov")
	newPath := filepath.Join(env.exports, "clip.mov")
	var nodeID int64
	require.NoError(t, env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: nodeUUID, StorageLocationID: env.locID1, FilePath: origPath, FileName: "clip.mov",
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		nodeID = n.ID
		return q.SetNodeCreator(ctx, sqlcgen.SetNodeCreatorParams{NodeUuid: nodeUUID, AgentID: "ws-1"})
	}))

	evUUID := enqueueAsUUID(t, env.db, "ws-1", agent.EventNodeMoved, agent.NodeMovedPayload{
		NodeUUID: nodeUUID, NewFilePath: newPath,
	})
	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)
	require.Equal(t, 0, stats.Failed)
	require.Equal(t, "PROCESSED", eventByUUID(t, env.db, "ws-1", evUUID).Status)

	prev, err := env.db.Reader.ListLiveNodesByPreviousPath(ctx, sqlcgen.ListLiveNodesByPreviousPathParams{
		FilePath: origPath, Limit: 10,
	})
	require.NoError(t, err)
	require.Len(t, prev, 1)
	require.Equal(t, nodeID, prev[0].ID)
}

func TestDrainer_NodeMovedSamePathWritesNoHistory(t *testing.T) {
	env := setupTestDB(t)
	drainer := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()

	nodeUUID := uuid.New().String()
	origPath := filepath.Join(env.staging, "same.mov")
	require.NoError(t, env.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		if _, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: nodeUUID, StorageLocationID: env.locID1, FilePath: origPath, FileName: "same.mov",
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		}); err != nil {
			return err
		}
		return q.SetNodeCreator(ctx, sqlcgen.SetNodeCreatorParams{NodeUuid: nodeUUID, AgentID: "ws-1"})
	}))

	evUUID := enqueueAsUUID(t, env.db, "ws-1", agent.EventNodeMoved, agent.NodeMovedPayload{
		NodeUUID: nodeUUID, NewFilePath: origPath,
	})
	stats, err := drainer.DrainAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)
	require.Equal(t, 0, stats.Failed)
	require.Equal(t, "PROCESSED", eventByUUID(t, env.db, "ws-1", evUUID).Status)

	prev, err := env.db.Reader.ListLiveNodesByPreviousPath(ctx, sqlcgen.ListLiveNodesByPreviousPathParams{
		FilePath: origPath, Limit: 10,
	})
	require.NoError(t, err)
	require.Empty(t, prev)
}
