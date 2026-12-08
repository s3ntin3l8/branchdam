package storage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// newTestGuard builds a Guard over two real directories under t.TempDir():
// tier2 (read-write) and tier3 (read-only, opt-in), mirroring the production
// shape where the master archive is writable by default but can be marked
// read-only for archive-only deployments.
func newTestGuard(t *testing.T) (guard *Guard, tier2, tier3 string) {
	t.Helper()
	root := t.TempDir()
	tier2 = filepath.Join(root, "exports")
	tier3 = filepath.Join(root, "archive")
	for _, d := range []string{tier2, tier3} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	// Resolve /tmp itself in case it's a symlink (macOS: /tmp -> /private/tmp)
	// so RootPath comparisons in the test match what canonicalize() produces.
	resolvedTier2, err := filepath.EvalSymlinks(tier2)
	if err != nil {
		t.Fatalf("resolve tier2: %v", err)
	}
	resolvedTier3, err := filepath.EvalSymlinks(tier3)
	if err != nil {
		t.Fatalf("resolve tier3: %v", err)
	}
	guard = NewGuard([]Location{
		{ID: 1, Name: "exports", RootPath: resolvedTier2, Tier: "TIER2_EXPORTS", ReadOnly: false},
		{ID: 2, Name: "archive", RootPath: resolvedTier3, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: true},
	})
	return guard, resolvedTier2, resolvedTier3
}

// TestCreateOnReadOnlyTierRefused is T4: the write is refused with a typed
// error before any syscall, and no file is created.
func TestCreateOnReadOnlyTierRefused(t *testing.T) {
	guard, _, tier3 := newTestGuard(t)
	target := filepath.Join(tier3, "should-not-exist.txt")

	f, err := guard.Create(target)
	if err == nil {
		_ = f.Close()
		t.Fatal("Create on read-only tier succeeded, want *ErrReadOnlyTier")
	}
	var roErr *ErrReadOnlyTier
	if !errors.As(err, &roErr) {
		t.Fatalf("error = %v (%T), want *ErrReadOnlyTier", err, err)
	}
	if roErr.Tier != "TIER3_MASTER_ARCHIVE" {
		t.Errorf("ErrReadOnlyTier.Tier = %q, want TIER3_MASTER_ARCHIVE", roErr.Tier)
	}

	if _, statErr := os.Stat(target); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("file exists after refused Create (stat err = %v), want it absent", statErr)
	}
}

// TestSymlinkEscapeRefused is the case a naive strings.HasPrefix check
// would miss: a symlink sitting inside the writable Tier 2 directory whose
// target lives inside the read-only Tier 3 directory. canonicalize must
// resolve the symlink to its real Tier 3 location before the tier check
// runs, so the write is refused exactly like a direct Tier 3 write.
func TestSymlinkEscapeRefused(t *testing.T) {
	guard, tier2, tier3 := newTestGuard(t)

	linkPath := filepath.Join(tier2, "escape-hatch")
	if err := os.Symlink(tier3, linkPath); err != nil {
		t.Fatalf("create symlink: %v", err)
	}

	target := filepath.Join(linkPath, "smuggled.txt")
	err := guard.WriteFile(target, []byte("data"), 0o644)
	if err == nil {
		t.Fatal("WriteFile through a symlink into Tier 3 succeeded, want *ErrReadOnlyTier")
	}
	var roErr *ErrReadOnlyTier
	if !errors.As(err, &roErr) {
		t.Fatalf("error = %v (%T), want *ErrReadOnlyTier", err, err)
	}

	if _, statErr := os.Stat(filepath.Join(tier3, "smuggled.txt")); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("file smuggled into tier3 (stat err = %v), want it absent", statErr)
	}
}

