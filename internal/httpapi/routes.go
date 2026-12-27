package httpapi

import (
	"context"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/cameramodel"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
)

func (s *Server) registerRoutes(api huma.API) {
	huma.Get(api, "/api/v1/me", s.handleMe)
	huma.Get(api, "/api/v1/config", s.handleConfig)
	huma.Get(api, "/api/v1/config/path-rewrites", s.handleListPathRewrites)

	huma.Get(api, "/api/v1/settings", s.handleGetSettings)
	huma.Get(api, "/api/v1/cameras", s.handleListCameras)
	huma.Put(api, "/api/v1/settings", s.handlePutSettings)
	huma.Post(api, "/api/v1/settings/naming-template/preview", s.handleNamingTemplatePreview)
	huma.Post(api, "/api/v1/settings/retry-failed-thumbnails", s.handleRetryFailedThumbnails)
	huma.Post(api, "/api/v1/maintenance/upload-refile", s.handleUploadRefile)
	huma.Get(api, "/api/v1/settings/luts", s.handleListSettingsLUTs)
	huma.Delete(api, "/api/v1/settings/luts/{profile}", s.handleDeleteSettingsLUT)
	huma.Get(api, "/api/v1/thumbnails/status", s.handleThumbnailStatus)
	huma.Post(api, "/api/v1/restart", s.handlePostRestart)
	huma.Post(api, "/api/v1/backup", s.handlePostBackup)

	huma.Get(api, metricsPath, s.handleMetrics)

	huma.Get(api, "/api/v1/processing/failures", s.handleProcessingFailures)
	huma.Get(api, "/api/v1/processing/hash-status", s.handleProcessingHashStatus)
	huma.Post(api, "/api/v1/processing/retry", s.handleProcessingRetry)

	huma.Get(api, "/api/v1/storage-locations", s.handleListStorageLocations)
	huma.Get(api, "/api/v1/storage-health", s.handleStorageHealth)
	huma.Get(api, "/api/v1/storage-health/locations/{id}/stats", s.handleStorageLocationStats)
	huma.Get(api, "/api/v1/storage-health/agents", s.handleListAgentTelemetry)
	huma.Delete(api, "/api/v1/storage-health/agents/{agentId}", s.handleDeleteAgentTelemetry)
	huma.Put(api, "/api/v1/storage-locations/{id}", s.handlePutStorageLocation)
	huma.Post(api, "/api/v1/prune", s.handlePrune)
	huma.Post(api, "/api/v1/repath/plan", s.handleRepathPlan)
	huma.Register(api, huma.Operation{
		Method:        http.MethodPost,
		Path:          "/api/v1/repath/apply",
		OperationID:   "applyRepath",
		Summary:       "Apply previewed archive re-path moves in the background",
		DefaultStatus: http.StatusAccepted,
		MaxBodyBytes:  maxRepathApplyBodyBytes,
	}, s.handleRepathApply)
	huma.Get(api, "/api/v1/repath/status", s.handleRepathStatus)

	huma.Get(api, "/api/v1/assets", s.handleListAssets)
	huma.Get(api, "/api/v1/assets/{id}/stack", s.handleAssetStack)
	huma.Post(api, "/api/v1/assets/bulk", s.handleBulkAssets)
	huma.Get(api, "/api/v1/assets/facets", s.handleListAssetFacets)
	huma.Get(api, "/api/v1/assets/groups", s.handleListAssetGroups)
	huma.Get(api, "/api/v1/assets/latest-ingest", s.handleLatestIngest)
	huma.Get(api, "/api/v1/assets/{id}", s.handleGetAsset)
	huma.Get(api, "/api/v1/assets/{id}/frames", s.handleListAssetFrames)
	huma.Get(api, "/api/v1/assets/{id}/similar", s.handleListSimilar)
	huma.Delete(api, "/api/v1/assets/{id}", s.handleDeleteAsset)
	huma.Post(api, "/api/v1/assets/{id}/trash", s.handleTrashAsset)
	huma.Post(api, "/api/v1/assets/{id}/restore", s.handleRestoreAsset)
	huma.Post(api, trashPurgePath, s.handlePurgeTrash)
	huma.Get(api, "/api/v1/assets/{id}/metadata", s.handleGetAssetMetadata)
	huma.Get(api, "/api/v1/assets/{id}/graph", s.handleAssetGraph)
	huma.Get(api, "/api/v1/assets/{id}/lineage", s.handleAssetLineage)
	huma.Get(api, "/api/v1/assets/{id}/sync-status", s.handleAssetSyncStatus)
	huma.Post(api, "/api/v1/assets/{id}/sync/retry", s.handleSyncRetry)
	huma.Post(api, "/api/v1/assets/{id}/inherit-metadata", s.handleInheritMetadata)
	huma.Get(api, "/api/v1/assets/{id}/tags", s.handleListAssetTags)
	huma.Post(api, "/api/v1/assets/{id}/tags", s.handleAddAssetTag)
	huma.Delete(api, "/api/v1/assets/{id}/tags/{tag}", s.handleDeleteAssetTag)
	huma.Get(api, "/api/v1/assets/{id}/annotations", s.handleListAssetAnnotations)
	huma.Put(api, "/api/v1/assets/{id}/annotations/description", s.handlePutAssetDescription)
	huma.Get(api, "/api/v1/assets/{id}/fields", s.handleGetAssetFields)
	huma.Put(api, "/api/v1/assets/{id}/fields/{field}", s.handlePutAssetField)
	huma.Get(api, "/api/v1/export/metadata.csv", s.handleExportMetadataCSV)
	huma.Get(api, "/api/v1/export/metadata.zip", s.handleExportMetadataXMP)
	huma.Get(api, "/api/v1/tags", s.handleListTags)
	huma.Post(api, "/api/v1/tags/revert", s.handleRevertAssistantTags)
	huma.Get(api, "/api/v1/assets/{id}/location", s.handleGetAssetLocation)
	huma.Get(api, "/api/v1/assets/{id}/location-suggestion", s.handleGetAssetLocationSuggestion)
	huma.Put(api, "/api/v1/assets/{id}/location", s.handlePutAssetLocation)
	huma.Delete(api, "/api/v1/assets/{id}/location", s.handleDeleteAssetLocation)
	huma.Get(api, "/api/v1/assets/{id}/track", s.handleGetAssetTrack)
	huma.Get(api, "/api/v1/locations", s.handleListLocations)
	huma.Get(api, "/api/v1/locations/points", s.handleListLocationPoints)
	huma.Get(api, "/api/v1/assets/{id}/people", s.handleGetAssetPeople)
	huma.Delete(api, "/api/v1/assets/{id}/people/{name}", s.handleDeleteAssetPerson)
	huma.Get(api, "/api/v1/people", s.handleListPeople)
	huma.Get(api, "/api/v1/assets/{id}/faces", s.handleAssetFaces)
	huma.Get(api, "/api/v1/assets/{id}/transcript", s.handleAssetTranscript)
	huma.Get(api, "/api/v1/assets/{id}/ocr", s.handleAssetOcr)
	huma.Get(api, "/api/v1/assets/{id}/enrichment", s.handleGetAssetEnrichment)
	huma.Get(api, "/api/v1/faces/status", s.handleFaceStatus)
	huma.Get(api, "/api/v1/smart-search/status", s.handleSmartSearchStatus)
	huma.Get(api, "/api/v1/transcribe/status", s.handleTranscribeStatus)
	huma.Delete(api, "/api/v1/assets/{id}/transcript/summary", s.handleDeleteTranscriptSummary)
	huma.Post(api, "/api/v1/assets/{id}/transcript/summary", s.handleRequeueTranscriptSummary)
	huma.Get(api, "/api/v1/llm/status", s.handleLLMStatus)
	huma.Post(api, "/api/v1/llm/test", s.handleLLMTest)
	huma.Get(api, "/api/v1/llm/models", s.handleLLMModels)
	huma.Get(api, "/api/v1/ocr/status", s.handleOcrStatus)
	huma.Get(api, "/api/v1/faces/clusters", s.handleListFaceClusters)
	huma.Get(api, "/api/v1/faces/clusters/{id}", s.handleFaceClusterAppearances)
	huma.Put(api, "/api/v1/faces/clusters/{id}", s.handleNameFaceCluster)
	huma.Delete(api, "/api/v1/faces/clusters/{id}", s.handleForgetFaceCluster)
	huma.Post(api, "/api/v1/faces/clusters/{id}/merge", s.handleMergeFaceCluster)
	huma.Post(api, "/api/v1/faces/clusters/{id}/hide", s.handleHideFaceCluster)
	huma.Post(api, "/api/v1/faces/clusters/{id}/unhide", s.handleUnhideFaceCluster)
	huma.Get(api, "/api/v1/faces/same-person", s.handleListSamePerson)
	huma.Post(api, "/api/v1/faces/same-person/dismiss", s.handleDismissSamePerson)
	huma.Get(api, "/api/v1/faces/review", s.handleFaceReview)
	huma.Get(api, "/api/v1/faces/name-suggestions", s.handleListFaceNameSuggestions)
	huma.Post(api, "/api/v1/faces/name-suggestions/{id}/accept", s.handleAcceptFaceNameSuggestion)
	huma.Post(api, "/api/v1/faces/name-suggestions/{id}/dismiss", s.handleDismissFaceNameSuggestion)
	huma.Post(api, "/api/v1/faces/review/bulk", s.handleFaceReviewBulk)
	huma.Post(api, "/api/v1/faces/appearances/{id}/confirm", s.handleConfirmFace)
	huma.Post(api, "/api/v1/faces/appearances/{id}/reject", s.handleRejectFace)
	huma.Post(api, "/api/v1/faces/appearances/{id}/move", s.handleMoveFace)
	huma.Post(api, "/api/v1/faces/rescan", s.handleFaceRescan)
	huma.Post(api, "/api/v1/faces/rematch", s.handleFaceRematch)
	huma.Delete(api, "/api/v1/faces", s.handleFaceWipe)
	huma.Post(api, "/api/v1/immich/people/sync", s.handleSyncPeople)
	huma.Get(api, "/api/v1/places", s.handleListPlaces)
	huma.Post(api, "/api/v1/places", s.handleCreatePlace)
	huma.Put(api, "/api/v1/places/{id}", s.handleUpdatePlace)
	huma.Delete(api, "/api/v1/places/{id}", s.handleDeletePlace)
	huma.Get(api, "/api/v1/collections", s.handleListCollections)
	huma.Post(api, "/api/v1/collections", s.handleCreateCollection)
	huma.Get(api, "/api/v1/collections/{id}/count", s.handleCollectionCount)
	huma.Get(api, "/api/v1/collections/{id}/assets", s.handleCollectionAssets)
	huma.Put(api, "/api/v1/collections/{id}", s.handleUpdateCollection)
	huma.Delete(api, "/api/v1/collections/{id}", s.handleDeleteCollection)
	huma.Post(api, "/api/v1/collections/{id}/items", s.handleCollectionItems)
	huma.Get(api, "/api/v1/saved-filters", s.handleListSavedFilters)
	huma.Post(api, "/api/v1/saved-filters", s.handleCreateSavedFilter)
	huma.Patch(api, "/api/v1/saved-filters/{id}", s.handleRenameSavedFilter)
	huma.Delete(api, "/api/v1/saved-filters/{id}", s.handleDeleteSavedFilter)
	huma.Get(api, "/api/v1/location-suggestions", s.handleListLocationSuggestions)
	huma.Post(api, "/api/v1/location-suggestions/{id}/confirm", s.handleConfirmLocationSuggestion)
	huma.Post(api, "/api/v1/location-suggestions/{id}/reject", s.handleRejectLocationSuggestion)
	huma.Post(api, "/api/v1/location-suggestions/bulk", s.handleBulkLocationSuggestions)
	huma.Get(api, "/api/v1/tag-rules", s.handleListTagRules)
	huma.Post(api, "/api/v1/tag-rules", s.handleCreateTagRule)
	huma.Post(api, "/api/v1/tag-rules/preview", s.handlePreviewTagRule)
	huma.Put(api, "/api/v1/tag-rules/{id}", s.handleUpdateTagRule)
	huma.Delete(api, "/api/v1/tag-rules/{id}", s.handleDeleteTagRule)
	huma.Post(api, "/api/v1/tag-rules/{id}/preview", s.handlePreviewSavedTagRule)
	huma.Get(api, "/api/v1/tag-rules/suggestions", s.handleListTagRuleSuggestions)
	huma.Post(api, "/api/v1/tag-rules/suggestions/run", s.handleRunTagRuleSuggestions)
	huma.Post(api, "/api/v1/assets/{id}/capture-clock-offset", s.handleSetCaptureClockOffset)
	huma.Put(api, "/api/v1/assets/{id}/capture-time", s.handlePutCaptureTime)
	huma.Delete(api, "/api/v1/assets/{id}/capture-time", s.handleDeleteCaptureTime)
	huma.Post(api, "/api/v1/metadata/capture-timezone/backfill", s.handleRunCaptureTZBackfill)
	huma.Post(api, "/api/v1/tag-rules/suggestions/{prompt}/accept", s.handleAcceptTagRuleSuggestion)

	huma.Get(api, "/api/v1/jobs", s.handleListJobs)
	huma.Get(api, "/api/v1/uploads", s.handleListUploads)
	huma.Get(api, "/api/v1/imports", s.handleListImports)
	huma.Delete(api, "/api/v1/imports/{agentId}/{runId}", s.handleDeleteImport)
	huma.Register(api, huma.Operation{
		Method:      http.MethodPost,
		Path:        "/api/v1/jobs/{id}/cancel",
		OperationID: "cancelJob",
		Summary:     "Cancel an in-flight scan job",
	}, s.handleCancelJob)

	huma.Post(api, "/api/v1/edges", s.handleCreateEdge)
	huma.Get(api, "/api/v1/edges/audit", s.handleAuditQueue)
	huma.Post(api, "/api/v1/edges/{id}/confirm", s.handleConfirmEdge)
	huma.Post(api, "/api/v1/edges/{id}/reject", s.handleRejectEdge)
	huma.Post(api, "/api/v1/edges/{id}/reset-review", s.handleResetEdgeReview)

	huma.Get(api, "/api/v1/audit", s.handleAudit)
	huma.Get(api, "/api/v1/users", s.handleListUsers)

	huma.Register(api, huma.Operation{
		Method:        http.MethodPost,
		Path:          "/api/v1/scan",
		OperationID:   "startScan",
		Summary:       "Start a scan of a storage location",
		DefaultStatus: http.StatusAccepted,
	}, s.handleStartScan)
	huma.Get(api, "/api/v1/progress", s.handleProgress)

	huma.Post(api, "/api/v1/agent/hello", s.handleAgentHello)
	huma.Register(api, huma.Operation{
		Method:        http.MethodPost,
		Path:          "/api/v1/agent/handshake",
		OperationID:   "agentHandshake",
		Summary:       "Execute agent synchronization handshake",
		DefaultStatus: http.StatusOK,
	}, s.handleAgentHandshake)
	huma.Register(api, huma.Operation{
		Method:        http.MethodPost,
		Path:          "/api/v1/agent/events",
		OperationID:   "submitAgentEvent",
		Summary:       "Accept a workstation agent event",
		DefaultStatus: http.StatusAccepted,
	}, s.handleAgentEvent)
	huma.Register(api, huma.Operation{
		Method:        http.MethodPost,
		Path:          "/api/v1/agent/resolve-snapshot",
		OperationID:   "reconcileResolveSnapshot",
		Summary:       "Synchronously reconcile one agent-owned Resolve database snapshot",
		DefaultStatus: http.StatusOK,
		MaxBodyBytes:  MaxResolveSnapshotBodyBytes,
	}, s.handleResolveSnapshot)
	huma.Register(api, huma.Operation{
		Method:        http.MethodPost,
		Path:          "/api/v1/agent/catalog-snapshot",
		OperationID:   "agentCatalogSnapshot",
		Summary:       "Synchronously apply one desktop photo catalog's ratings, picks, colour labels and edit state",
		DefaultStatus: http.StatusOK,
		MaxBodyBytes:  MaxCatalogSnapshotBodyBytes,
	}, s.handleCatalogSnapshot)
	huma.Register(api, huma.Operation{
		Method:        http.MethodPost,
		Path:          "/api/v1/agent/rebase",
		OperationID:   "agentRebasePath",
		Summary:       "Rebase staged media node path",
		DefaultStatus: http.StatusOK,
	}, s.handleAgentRebase)
	huma.Register(api, huma.Operation{
		Method:        http.MethodPost,
		Path:          "/api/v1/agent/node-status",
		OperationID:   "agentNodeStatus",
		Summary:       "Look up lifecycle/verification status for a batch of node UUIDs",
		DefaultStatus: http.StatusOK,
	}, s.handleAgentNodeStatus)
	huma.Register(api, huma.Operation{
		Method:        http.MethodPost,
		Path:          "/api/v1/agent/telemetry",
		OperationID:   "agentTelemetry",
		Summary:       "Submit workstation agent scratch telemetry and prune stats",
		DefaultStatus: http.StatusOK,
	}, s.handleAgentTelemetry)
	huma.Register(api, huma.Operation{
		Method:        http.MethodGet,
		Path:          "/api/v1/agent/check-content",
		OperationID:   "agentCheckContent",
		Summary:       "Pre-flight hash check before byte transfer",
		DefaultStatus: http.StatusOK,
	}, s.handleAgentCheckContent)
	huma.Register(api, huma.Operation{
		Method:        http.MethodGet,
		Path:          "/api/v1/agent/assets",
		OperationID:   "agentListAssets",
		Summary:       "List live assets in the library, one page at a time",
		DefaultStatus: http.StatusOK,
	}, s.handleAgentListAssets)
	huma.Register(api, huma.Operation{
		Method:        http.MethodGet,
		Path:          "/api/v1/agent/removals",
		OperationID:   "agentListRemovals",
		Summary:       "List the caller's pending removals (a server trash that applies everywhere)",
		DefaultStatus: http.StatusOK,
	}, s.handleAgentListRemovals)
	huma.Register(api, huma.Operation{
		Method:        http.MethodPost,
		Path:          "/api/v1/agent/removals/ack",
		OperationID:   "agentAckRemovals",
		Summary:       "Report what the device did with pending removals",
		DefaultStatus: http.StatusOK,
	}, s.handleAgentAckRemovals)
	huma.Register(api, huma.Operation{
		Method:        http.MethodGet,
		Path:          "/api/v1/agent/assets/{nodeUuid}",
		OperationID:   "agentGetAsset",
		Summary:       "Details of one live asset",
		DefaultStatus: http.StatusOK,
	}, s.handleAgentGetAsset)
	huma.Register(api, huma.Operation{
		Method:        http.MethodGet,
		Path:          "/api/v1/agent/collections",
		OperationID:   "agentListCollections",
		Summary:       "List the paired owner's collections with their capture-date ranges",
		DefaultStatus: http.StatusOK,
	}, s.handleAgentListCollections)
	huma.Register(api, huma.Operation{
		Method:        http.MethodGet,
		Path:          "/api/v1/agent/source-status",
		OperationID:   "agentSourceStatus",
		Summary:       "Check if a source path hash is already tracked in the library",
		DefaultStatus: http.StatusOK,
	}, s.handleAgentSourceStatus)
	huma.Register(api, huma.Operation{
		Method:        http.MethodPut,
		Path:          "/api/v1/agent/imports/{runId}",
		OperationID:   "agentImportPut",
		Summary:       "Report idempotent agent import progress snapshot",
		DefaultStatus: http.StatusNoContent,
	}, s.handleAgentImportPut)

	// Companion pairing: per-device API keys for /api/v1/agent/*. All
	// routes are admin-only via auth.RequireAdmin (a device cannot list
	// or revoke other devices). The /qr.svg endpoint is registered
	// directly on the mux from Handler() because Huma's response model
	// is JSON-only and SVG needs raw image/svg+xml.
	s.registerCompanionPairings(api)
	s.registerPats(api)
}

