package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/settings"
	"github.com/s3ntin3l8/branchdam/internal/sse"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	attributionusers "github.com/s3ntin3l8/branchdam/internal/users"
)

type companionHTTPTestEnv struct {
	handler  http.Handler // built by the first request
	srv      *Server
	db       *db.DB
	guard    *storage.Guard
	root     string
	locID    int64
	adminHdr map[string]string
}

func newCompanionHTTPTestEnv(t *testing.T) *companionHTTPTestEnv {
	t.Helper()
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "http-companion.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })

	usersSvc := attributionusers.NewService(database)
	_, err = usersSvc.EnsureSystemUser(ctx)
	require.NoError(t, err)

	store, err := settings.NewStore(ctx, database, config.Config{Authz: config.Authz{Groups: []string{"dam-admins"}}}, settingsTestKey(t), nil)
	require.NoError(t, err)

	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	var loc sqlcgen.StorageLocation
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		loc, err = q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "scratch", RootPath: root, Tier: "TIER1_LOCAL_SCRATCH",
		})
		return err
	}))

	guard := storage.NewGuard([]storage.Location{{ID: loc.ID, Name: "scratch", RootPath: root, Tier: "TIER1_LOCAL_SCRATCH"}})
	srv := New(Deps{
		Settings: store, DB: database, Hub: sse.New(), Version: "test", Guard: guard,
		Attribution: usersSvc, Audit: audit.NewService(database, usersSvc),
		agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey),
	})

	return &companionHTTPTestEnv{
		srv:      srv,
		db:       database,
		guard:    guard,
		root:     root,
		locID:    loc.ID,
		adminHdr: map[string]string{"X-Authentik-Username": "alice", "X-Authentik-Groups": "dam-admins"},
	}
}

func (e *companionHTTPTestEnv) seedNode(t *testing.T, rel string) sqlcgen.MediaNode {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(e.root, rel)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(rel), 0o644))
	info, err := os.Stat(path)
	require.NoError(t, err)
	var n sqlcgen.MediaNode
	require.NoError(t, e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		n, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          uuid.New().String(),
			StorageLocationID: e.locID,
			FilePath:          path,
			FileName:          filepath.Base(path),
			FileExt:           strings.ToLower(filepath.Ext(rel)),
			SizeBytes:         info.Size(),
			MtimeUnix:         info.ModTime().Unix(),
			IndexingStatus:    "INDEXED_SHALLOW",
			GraphStatus:       "UNLINKED",
			LifecycleState:    "ACTIVE",
		})
		return err
	}))
	return n
}

func (e *companionHTTPTestEnv) link(t *testing.T, parentID, childID int64, rel string) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: parentID, TargetNodeID: childID, RelationshipType: rel,
			Confidence: 0.95, Tier: 2, Resolver: "test", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	}))
}

// serve reuses one handler: building it registers every route, which costs far
// more than a request does.
func (e *companionHTTPTestEnv) serve(r *http.Request) *httptest.ResponseRecorder {
	if e.handler == nil {
		e.handler = e.srv.Handler()
	}
	rr := httptest.NewRecorder()
	e.handler.ServeHTTP(rr, r)
	return rr
}

func (e *companionHTTPTestEnv) post(t *testing.T, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		require.NoError(t, json.NewEncoder(&buf).Encode(body))
	}
	req := httptest.NewRequest(http.MethodPost, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range e.adminHdr {
		req.Header.Set(k, v)
	}
	return e.serve(req)
}

func (e *companionHTTPTestEnv) get(t *testing.T, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for k, v := range e.adminHdr {
		req.Header.Set(k, v)
	}
	return e.serve(req)
}

func (e *companionHTTPTestEnv) trashCopyPath(n sqlcgen.MediaNode) string {
	rel, _ := filepath.Rel(e.root, n.FilePath)
	ext := filepath.Ext(rel)
	return filepath.Join(e.root, ".trash", strings.TrimSuffix(rel, ext)+"."+n.NodeUuid+ext)
}