// TestOpenReadAlwaysAllowed proves Tier 3 is read-only, not unreadable.
func TestOpenReadAlwaysAllowed(t *testing.T) {
	guard, _, tier3 := newTestGuard(t)
	existing := filepath.Join(tier3, "master.arw")
	if err := os.WriteFile(existing, []byte("raw bytes"), 0o644); err != nil {
		t.Fatalf("seed fixture file: %v", err)
	}

	f, err := guard.OpenRead(existing)
	if err != nil {
		t.Fatalf("OpenRead on Tier 3: %v", err)
	}
	defer func() { _ = f.Close() }()

	got := make([]byte, 9)
	if _, err := f.Read(got); err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != "raw bytes" {
		t.Errorf("read %q, want %q", got, "raw bytes")
	}
}

// TestWriteOnWritableTierSucceeds is the control case: Guard must not
// refuse legitimate writes.
func TestWriteOnWritableTierSucceeds(t *testing.T) {
	guard, tier2, _ := newTestGuard(t)
	target := filepath.Join(tier2, "render.jpg")

	if err := guard.WriteFile(target, []byte("jpeg"), 0o644); err != nil {
		t.Fatalf("WriteFile on writable tier: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(got) != "jpeg" {
		t.Errorf("content = %q, want jpeg", got)
	}
}

// TestMkdirAllAndRemoveRespectGuard covers the remaining write methods --
// same gate, same typed error, on both the permit and refuse paths.
func TestMkdirAllAndRemoveRespectGuard(t *testing.T) {
	guard, tier2, tier3 := newTestGuard(t)

	if err := guard.MkdirAll(filepath.Join(tier2, "proxies", "2026"), 0o755); err != nil {
		t.Fatalf("MkdirAll on writable tier: %v", err)
	}
	if err := guard.MkdirAll(filepath.Join(tier3, "nope"), 0o755); err == nil {
		t.Fatal("MkdirAll on read-only tier succeeded, want an error")
	}

	toRemove := filepath.Join(tier2, "scratch.txt")
	if err := os.WriteFile(toRemove, []byte("x"), 0o644); err != nil {
		t.Fatalf("seed fixture: %v", err)
	}
	if err := guard.Remove(toRemove); err != nil {
		t.Fatalf("Remove on writable tier: %v", err)
	}

	protected := filepath.Join(tier3, "master.arw")
	if err := os.WriteFile(protected, []byte("x"), 0o644); err != nil {
		t.Fatalf("seed fixture: %v", err)
	}
	if err := guard.Remove(protected); err == nil {
		t.Fatal("Remove on read-only tier succeeded, want an error")
	}
	if _, statErr := os.Stat(protected); statErr != nil {
		t.Errorf("protected file was removed despite refusal: %v", statErr)
	}
}

// TestUnknownLocationRefused: a path under no configured location is
// refused, never assumed writable.
func TestUnknownLocationRefused(t *testing.T) {
	guard, _, _ := newTestGuard(t)
	elsewhere := filepath.Join(t.TempDir(), "not-configured.txt")

	err := guard.CheckWrite(elsewhere)
	if err == nil {
		t.Fatal("CheckWrite on an unconfigured path succeeded, want *ErrUnknownLocation")
	}
	var unkErr *ErrUnknownLocation
	if !errors.As(err, &unkErr) {
		t.Fatalf("error = %v (%T), want *ErrUnknownLocation", err, err)
	}
}

// TestResolveRejectsRelativePaths guards against a caller accidentally
// passing a path relative to the process's CWD, which canonicalize cannot
// safely reason about relative to configured (absolute) storage roots.
func TestResolveRejectsRelativePaths(t *testing.T) {
	guard, _, _ := newTestGuard(t)
	if _, err := guard.Resolve("relative/path.txt"); err == nil {
		t.Fatal("Resolve accepted a relative path, want an error")
	}
}

type fakeLister struct {
	rows []StorageLocationRow
	err  error
}

func (f *fakeLister) ListStorageLocations(_ context.Context) ([]StorageLocationRow, error) {
	return f.rows, f.err
}

// TestLoadGuardResolvesRootPaths proves LoadGuard canonicalizes each
// configured root_path at load time (not lazily per-request), so a
// misconfigured or missing mount is a loud startup failure.
func TestLoadGuardResolvesRootPaths(t *testing.T) {
	dir := t.TempDir()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("resolve fixture dir: %v", err)
	}

	guard, skipped, err := LoadGuard(context.Background(), &fakeLister{rows: []StorageLocationRow{
		{ID: 1, Name: "archive", RootPath: dir, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: true},
	}}, nil)
	if err != nil {
		t.Fatalf("LoadGuard: %v", err)
	}
	if len(skipped) != 0 {
		t.Errorf("skipped = %v, want none (root_path resolves)", skipped)
	}

	loc, err := guard.Resolve(filepath.Join(dir, "x.arw"))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if loc.RootPath != resolved {
		t.Errorf("RootPath = %q, want canonicalized %q", loc.RootPath, resolved)
	}
}

