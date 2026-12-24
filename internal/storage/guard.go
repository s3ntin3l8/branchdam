// Package storage is the single chokepoint every filesystem write in
// branchDAM must pass through. Tier 3 is writable by default for server-governed
// ingest; `readOnly: true` in config and the `:ro` mount are opt-in for
// archive-only deployments. Guard turns write attempts against read-only
// locations into a typed error, returned before any syscall, by resolving the
// write's target to a storage tier and checking its read-only flag first.
package storage

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Location mirrors one row of storage_locations (internal/db). RootPath is
// the absolute, no-trailing-slash form (fully symlink-resolved for physical
// mounts via EvalSymlinks, cleaned for virtual namespaces) -- see loadLocations
// and canonicalize.
type Location struct {
	ID        int64
	Name      string
	RootPath  string
	Tier      string
	ReadOnly  bool
	IsVirtual bool
	// Inbox is the drop folder for finished exports (internal/inbox). Its
	// files are never media: ResolveUntrusted and OpenMedia refuse them, and
	// the .part and trash clean-ups leave it alone.
	Inbox bool
}

// ErrReadOnlyTier is returned by every write method when the resolved
// location is read-only. Use errors.As to detect it.
type ErrReadOnlyTier struct {
	Path     string
	Location string
	Tier     string
}

func (e *ErrReadOnlyTier) Error() string {
	return fmt.Sprintf("storage: %q resolves to read-only location %q (tier %s)", e.Path, e.Location, e.Tier)
}

// ErrUnknownLocation is returned when a path doesn't fall under any
// configured storage location. Guard refuses these rather than guessing --
// an unrecognized path is refused, not assumed writable.
type ErrUnknownLocation struct {
	Path string
}

func (e *ErrUnknownLocation) Error() string {
	return fmt.Sprintf("storage: %q does not resolve under any configured storage location", e.Path)
}

// Guard resolves a filesystem path to its storage.Location and refuses
// writes against read-only tiers before any syscall happens. Every method
// that writes -- Create, WriteFile, MkdirAll, Remove -- calls CheckWrite
// first, unconditionally. OpenRead does not check: reads are always
// permitted, including against Tier 3.
type Guard struct {
	mu   sync.RWMutex
	locs []Location // sorted by len(RootPath) descending: longest-prefix-first match
}

// buildSortedLocations returns a copy of locs sorted by RootPath length
// descending (longest-prefix-first match). Extracted so both NewGuard and
// ReloadLocations can share the sorting logic without duplicating it.
func buildSortedLocations(locs []Location) []Location {
	sorted := make([]Location, len(locs))
	copy(sorted, locs)
	sort.Slice(sorted, func(i, j int) bool {
		return len(sorted[i].RootPath) > len(sorted[j].RootPath)
	})
	return sorted
}

// NewGuard builds a Guard directly from a list of locations, already
// resolved. Used by tests and by LoadGuard below; production startup should
// prefer LoadGuard so the locations come from the same storage_locations
// table storage.Guard is meant to be the single source of truth for
// (docs/schema.md fix #1).
func NewGuard(locs []Location) *Guard {
	return &Guard{locs: buildSortedLocations(locs)}
}

// ReloadLocations atomically replaces the Guard's location set. Called after
// a storage location override is written so the in-memory Guard reflects the
// new configuration without requiring a server restart.
//
// Every location must carry its storage_locations row id (ID > 0): callers
// use Resolve(path).ID as the storage_location_id foreign key on media_nodes
// inserts and moves (internal/agent's drainer, the agent rebase route), so a
// reload that zeroes the ids would make every such write fail its FK check.
// A location without an id is refused with an error and the current set is
// kept unchanged, so the regression fails loudly instead of silently
// poisoning later writes. NewGuard does not enforce this because many test
// fixtures build Guards purely for path/tier checks with no database.
func (g *Guard) ReloadLocations(locs []Location) error {
	for _, l := range locs {
		if l.ID <= 0 {
			return fmt.Errorf("storage: reload location %q (%s): missing storage_locations id", l.Name, l.RootPath)
		}
	}
	g.mu.Lock()
	g.locs = buildSortedLocations(locs)
	g.mu.Unlock()
	return nil
}

// locationLister is the subset of sqlcgen.Querier LoadGuard needs. Declared
// here (not imported from internal/db/sqlcgen) so this package doesn't take
// a hard dependency on the generated code merely to load its own config --
// any caller with a compatible method satisfies it, including a fake in
// tests that never touches a real database.
type locationLister interface {
	ListStorageLocations(ctx context.Context) ([]StorageLocationRow, error)
}

