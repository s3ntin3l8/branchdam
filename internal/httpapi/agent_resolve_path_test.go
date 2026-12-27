package httpapi

import (
	"context"
	"database/sql"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

const winClip = `F:\Video\DJI_001\DJI_0001_D.MP4`

// addFile inserts a media node at path; n makes its UUID unique.
func addFile(t *testing.T, database *db.DB, n int, path, name, state string) sqlcgen.MediaNode {
	t.Helper()
	var node sqlcgen.MediaNode
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		loc, err := q.UpsertStorageLocation(context.Background(), sqlcgen.UpsertStorageLocationParams{
			Name: "media", RootPath: "/storage/media", Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		node, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid: "018f0000-0000-7000-8000-000000000a0" + string(rune('0'+n)), StorageLocationID: loc.ID,
			FilePath: path, FileName: name, FileExt: "mp4",
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: state,
		})
		return err
	}))
	return node
}

func pathMember(path string) map[string]any {
	return map[string]any{"timelineId": "tl1", "mediaFilePath": path}
}

func rejectEdge(t *testing.T, database *db.DB, id int64) {
	t.Helper()
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		_, err := q.RejectMediaEdge(context.Background(), sqlcgen.RejectMediaEdgeParams{ID: id, ReviewedBy: sql.NullString{String: "human", Valid: true}})
		return err
	}))
}

func TestResolveSnapshotNameMatchNeedsReview(t *testing.T) {
	t.Parallel()
	srv, database, timeline, _ := resolveSnapshotServer(t)
	clip := addFile(t, database, 1, "/storage/media/2025/10/DJI_0001_D.MP4", "DJI_0001_D.MP4", "ACTIVE")
	body := matchBody(timeline, pathMember(winClip))

	rr := postResolveSnapshot(t, srv, body)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.NotContains(t, rr.Body.String(), clip.NodeUuid)
	edges := timelineEdges(t, database, timeline)
	require.Len(t, edges, 1)
	assert.Equal(t, clip.ID, edges[0].SourceNodeID)
	assert.Equal(t, "NEEDS_REVIEW", edges[0].ReviewState)
	assert.InDelta(t, 0.70, edges[0].Confidence, 1e-9)
	assert.JSONEq(t, `{"matchedBy":"file_name","mediaFilePath":"F:\\Video\\DJI_001\\DJI_0001_D.MP4","timelineId":"tl1"}`, edges[0].EvidenceJson)

	audit := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/edges/audit", nil)
	require.Equal(t, http.StatusOK, audit.Code, audit.Body.String())
	assert.Contains(t, audit.Body.String(), `"resolve_project_db"`)

	assert.Equal(t, ResolveSnapshotResult{Unchanged: 1, MatchedByName: 1}, postMatch(t, srv, body))

	// The name turns ambiguous: the edge stays.
	addFile(t, database, 2, "/storage/media/2026/01/DJI_0001_D.MP4", "DJI_0001_D.MP4", "ACTIVE")
	assert.Equal(t, ResolveSnapshotResult{Unresolved: 1}, postMatch(t, srv, body))
	assert.Equal(t, int64(1), timelineEdges(t, database, timeline)[0].IsActive)
}

func TestResolveSnapshotNameMatchCandidates(t *testing.T) {
	t.Parallel()
	const name = "DJI_0001_D.MP4"
	cases := map[string]struct {
		states []string
		member map[string]any
		want   ResolveSnapshotResult
	}{
		"two live originals":        {[]string{"ACTIVE", "ACTIVE"}, pathMember(winClip), ResolveSnapshotResult{Unresolved: 1}},
		"missing is not live":       {[]string{"ACTIVE", "MISSING"}, pathMember(winClip), ResolveSnapshotResult{Created: 1, MatchedByName: 1}},
		"only missing":              {[]string{"MISSING"}, pathMember(winClip), ResolveSnapshotResult{Unresolved: 1}},
		"trashed":                   {[]string{"TRASHED"}, pathMember(winClip), ResolveSnapshotResult{Unresolved: 1}},
		"fast hash matches nothing": {[]string{"ACTIVE"}, unidentifiedMember(winClip), ResolveSnapshotResult{Unresolved: 1}},
		"other extension":           {[]string{"ACTIVE"}, pathMember(`F:\DJI_0001_D.MOV`), ResolveSnapshotResult{Unresolved: 1}},
	}
	for label, tc := range cases {
		t.Run(label, func(t *testing.T) {
			t.Parallel()
			srv, database, timeline, _ := resolveSnapshotServer(t)
			for i, state := range tc.states {
				addFile(t, database, i+1, "/storage/media/"+string(rune('a'+i))+"/"+name, name, state)
			}
			assert.Equal(t, tc.want, postMatch(t, srv, matchBody(timeline, tc.member)))
			assert.Len(t, timelineEdges(t, database, timeline), tc.want.Created)
		})
	}
}

