package httpapi

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/s3ntin3l8/branchdam/internal/cameramodel"
	"github.com/s3ntin3l8/branchdam/internal/clock"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"golang.org/x/sys/unix"

	"github.com/s3ntin3l8/branchdam/internal/agent"
	"github.com/s3ntin3l8/branchdam/internal/apierr"
	auditPkg "github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/hashbackfill"
	"github.com/s3ntin3l8/branchdam/internal/hashing"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/metadata"
	"github.com/s3ntin3l8/branchdam/internal/naming"
	"github.com/s3ntin3l8/branchdam/internal/pairing"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/projectfile"
	"github.com/s3ntin3l8/branchdam/internal/prune"
	"github.com/s3ntin3l8/branchdam/internal/settings"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	syncpkg "github.com/s3ntin3l8/branchdam/internal/sync"
	attributionusers "github.com/s3ntin3l8/branchdam/internal/users"
	"github.com/s3ntin3l8/branchdam/internal/workers"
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

// --- /api/v1/assets ---

type assetDTO struct {
	ID                 int64   `json:"id"`
	NodeUUID           string  `json:"nodeUuid"`
	FilePath           string  `json:"filePath"`
	FileName           string  `json:"fileName"`
	FileExt            string  `json:"fileExt"`
	SizeBytes          int64   `json:"sizeBytes"`
	FastHash           *string `json:"fastHash,omitempty"`
	FullHash           *string `json:"fullHash,omitempty"`
	IndexingStatus     string  `json:"indexingStatus"`
	GraphStatus        string  `json:"graphStatus"`
	LifecycleState     string  `json:"lifecycleState"`
	StorageLocationID  int64   `json:"storageLocationId"`
	OriginalDocumentID string  `json:"originalDocumentId,omitempty"`
	CameraMake         string  `json:"cameraMake,omitempty"`
	CameraModel        string  `json:"cameraModel,omitempty"`
	CameraSerial       string  `json:"cameraSerial,omitempty"`
	CapturedAtUnix     *int64  `json:"capturedAtUnix,omitempty"`
	CapturedAtRawUnix  *int64  `json:"capturedAtRawUnix,omitempty"`
	// CaptureUtcOffsetMin is the UTC offset, in minutes, of the local time at
	// the place and moment of capture; omitted when unknown (including 0 is a
	// real offset, so this is a pointer). capturedAtUnix stays an instant.
	CaptureUtcOffsetMin *int64 `json:"captureUtcOffsetMin,omitempty"`
	IndexedAtUnix       int64  `json:"indexedAtUnix"`
	ThumbState          string `json:"thumbState"`
	// ThumbVersion is the generation version of the cached thumbnail, empty
	// until there is one. It changes when the thumbnail is regenerated.
	ThumbVersion string `json:"thumbVersion,omitempty"`
	// ThumbUpdatedAt is the node's updated_at in unix seconds. Every thumbnail
	// write (SetThumbState, StampReadyThumbVersion) bumps it, so it moves when
	// the cached JPEG is rewritten even if thumbVersion and the hash do not
	// (LUT upload/removal requeue, InvalidateThumbnail, a GenerationVersion
	// stale sweep, a manual retry). It is the shared updated_at, so unrelated
	// node writes move it too; that only costs a revalidation. The SPA folds it
	// into the thumbnail URL's cache-buster. Omitted until there is a thumbnail.
	ThumbUpdatedAt int64 `json:"thumbUpdatedAt,omitempty"`
	// PreviewClip is true when GET /api/v1/assets/{id}/preview-clip has a
	// clip to serve (never for an ARCHIVED asset).
	PreviewClip bool `json:"previewClip,omitempty"`
	// UploadedByUserID is the nullable attribution FK
	// (media_nodes.uploaded_by_user_id, migration 00020). NULL = no
	// resolved attribution (legacy rows, background scans, system
	// writes). The SPA renders this via the /api/v1/users lookup when
	// non-null; the "My uploads" filter pins it to the request's own
	// resolved id.
	UploadedByUserID *int64 `json:"uploadedByUserId,omitempty"`
	SupersededBy     *int64 `json:"supersededBy,omitempty"`
	// SmartMatch is set on a smart (semantic) search result: the cosine
	// similarity of the query to the asset's best frame, and that frame's
	// offset in milliseconds (0 for a still).
	SmartMatch *smartMatchDTO `json:"smartMatch,omitempty"`
	// Purged is set by GET /api/v1/assets/{id} on a TRASHED asset that was
	// permanently deleted (node_purges): its bytes are gone and restore
	// refuses it. Lists never contain purged assets.
	Purged bool `json:"purged,omitempty"`
	// QualityScore is the node's combined culling score (0-100, the internal
	// quality:score metadata row written by the smart-search worker), set by
	// GET /api/v1/assets and GET /api/v1/assets/{id}; omitted when the node
	// is unscored.
	QualityScore *float64 `json:"qualityScore,omitempty"`
	// CaptureTimeSource names the tag that produced capturedAtUnix (the
	// probe.CaptureTimeSourceMetadataKey metadata row), set by
	// GET /api/v1/assets and GET /api/v1/assets/{id}; omitted when absent.
	CaptureTimeSource string `json:"captureTimeSource,omitempty"`
	// ColorProfile is the camera-recorded colour profile (the
	// probe.ColorProfileMetadataKey metadata row: normal, hlg, dlog_m), set
	// by the asset list; omitted when absent.
	ColorProfile string `json:"colorProfile,omitempty"`
	// DisplayLut says which display LUT the browser grades this node's video
	// with (GET /api/v1/luts/{profile}); null when none applies. Set by the
	// asset list, GET /api/v1/assets/{id} and the lineage nodes.
	DisplayLut *displayLutDTO `json:"displayLut,omitempty"`
	// TranscriptMatch is set on a list result the spoken-word search found:
	// the earliest matching segment's offset in milliseconds and its text
	// (docs/transcription.md).
	TranscriptMatch *transcriptMatchDTO `json:"transcriptMatch,omitempty"`
	// OcrMatch is set on a list result the on-screen-text search found: the
	// earliest matching line's frame offset in milliseconds and its text
	// (docs/ocr.md).
	OcrMatch *ocrMatchDTO `json:"ocrMatch,omitempty"`
	// PersonMatch is set on a list result filtered by person: when that
	// person appears in the clip, from their visible face appearance
	// (docs/people.md). Omitted without the filter or without a visible
	// appearance.
	PersonMatch *personMatchDTO `json:"personMatch,omitempty"`
	// OrphanedCompanion is true when a companion has no live (ACTIVE/HIDDEN)
	// parent. Companion edges are active and non-rejected: PROXY_OF for
	// .srt/.lrf, PROJECT_SIDECAR for .xmp, and DERIVED_FROM from a video for .aac.
	OrphanedCompanion bool `json:"orphanedCompanion"`
	// FrameSet is set on a timelapse or panorama set's first frame, by the
	// asset list and the single asset read.
	FrameSet *frameSetDTO `json:"frameSet,omitempty"`
	// DisplayWidth and DisplayHeight are the size as shown (orientation and
	// rotation applied), and DurationSec a video's or audio file's length.
	// Filled by the asset list only; omitted when unknown.
	DisplayWidth  int     `json:"displayWidth,omitempty"`
	DisplayHeight int     `json:"displayHeight,omitempty"`
	DurationSec   float64 `json:"durationSec,omitempty"`
	// HasMetadataConflicts is true when the file and its sidecar disagree on
	// a value, and CompanionCount is the number of companion files folded
	// under the asset. Filled by the asset list only; omitted when false/zero.
	HasMetadataConflicts bool  `json:"hasMetadataConflicts,omitempty"`
	CompanionCount       int64 `json:"companionCount,omitempty"`
	// StackCount is the number of versions folded under this row: descendants
	// in the list's result set (docs/schema.md "Version stacks"). Filled by the
	// asset list only; omitted when zero or when the list is not stacked.
	StackCount int64 `json:"stackCount,omitempty"`
	// PreviewNodeID is the live (ACTIVE/HIDDEN) video child over a CONFIRMED
	// or AUTO_ACCEPTED PROXY_OF edge, which a preview plays instead of the
	// original, and LensModel the lens's name. Filled by the asset list only;
	// omitted when none.
	PreviewNodeID int64  `json:"previewNodeId,omitempty"`
	LensModel     string `json:"lensModel,omitempty"`
	// Set by the asset list only (fillAssetListFields).
	*AssetListFields
}

// tileMarkers returns, for the given nodes, which have a metadata conflict
// and how many companions each has, in two batched queries.
func tileMarkers(ctx context.Context, q *sqlcgen.Queries, ids []int64) (map[int64]bool, map[int64]int64, error) {
	if len(ids) == 0 {
		return nil, nil, nil
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, nil, err
	}
	conflictIDs, err := q.ListMetadataConflictIDs(ctx, string(raw))
	if err != nil {
		return nil, nil, err
	}
	conflicts := make(map[int64]bool, len(conflictIDs))
	for _, id := range conflictIDs {
		conflicts[id] = true
	}
	rows, err := q.ListCompanionCounts(ctx, string(raw))
	if err != nil {
		return nil, nil, err
	}
	companions := make(map[int64]int64, len(rows))
	for _, r := range rows {
		companions[r.ParentID] = r.Companions
	}
	return conflicts, companions, nil
}

// orphanedCompanionIDs returns the subset of ids that are orphaned companions
// in one batched query.
func orphanedCompanionIDs(ctx context.Context, q *sqlcgen.Queries, ids []int64) (map[int64]bool, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	orphanIDs, err := q.ListOrphanedCompanionIDs(ctx, string(raw))
	if err != nil {
		return nil, err
	}
	out := make(map[int64]bool, len(orphanIDs))
	for _, id := range orphanIDs {
		out[id] = true
	}
	return out, nil
}

// qualityScores reads the quality:score of the given nodes in one query.
// Unscored nodes (and an unparseable value) are absent from the map.
func qualityScores(ctx context.Context, q *sqlcgen.Queries, ids []int64) (map[int64]float64, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := q.ListQualityScores(ctx, string(raw))
	if err != nil {
		return nil, err
	}
	out := make(map[int64]float64, len(rows))
	for _, r := range rows {
		v, err := strconv.ParseFloat(r.Value, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			continue
		}
		out[r.NodeID] = v
	}
	return out, nil
}

// internalMetadataByKey reads one internal node_metadata value per node for
// the given nodes in one query. Nodes without that key are absent.
func internalMetadataByKey(ctx context.Context, q *sqlcgen.Queries, ids []int64, key string) (map[int64]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := q.ListNodeMetadataValuesByKey(ctx, sqlcgen.ListNodeMetadataValuesByKeyParams{
		Key: key, NodeIds: string(raw),
	})
	if err != nil {
		return nil, err
	}
	out := make(map[int64]string, len(rows))
	for _, r := range rows {
		out[r.NodeID] = r.Value
	}
	return out, nil
}

// personMatchDTO is when the filtered person appears in a list result.
type personMatchDTO struct {
	FirstMs     int64 `json:"firstMs"`
	LastMs      int64 `json:"lastMs"`
	BestFrameMs int64 `json:"bestFrameMs"`
	Frames      int64 `json:"frames"`
	// SeenMs lists the sampled times (ms, ascending, across the person's
	// appearances in the clip) at which the person was found; SampleStepMs is
	// the spacing between sampled frames in the clip. Samples: a gap between
	// two times is unseen, not absent. Omitted when no frame rows exist yet.
	SeenMs       []int64 `json:"seenMs,omitempty"`
	SampleStepMs int64   `json:"sampleStepMs,omitempty"`
}

// personMatches reads, in one query for the page, the visible appearances of
// the filtered person. Several appearances of one person in a clip merge into
// one span; the best frame is the best-scoring appearance's.
func (s *Server) personMatches(ctx context.Context, person sql.NullString, ids []int64) (map[int64]personMatchDTO, error) {
	if !person.Valid || strings.HasPrefix(person.String, "\x00") || len(ids) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, huma.Error500InternalServerError("list person appearances", err)
	}
	rows, err := s.db.Reader.ListPersonAppearancesForNodes(ctx, sqlcgen.ListPersonAppearancesForNodesParams{
		PersonName: person, NodeIds: string(raw),
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("list person appearances", err)
	}
	appearanceIDs := make([]int64, len(rows))
	for i, r := range rows {
		appearanceIDs[i] = r.ID
	}
	seen, steps, err := s.faceSightings(ctx, appearanceIDs, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]personMatchDTO, len(rows))
	for _, r := range rows {
		m, ok := out[r.NodeID]
		if !ok {
			m = personMatchDTO{FirstMs: r.FirstMs, LastMs: r.LastMs, BestFrameMs: r.BestFrameMs, Frames: r.Frames}
		} else {
			m.FirstMs = min(m.FirstMs, r.FirstMs)
			m.LastMs = max(m.LastMs, r.LastMs)
			m.Frames += r.Frames
		}
		m.SeenMs = append(m.SeenMs, seen[r.ID]...)
		out[r.NodeID] = m
	}
	for id, m := range out {
		// Several appearances of one person in a clip merge into one list.
		slices.Sort(m.SeenMs)
		m.SeenMs = slices.Compact(m.SeenMs)
		if len(m.SeenMs) == 0 {
			m.SeenMs = nil
		} else {
			m.SampleStepMs = steps[id]
		}
		out[id] = m
	}
	return out, nil
}

type smartMatchDTO struct {
	Score   float64 `json:"score"`
	FrameMs int64   `json:"frameMs"`
}

func toAssetDTO(n sqlcgen.MediaNode) assetDTO {
	dto := assetDTO{
		ID:                n.ID,
		NodeUUID:          n.NodeUuid,
		FilePath:          n.FilePath,
		FileName:          n.FileName,
		FileExt:           n.FileExt,
		SizeBytes:         n.SizeBytes,
		FastHash:          n.FastHash,
		FullHash:          n.FullHash,
		IndexingStatus:    n.IndexingStatus,
		GraphStatus:       n.GraphStatus,
		LifecycleState:    n.LifecycleState,
		StorageLocationID: n.StorageLocationID,
		IndexedAtUnix:     n.CreatedAt,
		ThumbState:        n.ThumbState,
		ThumbVersion:      n.ThumbVersion,
		ThumbUpdatedAt:    thumbUpdatedAt(n),
		PreviewClip:       hasServablePreviewClip(n),
	}
	if n.SupersededBy.Valid {
		v := n.SupersededBy.Int64
		dto.SupersededBy = &v
	}
	if n.UploadedByUserID.Valid {
		v := n.UploadedByUserID.Int64
		dto.UploadedByUserID = &v
	}
	if n.OriginalDocumentID.Valid {
		dto.OriginalDocumentID = n.OriginalDocumentID.String
	}
	if n.CameraMake.Valid {
		dto.CameraMake = n.CameraMake.String
	}
	if n.CameraModel.Valid {
		dto.CameraModel = n.CameraModel.String
	}
	dto.CameraSerial = n.CameraSerial.String
	if n.CapturedAtCorrectedUnix.Valid {
		dto.CapturedAtUnix = &n.CapturedAtCorrectedUnix.Int64
		if n.CapturedAtUnix.Int64 != n.CapturedAtCorrectedUnix.Int64 {
			dto.CapturedAtRawUnix = &n.CapturedAtUnix.Int64
		}
	}
	if n.CaptureUtcOffsetMin.Valid {
		dto.CaptureUtcOffsetMin = &n.CaptureUtcOffsetMin.Int64
	}
	return dto
}

// durationParam lets Huma expose an optional integer query parameter and
// distinguish an omitted bound from an explicit zero.
type durationParam sql.NullInt64

func (p durationParam) Schema(r huma.Registry) *huma.Schema {
	return huma.SchemaFromType(r, reflect.TypeOf(p.Int64))
}

func (p *durationParam) Receiver() reflect.Value {
	return reflect.ValueOf(&p.Int64).Elem()
}

func (p *durationParam) OnParamSet(isSet bool, _ any) {
	p.Valid = isSet
}

func durationFromPointer(seconds *int64) durationParam {
	if seconds == nil {
		return durationParam{}
	}
	return durationParam{Int64: *seconds, Valid: true}
}

type ListAssetsInput struct {
	Limit             int64  `query:"limit" default:"50" minimum:"1" maximum:"500"`
	Offset            int64  `query:"offset" default:"0" minimum:"0"`
	CameraMake        string `query:"cameraMake"`
	CameraModel       string `query:"cameraModel"`
	GraphStatus       string `query:"graphStatus"`
	StorageLocationID int64  `query:"storageLocationId"`
	LifecycleState    string `query:"lifecycleState" doc:"lifecycle state filter; omitted lists every state but ARCHIVED and TRASHED"`
	UnlinkedOnly      bool   `query:"unlinkedOnly"`
	IncludeCompanions bool   `query:"includeCompanions" doc:"include companion files (.srt, .lrf, .xmp, .aac, frame-set frames) that are normally folded under a live parent"`

	MediaType   string        `query:"mediaType" enum:"photo,video,audio,timelapse,panorama"`
	MinDuration durationParam `query:"minDuration" minimum:"0" doc:"Minimum duration in seconds (inclusive)"`
	MaxDuration durationParam `query:"maxDuration" minimum:"0" doc:"Maximum duration in seconds (inclusive); greater than minDuration when both are set"`

	// UploadedByUserID, when > 0, restricts the list to assets the
	// given user uploaded (media_nodes.uploaded_by_user_id). The SPA's
	// "My uploads" filter pins it to the request's own id via the
	// /api/v1/me + /api/v1/users round-trip. 0 disables the filter.
	UploadedByUserID int64 `query:"uploadedByUserId" default:"0"`
	// Q searches filename, relative path, selected camera/project metadata,
	// tags and annotation text. Tokens are quoted FTS5 prefixes combined
	// with AND. Exact UUIDs also match; blank disables q.
	Q string `query:"q" maxLength:"256"`
	// Tag is an exact normalised tag. Blank disables the filter.
	// It combines with q and the other filters.
	Tag string `query:"tag" maxLength:"64"`
	// Location matches a resolved city, region, country (name or ISO
	// code) or named place, case-insensitively. Blank disables it.
	Location string `query:"location" maxLength:"128"`
	Person   string `query:"person" maxLength:"128"`
	// PersonID selects one named person by face cluster id (a stable alias
	// for the person name, which is unique), or "none" for the assets
	// without a named person. It replaces person when both are given. An id that no longer
	// names a person matches nothing. It is a view parameter of the person
	// sections (docs/asset-list.md): collections and bulk filters do not
	// store it.
	PersonID string `query:"personId" maxLength:"20" doc:"a named person's id, or none; replaces person"`
	// CapturedFrom and CapturedTo bound the capture time as RFC 3339
	// instants, half-open [from, to). The client turns a picked day into
	// instants in its own time zone; the server never guesses one. A node
	// without a capture time never matches a range. Blank disables a bound.
	CapturedFrom string `query:"capturedFrom" maxLength:"64"`
	CapturedTo   string `query:"capturedTo" maxLength:"64"`
	// AddedFrom and AddedTo bound when the node was indexed (created_at)
	// as RFC 3339 instants, half-open [from, to). Blank disables a bound.
	AddedFrom string `query:"addedFrom" maxLength:"64"`
	AddedTo   string `query:"addedTo" maxLength:"64"`
	// MinRating keeps files whose effective rating (asset_fields: a user
	// value outranks the file's own XMP:Rating) is at least this many
	// stars. 0 disables it.
	MinRating int64 `query:"minRating" default:"0" minimum:"0" maximum:"5"`
	// Label matches the effective colour label (a user value outranks the
	// file's XMP:Label, e.g. "Red"), case-insensitively. Blank disables it.
	Label string `query:"label" maxLength:"64"`
	// Undescribed keeps assets with no description from any source
	// (user or assistant). false disables it.
	Undescribed          bool `query:"undescribed"`
	HasMetadataConflicts bool `query:"hasMetadataConflicts" doc:"Only assets whose sidecar and embedded metadata disagree"`
	// EditedNotExported keeps live assets a desktop photo catalog marks as edited
	// (catalog_annotations.edited_at) that have no live child linked by a
	// FINAL_EXPORT or DERIVED_FROM edge that is not REJECTED. false disables it.
	EditedNotExported bool `query:"editedNotExported" doc:"Only edited assets with no export"`
	// MinQuality keeps assets whose quality score (0-100, computed by the
	// smart-search worker; docs/smart-search.md "Quality scores") is at
	// least this. Unscored assets never match. 0 disables it.
	MinQuality int64 `query:"minQuality" default:"0" minimum:"0" maximum:"100"`
	// MinAltitude and MaxAltitude filter assets by their DJI flight track
	// max altitude in meters (DJISRT:MaxAltRel, falling back to MaxAltAbs).
	MinAltitude string `query:"minAltitude" maxLength:"32"`
	MaxAltitude string `query:"maxAltitude" maxLength:"32"`
	// HDR keeps videos whose dynamic range (node_metadata ffprobe:hdr,
	// docs/schema.md "Video production fields") is pq, hlg or none. Blank
	// disables it.
	HDR string `query:"hdr" enum:"pq,hlg,none"`
	// ColorProfile keeps videos whose camera-recorded colour profile
	// (node_metadata internal:color_profile) is log (any profile in
	// probe.LogColorProfiles), hlg or normal. Blank disables it.
	ColorProfile string `query:"colorProfile" enum:"log,hlg,normal"`
	// FPS keeps videos whose frame rate (ffprobe:fps) equals this at 2
	// decimals, so 29.97 matches a stored 29.97 and 23.976 a stored 23.976
	// but 30 never matches 29.97. Blank disables it.
	FPS string `query:"fps" maxLength:"16"`
	// Smart is a semantic search (docs/smart-search.md): assets whose
	// frames look like the text, e.g. "red car on a bridge". It combines
	// with every other filter (only the filtered assets are ranked) and is
	// capped at smartSearch.maxResults matches. 503 while smart search is
	// off or the Immich ML service is unreachable. Blank disables it.
	Smart string `query:"smart" maxLength:"256"`
	// Sort picks the list order from a fixed whitelist; anything else is
	// a 422 from Huma's enum validation before the handler runs. The
	// default is relevance for smart, bm25 for q, otherwise id DESC;
	// explicit newest uses id DESC. relevance without smart is id DESC.
	// quality orders by quality score, best first, unscored assets last.
	// Every sort tiebreaks on id so paging stays stable.
	Sort string `query:"sort" enum:"newest,relevance,name_asc,name_desc,created_asc,created_desc,captured_asc,captured_desc,size_asc,size_desc,camera_asc,camera_desc,quality"`
	// Collection applies a collection's hand-picked lists on top of the
	// other filters: (matches them AND not excluded) OR included. It must
	// be visible to the caller. 0 disables it; it is never stored in a
	// collection's query (listParamsUnstored).
	Collection int64 `query:"collection" default:"0" minimum:"0" doc:"apply this collection's included and excluded assets to the list"`
	// CollectionPreview, with Collection set, computes membership as if
	// this request's own filters were the collection's stored query, so
	// the list previews what saving them would hold. Request-only, never
	// stored (listParamsUnstored); no effect without Collection.
	CollectionPreview bool `query:"collectionPreview" doc:"with collection: treat this request's filters as the collection's query (preview before saving)"`
	// GroupBy orders the list by group first, for a grid split into
	// sections (docs/asset-list.md); GET /api/v1/assets/groups returns the
	// groups. It cannot be combined with smart= or sort=relevance. Blank
	// leaves the order alone.
	GroupBy string `query:"groupBy" enum:"day,month,year,place,camera,person" doc:"order the list by group first; see GET /api/v1/assets/groups (person is groups only)"`
	// TzOffsetMin is the caller's current UTC offset in minutes. The day,
	// month and year groups break at that zone's midnight.
	TzOffsetMin int64 `query:"tzOffsetMin" default:"0" minimum:"-840" maximum:"840" doc:"caller's UTC offset in minutes, used by the day, month and year groups"`
	// Stack folds versions into one row per original (docs/schema.md
	// "Version stacks"). It is a view setting, never stored in a collection.
	// Huma's default applies to HTTP requests only: an input built in Go
	// lists every node unless it sets this.
	Stack bool `query:"stack" default:"true" doc:"fold each asset's versions into one row (stackCount)"`
}

// nameQueryParam normalises literal asset/user search input into
// the nullable name_query the sqlc queries take: NULL when blank.
func nameQueryParam(q string) sql.NullString {
	q = strings.TrimSpace(q)
	if q == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: q, Valid: true}
}

// assetFTSQuery quotes each user term so operators, quotes and punctuation
// cannot become FTS query syntax. The only syntax we add is AND and prefix *.
// Always return valid MATCH syntax, even when no searchable terms remain.
func assetFTSQuery(q string) sql.NullString {
	// Mirror unicode61 word categories, plus our explicit % token character.
	// Splitting punctuation here ensures EVERY token receives a prefix marker,
	// rather than only the final token in a quoted multi-token phrase.
	terms := strings.FieldsFunc(q, func(r rune) bool {
		return r != '%' && !unicode.IsLetter(r) && !unicode.IsNumber(r) &&
			!unicode.IsMark(r) && !unicode.Is(unicode.Co, r)
	})
	if len(terms) == 0 {
		// An empty quoted phrase matches nothing; NULL/empty MATCH is invalid.
		return sql.NullString{String: `""`, Valid: true}
	}
	for i, term := range terms {
		terms[i] = `"` + strings.ReplaceAll(term, `"`, `""`) + `"*`
	}
	return sql.NullString{String: strings.Join(terms, " AND "), Valid: true}
}

// metadataFilters holds the metadata filters in the nullable form the list queries take.
type metadataFilters struct {
	minDuration, maxDuration sql.NullInt64
	capturedFrom, capturedTo sql.NullInt64
	addedFrom, addedTo       sql.NullInt64
	minRating                sql.NullInt64
	label                    sql.NullString
	undescribed              sql.NullInt64
	hasMetadataConflicts     bool
	editedNotExported        bool
	minQuality               sql.NullFloat64
	minAltitude, maxAltitude sql.NullFloat64
	hdr                      sql.NullString
	colorProfiles            sql.NullString
	fps                      sql.NullFloat64
}

// metadataFilterParams validates and converts the capture-range, rating
// and label inputs. It runs in the handler, not only through Huma's tags,
// because the MCP backend calls handleListAssets directly.
func metadataFilterParams(in *ListAssetsInput) (metadataFilters, error) {
	f := metadataFilters{hasMetadataConflicts: in.HasMetadataConflicts, editedNotExported: in.EditedNotExported}
	f.minDuration, f.maxDuration = sql.NullInt64(in.MinDuration), sql.NullInt64(in.MaxDuration)
	if (f.minDuration.Valid && f.minDuration.Int64 < 0) || (f.maxDuration.Valid && f.maxDuration.Int64 < 0) {
		return f, huma.Error422UnprocessableEntity("duration bounds must be >= 0")
	}
	if f.minDuration.Valid && f.maxDuration.Valid && f.maxDuration.Int64 <= f.minDuration.Int64 {
		return f, huma.Error422UnprocessableEntity("maxDuration must be greater than minDuration")
	}
	parse := func(name, v string) (sql.NullInt64, error) {
		v = strings.TrimSpace(v)
		if v == "" {
			return sql.NullInt64{}, nil
		}
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return sql.NullInt64{}, huma.Error422UnprocessableEntity(name + " must be an RFC 3339 date-time, e.g. 2025-06-01T00:00:00+02:00")
		}
		return sql.NullInt64{Int64: t.Unix(), Valid: true}, nil
	}
	var err error
	if f.capturedFrom, err = parse("capturedFrom", in.CapturedFrom); err != nil {
		return f, err
	}
	if f.capturedTo, err = parse("capturedTo", in.CapturedTo); err != nil {
		return f, err
	}
	if f.capturedFrom.Valid && f.capturedTo.Valid && f.capturedTo.Int64 <= f.capturedFrom.Int64 {
		return f, huma.Error422UnprocessableEntity("capturedTo must be after capturedFrom")
	}
	if f.addedFrom, err = parse("addedFrom", in.AddedFrom); err != nil {
		return f, err
	}
	if f.addedTo, err = parse("addedTo", in.AddedTo); err != nil {
		return f, err
	}
	if f.addedFrom.Valid && f.addedTo.Valid && f.addedTo.Int64 <= f.addedFrom.Int64 {
		return f, huma.Error422UnprocessableEntity("addedTo must be after addedFrom")
	}
	if in.MinRating < 0 || in.MinRating > 5 {
		return f, huma.Error422UnprocessableEntity("minRating must be between 0 and 5")
	}
	if in.MinRating > 0 {
		f.minRating = sql.NullInt64{Int64: in.MinRating, Valid: true}
	}
	if len(in.Label) > 64 {
		return f, huma.Error422UnprocessableEntity("label is too long")
	}
	f.label = nameQueryParam(in.Label)
	if in.Undescribed {
		f.undescribed = sql.NullInt64{Int64: 1, Valid: true}
	}
	if in.MinQuality < 0 || in.MinQuality > 100 {
		return f, huma.Error422UnprocessableEntity("minQuality must be between 0 and 100")
	}
	if in.MinQuality > 0 {
		f.minQuality = sql.NullFloat64{Float64: float64(in.MinQuality), Valid: true}
	}
	parseAlt := func(name, raw string) (sql.NullFloat64, error) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return sql.NullFloat64{}, nil
		}
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return sql.NullFloat64{}, huma.Error422UnprocessableEntity(name + " must be a finite number")
		}
		return sql.NullFloat64{Float64: v, Valid: true}, nil
	}
	if f.minAltitude, err = parseAlt("minAltitude", in.MinAltitude); err != nil {
		return f, err
	}
	if f.maxAltitude, err = parseAlt("maxAltitude", in.MaxAltitude); err != nil {
		return f, err
	}
	if f.minAltitude.Valid && f.maxAltitude.Valid && f.maxAltitude.Float64 < f.minAltitude.Float64 {
		return f, huma.Error422UnprocessableEntity("maxAltitude must be at least minAltitude")
	}
	// hdr and fps are checked here as well as by Huma's tags: the bulk
	// filter and the MCP backend reach this without query validation.
	switch in.HDR {
	case "":
	case "pq", "hlg", "none":
		f.hdr = sql.NullString{String: in.HDR, Valid: true}
	default:
		return f, huma.Error422UnprocessableEntity("hdr must be one of pq, hlg, none")
	}
	var colorProfiles []string
	switch in.ColorProfile {
	case "":
	case "log":
		colorProfiles = probe.LogColorProfiles
	case probe.ColorProfileHLG, probe.ColorProfileNormal:
		colorProfiles = []string{in.ColorProfile}
	default:
		return f, huma.Error422UnprocessableEntity("colorProfile must be one of log, hlg, normal")
	}
	if len(colorProfiles) > 0 {
		raw, err := json.Marshal(colorProfiles)
		if err != nil {
			return f, huma.Error500InternalServerError("encode colorProfile filter", err)
		}
		f.colorProfiles = sql.NullString{String: string(raw), Valid: true}
	}
	if raw := strings.TrimSpace(in.FPS); raw != "" {
		// A plain decimal only: ParseFloat alone would also take 1e1, +30
		// and 0x1p-2, which the SPA's fpsFromParams rejects.
		if !fpsDecimalRe.MatchString(raw) {
			return f, huma.Error422UnprocessableEntity(fpsInvalidMsg)
		}
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || v <= 0 || v > 1000 {
			return f, huma.Error422UnprocessableEntity(fpsInvalidMsg)
		}
		f.fps = sql.NullFloat64{Float64: v, Valid: true}
	}
	return f, nil
}

// fpsDecimalRe is the fps filter's accepted spelling: digits with an
// optional fractional part, no sign, exponent or hex.
var fpsDecimalRe = regexp.MustCompile(`^\d+(\.\d+)?$`)

const fpsInvalidMsg = "fps must be a decimal greater than 0 and at most 1000, e.g. 29.97"

type ListAssetsOutput struct {
	Body struct {
		Assets []assetDTO `json:"assets"`
		Total  int64      `json:"total"`
	}
}

func (s *Server) handleListAssets(ctx context.Context, in *ListAssetsInput) (*ListAssetsOutput, error) {
	f, smartBy, err := s.prepareAssetSearch(ctx, in)
	if err != nil {
		return nil, err
	}

	rows, columns, err := s.listAssetPage(ctx, f, in.Limit, in.Offset)
	if err != nil {
		return nil, err
	}
	total, err := s.countAssets(ctx, f)
	if err != nil {
		total = int64(len(rows))
	}

	out := &ListAssetsOutput{}
	out.Body.Assets, err = s.assetListDTOs(ctx, f, smartBy, in.Q, rows, columns)
	if err != nil {
		return nil, err
	}
	if f.stack {
		ids := make([]int64, len(rows))
		for i, r := range rows {
			ids[i] = r.ID
		}
		counts, err := s.stackCounts(ctx, f, ids)
		if err != nil {
			return nil, huma.Error500InternalServerError("count version stacks", err)
		}
		for i := range out.Body.Assets {
			out.Body.Assets[i].StackCount = counts[out.Body.Assets[i].ID]
		}
	}
	out.Body.Total = total
	return out, nil
}

