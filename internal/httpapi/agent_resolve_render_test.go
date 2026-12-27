package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/retire"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

const (
	filmFastHash = "ffeeddccbbaa9988"
	filmSize     = int64(1468006400)
	renderJobID  = "7b0f3c2e-5a11-4d8e-9c47-1f2a6b9d0e35"
	clipUUID     = "018f0000-0000-7000-8000-000000000101" // a.mov of resolveSnapshotServer
)

// addFilm inserts a node with the render's bytes; duration "" is unknown.
func addFilm(t *testing.T, database *db.DB, name, duration string) int64 {
	t.Helper()
	var id int64
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		ctx := context.Background()
		loc, err := q.UpsertStorageLocation(ctx, sqlcgen.UpsertStorageLocationParams{
			Name: "media", RootPath: "/storage/media", Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		hash := filmFastHash
		node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "018f0000-0000-7000-8000-000000000f01", StorageLocationID: loc.ID,
			FilePath: "/storage/media/" + name, FileName: name, FileExt: filepath.Ext(name)[1:],
			SizeBytes: filmSize, FastHash: &hash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil || duration == "" {
			id = node.ID
			return err
		}
		id = node.ID
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{NodeID: id, Source: "ffprobe", Key: "duration_seconds", Value: duration})
	}))
	return id
}

func render(paths ...string) map[string]any {
	return map[string]any{
		"jobId": renderJobID, "timelineId": "tl1", "fastHash": filmFastHash, "sizeBytes": filmSize,
		"renderedAtUnix": 1760616000, "durationSeconds": 93.4, "mediaFilePaths": paths,
	}
}

func renderBody(timeline string, renders ...map[string]any) map[string]any {
	body := resolveSnapshotBody(timeline, clipUUID, "D:\\a.mov", "a")
	body["renders"] = renders
	return body
}

func usedInEdges(t *testing.T, database *db.DB, film int64) []sqlcgen.MediaEdge {
	t.Helper()
	edges, err := database.Reader.ListEdgesByTarget(context.Background(), film)
	require.NoError(t, err)
	var out []sqlcgen.MediaEdge
	for _, e := range edges {
		if e.RelationshipType == "USED_IN" {
			out = append(out, e)
		}
	}
	return out
}

func isFilm(t *testing.T, database *db.DB, id int64) bool {
	t.Helper()
	final, err := database.Reader.IsFinal(context.Background(), id)
	require.NoError(t, err)
	return final
}

func setEdgeState(t *testing.T, raw *sql.DB, relationship, state string) {
	t.Helper()
	_, err := raw.Exec(`UPDATE media_edges SET review_state = ?, reviewed_at = 1 WHERE relationship_type = ?`, state, relationship)
	require.NoError(t, err)
}

func renderServer(t *testing.T) (*Server, *db.DB, *sql.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "resolve.db")
	srv, database, timeline, _ := resolveSnapshotServerAt(t, path)
	raw, err := sql.Open("sqlite3_branchdam_rw", path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = raw.Close() })
	return srv, database, raw, timeline
}

func TestResolveRenderLinksFilmToClips(t *testing.T) {
	t.Parallel()
	srv, database, _, timeline := renderServer(t)
	film := addFilm(t, database, "film.mov", "93.5")
	body := renderBody(timeline, render("D:\\a.mov", "D:\\unknown.mov"))

	out := postMatch(t, srv, body)
	assert.Equal(t, 1, out.FilmsLinked)
	assert.Equal(t, 1, out.UsedInCreated)
	assert.True(t, isFilm(t, database, film))
	edges := usedInEdges(t, database, film)
	require.Len(t, edges, 1)
	assert.Equal(t, "resolve_render", edges[0].Resolver)
	assert.Equal(t, "AUTO_ACCEPTED", edges[0].ReviewState)
	assert.InDelta(t, 1, edges[0].Confidence, 0)
	assert.Equal(t, int64(1), edges[0].Tier)
	assert.JSONEq(t, `{"jobId":"`+renderJobID+`","timelineId":"tl1","mediaFilePath":"D:\\a.mov"}`, edges[0].EvidenceJson)

	out = postMatch(t, srv, body)
	assert.Equal(t, 1, out.FilmsLinked)
	assert.Zero(t, out.UsedInCreated)
	assert.Len(t, usedInEdges(t, database, film), 1)
}

