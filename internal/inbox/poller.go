package inbox

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/hashing"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// DefaultInterval is the pause between two polls, and so the shortest time a
// file must stay unchanged before it is taken.
const DefaultInterval = 10 * time.Second

// Poller lists the inbox on an interval. One goroutine does all the work, one
// file at a time.
type Poller struct {
	db     *db.DB
	guard  *storage.Guard
	log    *slog.Logger
	notify func()

	// root is the inbox folder as last seen with something in it. Only Poll
	// touches it.
	root fs.FileInfo

	// moveOps is the test seam of putBack's no-clobber moves; the zero value
	// uses the Guard's methods.
	moveOps storage.MoveOps

	// deps and userID are what filing an edit needs (WithFiling).
	deps   pipeline.ScanDeps
	userID int64
	// fresh holds the paths whose row this pass inserted or reset: their
	// size and mtime have not stayed unchanged over a pass yet. A sync.Map as
	// FileByHand reads it from another goroutine.
	fresh sync.Map
	// mu is held while one item is processed or filed, by the loop or by
	// FileByHand.
	mu sync.Mutex
	// life guards stop (the context Start runs under) and closed; hand joins
	// the FileByHand calls still running.
	life   sync.Mutex
	stop   context.Context
	closed bool
	hand   sync.WaitGroup
	// failStep is a test seam, see fault.
	failStep func(step string) error
	// candidateCap bounds the rows one match reads; reaching it holds the file.
	candidateCap int64

	wg        sync.WaitGroup
	startOnce sync.Once
}

// Option configures a Poller.
type Option func(*Poller)

// WithNotify sets the function called after a pass changed any row.
func WithNotify(fn func()) Option {
	return func(p *Poller) { p.notify = fn }
}

// WithFiling lets the poller file edits beside their originals. deps
// supplies the prober and the settings a scan reads files with; userID is
// recorded as the uploader of a filed edit. Without it every new file is held.
func WithFiling(deps pipeline.ScanDeps, userID int64) Option {
	return func(p *Poller) { p.deps, p.userID = deps, userID }
}

// NewPoller builds a Poller.
func NewPoller(database *db.DB, guard *storage.Guard, log *slog.Logger, opts ...Option) *Poller {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	p := &Poller{db: database, guard: guard, log: log, notify: func() {},
		candidateCap: graph.DocumentIDCandidateCap}
	for _, o := range opts {
		o(p)
	}
	p.deps.DB, p.deps.Guard, p.deps.Log = database, guard, log
	return p
}

// Start polls until ctx is cancelled. It does nothing once ctx is done, and
// only the first call starts a loop.
func (p *Poller) Start(ctx context.Context, interval time.Duration) {
	if ctx.Err() != nil {
		return
	}
	if interval <= 0 {
		interval = DefaultInterval
	}
	p.startOnce.Do(func() {
		p.life.Lock()
		p.stop = ctx
		p.life.Unlock()
		p.wg.Add(1)
		go func() {
			defer p.wg.Done()
			timer := time.NewTimer(0)
			defer timer.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-timer.C:
				}
				if err := p.Poll(ctx); err != nil && ctx.Err() == nil {
					p.log.Warn("inbox: poll failed", "err", err)
				}
				timer.Reset(interval)
			}
		}()
	})
}

// Wait joins the loop started by Start and any filing by hand, and refuses
// new ones.
func (p *Poller) Wait() {
	p.life.Lock()
	p.closed = true
	p.life.Unlock()
	p.wg.Wait()
	p.hand.Wait()
}

// join registers one filing by hand. Its context outlives the request that
// asked for it and is cancelled by shutdown; done ends it. ok is false once
// shutdown has begun.
func (p *Poller) join(ctx context.Context) (joined context.Context, done func(), ok bool) {
	p.life.Lock()
	defer p.life.Unlock()
	if p.closed || (p.stop != nil && p.stop.Err() != nil) {
		return nil, nil, false
	}
	p.hand.Add(1)
	joined, cancel := context.WithCancel(context.WithoutCancel(ctx))
	unhook := func() bool { return true }
	if p.stop != nil {
		unhook = context.AfterFunc(p.stop, cancel)
	}
	return joined, func() {
		unhook()
		cancel()
		p.hand.Done()
	}, true
}

