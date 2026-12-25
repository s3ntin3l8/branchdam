package inbox

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/hashing"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/publish/dirty"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

const (
	probeTimeout = time.Minute
	// writeTimeout bounds one exiftool rewrite of a staged video.
	writeTimeout = 30 * time.Minute
)

// Errors FileByHand returns for a request it cannot carry out.
var (
	ErrItemNotFound = errors.New("inbox item not found")
	ErrNotHeld      = errors.New("only a held or failed item can be filed")
	ErrFileChanged  = errors.New("the file is gone or has changed; wait for the next poll")
	ErrDuplicate    = errors.New("the archive already holds this file")
	ErrBadOriginal  = errors.New("the original must be a photo or video in the archive")
	ErrNotMedia     = errors.New("only a photo or video can be filed as an edit")
	ErrNotVideo     = errors.New("only a video can be filed as a final")
	ErrNoArchive    = errors.New("there is no writable archive location")
	ErrUnavailable  = errors.New("filing needs an inbox and exiftool")
	// ErrItemChanged means the row was dismissed or changed while it was filed.
	ErrItemChanged = errors.New("the inbox item changed while it was being filed")
)

// review is who accepted the lineage of a filed edit. The zero value is the
// edit_inbox resolver itself.
type review struct {
	by, source string
}

// canFile reports whether this poller was given what filing needs.
func (p *Poller) canFile() bool {
	return p.deps.Prober != nil && p.deps.Prober.HasExiftool()
}

// fault is a test seam: it fails a filing step on demand.
func (p *Poller) fault(step string) error {
	if p.failStep == nil {
		return nil
	}
	return p.failStep(step)
}

// FileByHand files a held item as an edit of the original a person picked. A
// large copy is not abandoned when the caller's context ends, only when the
// server shuts down.
func (p *Poller) FileByHand(ctx context.Context, itemID, originalID int64, reviewedBy, reviewSource string) error {
	return p.byHand(ctx, itemID, func(ctx context.Context, box storage.Location, item sqlcgen.InboxItem,
		info fs.FileInfo, hash string,
	) error {
		o, ok, err := p.toOriginal(ctx, originalID)
		if err != nil {
			return err
		}
		if !ok || !isMedia(o.FileExt) {
			return ErrBadOriginal
		}
		return p.fileEdit(ctx, p.inboxFiling(box, item, info, hash), o, matchManual,
			review{by: reviewedBy, source: reviewSource}, renderManifest{})
	})
}

// byHand checks that a held or failed item can still be filed and that the
// archive does not hold it already, then runs file under the poller's lock.
func (p *Poller) byHand(ctx context.Context, itemID int64,
	file func(context.Context, storage.Location, sqlcgen.InboxItem, fs.FileInfo, string) error,
) error {
	ctx, done, ok := p.join(ctx)
	if !ok {
		return ErrUnavailable
	}
	defer done()
	p.mu.Lock()
	defer p.mu.Unlock()

	item, err := p.db.Reader.GetInboxItem(ctx, itemID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrItemNotFound
	}
	if err != nil {
		return err
	}
	if item.State != StateHeld && item.State != StateFailed {
		return ErrNotHeld
	}
	box, ok := Location(p.guard)
	if !ok || !p.canFile() {
		return ErrUnavailable
	}
	if !isMedia(filepath.Ext(item.FileName)) {
		return ErrNotMedia
	}
	info, err := os.Lstat(item.Path)
	if err != nil || !info.Mode().IsRegular() || !p.inInbox(box, item.Path) ||
		info.Size() != item.SizeBytes || info.ModTime().UnixNano() != item.MtimeNs {
		return ErrFileChanged
	}
	hash, opened, err := hashOpen(ctx, p.guard, item.Path)
	if err != nil {
		return err
	}
	if !os.SameFile(opened, info) || !unchanged(item.Path, info) {
		return ErrFileChanged
	}
	nodes, err := p.db.Reader.ListArchiveNodesByContentHash(ctx, &hash)
	if err != nil {
		return err
	}
	// A row alone is no proof (see ProveArchived): a duplicate_unverified
	// item is filed when a person asks for it.
	for _, n := range nodes {
		_, proven := ProveArchived(ctx, p.guard, n, hash, info)
		if err := ctx.Err(); err != nil {
			return err
		}
		if proven {
			return ErrDuplicate
		}
	}
	return file(ctx, box, item, info, hash)
}