func TestResolveRenderLeavesOtherFilesAlone(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ file, duration string }{
		"shorter":          {"film.mov", "12"},
		"just too long":    {"film.mov", "93.7"},
		"unknown duration": {"film.mov", ""},
		"not a video":      {"film.jpg", "93.4"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv, database, _, timeline := renderServer(t)
			film := addFilm(t, database, tc.file, tc.duration)
			out := postMatch(t, srv, renderBody(timeline, render("D:\\a.mov")))
			assert.Zero(t, out.FilmsLinked)
			assert.Zero(t, out.UsedInCreated)
			assert.False(t, isFilm(t, database, film))
			assert.Empty(t, usedInEdges(t, database, film))
		})
	}
}

func TestResolveRenderLinksALaterFilmAndKeepsTheFirstPaths(t *testing.T) {
	t.Parallel()
	srv, database, _, timeline := renderServer(t)
	assert.Zero(t, postMatch(t, srv, renderBody(timeline, render("D:\\other.mov"))).FilmsLinked)
	// The same job again with other paths does not change the stored ones.
	postMatch(t, srv, renderBody(timeline, render("D:\\a.mov")))
	film := addFilm(t, database, "film.mov", "93.4")
	out := postMatch(t, srv, renderBody(timeline))
	assert.Equal(t, 1, out.FilmsLinked)
	assert.Zero(t, out.UsedInCreated)
	assert.Empty(t, usedInEdges(t, database, film))
}

func TestResolveRenderStoredJobLinksWithoutBeingListed(t *testing.T) {
	t.Parallel()
	srv, database, _, timeline := renderServer(t)
	postMatch(t, srv, renderBody(timeline, render("D:\\a.mov")))
	film := addFilm(t, database, "film.mov", "93.4")
	assert.Equal(t, 1, postMatch(t, srv, renderBody(timeline)).UsedInCreated)
	assert.Len(t, usedInEdges(t, database, film), 1)
}

func TestResolveRenderFollowsReview(t *testing.T) {
	t.Parallel()
	srv, database, raw, timeline := renderServer(t)
	film := addFilm(t, database, "film.mov", "93.4")
	body := renderBody(timeline, render("D:\\a.mov"))
	postMatch(t, srv, renderBody(timeline))
	setEdgeState(t, raw, "PROJECT_SIDECAR", "NEEDS_REVIEW")
	// The membership is unresolved, so the edge stays as the person left it.
	body["memberships"] = []map[string]any{{"timelineId": "tl1", "mediaFilePath": "D:\\a.mov"}}
	out := postMatch(t, srv, body)
	assert.Equal(t, 1, out.FilmsLinked)
	assert.Zero(t, out.UsedInCreated)

	setEdgeState(t, raw, "PROJECT_SIDECAR", "CONFIRMED")
	assert.Equal(t, 1, postMatch(t, srv, body).UsedInCreated)

	setEdgeState(t, raw, "PROJECT_SIDECAR", "REJECTED")
	postMatch(t, srv, body)
	assert.Empty(t, usedInEdges(t, database, film), "the unreviewed link is deactivated")

	setEdgeState(t, raw, "PROJECT_SIDECAR", "CONFIRMED")
	assert.Equal(t, 1, postMatch(t, srv, body).UsedInCreated)

	// A confirmed link survives the rejection; a rejected one is not made again.
	setEdgeState(t, raw, "USED_IN", "CONFIRMED")
	setEdgeState(t, raw, "PROJECT_SIDECAR", "REJECTED")
	postMatch(t, srv, body)
	assert.Len(t, usedInEdges(t, database, film), 1)
	setEdgeState(t, raw, "PROJECT_SIDECAR", "CONFIRMED")
	setEdgeState(t, raw, "USED_IN", "REJECTED")
	assert.Zero(t, postMatch(t, srv, body).UsedInCreated)
	edges := usedInEdges(t, database, film)
	require.Len(t, edges, 1)
	assert.Equal(t, "REJECTED", edges[0].ReviewState)
}

