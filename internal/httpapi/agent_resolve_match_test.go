package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

const (
	clipFastHash = "00112233aabbccdd"
	clipSize     = int64(734003200)
)

type clipNode struct {
	name  string
	size  int64 // stored size; 0 is unknown
	state string
}

// addClip inserts a media node with the clip's fast hash and returns it.
func addClip(t *testing.T, database *db.DB, n clipNode) sqlcgen.MediaNode {
	t.Helper()
	var node sqlcgen.MediaNode
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		loc, err := q.UpsertStorageLocation(context.Background(), sqlcgen.UpsertStorageLocationParams{
			Name: "media", RootPath: "/storage/media", Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		if n.state == "" {
			n.state = "ACTIVE"
		}
		hash := clipFastHash
		node, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid: fmt.Sprintf("018f0000-0000-7000-8000-%012x", n.name[:2]), StorageLocationID: loc.ID,
			FilePath: "/storage/media/" + n.name, FileName: n.name, FileExt: "mov",
			SizeBytes: n.size, FastHash: &hash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: n.state,
		})
		return err
	}))
	return node
}

func unidentifiedMember(path string) map[string]any {
	return map[string]any{"timelineId": "tl1", "mediaFilePath": path, "fastHash": strings.ToUpper(clipFastHash), "sizeBytes": clipSize}
}

func matchBody(timelineUUID string, members ...map[string]any) map[string]any {
	body := resolveSnapshotBody(timelineUUID, "", "unused", "")
	body["memberships"] = append([]map[string]any{}, members...)
	return body
}

func postMatch(t *testing.T, srv *Server, body map[string]any) ResolveSnapshotResult {
	t.Helper()
	rr := postResolveSnapshot(t, srv, body)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var out ResolveSnapshotResult
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out))
	return out
}

func timelineEdges(t *testing.T, database *db.DB, timelineUUID string) []sqlcgen.ListResolveEdgesForTimelineRow {
	t.Helper()
	node, err := database.Reader.GetMediaNodeByUUID(context.Background(), timelineUUID)
	require.NoError(t, err)
	edges, err := database.Reader.ListResolveEdgesForTimeline(context.Background(), node.ID)
	require.NoError(t, err)
	return edges
}

func TestResolveSnapshotMatchesByFastHash(t *testing.T) {
	t.Parallel()
	srv, database, timeline, _ := resolveSnapshotServer(t)
	clip := addClip(t, database, clipNode{name: "clip.mov", size: clipSize})
	body := matchBody(timeline, unidentifiedMember("D:\\clip.mov"))

	rr := postResolveSnapshot(t, srv, body)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Contains(t, rr.Body.String(), `"created":1`)
	assert.Contains(t, rr.Body.String(), `"matchedByFastHash":1`)
	assert.Contains(t, rr.Body.String(), `"unresolved":0`)
	assert.NotContains(t, rr.Body.String(), clip.NodeUuid)
	assert.NotContains(t, rr.Body.String(), "clip.mov")

	edges := timelineEdges(t, database, timeline)
	require.Len(t, edges, 1)
	assert.Equal(t, clip.ID, edges[0].SourceNodeID)
	assert.Equal(t, "resolve_project_db", edges[0].Resolver)
	assert.Equal(t, "AUTO_ACCEPTED", edges[0].ReviewState)
	assert.InDelta(t, 0.95, edges[0].Confidence, 1e-9)
	assert.JSONEq(t, `{"matchedBy":"fast_hash","mediaFilePath":"D:\\clip.mov","timelineId":"tl1"}`, edges[0].EvidenceJson)

	again := postMatch(t, srv, body)
	assert.Equal(t, 1, again.Unchanged)
	assert.Zero(t, again.Created+again.Refreshed+again.Removed)
}

func TestResolveSnapshotFastHashNoMatch(t *testing.T) {
	t.Parallel()
	cases := map[string][]clipNode{
		"wrong size":    {{name: "a1.mov", size: clipSize + 1}},
		"unknown size":  {{name: "b1.mov"}},
		"trashed":       {{name: "c1.mov", size: clipSize, state: "TRASHED"}},
		"two originals": {{name: "d1.mov", size: clipSize}, {name: "e1.mov", size: clipSize}},
	}
	for name, nodes := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv, database, timeline, _ := resolveSnapshotServer(t)
			for _, n := range nodes {
				addClip(t, database, n)
			}
			out := postMatch(t, srv, matchBody(timeline, unidentifiedMember("D:\\clip.mov")))
			assert.Equal(t, ResolveSnapshotResult{Unresolved: 1}, out)
			assert.Empty(t, timelineEdges(t, database, timeline))
		})
	}
}

