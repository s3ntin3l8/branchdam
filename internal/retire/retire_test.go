package retire_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/retire"
)

type library struct {
	t                      *testing.T
	db                     *db.DB
	user, archive, scratch int64
}

func newLibrary(t *testing.T) *library {
	t.Helper()
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "retire.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })
	l := &library{t: t, db: database}
	l.tx(func(q *sqlcgen.Queries) error {
		archive, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "a", RootPath: "/a", Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		scratch, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "s", RootPath: "/s", Tier: "TIER1_LOCAL_SCRATCH"})
		if err != nil {
			return err
		}
		l.archive, l.scratch = archive.ID, scratch.ID
		l.user, err = q.CreateAttributionUser(ctx, sqlcgen.CreateAttributionUserParams{AuthProvider: "test", ExternalUid: "u", Username: "u"})
		return err
	})
	return l
}

func (l *library) tx(fn func(q *sqlcgen.Queries) error) {
	l.t.Helper()
	require.NoError(l.t, l.db.InTx(context.Background(), fn))
}

func (l *library) node(location int64, name string, fullHash bool) int64 {
	l.t.Helper()
	ctx := context.Background()
	var id int64
	l.tx(func(q *sqlcgen.Queries) error {
		uuid, err := clock.NewV7()
		if err != nil {
			return err
		}
		var hash *string
		if fullHash {
			h := testHash(name)
			hash = &h
		}
		root := "/a/"
		if location == l.scratch {
			root = "/s/"
		}
		row, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: uuid.String(), StorageLocationID: location, FilePath: root + name, FileName: name,
			FileExt: strings.TrimPrefix(filepath.Ext(name), "."), FullHash: hash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		id = row.ID
		return err
	})
	return id
}

// testHash is a 64-character hash of its own per file name.
func testHash(name string) string {
	sum := sha256.Sum256([]byte(name))
	return hex.EncodeToString(sum[:])
}

func (l *library) final(location int64, name, hashSource string) int64 {
	l.t.Helper()
	id := l.node(location, name, true)
	if hashSource != "" {
		l.tx(func(q *sqlcgen.Queries) error {
			h := testHash(name)
			return db.RecordFullHashSource(context.Background(), q, id, &h, hashSource)
		})
	}
	return id
}

func (l *library) use(clip, final int64, reviewState string) {
	l.t.Helper()
	l.tx(func(q *sqlcgen.Queries) error {
		_, err := q.CreateMediaEdge(context.Background(), sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: clip, TargetNodeID: final, RelationshipType: "USED_IN",
			Confidence: 1, Tier: 1, Resolver: "final_manifest", EvidenceJson: "{}", ReviewState: reviewState,
		})
		return err
	})
}