// stage copies the file being filed to a hidden staging file in dir. It returns
// the staging path and the fast hash of the bytes as they arrived.
func (p *Poller) stage(ctx context.Context, in filing, dir string) (string, string, error) {
	src, err := p.guard.OpenRead(in.item.Path)
	if err != nil {
		return "", "", err
	}
	defer func() { _ = src.Close() }()

	// p.mu is held, so anything staged under this file's name was left by a
	// process that died. exiftool refuses to write while its own temporary
	// file from such a run is there.
	staged := filepath.Join(dir, in.stageName)
	if err := p.removeStaged(staged); err != nil {
		return "", "", err
	}
	dst, err := p.guard.CreateExcl(staged, 0o644)
	if err != nil {
		return "", "", err
	}
	fail := func(err error) (string, string, error) {
		_ = dst.Close()
		return staged, "", err
	}
	copied, err := hashing.FullHash(io.TeeReader(ctxReader{ctx, src}, dst))
	if err != nil {
		return fail(err)
	}
	if copied != in.hash {
		return fail(ErrFileChanged)
	}
	if err := p.fault("copy"); err != nil {
		return fail(err)
	}
	info, err := dst.Stat()
	if err != nil {
		return fail(err)
	}
	fast, err := hashing.FastHash(dst, info.Size())
	if err != nil {
		return fail(err)
	}
	return staged, fast, dst.Close()
}

