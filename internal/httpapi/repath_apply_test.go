package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	auditPkg "github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/repath"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/users"
	"github.com/s3ntin3l8/branchdam/internal/workers"
)

var repathCaptured = time.Date(2025, 8, 10, 14, 30, 0, 0, time.UTC).Unix()

const repathTargetDir = "2025/2025-08-10_Air 3"

func doRepath(t *testing.T, srv *Server, headers map[string]string, method, url string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var raw []byte
	if body != nil {
		var err error
		raw, err = json.Marshal(body)
		require.NoError(t, err)
	}
	req := httptest.NewRequest(method, url, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	return rr
}

func previewMoves(t *testing.T, srv *Server, locID int64) []RepathApplyItemDTO {
	t.Helper()
	rr := doRepath(t, srv, adminHeaders(), http.MethodPost, "/api/v1/repath/plan", map[string]any{"storageLocationId": locID})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var resp struct {
		Items []RepathApplyItemDTO `json:"items"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	return resp.Items
}

func applyAndWait(t *testing.T, srv *Server, locID int64, items []RepathApplyItemDTO) RepathStatusDTO {
	t.Helper()
	rr := doRepath(t, srv, adminHeaders(), http.MethodPost, "/api/v1/repath/apply",
		map[string]any{"storageLocationId": locID, "items": items})
	require.Equal(t, http.StatusAccepted, rr.Code, rr.Body.String())
	var st RepathStatusDTO
	require.Eventually(t, func() bool {
		got := doRepath(t, srv, adminHeaders(), http.MethodGet, "/api/v1/repath/status", nil)
		require.Equal(t, http.StatusOK, got.Code, got.Body.String())
		st = RepathStatusDTO{}
		require.NoError(t, json.Unmarshal(got.Body.Bytes(), &st))
		return !st.Running
	}, 2*time.Minute, 5*time.Millisecond)
	return st
}

// seedTrio seeds a master with its .xmp (indexed) and .srt (unindexed).
func seedTrio(t *testing.T, srv *Server, locID int64, dir, state string) (master, xmp sqlcgen.MediaNode) {
	t.Helper()
	master = seedArchiveNode(t, srv, locID, dir, "inbox/DJI_0001.MP4", state, &repathCaptured, "DJI", "Air 3", true)
	xmp = seedArchiveNode(t, srv, locID, dir, "inbox/DJI_0001.MP4.xmp", "ACTIVE", nil, "", "", true)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "inbox", "DJI_0001.SRT"), []byte("srt"), 0o644))
	return master, xmp
}

func assertTrioMoved(t *testing.T, srv *Server, dir string, nodes ...sqlcgen.MediaNode) {
	t.Helper()
	for _, name := range []string{"DJI_0001.MP4", "DJI_0001.MP4.xmp", "DJI_0001.SRT"} {
		assert.NoFileExists(t, filepath.Join(dir, "inbox", name))
		assert.FileExists(t, filepath.Join(dir, repathTargetDir, name))
	}
	for _, before := range nodes {
		after, err := srv.db.Reader.GetMediaNodeByID(context.Background(), before.ID)
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(dir, repathTargetDir, before.FileName), after.FilePath)
		assert.Equal(t, before.NodeUuid, after.NodeUuid)
		assert.Equal(t, before.LifecycleState, after.LifecycleState)
		assert.Equal(t, before.FastHash, after.FastHash)
		assert.Equal(t, before.FullHash, after.FullHash)
	}
	rows, err := srv.db.Reader.ListRepathMoves(context.Background())
	require.NoError(t, err)
	assert.Empty(t, rows)
}

func TestRepathApply_MovesGroupKeepingIdentityEdgesAndHidden(t *testing.T) {
	t.Parallel()
	srv, loc, dir := setupUploadTestArchive(t)
	ctx := context.Background()
	srv.audit = auditPkg.NewService(srv.db, users.NewService(srv.db))
	master, xmp := seedTrio(t, srv, loc.ID, dir, "HIDDEN")
	full := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		if err := q.UpdateMediaNodeFullHash(ctx, sqlcgen.UpdateMediaNodeFullHashParams{ID: master.ID, FullHash: &full}); err != nil {
			return err
		}
		_, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: master.ID, TargetNodeID: xmp.ID, RelationshipType: "PROJECT_SIDECAR",
			Confidence: 1, Tier: 1, Resolver: "test", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	}))
	master.FullHash = &full
	edgesBefore, err := srv.db.Reader.ListEdgesBySource(ctx, master.ID)
	require.NoError(t, err)

	st := applyAndWait(t, srv, loc.ID, previewMoves(t, srv, loc.ID))
	assert.Equal(t, 3, st.Total)
	assert.Equal(t, 3, st.Moved)
	assert.Equal(t, 0, st.Skipped)
	assert.Empty(t, st.Error)
	assertTrioMoved(t, srv, dir, master, xmp)

	edgesAfter, err := srv.db.Reader.ListEdgesBySource(ctx, master.ID)
	require.NoError(t, err)
	assert.Equal(t, edgesBefore, edgesAfter)

	count, err := srv.db.Reader.CountActorAudit(ctx, sqlcgen.CountActorAuditParams{Event: "repath.applied"})
	require.NoError(t, err)
	assert.Equal(t, int64(1), count)

}

func TestRepathApply_OccupiedTargetSkipsWholeGroup(t *testing.T) {
	t.Parallel()
	srv, loc, dir := setupUploadTestArchive(t)
	seedTrio(t, srv, loc.ID, dir, "ACTIVE")
	items := previewMoves(t, srv, loc.ID)

	occupied := filepath.Join(dir, repathTargetDir, "DJI_0001.SRT")
	require.NoError(t, os.MkdirAll(filepath.Dir(occupied), 0o755))
	require.NoError(t, os.WriteFile(occupied, []byte("someone else"), 0o644))

	st := applyAndWait(t, srv, loc.ID, items)
	assert.Equal(t, 0, st.Moved)
	assert.Equal(t, 3, st.Skipped)
	require.Len(t, st.SkippedItems, 3)
	assert.Contains(t, st.SkippedItems[0].Reason, "already exists")
	got, err := os.ReadFile(occupied)
	require.NoError(t, err)
	assert.Equal(t, "someone else", string(got))
	assert.FileExists(t, filepath.Join(dir, "inbox", "DJI_0001.MP4"))
}

func TestRepathApply_MismatchedItemsAreNotMoved(t *testing.T) {
	t.Parallel()
	srv, loc, dir := setupUploadTestArchive(t)
	seedTrio(t, srv, loc.ID, dir, "ACTIVE")
	preview := previewMoves(t, srv, loc.ID)

	wrongTo := append([]RepathApplyItemDTO(nil), preview...)
	wrongTo[0].To = "../../escape.mp4"
	wrongFrom := append([]RepathApplyItemDTO(nil), preview...)
	wrongFrom = append(wrongFrom, RepathApplyItemDTO{From: "../../etc/passwd", To: "x"})
	wrongFrom[0].From = "inbox/other.MP4"
	partial := preview[:2]

	for name, items := range map[string][]RepathApplyItemDTO{"to": wrongTo, "from": wrongFrom, "partial group": partial} {
		st := applyAndWait(t, srv, loc.ID, items)
		assert.Equal(t, 0, st.Moved, name)
		assert.Equal(t, len(items), st.Skipped, name)
		assert.FileExists(t, filepath.Join(dir, "inbox", "DJI_0001.MP4"), name)
		assert.NoDirExists(t, filepath.Join(dir, "2025"), name)
	}
}

func TestRepathApply_NewInPlaceSiblingSkipsMove(t *testing.T) {
	t.Parallel()
	srv, loc, dir := setupUploadTestArchive(t)
	from := repathTargetDir + "/X.JPG"
	seedArchiveNode(t, srv, loc.ID, dir, from, "ACTIVE", &repathCaptured, "DJI", "Other", true)
	items := previewMoves(t, srv, loc.ID)
	require.Len(t, items, 1)
	require.Equal(t, "move", items[0].Status)
	require.NotEmpty(t, items[0].SourceFingerprint)

	sibling := repathTargetDir + "/X.MP4"
	seedArchiveNode(t, srv, loc.ID, dir, sibling, "ACTIVE", &repathCaptured, "DJI", "Air 3", true)
	st := applyAndWait(t, srv, loc.ID, items)
	assert.Zero(t, st.Moved)
	assert.Equal(t, 1, st.Skipped)
	assert.FileExists(t, filepath.Join(dir, from))
	assert.FileExists(t, filepath.Join(dir, sibling))
	assert.NoFileExists(t, filepath.Join(dir, items[0].To))

	// Clients using the original request shape still get the strict preflight.
	items[0].SourceFingerprint = ""
	st = applyAndWait(t, srv, loc.ID, items)
	assert.Zero(t, st.Moved)
	assert.Equal(t, 1, st.Skipped)
	assert.FileExists(t, filepath.Join(dir, from))
}

func TestRepathApply_RecoversFromCrash(t *testing.T) {
	t.Parallel()
	for _, stage := range []string{"linked", "committed"} {
		t.Run(stage, func(t *testing.T) {
			srv, loc, dir := setupUploadTestArchive(t)
			master, xmp := seedTrio(t, srv, loc.ID, dir, "ACTIVE")
			items := previewMoves(t, srv, loc.ID)

			srv.repath.Fault = func(at string) error {
				if at == stage {
					return errors.New("crash")
				}
				return nil
			}
			st := applyAndWait(t, srv, loc.ID, items)
			require.NotEmpty(t, st.Error)
			assert.FileExists(t, filepath.Join(dir, "inbox", "DJI_0001.MP4"), "both names survive the crash")
			assert.FileExists(t, filepath.Join(dir, repathTargetDir, "DJI_0001.MP4"))

			// Unfinished moves block scans of the location.
			rr := doRepath(t, srv, adminHeaders(), http.MethodPost, "/api/v1/scan", map[string]any{"storageLocationId": loc.ID})
			assert.Equal(t, http.StatusConflict, rr.Code, rr.Body.String())

			srv.repath.Fault = nil
			st = applyAndWait(t, srv, loc.ID, items)
			assert.Empty(t, st.Error)
			if stage == "linked" {
				assert.Equal(t, 3, st.Moved)
			} else {
				// Recovery finished the move, so nothing is left to plan.
				assert.Equal(t, 0, st.Moved)
				assert.Equal(t, 3, st.Skipped)
			}
			assertTrioMoved(t, srv, dir, master, xmp)
		})
	}
}

func TestRepathApply_WithoutHardlinks(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		linkErr   error
		noReplace bool
	}{{syscall.EPERM, true}, {syscall.EPERM, false}, {fs.ErrPermission, false}} {
		srv, loc, dir := setupUploadTestArchive(t)
		master, xmp := seedTrio(t, srv, loc.ID, dir, "ACTIVE")
		srv.repath.Link = func(string, string) error { return tc.linkErr }
		if !tc.noReplace {
			srv.repath.RenameNoReplace = func(string, string) error { return syscall.ENOSYS }
		}
		items := previewMoves(t, srv, loc.ID)

		// A crash after the rename leaves only the new names; recovery puts
		// them back and the re-run moves them again.
		srv.repath.Fault = func(string) error { return errors.New("crash") }
		applyAndWait(t, srv, loc.ID, items)
		assert.NoFileExists(t, filepath.Join(dir, "inbox", "DJI_0001.MP4"))

		srv.repath.Fault = nil
		st := applyAndWait(t, srv, loc.ID, items)
		assert.Equal(t, 3, st.Moved)
		assertTrioMoved(t, srv, dir, master, xmp)
	}
}

func scanAndWait(t *testing.T, srv *Server, locID int64) sqlcgen.ScanJob {
	t.Helper()
	rr := doRepath(t, srv, adminHeaders(), http.MethodPost, "/api/v1/scan", map[string]any{"storageLocationId": locID})
	require.Equal(t, http.StatusAccepted, rr.Code, rr.Body.String())
	var resp struct {
		JobID int64 `json:"jobId"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	var job sqlcgen.ScanJob
	require.Eventually(t, func() bool {
		var err error
		job, err = srv.db.Reader.GetScanJob(context.Background(), resp.JobID)
		require.NoError(t, err)
		return job.State != "RUNNING"
	}, 2*time.Minute, 20*time.Millisecond)
	require.Equal(t, "COMPLETED", job.State)
	return job
}

func TestRepathApply_FullScanAfterwardsFindsNothingNew(t *testing.T) {
	t.Parallel()
	srv, loc, dir := setupUploadTestArchive(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	srv.pool = workers.New[string](2, 16)
	srv.pool.Run(ctx)

	require.NoError(t, os.MkdirAll(filepath.Join(dir, "inbox"), 0o755))
	for name, content := range map[string]string{"DJI_0001.MP4": "video", "DJI_0001.MP4.xmp": "<x/>", "DJI_0001.SRT": "srt"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "inbox", name), []byte(content), 0o644))
	}
	scanAndWait(t, srv, loc.ID)
	before, err := srv.db.Reader.ListMediaNodesForRepath(ctx, loc.ID)
	require.NoError(t, err)
	require.Len(t, before, 3)
	require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		for _, n := range before {
			if filepath.Ext(n.FilePath) == ".MP4" {
				return q.SetNodeCapturedAt(ctx, sqlcgen.SetNodeCapturedAtParams{
					ID: n.ID, CapturedAtUnix: sql.NullInt64{Int64: repathCaptured, Valid: true}})
			}
		}
		return errors.New("no master")
	}))

	st := applyAndWait(t, srv, loc.ID, previewMoves(t, srv, loc.ID))
	require.Equal(t, 3, st.Moved, st.SkippedItems)
	// last_seen_at has 1s granularity; make the sweep able to see a miss.
	time.Sleep(1100 * time.Millisecond)
	scanAndWait(t, srv, loc.ID)

	after, err := srv.db.Reader.ListMediaNodesForRepath(ctx, loc.ID)
	require.NoError(t, err)
	require.Len(t, after, 3)
	ids := map[int64]bool{}
	for _, n := range before {
		ids[n.ID] = true
	}
	for _, n := range after {
		assert.True(t, ids[n.ID], n.FilePath)
		assert.Equal(t, "ACTIVE", n.LifecycleState, n.FilePath)
	}
}