// --- /api/v1/me ---

type MeOutput struct {
	Body struct {
		Kind          string   `json:"kind"`
		Name          string   `json:"name,omitempty"`
		Email         string   `json:"email,omitempty"`
		Groups        []string `json:"groups,omitempty"`
		Authenticated bool     `json:"authenticated"`
		IsAdmin       bool     `json:"isAdmin"`
		// IsLocal is true when the request was authenticated via the
		// session cookie (local chain). The SPA uses this to decide
		// whether a logout button makes sense (a forward-only user
		// can't be logged out from branchDAM).
		IsLocal     bool  `json:"isLocal,omitempty"`
		LocalUserID int64 `json:"localUserId,omitempty"`
		// AttributionUserID is the resolved users.id for this
		// Principal (internal/users.ResolveOrCreate). Non-zero for any
		// authenticated browser request; the SPA pins it on the
		// /api/v1/assets?uploadedByUserId= filter for the "My uploads"
		// view, and resolves it via /api/v1/users for row-level
		// "uploaded by" display. 0 means attribution isn't wired or
		// the principal isn't usable (machine, anonymous).
		AttributionUserID int64 `json:"attributionUserId,omitempty"`
		// MFARequired is true when the local user has MFA enrolled
		// and the current session has NOT yet been MFA-verified.
		// The SPA uses this to branch to the MFA challenge form on
		// page load / reload (review suggestion, PR #459).
		MFARequired bool `json:"mfaRequired,omitempty"`
		// MFAVerified is true when the local user has MFA enrolled
		// AND the current session has been MFA-verified. The SPA
		// uses this to know that the challenge step is complete.
		MFAVerified bool `json:"mfaVerified,omitempty"`
		// MFAEnabled is true when the local user has a TOTP second
		// factor enrolled, whatever the session's state. The account
		// page uses it to offer "set up" or "disable"; MFAVerified
		// alone can't say, because a session verified before the user
		// disabled MFA keeps its verified stamp.
		MFAEnabled bool `json:"mfaEnabled,omitempty"`
	}
}

