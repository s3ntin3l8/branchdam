package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/agent"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

const agentEventNodeUUID = "0198abcd-0000-7000-8000-0000000000aa"

func (f *procFixture) enqueue(uuid, eventType, payload string) int64 {
	f.t.Helper()
	var id int64
	f.tx(func(ctx context.Context, q *sqlcgen.Queries) error {
		ev, err := q.EnqueueAgentEvent(ctx, sqlcgen.EnqueueAgentEventParams{
			EventUuid: uuid, AgentID: "workstation-1", EventType: eventType, PayloadJson: payload,
		})
		id = ev.ID
		return err
	})
	return id
}

// drain runs one pass. A nil guard makes a node create fail retryably, and
// with one retry allowed that failure is permanent.
func (f *procFixture) drain(guard *storage.Guard) agent.DrainStats {
	f.t.Helper()
	d := agent.NewDrainer(f.srv.db, guard, slog.Default())
	d.SetMaxRetries(1)
	stats, err := d.ProcessPending(context.Background(), 10)
	if err != nil {
		f.t.Fatal(err)
	}
	return stats
}

func (f *procFixture) eventRow(uuid string) sqlcgen.GetAgentEventByUUIDAndAgentRow {
	f.t.Helper()
	row, err := f.srv.db.Reader.GetAgentEventByUUIDAndAgent(context.Background(),
		sqlcgen.GetAgentEventByUUIDAndAgentParams{EventUuid: uuid, AgentID: "workstation-1"})
	if err != nil {
		f.t.Fatal(err)
	}
	return row
}

func TestProcessingAgentEventFailureListAndRequeue(t *testing.T) {
	t.Parallel()
	f := newProcFixture(t, nil)
	payload := fmt.Sprintf(`{"nodeUuid":%q,"filePath":%q,"sizeBytes":1}`, agentEventNodeUUID, f.root+"/new.mp4")
	id := f.enqueue("ev-1", agent.EventNodeCreated, payload)
	if stats := f.drain(nil); stats.Failed != 1 {
		t.Fatalf("stats = %+v, want one failure", stats)
	}

	got := f.list("")
	if got.Total != 1 || got.Counts[db.WorkerAgentEvents] != 1 || len(got.Items) != 1 {
		t.Fatalf("list = %+v", got)
	}
	item := got.Items[0]
	if item.Worker != db.WorkerAgentEvents || item.EventID != id || item.AgentID != "workstation-1" ||
		item.EventType != agent.EventNodeCreated || item.Error == "" || item.Attempts != 1 ||
		item.LastAttemptAt == nil || item.Superseded {
		t.Fatalf("item = %+v", item)
	}
	if byAsset := f.list("?assetId=1"); byAsset.Total != 0 || len(byAsset.Items) != 0 {
		t.Fatalf("asset filter = %+v, want no agent events", byAsset)
	}

	req := adminReq(http.MethodPost, "/api/v1/processing/retry", []byte(`{"worker":"agentEvents"}`))
	req.Header.Set("X-Authentik-Username", "viewer")
	req.Header.Set("X-Authentik-Groups", "staff")
	if rr := serve(f.srv, req); rr.Code != http.StatusForbidden {
		t.Fatalf("non-admin status = %d, want 403", rr.Code)
	}
	if f.eventRow("ev-1").Status != "FAILED" || f.retryAudits() != 0 {
		t.Fatal("non-admin request changed state")
	}

	if n := f.retry(fmt.Sprintf(`{"worker":"agentEvents","eventId":%d}`, id)); n != 1 {
		t.Fatalf("requeued = %d, want 1", n)
	}
	row := f.eventRow("ev-1")
	if row.Status != "PENDING" || row.RetryCount != 0 || row.NextAttemptAt != 0 || row.ProcessedAt.Valid {
		t.Fatalf("row = %+v", row)
	}
	if f.retryAudits() != 1 {
		t.Fatal("no audit row for the requeue")
	}

	guard := storage.NewGuard([]storage.Location{{ID: f.loc, Name: "archive", RootPath: f.root, Tier: "TIER3_MASTER_ARCHIVE"}})
	if stats := f.drain(guard); stats.Processed != 1 {
		t.Fatalf("stats = %+v, want the requeued event processed", stats)
	}
	if _, err := f.srv.db.Reader.GetMediaNodeByUUID(context.Background(), agentEventNodeUUID); err != nil {
		t.Fatalf("node not created: %v", err)
	}
}

