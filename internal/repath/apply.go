package repath

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// Errors Start refuses a run with.
var (
	ErrRunInProgress = errors.New("repath: a re-path run is already in progress")
	ErrScanRunning   = errors.New("repath: a scan is running for this storage location")
	ErrReadOnly      = errors.New("repath: storage location is read-only")
	ErrShuttingDown  = errors.New("repath: server is shutting down")
)

// maxSkippedItems bounds the skipped list a RunStatus keeps; Skipped counts
// every one.
const maxSkippedItems = 1000

const (
	reasonMismatch = "does not match the current plan; preview again"
	reasonShutdown = "server shut down before this group was moved"
)

// ApplyItem is one previewed move. Its strings are only compared with the
// recomputed plan, never used as filesystem paths. Older clients may omit
// SourceFingerprint, in which case preflight accepts only the target group's
// own files.
type ApplyItem struct {
	NodeID            int64
	From              string
	To                string
	SourceFingerprint string
}

// ApplyParams configures one run. OnDone, if set, is called once with the
// final status before the run stops counting as in progress.
type ApplyParams struct {
	Plan   PlanParams
	Items  []ApplyItem
	OnDone func(context.Context, RunStatus)
}

// SkippedItem is a requested move that was not carried out.
type SkippedItem struct {
	ApplyItem
	Reason string
}

// RunStatus describes the current run, or the last one since the server
// started.
type RunStatus struct {
	Running           bool
	StorageLocationID int64
	PathPrefix        string
	Total             int
	Moved             int
	Skipped           int
	SkippedItems      []SkippedItem
	// Error reports a run-level problem, such as old names that could not be
	// removed yet.
	Error          string
	StartedAtUnix  int64
	FinishedAtUnix int64
}

// Runner applies re-path plans in the background, one run at a time.
type Runner struct {
	db       *db.DB
	guard    *storage.Guard
	log      *slog.Logger
	nudge    func()
	shutdown <-chan struct{}

	mu     sync.Mutex
	closed bool
	status RunStatus
	wg     sync.WaitGroup

	// Test seams. Link and RenameNoReplace default to the Guard's methods.
	// Fault, if set, is called at "linked" and "committed"; an error stops
	// the run there without any cleanup, as a crash would.
	Link            func(oldname, newname string) error
	RenameNoReplace func(oldpath, newpath string) error
	Fault           func(stage string) error
}

// NewRunner builds a Runner. nudge (SSE) and shutdown may be nil.
func NewRunner(database *db.DB, guard *storage.Guard, log *slog.Logger, nudge func(), shutdown <-chan struct{}) *Runner {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Runner{db: database, guard: guard, log: log, nudge: nudge, shutdown: shutdown}
}

// Status returns a copy of the current or last run's status.
func (r *Runner) Status() RunStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.status
	st.SkippedItems = append([]SkippedItem(nil), r.status.SkippedItems...)
	return st
}

// Wait refuses further runs and joins the one in progress. Call it during
// shutdown, before the database closes.
func (r *Runner) Wait() {
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
	r.wg.Wait()
}

func (r *Runner) stopping() bool {
	select {
	case <-r.shutdown:
		return true
	default:
		return false
	}
}

// Start validates the request, claims the location (which blocks scans of it)
// and applies the items in the background.
func (r *Runner) Start(ctx context.Context, params ApplyParams) error {
	loc := params.Plan.Location
	if loc.Tier != "TIER3_MASTER_ARCHIVE" || loc.IsVirtual != 0 {
		return fmt.Errorf("%w (got tier %s, virtual=%v)", ErrInvalidLocation, loc.Tier, loc.IsVirtual != 0)
	}
	if loc.ReadOnly != 0 {
		return ErrReadOnly
	}
	root := filepath.Clean(loc.RootPath)
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return fmt.Errorf("repath: resolve location root: %w", err)
	}
	if _, _, _, err := validatePathPrefix(root, realRoot, params.Plan.PathPrefix); err != nil {
		return err
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.stopping() {
		return ErrShuttingDown
	}
	if r.status.Running {
		return ErrRunInProgress
	}
	// One writer transaction, so it is atomic against a scan job's own
	// check-then-create (pipeline.createScanJob).
	err = r.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		n, err := q.CountRunningScanJobsForLocation(ctx, sql.NullInt64{Int64: loc.ID, Valid: true})
		if err != nil {
			return err
		}
		if n > 0 {
			return ErrScanRunning
		}
		return q.InsertRepathRun(ctx, loc.ID)
	})
	if err != nil {
		return err
	}

	r.status = RunStatus{
		Running:           true,
		StorageLocationID: loc.ID,
		PathPrefix:        params.Plan.PathPrefix,
		Total:             len(params.Items),
		StartedAtUnix:     clock.Unix(),
	}
	r.wg.Add(1)
	// The run outlives the request that started it; shutdown is observed
	// between groups so a group is never abandoned half-way on purpose.
	go r.run(context.WithoutCancel(ctx), params)
	return nil
}