func TestAudioCompanionListTrashAndRestore(t *testing.T) {
	t.Parallel()
	env := newCompanionHTTPTestEnv(t)
	mp4 := env.seedNode(t, "dji/slow.mp4")
	aac := env.seedNode(t, "dji/slow.AAC")
	env.link(t, mp4.ID, aac.ID, "DERIVED_FROM")

	list := func(query string, expected map[string]bool) {
		t.Helper()
		// Stacking off: this test is about companion folding only.
		sep := "?"
		if strings.Contains(query, "?") {
			sep = "&"
		}
		rr := env.get(t, "/api/v1/assets"+query+sep+"stack=false")
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var out ListAssetsOutput
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out.Body))
		require.Len(t, out.Body.Assets, len(expected))
		require.EqualValues(t, len(expected), out.Body.Total)
		got := make(map[string]bool)
		for _, asset := range out.Body.Assets {
			got[asset.FileName] = asset.OrphanedCompanion
		}
		require.Equal(t, expected, got)
	}
	for _, query := range []string{"?q=slow", "?graphStatus=UNLINKED"} {
		list(query, map[string]bool{"slow.mp4": false})
		list(query+"&includeCompanions=true", map[string]bool{"slow.mp4": false, "slow.AAC": false})
	}

	// The proxy can share the audio edge. It has a higher id than the
	// audio and must be trashed first to clear the audio's live parents.
	lrf := env.seedNode(t, "dji/slow.LRF")
	env.link(t, mp4.ID, lrf.ID, "PROXY_OF")
	env.link(t, lrf.ID, aac.ID, "DERIVED_FROM")

	jpg := env.seedNode(t, "dji/other.jpg")
	otherAudio := env.seedNode(t, "dji/other.aac")
	rejected := env.seedNode(t, "dji/separate.aac")
	env.link(t, jpg.ID, otherAudio.ID, "DERIVED_FROM")
	require.NoError(t, env.db.InTx(t.Context(), func(q *sqlcgen.Queries) error {
		edge, err := q.CreateMediaEdge(t.Context(), sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: mp4.ID, TargetNodeID: rejected.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 0.95, Tier: 2, Resolver: "test", EvidenceJson: "{}", ReviewState: "NEEDS_REVIEW",
		})
		if err != nil {
			return err
		}
		_, err = q.RejectMediaEdge(t.Context(), sqlcgen.RejectMediaEdgeParams{
			ID: edge.ID, ReviewedBy: sql.NullString{String: "admin", Valid: true},
			ReviewSource: sql.NullString{String: "human", Valid: true},
		})
		return err
	}))
	list("", map[string]bool{"slow.mp4": false, "other.jpg": false, "other.aac": false, "separate.aac": false})

	trash := func() {
		t.Helper()
		rr := env.post(t, fmt.Sprintf("/api/v1/assets/%d/trash", mp4.ID), map[string]bool{"keepExports": true})
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		got, err := env.db.Reader.GetMediaNodeByID(t.Context(), aac.ID)
		require.NoError(t, err)
		require.Equal(t, "TRASHED", got.LifecycleState)
		require.NoFileExists(t, aac.FilePath)
		require.FileExists(t, env.trashCopyPath(aac))
		require.FileExists(t, rejected.FilePath)
	}
	restore := func(id int64) {
		t.Helper()
		rr := env.post(t, fmt.Sprintf("/api/v1/assets/%d/restore", id), nil)
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		got, err := env.db.Reader.GetMediaNodeByID(t.Context(), aac.ID)
		require.NoError(t, err)
		require.Equal(t, "ACTIVE", got.LifecycleState)
		require.FileExists(t, aac.FilePath)
		require.NoFileExists(t, env.trashCopyPath(aac))
	}
	trash()
	restore(mp4.ID)
	list("?q=slow", map[string]bool{"slow.mp4": false})

	trash()
	restore(aac.ID)
	list("?q=slow", map[string]bool{"slow.AAC": true})
}

