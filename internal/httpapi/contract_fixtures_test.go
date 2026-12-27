package httpapi

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/agent"
	"github.com/s3ntin3l8/branchdam/internal/inbox"
	"github.com/s3ntin3l8/branchdam/internal/naming"
)

// The agent-API contract fixtures (X1): one JSON file per request and
// response body of every /api/v1/agent/* route, generated from the
// server's own DTOs, so branchdam-agent and branchdam-mobile can pin a
// copy and diff their own DTOs against it instead of against a mock.
//
// Every fixture sets every field: requireAllFieldsSet fails when a DTO
// gains a field the fixture leaves at its zero value, so a new field
// always reaches the fixtures -- and from there the clients' pinned
// copies -- instead of drifting silently.
//
// Regenerate with `make contract-fixtures` (go test -run
// TestContractFixtures -update-contract ./internal/httpapi/).
var updateContract = flag.Bool("update-contract", false, "rewrite docs/contract/fixtures from the server DTOs")

const contractFixtureDir = "../../docs/contract/fixtures"

// Low-entropy example values: real hex/base64 shapes without looking like
// secrets to scanners.
const (
	fxFullHash  = "abababababababababababababababababababababababababababababababab"
	fxFullHash2 = "bdbdbdbdbdbdbdbdbdbdbdbdbdbdbdbdbdbdbdbdbdbdbdbdbdbdbdbdbdbdbdbd"
	fxFastHash  = "cdcdcdcdcdcdcdcd"
	fxPathHash  = "efefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefef"
	fxNodeUUID  = "11111111-1111-4111-8111-111111111111"
	fxNodeUUID2 = "22222222-2222-4222-8222-222222222222"
	fxEventUUID = "33333333-3333-4333-8333-333333333333"
	fxAgentID   = "workstation-01"
	fxScopeID   = "4444444444444444444444444444444444444444444444444444444444444444"
	// fxOldScope is the scope a migrating agent retires; it must differ
	// from fxScopeID, or the handler skips the retirement.
	fxOldScope = "5555555555555555555555555555555555555555555555555555555555555555"
)

func strp(s string) *string   { return &s }
func i64p(n int64) *int64     { return &n }
func f64p(f float64) *float64 { return &f }

