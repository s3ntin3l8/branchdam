package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

// TestLoadTagSetReadsNodeMetadataRows covers finding F's "loadTagSet remains
// untested" gap for its primary path: every tag loadTagSet reads out of
// node_metadata (not just the captured_at_unix fallback below), including
// the GPS float-parse branches, and that a non-exiftool-sourced row for the
// same key is ignored rather than silently overriding the exiftool value.
func TestLoadTagSetReadsNodeMetadataRows(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "loadtagset-metadata.db")
	database, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	ctx := context.Background()
	var node sqlcgen.MediaNode
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "loadtagset-metadata", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		hash := "eeeeeeeeeeeeeeee"
		node, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-loadtagset-metadata", StorageLocationID: loc.ID, FilePath: "/metadata/shot.jpg",
			FileName: "shot.jpg", FileExt: "jpg", SizeBytes: 1, MtimeUnix: time.Now().Unix(), FastHash: &hash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
			CameraModel: sql.NullString{String: "ILCE-7M4", Valid: true},
		})
		if err != nil {
			return err
		}
		for _, kv := range []struct{ source, key, value string }{
			{"exiftool", "EXIF:Make", "SONY"},
			{"exiftool", "EXIF:LensModel", "FE 24-70mm F2.8 GM"},
			{"exiftool", "EXIF:SerialNumber", "1234567"},
			{"exiftool", "EXIF:DateTimeOriginal", "2024:01:01 12:34:56"},
			{"exiftool", "EXIF:OffsetTimeOriginal", "+02:00"},
			{"exiftool", "Composite:GPSLatitude", "48.858222"},
			{"exiftool", "Composite:GPSLongitude", "2.2945"},
			// A non-exiftool row for a key exiftool also supplies must be
			// ignored, not override the exiftool value.
			{"internal", "EXIF:Make", "WRONG-SOURCE"},
		} {
			if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
				NodeID: node.ID, Source: kv.source, Key: kv.key, Value: kv.value,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	ts, err := loadTagSet(context.Background(), database.Reader, node)
	if err != nil {
		t.Fatalf("loadTagSet: %v", err)
	}
	if ts.Make != "SONY" {
		t.Errorf("Make = %q, want SONY (the exiftool-sourced row, not the heuristic one)", ts.Make)
	}
	if ts.LensModel != "FE 24-70mm F2.8 GM" {
		t.Errorf("LensModel = %q, want FE 24-70mm F2.8 GM", ts.LensModel)
	}
	if ts.SerialNumber != "1234567" {
		t.Errorf("SerialNumber = %q, want 1234567", ts.SerialNumber)
	}
	if ts.DateTimeOriginal != "2024:01:01 12:34:56" {
		t.Errorf("DateTimeOriginal = %q, want 2024:01:01 12:34:56 (node_metadata value, not the captured_at_unix fallback)", ts.DateTimeOriginal)
	}
	if ts.OffsetTimeOriginal != "+02:00" {
		t.Errorf("OffsetTimeOriginal = %q, want +02:00", ts.OffsetTimeOriginal)
	}
	if ts.GPSLatitude == nil || *ts.GPSLatitude != 48.858222 {
		t.Errorf("GPSLatitude = %v, want 48.858222", ts.GPSLatitude)
	}
	if ts.GPSLongitude == nil || *ts.GPSLongitude != 2.2945 {
		t.Errorf("GPSLongitude = %v, want 2.2945", ts.GPSLongitude)
	}
	if ts.Model != "ILCE-7M4" {
		t.Errorf("Model = %q, want ILCE-7M4 (from the promoted camera_model column, not node_metadata)", ts.Model)
	}
	if ts.Identifier != node.NodeUuid {
		t.Errorf("Identifier = %q, want %q (always the node's own uuid)", ts.Identifier, node.NodeUuid)
	}
}

// TestLoadTagSetCapturedAtUnixFallbackEmitsExplicitUTCOffset covers finding
// G directly against loadTagSet: a node with no node_metadata rows for
// EXIF:DateTimeOriginal (a catalog indexed before #54 allowlisted the tag)
// must fall back to the promoted captured_at_unix column, and that fallback
// must pair the UTC-formatted wall clock with an explicit +00:00 offset --
// not a bare, offset-less string that exiftool would misread as local time.
func TestLoadTagSetCapturedAtUnixFallbackEmitsExplicitUTCOffset(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "loadtagset-fallback.db")
	database, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	// The instant this stands in for is 2024-01-01 12:34:56 +02:00 -- i.e.
	// 2024-01-01 10:34:56 UTC. captured_at_unix only ever stores the
	// absolute instant (see probe.capturedAt), never the original offset.
	captured := time.Date(2024, 1, 1, 10, 34, 56, 0, time.UTC).Unix()

	ctx := context.Background()
	var node sqlcgen.MediaNode
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "loadtagset-fallback", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		hash := "dddddddddddddddd"
		node, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-loadtagset-fallback", StorageLocationID: loc.ID, FilePath: "/fallback/shot.jpg",
			FileName: "shot.jpg", FileExt: "jpg", SizeBytes: 1, MtimeUnix: time.Now().Unix(), FastHash: &hash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
			CapturedAtUnix: sql.NullInt64{Int64: captured, Valid: true},
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	// Deliberately no node_metadata rows for this node -- exercises the
	// captured_at_unix fallback path, not the node_metadata lookup above it.

	ts, err := loadTagSet(context.Background(), database.Reader, node)
	if err != nil {
		t.Fatalf("loadTagSet: %v", err)
	}
	if ts.DateTimeOriginal != "2024:01:01 10:34:56" {
		t.Errorf("DateTimeOriginal = %q, want 2024:01:01 10:34:56 (captured_at_unix formatted as UTC wall clock)", ts.DateTimeOriginal)
	}
	if ts.OffsetTimeOriginal != "+00:00" {
		t.Errorf("OffsetTimeOriginal = %q, want +00:00 -- without an explicit offset, exiftool reads the bare wall clock as local time, silently shifting the instant when this value gets written into a child's file (finding G)", ts.OffsetTimeOriginal)
	}
}

