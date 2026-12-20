package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/cameramodel"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

func TestListCameras(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), []string{"dam-admins"})
	ctx := context.Background()

	// Stills carry the stored name plus the file's own model; videos too.
	// Trashed assets do not count.
	type seed struct {
		make, model, raw, lifecycle string
		n                           int
	}
	seeds := []seed{
		{"DJI", "Osmo Pocket 3", "PP-101", "ACTIVE", 3},
		{"DJI", "Osmo Pocket 3", "OsmoPocket3", "ACTIVE", 2},
		{"DJI", "Osmo Pocket 3", "OsmoPocket3", "TRASHED", 4},
		{"Canon", "Canon EOS R5", "", "ACTIVE", 1},
		{"Sony", "AC003", "", "ACTIVE", 1},
		{"", "AC003", "", "HIDDEN", 1},
	}
	if err := srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "Clips", RootPath: "/clips", Tier: "TIER2_EXPORTS"})
		if err != nil {
			return err
		}
		i := 0
		for _, s := range seeds {
			for range s.n {
				i++
				name := strings.Repeat("a", i) + ".x"
				node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
					NodeUuid: name, FileName: name, FilePath: "/clips/" + name, FileExt: "x",
					StorageLocationID: loc.ID, IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: s.lifecycle,
					CameraMake:  sql.NullString{String: s.make, Valid: s.make != ""},
					CameraModel: sql.NullString{String: s.model, Valid: true},
				})
				if err != nil {
					return err
				}
				if s.raw != "" {
					if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
						NodeID: node.ID, Source: "internal", Key: cameramodel.RawKey, Value: s.raw,
					}); err != nil {
						return err
					}
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	get := func() []CameraDTO {
		t.Helper()
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, adminReq(http.MethodGet, "/api/v1/cameras", nil))
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d, body=%s", rr.Code, rr.Body.String())
		}
		var body struct {
			Cameras []CameraDTO `json:"cameras"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.Cameras
	}

	// Ordered by name, then raw model; one item per (make, raw model).
	want := []CameraDTO{
		{Make: "", RawModel: "AC003", Name: "AC003", Source: "none", Count: 1},
		{Make: "Sony", RawModel: "AC003", Name: "AC003", Source: "none", Count: 1},
		{Make: "Canon", RawModel: "Canon EOS R5", Name: "Canon EOS R5", Source: "none", Count: 1},
		{Make: "DJI", RawModel: "OsmoPocket3", Name: "Osmo Pocket 3", Source: "default", Count: 2},
		{Make: "DJI", RawModel: "PP-101", Name: "Osmo Pocket 3", Source: "default", Count: 3},
	}
	if got := get(); !equalCameras(got, want) {
		t.Errorf("cameras = %+v\nwant     %+v", got, want)
	}

	// A user entry shows as source "user" and renames every make.
	body, err := json.Marshal(map[string]any{
		"set": map[string]any{"cameraNames": []map[string]string{{"camera": "OsmoPocket3", "name": "Pocket 3"}, {"camera": "AC003", "name": "AC003"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	put := httptest.NewRecorder()
	srv.Handler().ServeHTTP(put, adminReq(http.MethodPut, "/api/v1/settings", body))
	if put.Code != http.StatusOK {
		t.Fatalf("PUT status = %d, body=%s", put.Code, put.Body.String())
	}
	want = []CameraDTO{
		{Make: "", RawModel: "AC003", Name: "AC003", Source: "user", Count: 1},
		{Make: "Sony", RawModel: "AC003", Name: "AC003", Source: "user", Count: 1},
		{Make: "Canon", RawModel: "Canon EOS R5", Name: "Canon EOS R5", Source: "none", Count: 1},
		{Make: "DJI", RawModel: "PP-101", Name: "Osmo Pocket 3", Source: "default", Count: 3},
		{Make: "DJI", RawModel: "OsmoPocket3", Name: "Pocket 3", Source: "user", Count: 2},
	}
	if got := get(); !equalCameras(got, want) {
		t.Errorf("cameras after save = %+v\nwant            %+v", got, want)
	}
}

func equalCameras(a, b []CameraDTO) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestListCamerasRequiresAdmin(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), []string{"dam-admins"})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/cameras", nil)
	req.Header.Set("X-Authentik-Username", "alice")
	req.Header.Set("X-Authentik-Groups", "dam-users")
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403", rr.Code)
	}
}
