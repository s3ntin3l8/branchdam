package agent_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/agent"
	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/publish"
	"github.com/s3ntin3l8/branchdam/internal/retire"
)

type reviewEnv struct {
	*testEnv
	t       *testing.T
	drainer *agent.Drainer
}

func newReviewEnv(t *testing.T, def string) *reviewEnv {
	env := setupTestDB(t)
	seedDeleteDefault(t, env.db, def, "phone-1", "phone-2")
	return &reviewEnv{testEnv: env, t: t, drainer: agent.NewDrainer(env.db, env.guard, nil)}
}

func (e *reviewEnv) send(agentID, eventType string, payload any) {
	e.t.Helper()
	enqueueEventAs(e.t, e.db, agentID, eventType, payload)
	stats, err := e.drainer.DrainAll(context.Background())
	require.NoError(e.t, err)
	require.Equal(e.t, 1, stats.Processed)
}

func (e *reviewEnv) delete(agentID, nodeUUID, scope string) {
	e.t.Helper()
	e.send(agentID, agent.EventNodeDeleted, agent.NodeDeletedPayload{NodeUUID: nodeUUID, Scope: scope})
}

func (e *reviewEnv) restore(agentID, nodeUUID string) {
	e.t.Helper()
	e.send(agentID, agent.EventNodeRestored, agent.NodeRestoredPayload{NodeUUID: nodeUUID})
}

func (e *reviewEnv) open() []sqlcgen.RetireCandidate {
	e.t.Helper()
	rows, err := e.db.Reader.ListOpenRetireCandidates(context.Background())
	require.NoError(e.t, err)
	return rows
}

// reason is the publish decision's reason for the node.
func (e *reviewEnv) reason(nodeUUID string) publish.Reason {
	e.t.Helper()
	id := nodeState(e.t, e.db, nodeUUID).ID
	group, err := publish.LoadGroup(context.Background(), e.db.Reader, id, false)
	require.NoError(e.t, err)
	d, ok := publish.Decide(group.Members, nil).File(id)
	require.True(e.t, ok)
	return d.Reason
}

func TestDrainer_DeviceDeleteReviewAndRestore(t *testing.T) {
	e := newReviewEnv(t, "ask")
	nodeUUID := createDeviceNode(t, e.testEnv, e.drainer, "phone-1", "a.jpg")

	// The device need not own the node.
	e.delete("phone-2", nodeUUID, agent.DeleteScopeReview)
	open := e.open()
	require.Len(t, open, 1)
	require.Equal(t, retire.TriggerDeviceDelete, open[0].Trigger)
	require.Equal(t, []string{"phone-2"}, retire.ParseEvidence(open[0].EvidenceJson).AgentIDs)
	require.Equal(t, publish.ReasonDeviceDeleted, e.reason(nodeUUID))
	require.Equal(t, "ACTIVE", nodeState(t, e.db, nodeUUID).LifecycleState)

	// A repeat opens nothing new.
	e.delete("phone-2", nodeUUID, agent.DeleteScopeReview)
	require.Len(t, e.open(), 1)
	require.Len(t, auditEvents(t, e.db, audit.EventAgentDeleteReview), 1)

	// Another device's restore changes nothing.
	e.restore("phone-1", nodeUUID)
	require.Len(t, e.open(), 1)
	require.Equal(t, publish.ReasonDeviceDeleted, e.reason(nodeUUID))
	require.Len(t, auditEvents(t, e.db, audit.EventAgentRestoreIgnored), 1)

	e.restore("phone-2", nodeUUID)
	require.Empty(t, e.open())
	require.Equal(t, publish.ReasonNotSelected, e.reason(nodeUUID))
	require.Len(t, auditEvents(t, e.db, audit.EventAgentRestoreApplied), 1)
}

