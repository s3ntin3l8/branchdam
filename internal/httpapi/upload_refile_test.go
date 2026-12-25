package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	auditPkg "github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/naming"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/users"
)

var refileUploadTime = time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)

// uploadPath is where the upload engine files name for naming time at.
func uploadPath(at time.Time, name string) string {
	return filepath.FromSlash(naming.RenderPath(naming.DefaultPathTemplate, naming.TemplateVars{
		CapturedAt: at, CameraModel: "unknown_camera", OriginalName: name,
	}))
}

// seedUploaded seeds a node as the upload engine leaves it: placed at the path
// for namedAt, capture time capturedAt, the naming marker set to namedAt and
// the capture-time source recorded (none when source is "").
func seedUploaded(t *testing.T, srv *Server, locID int64, dir, name string, namedAt time.Time, capturedAt int64, source string) sqlcgen.MediaNode {
	t.Helper()
	rel := filepath.ToSlash(uploadPath(namedAt, name))
	return seedUploadedAt(t, srv, locID, dir, rel, namedAt, capturedAt, source)
}

func seedUploadedAt(t *testing.T, srv *Server, locID int64, dir, rel string, namedAt time.Time, capturedAt int64, source string) sqlcgen.MediaNode {
	t.Helper()
	ctx := context.Background()
	node := seedArchiveNode(t, srv, locID, dir, rel, "ACTIVE", &capturedAt, "", "", true)
	require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		n, err := q.RedateUploadedNode(ctx, sqlcgen.RedateUploadedNodeParams{
			ID: node.ID, OldCapturedAtUnix: sql.NullInt64{Int64: capturedAt, Valid: true},
			NewCapturedAtUnix: sql.NullInt64{Int64: capturedAt, Valid: true},
			NewMarkerUnix:     sql.NullInt64{Int64: namedAt.Unix(), Valid: true},
		})
		require.EqualValues(t, 1, n)
		if err != nil || source == "" {
			return err
		}
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: node.ID, Source: "internal", Key: probe.CaptureTimeSourceMetadataKey, Value: source,
		})
	}))
	node, err := srv.db.Reader.GetMediaNodeByID(ctx, node.ID)
	require.NoError(t, err)
	return node
}

func setupRefile(t *testing.T) (*Server, *sqlcgen.StorageLocation, string) {
	t.Helper()
	srv, loc, dir := setupUploadTestArchive(t)
	srv.audit = auditPkg.NewService(srv.db, users.NewService(srv.db))
	return srv, loc, dir
}

type refileResp struct {
	Applied      bool `json:"applied"`
	Redated      int  `json:"redated"`
	Moved        int  `json:"moved"`
	SkippedTotal int  `json:"skippedTotal"`
	More         bool `json:"more"`
	Items        []struct {
		NodeID  int64 `json:"nodeId"`
		Redated bool  `json:"redated"`
		Moves   []struct {
			From string `json:"from"`
			To   string `json:"to"`
		} `json:"moves"`
		OldCapturedAt *int64 `json:"oldCapturedAtUnix"`
		NewCapturedAt *int64 `json:"newCapturedAtUnix"`
	} `json:"items"`
	Skipped []struct {
		NodeID int64  `json:"nodeId"`
		Reason string `json:"reason"`
	} `json:"skipped"`
	Failed []struct {
		NodeID int64  `json:"nodeId"`
		Reason string `json:"reason"`
	} `json:"failed"`
}

func runRefile(t *testing.T, srv *Server, apply bool) refileResp {
	t.Helper()
	rr := doRepath(t, srv, adminHeaders(), http.MethodPost, "/api/v1/maintenance/upload-refile", map[string]any{"apply": apply})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var resp refileResp
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	return resp
}

func nodeMetaValue(t *testing.T, srv *Server, id int64, key string) string {
	t.Helper()
	rows, err := srv.db.Reader.ListNodeMetadata(context.Background(), id)
	require.NoError(t, err)
	for _, r := range rows {
		if r.Key == key {
			return r.Value
		}
	}
	return ""
}

