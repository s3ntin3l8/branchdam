package db

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// ListReprobeCandidates returns live nodes with a stale probe_fingerprint on
// real, active locations, and nothing else.
func TestListReprobeCandidates(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	const current = "8;exiftool=true;ffprobe=true"
	const stale = "4;exiftool=true;ffprobe=true"

	ids := map[string]int64{}
	n := 0
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "archive", RootPath: "/tmp/reprobe-a", Tier: "TIER3_MASTER_ARCHIVE",
		})
		if err != nil {
			return err
		}
		virtual, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "virtual", RootPath: "/tmp/reprobe-v", Tier: "TIER3_MASTER_ARCHIVE", IsVirtual: 1,
		})
		if err != nil {
			return err
		}
		inactive, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "inactive", RootPath: "/tmp/reprobe-i", Tier: "TIER3_MASTER_ARCHIVE",
		})
		if err != nil {
			return err
		}
		if err := q.SetStorageLocationActive(ctx, sqlcgen.SetStorageLocationActiveParams{ID: inactive.ID, IsActive: 0}); err != nil {
			return err
		}
		add := func(name string, locID int64, root, state, fp string) error {
			n++
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          fmt.Sprintf("018f0000-0000-7000-8000-%012d", n),
				StorageLocationID: locID, FilePath: root + "/" + name, FileName: name, FileExt: "mov",
				SizeBytes: 1, IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: state,
			})
			if err != nil {
				return err
			}
			ids[name] = node.ID
			return q.UpdateMediaNodeProbeFingerprint(ctx, sqlcgen.UpdateMediaNodeProbeFingerprintParams{ID: node.ID, ProbeFingerprint: fp})
		}
		for _, c := range []struct {
			name, state, fp string
			loc             int64
			root            string
		}{
			{"stale-active", "ACTIVE", stale, loc.ID, "/tmp/reprobe-a"},
			{"stale-hidden", "HIDDEN", stale, loc.ID, "/tmp/reprobe-a"},
			{"never-stamped", "ACTIVE", "", loc.ID, "/tmp/reprobe-a"},
			{"current", "ACTIVE", current, loc.ID, "/tmp/reprobe-a"},
			{"trashed", "TRASHED", stale, loc.ID, "/tmp/reprobe-a"},
			{"archived", "ARCHIVED", stale, loc.ID, "/tmp/reprobe-a"},
			{"missing", "MISSING", stale, loc.ID, "/tmp/reprobe-a"},
			{"virtual", "ACTIVE", stale, virtual.ID, "/tmp/reprobe-v"},
			{"inactive-loc", "ACTIVE", stale, inactive.ID, "/tmp/reprobe-i"},
		} {
			if err := add(c.name, c.loc, c.root, c.state, c.fp); err != nil {
				return err
			}
		}
		// superseded: archived by a successor (the DB only allows
		// superseded_by on an ARCHIVED row), so it is excluded twice over;
		// the clause is what keeps it out should that CHECK ever relax.
		if err := add("successor", loc.ID, "/tmp/reprobe-a", "ACTIVE", current); err != nil {
			return err
		}
		if err := q.SetSupersededBy(ctx, sqlcgen.SetSupersededByParams{ID: ids["archived"], SupersededBy: sql.NullInt64{Int64: ids["successor"], Valid: true}}); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	rows, err := database.Reader.ListReprobeCandidates(ctx, sqlcgen.ListReprobeCandidatesParams{Fingerprint: current, BatchLimit: 100})
	if err != nil {
		t.Fatal(err)
	}
	var got []int64
	for _, r := range rows {
		got = append(got, r.ID)
	}
	want := []int64{ids["stale-active"], ids["stale-hidden"], ids["never-stamped"]}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("candidates = %v, want %v (stale-active, stale-hidden, never-stamped)", got, want)
	}

	// Keyset: after the first id, the rest in id order; the limit applies.
	rows, err = database.Reader.ListReprobeCandidates(ctx, sqlcgen.ListReprobeCandidatesParams{AfterID: want[0], Fingerprint: current, BatchLimit: 1})
	if err != nil || len(rows) != 1 || rows[0].ID != want[1] {
		t.Fatalf("keyset page = %v, %v; want [%d]", rows, err, want[1])
	}
	if c, err := database.Reader.CountReprobeBacklog(ctx, current); err != nil || c != 3 {
		t.Fatalf("backlog = %d, %v; want 3", c, err)
	}
}