func (s *Server) handleMe(ctx context.Context, _ *struct{}) (*MeOutput, error) {
	out := &MeOutput{}
	if p, ok := auth.From(ctx); ok {
		out.Body.Kind = string(p.Kind)
		out.Body.Name = p.Name
		out.Body.Email = p.Email
		out.Body.Groups = p.Groups
		out.Body.Authenticated = p.Authenticated
		var allowedGroups []string
		if cfg := s.cfg(); cfg != nil {
			allowedGroups = cfg.Authz.Groups
		}
		localView, _ := auth.FromUser(ctx)
		out.Body.IsAdmin = auth.IsAdmin(p, allowedGroups, localView)
		if localView.UserID != 0 {
			out.Body.IsLocal = true
			out.Body.LocalUserID = localView.UserID
			// Expose MFA state so the SPA can branch to the challenge
			// form on page load / reload (review suggestion, PR #459).
			if s.localAuth != nil && s.localAuth.mfa != nil {
				out.Body.MFAVerified = localView.MFAVerified
				out.Body.MFAEnabled = s.localAuth.mfa.HasMFA(ctx, localView.UserID)
				if !localView.MFAVerified && out.Body.MFAEnabled {
					out.Body.MFARequired = true
				}
			}
		}
		// Lazy-resolve the attribution user id so the SPA can pin the
		// "My uploads" filter without a separate round-trip. The
		// ResolveOrCreate itself is the write path: the first request
		// from a new Authentik user inserts the users row; every later
		// request from the same user is a refresh-on-sight of the
		// denormalized username/email + last_seen_at. A failed
		// resolve leaves AttributionUserID at 0, which the SPA treats
		// as "My uploads disabled" -- never as "show everyone else's".
		if s.attribution != nil && p.Kind == auth.KindUser && p.Authenticated && p.ExternalUID != "" {
			if a, err := s.attribution.ResolveOrCreate(ctx, p); err == nil {
				out.Body.AttributionUserID = a.ID
			}
		}
	}
	return out, nil
}