// review is a person confirming or rejecting every USED_IN edge of clip.
func (l *library) review(clip int64, reject bool) {
	l.t.Helper()
	ctx := context.Background()
	l.tx(func(q *sqlcgen.Queries) error {
		edges, err := q.ListEdgesBySource(ctx, clip)
		if err != nil {
			return err
		}
		for _, e := range edges {
			by := sql.NullString{String: "u", Valid: true}
			if reject {
				_, err = q.RejectMediaEdge(ctx, sqlcgen.RejectMediaEdgeParams{ID: e.ID, ReviewedBy: by})
			} else {
				_, err = q.ConfirmMediaEdge(ctx, sqlcgen.ConfirmMediaEdgeParams{ID: e.ID, ReviewedBy: by})
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func (l *library) publish(clip int64) {
	l.t.Helper()
	l.tx(func(q *sqlcgen.Queries) error {
		_, err := q.ReservePublishedCopy(context.Background(), sqlcgen.ReservePublishedCopyParams{
			SourceNodeID: clip, Path: "/e/" + strconv.FormatInt(clip, 10), Method: "LINK", State: "PUBLISHED",
		})
		return err
	})
}

func (l *library) field(id int64, field, value string) {
	l.t.Helper()
	l.tx(func(q *sqlcgen.Queries) error {
		return q.UpsertEmbeddedAssetField(context.Background(), sqlcgen.UpsertEmbeddedAssetFieldParams{NodeID: id, Field: field, Value: value})
	})
}

// usedClip is a clip that meets every condition of "used in a final".
func (l *library) usedClip() (clip, final int64) {
	l.t.Helper()
	clip = l.node(l.archive, "clip.mp4", false)
	final = l.final(l.archive, "film.mp4", db.HashSourceServer)
	l.use(clip, final, "AUTO_ACCEPTED")
	l.publish(clip)
	return clip, final
}

func (l *library) sync() {
	l.t.Helper()
	_, err := retire.Sync(context.Background(), l.db, retire.Config{})
	require.NoError(l.t, err)
}

// list is "nodeID TRIGGER" of every candidate in state.
func (l *library) list(state string) []string {
	l.t.Helper()
	rows, err := l.db.Reader.ListRetireCandidates(context.Background(), sqlcgen.ListRetireCandidatesParams{State: state, Limit: 100})
	require.NoError(l.t, err)
	out := []string{}
	for _, r := range rows {
		out = append(out, entry(r.NodeID, r.Trigger))
	}
	return out
}

func entry(id int64, trigger string) string { return strconv.FormatInt(id, 10) + " " + trigger }

func (l *library) resolveOpen(state string) {
	l.t.Helper()
	l.tx(func(q *sqlcgen.Queries) error {
		rows, err := q.ListOpenRetireCandidates(context.Background())
		if err != nil {
			return err
		}
		for _, r := range rows {
			if _, err := q.ResolveRetireCandidate(context.Background(), sqlcgen.ResolveRetireCandidateParams{
				ID: r.ID, State: state, ResolvedBy: sql.NullInt64{Int64: l.user, Valid: true},
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

func TestUsedInFinalConditions(t *testing.T) {
	t.Parallel()
	override := func(action string, pinned bool) func(*library, int64) {
		return func(l *library, clip int64) {
			l.tx(func(q *sqlcgen.Queries) error {
				if pinned {
					return q.SetPublishPinned(context.Background(), sqlcgen.SetPublishPinnedParams{NodeID: clip, UserID: l.user})
				}
				return q.SetPublishAction(context.Background(), sqlcgen.SetPublishActionParams{
					NodeID: clip, Choice: sql.NullString{String: action, Valid: true}, UserID: l.user,
				})
			})
		}
	}
	tests := []struct {
		name string
		// Each field replaces one part of a qualifying setup.
		clipName, hashSource, edge string
		finalInScratch, unpublish  bool
		then                       func(l *library, clip int64)
		finalMissing               bool
		listed                     bool
	}{
		{name: "all hold", listed: true},
		{name: "confirmed edge", edge: "CONFIRMED", listed: true},
		{name: "final not active", finalMissing: true},
		{name: "final not in the archive", finalInScratch: true},
		{name: "final hash asserted by a device", hashSource: db.HashSourceAgent},
		{name: "final hash without provenance", hashSource: "none"},
		{name: "edge needs review", edge: "NEEDS_REVIEW"},
		{name: "edge rejected", edge: "REJECTED"},
		{name: "clip not published", unpublish: true},
		{name: "still RAW", clipName: "clip.arw"},
		{name: "camera raw video", clipName: "clip.braw"},
		{name: "picked", then: func(l *library, clip int64) { l.field(clip, "pick", "pick") }},
		{name: "rated", then: func(l *library, clip int64) { l.field(clip, "rating", "3") }},
		{name: "rating zero", then: func(l *library, clip int64) { l.field(clip, "rating", "0") }, listed: true},
		{name: "pinned", then: override("", true)},
		{name: "manually published", then: override("PUBLISH", false)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			l := newLibrary(t)
			orDefault := func(v, d string) string {
				if v == "" {
					return d
				}
				return v
			}
			clip := l.node(l.archive, orDefault(tc.clipName, "clip.mp4"), false)
			location := l.archive
			if tc.finalInScratch {
				location = l.scratch
			}
			source := orDefault(tc.hashSource, db.HashSourceServer)
			if source == "none" {
				source = ""
			}
			final := l.final(location, "film.mp4", source)
			if tc.finalMissing {
				l.tx(func(q *sqlcgen.Queries) error { return q.MarkNodeMissing(context.Background(), final) })
			}
			edge := orDefault(tc.edge, "AUTO_ACCEPTED")
			if edge == "REJECTED" || edge == "CONFIRMED" {
				l.use(clip, final, "NEEDS_REVIEW")
				l.review(clip, edge == "REJECTED")
			} else {
				l.use(clip, final, edge)
			}
			if !tc.unpublish {
				l.publish(clip)
			}
			if tc.then != nil {
				tc.then(l, clip)
			}
			l.sync()
			want := []string{}
			if tc.listed {
				want = append(want, entry(clip, retire.TriggerUsedInFinal))
			}
			assert.Equal(t, want, l.list(retire.StateOpen))
		})
	}
}

func TestRejectedListedAndWithdrawn(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	id := l.node(l.archive, "a.jpg", false)
	sidecar := l.node(l.archive, "a.xmp", false)
	l.field(id, "pick", "reject")
	l.field(sidecar, "pick", "reject")
	l.sync()
	assert.Equal(t, []string{entry(id, retire.TriggerRejected)}, l.list(retire.StateOpen), "a companion is not listed")

	res, err := retire.Sync(context.Background(), l.db, retire.Config{})
	require.NoError(t, err)
	assert.False(t, res.Changed, "a pass with nothing to do writes nothing")

	l.field(id, "pick", "none")
	l.sync()
	assert.Empty(t, l.list(retire.StateOpen))
	assert.Len(t, l.list(retire.StateWithdrawn), 1)

	l.field(id, "pick", "reject")
	l.sync()
	assert.Len(t, l.list(retire.StateOpen), 1)
}

func TestKeptRejectIsListedAgainOnlyByANewReject(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	id := l.node(l.archive, "a.jpg", false)
	l.field(id, "pick", "reject")
	l.sync()
	l.resolveOpen(retire.StateKept)
	l.sync()
	assert.Empty(t, l.list(retire.StateOpen))

	l.field(id, "pick", "none")
	l.sync()
	l.field(id, "pick", "reject")
	l.sync()
	assert.Equal(t, []string{entry(id, retire.TriggerRejected)}, l.list(retire.StateOpen))
}

func TestKeptClipIsListedAgainOnlyByAnotherFinal(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	clip, _ := l.usedClip()
	l.sync()
	l.resolveOpen(retire.StateKept)
	l.sync()
	assert.Empty(t, l.list(retire.StateOpen))

	second := l.final(l.archive, "film2.mp4", db.HashSourceServer)
	l.use(clip, second, "AUTO_ACCEPTED")
	l.sync()
	assert.Equal(t, []string{entry(clip, retire.TriggerUsedInFinal)}, l.list(retire.StateOpen))
}

func TestUsedClipWithdrawn(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(l *library, clip, final int64){
		"edge rejected": func(l *library, clip, _ int64) { l.review(clip, true) },
		"final trashed": func(l *library, _, final int64) {
			l.tx(func(q *sqlcgen.Queries) error { return q.MarkNodeTrashed(context.Background(), final) })
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newLibrary(t)
			clip, final := l.usedClip()
			l.sync()
			require.Len(t, l.list(retire.StateOpen), 1)
			change(l, clip, final)
			l.sync()
			assert.Empty(t, l.list(retire.StateOpen))
			assert.Len(t, l.list(retire.StateWithdrawn), 1)
		})
	}
}

func TestLoadFactsForFollowsTheClipToItsLatestVersion(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	clip, _ := l.usedClip()
	successor := l.node(l.archive, "clip-v2.mp4", false)
	l.publish(successor)
	l.tx(func(q *sqlcgen.Queries) error {
		if err := q.ArchiveMediaNode(context.Background(), clip); err != nil {
			return err
		}
		return q.SetSupersededBy(context.Background(), sqlcgen.SetSupersededByParams{ID: clip, SupersededBy: sql.NullInt64{Int64: successor, Valid: true}})
	})

	facts, err := retire.LoadFactsFor(context.Background(), l.db.Reader, []int64{clip})
	require.NoError(t, err)
	_, ok := facts.Reason(retire.TriggerUsedInFinal, successor, retire.Evidence{})
	assert.True(t, ok)
}