func TestGetAssetNotFound(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets/999999", nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404, body = %s", rr.Code, rr.Body.String())
	}
}

func TestGetAssetCaptureTimeMetadata(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()
	locID := seedTestStorageLocation(t, srv, "archive", "/archive", "TIER3_MASTER_ARCHIVE", false)
	captured := time.Unix(1000, 0)
	for i, withProvenance := range []bool{false, true} {
		result := pipeline.Result{
			FileName: fmt.Sprintf("capture-%t.jpg", withProvenance),
			FileExt:  "jpg", Size: 100, ModTime: captured, CapturedAt: &captured,
		}
		result.Path = filepath.Join("/archive", result.FileName)
		result.FastHash = fmt.Sprintf("%016x", i)
		if withProvenance {
			result.CapturedAtSource = probe.CaptureSourceExifLocal
			result.CaptureTZ = "Europe/Berlin"
			result.CaptureTZSource = pipeline.CaptureTZGPS
		}
		if _, err := pipeline.Commit(ctx, database, locID, []pipeline.Result{result}, 0); err != nil {
			t.Fatal(err)
		}
		node, err := database.Reader.GetLiveNodeByPath(ctx, result.Path)
		if err != nil {
			t.Fatal(err)
		}
		rr := doJSON(t, srv.Handler(), http.MethodGet, fmt.Sprintf("/api/v1/assets/%d", node.ID), nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("get asset: %d %s", rr.Code, rr.Body)
		}
		var body map[string]json.RawMessage
		if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		for key, want := range map[string]string{
			"captureTimeSource": "exif_local",
			"captureTz":         "Europe/Berlin",
			"captureTzSource":   "gps",
		} {
			raw, ok := body[key]
			if !withProvenance {
				if ok {
					t.Errorf("asset without provenance returned %s = %s", key, raw)
				}
				continue
			}
			var got string
			if err := json.Unmarshal(raw, &got); err != nil || got != want {
				t.Errorf("%s = %s, want %q", key, raw, want)
			}
		}
	}

	// The list reports the source only on the row that has one. Raw maps, so
	// an omitted key differs from an empty value.
	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("list assets: %d %s", rr.Code, rr.Body)
	}
	var list struct {
		Assets []map[string]json.RawMessage `json:"assets"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	sources := map[string]string{}
	for _, a := range list.Assets {
		if _, ok := a["indexedAtUnix"]; !ok {
			t.Errorf("list row %s has no indexedAtUnix", a["fileName"])
		}
		sources[string(a["fileName"])] = string(a["captureTimeSource"])
	}
	want := map[string]string{`"capture-false.jpg"`: "", `"capture-true.jpg"`: `"exif_local"`}
	if !maps.Equal(sources, want) {
		t.Errorf("list captureTimeSource = %v, want %v", sources, want)
	}
}

func TestGetAssetDuplicateCopies(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()
	locID := seedTestStorageLocation(t, srv, "Backup", "/backup", "TIER2_EXPORTS", false)
	modTime := time.Unix(1000, 0)
	holderPath, copyPath := "/backup/original.jpg", "/backup/copy.jpg"
	if _, err := pipeline.Commit(ctx, database, locID, []pipeline.Result{
		{Path: holderPath, FileName: "original.jpg", FileExt: "jpg", Size: 100, ModTime: modTime, FastHash: strings.Repeat("a", 16), FullHash: strings.Repeat("b", 64)},
		{Path: copyPath, FileName: "copy.jpg", FileExt: "jpg", Size: 100, ModTime: modTime, FastHash: strings.Repeat("a", 16), FullHash: strings.Repeat("b", 64)},
	}, 0); err != nil {
		t.Fatal(err)
	}
	holder, err := database.Reader.GetLiveNodeByPath(ctx, holderPath)
	if err != nil {
		t.Fatal(err)
	}

	getCopies := func() []duplicateCopyDTO {
		t.Helper()
		response := doJSON(t, srv.Handler(), http.MethodGet, fmt.Sprintf("/api/v1/assets/%d", holder.ID), nil)
		if response.Code != http.StatusOK {
			t.Fatalf("get asset: %d %s", response.Code, response.Body)
		}
		var body struct {
			ID              int64              `json:"id"`
			DuplicateCopies []duplicateCopyDTO `json:"duplicateCopies"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body.ID != holder.ID || body.DuplicateCopies == nil {
			t.Fatalf("unexpected asset body: %s", response.Body)
		}
		return body.DuplicateCopies
	}
	if copies := getCopies(); len(copies) != 1 || copies[0].StorageLocation != "Backup" ||
		copies[0].Path != copyPath || copies[0].LastSeen <= 0 {
		t.Fatalf("unexpected duplicateCopies: %+v", copies)
	}

	if _, err := database.ExecInTx(ctx, "UPDATE duplicate_copies SET missing = 1 WHERE holder_node_id = ?", holder.ID); err != nil {
		t.Fatal(err)
	}
	if copies := getCopies(); len(copies) != 0 {
		t.Fatalf("asset detail returned missing copies: %+v", copies)
	}
}