func TestDrainer_DeviceDeleteByTwoDevices(t *testing.T) {
	e := newReviewEnv(t, "ask")
	nodeUUID := createDeviceNode(t, e.testEnv, e.drainer, "phone-1", "a.jpg")
	e.delete("phone-1", nodeUUID, agent.DeleteScopeReview)
	e.delete("phone-2", nodeUUID, agent.DeleteScopeReview)
	require.Len(t, e.open(), 1)

	e.restore("phone-1", nodeUUID)
	require.Len(t, e.open(), 1, "phone-2 still deleted it")
	e.restore("phone-2", nodeUUID)
	require.Empty(t, e.open())
}

// A file that was hidden and then trashed comes back completely.
func TestDrainer_DeviceDeleteReviewThenEverywhere(t *testing.T) {
	e := newReviewEnv(t, "ask")
	nodeUUID := createDeviceNode(t, e.testEnv, e.drainer, "phone-1", "a.jpg")
	e.delete("phone-1", nodeUUID, agent.DeleteScopeReview)
	e.delete("phone-1", nodeUUID, agent.DeleteScopeEverywhere)
	e.restore("phone-1", nodeUUID)
	require.Empty(t, e.open())
	require.Equal(t, "ACTIVE", nodeState(t, e.db, nodeUUID).LifecycleState)
}

func TestDrainer_DeviceDeleteScopelessHideAndReview(t *testing.T) {
	e := newReviewEnv(t, "hide_and_review")
	nodeUUID := createDeviceNode(t, e.testEnv, e.drainer, "phone-1", "a.jpg")

	// A node the device did not create is not hidden.
	enqueueEventAs(t, e.db, "phone-2", agent.EventNodeDeleted, agent.NodeDeletedPayload{NodeUUID: nodeUUID})
	stats, err := e.drainer.DrainAll(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, stats.Failed)
	require.Empty(t, e.open())

	e.delete("phone-1", nodeUUID, "")
	require.Len(t, e.open(), 1)
	require.Equal(t, "ACTIVE", nodeState(t, e.db, nodeUUID).LifecycleState)

	// Nor is a canonical node behind a duplicate's alias uuid.
	hash := "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	canonical, alias := uuid.New().String(), uuid.New().String()
	e.send("phone-2", agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID: canonical, FilePath: filepath.Join(e.staging, "canon.dng"), FullHash: &hash,
	})
	e.send("phone-1", agent.EventNodeCreated, agent.NodeCreatedPayload{
		NodeUUID: alias, FilePath: filepath.Join(e.staging, "dup.dng"), FullHash: &hash,
	})
	e.delete("phone-1", alias, "")
	require.Len(t, e.open(), 1)
}

// An archived file that no version replaced cannot be listed, and one listed
// before it was archived waits unlisted.
func TestDrainer_DeviceDeleteReviewArchived(t *testing.T) {
	ctx := context.Background()
	e := newReviewEnv(t, "ask")
	listed := func() []sqlcgen.ListRetireCandidatesRow {
		t.Helper()
		rows, err := e.db.Reader.ListRetireCandidates(ctx, sqlcgen.ListRetireCandidatesParams{
			State: retire.StateOpen, Limit: 10,
		})
		require.NoError(t, err)
		return rows
	}
	archive := func(nodeUUID string) {
		t.Helper()
		id := nodeState(t, e.db, nodeUUID).ID
		require.NoError(t, e.db.InTx(ctx, func(q *sqlcgen.Queries) error { return q.ArchiveMediaNode(ctx, id) }))
	}

	archived := createDeviceNode(t, e.testEnv, e.drainer, "phone-1", "a.jpg")
	archive(archived)
	e.delete("phone-1", archived, agent.DeleteScopeReview)
	require.Empty(t, e.open())
	require.Len(t, auditEvents(t, e.db, audit.EventAgentDeleteIgnored), 1)

	later := createDeviceNode(t, e.testEnv, e.drainer, "phone-1", "b.jpg")
	e.delete("phone-1", later, agent.DeleteScopeReview)
	require.Len(t, listed(), 1)
	archive(later)
	require.Empty(t, listed())
	require.Len(t, e.open(), 1)
}
