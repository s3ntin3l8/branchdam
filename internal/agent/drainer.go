package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/cameramodel"
	"github.com/s3ntin3l8/branchdam/internal/captureoffset"
	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/hashing"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// DefaultDrainInterval is how often Start polls event_queue for newly
// PENDING rows between passes, when the caller doesn't override it. DrainAll
// itself drains the queue to empty and returns; nothing keeps polling once
// it does, until the next tick -- an idle tick costs one indexed COUNT
// query (CountPendingAgentEvents), so a short default is cheap.
const DefaultDrainInterval = 2 * time.Second

// Drainer processes PENDING rows in event_queue oldest-first and applies
// the corresponding state changes to media_nodes and media_edges.
type Drainer struct {
	db         *db.DB
	guard      *storage.Guard
	log        *slog.Logger
	maxRetries int
	mu         sync.Mutex

	// now is the clock retry scheduling reads: both the "is this row due"
	// cutoff and the next_attempt_at a retryable failure is deferred to.
	// clock.Now by default; tests inject a fake one via WithClock.
	now func() time.Time

	// nudge, if set, is called once after a drain pass (ProcessPending)
	// commits at least one event, mirroring pipeline.ScanDeps.Nudge --
	// without it a connected SPA never learns an agent event changed
	// anything. engine, if set, resolves lineage edges for every node an
	// agent event freshly inserts (EVENT_NODE_CREATED, and
	// EVENT_PATH_REBASED's unknown-node-uuid branch), the same join point
	// pipeline.resolveEdgesForBatch is for scanned nodes -- without it an
	// agent-created node sits graph_status='UNLINKED' forever. Both nil by
	// default (existing NewDrainer call sites, mostly tests, are
	// unaffected); set via WithNudge/WithEngine.
	nudge         func()
	engine        *graph.Engine
	immichScanner ImmichScanner
	cameraNames   func() *cameramodel.Names

	wg        sync.WaitGroup
	startOnce sync.Once
}

// ImmichScanner defines the client interface for triggering external library scans.
type ImmichScanner interface {
	TriggerScan(ctx context.Context) error
}

// DrainerOption configures optional Drainer behavior not every caller
// needs -- see NewDrainer.
type DrainerOption func(*Drainer)

// WithNudge sets the callback ProcessPending calls after a pass commits at
// least one event. Typically hub.Broadcast (internal/sse).
func WithNudge(nudge func()) DrainerOption {
	return func(d *Drainer) { d.nudge = nudge }
}

// WithEngine sets the graph.Engine used to resolve lineage edges for nodes
// an agent event freshly inserts.
func WithEngine(engine *graph.Engine) DrainerOption {
	return func(d *Drainer) { d.engine = engine }
}

// WithClock overrides the clock used for event retry scheduling
// (next_attempt_at). Tests use it to step through a long backoff schedule
// without sleeping.
func WithClock(now func() time.Time) DrainerOption {
	return func(d *Drainer) {
		if now != nil {
			d.now = now
		}
	}
}

// WithImmichScanner sets the ImmichScanner client used to trigger library rescans on asset deletion.
func WithImmichScanner(scanner ImmichScanner) DrainerOption {
	return func(d *Drainer) { d.immichScanner = scanner }
}

// WithCameraNames supplies the live camera name table. Without it a device's
// camera model is stored under the built-in defaults only.
func WithCameraNames(names func() *cameramodel.Names) DrainerOption {
	return func(d *Drainer) { d.cameraNames = names }
}

// NewDrainer creates an agent event queue drainer. guard and log may be
// nil (log defaults to discarding); opts are typically WithNudge and/or
// WithEngine in production, omitted in tests that only need
// ProcessPending/DrainAll's own return value.
func NewDrainer(database *db.DB, guard *storage.Guard, log *slog.Logger, opts ...DrainerOption) *Drainer {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	d := &Drainer{
		db:         database,
		guard:      guard,
		log:        log,
		maxRetries: DefaultMaxRetries,
		now:        clock.Now,
	}
	for _, opt := range opts {
		opt(d)
	}
	return d
}

// Start begins the background drain loop and returns immediately: a
// ticker fires DrainAll every interval (DefaultDrainInterval if <= 0) until
// ctx is cancelled. A second call is a no-op and logs a warning, mirroring
// pipeline.WatcherSupervisor.Start/SweeperSupervisor.Start. Unlike a sweep
// pass, a drain pass needs no context.WithoutCancel escape hatch to shut
// down cleanly: DrainAll processes one event per transaction and checks
// ctx.Err() between each, so cancellation lands it between events rather
// than aborting one mid-write.
func (d *Drainer) Start(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = DefaultDrainInterval
	}
	started := false
	d.startOnce.Do(func() {
		started = true
		d.wg.Add(1)
		go func() {
			defer d.wg.Done()
			d.run(ctx, interval)
		}()
	})
	if !started {
		d.log.Warn("agent: Drainer.Start called after the first start; ignoring")
	}
}

// Wait blocks until the background drain loop started by Start has
// returned -- called during shutdown, after ctx is cancelled, before
// pool.Drain and db.Close (see main.go), mirroring
// WatcherSupervisor.Wait/SweeperSupervisor.Wait. A no-op if Start was never
// called.
func (d *Drainer) Wait() { d.wg.Wait() }

func (d *Drainer) run(ctx context.Context, interval time.Duration) {
	// An immediate pass before the ticker's first tick, so an event
	// enqueued right before/during startup isn't left PENDING for up to a
	// full interval before it's first considered. Suggested by Hermes on
	// #189.
	if _, err := d.DrainAll(ctx); err != nil && ctx.Err() == nil {
		d.log.Warn("agent: drain pass failed", "err", err)
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := d.DrainAll(ctx); err != nil && ctx.Err() == nil {
				d.log.Warn("agent: drain pass failed", "err", err)
			}
		}
	}
}

// SetMaxRetries overrides the default number of attempts (DefaultMaxRetries)
// a retryable event gets before it is marked FAILED.
func (d *Drainer) SetMaxRetries(n int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if n <= 0 {
		n = 1
	}
	d.maxRetries = n
}