func TestDeleteAsset(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()
	var node sqlcgen.MediaNode
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "delete-test-loc", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		hash := "aaaaaaaaaaaaaaaa"
		node, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-to-delete", StorageLocationID: loc.ID, FilePath: "/media/to_delete.jpg",
			FileName: "to_delete.jpg", FileExt: ".jpg", SizeBytes: 100, MtimeUnix: 1000, FastHash: &hash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	// Verify initially ACTIVE
	rr := doJSON(t, srv.Handler(), http.MethodGet, fmt.Sprintf("/api/v1/assets/%d", node.ID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var before struct {
		LifecycleState string `json:"lifecycleState"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &before); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if before.LifecycleState != "ACTIVE" {
		t.Fatalf("expected ACTIVE, got %s", before.LifecycleState)
	}

	// Delete asset (soft-delete to ARCHIVED)
	rrDel := doJSON(t, srv.Handler(), http.MethodDelete, fmt.Sprintf("/api/v1/assets/%d", node.ID), nil)
	if rrDel.Code != http.StatusOK {
		t.Fatalf("DELETE status = %d, body = %s", rrDel.Code, rrDel.Body.String())
	}

	// Verify state is now ARCHIVED
	rrAfter := doJSON(t, srv.Handler(), http.MethodGet, fmt.Sprintf("/api/v1/assets/%d", node.ID), nil)
	if rrAfter.Code != http.StatusOK {
		t.Fatalf("GET after status = %d, body = %s", rrAfter.Code, rrAfter.Body.String())
	}
	var after struct {
		LifecycleState string `json:"lifecycleState"`
	}
	if err := json.Unmarshal(rrAfter.Body.Bytes(), &after); err != nil {
		t.Fatalf("unmarshal after: %v", err)
	}
	if after.LifecycleState != "TRASHED" {
		t.Fatalf("expected TRASHED after soft-delete, got %s", after.LifecycleState)
	}

	// Soft-deleting an already ARCHIVED asset is an idempotent 200
	rrDelAgain := doJSON(t, srv.Handler(), http.MethodDelete, fmt.Sprintf("/api/v1/assets/%d", node.ID), nil)
	if rrDelAgain.Code != http.StatusOK {
		t.Fatalf("DELETE idempotent status = %d, body = %s", rrDelAgain.Code, rrDelAgain.Body.String())
	}

	// Deleting non-existent asset is 404
	rr404 := doJSON(t, srv.Handler(), http.MethodDelete, "/api/v1/assets/999999", nil)
	if rr404.Code != http.StatusNotFound {
		t.Fatalf("DELETE 999999 status = %d, want 404", rr404.Code)
	}
}

func TestRestoreAsset(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()
	var node sqlcgen.MediaNode
	var loc sqlcgen.StorageLocation
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		loc, err = q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "restore-test-loc", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		hash := "aaaaaaaaaaaaaaaa"
		node, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-to-restore", StorageLocationID: loc.ID, FilePath: "/media/to_restore.jpg",
			FileName: "to_restore.jpg", FileExt: ".jpg", SizeBytes: 100, MtimeUnix: 1000, FastHash: &hash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ARCHIVED",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	// 1. Restore asset -> 200
	rr := doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/assets/%d/restore", node.ID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("POST restore status = %d, body = %s", rr.Code, rr.Body.String())
	}

	// 2. Verify state is now ACTIVE
	rrGet := doJSON(t, srv.Handler(), http.MethodGet, fmt.Sprintf("/api/v1/assets/%d", node.ID), nil)
	if rrGet.Code != http.StatusOK {
		t.Fatalf("GET status = %d", rrGet.Code)
	}
	var after struct {
		LifecycleState string `json:"lifecycleState"`
	}
	if err := json.Unmarshal(rrGet.Body.Bytes(), &after); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if after.LifecycleState != "ACTIVE" {
		t.Fatalf("expected ACTIVE after restore, got %s", after.LifecycleState)
	}

	// 3. Restoring an already ACTIVE asset is an idempotent 200
	rrAgain := doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/assets/%d/restore", node.ID), nil)
	if rrAgain.Code != http.StatusOK {
		t.Fatalf("POST restore idempotent status = %d", rrAgain.Code)
	}

	// 4. Restoring non-existent asset is 404
	rr404 := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/999999/restore", nil)
	if rr404.Code != http.StatusNotFound {
		t.Fatalf("POST 999999 restore status = %d, want 404", rr404.Code)
	}

	// 5. Conflict: if another live asset occupies the same path, restore returns 409
	var archivedNode sqlcgen.MediaNode
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		hash2 := "bbbbbbbbbbbbbbbb"
		var err error
		archivedNode, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-archived-dup", StorageLocationID: loc.ID, FilePath: "/media/to_restore.jpg",
			FileName: "to_restore.jpg", FileExt: ".jpg", SizeBytes: 100, MtimeUnix: 1000, FastHash: &hash2,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ARCHIVED",
		})
		return err
	})
	if err != nil {
		t.Fatalf("insert archivedNode: %v", err)
	}
	rr409 := doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/assets/%d/restore", archivedNode.ID), nil)
	if rr409.Code != http.StatusConflict {
		t.Fatalf("POST restore conflict status = %d, want 409, body = %s", rr409.Code, rr409.Body.String())
	}

	// 6. Conflict: if an archived asset has been superseded by a newer version, restore returns 409
	var supersededNode sqlcgen.MediaNode
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		hash3 := "cccccccccccccccc"
		var err error
		supersededNode, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-superseded", StorageLocationID: loc.ID, FilePath: "/media/different_path.jpg",
			FileName: "different_path.jpg", FileExt: ".jpg", SizeBytes: 100, MtimeUnix: 1000, FastHash: &hash3,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ARCHIVED",
		})
		if err != nil {
			return err
		}
		return q.SetSupersededBy(ctx, sqlcgen.SetSupersededByParams{
			ID:           supersededNode.ID,
			SupersededBy: sql.NullInt64{Int64: node.ID, Valid: true},
		})
	})
	if err != nil {
		t.Fatalf("insert supersededNode: %v", err)
	}
	rrSuperseded := doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/assets/%d/restore", supersededNode.ID), nil)
	if rrSuperseded.Code != http.StatusConflict {
		t.Fatalf("POST restore superseded asset status = %d, want 409, body = %s", rrSuperseded.Code, rrSuperseded.Body.String())
	}

	// 7. Conflict: attempting to restore an asset with MISSING state returns 409
	var missingNode sqlcgen.MediaNode
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		hash4 := "dddddddddddddddd"
		var err error
		missingNode, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-missing", StorageLocationID: loc.ID, FilePath: "/media/missing_node.jpg",
			FileName: "missing_node.jpg", FileExt: ".jpg", SizeBytes: 100, MtimeUnix: 1000, FastHash: &hash4,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "MISSING",
		})
		return err
	})
	if err != nil {
		t.Fatalf("insert missingNode: %v", err)
	}
	rrMissing := doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/assets/%d/restore", missingNode.ID), nil)
	if rrMissing.Code != http.StatusConflict {
		t.Fatalf("POST restore missing asset status = %d, want 409, body = %s", rrMissing.Code, rrMissing.Body.String())
	}
}

func TestGetAssetMetadata(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()
	var node sqlcgen.MediaNode
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "meta-test-loc", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		hash := "bbbbbbbbbbbbbbbb"
		node, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-meta-test", StorageLocationID: loc.ID, FilePath: "/media/meta_test.jpg",
			FileName: "meta_test.jpg", FileExt: ".jpg", SizeBytes: 100, MtimeUnix: 1000, FastHash: &hash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: node.ID,
			Source: "exiftool",
			Key:    "Make",
			Value:  "Sony",
		}); err != nil {
			return err
		}
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: node.ID,
			Source: "exiftool",
			Key:    "Model",
			Value:  "ILCE-7RM5",
		})
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	rr := doJSON(t, srv.Handler(), http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/metadata", node.ID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET metadata status = %d, body = %s", rr.Code, rr.Body.String())
	}

	var got struct {
		Metadata []struct {
			NodeID int64  `json:"nodeId"`
			Source string `json:"source"`
			Key    string `json:"key"`
			Value  string `json:"value"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(got.Metadata) != 2 {
		t.Fatalf("got %d metadata items, want 2", len(got.Metadata))
	}
	if got.Metadata[0].Key != "Make" || got.Metadata[0].Value != "Sony" {
		t.Errorf("metadata[0] = %+v, want Make=Sony", got.Metadata[0])
	}
	if got.Metadata[1].Key != "Model" || got.Metadata[1].Value != "ILCE-7RM5" {
		t.Errorf("metadata[1] = %+v, want Model=ILCE-7RM5", got.Metadata[1])
	}

	// 404 for non-existent node
	rr404 := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets/999999/metadata", nil)
	if rr404.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rr404.Code)
	}
}

// TestGetAssetMetadataVideoProductionFields backs #741: the production
// fields a scan commits are served by the asset detail's metadata route.
func TestGetAssetMetadataVideoProductionFields(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()
	locID := seedTestStorageLocation(t, srv, "Footage", "/footage", "TIER2_EXPORTS", false)
	fps := 30000.0 / 1001.0
	rotation := 90
	clipPath := "/footage/C0001.MP4"
	if _, err := pipeline.Commit(ctx, database, locID, []pipeline.Result{{
		Path: clipPath, FileName: "C0001.MP4", FileExt: "mp4", Size: 100, ModTime: time.Unix(1000, 0),
		FastHash: strings.Repeat("c", 16),
		FFProbe: &probe.FFProbeResult{
			VideoCodec: "hevc", FrameRate: "30000/1001", AvgFrameRate: "30000/1001", FPS: &fps,
			StartTimecode: "01:02:03;04", Rotation: &rotation, ColorTransfer: "smpte2084",
			BitDepth: 10, AudioChannels: 2,
		},
		ExifRaw:    map[string]string{"XMP:TapeName": "A001", "XMP:Scene": "12", "XMP:TakeNumber": "3"},
		ExifProbed: true,
	}}, 0); err != nil {
		t.Fatal(err)
	}
	node, err := database.Reader.GetLiveNodeByPath(ctx, clipPath)
	if err != nil {
		t.Fatal(err)
	}

	rr := doJSON(t, srv.Handler(), http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/metadata", node.ID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET metadata status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var body struct {
		Metadata []nodeMetadatumDTO `json:"metadata"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	got := map[string]string{}
	for _, m := range body.Metadata {
		got[m.Source+"|"+m.Key] = m.Value
	}
	for k, v := range map[string]string{
		"ffprobe|ffprobe:fps":            "29.97",
		"ffprobe|ffprobe:frame_rate":     "30000/1001",
		"ffprobe|ffprobe:start_timecode": "01:02:03;04",
		"ffprobe|ffprobe:rotation":       "90",
		"ffprobe|ffprobe:color_transfer": "smpte2084",
		"ffprobe|ffprobe:hdr":            "pq",
		"ffprobe|ffprobe:bit_depth":      "10",
		"ffprobe|ffprobe:audio_channels": "2",
		"exiftool|XMP:TapeName":          "A001",
		"exiftool|XMP:Scene":             "12",
		"exiftool|XMP:TakeNumber":        "3",
	} {
		if got[k] != v {
			t.Errorf("metadata[%s] = %q, want %q", k, got[k], v)
		}
	}
}

func TestAssetDetailColorProfile(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()
	locID := seedTestStorageLocation(t, srv, "Footage", "/footage", "TIER2_EXPORTS", false)
	djiPath := "/footage/DJI_0001.MP4"
	plainPath := "/footage/PLAIN.MP4"
	if _, err := pipeline.Commit(ctx, database, locID, []pipeline.Result{
		{
			Path: djiPath, FileName: "DJI_0001.MP4", FileExt: "mp4", Size: 100, ModTime: time.Unix(1000, 0),
			FastHash: strings.Repeat("d", 16),
			FFProbe: &probe.FFProbeResult{
				VideoCodec: "hevc", ColorTransfer: "bt709", ColorProfile: probe.ColorProfileDLogM,
			},
		},
		{
			Path: plainPath, FileName: "PLAIN.MP4", FileExt: "mp4", Size: 100, ModTime: time.Unix(1000, 0),
			FastHash: strings.Repeat("e", 16),
			FFProbe: &probe.FFProbeResult{
				VideoCodec: "h264", ColorTransfer: "bt709",
			},
		},
	}, 0); err != nil {
		t.Fatal(err)
	}

	djiNode, err := database.Reader.GetLiveNodeByPath(ctx, djiPath)
	if err != nil {
		t.Fatal(err)
	}
	rr := doJSON(t, srv.Handler(), http.MethodGet, fmt.Sprintf("/api/v1/assets/%d", djiNode.ID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("get dji asset: %d %s", rr.Code, rr.Body.String())
	}
	var djiBody map[string]json.RawMessage
	if err := json.Unmarshal(rr.Body.Bytes(), &djiBody); err != nil {
		t.Fatal(err)
	}
	var gotProfile string
	if err := json.Unmarshal(djiBody["colorProfile"], &gotProfile); err != nil || gotProfile != probe.ColorProfileDLogM {
		t.Errorf("colorProfile = %s, want %q", djiBody["colorProfile"], probe.ColorProfileDLogM)
	}

	plainNode, err := database.Reader.GetLiveNodeByPath(ctx, plainPath)
	if err != nil {
		t.Fatal(err)
	}
	rr = doJSON(t, srv.Handler(), http.MethodGet, fmt.Sprintf("/api/v1/assets/%d", plainNode.ID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("get plain asset: %d %s", rr.Code, rr.Body.String())
	}
	var plainBody map[string]json.RawMessage
	if err := json.Unmarshal(rr.Body.Bytes(), &plainBody); err != nil {
		t.Fatal(err)
	}
	if raw, ok := plainBody["colorProfile"]; ok {
		t.Errorf("plain asset unexpectedly returned colorProfile = %s", raw)
	}
}

func TestAssetLineageNotFound(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets/999999/lineage", nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404, body = %s", rr.Code, rr.Body.String())
	}
}

func TestAssetLineageInvalidDepth(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets/1/lineage?depth=10", nil)
	if rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422 for out-of-range depth, body = %s", rr.Code, rr.Body.String())
	}
}

func TestAssetLineageTraversalDiamondAndDepth(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	// Seed 4-level deep graph with a diamond and rejected/archived nodes:
	// N1 (Root) -> N2 -> N4 (Diamond)
	// N1 (Root) -> N3 -> N4 (Diamond) -> N5 (Level 4)
	// N6 -> N1 (REJECTED edge)
	// N7 (ARCHIVED node)
	var n1, n2, n3, n4, n5, n6, n7 sqlcgen.MediaNode

	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "test-loc", RootPath: "/tmp/loc", Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}

		createNode := func(name string, state string) (sqlcgen.MediaNode, error) {
			return q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          uuid.New().String(),
				StorageLocationID: loc.ID,
				FilePath:          "/tmp/" + name,
				FileName:          name,
				FileExt:           ".jpg",
				SizeBytes:         100,
				MtimeUnix:         time.Now().Unix(),
				IndexingStatus:    "INDEXED_FULL",
				GraphStatus:       "LINKED",
				LifecycleState:    state,
			})
		}

		if n1, err = createNode("n1.jpg", "ACTIVE"); err != nil {
			return err
		}
		if n2, err = createNode("n2.jpg", "ACTIVE"); err != nil {
			return err
		}
		if n3, err = createNode("n3.jpg", "ACTIVE"); err != nil {
			return err
		}
		if n4, err = createNode("n4.jpg", "ACTIVE"); err != nil {
			return err
		}
		if n5, err = createNode("n5.jpg", "ACTIVE"); err != nil {
			return err
		}
		if n6, err = createNode("n6.jpg", "ACTIVE"); err != nil {
			return err
		}
		if n7, err = createNode("n7.jpg", "ARCHIVED"); err != nil {
			return err
		}

		createEdge := func(src, tgt int64, state string) error {
			e, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
				SourceNodeID:     src,
				TargetNodeID:     tgt,
				RelationshipType: "DERIVED_FROM",
				Confidence:       0.9,
				ReviewState:      "AUTO_ACCEPTED",
				Resolver:         "test",
				Tier:             1,
			})
			if err != nil {
				return err
			}
			if state == "CONFIRMED" {
				_, err := q.ConfirmMediaEdge(ctx, sqlcgen.ConfirmMediaEdgeParams{
					ID:         e.ID,
					ReviewedBy: sql.NullString{String: "tester", Valid: true},
				})
				return err
			}
			if state == "REJECTED" {
				_, err := q.RejectMediaEdge(ctx, sqlcgen.RejectMediaEdgeParams{
					ID:         e.ID,
					ReviewedBy: sql.NullString{String: "tester", Valid: true},
				})
				return err
			}
			return nil
		}

		if err := createEdge(n1.ID, n2.ID, "CONFIRMED"); err != nil {
			return err
		}
		if err := createEdge(n1.ID, n3.ID, "CONFIRMED"); err != nil {
			return err
		}
		if err := createEdge(n2.ID, n4.ID, "CONFIRMED"); err != nil {
			return err
		}
		if err := createEdge(n3.ID, n4.ID, "CONFIRMED"); err != nil {
			return err
		}
		if err := createEdge(n4.ID, n5.ID, "CONFIRMED"); err != nil {
			return err
		}
		if err := createEdge(n6.ID, n1.ID, "REJECTED"); err != nil {
			return err
		}
		if err := createEdge(n1.ID, n7.ID, "CONFIRMED"); err != nil {
			return err
		}

		return nil
	})
	if err != nil {
		t.Fatalf("seed test graph: %v", err)
	}

	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets/"+toStr(n1.ID)+"/lineage?depth=3", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}

	var got struct {
		RootID int64      `json:"rootId"`
		Nodes  []assetDTO `json:"nodes"`
		Edges  []edgeDTO  `json:"edges"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if got.RootID != n1.ID {
		t.Errorf("rootId = %d, want %d", got.RootID, n1.ID)
	}

	// Verify diamond deduplication: n4 should appear exactly ONCE
	n4Count := 0
	nodeIDs := make(map[int64]bool)
	for _, node := range got.Nodes {
		nodeIDs[node.ID] = true
		if node.ID == n4.ID {
			n4Count++
		}
		if node.ID == n6.ID {
			t.Errorf("node %d (REJECTED edge source) should not be included in lineage", n6.ID)
		}
		if node.ID == n7.ID {
			t.Errorf("node %d (ARCHIVED node) should not be included in lineage", n7.ID)
		}
	}

	if n4Count != 1 {
		t.Errorf("node n4 count = %d, want 1 (diamond deduplication failure)", n4Count)
	}

	if !nodeIDs[n1.ID] || !nodeIDs[n2.ID] || !nodeIDs[n3.ID] || !nodeIDs[n4.ID] || !nodeIDs[n5.ID] {
		t.Errorf("nodes set missing expected graph nodes: got %+v", nodeIDs)
	}

	// Verify querying an ARCHIVED root asset returns 404
	rrArchived := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets/"+toStr(n7.ID)+"/lineage", nil)
	if rrArchived.Code != http.StatusNotFound {
		t.Errorf("GET /api/v1/assets/%d/lineage (ARCHIVED) status = %d, want 404", n7.ID, rrArchived.Code)
	}
}

func TestFilteredAssetsAndFacets(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "scratch", RootPath: "/scratch", Tier: "TIER1_LOCAL_SCRATCH", ReadOnly: 0, Prunable: 1,
		})
		if err != nil {
			return err
		}
		_, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-c1", FilePath: "/scratch/c1.jpg", FileName: "c1.jpg", FileExt: ".jpg",
			IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			CameraMake: sql.NullString{String: "Sony", Valid: true}, CameraModel: sql.NullString{String: "Sony A7IV", Valid: true},
		})
		if err != nil {
			return err
		}
		_, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-c2", FilePath: "/scratch/c2.jpg", FileName: "c2.jpg", FileExt: ".jpg",
			IndexingStatus: "INDEXED_FULL", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
			CameraMake: sql.NullString{String: "Canon", Valid: true}, CameraModel: sql.NullString{String: "Canon R5", Valid: true},
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed test nodes: %v", err)
	}

	// 1. Facets endpoint
	rrFacets := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets/facets", nil)
	if rrFacets.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/assets/facets status = %d, want 200", rrFacets.Code)
	}
	var facets struct {
		CameraMakes  []string `json:"cameraMakes"`
		CameraModels []string `json:"cameraModels"`
		HasAltitude  bool     `json:"hasAltitude"`
	}
	if err := json.Unmarshal(rrFacets.Body.Bytes(), &facets); err != nil {
		t.Fatalf("unmarshal facets: %v", err)
	}
	if len(facets.CameraMakes) != 2 {
		t.Errorf("got %d camera makes %v, want 2", len(facets.CameraMakes), facets.CameraMakes)
	}
	if len(facets.CameraModels) != 2 {
		t.Errorf("got %d camera models %v, want 2", len(facets.CameraModels), facets.CameraModels)
	}
	if facets.HasAltitude {
		t.Errorf("hasAltitude = true with no altitude metadata, want false")
	}

	// 2. Filtered assets: unlinkedOnly=true
	rrUnlinked := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets?unlinkedOnly=true", nil)
	if rrUnlinked.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/assets?unlinkedOnly=true status = %d, want 200", rrUnlinked.Code)
	}
	var unlinkedRes struct {
		Assets []assetDTO `json:"assets"`
		Total  int64      `json:"total"`
	}
	if err := json.Unmarshal(rrUnlinked.Body.Bytes(), &unlinkedRes); err != nil {
		t.Fatalf("unmarshal unlinked res: %v", err)
	}
	if len(unlinkedRes.Assets) != 1 || unlinkedRes.Total != 1 {
		t.Errorf("unlinked filter got %d assets (total %d), want 1", len(unlinkedRes.Assets), unlinkedRes.Total)
	}

	// 3. Filtered assets: cameraModel=Canon R5
	rrCamera := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets?cameraModel=Canon+R5", nil)
	if rrCamera.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/assets?cameraModel=Canon+R5 status = %d, want 200", rrCamera.Code)
	}
	var cameraRes struct {
		Assets []assetDTO `json:"assets"`
		Total  int64      `json:"total"`
	}
	if err := json.Unmarshal(rrCamera.Body.Bytes(), &cameraRes); err != nil {
		t.Fatalf("unmarshal camera res: %v", err)
	}
	if len(cameraRes.Assets) != 1 || cameraRes.Assets[0].CameraModel != "Canon R5" {
		t.Errorf("camera filter got %+v, want Canon R5", cameraRes.Assets)
	}

	// 4. Filtered assets: cameraMake=Sony
	rrMake := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets?cameraMake=Sony", nil)
	if rrMake.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/assets?cameraMake=Sony status = %d, want 200", rrMake.Code)
	}
	var makeRes struct {
		Assets []assetDTO `json:"assets"`
		Total  int64      `json:"total"`
	}
	if err := json.Unmarshal(rrMake.Body.Bytes(), &makeRes); err != nil {
		t.Fatalf("unmarshal make res: %v", err)
	}
	if len(makeRes.Assets) != 1 || makeRes.Assets[0].CameraMake != "Sony" {
		t.Errorf("cameraMake filter got %+v, want Sony", makeRes.Assets)
	}
}