func TestUploadRefile_DryRunChangesNothing(t *testing.T) {
	t.Parallel()
	srv, loc, dir := setupRefile(t)
	node := seedUploaded(t, srv, loc.ID, dir, "IMG-20260812-WA0001.jpg", refileUploadTime, refileUploadTime.Unix(), probe.CaptureSourceUploadTime)
	treeBefore := snapshotTree(t, dir)

	resp := runRefile(t, srv, false)
	require.Len(t, resp.Items, 1)
	assert.False(t, resp.Applied)
	assert.True(t, resp.Items[0].Redated)
	require.Len(t, resp.Items[0].Moves, 1)

	assert.Equal(t, treeBefore, snapshotTree(t, dir))
	after, err := srv.db.Reader.GetMediaNodeByID(context.Background(), node.ID)
	require.NoError(t, err)
	assert.Equal(t, node, after)
	assert.Equal(t, probe.CaptureSourceUploadTime, nodeMetaValue(t, srv, node.ID, probe.CaptureTimeSourceMetadataKey))
	count, err := srv.db.Reader.CountActorAudit(context.Background(), sqlcgen.CountActorAuditParams{Event: auditPkg.EventUploadsRefiled})
	require.NoError(t, err)
	assert.Zero(t, count)
}

func TestUploadRefile_RedatesFromFileNameAndMoves(t *testing.T) {
	t.Parallel()
	srv, loc, dir := setupRefile(t)
	ctx := context.Background()
	name := "IMG-20260812-WA0001.jpg"
	node := seedUploaded(t, srv, loc.ID, dir, name, refileUploadTime, refileUploadTime.Unix(), probe.CaptureSourceUploadTime)
	noDate := seedUploaded(t, srv, loc.ID, dir, "holiday.jpg", refileUploadTime, refileUploadTime.Unix(), probe.CaptureSourceUploadTime)
	// No recorded source at all, captured within seconds of its creation.
	noSource := seedUploaded(t, srv, loc.ID, dir, "VID-20260702-WA0003.mp4", refileUploadTime, node.CreatedAt+2, "")

	resp := runRefile(t, srv, true)
	assert.True(t, resp.Applied)
	assert.Equal(t, 2, resp.Redated)
	assert.Equal(t, 2, resp.Moved)
	assert.Empty(t, resp.Failed)
	require.Len(t, resp.Skipped, 1)
	assert.Equal(t, noDate.ID, resp.Skipped[0].NodeID)
	assert.Equal(t, "no date in file name", resp.Skipped[0].Reason)

	wantAt := time.Date(2026, 8, 12, 12, 0, 0, 0, time.UTC)
	got, err := srv.db.Reader.GetMediaNodeByID(ctx, node.ID)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, uploadPath(wantAt, name)), got.FilePath)
	assert.Equal(t, wantAt.Unix(), got.CapturedAtUnix.Int64)
	assert.Equal(t, wantAt.Unix(), got.UploadCapturedAtUnix.Int64)
	assert.Equal(t, probe.CaptureSourceFilename, nodeMetaValue(t, srv, node.ID, probe.CaptureTimeSourceMetadataKey))
	assert.FileExists(t, got.FilePath)
	assert.NoFileExists(t, node.FilePath)
	assertPathHistory(t, srv.db, node.ID, db.PathOriginRefile, 1)
	// The new folder is August, not the upload month.
	assert.Contains(t, got.FilePath, "2026-08-12")

	gotNS, err := srv.db.Reader.GetMediaNodeByID(ctx, noSource.ID)
	require.NoError(t, err)
	assert.Contains(t, gotNS.FilePath, "2026-07-02")
	assert.Equal(t, probe.CaptureSourceFilename, nodeMetaValue(t, srv, noSource.ID, probe.CaptureTimeSourceMetadataKey))

	// The file without a date stays where it is.
	gotND, err := srv.db.Reader.GetMediaNodeByID(ctx, noDate.ID)
	require.NoError(t, err)
	assert.Equal(t, noDate.FilePath, gotND.FilePath)
	assert.FileExists(t, noDate.FilePath)

	count, err := srv.db.Reader.CountActorAudit(ctx, sqlcgen.CountActorAuditParams{Event: auditPkg.EventUploadsRefiled})
	require.NoError(t, err)
	assert.EqualValues(t, 1, count)

	// A second run finds nothing to change.
	again := runRefile(t, srv, true)
	assert.Empty(t, again.Items)
	assert.Zero(t, again.Redated)
	assert.Zero(t, again.Moved)
}