func TestResolveSnapshotNameMatchSkipsVirtualNode(t *testing.T) {
	t.Parallel()
	srv, database, timeline, _ := resolveSnapshotServer(t)
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		loc, err := q.UpsertStorageLocation(context.Background(), sqlcgen.UpsertStorageLocationParams{
			Name: "resolve-virtual", RootPath: "/virtual/resolve", Tier: "PROJECTS", IsVirtual: 1,
		})
		if err != nil {
			return err
		}
		_, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid: "018f0000-0000-7000-8000-000000000b01", StorageLocationID: loc.ID,
			FilePath: "/virtual/resolve/other/x", FileName: "Edit.MP4", FileExt: "",
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		return err
	}))
	for _, path := range []string{`F:\Edit.MP4`, "/virtual/resolve/other/x"} {
		assert.Equal(t, ResolveSnapshotResult{Unresolved: 1}, postMatch(t, srv, matchBody(timeline, pathMember(path))), path)
	}
}

func TestResolveSnapshotNameMatchPrefersOriginalOverPublishedCopy(t *testing.T) {
	t.Parallel()
	srv, database, timeline, _ := resolveSnapshotServer(t)
	original := addFile(t, database, 1, "/storage/media/a/DJI_0001_D.MP4", "DJI_0001_D.MP4", "ACTIVE")
	published := addFile(t, database, 2, "/storage/media/b/DJI_0001_D.MP4", "DJI_0001_D.MP4", "ACTIVE")
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		row, err := q.ReservePublishedCopy(context.Background(), sqlcgen.ReservePublishedCopyParams{
			SourceNodeID: original.ID, Path: published.FilePath, Method: "COPY", State: "PENDING",
		})
		if err != nil {
			return err
		}
		return q.SetPublishedCopyPublished(context.Background(), sqlcgen.SetPublishedCopyPublishedParams{
			ID: row.ID, Method: "COPY", CopyNodeID: sql.NullInt64{Int64: published.ID, Valid: true},
		})
	}))
	assert.Equal(t, 1, postMatch(t, srv, matchBody(timeline, pathMember(winClip))).Created)
	edges := timelineEdges(t, database, timeline)
	require.Len(t, edges, 1)
	assert.Equal(t, original.ID, edges[0].SourceNodeID)
}

func TestResolveSnapshotRejectedNameMatchStaysRejected(t *testing.T) {
	t.Parallel()
	srv, database, timeline, _ := resolveSnapshotServer(t)
	clip := addFile(t, database, 1, "/storage/media/a/DJI_0001_D.MP4", "DJI_0001_D.MP4", "ACTIVE")
	body := matchBody(timeline, pathMember(winClip))
	postMatch(t, srv, body)
	rejectEdge(t, database, timelineEdges(t, database, timeline)[0].ID)

	identified := resolveSnapshotBody(timeline, clip.NodeUuid, winClip, "x")
	for _, next := range []map[string]any{body, identified} {
		out := postMatch(t, srv, next)
		assert.Zero(t, out.Created+out.Refreshed)
		edges := timelineEdges(t, database, timeline)
		require.Len(t, edges, 1)
		assert.Equal(t, "REJECTED", edges[0].ReviewState)
		assert.InDelta(t, 0.70, edges[0].Confidence, 1e-9)
	}
}

func TestResolveSnapshotStrongerMatchAcceptsNameMatch(t *testing.T) {
	t.Parallel()
	srv, database, timeline, _ := resolveSnapshotServer(t)
	clip := addFile(t, database, 1, "/storage/media/a/DJI_0001_D.MP4", "DJI_0001_D.MP4", "ACTIVE")
	body := matchBody(timeline, pathMember(winClip))
	postMatch(t, srv, body)

	out := postMatch(t, srv, resolveSnapshotBody(timeline, clip.NodeUuid, winClip, "x"))
	assert.Equal(t, 1, out.Refreshed)
	edges := timelineEdges(t, database, timeline)
	require.Len(t, edges, 1)
	assert.Equal(t, "AUTO_ACCEPTED", edges[0].ReviewState)
	assert.InDelta(t, 1, edges[0].Confidence, 1e-9)

	// The weaker match again takes nothing back.
	assert.Equal(t, 1, postMatch(t, srv, body).Unchanged)
	after := timelineEdges(t, database, timeline)[0]
	assert.Equal(t, "AUTO_ACCEPTED", after.ReviewState)
	assert.InDelta(t, 1, after.Confidence, 1e-9)
}