// Poll makes one pass over the inbox. A missing or unreachable folder changes
// nothing.
func (p *Poller) Poll(ctx context.Context) error {
	box, ok := Location(p.guard)
	if !ok {
		return nil
	}
	entries, err := os.ReadDir(box.RootPath)
	if err != nil {
		p.log.Debug("inbox: folder unreachable", "path", box.RootPath, "err", err)
		return nil
	}
	rows, err := p.db.Reader.ListOpenInboxItems(ctx)
	if err != nil {
		return err
	}
	open := make(map[string]sqlcgen.InboxItem, len(rows))
	for _, r := range rows {
		open[r.Path] = r
	}

	changed := false
	defer func() {
		if changed {
			p.notify()
		}
	}()

	p.fresh.Clear()
	present := make(map[string]bool, len(entries))
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if SkipName(e.Name()) {
			continue
		}
		path := filepath.Join(box.RootPath, e.Name())
		info, err := os.Lstat(path)
		if err != nil {
			// Only "not there" says the file is gone.
			present[path] = !errors.Is(err, fs.ErrNotExist)
			continue
		}
		if !info.Mode().IsRegular() || !p.inInbox(box, path) {
			continue
		}
		present[path] = true

		item, known := open[path]
		switch {
		case !known:
			// A file that already is a node (a folder that was a library
			// before it became the inbox) is left alone.
			n, err := p.db.Reader.CountLiveNodesAtPath(ctx, path)
			if err != nil {
				return err
			}
			if n > 0 {
				continue
			}
			err = p.db.InTx(ctx, func(q *sqlcgen.Queries) error {
				return q.InsertInboxItem(ctx, sqlcgen.InsertInboxItemParams{
					FileName: e.Name(), Path: path, SizeBytes: info.Size(), MtimeNs: info.ModTime().UnixNano(),
				})
			})
			if err != nil {
				return err
			}
			p.fresh.Store(path, true)
			changed = true
		case item.SizeBytes != info.Size() || item.MtimeNs != info.ModTime().UnixNano():
			err := p.db.InTx(ctx, func(q *sqlcgen.Queries) error {
				return q.ResetChangedInboxItem(ctx, sqlcgen.ResetChangedInboxItemParams{
					ID: item.ID, SizeBytes: info.Size(), MtimeNs: info.ModTime().UnixNano(),
				})
			})
			if err != nil {
				return err
			}
			p.fresh.Store(path, true)
			changed = true
		case item.State == StateWaiting:
			settled, err := p.process(ctx, box, item, info)
			changed = changed || settled
			if err != nil {
				return err
			}
		}
	}

	if !p.folderStillThere(box.RootPath) {
		return nil
	}
	for path, item := range open {
		if present[path] || item.State == StateDismissed {
			continue
		}
		// A device upload may have placed this file after the folder was
		// listed; closing its row would lose which device sent it.
		if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() && p.inInbox(box, path) {
			continue
		}
		if err := p.db.InTx(ctx, func(q *sqlcgen.Queries) error { return q.CloseInboxItem(ctx, item.ID) }); err != nil {
			return err
		}
		changed = true
	}
	return nil
}

// folderStillThere reports whether a missing file can be believed. A share that
// drops out, during a pass or before it, makes every file look gone: the folder
// must still list, and if it lists as empty it must be the very folder files
// were last seen in. An unmounted mount point is an empty, different one. After
// a restart, rows of an emptied inbox are kept until something is in it again.
func (p *Poller) folderStillThere(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return false
	}
	if len(entries) > 0 {
		p.root = info
		return true
	}
	return p.root != nil && os.SameFile(p.root, info)
}