func TestUploadRefile_ClockOffsetMovesToCorrectedDay(t *testing.T) {
	t.Parallel()
	srv, loc, dir := setupRefile(t)
	ctx := context.Background()
	at := time.Date(2026, 8, 10, 14, 30, 0, 0, time.UTC)
	name := "DSC_0001.jpg"
	node := seedUploaded(t, srv, loc.ID, dir, name, at, at.Unix(), "exif_offset")

	// Untouched, a node whose offset is zero is not listed.
	assert.Empty(t, runRefile(t, srv, false).Items)

	const offset = 10 * 3600 // 14:30 -> 00:30 the next day
	require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.ApplyNodeClockOffset(ctx, sqlcgen.ApplyNodeClockOffsetParams{ID: node.ID, CaptureClockOffsetSeconds: offset})
	}))
	resp := runRefile(t, srv, true)
	assert.Zero(t, resp.Redated)
	assert.Equal(t, 1, resp.Moved)
	got, err := srv.db.Reader.GetMediaNodeByID(ctx, node.ID)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, uploadPath(at.Add(offset*time.Second), name)), got.FilePath)
	assert.Contains(t, got.FilePath, "2026-08-11")
	assert.FileExists(t, got.FilePath)
	// The recorded capture time is untouched; only the folder follows the offset.
	assert.Equal(t, at.Unix(), got.CapturedAtUnix.Int64)
	assert.Empty(t, runRefile(t, srv, false).Items)
}

func TestUploadRefile_NeverMovesScannedFiles(t *testing.T) {
	t.Parallel()
	srv, loc, dir := setupRefile(t)
	at := time.Date(2026, 8, 10, 14, 30, 0, 0, time.UTC).Unix()
	// A scan found this in the user's own folder: no naming marker.
	scanned := seedArchiveNode(t, srv, loc.ID, dir, "My Photos/Trip/IMG_0001.jpg", "ACTIVE", &at, "", "", true)
	waScanned := seedArchiveNode(t, srv, loc.ID, dir, "Whatsapp/IMG-20260812-WA0001.jpg", "ACTIVE", &at, "", "", true)
	treeBefore := snapshotTree(t, dir)

	resp := runRefile(t, srv, true)
	assert.Empty(t, resp.Items)
	assert.Equal(t, treeBefore, snapshotTree(t, dir))
	for _, n := range []sqlcgen.MediaNode{scanned, waScanned} {
		got, err := srv.db.Reader.GetMediaNodeByID(context.Background(), n.ID)
		require.NoError(t, err)
		assert.Equal(t, n.FilePath, got.FilePath)
		assert.Equal(t, n.CapturedAtUnix, got.CapturedAtUnix)
	}
}