func TestResolveSnapshotFastHashAcceptsNameMatch(t *testing.T) {
	t.Parallel()
	srv, database, timeline, _ := resolveSnapshotServer(t)
	clip := addClip(t, database, clipNode{name: "clip.mov", size: clipSize})
	postMatch(t, srv, matchBody(timeline, pathMember(`F:\clip.mov`)))
	require.Equal(t, "NEEDS_REVIEW", timelineEdges(t, database, timeline)[0].ReviewState)

	out := postMatch(t, srv, matchBody(timeline, unidentifiedMember(`F:\clip.mov`)))
	assert.Equal(t, ResolveSnapshotResult{Refreshed: 1, MatchedByFastHash: 1}, out)
	edges := timelineEdges(t, database, timeline)
	require.Len(t, edges, 1)
	assert.Equal(t, clip.ID, edges[0].SourceNodeID)
	assert.Equal(t, "AUTO_ACCEPTED", edges[0].ReviewState)
	assert.InDelta(t, 0.95, edges[0].Confidence, 1e-9)
}

func TestResolveSnapshotPathMatchIsAccepted(t *testing.T) {
	t.Parallel()
	srv, database, timeline, _ := resolveSnapshotServer(t)
	clip := addFile(t, database, 1, "/storage/media/a/DJI_0001_D.MP4", "DJI_0001_D.MP4", "ACTIVE")
	// A second file of the name: only the rewritten path can tell them apart.
	addFile(t, database, 2, "/storage/media/b/DJI_0001_D.MP4", "DJI_0001_D.MP4", "ACTIVE")
	srv.cfgProvider = staticConfigProvider{cfg: &config.Config{PathRewrites: []config.PathRewrite{{From: `F:\Video`, To: "/storage/media/a"}}}}

	out := postMatch(t, srv, matchBody(timeline, pathMember(`F:\Video\DJI_0001_D.MP4`)))
	assert.Equal(t, ResolveSnapshotResult{Created: 1, MatchedByPath: 1}, out)
	edges := timelineEdges(t, database, timeline)
	require.Len(t, edges, 1)
	assert.Equal(t, clip.ID, edges[0].SourceNodeID)
	assert.Equal(t, "AUTO_ACCEPTED", edges[0].ReviewState)
	assert.InDelta(t, 0.95, edges[0].Confidence, 1e-9)
	assert.Contains(t, edges[0].EvidenceJson, `"matchedBy":"path"`)
}

func TestResolveSnapshotNameMatchDryRun(t *testing.T) {
	t.Parallel()
	srv, database, timeline, _ := resolveSnapshotServer(t)
	addFile(t, database, 1, "/storage/media/a/DJI_0001_D.MP4", "DJI_0001_D.MP4", "ACTIVE")
	body := matchBody(timeline, pathMember(winClip))
	body["dryRun"] = true
	assert.Equal(t, ResolveSnapshotResult{Created: 1, MatchedByName: 1}, postMatch(t, srv, body))
	_, err := database.Reader.GetMediaNodeByUUID(context.Background(), timeline)
	assert.ErrorIs(t, err, sql.ErrNoRows)
}

func TestResolveSnapshotNameDoesNotReviveAcceptedEdge(t *testing.T) {
	t.Parallel()
	srv, database, timeline, _ := resolveSnapshotServer(t)
	clip := addFile(t, database, 1, "/storage/media/a/DJI_0001_D.MP4", "DJI_0001_D.MP4", "ACTIVE")
	postMatch(t, srv, resolveSnapshotBody(timeline, clip.NodeUuid, `E:\old\DJI_0001_D.MP4`, "x"))
	require.Equal(t, 1, postMatch(t, srv, matchBody(timeline)).Removed)

	out := postMatch(t, srv, matchBody(timeline, pathMember(winClip)))
	assert.Equal(t, ResolveSnapshotResult{Refreshed: 1, MatchedByName: 1}, out)
	edges := timelineEdges(t, database, timeline)
	require.Len(t, edges, 1)
	assert.Equal(t, int64(1), edges[0].IsActive)
	assert.Equal(t, "NEEDS_REVIEW", edges[0].ReviewState)
	assert.InDelta(t, 0.70, edges[0].Confidence, 1e-9)
	assert.Contains(t, edges[0].EvidenceJson, `"matchedBy":"file_name"`)
	assert.NotContains(t, edges[0].EvidenceJson, "old")
	assert.Equal(t, 1, postMatch(t, srv, matchBody(timeline, pathMember(winClip))).Unchanged)
}

func TestResolveSnapshotResetReviewStaysInQueue(t *testing.T) {
	t.Parallel()
	srv, database, timeline, source := resolveSnapshotServer(t)
	body := resolveSnapshotBody(timeline, source, `D:\a.mov`, "x")
	postMatch(t, srv, body)
	id := timelineEdges(t, database, timeline)[0].ID
	rejectEdge(t, database, id)
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		_, err := q.ResetMediaEdgeReview(context.Background(), id)
		return err
	}))
	postMatch(t, srv, body)
	assert.Equal(t, "NEEDS_REVIEW", timelineEdges(t, database, timeline)[0].ReviewState)
}
