package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

type storageHealthPhonesBody struct {
	Agents     []agentScratchHealthDTO `json:"agents"`
	Phones     []phoneHealthDTO        `json:"phones"`
	Unreported []unreportedPairingDTO  `json:"unreported"`
}

func getStorageHealthPhones(t *testing.T, srv *Server) storageHealthPhonesBody {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/storage-health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/storage-health status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var body storageHealthPhonesBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal storage-health: %v", err)
	}
	return body
}

func pairTestPhone(t *testing.T, database *db.DB, agentID, label string) {
	t.Helper()
	ctx := context.Background()
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.CreateDevicePairing(ctx, sqlcgen.CreateDevicePairingParams{
			AgentID: agentID, FriendlyLabel: label, CreatedAt: clock.Now().Unix(), CreatedBy: "user:test",
		})
		return err
	}); err != nil {
		t.Fatalf("pair %s: %v", agentID, err)
	}
}

func postTelemetry(t *testing.T, srv *Server, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/telemetry", bytesOfJSON(t, body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", routeTestAgentKey)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

// scratchBlock is the scratchStorage object; the existing contract requires
// every field, so a phone sends zeros for the workstation-only ones.
func scratchBlock(total, free, used int64) map[string]any {
	return map[string]any{
		"mountPath": "", "totalBytes": total, "freeBytes": free, "usedBytes": used,
		"mirrorsSizeBytes": 0, "renderCacheSizeBytes": 0, "proxiesSizeBytes": 0, "prunableBytes": 0,
	}
}

func mobileBlock() map[string]any {
	return map[string]any{
		"pendingQueueCount": 12,
		"failedQueueCount":  2,
		"backedUpBytes":     8000000000,
		"backedUpCount":     640,
		"safeToFreeBytes":   6000000000,
		"safeToFreeCount":   500,
		"batteryLevel":      35,
		"isCharging":        false,
		"networkType":       "cellular",
	}
}