// inInbox reports whether path still resolves inside the inbox, symlinks
// followed.
func (p *Poller) inInbox(box storage.Location, path string) bool {
	loc, err := p.guard.Resolve(path)
	return err == nil && loc.ID == box.ID && loc.Inbox
}

// unchanged reports whether path is still the regular file info describes.
func unchanged(path string, info fs.FileInfo) bool {
	now, err := os.Lstat(path)
	return err == nil && now.Mode().IsRegular() && os.SameFile(now, info) &&
		now.Size() == info.Size() && now.ModTime().Equal(info.ModTime())
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(b []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(b)
}

// hashOpen opens path through the guard and hashes it. The returned info is
// the opened file's.
func hashOpen(ctx context.Context, guard *storage.Guard, path string) (string, fs.FileInfo, error) {
	f, err := guard.OpenRead(path)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return "", nil, err
	}
	if !info.Mode().IsRegular() {
		return "", nil, &fs.PathError{Op: "hash", Path: path, Err: fs.ErrInvalid}
	}
	hash, err := hashing.FullHash(ctxReader{ctx, f})
	return hash, info, err
}

// process hashes a ready file and settles its row. It reports whether the row
// changed. A file that changed or vanished while being read is left for the
// next pass.
func (p *Poller) process(ctx context.Context, box storage.Location, item sqlcgen.InboxItem, info fs.FileInfo) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	// The row may have changed while another item held the lock.
	current, err := p.db.Reader.GetInboxItem(ctx, item.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil || current.State != StateWaiting {
		return false, err
	}
	hash, opened, err := hashOpen(ctx, p.guard, item.Path)
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err != nil {
		if _, dirErr := os.ReadDir(box.RootPath); dirErr != nil || !unchanged(item.Path, info) {
			return false, nil //nolint:nilerr // left for the next pass
		}
		p.log.Warn("inbox: read failed", "item", item.ID, "err", err)
		return p.settle(ctx, item, StateFailed, ReasonReadError, "")
	}
	if !os.SameFile(opened, info) || !unchanged(item.Path, info) {
		return false, nil
	}

	// Before the duplicate check: two renders of one timeline have identical
	// manifests, and each needs its own.
	if isManifest(item.FileName) && p.canFile() {
		return p.holdManifest(ctx, box, item, info, hash)
	}

	nodes, err := p.db.Reader.ListArchiveNodesByContentHash(ctx, &hash)
	if err != nil {
		return false, err
	}
	for _, n := range nodes {
		proof, ok := ProveArchived(ctx, p.guard, n, hash, info)
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if ok {
			return p.fileDuplicate(ctx, box, item, info, hash, n, proof)
		}
	}
	if len(nodes) > 0 {
		return p.settle(ctx, item, StateHeld, ReasonDuplicateUnverified, hash)
	}
	return p.match(ctx, box, item, info, hash)
}

// match decides what happens to a ready file the archive does not already
// hold (docs/curation.md 5.2): with exactly one possible original it is filed
// as its edit, otherwise it waits for a person.
func (p *Poller) match(ctx context.Context, box storage.Location, item sqlcgen.InboxItem, info fs.FileInfo, hash string) (bool, error) {
	ext := filepath.Ext(item.FileName)
	if !p.canFile() || !isMedia(ext) {
		return p.settle(ctx, item, StateHeld, ReasonNoMatch, hash)
	}
	if mediatype.IsVideo(ext) {
		if done, changed, err := p.matchFinal(ctx, box, item, info, hash); done {
			return changed, err
		}
	}
	found, how, holdReason, err := p.findOriginals(ctx, item.FileName, item.Path, func() (*pipeline.Result, error) {
		return pipeline.ProcessFile(ctx, p.deps, box,
			indexer.Record{Path: item.Path, Size: info.Size(), ModTime: info.ModTime()},
			pipeline.WithPrecomputedFullHash(hash))
	})
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err == nil && !unchanged(item.Path, info) {
		return false, nil
	}
	if err == nil && len(found) == 1 && how != matchCapped {
		if err = p.fileEdit(ctx, p.inboxFiling(box, item, info, hash), found[0], how, review{}, renderManifest{}); err == nil {
			return true, nil
		}
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if errors.Is(err, ErrItemChanged) || errors.Is(err, ErrFileChanged) {
			return false, nil
		}
	}
	if err != nil {
		p.log.Warn("inbox: filing failed", "item", item.ID, "err", err)
		return p.settle(ctx, item, StateFailed, ReasonFilingFailed, hash)
	}
	if len(found) == 0 {
		return p.settle(ctx, item, StateHeld, holdReason, hash)
	}
	list, err := candidatesJSON(found)
	if err != nil {
		return false, err
	}
	return p.settleWith(ctx, item, StateHeld, ReasonSeveralMatches, hash, list)
}

