package db

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

// A database seeded from the template must be indistinguishable from one that
// ran every migration: same schema objects, same goose version.
func TestMigratedTemplateMatchesFreshOpen(t *testing.T) {
	ctx := context.Background()

	fresh, err := Open(ctx, filepath.Join(t.TempDir(), "fresh.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fresh.Close() }()

	cleanup := EnableMigratedTemplate()
	defer cleanup()
	seeded, err := Open(ctx, filepath.Join(t.TempDir(), "sub", "seeded.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = seeded.Close() }()

	dump := func(d *DB) (schema []string, version int64) {
		rows, err := d.reader.QueryContext(ctx, `SELECT type||':'||name||':'||coalesce(sql,'') FROM sqlite_master ORDER BY type, name`)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			schema = append(schema, s)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if err := d.reader.QueryRowContext(ctx, `SELECT max(version_id) FROM goose_db_version WHERE is_applied`).Scan(&version); err != nil {
			t.Fatal(err)
		}
		return
	}
	fs, fv := dump(fresh)
	ss, sv := dump(seeded)
	if fv != sv || len(fs) != len(ss) {
		t.Fatalf("version %d vs %d, objects %d vs %d", fv, sv, len(fs), len(ss))
	}
	for i := range fs {
		if fs[i] != ss[i] {
			t.Fatalf("schema differs at %d:\n%s\n%s", i, fs[i], ss[i])
		}
	}
}

// An existing file is left alone so tests can build old-schema databases.
func TestMigratedTemplateSkipsExistingFile(t *testing.T) {
	cleanup := EnableMigratedTemplate()
	defer cleanup()
	path := filepath.Join(t.TempDir(), "old.db")
	d, err := open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	_ = d.Close()
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := seedFromTemplate(path); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("an existing database file was overwritten by the template")
	}
}