func TestAgentTelemetry_MobileBlockStoredAndReturnedOnStorageHealth(t *testing.T) {
	srv, database, _, _, _, _ := serverWithGuard(t)
	pairTestPhone(t, database, "test-device", "Anna's Pixel")
	// The server holds 500 of the phone's items itself (as 5 nodes here),
	// which caps what the phone's 6 GB / 500 claim can show.
	for i := range 5 {
		addPhoneUpload(t, database, "test-device", fmt.Sprintf("018f0000-0000-7000-8000-0000000000a%d", i), 1000000000, db.HashSourceServer)
	}

	rec := postTelemetry(t, srv, map[string]any{
		"agentId":        "test-device",
		"timestampUnix":  clock.Now().Unix(),
		"scratchStorage": scratchBlock(128000000000, 20000000000, 108000000000),
		"mobile":         mobileBlock(),
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST telemetry status = %d, body = %s", rec.Code, rec.Body.String())
	}

	body := getStorageHealthPhones(t, srv)
	if len(body.Agents) != 0 {
		t.Errorf("a phone report must not create a workstation card, got %d agents", len(body.Agents))
	}
	if len(body.Phones) != 1 {
		t.Fatalf("phones = %d, want 1", len(body.Phones))
	}
	ph := body.Phones[0]
	if ph.AgentID != "test-device" || ph.Label != "Anna's Pixel" {
		t.Errorf("phone identity = %q / %q", ph.AgentID, ph.Label)
	}
	if ph.LastSeenUnix == 0 {
		t.Error("lastSeenUnix not recorded by telemetry")
	}
	if ph.IsStale {
		t.Error("fresh report flagged stale")
	}
	tel := ph.Telemetry
	if tel == nil {
		t.Fatal("telemetry missing")
	}
	if tel.FreeBytes != 20000000000 || tel.TotalBytes != 128000000000 || tel.UsedBytes != 108000000000 {
		t.Errorf("space = %+v", tel)
	}
	if tel.PendingQueueCount != 12 || tel.FailedQueueCount != 2 {
		t.Errorf("queue = %d/%d", tel.PendingQueueCount, tel.FailedQueueCount)
	}
	if tel.BackedUpBytes != 8000000000 || tel.BackedUpCount != 640 || tel.SafeToFreeBytes != 5000000000 || tel.SafeToFreeCount != 5 {
		t.Errorf("backed up / safe to free = %+v", tel)
	}
	if tel.BatteryLevel != 35 || tel.IsCharging || tel.NetworkType != "cellular" {
		t.Errorf("battery/network = %+v", tel)
	}
}

func TestAgentTelemetry_WithoutMobileStillWorks(t *testing.T) {
	srv, database, _, _, _, _ := serverWithGuard(t)
	pairTestPhone(t, database, "test-device", "Studio Mac")

	rec := postTelemetry(t, srv, map[string]any{
		"agentId":        "test-device",
		"timestampUnix":  clock.Now().Unix(),
		"scratchStorage": scratchBlock(1000, 500, 500),
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	body := getStorageHealthPhones(t, srv)
	if len(body.Agents) != 1 {
		t.Errorf("agents = %d, want 1", len(body.Agents))
	}
	if len(body.Phones) != 0 {
		t.Errorf("a workstation must not be listed as a phone, got %+v", body.Phones)
	}
}

func TestAgentTelemetry_MobileValidation(t *testing.T) {
	srv, _, _, _, _, _ := serverWithGuard(t)
	for name, mutate := range map[string]func(m map[string]any){
		"battery over 100": func(m map[string]any) { m["batteryLevel"] = 101 },
		"battery negative": func(m map[string]any) { m["batteryLevel"] = -1 },
		"unknown network":  func(m map[string]any) { m["networkType"] = "satellite" },
		"negative queue":   func(m map[string]any) { m["pendingQueueCount"] = -1 },
	} {
		m := mobileBlock()
		mutate(m)
		rec := postTelemetry(t, srv, map[string]any{
			"agentId": "test-device", "timestampUnix": clock.Now().Unix(), "scratchStorage": scratchBlock(1, 1, 0), "mobile": m,
		})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: status = %d, want 422", name, rec.Code)
		}
	}
}

func TestStorageHealth_PairedPhoneNeverReported(t *testing.T) {
	t.Parallel()
	srv, database, _, _, _, _ := serverWithGuard(t)
	pairTestPhone(t, database, "pixel-9", "Anna's Pixel")
	ctx := context.Background()
	const nodeUUID = "018f0000-0000-7000-8000-0000000000c1"
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		if err := q.SetDevicePairingKind(ctx, sqlcgen.SetDevicePairingKindParams{AgentID: "pixel-9", Kind: "PHONE"}); err != nil {
			return err
		}
		if _, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: nodeUUID, StorageLocationID: 1, FilePath: "/x/IMG_1.jpg", FileName: "IMG_1.jpg",
			LifecycleState: "ACTIVE", GraphStatus: "UNLINKED", IndexingStatus: "INDEXED_SHALLOW",
		}); err != nil {
			return err
		}
		return q.SetNodeCreator(ctx, sqlcgen.SetNodeCreatorParams{NodeUuid: nodeUUID, AgentID: "pixel-9"})
	}); err != nil {
		t.Fatal(err)
	}

	body := getStorageHealthPhones(t, srv)
	if len(body.Phones) != 1 {
		t.Fatalf("phones = %d, want 1", len(body.Phones))
	}
	if len(body.Unreported) != 0 {
		t.Fatalf("unreported = %+v, want none", body.Unreported)
	}
	ph := body.Phones[0]
	if ph.Telemetry != nil {
		t.Errorf("telemetry = %+v, want none", ph.Telemetry)
	}
	if ph.UploadCount != 1 || ph.LastUploadUnix == 0 {
		t.Errorf("uploads = %d at %d", ph.UploadCount, ph.LastUploadUnix)
	}
	if ph.LastSeenUnix != 0 {
		t.Errorf("lastSeenUnix = %d before any contact", ph.LastSeenUnix)
	}
	if ph.IsStale {
		t.Error("a never-reported phone is not stale")
	}
}

