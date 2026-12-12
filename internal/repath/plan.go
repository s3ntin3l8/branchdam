// Package repath plans and applies archive reorganisations against
// ingest.namingTemplate. Plan mutates neither disk nor DB; Runner applies a
// previewed plan.
package repath

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/naming"
	"github.com/s3ntin3l8/branchdam/internal/projectfile"
)

// ErrInvalidLocation is returned when the target storage location is not a
// physical TIER3_MASTER_ARCHIVE location.
var ErrInvalidLocation = errors.New("repath: location must be a physical TIER3_MASTER_ARCHIVE")

// ErrInvalidPathPrefix is returned when pathPrefix is absolute or escapes the
// location root.
var ErrInvalidPathPrefix = errors.New("repath: pathPrefix must stay within the location root")

// Status classifies one planned file entry.
type Status string

const (
	StatusMove      Status = "move"
	StatusCollision Status = "collision"
	StatusReadOnly  Status = "read_only"
	StatusSkipped   Status = "skipped"
)

// Item is one file in the re-path plan. Paths are slash-separated and
// relative to the storage location root. NodeID is 0 for unindexed
// companions found on disk.
type Item struct {
	NodeID int64
	From   string
	To     string
	Status Status
	Reason string
}

// Counts holds totals per status over the whole plan (before pagination).
type Counts struct {
	Move      int
	Collision int
	ReadOnly  int
	Skipped   int
}

// PlanResult is the full output of Plan.
type PlanResult struct {
	Items  []Item
	Counts Counts

	// groups splits Items into target groups, which apply moves as one unit.
	// stored holds each node row's file_path as stored, by item From.
	// sources retains the original stem membership across target groups.
	groups  [][]Item
	stored  map[string]string
	sources map[groupKey]sourceGroup
}

// SourceFingerprint identifies the on-disk stem members seen by the preview,
// including files headed for different directories and files staying in place.
func (p *PlanResult) SourceFingerprint(from string) string {
	return p.sources[sourceGroupKey(from)].fingerprint
}