func TestListAssetsExcludesArchivedFromTotalCount(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "test-loc", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		hash1 := "1111111111111111"
		_, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-active", StorageLocationID: loc.ID, FilePath: "/media/active.jpg",
			FileName: "active.jpg", FileExt: ".jpg", SizeBytes: 100, MtimeUnix: 1000, FastHash: &hash1,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		hash2 := "2222222222222222"
		_, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-archived", StorageLocationID: loc.ID, FilePath: "/media/archived.jpg",
			FileName: "archived.jpg", FileExt: ".jpg", SizeBytes: 100, MtimeUnix: 1000, FastHash: &hash2,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ARCHIVED",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/assets status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var res struct {
		Assets []assetDTO `json:"assets"`
		Total  int64      `json:"total"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(res.Assets) != 1 {
		t.Errorf("got %d assets, want 1", len(res.Assets))
	}
	if res.Total != 1 {
		t.Errorf("got total = %d, want 1 (archived node must be excluded from total)", res.Total)
	}
}

// TestListAssetsStructuredFilterHidesTrashedAndArchived pins that a
// structured filter (unlinkedOnly here, which also backs the nav badge)
// lists the same lifecycle states as the unfiltered path: ARCHIVED and
// TRASHED only when lifecycleState names them.
func TestListAssetsStructuredFilterHidesTrashedAndArchived(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "test-loc", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		for i, state := range []string{"ACTIVE", "MISSING", "ARCHIVED", "TRASHED", "TRASHED"} {
			hash := fmt.Sprintf("%016d", i+1)
			name := fmt.Sprintf("n%d.jpg", i)
			if _, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: fmt.Sprintf("uuid-%d", i), StorageLocationID: loc.ID, FilePath: "/media/" + name,
				FileName: name, FileExt: ".jpg", SizeBytes: 100, MtimeUnix: 1000, FastHash: &hash,
				IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: state,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	for _, tc := range []struct {
		query string
		want  int64
	}{
		{"/api/v1/assets", 2},
		{"/api/v1/assets?unlinkedOnly=true&limit=1", 2},
		{"/api/v1/assets?graphStatus=UNLINKED", 2},
		{"/api/v1/assets?lifecycleState=TRASHED", 2},
		{"/api/v1/assets?lifecycleState=TRASHED&unlinkedOnly=true", 2},
		{"/api/v1/assets?lifecycleState=ARCHIVED", 1},
		{"/api/v1/assets?lifecycleState=MISSING", 1},
	} {
		rr := doJSON(t, srv.Handler(), http.MethodGet, tc.query, nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, body = %s", tc.query, rr.Code, rr.Body.String())
		}
		var res struct {
			Total int64 `json:"total"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
			t.Fatalf("unmarshal %s: %v", tc.query, err)
		}
		if res.Total != tc.want {
			t.Errorf("GET %s total = %d, want %d", tc.query, res.Total, tc.want)
		}
	}
}

