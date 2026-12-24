package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/fields"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/metadata"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/settings"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// Sidecar write-back (issue #745, docs/operations.md "Writing sidecars"): for
// a storage location that sets writeSidecars, the metadata a person curated
// in branchDAM (rating, label, title, caption, creator, copyright and tags)
// is written to an XMP sidecar next to the original, a few seconds after the
// edit. Only values a person or the assistant set are written: what the file
// itself already carries stays in the file. The original is never written.
//
// Loop-breaking: the sidecar carries branchdam:contentHash. While it matches,
// the document is branchDAM's own write and probe.Prober drops the values it
// declares as owned before they could be projected as embedded metadata; once
// another tool changes the file the hash no longer matches and everything in
// it is ingested as embedded, user values still winning.

// sidecarDebounce is how long a burst of edits is gathered before the
// sidecars are written.
const sidecarDebounce = 5 * time.Second

// sidecarBatch bounds how many nodes one flush loads at a time.
const sidecarBatch = 200

// maxSidecarBytes bounds the existing sidecar a merge will read.
const maxSidecarBytes = 4 << 20

// sidecarWriter collects the nodes whose curated metadata changed and writes
// their sidecars after a debounce.
type sidecarWriter struct {
	s        *Server
	debounce time.Duration

	mu     sync.Mutex
	dirty  map[int64]struct{}
	timer  *time.Timer
	closed bool
	wg     sync.WaitGroup
	// flushMu serialises flushes, so two passes never write the same
	// sidecar at once.
	flushMu sync.Mutex

	// ovMu guards the cached storageLocation.* overrides. Loading them is a
	// whole-table app_settings read, and markSidecars runs once per field or
	// tag change, so caching keeps a bulk tag edit from re-reading the table
	// per asset. handlePutStorageLocation calls invalidateOverrides after a
	// successful write, which is what lets an edit apply to the very next
	// write-back; a restart starts from an empty cache either way.
	ovMu    sync.Mutex
	ovCache map[string]settings.StorageLocationOverride
	ovValid bool
}

func newSidecarWriter(s *Server) *sidecarWriter {
	return &sidecarWriter{s: s, debounce: sidecarDebounce, dirty: map[int64]struct{}{}}
}

// WaitSidecars joins the pending debounce and any flush in progress. The
// server's shutdown channel must already be closed; main calls it before
// closing the database.
func (s *Server) WaitSidecars() {
	if s.sidecars == nil {
		return
	}
	w := s.sidecars
	w.mu.Lock()
	w.closed = true
	if w.timer != nil && w.timer.Stop() {
		w.wg.Done()
	}
	w.timer = nil
	w.mu.Unlock()
	w.wg.Wait()
}

