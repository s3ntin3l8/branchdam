package httpapi

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/retire"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// addVideo inserts a video in the media location of resolveSnapshotServer.
func addVideo(t *testing.T, database *db.DB, n int, name, camera string) sqlcgen.MediaNode {
	t.Helper()
	var node sqlcgen.MediaNode
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		ctx := context.Background()
		loc, err := q.UpsertStorageLocation(ctx, sqlcgen.UpsertStorageLocationParams{
			Name: "media", RootPath: "/storage/media", Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		node, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: fmt.Sprintf("018f0000-0000-7000-8000-000000000a%02d", n), StorageLocationID: loc.ID,
			FilePath: fmt.Sprintf("/storage/media/%d/%s", n, name), FileName: name, FileExt: filepath.Ext(name)[1:],
			CameraModel: sql.NullString{String: camera, Valid: camera != ""}, IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		return err
	}))
	return node
}

func namedBody(timeline, name string) map[string]any {
	body := renderBody(timeline)
	body["timelines"].([]map[string]any)[0]["displayName"] = "Resolve: " + name
	return body
}

func confirmEdgeRoute(t *testing.T, srv *Server, id int64, action string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/edges/%d/%s", id, action), nil)
	req.Header.Set("X-Authentik-Username", "reviewer")
	req.Header.Set("X-Authentik-Uid", "reviewer")
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
}

func TestResolveNameSuggestsThenLinksOnceAfterConfirmation(t *testing.T) {
	t.Parallel()
	srv, database, raw, timeline := renderServer(t)
	film := addVideo(t, database, 1, "summer trip.mov", "")
	body := namedBody(timeline, "Summer Trip")

	body["dryRun"] = true
	before := dumpTables(t, raw)
	assert.Equal(t, 1, postMatch(t, srv, body).FilmsSuggested)
	assert.Equal(t, before, dumpTables(t, raw))
	delete(body, "dryRun")

	out := postMatch(t, srv, body)
	assert.Equal(t, 1, out.FilmsSuggested)
	assert.Zero(t, out.UsedInCreated)
	assert.False(t, isFilm(t, database, film.ID))
	edges := usedInEdges(t, database, film.ID)
	require.Len(t, edges, 1)
	assert.Equal(t, "resolve_timeline_name", edges[0].Resolver)
	assert.Equal(t, "NEEDS_REVIEW", edges[0].ReviewState)
	assert.InDelta(t, 0.60, edges[0].Confidence, 1e-9)
	assert.Equal(t, int64(3), edges[0].Tier)
	assert.Contains(t, edges[0].EvidenceJson, `"matchedBy":"timeline_name"`)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/edges/audit", nil)
	req.Header.Set("X-Authentik-Username", "reviewer")
	req.Header.Set("X-Authentik-Uid", "reviewer")
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Contains(t, rr.Body.String(), "resolve_timeline_name")

	assert.Zero(t, postMatch(t, srv, body).FilmsSuggested)
	confirmEdgeRoute(t, srv, edges[0].ID, "confirm")
	out = postMatch(t, srv, body)
	assert.Equal(t, 1, out.UsedInCreated)
	assert.True(t, isFilm(t, database, film.ID))
	linked := usedInEdges(t, database, film.ID)
	require.Len(t, linked, 2)

	// A later edit of the timeline adds nothing to the film.
	other := addVideo(t, database, 2, "b.mov", "cam")
	body["memberships"] = resolveSnapshotBody(timeline, other.NodeUuid, "D:\\b.mov", "b")["memberships"]
	out = postMatch(t, srv, body)
	assert.Equal(t, 1, out.Created)
	assert.Zero(t, out.UsedInCreated)
	assert.Len(t, usedInEdges(t, database, film.ID), 2)

	// Adding the film to its own timeline does not fail the snapshot.
	body["memberships"] = resolveSnapshotBody(timeline, film.NodeUuid, "D:\\film.mov", "film")["memberships"]
	assert.Equal(t, 1, postMatch(t, srv, body).Unresolved)
}

func TestResolveNameRejectedChangesNothing(t *testing.T) {
	t.Parallel()
	srv, database, raw, timeline := renderServer(t)
	film := addVideo(t, database, 1, "Summer Trip00000000.mov", "")
	body := namedBody(timeline, "Summer Trip")
	require.Equal(t, 1, postMatch(t, srv, body).FilmsSuggested)
	confirmEdgeRoute(t, srv, usedInEdges(t, database, film.ID)[0].ID, "reject")
	postMatch(t, srv, body)
	before := dumpTables(t, raw)["media_edges"]
	out := postMatch(t, srv, body)
	assert.Zero(t, out.FilmsSuggested+out.UsedInCreated)
	assert.Equal(t, before, dumpTables(t, raw)["media_edges"])
	assert.False(t, isFilm(t, database, film.ID))
}