// assetListDTOs decorates list rows with everything the asset list shows
// beside the node, in the rows' order. q and smartBy annotate search matches.
func (s *Server) assetListDTOs(ctx context.Context, f assetFilters, smartBy map[int64]smartsearch.Match, q string, rows []sqlcgen.MediaNode, columns map[int64]pageColumns) ([]assetDTO, error) {
	ids := make([]int64, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	scores, err := qualityScores(ctx, s.db.Reader, ids)
	if err != nil {
		return nil, huma.Error500InternalServerError("list quality scores", err)
	}
	captureSources, err := internalMetadataByKey(ctx, s.db.Reader, ids, probe.CaptureTimeSourceMetadataKey)
	if err != nil {
		return nil, huma.Error500InternalServerError("list capture time sources", err)
	}
	colorProfiles, err := internalMetadataByKey(ctx, s.db.Reader, ids, probe.ColorProfileMetadataKey)
	if err != nil {
		return nil, huma.Error500InternalServerError("list color profiles", err)
	}
	orphans, err := orphanedCompanionIDs(ctx, s.db.Reader, ids)
	if err != nil {
		return nil, huma.Error500InternalServerError("list orphaned companions", err)
	}
	conflicts, companions, err := tileMarkers(ctx, s.db.Reader, ids)
	if err != nil {
		return nil, huma.Error500InternalServerError("list asset markers", err)
	}

	transcriptMatches, err := s.annotateTranscriptMatches(ctx, rows, f.transcriptSources, q)
	if err != nil {
		return nil, err
	}
	ocrMatches, err := s.annotateOcrMatches(ctx, rows, f.ocrSources, q)
	if err != nil {
		return nil, err
	}

	personMatches, err := s.personMatches(ctx, f.person, ids)
	if err != nil {
		return nil, err
	}

	assets := make([]assetDTO, len(rows))
	// One LUT resolution (file stats) per distinct profile and camera.
	lutHints := map[[2]string]*displayLutDTO{}
	lutHint := func(profile, camera string) *displayLutDTO {
		key := [2]string{profile, camera}
		hint, seen := lutHints[key]
		if !seen {
			hint = s.displayLutFor(profile, camera)
			lutHints[key] = hint
		}
		return hint
	}
	for i, r := range rows {
		assets[i] = toAssetDTO(r)
		setDisplayMetadata(&assets[i], columns[r.ID].display)
		assets[i].PreviewNodeID = columns[r.ID].previewNodeID
		assets[i].LensModel = r.LensModel.String
		assets[i].OrphanedCompanion = orphans[r.ID]
		assets[i].CaptureTimeSource = captureSources[r.ID]
		assets[i].ColorProfile = colorProfiles[r.ID]
		assets[i].DisplayLut = lutHint(colorProfiles[r.ID], r.CameraModel.String)
		assets[i].HasMetadataConflicts = conflicts[r.ID]
		assets[i].CompanionCount = companions[r.ID]
		if m, ok := smartBy[r.ID]; ok {
			assets[i].SmartMatch = &smartMatchDTO{Score: m.Score, FrameMs: m.FrameMs}
		}
		if m, ok := transcriptMatches[r.ID]; ok {
			assets[i].TranscriptMatch = &m
		}
		if m, ok := ocrMatches[r.ID]; ok {
			assets[i].OcrMatch = &m
		}
		if m, ok := personMatches[r.ID]; ok {
			assets[i].PersonMatch = &m
		}
		if v, ok := scores[r.ID]; ok {
			assets[i].QualityScore = &v
		}
	}
	if err := fillAssetListFields(ctx, s.db.Reader, assets); err != nil {
		return nil, huma.Error500InternalServerError("list asset fields", err)
	}
	listed := make([]*assetDTO, len(assets))
	for i := range assets {
		listed[i] = &assets[i]
	}
	if err := fillFrameSets(ctx, s.db.Reader, listed...); err != nil {
		return nil, huma.Error500InternalServerError("list frame sets", err)
	}
	return assets, nil
}

// latestIngestMaxGap is the maximum gap between consecutive indexed assets
// in the newest ingest burst.
const latestIngestMaxGap = 30 * time.Minute

type LatestIngestBody struct {
	From  string `json:"from,omitempty" doc:"RFC 3339 start of the newest ingest burst"`
	To    string `json:"to,omitempty" doc:"RFC 3339 exclusive end of the newest ingest burst"`
	Count int64  `json:"count" doc:"Number of live non-folded assets in the newest ingest burst"`
}

type LatestIngestOutput struct {
	Body LatestIngestBody `json:"body"`
}

func (s *Server) handleLatestIngest(ctx context.Context, _ *struct{}) (*LatestIngestOutput, error) {
	row, err := s.db.Reader.GetLatestIngestBurst(ctx, int64(latestIngestMaxGap.Seconds()))
	if err != nil {
		return nil, huma.Error500InternalServerError("latest ingest burst", err)
	}
	if row.NodeCount == 0 {
		return &LatestIngestOutput{Body: LatestIngestBody{Count: 0}}, nil
	}
	return &LatestIngestOutput{
		Body: LatestIngestBody{
			From:  time.Unix(row.MinCreatedAt, 0).UTC().Format(time.RFC3339),
			To:    time.Unix(row.MaxCreatedAt+1, 0).UTC().Format(time.RFC3339),
			Count: row.NodeCount,
		},
	}, nil
}

// prepareAssetSearch builds the list filters and, when in.Smart is set,
// ranks the assets the other filters let through and folds the ranking into
// the filters as an encoded match list. It returns the match map for
// annotating results (nil without a smart search). The asset list,
// collection count and metadata export share it.
func (s *Server) prepareAssetSearch(ctx context.Context, in *ListAssetsInput) (assetFilters, map[int64]smartsearch.Match, error) {
	f, err := buildAssetFilters(in)
	if err != nil {
		return f, nil, err
	}
	if err := s.applyPersonID(ctx, in.PersonID, &f); err != nil {
		return f, nil, err
	}
	if in.Collection > 0 {
		var preview *ListAssetsInput
		if in.CollectionPreview {
			preview = in
		}
		if err := s.applyCollectionMembership(ctx, in.Collection, &f, preview); err != nil {
			return f, nil, err
		}
	}

	// Spoken words and on-screen text are part of q=: both auxiliary FTS
	// indexes contribute hits to the list's own match list, so a word only
	// said or only shown in a clip finds it. A node found through both
	// indexes appears once in the merged list.
	if strings.TrimSpace(in.Q) != "" {
		transcriptHits, transcriptSources, err := s.transcriptHits(ctx, f.ftsQuery.String)
		if err != nil {
			return f, nil, err
		}
		ocrHits, ocrSources, err := s.ocrHits(ctx, f.ftsQuery.String)
		if err != nil {
			return f, nil, err
		}
		if f.transcript, err = encodeTranscriptMatches(mergeSearchHits(transcriptHits, ocrHits)); err != nil {
			return f, nil, huma.Error500InternalServerError("encode text matches", err)
		}
		f.transcriptSources = transcriptSources
		f.ocrSources = ocrSources
	}

	var smartBy map[int64]smartsearch.Match
	if text := strings.TrimSpace(in.Smart); text != "" {
		// Score only the assets the list's other filters let through, so
		// smart=beach&person=Anna ranks all of Anna's clips rather than
		// intersecting with a global top-N. With no other filter this is
		// every live asset: the maxResults cap then counts only assets the
		// list can show (never a trashed or superseded one).
		// Ranking sees every node: stacking applies to what matched.
		unstacked := f
		unstacked.stack = false
		ids, err := s.listAssetIDs(ctx, unstacked)
		if err != nil {
			return f, nil, err
		}
		// A collection's included assets are listed whatever they score, so
		// they are ranked apart and never take a maxResults slot from an
		// asset that has to match the filter.
		var included []int64
		if f.collection.Valid {
			picked, err := s.db.Reader.ListSavedSearchIncludedIDs(ctx, f.collection.Int64)
			if err != nil {
				return f, nil, huma.Error500InternalServerError("list included assets", err)
			}
			ids, included = splitIDs(ids, picked)
		}
		matches, err := s.smartSearchMatches(ctx, text, ids)
		if err != nil {
			return f, nil, err
		}
		if len(included) > 0 {
			extra, err := s.smartSearchMatches(ctx, text, included)
			if err != nil {
				return f, nil, err
			}
			matches = append(matches, extra...)
		}
		smartBy = make(map[int64]smartsearch.Match, len(matches))
		pairs := make([][2]float64, len(matches))
		for i, m := range matches {
			smartBy[m.NodeID] = m
			pairs[i] = [2]float64{float64(m.NodeID), m.Score}
		}
		raw, err := json.Marshal(pairs)
		if err != nil {
			return f, nil, huma.Error500InternalServerError("encode smart matches", err)
		}
		// An empty match list still has to select nothing, so it is
		// encoded too: a NULL smart param would mean "no smart filter".
		f.smart = sql.NullString{String: string(raw), Valid: true}
	}
	return f, smartBy, nil
}

// listAssetIDs is every id the list's filters let through, unordered and
// ignoring f.smart. Smart search ranks these and the group summary
// aggregates them. It is never nil.
func (s *Server) listAssetIDs(ctx context.Context, f assetFilters) ([]int64, error) {
	var ids []int64
	var err error
	if !f.hasFilters() {
		params := sqlcgen.ListMediaNodeIDsSearchParams{
			Stack:     f.stack,
			NameQuery: f.nameQuery, FtsQuery: f.ftsQuery, Tag: f.tag, Location: f.location, Person: f.person,
			Transcript: f.transcript, IncludeCompanions: f.includeCompanions,
			MediaExtensions: f.mediaExtensions, FrameKind: f.frameKind, MinDuration: f.meta.minDuration, MaxDuration: f.meta.maxDuration,
			Collection: f.collection, HandPickedOnly: f.handPickedOnly,
			CapturedFrom: f.meta.capturedFrom, CapturedTo: f.meta.capturedTo, AddedFrom: f.meta.addedFrom, AddedTo: f.meta.addedTo, MinRating: f.meta.minRating, Label: f.meta.label, Undescribed: f.meta.undescribed, HasMetadataConflicts: f.meta.hasMetadataConflicts, EditedNotExported: f.meta.editedNotExported, MinQuality: f.meta.minQuality, MinAltitude: f.meta.minAltitude, MaxAltitude: f.meta.maxAltitude, Hdr: f.meta.hdr, ColorProfiles: f.meta.colorProfiles, Fps: f.meta.fps,
		}
		if !f.stack {
			ids, err = s.db.Reader.ListMediaNodeIDsSearchUnstacked(ctx, sqlcgen.ListMediaNodeIDsSearchUnstackedParams{
				NameQuery: f.nameQuery, FtsQuery: f.ftsQuery, Tag: f.tag, Location: f.location, Person: f.person,
				Transcript: f.transcript, IncludeCompanions: f.includeCompanions,
				MediaExtensions: f.mediaExtensions, FrameKind: f.frameKind, MinDuration: f.meta.minDuration, MaxDuration: f.meta.maxDuration,
				Collection: f.collection, HandPickedOnly: f.handPickedOnly,
				CapturedFrom: f.meta.capturedFrom, CapturedTo: f.meta.capturedTo, AddedFrom: f.meta.addedFrom, AddedTo: f.meta.addedTo, MinRating: f.meta.minRating, Label: f.meta.label, Undescribed: f.meta.undescribed, HasMetadataConflicts: f.meta.hasMetadataConflicts, EditedNotExported: f.meta.editedNotExported, MinQuality: f.meta.minQuality, MinAltitude: f.meta.minAltitude, MaxAltitude: f.meta.maxAltitude, Hdr: f.meta.hdr, ColorProfiles: f.meta.colorProfiles, Fps: f.meta.fps,
			})
		} else {
			ids, err = s.db.Reader.ListMediaNodeIDsSearch(ctx, params)
		}
	} else {
		params := sqlcgen.ListMediaNodeIDsFilteredParams{
			Stack:     f.stack,
			NameQuery: f.nameQuery, FtsQuery: f.ftsQuery, Tag: f.tag, Location: f.location, Person: f.person,
			Transcript: f.transcript, IncludeCompanions: f.includeCompanions,
			MediaExtensions: f.mediaExtensions, FrameKind: f.frameKind, MinDuration: f.meta.minDuration, MaxDuration: f.meta.maxDuration,
			Collection: f.collection, HandPickedOnly: f.handPickedOnly,
			LifecycleState: f.lifecycleState, CameraMake: f.cameraMake, CameraModel: f.cameraModel, GraphStatus: f.graphStatus,
			StorageLocationID: f.storageLocationID, UploadedByUserID: f.uploadedByUserID,
			CapturedFrom: f.meta.capturedFrom, CapturedTo: f.meta.capturedTo, AddedFrom: f.meta.addedFrom, AddedTo: f.meta.addedTo, MinRating: f.meta.minRating, Label: f.meta.label, Undescribed: f.meta.undescribed, HasMetadataConflicts: f.meta.hasMetadataConflicts, EditedNotExported: f.meta.editedNotExported, MinQuality: f.meta.minQuality, MinAltitude: f.meta.minAltitude, MaxAltitude: f.meta.maxAltitude, Hdr: f.meta.hdr, ColorProfiles: f.meta.colorProfiles, Fps: f.meta.fps,
		}
		if !f.stack {
			ids, err = s.db.Reader.ListMediaNodeIDsFilteredUnstacked(ctx, sqlcgen.ListMediaNodeIDsFilteredUnstackedParams{
				NameQuery: f.nameQuery, FtsQuery: f.ftsQuery, Tag: f.tag, Location: f.location, Person: f.person,
				Transcript: f.transcript, IncludeCompanions: f.includeCompanions,
				MediaExtensions: f.mediaExtensions, FrameKind: f.frameKind, MinDuration: f.meta.minDuration, MaxDuration: f.meta.maxDuration,
				Collection: f.collection, HandPickedOnly: f.handPickedOnly,
				LifecycleState: f.lifecycleState, CameraMake: f.cameraMake, CameraModel: f.cameraModel, GraphStatus: f.graphStatus,
				StorageLocationID: f.storageLocationID, UploadedByUserID: f.uploadedByUserID,
				CapturedFrom: f.meta.capturedFrom, CapturedTo: f.meta.capturedTo, AddedFrom: f.meta.addedFrom, AddedTo: f.meta.addedTo, MinRating: f.meta.minRating, Label: f.meta.label, Undescribed: f.meta.undescribed, HasMetadataConflicts: f.meta.hasMetadataConflicts, EditedNotExported: f.meta.editedNotExported, MinQuality: f.meta.minQuality, MinAltitude: f.meta.minAltitude, MaxAltitude: f.meta.maxAltitude, Hdr: f.meta.hdr, ColorProfiles: f.meta.colorProfiles, Fps: f.meta.fps,
			})
		} else {
			ids, err = s.db.Reader.ListMediaNodeIDsFiltered(ctx, params)
		}
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("list asset ids", err)
	}
	if ids == nil {
		ids = []int64{}
	}
	return ids, nil
}

// splitIDs partitions ids into those not in picked and those in it. Neither
// result is nil.
func splitIDs(ids, picked []int64) (rest, in []int64) {
	set := make(map[int64]bool, len(picked))
	for _, id := range picked {
		set[id] = true
	}
	rest, in = []int64{}, []int64{}
	for _, id := range ids {
		if set[id] {
			in = append(in, id)
		} else {
			rest = append(rest, id)
		}
	}
	return rest, in
}

func collectPageRows[R any](rows []R, unpack func(R) (sqlcgen.MediaNode, string, int64)) ([]sqlcgen.MediaNode, map[int64]pageColumns) {
	nodes := make([]sqlcgen.MediaNode, len(rows))
	columns := make(map[int64]pageColumns, len(rows))
	for i, r := range rows {
		n, disp, preview := unpack(r)
		nodes[i] = n
		columns[n.ID] = pageColumns{display: disp, previewNodeID: preview}
	}
	return nodes, columns
}

// isDefaultIDDescSort reports whether f's ORDER BY reduces to media_nodes.id DESC.
func (f assetFilters) isDefaultIDDescSort() bool {
	return f.groupBy == "" && !f.ftsQuery.Valid && (f.sortKey == "" || f.sortKey == "newest")
}

// listAssetPage runs one page of the asset list query for f, in the list's
// order. It is the list handler's only definition of "the filtered assets",
// shared with the metadata export's paging loop. The map holds each node's
// per-row columns by id (see pageColumns).
func (s *Server) listAssetPage(ctx context.Context, f assetFilters, limit, offset int64) ([]sqlcgen.MediaNode, map[int64]pageColumns, error) {
	encoded, err := json.Marshal(mediatype.VideoExtensions())
	if err != nil {
		return nil, nil, huma.Error500InternalServerError("encode preview extensions", err)
	}
	previewExtensions := sql.NullString{String: string(encoded), Valid: true}
	if !f.hasFilters() {
		params := sqlcgen.ListMediaNodesParams{
			Stack:             f.stack,
			PreviewExtensions: previewExtensions,
			Limit:             limit, Offset: offset, NameQuery: f.nameQuery, FtsQuery: f.ftsQuery, Tag: f.tag, Location: f.location, Person: f.person, Smart: f.smart, Transcript: f.transcript, IncludeCompanions: f.includeCompanions, Sort: f.sortKey, GroupBy: f.groupBy, TzSeconds: f.tzOffsetSec,
			MediaExtensions: f.mediaExtensions, FrameKind: f.frameKind, MinDuration: f.meta.minDuration, MaxDuration: f.meta.maxDuration,
			Collection: f.collection, HandPickedOnly: f.handPickedOnly,
			CapturedFrom: f.meta.capturedFrom, CapturedTo: f.meta.capturedTo, AddedFrom: f.meta.addedFrom, AddedTo: f.meta.addedTo, MinRating: f.meta.minRating, Label: f.meta.label, Undescribed: f.meta.undescribed, HasMetadataConflicts: f.meta.hasMetadataConflicts, EditedNotExported: f.meta.editedNotExported, MinQuality: f.meta.minQuality, MinAltitude: f.meta.minAltitude, MaxAltitude: f.meta.maxAltitude, Hdr: f.meta.hdr, ColorProfiles: f.meta.colorProfiles, Fps: f.meta.fps,
		}
		if !f.stack {
			if f.isDefaultIDDescSort() {
				rows, err := s.db.Reader.ListMediaNodesUnstackedDefault(ctx, sqlcgen.ListMediaNodesUnstackedDefaultParams{
					PreviewExtensions: previewExtensions,
					Limit:             limit, Offset: offset, NameQuery: f.nameQuery, FtsQuery: f.ftsQuery, Tag: f.tag, Location: f.location, Person: f.person, Smart: f.smart, Transcript: f.transcript, IncludeCompanions: f.includeCompanions,
					MediaExtensions: f.mediaExtensions, FrameKind: f.frameKind, MinDuration: f.meta.minDuration, MaxDuration: f.meta.maxDuration,
					Collection: f.collection, HandPickedOnly: f.handPickedOnly,
					CapturedFrom: f.meta.capturedFrom, CapturedTo: f.meta.capturedTo, AddedFrom: f.meta.addedFrom, AddedTo: f.meta.addedTo, MinRating: f.meta.minRating, Label: f.meta.label, Undescribed: f.meta.undescribed, HasMetadataConflicts: f.meta.hasMetadataConflicts, EditedNotExported: f.meta.editedNotExported, MinQuality: f.meta.minQuality, MinAltitude: f.meta.minAltitude, MaxAltitude: f.meta.maxAltitude, Hdr: f.meta.hdr, ColorProfiles: f.meta.colorProfiles, Fps: f.meta.fps,
				})
				if err != nil {
					return nil, nil, huma.Error500InternalServerError("list assets", err)
				}
				nodes, columns := collectPageRows(rows, func(r sqlcgen.ListMediaNodesUnstackedDefaultRow) (sqlcgen.MediaNode, string, int64) {
					return r.MediaNode, r.DisplayMetadata, r.PreviewNodeID
				})
				return nodes, columns, nil
			}
			rows, err := s.db.Reader.ListMediaNodesUnstacked(ctx, sqlcgen.ListMediaNodesUnstackedParams{
				PreviewExtensions: previewExtensions,
				Limit:             limit, Offset: offset, NameQuery: f.nameQuery, FtsQuery: f.ftsQuery, Tag: f.tag, Location: f.location, Person: f.person, Smart: f.smart, Transcript: f.transcript, IncludeCompanions: f.includeCompanions, Sort: f.sortKey, GroupBy: f.groupBy, TzSeconds: f.tzOffsetSec,
				MediaExtensions: f.mediaExtensions, FrameKind: f.frameKind, MinDuration: f.meta.minDuration, MaxDuration: f.meta.maxDuration,
				Collection: f.collection, HandPickedOnly: f.handPickedOnly,
				CapturedFrom: f.meta.capturedFrom, CapturedTo: f.meta.capturedTo, AddedFrom: f.meta.addedFrom, AddedTo: f.meta.addedTo, MinRating: f.meta.minRating, Label: f.meta.label, Undescribed: f.meta.undescribed, HasMetadataConflicts: f.meta.hasMetadataConflicts, EditedNotExported: f.meta.editedNotExported, MinQuality: f.meta.minQuality, MinAltitude: f.meta.minAltitude, MaxAltitude: f.meta.maxAltitude, Hdr: f.meta.hdr, ColorProfiles: f.meta.colorProfiles, Fps: f.meta.fps,
			})
			if err != nil {
				return nil, nil, huma.Error500InternalServerError("list assets", err)
			}
			nodes, columns := collectPageRows(rows, func(r sqlcgen.ListMediaNodesUnstackedRow) (sqlcgen.MediaNode, string, int64) {
				return r.MediaNode, r.DisplayMetadata, r.PreviewNodeID
			})
			return nodes, columns, nil
		}
		rows, err := s.db.Reader.ListMediaNodes(ctx, params)
		if err != nil {
			return nil, nil, huma.Error500InternalServerError("list assets", err)
		}
		nodes, columns := collectPageRows(rows, func(r sqlcgen.ListMediaNodesRow) (sqlcgen.MediaNode, string, int64) {
			return r.MediaNode, r.DisplayMetadata, r.PreviewNodeID
		})
		return nodes, columns, nil
	}
	params := sqlcgen.ListMediaNodesFilteredParams{
		Stack:                f.stack,
		PreviewExtensions:    previewExtensions,
		Limit:                limit,
		Offset:               offset,
		NameQuery:            f.nameQuery,
		FtsQuery:             f.ftsQuery,
		Tag:                  f.tag,
		Location:             f.location,
		Person:               f.person,
		Smart:                f.smart,
		Transcript:           f.transcript,
		IncludeCompanions:    f.includeCompanions,
		MediaExtensions:      f.mediaExtensions,
		FrameKind:            f.frameKind,
		MinDuration:          f.meta.minDuration,
		MaxDuration:          f.meta.maxDuration,
		Collection:           f.collection,
		HandPickedOnly:       f.handPickedOnly,
		Sort:                 f.sortKey,
		GroupBy:              f.groupBy,
		TzSeconds:            f.tzOffsetSec,
		CapturedFrom:         f.meta.capturedFrom,
		CapturedTo:           f.meta.capturedTo,
		AddedFrom:            f.meta.addedFrom,
		AddedTo:              f.meta.addedTo,
		MinRating:            f.meta.minRating,
		Label:                f.meta.label,
		Undescribed:          f.meta.undescribed,
		HasMetadataConflicts: f.meta.hasMetadataConflicts,
		EditedNotExported:    f.meta.editedNotExported,
		MinQuality:           f.meta.minQuality,
		MinAltitude:          f.meta.minAltitude,
		MaxAltitude:          f.meta.maxAltitude,
		Hdr:                  f.meta.hdr,
		ColorProfiles:        f.meta.colorProfiles,
		Fps:                  f.meta.fps,
		LifecycleState:       f.lifecycleState,
		CameraMake:           f.cameraMake,
		CameraModel:          f.cameraModel,
		GraphStatus:          f.graphStatus,
		StorageLocationID:    f.storageLocationID,
		UploadedByUserID:     f.uploadedByUserID,
	}
	if !f.stack {
		if f.isDefaultIDDescSort() {
			rows, err := s.db.Reader.ListMediaNodesFilteredUnstackedDefault(ctx, sqlcgen.ListMediaNodesFilteredUnstackedDefaultParams{
				PreviewExtensions:    params.PreviewExtensions,
				Limit:                params.Limit,
				Offset:               params.Offset,
				NameQuery:            params.NameQuery,
				FtsQuery:             params.FtsQuery,
				Tag:                  params.Tag,
				Location:             params.Location,
				Person:               params.Person,
				Smart:                f.smart,
				Transcript:           f.transcript,
				IncludeCompanions:    params.IncludeCompanions,
				MediaExtensions:      params.MediaExtensions,
				FrameKind:            params.FrameKind,
				MinDuration:          params.MinDuration,
				MaxDuration:          params.MaxDuration,
				Collection:           params.Collection,
				HandPickedOnly:       params.HandPickedOnly,
				CapturedFrom:         params.CapturedFrom,
				CapturedTo:           params.CapturedTo,
				MinRating:            params.MinRating,
				Label:                params.Label,
				Undescribed:          params.Undescribed,
				HasMetadataConflicts: params.HasMetadataConflicts,
				EditedNotExported:    params.EditedNotExported,
				MinQuality:           params.MinQuality,
				MinAltitude:          params.MinAltitude,
				MaxAltitude:          params.MaxAltitude,
				Hdr:                  params.Hdr,
				ColorProfiles:        params.ColorProfiles,
				Fps:                  params.Fps,
				LifecycleState:       params.LifecycleState,
				CameraMake:           params.CameraMake,
				CameraModel:          params.CameraModel,
				GraphStatus:          params.GraphStatus,
				StorageLocationID:    params.StorageLocationID,
				UploadedByUserID:     params.UploadedByUserID,
			})
			if err != nil {
				return nil, nil, huma.Error500InternalServerError("list filtered assets", err)
			}
			nodes, columns := collectPageRows(rows, func(r sqlcgen.ListMediaNodesFilteredUnstackedDefaultRow) (sqlcgen.MediaNode, string, int64) {
				return r.MediaNode, r.DisplayMetadata, r.PreviewNodeID
			})
			return nodes, columns, nil
		}
		rows, err := s.db.Reader.ListMediaNodesFilteredUnstacked(ctx, sqlcgen.ListMediaNodesFilteredUnstackedParams{
			PreviewExtensions:    params.PreviewExtensions,
			Limit:                params.Limit,
			Offset:               params.Offset,
			NameQuery:            params.NameQuery,
			FtsQuery:             params.FtsQuery,
			Tag:                  params.Tag,
			Location:             params.Location,
			Person:               params.Person,
			Smart:                f.smart,
			Transcript:           f.transcript,
			IncludeCompanions:    params.IncludeCompanions,
			MediaExtensions:      params.MediaExtensions,
			FrameKind:            params.FrameKind,
			MinDuration:          params.MinDuration,
			MaxDuration:          params.MaxDuration,
			Collection:           params.Collection,
			HandPickedOnly:       params.HandPickedOnly,
			Sort:                 params.Sort,
			GroupBy:              params.GroupBy,
			TzSeconds:            params.TzSeconds,
			CapturedFrom:         params.CapturedFrom,
			CapturedTo:           params.CapturedTo,
			AddedFrom:            params.AddedFrom,
			AddedTo:              params.AddedTo,
			MinRating:            params.MinRating,
			Label:                params.Label,
			Undescribed:          params.Undescribed,
			HasMetadataConflicts: params.HasMetadataConflicts,
			EditedNotExported:    params.EditedNotExported,
			MinQuality:           params.MinQuality,
			MinAltitude:          params.MinAltitude,
			MaxAltitude:          params.MaxAltitude,
			Hdr:                  params.Hdr,
			ColorProfiles:        params.ColorProfiles,
			Fps:                  params.Fps,
			LifecycleState:       params.LifecycleState,
			CameraMake:           params.CameraMake,
			CameraModel:          params.CameraModel,
			GraphStatus:          params.GraphStatus,
			StorageLocationID:    params.StorageLocationID,
			UploadedByUserID:     params.UploadedByUserID,
		})
		if err != nil {
			return nil, nil, huma.Error500InternalServerError("list filtered assets", err)
		}
		nodes, columns := collectPageRows(rows, func(r sqlcgen.ListMediaNodesFilteredUnstackedRow) (sqlcgen.MediaNode, string, int64) {
			return r.MediaNode, r.DisplayMetadata, r.PreviewNodeID
		})
		return nodes, columns, nil
	}
	rows, err := s.db.Reader.ListMediaNodesFiltered(ctx, params)
	if err != nil {
		return nil, nil, huma.Error500InternalServerError("list filtered assets", err)
	}
	nodes, columns := collectPageRows(rows, func(r sqlcgen.ListMediaNodesFilteredRow) (sqlcgen.MediaNode, string, int64) {
		return r.MediaNode, r.DisplayMetadata, r.PreviewNodeID
	})
	return nodes, columns, nil
}

// pageColumns are the per-row columns the list queries read beside the node:
// display_metadata (setDisplayMetadata) and the live video proxy's id, 0
// for none.
type pageColumns struct {
	display       string
	previewNodeID int64
}

// assetFilters is ListAssetsInput's filter params in the nullable shape
// the list and count queries take.
type assetFilters struct {
	lifecycleState, graphStatus, cameraMake, cameraModel sql.NullString
	storageLocationID, uploadedByUserID                  sql.NullInt64
	nameQuery, ftsQuery, tag, location                   sql.NullString
	person                                               sql.NullString
	// smart is the encoded [[nodeID, score], ...] matches of a smart
	// search, set by prepareAssetSearch after ranking; NULL otherwise.
	smart sql.NullString
	// transcript is the query's auxiliary text matches encoded as
	// [[nodeID, score], ...]: spoken-word and on-screen-text FTS hits merged
	// (a proxy already resolved to its master), NULL when q is blank or
	// nothing matched. transcriptSources maps a spoken-word hit to the node
	// whose transcript matched it, for the page annotation; the SQL
	// parameter keeps its original name because it predates OCR.
	transcript        sql.NullString
	transcriptSources map[int64]int64
	// ocrSources maps an on-screen-text hit to the node whose OCR matched
	// it, for the page annotation. The hit itself is merged into transcript
	// above, so the list query needs no second match parameter.
	ocrSources        map[int64]int64
	includeCompanions bool
	// stack keeps only the roots of each version stack (docs/schema.md
	// "Version stacks").
	stack           bool
	mediaExtensions sql.NullString
	frameKind       sql.NullString
	sortKey         string
	// groupBy is the list's group dimension, "" for none. With it set,
	// sortKey is the order within a group.
	groupBy     string
	tzOffsetSec int64
	// collection is the collection whose hand-picked lists apply, NULL for
	// none; handPickedOnly turns the filter part off for a collection with
	// an empty stored query. Both are set by applyCollectionMembership.
	collection     sql.NullInt64
	handPickedOnly bool
	// meta is the capture-range, rating and label filters; they apply on
	// both paths, like q.
	meta metadataFilters
}

// hasFilters picks the query. Both paths hide ARCHIVED and TRASHED rows
// unless lifecycleState names one, so adding a structured filter never
// widens the lifecycle states listed; q and sort apply on both paths.
func (f assetFilters) hasFilters() bool {
	return f.lifecycleState.Valid || f.graphStatus.Valid || f.cameraMake.Valid || f.cameraModel.Valid || f.storageLocationID.Valid || f.uploadedByUserID.Valid
}

func buildAssetFilters(in *ListAssetsInput) (assetFilters, error) {
	var f assetFilters
	f.includeCompanions = in.IncludeCompanions
	f.stack = in.Stack
	var extensions []string
	switch in.MediaType {
	case "":
	case "photo":
		extensions = mediatype.PhotoExtensions()
		f.frameKind = sql.NullString{String: in.MediaType, Valid: true}
	case "video":
		extensions = mediatype.VideoExtensions()
	case "audio":
		extensions = mediatype.AudioExtensions()
	case "timelapse", "panorama":
		f.frameKind = sql.NullString{String: in.MediaType, Valid: true}
	default:
		return f, huma.Error422UnprocessableEntity("mediaType must be one of photo, video, audio, timelapse, panorama")
	}
	if extensions != nil {
		encoded, err := json.Marshal(extensions)
		if err != nil {
			return f, huma.Error500InternalServerError("encode media extensions", err)
		}
		f.mediaExtensions = sql.NullString{String: string(encoded), Valid: true}
	}
	if in.LifecycleState != "" {
		f.lifecycleState = sql.NullString{String: in.LifecycleState, Valid: true}
	}
	if in.UnlinkedOnly {
		f.graphStatus = sql.NullString{String: "UNLINKED", Valid: true}
	} else if in.GraphStatus != "" {
		f.graphStatus = sql.NullString{String: in.GraphStatus, Valid: true}
	}
	if in.CameraMake != "" {
		f.cameraMake = sql.NullString{String: in.CameraMake, Valid: true}
	}
	if in.CameraModel != "" {
		f.cameraModel = sql.NullString{String: in.CameraModel, Valid: true}
	}
	if in.StorageLocationID > 0 {
		f.storageLocationID = sql.NullInt64{Int64: in.StorageLocationID, Valid: true}
	}
	if in.UploadedByUserID > 0 {
		f.uploadedByUserID = sql.NullInt64{Int64: in.UploadedByUserID, Valid: true}
	}
	f.nameQuery = nameQueryParam(in.Q)
	f.ftsQuery = assetFTSQuery(in.Q)
	f.location = nameQueryParam(in.Location)
	f.person = nameQueryParam(in.Person)
	tag, err := tagQueryParam(in.Tag)
	if err != nil {
		return assetFilters{}, err
	}
	f.tag = tag
	if f.meta, err = metadataFilterParams(in); err != nil {
		return assetFilters{}, err
	}
	f.sortKey = in.Sort
	if f.sortKey == "" && strings.TrimSpace(in.Smart) != "" {
		f.sortKey = "relevance"
	}
	if f.sortKey == "" && !f.nameQuery.Valid {
		f.sortKey = "newest"
	}
	// Checked here as well as by Huma's tags, like hdr and fps.
	if in.TzOffsetMin < -maxTzOffsetMin || in.TzOffsetMin > maxTzOffsetMin {
		return assetFilters{}, huma.Error422UnprocessableEntity("tzOffsetMin must be between -840 and 840")
	}
	if in.GroupBy != "" {
		if !slices.Contains(assetGroupBys, in.GroupBy) {
			return assetFilters{}, huma.Error422UnprocessableEntity("groupBy must be one of " + strings.Join(assetGroupBys, ", "))
		}
		if strings.TrimSpace(in.Smart) != "" || in.Sort == "relevance" {
			return assetFilters{}, huma.Error422UnprocessableEntity("groupBy cannot be combined with smart search or a relevance sort")
		}
		f.groupBy = in.GroupBy
		f.tzOffsetSec = in.TzOffsetMin * 60
		// Within a group the newest capture comes first, whatever sort
		// (or q) asked for; only the date groups can run oldest first.
		if f.sortKey != "captured_asc" || !isDateGroup(in.GroupBy) {
			f.sortKey = "captured_desc"
		}
	}
	return f, nil
}

// countAssets is the asset list's total for f. Unlike the list handler,
// which falls back to the page length, it returns the query's error.
func (s *Server) countAssets(ctx context.Context, f assetFilters) (int64, error) {
	if !f.hasFilters() {
		params := sqlcgen.CountMediaNodesSearchParams{
			Stack:     f.stack,
			NameQuery: f.nameQuery, FtsQuery: f.ftsQuery, Tag: f.tag, Location: f.location, Person: f.person, Smart: f.smart, Transcript: f.transcript, IncludeCompanions: f.includeCompanions,
			MediaExtensions: f.mediaExtensions, FrameKind: f.frameKind, MinDuration: f.meta.minDuration, MaxDuration: f.meta.maxDuration,
			Collection: f.collection, HandPickedOnly: f.handPickedOnly,
			CapturedFrom: f.meta.capturedFrom, CapturedTo: f.meta.capturedTo, AddedFrom: f.meta.addedFrom, AddedTo: f.meta.addedTo, MinRating: f.meta.minRating, Label: f.meta.label, Undescribed: f.meta.undescribed, HasMetadataConflicts: f.meta.hasMetadataConflicts, EditedNotExported: f.meta.editedNotExported, MinQuality: f.meta.minQuality, MinAltitude: f.meta.minAltitude, MaxAltitude: f.meta.maxAltitude, Hdr: f.meta.hdr, ColorProfiles: f.meta.colorProfiles, Fps: f.meta.fps,
		}
		if !f.stack {
			return s.db.Reader.CountMediaNodesSearchUnstacked(ctx, sqlcgen.CountMediaNodesSearchUnstackedParams{
				NameQuery: f.nameQuery, FtsQuery: f.ftsQuery, Tag: f.tag, Location: f.location, Person: f.person, Smart: f.smart, Transcript: f.transcript, IncludeCompanions: f.includeCompanions,
				MediaExtensions: f.mediaExtensions, FrameKind: f.frameKind, MinDuration: f.meta.minDuration, MaxDuration: f.meta.maxDuration,
				Collection: f.collection, HandPickedOnly: f.handPickedOnly,
				CapturedFrom: f.meta.capturedFrom, CapturedTo: f.meta.capturedTo, AddedFrom: f.meta.addedFrom, AddedTo: f.meta.addedTo, MinRating: f.meta.minRating, Label: f.meta.label, Undescribed: f.meta.undescribed, HasMetadataConflicts: f.meta.hasMetadataConflicts, EditedNotExported: f.meta.editedNotExported, MinQuality: f.meta.minQuality, MinAltitude: f.meta.minAltitude, MaxAltitude: f.meta.maxAltitude, Hdr: f.meta.hdr, ColorProfiles: f.meta.colorProfiles, Fps: f.meta.fps,
			})
		}
		return s.db.Reader.CountMediaNodesSearch(ctx, params)
	}
	params := sqlcgen.CountMediaNodesFilteredParams{
		Stack:                f.stack,
		NameQuery:            f.nameQuery,
		FtsQuery:             f.ftsQuery,
		Tag:                  f.tag,
		Location:             f.location,
		Person:               f.person,
		Smart:                f.smart,
		Transcript:           f.transcript,
		IncludeCompanions:    f.includeCompanions,
		MediaExtensions:      f.mediaExtensions,
		FrameKind:            f.frameKind,
		MinDuration:          f.meta.minDuration,
		MaxDuration:          f.meta.maxDuration,
		Collection:           f.collection,
		HandPickedOnly:       f.handPickedOnly,
		CapturedFrom:         f.meta.capturedFrom,
		CapturedTo:           f.meta.capturedTo,
		AddedFrom:            f.meta.addedFrom,
		AddedTo:              f.meta.addedTo,
		MinRating:            f.meta.minRating,
		Label:                f.meta.label,
		Undescribed:          f.meta.undescribed,
		HasMetadataConflicts: f.meta.hasMetadataConflicts,
		EditedNotExported:    f.meta.editedNotExported,
		MinQuality:           f.meta.minQuality,
		MinAltitude:          f.meta.minAltitude,
		MaxAltitude:          f.meta.maxAltitude,
		Hdr:                  f.meta.hdr,
		ColorProfiles:        f.meta.colorProfiles,
		Fps:                  f.meta.fps,
		LifecycleState:       f.lifecycleState,
		CameraMake:           f.cameraMake,
		CameraModel:          f.cameraModel,
		GraphStatus:          f.graphStatus,
		StorageLocationID:    f.storageLocationID,
		UploadedByUserID:     f.uploadedByUserID,
	}
	if !f.stack {
		return s.db.Reader.CountMediaNodesFilteredUnstacked(ctx, sqlcgen.CountMediaNodesFilteredUnstackedParams{
			NameQuery:            params.NameQuery,
			FtsQuery:             params.FtsQuery,
			Tag:                  params.Tag,
			Location:             params.Location,
			Person:               params.Person,
			Smart:                f.smart,
			Transcript:           f.transcript,
			IncludeCompanions:    params.IncludeCompanions,
			MediaExtensions:      params.MediaExtensions,
			FrameKind:            params.FrameKind,
			MinDuration:          params.MinDuration,
			MaxDuration:          params.MaxDuration,
			Collection:           params.Collection,
			HandPickedOnly:       params.HandPickedOnly,
			CapturedFrom:         params.CapturedFrom,
			CapturedTo:           params.CapturedTo,
			AddedFrom:            params.AddedFrom,
			AddedTo:              params.AddedTo,
			MinRating:            params.MinRating,
			Label:                params.Label,
			Undescribed:          params.Undescribed,
			HasMetadataConflicts: params.HasMetadataConflicts,
			EditedNotExported:    params.EditedNotExported,
			MinQuality:           params.MinQuality,
			MinAltitude:          params.MinAltitude,
			MaxAltitude:          params.MaxAltitude,
			Hdr:                  params.Hdr,
			ColorProfiles:        params.ColorProfiles,
			Fps:                  params.Fps,
			LifecycleState:       params.LifecycleState,
			CameraMake:           params.CameraMake,
			CameraModel:          params.CameraModel,
			GraphStatus:          params.GraphStatus,
			StorageLocationID:    params.StorageLocationID,
			UploadedByUserID:     params.UploadedByUserID,
		})
	}
	return s.db.Reader.CountMediaNodesFiltered(ctx, params)
}

// --- /api/v1/assets/facets ---

type AssetFacetsOutput struct {
	Body struct {
		CameraMakes  []string `json:"cameraMakes"`
		CameraModels []string `json:"cameraModels"`
	}
}

func (s *Server) handleListAssetFacets(ctx context.Context, _ *struct{}) (*AssetFacetsOutput, error) {
	makes, err := s.db.Reader.ListCameraMakeFacets(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("list camera make facets", err)
	}
	models, err := s.db.Reader.ListCameraModelFacets(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("list camera model facets", err)
	}
	out := &AssetFacetsOutput{}
	out.Body.CameraMakes = makes
	out.Body.CameraModels = models
	return out, nil
}

// --- /api/v1/assets/{id} ---

type AssetPathInput struct {
	ID int64 `path:"id"`
}

type duplicateCopyDTO struct {
	StorageLocation string `json:"storageLocation"`
	Path            string `json:"path"`
	LastSeen        int64  `json:"lastSeen"`
}

// AssetDTO is embedded under an exported name so Huma includes its fields.
type AssetDTO = assetDTO

type metadataConflictDTO struct {
	Key      string `json:"key"`
	Embedded string `json:"embedded"`
	Sidecar  string `json:"sidecar"`
}

// catalogEditDTO is one desktop photo catalog's edit state of an asset
// (catalog_annotations.edited_at, edit_tools_json).
type catalogEditDTO struct {
	// App is the catalog application's key, e.g. "luminar-neo".
	App string `json:"app"`
	// EditedAt is when the catalog last saw the edit, in unix seconds.
	EditedAt int64 `json:"editedAt"`
	// Tools are the raw tool names the catalog recorded; the SPA makes them readable.
	Tools []string `json:"tools"`
}

type GetAssetOutput struct {
	Body struct {
		AssetDTO
		// CatalogEdits has one entry per catalog that marks the asset as edited.
		CatalogEdits      []catalogEditDTO      `json:"catalogEdits"`
		CaptureTz         string                `json:"captureTz,omitempty"`
		CaptureTzSource   string                `json:"captureTzSource,omitempty"`
		ColorProfile      string                `json:"colorProfile,omitempty"`
		DuplicateCopies   []duplicateCopyDTO    `json:"duplicateCopies"`
		MetadataConflicts []metadataConflictDTO `json:"metadataConflicts"`
		// LocationSuggestion is the pending, unconfirmed place of an asset
		// with no location; omitted otherwise.
		LocationSuggestion *locationSuggestionHintDTO `json:"locationSuggestion,omitempty"`
	}
}

func (s *Server) handleGetAsset(ctx context.Context, in *AssetPathInput) (*GetAssetOutput, error) {
	out := &GetAssetOutput{}
	var camera string
	err := s.db.ReadTx(ctx, func(q *sqlcgen.Queries) error {
		node, err := q.GetMediaNodeByID(ctx, in.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return huma.Error404NotFound("asset not found")
		}
		if err != nil {
			return huma.Error500InternalServerError("get asset", err)
		}
		copies, err := q.ListAssetDuplicateCopies(ctx, node.ID)
		if err != nil {
			return huma.Error500InternalServerError("list duplicate copies", err)
		}
		conflicts, err := q.ListNodeMetadataConflicts(ctx, node.ID)
		if err != nil {
			return huma.Error500InternalServerError("list metadata conflicts", err)
		}
		out.Body.MetadataConflicts = make([]metadataConflictDTO, 0, len(conflicts))
		for _, conflict := range conflicts {
			out.Body.MetadataConflicts = append(out.Body.MetadataConflicts, metadataConflictDTO{
				Key:      strings.TrimPrefix(conflict.Key, probe.ConflictMetadataPrefix),
				Embedded: conflict.EmbeddedValue,
				Sidecar:  conflict.SidecarValue,
			})
		}
		out.Body.AssetDTO = toAssetDTO(node)
		edits, err := q.ListCatalogEditsForNode(ctx, node.ID)
		if err != nil {
			return huma.Error500InternalServerError("list catalog edits", err)
		}
		out.Body.CatalogEdits = make([]catalogEditDTO, 0, len(edits))
		for _, e := range edits {
			tools := []string{}
			if e.EditToolsJson.Valid {
				// The column's CHECK guarantees valid JSON; a non-array is shown as no tools.
				_ = json.Unmarshal([]byte(e.EditToolsJson.String), &tools)
			}
			if tools == nil {
				tools = []string{}
			}
			out.Body.CatalogEdits = append(out.Body.CatalogEdits, catalogEditDTO{App: e.App, EditedAt: e.EditedAt.Int64, Tools: tools})
		}
		for _, field := range []struct {
			key   string
			value *string
		}{
			{probe.CaptureTimeSourceMetadataKey, &out.Body.CaptureTimeSource},
			{pipeline.CaptureTZMetadataKey, &out.Body.CaptureTz},
			{pipeline.CaptureTZSourceMetadataKey, &out.Body.CaptureTzSource},
			{probe.ColorProfileMetadataKey, &out.Body.ColorProfile},
		} {
			value, err := q.GetNodeMetadataValue(ctx, sqlcgen.GetNodeMetadataValueParams{
				NodeID: node.ID, Source: "internal", Key: field.key,
			})
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return huma.Error500InternalServerError("get capture time metadata", err)
			}
			*field.value = value
		}
		camera = node.CameraModel.String
		hint, err := pendingLocationSuggestion(ctx, q, node.ID)
		if err != nil {
			return huma.Error500InternalServerError("get location suggestion", err)
		}
		out.Body.LocationSuggestion = hint
		scores, err := qualityScores(ctx, q, []int64{node.ID})
		if err != nil {
			return huma.Error500InternalServerError("get quality score", err)
		}
		if v, ok := scores[node.ID]; ok {
			out.Body.QualityScore = &v
		}
		orphans, err := orphanedCompanionIDs(ctx, q, []int64{node.ID})
		if err != nil {
			return huma.Error500InternalServerError("check orphaned companion", err)
		}
		out.Body.OrphanedCompanion = orphans[node.ID]
		if err := fillFrameSets(ctx, q, &out.Body.AssetDTO); err != nil {
			return huma.Error500InternalServerError("get frame set", err)
		}
		if node.LifecycleState == "TRASHED" {
			purged, err := q.IsNodePurged(ctx, node.ID)
			if err != nil {
				return huma.Error500InternalServerError("check purge record", err)
			}
			out.Body.Purged = purged
		}
		out.Body.DuplicateCopies = make([]duplicateCopyDTO, 0, len(copies))
		for _, copy := range copies {
			out.Body.DuplicateCopies = append(out.Body.DuplicateCopies, duplicateCopyDTO{
				StorageLocation: copy.StorageLocation, Path: copy.FilePath, LastSeen: copy.LastSeenUnix,
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// File stats, so outside the read transaction.
	out.Body.DisplayLut = s.displayLutFor(out.Body.ColorProfile, camera)
	return out, nil
}

type DeleteAssetOutput struct {
	Body struct {
		OK bool `json:"ok"`
	}
}

// handleDeleteAsset trashes the asset's master file and its linked Tier-2
// exports (keepExports=false; reviewed FINAL_EXPORT/immich_export edges
// only, never a frame set's camera-rendered result unless created with
// resolver "manual", see pipeline.TrashAsset): the bytes
// are moved to <root>/.trash/<rel> and the row's lifecycle_state becomes
// TRASHED. Media node rows are never removed from SQLite (Invariant 1: No
// CASCADE, rows are never deleted) -- the row remains, restorable via
// POST /api/v1/assets/{id}/restore for 30 days.
func (s *Server) handleDeleteAsset(ctx context.Context, in *AssetPathInput) (*DeleteAssetOutput, error) {
	return s.doTrashAsset(ctx, in.ID, false, nil)
}

// TrashAssetInput is POST /api/v1/assets/{id}/trash's body.
type TrashAssetInput struct {
	ID   int64 `path:"id"`
	Body struct {
		// KeepExports=false (default) trashes both master and linked Tier-2
		// export files (destructive). KeepExports=true moves only the master
		// to .trash/, leaving Tier-2 exports live on disk -- the cloud
		// gallery stays intact ("Free Up Space" semantics).
		KeepExports bool `json:"keepExports"`
		// RemoveFromDevices=true queues a removal on every paired device
		// that holds a copy of each node this call trashes; false queues
		// none. Omitted: the trash.removeFromDevicesDefault setting decides.
		RemoveFromDevices *bool `json:"removeFromDevices,omitempty"`
	}
}

type TrashAssetOutput struct {
	Body struct {
		OK bool `json:"ok"`
	}
}

// handleTrashAsset is the explicit trash endpoint with keepExports control.
// DELETE /api/v1/assets/{id} is the shorthand for {keepExports: false}.
func (s *Server) handleTrashAsset(ctx context.Context, in *TrashAssetInput) (*TrashAssetOutput, error) {
	out, err := s.doTrashAsset(ctx, in.ID, in.Body.KeepExports, in.Body.RemoveFromDevices)
	if err != nil {
		return nil, err
	}
	return &TrashAssetOutput{Body: out.Body}, nil
}

// removeFromDevices nil means "not said": the trash.removeFromDevicesDefault
// setting decides.
func (s *Server) doTrashAsset(ctx context.Context, assetID int64, keepExports bool, removeFromDevices *bool) (*DeleteAssetOutput, error) {
	// Pre-flight load: needed only to (a) translate ErrNoRows into 404 before
	// opening a tx, and (b) populate the audit-event details with file
	// metadata. Idempotency for already-TRASHED nodes is handled inside
	// pipeline.TrashAsset (the tx returns the existing row unchanged).
	prior, err := s.db.Reader.GetMediaNodeByID(ctx, assetID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("asset not found")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("get asset", err)
	}

	removeDefault := false
	if cfg := s.cfg(); cfg != nil {
		removeDefault = cfg.Trash.RemoveFromDevicesDefault
	}
	removeFromDevicesNow := removeDefault
	if removeFromDevices != nil {
		removeFromDevicesNow = *removeFromDevices
	}
	// The removals are queued inside the trash's own writer transaction.
	trashed, trashErr := pipeline.TrashAssetQueueRemovals(ctx, s.db, s.guard, s.log, assetID, keepExports, removeFromDevicesNow)
	if trashErr != nil {
		if errors.Is(trashErr, pipeline.ErrAssetNotTrashed) {
			return nil, huma.Error409Conflict(trashErr.Error())
		}
		return nil, huma.Error500InternalServerError("trash asset", trashErr)
	}

	// Skip the audit on a no-op idempotent re-trash so we don't flood the
	// actor_audit log with one row per repeat click.
	if trashed.LifecycleState == "TRASHED" && prior.LifecycleState != "TRASHED" && s.audit != nil {
		details := map[string]any{
			"assetId":           assetID,
			"filePath":          prior.FilePath,
			"fileName":          prior.FileName,
			"keepExports":       keepExports,
			"removeFromDevices": removeFromDevicesNow,
		}
		// Read after the trash, so the list is what its cascade recorded.
		if frameIDs, err := s.frameSetIDs(ctx, assetID); err != nil {
			s.log.Warn("failed to list trashed frames for audit", "assetID", assetID, "error", err)
		} else if len(frameIDs) > 0 {
			details["frameAssetIds"] = frameIDs
		}
		if err := s.audit.WriteActorAudit(ctx, principalFromCtx(ctx), auditPkg.EventAssetTrashed, "asset", strconv.FormatInt(assetID, 10), details); err != nil {
			s.log.Warn("failed to write actor audit for asset trash", "error", err)
		}
	}

	out := &DeleteAssetOutput{}
	out.Body.OK = true
	return out, nil
}

type RestoreAssetOutput struct {
	Body struct {
		OK bool `json:"ok"`
	}
}

// handleRestoreAsset transitions an ARCHIVED or TRASHED media node back to
// ACTIVE. If another live node currently occupies the file path, returns 409
// Conflict. For TRASHED nodes, the file is moved back from <root>/.trash/<rel>
// to its original path by pipeline.RestoreTrashedAsset, along with the exports
// that node's own trash cascaded (never exports trashed on their own).
func (s *Server) handleRestoreAsset(ctx context.Context, in *AssetPathInput) (*RestoreAssetOutput, error) {
	node, err := s.db.Reader.GetMediaNodeByID(ctx, in.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("asset not found")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("get asset", err)
	}

	if node.LifecycleState != "ARCHIVED" && node.LifecycleState != "TRASHED" && node.LifecycleState != "ACTIVE" {
		return nil, huma.Error409Conflict(fmt.Sprintf("cannot restore asset: asset lifecycle state is %s (expected ARCHIVED or TRASHED)", node.LifecycleState))
	}

	switch node.LifecycleState {
	case "TRASHED":
		frameIDs, err := s.frameSetIDs(ctx, node.ID)
		if err != nil {
			return nil, huma.Error500InternalServerError("list frames", err)
		}
		if _, restoreErr := pipeline.RestoreTrashedAsset(ctx, s.db, s.guard, s.log, in.ID); restoreErr != nil {
			switch {
			case errors.Is(restoreErr, pipeline.ErrAssetNotTrashed):
				return nil, huma.Error409Conflict(restoreErr.Error())
			case errors.Is(restoreErr, pipeline.ErrAssetHasSuperseded):
				return nil, huma.Error409Conflict(restoreErr.Error())
			case errors.Is(restoreErr, pipeline.ErrAssetPurged):
				return nil, huma.Error409Conflict(restoreErr.Error())
			case errors.Is(restoreErr, pipeline.ErrAssetTrashFileMissing):
				return nil, huma.Error409Conflict(restoreErr.Error())
			case errors.Is(restoreErr, pipeline.ErrAssetPathCollision):
				return nil, huma.Error409Conflict(restoreErr.Error())
			case errors.Is(restoreErr, pipeline.ErrAssetAlreadyExists):
				return nil, huma.Error409Conflict(restoreErr.Error())
			default:
				return nil, huma.Error500InternalServerError("restore trashed asset", restoreErr)
			}
		}
		writeAssetRestoredAudit(s, ctx, node, frameIDs)

	case "ARCHIVED":
		if node.SupersededBy.Valid && node.SupersededBy.Int64 != 0 {
			return nil, huma.Error409Conflict(fmt.Sprintf("cannot restore asset: asset has been superseded by asset ID %d", node.SupersededBy.Int64))
		}

		if s.guard != nil {
			exists, err := s.guard.Exists(node.FilePath)
			if err != nil {
				return nil, huma.Error500InternalServerError("check file on disk", err)
			}
			if !exists {
				return nil, huma.Error409Conflict(fmt.Sprintf("cannot restore asset: file %s does not exist on disk", node.FilePath))
			}
		}

		if err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			live, err := q.GetLiveNodeByPath(ctx, node.FilePath)
			if err == nil && live.ID != node.ID {
				return huma.Error409Conflict(fmt.Sprintf("cannot restore asset: another live asset (ID %d) already occupies %s", live.ID, node.FilePath))
			} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return huma.Error500InternalServerError("check live node by path", err)
			}
			return q.UnarchiveMediaNode(ctx, in.ID)
		}); err != nil {
			var hErr huma.StatusError
			if errors.As(err, &hErr) {
				return nil, hErr
			}
			if strings.Contains(err.Error(), "UNIQUE constraint failed") {
				return nil, huma.Error409Conflict(fmt.Sprintf("cannot restore asset: another live asset already occupies %s", node.FilePath))
			}
			return nil, huma.Error500InternalServerError("restore asset", err)
		}

		writeAssetRestoredAudit(s, ctx, node, nil)
	}

	out := &RestoreAssetOutput{}
	out.Body.OK = true
	return out, nil
}

func writeAssetRestoredAudit(s *Server, ctx context.Context, node sqlcgen.MediaNode, frameIDs []int64) {
	if s.audit == nil {
		return
	}
	details := map[string]any{
		"assetId":  node.ID,
		"filePath": node.FilePath,
		"fileName": node.FileName,
	}
	if len(frameIDs) > 0 {
		details["frameAssetIds"] = frameIDs
	}
	if err := s.audit.WriteActorAudit(ctx, principalFromCtx(ctx), auditPkg.EventAssetRestored, "asset", strconv.FormatInt(node.ID, 10), details); err != nil {
		s.log.Warn("failed to write actor audit for asset restore", "error", err)
	}
}

type nodeMetadatumDTO struct {
	NodeID int64  `json:"nodeId"`
	Source string `json:"source"`
	Key    string `json:"key"`
	Value  string `json:"value"`
}

type GetAssetMetadataOutput struct {
	Body struct {
		Metadata []nodeMetadatumDTO `json:"metadata"`
	}
}

func (s *Server) handleGetAssetMetadata(ctx context.Context, in *AssetPathInput) (*GetAssetMetadataOutput, error) {
	_, err := s.db.Reader.GetMediaNodeByID(ctx, in.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("asset not found")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("get asset", err)
	}

	rows, err := s.db.Reader.ListNodeMetadata(ctx, in.ID)
	if err != nil {
		return nil, huma.Error500InternalServerError("list node metadata", err)
	}

	out := &GetAssetMetadataOutput{}
	out.Body.Metadata = make([]nodeMetadatumDTO, len(rows))
	for i, r := range rows {
		out.Body.Metadata[i] = nodeMetadatumDTO{
			NodeID: r.NodeID,
			Source: r.Source,
			Key:    r.Key,
			Value:  r.Value,
		}
	}
	return out, nil
}

// --- /api/v1/assets/{id}/graph ---

type edgeDTO struct {
	ID               int64   `json:"id"`
	SourceNodeID     int64   `json:"sourceNodeId"`
	TargetNodeID     int64   `json:"targetNodeId"`
	RelationshipType string  `json:"relationshipType"`
	Confidence       float64 `json:"confidence"`
	ReviewState      string  `json:"reviewState"`
	Resolver         string  `json:"resolver"`
	// ReviewSource is human, assistant, or empty when a resolver wrote the
	// edge or the decision was reset.
	ReviewSource string `json:"reviewSource,omitempty"`
}

func toEdgeDTO(e sqlcgen.MediaEdge) edgeDTO {
	return edgeDTO{
		ID: e.ID, SourceNodeID: e.SourceNodeID, TargetNodeID: e.TargetNodeID,
		RelationshipType: e.RelationshipType, Confidence: e.Confidence,
		ReviewState: e.ReviewState, Resolver: e.Resolver,
		ReviewSource: reviewSourceString(e.ReviewSource),
	}
}

type AssetGraphOutput struct {
	Body struct {
		// One hop only in increment 1: direct parents (edges where this
		// node is the target) and direct children (edges where it's the
		// source). Deeper bounded traversal is a follow-up -- the SPA's
		// graph canvas can walk further by re-querying per node it renders.
		Parents  []edgeDTO `json:"parents"`
		Children []edgeDTO `json:"children"`
	}
}

func (s *Server) handleAssetGraph(ctx context.Context, in *AssetPathInput) (*AssetGraphOutput, error) {
	parents, err := s.db.Reader.ListEdgesByTarget(ctx, in.ID)
	if err != nil {
		return nil, huma.Error500InternalServerError("list parent edges", err)
	}
	children, err := s.db.Reader.ListEdgesBySource(ctx, in.ID)
	if err != nil {
		return nil, huma.Error500InternalServerError("list child edges", err)
	}
	out := &AssetGraphOutput{}
	out.Body.Parents = make([]edgeDTO, len(parents))
	for i, e := range parents {
		out.Body.Parents[i] = toEdgeDTO(e)
	}
	out.Body.Children = make([]edgeDTO, 0, len(children))
	for _, e := range children {
		if e.RelationshipType == "FRAME_OF" {
			continue
		}
		out.Body.Children = append(out.Body.Children, toEdgeDTO(e))
	}
	return out, nil
}

// --- /api/v1/assets/{id}/lineage ---

// Deprecated: handleAssetGraph returns direct parents/children only (one hop).
// Use /api/v1/assets/{id}/lineage for bounded multi-hop lineage traversal.

type AssetLineageInput struct {
	ID    int64 `path:"id" doc:"Asset node ID"`
	Depth int   `query:"depth" default:"2" minimum:"1" maximum:"5" doc:"Lineage traversal depth (1-5)"`
}

type AssetLineageOutput struct {
	Body struct {
		RootID int64      `json:"rootId"`
		Nodes  []assetDTO `json:"nodes"`
		Edges  []edgeDTO  `json:"edges"`
	}
}

func (s *Server) handleAssetLineage(ctx context.Context, in *AssetLineageInput) (*AssetLineageOutput, error) {
	node, err := s.db.Reader.GetMediaNodeByID(ctx, in.ID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, huma.Error404NotFound("asset not found")
		}
		return nil, huma.Error500InternalServerError("get root asset", err)
	}
	if node.LifecycleState == "ARCHIVED" {
		return nil, huma.Error404NotFound("asset not found")
	}

	depth := in.Depth
	if depth < 1 {
		depth = 2
	} else if depth > 5 {
		depth = 5
	}

	nodeIDs := make(map[int64]bool)
	nodeIDs[in.ID] = true

	currentLevel := []int64{in.ID}

	for d := 0; d < depth; d++ {
		if len(currentLevel) == 0 {
			break
		}
		levelJSON, err := json.Marshal(currentLevel)
		if err != nil {
			return nil, huma.Error500InternalServerError("marshal level node ids", err)
		}
		levelStr := string(levelJSON)

		parents, err := s.db.Reader.ListEdgesByMultipleTargets(ctx, levelStr)
		if err != nil {
			return nil, huma.Error500InternalServerError("list parent edges", err)
		}
		children, err := s.db.Reader.ListEdgesByMultipleSources(ctx, levelStr)
		if err != nil {
			return nil, huma.Error500InternalServerError("list child edges", err)
		}

		var nextLevel []int64
		// REJECTED edges are already excluded by the batch queries
		// (AND review_state <> 'REJECTED'), matching ListEdgesForNodes
		// -- no Go-side filter needed.
		for _, p := range parents {
			if !nodeIDs[p.SourceNodeID] {
				nodeIDs[p.SourceNodeID] = true
				nextLevel = append(nextLevel, p.SourceNodeID)
			}
		}
		for _, c := range children {
			if c.RelationshipType == "FRAME_OF" {
				continue
			}
			if !nodeIDs[c.TargetNodeID] {
				nodeIDs[c.TargetNodeID] = true
				nextLevel = append(nextLevel, c.TargetNodeID)
			}
		}
		currentLevel = nextLevel
	}

	var idList []int64
	for id := range nodeIDs {
		idList = append(idList, id)
	}

	jsonBytes, err := json.Marshal(idList)
	if err != nil {
		return nil, huma.Error500InternalServerError("marshal node ids", err)
	}

	nodes, err := s.db.Reader.ListNodesByIDs(ctx, string(jsonBytes))
	if err != nil {
		return nil, huma.Error500InternalServerError("list lineage nodes", err)
	}

	lineageProfiles, err := internalMetadataByKey(ctx, s.db.Reader, idList, probe.ColorProfileMetadataKey)
	if err != nil {
		return nil, huma.Error500InternalServerError("list lineage color profiles", err)
	}
	validNodes := make(map[int64]bool, len(nodes))
	outNodes := make([]assetDTO, 0, len(nodes))
	for _, n := range nodes {
		if n.LifecycleState == "ARCHIVED" {
			continue
		}
		validNodes[n.ID] = true
		dto := toAssetDTO(n)
		dto.DisplayLut = s.displayLutFor(lineageProfiles[n.ID], n.CameraModel.String)
		outNodes = append(outNodes, dto)
	}
	if len(outNodes) > 0 {
		nodePtrs := make([]*assetDTO, len(outNodes))
		for i := range outNodes {
			nodePtrs[i] = &outNodes[i]
		}
		if err := fillFrameSets(ctx, s.db.Reader, nodePtrs...); err != nil {
			return nil, huma.Error500InternalServerError("fill frame sets", err)
		}
	}

	edges, err := s.db.Reader.ListEdgesForNodes(ctx, string(jsonBytes))
	if err != nil {
		return nil, huma.Error500InternalServerError("list lineage edges", err)
	}

	outEdges := make([]edgeDTO, 0, len(edges))
	for _, e := range edges {
		if !validNodes[e.SourceNodeID] || !validNodes[e.TargetNodeID] {
			continue
		}
		outEdges = append(outEdges, edgeDTO{
			ID:               e.ID,
			SourceNodeID:     e.SourceNodeID,
			TargetNodeID:     e.TargetNodeID,
			RelationshipType: e.RelationshipType,
			Confidence:       e.Confidence,
			ReviewState:      e.ReviewState,
			Resolver:         e.Resolver,
			ReviewSource:     reviewSourceString(e.ReviewSource),
		})
	}

	out := &AssetLineageOutput{}
	out.Body.RootID = in.ID
	out.Body.Nodes = outNodes
	out.Body.Edges = outEdges

	return out, nil
}

// --- /api/v1/assets/{id}/sync-status ---

type syncStateDTO struct {
	Remote        string  `json:"remote"`
	SyncStatus    string  `json:"syncStatus"`
	RemoteAssetID *string `json:"remoteAssetId,omitempty"`
	LastError     *string `json:"lastError,omitempty"`
	LastAttemptAt *int64  `json:"lastAttemptAt,omitempty"`
	RetryCount    int64   `json:"retryCount"`
	// Exhausted is true once a PUSH_FAILED row's retry_count has reached
	// syncpkg.DefaultMaxSyncRetries -- ResetRemoteSyncStateFailed's automatic
	// worker recovery (#182) will no longer re-claim it, so the row is
	// permanently abandoned short of an explicit operator retry via
	// POST /api/v1/assets/{id}/sync/retry.
	//
	// This is always measured against the package default, not a given
	// Worker's effective w.maxRetries -- SetMaxRetries has no production
	// caller today (no config wires a non-default bound to any Worker), so
	// the two can't currently diverge. If that ever changes, this flag needs
	// the effective per-remote bound plumbed in instead of assuming the
	// default; RetryCount is exposed raw precisely so a caller can already
	// compare it against any bound without waiting on that.
	Exhausted bool `json:"exhausted"`
}

type AssetSyncStatusInput struct {
	ID int64 `path:"id"`
}

type AssetSyncStatusOutput struct {
	Body struct {
		Sync []syncStateDTO `json:"sync"`
	}
}

func (s *Server) handleAssetSyncStatus(ctx context.Context, in *AssetSyncStatusInput) (*AssetSyncStatusOutput, error) {
	node, err := s.db.Reader.GetMediaNodeByID(ctx, in.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("asset not found")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("get asset", err)
	}
	// Matches handleSyncRetry and handleInheritMetadata, both of which 404 an
	// ARCHIVED node -- these three handlers sit adjacent and previously
	// disagreed on this for no reason; an ARCHIVED node's sync history isn't
	// meaningful to surface as if it were live.
	if node.LifecycleState == "ARCHIVED" {
		return nil, huma.Error404NotFound("asset not found")
	}
	rows, err := s.db.Reader.ListRemoteSyncStateByNode(ctx, in.ID)
	if err != nil {
		return nil, huma.Error500InternalServerError("list sync state", err)
	}
	out := &AssetSyncStatusOutput{}
	out.Body.Sync = make([]syncStateDTO, len(rows))
	for i, r := range rows {
		dto := syncStateDTO{Remote: r.Remote, SyncStatus: r.SyncStatus, RetryCount: r.RetryCount}
		if r.RemoteAssetID.Valid {
			dto.RemoteAssetID = &r.RemoteAssetID.String
		}
		if r.LastError.Valid {
			dto.LastError = &r.LastError.String
		}
		if r.LastAttemptAt.Valid {
			dto.LastAttemptAt = &r.LastAttemptAt.Int64
		}
		dto.Exhausted = r.SyncStatus == "PUSH_FAILED" && r.RetryCount >= syncpkg.DefaultMaxSyncRetries
		out.Body.Sync[i] = dto
	}
	return out, nil
}

// --- /api/v1/assets/{id}/sync/retry ---

type SyncRetryInput struct {
	ID int64 `path:"id"`
}

type SyncRetryOutput struct {
	Body struct {
		Requeued int64 `json:"requeued"`
	}
}

func (s *Server) handleSyncRetry(ctx context.Context, in *SyncRetryInput) (*SyncRetryOutput, error) {
	node, err := s.db.Reader.GetMediaNodeByID(ctx, in.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("asset not found")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("get asset", err)
	}
	if node.LifecycleState == "ARCHIVED" {
		return nil, huma.Error404NotFound("asset not found")
	}

	var requeued int64
	err = s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		// Read + re-claim inside ONE write transaction on the writer pool's
		// single connection. A concurrent ProcessPending that claims the same
		// row (PUSH_FAILED -> PUSHING) cannot interleave between the read and
		// the upsert and be regressed back to PENDING_CLOUD_PUSH (which would
		// duplicate the push) -- the writer connection serializes the two.
		rows, err := q.ListRemoteSyncStateByNode(ctx, in.ID)
		if err != nil {
			return err
		}
		for _, r := range rows {
			if r.SyncStatus != "PUSH_FAILED" {
				continue
			}
			// ManualRetryRemoteSyncState, not UpsertRemoteSyncState: this also
			// resets retry_count to 0, so the operator's explicit retry restores
			// a full automatic-retry budget rather than buying exactly one more
			// attempt before immediately re-hitting ResetRemoteSyncStateFailed's
			// bound on the very next failure (#182).
			if err := q.ManualRetryRemoteSyncState(ctx, sqlcgen.ManualRetryRemoteSyncStateParams{
				NodeID: r.NodeID, Remote: r.Remote,
			}); err != nil {
				return err
			}
			requeued++
		}
		return nil
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("requeue failed sync", err)
	}
	out := &SyncRetryOutput{}
	out.Body.Requeued = requeued
	return out, nil
}