func TestRepathApply_Refusals(t *testing.T) {
	t.Parallel()
	srv, loc, dir := setupUploadTestArchive(t)
	ctx := context.Background()
	seedTrio(t, srv, loc.ID, dir, "ACTIVE")
	items := previewMoves(t, srv, loc.ID)
	body := map[string]any{"storageLocationId": loc.ID, "items": items}

	var jobID int64
	require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		job, err := q.CreateScanJob(ctx, sqlcgen.CreateScanJobParams{
			StorageLocationID: sql.NullInt64{Int64: loc.ID, Valid: true}, Kind: "FULL_SCAN"})
		jobID = job.ID
		return err
	}))
	rr := doRepath(t, srv, adminHeaders(), http.MethodPost, "/api/v1/repath/apply", body)
	assert.Equal(t, http.StatusConflict, rr.Code, rr.Body.String())
	require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error { return q.CompleteScanJob(ctx, jobID) }))

	// A claimed location refuses scans.
	require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error { return q.InsertRepathRun(ctx, loc.ID) }))
	_, err := pipeline.RunSweep(ctx, pipeline.ScanDeps{DB: srv.db}, storage.Location{ID: loc.ID, Name: loc.Name, RootPath: loc.RootPath, Tier: loc.Tier})
	assert.ErrorIs(t, err, pipeline.ErrRepathInProgress)
	require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error { return q.DeleteRepathRun(ctx, loc.ID) }))

	for _, tier := range []string{"TIER2_EXPORTS", "TIER3_MASTER_ARCHIVE"} { // wrong tier, read-only archive
		roSrv, _, _, _, exports, archive := serverWithGuard(t)
		root := map[string]string{"TIER2_EXPORTS": exports, "TIER3_MASTER_ARCHIVE": archive}[tier]
		locs, err := roSrv.db.Reader.ListStorageLocations(ctx)
		require.NoError(t, err)
		for _, l := range locs {
			if l.RootPath != root {
				continue
			}
			seeded, _ := seedTrio(t, roSrv, l.ID, root, "ACTIVE")
			rr := doRepath(t, roSrv, adminHeaders(), http.MethodPost, "/api/v1/repath/apply", map[string]any{
				"storageLocationId": l.ID,
				"items":             []RepathApplyItemDTO{{NodeID: seeded.ID, From: "inbox/DJI_0001.MP4", To: repathTargetDir + "/DJI_0001.MP4"}},
			})
			assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, rr.Body.String())
			assert.FileExists(t, filepath.Join(root, "inbox", "DJI_0001.MP4"))
		}
	}

	srv.cfg().Authz.Groups = []string{"admins"}
	for name, headers := range map[string]map[string]string{
		"non-admin": {"X-Authentik-Username": "bob", "X-Authentik-Groups": "users"},
		"machine":   {"X-API-Key": routeTestAgentKey},
	} {
		rr := doRepath(t, srv, headers, http.MethodPost, "/api/v1/repath/apply", body)
		assert.Equal(t, http.StatusForbidden, rr.Code, name)
		rr = doRepath(t, srv, headers, http.MethodGet, "/api/v1/repath/status", nil)
		assert.Equal(t, http.StatusForbidden, rr.Code, name)
	}
	assert.FileExists(t, filepath.Join(dir, "inbox", "DJI_0001.MP4"))

	srv.WaitRepath()
	rr = doRepath(t, srv, adminHeaders(), http.MethodPost, "/api/v1/repath/apply", body)
	assert.Equal(t, http.StatusServiceUnavailable, rr.Code, rr.Body.String())
}