func TestResolveNameNoSuggestion(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		timeline string
		setup    func(t *testing.T, database *db.DB, raw *sql.DB, body map[string]any)
	}{
		"default name": {"Timeline 1", func(t *testing.T, database *db.DB, _ *sql.DB, _ map[string]any) {
			addVideo(t, database, 1, "Timeline 1.mov", "")
		}},
		"other name": {"Summer Trip", func(t *testing.T, database *db.DB, _ *sql.DB, _ map[string]any) {
			addVideo(t, database, 1, "Summer Trip 2.mov", "")
		}},
		"two videos": {"Summer Trip", func(t *testing.T, database *db.DB, _ *sql.DB, _ map[string]any) {
			addVideo(t, database, 1, "Summer Trip.mov", "")
			addVideo(t, database, 2, "Summer Trip.mp4", "")
		}},
		"two timelines": {"Summer Trip", func(t *testing.T, database *db.DB, _ *sql.DB, body map[string]any) {
			addVideo(t, database, 1, "Summer Trip.mov", "")
			other := "018f0000-0000-7000-8000-000000000103"
			body["timelines"] = append(body["timelines"].([]map[string]any), map[string]any{
				"timelineId": "tl2", "nodeUuid": other, "filePath": "/virtual/resolve/" + other,
				"displayName": "Resolve: summer trip", "evidenceJson": map[string]any{},
			})
		}},
		"camera model": {"Summer Trip", func(t *testing.T, database *db.DB, _ *sql.DB, _ map[string]any) {
			addVideo(t, database, 1, "Summer Trip.mov", "FC3582")
		}},
		"used as a clip": {"Summer Trip", func(t *testing.T, database *db.DB, _ *sql.DB, body map[string]any) {
			clip := addVideo(t, database, 1, "Summer Trip.mov", "")
			body["memberships"] = resolveSnapshotBody(clipUUID, clip.NodeUuid, "D:\\s.mov", "s")["memberships"]
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv, database, raw, timeline := renderServer(t)
			body := namedBody(timeline, tc.timeline)
			tc.setup(t, database, raw, body)
			assert.Zero(t, postMatch(t, srv, body).FilmsSuggested)
		})
	}
}

func TestResolveNameSkipsTimelineWithRenderedFilm(t *testing.T) {
	t.Parallel()
	srv, database, _, timeline := renderServer(t)
	addFilm(t, database, "film.mov", "93.4")
	addVideo(t, database, 1, "Summer Trip.mov", "")
	body := namedBody(timeline, "Summer Trip")
	body["renders"] = []map[string]any{render("D:\\a.mov")}
	out := postMatch(t, srv, body)
	assert.Equal(t, 1, out.FilmsLinked)
	assert.Zero(t, out.FilmsSuggested)
}

func TestResolveNameTimelineIsNotListedForReview(t *testing.T) {
	t.Parallel()
	e := newRetireEnv(t, true)
	e.srv.agentKeyLookup = DefaultTestAgentKeyLookup(routeTestAgentKey)
	_, final := e.usedClip()
	var virtual int64
	e.tx(func(q *sqlcgen.Queries) error {
		loc, err := q.UpsertStorageLocation(context.Background(), sqlcgen.UpsertStorageLocationParams{
			Name: "resolve-virtual", RootPath: "/virtual/resolve", Tier: "PROJECTS", IsVirtual: 1,
		})
		virtual = loc.ID
		return err
	})
	require.NoError(t, e.srv.guard.ReloadLocations([]storage.Location{
		{ID: e.loc, Name: "scratch", RootPath: e.root, Tier: "TIER1_LOCAL_SCRATCH"},
		{ID: virtual, Name: "resolve-virtual", RootPath: "/virtual/resolve", Tier: "PROJECTS", IsVirtual: true},
	}))
	timeline := "018f0000-0000-7000-8000-000000000102"
	body := resolveSnapshotBody(timeline, clipUUID, "D:\\a.mov", "a")
	body["memberships"] = []map[string]any{}
	rr := postResolveSnapshot(t, e.srv, body)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	// The timeline linked to a verified film, as a confirmed suggestion is.
	var node int64
	e.tx(func(q *sqlcgen.Queries) error {
		ctx := context.Background()
		tl, err := q.GetMediaNodeByUUID(ctx, timeline)
		if err != nil {
			return err
		}
		node = tl.ID
		// The list takes only published files. A timeline never is one; this
		// shows that its link alone does not make it a used clip.
		if _, err := q.ReservePublishedCopy(ctx, sqlcgen.ReservePublishedCopyParams{
			SourceNodeID: node, Path: "/e/timeline", Method: "LINK", State: "PUBLISHED",
		}); err != nil {
			return err
		}
		_, err = q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: node, TargetNodeID: final, RelationshipType: "USED_IN", Confidence: 0.6, Tier: 3,
			Resolver: "resolve_timeline_name", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	})

	_, err := retire.Sync(context.Background(), e.srv.db, retire.Config{})
	require.NoError(t, err)
	for _, item := range e.list("") {
		assert.NotEqual(t, node, item.NodeID)
	}
}