// --- /api/v1/config ---

type PathRewriteDTO struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type MapConfigDTO struct {
	Enabled     bool   `json:"enabled"`
	TileURL     string `json:"tileUrl"`
	TileURLDark string `json:"tileUrlDark"`
	Renderer    string `json:"renderer"`
	StyleURL    string `json:"styleUrl"`
	TerrainURL  string `json:"terrainUrl"`
	ThreeD      bool   `json:"threeD"`
	Attribution string `json:"attribution"`
	// MapboxToken is a public pk. token (validated at write time), meant for
	// every browser; MapboxStyleURL is a mapbox://styles/USER/ID URL.
	MapboxToken    string `json:"mapboxToken"`
	MapboxStyleURL string `json:"mapboxStyleUrl"`
}

// AssetListConfigDTO is the asset list's server defaults.
type AssetListConfigDTO struct {
	DefaultView        string `json:"defaultView"`
	DefaultSections    string `json:"defaultSections"`
	DefaultRowHeightPx int    `json:"defaultRowHeightPx"`
}

// TrashConfigDTO is the trash behaviour the browser needs to pre-fill its
// trash dialog.
type TrashConfigDTO struct {
	RemoveFromDevicesDefault bool `json:"removeFromDevicesDefault"`
}

type ConfigOutput struct {
	Body struct {
		Version string `json:"version"`
		// SPABuildID is the identifier vite's branchdamBuildStamp plugin
		// wrote into web/dist/BUILD_ID at build time (see web/vite.config.ts).
		// Empty when the embedded bundle is the ci-prebuild.sh stub (no
		// BUILD_ID file). The Settings page compares this against the
		// SPA's own inlined __BRANCHDAM_BUILD__ to flag a stale local
		// embed (binary rebuilt, old web/dist re-embedded).
		SPABuildID   string             `json:"spaBuildId"`
		PathRewrites []PathRewriteDTO   `json:"pathRewrites"`
		Map          MapConfigDTO       `json:"map"`
		AssetList    AssetListConfigDTO `json:"assetList"`
		Trash        TrashConfigDTO     `json:"trash"`
	}
}