// TestLoadGuardSkipsUnresolvableRootInsteadOfFailing backs M6: a single
// vanished mount (unplugged drive, dead NFS/SMB share) must not brick the
// whole server at startup -- LoadGuard excludes that location from the
// returned Guard and reports its id via skippedLocationIDs instead of
// erroring, so cmd/branchdam can still boot (and mark the location
// inactive) with every OTHER location fully functional.
func TestLoadGuardSkipsUnresolvableRootInsteadOfFailing(t *testing.T) {
	dir := t.TempDir()
	guard, skipped, err := LoadGuard(context.Background(), &fakeLister{rows: []StorageLocationRow{
		{ID: 1, Name: "vanished", RootPath: "/does/not/exist/anywhere", Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: true},
		{ID: 2, Name: "healthy", RootPath: dir, Tier: "TIER2_EXPORTS", ReadOnly: false},
	}}, nil)
	if err != nil {
		t.Fatalf("LoadGuard with one unresolvable root_path returned an error, want nil (M6): %v", err)
	}
	if len(skipped) != 1 || skipped[0] != 1 {
		t.Errorf("skipped = %v, want [1]", skipped)
	}

	if _, err := guard.Resolve(dir); err != nil {
		t.Errorf("Resolve on the healthy location failed: %v -- one bad mount must not affect the others", err)
	}
	if _, err := guard.Resolve("/does/not/exist/anywhere/x.arw"); err == nil {
		t.Error("Resolve on the excluded location succeeded, want ErrUnknownLocation -- it must not be part of the Guard")
	}
}

// TestLoadGuardFailsLoudlyOnListerError is the one failure mode LoadGuard
// still treats as fatal: the lister call itself erroring means the
// database is unreachable, not that a single mount is unavailable -- see
// LoadGuard's doc comment.
func TestLoadGuardFailsLoudlyOnListerError(t *testing.T) {
	_, _, err := LoadGuard(context.Background(), &fakeLister{err: errors.New("db unreachable")}, nil)
	if err == nil {
		t.Fatal("LoadGuard with a failing lister succeeded, want an error")
	}
}

// TestExistsOnTier3 is the primitive issue #167's Tier-3 rebase exemption is
// built on: a pure stat, never a write, that still correctly distinguishes
// a present file from an absent one on a read-only tier.
func TestExistsOnTier3(t *testing.T) {
	guard, _, tier3 := newTestGuard(t)

	present := filepath.Join(tier3, "already_archived.arw")
	if err := os.WriteFile(present, []byte("raw bytes"), 0o644); err != nil {
		t.Fatalf("seed fixture file: %v", err)
	}

	ok, err := guard.Exists(present)
	if err != nil {
		t.Fatalf("Exists(present) error: %v", err)
	}
	if !ok {
		t.Error("Exists(present) = false, want true")
	}

	absent := filepath.Join(tier3, "not_copied_yet.arw")
	ok, err = guard.Exists(absent)
	if err != nil {
		t.Fatalf("Exists(absent) error: %v", err)
	}
	if ok {
		t.Error("Exists(absent) = true, want false")
	}

	if _, statErr := os.Stat(absent); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("Exists(absent) must not have created anything (stat err = %v)", statErr)
	}
}