// contractFixtures returns every fixture by file stem. Values are fully
// populated so the fixture shows every field the server reads or writes.
func contractFixtures(t *testing.T) map[string]any {
	t.Helper()
	fx := map[string]any{}

	var hello AgentHelloOutput
	hello.Body.OK = true
	hello.Body.Version = "1.2.3"
	fx["hello_response"] = hello.Body

	var hsIn AgentHandshakeInput
	hsIn.Body.AgentID = fxAgentID
	hsIn.Body.ClientVersion = "0.9.0"
	hsIn.Body.LastProcessedEventUUID = fxEventUUID
	hsIn.Body.CurrentKeyID = i64p(7)
	fx["handshake_request"] = hsIn.Body

	var hsOut AgentHandshakeOutput
	hsOut.Body.OK = true
	hsOut.Body.ServerID = "0f8b6c1e-4d2a-4b7e-9a35-2c6f1d8e7a90"
	hsOut.Body.ServerVersion = "1.2.3"
	hsOut.Body.APIVersion = agentAPIVersion
	hsOut.Body.Capabilities = []string{capUpload, capTUSUpload, capRemovals, capRebase, capNodeStatus,
		capCatalogSnapshot, capResolveSnapshot, capCheckContent, capTelemetry, capImports, capResolveClipMatching}
	hsOut.Body.MinClientVersion = "0.9.0"
	hsOut.Body.ServerTimeUnix = 1760000000
	hsOut.Body.AcknowledgedEventUUID = fxEventUUID
	hsOut.Body.PendingEventsCount = 2
	hsOut.Body.FailedEventsCount = 1
	hsOut.Body.PendingRemovalsCount = 3
	hsOut.Body.NamingTemplate = naming.DefaultPathTemplate
	hsOut.Body.DeleteDefault = "ask"
	hsOut.Body.DeleteAction = "hide_and_review"
	hsOut.Body.CurrentKeyID = 7
	hsOut.Body.PendingRotation = &pendingRotationDTO{
		KeyID:                8,
		APIKey:               "", // never sent in the clear: see contractZeroOK
		SealedAPIKey:         "v1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		PreviousKeyExpiresAt: 1760086400,
	}
	hsOut.Body.StorageLocations = []agentStorageLocationDTO{
		// Writable: readOnly false is its wire value (contractZeroOK).
		{ID: 3, Name: "Master Archive", Tier: "TIER3_MASTER_ARCHIVE", RootPath: "/data/archive", ReadOnly: false},
		{ID: 4, Name: "Old Archive", Tier: "TIER3_MASTER_ARCHIVE", RootPath: "/data/old-archive", ReadOnly: true},
	}
	hsOut.Body.IngestTarget = &agentIngestTargetDTO{StorageLocationID: 3, FreeBytes: 412316860416, TotalBytes: 1000204886016, LowSpace: false}
	hsOut.Body.TrashOnDeviceDeletion = true
	hsOut.Body.InboxConfigured = true
	fx["handshake_response"] = hsOut.Body

	// Event payloads: the inner JSON each eventType carries, double-encoded
	// as a string in the envelope's payload (see events_request).
	nodeCreated := agent.NodeCreatedPayload{
		NodeUUID:           fxNodeUUID,
		StorageLocationID:  3,
		FilePath:           "/data/archive/2025/2025-10-16/A001_C002.MOV",
		FileName:           "A001_C002.MOV",
		FileExt:            "mov",
		SizeBytes:          1048576,
		MtimeUnix:          1760000000,
		FastHash:           strp(fxFastHash),
		FullHash:           strp(fxFullHash),
		SourcePathHash:     strp(fxPathHash),
		Phash:              i64p(-4242424242),
		CameraModel:        strp("FX3"),
		CameraSerial:       strp("5012345"),
		LensModel:          strp("FE 24-70mm F2.8 GM II"),
		CapturedAtUnix:     i64p(1759990000),
		OriginalDocumentID: strp("xmp.did:0001"),
		DocumentID:         strp("xmp.did:0002"),
		DerivedFromID:      strp("xmp.did:0000"),
		FilenameStem:       strp("A001_C002"),
		GPSLatitude:        f64p(52.52),
		GPSLongitude:       f64p(13.405),
	}
	fx["event_node_created"] = nodeCreated
	fx["event_edge_attached"] = agent.EdgeAttachedPayload{
		SourceNodeUUID:   fxNodeUUID,
		TargetNodeUUID:   fxNodeUUID2,
		RelationshipType: "PROXY_OF",
		// 0.60 base + same_capture_day + same_camera_model: what
		// internal/graph's filename_stem resolver scores this evidence.
		Confidence: 0.85,
		Tier:       2,
		Resolver:   "filename_stem",
		// The shape internal/graph's filename_stem resolver writes: the
		// lowercased stem plus its corroboration keys.
		EvidenceJSON: json.RawMessage(`{"filename_stem":"a001_c002","same_capture_day":true,"same_camera_model":"FX3"}`),
		// SourceNodeID, TargetNodeID and ReviewState stay unset: see
		// contractZeroOK.
	}
	fx["event_node_moved"] = agent.NodeMovedPayload{
		NodeUUID:             fxNodeUUID,
		NewFilePath:          "/data/archive/2025/2025-10-17/A001_C002.MOV",
		NewFileName:          "A001_C002.MOV",
		NewStorageLocationID: 3,
		MtimeUnix:            1760000500,
	}
	fx["event_node_deleted"] = agent.NodeDeletedPayload{NodeUUID: fxNodeUUID, Scope: agent.DeleteScopeEverywhere}
	fx["event_node_restored"] = agent.NodeRestoredPayload{NodeUUID: fxNodeUUID}
	fx["event_path_rebased"] = agent.PathRebasedPayload{
		NodeUUID:                fxNodeUUID,
		TargetFilePath:          "/data/archive/2025/2025-10-16/A001_C002.MOV",
		TargetFileName:          "A001_C002.MOV",
		TargetStorageLocationID: 3,
		MtimeUnix:               1760000000,
		FastHash:                strp(fxFastHash),
		FullHash:                strp(fxFullHash),
		SizeBytes:               1048576,
	}
	fx["event_virtual_node_created"] = agent.VirtualNodeCreated{
		NodeUUID:     fxNodeUUID2,
		FilePath:     "/virtual/resolve/workstation-01/Edit-a2bb3478",
		DisplayName:  "Edit v3",
		ProjectType:  "resolve_project",
		EvidenceJSON: json.RawMessage(`{"project":"Edit"}`),
	}

	payload, err := json.Marshal(nodeCreated)
	if err != nil {
		t.Fatal(err)
	}
	var evIn AgentEventInput
	evIn.Body.EventUUID = fxEventUUID
	evIn.Body.AgentID = fxAgentID
	evIn.Body.EventType = agent.EventNodeCreated
	evIn.Body.Payload = string(payload)
	fx["events_request"] = evIn.Body

	var evOut AgentEventOutput
	evOut.Body.EventID = fxEventUUID // the event UUID, minted by the server when the request has none
	fx["events_response"] = evOut.Body

	var rbIn AgentRebaseInput
	rbIn.Body.NodeUUID = fxNodeUUID
	rbIn.Body.TargetPath = "/data/archive/2025/2025-10-16/A001_C002.MOV"
	rbIn.Body.MtimeUnix = 1760000000
	rbIn.Body.FileName = "A001_C002.MOV"
	rbIn.Body.FileExt = "mov"
	rbIn.Body.SizeBytes = 1048576
	rbIn.Body.FastHash = strp(fxFastHash)
	rbIn.Body.FullHash = strp(fxFullHash)
	rbIn.Body.StorageLocationID = 3
	fx["rebase_request"] = rbIn.Body

	var rbOut AgentRebaseOutput
	rbOut.Body.ID = 10
	rbOut.Body.NodeUUID = fxNodeUUID
	rbOut.Body.StorageLocationID = 3
	rbOut.Body.FilePath = "/data/archive/2025/2025-10-16/A001_C002.MOV"
	rbOut.Body.Status = "REBASED"
	fx["rebase_response"] = rbOut.Body

	var nsIn AgentNodeStatusInput
	nsIn.Body.NodeUUIDs = []string{fxNodeUUID, fxNodeUUID2}
	fx["node_status_request"] = nsIn.Body

	var nsOut AgentNodeStatusOutput
	nsOut.Body.Statuses = []AgentNodeStatusEntry{{
		NodeUUID:          fxNodeUUID2,
		Found:             true,
		CanonicalNodeUUID: fxNodeUUID,
		LifecycleState:    "ACTIVE",
		Tier:              "TIER3_MASTER_ARCHIVE",
		Verified:          true,
		FullHash:          fxFullHash,
		IngestFullHash:    fxFullHash2,
	}}
	fx["node_status_response"] = nsOut.Body

	fx["check_content_query"] = queryFixture(t, AgentCheckContentInput{
		FastHash:  fxFastHash,
		FullHash:  fxFullHash,
		SizeBytes: 1048576,
	})
	fx["check_content_response"] = AgentCheckContentResult{
		Found:          true,
		PossibleMatch:  true,
		NodeUUID:       fxNodeUUID,
		FilePath:       "/data/archive/2025/2025-10-16/A001_C002.MOV",
		RelativePath:   "2025/2025-10-16/A001_C002.MOV",
		LifecycleState: "ACTIVE",
		IndexingStatus: "INDEXED_FULL",
	}

	fx["check_content_response_trashed"] = AgentCheckContentResult{
		Trashed:  true,
		NodeUUID: fxNodeUUID,
	}

	fx["assets_query"] = queryFixture(t, AgentListAssetsInput{
		Limit:  100,
		Cursor: encodeAgentAssetsCursor(1760000000, 4242),
		Q:      "a001",
	})
	fx["assets_response"] = AgentListAssetsResult{
		Items: []AgentAssetItem{{
			NodeUUID:       fxNodeUUID,
			FullHash:       fxFullHash,
			FileName:       "A001_C002.MOV",
			SizeBytes:      1048576,
			MimeType:       "video/quicktime",
			CapturedAtUnix: 1759990000,
			IndexedAtUnix:  1760000000,
			LifecycleState: "ACTIVE",
			Verified:       true,
			Tier:           "TIER3_MASTER_ARCHIVE",
		}},
		NextCursor: encodeAgentAssetsCursor(1760000000, 4242),
	}

	fx["removals_query"] = queryFixture(t, AgentListRemovalsInput{
		Limit:  100,
		Cursor: encodeAgentRemovalsCursor(41),
	})
	fx["removals_response"] = AgentListRemovalsResult{
		Items:      []AgentRemovalItem{{ID: 42, NodeUUID: fxNodeUUID, FileName: "A001_C002.MOV", TrashedAt: 1760000000}},
		NextCursor: encodeAgentRemovalsCursor(42),
	}
	var ackIn AgentAckRemovalsInput
	ackIn.Body.Results = []AgentRemovalResult{{ID: 42, Result: "removed"}}
	fx["removals_ack_request"] = ackIn.Body
	fx["removals_ack_response"] = AgentAckRemovalsResult{Recorded: 1, Ignored: []int64{43}}

	fx["asset_detail_response"] = AgentAssetDetail{
		AgentAssetItem: AgentAssetItem{
			NodeUUID:       fxNodeUUID,
			FullHash:       fxFullHash,
			FileName:       "A001_C002.MOV",
			SizeBytes:      1048576,
			MimeType:       "video/quicktime",
			CapturedAtUnix: 1759990000,
			IndexedAtUnix:  1760000000,
			LifecycleState: "ACTIVE",
			Verified:       true,
			Tier:           "TIER3_MASTER_ARCHIVE",
		},
		CapturedAt:        "2025-10-09T08:06:40+02:00",
		CaptureTimeSource: "exif_local",
		CameraMake:        "Canon",
		CameraModel:       "EOS R5",
		LensModel:         "RF24-70mm F2.8 L IS USM",
		Width:             1920,
		Height:            1080,
		DurationMs:        12500,
		ThumbState:        "READY",
		Tags:              []string{"holiday", "sunset"},
	}

	fx["collections_response"] = AgentCollectionsResult{Items: []AgentCollectionItem{
		{
			ID: 9, Name: "Family favourites", Shared: true,
			CapturedFrom: "2026-01-01T00:00:00+01:00", CapturedTo: "2027-01-01T00:00:00+01:00",
			HasOtherFilters: true, QueryValid: true,
		},
		{
			ID: 7, Name: "Lisbon trip", Shared: true,
			CapturedFrom: "2026-08-10T00:00:00+02:00", CapturedTo: "2026-08-25T00:00:00+02:00",
			HasOtherFilters: true, QueryValid: true,
		},
	}}

	fx["source_status_query"] = queryFixture(t, AgentSourceStatusInput{
		SourcePathHash: fxPathHash,
		SourcePath:     fxPathHash,
	})
	fx["source_status_response"] = AgentSourceStatusResult{
		Tracked:        true,
		NodeUUID:       fxNodeUUID,
		FilePath:       "/data/archive/2025/2025-10-16/A001_C002.MOV",
		IndexingStatus: "INDEXED_FULL",
		LifecycleState: "ACTIVE",
	}

	var rsIn ResolveSnapshotInput
	rsIn.Body.AgentID = fxAgentID
	rsIn.Body.ScopeID = fxScopeID
	rsIn.Body.Timelines = []ResolveSnapshotTimeline{{
		TimelineID:   "tl-0001",
		NodeUUID:     fxNodeUUID2,
		FilePath:     "/virtual/resolve/workstation-01/Edit-a2bb3478",
		DisplayName:  "Edit v3",
		EvidenceJSON: json.RawMessage(`{"project":"Edit"}`),
	}}
	rsIn.Body.Memberships = []ResolveSnapshotMembership{{
		TimelineID:     "tl-0001",
		MediaFilePath:  "/data/archive/2025/2025-10-16/A001_C002.MOV",
		SourceNodeUUID: fxNodeUUID,
		EvidenceJSON:   json.RawMessage(`{"clip":"A001_C002"}`),
		// FastHash and SizeBytes are what a device sends instead of the two
		// fields above for a clip it could not identify.
		FastHash:  "0123456789abcdef",
		SizeBytes: 734003200,
	}}
	rsIn.Body.LegacyTimelineNodeUUIDs = []string{fxNodeUUID}
	rsIn.Body.RetireScopeID = fxOldScope
	rsIn.Body.DryRun = true
	rsIn.Body.Renders = []ResolveSnapshotRender{{
		JobID:           "7b0f3c2e-5a11-4d8e-9c47-1f2a6b9d0e35",
		TimelineID:      "tl-0001",
		FastHash:        "fedcba9876543210",
		SizeBytes:       1468006400,
		RenderedAtUnix:  1760616000,
		DurationSeconds: 93.4,
		MediaFilePaths:  []string{"/data/archive/2025/2025-10-16/A001_C002.MOV"},
	}}
	fx["resolve_snapshot_request"] = rsIn.Body
	fx["resolve_snapshot_response"] = ResolveSnapshotResult{
		Created: 1, Refreshed: 2, Removed: 3, Unchanged: 4, Unresolved: 5, ReviewedConflicts: 6, MatchedByFastHash: 7, MatchedByPath: 8, MatchedByName: 9, FilmsLinked: 10, UsedInCreated: 11, FilmsSuggested: 12,
	}

	fx["catalog_snapshot_request"] = CatalogSnapshotRequest{
		Catalog:  CatalogRef{App: "luminar-neo", Key: "9f2c4d6e8a0b1c3d5e7f9a1b3c5d7e9f"},
		Complete: true,
		Items: []CatalogSnapshotItem{{
			NodeUUID:   fxNodeUUID,
			Rating:     ptr(5),
			Pick:       ptr("pick"),
			ColorLabel: ptr("Red"),
			Edit: &CatalogSnapshotEdit{
				EditedAt: ptr(int64(1797718673)),
				Tools:    []string{"AIEnhanceAdjustmentLayer", "AIStructureEffect"},
			},
		}},
	}
	// The desktop agent's snapshot of XMP sidecar edits.
	fx["catalog_snapshot_request_xmp_sidecar"] = CatalogSnapshotRequest{
		Catalog:  CatalogRef{App: "xmp-sidecar", Key: "1a3c5e7f9b2d4f6a8c0e2b4d6f8a0c2e"},
		Complete: true,
		Items: []CatalogSnapshotItem{{
			NodeUUID:   fxNodeUUID,
			Rating:     ptr(4),
			Pick:       ptr("reject"),
			ColorLabel: ptr("Green"),
			Edit: &CatalogSnapshotEdit{
				EditedAt: ptr(int64(1797718673)),
				Tools:    []string{"lc:settings"},
			},
		}},
	}
	fx["catalog_snapshot_response"] = CatalogSnapshotResult{
		Applied: 1, SkippedUnknownNode: 2, SkippedInvalid: 3, Removed: 4,
	}

	var tIn AgentTelemetryInput
	tIn.Body.AgentID = fxAgentID
	tIn.Body.ClientVersion = "0.9.0"
	tIn.Body.TimestampUnix = 1760000000
	tIn.Body.ScratchStorage = AgentScratchStorageDTO{
		MountPath:            "/Volumes/EditSSD",
		TotalBytes:           1000,
		FreeBytes:            300,
		UsedBytes:            700,
		MirrorsSizeBytes:     100,
		RenderCacheSizeBytes: 50,
		ProxiesSizeBytes:     25,
		PrunableBytes:        10,
	}
	tIn.Body.PruneStats = &AgentPruneStatsDTO{
		LastPruneTimestampUnix: 1759999000,
		LastReclaimedBytes:     4096,
		LastPruneDurationMs:    250,
		PrunedItemCounts:       map[string]int{"mirrors": 3},
	}
	tIn.Body.Mobile = &AgentMobileTelemetryDTO{
		PendingQueueCount: 12,
		FailedQueueCount:  2,
		BackedUpBytes:     8000000000,
		BackedUpCount:     640,
		SafeToFreeBytes:   6000000000,
		SafeToFreeCount:   500,
		BatteryLevel:      35,
		IsCharging:        true,
		NetworkType:       "wifi",
	}
	fx["telemetry_request"] = tIn.Body

	var tOut AgentTelemetryOutput
	tOut.Body.OK = true
	tOut.Body.AcknowledgedAtUnix = 1760000001
	fx["telemetry_response"] = tOut.Body

	var impIn AgentImportPutInput
	impIn.Body = ImportSnapshot{
		Source:            "/Users/me/Videos/card-01",
		State:             "running",
		StartedAt:         time.Date(2026, 12, 9, 23, 11, 27, 0, time.UTC),
		FilesDone:         6,
		FilesTotal:        68,
		FilesFailed:       1,
		FilesQueued:       61,
		BytesDone:         1300000000,
		BytesTotal:        5600000000,
		CurrentFile:       "A001_C002.MOV",
		CurrentPhase:      "uploading",
		CurrentBytesDone:  i64p(138000000),
		CurrentBytesTotal: i64p(193000000),
	}
	fx["imports_request"] = impIn.Body

	// Built from agentUploadHeaders by field name, so a header the
	// handler gains without an example here fails the test.
	uploadExamples := map[string]string{
		"Filename":         "A001_C002.MOV",
		"CameraModel":      "FX3",
		"Blake3Hash":       fxFullHash,
		"SourcePathHash":   fxPathHash,
		"CaptureTimestamp": "1759990000",
		"StorageLocation":  "3",
		"SourceFolder":     "001_0189",
	}
	headers := map[string]string{}
	hv := reflect.ValueOf(agentUploadHeaders)
	for i := 0; i < hv.NumField(); i++ {
		field := hv.Type().Field(i).Name
		ex, ok := uploadExamples[field]
		if !ok {
			t.Fatalf("agentUploadHeaders.%s has no example in the contract fixture", field)
		}
		headers[hv.Field(i).String()] = ex
	}
	fx["upload_request_headers"] = headers
	captured, err := strconv.ParseInt(uploadExamples["CaptureTimestamp"], 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	fx["upload_response"] = AgentUploadResponse{
		NodeUUID:     fxNodeUUID,
		Status:       "UPLOADED",
		BytesWritten: 1048576,
		Blake3Hash:   fxFullHash,
		// What the upload route renders from this fixture's own headers
		// with the default template (upload_engine.go), so it can't drift
		// from the renderer.
		RelativePath: naming.RenderPath(naming.DefaultPathTemplate, naming.TemplateVars{
			CapturedAt:   time.Unix(captured, 0).UTC(),
			CameraModel:  uploadExamples["CameraModel"],
			LensModel:    "", // This fixture has upload headers but no embedded metadata.
			OriginalName: uploadExamples["Filename"],
		}),
	}
	fx["upload_response_deduplicated"] = AgentUploadResponse{
		NodeUUID:       fxNodeUUID,
		Status:         "DEDUPLICATED",
		BytesWritten:   1048576,
		Blake3Hash:     fxFullHash,
		RelativePath:   "2025/2025-10-16/A001_C002.MOV",
		LifecycleState: "TRASHED",
	}

	// Built from agentInboxHeaders by field name, like the upload headers.
	inboxExamples := map[string]string{
		"Filename":   "A001_C002_grade.mov",
		"FileMtime":  "1759990000",
		"Blake3Hash": fxFullHash,
	}
	inboxHeaders := map[string]string{}
	iv := reflect.ValueOf(agentInboxHeaders)
	for i := 0; i < iv.NumField(); i++ {
		field := iv.Type().Field(i).Name
		ex, ok := inboxExamples[field]
		if !ok {
			t.Fatalf("agentInboxHeaders.%s has no example in the contract fixture", field)
		}
		inboxHeaders[iv.Field(i).String()] = ex
	}
	fx["inbox_upload_request_headers"] = inboxHeaders
	fx["inbox_upload_response"] = AgentInboxUploadResponse{
		Status:       inboxStatusReceived,
		ItemID:       12,
		State:        inbox.StateWaiting,
		Blake3Hash:   fxFullHash,
		BytesWritten: 1048576,
	}
	fx["inbox_upload_response_deduplicated"] = AgentInboxUploadResponse{
		Status:         inboxStatusDeduplicated,
		ItemID:         12,
		State:          inbox.StateFiled,
		Reason:         inbox.ReasonDuplicate,
		NodeUUID:       fxNodeUUID,
		LifecycleState: "ACTIVE",
		Blake3Hash:     fxFullHash,
		BytesWritten:   1048576,
	}
	var inboxList AgentListInboxOutput
	inboxList.Body.Items = []agentInboxItemDTO{{
		ItemID:     12,
		FileName:   "A001_C002_grade.mov",
		SizeBytes:  1048576,
		Blake3Hash: fxFullHash,
		State:      inbox.StateFiled,
		Reason:     inbox.ReasonDuplicate,
		NodeUUID:   fxNodeUUID,
		CreatedAt:  1760000000,
		UpdatedAt:  1760000010,
	}}
	fx["inbox_response"] = inboxList.Body
	fx["frame_set_paths"] = frameSetPathCases
	return fx
}

// frameSetPathCase is one docs/contract/fixtures/frame_set_paths.json entry:
// what naming.RenderPath must produce. The agent renders the same paths.
type frameSetPathCase struct {
	SourceFolder string `json:"sourceFolder"`
	FileName     string `json:"fileName"`
	CameraModel  string `json:"cameraModel"`
	CapturedAt   int64  `json:"capturedAt"` // Unix seconds, rendered in UTC
	Template     string `json:"template"`
	Expected     string `json:"expected"`
}

// Expected paths are written out by hand: computing them with RenderPath
// would make the naming test prove nothing.
var frameSetPathCases = []frameSetPathCase{
	{ // timelapse, default template
		SourceFolder: "001_0189", FileName: "TIMELAPSE_0001.JPG", CameraModel: "DJI-Pocket-3",
		CapturedAt: 1786000000, Template: "{yyyy}/{mm}/{original_name}",
		Expected: "2026/08/timelapse_DJI-Pocket-3_001_0189/TIMELAPSE_0001.JPG",
	},
	{ // raw frames, dated folder template
		SourceFolder: "001_0190", FileName: "TIMELAPSE_0412.DNG", CameraModel: "DJI-Pocket-3",
		CapturedAt: 1786000000, Template: "{yyyy}/{yyyy}-{mm}-{dd}_{camera_model}/{original_name}",
		Expected: "2026/2026-08-06_DJI-Pocket-3/timelapse_DJI-Pocket-3_001_0190/TIMELAPSE_0412.DNG",
	},
	{ // one set folder imported on its own, lower-case name
		SourceFolder: "001_0023", FileName: "pano_0007.jpg", CameraModel: "DJI-OsmoAction4",
		CapturedAt: 1786000000, Template: "{yyyy}/{mm}/{original_name}",
		Expected: "2026/08/panorama_DJI-OsmoAction4_001_0023/pano_0007.jpg",
	},
	{ // the camera model is sanitized as a path segment; spaces stay
		SourceFolder: "001_0023", FileName: "PANO_0001.JPG", CameraModel: "Osmo Action 4/Pro",
		CapturedAt: 1786000000, Template: "{original_name}",
		Expected: "panorama_Osmo Action 4_Pro_001_0023/PANO_0001.JPG",
	},
	{ // the folder goes before whatever the template names the file
		SourceFolder: "001_0189", FileName: "TIMELAPSE_0001.JPG", CameraModel: "DJI-Pocket-3",
		CapturedAt: 1786000000, Template: "{yyyy}/{stem}_{dd}.{ext}",
		Expected: "2026/timelapse_DJI-Pocket-3_001_0189/TIMELAPSE_0001_06.JPG",
	},
	{ // not a set folder: renders as before
		SourceFolder: "DJI_001", FileName: "TIMELAPSE_0001.JPG", CameraModel: "DJI-Pocket-3",
		CapturedAt: 1786000000, Template: "{yyyy}/{mm}/{original_name}",
		Expected: "2026/08/TIMELAPSE_0001.JPG",
	},
	{ // not a frame name: renders as before
		SourceFolder: "001_0189", FileName: "DJI_0001.JPG", CameraModel: "DJI-Pocket-3",
		CapturedAt: 1786000000, Template: "{yyyy}/{mm}/{original_name}",
		Expected: "2026/08/DJI_0001.JPG",
	},
	{ // timelapse under {media_type} folder drops the kind prefix
		SourceFolder: "001_0189", FileName: "TIMELAPSE_0001.JPG", CameraModel: "DJI-Pocket-3",
		CapturedAt: 1786000000, Template: "{yyyy}/{mm}/{media_type}/{original_name}",
		Expected: "2026/08/timelapse/DJI-Pocket-3_001_0189/TIMELAPSE_0001.JPG",
	},
	{ // panorama under {media_type} folder drops the kind prefix
		SourceFolder: "001_0023", FileName: "PANO_0001.JPG", CameraModel: "DJI-OsmoAction4",
		CapturedAt: 1786000000, Template: "{yyyy}/{mm}/{media_type}/{original_name}",
		Expected: "2026/08/panorama/DJI-OsmoAction4_001_0023/PANO_0001.JPG",
	},
	{ // timelapse with {media_type} in a mixed segment keeps the kind prefix
		SourceFolder: "001_0189", FileName: "TIMELAPSE_0001.JPG", CameraModel: "DJI-Pocket-3",
		CapturedAt: 1786000000, Template: "{yyyy}-{media_type}/{original_name}",
		Expected: "2026-timelapse/timelapse_DJI-Pocket-3_001_0189/TIMELAPSE_0001.JPG",
	},
	{ // panorama with {media_type} in a mixed segment keeps the kind prefix
		SourceFolder: "001_0023", FileName: "PANO_0001.JPG", CameraModel: "DJI-OsmoAction4",
		CapturedAt: 1786000000, Template: "{yyyy}-{media_type}/{original_name}",
		Expected: "2026-panorama/panorama_DJI-OsmoAction4_001_0023/PANO_0001.JPG",
	},
}

// queryFixture renders a query-parameter input struct as a JSON object
// keyed by its `query` tags, so a GET route's parameters are pinned the
// same way as a body.
func queryFixture(t *testing.T, v any) map[string]any {
	t.Helper()
	out := map[string]any{}
	rv := reflect.ValueOf(v)
	for i := 0; i < rv.NumField(); i++ {
		f := rv.Type().Field(i)
		name, ok := queryParamName(f)
		if !ok {
			// A GET input field with no query name is never read from the
			// request; fail rather than let the fixture miss it.
			t.Fatalf("%T.%s has no query tag", v, f.Name)
		}
		out[name] = rv.Field(i).Interface()
	}
	if len(out) == 0 {
		t.Fatalf("%T has no query fields", v)
	}
	return out
}

// contractZeroOK lists the fields whose zero value IS the wire value, so a
// fixture shows them as the server actually sends them.
var contractZeroOK = map[string]string{
	"handshake_response.PendingRotation.APIKey": "always empty: the rotated key is only ever sent sealed",
	// The writable entry; the second entry pins readOnly true.
	"handshake_response.StorageLocations[0].ReadOnly": "a writable location sends readOnly false",
	"handshake_response.IngestTarget.LowSpace":        "a disk with room sends lowSpace false",
	// The drainer refuses an edge event that sets either id
	// (ErrMalformedPayload, internal/agent/types.go): agents send node
	// UUIDs only, and the omitempty ids are absent on the wire.
	"event_edge_attached.SourceNodeID": "must be absent: a non-zero id fails the event",
	"event_edge_attached.TargetNodeID": "must be absent: a non-zero id fails the event",
	// Deprecated and ignored by the drainer (it refuses only CONFIRMED and
	// REJECTED); agents leave it out.
	"event_edge_attached.ReviewState":               "deprecated: agents leave it out",
	"check_content_response.Trashed":                "set (with found: false) only when no live node but a trashed, unpurged one holds the content; see check_content_response_trashed",
	"check_content_response_trashed.Found":          "false: found means a live node",
	"check_content_response_trashed.PossibleMatch":  "false: possibleMatch mirrors found on a full-hash request",
	"check_content_response_trashed.FilePath":       "a trashed node's path is not disclosed",
	"check_content_response_trashed.RelativePath":   "a trashed node's path is not disclosed",
	"check_content_response_trashed.LifecycleState": "not reported for a trashed node; trashed: true says it",
	"check_content_response_trashed.IndexingStatus": "not reported for a trashed node",
	"inbox_upload_response.Reason":                  "a new item has no reason yet",
	"inbox_upload_response.NodeUUID":                "a new item has no node yet",
	"inbox_upload_response.LifecycleState":          "set only when the answer is a node",
	"upload_response.LifecycleState":                "set only on a DEDUPLICATED answer (ACTIVE, HIDDEN or TRASHED); omitted on UPLOADED",
}

// contractZeroOKUsed records which contractZeroOK keys requireAllFieldsSet
// actually consulted, so a key that stops matching a field path fails the
// test instead of silently exempting nothing.
var contractZeroOKUsed = map[string]bool{}

// requireAllFieldsSet fails for any exported field (recursively) still at
// its zero value, so a fixture can't silently miss a new DTO field.
// Booleans must be true for the same reason.
func requireAllFieldsSet(t *testing.T, path string, v reflect.Value) {
	t.Helper()
	if _, ok := contractZeroOK[path]; ok {
		contractZeroOKUsed[path] = true
		return
	}
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			t.Errorf("%s is nil: set it in the contract fixture", path)
			return
		}
		requireAllFieldsSet(t, path, v.Elem())
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			f := v.Type().Field(i)
			if !f.IsExported() || f.Tag.Get("json") == "-" {
				continue
			}
			requireAllFieldsSet(t, path+"."+f.Name, v.Field(i))
		}
	case reflect.Slice, reflect.Map:
		if v.Len() == 0 {
			t.Errorf("%s is empty: set it in the contract fixture", path)
			return
		}
		if v.Kind() == reflect.Slice && v.Type().Elem().Kind() != reflect.Uint8 {
			for i := 0; i < v.Len(); i++ {
				requireAllFieldsSet(t, fmt.Sprintf("%s[%d]", path, i), v.Index(i))
			}
		}
		if v.Kind() == reflect.Map {
			// Map-backed fixtures (query parameters, upload headers,
			// count maps) need every value set, not only a non-empty map.
			for _, k := range v.MapKeys() {
				requireAllFieldsSet(t, fmt.Sprintf("%s[%v]", path, k), v.MapIndex(k))
			}
		}
	default:
		if v.IsZero() {
			t.Errorf("%s is the zero value: set it in the contract fixture", path)
		}
	}
}