// --- /api/v1/assets/{id}/inherit-metadata ---

type InheritMetadataInput struct {
	ID     int64 `path:"id"`
	DryRun bool  `query:"dryRun" doc:"Report the tags that would be written without touching the file or the database"`
}

type InheritMetadataOutput struct {
	Body struct {
		Inherited map[string]string `json:"inherited"`
		// DryRun echoes the request flag; on a dry run Inherited is the
		// planned tag set and nothing was written.
		DryRun bool `json:"dryRun,omitempty"`
		// ParentID / ParentFileName name the winning parent the tags come
		// from. Set on dry runs only, for the confirmation preview.
		ParentID       int64  `json:"parentId,omitempty"`
		ParentFileName string `json:"parentFileName,omitempty"`
	}
}

func (s *Server) inheritDeps() pipeline.InheritDeps {
	return pipeline.InheritDeps{
		DB:     s.db,
		Guard:  s.guard,
		Prober: s.prober,
		Log:    s.log,

		CameraNames: s.cameraNames,
	}
}

func (s *Server) autoInherit(ctx context.Context, childNodeID int64) bool {
	if cfg := s.cfg(); cfg != nil && !cfg.Metadata.AutoInherit {
		return false
	}
	if s.prober == nil || !s.prober.HasExiftool() {
		return false
	}
	detachedCtx := context.WithoutCancel(ctx)
	res, err := pipeline.InheritMetadataResult(detachedCtx, s.inheritDeps(), childNodeID)
	if err != nil {
		var rErr *pipeline.ErrPostWriteRefreshFailed
		switch {
		case errors.As(err, &rErr):
			s.log.Error("auto-inherit: CRITICAL: metadata written to disk but post-write refresh failed; retrying immediate fallback refresh to prevent version collision", "targetNodeID", childNodeID, "err", err)
			node, nErr := s.db.Reader.GetMediaNodeByID(detachedCtx, childNodeID)
			if nErr == nil {
				_ = pipeline.RefreshNodeAfterInPlaceWrite(detachedCtx, s.db, s.guard, node)
			}
		case pipeline.IsExpectedInheritSkip(err):
			// Not an inheritance child, read-only tier, project file, or missing: nothing to stamp.
		default:
			s.log.Warn("auto-inherit metadata failed", "targetNodeID", childNodeID, "err", err)
		}
		return false
	}
	return res.PlaceStamped
}

