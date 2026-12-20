package db

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
)

// Test-only fast path. Replaying every migration costs about 0.3 s per Open
// under -race, which dominated packages that open a fresh database in each
// test. A package's TestMain calls EnableMigratedTemplate; from then on Open
// copies one already-migrated database file over a path that does not exist
// yet, and the normal migration check finds nothing left to apply. Production
// code never calls it, so a real Open is unchanged. A path that already exists
// (a test building an old-schema database by hand) is never seeded.

var template struct {
	mu      sync.Mutex
	enabled bool
	once    sync.Once
	dir     string
	file    string
	err     error
}

// EnableMigratedTemplate turns on the template fast path for this process and
// returns a cleanup that removes the template. Call it once from TestMain.
func EnableMigratedTemplate() (cleanup func()) {
	template.mu.Lock()
	template.enabled = true
	template.mu.Unlock()
	return func() {
		template.mu.Lock()
		defer template.mu.Unlock()
		template.enabled = false
		if template.dir != "" {
			_ = os.RemoveAll(template.dir)
		}
		template.once = sync.Once{}
		template.dir, template.file, template.err = "", "", nil
	}
}

func seedFromTemplate(path string) error {
	// Held throughout: cleanup resets the same fields, and a copy must never
	// read a template directory that cleanup just removed.
	template.mu.Lock()
	defer template.mu.Unlock()
	if !template.enabled || path == ":memory:" {
		return nil
	}
	if _, err := os.Stat(path); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("stat database path %q: %w", path, err)
	}

	template.once.Do(func() {
		dir, err := os.MkdirTemp("", "branchdam-db-template-*")
		if err != nil {
			template.err = err
			return
		}
		template.dir = dir // so cleanup removes it even if the build fails below
		file := filepath.Join(dir, "template.db")
		d, err := open(context.Background(), file)
		if err != nil {
			template.err = err
			return
		}
		// Close checkpoints the WAL into the main file, so copying that one
		// file is enough.
		if err := d.Close(); err != nil {
			template.err = err
			return
		}
		if fi, err := os.Stat(file + "-wal"); err == nil && fi.Size() > 0 {
			template.err = fmt.Errorf("template database left a non-empty -wal file")
			return
		}
		template.file = file
	})
	if template.err != nil {
		return fmt.Errorf("build migrated database template: %w", template.err)
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return fmt.Errorf("create database directory: %w", err)
	}
	return copyFile(template.file, path)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst) // a partial copy must not look like a database next time
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(dst)
		return err
	}
	return nil
}