// assertNothingMoved checks a rolled-back group: old names only, rows at their
// old paths, empty journal.
func assertNothingMoved(t *testing.T, srv *Server, dir string, nodes ...sqlcgen.MediaNode) {
	t.Helper()
	for _, name := range []string{"DJI_0001.MP4", "DJI_0001.MP4.xmp", "DJI_0001.SRT"} {
		assert.FileExists(t, filepath.Join(dir, "inbox", name))
	}
	for _, before := range nodes {
		after, err := srv.db.Reader.GetMediaNodeByID(context.Background(), before.ID)
		require.NoError(t, err)
		assert.Equal(t, before.FilePath, after.FilePath)
	}
	rows, err := srv.db.Reader.ListRepathMoves(context.Background())
	require.NoError(t, err)
	assert.Empty(t, rows)
}

func TestRepathApply_RollsBackWholeGroup(t *testing.T) {
	t.Parallel()
	// The .SRT sorts last, so the other two already have their new names.
	t.Run("target taken during the move", func(t *testing.T) {
		srv, loc, dir := setupUploadTestArchive(t)
		master, xmp := seedTrio(t, srv, loc.ID, dir, "ACTIVE")
		foreign := filepath.Join(dir, repathTargetDir, "DJI_0001.SRT")
		srv.repath.Link = func(from, to string) error {
			if filepath.Ext(to) == ".SRT" {
				require.NoError(t, os.WriteFile(to, []byte("foreign"), 0o644))
			}
			return srv.guard.Link(from, to)
		}
		st := applyAndWait(t, srv, loc.ID, previewMoves(t, srv, loc.ID))
		assert.Equal(t, 0, st.Moved)
		assert.Equal(t, 3, st.Skipped)
		assertNothingMoved(t, srv, dir, master, xmp)
		got, err := os.ReadFile(foreign)
		require.NoError(t, err)
		assert.Equal(t, "foreign", string(got))
		assert.NoFileExists(t, filepath.Join(dir, repathTargetDir, "DJI_0001.MP4"))
		assert.NoFileExists(t, filepath.Join(dir, repathTargetDir, "DJI_0001.MP4.xmp"))
	})
	t.Run("node trashed during the move", func(t *testing.T) {
		srv, loc, dir := setupUploadTestArchive(t)
		master, xmp := seedTrio(t, srv, loc.ID, dir, "ACTIVE")
		srv.repath.Link = func(from, to string) error {
			if filepath.Ext(to) == ".SRT" {
				_, err := pipeline.TrashAssetQueueRemovals(context.Background(), srv.db, srv.guard, srv.log, master.ID, true, false)
				require.NoError(t, err)
			}
			return srv.guard.Link(from, to)
		}
		st := applyAndWait(t, srv, loc.ID, previewMoves(t, srv, loc.ID))
		assert.Equal(t, 0, st.Moved)
		assert.Equal(t, 3, st.Skipped)
		assertNothingMoved(t, srv, dir, master, xmp)
		assert.NoFileExists(t, filepath.Join(dir, repathTargetDir, "DJI_0001.MP4"))
	})
}

