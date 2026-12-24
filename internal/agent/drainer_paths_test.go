package agent_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/agent"
)

// pathEvents builds each path-carrying event for a node UUID and path.
var pathEvents = map[string]func(id, path string) any{
	agent.EventNodeCreated: func(id, p string) any { return agent.NodeCreatedPayload{NodeUUID: id, FilePath: p} },
	agent.EventNodeMoved:   func(id, p string) any { return agent.NodeMovedPayload{NodeUUID: id, NewFilePath: p} },
	agent.EventPathRebased: func(id, p string) any { return agent.PathRebasedPayload{NodeUUID: id, TargetFilePath: p} },
}

// seedMovable creates the node an EVENT_NODE_MOVED needs, through the drainer.
func seedMovable(t *testing.T, env *testEnv, d *agent.Drainer, eventType, id string) string {
	t.Helper()
	if eventType != agent.EventNodeMoved {
		return ""
	}
	orig := filepath.Join(env.staging, id+".mov")
	enqueueAsUUID(t, env.db, "ws-1", agent.EventNodeCreated, agent.NodeCreatedPayload{NodeUUID: id, FilePath: orig})
	stats, err := d.DrainAll(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, stats.Processed)
	return orig
}

func TestDrainer_RefusesReservedPaths(t *testing.T) {
	for eventType, payload := range pathEvents {
		for name, rel := range map[string]string{
			"trash": "/.trash/a.mov", "trash via dots": "/x/..//.trash/a.mov", "part": "/.upload-1.part",
		} {
			t.Run(eventType+" "+name, func(t *testing.T) {
				env := setupTestDB(t)
				d := agent.NewDrainer(env.db, env.guard, nil)
				ctx := context.Background()
				id := uuid.New().String()
				orig := seedMovable(t, env, d, eventType, id)

				ev := enqueueAsUUID(t, env.db, "ws-1", eventType, payload(id, env.staging+rel))
				stats, err := d.DrainAll(ctx)
				require.NoError(t, err)
				require.Equal(t, 1, stats.Failed, "a reserved path is refused on the first attempt")
				row := eventByUUID(t, env.db, "ws-1", ev)
				require.Equal(t, "FAILED", row.Status)

				node, err := env.db.Reader.GetMediaNodeByUUID(ctx, id)
				if orig == "" {
					require.Error(t, err)
					return
				}
				require.NoError(t, err)
				require.Equal(t, orig, node.FilePath)
			})
		}
	}
}

func TestDrainer_CanonicalisesPaths(t *testing.T) {
	for eventType, payload := range pathEvents {
		for name, prefix := range map[string]string{"dot": "/./", "double slash": "//", "parent": "/x/../", "clean": "/"} {
			t.Run(eventType+" "+name, func(t *testing.T) {
				env := setupTestDB(t)
				d := agent.NewDrainer(env.db, env.guard, nil)
				ctx := context.Background()
				id := uuid.New().String()
				seedMovable(t, env, d, eventType, id)
				enqueueAsUUID(t, env.db, "ws-1", eventType, payload(id, env.staging+prefix+"a.mov"))
				stats, err := d.DrainAll(ctx)
				require.NoError(t, err)
				require.Equal(t, 1, stats.Processed)
				node, err := env.db.Reader.GetMediaNodeByUUID(ctx, id)
				require.NoError(t, err)
				require.Equal(t, filepath.Join(env.staging, "a.mov"), node.FilePath)

				// The same file under another spelling never gets a second node.
				other := uuid.New().String()
				enqueueAsUUID(t, env.db, "ws-1", agent.EventNodeCreated,
					agent.NodeCreatedPayload{NodeUUID: other, FilePath: env.staging + "/y/.././/a.mov"})
				stats, err = d.DrainAll(ctx)
				require.NoError(t, err)
				require.Equal(t, 1, stats.Failed)
				_, err = env.db.Reader.GetMediaNodeByUUID(ctx, other)
				require.Error(t, err)
			})
		}
	}
}

func TestDrainer_VirtualNodePathCanonicalised(t *testing.T) {
	env := setupTestDB(t)
	d := agent.NewDrainer(env.db, env.guard, nil)
	ctx := context.Background()
	create := func(agentID, path string) (string, string) {
		id := uuid.New().String()
		ev := enqueueAsUUID(t, env.db, agentID, agent.EventVirtualNodeCreated,
			agent.VirtualNodeCreated{NodeUUID: id, FilePath: path, DisplayName: "Edit"})
		_, err := d.DrainAll(ctx)
		require.NoError(t, err)
		return id, eventByUUID(t, env.db, agentID, ev).Status
	}

	// A project name may look like a staging file; there are no bytes here.
	id, status := create("ws-1", env.virtualRoot+"/ws-1//Edit.part")
	require.Equal(t, "PROCESSED", status)
	node, err := env.db.Reader.GetMediaNodeByUUID(ctx, id)
	require.NoError(t, err)
	require.Equal(t, env.virtualRoot+"/ws-1/Edit.part", node.FilePath)

	// Ownership is judged on the canonical agent segment.
	id, status = create("ws-2", env.virtualRoot+"/ws-2/../ws-1/Edit.part")
	require.Equal(t, "FAILED", status)
	_, err = env.db.Reader.GetMediaNodeByUUID(ctx, id)
	require.Error(t, err)
}