// TestExistsThroughSymlinkEscapeUsesRealTarget mirrors
// TestSymlinkEscapeRefused: a symlink sitting in the writable Tier 2
// directory whose target lives in Tier 3 must resolve to its real location
// before the stat runs, exactly like Resolve.
func TestExistsThroughSymlinkEscapeUsesRealTarget(t *testing.T) {
	guard, tier2, tier3 := newTestGuard(t)

	linkPath := filepath.Join(tier2, "escape-hatch")
	if err := os.Symlink(tier3, linkPath); err != nil {
		t.Fatalf("create symlink: %v", err)
	}

	real := filepath.Join(tier3, "master.arw")
	if err := os.WriteFile(real, []byte("raw bytes"), 0o644); err != nil {
		t.Fatalf("seed fixture file: %v", err)
	}

	ok, err := guard.Exists(filepath.Join(linkPath, "master.arw"))
	if err != nil {
		t.Fatalf("Exists through symlink error: %v", err)
	}
	if !ok {
		t.Error("Exists through symlink to a real Tier 3 file = false, want true")
	}
}

// TestExistsDanglingLeafSymlinkReportsAbsent is the case os.Lstat would get
// wrong: a symlink AT THE LEAF whose target does not exist. canonicalize
// can't resolve through a dangling link (EvalSymlinks fails on the
// nonexistent target), so it rejoins the leaf name literally -- canon ends
// up naming the symlink itself, not its target. Exists must still report
// false here: an os.Lstat-based check would see the link itself "exists" on
// disk and wrongly report true even though zero real bytes are present,
// which for the Tier-3-rebase exemption (issue #167) would let a rebase
// succeed against a target that was never actually archived.
func TestExistsDanglingLeafSymlinkReportsAbsent(t *testing.T) {
	guard, _, tier3 := newTestGuard(t)

	danglingLink := filepath.Join(tier3, "broken.arw")
	if err := os.Symlink(filepath.Join(tier3, "never_written.raw"), danglingLink); err != nil {
		t.Fatalf("create dangling symlink: %v", err)
	}

	ok, err := guard.Exists(danglingLink)
	if err != nil {
		t.Fatalf("Exists(dangling symlink) error: %v", err)
	}
	if ok {
		t.Error("Exists(dangling symlink) = true, want false -- the symlink itself exists but its target does not")
	}
}

// TestGuardReloadLocations verifies that ReloadLocations atomically replaces
// the Guard's location set: paths under the old location are no longer
// resolved, and paths under the new location are.
func TestGuardReloadLocations(t *testing.T) {
	guard, tier2, tier3 := newTestGuard(t)

	// Sanity: original locations resolve.
	if _, err := guard.Resolve(filepath.Join(tier2, "x.txt")); err != nil {
		t.Fatalf("Resolve under original tier2 failed: %v", err)
	}

	// Create a third location and reload with only that one.
	newRoot := t.TempDir()
	resolved, err := filepath.EvalSymlinks(newRoot)
	if err != nil {
		t.Fatalf("resolve new root: %v", err)
	}
	if err := guard.ReloadLocations([]Location{
		{ID: 3, Name: "new", RootPath: resolved, Tier: "TIER2_EXPORTS", ReadOnly: false},
	}); err != nil {
		t.Fatalf("ReloadLocations: %v", err)
	}

	// Old locations must no longer resolve.
	if _, err := guard.Resolve(filepath.Join(tier2, "x.txt")); err == nil {
		t.Error("Resolve under old tier2 succeeded after reload, want ErrUnknownLocation")
	}
	if _, err := guard.Resolve(filepath.Join(tier3, "x.arw")); err == nil {
		t.Error("Resolve under old tier3 succeeded after reload, want ErrUnknownLocation")
	}

	// New location must resolve.
	if _, err := guard.Resolve(filepath.Join(resolved, "y.txt")); err != nil {
		t.Errorf("Resolve under new location failed after reload: %v", err)
	}
}