func TestRepathRecoverAtStartup(t *testing.T) {
	t.Parallel()
	for _, stage := range []string{"linked", "committed"} {
		t.Run(stage, func(t *testing.T) {
			srv, loc, dir := setupUploadTestArchive(t)
			ctx := context.Background()
			master, xmp := seedTrio(t, srv, loc.ID, dir, "ACTIVE")
			srv.repath.Fault = func(at string) error {
				if at == stage {
					return errors.New("crash")
				}
				return nil
			}
			applyAndWait(t, srv, loc.ID, previewMoves(t, srv, loc.ID))
			// A killed process never releases its claim on the location.
			require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error { return q.InsertRepathRun(ctx, loc.ID) }))

			require.NoError(t, repath.NewRunner(srv.db, srv.guard, nil, nil, nil).RecoverAtStartup(ctx))
			if stage == "committed" {
				assertTrioMoved(t, srv, dir, master, xmp)
			} else {
				assertNothingMoved(t, srv, dir, master, xmp)
				assert.NoFileExists(t, filepath.Join(dir, repathTargetDir, "DJI_0001.MP4"))
			}
			blocks, err := srv.db.Reader.CountRepathBlocks(ctx, loc.ID)
			require.NoError(t, err)
			assert.Zero(t, blocks)
		})
	}
}

