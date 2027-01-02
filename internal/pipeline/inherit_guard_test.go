package pipeline

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

func TestCheckTagWritePossible_RefusesEscapingSymlink(t *testing.T) {
	// Put a stub exiftool on PATH so HasExiftool() reports true.
	binDir := t.TempDir()
	stub := filepath.Join(binDir, "exiftool")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatalf("write stub exiftool: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	root := t.TempDir()
	outside := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("eval symlinks root: %v", err)
	}

	target := filepath.Join(outside, "child.jpg")
	if err := os.WriteFile(target, []byte("not-a-real-jpeg"), 0o600); err != nil {
		t.Fatalf("write outside file: %v", err)
	}
	link := filepath.Join(resolvedRoot, "child.jpg")
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	guard := storage.NewGuard([]storage.Location{
		{ID: 1, Name: "test", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS"},
	})
	deps := InheritDeps{Guard: guard, Prober: probe.New()}
	if !deps.Prober.HasExiftool() {
		t.Fatal("expected HasExiftool() to be true with stub on PATH")
	}

	err = checkTagWritePossible(deps, sqlcgen.MediaNode{FilePath: link})
	if !errors.Is(err, ErrChildFileUnreadable) {
		t.Fatalf("checkTagWritePossible(escaping symlink) = %v, want wrapping ErrChildFileUnreadable", err)
	}
	var unknown *storage.ErrUnknownLocation
	if !errors.As(err, &unknown) {
		t.Fatalf("checkTagWritePossible(escaping symlink) = %v, want wrapping *storage.ErrUnknownLocation", err)
	}

	depsNoGuard := InheritDeps{Prober: probe.New()}
	err = checkTagWritePossible(depsNoGuard, sqlcgen.MediaNode{FilePath: target})
	if !errors.Is(err, ErrChildFileUnreadable) {
		t.Fatalf("checkTagWritePossible(nil guard) = %v, want wrapping ErrChildFileUnreadable", err)
	}
}