func TestResolveSnapshotFastHashMatchesIngestHash(t *testing.T) {
	t.Parallel()
	srv, database, timeline, _ := resolveSnapshotServer(t)
	clip := addClip(t, database, clipNode{name: "clip.mov", size: clipSize})
	rewritten := "ffffffffffffffff"
	full := strings.Repeat("ab", 32)
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		if err := q.UpdateMediaNodeFullHash(context.Background(), sqlcgen.UpdateMediaNodeFullHashParams{ID: clip.ID, FullHash: &full}); err != nil {
			return err
		}
		return q.RefreshMediaNodeAfterInPlaceWrite(context.Background(), sqlcgen.RefreshMediaNodeAfterInPlaceWriteParams{
			ID: clip.ID, SizeBytes: clipSize + 10, FastHash: &rewritten,
		})
	}))
	out := postMatch(t, srv, matchBody(timeline, unidentifiedMember("D:\\clip.mov")))
	assert.Equal(t, 1, out.Created)
}

func TestResolveSnapshotFastHashPrefersOriginalOverPublishedCopy(t *testing.T) {
	t.Parallel()
	srv, database, timeline, _ := resolveSnapshotServer(t)
	original := addClip(t, database, clipNode{name: "a1.mov", size: clipSize})
	published := addClip(t, database, clipNode{name: "b1.mov", size: clipSize})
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
	out := postMatch(t, srv, matchBody(timeline, unidentifiedMember("D:\\clip.mov")))
	assert.Equal(t, 1, out.Created)
	edges := timelineEdges(t, database, timeline)
	require.Len(t, edges, 1)
	assert.Equal(t, original.ID, edges[0].SourceNodeID)
}

func TestResolveSnapshotFastHashTwoPathsOneEdge(t *testing.T) {
	t.Parallel()
	srv, database, timeline, _ := resolveSnapshotServer(t)
	addClip(t, database, clipNode{name: "clip.mov", size: clipSize})
	body := matchBody(timeline, unidentifiedMember("D:\\b.mov"), unidentifiedMember("D:\\a.mov"))
	out := postMatch(t, srv, body)
	assert.Equal(t, ResolveSnapshotResult{Created: 1, MatchedByFastHash: 2}, out)
	edges := timelineEdges(t, database, timeline)
	require.Len(t, edges, 1)
	assert.JSONEq(t, `{"matchedBy":"fast_hash","mediaFilePath":"D:\\a.mov","mediaFilePaths":["D:\\a.mov","D:\\b.mov"],"timelineId":"tl1"}`, edges[0].EvidenceJson)
	assert.Equal(t, 1, postMatch(t, srv, body).Unchanged)

	// Matching fewer of the paths later keeps the edge, whichever one is lost.
	lost := map[string]any{"timelineId": "tl1", "mediaFilePath": "D:\\a.mov"}
	postMatch(t, srv, matchBody(timeline, lost, unidentifiedMember("D:\\b.mov")))
	out = postMatch(t, srv, matchBody(timeline, lost))
	assert.Zero(t, out.Removed)
	assert.Equal(t, int64(1), timelineEdges(t, database, timeline)[0].IsActive)
}

func TestResolveSnapshotFastHashBesideDeviceIdentifiedSource(t *testing.T) {
	t.Parallel()
	srv, database, timeline, _ := resolveSnapshotServer(t)
	clip := addClip(t, database, clipNode{name: "clip.mov", size: clipSize})
	identified := resolveSnapshotBody(timeline, clip.NodeUuid, "D:\\a.mov", "x")["memberships"].([]map[string]any)[0]
	out := postMatch(t, srv, matchBody(timeline, identified, unidentifiedMember("D:\\b.mov")))
	assert.Equal(t, ResolveSnapshotResult{Created: 1, MatchedByFastHash: 1}, out)
	edges := timelineEdges(t, database, timeline)
	require.Len(t, edges, 1)
	assert.InDelta(t, 1, edges[0].Confidence, 1e-9)

	// The identified path leaves the timeline and the other one cannot be
	// read this pass: the edge stays.
	lost := map[string]any{"timelineId": "tl1", "mediaFilePath": "D:\\b.mov"}
	for range 2 {
		out = postMatch(t, srv, matchBody(timeline, identified, lost))
		assert.Zero(t, out.Removed)
	}
	out = postMatch(t, srv, matchBody(timeline, lost))
	assert.Zero(t, out.Removed)
	assert.Equal(t, int64(1), timelineEdges(t, database, timeline)[0].IsActive)
}