// Fingerprint identifies the full plan so a client can collect pages from
// the same preview before submitting the selected moves.
func (p *PlanResult) Fingerprint() string {
	hash := sha256.New()
	for _, item := range p.Items {
		_, _ = fmt.Fprintf(hash, "%d\x00%s\x00%s\x00%s\x00%s\x00",
			item.NodeID, item.From, item.To, item.Status, p.SourceFingerprint(item.From))
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// PlanParams configures a dry-run re-path plan for one location.
type PlanParams struct {
	Location       sqlcgen.StorageLocation
	PathPrefix     string
	NamingTemplate string
}

type groupKey struct {
	dir  string
	stem string
}

func sourceGroupKey(from string) groupKey {
	return groupKey{dir: dirOf(from), stem: groupStem(path.Base(from))}
}

type sourceGroup struct {
	names       map[string]bool
	fingerprint string
}

func snapshotSourceGroup(members []*member, diskFiles map[string]bool) sourceGroup {
	names := make(map[string]bool, len(members))
	hash := sha256.New()
	// Members are sorted by path. NUL separates names unambiguously.
	for _, m := range members {
		if diskFiles[m.from] {
			names[m.fileName] = true
			_, _ = hash.Write([]byte(m.fileName))
			_, _ = hash.Write([]byte{0})
		}
	}
	return sourceGroup{names: names, fingerprint: hex.EncodeToString(hash.Sum(nil))}
}

type member struct {
	fileName string
	from     string
	to       string
	node     *sqlcgen.ListMediaNodesForRepathRow
}

type group struct {
	key     groupKey
	members []*member
	status  Status
	reason  string
	inPlace bool
	moving  bool
}

// Plan computes a read-only re-path plan for params.Location (optionally
// scoped to params.PathPrefix) using params.NamingTemplate. It reads the
// database and filesystem and writes nothing.
func Plan(ctx context.Context, reader *sqlcgen.Queries, params PlanParams) (*PlanResult, error) {
	if params.Location.Tier != "TIER3_MASTER_ARCHIVE" || params.Location.IsVirtual != 0 {
		return nil, fmt.Errorf("%w (got tier %s, virtual=%v)",
			ErrInvalidLocation, params.Location.Tier, params.Location.IsVirtual != 0)
	}

	locRoot := filepath.Clean(params.Location.RootPath)
	if _, err := os.Lstat(locRoot); err != nil {
		return nil, fmt.Errorf("repath: stat location root: %w", err)
	}
	realRoot, err := filepath.EvalSymlinks(locRoot)
	if err != nil {
		return nil, fmt.Errorf("repath: resolve location root: %w", err)
	}

	cleanPrefix, walkRoot, prefixExists, err := validatePathPrefix(locRoot, realRoot, params.PathPrefix)
	if err != nil {
		return nil, err
	}

	rows, err := reader.ListMediaNodesForRepath(ctx, params.Location.ID)
	if err != nil {
		return nil, fmt.Errorf("repath: list media nodes: %w", err)
	}

	livePaths := make(map[string]bool, len(rows))
	dbByRel := make(map[string]sqlcgen.ListMediaNodesForRepathRow, len(rows))
	for _, r := range rows {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		rel, relErr := filepath.Rel(locRoot, filepath.Clean(r.FilePath))
		if relErr != nil || !filepath.IsLocal(rel) {
			continue
		}
		relSlash := filepath.ToSlash(rel)
		if relSlash == "." {
			continue
		}
		// Match ux_media_nodes_live_path (lifecycle_state <> 'ARCHIVED').
		livePaths[relSlash] = true
		if _, exists := dbByRel[relSlash]; !exists {
			dbByRel[relSlash] = r
		}
	}

	diskFiles := make(map[string]bool)
	if prefixExists {
		if err := walkDisk(ctx, locRoot, walkRoot, diskFiles); err != nil {
			return nil, err
		}
	}

	// Merge disk files and DB rows under cleanPrefix into stem groups.
	seen := make(map[string]bool, len(diskFiles)+len(dbByRel))
	groupsMap := make(map[groupKey]*group)
	addMember := func(relSlash string, node *sqlcgen.ListMediaNodesForRepathRow) {
		if seen[relSlash] {
			return
		}
		seen[relSlash] = true
		name := path.Base(relSlash)
		key := sourceGroupKey(relSlash)
		g, ok := groupsMap[key]
		if !ok {
			g = &group{key: key}
			groupsMap[key] = g
		}
		g.members = append(g.members, &member{
			fileName: name,
			from:     relSlash,
			node:     node,
		})
	}

	for relSlash := range diskFiles {
		if !matchesPrefix(relSlash, cleanPrefix) {
			continue
		}
		var nodePtr *sqlcgen.ListMediaNodesForRepathRow
		if r, ok := dbByRel[relSlash]; ok {
			rc := r
			nodePtr = &rc
		}
		addMember(relSlash, nodePtr)
	}
	for relSlash, r := range dbByRel {
		if !matchesPrefix(relSlash, cleanPrefix) {
			continue
		}
		if r.LifecycleState == "TRASHED" && !diskFiles[relSlash] {
			continue
		}
		rc := r
		addMember(relSlash, &rc)
	}

	// Sort groups deterministically by (dir, stem), and members by from.
	keys := make([]groupKey, 0, len(groupsMap))
	for k := range groupsMap {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].dir != keys[j].dir {
			return keys[i].dir < keys[j].dir
		}
		return keys[i].stem < keys[j].stem
	})

	tpl := params.NamingTemplate
	if tpl == "" {
		tpl = naming.DefaultPathTemplate
	}

	anchors := frameSetAnchors(dbByRel)

	// Pass 1: evaluate each group's eligibility and render target paths.
	targetCounts := make(map[string]int)
	orderedGroups := make([]*group, 0, len(keys))
	for _, k := range keys {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		g := groupsMap[k]
		sort.Slice(g.members, func(i, j int) bool {
			return g.members[i].from < g.members[j].from
		})
		for _, targetGroup := range evaluateGroup(locRoot, realRoot, g, tpl, anchors) {
			if targetGroup.inPlace {
				continue
			}
			if targetGroup.moving {
				for _, m := range targetGroup.members {
					targetCounts[m.to]++
				}
			}
			orderedGroups = append(orderedGroups, targetGroup)
		}
	}

	// Pass 2: check collisions and read-only status across all moving groups.
	res := &PlanResult{
		Items:   make([]Item, 0),
		stored:  make(map[string]string),
		sources: make(map[groupKey]sourceGroup),
	}
	readOnly := params.Location.ReadOnly != 0

	for _, g := range orderedGroups {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		if g.moving {
			if reason := checkGroupCollision(locRoot, g, targetCounts, livePaths); reason != "" {
				g.status = StatusCollision
				g.reason = reason
			} else if readOnly {
				g.status = StatusReadOnly
				g.reason = "storage location is read-only"
			} else {
				g.status = StatusMove
				g.reason = ""
				if _, exists := res.sources[g.key]; !exists {
					res.sources[g.key] = snapshotSourceGroup(groupsMap[g.key].members, diskFiles)
				}
			}
		}

		first := len(res.Items)
		for _, m := range g.members {
			var nodeID int64
			if m.node != nil {
				nodeID = m.node.ID
				res.stored[m.from] = m.node.FilePath
			}
			res.Items = append(res.Items, Item{
				NodeID: nodeID,
				From:   m.from,
				To:     m.to,
				Status: g.status,
				Reason: g.reason,
			})
			switch g.status {
			case StatusMove:
				res.Counts.Move++
			case StatusCollision:
				res.Counts.Collision++
			case StatusReadOnly:
				res.Counts.ReadOnly++
			case StatusSkipped:
				res.Counts.Skipped++
			}
		}
		res.groups = append(res.groups, res.Items[first:len(res.Items):len(res.Items)])
	}

	return res, nil
}

