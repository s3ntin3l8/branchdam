package inbox

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/hashing"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/projectfile"
	"github.com/s3ntin3l8/branchdam/internal/publish/dirty"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// Filing a finished film (docs/curation.md 5.4): a video with a render
// manifest, or one a person files as a final. It goes to
// finals/yyyy/yyyy-mm-dd/ in the archive (the manifest's film_date, else the
// file time in UTC), its manifest beside it, and the
// clips the manifest names are linked to it with USED_IN.

const manifestSuffix = ".dam.json"

func isManifest(name string) bool {
	return strings.HasSuffix(strings.ToLower(name), manifestSuffix)
}

// manifestNames are the names a video's render manifest may have.
func manifestNames(video string) []string {
	return []string{video + manifestSuffix, strings.TrimSuffix(video, filepath.Ext(video)) + manifestSuffix}
}

// hasManifest reports whether anything sits under a render manifest name of
// the video at path. Unlike manifestPath it also counts a manifest that cannot
// be read, so a doubtful file is never linked as an edit.
func hasManifest(path string) bool {
	for _, m := range manifestNames(path) {
		if _, err := os.Lstat(m); !errors.Is(err, fs.ErrNotExist) {
			return true
		}
	}
	return false
}

// manifestPath is the manifest beside the video at path, or "".
func manifestPath(path string) string {
	for _, m := range manifestNames(path) {
		if info, err := os.Lstat(m); err == nil && info.Mode().IsRegular() {
			return m
		}
	}
	return ""
}

// renderManifest is a manifest that goes with the film being filed. The zero
// value is "none".
type renderManifest struct {
	item sqlcgen.InboxItem
	// stageName is the manifest's hidden staging file.
	stageName string
	info      fs.FileInfo
	data      []byte
	hash      string
	refs      []projectfile.Reference
	// filmDate is the manifest's film_date, or nil.
	filmDate *time.Time
}

func (p *Poller) openItems(ctx context.Context) (map[string]sqlcgen.InboxItem, error) {
	rows, err := p.db.Reader.ListOpenInboxItems(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]sqlcgen.InboxItem, len(rows))
	for _, r := range rows {
		out[r.Path] = r
	}
	return out, nil
}

// holdManifest holds a render manifest until its video is filed. A video that
// was held before the manifest arrived is looked at again.
func (p *Poller) holdManifest(ctx context.Context, box storage.Location, item sqlcgen.InboxItem,
	info fs.FileInfo, hash string,
) (bool, error) {
	open, err := p.openItems(ctx)
	if err != nil {
		return false, err
	}
	var renders []sqlcgen.InboxItem
	for path, render := range open {
		if mediatype.IsVideo(filepath.Ext(path)) && render.State != StateDismissed &&
			slices.Contains(manifestNames(path), item.Path) {
			renders = append(renders, render)
		}
	}
	if len(renders) == 0 {
		if done, changed, err := p.clearFiledManifest(ctx, box, item, info, hash); done {
			return changed, err
		}
		return p.settle(ctx, item, StateHeld, ReasonRenderMissing, hash)
	}
	var rows int64
	err = p.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		rows, err = q.SettleInboxItem(ctx, settleParams(item, StateHeld, ReasonFinalManifest, hash, 0))
		if err != nil || rows == 0 {
			return err
		}
		for _, render := range renders {
			// A video that failed on a bad manifest gets another go with
			// this one.
			if render.State != StateHeld &&
				(render.State != StateFailed || render.Reason.String != ReasonFilingFailed) {
				continue
			}
			if _, err := q.RetryInboxItem(ctx, render.ID); err != nil {
				return err
			}
		}
		return nil
	})
	return rows > 0, err
}

// clearFiledManifest removes a manifest that was filed already but is still in
// the inbox: the server stopped before removing it, or the removal failed and a
// person retried. An identical manifest of a new render is left to wait for
// that render.
func (p *Poller) clearFiledManifest(ctx context.Context, box storage.Location, item sqlcgen.InboxItem,
	info fs.FileInfo, hash string,
) (done, changed bool, err error) {
	// A retried row keeps its hash; a new or changed file has none.
	filed := item.FullHash.String == hash
	if !filed {
		rows, err := p.db.Reader.ListInboxItemsByHash(ctx, sql.NullString{String: hash, Valid: true})
		if err != nil {
			return true, false, err
		}
		for _, r := range rows {
			filed = filed || (r.State == StateFiled && r.Path == item.Path &&
				r.SizeBytes == item.SizeBytes && r.MtimeNs == item.MtimeNs)
		}
	}
	if !filed {
		return false, false, nil
	}
	nodes, err := p.db.Reader.ListArchiveNodesByContentHash(ctx, &hash)
	if err != nil {
		return true, false, err
	}
	for _, n := range nodes {
		if proof, ok := ProveArchived(ctx, p.guard, n, hash, info); ok {
			changed, err = p.fileDuplicate(ctx, box, item, info, hash, n, proof)
			return true, changed, err
		}
	}
	return false, false, nil
}