// ProcessPending claims up to batchSize due PENDING rows oldest-first and
// applies them. A row is due once its next_attempt_at has passed; a fresh
// row is due immediately. Malformed payloads and poison-pill events are
// marked FAILED with error_log and never crash the worker or block the queue
// head. A retryable failure is deferred by RetryDelay(attempts) and marked
// FAILED only once maxRetries attempts are spent.
func (d *Drainer) ProcessPending(ctx context.Context, batchSize int) (DrainStats, error) {
	if batchSize <= 0 {
		batchSize = 50
	}

	start := clock.Real()
	var stats DrainStats

	var events []sqlcgen.ListPendingAgentEventsRow
	err := d.db.ReadTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		events, err = q.ListPendingAgentEvents(ctx, sqlcgen.ListPendingAgentEventsParams{
			NowUnix:    d.now().Unix(),
			BatchLimit: int64(batchSize),
		})
		return err
	})
	if err != nil {
		return stats, fmt.Errorf("list pending agent events: %w", err)
	}

	if len(events) == 0 {
		stats.Duration = time.Since(start)
		return stats, nil
	}

	d.mu.Lock()
	maxRetries := d.maxRetries
	d.mu.Unlock()

	for _, ev := range events {
		if err := ctx.Err(); err != nil {
			stats.Duration = time.Since(start)
			return stats, err
		}

		var resolveNodeID int64
		// Per-event move log + post-commit hooks: file moves made while
		// applying the event (trash) are real renames a rollback cannot
		// revert, and external side effects (Immich rescan) must not fire
		// for an event whose transaction did not commit.
		evCtx, moves := pipeline.WithMoveLog(ctx)
		hooks := &afterCommitHooks{}
		evCtx = context.WithValue(evCtx, afterCommitKey{}, hooks)
		processErr := d.db.InTx(evCtx, func(q *sqlcgen.Queries) error {
			id, err := d.applyEvent(evCtx, q, ev)
			if err != nil {
				return err
			}
			resolveNodeID = id
			return q.MarkAgentEventProcessed(evCtx, ev.ID)
		})
		if processErr != nil {
			// The tx rolled back (an apply step, MarkAgentEventProcessed or the
			// commit itself failed): put any trashed files back so disk and DB
			// agree again.
			moves.Undo(d.guard, d.log)
		} else {
			hooks.run(ctx)
		}

		if processErr == nil {
			stats.Processed++
			// Resolution runs in its own transaction, after the event's
			// commits -- graph.Engine.ResolveAndCommit opens its own
			// db.InTx internally and this repo's writer pool is a single
			// connection (docs/schema.md fix #7), so it cannot run nested
			// inside the InTx above. Mirrors
			// pipeline.resolveEdgesForBatch's same after-commit call.
			// Failure here is logged, not fatal to the event: the create/
			// rebase itself already succeeded and committed. If the node
			// remains UNLINKED (e.g. its master hasn't arrived yet),
			// ResolveDependents re-evaluates it when a matching master
			// later commits via scan, watcher, upload, or agent.
			if resolveNodeID != 0 && d.engine != nil {
				node, err := d.db.Reader.GetMediaNodeByID(ctx, resolveNodeID)
				if err != nil {
					d.log.Warn("agent: re-fetch agent-created node for resolution", "nodeID", resolveNodeID, "err", err)
				} else {
					gNode := graph.ToNode(node)
					if _, _, err := d.engine.ResolveAndCommit(ctx, gNode); err != nil {
						d.log.Warn("agent: resolve edges for agent-created node", "nodeID", resolveNodeID, "err", err)
					}
					if _, err := d.engine.ResolveDependents(ctx, gNode, nil); err != nil {
						d.log.Warn("agent: resolve dependents for agent-created node", "nodeID", resolveNodeID, "err", err)
					}
				}
			}
			continue
		}

		// Handle error: check if fatal poison-pill or exceeded retry limit.
		// ErrArchivedNode, ErrTrashedNode and ErrWouldCreateCycle join the
		// fatal set for the same reason as the rest: retrying doesn't
		// change the outcome -- an ARCHIVED or TRASHED node doesn't change
		// state by itself and the graph doesn't un-cycle itself.
		isFatal := errors.Is(processErr, ErrMalformedPayload) ||
			errors.Is(processErr, ErrUnknownEventType) ||
			errors.Is(processErr, ErrInvalidNodeUUID) ||
			errors.Is(processErr, ErrReadOnlyRebase) ||
			errors.Is(processErr, ErrArchivedNode) ||
			errors.Is(processErr, ErrTrashedNode) ||
			errors.Is(processErr, ErrWouldCreateCycle) ||
			errors.Is(processErr, ErrVirtualPathNotVirtual) ||
			errors.Is(processErr, ErrCrossAgentCollision) ||
			errors.Is(processErr, ErrNotNodeOwner) ||
			errors.Is(processErr, ErrHashConflict) ||
			strings.Contains(processErr.Error(), "constraint failed")

		attempts := int(ev.RetryCount) + 1

		if isFatal || attempts >= maxRetries {
			d.log.Warn("agent: event failed permanently",
				"eventID", ev.ID, "eventUUID", ev.EventUuid, "eventType", ev.EventType, "attempts", attempts, "err", processErr)

			// Mark FAILED with error_log in its own transaction so queue head unblocks.
			if err := d.db.InTx(ctx, func(q *sqlcgen.Queries) error {
				return q.MarkAgentEventFailed(ctx, sqlcgen.MarkAgentEventFailedParams{
					ID:       ev.ID,
					ErrorLog: sql.NullString{String: processErr.Error(), Valid: true},
				})
			}); err != nil {
				d.log.Error("agent: failed to mark event FAILED in db", "eventID", ev.ID, "err", err)
			}
			stats.Failed++
		} else {
			delay := RetryDelay(attempts)
			d.log.Warn("agent: transient event error, will retry",
				"eventID", ev.ID, "eventUUID", ev.EventUuid, "eventType", ev.EventType, "attempts", attempts, "retryIn", delay, "err", processErr)

			// Persist the retry count and the deferral in the DB so the
			// backoff survives crashes and restarts: the row is skipped by
			// ListPendingAgentEvents until next_attempt_at has passed.
			if err := d.db.InTx(ctx, func(q *sqlcgen.Queries) error {
				return q.ScheduleAgentEventRetry(ctx, sqlcgen.ScheduleAgentEventRetryParams{
					ID:            ev.ID,
					ErrorLog:      sql.NullString{String: processErr.Error(), Valid: true},
					NextAttemptAt: d.now().Add(delay).Unix(),
				})
			}); err != nil {
				d.log.Error("agent: failed to increment event retry in db", "eventID", ev.ID, "err", err)
			}
		}
	}

	// Nudge once per batch, not per event -- sse.Hub.Broadcast is already a
	// coalescing signal (internal/sse's own doc comment), so per-event
	// calls would be harmless but wasteful. Only fires when the batch
	// actually changed visible state (Processed > 0): a FAILED event
	// changes nothing in media_nodes/media_edges, so nudging on
	// failures-only would trigger a client refetch for no reason.
	if d.nudge != nil && stats.Processed > 0 {
		d.nudge()
	}

	stats.Duration = time.Since(start)
	return stats, nil
}

// DrainAll processes due events until none are left or ctx is cancelled.
// Rows deferred by a retry backoff stay PENDING and are picked up by a
// later pass once their next_attempt_at has passed (Start's ticker).
func (d *Drainer) DrainAll(ctx context.Context) (DrainStats, error) {
	var totalStats DrainStats
	start := clock.Real()

	for {
		if err := ctx.Err(); err != nil {
			totalStats.Duration = time.Since(start)
			return totalStats, err
		}

		var pendingCount int64
		err := d.db.ReadTx(ctx, func(q *sqlcgen.Queries) error {
			var err error
			pendingCount, err = q.CountDueAgentEvents(ctx, d.now().Unix())
			return err
		})
		if err != nil {
			totalStats.Duration = time.Since(start)
			return totalStats, err
		}

		if pendingCount == 0 {
			break
		}

		stats, err := d.ProcessPending(ctx, 100)
		if err != nil {
			totalStats.Duration = time.Since(start)
			return totalStats, err
		}

		totalStats.Processed += stats.Processed
		totalStats.Failed += stats.Failed

		if stats.Processed == 0 && stats.Failed == 0 {
			// Every due row failed transiently and was deferred (or the
			// deferral itself could not be written): nothing more to do
			// this pass. Stopping here, rather than looping, keeps a row
			// whose ScheduleAgentEventRetry write failed from spinning.
			break
		}
	}

	totalStats.Duration = time.Since(start)
	return totalStats, nil
}

// applyEvent applies ev and returns the ID of a media_nodes row to resolve
// after the commit: one it freshly inserted, or the panorama an edge was
// attached to (applyEdgeAttached) -- 0 for anything else (an idempotent
// no-op, a move/delete, or a rebase of an already-known node). The
// caller (ProcessPending) uses that ID to resolve lineage edges through
// graph.Engine after this transaction commits.
func (d *Drainer) applyEvent(ctx context.Context, q *sqlcgen.Queries, ev sqlcgen.ListPendingAgentEventsRow) (int64, error) {
	switch ev.EventType {
	case EventNodeCreated:
		return d.applyNodeCreated(ctx, q, ev)
	case EventEdgeAttached:
		return d.applyEdgeAttached(ctx, q, ev)
	case EventNodeMoved:
		return 0, d.applyNodeMoved(ctx, q, ev)
	case EventNodeDeleted:
		return 0, d.applyNodeDeleted(ctx, q, ev)
	case EventNodeRestored:
		return 0, d.applyNodeRestored(ctx, q, ev)
	case EventPathRebased:
		return d.applyPathRebased(ctx, q, ev)
	case EventVirtualNodeCreated:
		return d.applyVirtualNodeCreated(ctx, q, ev)
	default:
		return 0, fmt.Errorf("%w: %s", ErrUnknownEventType, ev.EventType)
	}
}

// resolveAgentUserID looks up the device_pairings row for agentID and
// returns the paired user's ID. Returns 0 (NULL) when the pairing is
// missing, revoked, or has no linked user — the caller treats 0 as
// "no attribution" and writes NULL for uploaded_by_user_id.
func (d *Drainer) resolveAgentUserID(ctx context.Context, q *sqlcgen.Queries, agentID string) int64 {
	pairing, err := q.GetDevicePairingByAgentID(ctx, agentID)
	if err != nil {
		return 0
	}
	if pairing.RevokedAt.Valid || !pairing.UserID.Valid {
		return 0
	}
	return pairing.UserID.Int64
}