// StorageLocationRow is the shape LoadGuard needs from each storage_locations
// row. internal/db's caller adapts sqlcgen.StorageLocation into this with a
// small conversion -- see cmd/branchdam (wired when a consumer needs it).
type StorageLocationRow struct {
	ID        int64
	Name      string
	RootPath  string
	Tier      string
	ReadOnly  bool
	IsVirtual bool
	Inbox     bool
}

// LoadGuard reads storage_locations via lister and canonicalizes every
// RootPath with EvalSymlinks (or validates absolute cleaned path for virtual
// locations). Root paths are operator-configured mount points and are normally
// expected to exist at startup, but a single missing or unresolvable root
// (M6: an unplugged drive, a dead NFS/SMB mount) is NOT treated as fatal --
// that would brick the entire server, including the UI an operator would use
// to diagnose it, over one bad mount out of potentially several. That location
// is instead excluded from the returned Guard (so no write can ever be routed
// to a path Guard cannot actually protect) and its id is returned in
// skippedLocationIDs for the caller to mark inactive (cmd/branchdam calls
// sqlcgen.SetStorageLocationActive) -- LoadGuard itself only reads via
// lister (this package has no dependency on internal/db/sqlcgen at all),
// so it cannot perform that write itself. A lister-level failure (the
// ListStorageLocations call itself erroring) is still fatal: that means
// the database is unreachable, not that one mount is unavailable.
func LoadGuard(ctx context.Context, lister locationLister, log *slog.Logger) (*Guard, []int64, error) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	rows, err := lister.ListStorageLocations(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("list storage locations: %w", err)
	}

	locs := make([]Location, 0, len(rows))
	var skipped []int64
	for _, row := range rows {
		if row.IsVirtual {
			clean := filepath.Clean(row.RootPath)
			if !filepath.IsAbs(clean) {
				log.Error("storage: virtual location root_path is not absolute, excluding from Guard and marking inactive",
					"location", row.Name, "rootPath", row.RootPath)
				skipped = append(skipped, row.ID)
				continue
			}
			locs = append(locs, Location{
				ID:        row.ID,
				Name:      row.Name,
				RootPath:  clean,
				Tier:      row.Tier,
				ReadOnly:  true,
				IsVirtual: true,
			})
			continue
		}
		resolved, err := filepath.EvalSymlinks(row.RootPath)
		if err != nil {
			log.Error("storage: location root_path unresolvable, excluding from Guard and marking inactive",
				"location", row.Name, "rootPath", row.RootPath, "err", err)
			skipped = append(skipped, row.ID)
			continue
		}
		locs = append(locs, Location{
			ID:        row.ID,
			Name:      row.Name,
			RootPath:  filepath.Clean(resolved),
			Tier:      row.Tier,
			ReadOnly:  row.ReadOnly,
			IsVirtual: false,
			Inbox:     row.Inbox,
		})
	}
	return NewGuard(locs), skipped, nil
}

// Resolve canonicalizes path and returns the Location it falls under.
// Virtual locations are matched first via lexical prefix checking before
// filesystem canonicalization is performed on physical mounts.
// Symlinks anywhere in a physical path's existing ancestry are fully resolved
// before the tier lookup runs -- a symlink sitting in a read-write Tier 2 directory
// that points into the Tier 3 archive is resolved to its real target first,
// so it cannot be used to route a write around the tier check.
// For virtual locations, lexical prefix matching is used without filesystem checks.
// Note on prefix shadowing: virtual locations are checked in registration order
// (g.locs slice order) before physical canonicalization runs. If an operator
// configures overlapping virtual roots (e.g. /storage and /storage/staging) or a
// virtual root that lexically prefixes a physical mount path, the first matching
// virtual location takes precedence and writes under it will be refused. Distinct,
// non-overlapping root paths should be configured.
func (g *Guard) Resolve(path string) (Location, error) {
	loc, _, err := g.resolveCanonical(path)
	return loc, err
}

// resolveCanonical is Resolve that also returns the canonical (symlink-free)
// path it matched against, so a caller that goes on to open the file does not
// walk the symlinks a second time. canon is "" for virtual locations, which
// match lexically and have no on-disk path.
func (g *Guard) resolveCanonical(path string) (Location, string, error) {
	cleanPath := filepath.Clean(path)
	if !filepath.IsAbs(cleanPath) {
		return Location{}, "", fmt.Errorf("storage: resolve %q: path must be absolute", path)
	}

	g.mu.RLock()
	defer g.mu.RUnlock()

	for _, loc := range g.locs {
		if loc.IsVirtual {
			if cleanPath == loc.RootPath || strings.HasPrefix(cleanPath, loc.RootPath+string(filepath.Separator)) {
				return loc, "", nil
			}
		}
	}

	canon, err := canonicalize(cleanPath)
	if err != nil {
		return Location{}, "", fmt.Errorf("storage: resolve %q: %w", path, err)
	}

	for _, loc := range g.locs {
		if !loc.IsVirtual {
			if canon == loc.RootPath || strings.HasPrefix(canon, loc.RootPath+string(filepath.Separator)) {
				return loc, canon, nil
			}
		}
	}
	return Location{}, "", &ErrUnknownLocation{Path: path}
}

