package sync

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/sse"
	"github.com/s3ntin3l8/branchdam/internal/tags"
	"github.com/s3ntin3l8/branchdam/internal/testutil"
)

// seedTagEdge returns a database holding a tagged master and its export. No
// lineage row exists yet unless applied, so one refresh is owed.
func seedTagEdge(t *testing.T) (database *db.DB, master, export, edge int64) {
	t.Helper()
	ctx := context.Background()
	database = openTestDB(t)
	loc := seedLocation(t, database, "TIER2_EXPORTS", false)
	master = seedNode(t, database, loc, "/m/master.mov").ID
	export = seedNode(t, database, loc, "/m/export.mp4").ID
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		user, err := q.EnsureSystemUser(ctx)
		if err != nil {
			return err
		}
		if _, err := q.InsertAssetTag(ctx, sqlcgen.InsertAssetTagParams{NodeID: master, Tag: "beach", Source: "user", CreatedByUserID: user}); err != nil {
			return err
		}
		e, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{SourceNodeID: master, TargetNodeID: export, RelationshipType: "FINAL_EXPORT", Confidence: 1, Tier: 1, ReviewState: "AUTO_ACCEPTED", Resolver: "manual"})
		edge = e.ID
		return err
	}))
	return database, master, export, edge
}

// startPeopleLoop runs the joined loop wired to a hub as cmd/branchdam wires
// it, counting committed writer transactions from here on.
func startPeopleLoop(t *testing.T, database *db.DB, minGap time.Duration) (*Supervisor, *sse.Hub, *atomic.Int64) {
	t.Helper()
	writes := &atomic.Int64{}
	database.OnCommit(func() { writes.Add(1) })
	hub := sse.New()
	events, unsubscribe := hub.Subscribe()
	sv := NewSupervisor(database, nil)
	sv.SetPeopleEvents(events, func() { hub.BroadcastExcept(events) })
	if minGap > 0 {
		sv.SetPeopleMinGap(minGap)
	}
	ctx, cancel := context.WithCancel(context.Background())
	sv.Start(ctx, &config.Config{})
	t.Cleanup(func() { cancel(); sv.Wait(); unsubscribe() })
	return sv, hub, writes
}

// broadcastFor nudges the hub every 100 ms for d.
func broadcastFor(hub *sse.Hub, d time.Duration) {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	end := time.After(d)
	for {
		select {
		case <-tick.C:
			hub.Broadcast()
		case <-end:
			return
		}
	}
}

func TestPeopleLoopWithNothingToChangeNeverTakesTheWriter(t *testing.T) {
	t.Parallel()
	database, _, _, _ := seedTagEdge(t)
	require.NoError(t, NewSupervisor(database, nil).refreshTagLineage(context.Background(), false))
	sv, hub, writes := startPeopleLoop(t, database, 0)

	broadcastFor(hub, 5*time.Second)

	require.Zero(t, writes.Load())
	require.Equal(t, int64(1), sv.peoplePasses.Load(), "only the pass at start fits in the 10 s window")
}

func TestPeopleLoopAppliesOneChangeInOneTransaction(t *testing.T) {
	t.Parallel()
	database, _, export, _ := seedTagEdge(t)
	sv, hub, writes := startPeopleLoop(t, database, 0)

	broadcastFor(hub, 5*time.Second)

	require.Equal(t, int64(1), writes.Load())
	require.Equal(t, int64(1), sv.peoplePasses.Load())
	require.Contains(t, nodeTags(t, database, export), "beach")
}

func TestPeopleLoopCapsPassesByTheWindow(t *testing.T) {
	t.Parallel()
	database, _, _, _ := seedTagEdge(t)
	require.NoError(t, NewSupervisor(database, nil).refreshTagLineage(context.Background(), false))
	sv, hub, _ := startPeopleLoop(t, database, time.Second)

	start := time.Now()
	broadcastFor(hub, 3*time.Second)

	require.GreaterOrEqual(t, sv.peoplePasses.Load(), int64(2), "events after the window still run a pass")
	require.LessOrEqual(t, sv.peoplePasses.Load(), int64(time.Since(start)/time.Second)+1)
}

// With no outside events, the notify after the loop's own write must not
// schedule a second pass once the cooldown ends.
func TestPeopleLoopIgnoresItsOwnNotify(t *testing.T) {
	t.Parallel()
	database, _, _, _ := seedTagEdge(t)
	sv, _, writes := startPeopleLoop(t, database, 200*time.Millisecond)

	require.Eventually(t, func() bool { return writes.Load() == 1 }, testutil.Timeout(t, 5*time.Second), 10*time.Millisecond)
	time.Sleep(time.Second)

	require.Equal(t, int64(1), sv.peoplePasses.Load())
	require.Equal(t, int64(1), writes.Load())
}