func (d *Drainer) applyNodeCreated(ctx context.Context, q *sqlcgen.Queries, ev sqlcgen.ListPendingAgentEventsRow) (int64, error) {
	var p NodeCreatedPayload
	if err := json.Unmarshal([]byte(ev.PayloadJson), &p); err != nil {
		return 0, fmt.Errorf("%w: unmarshal node created: %v", ErrMalformedPayload, err)
	}
	if !ValidNodeUUID(p.NodeUUID) {
		return 0, fmt.Errorf("%w: missing or malformed nodeUuid in node created payload", ErrInvalidNodeUUID)
	}
	if p.FilePath == "" {
		return 0, fmt.Errorf("%w: missing filePath in node created payload", ErrMalformedPayload)
	}
	if p.FullHash != nil && *p.FullHash != "" && !ValidFullHash(*p.FullHash) {
		return 0, fmt.Errorf("%w: fullHash must be 64 lowercase hex characters", ErrMalformedPayload)
	}

	// Idempotency: if node already exists with this node_uuid (or this
	// device's UUID was already aliased onto an existing node by an
	// earlier content dedup), it's a no-op success.
	if _, _, err := LookupNodeByUUID(ctx, q, ev.AgentID, p.NodeUUID); err == nil {
		return 0, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("lookup node by uuid: %w", err)
	}

	// Strict content dedup: if a live (non-ARCHIVED) node already has this full_hash,
	// skip insertion and succeed without creating a duplicate media node.
	// The device's UUID is recorded as an alias of the existing node so its
	// follow-up rebase / node-status / edge events still resolve; without
	// it the device holds a UUID the server never heard of and its rebase
	// collided with ux_media_nodes_live_full_hash on every attempt.
	if p.FullHash != nil && *p.FullHash != "" {
		// ByContentHash: an offer of bytes, so a rewritten node's ingest hash counts.
		if existing, err := q.GetMediaNodeByContentHash(ctx, p.FullHash); err == nil {
			d.log.Info("agent: content dedup — EVENT_NODE_CREATED aliased onto existing node",
				"incomingUuid", p.NodeUUID,
				"existingUuid", existing.NodeUuid,
				"existingPath", existing.FilePath,
				"fullHash", *p.FullHash)
			return 0, recordContentAlias(ctx, q, p.NodeUUID, existing.NodeUuid, ev.AgentID)
		} else if !errors.Is(err, sql.ErrNoRows) {
			return 0, fmt.Errorf("lookup node by full_hash: %w", err)
		}
	}

	// storage_location_id always comes from Guard.Resolve(FilePath), never
	// from the payload -- storage.Guard exposes no lookup-by-ID, so a
	// payload-supplied StorageLocationID is fundamentally unverifiable and
	// is ignored (see NodeCreatedPayload.StorageLocationID). A nil guard is
	// a server misconfiguration, not a poison-pill payload, so it's a
	// plain (non-fatal) error: the event stays PENDING/retries rather than
	// being marked FAILED for a problem the payload didn't cause.
	if d.guard == nil {
		return 0, fmt.Errorf("agent: storage guard not configured, deferring node create for %q", p.FilePath)
	}
	loc, cleanPath, err := d.guard.ResolveUntrusted(p.FilePath)
	if err != nil {
		return 0, fmt.Errorf("%w: file path %q is not usable: %v", ErrMalformedPayload, p.FilePath, err)
	}
	p.FilePath = cleanPath
	locID := loc.ID

	fileName := p.FileName
	if fileName == "" {
		fileName = filepath.Base(p.FilePath)
	}
	fileExt := p.FileExt
	if fileExt == "" {
		fileExt = filepath.Ext(p.FilePath)
	}

	var nullFastHash *string
	if p.FastHash != nil && *p.FastHash != "" {
		nullFastHash = p.FastHash
	}
	var nullFullHash *string
	if p.FullHash != nil && *p.FullHash != "" {
		nullFullHash = p.FullHash
	}

	var nullPhash sql.NullInt64
	if p.Phash != nil {
		nullPhash = sql.NullInt64{Int64: *p.Phash, Valid: true}
	}
	var nullCameraModel sql.NullString
	// The payload carries no camera make, so only a user entry (any make) can
	// rename it; the make-bound built-in defaults do not apply. This matches
	// what internal/cameranames makes of a node with no camera_make, so the
	// worker never flips it back. The device's own value is kept.
	var rawCameraModel string
	if p.CameraModel != nil && *p.CameraModel != "" {
		raw := strings.TrimSpace(*p.CameraModel)
		var names *cameramodel.Names
		if d.cameraNames != nil {
			names = d.cameraNames()
		}
		canonical := names.Name("", raw)
		if canonical != "" {
			nullCameraModel = sql.NullString{String: canonical, Valid: true}
		}
		if canonical != raw {
			rawCameraModel = raw
		}
	}
	var nullCameraSerial sql.NullString
	if p.CameraSerial != nil && *p.CameraSerial != "" {
		nullCameraSerial = sql.NullString{String: *p.CameraSerial, Valid: true}
	}
	var nullLensModel sql.NullString
	if p.LensModel != nil && *p.LensModel != "" {
		nullLensModel = sql.NullString{String: *p.LensModel, Valid: true}
	}
	var nullCapturedAt sql.NullInt64
	if p.CapturedAtUnix != nil {
		nullCapturedAt = sql.NullInt64{Int64: *p.CapturedAtUnix, Valid: true}
	}
	var nullOrigDocID sql.NullString
	if p.OriginalDocumentID != nil && *p.OriginalDocumentID != "" {
		nullOrigDocID = sql.NullString{String: *p.OriginalDocumentID, Valid: true}
	}
	var nullDocID sql.NullString
	if p.DocumentID != nil && *p.DocumentID != "" {
		nullDocID = sql.NullString{String: *p.DocumentID, Valid: true}
	}
	var nullDerivedFromID sql.NullString
	if p.DerivedFromID != nil && *p.DerivedFromID != "" {
		nullDerivedFromID = sql.NullString{String: *p.DerivedFromID, Valid: true}
	}
	var nullFilenameStem sql.NullString
	if p.FilenameStem != nil && *p.FilenameStem != "" {
		nullFilenameStem = sql.NullString{String: *p.FilenameStem, Valid: true}
	}

	var nullSourcePathHash *string
	if p.SourcePathHash != nil && *p.SourcePathHash != "" {
		h := strings.ToLower(strings.TrimSpace(*p.SourcePathHash))
		if hashing.IsValidHex(h, 64) {
			nullSourcePathHash = &h
		}
	}

	mtime := p.MtimeUnix
	if mtime == 0 {
		mtime = clock.Now().Unix()
	}

	agentUserID := d.resolveAgentUserID(ctx, q, ev.AgentID)
	inserted, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
		NodeUuid:           p.NodeUUID,
		StorageLocationID:  locID,
		FilePath:           p.FilePath,
		FileName:           fileName,
		FileExt:            fileExt,
		SizeBytes:          p.SizeBytes,
		MtimeUnix:          mtime,
		FastHash:           nullFastHash,
		FullHash:           nullFullHash,
		Phash:              nullPhash,
		IndexingStatus:     pipeline.IndexingStatusFor(nullFullHash),
		GraphStatus:        "UNLINKED",
		LifecycleState:     "ACTIVE",
		OriginalDocumentID: nullOrigDocID,
		DocumentID:         nullDocID,
		DerivedFromID:      nullDerivedFromID,
		CapturedAtUnix:     nullCapturedAt,
		CameraModel:        nullCameraModel,
		FilenameStem:       nullFilenameStem,
		CameraSerial:       nullCameraSerial,
		LensModel:          nullLensModel,
		SourcePathHash:     nullSourcePathHash,
		UploadedByUserID:   sql.NullInt64{Int64: agentUserID, Valid: agentUserID != 0},
	})
	if err != nil {
		if p.FullHash != nil && *p.FullHash != "" {
			// ByFullHash: this recovers from the live full_hash unique index, which
			// only a current hash can trip; an ingest-only match must surface err.
			if existing, lookupErr := q.GetMediaNodeByFullHash(ctx, p.FullHash); lookupErr == nil {
				d.log.Info("agent: content dedup race — winner already inserted",
					"incomingUuid", p.NodeUUID,
					"existingUuid", existing.NodeUuid,
					"existingPath", existing.FilePath)
				return 0, recordContentAlias(ctx, q, p.NodeUUID, existing.NodeUuid, ev.AgentID)
			}
		}
		return 0, err
	}

	if err := q.SetNodeCreator(ctx, sqlcgen.SetNodeCreatorParams{NodeUuid: p.NodeUUID, AgentID: ev.AgentID}); err != nil {
		return 0, fmt.Errorf("record node creator: %w", err)
	}
	if err := q.SetDeviceNodeOrigin(ctx, sqlcgen.SetDeviceNodeOriginParams{NodeID: inserted.ID, AgentID: ev.AgentID}); err != nil {
		return 0, fmt.Errorf("record node origin: %w", err)
	}
	// The device asserted this hash; it authorises nothing until
	// internal/rehash re-reads the file (#505).
	if err := db.RecordFullHashSource(ctx, q, inserted.ID, nullFullHash, db.HashSourceAgent); err != nil {
		return 0, fmt.Errorf("record full_hash provenance: %w", err)
	}

	// GPS is deliberately not a promoted media_nodes column (see
	// docs/schema.md's promoted-column list) -- it lands in node_metadata
	// the same way a normal scan's exiftool probe would (#229). Written
	// inside the same enclosing transaction as InsertMediaNode (ProcessPending
	// wraps applyEvent in one d.db.InTx call), so an insert failure here rolls
	// back the node too rather than leaving it without its GPS point.
	if err := writeGPSMetadata(ctx, q, inserted.ID, p); err != nil {
		return 0, err
	}
	if rawCameraModel != "" {
		if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: inserted.ID, Source: "internal", Key: cameramodel.RawKey, Value: rawCameraModel,
		}); err != nil {
			return 0, fmt.Errorf("insert node_metadata %s: %w", cameramodel.RawKey, err)
		}
	}
	// The position and capture time just written are what the local capture
	// offset reads; a node still without one is queued for the background pass.
	if _, _, err := captureoffset.ApplyOwn(ctx, q, inserted.ID); err != nil {
		return 0, fmt.Errorf("resolve capture offset: %w", err)
	}

	return inserted.ID, nil
}