func (r *Runner) run(ctx context.Context, params ApplyParams) {
	defer r.wg.Done()
	locID := params.Plan.Location.ID
	defer func() {
		if err := r.db.InTx(ctx, func(q *sqlcgen.Queries) error { return q.DeleteRepathRun(ctx, locID) }); err != nil {
			r.log.Error("repath: release location", "locationID", locID, "err", err)
		}
		r.mu.Lock()
		r.status.FinishedAtUnix = clock.Unix()
		final := r.status
		final.Running = false
		r.mu.Unlock()
		if params.OnDone != nil {
			params.OnDone(ctx, final)
		}
		r.mu.Lock()
		r.status.Running = false
		r.mu.Unlock()
		r.broadcast()
	}()
	r.broadcast()

	if err := r.recover(ctx); err != nil {
		r.fail("finishing an earlier run: " + err.Error())
	}

	plan, err := Plan(ctx, r.db.Reader, params.Plan)
	if err != nil {
		r.fail("recompute plan: " + err.Error())
		r.skip(params.Items, "the plan could not be recomputed")
		return
	}

	requested := make(map[string]ApplyItem, len(params.Items))
	var invalid []ApplyItem
	for _, it := range params.Items {
		if _, dup := requested[it.From]; dup {
			invalid = append(invalid, it)
			continue
		}
		requested[it.From] = it
	}
	r.skip(invalid, "listed more than once")

	for _, g := range plan.groups {
		key := sourceGroupKey(g[0].From)
		source := plan.sources[key]
		var asked []ApplyItem
		var sourceNames map[string]bool
		matches := true
		for _, m := range g {
			it, ok := requested[m.From]
			if !ok {
				matches = false
				continue
			}
			delete(requested, m.From)
			asked = append(asked, it)
			if it.To != m.To || it.NodeID != m.NodeID ||
				(it.SourceFingerprint != "" && it.SourceFingerprint != source.fingerprint) {
				matches = false
			}
			if it.SourceFingerprint != "" {
				sourceNames = source.names
			}
		}
		switch {
		case len(asked) == 0:
			continue
		case g[0].Status != StatusMove:
			r.skip(asked, g[0].Reason)
		case !matches:
			r.skip(asked, reasonMismatch)
		case r.stopping():
			r.skip(asked, reasonShutdown)
		default:
			err := r.moveGroup(ctx, params.Plan.Location, g, plan.stored, sourceNames)
			var fault *faultError
			var leftover *leftoverError
			switch {
			case errors.As(err, &fault):
				r.fail(err.Error())
				return
			case err == nil || errors.As(err, &leftover):
				for _, item := range g {
					delete(source.names, path.Base(item.From))
				}
				r.moved(len(g))
				if leftover != nil {
					r.fail(leftover.Error())
				}
			default:
				r.log.Warn("repath: group not moved", "nodeID", g[0].NodeID, "err", err)
				r.skip(asked, err.Error())
			}
		}
		r.broadcast()
	}

	for _, it := range params.Items {
		if left, ok := requested[it.From]; ok && left == it {
			delete(requested, it.From)
			r.skip([]ApplyItem{it}, reasonMismatch)
		}
	}
}

type faultError struct{ err error }

func (e *faultError) Error() string { return "repath: interrupted: " + e.err.Error() }

// leftoverError means the group was moved but its journal is not yet clear.
type leftoverError struct{ err error }

func (e *leftoverError) Error() string {
	return "moved, but cleanup is unfinished and will be retried on the next apply or restart: " + e.err.Error()
}