// addUsedIn links a clip to a film, as a manifest does.
func addUsedIn(t *testing.T, database *db.DB, clip, film int64) {
	t.Helper()
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		_, err := q.CreateMediaEdge(context.Background(), sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: clip, TargetNodeID: film, RelationshipType: "USED_IN", Confidence: 1, Tier: 1,
			Resolver: "render_manifest", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	}))
}

func TestResolveNameLeavesLinkedFilmsAlone(t *testing.T) {
	t.Parallel()
	srv, database, _, timeline := renderServer(t)
	film := addVideo(t, database, 1, "Summer Trip.mov", "")
	clip := addVideo(t, database, 2, "old.mov", "cam")
	addUsedIn(t, database, clip.ID, film.ID)
	assert.Zero(t, postMatch(t, srv, namedBody(timeline, "Summer Trip")).FilmsSuggested)

	// Clips that arrive after the suggestion stop the confirmation adding more.
	other := addVideo(t, database, 3, "Winter.mov", "")
	body := namedBody(timeline, "Winter")
	require.Equal(t, 1, postMatch(t, srv, body).FilmsSuggested)
	addUsedIn(t, database, clip.ID, other.ID)
	confirmEdgeRoute(t, srv, usedInEdges(t, database, other.ID)[0].ID, "confirm")
	assert.Zero(t, postMatch(t, srv, body).UsedInCreated)
	assert.True(t, isFilm(t, database, other.ID))
	assert.Len(t, usedInEdges(t, database, other.ID), 2)
}

func TestResolveNameSuggestsTheNewVersionOfAReplacedFile(t *testing.T) {
	t.Parallel()
	srv, database, raw, timeline := renderServer(t)
	old := addVideo(t, database, 1, "Summer Trip.mov", "")
	body := namedBody(timeline, "Summer Trip")
	require.Equal(t, 1, postMatch(t, srv, body).FilmsSuggested)
	next := addVideo(t, database, 2, "Summer Trip.mov", "")
	_, err := raw.Exec(`UPDATE media_nodes SET superseded_by = ?, lifecycle_state = 'ARCHIVED' WHERE id = ?`, next.ID, old.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, postMatch(t, srv, body).FilmsSuggested)
	assert.Len(t, usedInEdges(t, database, next.ID), 1)
}

func TestResolveNameKeepsOtherCycleConflicts(t *testing.T) {
	t.Parallel()
	srv, database, raw, timeline := renderServer(t)
	film := addVideo(t, database, 1, "Summer Trip.mov", "")
	body := namedBody(timeline, "Summer Trip")
	require.Equal(t, 1, postMatch(t, srv, body).FilmsSuggested)
	unrelated := addVideo(t, database, 2, "unrelated.mov", "cam")
	_, err := raw.Exec(`INSERT INTO media_edges (source_node_id, target_node_id, relationship_type, confidence,
		tier, resolver, evidence_json, review_state)
		SELECT id, ?, 'DERIVED_FROM', 1, 1, 'manual', '{}', 'AUTO_ACCEPTED' FROM media_nodes WHERE node_uuid = ?`,
		unrelated.ID, timeline)
	require.NoError(t, err)
	body["memberships"] = resolveSnapshotBody(timeline, unrelated.NodeUuid, "D:\\u.mov", "u")["memberships"]
	rr := postResolveSnapshot(t, srv, body)
	assert.Equal(t, http.StatusConflict, rr.Code, rr.Body.String())
	assert.Len(t, usedInEdges(t, database, film.ID), 1)
}