// CheckWrite returns *ErrReadOnlyTier if path resolves to a read-only
// location, or *ErrUnknownLocation if it resolves to none. Returns nil only
// when the write is permitted. Call this before any write; Create,
// WriteFile, MkdirAll and Remove already do.
func (g *Guard) CheckWrite(path string) error {
	loc, err := g.Resolve(path)
	if err != nil {
		return err
	}
	if loc.ReadOnly {
		return &ErrReadOnlyTier{Path: path, Location: loc.Name, Tier: loc.Tier}
	}
	return nil
}

// Create is os.Create, gated by CheckWrite. No file is created if the check
// fails.
func (g *Guard) Create(path string) (*os.File, error) {
	if err := g.CheckWrite(path); err != nil {
		return nil, err
	}
	return os.Create(path)
}

// WriteFile is os.WriteFile, gated by CheckWrite.
func (g *Guard) WriteFile(path string, data []byte, perm fs.FileMode) error {
	if err := g.CheckWrite(path); err != nil {
		return err
	}
	return os.WriteFile(path, data, perm)
}

// MkdirAll is os.MkdirAll, gated by CheckWrite against the target directory
// itself (not each intermediate component -- if the deepest directory is
// writable, so is everything MkdirAll would create above it, since they all
// resolve under the same location).
func (g *Guard) MkdirAll(path string, perm fs.FileMode) error {
	if err := g.CheckWrite(path); err != nil {
		return err
	}
	return os.MkdirAll(path, perm)
}

// Remove is os.Remove, gated by CheckWrite.
func (g *Guard) Remove(path string) error {
	if err := g.CheckWrite(path); err != nil {
		return err
	}
	return os.Remove(path)
}

// OpenRead opens path for reading. Reads are always permitted, including
// against Tier 3 -- the archive is read-only, not unreadable -- but the file
// must physically live inside a configured location: the path is resolved
// through symlinks first and refused (*ErrUnknownLocation) if it lands
// outside every location, so a symlink planted inside a library can't be
// used to serve (or hash) files such as the server's own database. The
// canonical, symlink-free path is what gets opened.
func (g *Guard) OpenRead(path string) (*os.File, error) {
	return g.openRead(path, false)
}

// openRead is OpenRead, and OpenMedia when refuseReserved is set. One function
// so the reserved check and the open share a single symlink walk.
func (g *Guard) openRead(path string, refuseReserved bool) (*os.File, error) {
	loc, canon, err := g.resolveCanonical(path)
	if err != nil {
		var unknown *ErrUnknownLocation
		if errors.As(err, &unknown) {
			return nil, err
		}
		// Resolve fails with a plain error when no ancestor exists or a
		// component is unreadable; report a missing file as such. The
		// ORIGINAL path is Lstat'd on purpose: canonicalization failed, so
		// there is no canonical form, and only existence is being probed.
		if _, statErr := os.Lstat(path); statErr != nil {
			return nil, statErr
		}
		return nil, err
	}
	if loc.IsVirtual {
		// A virtual location is a lexical namespace with no bytes behind it
		// (Exists reports false for the same reason). Opening a path under
		// it could only ever follow a planted symlink, so refuse.
		return nil, &fs.PathError{Op: "open", Path: path, Err: fs.ErrNotExist}
	}
	if refuseReserved && g.isReserved(loc, filepath.Clean(path), canon) {
		return nil, &ErrReservedPath{Path: path, Location: loc.Name}
	}
	return os.Open(canon)
}

// CreateExcl creates path exclusively (O_CREATE|O_EXCL|O_RDWR), gated by
// CheckWrite. It fails with os.ErrExist when the path is already present.
func (g *Guard) CreateExcl(path string, perm fs.FileMode) (*os.File, error) {
	if err := g.CheckWrite(path); err != nil {
		return nil, err
	}
	return os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, perm)
}