// writeGPSMetadata upserts node_metadata rows for p's GPS point, if any,
// under source="exiftool" using exactly the same key format and value
// encoding internal/pipeline/commit.go's exifMetadata writes during a
// normal scan (Composite:GPSLatitude/Composite:GPSLongitude, signed decimal
// degrees via strconv.FormatFloat(_, 'f', -1, 64)) -- so a downstream reader
// like pipeline.LoadTagSet, which filters strictly on source=="exiftool",
// sees an agent-ingested node's GPS point exactly the way it would see a
// scanned one, even though no exiftool process ever ran on this path.
// Reuses node_metadata.sql's existing InsertNodeMetadata upsert (ON
// CONFLICT (node_id, source, key) DO UPDATE) rather than a new query.
func writeGPSMetadata(ctx context.Context, q *sqlcgen.Queries, nodeID int64, p NodeCreatedPayload) error {
	if p.GPSLatitude != nil {
		if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: nodeID,
			Source: "exiftool",
			Key:    "Composite:GPSLatitude",
			Value:  strconv.FormatFloat(*p.GPSLatitude, 'f', -1, 64),
		}); err != nil {
			return fmt.Errorf("insert node_metadata Composite:GPSLatitude: %w", err)
		}
	}
	if p.GPSLongitude != nil {
		if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: nodeID,
			Source: "exiftool",
			Key:    "Composite:GPSLongitude",
			Value:  strconv.FormatFloat(*p.GPSLongitude, 'f', -1, 64),
		}); err != nil {
			return fmt.Errorf("insert node_metadata Composite:GPSLongitude: %w", err)
		}
	}
	return nil
}

// agentMaxEdgeTier is the highest evidence tier a device may assert. Tier 3
// (heuristic matching) carries the lowest auto-accept threshold and is the
// server's own resolvers' to claim; a device-supplied 3 is clamped to 2.
const agentMaxEdgeTier = 2

// applyEdgeAttached records a lineage edge asserted by a paired device.
// Edges drive graph_status and the Tier-3 ancestor walk that authorises
// prune, so a device is held to these rules (issue #504):
//
//   - nodes are named by UUID only; integer row IDs are refused;
//   - relationshipType must be schema-legal, and tier is clamped to [1, 2];
//   - if the device created the TARGET (child) node, review_state is
//     derived from (confidence, tier) exactly as graph.Engine does,
//     whoever owns the source -- an agent-created derived file pointing at a
//     server-scanned master is the normal case and keeps working;
//   - if it did NOT create the target (a server-scanned file, a web upload,
//     another device's node), the edge is still recorded -- Luminar and
//     Resolve legitimately describe files the server scanned -- but as
//     NEEDS_REVIEW whatever its confidence. A NEEDS_REVIEW edge never
//     authorises prune (Invariant 7) or metadata inheritance until a human
//     confirms it, so a device can no longer make arbitrary nodes prunable.
//
// An existing edge (including a human CONFIRMED/REJECTED one) is never
// overwritten -- Invariant 6.
func (d *Drainer) applyEdgeAttached(ctx context.Context, q *sqlcgen.Queries, ev sqlcgen.ListPendingAgentEventsRow) (int64, error) {
	var p EdgeAttachedPayload
	if err := json.Unmarshal([]byte(ev.PayloadJson), &p); err != nil {
		return 0, fmt.Errorf("%w: unmarshal edge attached: %v", ErrMalformedPayload, err)
	}

	// Validate the whole payload before touching the database.
	if p.SourceNodeID != 0 || p.TargetNodeID != 0 {
		return 0, fmt.Errorf("%w: sourceNodeId/targetNodeId are not accepted, identify nodes by sourceNodeUuid/targetNodeUuid", ErrMalformedPayload)
	}
	if p.SourceNodeUUID == "" {
		return 0, fmt.Errorf("%w: missing sourceNodeUuid in edge attached payload", ErrMalformedPayload)
	}
	if p.TargetNodeUUID == "" {
		return 0, fmt.Errorf("%w: missing targetNodeUuid in edge attached payload", ErrMalformedPayload)
	}
	if !ValidNodeUUID(p.SourceNodeUUID) || !ValidNodeUUID(p.TargetNodeUUID) {
		return 0, fmt.Errorf("%w: malformed sourceNodeUuid/targetNodeUuid in edge attached payload", ErrInvalidNodeUUID)
	}

	if p.RelationshipType == "" {
		p.RelationshipType = "DERIVED_FROM"
	}
	if !graph.IsValidRelationshipType(p.RelationshipType) {
		return 0, fmt.Errorf("%w: unknown relationshipType %q", ErrMalformedPayload, p.RelationshipType)
	}
	tier := p.Tier
	if tier <= 0 {
		tier = 1
	}
	if tier > agentMaxEdgeTier {
		tier = agentMaxEdgeTier
	}
	resolver := p.Resolver
	if resolver == "" {
		resolver = "agent"
	}
	// The phone sends its in-camera RAW+JPEG pair as DERIVED_FROM, a type
	// prune treats as authorising. The pair is neither an export nor
	// reproducible from the RAW, so store it as CAMERA_PAIR; the app and the
	// agent contract are unchanged.
	if resolver == graph.AndroidCameraPairResolver && p.RelationshipType == "DERIVED_FROM" {
		p.RelationshipType = "CAMERA_PAIR"
	}
	evidenceJSON := string(p.EvidenceJSON)
	if evidenceJSON == "" {
		evidenceJSON = "{}"
	}

	// A human review decision (CONFIRMED/REJECTED) is never the agent's to
	// make -- reject it loudly rather than let it silently fail the
	// reviewed_at CHECK constraint as an opaque "constraint failed".
	if p.ReviewState == "CONFIRMED" || p.ReviewState == "REJECTED" {
		return 0, fmt.Errorf("%w: reviewState %q is a human-only review decision, not settable by an agent event", ErrMalformedPayload, p.ReviewState)
	}

	// confidence and review_state are never taken from the payload as-is:
	// an agent minting its own AUTO_ACCEPTED at any confidence would bypass
	// graph.AutoAcceptThresholdForTier, the same per-tier threshold every
	// other resolver is held to. Require an explicit, in-range confidence
	// and derive review_state exactly as graph.Engine does.
	if p.Confidence <= 0 || p.Confidence > 1 {
		return 0, fmt.Errorf("%w: confidence must be in (0, 1], got %v", ErrMalformedPayload, p.Confidence)
	}
	if p.Confidence < graph.NeedsReviewFloor {
		return 0, fmt.Errorf("%w: confidence %v is below needsReviewFloor %v, refusing to create edge", ErrMalformedPayload, p.Confidence, graph.NeedsReviewFloor)
	}

	// An aliased UUID (content-deduplicated by this device's own
	// EVENT_NODE_CREATED) attaches to the node it was aliased onto.
	srcNode, _, err := LookupNodeByUUID(ctx, q, ev.AgentID, p.SourceNodeUUID)
	if err != nil {
		return 0, fmt.Errorf("resolve source node %q: %w", p.SourceNodeUUID, err)
	}
	tgtNode, _, err := LookupNodeByUUID(ctx, q, ev.AgentID, p.TargetNodeUUID)
	if err != nil {
		return 0, fmt.Errorf("resolve target node %q: %w", p.TargetNodeUUID, err)
	}
	sourceID, targetID := srcNode.ID, tgtNode.ID

	// Only the child's creator may assert its provenance with authority;
	// anyone else's edge is a suggestion for a human to confirm. Ownership
	// is checked on the resolved node: an alias makes the device the owner
	// of nothing, so an edge onto someone else's canonical node is only a
	// suggestion.
	targetOwned := true
	if err := RequireNodeOwner(ctx, q, ev.AgentID, tgtNode.NodeUuid); err != nil {
		if !errors.Is(err, ErrNotNodeOwner) {
			return 0, err
		}
		targetOwned = false
	}

	reviewState := "NEEDS_REVIEW"
	if targetOwned && p.Confidence >= graph.AutoAcceptThresholdForTier(int(tier)) {
		reviewState = "AUTO_ACCEPTED"
	}

	// Cycle guard: applyEdgeAttached is otherwise the only edge-creation
	// path in the codebase without one (graph.Engine has it at the
	// candidate-merge step, the manual-edge HTTP route has it too). The
	// schema only blocks a direct self-loop; a longer cycle is Go-side
	// only. Parent=source, child=target -- verified against both existing
	// callers (graph.Engine and the manual-edge route agree on that
	// mapping).
	wouldCycle, err := q.WouldCreateCycle(ctx, sqlcgen.WouldCreateCycleParams{
		ParentNodeID: sourceID,
		ChildNodeID:  targetID,
	})
	if err != nil {
		return 0, fmt.Errorf("cycle check %d->%d: %w", sourceID, targetID, err)
	}
	if wouldCycle {
		return 0, fmt.Errorf("%w: %d->%d (%s)", ErrWouldCreateCycle, sourceID, targetID, p.RelationshipType)
	}

	// Create edge. CreateMediaEdge has no ON CONFLICT by design: a UNIQUE
	// violation below (already-exists) is swallowed as idempotent success
	// rather than upserted, which is what preserves the human
	// CONFIRMED/REJECTED invariant here -- an agent event can never
	// overwrite a human-reviewed edge's confidence/evidence, only no-op
	// against it. UpsertMediaEdge's ON CONFLICT ... WHERE review_state NOT
	// IN (...) exists for exactly that guarantee; this reaches the same
	// place by a different mechanism. A side effect: an agent re-sending
	// the same edge with different evidence never refreshes it.
	_, err = q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
		SourceNodeID:     sourceID,
		TargetNodeID:     targetID,
		RelationshipType: p.RelationshipType,
		Confidence:       p.Confidence,
		Tier:             tier,
		Resolver:         resolver,
		EvidenceJson:     evidenceJSON,
		ReviewState:      reviewState,
	})
	if err != nil {
		// SQLite UNIQUE constraint violation -> already exists, treat as idempotent success.
		if !isDuplicateEdgeError(err) {
			return 0, fmt.Errorf("insert media edge: %w", err)
		}
	}

	// graph_status must be recomputed from ALL of the target's live parent
	// edges, not just this one -- see RecomputeStatusFromPersistedEdges's
	// doc comment. Runs on both the fresh-insert and idempotent-duplicate
	// paths so a target left UNLINKED by a pre-fix run of this code self-heals
	// on the next retry of the same event.
	if err := graph.RecomputeStatusFromPersistedEdges(ctx, q, targetID); err != nil {
		return 0, err
	}
	// A new anchor for a stitched panorama: report the panorama so
	// ProcessPending re-resolves it after this commit, which lets
	// graph.PanoramaFramesResolver propose the other source frames without
	// waiting for a rescan. Nothing else gains from a re-resolve here.
	if p.RelationshipType == "DERIVED_FROM" && graph.IsPanoramaName(tgtNode.FileName, tgtNode.FileExt) {
		return targetID, nil
	}
	return 0, nil
}