func TestStorageHealth_PhoneStaleAfter24h(t *testing.T) {
	t.Parallel()
	now := int64(1_800_000_000)
	pairings := []sqlcgen.ListPhonePairingsRow{{AgentID: "a", FriendlyLabel: "A"}, {AgentID: "b", FriendlyLabel: "B"}}
	reports := []sqlcgen.AgentMobileTelemetry{
		{AgentID: "a", ReportedAt: now - 86400 - 1},
		{AgentID: "b", ReportedAt: now - 86400},
	}
	got := toPhoneHealthDTOs(pairings, reports, now)
	if !got[0].IsStale {
		t.Error("report older than 24h should be stale")
	}
	if got[1].IsStale {
		t.Error("report exactly 24h old should not be stale yet")
	}
}

func TestAgentHandshake_RecordsPairingLastSeen(t *testing.T) {
	t.Parallel()
	srv, database, _, _, _, _ := serverWithGuard(t)
	pairTestPhone(t, database, "test-device", "Anna's Pixel")

	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/handshake", bytesOfJSON(t, map[string]any{"agentId": "test-device"}))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", routeTestAgentKey)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("handshake status = %d, body = %s", rec.Code, rec.Body.String())
	}
	body := getStorageHealthPhones(t, srv)
	if len(body.Phones) != 0 {
		t.Fatalf("unreported pairing should not be listed as a phone, got %+v", body.Phones)
	}
	if len(body.Unreported) != 1 || body.Unreported[0].LastSeenUnix == 0 {
		t.Fatalf("unreported after handshake = %+v", body.Unreported)
	}
}

// addPhoneUpload records a node the device created, with the given size and
// hash provenance.
func addPhoneUpload(t *testing.T, database *db.DB, agentID, nodeUUID string, size int64, source string) {
	t.Helper()
	ctx := context.Background()
	// full_hash is unique, so derive a distinct 64-character one per node.
	hash := strings.Repeat(nodeUUID[len(nodeUUID)-2:], 32)
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: nodeUUID, StorageLocationID: 1, FilePath: "/x/" + nodeUUID + ".jpg", FileName: nodeUUID + ".jpg",
			SizeBytes: size, FullHash: &hash,
			LifecycleState: "ACTIVE", GraphStatus: "UNLINKED", IndexingStatus: "INDEXED_SHALLOW",
		})
		if err != nil {
			return err
		}
		if err := db.RecordFullHashSource(ctx, q, n.ID, &hash, source); err != nil {
			return err
		}
		return q.SetNodeCreator(ctx, sqlcgen.SetNodeCreatorParams{NodeUuid: nodeUUID, AgentID: agentID})
	}); err != nil {
		t.Fatal(err)
	}
}

