package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/fields"
)

// exportFixture is the two-asset library the export tests share: a Tier-3
// master with every exportable field populated, and a Tier-2 render that is a
// confirmed proxy of it. The paths are fixed strings, not t.TempDir(), because
// the golden CSV contains them and GET /api/v1/export never touches disk.
type exportFixture struct {
	archiveLocationID int64
	exportsLocationID int64
	morningID         int64
	clipID            int64
	morningUUID       string
}

func seedExportFixture(t *testing.T, database *db.DB, userID int64) exportFixture {
	t.Helper()
	ctx := context.Background()
	var fx exportFixture
	fx.morningUUID = "0198ffff-0000-7000-8000-000000000741"
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		archive, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "Master archive", RootPath: "/srv/archive", Tier: "TIER3_MASTER_ARCHIVE",
		})
		if err != nil {
			return err
		}
		exports, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "Exports", RootPath: "/srv/exports", Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		fx.archiveLocationID = archive.ID
		fx.exportsLocationID = exports.ID

		morning, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          fx.morningUUID,
			StorageLocationID: archive.ID,
			FilePath:          "/srv/archive/2026/07/morning.jpg",
			FileName:          "morning.jpg",
			FileExt:           "jpg",
			IndexingStatus:    "INDEXED_FULL",
			GraphStatus:       "ROOT",
			LifecycleState:    "ACTIVE",
			CapturedAtUnix:    sql.NullInt64{Int64: 1748764800, Valid: true}, // 2025-06-01T08:00:00Z
			CameraModel:       sql.NullString{String: "SONY ILCE-7M4", Valid: true},
			FilenameStem:      sql.NullString{String: "morning", Valid: true},
		})
		if err != nil {
			return err
		}
		fx.morningID = morning.ID
		clip, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          "0198ffff-0000-7000-8000-000000000742",
			StorageLocationID: exports.ID,
			FilePath:          "/srv/exports/render/clip.mov",
			FileName:          "clip.mov",
			FileExt:           "mov",
			IndexingStatus:    "INDEXED_FULL",
			GraphStatus:       "LINKED",
			LifecycleState:    "ACTIVE",
			CapturedAtUnix:    sql.NullInt64{Int64: 1748856600, Valid: true}, // 2025-06-02T09:30:00Z
			CameraModel:       sql.NullString{String: "GoPro HERO12", Valid: true},
			FilenameStem:      sql.NullString{String: "clip", Valid: true},
		})
		if err != nil {
			return err
		}
		fx.clipID = clip.ID

		for key, value := range map[string]string{
			"EXIF:OffsetTimeOriginal": "+02:00",
			"XMP:Rating":              "3",
			"XMP:Label":               "Red",
			"XMP:Title":               "Golden hour",
			"XMP:Description":         "An older embedded caption",
			"XMP:Creator":             "Jane Doe",
			"XMP:Rights":              "Embedded rights",
		} {
			if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
				NodeID: morning.ID, Source: "exiftool", Key: key, Value: value,
			}); err != nil {
				return err
			}
		}
		if _, err := fields.RefreshEmbeddedTx(ctx, q, []int64{morning.ID}); err != nil {
			return err
		}
		// A person's edits outrank the file's values and are what the export
		// must carry.
		for field, value := range map[string]string{
			fields.Rating:    "5",
			fields.Title:     "Golden hour",
			fields.Caption:   "Seagulls over the harbour, waiting for the ferry.",
			fields.Copyright: "(c) Jane Doe",
		} {
			if _, err := q.UpsertUserAssetField(ctx, sqlcgen.UpsertUserAssetFieldParams{
				NodeID: morning.ID, Field: field, Value: value,
				UserID: sql.NullInt64{Int64: userID, Valid: true},
			}); err != nil {
				return err
			}
		}
		if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: clip.ID, Source: "exiftool", Key: "XMP:Rating", Value: "3",
		}); err != nil {
			return err
		}
		if _, err := fields.RefreshEmbeddedTx(ctx, q, []int64{clip.ID}); err != nil {
			return err
		}
		for _, tag := range []string{"seagull", "harbour"} {
			if _, err := q.InsertAssetTag(ctx, sqlcgen.InsertAssetTagParams{
				NodeID: morning.ID, Tag: tag, Source: "user", CreatedByUserID: userID,
			}); err != nil {
				return err
			}
		}
		if _, err := q.InsertAssetTag(ctx, sqlcgen.InsertAssetTagParams{
			NodeID: clip.ID, Tag: "action", Source: "user", CreatedByUserID: userID,
		}); err != nil {
			return err
		}
		for _, person := range []string{"Ben", "Anna"} {
			if err := q.InsertNodePerson(ctx, sqlcgen.InsertNodePersonParams{
				NodeID: morning.ID, PersonName: person, Source: "immich",
			}); err != nil {
				return err
			}
		}
		if err := q.SetUserNodeLocation(ctx, sqlcgen.SetUserNodeLocationParams{
			NodeID: morning.ID, Lat: 38.7223, Lon: -9.1393,
			CountryCode: "PT", Country: "Portugal", Admin1: "Lisboa", City: "Lisbon",
			GeocoderVersion: 1, SetByUserID: sql.NullInt64{Int64: userID, Valid: true},
		}); err != nil {
			return err
		}
		place, err := q.InsertPlace(ctx, sqlcgen.InsertPlaceParams{
			Name: "Belem Tower", Lat: 38.6916, Lon: -9.2160, RadiusM: 500, CreatedByUserID: userID,
		})
		if err != nil {
			return err
		}
		if err := q.InsertNodePlace(ctx, sqlcgen.InsertNodePlaceParams{NodeID: morning.ID, PlaceID: place.ID}); err != nil {
			return err
		}
		// The render is a confirmed proxy of the archive master, so its
		// master_path in the export comes from this edge.
		if _, err := q.CreateManualMediaEdge(ctx, sqlcgen.CreateManualMediaEdgeParams{
			SourceNodeID: morning.ID, TargetNodeID: clip.ID, RelationshipType: "PROXY_OF",
			ReviewedBy:   sql.NullString{String: "admin", Valid: true},
			ReviewSource: sql.NullString{String: "human", Valid: true},
		}); err != nil {
			return err
		}
		return nil
	}))
	return fx
}