func (d *Drainer) applyNodeMoved(ctx context.Context, q *sqlcgen.Queries, ev sqlcgen.ListPendingAgentEventsRow) error {
	var p NodeMovedPayload
	if err := json.Unmarshal([]byte(ev.PayloadJson), &p); err != nil {
		return fmt.Errorf("%w: unmarshal node moved: %v", ErrMalformedPayload, err)
	}
	if !ValidNodeUUID(p.NodeUUID) {
		return fmt.Errorf("%w: missing or malformed nodeUuid in node moved payload", ErrInvalidNodeUUID)
	}
	if p.NewFilePath == "" {
		return fmt.Errorf("%w: missing newFilePath in node moved payload", ErrMalformedPayload)
	}

	node, aliased, err := LookupNodeByUUID(ctx, q, ev.AgentID, p.NodeUUID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: node uuid %s", ErrNodeNotFound, p.NodeUUID)
		}
		return fmt.Errorf("lookup node for move: %w", err)
	}
	if aliased {
		// The device moved its own duplicate copy of content the server
		// already holds under another node; that node is not the device's
		// to re-point. Acknowledge without touching it.
		d.log.Info("agent: EVENT_NODE_MOVED for a content-deduplicated uuid, nothing to move",
			"nodeUuid", p.NodeUUID, "canonicalUuid", node.NodeUuid)
		return nil
	}
	// An ARCHIVED node is a superseded version. RebaseNodePathByUUID sets
	// lifecycle_state='ACTIVE' unconditionally with no lifecycle filter of
	// its own -- rebasing here would resurrect it, silently if the target
	// path happens to be free (loudly, via a CHECK/unique-index failure,
	// otherwise). Refuse before that happens.
	if node.LifecycleState == "ARCHIVED" {
		return fmt.Errorf("%w: node uuid %s", ErrArchivedNode, p.NodeUUID)
	}
	// Same for TRASHED: the rebase would flip it back to ACTIVE and undo
	// the delete. Restoring from trash is a human action, not a move.
	if node.LifecycleState == "TRASHED" {
		return fmt.Errorf("%w: node uuid %s", ErrTrashedNode, p.NodeUUID)
	}
	// A device may only re-point nodes it created itself.
	if err := RequireNodeOwner(ctx, q, ev.AgentID, p.NodeUUID); err != nil {
		return err
	}

	// storage_location_id always comes from Guard.Resolve(NewFilePath),
	// never from the payload or the node's prior location -- see
	// NodeCreatedPayload.StorageLocationID for why a payload-supplied ID is
	// unverifiable. Resolve failure and a nil guard are both refused rather
	// than silently defaulted, matching handleAgentRebase's HTTP behavior.
	if d.guard == nil {
		return fmt.Errorf("agent: storage guard not configured, deferring node move for %q", p.NewFilePath)
	}
	loc, cleanPath, err := resolveRebaseTarget(d.guard, p.NewFilePath)
	if err != nil {
		return err
	}
	p.NewFilePath = cleanPath
	locID := loc.ID

	fileName := p.NewFileName
	if fileName == "" {
		fileName = filepath.Base(p.NewFilePath)
	}
	mtime := p.MtimeUnix
	if mtime == 0 {
		mtime = node.MtimeUnix
	}

	return RebaseNodeTx(ctx, q, node, NodeRebase{
		FilePath:          p.NewFilePath,
		FileName:          fileName,
		StorageLocationID: locID,
		MtimeUnix:         mtime,
	})
}

func (d *Drainer) applyNodeDeleted(ctx context.Context, q *sqlcgen.Queries, ev sqlcgen.ListPendingAgentEventsRow) error {
	var p NodeDeletedPayload
	if err := json.Unmarshal([]byte(ev.PayloadJson), &p); err != nil {
		return fmt.Errorf("%w: unmarshal node deleted: %v", ErrMalformedPayload, err)
	}
	if !ValidNodeUUID(p.NodeUUID) {
		return fmt.Errorf("%w: missing or malformed nodeUuid in node deleted payload", ErrInvalidNodeUUID)
	}
	switch p.Scope {
	case "", DeleteScopeHere, DeleteScopeEverywhere:
	default:
		return fmt.Errorf("%w: scope must be %q or %q", ErrMalformedPayload, DeleteScopeHere, DeleteScopeEverywhere)
	}

	node, aliased, err := LookupNodeByUUID(ctx, q, ev.AgentID, p.NodeUUID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: node uuid %s", ErrNodeNotFound, p.NodeUUID)
		}
		return fmt.Errorf("lookup node for deletion: %w", err)
	}

	switch p.Scope {
	case DeleteScopeHere:
		// The device removed its own copy only.
		return d.auditDeviceDeletion(ctx, q, ev.AgentID, node.ID, audit.EventAgentDeleteIgnored)
	case DeleteScopeEverywhere:
		// Explicit user choice on the device: trash on the server. The
		// device need not own the node, and an alias uuid acts on the
		// canonical node it was deduplicated onto (LookupNodeByUUID
		// already returned that node).
	default:
		// An older client that cannot say which: its pairing's default
		// decides, with the rules that predate the scope. Only a "trash"
		// default acts; "ignore" and "ask" keep the node, because an old
		// client cannot be asked.
		if aliased {
			// Deleting the device's duplicate copy must never trash the
			// canonical node the duplicate was aliased onto.
			d.log.Info("agent: EVENT_NODE_DELETED for a content-deduplicated uuid, canonical node left untouched",
				"nodeUuid", p.NodeUUID, "canonicalUuid", node.NodeUuid)
			return nil
		}
		// A scope-less delete may only trash nodes the device created itself.
		if err := RequireNodeOwner(ctx, q, ev.AgentID, p.NodeUUID); err != nil {
			return err
		}
		if d.pairingDeleteDefault(ctx, q, ev.AgentID) != deleteDefaultTrash {
			return d.auditDeviceDeletion(ctx, q, ev.AgentID, node.ID, audit.EventAgentDeleteIgnored)
		}
	}

	// EVENT_NODE_DELETED is a deliberate user-initiated delete from the
	// companion agent. Map it to TRASHED (the new lifecycle state for user
	// trash, distinguishing it from MISSING which is scan-detected
	// disappearance). Use the *Tx variant because we're already inside
	// ProcessPending's InTx; the public pipeline.TrashAssetQueueRemovals would deadlock
	// the writer pool (single connection per Invariant 2).
	//
	// Preserve ARCHIVED semantics: if the node was already ARCHIVED (from
	// a prior version-collision supersede), don't try to re-trash it --
	// the row is already in a terminal-retired state. This matches the
	// pre-trash-asset behavior where MarkNodeMissing was guarded by
	// `node.LifecycleState != "ARCHIVED"`. No isFatal entry needed: the
	// guard makes TrashAssetTx unreachable for the ARCHIVED case, so
	// ErrAssetNotTrashed cannot be returned from this path.
	newlyTrashed := false
	if node.LifecycleState != "ARCHIVED" {
		if _, trashErr := pipeline.TrashAssetTx(ctx, q, d.guard, d.log, node.ID, false); trashErr != nil {
			return fmt.Errorf("trash asset (agent EVENT_NODE_DELETED): %w", trashErr)
		}
		// Record that a device caused this trash. A node that was already
		// TRASHED was not trashed by this event, so it keeps whatever
		// attribution (or none) it had.
		if node.LifecycleState != "TRASHED" {
			newlyTrashed = true
			if err := q.SetNodeTrashedByAgent(ctx, sqlcgen.SetNodeTrashedByAgentParams{
				NodeID:           node.ID,
				TrashedByAgentID: sql.NullString{String: ev.AgentID, Valid: true},
			}); err != nil {
				return fmt.Errorf("record trashing device: %w", err)
			}
		}
	}
	// agent.deletion_applied means this event trashed the node; an ARCHIVED
	// or already-TRASHED node is acknowledged without a row.
	if newlyTrashed {
		if err := d.auditDeviceDeletion(ctx, q, ev.AgentID, node.ID, audit.EventAgentDeleteApplied); err != nil {
			return err
		}
	}

	// If Immich client is wired, trigger an external library rescan -- but
	// only once the event's transaction has committed.
	if d.immichScanner != nil {
		nodeID := node.ID
		addAfterCommit(ctx, func(c context.Context) {
			if scanErr := d.immichScanner.TriggerScan(c); scanErr != nil {
				d.log.Warn("agent: trigger immich scan after node deletion", "nodeID", nodeID, "err", scanErr)
			}
		})
	}

	return nil
}