// markSidecars records that the curated metadata of nodeIDs changed. It is a
// no-op, and never touches the disk, unless some location opted in.
//
//nolint:contextcheck // the only I/O here is a cached settings read that one request's cancellation must not decide; the write-back runs later
func (s *Server) markSidecars(nodeIDs ...int64) {
	w := s.sidecars
	if w == nil || len(nodeIDs) == 0 || !w.anyEnabled() {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	for _, id := range nodeIDs {
		w.dirty[id] = struct{}{}
	}
	if w.timer == nil {
		w.wg.Add(1)
		w.timer = time.AfterFunc(w.debounce, func() {
			defer w.wg.Done()
			w.mu.Lock()
			w.timer = nil
			w.mu.Unlock()
			w.flush(context.Background())
		})
	}
}

func (w *sidecarWriter) anyEnabled() bool {
	cfg := w.s.cfgProvider.Effective()
	if cfg == nil {
		return false
	}
	overrides := w.overrides(context.Background())
	for _, loc := range cfg.StorageLocations {
		if effectiveSidecarMode(loc, overrides[loc.RootPath]) != config.WriteSidecarsOff {
			return true
		}
	}
	return false
}

// overrides returns the storageLocation.* app_settings overrides, so the
// sidecar writer honours a mode set from the Storage Health page on the very
// next write instead of waiting for a restart. The result is cached (see the
// ovMu comment on sidecarWriter); invalidateOverrides drops it after a PUT.
// A failed read is logged and treated as "no overrides" (config.yaml's mode
// stands) rather than skipping the write: the write itself still goes through
// storage.Guard. It is not cached, so a transient failure is retried on the
// next call.
func (w *sidecarWriter) overrides(ctx context.Context) map[string]settings.StorageLocationOverride {
	w.ovMu.Lock()
	defer w.ovMu.Unlock()
	if w.ovValid {
		return w.ovCache
	}
	m, err := settings.LoadStorageLocationOverrides(ctx, w.s.db.Reader)
	if err != nil {
		w.s.log.Warn("sidecar write-back: load storage location overrides", "err", err)
		return nil
	}
	w.ovCache, w.ovValid = m, true
	return m
}

// invalidateOverrides drops the cached override map so the next write-back
// reads it again. handlePutStorageLocation calls it after a successful write
// -- the only path that changes a storageLocation.* row while the process
// runs. The receiver may be nil (a test Server without a sidecar writer).
func (w *sidecarWriter) invalidateOverrides() {
	if w == nil {
		return
	}
	w.ovMu.Lock()
	w.ovCache, w.ovValid = nil, false
	w.ovMu.Unlock()
}

// effectiveSidecarMode merges a location's UI override over its config.yaml
// mode. It is the one rule the writer, anyEnabled and the storage-health
// display share through settings.EffectiveStorageLocation.
func effectiveSidecarMode(loc config.StorageLocation, ov settings.StorageLocationOverride) string {
	v, _ := settings.EffectiveStorageLocation(loc, ov, loc.Prunable)
	return v.WriteSidecars
}

// flush writes the sidecars of every node marked so far. Tests call it
// directly instead of waiting out the debounce.
func (w *sidecarWriter) flush(ctx context.Context) {
	w.flushMu.Lock()
	defer w.flushMu.Unlock()

	w.mu.Lock()
	ids := make([]int64, 0, len(w.dirty))
	for id := range w.dirty {
		ids = append(ids, id)
	}
	w.dirty = map[int64]struct{}{}
	w.mu.Unlock()
	slices.Sort(ids)

	overrides := w.overrides(ctx)
	modes := map[int64]string{} // storage location id -> mode, "" when it cannot be resolved
	for start := 0; start < len(ids); start += sidecarBatch {
		if w.s.exportInterrupted() {
			return
		}
		end := min(start+sidecarBatch, len(ids))
		w.flushBatch(ctx, ids[start:end], modes, overrides)
	}
}

func (w *sidecarWriter) flushBatch(ctx context.Context, ids []int64, modes map[int64]string, overrides map[string]settings.StorageLocationOverride) {
	s := w.s
	log := s.log
	var nodes []sqlcgen.MediaNode
	var nodeModes []string
	for _, id := range ids {
		node, err := s.db.Reader.GetMediaNodeByID(ctx, id)
		if err != nil {
			continue
		}
		if node.LifecycleState != "ACTIVE" || node.SupersededBy.Valid || node.StorageLocationID == 0 {
			continue
		}
		ext := filepath.Ext(node.FilePath)
		if !mediatype.IsImage(ext) && !mediatype.IsVideo(ext) {
			continue // a sidecar or project file is never itself given a sidecar
		}
		mode, ok := modes[node.StorageLocationID]
		if !ok {
			mode = w.locationMode(ctx, node.StorageLocationID, overrides)
			modes[node.StorageLocationID] = mode
		}
		if mode == "" || mode == config.WriteSidecarsOff {
			continue
		}
		nodes = append(nodes, node)
		nodeModes = append(nodeModes, mode)
	}
	if len(nodes) == 0 {
		return
	}
	nodeIDs := make([]int64, len(nodes))
	for i, n := range nodes {
		nodeIDs[i] = n.ID
	}
	raw, _ := json.Marshal(nodeIDs)
	fieldRows, err := s.db.Reader.ListSidecarOwnedFields(ctx, string(raw))
	if err != nil {
		log.Error("sidecar write-back: load fields", "err", err)
		return
	}
	tagRows, err := s.db.Reader.ListSidecarOwnedTags(ctx, string(raw))
	if err != nil {
		log.Error("sidecar write-back: load tags", "err", err)
		return
	}
	type fieldKey struct {
		node  int64
		field string
	}
	best := map[fieldKey]sqlcgen.ListSidecarOwnedFieldsRow{}
	for _, row := range fieldRows {
		k := fieldKey{row.NodeID, row.Field}
		if cur, ok := best[k]; !ok || fields.Rank(row.Source) < fields.Rank(cur.Source) {
			best[k] = row
		}
	}
	tagsByNode := map[int64][]string{}
	for _, row := range tagRows {
		tagsByNode[row.NodeID] = append(tagsByNode[row.NodeID], row.Tag)
	}

	for i, node := range nodes {
		if s.exportInterrupted() {
			return
		}
		value := func(field string) string { return best[fieldKey{node.ID, field}].Value }
		sidecar := metadata.Sidecar{
			NodeID: node.ID, NodeUUID: node.NodeUuid, Owned: true,
			Rating: value(fields.Rating), Label: value(fields.Label), Title: value(fields.Title),
			Caption: value(fields.Caption), Creator: value(fields.Creator), Copyright: value(fields.Copyright),
			Tags: tagsByNode[node.ID],
		}
		outcome, err := w.writeCurrentSidecar(ctx, node.ID, nodeModes[i], sidecar)
		switch {
		case err != nil:
			log.Warn("sidecar write-back failed", "nodeId", node.ID, "err", err)
		case outcome.written:
			details := map[string]any{
				"path": outcome.path, "mode": nodeModes[i], "created": outcome.created,
				"fields": len(sidecar.Rating+sidecar.Label+sidecar.Title+sidecar.Caption+sidecar.Creator+sidecar.Copyright) > 0,
				"tags":   len(sidecar.Tags),
			}
			if s.audit != nil {
				if err := s.audit.WriteActorAudit(ctx, audit.SystemActor, audit.EventSidecarWritten, "asset", strconv.FormatInt(node.ID, 10), details); err != nil {
					log.Error("sidecar write-back: audit", "nodeId", node.ID, "err", err)
				}
			}
		}
	}
}

// locationMode returns the effective write-back mode for the storage
// location (config.yaml merged with any UI override), "" for one that is
// virtual or that config does not name.
func (w *sidecarWriter) locationMode(ctx context.Context, id int64, overrides map[string]settings.StorageLocationOverride) string {
	row, err := w.s.db.Reader.GetStorageLocationByID(ctx, id)
	if err != nil || row.IsVirtual != 0 || row.IsActive == 0 {
		return ""
	}
	cfg := w.s.cfgProvider.Effective()
	if cfg == nil {
		return ""
	}
	for _, loc := range cfg.StorageLocations {
		if loc.RootPath == row.RootPath {
			return effectiveSidecarMode(loc, overrides[loc.RootPath])
		}
	}
	return ""
}

type sidecarOutcome struct {
	written, created bool
	path             string
}

// writeCurrentSidecar re-reads the node under FileRewriteLock, so an archive
// re-path since the batch was loaded cannot leave a sidecar at the old path.
func (w *sidecarWriter) writeCurrentSidecar(ctx context.Context, nodeID int64, mode string, sidecar metadata.Sidecar) (sidecarOutcome, error) {
	pipeline.FileRewriteLock.RLock()
	defer pipeline.FileRewriteLock.RUnlock()
	node, err := w.s.db.Reader.GetMediaNodeByID(ctx, nodeID)
	if err != nil {
		return sidecarOutcome{}, err
	}
	if node.LifecycleState != "ACTIVE" || node.SupersededBy.Valid {
		return sidecarOutcome{}, nil
	}
	return w.writeSidecar(ctx, node, mode, sidecar)
}

// writeSidecar writes one node's sidecar. Every filesystem write goes through
// storage.Guard, so a read-only location is refused before any syscall.
func (w *sidecarWriter) writeSidecar(_ context.Context, node sqlcgen.MediaNode, mode string, sidecar metadata.Sidecar) (sidecarOutcome, error) {
	g := w.s.guard
	path := node.FilePath
	existing := probe.SidecarPath(path)
	target := existing
	if target == "" {
		target = probe.NameSidecarPath(path)
	}
	if err := g.CheckWrite(target); err != nil {
		var ro *storage.ErrReadOnlyTier
		if errors.As(err, &ro) {
			return sidecarOutcome{}, nil
		}
		return sidecarOutcome{}, err
	}
	out := sidecarOutcome{path: target}

	var doc []byte
	if existing == "" {
		if len(sidecar.Rating+sidecar.Label+sidecar.Title+sidecar.Caption+sidecar.Creator+sidecar.Copyright) == 0 && len(sidecar.Tags) == 0 {
			return out, nil // nothing curated yet: no sidecar to create
		}
		doc = sidecar.XMP()
		out.created = true
	} else {
		if target != probe.NameSidecarPath(path) && stemShared(path) {
			// "<stem>.xmp" belongs to every file with that stem; one asset's
			// values must not overwrite another's.
			return out, nil
		}
		current, err := w.readSidecar(existing)
		if err != nil {
			return out, err
		}
		_, ours := metadata.ParseOwnership(current)
		if mode != config.WriteSidecarsMerge && !ours {
			return out, nil // create: another tool's sidecar is left alone
		}
		if ours && bytes.Equal(sidecar.XMP(), current) {
			return out, nil // exactly what a fresh write would produce
		}
		doc, err = metadata.MergeSidecar(current, sidecar)
		if errors.Is(err, metadata.ErrUnmergeable) {
			// Not something to rewrite safely: leave it, but say why.
			w.s.log.Warn("sidecar write-back skipped: existing sidecar cannot be merged",
				"nodeId", node.ID, "path", existing, "err", err)
			return out, nil
		}
		if err != nil {
			return out, err
		}
		if bytes.Equal(doc, current) {
			return out, nil
		}
	}
	if err := w.writeAtomic(target, doc, existing == ""); err != nil {
		if errors.Is(err, os.ErrExist) {
			return out, nil // another tool created one in the meantime
		}
		return out, err
	}
	out.written = true
	return out, nil
}

func (w *sidecarWriter) readSidecar(path string) ([]byte, error) {
	f, err := w.s.guard.OpenRead(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxSidecarBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxSidecarBytes {
		return nil, metadata.ErrUnmergeable
	}
	return data, nil
}

// writeAtomic writes data to a temporary file beside target and moves it into
// place, so neither a reader nor the watcher ever sees a half-written
// sidecar. A new sidecar is linked into place and fails with os.ErrExist when
// one appeared meanwhile; an existing one is replaced by rename.
func (w *sidecarWriter) writeAtomic(target string, data []byte, exclusive bool) (err error) {
	g := w.s.guard
	tmp := filepath.Join(filepath.Dir(target), "."+filepath.Base(target)+".branchdam-tmp")
	f, err := g.Create(tmp)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil || exclusive {
			_ = g.Remove(tmp)
		}
	}()
	if _, err = f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if exclusive {
		err = g.Link(tmp, target)
		if err == nil || errors.Is(err, os.ErrExist) {
			return err
		}
		// A filesystem without hard links (some SMB mounts): fall back to a
		// rename, but only while nothing has taken the name.
		if exists, statErr := g.Exists(target); statErr != nil || exists {
			return os.ErrExist
		}
		return g.Rename(tmp, target)
	}
	return g.Rename(tmp, target)
}

// stemShared reports whether another media file next to path has the same
// stem, so a "<stem>.xmp" sidecar is shared between them.
func stemShared(path string) bool {
	dir, name := filepath.Split(path)
	stem := strings.TrimSuffix(name, filepath.Ext(name))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return true
	}
	for _, e := range entries {
		other := e.Name()
		if other == name {
			continue
		}
		ext := filepath.Ext(other)
		if strings.TrimSuffix(other, ext) == stem && (mediatype.IsImage(ext) || mediatype.IsVideo(ext)) {
			return true
		}
	}
	return false
}