func toStr(v int64) string {
	return fmt.Sprintf("%d", v)
}

func TestPickWinningParentTieBreaksByID(t *testing.T) {
	t.Parallel()
	edges := []sqlcgen.MediaEdge{
		{ID: 5, Confidence: 0.9, ReviewState: "AUTO_ACCEPTED", RelationshipType: "DERIVED_FROM"},
		{ID: 3, Confidence: 0.9, ReviewState: "CONFIRMED", RelationshipType: "DERIVED_FROM"},
		{ID: 7, Confidence: 0.9, ReviewState: "REJECTED", RelationshipType: "DERIVED_FROM"},
		{ID: 9, Confidence: 0.9, ReviewState: "NEEDS_REVIEW", RelationshipType: "DERIVED_FROM"},
		{ID: 2, Confidence: 0.99, ReviewState: "REJECTED", RelationshipType: "DERIVED_FROM"},
	}

	got := pickWinningParent(edges)
	if got == nil {
		t.Fatal("pickWinningParent = nil, want the lowest-ID eligible edge")
	}
	if got.ID != 3 {
		t.Errorf("winning edge id = %d, want 3 (id 2's 0.99 REJECTED edge must be excluded by the review_state filter, not the tie-break)", got.ID)
	}
	if got.ReviewState != "CONFIRMED" {
		t.Errorf("winning review state = %q, want CONFIRMED", got.ReviewState)
	}

	edges = append(edges, sqlcgen.MediaEdge{ID: 1, Confidence: 0.95, ReviewState: "AUTO_ACCEPTED", RelationshipType: "DERIVED_FROM"})
	got = pickWinningParent(edges)
	if got == nil {
		t.Fatal("pickWinningParent = nil, want the higher-confidence edge")
	}
	if got.ID != 1 {
		t.Errorf("winning edge id = %d, want 1 (higher confidence beats the tie-break)", got.ID)
	}
}