// matchFinal files a waiting video that has a render manifest. done is false
// for a video without one, which is matched like any other export. The caller
// holds p.mu.
func (p *Poller) matchFinal(ctx context.Context, box storage.Location, item sqlcgen.InboxItem, info fs.FileInfo,
	hash string,
) (done, changed bool, err error) {
	path := manifestPath(item.Path)
	if path == "" {
		return false, false, nil
	}
	manifest, ready, err := p.readManifest(ctx, path)
	if err == nil && !ready {
		// Still being written, or not listed yet: the next pass decides.
		return true, false, ctx.Err()
	}
	if err == nil && manifest.info == nil {
		return false, false, nil
	}
	if err == nil {
		err = p.fileFinal(ctx, p.inboxFiling(box, item, info, hash).withManifest(manifest), manifest)
	}
	switch {
	case err == nil:
		return true, true, nil
	case ctx.Err() != nil:
		return true, false, ctx.Err()
	case errors.Is(err, ErrItemChanged), errors.Is(err, ErrFileChanged):
		return true, false, nil
	}
	p.log.Warn("inbox: filing a final failed", "item", item.ID, "err", err)
	changed, err = p.settle(ctx, item, StateFailed, ReasonFilingFailed, hash)
	return true, changed, err
}

// readManifest reads and parses the manifest at path. ready is false while it
// has not stayed unchanged over one pass. A manifest a person dismissed comes
// back as the zero value.
func (p *Poller) readManifest(ctx context.Context, path string) (renderManifest, bool, error) {
	open, err := p.openItems(ctx)
	if err != nil {
		return renderManifest{}, false, err
	}
	item, known := open[path]
	if _, fresh := p.fresh.Load(path); fresh || !known {
		return renderManifest{}, false, nil
	}
	if item.State == StateDismissed {
		return renderManifest{}, true, nil
	}
	info, err := os.Lstat(path)
	if err != nil || info.Size() != item.SizeBytes || info.ModTime().UnixNano() != item.MtimeNs {
		return renderManifest{}, false, nil //nolint:nilerr // left for the next pass
	}
	m, err := p.parseManifest(ctx, path)
	if err != nil {
		return renderManifest{}, false, err
	}
	if !unchanged(path, info) {
		return renderManifest{}, false, nil
	}
	m.item, m.info, m.stageName = item, info, fmt.Sprintf(".inbox-%d.part", item.ID)
	return m, true, nil
}

// parseManifest reads the render manifest at path: its bytes, their hash, the
// clips it names and its film_date.
func (p *Poller) parseManifest(ctx context.Context, path string) (renderManifest, error) {
	f, err := p.guard.OpenRead(path)
	if err != nil {
		return renderManifest{}, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(ctxReader{ctx, f}, projectfile.MaxTextProjectBytes+1))
	if err != nil {
		return renderManifest{}, err
	}
	if len(data) > projectfile.MaxTextProjectBytes {
		return renderManifest{}, fmt.Errorf("render manifest is larger than %d bytes", projectfile.MaxTextProjectBytes)
	}
	refs, err := (&projectfile.DAMJSONParser{}).Parse(ctx, bytes.NewReader(data))
	if err != nil {
		return renderManifest{}, err
	}
	filmDate, err := parseFilmDate(data)
	if err != nil {
		return renderManifest{}, err
	}
	hash, err := hashing.FullHash(bytes.NewReader(data))
	if err != nil {
		return renderManifest{}, err
	}
	return renderManifest{data: data, hash: hash, refs: refs, filmDate: filmDate}, nil
}

