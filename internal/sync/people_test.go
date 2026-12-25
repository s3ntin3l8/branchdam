package sync

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/immich"
)

type fakePeople struct {
	people []immich.Person
	assets map[string][]immich.Asset
	err    error
}

func (f *fakePeople) ListPeople(context.Context) ([]immich.Person, error) { return f.people, nil }
func (f *fakePeople) ListAssetsForPerson(_ context.Context, id string, _ int) (immich.AssetPage, error) {
	return immich.AssetPage{Items: f.assets[id]}, f.err
}

func TestMapPeoplePath(t *testing.T) {
	for _, tc := range []struct{ original, prefix, export, want string }{
		{"/exports/a.jpg", "", "/exports", "/exports/a.jpg"},
		{"/photos/sub/a.jpg", "/photos", "/exports", "/exports/sub/a.jpg"},
		{"/photos2/a.jpg", "/photos", "/exports", ""},
		{"/photos/../secret.jpg", "/photos", "/exports", ""},
		{"relative/a.jpg", "", "/exports", ""},
		{"/storage/exports/immich/a.jpg", "", "", "/storage/exports/immich/a.jpg"},
	} {
		got, ok := mapPeoplePath(tc.original, tc.prefix, tc.export)
		require.Equal(t, tc.want != "", ok)
		require.Equal(t, tc.want, got)
	}
}

func TestImportPeopleSnapshotAndLineage(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	loc := seedLocation(t, database, "TIER2_EXPORTS", false)
	export := seedNode(t, database, loc, "/exports/a.jpg")
	parent := seedNode(t, database, loc, "/masters/a.raw")
	other := seedNode(t, database, loc, "/masters/b.raw")
	sv := NewSupervisor(database, nil)
	fake := &fakePeople{people: []immich.Person{{ID: "alice", Name: " Alice "}}, assets: map[string][]immich.Asset{"alice": {{OriginalPath: "/photos/a.jpg"}, {OriginalPath: "/photos/missing.jpg"}, {OriginalPath: "/unrelated/a.jpg"}}}}
	run := func() {
		t.Helper()
		_, err := sv.importPeople(ctx, fake, "/exports", "/photos")
		require.NoError(t, err)
	}
	rows := func(id int64) []sqlcgen.NodePerson {
		t.Helper()
		rows, err := database.Reader.ListNodePeople(ctx, id)
		require.NoError(t, err)
		return rows
	}
	edge := func(source int64) {
		t.Helper()
		require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
			_, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{SourceNodeID: source, TargetNodeID: export.ID, RelationshipType: "FINAL_EXPORT", Confidence: 1, Tier: 1, ReviewState: "AUTO_ACCEPTED", Resolver: "test"})
			return err
		}))
	}
	edge(parent.ID)
	result, err := sv.importPeople(ctx, fake, "/exports", "/photos")
	require.NoError(t, err)
	require.Equal(t, peopleImport{imported: 1, unmatched: 2}, result)
	require.Equal(t, "immich", rows(export.ID)[0].Source)
	require.Equal(t, "lineage", rows(parent.ID)[0].Source)
	require.Equal(t, export.ID, rows(parent.ID)[0].SourceNodeID.Int64)
	fake.people[0].Name = "Alicia"
	run()
	require.Equal(t, "Alicia", rows(export.ID)[0].PersonName)
	require.Equal(t, "Alicia", rows(parent.ID)[0].PersonName)
	// Removed people disappear from both exports and inherited sources.
	savedPeople := fake.people
	fake.people = nil
	run()
	require.Empty(t, rows(export.ID))
	require.Empty(t, rows(parent.ID))
	fake.people = savedPeople
	run()
	// A failed page cannot remove the previous snapshot.
	fake.err = errors.New("network")
	_, err = sv.importPeople(ctx, fake, "/exports", "/photos")
	require.Error(t, err)
	require.Len(t, rows(export.ID), 1)
	fake.err = nil
	// Multi-source edits cannot identify which master contains the face.
	edge(other.ID)
	require.NoError(t, sv.refreshPeopleLineage(ctx))
	require.Empty(t, rows(parent.ID))
	require.Empty(t, rows(other.ID))
	// Human tombstones block later imports; a user-owned row remains untouched.
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		if err := q.HideNodePerson(ctx, sqlcgen.HideNodePersonParams{NodeID: export.ID, PersonName: "Alicia"}); err != nil {
			return err
		}
		if err := q.DeleteNodePerson(ctx, sqlcgen.DeleteNodePersonParams{NodeID: export.ID, PersonName: "Alicia"}); err != nil {
			return err
		}
		return nil
	}))
	run()
	require.Empty(t, rows(export.ID))
	// A different imported name can be user-owned; import and removal preserve it.
	fake.people[0].Name = "Alice"
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.InsertNodePerson(ctx, sqlcgen.InsertNodePersonParams{Source: "user", NodeID: export.ID, PersonName: "Alice", ImmichPersonID: sql.NullString{}})
	}))
	run()
	require.Equal(t, "user", rows(export.ID)[0].Source)
	fake.people = nil
	run()
	require.Equal(t, "user", rows(export.ID)[0].Source)
}