// ProveArchived reads the node's file and reports whether it shows the archive
// holds the content hash names. The row alone is not enough: a device may have
// asserted the hash, or the file may be gone or damaged.
//
//   - The file hashes to hash: the bytes are there.
//   - The server rewrote the file (hash is its ingest_full_hash, of the same
//     size): the file must still be the one the row describes, by its
//     full_hash, or by size and mtime while the new hash is not computed yet.
//
// A file that is the inbox file itself (a hard link or a second mount of the
// same folder) proves nothing, as removing one removes the other.
//
// box describes the inbox file. It is nil when there is none yet, and then
// only the first case can prove anything.
func ProveArchived(ctx context.Context, guard *storage.Guard, n sqlcgen.ListArchiveNodesByContentHashRow,
	hash string, box fs.FileInfo,
) (fs.FileInfo, bool) {
	loc, err := guard.Resolve(n.FilePath)
	if err != nil || loc.IsVirtual || loc.Tier != "TIER3_MASTER_ARCHIVE" || guard.IsReserved(n.FilePath) {
		return nil, false
	}
	current, info, err := hashOpen(ctx, guard, n.FilePath)
	if err != nil || os.SameFile(info, box) {
		return nil, false
	}
	if current == hash {
		return info, true
	}
	rewritten := box != nil && n.IngestFullHash != nil && *n.IngestFullHash == hash &&
		n.IngestSizeBytes.Valid && n.IngestSizeBytes.Int64 == box.Size()
	if !rewritten {
		return nil, false
	}
	if n.FullHash != nil {
		return info, current == *n.FullHash
	}
	return info, info.Size() == n.SizeBytes && info.ModTime().Unix() == n.MtimeUnix
}

// fileDuplicate marks the item FILED against node and removes the inbox file.
// The row is committed first: it refuses an item dismissed meanwhile, and a
// node that stopped being a live archive node.
func (p *Poller) fileDuplicate(ctx context.Context, box storage.Location, item sqlcgen.InboxItem, info fs.FileInfo,
	hash string, node sqlcgen.ListArchiveNodesByContentHashRow, proof fs.FileInfo,
) (bool, error) {
	var settled bool
	err := p.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		nodes, err := q.ListArchiveNodesByContentHash(ctx, &hash)
		if err != nil {
			return err
		}
		for _, n := range nodes {
			if n.ID != node.ID || n.FilePath != node.FilePath {
				continue
			}
			rows, err := q.SettleInboxItem(ctx, settleParams(item, StateFiled, ReasonDuplicate, hash, n.ID))
			settled = rows > 0
			return err
		}
		return nil
	})
	if err != nil || !settled {
		return false, err
	}

	if !p.inInbox(box, item.Path) || !unchanged(item.Path, info) {
		return true, p.removeFailed(ctx, item.ID)
	}
	if err := p.removeFiled(box, item, info, node.FilePath, proof); err != nil {
		p.log.Warn("inbox: remove filed file", "item", item.ID, "err", err)
		return true, p.removeFailed(ctx, item.ID)
	}
	p.log.Info("inbox: removed a file the archive already holds", "item", item.ID, "node", node.ID)
	return true, nil
}