// TestGuardReloadLocationsRejectsMissingID proves ReloadLocations refuses a
// location without its storage_locations id and keeps the previous set.
// Resolve(path).ID is written as media_nodes.storage_location_id by the agent
// drainer and the rebase route, so a reload that zeroed the ids (as the
// storage-location PUT once did) made every later agent insert fail its FK
// check.
func TestGuardReloadLocationsRejectsMissingID(t *testing.T) {
	guard, tier2, _ := newTestGuard(t)
	before, err := guard.Resolve(filepath.Join(tier2, "x.txt"))
	if err != nil {
		t.Fatalf("Resolve before reload: %v", err)
	}

	newRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve new root: %v", err)
	}
	err = guard.ReloadLocations([]Location{
		{ID: 7, Name: "ok", RootPath: tier2, Tier: "TIER2_EXPORTS"},
		{ID: 0, Name: "no-id", RootPath: newRoot, Tier: "TIER2_EXPORTS"},
	})
	if err == nil {
		t.Fatal("ReloadLocations accepted a location with ID 0, want error")
	}

	after, err := guard.Resolve(filepath.Join(tier2, "x.txt"))
	if err != nil {
		t.Fatalf("Resolve after rejected reload: %v", err)
	}
	if after.ID != before.ID {
		t.Errorf("location id after rejected reload = %d, want unchanged %d", after.ID, before.ID)
	}
	if _, err := guard.Resolve(filepath.Join(newRoot, "y.txt")); err == nil {
		t.Error("rejected reload still installed the new location")
	}
}