// removeStaged removes a staging file and what exiftool may have left beside it.
func (p *Poller) removeStaged(staged string) error {
	var errs []error
	for _, path := range []string{staged, staged + "_exiftool_tmp"} {
		if err := p.guard.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// hashAndSync hashes the tagged staging file and flushes it to disk.
func (p *Poller) hashAndSync(ctx context.Context, path string) (string, error) {
	f, err := p.guard.OpenRead(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	hash, err := hashing.FullHash(ctxReader{ctx, f})
	if err != nil {
		return "", err
	}
	return hash, f.Sync()
}

// nextSequence is one more than the highest edit number the original has in
// the database, or that its stem has on disk or on any recorded path there.
func (p *Poller) nextSequence(ctx context.Context, o original) (int64, error) {
	dir := filepath.Dir(o.FilePath)
	highest, err := p.db.Reader.MaxEditSequence(ctx, o.ID)
	if err != nil {
		return 0, err
	}
	taken := regexp.MustCompile(`(?i)^` + regexp.QuoteMeta(strings.TrimSuffix(o.FileName, filepath.Ext(o.FileName))) +
		`_edit_(\d{1,9})(\.|$)`)
	see := func(name string) {
		if m := taken.FindStringSubmatch(name); m != nil {
			if n, err := strconv.ParseInt(m[1], 10, 64); err == nil && n > highest {
				highest = n
			}
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, err
	}
	for _, e := range entries {
		see(e.Name())
	}
	prefix := dir + string(filepath.Separator)
	paths, err := p.db.Reader.ListNodePathsBetween(ctx, sqlcgen.ListNodePathsBetweenParams{
		Low: prefix, High: dir + string(filepath.Separator+1),
	})
	if err != nil {
		return 0, err
	}
	for _, path := range paths {
		if filepath.Dir(path) == dir {
			see(filepath.Base(path))
		}
	}
	return highest + 1, nil
}

// place renames staged to the next free edit name beside the original.
// Nothing is replaced. The caller holds p.mu, so two files never race for one
// number. On an error the returned path is set if this file is there anyway (a
// link whose old name could not be dropped), for the caller to remove.
func (p *Poller) place(ctx context.Context, staged string, o original, ext string) (string, int64, error) {
	n, err := p.nextSequence(ctx, o)
	if err != nil {
		return "", 0, err
	}
	stem := strings.TrimSuffix(o.FileName, filepath.Ext(o.FileName))
	for ; ; n++ {
		target := filepath.Join(filepath.Dir(o.FilePath), stem+"_edit_"+strconv.FormatInt(n, 10)+ext)
		err := p.guard.MoveNoReplace(staged, target, p.log, p.moveOps)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			mine, serr := os.Lstat(staged)
			now, terr := os.Lstat(target)
			if serr != nil || terr != nil || !os.SameFile(mine, now) {
				target = ""
			}
		}
		return target, n, err
	}
}

// fileEdit files a file as an edit of o: stage, tag, hash, move into place,
// commit, then hand the source to in.from. A render manifest, if there is one,
// is filed beside the edit. On any failure before the commit nothing stays in
// the archive and the source is untouched. No filesystem call runs inside the
// transaction. The caller holds p.mu.
func (p *Poller) fileEdit(ctx context.Context, in filing, o original, how string, by review,
	manifest renderManifest,
) (err error) {
	loc, err := p.guard.Resolve(o.FilePath)
	if err != nil {
		return err
	}
	if loc.IsVirtual || loc.Inbox || loc.Tier != "TIER3_MASTER_ARCHIVE" || p.guard.IsReserved(o.FilePath) {
		return ErrBadOriginal
	}

	// staged and target name what this call has put in the archive and not
	// yet recorded.
	var staged, target, stagedManifest, manifestTarget string
	recorded := false
	defer func() {
		if err == nil || recorded {
			return
		}
		var rmErr error
		if staged != "" {
			rmErr = p.removeStaged(staged)
		}
		for _, path := range []string{target, stagedManifest, manifestTarget} {
			if path == "" {
				continue
			}
			if e := p.guard.Remove(path); e != nil && !errors.Is(e, fs.ErrNotExist) {
				rmErr = errors.Join(rmErr, e)
			}
		}
		if rmErr != nil {
			p.log.Warn("inbox: remove unrecorded archive file", "item", in.item.ID, "err", rmErr)
		}
	}()

	var arrivedFast string
	staged, arrivedFast, err = p.stage(ctx, in, filepath.Dir(o.FilePath))
	if err != nil {
		return fmt.Errorf("stage: %w", err)
	}
	if err := p.guard.CheckWrite(staged); err != nil {
		return err
	}
	writeCtx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	if err := p.deps.Prober.WriteTags(writeCtx, staged, map[string]string{
		"XMP-xmpMM:DerivedFromDocumentID": o.NodeUuid,
		"XMP-xmpMM:OriginalDocumentID":    o.NodeUuid,
	}); err != nil {
		return fmt.Errorf("write lineage tags: %w", err)
	}
	if err := p.fault("tags"); err != nil {
		return err
	}
	tagged, err := p.hashAndSync(ctx, staged)
	if err != nil {
		return fmt.Errorf("hash: %w", err)
	}
	if err := p.fault("hash"); err != nil {
		return err
	}
	var sequence int64
	target, sequence, err = p.place(ctx, staged, o, filepath.Ext(in.item.FileName))
	if err != nil {
		return fmt.Errorf("move into place: %w", err)
	}
	if err := p.fault("rename"); err != nil {
		return err
	}
	placed, err := os.Lstat(target)
	if err != nil {
		return err
	}
	result, err := pipeline.ProcessFile(ctx, p.deps, loc,
		indexer.Record{Path: target, Size: placed.Size(), ModTime: placed.ModTime()},
		pipeline.WithPrecomputedFullHash(tagged))
	if err != nil {
		return fmt.Errorf("index: %w", err)
	}
	if err := p.fault("index"); err != nil {
		return err
	}

	var manifestResult *pipeline.Result
	if manifest.info != nil {
		stagedManifest = filepath.Join(filepath.Dir(target), manifest.stageName)
		if err := p.stageBytes(stagedManifest, manifest.data); err != nil {
			return fmt.Errorf("stage manifest: %w", err)
		}
		if err := p.fault("manifest-stage"); err != nil {
			return err
		}
		name := manifestNameFor(filepath.Base(target), in.item.FileName, manifest.item.FileName)
		path := filepath.Join(filepath.Dir(target), name)
		if err := p.guard.MoveNoReplace(stagedManifest, path, p.log, p.moveOps); err != nil {
			// A link whose old name could not be dropped left this file
			// there anyway: remove it with the rest.
			mine, serr := os.Lstat(stagedManifest)
			if now, terr := os.Lstat(path); serr == nil && terr == nil && os.SameFile(mine, now) {
				manifestTarget = path
			}
			return fmt.Errorf("move manifest into place: %w", err)
		}
		manifestTarget = path
		if err := p.fault("manifest-move"); err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		manifestResult, err = pipeline.ProcessFile(ctx, p.deps, loc,
			indexer.Record{Path: path, Size: info.Size(), ModTime: info.ModTime()},
			pipeline.WithPrecomputedFullHash(manifest.hash))
		if err != nil {
			return fmt.Errorf("index manifest: %w", err)
		}
		if err := p.fault("manifest-index"); err != nil {
			return err
		}
	}

	nodeID, err := p.commitEdit(ctx, loc, in, *result, arrivedFast, o, sequence, how, by, manifest, manifestResult)
	if err != nil {
		return err
	}
	recorded = true
	p.log.Info("inbox: filed an edit", "item", in.item.ID, "node", nodeID, "original", o.ID, "matched", how)

	// The edit is filed. From here a failure only leaves the source.
	video := placedFile{nodeID: nodeID, path: target, hash: result.FullHash, info: placed}
	var filedManifest *placedFile
	if manifestTarget != "" {
		filedManifest = &placedFile{path: manifestTarget, hash: manifest.hash}
		pipeline.ResolveNodeEdges(ctx, p.deps, manifestTarget, nil)
	}
	return in.from.finish(ctx, video, filedManifest)
}

// commitEdit records the placed file, its version, origin and lineage, and
// what its source says, in one transaction.
func (p *Poller) commitEdit(ctx context.Context, loc storage.Location, in filing, result pipeline.Result,
	arrivedFast string, o original, sequence int64, how string, by review,
	manifest renderManifest, manifestResult *pipeline.Result,
) (int64, error) {
	item, info := in.item, in.info
	evidence, err := json.Marshal(map[string]any{"matched": how, "export_name": item.FileName})
	if err != nil {
		return 0, err
	}
	state, confidence := "AUTO_ACCEPTED", 1.0
	if how == matchStem {
		confidence = 0.95
	}
	if how == matchManual {
		state = "CONFIRMED"
	}
	var nodeID int64
	err = p.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		now, err := q.GetEditOriginal(ctx, o.ID)
		if err != nil || now.FilePath != o.FilePath {
			return errors.Join(ErrBadOriginal, err)
		}
		if err := in.from.release(ctx, q); err != nil {
			return err
		}
		node, err := pipeline.InsertNodeTx(ctx, q, loc.ID, result, p.userID, p.log)
		if err != nil {
			return err
		}
		nodeID = node.ID
		if err := q.SetNodeIngestHashes(ctx, sqlcgen.SetNodeIngestHashesParams{
			ID: node.ID, IngestFullHash: &in.hash, IngestFastHash: &arrivedFast,
			IngestSizeBytes: sql.NullInt64{Int64: info.Size(), Valid: true},
		}); err != nil {
			return err
		}
		if err := q.InsertEditVersion(ctx, sqlcgen.InsertEditVersionParams{
			NodeID: node.ID, OriginalNodeID: o.ID, ExportName: strings.ToLower(item.FileName), Sequence: sequence,
		}); err != nil {
			return err
		}
		if err := in.from.setOrigin(ctx, q, item, node.ID); err != nil {
			return err
		}
		if err := linkEdit(ctx, q, sqlcgen.SetEditInboxEdgeParams{
			SourceNodeID: o.ID, TargetNodeID: node.ID, Confidence: confidence, EvidenceJson: string(evidence),
			ReviewState:  state,
			ReviewedBy:   sql.NullString{String: by.by, Valid: by.by != ""},
			ReviewSource: sql.NullString{String: by.source, Valid: by.source != ""},
		}); err != nil {
			return err
		}
		var filedManifest *placedFile
		if manifestResult != nil {
			id, err := p.manifestNodeTx(ctx, q, loc.ID, in.from, manifest, *manifestResult)
			if err != nil {
				return err
			}
			filedManifest = &placedFile{nodeID: id, path: manifestResult.Path, hash: manifest.hash}
		}
		video := placedFile{nodeID: node.ID, path: result.Path, hash: result.FullHash}
		if err := in.from.record(ctx, q, video, filedManifest, ReasonEdit); err != nil {
			return err
		}
		return p.fault("commit")
	})
	return nodeID, err
}

// linkEdit writes the lineage edge from an original to its edit and marks
// both for the publish worker.
func linkEdit(ctx context.Context, q *sqlcgen.Queries, edge sqlcgen.SetEditInboxEdgeParams) error {
	cycle, err := q.WouldCreateCycle(ctx, sqlcgen.WouldCreateCycleParams{
		ChildNodeID: edge.TargetNodeID, ParentNodeID: edge.SourceNodeID,
	})
	if err != nil {
		return err
	}
	if cycle {
		return errors.New("the lineage edge would close a cycle")
	}
	if err := q.SetEditInboxEdge(ctx, edge); err != nil {
		return err
	}
	if err := q.UpdateMediaNodeGraphStatus(ctx, sqlcgen.UpdateMediaNodeGraphStatusParams{
		ID: edge.TargetNodeID, GraphStatus: "LINKED",
	}); err != nil {
		return err
	}
	return dirty.MarkTx(ctx, q, edge.SourceNodeID, edge.TargetNodeID)
}
