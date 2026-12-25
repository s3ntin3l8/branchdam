package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	auditPkg "github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/users"
)

// setupCaptureTime is setupRefile with the attribution a person's write needs.
func setupCaptureTime(t *testing.T) (*Server, *sqlcgen.StorageLocation, string) {
	t.Helper()
	srv, loc, dir := setupRefile(t)
	srv.attribution = users.NewService(srv.db)
	return srv, loc, dir
}

type captureTimeResp struct {
	CapturedAtUnix      *int64 `json:"capturedAtUnix"`
	CaptureTimeSource   string `json:"captureTimeSource"`
	CaptureUtcOffsetMin *int64 `json:"captureUtcOffsetMin"`
	Moved               bool   `json:"moved"`
	FilePath            string `json:"filePath"`
	MoveNote            string `json:"moveNote"`
}

func putCaptureTime(t *testing.T, srv *Server, id int64, at string) (*captureTimeResp, int) {
	t.Helper()
	rr := doRepath(t, srv, adminHeaders(), http.MethodPut, fmt.Sprintf("/api/v1/assets/%d/capture-time", id), map[string]any{"capturedAt": at})
	var resp captureTimeResp
	if rr.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	}
	return &resp, rr.Code
}

func deleteCaptureTime(t *testing.T, srv *Server, id int64) (*captureTimeResp, int) {
	t.Helper()
	rr := doRepath(t, srv, adminHeaders(), http.MethodDelete, fmt.Sprintf("/api/v1/assets/%d/capture-time", id), nil)
	var resp captureTimeResp
	if rr.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	}
	return &resp, rr.Code
}

func TestCaptureTime_PutSetsTimeOffsetAndSourceAndDeleteRestores(t *testing.T) {
	t.Parallel()
	srv, loc, dir := setupCaptureTime(t)
	ctx := context.Background()
	original := time.Date(2026, 8, 12, 12, 0, 0, 0, time.UTC)
	node := seedUploaded(t, srv, loc.ID, dir, "scan.jpg", original, original.Unix(), probe.CaptureSourceExifLocal)
	require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.SetNodeCaptureUTCOffset(ctx, sqlcgen.SetNodeCaptureUTCOffsetParams{ID: node.ID, CaptureUtcOffsetMin: sql.NullInt64{Int64: 60, Valid: true}})
	}))
	setOffset(t, srv, node.ID, 30)

	want := time.Date(2019, 3, 4, 10, 30, 0, 0, time.FixedZone("", 2*3600))
	resp, code := putCaptureTime(t, srv, node.ID, "2019-03-04T10:30:00+02:00")
	require.Equal(t, http.StatusOK, code)
	require.NotNil(t, resp.CapturedAtUnix)
	assert.Equal(t, want.Unix(), *resp.CapturedAtUnix)
	assert.Equal(t, probe.CaptureSourceUser, resp.CaptureTimeSource)
	require.NotNil(t, resp.CaptureUtcOffsetMin)
	assert.EqualValues(t, 120, *resp.CaptureUtcOffsetMin)

	got, err := srv.db.Reader.GetMediaNodeByID(ctx, node.ID)
	require.NoError(t, err)
	assert.Equal(t, want.Unix(), got.CapturedAtUnix.Int64)
	assert.EqualValues(t, 120, got.CaptureUtcOffsetMin.Int64)
	assert.Zero(t, got.CaptureClockOffsetSeconds, "the typed time is the true time")
	assert.Equal(t, want.Unix(), got.CapturedAtCorrectedUnix.Int64)
	assert.Equal(t, probe.CaptureSourceUser, nodeMetaValue(t, srv, node.ID, probe.CaptureTimeSourceMetadataKey))
	assert.Equal(t, fmt.Sprint(original.Unix()), nodeMetaValue(t, srv, node.ID, capturePreviousTimeKey))
	assert.Equal(t, probe.CaptureSourceExifLocal, nodeMetaValue(t, srv, node.ID, capturePreviousSourceKey))
	count, err := srv.db.Reader.CountActorAudit(ctx, sqlcgen.CountActorAuditParams{Event: auditPkg.EventCaptureTimeSet})
	require.NoError(t, err)
	assert.EqualValues(t, 1, count)

	// A second edit keeps the memory of the file's own time.
	_, code = putCaptureTime(t, srv, node.ID, "2019-03-05T10:30:00+02:00")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, fmt.Sprint(original.Unix()), nodeMetaValue(t, srv, node.ID, capturePreviousTimeKey))
	assert.Equal(t, probe.CaptureSourceExifLocal, nodeMetaValue(t, srv, node.ID, capturePreviousSourceKey))

	resp, code = deleteCaptureTime(t, srv, node.ID)
	require.Equal(t, http.StatusOK, code)
	require.NotNil(t, resp.CapturedAtUnix)
	assert.Equal(t, original.Unix(), *resp.CapturedAtUnix)
	assert.Equal(t, probe.CaptureSourceExifLocal, resp.CaptureTimeSource)
	got, err = srv.db.Reader.GetMediaNodeByID(ctx, node.ID)
	require.NoError(t, err)
	assert.Equal(t, original.Unix(), got.CapturedAtUnix.Int64)
	assert.Equal(t, probe.CaptureSourceExifLocal, nodeMetaValue(t, srv, node.ID, probe.CaptureTimeSourceMetadataKey))
	assert.Empty(t, nodeMetaValue(t, srv, node.ID, capturePreviousTimeKey))
	assert.Empty(t, nodeMetaValue(t, srv, node.ID, capturePreviousSourceKey))
	count, err = srv.db.Reader.CountActorAudit(ctx, sqlcgen.CountActorAuditParams{Event: auditPkg.EventCaptureTimeReset})
	require.NoError(t, err)
	assert.EqualValues(t, 1, count)

	// Nothing hand-set is left to reset.
	_, code = deleteCaptureTime(t, srv, node.ID)
	assert.Equal(t, http.StatusNotFound, code)
}