// parseFilmDate is the calendar day a render manifest files its film under, or
// nil if it names none.
func parseFilmDate(data []byte) (*time.Time, error) {
	var manifest struct {
		FilmDate *string `json:"film_date"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, fmt.Errorf("%w: %v", projectfile.ErrMalformedManifest, err)
	}
	if manifest.FilmDate == nil {
		return nil, nil
	}
	day, err := time.Parse(time.DateOnly, *manifest.FilmDate)
	if err != nil {
		return nil, fmt.Errorf("%w: film_date: %v", projectfile.ErrMalformedManifest, err)
	}
	return &day, nil
}

// FileFinalByHand files a held video as a finished film. A manifest beside it
// goes with it; without one the film has no clips yet.
func (p *Poller) FileFinalByHand(ctx context.Context, itemID int64) error {
	return p.byHand(ctx, itemID, func(ctx context.Context, box storage.Location, item sqlcgen.InboxItem,
		info fs.FileInfo, hash string,
	) error {
		if !mediatype.IsVideo(filepath.Ext(item.FileName)) {
			return ErrNotVideo
		}
		var manifest renderManifest
		if path := manifestPath(item.Path); path != "" {
			m, ready, err := p.readManifest(ctx, path)
			if err != nil {
				return err
			}
			if !ready {
				return ErrFileChanged
			}
			manifest = m
		}
		return p.fileFinal(ctx, p.inboxFiling(box, item, info, hash).withManifest(manifest), manifest)
	})
}

// finalsArchive is the archive location films are filed in: the writable
// Tier-3 location with the lowest id, as an upload without a location picks.
func (p *Poller) finalsArchive() (storage.Location, error) {
	var best storage.Location
	for _, l := range p.guard.Locations() {
		if l.Tier != "TIER3_MASTER_ARCHIVE" || l.IsVirtual || l.ReadOnly || l.Inbox {
			continue
		}
		if best.ID == 0 || l.ID < best.ID {
			best = l
		}
	}
	if best.ID == 0 {
		return best, ErrNoArchive
	}
	return best, nil
}

// recordedNames are the file names any node has had directly in dir.
func (p *Poller) recordedNames(ctx context.Context, dir string) (map[string]bool, error) {
	paths, err := p.db.Reader.ListNodePathsBetween(ctx, sqlcgen.ListNodePathsBetweenParams{
		Low: dir + string(filepath.Separator), High: dir + string(filepath.Separator+1),
	})
	if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for _, path := range paths {
		if filepath.Dir(path) == dir {
			names[strings.ToLower(filepath.Base(path))] = true
		}
	}
	return names, nil
}

// finalNames returns the first pair of free names in dir: name, then name_2,
// name_3 and so on. The manifest keeps the form it arrived in.
func finalNames(dir string, recorded map[string]bool, video, manifest string) (string, string, error) {
	ext := filepath.Ext(video)
	stem := strings.TrimSuffix(video, ext)
	suffix := ""
	if manifest != "" {
		suffix = manifestSuffix
		if strings.EqualFold(manifest[:len(manifest)-len(manifestSuffix)], video) {
			suffix = ext + manifestSuffix
		}
	}
	free := func(name string) (bool, error) {
		if recorded[strings.ToLower(name)] {
			return false, nil
		}
		_, err := os.Lstat(filepath.Join(dir, name))
		if errors.Is(err, fs.ErrNotExist) {
			return true, nil
		}
		return false, err
	}
	for n := 1; ; n++ {
		s := stem
		if n > 1 {
			s += "_" + strconv.Itoa(n)
		}
		ok, err := free(s + ext)
		if err != nil {
			return "", "", err
		}
		if !ok {
			continue
		}
		if suffix == "" {
			return s + ext, "", nil
		}
		ok, err = free(s + suffix)
		if err != nil {
			return "", "", err
		}
		if ok {
			return s + ext, s + suffix, nil
		}
	}
}

// stageBytes writes data to the hidden file staged.
func (p *Poller) stageBytes(staged string, data []byte) error {
	if err := p.removeStaged(staged); err != nil {
		return err
	}
	f, err := p.guard.CreateExcl(staged, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Sync(), f.Close())
}

// fileFinal files the video, and its manifest if it has one: stage, move into
// place, commit, hand the sources to in.from, then link the clips. On any
// failure before the commit nothing stays in the archive and the sources are
// untouched. No filesystem call runs inside the transaction. The caller holds
// p.mu.
func (p *Poller) fileFinal(ctx context.Context, in filing, manifest renderManifest) (err error) {
	item, info, hash := in.item, in.info, in.hash
	archive, err := p.finalsArchive()
	if err != nil {
		return err
	}
	day := info.ModTime().UTC()
	if manifest.filmDate != nil {
		day = *manifest.filmDate
	}
	dir := filepath.Join(archive.RootPath, "finals", day.Format("2006"), day.Format("2006-01-02"))
	loc, err := p.guard.Resolve(dir)
	if err != nil {
		return err
	}
	if loc.ID != archive.ID || p.guard.IsReserved(dir) {
		return ErrNoArchive
	}
	if err := p.guard.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	var unrecorded []string
	recorded := false
	defer func() {
		if recorded {
			return
		}
		for _, path := range unrecorded {
			if e := p.removeStaged(path); e != nil {
				p.log.Warn("inbox: remove unrecorded archive file", "item", item.ID, "err", e)
			}
		}
	}()

	staged, arrivedFast, err := p.stage(ctx, in, dir)
	if staged != "" {
		unrecorded = append(unrecorded, staged)
	}
	if err != nil {
		return fmt.Errorf("stage: %w", err)
	}
	synced, err := p.hashAndSync(ctx, staged)
	if err != nil {
		return fmt.Errorf("hash: %w", err)
	}
	if synced != hash {
		return ErrFileChanged
	}
	if err := p.fault("hash"); err != nil {
		return err
	}
	var stagedManifest string
	if manifest.info != nil {
		stagedManifest = filepath.Join(dir, manifest.stageName)
		unrecorded = append(unrecorded, stagedManifest)
		if err := p.stageBytes(stagedManifest, manifest.data); err != nil {
			return fmt.Errorf("stage manifest: %w", err)
		}
		if err := p.fault("manifest-stage"); err != nil {
			return err
		}
	}

	names, err := p.recordedNames(ctx, dir)
	if err != nil {
		return err
	}
	manifestName := ""
	if manifest.info != nil {
		manifestName = manifest.item.FileName
	}
	videoName, manifestName, err := finalNames(dir, names, item.FileName, manifestName)
	if err != nil {
		return err
	}
	// step prefixes the fault seams: "" for the film, "manifest-" for its
	// manifest.
	move := func(from, name, step string) (string, fs.FileInfo, pipeline.Result, error) {
		target := filepath.Join(dir, name)
		if err := p.guard.MoveNoReplace(from, target, p.log, p.moveOps); err != nil {
			// A link whose old name could not be dropped left this file
			// there anyway: remove it with the rest.
			mine, serr := os.Lstat(from)
			if now, terr := os.Lstat(target); serr == nil && terr == nil && os.SameFile(mine, now) {
				unrecorded = append(unrecorded, target)
			}
			return "", nil, pipeline.Result{}, fmt.Errorf("move into place: %w", err)
		}
		unrecorded = append(unrecorded, target)
		if err := p.fault(step + "move"); err != nil {
			return "", nil, pipeline.Result{}, err
		}
		placed, err := os.Lstat(target)
		if err != nil {
			return "", nil, pipeline.Result{}, err
		}
		h := hash
		if from == stagedManifest {
			h = manifest.hash
		}
		result, err := pipeline.ProcessFile(ctx, p.deps, archive,
			indexer.Record{Path: target, Size: placed.Size(), ModTime: placed.ModTime()},
			pipeline.WithPrecomputedFullHash(h))
		if err != nil {
			return "", nil, pipeline.Result{}, fmt.Errorf("index: %w", err)
		}
		if err := p.fault(step + "index"); err != nil {
			return "", nil, pipeline.Result{}, err
		}
		return target, placed, *result, nil
	}
	target, placed, result, err := move(staged, videoName, "")
	if err != nil {
		return err
	}
	var manifestTarget string
	var manifestPlaced fs.FileInfo
	var manifestResult pipeline.Result
	if manifest.info != nil {
		manifestTarget, manifestPlaced, manifestResult, err = move(stagedManifest, manifestName, "manifest-")
		if err != nil {
			return err
		}
	}
	if err := p.fault("rename"); err != nil {
		return err
	}

	nodeID, err := p.commitFinal(ctx, archive, in, result, arrivedFast, manifest, manifestResult)
	if err != nil {
		return err
	}
	recorded = true
	p.log.Info("inbox: filed a final", "item", item.ID, "node", nodeID)

	// The film is filed. From here a failure only leaves the sources.
	var filedManifest *placedFile
	if manifest.info != nil {
		filedManifest = &placedFile{path: manifestTarget, hash: manifest.hash, info: manifestPlaced}
	}
	if err := in.from.finish(ctx, placedFile{nodeID: nodeID, path: target, hash: result.FullHash, info: placed},
		filedManifest); err != nil {
		p.log.Warn("inbox: finish filing", "item", item.ID, "err", err)
	}
	if manifest.info != nil {
		pipeline.ResolveNodeEdges(ctx, p.deps, manifestTarget, nil)
	}
	pipeline.ResolveNodeEdges(ctx, p.deps, target, nil)
	return nil
}

// commitFinal records the placed film, its manifest and the clips it names,
// and what their sources say, in one transaction.
func (p *Poller) commitFinal(ctx context.Context, loc storage.Location, in filing,
	result pipeline.Result, arrivedFast string, manifest renderManifest, manifestResult pipeline.Result,
) (int64, error) {
	item, info := in.item, in.info
	var nodeID int64
	err := p.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		if err := in.from.release(ctx, q); err != nil {
			return err
		}
		node, err := pipeline.InsertNodeTx(ctx, q, loc.ID, result, p.userID, p.log)
		if err != nil {
			return err
		}
		nodeID = node.ID
		// A watcher may have indexed the file before it was known to be a
		// film, and resolved it as a version of something.
		if err := q.RetireFinalVersionEdges(ctx, node.ID); err != nil {
			return err
		}
		if err := graph.RecomputeStatusFromPersistedEdges(ctx, q, node.ID); err != nil {
			return err
		}
		if err := q.SetNodeIngestHashes(ctx, sqlcgen.SetNodeIngestHashesParams{
			ID: node.ID, IngestFullHash: &result.FullHash, IngestFastHash: &arrivedFast,
			IngestSizeBytes: sql.NullInt64{Int64: info.Size(), Valid: true},
		}); err != nil {
			return err
		}
		if err := in.from.setOrigin(ctx, q, item, node.ID); err != nil {
			return err
		}
		manifestNode := sql.NullInt64{}
		if manifest.info != nil {
			id, err := p.manifestNodeTx(ctx, q, loc.ID, in.from, manifest, manifestResult)
			if err != nil {
				return err
			}
			manifestNode = sql.NullInt64{Int64: id, Valid: true}
		}
		if err := q.InsertFinal(ctx, sqlcgen.InsertFinalParams{
			NodeID: node.ID, RenderedAt: info.ModTime().Unix(), ManifestNodeID: manifestNode,
		}); err != nil {
			return err
		}
		for _, ref := range manifest.refs {
			base := filepath.Base(strings.ReplaceAll(ref.RawPath, "\\", "/"))
			if base == "." || base == "/" {
				continue
			}
			if err := q.InsertNodeReference(ctx, sqlcgen.InsertNodeReferenceParams{
				NodeID: node.ID, RefBaseName: base, RawReference: ref.RawPath, Role: ref.Role,
			}); err != nil {
				return err
			}
		}
		if err := dirty.MarkTx(ctx, q, node.ID); err != nil {
			return err
		}
		var filedManifest *placedFile
		if manifest.info != nil {
			filedManifest = &placedFile{nodeID: manifestNode.Int64, path: manifestResult.Path, hash: manifest.hash}
		}
		video := placedFile{nodeID: node.ID, path: result.Path, hash: result.FullHash}
		if err := in.from.record(ctx, q, video, filedManifest, ReasonFinal); err != nil {
			return err
		}
		return p.fault("commit")
	})
	return nodeID, err
}

// manifestNodeTx records the manifest filed beside a film. Two renders of one
// timeline have identical manifests, and only one live node may hold those
// bytes: the later film points at the first.
func (p *Poller) manifestNodeTx(ctx context.Context, q *sqlcgen.Queries, locationID int64,
	from provenance, manifest renderManifest, result pipeline.Result,
) (int64, error) {
	existing, err := q.ListArchiveNodesByContentHash(ctx, &manifest.hash)
	if err != nil {
		return 0, err
	}
	if len(existing) > 0 {
		return existing[0].ID, nil
	}
	node, err := pipeline.InsertNodeTx(ctx, q, locationID, result, p.userID, p.log)
	if err != nil {
		return 0, err
	}
	return node.ID, from.setOrigin(ctx, q, manifest.item, node.ID)
}