func validatePathPrefix(locRoot, realRoot, rawPrefix string) (cleanPrefix, walkRoot string, exists bool, err error) {
	if rawPrefix == "" {
		return "", locRoot, true, nil
	}
	if filepath.IsAbs(rawPrefix) || strings.HasPrefix(rawPrefix, "/") || strings.HasPrefix(rawPrefix, "\\") {
		return "", "", false, fmt.Errorf("%w: absolute prefix is not allowed", ErrInvalidPathPrefix)
	}
	cleaned := filepath.Clean(filepath.FromSlash(rawPrefix))
	if cleaned == "." {
		return "", locRoot, true, nil
	}
	if !filepath.IsLocal(cleaned) {
		return "", "", false, fmt.Errorf("%w: %q", ErrInvalidPathPrefix, rawPrefix)
	}
	joined := filepath.Join(locRoot, cleaned)
	rel, relErr := filepath.Rel(locRoot, joined)
	if relErr != nil || !filepath.IsLocal(rel) {
		return "", "", false, fmt.Errorf("%w: %q", ErrInvalidPathPrefix, rawPrefix)
	}
	info, lerr := os.Lstat(joined)
	if lerr != nil {
		if errors.Is(lerr, fs.ErrNotExist) {
			return filepath.ToSlash(cleaned), joined, false, nil
		}
		if errors.Is(lerr, syscall.ENOTDIR) {
			return "", "", false, fmt.Errorf("%w: pathPrefix must be a directory", ErrInvalidPathPrefix)
		}
		return "", "", false, fmt.Errorf("repath: stat pathPrefix: %w", lerr)
	}
	realJoined, err2 := filepath.EvalSymlinks(joined)
	if err2 == nil {
		r, rErr := filepath.Rel(realRoot, realJoined)
		if rErr != nil || (r != "." && !filepath.IsLocal(r)) {
			return "", "", false, fmt.Errorf("%w: symlink escapes location root", ErrInvalidPathPrefix)
		}
	}
	if !info.IsDir() {
		return "", "", false, fmt.Errorf("%w: pathPrefix must be a directory", ErrInvalidPathPrefix)
	}
	return filepath.ToSlash(cleaned), joined, true, nil
}