func (r *Runner) fault(stage string) error {
	if r.Fault == nil {
		return nil
	}
	if err := r.Fault(stage); err != nil {
		return &faultError{err: err}
	}
	return nil
}

type fileMove struct {
	journalID int64
	item      Item
	from, to  string
	stored    string // the node row's file_path, "" without a row
	info      os.FileInfo
}

// moveGroup moves one group: journal every file, give every file its new
// name, update every row in one transaction, then drop the old names. Until
// that transaction commits, every file keeps a name that its row points at or
// can be rolled back to, so a failure moves nothing.
func (r *Runner) moveGroup(ctx context.Context, loc sqlcgen.StorageLocation, g []Item, stored map[string]string, sourceNames map[string]bool) error {
	// No metadata or sidecar write may land on a file while it has two names.
	pipeline.FileRewriteLock.Lock()
	defer pipeline.FileRewriteLock.Unlock()

	moves, err := r.preflight(loc, g, sourceNames)
	if err != nil {
		return err
	}
	for _, m := range moves {
		m.stored = stored[m.item.From]
	}
	if err := r.guard.MkdirAll(filepath.Dir(moves[0].to), 0o755); err != nil {
		return fmt.Errorf("create target directory: %w", err)
	}

	err = r.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		for _, m := range moves {
			id, err := q.InsertRepathMove(ctx, sqlcgen.InsertRepathMoveParams{
				StorageLocationID: loc.ID,
				NodeID:            sql.NullInt64{Int64: m.item.NodeID, Valid: m.item.NodeID != 0},
				FromPath:          m.from,
				ToPath:            m.to,
				SizeBytes:         m.info.Size(),
				MtimeNs:           m.info.ModTime().UnixNano(),
			})
			if err != nil {
				return err
			}
			m.journalID = id
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("journal move: %w", err)
	}

	rollback := func(cause error) error {
		if err := r.settleAll(ctx, moves); err != nil {
			r.log.Error("repath: roll back; will retry on the next apply or restart", "err", err)
		}
		return cause
	}
	for _, m := range moves {
		if err := r.place(m.from, m.to); err != nil {
			return rollback(fmt.Errorf("move %s: %w", m.item.From, err))
		}
	}
	if err := r.fault("linked"); err != nil {
		return err
	}

	err = r.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		for _, m := range moves {
			if err := commitMove(ctx, q, loc.ID, m); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return rollback(fmt.Errorf("update paths: %w", err))
	}
	if err := r.fault("committed"); err != nil {
		return err
	}

	if err := r.settleAll(ctx, moves); err != nil {
		return &leftoverError{err: err}
	}
	return nil
}

func commitMove(ctx context.Context, q *sqlcgen.Queries, locID int64, m *fileMove) error {
	occupied, err := q.CountNodesAtPathForRepath(ctx, m.to)
	if err != nil {
		return err
	}
	if occupied > 0 {
		return fmt.Errorf("target %s was indexed meanwhile", m.item.To)
	}
	if m.item.NodeID == 0 {
		indexed, err := q.CountNodesAtPathForRepath(ctx, m.from)
		if err != nil {
			return err
		}
		if indexed > 0 {
			return fmt.Errorf("%s was indexed meanwhile", m.item.From)
		}
		// It may be a recorded byte-identical copy of an indexed file.
		if err := q.MoveDuplicateCopyForRepath(ctx, sqlcgen.MoveDuplicateCopyForRepathParams{
			NewPath: m.to, StorageLocationID: locID, OldPath: m.from,
		}); err != nil {
			return err
		}
	} else {
		n, err := q.UpdateNodePathForRepath(ctx, sqlcgen.UpdateNodePathForRepathParams{
			NewPath: m.to, ID: m.item.NodeID, OldPath: m.stored, StorageLocationID: locID,
		})
		if err != nil {
			return err
		}
		if n != 1 {
			return fmt.Errorf("%s changed meanwhile", m.item.From)
		}
		if err := db.RecordNodePathHistory(ctx, q, m.item.NodeID, m.stored, m.to, db.PathOriginRepath, true); err != nil {
			return err
		}
	}
	return q.CommitRepathMove(ctx, m.journalID)
}