// TestPickWinningParentExcludesIneligibleCandidates covers findings B: a
// Tier-3 (heuristic) edge and a DUPLICATE_OF/PROJECT_SIDECAR edge are never
// eligible identity sources, regardless of confidence -- and a lower-
// confidence valid Tier-1/2 ancestry edge must win over them, not be
// shadowed by them.
func TestPickWinningParentExcludesIneligibleCandidates(t *testing.T) {
	t.Parallel()
	t.Run("tier-3 alone is not eligible", func(t *testing.T) {
		edges := []sqlcgen.MediaEdge{
			{ID: 1, Confidence: 0.99, ReviewState: "AUTO_ACCEPTED", RelationshipType: "DERIVED_FROM", Tier: 3},
		}
		if got := pickWinningParent(edges); got != nil {
			t.Errorf("pickWinningParent = %+v, want nil (Tier-3 is never an identity source)", got)
		}
		if !hasResolvedButIneligibleParent(edges) {
			t.Error("hasResolvedButIneligibleParent = false, want true")
		}
	})

	t.Run("DUPLICATE_OF alone is not eligible", func(t *testing.T) {
		edges := []sqlcgen.MediaEdge{
			{ID: 1, Confidence: 1.0, ReviewState: "CONFIRMED", RelationshipType: "DUPLICATE_OF", Tier: 1},
		}
		if got := pickWinningParent(edges); got != nil {
			t.Errorf("pickWinningParent = %+v, want nil (a duplicate is not ancestry)", got)
		}
		if !hasResolvedButIneligibleParent(edges) {
			t.Error("hasResolvedButIneligibleParent = false, want true")
		}
	})

	t.Run("PROJECT_SIDECAR alone is not eligible", func(t *testing.T) {
		edges := []sqlcgen.MediaEdge{
			{ID: 1, Confidence: 1.0, ReviewState: "AUTO_ACCEPTED", RelationshipType: "PROJECT_SIDECAR", Tier: 1},
		}
		if got := pickWinningParent(edges); got != nil {
			t.Errorf("pickWinningParent = %+v, want nil", got)
		}
	})

	t.Run("a lower-confidence valid parent wins over a higher-confidence Tier-3 edge", func(t *testing.T) {
		edges := []sqlcgen.MediaEdge{
			{ID: 1, Confidence: 0.99, ReviewState: "AUTO_ACCEPTED", RelationshipType: "DERIVED_FROM", Tier: 3},
			{ID: 2, Confidence: 0.70, ReviewState: "AUTO_ACCEPTED", RelationshipType: "DERIVED_FROM", Tier: 2},
		}
		got := pickWinningParent(edges)
		if got == nil {
			t.Fatal("pickWinningParent = nil, want edge 2 (the Tier-3 edge must not shadow the valid one)")
		}
		if got.ID != 2 {
			t.Errorf("winning edge id = %d, want 2", got.ID)
		}
	})

	t.Run("no edges at all is distinct from a resolved-but-ineligible edge", func(t *testing.T) {
		if hasResolvedButIneligibleParent(nil) {
			t.Error("hasResolvedButIneligibleParent(nil) = true, want false")
		}
	})
}