// applyNodeRestored handles EVENT_NODE_RESTORED: the device restored an asset
// from its own recycle bin. The server restores it only when this very device
// caused the trash (node_trash_times.trashed_by_agent_id); every other case is
// acknowledged and audited as agent.restore_ignored with the reason.
func (d *Drainer) applyNodeRestored(ctx context.Context, q *sqlcgen.Queries, ev sqlcgen.ListPendingAgentEventsRow) error {
	var p NodeRestoredPayload
	if err := json.Unmarshal([]byte(ev.PayloadJson), &p); err != nil {
		return fmt.Errorf("%w: unmarshal node restored: %v", ErrMalformedPayload, err)
	}
	if !ValidNodeUUID(p.NodeUUID) {
		return fmt.Errorf("%w: missing or malformed nodeUuid in node restored payload", ErrInvalidNodeUUID)
	}
	// An alias uuid resolves to the canonical node it was deduplicated onto.
	node, _, err := LookupNodeByUUID(ctx, q, ev.AgentID, p.NodeUUID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: node uuid %s", ErrNodeNotFound, p.NodeUUID)
		}
		return fmt.Errorf("lookup node for restore: %w", err)
	}

	switch node.LifecycleState {
	case "TRASHED":
	case "ARCHIVED":
		// A superseded version is never brought back by a device.
		return d.auditDeviceRestore(ctx, q, ev.AgentID, node.ID, audit.EventAgentRestoreIgnored, "archived")
	default:
		return d.auditDeviceRestore(ctx, q, ev.AgentID, node.ID, audit.EventAgentRestoreIgnored, "not_trashed")
	}

	trash, err := q.GetNodeTrashTime(ctx, node.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read trash attribution: %w", err)
	}
	if err != nil || !trash.TrashedByAgentID.Valid || trash.TrashedByAgentID.String != ev.AgentID {
		return d.auditDeviceRestore(ctx, q, ev.AgentID, node.ID, audit.EventAgentRestoreIgnored, "trashed_by_other")
	}

	// Same transaction-scoped restore as the web route (see applyNodeDeleted
	// for why the *Tx variant).
	if _, err := pipeline.RestoreTrashedAssetTx(ctx, q, d.guard, d.log, node.ID); err != nil {
		var reason string
		switch {
		case errors.Is(err, pipeline.ErrCascadeRestoreFailed):
			// Fails after the master was already restored, so the event's
			// transaction must roll back instead of auditing an ignore.
			return fmt.Errorf("restore asset (agent EVENT_NODE_RESTORED): %w", err)
		case errors.Is(err, pipeline.ErrAssetPurged):
			reason = "purged"
		case errors.Is(err, pipeline.ErrAssetTrashFileMissing):
			reason = "trash_file_missing"
		case errors.Is(err, pipeline.ErrAssetHasSuperseded):
			reason = "superseded"
		case errors.Is(err, pipeline.ErrAssetPathCollision), errors.Is(err, pipeline.ErrAssetAlreadyExists):
			reason = "path_occupied"
		default:
			return fmt.Errorf("restore asset (agent EVENT_NODE_RESTORED): %w", err)
		}
		// These checks all run before the restore changes anything, so the
		// event's transaction can still commit the audit row.
		return d.auditDeviceRestore(ctx, q, ev.AgentID, node.ID, audit.EventAgentRestoreIgnored, reason)
	}
	return d.auditDeviceRestore(ctx, q, ev.AgentID, node.ID, audit.EventAgentRestoreApplied, "")
}

// auditDeviceRestore writes the actor_audit row for a device restore in the
// event's transaction. reason is recorded only when non-empty.
func (d *Drainer) auditDeviceRestore(ctx context.Context, q *sqlcgen.Queries, agentID string, nodeID int64, event, reason string) error {
	m := map[string]any{"agentId": agentID, "assetId": nodeID}
	if reason != "" {
		m["reason"] = reason
	}
	details, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("encode %s audit details: %w", event, err)
	}
	if err := q.InsertActorAudit(ctx, sqlcgen.InsertActorAuditParams{
		ActorKind:    audit.ActorKindMachine,
		ActorName:    agentID,
		Event:        event,
		ResourceType: "asset",
		ResourceID:   sql.NullString{String: strconv.FormatInt(nodeID, 10), Valid: true},
		DetailsJson:  string(details),
	}); err != nil {
		return fmt.Errorf("audit %s: %w", event, err)
	}
	return nil
}

// pairingDeleteDefault returns the pairing's delete_default. A missing pairing
// or an unfilled (NULL) row reads as "ask", which keeps the server copy.
func (d *Drainer) pairingDeleteDefault(ctx context.Context, q *sqlcgen.Queries, agentID string) string {
	pairing, err := q.GetDevicePairingByAgentID(ctx, agentID)
	if err != nil || !pairing.DeleteDefault.Valid {
		return deleteDefaultAsk
	}
	return pairing.DeleteDefault.String
}

// auditDeviceDeletion writes the actor_audit row for a device delete in the
// event's transaction, so it commits together with marking the event processed.
func (d *Drainer) auditDeviceDeletion(ctx context.Context, q *sqlcgen.Queries, agentID string, nodeID int64, event string) error {
	details, err := json.Marshal(map[string]any{"agentId": agentID, "assetId": nodeID})
	if err != nil {
		return fmt.Errorf("encode %s audit details: %w", event, err)
	}
	if err := q.InsertActorAudit(ctx, sqlcgen.InsertActorAuditParams{
		ActorKind:    audit.ActorKindMachine,
		ActorName:    agentID,
		Event:        event,
		ResourceType: "asset",
		ResourceID:   sql.NullString{String: strconv.FormatInt(nodeID, 10), Valid: true},
		DetailsJson:  string(details),
	}); err != nil {
		return fmt.Errorf("audit %s: %w", event, err)
	}
	return nil
}

type afterCommitKey struct{}

// afterCommitHooks collects side effects to run after the event's
// transaction commits.
type afterCommitHooks struct{ fns []func(context.Context) }

func (h *afterCommitHooks) run(ctx context.Context) {
	for _, fn := range h.fns {
		fn(ctx)
	}
}

// addAfterCommit registers fn to run after the current event commits. With no
// hooks collector on ctx (a direct apply* call) it runs immediately.
func addAfterCommit(ctx context.Context, fn func(context.Context)) {
	if h, ok := ctx.Value(afterCommitKey{}).(*afterCommitHooks); ok && h != nil {
		h.fns = append(h.fns, fn)
		return
	}
	fn(ctx)
}

