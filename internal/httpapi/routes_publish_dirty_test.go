package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/agent"
	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/fields"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/publish"
	"github.com/s3ntin3l8/branchdam/internal/publish/dirty"
	"github.com/s3ntin3l8/branchdam/internal/testutil"
	attributionusers "github.com/s3ntin3l8/branchdam/internal/users"
)

// newDirtyLib is a ruleLib with agent auth and a writable archive, for the
// signals of docs/curation.md 3.5. Its apply never makes a full pass, so a
// changed exports folder shows the write marked its file.
func newDirtyLib(t *testing.T, opts ...publish.Option) (*ruleLib, *sqlcgen.StorageLocation) {
	t.Helper()
	srv, loc, archive := setupUploadTestArchive(t)
	srv.attribution = attributionusers.NewService(srv.db)
	_, err := srv.attribution.EnsureSystemUser(context.Background())
	require.NoError(t, err)
	srv.audit = audit.NewService(srv.db, srv.attribution)
	rows, err := srv.db.Reader.ListStorageLocations(context.Background())
	require.NoError(t, err)
	l := &ruleLib{t: t, srv: srv, locationID: loc.ID}
	l.archive, err = filepath.EvalSymlinks(archive)
	require.NoError(t, err)
	for _, r := range rows {
		if r.Name == "exports" {
			l.exports = r.RootPath
		}
	}
	opts = append([]publish.Option{publish.WithRules(NewPublishRuleFilter(srv.db))}, opts...)
	l.worker = publish.NewWorker(srv.db, srv.guard, nil,
		func() bool { return true }, func() string { return l.exports }, opts...)
	return l, loc
}

// rule makes a publishing collection and returns its id.
func (l *ruleLib) rule(query map[string]any) string {
	l.t.Helper()
	id := l.create("admin", "dam-admins", "rule", query)
	l.enable(id)
	l.apply()
	return id
}

// exported runs one pass over the marked files and returns the names in
// exports.
func (l *ruleLib) exported() []string {
	l.t.Helper()
	require.NoError(l.t, l.worker.Pass(context.Background(), false))
	names := []string{}
	require.NoError(l.t, filepath.WalkDir(l.exports, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			names = append(names, d.Name())
		}
		return err
	}))
	slices.Sort(names)
	return names
}

func (l *ruleLib) ok(method, path string, body any) {
	l.t.Helper()
	rec := l.admin(method, path, body)
	require.Less(l.t, rec.Code, http.StatusBadRequest, rec.Body.String())
}

func TestPublishDirtyAssetFields(t *testing.T) {
	t.Parallel()
	l, _ := newDirtyLib(t)
	a := l.file("a.jpg")
	l.rule(map[string]any{"minRating": 3})
	require.Empty(t, l.exported())

	path := fmt.Sprintf("/api/v1/assets/%d/fields/rating", a)
	l.ok(http.MethodPut, path, map[string]any{"value": "4"})
	assert.Equal(t, []string{"a.jpg"}, l.exported())

	l.ok(http.MethodPut, path, map[string]any{"value": "4"})
	n, err := l.srv.db.Reader.CountPublishDirty(context.Background())
	require.NoError(t, err)
	assert.Zero(t, n, "a no-op write marks nothing")

	l.ok(http.MethodPost, "/api/v1/assets/bulk", map[string]any{
		"nodeIds": []int64{a}, "operations": map[string]any{"rating": "1"},
	})
	assert.Empty(t, l.exported())
}

func TestPublishDirtyTags(t *testing.T) {
	t.Parallel()
	l, _ := newDirtyLib(t)
	a := l.file("a.jpg")
	l.rule(map[string]any{"tag": "keep"})

	path := fmt.Sprintf("/api/v1/assets/%d/tags", a)
	l.ok(http.MethodPost, path, map[string]any{"tag": "keep"})
	assert.Equal(t, []string{"a.jpg"}, l.exported())
	l.ok(http.MethodDelete, path+"/keep", nil)
	assert.Empty(t, l.exported())
}