func encodeFixture(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return append(b, '\n')
}

// handWrittenFixtures are fixtures that are not generated from a DTO; their
// own package's test reads them (filename_stems: internal/naming).
var handWrittenFixtures = map[string]bool{"filename_stems": true}

// TestContractFixtures pins docs/contract/fixtures to the server DTOs.
func TestContractFixtures(t *testing.T) {
	t.Parallel()
	fx := contractFixtures(t)
	names := make([]string, 0, len(fx))
	for name := range fx {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		requireAllFieldsSet(t, name, reflect.ValueOf(fx[name]))
	}
	for key := range contractZeroOK {
		if !contractZeroOKUsed[key] {
			t.Errorf("contractZeroOK[%q] matches no fixture field: fix or remove it", key)
		}
	}

	if *updateContract {
		if err := os.MkdirAll(contractFixtureDir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range names {
		want := encodeFixture(t, fx[name])
		path := filepath.Join(contractFixtureDir, name+".json")
		if *updateContract {
			if err := os.WriteFile(path, want, 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("%s: %v (run make contract-fixtures)", path, err)
			continue
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s is stale: the server DTO changed. Run make contract-fixtures and update the clients' pinned copies.\n--- got\n%s\n--- want\n%s", path, got, want)
		}
	}

	// No stray fixture: every file in the directory is generated here, so
	// a removed DTO can't leave a fixture the clients keep trusting.
	entries, err := os.ReadDir(contractFixtureDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		stem := strings.TrimSuffix(e.Name(), ".json")
		if _, ok := fx[stem]; !ok && strings.HasSuffix(e.Name(), ".json") && !handWrittenFixtures[stem] {
			if *updateContract {
				if err := os.Remove(filepath.Join(contractFixtureDir, e.Name())); err != nil {
					t.Fatal(err)
				}
				continue
			}
			t.Errorf("%s/%s is not generated by TestContractFixtures; remove it or add it there", contractFixtureDir, e.Name())
		}
	}
}

// TestContractFixturesDecodeIntoServerDTOs: every request fixture decodes
// strictly (no unknown field) into the DTO the route reads, so a fixture
// is what the server accepts, not just what it would encode.
func TestContractFixturesDecodeIntoServerDTOs(t *testing.T) {
	t.Parallel()
	var (
		hs    AgentHandshakeInput
		ev    AgentEventInput
		rb    AgentRebaseInput
		ns    AgentNodeStatusInput
		rs    ResolveSnapshotInput
		cs    CatalogSnapshotRequest
		csXMP CatalogSnapshotRequest
		te    AgentTelemetryInput
		imp   AgentImportPutInput
		ack   AgentAckRemovalsInput
	)
	targets := map[string]any{
		"handshake_request":        &hs.Body,
		"events_request":           &ev.Body,
		"rebase_request":           &rb.Body,
		"node_status_request":      &ns.Body,
		"resolve_snapshot_request": &rs.Body,
		"catalog_snapshot_request": &cs,
		// Not named *_request, so the check below would not ask for it.
		"catalog_snapshot_request_xmp_sidecar": &csXMP,
		"telemetry_request":                    &te.Body,
		"imports_request":                      &imp.Body,
		"removals_ack_request":                 &ack.Body,
		"event_node_created":                   &agent.NodeCreatedPayload{},
		"event_edge_attached":                  &agent.EdgeAttachedPayload{},
		"event_node_moved":                     &agent.NodeMovedPayload{},
		"event_node_deleted":                   &agent.NodeDeletedPayload{},
		"event_node_restored":                  &agent.NodeRestoredPayload{},
		"event_path_rebased":                   &agent.PathRebasedPayload{},
		"event_virtual_node_created":           &agent.VirtualNodeCreated{},
	}
	queryTargets := map[string]any{
		"check_content_query": &AgentCheckContentInput{},
		"source_status_query": &AgentSourceStatusInput{},
		"assets_query":        &AgentListAssetsInput{},
		"removals_query":      &AgentListRemovalsInput{},
	}
	// Every request, query and event fixture must be decoded here;
	// a new one that isn't listed fails instead of silently skipping the
	// strict check.
	entries, err := os.ReadDir(contractFixtureDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		name := strings.TrimSuffix(e.Name(), ".json")
		if strings.HasSuffix(name, "_request") || strings.HasPrefix(name, "event_") {
			if _, ok := targets[name]; !ok {
				t.Errorf("%s is a request fixture with no DTO in this test's targets", name)
			}
		}
		if strings.HasSuffix(name, "_query") {
			if _, ok := queryTargets[name]; !ok {
				t.Errorf("%s is a query fixture with no input struct in this test's queryTargets", name)
			}
		}
	}
	for name, dst := range queryTargets {
		b, err := os.ReadFile(filepath.Join(contractFixtureDir, name+".json"))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := decodeQueryFixture(b, dst); err != nil {
			t.Errorf("%s does not decode into %T: %v", name, dst, err)
		}
	}
	for name, dst := range targets {
		b, err := os.ReadFile(filepath.Join(contractFixtureDir, name+".json"))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
		if err := dec.Decode(dst); err != nil {
			t.Errorf("%s does not decode into %T: %v", name, dst, err)
		}
	}
}

// decodeQueryFixture decodes a query fixture into a GET input struct by its
// `query` tags, the names huma reads, failing on any key no field takes.
func decodeQueryFixture(b []byte, dst any) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	rv := reflect.ValueOf(dst).Elem()
	fields := map[string]reflect.Value{}
	for i := 0; i < rv.NumField(); i++ {
		f := rv.Type().Field(i)
		name, ok := queryParamName(f)
		if !ok {
			// Never read from the request; queryFixture refuses it too.
			return fmt.Errorf("%s has no query tag", f.Name)
		}
		fields[name] = rv.Field(i)
	}
	for key, val := range raw {
		f, ok := fields[key]
		if !ok {
			return fmt.Errorf("unknown query parameter %q", key)
		}
		if err := json.Unmarshal(val, f.Addr().Interface()); err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
	}
	return nil
}

// queryParamName is the query parameter huma reads a GET input field from:
// the tag's name before the first comma (`query:"x,explode"`). ok is false
// for a field huma never reads (no tag, or a tag like `query:",explode"`).
// queryFixture and decodeQueryFixture both use it, so the fixture's keys
// and the decoder's fields can't disagree.
func queryParamName(f reflect.StructField) (string, bool) {
	name, _, _ := strings.Cut(f.Tag.Get("query"), ",")
	return name, name != ""
}

func ptr[T any](v T) *T { return &v }