// An old move must not be replayed over a newer one from the same device.
func TestProcessingAgentEventSupersededMoveStaysFailed(t *testing.T) {
	t.Parallel()
	f := newProcFixture(t, nil)
	move, err := json.Marshal(map[string]string{"nodeUuid": agentEventNodeUUID, "newFilePath": "/x"})
	if err != nil {
		t.Fatal(err)
	}
	old := f.enqueue("old", agent.EventNodeMoved, string(move))
	broken := f.enqueue("broken", agent.EventNodeMoved, `{not json`)
	f.enqueue("new", agent.EventPathRebased, string(move))
	f.tx(func(ctx context.Context, q *sqlcgen.Queries) error {
		for _, id := range []int64{old, broken} {
			if err := q.MarkAgentEventFailed(ctx, sqlcgen.MarkAgentEventFailedParams{ID: id}); err != nil {
				return err
			}
		}
		return q.MarkAgentEventProcessed(ctx, f.eventRow("new").ID)
	})

	got := f.list("?worker=agentEvents")
	if len(got.Items) != 2 || !got.Items[0].Superseded || got.Items[1].Superseded {
		t.Fatalf("list = %+v, want only the old move superseded", got.Items)
	}
	if n := f.retry(`{"worker":"agentEvents"}`); n != 1 {
		t.Fatalf("requeued = %d, want the other row only", n)
	}
	if f.eventRow("old").Status != "FAILED" || f.eventRow("broken").Status != "PENDING" {
		t.Fatal("wrong row re-queued")
	}
}

func TestProcessingRetryRejectsMismatchedID(t *testing.T) {
	t.Parallel()
	f := newProcFixture(t, nil)
	for _, body := range []string{`{"worker":"agentEvents","assetId":1}`, `{"worker":"ocr","eventId":1}`} {
		rr := serve(f.srv, adminReq(http.MethodPost, "/api/v1/processing/retry", []byte(body)))
		if rr.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s: status = %d, want 422", body, rr.Code)
		}
	}
}