func TestPeopleImportBatchAndDirectUserLineage(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	loc := seedLocation(t, database, "TIER2_EXPORTS", false)
	source := seedNode(t, database, loc, "/masters/source.raw")
	export := seedNode(t, database, loc, "/exports/export.jpg")
	sv := NewSupervisor(database, nil)
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		if err := q.InsertNodePerson(ctx, sqlcgen.InsertNodePersonParams{NodeID: export.ID, PersonName: "Alice", Source: "user"}); err != nil {
			return err
		}
		edge, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{SourceNodeID: source.ID, TargetNodeID: export.ID, RelationshipType: "DERIVED_FROM", Confidence: 1, Tier: 1, ReviewState: "AUTO_ACCEPTED", Resolver: "manual"})
		if err != nil {
			return err
		}
		_, err = q.ConfirmMediaEdge(ctx, sqlcgen.ConfirmMediaEdgeParams{ID: edge.ID, ReviewedBy: sql.NullString{String: "tester", Valid: true}, ReviewSource: sql.NullString{String: "human", Valid: true}})
		return err
	}))
	// Missing media retains identity metadata while an archive share is offline.
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error { return q.MarkNodeMissing(ctx, source.ID) }))
	require.NoError(t, sv.refreshPeopleLineage(ctx))
	rows, err := database.Reader.ListNodePeople(ctx, source.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "lineage", rows[0].Source)
	// Hiding a person on the source must prevent every upstream evidence source from restoring it.
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.HideNodePerson(ctx, sqlcgen.HideNodePersonParams{NodeID: source.ID, PersonName: "Alice"})
	}))
	require.NoError(t, sv.refreshPeopleLineage(ctx))
	rows, err = database.Reader.ListNodePeople(ctx, source.ID)
	require.NoError(t, err)
	require.Empty(t, rows)
	// Cross the 200-node batch boundary and then remove the entire remote snapshot.
	fake := &fakePeople{people: []immich.Person{{ID: "bob", Name: "Bob"}}, assets: map[string][]immich.Asset{}}
	for i := 0; i < 201; i++ {
		path := fmt.Sprintf("/exports/%d.jpg", i)
		seedNode(t, database, loc, path)
		fake.assets["bob"] = append(fake.assets["bob"], immich.Asset{OriginalPath: path})
	}
	_, err = sv.importPeople(ctx, fake, "/exports", "")
	require.NoError(t, err)
	people, err := database.Reader.ListPeople(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 201, people[1].Count)
	fake.people = nil
	_, err = sv.importPeople(ctx, fake, "/exports", "")
	require.NoError(t, err)
	people, err = database.Reader.ListPeople(ctx)
	require.NoError(t, err)
	require.Len(t, people, 1)
	require.Equal(t, "Alice", people[0].PersonName)
}