// preflight checks a group against the disk as it is now and resolves its
// absolute paths.
func (r *Runner) preflight(loc sqlcgen.StorageLocation, g []Item, sourceNames map[string]bool) ([]*fileMove, error) {
	root := filepath.Clean(loc.RootPath)
	moves := make([]*fileMove, 0, len(g))
	if sourceNames == nil {
		// Older clients only previewed the items in this target group.
		sourceNames = make(map[string]bool, len(g))
		for _, it := range g {
			sourceNames[path.Base(it.From)] = true
		}
	}
	for _, it := range g {
		m := &fileMove{
			item: it,
			from: filepath.Join(root, filepath.FromSlash(it.From)),
			to:   filepath.Join(root, filepath.FromSlash(it.To)),
		}
		// A nested location (an export folder inside the archive, say) or a
		// symlink leading elsewhere is not this location's to reorganise.
		for _, p := range []string{m.from, m.to} {
			resolved, err := r.guard.Resolve(p)
			if err != nil {
				return nil, err
			}
			if resolved.ID != loc.ID {
				return nil, fmt.Errorf("%s belongs to another storage location", p)
			}
		}
		info, err := os.Lstat(m.from)
		if err != nil {
			return nil, fmt.Errorf("source %s: %w", it.From, err)
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("source %s is not a regular file", it.From)
		}
		if _, err := os.Lstat(m.to); err == nil {
			return nil, fmt.Errorf("target %s already exists on disk", it.To)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("target %s: %w", it.To, err)
		}
		m.info = info
		moves = append(moves, m)
	}

	// Other target groups and in-place files share this source stem.
	// A new companion outside that snapshot would be left behind.
	entries, err := os.ReadDir(filepath.Dir(moves[0].from))
	if err != nil {
		return nil, fmt.Errorf("read source directory: %w", err)
	}
	stem := groupStem(path.Base(g[0].From))
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || sourceNames[name] || ignoreDiskFile(name) {
			continue
		}
		if groupStem(name) == stem {
			return nil, fmt.Errorf("%s appeared next to the group; preview again", name)
		}
	}
	return moves, nil
}

// place gives the file at from the name to, never replacing an existing file.
// Normally both names exist afterwards; without hardlink support the file is
// renamed and only to does.
func (r *Runner) place(from, to string) error {
	link := r.Link
	if link == nil {
		link = r.guard.Link
	}
	err := link(from, to)
	if !storage.IsLinkUnsupported(err) {
		return err
	}
	rename := r.RenameNoReplace
	if rename == nil {
		rename = r.guard.RenameNoReplace
	}
	err = rename(from, to)
	if !storage.IsRenameNoReplaceUnsupported(err) {
		return err
	}
	// Last resort on filesystems with neither: reserve the name exclusively,
	// so the plain (overwriting) rename can only replace our own empty file.
	reserved, err := r.guard.CreateExcl(to, 0o644)
	if err != nil {
		return err
	}
	mine, statErr := reserved.Stat()
	if err := errors.Join(statErr, reserved.Close()); err != nil {
		return err
	}
	if err := r.guard.Rename(from, to); err != nil {
		// Remove the reservation only while it is still our empty file.
		if now, lerr := os.Lstat(to); lerr == nil && now.Size() == 0 && os.SameFile(mine, now) {
			err = errors.Join(err, r.guard.Remove(to))
		}
		return err
	}
	return nil
}

// removeSecondName removes victim only if it is a second name of the file at
// keep, so no bytes can be lost.
func (r *Runner) removeSecondName(victim, keep string) error {
	vi, err := os.Lstat(victim)
	if err != nil {
		return err
	}
	ki, err := os.Lstat(keep)
	if err != nil {
		return err
	}
	if !vi.Mode().IsRegular() || !os.SameFile(vi, ki) {
		return fmt.Errorf("%s and %s are not the same file", victim, keep)
	}
	// Two spellings of one directory entry (a case-insensitive mount, an
	// aliased directory) are one name, not two.
	vd, err := os.Stat(filepath.Dir(victim))
	if err != nil {
		return err
	}
	kd, err := os.Stat(filepath.Dir(keep))
	if err != nil {
		return err
	}
	if os.SameFile(vd, kd) && strings.EqualFold(filepath.Base(victim), filepath.Base(keep)) {
		return fmt.Errorf("%s and %s are the same directory entry", victim, keep)
	}
	return r.guard.Remove(victim)
}