// handleInheritMetadata copies identity metadata (EXIF/XMP, spec Pillar 4)
// from a node's winning parent edge into the child's file on disk, on demand.
// This is the project's first real filesystem writer: storage.Guard.CheckWrite
// is called BEFORE any exiftool subprocess, and a read-only location (Tier 3
// is writable by default; readOnly: true is opt-in for archive-only
// deployments) or a Tier-3-resolved parent edge is refused with 409.
//
// With ?dryRun=1 the same eligibility checks run (including the Guard write
// check) and the planned tags are returned, but nothing is written.
func (s *Server) handleInheritMetadata(ctx context.Context, in *InheritMetadataInput) (*InheritMetadataOutput, error) {
	out := &InheritMetadataOutput{}
	var tags map[string]string
	var err error
	if in.DryRun {
		var plan *pipeline.InheritPlan
		if plan, err = pipeline.PlanInheritMetadata(ctx, s.inheritDeps(), in.ID); err == nil {
			tags = plan.Tags
			out.Body.DryRun = true
			out.Body.ParentID = plan.Parent.ID
			out.Body.ParentFileName = plan.Parent.FileName
		}
	} else {
		tags, err = pipeline.InheritMetadata(ctx, s.inheritDeps(), in.ID)
	}
	if err != nil {
		if errors.Is(err, pipeline.ErrNodeNotFound) {
			return nil, huma.Error404NotFound("asset not found")
		}
		if errors.Is(err, pipeline.ErrIsProjectFile) {
			return nil, huma.Error409Conflict("cannot inherit metadata into a project file")
		}
		if errors.Is(err, pipeline.ErrIsCompanionFile) {
			return nil, huma.Error409Conflict("cannot inherit metadata into a camera companion file")
		}
		if errors.Is(err, pipeline.ErrChildMissing) {
			return nil, huma.Error409Conflict("asset is MISSING: its file is not on disk")
		}
		if errors.Is(err, pipeline.ErrChildTrashed) {
			return nil, huma.Error409Conflict("asset is TRASHED: restore it before inheriting metadata")
		}
		if errors.Is(err, pipeline.ErrChildFileNotFound) {
			return nil, huma.Error409Conflict("asset's file is not on disk at its recorded path")
		}
		if errors.Is(err, pipeline.ErrChildFileUnreadable) {
			return nil, huma.Error409Conflict("asset's file cannot be opened at its recorded path")
		}
		var roErr *storage.ErrReadOnlyTier
		if errors.As(err, &roErr) {
			return nil, huma.Error409Conflict("cannot inherit metadata into a read-only location (tier " + roErr.Tier + ")")
		}
		var unkErr *storage.ErrUnknownLocation
		if errors.As(err, &unkErr) {
			return nil, huma.Error422UnprocessableEntity(unkErr.Error())
		}
		if errors.Is(err, pipeline.ErrIneligibleParent) {
			return nil, huma.Error409Conflict("cannot inherit from a Tier-3-resolved or non-ancestry (duplicate/sidecar) parent edge")
		}
		if errors.Is(err, pipeline.ErrNoParent) {
			return nil, huma.Error409Conflict("asset has no resolved parent edge to inherit from")
		}
		var parentErr *pipeline.ErrParentUnavailable
		if errors.As(err, &parentErr) {
			return nil, huma.Error409Conflict("parent asset is " + parentErr.State + ", not a usable identity source")
		}
		if errors.Is(err, probe.ErrToolUnavailable) {
			return nil, huma.Error503ServiceUnavailable("exiftool not available")
		}
		return nil, huma.Error500InternalServerError("inherit metadata", err)
	}

	out.Body.Inherited = tags
	return out, nil
}

var validParentRelationships = pipeline.ValidParentRelationships

func pickWinningParent(edges []sqlcgen.MediaEdge) *sqlcgen.MediaEdge {
	return pipeline.PickWinningParent(edges)
}

func hasResolvedButIneligibleParent(edges []sqlcgen.MediaEdge) bool {
	return pipeline.HasResolvedButIneligibleParent(edges)
}

func loadTagSet(ctx context.Context, q *sqlcgen.Queries, node sqlcgen.MediaNode) (metadata.TagSet, error) {
	return pipeline.LoadTagSet(ctx, q, node)
}

// --- /api/v1/edges ---

type CreateEdgeInput struct {
	Body struct {
		SourceNodeID     int64  `json:"sourceNodeId" doc:"Source node ID (parent)"`
		TargetNodeID     int64  `json:"targetNodeId" doc:"Target node ID (child)"`
		RelationshipType string `json:"relationshipType" doc:"Relationship type"`
	}
}

type CreateEdgeOutput struct {
	Body edgeDTO
}

func (s *Server) handleCreateEdge(ctx context.Context, in *CreateEdgeInput) (*CreateEdgeOutput, error) {
	return s.createManualEdge(ctx, in.Body.SourceNodeID, in.Body.TargetNodeID, in.Body.RelationshipType, reviewSourceHuman)
}

// createManualEdge is POST /api/v1/edges and the MCP create_edge tool.
// source is reviewSourceHuman from REST and reviewSourceAssistant from MCP.
// The Body copy keeps the validation that follows identical for both callers.
func (s *Server) createManualEdge(ctx context.Context, sourceNodeID, targetNodeID int64, relationshipType, reviewSource string) (*CreateEdgeOutput, error) {
	in := &CreateEdgeInput{}
	in.Body.SourceNodeID = sourceNodeID
	in.Body.TargetNodeID = targetNodeID
	in.Body.RelationshipType = relationshipType
	if in.Body.SourceNodeID == in.Body.TargetNodeID {
		return nil, huma.Error422UnprocessableEntity("self-loop edge is forbidden")
	}

	// The full schema-legal set (media_edges.relationship_type's CHECK
	// constraint, graph.IsValidRelationshipType) -- a superset of
	// validParentRelationships below, which narrows to the subset
	// inherit-metadata may treat as identity ancestry.
	if !graph.IsValidRelationshipType(in.Body.RelationshipType) {
		return nil, huma.Error422UnprocessableEntity("invalid relationship type")
	}

	// #199: a manual edge must not use a project file as the CHILD/target of
	// an identity-ancestry relationship (.drp/.fcpxml/.edl/.dam.json/.prproj,
	// whatever internal/projectfile's registry recognizes). That specific
	// shape is the exiftool hazard: it would pass pickWinningParent's filters
	// (its validParentRelationships) and make handleInheritMetadata run
	// exiftool's write in-place against the project archive
	// (s.prober.WriteTags always targets the CHILD's file path -- see below).
	// The refusal is scoped to those identity-ancestry relationship types:
	// PROJECT_SIDECAR *legitimately* targets a project file
	// (ProjectSidecarResolver.Resolve always makes the project file the
	// edge's child, the media node its source/parent), and DUPLICATE_OF is a
	// symmetric relationship a user may reasonably want between two project
	// files. Both are excluded from validParentRelationships, so neither can
	// ever reach pickWinningParent/handleInheritMetadata regardless of which
	// endpoint is a project file.
	//
	// There is deliberately NO source-side (parent) project-file refusal.
	// loadTagSet (below) reads a node's tags entirely from the DB
	// (ListNodeMetadata + promoted columns) -- inherit-metadata never runs
	// exiftool against the PARENT's file at all, only WriteTags against the
	// child's. A DERIVED_FROM/FINAL_EXPORT/PROXY_OF edge with a project file
	// as the parent (e.g. "this export is the FINAL_EXPORT of this .drp
	// project") is therefore hazard-free and legitimate -- refusing it would
	// only block a real ManualLinkModal use case for no safety benefit. An
	// earlier version of this check refused it unconditionally; removed after
	// review traced the actual write path and found no hazard on that side.
	//
	// Also refuses an ARCHIVED endpoint on either side (#115): it passes the
	// existence/FK check but a manual edge to/from it is never traversed by
	// anything, so it's a dead write masquerading as a real link.
	target, err := s.db.Reader.GetMediaNodeByID(ctx, in.Body.TargetNodeID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("target asset not found")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("get target asset", err)
	}
	if target.LifecycleState == "ARCHIVED" {
		return nil, huma.Error404NotFound("target asset not found")
	}
	if _, ok := projectfile.GetParser(target.FilePath); ok && validParentRelationships[in.Body.RelationshipType] {
		return nil, huma.Error422UnprocessableEntity("cannot create an identity-ancestry edge targeting a project file")
	}
	source, err := s.db.Reader.GetMediaNodeByID(ctx, in.Body.SourceNodeID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("source asset not found")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("get source asset", err)
	}
	if source.LifecycleState == "ARCHIVED" {
		return nil, huma.Error404NotFound("source asset not found")
	}

	var createdEdge sqlcgen.MediaEdge
	// prior is the row CreateManualMediaEdge's ON CONFLICT upsert is about to
	// overwrite, if the (source, target, relationship) triple already exists
	// (e.g. a resolver's NEEDS_REVIEW guess the user is now linking by hand).
	// It feeds the audit row's previousState / previousReviewedBy /
	// previousReviewedAt; hadPrior=false means a fresh insert, and the audit
	// row then carries none of those keys.
	var prior sqlcgen.MediaEdge
	var hadPrior bool
	err = s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		wouldCycle, err := q.WouldCreateCycle(ctx, sqlcgen.WouldCreateCycleParams{
			ParentNodeID: in.Body.SourceNodeID,
			ChildNodeID:  in.Body.TargetNodeID,
		})
		if err != nil {
			return err
		}
		if wouldCycle {
			return huma.Error409Conflict("creating this edge would close a cycle")
		}

		existing, err := q.GetMediaEdgeBySourceTargetRel(ctx, sqlcgen.GetMediaEdgeBySourceTargetRelParams{
			SourceNodeID:     in.Body.SourceNodeID,
			TargetNodeID:     in.Body.TargetNodeID,
			RelationshipType: in.Body.RelationshipType,
		})
		switch {
		case err == nil:
			prior, hadPrior = existing, true
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		if hadPrior && reviewSource == reviewSourceAssistant && assistantBlocked(prior) {
			return huma.Error409Conflict("a human review cannot be overwritten by an assistant")
		}

		edge, err := q.CreateManualMediaEdge(ctx, sqlcgen.CreateManualMediaEdgeParams{
			SourceNodeID:     in.Body.SourceNodeID,
			TargetNodeID:     in.Body.TargetNodeID,
			RelationshipType: in.Body.RelationshipType,
			ReviewedBy:       reviewerName(ctx),
			ReviewSource:     reviewSourceValue(reviewSource),
		})
		if err != nil {
			return err
		}
		createdEdge = edge
		// A manual edge is CONFIRMED at insert time (CreateManualMediaEdge) --
		// the same review_state write confirm/reject makes, so it needs the
		// same graph_status recompute or the target node stays UNLINKED
		// despite now having a confirmed parent.
		return recomputeGraphStatus(ctx, q, in.Body.TargetNodeID)
	})
	if err != nil {
		var humaErr huma.StatusError
		if errors.As(err, &humaErr) {
			return nil, humaErr
		}
		return nil, huma.Error500InternalServerError("create manual edge", err)
	}

	// #585: a manual edge is born CONFIRMED, so it is recorded as the same
	// edge.review_confirmed decision a confirm writes, marked
	// source=manual. The common keys describe the edge as created (its
	// resolver is "manual"); reviewState comes from the RETURNING row, i.e.
	// the database. previousState, previousReviewedBy and
	// previousReviewedAt describe the row the upsert replaced when the
	// triple already existed (the reviewer keys formatted exactly as reset
	// formats them, via addPreviousReview), so overwriting a prior human
	// decision keeps who made it and when. All three are omitted for a
	// fresh insert: there was no prior row, so there is no previous state
	// to report (an empty string would read as a state).
	details := edgeAuditDetails(createdEdge)
	if hadPrior {
		details["previousState"] = prior.ReviewState
		addPreviousReview(details, prior)
		if prior.ReviewSource.Valid {
			details["previousReviewSource"] = prior.ReviewSource.String
		}
	}
	details["reviewState"] = createdEdge.ReviewState
	if createdEdge.ReviewSource.Valid {
		details["reviewSource"] = createdEdge.ReviewSource.String
	}
	details["source"] = "manual"
	s.writeEdgeAudit(ctx, auditPkg.EventEdgeReviewConfirmed, createdEdge.ID, details)
	if createdEdge.Tier != 3 && pipeline.ValidParentRelationships[createdEdge.RelationshipType] {
		s.autoInherit(ctx, in.Body.TargetNodeID)
	}
	// A manual DERIVED_FROM edge can be a panorama's anchor; see confirmEdge.
	s.resolvePanoramaAfterEdgeConfirm(ctx, createdEdge, in.Body.TargetNodeID)
	if s.hub != nil {
		s.hub.Broadcast()
	}

	out := &CreateEdgeOutput{}
	out.Body = edgeDTO{
		ID:               createdEdge.ID,
		SourceNodeID:     createdEdge.SourceNodeID,
		TargetNodeID:     createdEdge.TargetNodeID,
		RelationshipType: createdEdge.RelationshipType,
		Confidence:       createdEdge.Confidence,
		ReviewState:      createdEdge.ReviewState,
		Resolver:         createdEdge.Resolver,
		ReviewSource:     reviewSourceString(createdEdge.ReviewSource),
	}
	return out, nil
}

// --- /api/v1/edges/audit ---

type AuditQueueInput struct {
	// Limit caps the page size. 50 by default matches the UI's
	// PAGE_SIZE constant in web/src/pages/auditQueue/constants.ts.
	Limit int64 `query:"limit" default:"50" minimum:"1" maximum:"500"`
	// BeforeID is a keyset cursor: when non-zero, only rows ordered
	// strictly after this edge are returned. The query reads that edge's
	// sort key, so the keyset is (capture gap, id) for sort=delta and
	// (confidence, id) otherwise.
	// 0 means "first page". The select-all walk follows this cursor
	// because offset drifts when confirm/reject mutates the queue while
	// the user is on page N; Offset below is for jumping to a page.
	BeforeID int64 `query:"beforeId" default:"0" minimum:"0"`
	// Offset skips that many rows of the same order, for jumping to a page
	// number. It is used only when BeforeID is 0; sending both is a 422.
	Offset int64 `query:"offset" default:"0" minimum:"0"`
	// Server-side filters, applied to both the page and Total (so Total
	// is the size of the filtered queue, and the SPA's batch actions and
	// keyset paging see the same set). Zero values mean "no filter".
	Tier             int64   `query:"tier" default:"0" minimum:"0" maximum:"3"`
	Resolver         string  `query:"resolver" maxLength:"128"`
	RelationshipType string  `query:"relationshipType"`
	MinConfidence    float64 `query:"minConfidence" default:"0" minimum:"0" maximum:"1"`
	// ReviewSource, when "assistant", lists assistant-reviewed edges
	// instead of the NEEDS_REVIEW queue. Those edges are CONFIRMED or
	// REJECTED, so they are not in the queue. Empty keeps the queue.
	ReviewSource string `query:"reviewSource"`
	// Sort orders the queue: "confidence" (default) is confidence DESC;
	// "delta" is the capture-time gap between the two assets, smallest
	// first, edges with an undated end last. BeforeID pages either order.
	Sort string `query:"sort" default:"confidence" enum:"confidence,delta"`
}

type auditNodeDTO struct {
	ID             int64  `json:"id"`
	NodeUUID       string `json:"nodeUuid"`
	FileName       string `json:"fileName"`
	FilePath       string `json:"filePath"`
	CapturedAtUnix *int64 `json:"capturedAtUnix,omitempty"`
	// CaptureUtcOffsetMin is the UTC offset at the place of capture, in
	// minutes east; absent when unknown.
	CaptureUtcOffsetMin *int64  `json:"captureUtcOffsetMin,omitempty"`
	CameraModel         *string `json:"cameraModel,omitempty"`
	Phash               *int64  `json:"phash,omitempty"`
	ThumbState          string  `json:"thumbState"`
	// ThumbUpdatedAt moves when the thumbnail is regenerated; the client
	// folds it into the thumbnail URL as a cache-buster.
	ThumbUpdatedAt int64 `json:"thumbUpdatedAt,omitempty"`
}

type auditEntryDTO struct {
	ID                  int64        `json:"id"`
	SourceNodeID        int64        `json:"sourceNodeId"`
	TargetNodeID        int64        `json:"targetNodeId"`
	RelationshipType    string       `json:"relationshipType"`
	Confidence          float64      `json:"confidence"`
	Tier                int64        `json:"tier"`
	Resolver            string       `json:"resolver"`
	EvidenceJSON        string       `json:"evidenceJson"`
	ParentAlive         bool         `json:"parentAlive"`
	ParentMissing       bool         `json:"parentMissing"`
	ReviewSource        string       `json:"reviewSource,omitempty"`
	SourceNode          auditNodeDTO `json:"sourceNode"`
	TargetNode          auditNodeDTO `json:"targetNode"`
	CaptureDeltaSeconds *int64       `json:"captureDeltaSeconds,omitempty"`
	PhashDistance       *int         `json:"phashDistance,omitempty"`
}

type AuditQueueOutput struct {
	Body struct {
		Entries []auditEntryDTO `json:"entries"`
		Total   int64           `json:"total"`
		// Resolvers lists every resolver with a NEEDS_REVIEW edge, for
		// the filter dropdown -- independent of the current filter/page.
		Resolvers []string `json:"resolvers"`
	}
}

func (s *Server) handleAuditQueue(ctx context.Context, in *AuditQueueInput) (*AuditQueueOutput, error) {
	// Total via COUNT(*) OVER(): one query per page turn, total consistent
	// with the rows returned. beforeId stays the keyset cursor for the
	// select-all walk (offset drifts across mutations); offset is
	// supported again for jumping to a page, only with beforeId=0.
	params := sqlcgen.ListAuditQueueDetailedParams{
		Limit:    in.Limit,
		BeforeID: in.BeforeID,
		Offset:   in.Offset,
		Sort:     in.Sort,
	}
	if in.Offset > 0 && in.BeforeID != 0 {
		return nil, huma.Error422UnprocessableEntity("offset and beforeId cannot be combined")
	}
	if in.Tier > 0 {
		params.Tier = sql.NullInt64{Int64: in.Tier, Valid: true}
	}
	if r := strings.TrimSpace(in.Resolver); r != "" {
		params.Resolver = sql.NullString{String: r, Valid: true}
	}
	if in.RelationshipType != "" {
		// A relationshipType outside media_edges' CHECK set is a 422
		// rather than an empty page.
		if !graph.IsValidRelationshipType(in.RelationshipType) {
			return nil, huma.Error422UnprocessableEntity("unknown relationshipType " + strconv.Quote(in.RelationshipType))
		}
		params.RelationshipType = sql.NullString{String: in.RelationshipType, Valid: true}
	}
	if in.MinConfidence > 0 {
		params.MinConfidence = sql.NullFloat64{Float64: in.MinConfidence, Valid: true}
	}
	switch in.ReviewSource {
	case "":
	case reviewSourceAssistant:
		params.ReviewSource = sql.NullString{String: reviewSourceAssistant, Valid: true}
	default:
		return nil, huma.Error422UnprocessableEntity("unknown reviewSource " + strconv.Quote(in.ReviewSource))
	}
	rows, err := s.db.Reader.ListAuditQueueDetailed(ctx, params)
	if err != nil {
		return nil, huma.Error500InternalServerError("list audit queue", err)
	}
	// A page past the end has no row to carry the total; read it from the
	// first row so the client can clamp to the last page.
	var pastEndTotal int64
	if len(rows) == 0 && in.Offset > 0 {
		first := params
		first.Limit, first.Offset = 1, 0
		head, err := s.db.Reader.ListAuditQueueDetailed(ctx, first)
		if err != nil {
			return nil, huma.Error500InternalServerError("list audit queue", err)
		}
		if len(head) > 0 {
			pastEndTotal = head[0].Total
		}
	}
	resolvers, err := s.db.Reader.ListAuditQueueResolvers(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("list audit queue resolvers", err)
	}
	out := &AuditQueueOutput{}
	out.Body.Resolvers = resolvers
	out.Body.Total = pastEndTotal
	out.Body.Entries = make([]auditEntryDTO, len(rows))
	for i, r := range rows {
		if i == 0 {
			// Every row carries the same total (COUNT(*) OVER() is
			// computed over the full filter set, not the page).
			out.Body.Total = r.Total
		}
		sn := auditNodeDTO{
			ID:             r.SourceNodeID,
			NodeUUID:       r.SourceNodeUuid,
			FileName:       r.SourceFileName,
			FilePath:       r.SourceFilePath,
			ThumbState:     r.SourceThumbState,
			ThumbUpdatedAt: thumbStamp(r.SourceThumbVersion, r.SourceUpdatedAt),
		}
		if r.SourceCapturedAtUnix.Valid {
			sn.CapturedAtUnix = &r.SourceCapturedAtUnix.Int64
		}
		if r.SourceCaptureUtcOffsetMin.Valid {
			sn.CaptureUtcOffsetMin = &r.SourceCaptureUtcOffsetMin.Int64
		}
		if r.SourceCameraModel.Valid {
			sn.CameraModel = &r.SourceCameraModel.String
		}
		if r.SourcePhash.Valid {
			sn.Phash = &r.SourcePhash.Int64
		}

		tn := auditNodeDTO{
			ID:             r.TargetNodeID,
			NodeUUID:       r.TargetNodeUuid,
			FileName:       r.TargetFileName,
			FilePath:       r.TargetFilePath,
			ThumbState:     r.TargetThumbState,
			ThumbUpdatedAt: thumbStamp(r.TargetThumbVersion, r.TargetUpdatedAt),
		}
		if r.TargetCapturedAtUnix.Valid {
			tn.CapturedAtUnix = &r.TargetCapturedAtUnix.Int64
		}
		if r.TargetCaptureUtcOffsetMin.Valid {
			tn.CaptureUtcOffsetMin = &r.TargetCaptureUtcOffsetMin.Int64
		}
		if r.TargetCameraModel.Valid {
			tn.CameraModel = &r.TargetCameraModel.String
		}
		if r.TargetPhash.Valid {
			tn.Phash = &r.TargetPhash.Int64
		}

		var captureDelta *int64
		if r.SourceCapturedAtUnix.Valid && r.TargetCapturedAtUnix.Valid {
			d := r.SourceCapturedAtUnix.Int64 - r.TargetCapturedAtUnix.Int64
			if d < 0 {
				d = -d
			}
			captureDelta = &d
		}

		var phashDist *int
		if r.SourcePhash.Valid && r.TargetPhash.Valid {
			dist := hashing.HammingDistance(r.SourcePhash.Int64, r.TargetPhash.Int64)
			phashDist = &dist
		}

		out.Body.Entries[i] = auditEntryDTO{
			ID:                  r.ID,
			SourceNodeID:        r.SourceNodeID,
			TargetNodeID:        r.TargetNodeID,
			RelationshipType:    r.RelationshipType,
			Confidence:          r.Confidence,
			Tier:                r.Tier,
			Resolver:            r.Resolver,
			EvidenceJSON:        r.EvidenceJson,
			ParentAlive:         r.ParentAlive,
			ParentMissing:       r.ParentMissing,
			ReviewSource:        reviewSourceString(r.ReviewSource),
			SourceNode:          sn,
			TargetNode:          tn,
			CaptureDeltaSeconds: captureDelta,
			PhashDistance:       phashDist,
		}
	}
	return out, nil
}

// --- /api/v1/edges/{id}/confirm and /reject ---

type EdgeReviewInput struct {
	ID int64 `path:"id"`
}

type EdgeReviewOutput struct {
	Body struct {
		OK bool `json:"ok"`
	}
}

const (
	reviewSourceHuman     = "human"
	reviewSourceAssistant = "assistant"
)

func reviewSourceValue(source string) sql.NullString {
	if source == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: source, Valid: true}
}

// assistantBlocked reports a decision an assistant must not undo: an
// explicit human review_source, or a CONFIRMED/REJECTED row with no
// source. The latter is a review written before review_source existed.
// Resolver states (NEEDS_REVIEW, AUTO_ACCEPTED) and assistant decisions
// are not blocked.
func assistantBlocked(edge sqlcgen.MediaEdge) bool {
	if edge.ReviewSource.Valid && edge.ReviewSource.String == reviewSourceHuman {
		return true
	}
	if !edge.ReviewSource.Valid && (edge.ReviewState == "CONFIRMED" || edge.ReviewState == "REJECTED") {
		return true
	}
	return false
}

func reviewSourceString(v sql.NullString) string {
	if !v.Valid {
		return ""
	}
	return v.String
}

func reviewerName(ctx context.Context) sql.NullString {
	p, ok := auth.From(ctx)
	if !ok || p.Name == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: p.Name, Valid: true}
}

// resolveActorUserID resolves the request Principal to a stable
// users.id for attribution (scan_jobs.started_by_user_id,
// media_nodes.uploaded_by_user_id, device_pairings.user_id). Returns 0
// when the request has no usable Principal (an anonymous or unauth'd
// call) -- the caller is expected to leave the column NULL in that case.
// Returns the system user id when attribution is wired but the request
// is a KindMachine / background-attribution edge case the auth layer
// doesn't otherwise expose.
//
// attribution may be nil in tests; the result is 0 in that case (the
// routes that depend on attribution 503 before reaching this helper).
func resolveActorUserID(ctx context.Context, attribution *attributionusers.Service, log *slog.Logger) int64 {
	if attribution == nil {
		return 0
	}
	p, ok := auth.From(ctx)
	if !ok {
		return 0
	}
	if p.Kind != auth.KindUser || !p.Authenticated || p.ExternalUID == "" {
		return 0
	}
	a, err := attribution.ResolveOrCreate(ctx, p)
	if err != nil {
		if log != nil {
			log.Warn("attribution: ResolveOrCreate failed, leaving started_by_user_id NULL", "err", err)
		}
		return 0
	}
	return a.ID
}

// recomputeGraphStatus delegates to graph.RecomputeStatusFromPersistedEdges,
// which now also backs internal/agent's applyEdgeAttached -- see that
// function's doc comment for why this is a distinct computation from
// Engine.ResolveAndCommit's inline status update, and not something to
// "unify" with it.
func recomputeGraphStatus(ctx context.Context, q *sqlcgen.Queries, nodeID int64) error {
	return graph.RecomputeStatusFromPersistedEdges(ctx, q, nodeID)
}

// edgeAuditDetails is the details payload every edge review audit row
// shares (edge.review_confirmed, edge.review_rejected, edge.review_reset,
// and manual creation's edge.review_confirmed): the edge's identity, read
// from edge. It carries no previousState: that is the state a write
// replaced, so each caller adds it from the row as it was before its
// write -- confirm, reject and reset from the pre-write row they read,
// manual creation only when its upsert replaced an existing row (a fresh
// insert has no previous state). Callers add their event-specific keys on
// top.
func edgeAuditDetails(edge sqlcgen.MediaEdge) map[string]any {
	return map[string]any{
		"edgeId":           edge.ID,
		"sourceNodeId":     edge.SourceNodeID,
		"targetNodeId":     edge.TargetNodeID,
		"relationshipType": edge.RelationshipType,
		"resolver":         edge.Resolver,
	}
}

// addPreviousReview adds who last reviewed before (previousReviewedBy) and
// when (previousReviewedAt, unix seconds as stored) to an edge audit
// details payload, each only when the row has it. before is the row as it
// was before the caller's write.
func addPreviousReview(details map[string]any, before sqlcgen.MediaEdge) {
	if before.ReviewedBy.Valid {
		details["previousReviewedBy"] = before.ReviewedBy.String
	}
	if before.ReviewedAt.Valid {
		details["previousReviewedAt"] = before.ReviewedAt.Int64
	}
}

// writeEdgeAudit records a human edge review decision (confirm, reject,
// reset, manual create) in actor_audit against resource ("edge", id) and
// the request's principal. It runs after the decision's transaction has
// committed and is best-effort: a failed audit write is logged, never
// surfaced, so the decision itself is not undone by it.
func (s *Server) writeEdgeAudit(ctx context.Context, event string, edgeID int64, details map[string]any) {
	if s.audit == nil {
		return
	}
	if err := s.audit.WriteActorAudit(ctx, principalFromCtx(ctx), event, "edge", strconv.FormatInt(edgeID, 10), details); err != nil {
		s.log.Warn("failed to write actor audit for edge review", "event", event, "error", err)
	}
}

func (s *Server) handleConfirmEdge(ctx context.Context, in *EdgeReviewInput) (*EdgeReviewOutput, error) {
	if err := s.confirmEdge(ctx, in.ID, reviewSourceHuman); err != nil {
		return nil, err
	}
	out := &EdgeReviewOutput{}
	out.Body.OK = true
	return out, nil
}

