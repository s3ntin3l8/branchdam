package publish_test

import (
	"context"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/publish"
)

type library struct {
	t   *testing.T
	db  *db.DB
	loc int64
}

func newLibrary(t *testing.T) *library {
	t.Helper()
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "publish.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })
	l := &library{t: t, db: database}
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "lib", RootPath: "/lib", Tier: "TIER3_MASTER_ARCHIVE",
		})
		l.loc = loc.ID
		return err
	}))
	return l
}

func (l *library) node(name string) int64 {
	l.t.Helper()
	var id int64
	require.NoError(l.t, l.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		uuid, err := clock.NewV7()
		if err != nil {
			return err
		}
		row, err := q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid: uuid.String(), StorageLocationID: l.loc,
			FilePath: "/lib/" + name, FileName: name, FileExt: strings.TrimPrefix(path.Ext(name), "."),
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		id = row.ID
		return err
	}))
	return id
}

func (l *library) edge(source, target int64, rel, state, resolver string) {
	l.t.Helper()
	require.NoError(l.t, l.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		_, err := q.CreateMediaEdge(context.Background(), sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: source, TargetNodeID: target, RelationshipType: rel,
			Confidence: 0.9, Tier: 2, Resolver: resolver, EvidenceJson: "{}", ReviewState: state,
		})
		return err
	}))
}

func (l *library) derived(source, target int64) {
	l.t.Helper()
	l.edge(source, target, "DERIVED_FROM", "AUTO_ACCEPTED", "filename_stem")
}

// confirmed adds an edge a person confirmed.
func (l *library) confirmed(source, target int64) {
	l.t.Helper()
	l.edge(source, target, "DERIVED_FROM", "NEEDS_REVIEW", "filename_stem")
	ctx := context.Background()
	require.NoError(l.t, l.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		row, err := q.GetMediaEdgeBySourceTargetRel(ctx, sqlcgen.GetMediaEdgeBySourceTargetRelParams{
			SourceNodeID: source, TargetNodeID: target, RelationshipType: "DERIVED_FROM",
		})
		if err != nil {
			return err
		}
		_, err = q.ConfirmMediaEdge(ctx, sqlcgen.ConfirmMediaEdgeParams{ID: row.ID})
		return err
	}))
}

// group returns the member ids of id's group.
func (l *library) group(id int64) []int64 {
	l.t.Helper()
	g, err := publish.LoadGroup(context.Background(), l.db.Reader, id, false)
	require.NoError(l.t, err)
	ids := make([]int64, len(g.Members))
	for i, m := range g.Members {
		ids[i] = m.ID
	}
	return ids
}

func (l *library) member(id int64) publish.Member {
	l.t.Helper()
	g, err := publish.LoadGroup(context.Background(), l.db.Reader, id, false)
	require.NoError(l.t, err)
	for _, m := range g.Members {
		if m.ID == id {
			return m
		}
	}
	l.t.Fatalf("node %d is not in its own group", id)
	return publish.Member{}
}

func TestLoadGroupEdges(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	original := l.node("a.jpg")
	edit := l.node("a_edit.jpg")
	final := l.node("a_final.jpg")
	guess := l.node("a_guess.jpg")
	confirmed := l.node("a_confirmed.jpg")
	proxy := l.node("a_proxy.jpg")
	companion := l.node("a.xmp")
	export := l.node("a_copy.jpg")
	l.derived(original, edit)
	l.edge(edit, final, "FINAL_EXPORT", "AUTO_ACCEPTED", "filename_stem")
	l.edge(original, guess, "DERIVED_FROM", "NEEDS_REVIEW", "filename_stem")
	l.confirmed(original, confirmed)
	l.edge(original, proxy, "PROXY_OF", "AUTO_ACCEPTED", "filename_stem")
	l.derived(original, companion)
	l.edge(original, export, "FINAL_EXPORT", "AUTO_ACCEPTED", "immich_export")

	want := []int64{original, edit, final, confirmed}
	for _, id := range want {
		assert.Equal(t, want, l.group(id), "group of %d", id)
	}
	assert.True(t, l.member(original).Original)
	assert.False(t, l.member(final).Original)
	assert.Equal(t, []int64{guess}, l.group(guess), "NEEDS_REVIEW does not join")
	assert.Equal(t, []int64{proxy}, l.group(proxy))
	assert.True(t, l.member(companion).Companion)
	assert.True(t, l.member(export).Copy)

	_, err := publish.LoadGroup(context.Background(), l.db.Reader, 9999, false)
	require.ErrorIs(t, err, publish.ErrNodeNotFound)
}

func TestLoadGroupPanorama(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	left, right := l.node("left.jpg"), l.node("right.jpg")
	pano := l.node("pano.jpg")
	panoEdit := l.node("pano_edit.jpg")
	leftEdit := l.node("left_edit.jpg")
	l.derived(left, pano)
	l.derived(right, pano)
	l.derived(pano, panoEdit)
	l.derived(left, leftEdit)

	assert.Equal(t, []int64{left, leftEdit}, l.group(left))
	assert.Equal(t, []int64{right}, l.group(right))
	assert.Equal(t, []int64{pano, panoEdit}, l.group(panoEdit))
	assert.True(t, l.member(pano).Original)
}

func TestLoadGroupRawJpegPair(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	raw, jpg := l.node("b.arw"), l.node("b.jpg")
	edit := l.node("b_edit.jpg")
	l.edge(raw, jpg, "CAMERA_PAIR", "AUTO_ACCEPTED", "filename_stem")
	l.derived(jpg, edit)
	l.derived(raw, edit)

	assert.Equal(t, []int64{raw, jpg, edit}, l.group(edit))
	assert.True(t, l.member(raw).Original)
	assert.True(t, l.member(raw).Raw)
	assert.True(t, l.member(jpg).Original)
	assert.False(t, l.member(edit).Original)
}

func TestLoadGroupLivePhoto(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	still, motion := l.node("c.heic"), l.node("c.mov")
	l.derived(still, motion)
	assert.Equal(t, []int64{still, motion}, l.group(motion))
	assert.Equal(t, still, l.member(motion).MotionOf)
	assert.Zero(t, l.member(still).MotionOf)

	// A set's rendered video is an edit, not a motion half.
	first, render := l.node("TIMELAPSE_0001.jpg"), l.node("timelapse.mp4")
	l.edge(first, render, "FINAL_EXPORT", "AUTO_ACCEPTED", "frame_set_result")
	assert.Zero(t, l.member(render).MotionOf)
}

func TestLoadGroupStopsOnCycle(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	a, b := l.node("a.jpg"), l.node("b.jpg")
	l.derived(a, b)
	l.derived(b, a)
	for _, id := range []int64{a, b} {
		assert.Contains(t, l.group(id), id)
	}
}