func TestPublishDirtyEdges(t *testing.T) {
	t.Parallel()
	l, _ := newDirtyLib(t)
	original, edit := l.file("a.jpg"), l.file("b.jpg")
	l.rule(map[string]any{"mediaType": "photo"})
	require.Equal(t, []string{"a.jpg", "b.jpg"}, l.exported())

	rec := l.admin(http.MethodPost, "/api/v1/edges", map[string]any{
		"sourceNodeId": original, "targetNodeId": edit, "relationshipType": "DERIVED_FROM",
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var edge struct {
		ID int64 `json:"id"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &edge))
	assert.Equal(t, []string{"b.jpg"}, l.exported(), "the edit replaces its original")

	l.ok(http.MethodPost, fmt.Sprintf("/api/v1/edges/%d/reject", edge.ID), nil)
	assert.Equal(t, []string{"a.jpg", "b.jpg"}, l.exported())
	// Back to NEEDS_REVIEW, which no longer replaces anything; confirmed again
	// it does.
	l.ok(http.MethodPost, fmt.Sprintf("/api/v1/edges/%d/reset-review", edge.ID), nil)
	assert.Equal(t, []string{"a.jpg", "b.jpg"}, l.exported())
	l.ok(http.MethodPost, fmt.Sprintf("/api/v1/edges/%d/confirm", edge.ID), nil)
	assert.Equal(t, []string{"b.jpg"}, l.exported())
}

func TestPublishDirtyTrashAndRestore(t *testing.T) {
	t.Parallel()
	l, _ := newDirtyLib(t)
	a := l.file("a.jpg")
	l.rule(map[string]any{"mediaType": "photo"})
	require.Equal(t, []string{"a.jpg"}, l.exported())

	l.ok(http.MethodDelete, fmt.Sprintf("/api/v1/assets/%d", a), nil)
	assert.Empty(t, l.exported())
	l.ok(http.MethodPost, fmt.Sprintf("/api/v1/assets/%d/restore", a), nil)
	assert.Equal(t, []string{"a.jpg"}, l.exported())
}

// A scan inserts, supersedes, marks MISSING and brings back.
func TestPublishDirtyScan(t *testing.T) {
	t.Parallel()
	l, loc := newDirtyLib(t)
	l.rule(map[string]any{"mediaType": "photo"})
	path := filepath.Join(l.archive, "a.jpg")
	require.NoError(t, os.WriteFile(path, []byte("first"), 0o644))
	// A second file, so the sweep does not take the location for unmounted.
	require.NoError(t, os.WriteFile(filepath.Join(l.archive, "z.txt"), []byte("z"), 0o644))

	scanArchive(t, l.srv, loc)
	require.Equal(t, []string{"a.jpg"}, l.exported(), "new node")

	require.NoError(t, os.WriteFile(path, []byte("second version"), 0o644))
	scanArchive(t, l.srv, loc)
	require.Equal(t, []string{"a.jpg"}, l.exported())
	published, err := os.ReadFile(findFile(t, l.exports, "a.jpg"))
	require.NoError(t, err)
	assert.Equal(t, "second version", string(published), "superseded")

	require.NoError(t, os.Remove(path))
	_, err = l.srv.db.ExecInTx(context.Background(), "UPDATE media_nodes SET last_seen_at = 0")
	require.NoError(t, err)
	scanArchive(t, l.srv, loc)
	// The reconciler keeps the copy of a missing file, which may be the only
	// one left, and reports it.
	assert.Equal(t, []string{"a.jpg"}, l.exported())
	problems := func() []sqlcgen.ListPublishProblemsRow {
		rows, err := l.srv.db.Reader.ListPublishProblems(context.Background(), 10)
		require.NoError(t, err)
		return rows
	}
	require.Len(t, problems(), 1, "missing")
	assert.Equal(t, "CONFLICT", problems()[0].State)

	require.NoError(t, os.WriteFile(path, []byte("second version"), 0o644))
	scanArchive(t, l.srv, loc)
	assert.Equal(t, []string{"a.jpg"}, l.exported())
	assert.Empty(t, problems(), "back")
}

func findFile(t *testing.T, root, name string) string {
	t.Helper()
	var found string
	require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Name() == name {
			found = path
		}
		return err
	}))
	require.NotEmpty(t, found)
	return found
}

func TestPublishDirtyCollectionItems(t *testing.T) {
	t.Parallel()
	l, _ := newDirtyLib(t)
	a := l.file("a.jpg")
	id := l.rule(map[string]any{})

	items := func(change map[string]any) {
		p := l.preview(id, change)
		change["token"] = p.Token
		delete(change, "collectionId")
		l.ok(http.MethodPost, "/api/v1/collections/"+id+"/items", change)
	}
	items(map[string]any{"add": []int64{a}})
	assert.Equal(t, []string{"a.jpg"}, l.exported())
	items(map[string]any{"remove": []int64{a}})
	assert.Empty(t, l.exported())
}

// Telemetry that says what a device is changes the origin of its files.
func TestPublishDirtyOrigin(t *testing.T) {
	t.Parallel()
	l, _ := newDirtyLib(t)
	l.rule(map[string]any{"origin": []string{"mobile"}})
	originAgentUpload(t, l.srv, "PHONE.JPG", []byte("phone bytes"))
	require.Empty(t, l.exported())

	rec := agentRequest(t, l.srv.Handler(), http.MethodPost, "/api/v1/agent/telemetry", routeTestAgentKey, map[string]any{
		"agentId": routeTestDevice, "timestampUnix": clock.Unix(),
		"scratchStorage": map[string]any{"mountPath": "/", "totalBytes": 1, "usedBytes": 0, "freeBytes": 1,
			"mirrorsSizeBytes": 0, "proxiesSizeBytes": 0, "prunableBytes": 0, "renderCacheSizeBytes": 0},
		"mobile": map[string]any{
			"pendingQueueCount": 0, "failedQueueCount": 0, "backedUpBytes": 0, "backedUpCount": 0,
			"safeToFreeBytes": 0, "safeToFreeCount": 0, "batteryLevel": 50, "isCharging": false, "networkType": "wifi",
		},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Len(t, l.exported(), 1)
}

func TestPublishDirtyUploads(t *testing.T) {
	t.Parallel()
	for name, upload := range map[string]func(*testing.T, *Server){
		"agent": func(t *testing.T, srv *Server) { originAgentUpload(t, srv, "A.JPG", []byte("agent bytes")) },
		"browser": func(t *testing.T, srv *Server) {
			originBrowserUpload(t, srv, "B.JPG", []byte("browser bytes"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l, _ := newDirtyLib(t)
			l.rule(map[string]any{"mediaType": "photo"})
			upload(t, l.srv)
			assert.NotEmpty(t, l.exported())
		})
	}
}

// The device paths: a queued EVENT_NODE_CREATED and a rebase of an unknown
// node.
func TestPublishDirtyAgentNewNodes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, via := range []string{"event", "rebase"} {
		t.Run(via, func(t *testing.T) {
			t.Parallel()
			l, _ := newDirtyLib(t)
			l.rule(map[string]any{"mediaType": "photo"})
			path := filepath.Join(l.archive, "a.jpg")
			require.NoError(t, os.WriteFile(path, []byte("bytes"), 0o644))
			const uuid = "018f0000-0000-7000-8000-00000000d001"
			if via == "rebase" {
				rec := agentRequest(t, l.srv.Handler(), http.MethodPost, "/api/v1/agent/rebase", routeTestAgentKey,
					map[string]any{"nodeUuid": uuid, "targetPath": path, "sizeBytes": 5})
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			} else {
				payload, err := json.Marshal(map[string]any{"nodeUuid": uuid, "filePath": path, "sizeBytes": 5})
				require.NoError(t, err)
				require.NoError(t, l.srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
					_, err := q.EnqueueAgentEvent(ctx, sqlcgen.EnqueueAgentEventParams{
						EventUuid: "018f0000-0000-7000-8000-00000000e001", AgentID: routeTestDevice,
						EventType: "EVENT_NODE_CREATED", PayloadJson: string(payload),
					})
					return err
				}))
				_, err = agent.NewDrainer(l.srv.db, l.srv.guard, nil).DrainAll(ctx)
				require.NoError(t, err)
			}
			assert.Equal(t, []string{"a.jpg"}, l.exported())
		})
	}
}

func TestPublishDirtyRollback(t *testing.T) {
	t.Parallel()
	l, _ := newDirtyLib(t)
	a := l.file("a.jpg")
	failed := errors.New("rolled back")
	err := l.srv.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		if err := dirty.MarkTx(context.Background(), q, a); err != nil {
			return err
		}
		return failed
	})
	require.ErrorIs(t, err, failed)
	n, err := l.srv.db.Reader.CountPublishDirty(context.Background())
	require.NoError(t, err)
	assert.Zero(t, n)
}

// The running worker is woken by the commit, and a bulk edit is one pass.
func TestPublishDirtyBulkIsOnePass(t *testing.T) {
	// Serial: the batches of the edit must not be seconds apart.
	var passes atomic.Int32
	l, _ := newDirtyLib(t, publish.WithNotify(func() { passes.Add(1) }))
	ids := make([]int64, 500)
	for i := range ids {
		ids[i] = l.file(fmt.Sprintf("p%03d.jpg", i))
	}
	l.rule(map[string]any{"minRating": 3})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); l.worker.Wait() })
	l.worker.Start(ctx)
	// The first pass of a started worker is its full one; let it finish.
	time.Sleep(testutil.Timeout(t, 2*time.Second))
	passes.Store(0)

	start := clock.Real()
	l.ok(http.MethodPost, "/api/v1/assets/bulk", map[string]any{
		"nodeIds": ids, "operations": map[string]any{"rating": "5"},
	})
	require.Eventually(t, func() bool {
		n, err := l.srv.db.Reader.CountPublishDirty(context.Background())
		return err == nil && n == 0 && passes.Load() > 0
	}, testutil.Timeout(t, time.Minute), 50*time.Millisecond)
	t.Logf("published 500 files %s after the edit", clock.Real().Sub(start))
	assert.EqualValues(t, 1, passes.Load())
}

func TestPublishDirtyDescription(t *testing.T) {
	t.Parallel()
	l, _ := newDirtyLib(t)
	a := l.file("a.jpg")
	l.rule(map[string]any{"undescribed": true})
	require.Equal(t, []string{"a.jpg"}, l.exported())

	path := fmt.Sprintf("/api/v1/assets/%d/annotations/description", a)
	l.ok(http.MethodPut, path, map[string]any{"text": "a harbour"})
	assert.Empty(t, l.exported())
}

// A device's catalog snapshot projects a rating onto the file.
func TestPublishDirtyCatalog(t *testing.T) {
	t.Parallel()
	l, _ := newDirtyLib(t)
	a := l.file("a.jpg")
	l.rule(map[string]any{"minRating": 3})
	require.Empty(t, l.exported())

	node, err := l.srv.db.Reader.GetMediaNodeByID(context.Background(), a)
	require.NoError(t, err)
	rec := agentRequest(t, l.srv.Handler(), http.MethodPost, "/api/v1/agent/catalog-snapshot", routeTestAgentKey, map[string]any{
		"catalog": map[string]any{"app": "luminar-neo", "key": "k1"}, "complete": true,
		"items": []map[string]any{{"nodeUuid": node.NodeUuid, "rating": 5}},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []string{"a.jpg"}, l.exported())
}

// A probe that finds a rating in the file marks it through the embedded
// refresh.
func TestPublishDirtyEmbeddedRefresh(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	l, _ := newDirtyLib(t)
	a := l.file("a.jpg")
	l.rule(map[string]any{"minRating": 3})
	require.Empty(t, l.exported())

	_, err := l.srv.db.ExecInTx(ctx,
		"INSERT INTO node_metadata (node_id, key, value, source) VALUES (?, 'XMP:Rating', '5', 'exiftool')", a)
	require.NoError(t, err)
	require.NoError(t, l.srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := fields.RefreshEmbeddedTx(ctx, q, []int64{a})
		return err
	}))
	assert.Equal(t, []string{"a.jpg"}, l.exported())
}

// pairResolver proposes one fixed edge.
type pairResolver struct{ parent, child int64 }

func (pairResolver) Name() string { return "test-pair" }
func (pairResolver) Tier() int    { return 1 }
func (r pairResolver) Resolve(context.Context, graph.Node, graph.Lookup) ([]graph.Candidate, error) {
	return []graph.Candidate{{
		ParentID: r.parent, ChildID: r.child, Rel: "DERIVED_FROM",
		Confidence: 0.95, Tier: 1, Resolver: "test-pair", Evidence: map[string]any{},
	}}, nil
}

// An edge found by the graph engine, on files that are already published.
func TestPublishDirtyEngineEdge(t *testing.T) {
	t.Parallel()
	l, _ := newDirtyLib(t)
	original, edit := l.file("a.jpg"), l.file("b.jpg")
	l.rule(map[string]any{"mediaType": "photo"})
	require.Equal(t, []string{"a.jpg", "b.jpg"}, l.exported())

	engine := graph.NewEngine(l.srv.db, nil, pairResolver{parent: original, child: edit})
	_, created, err := engine.ResolveAndCommit(context.Background(), graph.Node{ID: edit, FileExt: "jpg"})
	require.NoError(t, err)
	require.Equal(t, 1, created)
	assert.Equal(t, []string{"b.jpg"}, l.exported())
}