func (s *Server) handleConfig(_ context.Context, _ *struct{}) (*ConfigOutput, error) {
	out := &ConfigOutput{}
	out.Body.Version = s.version
	out.Body.SPABuildID = s.spaBuildId
	out.Body.PathRewrites = make([]PathRewriteDTO, 0)
	if cfg := s.cfg(); cfg != nil {
		for _, rw := range cfg.PathRewrites {
			out.Body.PathRewrites = append(out.Body.PathRewrites, PathRewriteDTO{
				From: rw.From,
				To:   rw.To,
			})
		}
		renderer := cfg.Map.Renderer
		if renderer == "" {
			renderer = "raster"
		}
		out.Body.Map = MapConfigDTO{
			Enabled:     cfg.Map.Enabled,
			TileURL:     cfg.Map.TileURL,
			TileURLDark: cfg.Map.TileURLDark,
			Renderer:    renderer,
			StyleURL:    cfg.Map.StyleURL,
			TerrainURL:  cfg.Map.TerrainURL,
			ThreeD:      cfg.Map.ThreeD,
			Attribution: cfg.Map.Attribution,

			MapboxToken:    cfg.Map.MapboxToken,
			MapboxStyleURL: cfg.Map.MapboxStyleURL,
		}
		out.Body.AssetList = AssetListConfigDTO{
			DefaultView:        cfg.AssetList.DefaultView,
			DefaultSections:    cfg.AssetList.DefaultSections,
			DefaultRowHeightPx: cfg.AssetList.DefaultRowHeightPx,
		}
		out.Body.Trash = TrashConfigDTO{RemoveFromDevicesDefault: cfg.Trash.RemoveFromDevicesDefault}
	}
	return out, nil
}