// TestExportMetadataCSVMatchesGolden pins the CSV's column order, effective
// values, UTC and local capture times and master path to a golden file.
func TestExportMetadataCSVMatchesGolden(t *testing.T) {
	t.Parallel()
	srv, database, _, auditSvc := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	adminCookie, adminID := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")
	seedExportFixture(t, database, adminID)

	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/export/metadata.csv?sort=name_asc", adminCookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.True(t, strings.HasPrefix(rr.Header().Get("Content-Type"), "text/csv"), "Content-Type = %q", rr.Header().Get("Content-Type"))
	assert.Contains(t, rr.Header().Get("Content-Disposition"), ".csv")

	golden, err := os.ReadFile(filepath.Join("testdata", "metadata_export.csv"))
	require.NoError(t, err)
	assert.Equal(t, string(golden), rr.Body.String())

	// The export is recorded in the actor audit.
	entries, total, err := auditSvc.ListActivity(ctx, audit.Filter{Event: audit.EventMetadataExported}, 10, 0)
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	require.Len(t, entries, 1)
	assert.Equal(t, "csv", entries[0].ResourceID.String)
	assert.Equal(t, adminID, entries[0].ActorUserID.Int64)
}

// TestExportMetadataCSVHonoursFilters proves a filter narrows the export to
// the same assets the asset list shows, on both the unfiltered and the
// structurally filtered list path.
func TestExportMetadataCSVHonoursFilters(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	handler := srv.Handler()
	adminCookie, adminID := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")
	seedExportFixture(t, database, adminID)

	body := func(query string) string {
		t.Helper()
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/export/metadata.csv?"+query, adminCookie, nil))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		return rr.Body.String()
	}

	lines := func(body string) []string {
		return strings.Split(strings.TrimRight(body, "\n"), "\n")
	}

	// minRating=4 keeps the 5-star master and drops the 3-star render.
	rows := lines(body("minRating=4&sort=name_asc"))
	require.Len(t, rows, 3, "header, the matching asset, the completion marker")
	assert.True(t, strings.HasPrefix(rows[1], "/srv/archive/2026/07/morning.jpg,"), rows[1])
	assert.Equal(t, exportCSVCompletePrefix+": assets=1", rows[2])

	// A structural filter (lifecycleState) takes the filtered query path.
	rows = lines(body("lifecycleState=ACTIVE&sort=name_asc"))
	require.Len(t, rows, 4)
	assert.Equal(t, exportCSVCompletePrefix+": assets=2", rows[3])

	// label is case-insensitive and matches the effective label.
	rows = lines(body("label=red"))
	require.Len(t, rows, 3)
	assert.Equal(t, exportCSVCompletePrefix+": assets=1", rows[2])

	// A filter that matches nothing exports the header and the marker.
	rows = lines(body("minRating=1&label=Blue"))
	require.Len(t, rows, 2)
	assert.Equal(t, strings.Join(exportCSVHeader, ","), rows[0])
	assert.Equal(t, exportCSVCompletePrefix+": assets=0", rows[1])

	// An invalid filter is rejected before anything streams.
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/export/metadata.csv?capturedFrom=yesterday", adminCookie, nil))
	assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, rr.Body.String())
}