func TestHTTPTrashRestorePurge_CompanionCascade(t *testing.T) {
	t.Parallel()
	env := newCompanionHTTPTestEnv(t)
	ctx := context.Background()

	mp4 := env.seedNode(t, "dji/DJI_0001.mp4")
	srt := env.seedNode(t, "dji/DJI_0001.srt")
	lrf := env.seedNode(t, "dji/DJI_0001.lrf")
	drp := env.seedNode(t, "projects/edit.drp")
	exp := env.seedNode(t, "exports/DJI_0001_web.mp4")

	env.link(t, mp4.ID, srt.ID, "PROXY_OF")
	env.link(t, mp4.ID, lrf.ID, "PROXY_OF")
	env.link(t, mp4.ID, drp.ID, "PROJECT_SIDECAR")
	env.link(t, mp4.ID, exp.ID, "FINAL_EXPORT")

	// 1. Trash with keepExports=true: companions still cascade, export and .drp stay ACTIVE.
	rr := env.post(t, fmt.Sprintf("/api/v1/assets/%d/trash", mp4.ID), map[string]any{"keepExports": true})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	for _, n := range []sqlcgen.MediaNode{mp4, srt, lrf} {
		got, err := env.db.Reader.GetMediaNodeByID(ctx, n.ID)
		require.NoError(t, err)
		require.Equal(t, "TRASHED", got.LifecycleState)
		require.NoFileExists(t, n.FilePath)
		require.FileExists(t, env.trashCopyPath(n))
	}
	open, err := env.db.Reader.ListOpenTrashCascadeExports(ctx, mp4.ID)
	require.NoError(t, err)
	require.ElementsMatch(t, []int64{srt.ID, lrf.ID}, open)

	// .drp and export must remain ACTIVE on disk.
	for _, n := range []sqlcgen.MediaNode{drp, exp} {
		got, err := env.db.Reader.GetMediaNodeByID(ctx, n.ID)
		require.NoError(t, err)
		require.Equal(t, "ACTIVE", got.LifecycleState)
		require.FileExists(t, n.FilePath)
	}

	// 2. Restore parent: brings back cascaded companions.
	rr = env.post(t, fmt.Sprintf("/api/v1/assets/%d/restore", mp4.ID), nil)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	for _, n := range []sqlcgen.MediaNode{mp4, srt, lrf} {
		got, err := env.db.Reader.GetMediaNodeByID(ctx, n.ID)
		require.NoError(t, err)
		require.Equal(t, "ACTIVE", got.LifecycleState)
		require.FileExists(t, n.FilePath)
		require.NoFileExists(t, env.trashCopyPath(n))
	}

	// 3. Trash srt on its own BEFORE parent: restoring parent must leave srt TRASHED.
	rr = env.post(t, fmt.Sprintf("/api/v1/assets/%d/trash", srt.ID), map[string]any{"keepExports": false})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	rr = env.post(t, fmt.Sprintf("/api/v1/assets/%d/trash", mp4.ID), map[string]any{"keepExports": false})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	// lrf cascaded, srt did not get a cascade row.
	open, err = env.db.Reader.ListOpenTrashCascadeExports(ctx, mp4.ID)
	require.NoError(t, err)
	require.Equal(t, []int64{lrf.ID, exp.ID}, open)

	rr = env.post(t, fmt.Sprintf("/api/v1/assets/%d/restore", mp4.ID), nil)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	gotSrt, err := env.db.Reader.GetMediaNodeByID(ctx, srt.ID)
	require.NoError(t, err)
	require.Equal(t, "TRASHED", gotSrt.LifecycleState)
	gotLrf, err := env.db.Reader.GetMediaNodeByID(ctx, lrf.ID)
	require.NoError(t, err)
	require.Equal(t, "ACTIVE", gotLrf.LifecycleState)

	// Restore srt so we can test single-companion restore while parent is trashed and purge.
	rr = env.post(t, fmt.Sprintf("/api/v1/assets/%d/restore", srt.ID), nil)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	// Trash parent again (both srt and lrf cascade).
	rr = env.post(t, fmt.Sprintf("/api/v1/assets/%d/trash", mp4.ID), map[string]any{"keepExports": true})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	// Restoring srt on its own while parent is trashed is allowed, and lists as orphaned.
	rr = env.post(t, fmt.Sprintf("/api/v1/assets/%d/restore", srt.ID), nil)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	rr = env.get(t, fmt.Sprintf("/api/v1/assets/%d", srt.ID))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var detail struct {
		OrphanedCompanion bool `json:"orphanedCompanion"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &detail))
	require.True(t, detail.OrphanedCompanion)

	// 4. Purge parent: purges cascaded lrf too (and not restored srt).
	rr = env.post(t, "/api/v1/trash/purge", map[string]any{"assetIds": []int64{mp4.ID}})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var purgeRes purgeResponse
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &purgeRes))
	require.ElementsMatch(t, []int64{mp4.ID, lrf.ID}, purgeRes.Purged)

	require.NoFileExists(t, env.trashCopyPath(mp4))
	require.NoFileExists(t, env.trashCopyPath(lrf))
	for _, id := range []int64{mp4.ID, lrf.ID} {
		purged, err := env.db.Reader.IsNodePurged(ctx, id)
		require.NoError(t, err)
		require.True(t, purged)
	}
	gotSrt, err = env.db.Reader.GetMediaNodeByID(ctx, srt.ID)
	require.NoError(t, err)
	require.Equal(t, "ACTIVE", gotSrt.LifecycleState)
}

func TestHTTPTrash_SharedXmpNotTrashedUntilLastLiveParentTrashed(t *testing.T) {
	t.Parallel()
	env := newCompanionHTTPTestEnv(t)
	ctx := context.Background()

	photoA := env.seedNode(t, "photos/IMG_0001.dng")
	photoB := env.seedNode(t, "photos/IMG_0002.dng")
	xmp := env.seedNode(t, "photos/shared.xmp")

	env.link(t, photoA.ID, xmp.ID, "PROJECT_SIDECAR")
	env.link(t, photoB.ID, xmp.ID, "PROJECT_SIDECAR")

	// Trashing photoA leaves shared.xmp ACTIVE on disk because photoB is still live.
	rr := env.post(t, fmt.Sprintf("/api/v1/assets/%d/trash", photoA.ID), map[string]any{"keepExports": false})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	gotXmp, err := env.db.Reader.GetMediaNodeByID(ctx, xmp.ID)
	require.NoError(t, err)
	require.Equal(t, "ACTIVE", gotXmp.LifecycleState)
	require.FileExists(t, xmp.FilePath)

	// Trashing photoB (last live parent) cascades shared.xmp into .trash/.
	rr = env.post(t, fmt.Sprintf("/api/v1/assets/%d/trash", photoB.ID), map[string]any{"keepExports": false})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	gotXmp, err = env.db.Reader.GetMediaNodeByID(ctx, xmp.ID)
	require.NoError(t, err)
	require.Equal(t, "TRASHED", gotXmp.LifecycleState)
	require.NoFileExists(t, xmp.FilePath)
	require.FileExists(t, env.trashCopyPath(xmp))
}