func TestResolveRenderDryRunWritesNothing(t *testing.T) {
	t.Parallel()
	srv, database, raw, timeline := renderServer(t)
	addFilm(t, database, "film.mov", "93.4")
	body := renderBody(timeline, render("D:\\a.mov"))
	body["dryRun"] = true
	before := dumpTables(t, raw)
	out := postMatch(t, srv, body)
	assert.Equal(t, 1, out.FilmsLinked)
	assert.Equal(t, 1, out.UsedInCreated)
	assert.Equal(t, before, dumpTables(t, raw))
}

func TestResolveRenderValidation(t *testing.T) {
	t.Parallel()
	srv, _, _, timeline := renderServer(t)
	for field, bad := range map[string]any{
		"jobId": "nope", "timelineId": "tl9", "fastHash": "12", "sizeBytes": 0,
		"renderedAtUnix": 0, "durationSeconds": 0, "mediaFilePaths": []string{""},
	} {
		r := render("D:\\a.mov")
		r[field] = bad
		rr := postResolveSnapshot(t, srv, renderBody(timeline, r))
		assert.Equal(t, http.StatusBadRequest, rr.Code, "%s: %s", field, rr.Body.String())
		delete(r, field)
		if field != "mediaFilePaths" {
			rr = postResolveSnapshot(t, srv, renderBody(timeline, r))
			assert.Equal(t, http.StatusBadRequest, rr.Code, "missing %s: %s", field, rr.Body.String())
		}
	}
	twice := postResolveSnapshot(t, srv, renderBody(timeline, render("x"), render("x")))
	assert.Equal(t, http.StatusBadRequest, twice.Code, twice.Body.String())
	paths := make([]string, maxResolveSnapshotMemberships+1)
	for i := range paths {
		paths[i] = "p"
	}
	large := postResolveSnapshot(t, srv, renderBody(timeline, render(paths...)))
	assert.Equal(t, http.StatusRequestEntityTooLarge, large.Code, large.Body.String())
}

func TestResolveRenderListsUsedClipForReview(t *testing.T) {
	t.Parallel()
	e := newRetireEnv(t, true)
	e.srv.agentKeyLookup = DefaultTestAgentKeyLookup(routeTestAgentKey)
	// usedClip supplies the verified film in an archive; a second published
	// clip is the one only the render links to it.
	_, final := e.usedClip()
	clip := e.node("second.mp4")
	var virtual int64
	var clipID string
	e.tx(func(q *sqlcgen.Queries) error {
		ctx := context.Background()
		loc, err := q.UpsertStorageLocation(ctx, sqlcgen.UpsertStorageLocationParams{
			Name: "resolve-virtual", RootPath: "/virtual/resolve", Tier: "PROJECTS", IsVirtual: 1,
		})
		if err != nil {
			return err
		}
		virtual = loc.ID
		node, err := q.GetMediaNodeByID(ctx, clip)
		if err != nil {
			return err
		}
		clipID = node.NodeUuid
		if _, err := q.ReservePublishedCopy(ctx, sqlcgen.ReservePublishedCopyParams{
			SourceNodeID: clip, Path: "/e/second.mp4", Method: "LINK", State: "PUBLISHED",
		}); err != nil {
			return err
		}
		film, err := q.GetMediaNodeByID(ctx, final)
		if err != nil {
			return err
		}
		if err := q.SetNodeIngestHashes(ctx, sqlcgen.SetNodeIngestHashesParams{
			ID: final, IngestFullHash: film.FullHash, IngestFastHash: ptr(filmFastHash),
			IngestSizeBytes: sql.NullInt64{Int64: filmSize, Valid: true},
		}); err != nil {
			return err
		}
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{NodeID: final, Source: "ffprobe", Key: "duration_seconds", Value: "93.4"})
	})
	require.NoError(t, e.srv.guard.ReloadLocations([]storage.Location{
		{ID: e.loc, Name: "scratch", RootPath: e.root, Tier: "TIER1_LOCAL_SCRATCH"},
		{ID: virtual, Name: "resolve-virtual", RootPath: "/virtual/resolve", Tier: "PROJECTS", IsVirtual: true},
	}))

	body := resolveSnapshotBody("018f0000-0000-7000-8000-000000000102", clipID, "D:\\second.mp4", "second")
	body["renders"] = []map[string]any{render("D:\\second.mp4")}
	rr := postResolveSnapshot(t, e.srv, body)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var out ResolveSnapshotResult
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out))
	require.Equal(t, 1, out.UsedInCreated)

	_, err := retire.Sync(context.Background(), e.srv.db, retire.Config{})
	require.NoError(t, err)
	var listed []int64
	for _, item := range e.list("?trigger=USED_IN_FINAL") {
		listed = append(listed, item.NodeID)
	}
	assert.Contains(t, listed, clip)
}