// TestExportMetadataSelectionExportsExactlyThoseAssets covers the ids=
// selection the asset list's export menu sends for a page selection.
func TestExportMetadataSelectionExportsExactlyThoseAssets(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	handler := srv.Handler()
	adminCookie, adminID := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")
	fx := seedExportFixture(t, database, adminID)

	rr := httptest.NewRecorder()
	path := fmt.Sprintf("/api/v1/export/metadata.csv?ids=%d,%d,999999", fx.clipID, fx.morningID)
	handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, path, adminCookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	rows := strings.Split(strings.TrimRight(rr.Body.String(), "\n"), "\n")
	require.Len(t, rows, 4, "header, the two selected assets (the unknown id is skipped), the completion marker")
	// The selection keeps the caller's order.
	assert.True(t, strings.HasPrefix(rows[1], "/srv/exports/render/clip.mov,"), rows[1])
	assert.Equal(t, exportCSVCompletePrefix+": assets=2", rows[3])

	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/export/metadata.csv?ids=abc", adminCookie, nil))
	assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, rr.Body.String())
}

// TestExportMetadataXMPRoundTripsThroughExiftool writes the ZIP out, parses
// every entry with the real exiftool (skipped when it is not installed) and
// checks the rating, keywords and caption come back unchanged.
func TestExportMetadataXMPRoundTripsThroughExiftool(t *testing.T) {
	t.Parallel()
	exiftoolPath, err := exec.LookPath("exiftool")
	if err != nil {
		t.Skip("exiftool not installed, skipping")
	}
	srv, database, _, _ := newMCPReviewServer(t)
	handler := srv.Handler()
	adminCookie, adminID := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")
	fx := seedExportFixture(t, database, adminID)

	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/export/metadata.zip?sort=name_asc", adminCookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Equal(t, "application/zip", rr.Header().Get("Content-Type"))

	zr, err := zip.NewReader(bytes.NewReader(rr.Body.Bytes()), int64(rr.Body.Len()))
	require.NoError(t, err)
	names := make([]string, len(zr.File))
	entries := map[string][]byte{}
	for i, f := range zr.File {
		names[i] = f.Name
		rc, err := f.Open()
		require.NoError(t, err)
		var buf bytes.Buffer
		_, err = buf.ReadFrom(rc)
		require.NoError(t, err)
		require.NoError(t, rc.Close())
		entries[f.Name] = buf.Bytes()
	}
	assert.ElementsMatch(t, []string{"2026/07/morning.jpg.xmp", "render/clip.mov.xmp"}, names)

	morning, ok := entries["2026/07/morning.jpg.xmp"]
	require.True(t, ok)
	// The provenance marker is defined here and reused by the sidecar
	// write-back (issue #745).
	assert.Contains(t, string(morning), `branchdam:marker="branchdam/metadata-v1"`)
	assert.Contains(t, string(morning), `branchdam:nodeId="`+fmt.Sprint(fx.morningID)+`"`)
	assert.Contains(t, string(morning), `branchdam:nodeUuid="`+fx.morningUUID+`"`)

	dir := t.TempDir()
	path := filepath.Join(dir, "morning.xmp")
	require.NoError(t, os.WriteFile(path, morning, 0o644))
	out, err := exec.Command(exiftoolPath, "-j", path).Output()
	require.NoError(t, err, "exiftool failed")
	var parsed []map[string]any
	require.NoError(t, json.Unmarshal(out, &parsed))
	require.Len(t, parsed, 1)
	got := parsed[0]

	assert.EqualValues(t, 5, got["Rating"])
	assert.Equal(t, "Seagulls over the harbour, waiting for the ferry.", got["Description"])
	assert.Equal(t, "Golden hour", got["Title"])
	assert.Equal(t, "Red", got["Label"])
	assert.Equal(t, "Jane Doe", got["Creator"])
	assert.Equal(t, "(c) Jane Doe", got["Rights"])
	assert.ElementsMatch(t, []any{"harbour", "seagull"}, got["Subject"])
	assert.ElementsMatch(t, []any{"Anna", "Ben"}, got["PersonInImage"])
	assert.Equal(t, "Lisbon", got["City"])
	assert.Equal(t, "Portugal", got["Country"])
}

