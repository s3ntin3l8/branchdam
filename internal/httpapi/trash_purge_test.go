package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/settings"
	"github.com/s3ntin3l8/branchdam/internal/sse"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	attributionusers "github.com/s3ntin3l8/branchdam/internal/users"
)

type purgeResponse struct {
	Purged  []int64 `json:"purged"`
	Skipped []struct {
		AssetID int64  `json:"assetId"`
		Reason  string `json:"reason"`
	} `json:"skipped"`
}

// TestPurgeTrash covers who may permanently delete a trashed asset (its
// uploader or an admin), that purged assets leave the TRASHED list and
// cannot be restored, and that "all" only takes what the caller may purge.
func TestPurgeTrash(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "purge.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	usersSvc := attributionusers.NewService(database)
	if _, err := usersSvc.EnsureSystemUser(ctx); err != nil {
		t.Fatalf("EnsureSystemUser: %v", err)
	}
	store, err := settings.NewStore(ctx, database, config.Config{Authz: config.Authz{Groups: []string{"dam-admins"}}}, settingsTestKey(t), nil)
	if err != nil {
		t.Fatalf("settings.NewStore: %v", err)
	}
	root := t.TempDir()
	guard := storage.NewGuard(nil)
	if err := guard.ReloadLocations([]storage.Location{{ID: 1, Name: "scratch", RootPath: root, Tier: "TIER1_LOCAL_SCRATCH"}}); err != nil {
		t.Fatalf("ReloadLocations: %v", err)
	}
	srv := New(Deps{
		Settings: store, DB: database, Hub: sse.New(), Version: "test", Guard: guard,
		Attribution: usersSvc, Audit: audit.NewService(database, usersSvc),
		agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey),
	})

	post := func(user, groups string, body any) (*httptest.ResponseRecorder, purgeResponse) {
		t.Helper()
		b, _ := json.Marshal(body)
		r := httptest.NewRequest(http.MethodPost, "/api/v1/trash/purge", bytes.NewReader(b))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Authentik-Username", user)
		r.Header.Set("X-Authentik-Groups", groups)
		rr := serve(srv, r)
		var res purgeResponse
		_ = json.Unmarshal(rr.Body.Bytes(), &res)
		return rr, res
	}

	// Provision alice and bob (a no-op purge resolves the caller).
	for _, u := range []string{"alice", "bob"} {
		if rr, _ := post(u, "", map[string]any{"all": true}); rr.Code != http.StatusOK {
			t.Fatalf("provision %s: %d %s", u, rr.Code, rr.Body.String())
		}
	}
	userID := func(name string) sql.NullInt64 {
		row, err := database.Reader.GetUserByUsername(ctx, name)
		if err != nil {
			t.Fatalf("look up %s: %v", name, err)
		}
		return sql.NullInt64{Int64: row.ID, Valid: true}
	}
	alice, bob := userID("alice"), userID("bob")

	var locID int64
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "scratch", RootPath: root, Tier: "TIER1_LOCAL_SCRATCH"})
		locID = loc.ID
		return err
	}); err != nil {
		t.Fatalf("seed location: %v", err)
	}
	// seed writes a trashed node whose .trash/ copy exists on disk.
	seed := func(name string, uploader sql.NullInt64) (int64, string) {
		t.Helper()
		uuid := "018d3b2f-7630-7e50-9844-3d96e95924" + name[:2]
		trashCopy := filepath.Join(root, ".trash", name+"."+uuid+".jpg")
		if err := os.MkdirAll(filepath.Dir(trashCopy), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(trashCopy, []byte("bytes"), 0o644); err != nil {
			t.Fatal(err)
		}
		res, err := database.ExecInTx(ctx,
			`INSERT INTO media_nodes (node_uuid, storage_location_id, file_path, file_name, file_ext, size_bytes, mtime_unix, indexing_status, graph_status, lifecycle_state, uploaded_by_user_id) VALUES (?, ?, ?, ?, '.jpg', 5, unixepoch(), 'INDEXED_FULL', 'UNLINKED', 'TRASHED', ?)`,
			uuid, locID, filepath.Join(root, name+".jpg"), name+".jpg", uploader)
		if err != nil {
			t.Fatalf("seed %s: %v", name, err)
		}
		id, _ := res.LastInsertId()
		return id, trashCopy
	}
	aliceNode, aliceCopy := seed("10", alice)
	bobNode, bobCopy := seed("20", bob)
	scannedNode, scannedCopy := seed("30", sql.NullInt64{})

	// Bob may not delete alice's or the scanned asset; his own goes.
	rr, res := post("bob", "", map[string]any{"assetIds": []int64{aliceNode, scannedNode, bobNode}})
	if rr.Code != http.StatusOK {
		t.Fatalf("bob purge: %d %s", rr.Code, rr.Body.String())
	}
	if len(res.Purged) != 1 || res.Purged[0] != bobNode || len(res.Skipped) != 2 {
		t.Fatalf("bob purge = %+v, want only his own node purged", res)
	}
	if _, err := os.Stat(bobCopy); !os.IsNotExist(err) {
		t.Errorf("bob's trash copy still exists: %v", err)
	}
	if _, err := os.Stat(aliceCopy); err != nil {
		t.Errorf("alice's trash copy was touched: %v", err)
	}

	// Alice's "all" takes only her own node.
	_, res = post("alice", "", map[string]any{"all": true})
	if len(res.Purged) != 1 || res.Purged[0] != aliceNode {
		t.Fatalf("alice all = %+v, want only her node", res)
	}

	// Restore of a purged node is refused.
	if rr := serve(srv, adminReq(http.MethodPost, "/api/v1/assets/"+itoa(aliceNode)+"/restore", nil)); rr.Code != http.StatusConflict {
		t.Errorf("restore purged: status %d, want 409 (%s)", rr.Code, rr.Body.String())
	}

	// The detail route says it is gone for good.
	rr = serve(srv, adminReq(http.MethodGet, "/api/v1/assets/"+itoa(aliceNode), nil))
	var detail struct {
		Purged bool `json:"purged"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &detail)
	if rr.Code != http.StatusOK || !detail.Purged {
		t.Errorf("GET purged asset: status %d purged=%v, want 200 purged=true", rr.Code, detail.Purged)
	}

	// Only the scanned node is still listed as trashed; an admin purges it.
	rr = serve(srv, adminReq(http.MethodGet, "/api/v1/assets?lifecycleState=TRASHED", nil))
	var list struct {
		Total int64 `json:"total"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &list)
	if list.Total != 1 {
		t.Errorf("TRASHED list total = %d, want 1 (purged nodes are hidden)", list.Total)
	}
	_, res = post("admin", "dam-admins", map[string]any{"all": true})
	if len(res.Purged) != 1 || res.Purged[0] != scannedNode {
		t.Fatalf("admin all = %+v, want the scanned node", res)
	}
	if _, err := os.Stat(scannedCopy); !os.IsNotExist(err) {
		t.Errorf("scanned trash copy still exists: %v", err)
	}

	// A resumed "all" takes only ids after afterId, and reports the cursor.
	rr, res = post("admin", "dam-admins", map[string]any{"all": true, "afterId": scannedNode})
	var resumed struct {
		HasMore     bool  `json:"hasMore"`
		NextAfterID int64 `json:"nextAfterId"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &resumed)
	if rr.Code != http.StatusOK || len(res.Purged) != 0 || resumed.HasMore || resumed.NextAfterID != scannedNode {
		t.Errorf("resumed all = %d %+v %+v, want nothing purged, no more, cursor kept", rr.Code, res, resumed)
	}

	// Neither ids nor all: 422.
	if rr, _ := post("admin", "dam-admins", map[string]any{}); rr.Code != http.StatusUnprocessableEntity {
		t.Errorf("empty body: status %d, want 422", rr.Code)
	}
}