func TestAssetFacetsHasAltitude(t *testing.T) {
	t.Parallel()
	getHasAltitude := func(t *testing.T, srv *Server) bool {
		t.Helper()
		rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets/facets", nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/assets/facets status = %d, want 200", rr.Code)
		}
		var out struct {
			HasAltitude bool `json:"hasAltitude"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
			t.Fatalf("unmarshal facets: %v", err)
		}
		return out.HasAltitude
	}

	t.Run("false when only non-altitude metadata or trashed nodes have altitude", func(t *testing.T) {
		t.Parallel()
		srv, database := fullTestServer(t)
		ctx := context.Background()
		err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
			loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
				Name: "scratch", RootPath: "/scratch", Tier: "TIER1_LOCAL_SCRATCH", ReadOnly: 0, Prunable: 1,
			})
			if err != nil {
				return err
			}
			active, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				StorageLocationID: loc.ID, NodeUuid: "uuid-no-alt", FilePath: "/scratch/noalt.mp4", FileName: "noalt.mp4", FileExt: ".mp4",
				IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
				NodeID: active.ID, Source: "internal", Key: "ffprobe:fps", Value: "24",
			}); err != nil {
				return err
			}
			trashed, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				StorageLocationID: loc.ID, NodeUuid: "uuid-trashed-alt", FilePath: "/scratch/trashed.mp4", FileName: "trashed.mp4", FileExt: ".mp4",
				IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "TRASHED",
			})
			if err != nil {
				return err
			}
			return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
				NodeID: trashed.ID, Source: "internal", Key: "DJISRT:MaxAltRel", Value: "45.2",
			})
		})
		if err != nil {
			t.Fatalf("seed: %v", err)
		}
		if getHasAltitude(t, srv) {
			t.Errorf("hasAltitude = true, want false")
		}
	})

	for _, key := range []string{"DJISRT:MaxAltRel", "DJISRT:MaxAltAbs"} {
		t.Run("true when active node has "+key, func(t *testing.T) {
			t.Parallel()
			srv, database := fullTestServer(t)
			ctx := context.Background()
			err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
				loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
					Name: "scratch", RootPath: "/scratch", Tier: "TIER1_LOCAL_SCRATCH", ReadOnly: 0, Prunable: 1,
				})
				if err != nil {
					return err
				}
				n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
					StorageLocationID: loc.ID, NodeUuid: "uuid-alt-" + key, FilePath: "/scratch/alt.mp4", FileName: "alt.mp4", FileExt: ".mp4",
					IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
				})
				if err != nil {
					return err
				}
				return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
					NodeID: n.ID, Source: "internal", Key: key, Value: "120.5",
				})
			})
			if err != nil {
				t.Fatalf("seed: %v", err)
			}
			if !getHasAltitude(t, srv) {
				t.Errorf("hasAltitude = false, want true")
			}
		})
	}
}