// TestExportMetadataStopsOnShutdown backs the same hazard handleEvents covers
// for SSE: http.Server.Shutdown does not cancel in-flight request contexts, so
// a streamed export paging a large library would keep going until the shutdown
// timeout expired and then read from a closing DB. The stream must end between
// pages instead -- still visibly truncated, so a short export never passes for
// a complete one.
func TestExportMetadataStopsOnShutdown(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	handler := srv.Handler()
	adminCookie, adminID := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")
	seedExportFixture(t, database, adminID)

	shutdown := make(chan struct{})
	close(shutdown)
	srv.shutdown = shutdown

	t.Run("csv", func(t *testing.T) {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/export/metadata.csv?sort=name_asc", adminCookie, nil))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		assert.True(t, strings.HasPrefix(rr.Body.String(), strings.Join(exportCSVHeader, ",")+"\n"), rr.Body.String())
		assert.NotContains(t, rr.Body.String(), exportCSVCompletePrefix,
			"a shutdown-truncated export must not claim to be complete")
	})

	t.Run("zip", func(t *testing.T) {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/export/metadata.zip?sort=name_asc", adminCookie, nil))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		_, err := zip.NewReader(bytes.NewReader(rr.Body.Bytes()), int64(rr.Body.Len()))
		assert.Error(t, err, "an archive cut off by shutdown must not parse as a complete zip")
	})
}

// deadlineRecordingWriter is an http.ResponseWriter that records the write
// deadlines a handler sets on it, along with how many body bytes had been
// written at each point. It lets a test prove a streamed handler opted out of
// the server's absolute http.Server.WriteTimeout without waiting for a real
// connection to time out, and that it did so before the first byte.
type deadlineRecordingWriter struct {
	http.ResponseWriter
	deadlines     []time.Time
	deadlineBytes []int64
	bytesWritten  int64
}

func (d *deadlineRecordingWriter) SetWriteDeadline(deadline time.Time) error {
	d.deadlines = append(d.deadlines, deadline)
	d.deadlineBytes = append(d.deadlineBytes, d.bytesWritten)
	return nil
}

func (d *deadlineRecordingWriter) Write(p []byte) (int, error) {
	n, err := d.ResponseWriter.Write(p)
	d.bytesWritten += int64(n)
	return n, err
}

// TestExportMetadataStreamsOutliveWriteTimeout pins the fix for exports being
// cut off at http.Server.WriteTimeout (15s by default, one absolute deadline
// for the whole response that flushing does not extend). A large export runs
// longer than that in SQLite work alone, so both streaming routes must clear
// the connection's write deadline before their first write; the SSE handler
// (events.go) does the same for the same reason.
func TestExportMetadataStreamsOutliveWriteTimeout(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	handler := srv.Handler()
	adminCookie, adminID := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")
	seedExportFixture(t, database, adminID)

	for _, path := range []string{"/api/v1/export/metadata.csv", "/api/v1/export/metadata.zip"} {
		t.Run(path, func(t *testing.T) {
			w := &deadlineRecordingWriter{ResponseWriter: httptest.NewRecorder()}
			handler.ServeHTTP(w, withSessionCookie(http.MethodGet, path, adminCookie, nil))
			require.NotEmpty(t, w.deadlines, "the export handler did not touch the write deadline")
			assert.True(t, w.deadlines[len(w.deadlines)-1].IsZero(),
				"write deadline = %v, want it cleared", w.deadlines[len(w.deadlines)-1])
		})
	}
}

// TestExportMetadataRefusesAssistants covers the person-only rule: an
// assistant principal has no business taking the library's metadata out.
func TestExportMetadataRefusesAssistants(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	_, adminID := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")
	seedExportFixture(t, database, adminID)

	ctx := auth.WithPrincipal(context.Background(), auth.Principal{
		Kind:          auth.KindUser,
		Name:          "assistant",
		ExternalUID:   "assistant-uid",
		UserID:        adminID,
		AuthProvider:  auth.AuthProviderOAuth,
		Authenticated: true,
	})
	_, err := srv.handleExportMetadataCSV(ctx, &ExportMetadataInput{})
	require.Error(t, err)
	var statusErr huma.StatusError
	require.True(t, errors.As(err, &statusErr))
	assert.Equal(t, http.StatusForbidden, statusErr.GetStatus())
}