func TestUploadRefile_CompanionsMoveAndCollisionsNeverOverwrite(t *testing.T) {
	t.Parallel()
	srv, loc, dir := setupRefile(t)
	ctx := context.Background()
	name := "VID-20260812-WA0001.mp4"
	master := seedUploaded(t, srv, loc.ID, dir, name, refileUploadTime, refileUploadTime.Unix(), probe.CaptureSourceUploadTime)
	oldDir := filepath.Dir(master.FilePath)
	xmp := seedArchiveNode(t, srv, loc.ID, dir, filepath.ToSlash(filepath.Join(filepath.Base(filepath.Dir(oldDir)), filepath.Base(oldDir), name+".xmp")), "ACTIVE", nil, "", "", true)
	require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: master.ID, TargetNodeID: xmp.ID, RelationshipType: "PROJECT_SIDECAR",
			Confidence: 1, Tier: 1, Resolver: "test", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	}))
	wantAt := time.Date(2026, 8, 12, 12, 0, 0, 0, time.UTC)
	targetMaster := filepath.Join(dir, uploadPath(wantAt, name))
	// Something already sits where the master would go.
	require.NoError(t, os.MkdirAll(filepath.Dir(targetMaster), 0o755))
	require.NoError(t, os.WriteFile(targetMaster, []byte("someone else"), 0o644))

	resp := runRefile(t, srv, true)
	assert.Equal(t, 2, resp.Moved)
	assert.Empty(t, resp.Failed)

	b, err := os.ReadFile(targetMaster)
	require.NoError(t, err)
	assert.Equal(t, "someone else", string(b), "an existing file is never overwritten")

	gm, err := srv.db.Reader.GetMediaNodeByID(ctx, master.ID)
	require.NoError(t, err)
	gx, err := srv.db.Reader.GetMediaNodeByID(ctx, xmp.ID)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(filepath.Dir(targetMaster), "VID-20260812-WA0001_1.mp4"), gm.FilePath)
	assert.Equal(t, filepath.Join(filepath.Dir(targetMaster), "VID-20260812-WA0001_1.mp4.xmp"), gx.FilePath)
	// The name and stem columns follow the collision-renamed file.
	assert.Equal(t, "VID-20260812-WA0001_1.mp4", gm.FileName)
	assert.Equal(t, naming.Stem("VID-20260812-WA0001_1.mp4"), gm.FilenameStem.String)
	assert.Equal(t, "VID-20260812-WA0001_1.mp4.xmp", gx.FileName)
	assert.Equal(t, naming.Stem("VID-20260812-WA0001_1.mp4.xmp"), gx.FilenameStem.String)
	assert.FileExists(t, gm.FilePath)
	assert.FileExists(t, gx.FilePath)
	assert.NoFileExists(t, master.FilePath)
	assert.NoFileExists(t, xmp.FilePath)
}

func TestUploadRefile_FailedCommitLeavesFileAtOldPath(t *testing.T) {
	t.Parallel()
	srv, loc, dir := setupRefile(t)
	ctx := context.Background()
	node := seedUploaded(t, srv, loc.ID, dir, "IMG-20260812-WA0001.jpg", refileUploadTime, refileUploadTime.Unix(), probe.CaptureSourceUploadTime)
	srv.uploadRefileFault = func(string) error { return errors.New("injected commit failure") }

	resp := runRefile(t, srv, true)
	assert.Zero(t, resp.Moved)
	assert.Zero(t, resp.Redated)
	require.Len(t, resp.Failed, 1)

	assert.FileExists(t, node.FilePath)
	got, err := srv.db.Reader.GetMediaNodeByID(ctx, node.ID)
	require.NoError(t, err)
	assert.Equal(t, node, got)
	assert.Equal(t, probe.CaptureSourceUploadTime, nodeMetaValue(t, srv, node.ID, probe.CaptureTimeSourceMetadataKey))
	// Nothing was left behind in the target folder (an empty folder may be).
	assert.NoFileExists(t, filepath.Join(dir, uploadPath(time.Date(2026, 8, 12, 12, 0, 0, 0, time.UTC), "IMG-20260812-WA0001.jpg")))
}

func TestUploadRefile_RequiresAdmin(t *testing.T) {
	t.Parallel()
	srv, _, _ := setupRefile(t)
	rr := doRepath(t, srv, nil, http.MethodPost, "/api/v1/maintenance/upload-refile", map[string]any{})
	assert.NotEqual(t, http.StatusOK, rr.Code)
}

func TestUploadRefile_CustomPathUploadIsRedatedButNeverMoved(t *testing.T) {
	t.Parallel()
	srv, loc, dir := setupRefile(t)
	ctx := context.Background()
	// An upload with a chosen RelativePath: uploaded by a user, no naming marker.
	node := seedArchiveNode(t, srv, loc.ID, dir, "Projects/Trip/IMG-20260812-WA0001.jpg", "ACTIVE", nil, "", "", true)
	created := node.CreatedAt
	sys, err := users.NewService(srv.db).EnsureSystemUser(ctx)
	require.NoError(t, err)
	_, err = srv.db.ExecInTx(ctx, `UPDATE media_nodes SET captured_at_unix = ?, uploaded_by_user_id = ? WHERE id = ?`, created, sys.ID, node.ID)
	require.NoError(t, err)

	for i := 0; i < 2; i++ { // a second run must not move it either
		resp := runRefile(t, srv, true)
		assert.Zero(t, resp.Moved)
		assert.Empty(t, resp.Failed)
	}
	got, err := srv.db.Reader.GetMediaNodeByID(ctx, node.ID)
	require.NoError(t, err)
	assert.Equal(t, node.FilePath, got.FilePath)
	assert.FileExists(t, node.FilePath)
	assert.False(t, got.UploadCapturedAtUnix.Valid, "no naming marker is invented")
	assert.Equal(t, time.Date(2026, 8, 12, 12, 0, 0, 0, time.UTC).Unix(), got.CapturedAtUnix.Int64)
}