type PathRewritesOutput struct {
	Body []PathRewriteDTO `json:"body"`
}

func (s *Server) handleListPathRewrites(_ context.Context, _ *struct{}) (*PathRewritesOutput, error) {
	out := &PathRewritesOutput{
		Body: make([]PathRewriteDTO, 0),
	}
	if cfg := s.cfg(); cfg != nil {
		for _, rw := range cfg.PathRewrites {
			out.Body = append(out.Body, PathRewriteDTO{
				From: rw.From,
				To:   rw.To,
			})
		}
	}
	return out, nil
}

// --- /api/v1/storage-locations ---

type storageLocationDTO struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	RootPath  string `json:"rootPath"`
	Tier      string `json:"tier"`
	ReadOnly  bool   `json:"readOnly"`
	Prunable  bool   `json:"prunable"`
	IsVirtual bool   `json:"isVirtual"`
}

type ListStorageLocationsOutput struct {
	Body struct {
		Locations []storageLocationDTO `json:"locations"`
	}
}

func (s *Server) handleListStorageLocations(ctx context.Context, _ *struct{}) (*ListStorageLocationsOutput, error) {
	rows, err := s.db.Reader.ListStorageLocations(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("list storage locations", err)
	}
	out := &ListStorageLocationsOutput{}
	out.Body.Locations = make([]storageLocationDTO, len(rows))
	for i, r := range rows {
		out.Body.Locations[i] = storageLocationDTO{
			ID: r.ID, Name: r.Name, RootPath: r.RootPath, Tier: r.Tier,
			ReadOnly: r.ReadOnly != 0, Prunable: r.Prunable != 0,
			IsVirtual: r.IsVirtual != 0,
		}
	}
	return out, nil
}