// Changes made outside the queue supersede too, and a re-queued event is
// checked again when the drainer applies it.
func TestProcessingAgentEventSupersededOutsideQueue(t *testing.T) {
	t.Parallel()
	f := newProcFixture(t, nil)
	n := f.node(nil)
	payload := fmt.Sprintf(`{"nodeUuid":%q,"newFilePath":%q}`, n.NodeUuid, f.root+"/stale.mp4")
	failed := func(uuid, eventType string) int64 {
		id := f.enqueue(uuid, eventType, payload)
		f.tx(func(ctx context.Context, q *sqlcgen.Queries) error {
			return q.MarkAgentEventFailed(ctx, sqlcgen.MarkAgentEventFailedParams{ID: id})
		})
		return id
	}
	move := failed("move", agent.EventNodeMoved)
	del := failed("delete", agent.EventNodeDeleted)
	if got := f.list(""); got.Items[0].Superseded || got.Items[1].Superseded {
		t.Fatalf("list = %+v, want nothing superseded yet", got.Items)
	}
	if n := f.retry(fmt.Sprintf(`{"worker":"agentEvents","eventId":%d}`, move)); n != 1 {
		t.Fatalf("requeued = %d, want 1", n)
	}

	// What /agent/rebase and a web restore leave behind, after the failure.
	if _, err := f.srv.db.ExecInTx(context.Background(),
		`INSERT INTO node_path_history (node_id, file_path, replaced_at) VALUES (?, '/old', unixepoch() + 60)`, n.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.srv.db.ExecInTx(context.Background(),
		`INSERT INTO actor_audit (actor_kind, actor_name, event, resource_type, resource_id, details_json, created_at)
		 VALUES ('user', 'admin', 'asset.restored', 'asset', CAST(? AS TEXT), '{}', unixepoch() + 60)`, n.ID); err != nil {
		t.Fatal(err)
	}
	if requeued := f.retry(fmt.Sprintf(`{"worker":"agentEvents","eventId":%d}`, del)); requeued != 0 {
		t.Fatalf("requeued = %d, want the delete left alone", requeued)
	}
	guard := storage.NewGuard([]storage.Location{{ID: f.loc, Name: "archive", RootPath: f.root, Tier: "TIER3_MASTER_ARCHIVE"}})
	if stats := f.drain(guard); stats.Failed != 1 {
		t.Fatalf("stats = %+v, want the re-queued move refused", stats)
	}
	if row := f.eventRow("move"); row.Status != "FAILED" || row.ErrorLog.String != agent.ErrSupersededEvent.Error() {
		t.Fatalf("row = %+v", row)
	}
	if after, err := f.srv.db.Reader.GetMediaNodeByUUID(context.Background(), n.NodeUuid); err != nil || after.FilePath != n.FilePath {
		t.Fatalf("path = %q, err=%v; the stale move was applied", after.FilePath, err)
	}
}

// A node created after the event failed is newer than a stale delete or move.
func TestProcessingAgentEventSupersededByLaterCreate(t *testing.T) {
	t.Parallel()
	for _, eventType := range []string{agent.EventNodeDeleted, agent.EventNodeMoved} {
		for _, via := range []string{"queue", "rebase"} {
			t.Run(eventType+"/"+via, func(t *testing.T) {
				t.Parallel()
				f := newProcFixture(t, nil)
				stale := fmt.Sprintf(`{"nodeUuid":%q,"scope":"everywhere","newFilePath":%q}`, agentEventNodeUUID, f.root+"/stale.mp4")
				id := f.enqueue("stale", eventType, stale)
				if stats := f.drain(nil); stats.Failed != 1 {
					t.Fatalf("stats = %+v, want one failure", stats)
				}

				if via == "queue" {
					f.enqueue("create", agent.EventNodeCreated, fmt.Sprintf(`{"nodeUuid":%q,"filePath":%q,"sizeBytes":1}`, agentEventNodeUUID, f.root+"/new.mp4"))
					guard := storage.NewGuard([]storage.Location{{ID: f.loc, Name: "archive", RootPath: f.root, Tier: "TIER3_MASTER_ARCHIVE"}})
					if stats := f.drain(guard); stats.Processed != 1 {
						t.Fatalf("stats = %+v, want the create processed", stats)
					}
				} else {
					// What the unknown-UUID branch of /agent/rebase leaves.
					n := f.node(nil)
					f.exec(`UPDATE media_nodes SET node_uuid = ?, created_at = unixepoch() + 60 WHERE id = ?`, agentEventNodeUUID, n.ID)
				}

				if got := f.list("?worker=agentEvents"); !got.Items[0].Superseded {
					t.Fatalf("item = %+v, want superseded", got.Items[0])
				}
				if n := f.retry(fmt.Sprintf(`{"worker":"agentEvents","eventId":%d}`, id)); n != 0 {
					t.Fatalf("requeued = %d, want 0", n)
				}
			})
		}
	}
}

// A web restore or a later web trash is newer than a stale move.
func TestProcessingAgentEventMoveSupersededByWebTrashState(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]string{
		"restore": `INSERT INTO actor_audit (actor_kind, actor_name, event, resource_type, resource_id, details_json, created_at)
			VALUES ('user', 'admin', 'asset.restored', 'asset', CAST(? AS TEXT), '{}', unixepoch() + 60)`,
		"trash": `INSERT INTO node_trash_times (node_id, trashed_at) VALUES (?, unixepoch() + 60)`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newProcFixture(t, nil)
			n := f.node(nil)
			id := f.enqueue("move", agent.EventNodeMoved, fmt.Sprintf(`{"nodeUuid":%q,"newFilePath":"/x"}`, n.NodeUuid))
			f.tx(func(ctx context.Context, q *sqlcgen.Queries) error {
				return q.MarkAgentEventFailed(ctx, sqlcgen.MarkAgentEventFailedParams{ID: id})
			})
			f.exec(change, n.ID)
			if requeued := f.retry(`{"worker":"agentEvents"}`); requeued != 0 {
				t.Fatalf("requeued = %d, want 0", requeued)
			}
		})
	}
}