func TestResolveSnapshotFastHashConfidenceOnlyRises(t *testing.T) {
	t.Parallel()
	srv, database, timeline, _ := resolveSnapshotServer(t)
	clip := addClip(t, database, clipNode{name: "clip.mov", size: clipSize})
	identified := resolveSnapshotBody(timeline, clip.NodeUuid, "D:\\a.mov", "x")["memberships"].([]map[string]any)[0]
	matched := matchBody(timeline, unidentifiedMember("D:\\a.mov"))

	postMatch(t, srv, matched)
	assert.Equal(t, 1, postMatch(t, srv, matchBody(timeline, identified)).Refreshed)
	assert.InDelta(t, 1, timelineEdges(t, database, timeline)[0].Confidence, 1e-9)
	before := timelineEdges(t, database, timeline)[0]
	assert.Equal(t, 1, postMatch(t, srv, matched).Unchanged)
	after := timelineEdges(t, database, timeline)[0]
	assert.InDelta(t, 1, after.Confidence, 1e-9)
	assert.Equal(t, before.EvidenceJson, after.EvidenceJson, "a weaker match rewrote the evidence")
}

func TestResolveSnapshotFastHashDoesNotReplaceStrongerEdge(t *testing.T) {
	t.Parallel()
	srv, database, timeline, source := resolveSnapshotServer(t)
	postMatch(t, srv, resolveSnapshotBody(timeline, source, "D:\\a.mov", "x"))
	// Another node matches the same path by fast hash.
	addClip(t, database, clipNode{name: "other.mov", size: clipSize})
	out := postMatch(t, srv, matchBody(timeline, unidentifiedMember("D:\\a.mov")))
	assert.Zero(t, out.Removed)
	for _, edge := range timelineEdges(t, database, timeline) {
		assert.Equal(t, int64(1), edge.IsActive)
	}
}

func TestResolveSnapshotFastHashLeavesManualEdge(t *testing.T) {
	t.Parallel()
	srv, database, timeline, _ := resolveSnapshotServer(t)
	clip := addClip(t, database, clipNode{name: "clip.mov", size: clipSize})
	postMatch(t, srv, matchBody(timeline))
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		target, err := q.GetMediaNodeByUUID(context.Background(), timeline)
		if err != nil {
			return err
		}
		_, err = q.CreateManualMediaEdge(context.Background(), sqlcgen.CreateManualMediaEdgeParams{
			SourceNodeID: clip.ID, TargetNodeID: target.ID, RelationshipType: "PROJECT_SIDECAR",
			ReviewedBy: sql.NullString{String: "human", Valid: true},
		})
		return err
	}))
	out := postMatch(t, srv, matchBody(timeline, unidentifiedMember("D:\\clip.mov")))
	assert.Equal(t, ResolveSnapshotResult{Unchanged: 1, MatchedByFastHash: 1}, out)
	edges := timelineEdges(t, database, timeline)
	require.Len(t, edges, 1)
	assert.Equal(t, "manual", edges[0].Resolver)
}

func TestResolveSnapshotFastHashKeepsRejectedEdge(t *testing.T) {
	t.Parallel()
	srv, database, timeline, _ := resolveSnapshotServer(t)
	addClip(t, database, clipNode{name: "clip.mov", size: clipSize})
	body := matchBody(timeline, unidentifiedMember("D:\\clip.mov"))
	postMatch(t, srv, body)
	edgeID := timelineEdges(t, database, timeline)[0].ID
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		_, err := q.RejectMediaEdge(context.Background(), sqlcgen.RejectMediaEdgeParams{ID: edgeID, ReviewedBy: sql.NullString{String: "human", Valid: true}})
		return err
	}))
	out := postMatch(t, srv, body)
	assert.Zero(t, out.Created+out.Refreshed)
	edges := timelineEdges(t, database, timeline)
	require.Len(t, edges, 1)
	assert.Equal(t, "REJECTED", edges[0].ReviewState)
}