// cameraNames is the live camera name table (built-in defaults plus config
// cameraNames) every writer of media_nodes.camera_model stores names through.
func (s *Server) cameraNames() *cameramodel.Names {
	if cfg := s.cfg(); cfg != nil {
		return cameramodel.New(cfg.CameraNames)
	}
	return nil
}

// captureZones is the live zone-less capture time configuration
// (cameraTimezones, metadata.defaultTimezone) handed to pipeline.ScanDeps.
func (s *Server) captureZones() pipeline.ZoneSettings {
	if cfg := s.cfg(); cfg != nil {
		return pipeline.ZoneSettingsFromConfig(*cfg)
	}
	return pipeline.ZoneSettings{}
}

// thumbUpdatedAt is the regeneration stamp for the asset DTO: the node's
// updated_at once a thumbnail exists, else 0 (omitted).
func thumbUpdatedAt(n sqlcgen.MediaNode) int64 {
	return thumbStamp(n.ThumbVersion, n.UpdatedAt)
}

// thumbnailURLVersion is the ?v= value of a thumbnail URL: thumbUpdatedAt in
// decimal, "" when there is no stamp. The SPA builds the same string
// (web/src/lib/thumbnailVersion.ts); both are tested against
// web/src/lib/thumbnailVersion.cases.json.
func thumbnailURLVersion(thumbUpdatedAt int64) string {
	if thumbUpdatedAt == 0 {
		return ""
	}
	return strconv.FormatInt(thumbUpdatedAt, 10)
}

// thumbnailVersionMatches reports whether v names the thumbnail n has now.
func thumbnailVersionMatches(n sqlcgen.MediaNode, v string) bool {
	return v != "" && v == thumbnailURLVersion(thumbUpdatedAt(n))
}

// thumbStamp is thumbUpdatedAt for rows that carry only the two columns.
func thumbStamp(thumbVersion string, updatedAt int64) int64 {
	if thumbVersion == "" {
		return 0
	}
	return updatedAt
}
