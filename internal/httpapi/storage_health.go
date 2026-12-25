package httpapi

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"golang.org/x/sys/unix"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/hashbackfill"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/settings"
)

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
	// UnwatchedDirectories is how many directories the running watcher could
	// not watch (typically the inotify watch limit).
	UnwatchedDirectories int `json:"unwatchedDirectories"`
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
		var unwatched int
		if wh, ok := watcherMap[loc.ID]; ok {
			watcherBacklog = wh.BacklogLen
			watcherDropped = wh.DroppedEvents
			watcherRestarts = wh.RestartCount
			watcherLastError = wh.LastError
			unwatched = wh.UnwatchedDirectories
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
			UnwatchedDirectories: unwatched,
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