func walkDisk(ctx context.Context, locRoot, walkRoot string, diskFiles map[string]bool) error {
	return filepath.WalkDir(walkRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == walkRoot {
				return fmt.Errorf("repath: walk disk: %w", err)
			}
			slog.Warn("repath: skipping unreadable path", "path", p, "err", err)
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if d.IsDir() {
			if p != locRoot && (d.Name() == ".trash" || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if ignoreDiskFile(name) {
			return nil
		}
		rel, relErr := filepath.Rel(locRoot, p)
		if relErr != nil || !filepath.IsLocal(rel) {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if relSlash != "." {
			diskFiles[relSlash] = true
		}
		return nil
	})
}

func ignoreDiskFile(name string) bool {
	return strings.HasPrefix(name, ".") || strings.HasSuffix(strings.ToLower(name), ".part")
}

func evaluateGroup(locRoot, realRoot string, g *group, tpl string, anchors map[frameSetKey]*member) []*group {
	primary, reason := groupPrimary(g)
	if reason != "" {
		g.status, g.reason = StatusSkipped, reason
		return []*group{g}
	}

	type target struct {
		dir    string
		reason string
	}
	rendered := make(map[*member]target)
	for _, m := range g.members {
		if m == primary || (m.node != nil && companionMaster(g.members, m, primary) == nil) {
			dir, reason := renderTargetDir(tpl, m, anchors)
			rendered[m] = target{dir: dir, reason: reason}
		}
	}

	// Assign members in source order so group splits preserve deterministic pagination.
	var groups []*group
	byTarget := make(map[target]*group)
	for _, m := range g.members {
		// A master can be a companion itself (an .aac.xmp follows its .aac,
		// which follows the video), so walk up to a member that renders.
		cur, visited := m, make(map[*member]bool)
		dest, ok := rendered[cur]
		for !ok {
			visited[cur] = true
			master := companionMaster(g.members, cur, primary)
			// An .lrf and an .aac can pick each other.
			if master == nil || visited[master] {
				master = primary
			}
			cur = master
			dest, ok = rendered[cur]
		}
		dstGroup, ok := byTarget[dest]
		if !ok {
			dstGroup = &group{key: g.key}
			switch {
			case dest.reason != "":
				dstGroup.status, dstGroup.reason = StatusSkipped, dest.reason
			case dest.dir == g.key.dir:
				dstGroup.inPlace = true
			default:
				if reason := validateTargetDir(locRoot, realRoot, dest.dir); reason != "" {
					dstGroup.status, dstGroup.reason = StatusSkipped, reason
				} else {
					dstGroup.moving = true
				}
			}
			byTarget[dest] = dstGroup
			groups = append(groups, dstGroup)
		}
		if dstGroup.moving {
			m.to = path.Join(dest.dir, m.fileName)
		}
		dstGroup.members = append(dstGroup.members, m)
	}
	return groups
}

func groupPrimary(g *group) (*member, string) {
	for _, m := range g.members {
		if isProjectFile(m.fileName) {
			return nil, fmt.Sprintf("group contains project file %s", m.fileName)
		}
	}
	for _, m := range g.members {
		if m.node != nil && m.node.LifecycleState != "ACTIVE" && m.node.LifecycleState != "HIDDEN" {
			return nil, fmt.Sprintf("member %s has lifecycle state %s", m.fileName, m.node.LifecycleState)
		}
	}

	primary := selectPrimaryMember(g.members)
	if primary == nil {
		return nil, "no primary media file in group"
	}
	if primary.node == nil {
		return nil, "primary media file is not indexed"
	}
	return primary, ""
}

// companionMaster returns the member whose directory m takes, or nil when m
// does not follow one. An .aac is a companion only next to a video, as on
// upload; without one it is standalone audio.
func companionMaster(members []*member, m, primary *member) *member {
	if m == primary || !naming.IsCompanion(m.fileName) {
		return nil
	}
	master := selectCompanionMaster(members, m, primary)
	// An .aac.xmp stays with its .aac, which may be unindexed and so is not
	// a candidate above.
	if ext := path.Ext(m.fileName); strings.EqualFold(ext, ".xmp") {
		named := strings.TrimSuffix(m.fileName, ext)
		if strings.EqualFold(path.Ext(named), ".aac") &&
			naming.CompanionMasterPriority(master.fileName, m.fileName) < naming.PreferredCompanionMatch {
			for _, candidate := range members {
				if strings.EqualFold(candidate.fileName, named) {
					return candidate
				}
			}
		}
	}
	if strings.EqualFold(path.Ext(m.fileName), ".aac") &&
		naming.CompanionMasterPriority(master.fileName, m.fileName) == 0 {
		return nil
	}
	return master
}

func selectCompanionMaster(members []*member, companion, primary *member) *member {
	best := primary
	bestPriority := naming.CompanionMasterPriority(primary.fileName, companion.fileName)
	for _, candidate := range members {
		if candidate.node == nil {
			continue
		}
		priority := naming.CompanionMasterPriority(candidate.fileName, companion.fileName)
		// Prefer the newest node among equally good matches, as upload does.
		if priority > bestPriority ||
			(priority > 0 && priority == bestPriority && candidate.node.ID > best.node.ID) {
			best, bestPriority = candidate, priority
		}
	}
	return best
}

// frameSetKey names one timelapse or panorama set. A rendered set folder is
// one set wherever it is, so a partly moved set keeps one date. Card folders
// repeat across cards, so those are told apart by directory.
type frameSetKey struct {
	cardDir  string
	kind     string
	rendered string
}

// memberFrameSet reports whether the file at from is a frame in a set folder:
// a card folder (sourceFolder is its name) or one an upload already rendered.
func memberFrameSet(from string) (key frameSetKey, sourceFolder string, ok bool) {
	dir, name := dirOf(from), path.Base(from)
	parent := path.Base(dir)
	if kind, raw := naming.FrameSet(parent, name); raw {
		return frameSetKey{cardDir: dir, kind: kind}, parent, true
	}
	if naming.IsRenderedFrameSetFolder(parent, name) {
		return frameSetKey{rendered: parent}, "", true
	}
	return frameSetKey{}, "", false
}

// frameSetAnchors picks, per set, the lowest-named live frame with a capture
// time. Every frame of the set is filed by the anchor's metadata, so a set that
// crosses a day or month boundary moves as one folder. It reads every row of
// the location, so a path prefix does not change a set's anchor.
func frameSetAnchors(rows map[string]sqlcgen.ListMediaNodesForRepathRow) map[frameSetKey]*member {
	anchors := make(map[frameSetKey]*member)
	for from, row := range rows {
		key, _, ok := memberFrameSet(from)
		if !ok || captureUnix(&row) == 0 ||
			(row.LifecycleState != "ACTIVE" && row.LifecycleState != "HIDDEN") {
			continue
		}
		m := &member{fileName: path.Base(from), from: from, node: &row}
		cur := anchors[key]
		if cur == nil {
			anchors[key] = m
			continue
		}
		a, b := strings.ToLower(m.fileName), strings.ToLower(cur.fileName)
		if a < b || (a == b && m.from < cur.from) {
			anchors[key] = m
		}
	}
	return anchors
}

func captureUnix(node *sqlcgen.ListMediaNodesForRepathRow) int64 {
	if node.UploadCapturedAtUnix.Valid && node.UploadCapturedAtUnix.Int64 != 0 {
		return node.UploadCapturedAtUnix.Int64
	}
	if node.CapturedAtUnix.Valid {
		return node.CapturedAtUnix.Int64
	}
	return 0
}

func renderTargetDir(tpl string, m *member, anchors map[frameSetKey]*member) (dir, reason string) {
	node := m.node
	key, sourceFolder, isFrame := memberFrameSet(m.from)
	if anchor := anchors[key]; isFrame && anchor != nil {
		node = anchor.node
	}
	capturedAtUnix := captureUnix(node)
	if capturedAtUnix == 0 {
		return "", "missing capture time"
	}
	cameraModel := node.CameraModel.String
	if node.UploadCameraModel.Valid && node.UploadCameraModel.String != "" {
		cameraModel = node.UploadCameraModel.String
	}
	rendered := naming.RenderPath(tpl, naming.TemplateVars{
		CapturedAt:   time.Unix(capturedAtUnix, 0).UTC(),
		CameraMake:   node.CameraMake.String,
		CameraModel:  cameraModel,
		LensModel:    node.LensModel.String,
		OriginalName: m.fileName,
		SourceFolder: sourceFolder,
	})
	if key.rendered != "" {
		// An already-rendered set folder keeps its name as it is.
		rendered = path.Join(path.Dir(rendered), key.rendered, path.Base(rendered))
	}
	cleanRel := filepath.ToSlash(filepath.Clean(filepath.FromSlash(rendered)))
	if !filepath.IsLocal(filepath.FromSlash(cleanRel)) {
		return "", "rendered target path escapes location root"
	}
	return dirOf(cleanRel), ""
}

func checkGroupCollision(locRoot string, g *group, targetCounts map[string]int, livePaths map[string]bool) string {
	for _, m := range g.members {
		if targetCounts[m.to] > 1 {
			return fmt.Sprintf("multiple groups render to %s", m.to)
		}
		if livePaths[m.to] {
			return fmt.Sprintf("target %s occupied by a live node", m.to)
		}
		targetAbs := filepath.Join(locRoot, filepath.FromSlash(m.to))
		if _, err := os.Lstat(targetAbs); err == nil {
			return fmt.Sprintf("target %s already exists on disk", m.to)
		}
	}
	return ""
}

func selectPrimaryMember(members []*member) *member {
	var best *member
	bestRank := 999
	for _, m := range members {
		r := mediaRank(m.fileName)
		if r >= rankNotMedia {
			continue
		}
		if best == nil || r < bestRank || (r == bestRank && preferMember(m, best)) {
			best = m
			bestRank = r
		}
	}
	return best
}

func preferMember(a, b *member) bool {
	aLive := a.node != nil && (a.node.LifecycleState == "ACTIVE" || a.node.LifecycleState == "HIDDEN")
	bLive := b.node != nil && (b.node.LifecycleState == "ACTIVE" || b.node.LifecycleState == "HIDDEN")
	if aLive != bLive {
		return aLive
	}
	return a.from < b.from
}

// rankNotMedia marks files that can never be a group's primary.
const rankNotMedia = 6

// mediaRank orders primary candidates; lower wins.
func mediaRank(fileName string) int {
	ext := strings.ToLower(path.Ext(fileName))
	if ext == ".lrf" {
		return 4
	}
	if mediatype.IsRaw(ext) {
		return 1
	}
	if mediatype.IsVideo(ext) {
		return 2
	}
	if mediatype.IsImage(ext) {
		return 3
	}
	if mediatype.IsAudio(ext) {
		return 5
	}
	return rankNotMedia
}

func isProjectFile(fileName string) bool {
	if strings.EqualFold(path.Ext(fileName), ".xmp") {
		return false
	}
	_, ok := projectfile.GetParser(fileName)
	return ok
}

func groupStem(name string) string {
	lower := strings.ToLower(name)
	if strings.HasSuffix(lower, ".xmp") {
		inner := lower[:len(lower)-len(".xmp")]
		if ext := path.Ext(inner); ext != "" && len(inner) > len(ext) {
			return inner[:len(inner)-len(ext)]
		}
		return inner
	}
	if strings.HasSuffix(lower, ".dam.json") && len(lower) > len(".dam.json") {
		return lower[:len(lower)-len(".dam.json")]
	}
	if ext := path.Ext(lower); ext != "" && len(lower) > len(ext) {
		return lower[:len(lower)-len(ext)]
	}
	return lower
}

func dirOf(relSlash string) string {
	d := path.Dir(relSlash)
	if d == "." {
		return ""
	}
	return d
}

func matchesPrefix(relSlash, cleanPrefix string) bool {
	if cleanPrefix == "" {
		return true
	}
	return strings.HasPrefix(relSlash, cleanPrefix+"/")
}

// validateTargetDir verifies that the deepest existing ancestor of targetDir
// under locRoot is an accessible directory that resolves (via EvalSymlinks)
// inside realRoot, preventing moves through a symlinked directory that points
// outside the location root or into a non-directory path.
func validateTargetDir(locRoot, realRoot, targetDir string) string {
	if targetDir == "" {
		return ""
	}
	cur := filepath.Join(locRoot, filepath.FromSlash(targetDir))
	for {
		realCur, err := filepath.EvalSymlinks(cur)
		if err == nil {
			rel, relErr := filepath.Rel(realRoot, realCur)
			if relErr != nil || (rel != "." && !filepath.IsLocal(rel)) {
				return "target escapes location root"
			}
			if info, statErr := os.Stat(realCur); statErr == nil && !info.IsDir() {
				return "target directory is blocked by a non-directory"
			}
			return ""
		}
		if errors.Is(err, syscall.ENOTDIR) {
			return "target directory is blocked by a non-directory"
		}
		if errors.Is(err, fs.ErrPermission) {
			return "target directory is not accessible"
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "target directory cannot be resolved"
		}
		if cur == locRoot {
			return ""
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "target directory cannot be resolved"
		}
		cur = parent
	}
}
