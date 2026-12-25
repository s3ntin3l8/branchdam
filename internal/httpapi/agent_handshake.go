package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/s3ntin3l8/branchdam/internal/apierr"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/inbox"
	"github.com/s3ntin3l8/branchdam/internal/naming"
	"github.com/s3ntin3l8/branchdam/internal/pairing"
)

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
		// event_uuid is unique across all agents, so a violation with no row for this agent means
		// another device holds it; retrying can never succeed.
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
			} else if errors.Is(lookupErr, sql.ErrNoRows) && isUniqueViolation(err) {
				return nil, apierr.New(http.StatusConflict, apierr.CodeEventConflict, "eventUuid already used by another device")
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
		OK bool `json:"ok"`
		// ServerID is the random UUID stored in this server's database. The
		// same id means the same library. Identifier only: nothing
		// authorises on it.
		ServerID      string `json:"serverId"`
		ServerVersion string `json:"serverVersion"`
		// APIVersion is the agent contract's version, bumped on every change.
		APIVersion int `json:"apiVersion"`
		// Capabilities names the features this server supports (append-only).
		Capabilities []string `json:"capabilities"`
		// MinClientVersion is agent.minClientVersion, "" when unset. An older
		// client is still served.
		MinClientVersion      string `json:"minClientVersion"`
		ServerTimeUnix        int64  `json:"serverTimeUnix"`
		AcknowledgedEventUUID string `json:"acknowledgedEventUuid,omitempty"`
		PendingEventsCount    int64  `json:"pendingEventsCount"`
		// FailedEventsCount is how many of the calling device's events are
		// permanently failed (FAILED in event_queue). The server never
		// retries them automatically.
		FailedEventsCount int64 `json:"failedEventsCount"`
		// PendingRemovalsCount is how many removals the server has queued for
		// this device (GET /api/v1/agent/removals lists them).
		PendingRemovalsCount int64  `json:"pendingRemovalsCount"`
		NamingTemplate       string `json:"namingTemplate,omitempty"`
		// DeleteDefault is the calling pairing's default for a device delete:
		// "ignore", "trash" or "ask". The device shows it read-only and, on
		// "ask", queues deletes it could not ask about and asks the user
		// later. Admin-editable on the Companion pairing page. A device set
		// to "hide_and_review" gets "ask" here, for apps that predate it.
		DeleteDefault string `json:"deleteDefault"`
		// DeleteAction is the pairing's full setting: DeleteDefault's values
		// or "hide_and_review".
		DeleteAction string `json:"deleteAction"`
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
		// InboxConfigured says whether POST /api/v1/agent/inbox takes files.
		InboxConfigured bool `json:"inboxConfigured"`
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

	var pendingCount, failedCount, pendingRemovals int64
	var ackUUID, serverID string
	err := s.db.ReadTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		if serverID, err = q.GetServerID(ctx); err != nil {
			return err
		}
		pendingCount, err = q.CountPendingAgentEvents(ctx)
		if err != nil {
			return err
		}
		if failedCount, err = q.CountFailedAgentEventsByAgent(ctx, p.Name); err != nil {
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

	clientVersion := boundClientVersion(in.Body.ClientVersion)
	s.warnOutdatedClient(p.Name, clientVersion)

	// Last-seen is best effort: a failed write must not refuse a handshake.
	var versionChanged int64
	if err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		if err := q.TouchDevicePairingSeen(ctx, p.Name); err != nil {
			return err
		}
		var err error
		versionChanged, err = q.SetDevicePairingClientVersion(ctx, sqlcgen.SetDevicePairingClientVersionParams{
			AgentID:       p.Name,
			ClientVersion: clientVersion,
		})
		return err
	}); err != nil {
		s.log.Warn("record pairing last seen", "err", err)
	} else if versionChanged > 0 && s.hub != nil {
		// Only on a change: every device sync handshakes.
		s.hub.Broadcast()
	}

	namingTpl := naming.DefaultPathTemplate
	if cfg := s.cfg(); cfg != nil && cfg.Ingest.NamingTemplate != "" {
		namingTpl = cfg.Ingest.NamingTemplate
	}

	out := &AgentHandshakeOutput{}
	out.Body.OK = true
	out.Body.ServerID = serverID
	out.Body.ServerVersion = s.version
	out.Body.APIVersion = agentAPIVersion
	out.Body.Capabilities = s.agentCapabilities()
	out.Body.MinClientVersion = strings.TrimPrefix(s.minClientVersion(), "v")
	out.Body.ServerTimeUnix = clock.Now().Unix()
	out.Body.AcknowledgedEventUUID = ackUUID
	out.Body.PendingEventsCount = pendingCount
	out.Body.FailedEventsCount = failedCount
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
	out.Body.DeleteAction = out.Body.DeleteDefault
	if out.Body.DeleteDefault == pairing.DeleteDefaultHideAndReview {
		out.Body.DeleteDefault = pairing.DeleteDefaultAsk
	}

	locs, err := s.agentHandshakeStorageLocations(ctx)
	if err != nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "list storage locations", err)
	}
	out.Body.StorageLocations = locs
	out.Body.IngestTarget = s.agentHandshakeIngestTarget(ctx)
	_, out.Body.InboxConfigured = inbox.Location(s.guard)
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