func TestCaptureTime_ResetRestoresAnAbsentTimeAndSource(t *testing.T) {
	t.Parallel()
	srv, loc, dir := setupCaptureTime(t)
	ctx := context.Background()
	node := seedArchiveNode(t, srv, loc.ID, dir, "Scans/old.jpg", "ACTIVE", nil, "", "", true)
	_, code := putCaptureTime(t, srv, node.ID, "1999-12-31T23:00:00Z")
	require.Equal(t, http.StatusOK, code)

	resp, code := deleteCaptureTime(t, srv, node.ID)
	require.Equal(t, http.StatusOK, code)
	assert.Nil(t, resp.CapturedAtUnix)
	assert.Empty(t, resp.CaptureTimeSource)
	got, err := srv.db.Reader.GetMediaNodeByID(ctx, node.ID)
	require.NoError(t, err)
	assert.False(t, got.CapturedAtUnix.Valid)
	assert.Empty(t, nodeMetaValue(t, srv, node.ID, probe.CaptureTimeSourceMetadataKey))
}

func TestCaptureTime_RejectsDevicesAndImplausibleTimes(t *testing.T) {
	t.Parallel()
	srv, loc, dir := setupCaptureTime(t)
	node := seedArchiveNode(t, srv, loc.ID, dir, "Scans/a.jpg", "ACTIVE", nil, "", "", true)

	device := auth.WithPrincipal(context.Background(), auth.Principal{Kind: auth.KindMachine, Name: "phone", Authenticated: true})
	var in PutCaptureTimeInput
	in.ID = node.ID
	in.Body.CapturedAt = "2020-01-01T00:00:00Z"
	_, err := srv.handlePutCaptureTime(device, &in)
	var se huma.StatusError
	require.True(t, errors.As(err, &se))
	assert.Equal(t, http.StatusForbidden, se.GetStatus())
	_, err = srv.handleDeleteCaptureTime(device, &AssetPathInput{ID: node.ID})
	require.True(t, errors.As(err, &se))
	assert.Equal(t, http.StatusForbidden, se.GetStatus())

	future := time.Now().Add(26 * time.Hour).UTC().Format(time.RFC3339)
	soon := time.Now().Add(2 * time.Hour).UTC().Format(time.RFC3339)
	for _, at := range []string{"1825-12-31T23:59:59Z", "1700-01-01T00:00:00Z", future, "2020-01-01", "yesterday", "2020-01-01T00:00:00"} {
		_, code := putCaptureTime(t, srv, node.ID, at)
		assert.Equal(t, http.StatusUnprocessableEntity, code, at)
	}
	_, code := putCaptureTime(t, srv, node.ID, soon)
	assert.Equal(t, http.StatusOK, code, "a few hours ahead covers a clock in another zone")
	_, code = putCaptureTime(t, srv, node.ID, "1826-01-01T00:00:00Z")
	assert.Equal(t, http.StatusOK, code)

	rr := doRepath(t, srv, nil, http.MethodPut, fmt.Sprintf("/api/v1/assets/%d/capture-time", node.ID), map[string]any{"capturedAt": "2020-01-01T00:00:00Z"})
	assert.NotEqual(t, http.StatusOK, rr.Code)
}