// confirmEdge is POST /api/v1/edges/{id}/confirm and the MCP confirm_edge
// tool. source is reviewSourceHuman from REST and reviewSourceAssistant
// from MCP. The audit row uses the request principal, so an MCP confirm
// records the PAT.
func (s *Server) confirmEdge(ctx context.Context, id int64, source string) error {
	var targetNodeID int64
	var confirmedEdge, afterEdge sqlcgen.MediaEdge
	err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		edge, err := q.GetMediaEdge(ctx, id)
		if err != nil {
			return err
		}
		if source == reviewSourceAssistant && assistantBlocked(edge) {
			return huma.Error409Conflict("a human review cannot be overwritten by an assistant")
		}
		if edge.ReviewState == "NEEDS_REVIEW" && edge.Tier == 3 && edge.Resolver == (graph.HeuristicSpatialTemporalResolver{}).Name() {
			aligned, err := q.CaptureTimesStillAligned(ctx, sqlcgen.CaptureTimesStillAlignedParams{
				ParentID: edge.SourceNodeID, ChildID: edge.TargetNodeID,
			})
			if err != nil {
				return err
			}
			if edge.IsActive == 0 || !aligned {
				return huma.Error409Conflict("capture times changed since this edge was proposed")
			}
		}
		targetNodeID, err = q.ConfirmMediaEdge(ctx, sqlcgen.ConfirmMediaEdgeParams{
			ID: id, ReviewedBy: reviewerName(ctx), ReviewSource: reviewSourceValue(source),
		})
		if err != nil {
			return err
		}
		confirmedEdge = edge
		// Read back so the audit row's reviewState is what the database
		// now holds, not a literal this handler assumes it wrote.
		if afterEdge, err = q.GetMediaEdge(ctx, id); err != nil {
			return err
		}
		return recomputeGraphStatus(ctx, q, targetNodeID)
	})
	if err != nil {
		var humaErr huma.StatusError
		if errors.As(err, &humaErr) {
			return humaErr
		}
		if errors.Is(err, sql.ErrNoRows) {
			return huma.Error404NotFound("edge not found")
		}
		return huma.Error500InternalServerError("confirm edge", err)
	}
	details := edgeAuditDetails(confirmedEdge)
	details["previousState"] = confirmedEdge.ReviewState
	addPreviousReview(details, confirmedEdge)
	if confirmedEdge.ReviewSource.Valid {
		details["previousReviewSource"] = confirmedEdge.ReviewSource.String
	}
	details["reviewState"] = afterEdge.ReviewState
	if afterEdge.ReviewSource.Valid {
		details["reviewSource"] = afterEdge.ReviewSource.String
	}
	s.writeEdgeAudit(ctx, auditPkg.EventEdgeReviewConfirmed, confirmedEdge.ID, details)
	if confirmedEdge.Tier != 3 && pipeline.ValidParentRelationships[confirmedEdge.RelationshipType] {
		s.autoInherit(ctx, targetNodeID)
	}
	// A confirmed DERIVED_FROM edge can be the anchor graph.PanoramaFramesResolver
	// walks from, so a stitched panorama is resolved again here (after the
	// commit, on the request path, never inside the writer transaction) to
	// propose its other source frames without waiting for a rescan.
	s.resolvePanoramaAfterEdgeConfirm(ctx, afterEdge, targetNodeID)
	if s.hub != nil {
		s.hub.Broadcast()
	}
	return nil
}

// resolvePanoramaAfterEdgeConfirm re-runs lineage resolution for the child of
// a just-confirmed DERIVED_FROM edge when that child is a stitched panorama.
// Failures are logged, not returned: the confirmation itself has committed.
func (s *Server) resolvePanoramaAfterEdgeConfirm(ctx context.Context, edge sqlcgen.MediaEdge, childID int64) {
	if s.engine == nil || edge.RelationshipType != "DERIVED_FROM" || edge.ReviewState != "CONFIRMED" {
		return
	}
	row, err := s.db.Reader.GetMediaNodeByID(ctx, childID)
	if err != nil || !graph.IsPanoramaName(row.FileName, row.FileExt) {
		return
	}
	if row.LifecycleState == "ARCHIVED" || row.LifecycleState == "TRASHED" {
		return
	}
	if _, _, err := s.engine.ResolveAndCommit(ctx, graph.ToNode(row)); err != nil {
		s.log.Warn("resolve panorama frames after edge confirm", "nodeID", childID, "err", err)
	}
}

func (s *Server) handleRejectEdge(ctx context.Context, in *EdgeReviewInput) (*EdgeReviewOutput, error) {
	if err := s.rejectEdge(ctx, in.ID, reviewSourceHuman); err != nil {
		return nil, err
	}
	out := &EdgeReviewOutput{}
	out.Body.OK = true
	return out, nil
}

// rejectEdge is POST /api/v1/edges/{id}/reject and the MCP reject_edge tool.
func (s *Server) rejectEdge(ctx context.Context, id int64, source string) error {
	var rejectedEdge, afterEdge sqlcgen.MediaEdge
	err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		edge, err := q.GetMediaEdge(ctx, id)
		if err != nil {
			return err
		}
		if source == reviewSourceAssistant && assistantBlocked(edge) {
			return huma.Error409Conflict("a human review cannot be overwritten by an assistant")
		}
		targetNodeID, err := q.RejectMediaEdge(ctx, sqlcgen.RejectMediaEdgeParams{
			ID: id, ReviewedBy: reviewerName(ctx), ReviewSource: reviewSourceValue(source),
		})
		if err != nil {
			return err
		}
		rejectedEdge = edge
		// See confirmEdge: reviewState is read back, not assumed.
		if afterEdge, err = q.GetMediaEdge(ctx, id); err != nil {
			return err
		}
		return recomputeGraphStatus(ctx, q, targetNodeID)
	})
	if err != nil {
		var humaErr huma.StatusError
		if errors.As(err, &humaErr) {
			return humaErr
		}
		if errors.Is(err, sql.ErrNoRows) {
			return huma.Error404NotFound("edge not found")
		}
		return huma.Error500InternalServerError("reject edge", err)
	}
	details := edgeAuditDetails(rejectedEdge)
	details["previousState"] = rejectedEdge.ReviewState
	addPreviousReview(details, rejectedEdge)
	if rejectedEdge.ReviewSource.Valid {
		details["previousReviewSource"] = rejectedEdge.ReviewSource.String
	}
	details["reviewState"] = afterEdge.ReviewState
	if afterEdge.ReviewSource.Valid {
		details["reviewSource"] = afterEdge.ReviewSource.String
	}
	s.writeEdgeAudit(ctx, auditPkg.EventEdgeReviewRejected, rejectedEdge.ID, details)
	if s.hub != nil {
		s.hub.Broadcast()
	}
	return nil
}

// --- /api/v1/edges/{id}/reset-review ---

type EdgeResetReviewOutput struct {
	Body struct {
		OK bool `json:"ok"`
		// PreviousState is the human decision that was undone
		// (CONFIRMED or REJECTED); the edge is NEEDS_REVIEW again.
		PreviousState string `json:"previousState"`
	}
}

// handleResetEdgeReview undoes a review decision: a CONFIRMED or REJECTED
// edge goes back to NEEDS_REVIEW (and so back into the audit queue) and
// review_source is cleared with reviewed_at and reviewed_by. The REST
// route is human-only (invariant 6): an admin signed in through the
// web UI. That is a local session or a forward-auth identity (empty
// auth provider). A personal access token and an OAuth access token
// are not that person, even if the principal is an admin. The MCP
// reset_edge_review tool calls resetEdgeReview directly and
// is gated by mcp:review instead of this REST check. It still cannot reset
// a human decision: review_source human, or a CONFIRMED/REJECTED row with
// no source (written before the column existed). Resetting an assistant
// decision is allowed. An assistant reset-then-confirm is not a way around
// the overwrite guard.
// AUTO_ACCEPTED and NEEDS_REVIEW are resolver states, not a decision to
// undo, and that is a 409. The reset is written to actor_audit with the
// decision it undid.
//
// Metadata a confirm already wrote into the child's file (autoInherit)
// stays there; the reset does not rewrite files.
func (s *Server) handleResetEdgeReview(ctx context.Context, in *EdgeReviewInput) (*EdgeResetReviewOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	if p, ok := auth.From(ctx); !ok || !humanWebSession(p) {
		return nil, huma.Error403Forbidden("only a person signed in to the web UI can reset a review decision")
	}
	return s.resetEdgeReview(ctx, in.ID, reviewSourceHuman)
}

// humanWebSession is the REST reset allowlist: a local session, or a
// forward-auth user whose auth provider was left empty. PAT and OAuth
// are machine credentials even when they belong to an admin.
func humanWebSession(p auth.Principal) bool {
	if p.Kind != auth.KindUser || !p.Authenticated {
		return false
	}
	return p.AuthProvider == "" || p.AuthProvider == auth.AuthProviderLocal
}

func (s *Server) resetEdgeReview(ctx context.Context, id int64, source string) (*EdgeResetReviewOutput, error) {
	errNotHumanReviewed := errors.New("edge is not human-reviewed")
	var before sqlcgen.MediaEdge
	err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		edge, err := q.GetMediaEdge(ctx, id)
		if err != nil {
			return err
		}
		before = edge
		if source == reviewSourceAssistant && assistantBlocked(edge) {
			return huma.Error409Conflict("a human review cannot be reset by an assistant")
		}
		targetNodeID, err := q.ResetMediaEdgeReview(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			// The edge exists (GetMediaEdge found it), so the state
			// guard is what matched nothing.
			return errNotHumanReviewed
		}
		if err != nil {
			return err
		}
		return recomputeGraphStatus(ctx, q, targetNodeID)
	})
	if err != nil {
		var humaErr huma.StatusError
		if errors.As(err, &humaErr) {
			return nil, humaErr
		}
		switch {
		case errors.Is(err, errNotHumanReviewed):
			return nil, huma.Error409Conflict(fmt.Sprintf("edge %d is %s; only a CONFIRMED or REJECTED review can be reset", id, before.ReviewState))
		case errors.Is(err, sql.ErrNoRows):
			return nil, huma.Error404NotFound("edge not found")
		default:
			return nil, huma.Error500InternalServerError("reset edge review", err)
		}
	}

	details := edgeAuditDetails(before)
	details["previousState"] = before.ReviewState
	addPreviousReview(details, before)
	if before.ReviewSource.Valid {
		details["previousReviewSource"] = before.ReviewSource.String
	}
	s.writeEdgeAudit(ctx, auditPkg.EventEdgeReviewReset, before.ID, details)
	if s.hub != nil {
		s.hub.Broadcast()
	}

	out := &EdgeResetReviewOutput{}
	out.Body.OK = true
	out.Body.PreviousState = before.ReviewState
	return out, nil
}

// --- /api/v1/scan ---

type StartScanInput struct {
	Body struct {
		StorageLocationID int64 `json:"storageLocationId"`
		// Differential, if true, uses the touch-only fast path (#60's
		// sweepUnchanged/touchBatcher, the same one the background
		// SweeperSupervisor already uses for other tiers) instead of a full
		// walk that re-hashes every file: a file whose (mtime, size) still
		// match its stored node is never opened or hashed, only touched. #226
		// permits this specifically against TIER3_MASTER_ARCHIVE locations --
		// SweeperSupervisor's own always-on background sweep deliberately
		// never schedules Tier 3 (cmd/branchdam's sweptFromConfig, unchanged
		// by #226), so this is the only way to get a differential pass there
		// short of a full re-hash. Omitted or false is a full, non-
		// differential scan -- today's only behavior, unaffected by this
		// field's addition. `omitempty` (matching PruneInput.Execute's own
		// pattern below) is what keeps this optional in Huma's generated
		// schema: Huma v2's own struct-to-schema walk (schema.go) marks every
		// field required by default and only flips a field to optional when
		// its json tag contains "omitempty" (or "omitzero", or an explicit
		// `required:"false"` tag) -- so an existing `{"storageLocationId": N}`
		// caller with no `differential` key still compiles/validates
		// unchanged. TestStartScanDifferentialOmittedDefaultsToFullScan
		// pins this.
		Differential bool `json:"differential,omitempty"`
	}
}

type StartScanOutput struct {
	Body struct {
		JobID int64 `json:"jobId"`
	}
}

func (s *Server) handleStartScan(ctx context.Context, in *StartScanInput) (*StartScanOutput, error) {
	row, err := s.db.Reader.GetStorageLocationByID(ctx, in.Body.StorageLocationID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("storage location not found")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("get storage location", err)
	}

	location := storage.Location{
		ID: row.ID, Name: row.Name, RootPath: row.RootPath, Tier: row.Tier, ReadOnly: row.ReadOnly != 0,
	}

	if in.Body.Differential && location.Tier != "TIER3_MASTER_ARCHIVE" {
		// #226: differential is a Tier-3 capability specifically -- every
		// other tier already gets a differential pass for free via the
		// always-on SweeperSupervisor (opt-in per location via config's
		// `sweep: true`), so a manual differential trigger for those tiers
		// would just be a second, redundant path to the same behavior. Tier 3
		// is excluded from that supervisor by design (sweptFromConfig), which
		// is exactly the gap this field closes -- and it closes it only
		// there.
		return nil, huma.Error422UnprocessableEntity("differential scan is only permitted against a TIER3_MASTER_ARCHIVE location (tier " + location.Tier + ")")
	}

	fullHashPolicy := hashbackfill.DefaultPolicy
	disablePHash := false
	if cfg := s.cfg(); cfg != nil {
		fullHashPolicy = cfg.Workers.FullHashPolicy
		disablePHash = !cfg.Workers.PerceptualHash
	}

	deps := pipeline.ScanDeps{
		DB: s.db, Guard: s.guard, Prober: s.prober, Pool: s.pool, ProbePool: s.probePool,
		Dedup: s.dedup, ReadLimiter: s.readLimiter, Engine: s.engine,
		FullHashPolicy: fullHashPolicy, DisablePerceptualHash: disablePHash, Log: s.log,
		AutoInheritFn: func() bool {
			if cfg := s.cfg(); cfg != nil {
				return cfg.Metadata.AutoInherit
			}
			return true
		},
		CaptureZones: s.captureZones,
		CameraNames:  s.cameraNames,
		Tracker:      s.tracker, Shutdown: s.shutdown,
		Nudge: func() {
			if s.hub != nil {
				s.hub.Broadcast()
			}
		},
		StartedByUserID: resolveActorUserID(ctx, s.attribution, s.log),
	}

	var jobID int64
	if in.Body.Differential {
		jobID, err = pipeline.RunSweep(ctx, deps, location)
	} else {
		jobID, err = pipeline.RunScan(ctx, deps, location)
	}
	if errors.Is(err, pipeline.ErrScanAlreadyRunning) {
		return nil, huma.Error409Conflict("a scan is already running for this storage location")
	}
	if errors.Is(err, pipeline.ErrRepathInProgress) {
		return nil, huma.Error409Conflict(err.Error())
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("start scan", err)
	}

	if s.hub != nil {
		s.hub.Broadcast()
	}

	if s.audit != nil {
		details := map[string]any{
			"jobId":             jobID,
			"storageLocationId": in.Body.StorageLocationID,
			"differential":      in.Body.Differential,
		}
		if err := s.audit.WriteActorAudit(ctx, principalFromCtx(ctx), auditPkg.EventScanStarted, "scan_job", strconv.FormatInt(jobID, 10), details); err != nil {
			s.log.Warn("audit: scan.started write failed", "err", err)
		}
	}

	out := &StartScanOutput{}
	out.Body.JobID = jobID
	return out, nil
}

// --- /api/v1/progress ---

type ProgressInput struct {
	Limit int64 `query:"limit" default:"10" minimum:"1" maximum:"100"`
}

type scanJobDTO struct {
	ID             int64  `json:"id"`
	Kind           string `json:"kind"`
	State          string `json:"state"`
	FilesSeen      int64  `json:"filesSeen"`
	FilesHashed    int64  `json:"filesHashed"`
	FilesDuplicate int64  `json:"filesDuplicate"`
	FilesFailed    int64  `json:"filesFailed"`
	EdgesCreated   int64  `json:"edgesCreated"`
	LastError      string `json:"lastError,omitempty"`
	// StorageLocationID is the location the job scanned (the column is
	// nullable, so it is omitted for a row without one).
	StorageLocationID *int64 `json:"storageLocationId,omitempty"`
	// StartedAt / UpdatedAt / FinishedAt are unix seconds. FinishedAt is
	// absent while the job is still running.
	StartedAt  int64  `json:"startedAt"`
	UpdatedAt  int64  `json:"updatedAt"`
	FinishedAt *int64 `json:"finishedAt,omitempty"`
}

// scanJobToDTO is the one scan_jobs row -> DTO mapping, shared by
// /api/v1/progress and /api/v1/jobs.
func scanJobToDTO(r sqlcgen.ScanJob) scanJobDTO {
	dto := scanJobDTO{
		ID: r.ID, Kind: r.Kind, State: r.State,
		FilesSeen: r.FilesSeen, FilesHashed: r.FilesHashed, FilesFailed: r.FilesFailed,
		EdgesCreated: r.EdgesCreated, FilesDuplicate: r.FilesDuplicate,
		StartedAt: r.StartedAt,
		UpdatedAt: r.UpdatedAt,
	}
	if r.LastError.Valid {
		dto.LastError = r.LastError.String
	}
	if r.StorageLocationID.Valid {
		v := r.StorageLocationID.Int64
		dto.StorageLocationID = &v
	}
	if r.FinishedAt.Valid {
		v := r.FinishedAt.Int64
		dto.FinishedAt = &v
	}
	return dto
}

type ProgressOutput struct {
	Body struct {
		Jobs []scanJobDTO `json:"jobs"`
		// Queues is the ingest pool depth per stage at response time -- see
		// ingestQueuesDTO. Omitted when no ingest pool is wired.
		Queues *ingestQueuesDTO `json:"queues,omitempty"`
	}
}

// queueStageDepthDTO is one ingest stage's worker-pool depth: how many jobs
// are buffered in its queue, how many are running or queued, the queue's
// capacity, and how many workers it has. "inFlight" is submitted-and-not-
// finished, so it includes jobs still waiting in the queue.
type queueStageDepthDTO struct {
	Queued   int `json:"queued"`
	InFlight int `json:"inFlight"`
	Capacity int `json:"capacity"`
	Workers  int `json:"workers"`
}

// ingestQueuesDTO reports both ingest stages side by side: the hash pool
// (file I/O) and the probe pool (exiftool/ffprobe/perceptual hashes) a
// hashed file is handed to over the bounded handoff queue. It is the one
// per-stage wire shape: /api/v1/progress and /api/v1/jobs return it as
// "queues", and storage-health embeds it, so a per-stage metric is added
// once and cannot drift between the two endpoints.
type ingestQueuesDTO struct {
	Hash  queueStageDepthDTO `json:"hash"`
	Probe queueStageDepthDTO `json:"probe"`
}

func queueDepthOf(p *workers.Pool[string]) queueStageDepthDTO {
	if p == nil {
		return queueStageDepthDTO{}
	}
	return queueStageDepthDTO{
		Queued:   p.QueueDepth(),
		InFlight: p.InFlight(),
		Capacity: p.QueueCapacity(),
		Workers:  p.WorkerCount(),
	}
}

func queueDepths(hash, probe *workers.Pool[string]) ingestQueuesDTO {
	return ingestQueuesDTO{Hash: queueDepthOf(hash), Probe: queueDepthOf(probe)}
}

// ingestQueues snapshots both ingest pools. Nil only when this server has no
// ingest pool at all (tests that never scan); the probe stage then reports
// zeros, matching a scan that runs probes inline because ProbePool is nil.
func (s *Server) ingestQueues() *ingestQueuesDTO {
	if s.pool == nil {
		return nil
	}
	q := queueDepths(s.pool, s.probePool)
	return &q
}

func (s *Server) handleProgress(ctx context.Context, in *ProgressInput) (*ProgressOutput, error) {
	rows, err := s.db.Reader.ListRecentScanJobs(ctx, in.Limit)
	if err != nil {
		return nil, huma.Error500InternalServerError("list scan jobs", err)
	}
	out := &ProgressOutput{}
	out.Body.Jobs = make([]scanJobDTO, len(rows))
	for i, r := range rows {
		out.Body.Jobs[i] = scanJobToDTO(r)
	}
	out.Body.Queues = s.ingestQueues()
	return out, nil
}

// --- /api/v1/jobs ---

type ListJobsInput struct {
	Limit  int64  `query:"limit" default:"50" minimum:"1" maximum:"500"`
	Offset int64  `query:"offset" default:"0" minimum:"0"`
	Kind   string `query:"kind"`
	State  string `query:"state"`
}

type ListJobsOutput struct {
	Body struct {
		Jobs  []scanJobDTO `json:"jobs"`
		Total int64        `json:"total"`
		// Queues mirrors /api/v1/progress's per-stage ingest queue depth.
		Queues *ingestQueuesDTO `json:"queues,omitempty"`
	}
}

func (s *Server) handleListJobs(ctx context.Context, in *ListJobsInput) (*ListJobsOutput, error) {
	var kind sql.NullString
	if in.Kind != "" {
		kind = sql.NullString{String: in.Kind, Valid: true}
	}
	var state sql.NullString
	if in.State != "" {
		state = sql.NullString{String: in.State, Valid: true}
	}

	rows, err := s.db.Reader.ListScanJobsFiltered(ctx, sqlcgen.ListScanJobsFilteredParams{
		Limit:  in.Limit,
		Offset: in.Offset,
		Kind:   kind,
		State:  state,
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("list scan jobs", err)
	}

	total, err := s.db.Reader.CountScanJobsFiltered(ctx, sqlcgen.CountScanJobsFilteredParams{
		Kind:  kind,
		State: state,
	})
	if err != nil {
		total = int64(len(rows))
	}

	out := &ListJobsOutput{}
	out.Body.Jobs = make([]scanJobDTO, len(rows))
	for i, r := range rows {
		out.Body.Jobs[i] = scanJobToDTO(r)
	}
	out.Body.Total = total
	out.Body.Queues = s.ingestQueues()
	return out, nil
}

// --- /api/v1/jobs/{id}/cancel ---

type CancelJobInput struct {
	ID int64 `path:"id" doc:"Scan job ID"`
}

type CancelJobOutput struct {
	Body struct {
		OK bool `json:"ok"`
	}
}

func (s *Server) handleCancelJob(ctx context.Context, in *CancelJobInput) (*CancelJobOutput, error) {
	job, err := s.db.Reader.GetScanJob(ctx, in.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("scan job not found")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("get scan job", err)
	}
	if job.State != "RUNNING" {
		return nil, huma.Error409Conflict(fmt.Sprintf("cannot cancel scan job in state %s", job.State))
	}

	if s.tracker == nil || !s.tracker.Cancel(in.ID) {
		return nil, huma.Error409Conflict("scan job is not currently cancellable")
	}

	if s.hub != nil {
		s.hub.Broadcast()
	}

	if s.audit != nil {
		if err := s.audit.WriteActorAudit(ctx, principalFromCtx(ctx), auditPkg.EventScanCancelled, "scan_job", strconv.FormatInt(in.ID, 10), map[string]any{"jobId": in.ID}); err != nil {
			return nil, huma.Error500InternalServerError("write actor audit", err)
		}
	}

	out := &CancelJobOutput{}
	out.Body.OK = true
	return out, nil
}

// --- /api/v1/agent/hello ---

type AgentHelloOutput struct {
	Body struct {
		OK      bool   `json:"ok"`
		Version string `json:"version"`
	}
}

func (s *Server) handleAgentHello(_ context.Context, _ *struct{}) (*AgentHelloOutput, error) {
	out := &AgentHelloOutput{}
	out.Body.OK = true
	out.Body.Version = s.version
	return out, nil
}

// --- /api/v1/agent/events ---

type AgentEventInput struct {
	Body struct {
		EventUUID string `json:"eventUuid,omitempty"` // Client-minted UUID for idempotent transport retry
		AgentID   string `json:"agentId" required:"true"`
		EventType string `json:"eventType" required:"true" enum:"EVENT_NODE_CREATED,EVENT_EDGE_ATTACHED,EVENT_NODE_MOVED,EVENT_NODE_DELETED,EVENT_PATH_REBASED,EVENT_VIRTUAL_NODE_CREATED,EVENT_NODE_RESTORED"`
		Payload   string `json:"payload" required:"true"` // opaque JSON, applied asynchronously by internal/agent.Drainer (#166)
	}
}

type AgentEventOutput struct {
	Body struct {
		EventID string `json:"eventId"`
	}
}

// handleAgentEvent persists the event and returns 202 Accepted; draining and
// processing event_queue is handled asynchronously by internal/agent.Drainer,
// which polls PENDING rows and applies them (#166, shipped and running in
// production, not deferred).
func (s *Server) handleAgentEvent(ctx context.Context, in *AgentEventInput) (*AgentEventOutput, error) {
	p, ok := auth.From(ctx)
	if !ok || p.Kind != auth.KindMachine {
		return nil, apierr.New(http.StatusForbidden, apierr.CodeAuthForbidden, "agent machine principal required")
	}
	// Cross-check body.agentId against the Principal, same as
	// handleAgentHandshake -- stops a paired device from attributing
	// events to another device.
	if in.Body.AgentID != p.Name {
		return nil, apierr.New(http.StatusForbidden, apierr.CodeAgentIDMismatch, "agent id mismatch")
	}

	eventUUID := in.Body.EventUUID
	if eventUUID != "" {
		if _, err := uuid.Parse(eventUUID); err != nil {
			return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "invalid eventUuid format", err)
		}
		// Idempotency check: if this event_uuid was already enqueued for this agent, return 202 Accepted
		// with the existing event id without inserting a duplicate row.
		existing, err := s.db.Reader.GetAgentEventByUUIDAndAgent(ctx, sqlcgen.GetAgentEventByUUIDAndAgentParams{
			EventUuid: eventUUID,
			AgentID:   in.Body.AgentID,
		})
		if err == nil {
			if existing.EventType != in.Body.EventType {
				return nil, apierr.New(http.StatusConflict, apierr.CodeEventConflict, "eventUuid already exists with different eventType")
			}
			out := &AgentEventOutput{}
			out.Body.EventID = existing.EventUuid
			return out, nil
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "lookup agent event", err)
		}
	} else {
		id, err := clock.NewV7()
		if err != nil {
			return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "mint event id", err)
		}
		eventUUID = id.String()
	}

	err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.EnqueueAgentEvent(ctx, sqlcgen.EnqueueAgentEventParams{
			EventUuid:   eventUUID,
			AgentID:     in.Body.AgentID,
			EventType:   in.Body.EventType,
			PayloadJson: in.Body.Payload,
		})
		return err
	})
	if err != nil {
		// Handle concurrent race: if another request enqueued this eventUUID concurrently,
		// the UNIQUE constraint fires. Check if it was enqueued by the same agent and return 202 idempotently.
		if in.Body.EventUUID != "" {
			if existing, lookupErr := s.db.Reader.GetAgentEventByUUIDAndAgent(ctx, sqlcgen.GetAgentEventByUUIDAndAgentParams{
				EventUuid: eventUUID,
				AgentID:   in.Body.AgentID,
			}); lookupErr == nil {
				if existing.EventType != in.Body.EventType {
					return nil, apierr.New(http.StatusConflict, apierr.CodeEventConflict, "eventUuid already exists with different eventType")
				}
				out := &AgentEventOutput{}
				out.Body.EventID = existing.EventUuid
				return out, nil
			}
		}
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "enqueue agent event", fmt.Errorf("%w", err))
	}

	out := &AgentEventOutput{}
	out.Body.EventID = eventUUID
	return out, nil
}

// --- /api/v1/agent/handshake ---

type AgentHandshakeInput struct {
	// APIKey is the X-API-Key the request authenticated with (AgentChain
	// already verified it). The handshake re-reads it to name the key the
	// device is on (currentKeyId) and to seal a rotated key for it --
	// only the holder of this key can open pendingRotation.sealedApiKey.
	APIKey string `header:"X-API-Key" hidden:"true"`
	Body   struct {
		AgentID                string `json:"agentId" required:"true"`
		ClientVersion          string `json:"clientVersion,omitempty"`
		LastProcessedEventUUID string `json:"lastProcessedEventUuid,omitempty"`
		// CurrentKeyID is accepted for backward compatibility and ignored:
		// the server identifies the device's current key from the
		// X-API-Key it authenticated with and reports it as the
		// response's currentKeyId.
		CurrentKeyID *int64 `json:"currentKeyId,omitempty"`
	}
}

type AgentHandshakeOutput struct {
	Body struct {
		OK                    bool   `json:"ok"`
		ServerVersion         string `json:"serverVersion"`
		ServerTimeUnix        int64  `json:"serverTimeUnix"`
		AcknowledgedEventUUID string `json:"acknowledgedEventUuid,omitempty"`
		PendingEventsCount    int64  `json:"pendingEventsCount"`
		// PendingRemovalsCount is how many removals the server has queued for
		// this device (GET /api/v1/agent/removals lists them).
		PendingRemovalsCount int64  `json:"pendingRemovalsCount"`
		NamingTemplate       string `json:"namingTemplate,omitempty"`
		// DeleteDefault is the calling pairing's default for a device delete:
		// "ignore", "trash" or "ask". The device shows it read-only and, on
		// "ask", queues deletes it could not ask about and asks the user
		// later. Admin-editable on the Companion pairing page.
		DeleteDefault string `json:"deleteDefault"`
		// CurrentKeyID is the row id of the paired-device key this request
		// authenticated with. Omitted for a caller that is not a paired
		// device key.
		CurrentKeyID int64 `json:"currentKeyId,omitempty"`
		// PendingRotation, when non-null, tells the device about a newer
		// key it should switch to. Only set when the caller's current
		// key isn't the newest active key for this agent_id -- a device
		// already on the newest key gets nothing here, not a re-hint.
		PendingRotation *pendingRotationDTO `json:"pendingRotation,omitempty"`
		// StorageLocations lists the active non-virtual TIER3_MASTER_ARCHIVE
		// locations plus the active TIER0_LOCAL_STAGING locations (listed
		// whether or not they are virtual), ordered by id, so a device can
		// offer an upload target (X-Storage-Location-Id / tus
		// storageLocationId) or map a local folder onto a server root.
		// Read-only Tier-3 locations are listed with readOnly true; an
		// upload naming one is refused.
		StorageLocations []agentStorageLocationDTO `json:"storageLocations"`
		// IngestTarget is the disk the next agent upload lands on (the
		// location an upload naming no target resolves to), read through a
		// statfs cached for about 30 seconds. Omitted when no writable
		// Tier-3 location exists or its disk cannot be read.
		IngestTarget *agentIngestTargetDTO `json:"ingestTarget,omitempty"`
		// TrashOnDeviceDeletion is agent.trashOnDeviceDeletion: whether
		// deleting a file on the device trashes its node on the server.
		TrashOnDeviceDeletion bool `json:"trashOnDeviceDeletion"`
	}
}

// agentIngestTargetDTO is the handshake's ingestTarget.
type agentIngestTargetDTO struct {
	StorageLocationID int64  `json:"storageLocationId"`
	FreeBytes         uint64 `json:"freeBytes"`
	TotalBytes        uint64 `json:"totalBytes"`
	// LowSpace follows the storage-health threshold: under 10% or 20 GiB free.
	LowSpace bool `json:"lowSpace"`
}

// agentHandshakeIngestTarget reports the disk figures of the location an
// upload without a named target lands in. Nil when there is none or its disk
// cannot be read; a handshake never fails over it.
func (s *Server) agentHandshakeIngestTarget(ctx context.Context) *agentIngestTargetDTO {
	loc, _, err := s.resolveTargetStorageLocation(ctx, 0)
	if err != nil || loc == nil {
		return nil
	}
	free, total, err := s.freeSpace(loc.RootPath)
	if err != nil {
		return nil
	}
	low, _ := lowSpaceThreshold(free, total)
	return &agentIngestTargetDTO{StorageLocationID: loc.ID, FreeBytes: free, TotalBytes: total, LowSpace: low}
}

// agentStorageLocationDTO is one entry of the handshake's storageLocations.
type agentStorageLocationDTO struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Tier     string `json:"tier"`
	RootPath string `json:"rootPath"`
	ReadOnly bool   `json:"readOnly"`
}

// agentHandshakeStorageLocations returns the handshake's storageLocations:
// active Tier-3 locations that are not virtual plus active Tier-0 locations
// (virtual by default, and listed anyway: the agent needs the rootPath as the
// registration namespace for tier0ContainerRoot), in id order, read through
// the same ListStorageLocations source as resolveTargetStorageLocation.
// Never nil, so the field is always a JSON array.
func (s *Server) agentHandshakeStorageLocations(ctx context.Context) ([]agentStorageLocationDTO, error) {
	locs, err := s.db.Reader.ListStorageLocations(ctx)
	if err != nil {
		return nil, err
	}
	out := []agentStorageLocationDTO{}
	for _, loc := range locs {
		if loc.IsActive == 0 {
			continue
		}
		switch loc.Tier {
		case "TIER0_LOCAL_STAGING":
			// Listed whether or not it is virtual.
		case "TIER3_MASTER_ARCHIVE":
			if loc.IsVirtual != 0 {
				continue
			}
		default:
			continue
		}
		out = append(out, agentStorageLocationDTO{
			ID:       loc.ID,
			Name:     loc.Name,
			Tier:     loc.Tier,
			RootPath: loc.RootPath,
			ReadOnly: loc.ReadOnly != 0,
		})
	}
	return out, nil
}

type pendingRotationDTO struct {
	// KeyID is the row id of the new key.
	KeyID int64 `json:"keyId"`
	// APIKey is always empty: the new key is never sent in the clear.
	// Kept so clients that read it (and ignore a blank value) still parse.
	APIKey string `json:"apiKey"`
	// SealedAPIKey is the new key sealed for the requesting device:
	// AES-256-GCM under HMAC-SHA256(current API key, "branchdam-key-rotation-v1"),
	// in secrets.Box's "v1:" + base64(nonce||ciphertext||tag) format (see
	// pairing.SealForDevice and docs/agent-api.md). Omitted when the key
	// cannot be delivered (no BRANCHDAM_SECRET_KEY on the server, or a
	// rotation from before delivery existed): re-pair by QR instead.
	SealedAPIKey         string `json:"sealedApiKey,omitempty"`
	PreviousKeyExpiresAt int64  `json:"previousKeyExpiresAtUnix"`
}