func TestResolveSnapshotDryRunWritesNothing(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "resolve.db")
	srv, database, timeline, _ := resolveSnapshotServerAt(t, path)
	addClip(t, database, clipNode{name: "clip.mov", size: clipSize})
	raw, err := sql.Open("sqlite3_branchdam_ro", path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = raw.Close() })

	// The timeline is new, so the dry run also rolls back its node, origin
	// and dirty mark.
	_, err = database.Reader.GetMediaNodeByUUID(context.Background(), timeline)
	require.ErrorIs(t, err, sql.ErrNoRows)

	body := matchBody(timeline, unidentifiedMember("D:\\clip.mov"))
	body["dryRun"] = true
	before := dumpTables(t, raw)
	out := postMatch(t, srv, body)
	assert.Equal(t, ResolveSnapshotResult{Created: 1, MatchedByFastHash: 1}, out)
	assert.Equal(t, before, dumpTables(t, raw))
}

// dumpTables renders every row of every table.
func dumpTables(t *testing.T, raw *sql.DB) map[string][]string {
	t.Helper()
	column := func(query string) []string {
		rows, err := raw.Query(query)
		require.NoError(t, err)
		defer func() { _ = rows.Close() }()
		cols, err := rows.Columns()
		require.NoError(t, err)
		var out []string
		for rows.Next() {
			values := make([]any, len(cols))
			pointers := make([]any, len(cols))
			for i := range values {
				pointers[i] = &values[i]
			}
			require.NoError(t, rows.Scan(pointers...))
			if len(cols) == 1 {
				out = append(out, fmt.Sprintf("%s", values[0]))
				continue
			}
			out = append(out, fmt.Sprint(values...))
		}
		require.NoError(t, rows.Err())
		return out
	}
	dump := map[string][]string{}
	for _, table := range column(`SELECT name FROM sqlite_master WHERE type = 'table' AND sql NOT LIKE 'CREATE VIRTUAL%'`) {
		rows := column(`SELECT * FROM "` + table + `"`)
		slices.Sort(rows)
		dump[table] = rows
	}
	return dump
}

func TestResolveSnapshotFastHashValidation(t *testing.T) {
	t.Parallel()
	srv, _, timeline, _ := resolveSnapshotServer(t)
	for name, change := range map[string]map[string]any{
		"short hash":       {"fastHash": "abc"},
		"negative size":    {"sizeBytes": -1},
		"foreign evidence": {"evidenceJson": map[string]any{"mediaFilePath": "other", "timelineId": "tl1"}},
	} {
		member := unidentifiedMember("D:\\clip.mov")
		for k, v := range change {
			member[k] = v
		}
		rr := postResolveSnapshot(t, srv, matchBody(timeline, member))
		assert.Contains(t, []int{http.StatusBadRequest, http.StatusUnprocessableEntity}, rr.Code, "%s: %s", name, rr.Body.String())
	}
}

func TestResolveSnapshotFastHashSkipsLineageCycle(t *testing.T) {
	t.Parallel()
	srv, database, timeline, _ := resolveSnapshotServer(t)
	render := addClip(t, database, clipNode{name: "render.mov", size: clipSize})
	postMatch(t, srv, matchBody(timeline))
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		node, err := q.GetMediaNodeByUUID(context.Background(), timeline)
		if err != nil {
			return err
		}
		_, err = q.CreateManualMediaEdge(context.Background(), sqlcgen.CreateManualMediaEdgeParams{
			SourceNodeID: node.ID, TargetNodeID: render.ID, RelationshipType: "DERIVED_FROM",
			ReviewedBy: sql.NullString{String: "human", Valid: true},
		})
		return err
	}))
	out := postMatch(t, srv, matchBody(timeline, unidentifiedMember("D:\\render.mov")))
	assert.Equal(t, ResolveSnapshotResult{Unresolved: 1}, out)
	assert.Empty(t, timelineEdges(t, database, timeline))
}