// Link is os.Link with the DESTINATION gated by CheckWrite (the source is
// only read). Falls under the same rule as every other write: nothing is
// created on a read-only tier. The source must also resolve inside a
// registered location (symlinks contained), so an untrusted oldname cannot
// hardlink a file from outside every tier into a writable one.
func (g *Guard) Link(oldname, newname string) error {
	if err := g.CheckWrite(newname); err != nil {
		return err
	}
	src, err := g.OpenRead(oldname)
	if err != nil {
		return err
	}
	_ = src.Close()
	return os.Link(oldname, newname)
}

// Rename is os.Rename with BOTH ends gated by CheckWrite: it removes the
// source name and creates the destination name.
func (g *Guard) Rename(oldpath, newpath string) error {
	if err := g.CheckWrite(oldpath); err != nil {
		return err
	}
	if err := g.CheckWrite(newpath); err != nil {
		return err
	}
	return os.Rename(oldpath, newpath)
}

// RenameNoReplace atomically renames oldpath to newpath without overwriting an
// existing destination, with BOTH ends gated by CheckWrite. On Linux it uses
// renameat2(RENAME_NOREPLACE), returning os.ErrExist (EEXIST) when newpath
// already exists and ENOSYS/EINVAL/EOPNOTSUPP when unsupported by the
// filesystem or OS.
func (g *Guard) RenameNoReplace(oldpath, newpath string) error {
	if err := g.CheckWrite(oldpath); err != nil {
		return err
	}
	if err := g.CheckWrite(newpath); err != nil {
		return err
	}
	return renameNoReplace(oldpath, newpath)
}

// Chtimes is os.Chtimes, gated by CheckWrite.
func (g *Guard) Chtimes(path string, atime, mtime time.Time) error {
	if err := g.CheckWrite(path); err != nil {
		return err
	}
	return os.Chtimes(path, atime, mtime)
}

// Exists reports whether path is already present on disk (or false for
// virtual locations), using the same symlink-safe canonicalization Resolve
// uses so a not-yet-existing suffix can't be spoofed via a symlink planted
// in a writable location. A pure stat, never a write -- permitted against
// any tier, including Tier 3, mirroring OpenRead. This is what lets a caller
// distinguish "the bytes are already at this Tier 3 path" (safe to record
// in the database) from "they are not" (nothing else will ever place them
// there, since Tier 3 is read-only) without ever attempting a write against
// the archive itself. Virtual locations immediately report false without
// performing a stat.
//
// Deliberately os.Stat, not os.Lstat: canonicalize only resolves symlinks
// up to the deepest EXISTING ancestor, so for a DANGLING symlink at the
// leaf position (the link itself exists on disk, its target does not),
// EvalSymlinks fails to resolve the target and canonicalize rejoins the
// leaf name literally -- canon ends up pointing at the symlink itself, not
// through it. Lstat would then report the dangling link as "existing" even
// though zero real bytes are present at the target, defeating the entire
// point of this check. Stat follows the symlink and correctly reports
// absent when the target doesn't resolve.
func (g *Guard) Exists(path string) (bool, error) {
	loc, err := g.Resolve(path)
	if err != nil {
		return false, err
	}
	if loc.IsVirtual {
		return false, nil
	}
	canon, err := canonicalize(path)
	if err != nil {
		return false, fmt.Errorf("storage: resolve %q: %w", path, err)
	}
	if _, err := os.Stat(canon); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// Locations returns a copy of all configured locations in the Guard.
func (g *Guard) Locations() []Location {
	g.mu.RLock()
	defer g.mu.RUnlock()
	out := make([]Location, len(g.locs))
	copy(out, g.locs)
	return out
}

// canonicalize resolves path to its real, symlink-free form. path need not
// exist: canonicalize walks up to the deepest existing ancestor, resolves
// that ancestor fully (EvalSymlinks), and rejoins the non-existent suffix
// components literally -- they can't be symlinks if they don't exist yet.
// A path that cannot be canonicalized at all (e.g. no existing ancestor
// short of an unreadable point) is rejected, never passed through as-is.
func canonicalize(path string) (string, error) {
	path = filepath.Clean(path)
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("path must be absolute: %s", path)
	}

	var suffix []string
	cur := path
	for {
		resolved, err := filepath.EvalSymlinks(cur)
		if err == nil {
			full := resolved
			for i := len(suffix) - 1; i >= 0; i-- {
				full = filepath.Join(full, suffix[i])
			}
			return filepath.Clean(full), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}

		parent := filepath.Dir(cur)
		if parent == cur {
			return "", fmt.Errorf("no existing ancestor found while resolving %q", path)
		}
		suffix = append(suffix, filepath.Base(cur))
		cur = parent
	}
}