func TestCaptureTime_MovesAnEnginePlacedUploadWithItsCompanions(t *testing.T) {
	t.Parallel()
	srv, loc, dir := setupCaptureTime(t)
	ctx := context.Background()
	name := "VID-0001.mp4"
	uploaded := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	master := seedUploaded(t, srv, loc.ID, dir, name, uploaded, uploaded.Unix(), probe.CaptureSourceUploadTime)
	oldDir := filepath.Dir(master.FilePath)
	rel, err := filepath.Rel(dir, oldDir)
	require.NoError(t, err)
	xmp := seedArchiveNode(t, srv, loc.ID, dir, filepath.ToSlash(filepath.Join(rel, name+".xmp")), "ACTIVE", nil, "", "", true)
	require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: master.ID, TargetNodeID: xmp.ID, RelationshipType: "PROJECT_SIDECAR",
			Confidence: 1, Tier: 1, Resolver: "test", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	}))

	resp, code := putCaptureTime(t, srv, master.ID, "2021-06-05T20:15:00Z")
	require.Equal(t, http.StatusOK, code)
	assert.True(t, resp.Moved)
	wantDir := filepath.Dir(filepath.Join(dir, uploadPath(time.Date(2021, 6, 5, 20, 15, 0, 0, time.UTC), name)))
	assert.Equal(t, filepath.Join(wantDir, name), resp.FilePath)
	assert.FileExists(t, filepath.Join(wantDir, name))
	assert.FileExists(t, filepath.Join(wantDir, name+".xmp"))
	assert.NoFileExists(t, master.FilePath)
	assert.NoFileExists(t, xmp.FilePath)
	gm, err := srv.db.Reader.GetMediaNodeByID(ctx, master.ID)
	require.NoError(t, err)
	assert.Equal(t, resp.FilePath, gm.FilePath)
	gx, err := srv.db.Reader.GetMediaNodeByID(ctx, xmp.ID)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(wantDir, name+".xmp"), gx.FilePath)

	// Resetting brings the folder back to the restored time's.
	resp, code = deleteCaptureTime(t, srv, master.ID)
	require.Equal(t, http.StatusOK, code)
	assert.True(t, resp.Moved)
	assert.Equal(t, master.FilePath, resp.FilePath)
	assert.FileExists(t, master.FilePath)
	assert.FileExists(t, xmp.FilePath)
}

func TestCaptureTime_NeverMovesAScannedFile(t *testing.T) {
	t.Parallel()
	srv, loc, dir := setupCaptureTime(t)
	ctx := context.Background()
	at := time.Date(2026, 8, 10, 14, 30, 0, 0, time.UTC).Unix()
	scanned := seedArchiveNode(t, srv, loc.ID, dir, "My Photos/Trip/IMG_0001.jpg", "ACTIVE", &at, "", "", true)

	resp, code := putCaptureTime(t, srv, scanned.ID, "2015-01-02T03:04:05Z")
	require.Equal(t, http.StatusOK, code)
	assert.False(t, resp.Moved)
	assert.Empty(t, resp.FilePath)
	got, err := srv.db.Reader.GetMediaNodeByID(ctx, scanned.ID)
	require.NoError(t, err)
	assert.Equal(t, scanned.FilePath, got.FilePath)
	assert.FileExists(t, scanned.FilePath)
	assert.Equal(t, time.Date(2015, 1, 2, 3, 4, 5, 0, time.UTC).Unix(), got.CapturedAtUnix.Int64)
}