// A file left only under the name its row does not point at, and changed since
// the move started, keeps its journal entry until the operator moves it back.
func TestRepathRecover_KeepsEntryForChangedStrandedFile(t *testing.T) {
	t.Parallel()
	for _, stage := range []string{"linked", "committed"} {
		t.Run(stage, func(t *testing.T) {
			srv, loc, dir := setupUploadTestArchive(t)
			ctx := context.Background()
			seedTrio(t, srv, loc.ID, dir, "ACTIVE")
			srv.repath.Fault = func(at string) error {
				if at == stage {
					return errors.New("crash")
				}
				return nil
			}
			applyAndWait(t, srv, loc.ID, previewMoves(t, srv, loc.ID))

			keep := filepath.Join(dir, "inbox", "DJI_0001.MP4")
			drop := filepath.Join(dir, repathTargetDir, "DJI_0001.MP4")
			if stage == "committed" {
				keep, drop = drop, keep
			}
			require.NoError(t, os.Remove(keep))
			require.NoError(t, os.Chtimes(drop, time.Unix(1, 0), time.Unix(1, 0)))

			runner := repath.NewRunner(srv.db, srv.guard, nil, nil, nil)
			require.ErrorContains(t, runner.RecoverAtStartup(ctx), "differs from the journal")
			assert.FileExists(t, drop)
			assert.NoFileExists(t, keep)
			rows, err := srv.db.Reader.ListRepathMoves(ctx)
			require.NoError(t, err)
			assert.Len(t, rows, 1)
			blocks, err := srv.db.Reader.CountRepathBlocks(ctx, loc.ID)
			require.NoError(t, err)
			assert.NotZero(t, blocks)

			require.NoError(t, os.Rename(drop, keep))
			require.NoError(t, runner.RecoverAtStartup(ctx))
			rows, err = srv.db.Reader.ListRepathMoves(ctx)
			require.NoError(t, err)
			assert.Empty(t, rows)
		})
	}
}