func (s *Server) handleAgentHandshake(ctx context.Context, in *AgentHandshakeInput) (*AgentHandshakeOutput, error) {
	p, ok := auth.From(ctx)
	if !ok || p.Kind != auth.KindMachine {
		return nil, apierr.New(http.StatusForbidden, apierr.CodeAuthForbidden, "agent machine principal required")
	}

	// Cross-check: a paired device's body.agentId must match the agent_id
	// attached to its Principal (set by AgentChain via pairing.KeyLookup).
	// A mismatch means a device is spoofing another's identity in the body.
	if in.Body.AgentID != "" && in.Body.AgentID != p.Name {
		return nil, apierr.New(http.StatusForbidden, apierr.CodeAgentIDMismatch, "agent id mismatch")
	}

	var pendingCount, pendingRemovals int64
	var ackUUID string
	err := s.db.ReadTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		pendingCount, err = q.CountPendingAgentEvents(ctx)
		if err != nil {
			return err
		}
		if pendingRemovals, err = q.CountPendingDeviceRemovals(ctx, p.Name); err != nil {
			return err
		}
		if in.Body.AgentID != "" {
			latest, err := q.GetLatestProcessedAgentEventByAgent(ctx, in.Body.AgentID)
			if err == nil {
				ackUUID = latest.EventUuid
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "handshake query failed", err)
	}

	// Last-seen is best effort: a failed write must not refuse a handshake.
	if err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.TouchDevicePairingSeen(ctx, p.Name)
	}); err != nil {
		s.log.Warn("record pairing last seen", "err", err)
	}

	namingTpl := naming.DefaultPathTemplate
	if cfg := s.cfg(); cfg != nil && cfg.Ingest.NamingTemplate != "" {
		namingTpl = cfg.Ingest.NamingTemplate
	}

	out := &AgentHandshakeOutput{}
	out.Body.OK = true
	out.Body.ServerVersion = s.version
	out.Body.ServerTimeUnix = clock.Now().Unix()
	out.Body.AcknowledgedEventUUID = ackUUID
	out.Body.PendingEventsCount = pendingCount
	out.Body.PendingRemovalsCount = pendingRemovals
	out.Body.NamingTemplate = namingTpl
	// A caller with no pairing row, or one the startup fill has not reached,
	// reads as "ask": the safe value that keeps the server copy.
	out.Body.DeleteDefault = pairing.DeleteDefaultAsk
	if row, err := s.db.Reader.GetDevicePairingByAgentID(ctx, p.Name); err == nil {
		if row.DeleteDefault.Valid {
			out.Body.DeleteDefault = row.DeleteDefault.String
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "load pairing", err)
	}

	locs, err := s.agentHandshakeStorageLocations(ctx)
	if err != nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "list storage locations", err)
	}
	out.Body.StorageLocations = locs
	out.Body.IngestTarget = s.agentHandshakeIngestTarget(ctx)
	if cfg := s.cfg(); cfg != nil {
		out.Body.TrashOnDeviceDeletion = cfg.Agent.TrashOnDeviceDeletion
	}

	// currentKeyId + pendingRotation (S13): the service resolves the key
	// this request authenticated with and, when its pairing has a newer
	// active key, returns that key sealed for this device. Adoption -- the
	// device's first request with the new key, which retires the old one
	// -- happens in pairing.Service.KeyLookup.
	if s.pairingService != nil && in.APIKey != "" {
		rot, err := s.pairingService.PendingRotationFor(ctx, p.Name, in.APIKey)
		if err != nil {
			// A real DB failure surfaces as 500 rather than a handshake
			// that silently drops the rotation hint on every attempt.
			return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "lookup pending rotation", err)
		}
		if rot != nil {
			out.Body.CurrentKeyID = rot.CurrentKeyID
			if rot.KeyID != 0 {
				out.Body.PendingRotation = &pendingRotationDTO{
					KeyID:                rot.KeyID,
					SealedAPIKey:         rot.SealedAPIKey,
					PreviousKeyExpiresAt: rot.PreviousKeyExpiresAt,
				}
			}
		}
	}

	return out, nil
}

// --- /api/v1/agent/rebase ---

type AgentRebaseInput struct {
	Body struct {
		NodeUUID   string  `json:"nodeUuid" required:"true"`
		TargetPath string  `json:"targetPath" required:"true"`
		MtimeUnix  int64   `json:"mtimeUnix,omitempty"`
		FileName   string  `json:"fileName,omitempty"`
		FileExt    string  `json:"fileExt,omitempty"`
		SizeBytes  int64   `json:"sizeBytes,omitempty"`
		FastHash   *string `json:"fastHash,omitempty"`
		// FullHash is only consumed on the unknown-NodeUUID (insert) branch below --
		// the known-node branch never overwrites content hashes on a path rebase (see
		// RebaseNodePathByUUID's own comment). It exists to close an ordering anomaly:
		// if this call ever arrives before its EVENT_NODE_CREATED was applied (the
		// normal dwell-gated flow never does this, but nothing enforces it server-side),
		// the freshly-inserted node would otherwise get a permanently NULL full_hash and
		// never become prune-eligible via POST /api/v1/agent/node-status.
		FullHash          *string `json:"fullHash,omitempty"`
		StorageLocationID int64   `json:"storageLocationId,omitempty"`
	}
}

type AgentRebaseOutput struct {
	Body struct {
		ID                int64  `json:"id"`
		NodeUUID          string `json:"nodeUuid"`
		StorageLocationID int64  `json:"storageLocationId"`
		FilePath          string `json:"filePath"`
		Status            string `json:"status"`
	}
}

// agentContentConflictError is the 409 POST /api/v1/agent/rebase returns
// when an unknown nodeUuid would be inserted with a fullHash a live node
// already holds (ux_media_nodes_live_full_hash). It is the agent API's
// apierr envelope (code HASH_CONFLICT) plus the existing node's UUID as an
// extension field, so the device can adopt it instead of retrying an insert
// that can never succeed.
type agentContentConflictError struct {
	apierr.Problem
	ExistingNodeUUID string `json:"existingNodeUuid"`
}

func newAgentContentConflict(existingUUID string) error {
	return &agentContentConflictError{
		Problem: *apierr.New(http.StatusConflict, apierr.CodeHashConflict,
			fmt.Sprintf("content already exists as node %s", existingUUID)),
		ExistingNodeUUID: existingUUID,
	}
}

// isLiveFullHashConflict reports whether err is a violation of
// ux_media_nodes_live_full_hash (SQLite names the indexed column).
func isLiveFullHashConflict(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed: media_nodes.full_hash")
}

// aliasedRebaseOutput is POST /agent/rebase's answer for a UUID this device
// had content-deduplicated onto an existing node (its EVENT_NODE_CREATED
// named bytes the server already held): that node is not the device's to
// re-point, so the rebase is acknowledged with the canonical node's
// identity and changes nothing.
func aliasedRebaseOutput(canonical sqlcgen.MediaNode) *AgentRebaseOutput {
	out := &AgentRebaseOutput{}
	out.Body.ID = canonical.ID
	out.Body.NodeUUID = canonical.NodeUuid
	out.Body.Status = "ALIASED"
	return out
}

func (s *Server) handleAgentRebase(ctx context.Context, in *AgentRebaseInput) (*AgentRebaseOutput, error) {
	p, ok := auth.From(ctx)
	if !ok || p.Kind != auth.KindMachine {
		return nil, apierr.New(http.StatusForbidden, apierr.CodeAuthForbidden, "agent machine principal required")
	}
	if in.Body.NodeUUID == "" {
		return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "nodeUuid is required")
	}
	if !agent.ValidNodeUUID(in.Body.NodeUUID) {
		return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "nodeUuid must be a UUID")
	}
	if in.Body.FullHash != nil && *in.Body.FullHash != "" && !agent.ValidFullHash(*in.Body.FullHash) {
		return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "fullHash must be 64 lowercase hex characters")
	}
	if in.Body.TargetPath == "" {
		return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "targetPath is required")
	}

	// Resolve an alias before validating the target: an aliased UUID's
	// rebase changes nothing, so it is acknowledged (ALIASED) whatever the
	// target is, instead of being refused as READ_ONLY_TARGET or
	// ARCHIVE_FILE_NOT_PRESENT first. The drainer's EVENT_PATH_REBASED
	// handler orders it the same way. This read sits outside the
	// transaction below because the target checks (guard.Exists stats the
	// archive) should not hold the single writer connection; alias rows are
	// never deleted, so a UUID found aliased here is still aliased there,
	// and an alias recorded in between is caught by the same check inside
	// the transaction.
	if canonical, aliased, lookupErr := agent.LookupNodeByUUID(ctx, s.db.Reader, p.Name, in.Body.NodeUUID); lookupErr == nil && aliased {
		return aliasedRebaseOutput(canonical), nil
	} else if lookupErr != nil && !errors.Is(lookupErr, sql.ErrNoRows) {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "rebase node lookup failed", lookupErr)
	}

	if s.guard == nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeStorageNotConfigured, "storage guard unconfigured")
	}

	loc, err := s.guard.Resolve(in.Body.TargetPath)
	if err != nil {
		return nil, apierr.New(http.StatusBadRequest, apierr.CodePathOutsideStorage, fmt.Sprintf("invalid target path %q: %v", in.Body.TargetPath, err), err)
	}
	// Issue #167: a read-only target is refused unless it is specifically
	// TIER3_MASTER_ARCHIVE and the file already exists there (spec §9's
	// required LOCAL_STAGING -> CENTRAL_TIER3 scenario -- the workstation
	// agent has already copied the bytes into the archive itself; this call
	// only records that location in the database, never writes to the
	// archive). guard.Exists is a pure stat. See
	// internal/agent/drainer.go's resolveRebaseTarget for the identical
	// policy on the event-driven rebase paths.
	if loc.ReadOnly || loc.Tier == "TIER3_MASTER_ARCHIVE" {
		if loc.Tier != "TIER3_MASTER_ARCHIVE" {
			return nil, apierr.New(http.StatusBadRequest, apierr.CodeReadOnlyTarget, fmt.Sprintf("rebase to read-only tier %s refused for path %q", loc.Tier, in.Body.TargetPath))
		}
		exists, err := s.guard.Exists(in.Body.TargetPath)
		if err != nil {
			// A failed stat is a server-side fault, not a bad path: code it
			// as retryable so the agent doesn't give up on the rebase.
			return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, fmt.Sprintf("checking whether rebase target %q already exists: %v", in.Body.TargetPath, err), err)
		}
		if !exists {
			return nil, apierr.New(http.StatusBadRequest, apierr.CodeArchiveFileNotPresent, fmt.Sprintf("rebase to read-only tier %s refused for path %q: no file exists there yet", loc.Tier, in.Body.TargetPath))
		}
	}

	fileName := in.Body.FileName
	if fileName == "" {
		fileName = filepath.Base(in.Body.TargetPath)
	}
	fileExt := in.Body.FileExt
	if fileExt == "" {
		fileExt = filepath.Ext(in.Body.TargetPath)
	}
	mtime := in.Body.MtimeUnix
	if mtime == 0 {
		mtime = clock.Now().Unix()
	}

	var retiredNode, notOwner, hashConflict bool
	var contentConflictUUID string
	var createdNode sqlcgen.MediaNode
	out := &AgentRebaseOutput{}
	err = s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		existing, aliased, err := agent.LookupNodeByUUID(ctx, q, p.Name, in.Body.NodeUUID)
		if err == nil && aliased {
			// Aliased since the pre-check above (see aliasedRebaseOutput).
			out = aliasedRebaseOutput(existing)
			return nil
		}
		if err == nil {
			// An ARCHIVED node is a superseded version. RebaseNodePathByUUID
			// sets lifecycle_state='ACTIVE' unconditionally with no
			// lifecycle filter of its own -- rebasing here would resurrect
			// it. Refuse before that happens, same as internal/agent's
			// drainer for the two event-driven rebase paths.
			// TRASHED likewise: the rebase would flip a deleted node back to
			// ACTIVE. Restoring from trash is a human action in the web UI.
			if existing.LifecycleState == "ARCHIVED" || existing.LifecycleState == "TRASHED" {
				retiredNode = true
				return nil
			}
			// A device may only rebase nodes it created itself; without
			// this any paired device could re-point (or "verify") any
			// node whose UUID it knows.
			if ownErr := agent.RequireNodeOwner(ctx, q, p.Name, in.Body.NodeUUID); ownErr != nil {
				if errors.Is(ownErr, agent.ErrNotNodeOwner) {
					notOwner = true
					return nil
				}
				return ownErr
			}
			// Decide on the hash BEFORE touching the row so a refused
			// hash leaves the node exactly as it was. An existing
			// full_hash is never replaced by a different agent value.
			setHash := false
			if in.Body.FullHash != nil && *in.Body.FullHash != "" {
				var hashErr error
				setHash, hashErr = agent.FullHashUpdate(existing.FullHash, *in.Body.FullHash)
				if errors.Is(hashErr, agent.ErrHashConflict) {
					hashConflict = true
					return nil
				}
				if hashErr != nil {
					return hashErr
				}
			}
			// Known node: rebase path in place, preserving id, content hashes, and lineage edges.
			// Note: Content hashes are not overwritten on path rebase; only location/path/mtime are updated.
			if err := q.RebaseNodePathByUUID(ctx, sqlcgen.RebaseNodePathByUUIDParams{
				NodeUuid:          in.Body.NodeUUID,
				FilePath:          in.Body.TargetPath,
				FileName:          fileName,
				StorageLocationID: loc.ID,
				MtimeUnix:         mtime,
			}); err != nil {
				return err
			}
			if err := db.RecordNodePathHistory(ctx, q, existing.ID, existing.FilePath, in.Body.TargetPath); err != nil {
				return err
			}
			if setHash {
				if err := q.UpdateMediaNodeFullHash(ctx, sqlcgen.UpdateMediaNodeFullHashParams{
					ID:       existing.ID,
					FullHash: in.Body.FullHash,
				}); err != nil {
					return err
				}
				// Asserted by the device: authorises nothing until
				// internal/rehash re-reads the file (#505).
				if err := db.RecordFullHashSource(ctx, q, existing.ID, in.Body.FullHash, db.HashSourceAgent); err != nil {
					return err
				}
			} else if existing.FullHash != nil && *existing.FullHash != "" && existing.IndexingStatus != "INDEXED_FULL" {
				if err := q.UpdateMediaNodeFullHash(ctx, sqlcgen.UpdateMediaNodeFullHashParams{
					ID:       existing.ID,
					FullHash: existing.FullHash,
				}); err != nil {
					return err
				}
			}
			out.Body.ID = existing.ID
			out.Body.NodeUUID = existing.NodeUuid
			out.Body.StorageLocationID = loc.ID
			out.Body.FilePath = in.Body.TargetPath
			out.Body.Status = "REBASED"
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}

		// Unknown node: agent is the source of truth for an offline staged file; create node!
		var nullFullHash *string
		if in.Body.FullHash != nil && *in.Body.FullHash != "" {
			// A live node already holding these bytes would make the
			// insert below fail on ux_media_nodes_live_full_hash -- that
			// used to surface as a 500 on every retry. Answer 409 with
			// the existing node's UUID instead.
			// ByFullHash: this check exists for the unique index, which only
			// the hash of the bytes now on disk can trip.
			if dup, dupErr := q.GetMediaNodeByFullHash(ctx, in.Body.FullHash); dupErr == nil {
				contentConflictUUID = dup.NodeUuid
				return nil
			} else if !errors.Is(dupErr, sql.ErrNoRows) {
				return dupErr
			}
			nullFullHash = in.Body.FullHash
		}
		var rebaseUserID int64
		if pairing, pairErr := q.GetDevicePairingByAgentID(ctx, p.Name); pairErr == nil && pairing.UserID.Valid {
			rebaseUserID = pairing.UserID.Int64
		}
		newNode, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:           in.Body.NodeUUID,
			StorageLocationID:  loc.ID,
			FilePath:           in.Body.TargetPath,
			FileName:           fileName,
			FileExt:            fileExt,
			SizeBytes:          in.Body.SizeBytes,
			MtimeUnix:          mtime,
			FastHash:           in.Body.FastHash,
			FullHash:           nullFullHash,
			Phash:              sql.NullInt64{},
			IndexingStatus:     pipeline.IndexingStatusFor(nullFullHash),
			GraphStatus:        "UNLINKED",
			LifecycleState:     "ACTIVE",
			OriginalDocumentID: sql.NullString{},
			DocumentID:         sql.NullString{},
			DerivedFromID:      sql.NullString{},
			CapturedAtUnix:     sql.NullInt64{},
			CameraModel:        sql.NullString{},
			FilenameStem:       sql.NullString{},
			CameraSerial:       sql.NullString{},
			LensModel:          sql.NullString{},
			UploadedByUserID:   sql.NullInt64{Int64: rebaseUserID, Valid: rebaseUserID != 0},
		})
		if err != nil {
			// Lost a race with a concurrent insert of the same content.
			if isLiveFullHashConflict(err) {
				// ByFullHash: names the row that tripped the unique index.
				if dup, dupErr := q.GetMediaNodeByFullHash(ctx, in.Body.FullHash); dupErr == nil {
					contentConflictUUID = dup.NodeUuid
					return nil
				}
			}
			return err
		}
		if err := q.SetNodeCreator(ctx, sqlcgen.SetNodeCreatorParams{NodeUuid: in.Body.NodeUUID, AgentID: p.Name}); err != nil {
			return err
		}
		if err := db.RecordFullHashSource(ctx, q, newNode.ID, nullFullHash, db.HashSourceAgent); err != nil {
			return err
		}

		createdNode = newNode
		out.Body.ID = newNode.ID
		out.Body.NodeUUID = newNode.NodeUuid
		out.Body.StorageLocationID = loc.ID
		out.Body.FilePath = in.Body.TargetPath
		out.Body.Status = "CREATED"
		return nil
	})
	if err != nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "rebase operation failed", err)
	}
	if retiredNode {
		// ARCHIVED or TRASHED: both read as "no live asset with this UUID".
		return nil, apierr.New(http.StatusNotFound, apierr.CodeNodeNotFound, "asset not found")
	}
	if notOwner {
		return nil, apierr.New(http.StatusForbidden, apierr.CodeNotNodeOwner, "node was not created by this device")
	}
	if hashConflict {
		return nil, apierr.New(http.StatusConflict, apierr.CodeHashConflict, "node already has a different fullHash")
	}
	if contentConflictUUID != "" {
		return nil, newAgentContentConflict(contentConflictUUID)
	}
	if createdNode.ID != 0 && s.engine != nil {
		n := graph.ToNode(createdNode)
		_, _, _ = s.engine.ResolveAndCommit(ctx, n)
		_, _ = s.engine.ResolveDependents(ctx, n, nil)
	}

	return out, nil
}

// --- /api/v1/agent/node-status ---

// agentNodeStatusMaxUUIDs bounds one request's batch size -- large enough for
// an agent's prune pass to check a whole queue.db worth of candidates in a
// single call, small enough that a single request can't force unbounded database load.
const agentNodeStatusMaxUUIDs = 400

type AgentNodeStatusInput struct {
	Body struct {
		NodeUUIDs []string `json:"nodeUuids" required:"true"`
	}
}

type AgentNodeStatusEntry struct {
	NodeUUID string `json:"nodeUuid"`
	// Found is false when no media_nodes row has this node_uuid -- not an
	// error, just nothing to report (e.g. the node was never scanned/synced,
	// or the UUID is stale).
	Found bool `json:"found"`
	// CanonicalNodeUUID is set when NodeUUID itself has no media_nodes row
	// but was recorded as an alias of an existing node by the calling
	// device (its EVENT_NODE_CREATED was content-deduplicated). The other
	// fields then describe that canonical node.
	CanonicalNodeUUID string `json:"canonicalNodeUuid,omitempty"`
	// LifecycleState/Tier are only meaningful when Found is true.
	LifecycleState string `json:"lifecycleState,omitempty"`
	Tier           string `json:"tier,omitempty"`
	// Verified is true only when full_hash is non-NULL, 64 hex characters
	// (BLAKE3-256) and server-computed: the server hashed the bytes itself
	// (scan, upload) or re-read the file and matched an agent-asserted
	// value (internal/rehash). A hash a device only asserted reads false
	// until then (#505). The same predicate ListPrunableNodes uses to
	// decide a Tier-3 ancestor authorizes a purge. False whenever Found is
	// false.
	Verified bool `json:"verified"`
	// FullHash is the node's stored BLAKE3-256 full_hash, so a client about
	// to reclaim its local copy can compare it with the hash it computed
	// itself instead of trusting Verified alone. Omitted when the node is
	// not found or has no full hash.
	FullHash string `json:"fullHash,omitempty"`
	// IngestFullHash is the BLAKE3-256 of the bytes as the node was ingested,
	// kept once the server rewrote the file in place (which clears FullHash
	// and later replaces it with the hash of the rewritten bytes). A client
	// whose local copy was hashed at ingest compares against this when it is
	// present. It describes bytes no longer on disk: it never feeds Verified
	// and the server never authorises a prune with it. Omitted when the node
	// is not found or was never rewritten.
	IngestFullHash string `json:"ingestFullHash,omitempty"`
}

type AgentNodeStatusOutput struct {
	Body struct {
		Statuses []AgentNodeStatusEntry `json:"statuses"`
	}
}

// handleAgentNodeStatus answers "what does the server currently know about
// these NodeUUIDs" for a batch of nodes an agent already has locally --
// there was previously no agent-reachable read endpoint at all (every other
// /api/v1/agent/* route is POST-only, write-oriented). It exists to let the
// agent decide whether it's safe to delete its own local-edit mirror of a
// file it already durably archived: only once the server confirms the node
// is live (ACTIVE/HIDDEN, matching v_media_edges_resolved's own definition
// of "live") and hash-verified. This never resolves a filesystem path and
// never touches storage.Guard -- it's a pure media_nodes/storage_locations
// read, which is what makes it safe to expose to the agent chain in the
// first place.
func (s *Server) handleAgentNodeStatus(ctx context.Context, in *AgentNodeStatusInput) (*AgentNodeStatusOutput, error) {
	p, ok := auth.From(ctx)
	if !ok || p.Kind != auth.KindMachine {
		return nil, apierr.New(http.StatusForbidden, apierr.CodeAuthForbidden, "agent machine principal required")
	}
	if len(in.Body.NodeUUIDs) == 0 {
		return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "nodeUuids must not be empty")
	}
	if len(in.Body.NodeUUIDs) > agentNodeStatusMaxUUIDs {
		return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, fmt.Sprintf("nodeUuids must not exceed %d per request", agentNodeStatusMaxUUIDs))
	}
	if s.db == nil || s.db.Reader == nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "database not available")
	}

	uuidsJSON, err := json.Marshal(in.Body.NodeUUIDs)
	if err != nil {
		return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "invalid nodeUuids", err)
	}

	rows, err := s.db.Reader.ListMediaNodeStatusesByUUIDs(ctx, string(uuidsJSON))
	if err != nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "node status query failed", err)
	}

	type nodeInfo struct {
		lifecycleState string
		tier           string
		verified       bool
		fullHash       string
		ingestFullHash string
	}
	byUUID := make(map[string]nodeInfo, len(rows))
	addRows := func(rows []sqlcgen.ListMediaNodeStatusesByUUIDsRow) {
		for _, row := range rows {
			var tier string
			if row.Tier.Valid {
				tier = row.Tier.String
			}
			var fullHash string
			if row.FullHash != nil {
				fullHash = *row.FullHash
			}
			var ingestFullHash string
			if row.IngestFullHash != nil {
				ingestFullHash = *row.IngestFullHash
			}
			byUUID[row.NodeUuid] = nodeInfo{
				lifecycleState: row.LifecycleState,
				tier:           tier,
				// Deliberately matching ListPrunableNodes' SQL predicate exactly: a
				// 64-character full_hash (length only, like the schema's own CHECK)
				// that full_hash_provenance vouches for as server-computed. This
				// endpoint's contract is to answer identically to that predicate, not
				// a stricter one, so a caller can't observe a divergence between the two.
				verified:       row.FullHash != nil && len(*row.FullHash) == 64 && row.HashServerVerified != 0,
				fullHash:       fullHash,
				ingestFullHash: ingestFullHash,
			}
		}
	}
	addRows(rows)

	// A UUID with no row of its own may be one of this device's aliases: its
	// EVENT_NODE_CREATED was content-deduplicated onto an existing node.
	// Report that node's status under the device's UUID (only the device's
	// own aliases are followed, the same rule as agent.LookupNodeByUUID).
	canonicalOf, err := s.agentNodeAliases(ctx, p.Name, in.Body.NodeUUIDs, func(uuid string) bool {
		_, ok := byUUID[uuid]
		return ok
	})
	if err != nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "node status alias query failed", err)
	}
	if len(canonicalOf) > 0 {
		canonical := make([]string, 0, len(canonicalOf))
		for _, c := range canonicalOf {
			canonical = append(canonical, c)
		}
		canonicalJSON, err := json.Marshal(canonical)
		if err != nil {
			return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "node status alias query failed", err)
		}
		aliasRows, err := s.db.Reader.ListMediaNodeStatusesByUUIDs(ctx, string(canonicalJSON))
		if err != nil {
			return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "node status query failed", err)
		}
		addRows(aliasRows)
	}

	out := &AgentNodeStatusOutput{}
	out.Body.Statuses = make([]AgentNodeStatusEntry, 0, len(in.Body.NodeUUIDs))
	for _, uuid := range in.Body.NodeUUIDs {
		entry := AgentNodeStatusEntry{NodeUUID: uuid}
		lookup := uuid
		if c, ok := canonicalOf[uuid]; ok {
			lookup = c
			entry.CanonicalNodeUUID = c
		}
		if info, ok := byUUID[lookup]; ok {
			entry.Found = true
			entry.LifecycleState = info.lifecycleState
			entry.Tier = info.tier
			entry.Verified = info.verified
			entry.FullHash = info.fullHash
			entry.IngestFullHash = info.ingestFullHash
		}
		out.Body.Statuses = append(out.Body.Statuses, entry)
	}

	return out, nil
}

// agentNodeAliases maps each of uuids that has no media_nodes row (known
// reports which do) to the canonical node_uuid that agentID's own alias
// points at. Aliases recorded by another device are ignored.
func (s *Server) agentNodeAliases(ctx context.Context, agentID string, uuids []string, known func(string) bool) (map[string]string, error) {
	var missing []string
	for _, u := range uuids {
		if !known(u) {
			missing = append(missing, u)
		}
	}
	if len(missing) == 0 {
		return nil, nil
	}
	missingJSON, err := json.Marshal(missing)
	if err != nil {
		return nil, err
	}
	aliases, err := s.db.Reader.ListNodeUUIDAliases(ctx, string(missingJSON))
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(aliases))
	for _, a := range aliases {
		if a.AgentID == agentID {
			out[a.AliasUuid] = a.NodeUuid
		}
	}
	return out, nil
}

// --- /api/v1/agent/check-content ---

// AgentCheckContentInput is the check-content query. Two modes:
//
//   - fullHash given: the definitive lookup, unchanged from before -- a live
//     node with that BLAKE3-256 hash is reported with its identity. fastHash
//     and sizeBytes may accompany it and are format-checked but ignored.
//   - fastHash only (optionally with sizeBytes): a pre-screen for clients
//     that hash the card in a single pass and want to know, before copying,
//     whether a full-hash confirmation is worth it. Answers possibleMatch
//     only, never which node matched: a 64-bit fast hash is not proof of
//     content, so it must not disclose another node's path or UUID.
//
// Neither hash is a 400.
type AgentCheckContentInput struct {
	FastHash  string `query:"fastHash" doc:"xxHash64 hex (16 chars). Alone (no fullHash) it runs the fast pre-screen and the response carries only possibleMatch" pattern:"^[0-9a-fA-F]{16}$"`
	FullHash  string `query:"fullHash" doc:"BLAKE3-256 hex (64 chars) definitive content hash; takes precedence over fastHash" pattern:"^[0-9a-fA-F]{64}$"`
	SizeBytes int64  `query:"sizeBytes" doc:"Optional file size narrowing the fastHash pre-screen; 0 or absent means unknown" minimum:"0"`
}

type AgentCheckContentResult struct {
	// Found is true only for a definitive full-hash match; a fast-only
	// request always reports false here, and so does a match on a trashed node.
	Found bool `json:"found"`
	// PossibleMatch is true when a live (ACTIVE or HIDDEN) node may hold the
	// same content: a fast-hash (and, if supplied, size) hit for a fast-only
	// request (also counting trashed, unpurged nodes), or the same value as
	// Found for a full-hash request. A client
	// seeing possibleMatch without found must confirm with fullHash.
	PossibleMatch bool   `json:"possibleMatch"`
	NodeUUID      string `json:"nodeUuid,omitempty"`
	FilePath      string `json:"filePath,omitempty"`
	// RelativePath is FilePath relative to its storage location root,
	// slash-separated (the same value an upload reports as relativePath).
	// Set only when Found and the path lies inside the location root.
	RelativePath   string `json:"relativePath,omitempty"`
	LifecycleState string `json:"lifecycleState,omitempty"`
	IndexingStatus string `json:"indexingStatus,omitempty"`
	// Trashed is true when no live node holds the content but a trashed,
	// unpurged one does (full-hash request; NodeUUID names it). Found stays
	// false: Found means "a live node", and callers resolve edge ends with it.
	Trashed bool `json:"trashed,omitempty"`
}

type AgentCheckContentOutput struct {
	Body AgentCheckContentResult
}

func isHexChars(s string, length int) bool {
	return hashing.IsValidHex(s, length)
}

func (s *Server) handleAgentCheckContent(ctx context.Context, in *AgentCheckContentInput) (*AgentCheckContentOutput, error) {
	if p, ok := auth.From(ctx); !ok || p.Kind != auth.KindMachine {
		return nil, apierr.New(http.StatusForbidden, apierr.CodeAuthForbidden, "agent machine principal required")
	}

	fullHash := strings.ToLower(strings.TrimSpace(in.FullHash))
	fastHash := strings.ToLower(strings.TrimSpace(in.FastHash))
	if fullHash == "" && fastHash == "" {
		return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "fullHash or fastHash is required")
	}
	if fullHash != "" && !isHexChars(fullHash, 64) {
		return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "fullHash must be 64 hexadecimal characters")
	}
	if fastHash != "" && !isHexChars(fastHash, 16) {
		return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "fastHash must be 16 hexadecimal characters")
	}
	if in.SizeBytes < 0 {
		return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "sizeBytes must not be negative")
	}

	if s.db == nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "database not available")
	}

	if fullHash == "" {
		possible, err := s.db.Reader.HasLiveNodeByFastHash(ctx, sqlcgen.HasLiveNodeByFastHashParams{
			FastHash:  fastHash,
			SizeBytes: in.SizeBytes,
		})
		if err != nil {
			return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "fast hash query failed", err)
		}
		if !possible {
			// A trashed, unpurged node counts too: the client confirms with
			// the full hash before sending the bytes.
			possible, err = s.db.Reader.HasTrashedNodeByFastHash(ctx, sqlcgen.HasTrashedNodeByFastHashParams{
				FastHash:  fastHash,
				SizeBytes: in.SizeBytes,
			})
			if err != nil {
				return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "fast hash query failed", err)
			}
		}
		return &AgentCheckContentOutput{
			Body: AgentCheckContentResult{Found: false, PossibleMatch: possible},
		}, nil
	}

	// ByContentHash: an offer of bytes, so a rewritten node's ingest hash counts.
	node, err := s.db.Reader.GetMediaNodeByContentHash(ctx, &fullHash)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			trashed, tErr := s.db.Reader.GetTrashedNodeByContentHash(ctx, &fullHash)
			if tErr == nil {
				return &AgentCheckContentOutput{
					Body: AgentCheckContentResult{Found: false, Trashed: true, NodeUUID: trashed.NodeUuid},
				}, nil
			}
			if !errors.Is(tErr, sql.ErrNoRows) {
				return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "full hash query failed", tErr)
			}
			return &AgentCheckContentOutput{
				Body: AgentCheckContentResult{Found: false},
			}, nil
		}
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "full hash query failed", err)
	}

	return &AgentCheckContentOutput{
		Body: AgentCheckContentResult{
			Found:          true,
			PossibleMatch:  true,
			NodeUUID:       node.NodeUuid,
			FilePath:       node.FilePath,
			RelativePath:   s.nodeRelativePath(node),
			LifecycleState: node.LifecycleState,
			IndexingStatus: node.IndexingStatus,
		},
	}, nil
}

// --- /api/v1/agent/assets ---

// The default page size (100) is the `default` tag on AgentListAssetsInput.Limit.
const agentAssetsMaxLimit = 500

// AgentListAssetsInput is the asset-list query. limit is validated in the
// handler (not by schema tags) so an out-of-range integer is a 400
// VALIDATION_FAILED like the other agent routes. A non-integer limit is
// rejected earlier by the framework's own parsing (422 VALIDATION_FAILED).
type AgentListAssetsInput struct {
	Limit  int    `query:"limit" default:"100" doc:"Page size, 1-500 (default 100)"`
	Cursor string `query:"cursor" doc:"Opaque nextCursor from the previous page; empty for the first page"`
	Q      string `query:"q" doc:"Case-insensitive substring of the file name"`
}

// AgentAssetItem is one live asset. FullHash is empty while the node has no
// full hash yet; CapturedAtUnix is 0 when the capture time is unknown.
type AgentAssetItem struct {
	NodeUUID       string `json:"nodeUuid"`
	FullHash       string `json:"fullHash"`
	FileName       string `json:"fileName"`
	SizeBytes      int64  `json:"sizeBytes"`
	MimeType       string `json:"mimeType"`
	CapturedAtUnix int64  `json:"capturedAtUnix"`
	IndexedAtUnix  int64  `json:"indexedAtUnix"`
	LifecycleState string `json:"lifecycleState"`
	Verified       bool   `json:"verified"`
	Tier           string `json:"tier"`
}

type AgentListAssetsResult struct {
	Items      []AgentAssetItem `json:"items"`
	NextCursor string           `json:"nextCursor"`
}

type AgentListAssetsOutput struct {
	Body AgentListAssetsResult
}

// encodeAgentAssetsCursor packs the (created_at, id) key of the last row of a
// page. It is opaque to clients; the server re-derives nothing from it but the
// keyset position, so a forged cursor can only move the window, never widen
// what the query returns.
func encodeAgentAssetsCursor(createdAt, id int64) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(createdAt, 10) + ":" + strconv.FormatInt(id, 10)))
}