// TestGuardReloadLocationsConcurrent hammers Resolve and ReloadLocations
// concurrently to verify there are no data races. Run with -race.
func TestGuardReloadLocationsConcurrent(t *testing.T) {
	guard, tier2, tier3 := newTestGuard(t)
	newRoot := t.TempDir()
	resolved, err := filepath.EvalSymlinks(newRoot)
	if err != nil {
		t.Fatalf("resolve new root: %v", err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 100; i++ {
			if err := guard.ReloadLocations([]Location{
				{ID: 3, Name: "new", RootPath: resolved, Tier: "TIER2_EXPORTS", ReadOnly: false},
			}); err != nil {
				t.Errorf("ReloadLocations: %v", err)
				return
			}
		}
	}()

	for i := 0; i < 100; i++ {
		// Resolve against whichever location set is active -- either may
		// return ErrUnknownLocation, that's fine; we just need no panic/race.
		_, _ = guard.Resolve(filepath.Join(tier2, "x.txt"))
		_, _ = guard.Resolve(filepath.Join(tier3, "x.arw"))
		_, _ = guard.Resolve(filepath.Join(resolved, "y.txt"))
	}

	<-done
}

// TestVirtualLocationResolvesWithoutExistingDirectory proves virtual locations
// resolve lexically without requiring an existing directory on disk, refuse writes,
// report absent via Exists, and are never skipped by LoadGuard.
func TestVirtualLocationResolvesWithoutExistingDirectory(t *testing.T) {
	nonExistentRoot := "/virtual/nonexistent/staging"

	guard, skipped, err := LoadGuard(context.Background(), &fakeLister{rows: []StorageLocationRow{
		{ID: 10, Name: "staging", RootPath: nonExistentRoot, Tier: "TIER0_LOCAL_STAGING", ReadOnly: false, IsVirtual: true},
	}}, nil)
	if err != nil {
		t.Fatalf("LoadGuard with virtual location failed: %v", err)
	}
	if len(skipped) != 0 {
		t.Fatalf("LoadGuard skipped virtual location %v, want none skipped", skipped)
	}

	subPath := filepath.Join(nonExistentRoot, "agent-1", "clip.mov")
	loc, err := guard.Resolve(subPath)
	if err != nil {
		t.Fatalf("Resolve(%q) failed on virtual location: %v", subPath, err)
	}
	if loc.ID != 10 || !loc.IsVirtual || !loc.ReadOnly {
		t.Errorf("Resolve got %+v, want ID=10, IsVirtual=true, ReadOnly=true", loc)
	}

	if err := guard.CheckWrite(subPath); err == nil {
		t.Errorf("CheckWrite on virtual location succeeded, want *ErrReadOnlyTier")
	}

	exists, err := guard.Exists(subPath)
	if err != nil {
		t.Fatalf("Exists(%q) failed on virtual location: %v", subPath, err)
	}
	if exists {
		t.Errorf("Exists(%q) = true on virtual location, want false", subPath)
	}
}

func TestLoadGuardSkipsNonAbsoluteVirtualRoot(t *testing.T) {
	guard, skipped, err := LoadGuard(context.Background(), &fakeLister{rows: []StorageLocationRow{
		{ID: 11, Name: "rel-staging", RootPath: "relative/path/staging", Tier: "TIER0_LOCAL_STAGING", IsVirtual: true},
	}}, nil)
	if err != nil {
		t.Fatalf("LoadGuard failed: %v", err)
	}
	if len(skipped) != 1 || skipped[0] != 11 {
		t.Errorf("skipped = %v, want [11]", skipped)
	}
	if len(guard.Locations()) != 0 {
		t.Errorf("guard locations = %v, want empty", guard.Locations())
	}
}

// OpenRead must not follow a symlink that leaves every configured location
// (e.g. a planted link to the server's own database or environment).
func TestOpenReadRefusesSymlinkEscapingLocations(t *testing.T) {
	guard, tier2, _ := newTestGuard(t)
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(tier2, "innocent.jpg")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	f, err := guard.OpenRead(link)
	if err == nil {
		_ = f.Close()
		t.Fatal("OpenRead followed a symlink out of the storage locations")
	}
	var unk *ErrUnknownLocation
	if !errors.As(err, &unk) {
		t.Fatalf("error = %v (%T), want *ErrUnknownLocation", err, err)
	}
}

func TestOpenReadAllowsFilesAndInLocationSymlinks(t *testing.T) {
	guard, tier2, tier3 := newTestGuard(t)
	real := filepath.Join(tier3, "master.raw")
	if err := os.WriteFile(real, []byte("raw"), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := guard.OpenRead(real) // reads are permitted on read-only tiers
	if err != nil {
		t.Fatalf("OpenRead tier3 file: %v", err)
	}
	_ = f.Close()

	inside := filepath.Join(tier2, "alias.raw")
	if err := os.Symlink(real, inside); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	f, err = guard.OpenRead(inside) // resolves to another configured location
	if err != nil {
		t.Fatalf("OpenRead in-location symlink: %v", err)
	}
	_ = f.Close()

	if _, err := guard.OpenRead(filepath.Join(tier2, "missing.jpg")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing file error = %v, want ErrNotExist", err)
	}
}

func TestCreateExclAndLinkAndRenameAreGuarded(t *testing.T) {
	guard, tier2, tier3 := newTestGuard(t)

	// CreateExcl: refused on read-only, works on writable, fails on existing.
	if f, err := guard.CreateExcl(filepath.Join(tier3, "x.bin"), 0o644); err == nil {
		_ = f.Close()
		t.Fatal("CreateExcl on read-only tier succeeded")
	}
	p := filepath.Join(tier2, "x.bin")
	f, err := guard.CreateExcl(p, 0o644)
	if err != nil {
		t.Fatalf("CreateExcl writable: %v", err)
	}
	_ = f.Close()
	if f, err := guard.CreateExcl(p, 0o644); !errors.Is(err, os.ErrExist) {
		if f != nil {
			_ = f.Close()
		}
		t.Fatalf("CreateExcl existing: err = %v, want ErrExist", err)
	}

	// Link: destination must be writable.
	var roErr *ErrReadOnlyTier
	if err := guard.Link(p, filepath.Join(tier3, "link.bin")); !errors.As(err, &roErr) {
		t.Fatalf("Link into read-only tier: err = %v, want *ErrReadOnlyTier", err)
	}
	if err := guard.Link(p, filepath.Join(tier2, "link.bin")); err != nil {
		t.Fatalf("Link writable: %v", err)
	}

	// Rename: both ends must be writable.
	if err := guard.Rename(p, filepath.Join(tier3, "moved.bin")); !errors.As(err, &roErr) {
		t.Fatalf("Rename into read-only tier: err = %v, want *ErrReadOnlyTier", err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("source disappeared after refused rename: %v", err)
	}
	if err := guard.Rename(p, filepath.Join(tier2, "renamed.bin")); err != nil {
		t.Fatalf("Rename writable: %v", err)
	}

	// RenameNoReplace: both ends must be writable, and existing destination fails with os.ErrExist.
	src := filepath.Join(tier2, "nr-src.bin")
	if err := guard.WriteFile(src, []byte("new-bytes"), 0o644); err != nil {
		t.Fatalf("WriteFile src: %v", err)
	}
	if err := guard.RenameNoReplace(src, filepath.Join(tier3, "moved.bin")); !errors.As(err, &roErr) {
		t.Fatalf("RenameNoReplace into read-only tier: err = %v, want *ErrReadOnlyTier", err)
	}
	existing := filepath.Join(tier2, "renamed.bin")
	if err := guard.RenameNoReplace(src, existing); errors.Is(err, syscall.ENOSYS) {
		t.Skipf("RenameNoReplace unsupported on this platform: %v", err)
	} else if !errors.Is(err, os.ErrExist) {
		t.Fatalf("RenameNoReplace onto existing target: err = %v, want os.ErrExist", err)
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("source disappeared after RenameNoReplace ErrExist: %v", err)
	}
	dst := filepath.Join(tier2, "nr-dst.bin")
	if err := guard.RenameNoReplace(src, dst); err != nil {
		t.Fatalf("RenameNoReplace writable: %v", err)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatalf("source still exists after RenameNoReplace: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("ReadFile dst: %v", err)
	}
	if string(got) != "new-bytes" {
		t.Fatalf("dst content = %q, want %q", got, "new-bytes")
	}
}

// CreateExcl must refuse a path whose PARENT is a pre-existing symlink that
// leaves every location: nothing is created on the other side.
func TestCreateExclRefusesPathThroughEscapingSymlinkParent(t *testing.T) {
	guard, tier2, _ := newTestGuard(t)
	outside := t.TempDir()
	link := filepath.Join(tier2, "2026")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	f, err := guard.CreateExcl(filepath.Join(link, "escaped.bin"), 0o644)
	if err == nil {
		_ = f.Close()
		t.Fatal("CreateExcl created a file through a symlink that leaves the storage locations")
	}
	var unk *ErrUnknownLocation
	if !errors.As(err, &unk) {
		t.Fatalf("error = %v (%T), want *ErrUnknownLocation", err, err)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatalf("files appeared outside the locations: %v", entries)
	}
}

// Virtual locations hold no bytes: OpenRead refuses them rather than
// following whatever a symlink planted under the virtual root points at.
func TestOpenReadRefusesVirtualLocation(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(t.TempDir(), "real.txt")
	if err := os.WriteFile(target, []byte("real"), 0o644); err != nil {
		t.Fatal(err)
	}
	virt := filepath.Join(root, "virtual")
	if err := os.MkdirAll(virt, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(virt, "planted.txt")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	guard := NewGuard([]Location{{ID: 9, Name: "virt", RootPath: virt, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: true, IsVirtual: true}})
	f, err := guard.OpenRead(filepath.Join(virt, "planted.txt"))
	if err == nil {
		_ = f.Close()
		t.Fatal("OpenRead followed a symlink under a virtual location")
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("error = %v, want ErrNotExist", err)
	}
}

func TestGuardLinkRefusesSourceOutsideLocations(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	src := filepath.Join(outside, "secret")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	g := NewGuard([]Location{{ID: 1, Name: "t2", RootPath: root, Tier: "TIER2_EXPORTS"}})
	if err := g.Link(src, filepath.Join(root, "l")); err == nil {
		t.Fatal("Link accepted a source outside every location")
	}
}