func TestStorageHealth_PhoneSafeToFreeIsServerVerified(t *testing.T) {
	srv, database, _, _, _, _ := serverWithGuard(t)
	pairTestPhone(t, database, "test-device", "Anna's Pixel")
	// Two uploads the server hashed itself, one it only has a device-asserted hash for.
	addPhoneUpload(t, database, "test-device", "018f0000-0000-7000-8000-0000000000d1", 1000, db.HashSourceServer)
	addPhoneUpload(t, database, "test-device", "018f0000-0000-7000-8000-0000000000d2", 2000, db.HashSourceServer)
	addPhoneUpload(t, database, "test-device", "018f0000-0000-7000-8000-0000000000d3", 4000, db.HashSourceAgent)
	// A node whose full_hash was cleared keeps its SERVER provenance row; that
	// row names another value than the current one, so it must stay inert.
	addPhoneUpload(t, database, "test-device", "018f0000-0000-7000-8000-0000000000d4", 5000, db.HashSourceServer)
	if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		n, err := q.GetMediaNodeByUUID(context.Background(), "018f0000-0000-7000-8000-0000000000d4")
		if err != nil {
			return err
		}
		return q.ClearMediaNodeFullHash(context.Background(), n.ID)
	}); err != nil {
		t.Fatal(err)
	}

	// The phone claims far more is safe to free than the server verified,
	// and more than it says is backed up.
	m := mobileBlock()
	m["backedUpBytes"] = 8000
	m["backedUpCount"] = 10
	m["safeToFreeBytes"] = 60000000000
	m["safeToFreeCount"] = 5000
	rec := postTelemetry(t, srv, map[string]any{
		"agentId": "test-device", "timestampUnix": clock.Now().Unix(),
		"scratchStorage": scratchBlock(1, 1, 0), "mobile": m,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	tel := getStorageHealthPhones(t, srv).Phones[0].Telemetry
	if tel == nil {
		t.Fatal("telemetry missing")
	}
	if tel.SafeToFreeBytes != 3000 || tel.SafeToFreeCount != 2 {
		t.Errorf("safe to free = %d bytes in %d items, want 3000 in 2 (server-verified only)", tel.SafeToFreeBytes, tel.SafeToFreeCount)
	}
	if tel.BackedUpBytes != 8000 || tel.BackedUpCount != 10 {
		t.Errorf("backed up = %d in %d, want as reported", tel.BackedUpBytes, tel.BackedUpCount)
	}
}

func TestStorageHealth_DismissedWorkstationStaysOutOfPhones(t *testing.T) {
	srv, database, _, _, _, _ := serverWithGuard(t)
	pairTestPhone(t, database, "test-device", "Studio Mac")
	rec := postTelemetry(t, srv, map[string]any{
		"agentId": "test-device", "timestampUnix": clock.Now().Unix(), "scratchStorage": scratchBlock(1000, 500, 500),
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	del := httptest.NewRecorder()
	delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/storage-health/agents/test-device", nil)
	delReq.Header.Set("X-Authentik-Username", "admin")
	srv.Handler().ServeHTTP(del, delReq)
	if del.Code != http.StatusOK {
		t.Fatalf("dismiss status = %d, body = %s", del.Code, del.Body.String())
	}

	body := getStorageHealthPhones(t, srv)
	if len(body.Agents) != 0 {
		t.Errorf("dismissed card still listed: %+v", body.Agents)
	}
	if len(body.Phones) != 0 {
		t.Errorf("a dismissed workstation must not become a phone, got %+v", body.Phones)
	}
	if len(body.Unreported) != 0 {
		t.Errorf("a dismissed workstation must not become unreported, got %+v", body.Unreported)
	}
}

func TestStorageHealth_WorkstationLabelAndUnreportedClassification(t *testing.T) {
	t.Parallel()
	srv, database, _, _, _, _ := serverWithGuard(t)
	ctx := context.Background()

	pairTestPhone(t, database, "dev-mac", "macbook")
	pairTestPhone(t, database, "dev-unknown", "desktop")
	pairTestPhone(t, database, "dev-phone", "pixel-fold")
	pairTestPhone(t, database, "dev-ws-dismissed", "old-ws")

	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		if _, err := q.UpsertAgentScratchTelemetry(ctx, sqlcgen.UpsertAgentScratchTelemetryParams{
			AgentID:          "dev-mac",
			ClientVersion:    "1.2.3",
			TimestampUnix:    clock.Now().Unix(),
			MountPath:        "/Volumes/Scratch",
			TotalBytes:       1000,
			FreeBytes:        500,
			UsedBytes:        500,
			PrunedItemCounts: "{}",
		}); err != nil {
			return err
		}
		if err := q.SetDevicePairingKind(ctx, sqlcgen.SetDevicePairingKindParams{
			AgentID: "dev-mac",
			Kind:    "WORKSTATION",
		}); err != nil {
			return err
		}
		if err := q.SetDevicePairingKind(ctx, sqlcgen.SetDevicePairingKindParams{
			AgentID: "dev-phone",
			Kind:    "PHONE",
		}); err != nil {
			return err
		}
		return q.SetDevicePairingKind(ctx, sqlcgen.SetDevicePairingKindParams{
			AgentID: "dev-ws-dismissed",
			Kind:    "WORKSTATION",
		})
	}); err != nil {
		t.Fatal(err)
	}

	body := getStorageHealthPhones(t, srv)

	if len(body.Agents) != 1 {
		t.Fatalf("agents = %d, want 1", len(body.Agents))
	}
	if body.Agents[0].AgentID != "dev-mac" || body.Agents[0].Label != "macbook" {
		t.Errorf("agent = %q / %q, want dev-mac / macbook", body.Agents[0].AgentID, body.Agents[0].Label)
	}

	if len(body.Phones) != 1 || body.Phones[0].AgentID != "dev-phone" {
		t.Errorf("phones = %+v, want only dev-phone", body.Phones)
	}

	if len(body.Unreported) != 1 || body.Unreported[0].AgentID != "dev-unknown" {
		t.Errorf("unreported = %+v, want only dev-unknown", body.Unreported)
	}
}