func decodeAgentAssetsCursor(c string) (createdAt, id int64, err error) {
	raw, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return 0, 0, err
	}
	a, b, ok := strings.Cut(string(raw), ":")
	if !ok {
		return 0, 0, errors.New("malformed cursor")
	}
	if createdAt, err = strconv.ParseInt(a, 10, 64); err != nil {
		return 0, 0, err
	}
	if id, err = strconv.ParseInt(b, 10, 64); err != nil {
		return 0, 0, err
	}
	// encodeAgentAssetsCursor only emits created_at >= 0 and id > 0.
	if createdAt < 0 || id <= 0 {
		return 0, 0, errors.New("malformed cursor")
	}
	return createdAt, id, nil
}

func (s *Server) handleAgentListAssets(ctx context.Context, in *AgentListAssetsInput) (*AgentListAssetsOutput, error) {
	if p, ok := auth.From(ctx); !ok || p.Kind != auth.KindMachine {
		return nil, apierr.New(http.StatusForbidden, apierr.CodeAuthForbidden, "agent machine principal required")
	}
	if in.Limit < 1 || in.Limit > agentAssetsMaxLimit {
		return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, fmt.Sprintf("limit must be between 1 and %d", agentAssetsMaxLimit))
	}
	afterCreatedAt, afterID := int64(math.MaxInt64), int64(math.MaxInt64)
	if in.Cursor != "" {
		var err error
		if afterCreatedAt, afterID, err = decodeAgentAssetsCursor(in.Cursor); err != nil {
			return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "cursor is invalid")
		}
	}
	if s.db == nil || s.db.Reader == nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "database not available")
	}

	// One extra row tells whether another page follows.
	rows, err := s.db.Reader.ListAgentAssets(ctx, sqlcgen.ListAgentAssetsParams{
		NameQuery:      strings.TrimSpace(in.Q),
		AfterCreatedAt: afterCreatedAt,
		AfterID:        afterID,
		RowLimit:       int64(in.Limit) + 1,
	})
	if err != nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "asset list query failed", err)
	}

	out := &AgentListAssetsOutput{Body: AgentListAssetsResult{Items: make([]AgentAssetItem, 0, min(len(rows), in.Limit))}}
	if len(rows) > in.Limit {
		rows = rows[:in.Limit]
		last := rows[len(rows)-1]
		out.Body.NextCursor = encodeAgentAssetsCursor(last.CreatedAt, last.ID)
	}
	for _, r := range rows {
		item := AgentAssetItem{
			NodeUUID:       r.NodeUuid,
			FileName:       r.FileName,
			SizeBytes:      r.SizeBytes,
			MimeType:       assetContentType(r.FileExt),
			IndexedAtUnix:  r.CreatedAt,
			LifecycleState: r.LifecycleState,
			Verified:       r.FullHash != nil && len(*r.FullHash) == 64 && r.HashServerVerified != 0,
		}
		if r.FullHash != nil {
			item.FullHash = *r.FullHash
		}
		if r.CapturedAtUnix.Valid {
			item.CapturedAtUnix = r.CapturedAtUnix.Int64
		}
		if r.Tier.Valid {
			item.Tier = r.Tier.String
		}
		out.Body.Items = append(out.Body.Items, item)
	}
	return out, nil
}

// --- /api/v1/agent/assets/{nodeUuid} ---

type AgentGetAssetInput struct {
	NodeUUID string `path:"nodeUuid" doc:"Node UUID from the asset list"`
}

// AgentAssetDetail is one live asset with the metadata a detail screen shows.
// It deliberately carries no location, people or faces. CapturedAt is ""
// when the capture time is unknown; Width, Height and DurationMs are 0 when
// unknown (DurationMs is 0 for anything but video and audio).
type AgentAssetDetail struct {
	AgentAssetItem
	CapturedAt        string   `json:"capturedAt"`
	CaptureTimeSource string   `json:"captureTimeSource"`
	CameraMake        string   `json:"cameraMake"`
	CameraModel       string   `json:"cameraModel"`
	LensModel         string   `json:"lensModel"`
	Width             int      `json:"width"`
	Height            int      `json:"height"`
	DurationMs        int64    `json:"durationMs"`
	ThumbState        string   `json:"thumbState"`
	Tags              []string `json:"tags"`
}

type AgentGetAssetOutput struct {
	Body AgentAssetDetail
}

func (s *Server) handleAgentGetAsset(ctx context.Context, in *AgentGetAssetInput) (*AgentGetAssetOutput, error) {
	if p, ok := auth.From(ctx); !ok || p.Kind != auth.KindMachine {
		return nil, apierr.New(http.StatusForbidden, apierr.CodeAuthForbidden, "agent machine principal required")
	}
	if s.db == nil || s.db.Reader == nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "database not available")
	}
	r, err := s.db.Reader.GetAgentAsset(ctx, in.NodeUUID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apierr.New(http.StatusNotFound, apierr.CodeNodeNotFound, "asset not found")
	}
	if err != nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "asset query failed", err)
	}

	d := AgentAssetDetail{
		AgentAssetItem: AgentAssetItem{
			NodeUUID:       r.NodeUuid,
			FileName:       r.FileName,
			SizeBytes:      r.SizeBytes,
			MimeType:       assetContentType(r.FileExt),
			IndexedAtUnix:  r.CreatedAt,
			LifecycleState: r.LifecycleState,
			Verified:       r.FullHash != nil && len(*r.FullHash) == 64 && r.HashServerVerified != 0,
		},
		CameraMake:  r.CameraMake.String,
		CameraModel: r.CameraModel.String,
		LensModel:   r.LensModel.String,
		ThumbState:  r.ThumbState,
		Tags:        []string{},
	}
	if r.FullHash != nil {
		d.FullHash = *r.FullHash
	}
	if r.CapturedAtUnix.Valid {
		d.CapturedAtUnix = r.CapturedAtUnix.Int64
	}
	if r.Tier.Valid {
		d.Tier = r.Tier.String
	}

	// The metadata route's rows: the capture-time provenance, the zone the
	// capture time is shown in, and the size and duration the asset list's
	// display columns are built from.
	meta, err := s.db.Reader.ListNodeMetadata(ctx, r.ID)
	if err != nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "list node metadata", err)
	}
	display := make(map[string]string, len(meta))
	var captureTz string
	for _, m := range meta {
		display[m.Source+"/"+m.Key] = m.Value
		if m.Source != "internal" {
			continue
		}
		switch m.Key {
		case probe.CaptureTimeSourceMetadataKey:
			d.CaptureTimeSource = m.Value
		case pipeline.CaptureTZMetadataKey:
			captureTz = m.Value
		}
	}
	raw, err := json.Marshal(display)
	if err != nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "encode display metadata", err)
	}
	dto := assetDTO{FileExt: r.FileExt}
	setDisplayMetadata(&dto, string(raw))
	d.Width, d.Height = dto.DisplayWidth, dto.DisplayHeight
	d.DurationMs = int64(math.Round(dto.DurationSec * 1000))

	// The corrected time is what the web shows; shown in the capture zone
	// when one is recorded (a stored IANA name), else in UTC.
	captured := r.CapturedAtCorrectedUnix
	if !captured.Valid {
		captured = r.CapturedAtUnix
	}
	if captured.Valid {
		loc := time.UTC
		if captureTz != "" {
			if l, err := time.LoadLocation(captureTz); err == nil {
				loc = l
			}
		}
		d.CapturedAt = time.Unix(captured.Int64, 0).In(loc).Format(time.RFC3339)
	}

	tags, err := s.db.Reader.ListAssetTags(ctx, r.ID)
	if err != nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "list asset tags", err)
	}
	for _, t := range tags {
		d.Tags = append(d.Tags, t.Tag)
	}
	return &AgentGetAssetOutput{Body: d}, nil
}

// --- /api/v1/agent/source-status ---

// AgentSourceStatusInput defines query parameters for the pre-flight source status check.
// sourcePathHash is the primary parameter; sourcePath is supported as an alias for
// backwards compatibility. Both must be the 64-character lowercase SHA-256 hex digest
// of the original workstation file path.
//
// Note: source_path_hash is client-asserted and advisory for pre-flight dedup. Pre-migration
// media nodes (prior to migration 00015) have NULL source_path_hash and will report
// tracked=false until re-ingested.
type AgentSourceStatusInput struct {
	SourcePathHash string `query:"sourcePathHash" doc:"SHA-256 hex (64 chars) of original workstation-side file path" pattern:"^[0-9a-fA-F]{64}$"`
	SourcePath     string `query:"sourcePath" doc:"Alias for sourcePathHash (must match sourcePathHash if both are provided)" pattern:"^[0-9a-fA-F]{64}$"`
}

type AgentSourceStatusResult struct {
	Tracked        bool   `json:"tracked"`
	NodeUUID       string `json:"nodeUuid,omitempty"`
	FilePath       string `json:"filePath,omitempty"`
	IndexingStatus string `json:"indexingStatus,omitempty"`
	LifecycleState string `json:"lifecycleState,omitempty"`
}

type AgentSourceStatusOutput struct {
	Body AgentSourceStatusResult
}

func (s *Server) handleAgentSourceStatus(ctx context.Context, in *AgentSourceStatusInput) (*AgentSourceStatusOutput, error) {
	if p, ok := auth.From(ctx); !ok || p.Kind != auth.KindMachine {
		return nil, apierr.New(http.StatusForbidden, apierr.CodeAuthForbidden, "agent machine principal required")
	}

	sph := strings.ToLower(strings.TrimSpace(in.SourcePathHash))
	sp := strings.ToLower(strings.TrimSpace(in.SourcePath))
	if sph != "" && sp != "" && sph != sp {
		return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "conflicting sourcePath and sourcePathHash query parameters")
	}

	sourceHash := sph
	if sourceHash == "" {
		sourceHash = sp
	}
	if !isHexChars(sourceHash, 64) {
		return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "sourcePathHash (or sourcePath) query parameter must be 64 hexadecimal characters (SHA-256)")
	}

	if s.db == nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "database not available")
	}

	node, err := s.db.Reader.GetMediaNodeBySourcePathHash(ctx, &sourceHash)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return &AgentSourceStatusOutput{
				Body: AgentSourceStatusResult{Tracked: false},
			}, nil
		}
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "source path hash query failed", err)
	}

	return &AgentSourceStatusOutput{
		Body: AgentSourceStatusResult{
			Tracked:        true,
			NodeUUID:       node.NodeUuid,
			FilePath:       node.FilePath,
			IndexingStatus: node.IndexingStatus,
			LifecycleState: node.LifecycleState,
		},
	}, nil
}

// --- /api/v1/agent/telemetry ---

type AgentScratchStorageDTO struct {
	MountPath            string `json:"mountPath"`
	TotalBytes           int64  `json:"totalBytes"`
	FreeBytes            int64  `json:"freeBytes"`
	UsedBytes            int64  `json:"usedBytes"`
	MirrorsSizeBytes     int64  `json:"mirrorsSizeBytes"`
	RenderCacheSizeBytes int64  `json:"renderCacheSizeBytes"`
	ProxiesSizeBytes     int64  `json:"proxiesSizeBytes"`
	PrunableBytes        int64  `json:"prunableBytes"`
}

type AgentPruneStatsDTO struct {
	LastPruneTimestampUnix int64          `json:"lastPruneTimestampUnix"`
	LastReclaimedBytes     int64          `json:"lastReclaimedBytes"`
	LastPruneDurationMs    int64          `json:"lastPruneDurationMs"`
	PrunedItemCounts       map[string]int `json:"prunedItemCounts,omitempty"`
}

// AgentMobileTelemetryDTO is the optional `mobile` block a paired phone adds
// to its telemetry. Free/total/used space comes from the request's
// scratchStorage block. SafeToFree* is what the device believes it can free;
// Storage health never shows it as is: it caps it by what the server itself
// holds from the device with a server-computed hash (and by BackedUp*).
type AgentMobileTelemetryDTO struct {
	PendingQueueCount int64  `json:"pendingQueueCount" minimum:"0"`
	FailedQueueCount  int64  `json:"failedQueueCount" minimum:"0"`
	BackedUpBytes     int64  `json:"backedUpBytes" minimum:"0"`
	BackedUpCount     int64  `json:"backedUpCount" minimum:"0"`
	SafeToFreeBytes   int64  `json:"safeToFreeBytes" minimum:"0"`
	SafeToFreeCount   int64  `json:"safeToFreeCount" minimum:"0"`
	BatteryLevel      int64  `json:"batteryLevel" minimum:"0" maximum:"100"`
	IsCharging        bool   `json:"isCharging"`
	NetworkType       string `json:"networkType" enum:"wifi,cellular,none"`
}

type AgentTelemetryInput struct {
	Body struct {
		AgentID        string                   `json:"agentId" required:"true"`
		ClientVersion  string                   `json:"clientVersion,omitempty"`
		TimestampUnix  int64                    `json:"timestampUnix" required:"true"`
		ScratchStorage AgentScratchStorageDTO   `json:"scratchStorage"`
		PruneStats     *AgentPruneStatsDTO      `json:"pruneStats,omitempty"`
		Mobile         *AgentMobileTelemetryDTO `json:"mobile,omitempty"`
	}
}

type AgentTelemetryOutput struct {
	Body struct {
		OK                 bool  `json:"ok"`
		AcknowledgedAtUnix int64 `json:"acknowledgedAtUnix"`
	}
}

// handleAgentTelemetry receives, validates, persists, and acknowledges workstation scratch storage telemetry
// (capacity, used/free space, render caches, ingest mirrors, proxies, and reclaimed space).
// It updates the agent's latest snapshot in agent_scratch_telemetry and broadcasts an SSE nudge
// so connected web dashboards refresh real-time storage metrics immediately.
func (s *Server) handleAgentTelemetry(ctx context.Context, in *AgentTelemetryInput) (*AgentTelemetryOutput, error) {
	p, ok := auth.From(ctx)
	if !ok || p.Kind != auth.KindMachine {
		return nil, apierr.New(http.StatusForbidden, apierr.CodeAuthForbidden, "agent machine principal required")
	}
	// Same cross-check as handleAgentEvent: telemetry is upserted keyed on
	// agent_id, so without it a paired device could overwrite (or plant)
	// another device's dashboard row.
	if in.Body.AgentID != p.Name {
		return nil, apierr.New(http.StatusForbidden, apierr.CodeAgentIDMismatch, "agent id mismatch")
	}

	prunedCountsJSON := "{}"
	var lastPruneTimestampUnix, lastReclaimedBytes, lastPruneDurationMs int64
	if in.Body.PruneStats != nil {
		lastPruneTimestampUnix = in.Body.PruneStats.LastPruneTimestampUnix
		lastReclaimedBytes = in.Body.PruneStats.LastReclaimedBytes
		lastPruneDurationMs = in.Body.PruneStats.LastPruneDurationMs
		if in.Body.PruneStats.PrunedItemCounts != nil {
			if data, err := json.Marshal(in.Body.PruneStats.PrunedItemCounts); err == nil {
				prunedCountsJSON = string(data)
			}
		}
	}

	err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		if err := q.TouchDevicePairingSeen(ctx, in.Body.AgentID); err != nil {
			return err
		}
		kind := "WORKSTATION"
		if in.Body.Mobile != nil {
			kind = "PHONE"
		}
		if err := q.SetDevicePairingKind(ctx, sqlcgen.SetDevicePairingKindParams{AgentID: in.Body.AgentID, Kind: kind}); err != nil {
			return err
		}
		// A phone's report goes to its own table, so it never shows up as a
		// workstation scratch card.
		if m := in.Body.Mobile; m != nil {
			var charging int64
			if m.IsCharging {
				charging = 1
			}
			return q.UpsertAgentMobileTelemetry(ctx, sqlcgen.UpsertAgentMobileTelemetryParams{
				AgentID:           in.Body.AgentID,
				TimestampUnix:     in.Body.TimestampUnix,
				TotalBytes:        in.Body.ScratchStorage.TotalBytes,
				FreeBytes:         in.Body.ScratchStorage.FreeBytes,
				UsedBytes:         in.Body.ScratchStorage.UsedBytes,
				PendingQueueCount: m.PendingQueueCount,
				FailedQueueCount:  m.FailedQueueCount,
				BackedUpBytes:     m.BackedUpBytes,
				BackedUpCount:     m.BackedUpCount,
				SafeToFreeBytes:   m.SafeToFreeBytes,
				SafeToFreeCount:   m.SafeToFreeCount,
				BatteryLevel:      m.BatteryLevel,
				IsCharging:        charging,
				NetworkType:       m.NetworkType,
			})
		}
		_, err := q.UpsertAgentScratchTelemetry(ctx, sqlcgen.UpsertAgentScratchTelemetryParams{
			AgentID:                in.Body.AgentID,
			ClientVersion:          in.Body.ClientVersion,
			TimestampUnix:          in.Body.TimestampUnix,
			MountPath:              in.Body.ScratchStorage.MountPath,
			TotalBytes:             in.Body.ScratchStorage.TotalBytes,
			FreeBytes:              in.Body.ScratchStorage.FreeBytes,
			UsedBytes:              in.Body.ScratchStorage.UsedBytes,
			MirrorsSizeBytes:       in.Body.ScratchStorage.MirrorsSizeBytes,
			RenderCacheSizeBytes:   in.Body.ScratchStorage.RenderCacheSizeBytes,
			ProxiesSizeBytes:       in.Body.ScratchStorage.ProxiesSizeBytes,
			PrunableBytes:          in.Body.ScratchStorage.PrunableBytes,
			LastPruneTimestampUnix: lastPruneTimestampUnix,
			LastReclaimedBytes:     lastReclaimedBytes,
			LastPruneDurationMs:    lastPruneDurationMs,
			PrunedItemCounts:       prunedCountsJSON,
		})
		return err
	})
	if err != nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "persist agent telemetry", err)
	}

	if s.hub != nil {
		s.hub.Broadcast()
	}

	s.log.Info("received agent scratch telemetry",
		"agent_id", in.Body.AgentID,
		"client_version", in.Body.ClientVersion,
		"scratch_total_bytes", in.Body.ScratchStorage.TotalBytes,
		"scratch_free_bytes", in.Body.ScratchStorage.FreeBytes,
		"render_cache_bytes", in.Body.ScratchStorage.RenderCacheSizeBytes,
		"mirrors_bytes", in.Body.ScratchStorage.MirrorsSizeBytes,
		"proxies_bytes", in.Body.ScratchStorage.ProxiesSizeBytes,
		"prunable_bytes", in.Body.ScratchStorage.PrunableBytes,
	)

	out := &AgentTelemetryOutput{}
	out.Body.OK = true
	out.Body.AcknowledgedAtUnix = clock.Now().Unix()
	return out, nil
}

type agentScratchHealthDTO struct {
	AgentID                string         `json:"agentId"`
	Label                  string         `json:"label"`
	ClientVersion          string         `json:"clientVersion"`
	TimestampUnix          int64          `json:"timestampUnix"`
	MountPath              string         `json:"mountPath"`
	TotalBytes             int64          `json:"totalBytes"`
	FreeBytes              int64          `json:"freeBytes"`
	UsedBytes              int64          `json:"usedBytes"`
	MirrorsSizeBytes       int64          `json:"mirrorsSizeBytes"`
	RenderCacheSizeBytes   int64          `json:"renderCacheSizeBytes"`
	ProxiesSizeBytes       int64          `json:"proxiesSizeBytes"`
	PrunableBytes          int64          `json:"prunableBytes"`
	LastPruneTimestampUnix int64          `json:"lastPruneTimestampUnix"`
	LastReclaimedBytes     int64          `json:"lastReclaimedBytes"`
	LastPruneDurationMs    int64          `json:"lastPruneDurationMs"`
	PrunedItemCounts       map[string]int `json:"prunedItemCounts"`
	IsLowSpace             bool           `json:"isLowSpace"`
	IsCriticalSpace        bool           `json:"isCriticalSpace"`
	IsStale                bool           `json:"isStale"`
}

func toAgentScratchHealthDTO(t sqlcgen.ListAgentScratchTelemetryRow, nowUnix int64) agentScratchHealthDTO {
	counts := make(map[string]int)
	if t.PrunedItemCounts != "" && t.PrunedItemCounts != "{}" {
		_ = json.Unmarshal([]byte(t.PrunedItemCounts), &counts)
	}

	var isCritical, isLow bool
	if t.TotalBytes > 0 {
		isLow, isCritical = lowSpaceThreshold(uint64(max(t.FreeBytes, 0)), uint64(t.TotalBytes))
	}

	isStale := (nowUnix - t.TimestampUnix) > 86400

	return agentScratchHealthDTO{
		AgentID:                t.AgentID,
		Label:                  t.Label,
		ClientVersion:          t.ClientVersion,
		TimestampUnix:          t.TimestampUnix,
		MountPath:              t.MountPath,
		TotalBytes:             t.TotalBytes,
		FreeBytes:              t.FreeBytes,
		UsedBytes:              t.UsedBytes,
		MirrorsSizeBytes:       t.MirrorsSizeBytes,
		RenderCacheSizeBytes:   t.RenderCacheSizeBytes,
		ProxiesSizeBytes:       t.ProxiesSizeBytes,
		PrunableBytes:          t.PrunableBytes,
		LastPruneTimestampUnix: t.LastPruneTimestampUnix,
		LastReclaimedBytes:     t.LastReclaimedBytes,
		LastPruneDurationMs:    t.LastPruneDurationMs,
		PrunedItemCounts:       counts,
		IsLowSpace:             isLow,
		IsCriticalSpace:        isCritical,
		IsStale:                isStale,
	}
}

type ListAgentTelemetryOutput struct {
	Body struct {
		Agents []agentScratchHealthDTO `json:"agents"`
	}
}

func (s *Server) handleListAgentTelemetry(ctx context.Context, _ *struct{}) (*ListAgentTelemetryOutput, error) {
	rows, err := s.db.Reader.ListAgentScratchTelemetry(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("list agent telemetry", err)
	}
	nowUnix := clock.Now().Unix()
	out := &ListAgentTelemetryOutput{}
	out.Body.Agents = make([]agentScratchHealthDTO, len(rows))
	for i, r := range rows {
		out.Body.Agents[i] = toAgentScratchHealthDTO(r, nowUnix)
	}
	return out, nil
}

type DeleteAgentTelemetryInput struct {
	AgentID string `path:"agentId"`
}

type DeleteAgentTelemetryOutput struct {
	Body struct {
		OK bool `json:"ok"`
	}
}

func (s *Server) handleDeleteAgentTelemetry(ctx context.Context, in *DeleteAgentTelemetryInput) (*DeleteAgentTelemetryOutput, error) {
	err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.DeleteAgentScratchTelemetry(ctx, in.AgentID)
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("delete agent telemetry", err)
	}
	if s.hub != nil {
		s.hub.Broadcast()
	}
	out := &DeleteAgentTelemetryOutput{}
	out.Body.OK = true
	return out, nil
}

// --- /api/v1/storage-health ---

type storageLocationHealthDTO struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	RootPath  string `json:"rootPath"`
	Tier      string `json:"tier"`
	ReadOnly  bool   `json:"readOnly"`
	Prunable  bool   `json:"prunable"`
	IsActive  bool   `json:"isActive"`
	IsVirtual bool   `json:"isVirtual"`
	// Watch, Sweep, SweepIntervalSecs, and CacheTtlHours are the effective
	// (config.yaml, with any storageLocation.* app_settings override
	// applied) values -- all four are restart-required, see
	// docs/configuration.md's precedence section, so this can legitimately
	// differ from what's actually running until the next restart.
	Watch             bool `json:"watch"`
	Sweep             bool `json:"sweep"`
	SweepIntervalSecs int  `json:"sweepIntervalSecs"`
	CacheTtlHours     int  `json:"cacheTtlHours"`
	// WriteSidecars is the effective sidecar write-back mode, also merged
	// from an override. Unlike the four above it applies live: the sidecar
	// writer re-reads the override before its next write.
	WriteSidecars string `json:"writeSidecars"`
	// Disabled is sourced from an "enabled": false override row, distinct
	// from IsActive (which reflects whether storage.LoadGuard could
	// resolve the mount at startup) -- see the plan's "is_active is now
	// overloaded" note. An operator who disabled a location sees Disabled
	// immediately; IsActive only catches up on the next restart's seed.
	Disabled bool `json:"disabled"`
	// PendingRestart is true when this location's effective safe-field
	// values differ from the ones the running process seeded at boot --
	// an edit made since the last restart that the restart will apply.
	// Unlike OverriddenFields it clears once the restart has happened.
	// Without a boot snapshot (no settings store) it falls back to "has
	// any override".
	PendingRestart bool `json:"pendingRestart"`
	// OverriddenFields lists which of name/watch/sweep/sweepIntervalSecs/
	// cacheTtlHours/enabled/writeSidecars currently have a live
	// storageLocation.* override row -- the UI's only way to know whether
	// a "Reset to config" action on this location would do anything, since
	// every other field above already reports the merged effective value
	// with no per-field provenance.
	OverriddenFields     []string `json:"overriddenFields"`
	NodeCount            int64    `json:"nodeCount"`
	IndexedBytes         int64    `json:"indexedBytes"`
	TrashedBytes         int64    `json:"trashedBytes"`
	TotalBytes           uint64   `json:"totalBytes"`
	UsedBytes            uint64   `json:"usedBytes"`
	FreeBytes            uint64   `json:"freeBytes"`
	IsDegraded           bool     `json:"isDegraded"`
	DegradedMessage      *string  `json:"degradedMessage,omitempty"`
	WatcherBacklog       int      `json:"watcherBacklog"`
	WatcherDroppedEvents int64    `json:"watcherDroppedEvents"`
	// MaxConcurrentReads is the effective
	// storageLocations[].maxConcurrentReads cap on this location's hash-stage
	// reads, which is what the scan producer actually enforces through
	// pipeline.ReadLimiter. 0 means unlimited. Reported so an operator can
	// see the cap in force, not just the configured file.
	MaxConcurrentReads int `json:"maxConcurrentReads"`
	// WatcherRestartCount is how many times this location's watcher has
	// been restarted after dying; WatcherLastError is the error of its most
	// recent failed attempt. A location whose watcher is flapping shows a
	// non-zero count here, and the error that killed it.
	WatcherRestartCount int    `json:"watcherRestartCount"`
	WatcherLastError    string `json:"watcherLastError,omitempty"`
}

// storageQueueHealthDTO is the storage-health view of both ingest worker
// pools. It embeds ingestQueuesDTO, the same per-stage shape /api/v1/progress
// and /api/v1/jobs return, so the two endpoints cannot drift apart. A stage
// with no pool reports zeros (a probePool-less server runs probes inline on
// the hash worker), which is what lets the UI tell "hashing" from "probing"
// when one stage is the bottleneck.
type storageQueueHealthDTO struct {
	ingestQueuesDTO
	RunningScanJobs     int64 `json:"runningScanJobs"`
	WatcherBacklogTotal int   `json:"watcherBacklogTotal"`
	// HashBackfillBacklog counts live nodes the full hash policy wants a
	// full_hash on that have none yet (internal/hashbackfill, #740),
	// including ones waiting to retry. On Tier 3 each one blocks pruning
	// of its proxies and caches until the backfill has hashed it.
	HashBackfillBacklog int64 `json:"hashBackfillBacklog"`
}

// phoneTelemetryDTO is a phone's latest `mobile` report. Absent on a phone
// that has paired but never reported.
type phoneTelemetryDTO struct {
	TimestampUnix     int64  `json:"timestampUnix"`
	ReportedAtUnix    int64  `json:"reportedAtUnix"`
	TotalBytes        int64  `json:"totalBytes"`
	FreeBytes         int64  `json:"freeBytes"`
	UsedBytes         int64  `json:"usedBytes"`
	PendingQueueCount int64  `json:"pendingQueueCount"`
	FailedQueueCount  int64  `json:"failedQueueCount"`
	BackedUpBytes     int64  `json:"backedUpBytes"`
	BackedUpCount     int64  `json:"backedUpCount"`
	SafeToFreeBytes   int64  `json:"safeToFreeBytes"`
	SafeToFreeCount   int64  `json:"safeToFreeCount"`
	BatteryLevel      int64  `json:"batteryLevel"`
	IsCharging        bool   `json:"isCharging"`
	NetworkType       string `json:"networkType"`
}

// phoneHealthDTO is one paired phone on Storage health, keyed by the
// pairing (agentId + the label an operator gave it). 0 in a *Unix field
// means "never".
type phoneHealthDTO struct {
	AgentID        string             `json:"agentId"`
	Label          string             `json:"label"`
	PairedAtUnix   int64              `json:"pairedAtUnix"`
	LastSeenUnix   int64              `json:"lastSeenUnix"`
	LastUploadUnix int64              `json:"lastUploadUnix"`
	UploadCount    int64              `json:"uploadCount"`
	IsStale        bool               `json:"isStale"`
	Telemetry      *phoneTelemetryDTO `json:"telemetry,omitempty"`
}

// phoneStaleAfterSecs matches the workstation cards' 24 h stale rule.
const phoneStaleAfterSecs = 86400

func toPhoneHealthDTOs(pairings []sqlcgen.ListPhonePairingsRow, reports []sqlcgen.AgentMobileTelemetry, nowUnix int64) []phoneHealthDTO {
	byAgent := make(map[string]sqlcgen.AgentMobileTelemetry, len(reports))
	for _, r := range reports {
		byAgent[r.AgentID] = r
	}
	out := make([]phoneHealthDTO, len(pairings))
	for i, p := range pairings {
		d := phoneHealthDTO{
			AgentID:        p.AgentID,
			Label:          p.FriendlyLabel,
			PairedAtUnix:   p.PairedAt,
			LastSeenUnix:   p.LastSeenAt,
			LastUploadUnix: p.LastUploadAt,
			UploadCount:    p.UploadCount,
		}
		if r, ok := byAgent[p.AgentID]; ok {
			d.IsStale = nowUnix-r.ReportedAt > phoneStaleAfterSecs
			d.Telemetry = &phoneTelemetryDTO{
				TimestampUnix:     r.TimestampUnix,
				ReportedAtUnix:    r.ReportedAt,
				TotalBytes:        r.TotalBytes,
				FreeBytes:         r.FreeBytes,
				UsedBytes:         r.UsedBytes,
				PendingQueueCount: r.PendingQueueCount,
				FailedQueueCount:  r.FailedQueueCount,
				BackedUpBytes:     r.BackedUpBytes,
				BackedUpCount:     r.BackedUpCount,
				// The device's figure is a claim: cap it by what it says is
				// backed up and by what the server verified itself.
				SafeToFreeBytes: min(r.SafeToFreeBytes, r.BackedUpBytes, p.VerifiedBytes),
				SafeToFreeCount: min(r.SafeToFreeCount, r.BackedUpCount, p.VerifiedCount),
				BatteryLevel:    r.BatteryLevel,
				IsCharging:      r.IsCharging != 0,
				NetworkType:     r.NetworkType,
			}
		}
		out[i] = d
	}
	return out
}

// unreportedPairingDTO is an active pairing with no device_pairing_kind row,
// no scratch telemetry row and no mobile telemetry row. The server does not
// assume whether it is a workstation or a phone until its first report.
type unreportedPairingDTO struct {
	AgentID        string `json:"agentId"`
	Label          string `json:"label"`
	PairedAtUnix   int64  `json:"pairedAtUnix"`
	LastSeenUnix   int64  `json:"lastSeenUnix"`
	LastUploadUnix int64  `json:"lastUploadUnix"`
	UploadCount    int64  `json:"uploadCount"`
}

func toUnreportedPairingDTOs(pairings []sqlcgen.ListUnreportedPairingsRow) []unreportedPairingDTO {
	out := make([]unreportedPairingDTO, len(pairings))
	for i, p := range pairings {
		out[i] = unreportedPairingDTO{
			AgentID:        p.AgentID,
			Label:          p.FriendlyLabel,
			PairedAtUnix:   p.PairedAt,
			LastSeenUnix:   p.LastSeenAt,
			LastUploadUnix: p.LastUploadAt,
			UploadCount:    p.UploadCount,
		}
	}
	return out
}

type storageHealthDTO struct {
	Locations  []storageLocationHealthDTO `json:"locations"`
	Queues     storageQueueHealthDTO      `json:"queues"`
	Agents     []agentScratchHealthDTO    `json:"agents"`
	Phones     []phoneHealthDTO           `json:"phones"`
	Unreported []unreportedPairingDTO     `json:"unreported"`
}

type storageHealthOutput struct {
	Body storageHealthDTO
}

// statfsTimeout bounds how long handleStorageHealth waits on any single
// location's unix.Statfs call. A hung NFS/SMB mount makes Statfs block
// indefinitely with no cancellation mechanism of its own -- this is what
// stops one bad mount from hanging the whole /api/v1/storage-health
// response (and, transitively, delaying shutdown: httpServer.Shutdown
// waits for in-flight requests).
const statfsTimeout = 2 * time.Second

// statfsWithTimeout runs unix.Statfs on its own goroutine and returns a
// timeout error if it doesn't complete within timeout. The goroutine is
// NOT cancelled if the deadline is hit -- there is no way to interrupt a
// blocked Statfs syscall in Go, so a genuinely wedged mount leaks one
// goroutine per timed-out probe until it eventually unblocks (or the
// process exits). That is the acceptable trade-off here: a leaked
// goroutine on a rare, already-degraded mount is far better than every
// caller of this handler hanging until the mount recovers.
func statfsWithTimeout(path string, timeout time.Duration) (unix.Statfs_t, error) {
	return statfsWithTimeoutFn(unix.Statfs, path, timeout)
}

// statfsWithTimeoutFn is statfsWithTimeout with the syscall itself injected,
// so tests can force the timeout branch deterministically -- with a real
// syscall, racing a positive timeout against how fast Statfs happens to
// return is inherently flaky (CI's runner resolved a real local Statfs call
// fast enough to occasionally win even a 1ns timeout, which an earlier
// version of this test relied on). Substituting a stub that blocks forever
// makes the timeout branch win deterministically against any real,
// non-degenerate timeout instead.
func statfsWithTimeoutFn(statfs func(path string, buf *unix.Statfs_t) error, path string, timeout time.Duration) (unix.Statfs_t, error) {
	type result struct {
		stat unix.Statfs_t
		err  error
	}
	done := make(chan result, 1)
	go func() {
		var r result
		r.err = statfs(path, &r.stat)
		done <- r
	}()
	// time.NewTimer (not time.After) so the common success path can Stop
	// and release the timer immediately, rather than leaving it running
	// for the rest of statfsTimeout after every single successful probe.
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case r := <-done:
		return r.stat, r.err
	case <-timer.C:
		return unix.Statfs_t{}, fmt.Errorf("storage probe timed out after %s", timeout)
	}
}