// A device restore or an out-of-band move overtakes a failed move or delete.
func TestProcessingAgentEventSupersededByRestoreOrMove(t *testing.T) {
	t.Parallel()
	const (
		processedRestore = `UPDATE event_queue SET status = 'PROCESSED', processed_at = unixepoch() WHERE event_uuid = 'restore' AND ? > 0`
		auditedRestore   = `INSERT INTO actor_audit (actor_kind, actor_name, event, resource_type, resource_id, details_json, created_at)
			VALUES ('machine', 'd', 'agent.restore_applied', 'asset', CAST(? AS TEXT), '{}', unixepoch() + 60)`
		rebased = `INSERT INTO node_path_history (node_id, file_path, replaced_at) VALUES (?, '/old', unixepoch() + 60)`
	)
	for name, tc := range map[string]struct{ eventType, change string }{
		"move then processed restore":    {agent.EventNodeMoved, processedRestore},
		"move then audited restore":      {agent.EventNodeMoved, auditedRestore},
		"delete then out-of-band rebase": {agent.EventNodeDeleted, rebased},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newProcFixture(t, nil)
			n := f.node(nil)
			payload := fmt.Sprintf(`{"nodeUuid":%q,"newFilePath":"/x","scope":"everywhere"}`, n.NodeUuid)
			id := f.enqueue("stale", tc.eventType, payload)
			f.tx(func(ctx context.Context, q *sqlcgen.Queries) error {
				return q.MarkAgentEventFailed(ctx, sqlcgen.MarkAgentEventFailedParams{ID: id})
			})
			f.enqueue("restore", agent.EventNodeRestored, payload)
			f.exec(tc.change, n.ID)
			if requeued := f.retry(fmt.Sprintf(`{"worker":"agentEvents","eventId":%d}`, id)); requeued != 0 {
				t.Fatalf("requeued = %d, want 0", requeued)
			}
		})
	}
}

// The audit row of a restore queued before the failed move does not overtake
// it, even when that restore ran after the failure.
func TestProcessingAgentEventNotSupersededByOlderRestore(t *testing.T) {
	t.Parallel()
	f := newProcFixture(t, nil)
	n := f.node(nil)
	payload := fmt.Sprintf(`{"nodeUuid":%q,"newFilePath":"/x"}`, n.NodeUuid)
	f.enqueue("restore", agent.EventNodeRestored, payload)
	id := f.enqueue("move", agent.EventNodeMoved, payload)
	f.tx(func(ctx context.Context, q *sqlcgen.Queries) error {
		return q.MarkAgentEventFailed(ctx, sqlcgen.MarkAgentEventFailedParams{ID: id})
	})
	f.exec(`UPDATE event_queue SET status = 'PROCESSED', processed_at = unixepoch() + 60 WHERE event_uuid = 'restore'`)
	f.exec(`INSERT INTO actor_audit (actor_kind, actor_name, event, resource_type, resource_id, details_json, created_at)
		SELECT 'machine', 'd', 'agent.restore_applied', 'asset', CAST(? AS TEXT), '{}', processed_at
		FROM event_queue WHERE event_uuid = 'restore'`, n.ID)
	if requeued := f.retry(fmt.Sprintf(`{"worker":"agentEvents","eventId":%d}`, id)); requeued != 1 {
		t.Fatalf("requeued = %d, want 1", requeued)
	}
}

// Changes made by events older than the failed one are what it follows: a
// "Retry all" must not let the older event supersede the newer one.
func TestProcessingAgentEventNotSupersededByOlderEvent(t *testing.T) {
	t.Parallel()
	f := newProcFixture(t, nil)
	stale := fmt.Sprintf(`{"nodeUuid":%q,"scope":"everywhere"}`, agentEventNodeUUID)
	create := f.enqueue("create", agent.EventNodeCreated, fmt.Sprintf(`{"nodeUuid":%q,"filePath":%q,"sizeBytes":1}`, agentEventNodeUUID, f.root+"/new.mp4"))
	del := f.enqueue("delete", agent.EventNodeDeleted, stale)
	f.tx(func(ctx context.Context, q *sqlcgen.Queries) error {
		for _, id := range []int64{create, del} {
			if err := q.MarkAgentEventFailed(ctx, sqlcgen.MarkAgentEventFailedParams{ID: id}); err != nil {
				return err
			}
		}
		return nil
	})
	// Both failed a while ago, so the create's node is newer than the failure.
	f.exec(`UPDATE event_queue SET processed_at = processed_at - 60`)
	if n := f.retry(`{"worker":"agentEvents"}`); n != 2 {
		t.Fatalf("requeued = %d, want 2", n)
	}
	guard := storage.NewGuard([]storage.Location{{ID: f.loc, Name: "archive", RootPath: f.root, Tier: "TIER3_MASTER_ARCHIVE"}})
	if stats := f.drain(guard); stats.Processed != 2 {
		t.Fatalf("stats = %+v, delete row = %+v, want both processed", stats, f.eventRow("delete"))
	}
}

func (f *procFixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.srv.db.ExecInTx(context.Background(), query, args...); err != nil {
		f.t.Fatal(err)
	}
}