// removeFiled removes the item's file, described by info, moving it to a hidden
// name first. Either file can change after the checks before the move, so both
// are checked again between the move and the removal: what was moved must still
// be the file that was hashed, and archivePath must still open as the file proof
// describes. Two network mounts of one folder give the same file different
// device and inode numbers, so the only sure sign that archivePath is this very
// file is that it stops opening once the file is moved. A failed check puts the
// file back.
func (p *Poller) removeFiled(box storage.Location, item sqlcgen.InboxItem, info fs.FileInfo,
	archivePath string, proof fs.FileInfo,
) error {
	aside := filepath.Join(box.RootPath, ".filing-"+strconv.FormatInt(item.ID, 10))
	if _, err := os.Lstat(aside); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s is in the way: %w", aside, fs.ErrExist)
	}
	if err := p.guard.Rename(item.Path, aside); err != nil {
		return err
	}
	err := p.stillProven(archivePath, proof)
	if err == nil && !unchanged(aside, info) {
		err = errors.New("the inbox file changed while it was being filed")
	}
	if err == nil {
		if err = p.guard.Remove(aside); err == nil {
			return nil
		}
	}
	return errors.Join(err, p.putBack(box, item, aside))
}

// stillProven reports, as an error, that archivePath no longer opens as the
// file proof describes.
func (p *Poller) stillProven(archivePath string, proof fs.FileInfo) error {
	f, err := p.guard.OpenRead(archivePath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	now, err := f.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(now, proof) || now.Size() != proof.Size() || !now.ModTime().Equal(proof.ModTime()) {
		return errors.New("the archived copy changed after it was read")
	}
	return nil
}

// putBack moves aside back to the item's name, never replacing a file. An
// editor may have written a new one there meanwhile; the old one then gets a
// visible name of its own and is taken in like any other file. With both names
// taken it stays at aside.
func (p *Poller) putBack(box storage.Location, item sqlcgen.InboxItem, aside string) error {
	err := p.guard.MoveNoReplace(aside, item.Path, p.log, p.moveOps)
	if !errors.Is(err, fs.ErrExist) {
		return err
	}
	return p.guard.MoveNoReplace(aside, filepath.Join(box.RootPath,
		"recovered-"+strconv.FormatInt(item.ID, 10)+"-"+item.FileName), p.log, p.moveOps)
}

func (p *Poller) removeFailed(ctx context.Context, id int64) error {
	return p.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.MarkInboxRemoveFailed(ctx, sqlcgen.MarkInboxRemoveFailedParams{
			ID: id, Reason: sql.NullString{String: ReasonRemoveFailed, Valid: true},
		})
	})
}

func (p *Poller) settle(ctx context.Context, item sqlcgen.InboxItem, state, reason, hash string) (bool, error) {
	return p.settleWith(ctx, item, state, reason, hash, "")
}

func (p *Poller) settleWith(ctx context.Context, item sqlcgen.InboxItem, state, reason, hash, candidates string) (bool, error) {
	var rows int64
	err := p.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		params := settleParams(item, state, reason, hash, 0)
		params.CandidatesJson = sql.NullString{String: candidates, Valid: candidates != ""}
		var err error
		rows, err = q.SettleInboxItem(ctx, params)
		return err
	})
	return rows > 0, err
}

func settleParams(item sqlcgen.InboxItem, state, reason, hash string, nodeID int64) sqlcgen.SettleInboxItemParams {
	return sqlcgen.SettleInboxItemParams{
		ID: item.ID, SizeBytes: item.SizeBytes, MtimeNs: item.MtimeNs, State: state,
		Reason:      sql.NullString{String: reason, Valid: true},
		FullHash:    sql.NullString{String: hash, Valid: hash != ""},
		FiledNodeID: sql.NullInt64{Int64: nodeID, Valid: nodeID != 0},
	}
}