func (r *Runner) settleAll(ctx context.Context, moves []*fileMove) error {
	var errs []error
	for _, m := range moves {
		row, err := r.db.Reader.GetRepathMove(ctx, m.journalID)
		if err == nil {
			err = r.settle(ctx, row)
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// settle brings one journal entry to its end and deletes it: a COMMITTED
// move is finished (only the new name remains), a PENDING one rolled back
// (only the old name remains). It decides from what is on disk now. Where the
// files are not what the journal describes, it removes nothing. An error
// keeps the entry for the next attempt.
func (r *Runner) settle(ctx context.Context, e sqlcgen.RepathMove) error {
	keep, drop := e.FromPath, e.ToPath
	if e.State == "COMMITTED" {
		keep, drop = e.ToPath, e.FromPath
	}
	keepInfo, err := lstatIfPresent(keep)
	if err != nil {
		return err
	}
	dropInfo, err := lstatIfPresent(drop)
	if err != nil {
		return err
	}

	switch {
	case keepInfo != nil && dropInfo != nil:
		if os.SameFile(keepInfo, dropInfo) {
			if err := r.removeSecondName(drop, keep); err != nil {
				return err
			}
		} else {
			r.log.Warn("repath: both names exist but hold different files; leaving both", "from", e.FromPath, "to", e.ToPath)
		}
	case keepInfo != nil:
		// Nothing left to do.
	case dropInfo != nil:
		if dropInfo.Size() != e.SizeBytes || dropInfo.ModTime().UnixNano() != e.MtimeNs {
			// The row points at keep, which is gone: clearing the entry
			// would let a scan mark the node MISSING and index drop as new.
			return fmt.Errorf("repath: %s differs from the journal and %s is absent; move the file to %s, then restart or apply again", drop, keep, keep)
		}
		if err := r.place(drop, keep); err != nil {
			return err
		}
		if _, err := os.Lstat(drop); err == nil {
			if err := r.removeSecondName(drop, keep); err != nil {
				return err
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	default:
		// Neither name: an unmounted archive looks exactly like this, so
		// keep the entry unless the location visibly holds something.
		loc, err := r.db.Reader.GetStorageLocationByID(ctx, e.StorageLocationID)
		if err != nil {
			return err
		}
		if entries, err := os.ReadDir(loc.RootPath); err != nil || len(entries) == 0 {
			return fmt.Errorf("repath: %s and %s are both absent and the location looks unavailable", e.FromPath, e.ToPath)
		}
		r.log.Warn("repath: file no longer present under either name", "from", e.FromPath, "to", e.ToPath)
	}
	return r.db.InTx(ctx, func(q *sqlcgen.Queries) error { return q.DeleteRepathMove(ctx, e.ID) })
}

func lstatIfPresent(p string) (os.FileInfo, error) {
	info, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return info, err
}

// recover settles every journal entry an interrupted run left behind.
func (r *Runner) recover(ctx context.Context) error {
	rows, err := r.db.Reader.ListRepathMoves(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, row := range rows {
		if err := r.settle(ctx, row); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// RecoverAtStartup releases locations a crashed process still held and
// finishes or rolls back its journalled moves. Call it before any scan,
// watcher or run can start.
func (r *Runner) RecoverAtStartup(ctx context.Context) error {
	if err := r.db.InTx(ctx, func(q *sqlcgen.Queries) error { return q.DeleteAllRepathRuns(ctx) }); err != nil {
		return err
	}
	return r.recover(ctx)
}

func (r *Runner) broadcast() {
	if r.nudge != nil {
		r.nudge()
	}
}

func (r *Runner) moved(n int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status.Moved += n
}

func (r *Runner) skip(items []ApplyItem, reason string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status.Skipped += len(items)
	for _, it := range items {
		if len(r.status.SkippedItems) < maxSkippedItems {
			r.status.SkippedItems = append(r.status.SkippedItems, SkippedItem{ApplyItem: it, Reason: reason})
		}
	}
}

func (r *Runner) fail(msg string) {
	r.log.Warn("repath: " + msg)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.status.Error == "" {
		r.status.Error = msg
	}
}