// seedLegacyUpload seeds a pre-marker engine upload: filed at the path for
// capturedAt, uploaded by a user, no naming marker.
func seedLegacyUpload(t *testing.T, srv *Server, locID int64, dir, name string, capturedAt time.Time, source string) sqlcgen.MediaNode {
	t.Helper()
	ctx := context.Background()
	rel := filepath.ToSlash(uploadPath(capturedAt, name))
	node := seedArchiveNode(t, srv, locID, dir, rel, "ACTIVE", nil, "", "", true)
	sys, err := users.NewService(srv.db).EnsureSystemUser(ctx)
	require.NoError(t, err)
	_, err = srv.db.ExecInTx(ctx, `UPDATE media_nodes SET captured_at_unix = ?, uploaded_by_user_id = ? WHERE id = ?`, capturedAt.Unix(), sys.ID, node.ID)
	require.NoError(t, err)
	if source != "" {
		require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
				NodeID: node.ID, Source: "internal", Key: probe.CaptureTimeSourceMetadataKey, Value: source,
			})
		}))
	}
	got, err := srv.db.Reader.GetMediaNodeByID(ctx, node.ID)
	require.NoError(t, err)
	return got
}

func setOffset(t *testing.T, srv *Server, id int64, offset int64) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.ApplyNodeClockOffset(ctx, sqlcgen.ApplyNodeClockOffsetParams{ID: id, CaptureClockOffsetSeconds: offset})
	}))
}

func TestUploadRefile_LegacyUploadWithDayCrossingOffsetIsStillRedatedAndMoved(t *testing.T) {
	t.Parallel()
	srv, loc, dir := setupRefile(t)
	ctx := context.Background()
	name := "IMG-20260812-WA0001.jpg"
	node := seedLegacyUpload(t, srv, loc.ID, dir, name, refileUploadTime, probe.CaptureSourceUploadTime)
	setOffset(t, srv, node.ID, 20*3600) // the upload day crosses into 12-19

	resp := runRefile(t, srv, true)
	assert.Equal(t, 1, resp.Redated)
	assert.Equal(t, 1, resp.Moved)
	got, err := srv.db.Reader.GetMediaNodeByID(ctx, node.ID)
	require.NoError(t, err)
	want := time.Date(2026, 8, 12, 12, 0, 0, 0, time.UTC)
	assert.Equal(t, filepath.Join(dir, uploadPath(want.Add(20*time.Hour), name)), got.FilePath)
	assert.FileExists(t, got.FilePath)
	assert.Empty(t, runRefile(t, srv, false).Items)
}

func TestUploadRefile_LegacyExifUploadMovesAfterOffsetChange(t *testing.T) {
	t.Parallel()
	srv, loc, dir := setupRefile(t)
	ctx := context.Background()
	at := time.Date(2026, 8, 10, 14, 30, 0, 0, time.UTC)
	name := "DSC_0001.jpg"
	node := seedLegacyUpload(t, srv, loc.ID, dir, name, at, "exif_offset")
	assert.Empty(t, runRefile(t, srv, false).Items)
	setOffset(t, srv, node.ID, 10*3600)

	resp := runRefile(t, srv, true)
	assert.Zero(t, resp.Redated)
	assert.Equal(t, 1, resp.Moved)
	got, err := srv.db.Reader.GetMediaNodeByID(ctx, node.ID)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, uploadPath(at.Add(10*time.Hour), name)), got.FilePath)
	assert.Empty(t, runRefile(t, srv, false).Items)
}