// An edge rejected between the read and the write must not leave, or bring
// back, the rows the stale diff was computed from.
func TestApplyStaleLineageDiff(t *testing.T) {
	ctx := context.Background()
	database, master, export, edge := seedTagEdge(t)
	compute := func() (diff tags.LineageDiff) {
		require.NoError(t, database.ReadTx(ctx, func(q *sqlcgen.Queries) (err error) {
			diff, err = tags.ComputeLineageDiff(ctx, q)
			return err
		}))
		return diff
	}
	apply := func(diff tags.LineageDiff) {
		require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
			_, err := tags.ApplyLineageDiffTx(ctx, q, diff)
			return err
		}))
	}
	setState := func(state string) {
		_, err := database.ExecInTx(ctx, "UPDATE media_edges SET review_state = ?, reviewed_at = unixepoch() WHERE id = ?", state, edge)
		require.NoError(t, err)
	}

	// A stale insert.
	insert := compute()
	require.False(t, insert.Empty())
	setState("REJECTED")
	apply(insert)
	require.NotContains(t, nodeTags(t, database, export), "beach")

	// A stale delete: the edge is confirmed again before the write.
	setState("CONFIRMED")
	apply(compute())
	setState("REJECTED")
	remove := compute()
	require.False(t, remove.Empty())
	setState("CONFIRMED")
	apply(remove)
	require.Contains(t, nodeTags(t, database, export), "beach")
	require.Contains(t, nodeTags(t, database, master), "beach")
	require.True(t, compute().Empty())
}

// Each branch of PeopleRefreshPending must say yes exactly while the refresh
// has something to do.
func TestPeopleRefreshPendingMatchesRefresh(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	loc := seedLocation(t, database, "TIER2_EXPORTS", false)
	master := seedNode(t, database, loc, "/m/master.mov").ID
	child := seedNode(t, database, loc, "/m/child.mp4").ID
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := database.ExecInTx(ctx, query, args...)
		require.NoError(t, err)
	}
	pending := func() bool {
		t.Helper()
		n, err := database.Reader.PeopleRefreshPending(ctx)
		require.NoError(t, err)
		return n != 0
	}
	check := func(name string) {
		t.Helper()
		require.True(t, pending(), name)
		var changed bool
		require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) (err error) {
			changed, err = refreshPeopleLineageTx(ctx, q)
			return err
		}))
		require.True(t, changed || name == "empty cluster", name)
		require.False(t, pending(), name+": still pending after the refresh")
	}
	require.False(t, pending())

	exec(`INSERT INTO media_edges (source_node_id, target_node_id, relationship_type, confidence, tier, review_state, resolver)
	      VALUES (?, ?, 'PROXY_OF', 1, 1, 'AUTO_ACCEPTED', 'test')`, master, child)
	require.False(t, pending())
	exec(`INSERT INTO node_people (node_id, person_name, source) VALUES (?, 'Alice', 'user')`, child)
	check("missing lineage row")
	exec(`DELETE FROM node_people WHERE node_id = ? AND source = 'user'`, child)
	check("stale lineage row")

	exec(`INSERT INTO face_clusters (person_name, hidden, n, embedding_sum) VALUES (NULL, 0, 0, x'00')`)
	check("empty cluster")

	exec(`INSERT INTO face_clusters (person_name, hidden, n, embedding_sum) VALUES ('Bob', 0, 1, x'00')`)
	exec(`INSERT INTO face_appearances (node_id, cluster_id, state, best_score, embedding, model, best_frame_ms, x1, y1, x2, y2, first_ms, last_ms, frames, assigned_by)
	      SELECT ?, id, 'ASSIGNED', 1, x'00', 'm', 0, 0, 0, 1, 1, 0, 0, 1, 'auto' FROM face_clusters WHERE person_name = 'Bob'`, master)
	check("missing face and proxy rows")
	exec(`DELETE FROM node_people WHERE source = 'faces_proxy'`)
	check("missing proxy row")
	// The child has its own face of Bob under the proxy row: dropping the
	// edge must leave it with its own row after one refresh.
	exec(`INSERT INTO face_appearances (node_id, cluster_id, state, best_score, embedding, model, best_frame_ms, x1, y1, x2, y2, first_ms, last_ms, frames, assigned_by)
	      SELECT ?, id, 'ASSIGNED', 1, x'00', 'm', 0, 0, 0, 1, 1, 0, 0, 1, 'auto' FROM face_clusters WHERE person_name = 'Bob'`, child)
	require.False(t, pending())
	exec(`UPDATE media_edges SET review_state = 'REJECTED', reviewed_at = unixepoch()`)
	check("stale proxy row")
	rows, err := database.Reader.ListNodePeople(ctx, child)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "faces", rows[0].Source)
	exec(`UPDATE face_clusters SET hidden = 1 WHERE person_name = 'Bob'`)
	check("stale face row")
}