func TestRepathApply_IndexedCompanionsMoveAndStayFolded(t *testing.T) {
	t.Parallel()
	srv, loc, dir := setupUploadTestArchive(t)
	ctx := context.Background()
	srv.audit = auditPkg.NewService(srv.db, users.NewService(srv.db))

	master := seedArchiveNode(t, srv, loc.ID, dir, "inbox/DJI_0001.MP4", "ACTIVE", &repathCaptured, "DJI", "Air 3", true)
	srt := seedArchiveNode(t, srv, loc.ID, dir, "inbox/DJI_0001.SRT", "ACTIVE", nil, "", "", true)
	xmp := seedArchiveNode(t, srv, loc.ID, dir, "inbox/DJI_0001.MP4.xmp", "ACTIVE", nil, "", "", true)

	require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		if _, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: master.ID, TargetNodeID: srt.ID, RelationshipType: "PROXY_OF",
			Confidence: 0.95, Tier: 2, Resolver: "filename_stem", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		}); err != nil {
			return err
		}
		_, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: master.ID, TargetNodeID: xmp.ID, RelationshipType: "PROJECT_SIDECAR",
			Confidence: 1.0, Tier: 1, Resolver: "project_sidecar", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	}))

	moves := previewMoves(t, srv, loc.ID)
	require.Len(t, moves, 3)
	st := applyAndWait(t, srv, loc.ID, moves)
	require.Empty(t, st.Error)

	for _, name := range []string{"DJI_0001.MP4", "DJI_0001.SRT", "DJI_0001.MP4.xmp"} {
		assert.FileExists(t, filepath.Join(dir, repathTargetDir, name))
		assert.NoFileExists(t, filepath.Join(dir, "inbox", name))
	}

	gotSrt, err := srv.db.Reader.GetMediaNodeByID(ctx, srt.ID)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, repathTargetDir, "DJI_0001.SRT"), gotSrt.FilePath)
	gotXmp, err := srv.db.Reader.GetMediaNodeByID(ctx, xmp.ID)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, repathTargetDir, "DJI_0001.MP4.xmp"), gotXmp.FilePath)

	// Default asset list folds companions under the parent.
	rr := doRepath(t, srv, adminHeaders(), http.MethodGet, "/api/v1/assets", nil)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var list struct {
		Assets []struct {
			ID int64 `json:"id"`
		} `json:"assets"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &list))
	require.Len(t, list.Assets, 1)
	assert.Equal(t, master.ID, list.Assets[0].ID)
}