func TestCaptureTime_FailedMoveKeepsTheDateAndTheFile(t *testing.T) {
	t.Parallel()
	srv, loc, dir := setupCaptureTime(t)
	ctx := context.Background()
	uploaded := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	node := seedUploaded(t, srv, loc.ID, dir, "IMG-0002.jpg", uploaded, uploaded.Unix(), probe.CaptureSourceUploadTime)
	srv.uploadRefileFault = func(string) error { return errors.New("injected commit failure") }

	resp, code := putCaptureTime(t, srv, node.ID, "2021-06-05T20:15:00Z")
	require.Equal(t, http.StatusOK, code)
	assert.False(t, resp.Moved)
	assert.NotEmpty(t, resp.MoveNote)
	require.NotNil(t, resp.CapturedAtUnix)
	assert.Equal(t, time.Date(2021, 6, 5, 20, 15, 0, 0, time.UTC).Unix(), *resp.CapturedAtUnix)

	got, err := srv.db.Reader.GetMediaNodeByID(ctx, node.ID)
	require.NoError(t, err)
	assert.Equal(t, node.FilePath, got.FilePath, "the row still names the file where it is")
	assert.FileExists(t, node.FilePath)
	assert.Equal(t, probe.CaptureSourceUser, nodeMetaValue(t, srv, node.ID, probe.CaptureTimeSourceMetadataKey))
	_, err = os.Stat(filepath.Join(dir, uploadPath(time.Date(2021, 6, 5, 20, 15, 0, 0, time.UTC), "IMG-0002.jpg")))
	assert.True(t, errors.Is(err, os.ErrNotExist), "nothing is left in the target folder")
}

func TestCaptureTime_UploadFixerLeavesAHandSetTimeAlone(t *testing.T) {
	t.Parallel()
	srv, loc, dir := setupCaptureTime(t)
	ctx := context.Background()
	uploaded := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	node := seedUploaded(t, srv, loc.ID, dir, "IMG-20260812-WA0001.jpg", uploaded, uploaded.Unix(), probe.CaptureSourceUploadTime)
	srv.uploadRefileFault = func(string) error { return errors.New("no move now") }
	_, code := putCaptureTime(t, srv, node.ID, "2021-06-05T20:15:00Z")
	require.Equal(t, http.StatusOK, code)
	srv.uploadRefileFault = nil

	// The maintenance run may re-file it, but never re-dates it from the file name.
	resp := runRefile(t, srv, true)
	assert.Zero(t, resp.Redated)
	got, err := srv.db.Reader.GetMediaNodeByID(ctx, node.ID)
	require.NoError(t, err)
	assert.Equal(t, time.Date(2021, 6, 5, 20, 15, 0, 0, time.UTC).Unix(), got.CapturedAtUnix.Int64)
	assert.Equal(t, probe.CaptureSourceUser, nodeMetaValue(t, srv, node.ID, probe.CaptureTimeSourceMetadataKey))
}

