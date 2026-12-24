package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/danielgtaylor/huma/v2"

	auditPkg "github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/prune"
)

// --- /api/v1/prune ---

type pruneCandidateDTO struct {
	NodeID    int64  `json:"nodeId"`
	FilePath  string `json:"filePath"`
	SizeBytes int64  `json:"sizeBytes"`
	Purged    bool   `json:"purged"`
	// Gone: the file had already vanished, so the node was marked MISSING
	// without anything being unlinked (purged is false).
	Gone  bool   `json:"gone,omitempty"`
	Error string `json:"error,omitempty"`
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
		dto := pruneCandidateDTO{NodeID: r.NodeID, FilePath: r.FilePath, SizeBytes: r.SizeBytes, Purged: r.Purged, Gone: r.Gone}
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