// applyPathRebased returns the freshly inserted node's ID when NodeUUID was
// unknown (see applyEvent's doc comment) -- 0 when it rebased an existing
// node instead.
func (d *Drainer) applyPathRebased(ctx context.Context, q *sqlcgen.Queries, ev sqlcgen.ListPendingAgentEventsRow) (int64, error) {
	var p PathRebasedPayload
	if err := json.Unmarshal([]byte(ev.PayloadJson), &p); err != nil {
		return 0, fmt.Errorf("%w: unmarshal path rebased: %v", ErrMalformedPayload, err)
	}
	if !ValidNodeUUID(p.NodeUUID) {
		return 0, fmt.Errorf("%w: missing or malformed nodeUuid in path rebased payload", ErrInvalidNodeUUID)
	}
	if p.TargetFilePath == "" {
		return 0, fmt.Errorf("%w: missing targetFilePath in path rebased payload", ErrMalformedPayload)
	}

	// Resolve an alias before validating the target: an aliased UUID's
	// rebase changes nothing, so it is acknowledged whatever the target is
	// (handleAgentRebase answers it the same way, ALIASED). Validating
	// first would refuse it as a read-only or not-yet-present target and
	// fail an event that could never have done anything.
	existing, aliased, lookupErr := LookupNodeByUUID(ctx, q, ev.AgentID, p.NodeUUID)
	if lookupErr == nil && aliased {
		// The device's EVENT_NODE_CREATED was content-deduplicated onto an
		// existing node: the server already holds these bytes under that
		// node, which is not the device's to re-point. Acknowledge.
		d.log.Info("agent: EVENT_PATH_REBASED for a content-deduplicated uuid, canonical node left untouched",
			"nodeUuid", p.NodeUUID, "canonicalUuid", existing.NodeUuid)
		return 0, nil
	}
	if lookupErr != nil && !errors.Is(lookupErr, sql.ErrNoRows) {
		return 0, fmt.Errorf("lookup node for rebase: %w", lookupErr)
	}

	// storage_location_id always comes from Guard.Resolve(TargetFilePath),
	// never from the payload -- see NodeCreatedPayload.StorageLocationID.
	// Resolve failure and a nil guard are both refused, matching
	// handleAgentRebase's HTTP behavior; there is no locID==0 fallback to a
	// magic default location.
	if d.guard == nil {
		return 0, fmt.Errorf("agent: storage guard not configured, deferring path rebase for %q", p.TargetFilePath)
	}
	loc, cleanPath, err := resolveRebaseTarget(d.guard, p.TargetFilePath)
	if err != nil {
		return 0, err
	}
	p.TargetFilePath = cleanPath
	locID := loc.ID

	fileName := p.TargetFileName
	if fileName == "" {
		fileName = filepath.Base(p.TargetFilePath)
	}
	mtime := p.MtimeUnix
	if mtime == 0 {
		mtime = clock.Now().Unix()
	}

	if lookupErr == nil {
		// Existing node: rebase path in place. Refuse an ARCHIVED node for
		// the same reason as applyNodeMoved -- RebaseNodePathByUUID would
		// resurrect a superseded version.
		if existing.LifecycleState == "ARCHIVED" {
			return 0, fmt.Errorf("%w: node uuid %s", ErrArchivedNode, p.NodeUUID)
		}
		// And a TRASHED one: rebasing would resurrect a deleted node.
		if existing.LifecycleState == "TRASHED" {
			return 0, fmt.Errorf("%w: node uuid %s", ErrTrashedNode, p.NodeUUID)
		}
		if err := RequireNodeOwner(ctx, q, ev.AgentID, p.NodeUUID); err != nil {
			return 0, err
		}
		// Decide on the hash BEFORE touching the row, so a refused hash
		// leaves the node exactly as it was.
		setHash := false
		if p.FullHash != nil && *p.FullHash != "" {
			var hashErr error
			if setHash, hashErr = FullHashUpdate(existing.FullHash, *p.FullHash); hashErr != nil {
				return 0, hashErr
			}
		}
		if err := RebaseNodeTx(ctx, q, existing, NodeRebase{
			FilePath:          p.TargetFilePath,
			FileName:          fileName,
			StorageLocationID: locID,
			MtimeUnix:         p.MtimeUnix,
			SizeBytes:         p.SizeBytes,
		}); err != nil {
			return 0, err
		}
		if setHash {
			if err := q.UpdateMediaNodeFullHash(ctx, sqlcgen.UpdateMediaNodeFullHashParams{
				ID:       existing.ID,
				FullHash: p.FullHash,
			}); err != nil {
				return 0, err
			}
			if err := db.RecordFullHashSource(ctx, q, existing.ID, p.FullHash, db.HashSourceAgent); err != nil {
				return 0, fmt.Errorf("record full_hash provenance: %w", err)
			}
		} else if existing.FullHash != nil && *existing.FullHash != "" && existing.IndexingStatus != "INDEXED_FULL" {
			if err := q.UpdateMediaNodeFullHash(ctx, sqlcgen.UpdateMediaNodeFullHashParams{
				ID:       existing.ID,
				FullHash: existing.FullHash,
			}); err != nil {
				return 0, err
			}
		}
		return 0, nil
	}

	// Unknown node_uuid: agent is the source of truth for an offline staged file; create node!
	fileExt := filepath.Ext(p.TargetFilePath)
	var nullFullHash *string
	if p.FullHash != nil && *p.FullHash != "" {
		// Same content dedup as applyNodeCreated: a live node already
		// holding these bytes gets the device's UUID as an alias instead
		// of a second row (which ux_media_nodes_live_full_hash refuses).
		// ByContentHash: an offer of bytes, so a rewritten node's ingest hash counts.
		if dup, dupErr := q.GetMediaNodeByContentHash(ctx, p.FullHash); dupErr == nil {
			d.log.Info("agent: content dedup — EVENT_PATH_REBASED aliased onto existing node",
				"incomingUuid", p.NodeUUID, "existingUuid", dup.NodeUuid)
			return 0, recordContentAlias(ctx, q, p.NodeUUID, dup.NodeUuid, ev.AgentID)
		} else if !errors.Is(dupErr, sql.ErrNoRows) {
			return 0, fmt.Errorf("lookup node by full_hash: %w", dupErr)
		}
		nullFullHash = p.FullHash
	}

	agentUserID := d.resolveAgentUserID(ctx, q, ev.AgentID)
	inserted, insertErr := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
		NodeUuid:           p.NodeUUID,
		StorageLocationID:  locID,
		FilePath:           p.TargetFilePath,
		FileName:           fileName,
		FileExt:            fileExt,
		SizeBytes:          p.SizeBytes,
		MtimeUnix:          mtime,
		FastHash:           p.FastHash,
		FullHash:           nullFullHash,
		Phash:              sql.NullInt64{},
		IndexingStatus:     pipeline.IndexingStatusFor(nullFullHash),
		GraphStatus:        "UNLINKED",
		LifecycleState:     "ACTIVE",
		OriginalDocumentID: sql.NullString{},
		DocumentID:         sql.NullString{},
		DerivedFromID:      sql.NullString{},
		CapturedAtUnix:     sql.NullInt64{},
		CameraModel:        sql.NullString{},
		FilenameStem:       sql.NullString{},
		CameraSerial:       sql.NullString{},
		LensModel:          sql.NullString{},
		UploadedByUserID:   sql.NullInt64{Int64: agentUserID, Valid: agentUserID != 0},
	})
	if insertErr != nil {
		return 0, insertErr
	}
	if err := q.SetNodeCreator(ctx, sqlcgen.SetNodeCreatorParams{NodeUuid: p.NodeUUID, AgentID: ev.AgentID}); err != nil {
		return 0, fmt.Errorf("record node creator: %w", err)
	}
	if err := q.SetDeviceNodeOrigin(ctx, sqlcgen.SetDeviceNodeOriginParams{NodeID: inserted.ID, AgentID: ev.AgentID}); err != nil {
		return 0, fmt.Errorf("record node origin: %w", err)
	}
	if err := db.RecordFullHashSource(ctx, q, inserted.ID, nullFullHash, db.HashSourceAgent); err != nil {
		return 0, fmt.Errorf("record full_hash provenance: %w", err)
	}
	return inserted.ID, nil
}

// resolveRebaseTarget resolves path via guard and applies the Tier-3
// exemption decided in issue #167: a target resolving to a writable
// location is allowed unconditionally; a target resolving to a read-only
// tier is refused *unless* it is specifically TIER3_MASTER_ARCHIVE and the
// file already exists there (checked via guard.Exists, a pure stat -- see
// its doc comment for why this never performs a write against the
// archive). Tier 3 is writable by default; `readOnly: true` is opt-in for
// archive-only deployments. This is the spec §9-required
// "LOCAL_STAGING -> CENTRAL_TIER3" scenario: once the workstation agent has
// copied the bytes into the archive itself, the server may record that
// location, but branchDAM's own code still never writes, renames, or deletes
// a Tier-3 file when read-only. Any other read-only tier has no such exemption
// and stays hard-refused. The returned path is the canonical spelling of path
// (storage.Guard.ResolveUntrusted), the only one a caller may store.
func resolveRebaseTarget(guard *storage.Guard, path string) (storage.Location, string, error) {
	loc, cleanPath, err := guard.ResolveUntrusted(path)
	if err != nil {
		return storage.Location{}, "", fmt.Errorf("%w: rebase target %q is not usable: %v", ErrMalformedPayload, path, err)
	}
	if !loc.ReadOnly && loc.Tier != "TIER3_MASTER_ARCHIVE" {
		return loc, cleanPath, nil
	}
	if loc.Tier != "TIER3_MASTER_ARCHIVE" {
		return storage.Location{}, "", fmt.Errorf("%w: rebase target %q resolves to read-only tier %s", ErrReadOnlyRebase, path, loc.Tier)
	}
	exists, err := guard.Exists(cleanPath)
	if err != nil {
		return storage.Location{}, "", fmt.Errorf("%w: checking whether rebase target %q already exists: %v", ErrMalformedPayload, path, err)
	}
	if !exists {
		return storage.Location{}, "", fmt.Errorf("%w: rebase target %q resolves to read-only tier %s and no file exists there yet -- the bytes must already be copied into the archive before the server can rebase the record", ErrArchiveFileNotYetPresent, path, loc.Tier)
	}
	return loc, cleanPath, nil
}