func TestCaptureTime_MovesALegacyUploadWithoutANamingMarker(t *testing.T) {
	t.Parallel()
	srv, loc, dir := setupCaptureTime(t)
	ctx := context.Background()
	name := "VID-0002.mp4"
	uploaded := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	master := seedUploaded(t, srv, loc.ID, dir, name, uploaded, uploaded.Unix(), probe.CaptureSourceUploadTime)
	sys, err := users.NewService(srv.db).EnsureSystemUser(ctx)
	require.NoError(t, err)
	// A pre-marker upload: same folder, no naming marker.
	require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		n, err := q.RedateUploadedNode(ctx, sqlcgen.RedateUploadedNodeParams{
			ID: master.ID, OldCapturedAtUnix: master.CapturedAtUnix, NewCapturedAtUnix: master.CapturedAtUnix,
		})
		require.EqualValues(t, 1, n)
		if err != nil {
			return err
		}
		// A legacy upload is still attributed to its uploader, which is what
		// makes it a candidate without the marker.
		_, err = q.BackfillMediaNodeUploader(ctx, sqlcgen.BackfillMediaNodeUploaderParams{ID: master.ID, UploadedByUserID: sql.NullInt64{Int64: sys.ID, Valid: true}})
		return err
	}))

	resp, code := putCaptureTime(t, srv, master.ID, "2021-06-05T20:15:00Z")
	require.Equal(t, http.StatusOK, code)
	assert.True(t, resp.Moved, "note: %s", resp.MoveNote)
	wantDir := filepath.Dir(filepath.Join(dir, uploadPath(time.Date(2021, 6, 5, 20, 15, 0, 0, time.UTC), name)))
	assert.FileExists(t, filepath.Join(wantDir, name))
	assert.NoFileExists(t, master.FilePath)
}

func TestCaptureTime_NeverMovesALegacyUploadInACustomFolder(t *testing.T) {
	t.Parallel()
	srv, loc, dir := setupCaptureTime(t)
	ctx := context.Background()
	uploaded := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	node := seedUploadedAt(t, srv, loc.ID, dir, "Custom/Place/VID-0003.mp4", uploaded, uploaded.Unix(), probe.CaptureSourceUploadTime)
	sys, err := users.NewService(srv.db).EnsureSystemUser(ctx)
	require.NoError(t, err)
	// Pre-marker upload in a folder the template would not produce.
	require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		if _, err := q.RedateUploadedNode(ctx, sqlcgen.RedateUploadedNodeParams{
			ID: node.ID, OldCapturedAtUnix: node.CapturedAtUnix, NewCapturedAtUnix: node.CapturedAtUnix,
		}); err != nil {
			return err
		}
		_, err = q.BackfillMediaNodeUploader(ctx, sqlcgen.BackfillMediaNodeUploaderParams{ID: node.ID, UploadedByUserID: sql.NullInt64{Int64: sys.ID, Valid: true}})
		return err
	}))
	before, err := srv.db.Reader.GetMediaNodeByID(ctx, node.ID)
	require.NoError(t, err)
	require.False(t, before.UploadCapturedAtUnix.Valid, "precondition: no naming marker")

	resp, code := putCaptureTime(t, srv, node.ID, "2021-06-05T20:15:00Z")
	require.Equal(t, http.StatusOK, code)
	assert.False(t, resp.Moved)
	got, err := srv.db.Reader.GetMediaNodeByID(ctx, node.ID)
	require.NoError(t, err)
	assert.False(t, got.UploadCapturedAtUnix.Valid, "a custom folder is never stamped")
	assert.Equal(t, node.FilePath, got.FilePath)
	assert.FileExists(t, node.FilePath)

	runRefile(t, srv, true)
	got, err = srv.db.Reader.GetMediaNodeByID(ctx, node.ID)
	require.NoError(t, err)
	assert.Equal(t, node.FilePath, got.FilePath, "the maintenance run leaves it alone too")
	assert.FileExists(t, node.FilePath)
}

func TestCaptureTime_NonAdminPersonMayEdit(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	bobCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "bob", false, "local")
	var nodeID int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "n", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS"})
		if err != nil {
			return err
		}
		node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "0198abab-0000-7000-8000-000000000002", StorageLocationID: loc.ID,
			FilePath: "/archive/b.jpg", FileName: "b.jpg", FileExt: "jpg",
			IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		nodeID = node.ID
		return err
	}))
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPut, fmt.Sprintf("/api/v1/assets/%d/capture-time", nodeID), bobCookie,
		[]byte(`{"capturedAt":"2020-01-01T10:00:00Z"}`)))
	require.Equal(t, http.StatusOK, rr.Code, "non-admin put: %s", rr.Body.String())
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodDelete, fmt.Sprintf("/api/v1/assets/%d/capture-time", nodeID), bobCookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, "non-admin delete: %s", rr.Body.String())
}
