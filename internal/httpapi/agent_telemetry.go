package httpapi

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/s3ntin3l8/branchdam/internal/publish/dirty"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/apierr"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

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
		// Nodes this device created before it first said what it is.
		filled, err := q.FillDeviceOriginKind(ctx, sqlcgen.FillDeviceOriginKindParams{AgentID: in.Body.AgentID, PairingKind: kind})
		if err != nil {
			return err
		}
		if err := dirty.MarkTx(ctx, q, filled...); err != nil {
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
		_, err = q.UpsertAgentScratchTelemetry(ctx, sqlcgen.UpsertAgentScratchTelemetryParams{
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