// extractPathAgentSegment returns the <agentID> segment of a virtual path
// if it follows the convention "/<rootPath>/<agentID>/...". The second
// return value reports whether a segment was found at all — false means
// the path is in the legacy unscoped form (no agentID segment), which the
// collision handler treats as same-agent reuse.
func extractPathAgentSegment(filePath, rootPath string) (string, bool) {
	prefix := rootPath + "/"
	if !strings.HasPrefix(filePath, prefix) {
		return "", false
	}
	rest := strings.TrimPrefix(filePath, prefix)
	slash := strings.IndexByte(rest, '/')
	if slash < 0 {
		return "", false
	}
	segment := rest[:slash]
	if segment == "" {
		return "", false
	}
	return segment, true
}

// applyVirtualNodeCreated handles EVENT_VIRTUAL_NODE_CREATED: creates a
// node in media_nodes that represents an integration project (Resolve
// timeline, Premiere sequence, FCPXML bundle) rather than a physical file.
// The node uses a virtual storage location (is_virtual=1) and a scheme-based
// FilePath that the Guard resolves lexically without filesystem I/O.
func (d *Drainer) applyVirtualNodeCreated(ctx context.Context, q *sqlcgen.Queries, ev sqlcgen.ListPendingAgentEventsRow) (int64, error) {
	var p VirtualNodeCreated
	if err := json.Unmarshal([]byte(ev.PayloadJson), &p); err != nil {
		return 0, fmt.Errorf("%w: unmarshal virtual node created: %v", ErrMalformedPayload, err)
	}
	if !ValidNodeUUID(p.NodeUUID) {
		return 0, fmt.Errorf("%w: missing or malformed nodeUuid in virtual node created payload", ErrInvalidNodeUUID)
	}
	if p.FilePath == "" {
		return 0, fmt.Errorf("%w: missing filePath in virtual node created payload", ErrMalformedPayload)
	}

	// Idempotency: if node already exists with this node_uuid, it's a no-op success.
	if _, err := q.GetMediaNodeByUUID(ctx, p.NodeUUID); err == nil {
		return 0, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("lookup node by uuid: %w", err)
	}

	// Resolve storage location from the virtual path. The path uses a
	// conventional absolute prefix (e.g. "/virtual/resolve/<agentID>/My%20Documentary")
	// that the Guard resolves lexically via an is_virtual storage location
	// -- no stat call.
	if d.guard == nil {
		return 0, fmt.Errorf("agent: storage guard not configured, deferring virtual node create for %q", p.FilePath)
	}
	loc, cleanPath, err := d.guard.ResolveUntrusted(p.FilePath)
	if err != nil {
		return 0, fmt.Errorf("%w: virtual path %q does not resolve to any known storage location: %v", ErrMalformedPayload, p.FilePath, err)
	}
	if !loc.IsVirtual {
		return 0, fmt.Errorf("%w: %q resolves to non-virtual location %q (tier %s)", ErrVirtualPathNotVirtual, p.FilePath, loc.Name, loc.Tier)
	}
	p.FilePath = cleanPath

	// Log unknown projectType as a warning rather than failing fatally.
	// The value is metadata-only — failing here forces agent/server
	// version lockstep for no data-safety benefit. A future project type
	// (e.g. "avid_bin") or a typo won't kill the event.
	if p.ProjectType != "" {
		validProjectTypes := map[string]bool{
			"resolve_project":  true,
			"premiere_project": true,
			"fcpxml_bundle":    true,
		}
		if !validProjectTypes[p.ProjectType] {
			d.log.Warn("agent: unrecognized projectType in virtual node, persisting anyway",
				"projectType", p.ProjectType, "nodeUUID", p.NodeUUID)
		}
	}

	displayName := p.DisplayName
	if displayName == "" {
		displayName = filepath.Base(p.FilePath)
		if unescaped, err := url.PathUnescape(displayName); err == nil {
			displayName = unescaped
		}
	}

	inserted, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
		NodeUuid:          p.NodeUUID,
		StorageLocationID: loc.ID,
		FilePath:          p.FilePath,
		FileName:          displayName,
		FileExt:           "",
		SizeBytes:         0,
		MtimeUnix:         0,
		IndexingStatus:    "INDEXED_SHALLOW",
		GraphStatus:       "UNLINKED",
		LifecycleState:    "ACTIVE",
	})
	if err != nil {
		// Handle unique constraint violation on file_path: another
		// agent may have already created a virtual node at this path.
		// Validate agent ownership before reusing:
		//   - Path has an <agentID> segment matching ev.AgentID    -> reuse
		//   - Path has no agent segment (legacy unscoped)         -> reuse
		//     (the agent is replaying an unscoped event with a
		//     deterministic nodeUUID; "different agent" would be
		//     misleading on an intra-agent event)
		//   - Path has a different <agentID> segment              -> ErrCrossAgentCollision
		if strings.Contains(err.Error(), "constraint failed") {
			existing, lookupErr := q.GetMediaNodeByFilePath(ctx, p.FilePath)
			if lookupErr == nil {
				pathAgent, hasSegment := extractPathAgentSegment(p.FilePath, loc.RootPath)
				sameAgent := hasSegment && pathAgent == ev.AgentID
				legacyUnscoped := !hasSegment
				if sameAgent || legacyUnscoped {
					d.log.Info("agent: virtual node file_path already exists for this agent, reusing",
						"filePath", p.FilePath, "nodeUUID", p.NodeUUID, "existingID", existing.ID)
					// Upsert evidenceJson on reuse — the agent may
					// have richer metadata on this sync pass.
					if len(p.EvidenceJSON) > 0 {
						source := "virtual_evidence"
						if p.ProjectType != "" {
							source = p.ProjectType + "_evidence"
						}
						if mdErr := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
							NodeID: existing.ID,
							Source: source,
							Key:    "evidence_json",
							Value:  string(p.EvidenceJSON),
						}); mdErr != nil {
							d.log.Warn("agent: failed to upsert evidence on reuse",
								"nodeID", existing.ID, "err", mdErr)
						}
						if _, refErr := graph.InsertEvidenceReferences(ctx, q, existing.ID, p.EvidenceJSON); refErr != nil {
							d.log.Warn("agent: failed to index evidence references on reuse",
								"nodeID", existing.ID, "err", refErr)
						}
					}
					return existing.ID, nil
				}
				return 0, fmt.Errorf("%w: virtual path %q already exists for a different agent (existing node_id=%d, event agent=%s)",
					ErrCrossAgentCollision, p.FilePath, existing.ID, ev.AgentID)
			}
		}
		return 0, fmt.Errorf("insert virtual node: %w", err)
	}

	if err := q.SetNodeCreator(ctx, sqlcgen.SetNodeCreatorParams{NodeUuid: p.NodeUUID, AgentID: ev.AgentID}); err != nil {
		return 0, fmt.Errorf("record node creator: %w", err)
	}
	if err := q.SetDeviceNodeOrigin(ctx, sqlcgen.SetDeviceNodeOriginParams{NodeID: inserted.ID, AgentID: ev.AgentID}); err != nil {
		return 0, fmt.Errorf("record node origin: %w", err)
	}

	// Persist EvidenceJSON as node_metadata overflow if provided.
	// This data (timeline names, clip metadata) is queryable via
	// node_metadata without schema changes to media_nodes.
	if len(p.EvidenceJSON) > 0 {
		source := "virtual_evidence"
		if p.ProjectType != "" {
			source = p.ProjectType + "_evidence"
		}
		if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: inserted.ID,
			Source: source,
			Key:    "evidence_json",
			Value:  string(p.EvidenceJSON),
		}); err != nil {
			d.log.Warn("agent: failed to persist virtual node evidence, continuing",
				"nodeUUID", p.NodeUUID, "err", err)
		}
		if _, refErr := graph.InsertEvidenceReferences(ctx, q, inserted.ID, p.EvidenceJSON); refErr != nil {
			d.log.Warn("agent: failed to index virtual node evidence references, continuing",
				"nodeUUID", p.NodeUUID, "err", refErr)
		}
	}

	return inserted.ID, nil
}

func isDuplicateEdgeError(err error) bool {
	if err == nil {
		return false
	}
	// Scoped to media_edges specifically -- a bare "UNIQUE constraint
	// failed" match here would swallow any unique violation this function
	// might ever see, not just an already-exists edge.
	return strings.Contains(err.Error(), "UNIQUE constraint failed: media_edges")
}