// probeStorageLocationHealth fills the statfs-derived fields of each DTO
// concurrently, one goroutine per location, so N simultaneously-hung mounts
// add ~statfsTimeout to the total latency instead of N*statfsTimeout -- the
// exact worst case this endpoint is built to surface (an operator diagnosing
// a fleet of failing mounts) is where a sequential loop would be slowest.
// probe wraps the actual syscall (normally statfsWithTimeout, which bounds
// each call). Each goroutine writes only its own dtos[i], so the WaitGroup is
// the only shared state. On timeout it leaks its inner syscall goroutine
// (unblocked when the wedged mount recovers or the process exits), the same
// trade-off statfsWithTimeout already documents. dtos and locations must be
// parallel slices (same length, same order). Virtual locations skip statfs
// probes completely.
func probeStorageLocationHealth(dtos []storageLocationHealthDTO, locations []sqlcgen.StorageLocation, probe func(path string) (unix.Statfs_t, error)) {
	var wg sync.WaitGroup
	for i, loc := range locations {
		if loc.IsVirtual != 0 {
			dtos[i].IsVirtual = true
			dtos[i].IsDegraded = false
			continue
		}
		wg.Add(1)
		go func(i int, path string) {
			defer wg.Done()
			stat, err := probe(path)
			dto := &dtos[i]
			if err != nil {
				dto.IsDegraded = true
				msg := err.Error()
				dto.DegradedMessage = &msg
				return
			}
			bsize := uint64(stat.Bsize)
			dto.TotalBytes = stat.Blocks * bsize
			dto.FreeBytes = stat.Bavail * bsize
			if stat.Blocks >= stat.Bfree {
				dto.UsedBytes = (stat.Blocks - stat.Bfree) * bsize
			}
		}(i, loc.RootPath)
	}
	wg.Wait()
}

func (s *Server) handleStorageHealth(ctx context.Context, _ *struct{}) (*storageHealthOutput, error) {
	out := &storageHealthOutput{}

	var locations []sqlcgen.StorageLocation
	var counts []sqlcgen.ListNodeCountsByLocationRow
	var rawAgents []sqlcgen.ListAgentScratchTelemetryRow
	var phonePairings []sqlcgen.ListPhonePairingsRow
	var phoneReports []sqlcgen.AgentMobileTelemetry
	var unreportedPairings []sqlcgen.ListUnreportedPairingsRow
	var runningJobs, hashBackfillBacklog int64
	fullHashPolicy := s.hashPolicy
	if fullHashPolicy == "" {
		fullHashPolicy = hashbackfill.DefaultPolicy
		if cfg := s.cfg(); cfg != nil {
			fullHashPolicy = cfg.Workers.FullHashPolicy
		}
	}

	err := s.db.ReadTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		locations, err = q.ListStorageLocations(ctx)
		if err != nil {
			return err
		}
		counts, err = q.ListNodeCountsByLocation(ctx)
		if err != nil {
			return err
		}
		rawAgents, err = q.ListAgentScratchTelemetry(ctx)
		if err != nil {
			return err
		}
		phonePairings, err = q.ListPhonePairings(ctx)
		if err != nil {
			return err
		}
		phoneReports, err = q.ListAgentMobileTelemetry(ctx)
		if err != nil {
			return err
		}
		unreportedPairings, err = q.ListUnreportedPairings(ctx)
		if err != nil {
			return err
		}
		runningJobs, err = q.CountRunningScanJobs(ctx)
		if err != nil || hashbackfill.Disabled(fullHashPolicy) {
			return err
		}
		hashBackfillBacklog, err = q.CountHashBackfillBacklog(ctx, hashbackfill.AllTiers(fullHashPolicy))
		return err
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("fetch storage health metrics", err)
	}

	countMap := make(map[int64]sqlcgen.ListNodeCountsByLocationRow, len(counts))
	for _, c := range counts {
		countMap[c.StorageLocationID] = c
	}

	overrides, err := settings.LoadStorageLocationOverrides(ctx, s.db.Reader)
	if err != nil {
		return nil, huma.Error500InternalServerError("load storage location overrides", err)
	}

	var watcherTotalBacklog int
	watcherMap := make(map[int64]pipeline.WatcherLocationHealth)
	if s.watcher != nil {
		for _, wh := range s.watcher.Health() {
			watcherMap[wh.LocationID] = wh
			watcherTotalBacklog += wh.BacklogLen
		}
	}
	// Watch/Sweep/SweepIntervalSecs are never persisted to storage_locations
	// (see config.StorageLocation's doc comment) -- their config.yaml value
	// only exists in the live resolved config, keyed here by rootPath so it
	// can be merged with each DB row below the same way
	// settings.ResolveStorageLocations merges it at boot.
	baseByRootPath := make(map[string]config.StorageLocation)
	if cfg := s.cfg(); cfg != nil {
		for _, loc := range cfg.StorageLocations {
			baseByRootPath[loc.RootPath] = loc
		}
	}

	dtos := make([]storageLocationHealthDTO, len(locations))
	for i, loc := range locations {
		base := baseByRootPath[loc.RootPath] // zero value if config.yaml no longer lists it
		prunable := loc.Prunable == 1
		ov := overrides[loc.RootPath] // zero value (no override) when absent
		// The display merge uses the same rule as ResolveStorageLocations
		// (settings.EffectiveStorageLocation), with two deliberate
		// differences. prunable comes from the DB row. The name falls back
		// to the DB row's (last-seeded) name, not base.Name: unlike
		// ResolveStorageLocations, which feeds the seeder and rightly drops
		// a rootPath config.yaml no longer lists, display should still show
		// something sensible for a location whose row survives after its
		// config.yaml entry was removed.
		displayBase := base
		displayBase.Name = loc.Name
		eff, _ := settings.EffectiveStorageLocation(displayBase, ov, prunable)
		overriddenFields := make([]string, 0)
		if ov.Name != nil {
			overriddenFields = append(overriddenFields, "name")
		}
		if ov.Watch != nil {
			overriddenFields = append(overriddenFields, "watch")
		}
		if ov.Sweep != nil {
			overriddenFields = append(overriddenFields, "sweep")
		}
		if ov.SweepIntervalSecs != nil {
			overriddenFields = append(overriddenFields, "sweepIntervalSecs")
		}
		if ov.CacheTTLHours != nil {
			overriddenFields = append(overriddenFields, "cacheTtlHours")
		}
		if ov.Enabled != nil {
			overriddenFields = append(overriddenFields, "enabled")
		}
		if ov.WriteSidecars != nil {
			overriddenFields = append(overriddenFields, "writeSidecars")
		}
		// pendingRestart compares the boot-time override set with the
		// current one through the same merge, so an override that was set
		// and then unset again, or set to the value config.yaml already
		// has, doesn't count as pending. Both sides use base as is (name
		// from config.yaml); only the difference between them matters.
		pendingRestart := len(overriddenFields) > 0
		if s.settingsStore != nil {
			if boot, ok := s.settingsStore.BootStorageLocationOverrides(); ok {
				atBoot, _ := settings.EffectiveStorageLocation(base, boot[loc.RootPath], prunable)
				now, _ := settings.EffectiveStorageLocation(base, ov, prunable)
				// writeSidecars applies live (the sidecar writer reads the
				// override before its next write), so it is not something a
				// restart would apply and must not raise the chip.
				atBoot.WriteSidecars, now.WriteSidecars = "", ""
				pendingRestart = atBoot != now
			}
		}
		var watcherBacklog int
		var watcherDropped int64
		var watcherRestarts int
		var watcherLastError string
		if wh, ok := watcherMap[loc.ID]; ok {
			watcherBacklog = wh.BacklogLen
			watcherDropped = wh.DroppedEvents
			watcherRestarts = wh.RestartCount
			watcherLastError = wh.LastError
		}
		dtos[i] = storageLocationHealthDTO{
			ID:                   loc.ID,
			Name:                 eff.Name,
			RootPath:             loc.RootPath,
			Tier:                 loc.Tier,
			ReadOnly:             loc.ReadOnly == 1,
			Prunable:             loc.Prunable == 1,
			IsActive:             loc.IsActive == 1,
			IsVirtual:            loc.IsVirtual == 1,
			Watch:                eff.Watch,
			Sweep:                eff.Sweep,
			SweepIntervalSecs:    eff.SweepIntervalSecs,
			CacheTtlHours:        eff.CacheTTLHours,
			WriteSidecars:        eff.WriteSidecars,
			Disabled:             eff.Disabled,
			OverriddenFields:     overriddenFields,
			PendingRestart:       pendingRestart,
			NodeCount:            countMap[loc.ID].NodeCount,
			IndexedBytes:         countMap[loc.ID].IndexedBytes,
			TrashedBytes:         countMap[loc.ID].TrashedBytes,
			WatcherBacklog:       watcherBacklog,
			WatcherDroppedEvents: watcherDropped,
			MaxConcurrentReads:   s.readLimiter.Limit(loc.ID),
			WatcherRestartCount:  watcherRestarts,
			WatcherLastError:     watcherLastError,
		}
	}
	// Probe every location's root path concurrently (see
	// probeStorageLocationHealth) so a fleet of hung mounts adds ~statfsTimeout
	// to the total latency, not len(locations)*statfsTimeout.
	probeStorageLocationHealth(dtos, locations, func(path string) (unix.Statfs_t, error) {
		return statfsWithTimeout(path, statfsTimeout)
	})
	out.Body.Locations = dtos

	nowUnix := clock.Now().Unix()
	out.Body.Agents = make([]agentScratchHealthDTO, len(rawAgents))
	for i, a := range rawAgents {
		out.Body.Agents[i] = toAgentScratchHealthDTO(a, nowUnix)
	}
	out.Body.Phones = toPhoneHealthDTOs(phonePairings, phoneReports, nowUnix)
	out.Body.Unreported = toUnreportedPairingDTOs(unreportedPairings)

	// Report both ingest stages: the hash pool (file I/O) and, when wired,
	// the probe pool (exiftool/ffprobe/perceptual hashes). A scan whose
	// bottleneck is the probe stage shows its depth here instead of looking
	// idle because the hash pool happens to be empty.
	out.Body.Queues = storageQueueHealthDTO{
		ingestQueuesDTO:     queueDepths(s.pool, s.probePool),
		RunningScanJobs:     runningJobs,
		WatcherBacklogTotal: watcherTotalBacklog,
		HashBackfillBacklog: hashBackfillBacklog,
	}

	return out, nil
}

// --- /api/v1/storage-health/locations/{id}/stats ---

const thumbSizeCacheTTL = 10 * time.Minute

type thumbSizeCache struct {
	mu         sync.Mutex
	hasValue   bool
	bytes      int64
	measuredAt time.Time
}

type storageLocationStatsInput struct {
	ID int64 `path:"id"`
}

type storageLocationKindStatsDTO struct {
	Kind  string `json:"kind"`
	Count int64  `json:"count"`
	Bytes int64  `json:"bytes"`
}

type storageLocationLifecycleStatsDTO struct {
	Count int64 `json:"count"`
	Bytes int64 `json:"bytes"`
}

type storageLocationLargestFileDTO struct {
	NodeID   int64  `json:"nodeId"`
	FileName string `json:"fileName"`
	Bytes    int64  `json:"bytes"`
}

type storageServerDataStatsDTO struct {
	DatabaseBytes    int64 `json:"databaseBytes"`
	ThumbnailBytes   int64 `json:"thumbnailBytes"`
	ThumbnailBytesAt int64 `json:"thumbnailBytesAt"`
}

type storageLocationStatsDTO struct {
	Kinds        []storageLocationKindStatsDTO    `json:"kinds"`
	Missing      storageLocationLifecycleStatsDTO `json:"missing"`
	Trashed      storageLocationLifecycleStatsDTO `json:"trashed"`
	LargestFiles []storageLocationLargestFileDTO  `json:"largestFiles"`
	ServerData   storageServerDataStatsDTO        `json:"serverData"`
}

type storageLocationStatsOutput struct {
	Body storageLocationStatsDTO
}

func (s *Server) handleStorageLocationStats(ctx context.Context, in *storageLocationStatsInput) (*storageLocationStatsOutput, error) {
	var extRows []sqlcgen.ListLiveExtStatsByLocationRow
	var lifecycleStats sqlcgen.GetLifecycleSizeStatsByLocationRow
	var largestRows []sqlcgen.ListLargestLiveNodesByLocationRow

	err := s.db.ReadTx(ctx, func(q *sqlcgen.Queries) error {
		if _, err := q.GetStorageLocationByID(ctx, in.ID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("storage location not found")
			}
			return huma.Error500InternalServerError("get storage location", err)
		}
		var err error
		extRows, err = q.ListLiveExtStatsByLocation(ctx, in.ID)
		if err != nil {
			return huma.Error500InternalServerError("list extension stats", err)
		}
		lifecycleStats, err = q.GetLifecycleSizeStatsByLocation(ctx, in.ID)
		if err != nil {
			return huma.Error500InternalServerError("get lifecycle size stats", err)
		}
		largestRows, err = q.ListLargestLiveNodesByLocation(ctx, in.ID)
		if err != nil {
			return huma.Error500InternalServerError("list largest live nodes", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	byKind := make(map[string]storageLocationKindStatsDTO, len(mediatype.KindOrder))
	for _, row := range extRows {
		k := mediatype.Kind(row.FileExt)
		cur := byKind[k]
		cur.Kind = k
		cur.Count += row.NodeCount
		cur.Bytes += row.TotalBytes
		byKind[k] = cur
	}
	kinds := make([]storageLocationKindStatsDTO, 0, len(byKind))
	for _, k := range mediatype.KindOrder {
		if entry, ok := byKind[k]; ok && entry.Count > 0 {
			kinds = append(kinds, entry)
		}
	}

	largestFiles := make([]storageLocationLargestFileDTO, len(largestRows))
	for i, r := range largestRows {
		largestFiles[i] = storageLocationLargestFileDTO{
			NodeID:   r.ID,
			FileName: r.FileName,
			Bytes:    r.SizeBytes,
		}
	}

	thumbBytes, thumbAt := s.measureThumbnailBytes()

	return &storageLocationStatsOutput{
		Body: storageLocationStatsDTO{
			Kinds: kinds,
			Missing: storageLocationLifecycleStatsDTO{
				Count: lifecycleStats.MissingCount,
				Bytes: lifecycleStats.MissingBytes,
			},
			Trashed: storageLocationLifecycleStatsDTO{
				Count: lifecycleStats.TrashedCount,
				Bytes: lifecycleStats.TrashedBytes,
			},
			LargestFiles: largestFiles,
			ServerData: storageServerDataStatsDTO{
				DatabaseBytes:    s.measureDatabaseBytes(),
				ThumbnailBytes:   thumbBytes,
				ThumbnailBytesAt: thumbAt.Unix(),
			},
		},
	}, nil
}

func (s *Server) measureDatabaseBytes() int64 {
	cfg := s.cfg()
	if cfg == nil || cfg.Database.Path == "" || cfg.Database.Path == ":memory:" {
		return 0
	}
	var total int64
	for _, path := range []string{
		cfg.Database.Path,
		cfg.Database.Path + "-wal",
		cfg.Database.Path + "-shm",
	} {
		if info, err := os.Stat(path); err == nil {
			total += info.Size()
		}
	}
	return total
}

func (s *Server) measureThumbnailBytes() (int64, time.Time) {
	var cacheDir string
	if cfg := s.cfg(); cfg != nil {
		cacheDir = cfg.Thumbnails.CacheDir
	}

	s.thumbSizeCache.mu.Lock()
	defer s.thumbSizeCache.mu.Unlock()

	now := clock.Now()
	if s.thumbSizeCache.hasValue && now.Sub(s.thumbSizeCache.measuredAt) < thumbSizeCacheTTL && now.Sub(s.thumbSizeCache.measuredAt) >= 0 {
		return s.thumbSizeCache.bytes, s.thumbSizeCache.measuredAt
	}

	var total int64
	if cacheDir != "" {
		_ = filepath.WalkDir(cacheDir, func(_ string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			if info.Mode().IsRegular() {
				total += info.Size()
			}
			return nil
		})
	}

	s.thumbSizeCache.bytes = total
	s.thumbSizeCache.measuredAt = now
	s.thumbSizeCache.hasValue = true
	return total, now
}

// --- /api/v1/prune ---

type pruneCandidateDTO struct {
	NodeID    int64  `json:"nodeId"`
	FilePath  string `json:"filePath"`
	SizeBytes int64  `json:"sizeBytes"`
	Purged    bool   `json:"purged"`
	Error     string `json:"error,omitempty"`
}

type PruneInput struct {
	Body struct {
		StorageLocationID int64 `json:"storageLocationId"`
		// NodeIDs, if non-empty, narrows the plan to exactly these nodes --
		// backs the per-asset [Purge Cache] action. Empty means "every
		// eligible node on the location".
		NodeIDs []int64 `json:"nodeIds,omitempty"`
		// Execute defaults to false (the JSON zero value) deliberately --
		// an empty request body must plan, never purge. A real purge
		// requires the caller to set this explicitly.
		Execute bool `json:"execute,omitempty"`
	}
}

type PruneOutput struct {
	Body struct {
		Executed   bool                `json:"executed"`
		Candidates []pruneCandidateDTO `json:"candidates"`
	}
}

// handlePrune plans -- and, if Execute is set, runs -- a TTL cache purge
// for one storage location (#61). Dry-run (Execute=false, the default)
// only ever reads: it resolves the location's configured cacheTtlHours,
// asks internal/prune.Plan for every eligible node, and returns the
// candidate list with purged=false and no error. Execute=true additionally
// runs internal/prune.Execute, which is the second (and last) real
// production caller of storage.Guard.Remove -- every deletion still
// resolves through Guard.CheckWrite first, so a symlink from this
// (Tier-1-only, schema-enforced) location into Tier 3 is refused before
// any syscall, the same defense storage.TestSymlinkEscapeRefused proves
// for every other Guard caller.
//
// A non-prunable location returns zero candidates (200), not a 422 --
// deliberately the same "never eligible" response shape as a prunable
// location with no cacheTtlHours configured, both below. This is what lets
// AssetDetailPage's per-asset [Purge Cache] control (which has no way to
// know a given asset's location tier/prunable flag up front, unlike
// StorageHealthPage's per-location control, which gates on loc.prunable
// before ever calling this endpoint) report "not eligible" uniformly
// instead of surfacing a location-tier implementation detail as an error.
func (s *Server) handlePrune(ctx context.Context, in *PruneInput) (*PruneOutput, error) {
	if !s.cfg().Pruning.Enabled {
		return nil, huma.Error409Conflict("pruning is disabled by server configuration", nil)
	}
	loc, err := s.db.Reader.GetStorageLocationByID(ctx, in.Body.StorageLocationID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("storage location not found")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("get storage location", err)
	}
	out := &PruneOutput{}
	out.Body.Candidates = []pruneCandidateDTO{}
	if loc.Prunable == 0 {
		return out, nil
	}

	// cache_ttl_hours is a persisted column (#238) -- read straight off the
	// DB row instead of re-joining the live config by root_path. That
	// re-join used to silently orphan a location's TTL whenever its
	// rootPath was edited in config: the old row deactivates (M6's
	// self-heal) and a new row appears with a different root_path, so
	// nothing matched the old config entry until the strings lined up
	// again, with no error or warning.
	ttlHours := int(loc.CacheTtlHours)
	if ttlHours <= 0 {
		// prunable=true with no configured TTL means "never eligible" --
		// not a config error, just nothing to plan.
		return out, nil
	}
	cutoffUnix := clock.Now().Add(-time.Duration(ttlHours) * time.Hour).Unix()

	candidates, err := prune.Plan(ctx, s.db.Reader, loc.ID, cutoffUnix)
	if err != nil {
		return nil, huma.Error500InternalServerError("plan prune", err)
	}

	if len(in.Body.NodeIDs) > 0 {
		want := make(map[int64]bool, len(in.Body.NodeIDs))
		for _, id := range in.Body.NodeIDs {
			want[id] = true
		}
		filtered := candidates[:0]
		for _, c := range candidates {
			if want[c.NodeID] {
				filtered = append(filtered, c)
			}
		}
		candidates = filtered
	}

	if !in.Body.Execute {
		for _, c := range candidates {
			out.Body.Candidates = append(out.Body.Candidates, pruneCandidateDTO{
				NodeID: c.NodeID, FilePath: c.FilePath, SizeBytes: c.SizeBytes,
			})
		}
		return out, nil
	}

	if s.guard == nil {
		return nil, huma.Error500InternalServerError("purge requested but no storage guard is configured", nil)
	}
	results := prune.Execute(ctx, s.db, s.guard, candidates, cutoffUnix)
	out.Body.Executed = true
	for _, r := range results {
		dto := pruneCandidateDTO{NodeID: r.NodeID, FilePath: r.FilePath, SizeBytes: r.SizeBytes, Purged: r.Purged}
		if r.Err != nil {
			dto.Error = r.Err.Error()
		}
		out.Body.Candidates = append(out.Body.Candidates, dto)
	}
	if s.hub != nil {
		s.hub.Broadcast()
	}
	if s.audit != nil {
		purged := 0
		for _, r := range results {
			if r.Purged {
				purged++
			}
		}
		details := map[string]any{
			"storageLocationId":   loc.ID,
			"storageLocationName": loc.Name,
			"planned":             len(results),
			"purged":              purged,
			"cutoffUnix":          cutoffUnix,
		}
		if err := s.audit.WriteActorAudit(ctx, principalFromCtx(ctx), auditPkg.EventPruneExecuted, "storage_location", loc.Name, details); err != nil {
			s.log.Warn("audit: prune.executed write failed", "err", err)
		}
	}
	return out, nil
}

// --- /api/v1/audit ---

// AuditInput is the merged audit read query. The activity/login split
// mirrors the two underlying tables: actor_audit (cross-cutting admin
// event log) and login_audit (PR #407's local-auth login/reset log).
// type=login is only meaningful in local-auth deployments (it reads the
// login_audit table that PR #407 ships) -- forward-only deployments
// never write to it and a login query there returns an empty page.
type AuditInput struct {
	Type         string `query:"type" default:"activity" enum:"activity,login"`
	ActorUserID  int64  `query:"actorUserId" default:"0"`
	Event        string `query:"event"`
	ResourceType string `query:"resourceType"`
	ResourceID   string `query:"resourceId"`
	SinceUnix    int64  `query:"sinceUnix" default:"0"`
	UntilUnix    int64  `query:"untilUnix" default:"0"`
	Limit        int64  `query:"limit" default:"50" minimum:"1" maximum:"200"`
	Offset       int64  `query:"offset" default:"0" minimum:"0"`
}

type auditEntryOut struct {
	ID           int64  `json:"id"`
	Source       string `json:"source"`
	ActorUserID  *int64 `json:"actorUserId,omitempty"`
	ActorKind    string `json:"actorKind"`
	ActorName    string `json:"actorName"`
	Event        string `json:"event"`
	ResourceType string `json:"resourceType,omitempty"`
	ResourceID   string `json:"resourceId,omitempty"`
	DetailsJSON  string `json:"detailsJson,omitempty"`
	CreatedAt    int64  `json:"createdAt"`
	// AuthProvider, PatID and PatName are set on activity rows.
	// Login rows leave them empty. PatID is null when no token acted
	// (omitempty would drop the key; the activity contract is null).
	AuthProvider string `json:"authProvider,omitempty"`
	PatID        *int64 `json:"patId"`
	PatName      string `json:"patName,omitempty"`
}

type AuditOutput struct {
	Body struct {
		Entries []auditEntryOut `json:"entries"`
		Total   int64           `json:"total"`
	}
}

// handleAudit is the merged actor_audit + login_audit read endpoint.
// Returns 503 when no audit service is wired (every existing test).
// The merge is in Go: actor_audit comes from internal/audit; login_audit
// comes from internal/auth/users (PR #407). Newest-first, capped at 200.
//
// Admin-gated: login_audit exposes usernames, IPs, and user-agents; the
// merged view also includes every actor_audit row. Same stricter check
// as /api/v1/settings (#276) -- an unauthenticated reader or a machine
// principal must never see either side.
func (s *Server) handleAudit(ctx context.Context, in *AuditInput) (*AuditOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	if s.audit == nil {
		return nil, huma.Error503ServiceUnavailable("audit service not configured")
	}
	var entries []auditEntryOut
	var total int64

	switch in.Type {
	case "activity":
		filter := auditPkg.Filter{}
		if in.ActorUserID > 0 {
			filter.ActorUserID = sql.NullInt64{Int64: in.ActorUserID, Valid: true}
		}
		if in.Event != "" {
			filter.Event = in.Event
		}
		if in.ResourceType != "" {
			filter.ResourceType = in.ResourceType
		}
		if in.ResourceID != "" {
			filter.ResourceID = in.ResourceID
		}
		if in.SinceUnix > 0 {
			filter.SinceUnix = sql.NullInt64{Int64: in.SinceUnix, Valid: true}
		}
		if in.UntilUnix > 0 {
			filter.UntilUnix = sql.NullInt64{Int64: in.UntilUnix, Valid: true}
		}
		rows, n, err := s.audit.ListActivity(ctx, filter, in.Limit, in.Offset)
		if err != nil {
			return nil, huma.Error500InternalServerError("list activity audit", err)
		}
		entries = make([]auditEntryOut, len(rows))
		for i, r := range rows {
			out := auditEntryOut{
				ID:        r.ID,
				Source:    "actor_audit",
				ActorKind: r.ActorKind,
				ActorName: r.ActorName,
				Event:     r.Event,
				CreatedAt: r.CreatedAt,
			}
			if r.ActorUserID.Valid {
				v := r.ActorUserID.Int64
				out.ActorUserID = &v
			}
			if r.ResourceID.Valid {
				out.ResourceID = r.ResourceID.String
				out.ResourceType = r.ResourceType
			}
			out.DetailsJSON = r.DetailsJSON
			if r.AuthProvider.Valid {
				out.AuthProvider = r.AuthProvider.String
			}
			if r.PatID.Valid {
				v := r.PatID.Int64
				out.PatID = &v
			}
			if r.PatName.Valid {
				out.PatName = r.PatName.String
			}
			entries[i] = out
		}
		total = n

	case "login":
		// login_audit lives in internal/auth/users (PR #407). Read it
		// directly through the same DB handle the audit package uses.
		rows, n, err := s.listLoginAudit(ctx, in)
		if err != nil {
			return nil, huma.Error500InternalServerError("list login audit", err)
		}
		entries = rows
		total = n

	default:
		return nil, huma.Error400BadRequest("type must be 'activity' or 'login'")
	}

	out := &AuditOutput{}
	out.Body.Entries = entries
	out.Body.Total = total
	return out, nil
}

// marshalLoginDetails builds the login_audit details JSON safely.
// Client-controlled fields (IP, UserAgent) are json.Marshal'd to prevent
// injection of quotes or backslashes that would break the JSON envelope.
func marshalLoginDetails(ip, userAgent string) string {
	type loginDetails struct {
		IP        string `json:"ip"`
		UserAgent string `json:"userAgent"`
	}
	b, err := json.Marshal(loginDetails{IP: ip, UserAgent: userAgent})
	if err != nil {
		return "{}"
	}
	return string(b)
}

// listLoginAudit reads login_audit directly through the db.Reader.
// Lives in this file rather than internal/audit because login_audit
// is owned by internal/auth/users (PR #407) -- this is the read side
// of the merged /api/v1/audit route.
// loginAuditResourceType is the resourceType every login_audit entry is
// reported under on /api/v1/audit?type=login.
const loginAuditResourceType = "login_source"

func (s *Server) listLoginAudit(ctx context.Context, in *AuditInput) ([]auditEntryOut, int64, error) {
	limit := in.Limit
	if limit > 200 {
		limit = 200
	}
	// The same filters the activity stream takes, mapped onto the
	// login_audit columns each entry is displayed from (see the DTO
	// mapping below): event = outcome, resourceId = source, actor =
	// user_id. Every login entry's resourceType is "login_source", so
	// any other resourceType matches nothing.
	if in.ResourceType != "" && in.ResourceType != loginAuditResourceType {
		return []auditEntryOut{}, 0, nil
	}
	var userID, outcome, source, since, until any
	if in.ActorUserID > 0 {
		userID = in.ActorUserID
	}
	if in.Event != "" {
		outcome = in.Event
	}
	if in.ResourceID != "" {
		source = in.ResourceID
	}
	if in.SinceUnix > 0 {
		since = in.SinceUnix
	}
	if in.UntilUnix > 0 {
		until = in.UntilUnix
	}
	rows, err := s.db.Reader.ListLoginAudit(ctx, sqlcgen.ListLoginAuditParams{
		Limit:     limit,
		Offset:    in.Offset,
		UserID:    userID,
		Outcome:   outcome,
		Source:    source,
		SinceUnix: since,
		UntilUnix: until,
	})
	if err != nil {
		return nil, 0, err
	}
	total, err := s.db.Reader.CountLoginAudit(ctx, sqlcgen.CountLoginAuditParams{
		UserID:    userID,
		Outcome:   outcome,
		Source:    source,
		SinceUnix: since,
		UntilUnix: until,
	})
	if err != nil {
		return nil, 0, err
	}
	out := make([]auditEntryOut, len(rows))
	for i, r := range rows {
		e := auditEntryOut{
			ID:           r.ID,
			Source:       "login_audit",
			ActorKind:    "user",
			Event:        r.Outcome,
			ResourceType: loginAuditResourceType,
			ResourceID:   r.Source,
			ActorName:    r.UsernamePresented,
			DetailsJSON:  marshalLoginDetails(r.Ip, r.UserAgent),
			CreatedAt:    r.CreatedAt,
		}
		if r.UserID.Valid {
			v := r.UserID.Int64
			e.ActorUserID = &v
		}
		out[i] = e
	}
	return out, total, nil
}

// --- /api/v1/users ---

// ListUsersInput backs GET /api/v1/users. The route is admin-only and
// used by the pairing UI's "Owned by" selector + the attribution
// column filter ("uploaded by") on the assets list.
type ListUsersInput struct {
	Limit  int64 `query:"limit" default:"50" minimum:"1" maximum:"200"`
	Offset int64 `query:"offset" default:"0" minimum:"0"`
	// Q is a case-insensitive substring match on username or email, so
	// the Users page searches the whole table, not just the loaded page.
	Q string `query:"q" maxLength:"256"`
	// IDs restricts the result to these user ids (comma-separated). The
	// asset list passes the uploader ids on its current page, so the
	// "Uploaded by" column resolves names on every page rather than only
	// for users that happen to fall in the first page of /users.
	IDs []int64 `query:"ids" maxItems:"200"`
}

type attributionUserDTO struct {
	ID           int64  `json:"id"`
	AuthProvider string `json:"authProvider"`
	ExternalUID  string `json:"externalUid"`
	Username     string `json:"username"`
	Email        string `json:"email,omitempty"`
	CreatedAt    int64  `json:"createdAt"`
	LastSeenAt   int64  `json:"lastSeenAt"`
	IsAdmin      bool   `json:"isAdmin"`
	Source       string `json:"source"`
	DisabledAt   *int64 `json:"disabledAt,omitempty"`
	MfaEnabled   bool   `json:"mfaEnabled"`
}

type ListUsersOutput struct {
	Body struct {
		Users []attributionUserDTO `json:"users"`
		Total int64                `json:"total"`
	}
}

// handleListUsers is the admin-only read endpoint for the users
// attribution table. Used by the pairing UI's "Owned by" selector,
// the SPA's "Uploaded by" filter on /assets, and the Admin Users UI. Returns 503 when the
// attribution service hasn't been wired (every existing test).
//
// Admin-gated: every row carries the stable external_uid (Authentik's
// per-user id) and the optional email; that's the directory you'd want
// to keep private in any non-solo deployment.
func (s *Server) handleListUsers(ctx context.Context, in *ListUsersInput) (*ListUsersOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	if s.attribution == nil {
		return nil, huma.Error503ServiceUnavailable("attribution service not configured")
	}
	nameQuery := nameQueryParam(in.Q)
	var idsJSON sql.NullString
	if len(in.IDs) > 0 {
		b, err := json.Marshal(in.IDs)
		if err != nil {
			return nil, huma.Error500InternalServerError("encode user ids", err)
		}
		idsJSON = sql.NullString{String: string(b), Valid: true}
	}
	rows, err := s.db.Reader.ListUsers(ctx, sqlcgen.ListUsersParams{
		Limit:     in.Limit,
		Offset:    in.Offset,
		NameQuery: nameQuery,
		IdsJson:   idsJSON,
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("list users", err)
	}
	total, err := s.db.Reader.CountUsersFiltered(ctx, sqlcgen.CountUsersFilteredParams{
		NameQuery: nameQuery,
		IdsJson:   idsJSON,
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("count users", err)
	}
	out := &ListUsersOutput{}
	out.Body.Users = make([]attributionUserDTO, len(rows))
	for i, r := range rows {
		u := attributionUserDTO{
			ID:           r.ID,
			AuthProvider: r.AuthProvider,
			ExternalUID:  r.ExternalUid,
			Username:     r.Username,
			CreatedAt:    r.CreatedAt,
			LastSeenAt:   r.LastSeenAt,
			IsAdmin:      r.IsAdmin == 1,
			Source:       r.Source,
			MfaEnabled:   r.MfaEnabled == 1,
		}
		if r.Email.Valid {
			u.Email = r.Email.String
		}
		if r.DisabledAt.Valid {
			v := r.DisabledAt.Int64
			u.DisabledAt = &v
		}
		out.Body.Users[i] = u
	}
	out.Body.Total = total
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

// thumbStamp is thumbUpdatedAt for rows that carry only the two columns.
func thumbStamp(thumbVersion string, updatedAt int64) int64 {
	if thumbVersion == "" {
		return 0
	}
	return updatedAt
}
