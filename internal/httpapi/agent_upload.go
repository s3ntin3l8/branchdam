package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/s3ntin3l8/branchdam/internal/apierr"
	"github.com/s3ntin3l8/branchdam/internal/auth"
)

// agentUploadHeaders names the request headers POST /api/v1/agent/upload
// reads (the body is the raw file). One struct so the handler and the
// contract fixture (docs/contract/fixtures/upload_request_headers.json)
// can't disagree.
var agentUploadHeaders = struct {
	Filename         string
	CameraModel      string
	Blake3Hash       string
	SourcePathHash   string
	CaptureTimestamp string
	StorageLocation  string
	SourceFolder     string
}{
	Filename:         "X-Filename",
	CameraModel:      "X-Camera-Model",
	Blake3Hash:       "X-Blake3-Hash",
	SourcePathHash:   "X-Source-Path-Hash",
	CaptureTimestamp: "X-Capture-Timestamp",
	StorageLocation:  "X-Storage-Location-Id",
	SourceFolder:     "X-Source-Folder",
}

type AgentUploadResponse struct {
	NodeUUID     string `json:"nodeUuid"`
	Status       string `json:"status"`
	BytesWritten int64  `json:"bytesWritten"`
	Blake3Hash   string `json:"blake3Hash"`
	RelativePath string `json:"relativePath,omitempty"`
	// LifecycleState is the matched node's state on a DEDUPLICATED answer
	// (ACTIVE, HIDDEN, or TRASHED when only a trashed, unpurged node holds
	// the content). Omitted on UPLOADED.
	LifecycleState string `json:"lifecycleState,omitempty"`
}

func (s *Server) writeJSONError(w http.ResponseWriter, statusCode int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}

// resolveAgentUploadUserID resolves the uploaded_by_user_id attribution for
// an agent upload from agentID's device_pairings row. Returns 0 (NULL
// attribution) for every case other than "an active pairing with a set
// owner" -- no pairing row, a revoked pairing, or a pairing with no owner --
// logging a Warn for lookup failures.
//
// The RevokedAt.Valid case is normally unreachable through the HTTP auth
// path: GetDevicePairingKeyByHash (the query behind AgentConfig.LookupKey)
// already filters out keys belonging to a revoked pairing, so a revoked
// pairing's key fails authentication before this ever runs. It exists to
// cover the narrow TOCTOU window where a pairing is revoked between that
// auth check and this lookup, for an already-in-flight request.
//
// A disabled owner never gets here either: AgentChain refuses the request
// with ACCOUNT_DISABLED.
func (s *Server) resolveAgentUploadUserID(ctx context.Context, agentID string) int64 {
	pairing, err := s.db.Reader.GetDevicePairingByAgentID(ctx, agentID)
	switch {
	case err != nil:
		s.log.Warn("agent upload: device pairing lookup failed, attribution NULL", "agentId", agentID, "err", err.Error())
		return 0
	case pairing.RevokedAt.Valid:
		s.log.Warn("agent upload: pairing revoked, attribution NULL", "agentId", agentID)
		return 0
	case !pairing.UserID.Valid:
		s.log.Warn("agent upload: pairing has no owner, attribution NULL", "agentId", agentID)
		return 0
	default:
		return pairing.UserID.Int64
	}
}

func (s *Server) handleAgentUpload(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.From(r.Context())
	if !ok || (p.Kind != auth.KindMachine && !p.Authenticated) {
		writeUploadProblem(w, apierr.New(http.StatusForbidden, apierr.CodeAuthForbidden, "authentication required"))
		return
	}

	// X-Storage-Location-Id: optional upload target, absent, empty or 0 =
	// the first writable Tier-3 location (0 matches tus's storageLocationId,
	// so a client can keep one value for both transfers). A named target is resolved
	// before the body is read -- and before the pre-write dedup check --
	// so an unusable one is refused exactly as the tus creation refuses it.
	var storageLocationID int64
	if v := r.Header.Get(agentUploadHeaders.StorageLocation); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || id < 0 {
			writeUploadProblem(w, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed,
				agentUploadHeaders.StorageLocation+" must be a non-negative integer"))
			return
		}
		if id > 0 {
			if _, _, err := s.resolveTargetStorageLocation(r.Context(), id); err != nil {
				s.writeUploadError(r.Context(), w, err)
				return
			}
		}
		storageLocationID = id
	}

	w, finishUpload := s.uploadTimeouts(w, r)
	defer finishUpload()
	defer s.uploadHold.Begin()()

	// Resolve the paired user's ID for uploaded_by_user_id attribution.
	// Agent principals are KindMachine with no ExternalUID, so the
	// user_id comes from the device_pairings row keyed on agent_id.
	var agentUserID int64
	if p.Kind == auth.KindMachine {
		agentUserID = s.resolveAgentUploadUserID(r.Context(), p.Name)
	}

	filename := r.Header.Get(agentUploadHeaders.Filename)
	cameraModel := r.Header.Get(agentUploadHeaders.CameraModel)
	expectedBlake3 := r.Header.Get(agentUploadHeaders.Blake3Hash)
	sourcePathHash := r.Header.Get(agentUploadHeaders.SourcePathHash)
	capturedAtHeader := r.Header.Get(agentUploadHeaders.CaptureTimestamp)
	var capturedAtUnix int64
	if capturedAtHeader != "" {
		capturedAtUnix, _ = strconv.ParseInt(capturedAtHeader, 10, 64)
	}

	// A new node created by this upload is recorded as the device's own
	// (in the insert transaction); a dedup hit points at somebody else's
	// node and is never claimed.
	var creatorAgentID string
	if p.Kind == auth.KindMachine {
		creatorAgentID = p.Name
	}

	result, err := s.processUploadedStream(r.Context(), UploadParams{
		CreatorAgentID:       creatorAgentID,
		Filename:             filename,
		Body:                 r.Body,
		ApplyNamingTemplate:  true,
		CameraModel:          cameraModel,
		CapturedAtUnix:       capturedAtUnix,
		SourceFolder:         r.Header.Get(agentUploadHeaders.SourceFolder),
		ExpectedBlake3:       expectedBlake3,
		SourcePathHash:       sourcePathHash,
		StorageLocationID:    storageLocationID,
		UserID:               agentUserID,
		AnswerTrashedAsDedup: p.Kind == auth.KindMachine,
	})
	if err != nil {
		s.writeUploadError(r.Context(), w, err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	if result.IsDedup {
		w.Header().Set("X-Dedup", "true")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(AgentUploadResponse{
			NodeUUID:       result.NodeUUID,
			Status:         "DEDUPLICATED",
			BytesWritten:   result.SizeBytes,
			Blake3Hash:     result.Blake3Hash,
			RelativePath:   result.RelativePath,
			LifecycleState: result.LifecycleState,
		})
		return
	}

	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(AgentUploadResponse{
		NodeUUID:     result.NodeUUID,
		Status:       "UPLOADED",
		BytesWritten: result.SizeBytes,
		Blake3Hash:   result.Blake3Hash,
		RelativePath: result.RelativePath,
	})
}