func TestResolveRenderRejectionOnAnyJobTimelineWins(t *testing.T) {
	t.Parallel()
	srv, database, raw, timeline := renderServer(t)
	film := addFilm(t, database, "film.mov", "93.4")
	postMatch(t, srv, renderBody(timeline, render("D:\\a.mov")))
	require.Len(t, usedInEdges(t, database, film), 1)

	// A second job of another timeline wrote the same film.
	second := render("D:\\a.mov")
	second["jobId"], second["timelineId"] = "7b0f3c2e-5a11-4d8e-9c47-1f2a6b9d0e36", "tl2"
	body := renderBody(timeline, second)
	other := "018f0000-0000-7000-8000-000000000103"
	body["timelines"] = append(body["timelines"].([]map[string]any), map[string]any{
		"timelineId": "tl2", "nodeUuid": other, "filePath": "/virtual/resolve/" + other,
		"displayName": "Resolve: Second", "evidenceJson": map[string]any{},
	})
	member := resolveSnapshotBody(other, clipUUID, "D:\\a.mov", "a")["memberships"].([]map[string]any)[0]
	member["timelineId"], member["evidenceJson"].(map[string]any)["timelineId"] = "tl2", "tl2"
	body["memberships"] = append(body["memberships"].([]map[string]any), member)
	postMatch(t, srv, body)

	_, err := raw.Exec(`UPDATE media_edges SET review_state = 'REJECTED', reviewed_at = 1
		WHERE relationship_type = 'PROJECT_SIDECAR'
		  AND target_node_id = (SELECT id FROM media_nodes WHERE node_uuid = ?)`, other)
	require.NoError(t, err)
	for range 2 {
		assert.Zero(t, postMatch(t, srv, body).UsedInCreated)
		assert.Empty(t, usedInEdges(t, database, film))
	}
}

func TestResolveRenderAddsNothingBesideAFinalExport(t *testing.T) {
	t.Parallel()
	srv, database, raw, timeline := renderServer(t)
	film := addFilm(t, database, "film.mov", "93.4")
	_, err := raw.Exec(`INSERT INTO media_edges (source_node_id, target_node_id, relationship_type, confidence,
		tier, resolver, evidence_json, review_state, reviewed_at)
		SELECT id, ?, 'FINAL_EXPORT', 1, 1, 'manual', '{}', 'CONFIRMED', 1 FROM media_nodes WHERE node_uuid = ?`, film, clipUUID)
	require.NoError(t, err)
	out := postMatch(t, srv, renderBody(timeline, render("D:\\a.mov")))
	assert.Equal(t, 1, out.FilmsLinked)
	assert.Zero(t, out.UsedInCreated)
	assert.Empty(t, usedInEdges(t, database, film))
}
