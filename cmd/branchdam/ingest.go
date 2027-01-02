package main

import (
	"context"
	"log/slog"
	"os"

	"github.com/s3ntin3l8/branchdam/internal/decodebudget"
	attributionusers "github.com/s3ntin3l8/branchdam/internal/users"

	"github.com/s3ntin3l8/branchdam/internal/agent"
	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/cameramodel"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/httpapi"
	"github.com/s3ntin3l8/branchdam/internal/inbox"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/publish"
	"github.com/s3ntin3l8/branchdam/internal/repath"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
	"github.com/s3ntin3l8/branchdam/internal/sse"
	"github.com/s3ntin3l8/branchdam/internal/sync"
	"github.com/s3ntin3l8/branchdam/internal/workers"
)

// ingestDeps is what startIngest hands to the later startup stages.
type ingestDeps struct {
	prober           *probe.Prober
	hashPool         *workers.Pool[string]
	probePool        *workers.Pool[string]
	ingestDedup      *workers.Deduper[string]
	readLimiter      *pipeline.ReadLimiter
	engine           *graph.Engine
	smartIndex       *smartsearch.Index
	hub              *sse.Hub
	scanTracker      *pipeline.ScanTracker
	immichSupervisor *sync.Supervisor
	publishWorker    *publish.Worker
	attributionSvc   *attributionusers.Service
	auditSvc         *audit.Service
	captureZones     func() pipeline.ZoneSettings
	cameraNames      func() *cameramodel.Names
	supervisor       *pipeline.WatcherSupervisor
	sweeper          *pipeline.SweeperSupervisor
	drainer          *agent.Drainer

	// peopleUnsubscribe is for main to defer.
	peopleUnsubscribe func()
	// exitStartup ends the process on a startup error from here on.
	exitStartup func()
}

// startIngest starts the ingest pipeline: the hash and probe pools, the graph
// engine, the Immich supervisor, attribution, re-path recovery, the watcher and
// sweeper supervisors and the agent drainer. A startup failure exits the
// process. It returns nil, with the database already closed, when ctx was
// cancelled during the stored-path repair.
func startIngest(ctx context.Context, stop context.CancelFunc, log *slog.Logger, cfg *config.Config, st *storageDeps) *ingestDeps {
	database, guard, settingsStore, tusStore := st.database, st.guard, st.settingsStore, st.tusStore

	hashWorkers := cfg.IngestHashWorkers()
	probeWorkers := cfg.IngestProbeWorkers()
	// Each ExifTool process stays resident between requests. Bound memory
	// use separately from the number of probe workers -- exiftool is a probe
	// stage concern now, not a hash stage one.
	const maxExiftoolProcesses = 8
	// Before anything decodes: every image decode shares this budget.
	decodebudget.Configure(cfg.Workers.DecodeMemoryMB)
	prober := probe.NewWithExiftoolPool(min(probeWorkers, maxExiftoolProcesses)).WithGuard(guard)
	if !prober.HasExiftool() {
		log.Warn("exiftool not found on PATH -- EXIF/XMP extraction disabled, falling back to fast_hash indexing per spec directive 9.4")
	}
	if !prober.HasFFProbe() {
		log.Warn("ffprobe not found on PATH -- video stream inspection disabled")
	}

	// Two stages, two pools: the hash pool does the file I/O (fast_hash and
	// the optional BLAKE3 full_hash), the probe pool does exiftool/ffprobe
	// and the perceptual hashes. A hashed file is handed to the probe pool
	// over that pool's bounded queue, so one 50 GB video's read and its
	// probe never occupy the same worker, and a slow location cannot tie up
	// every slot a fast one needs. The shared Deduper keeps a path claimed
	// across the handoff (see internal/workers.Deduper).
	hashPool := workers.New[string](hashWorkers, 1024)
	hashPool.Run(ctx)
	probePool := workers.New[string](probeWorkers, 1024)
	probePool.Run(ctx)
	ingestDedup := workers.NewDeduper[string]()

	// Per-location hash-read limits (storageLocations[].maxConcurrentReads).
	// Keyed by the storage_locations row id, since that is what every entry
	// point (scan route, watcher, sweeper) carries; a limit whose row cannot
	// be found is a configuration error, same as a watched location without
	// one.
	readLimits := make(map[int64]int, len(cfg.StorageLocations))
	for _, loc := range cfg.StorageLocations {
		if loc.MaxConcurrentReads <= 0 {
			continue
		}
		row, err := database.Reader.GetStorageLocationByPath(ctx, loc.RootPath)
		if err != nil {
			log.Error("resolve storage location for maxConcurrentReads", "location", loc.Name, "rootPath", loc.RootPath, "err", err)
			os.Exit(1)
		}
		readLimits[row.ID] = loc.MaxConcurrentReads
	}
	readLimiter := pipeline.NewReadLimiter(readLimits)

	sidecarResolver := graph.NewProjectSidecarResolver(cfg.PathRewrites, guard)
	settingsStore.Subscribe(func(newCfg *config.Config) {
		sidecarResolver.SetRewrites(newCfg.PathRewrites)
	})
	engine := graph.NewEngine(database, log, sidecarResolver, graph.XMPOriginalDocumentIDResolver{}, graph.FilenameStemResolver{Guard: guard}, graph.HeuristicSpatialTemporalResolver{}, graph.PanoramaFramesResolver{}, graph.FrameSetResolver{}, graph.FrameSetResultResolver{})
	// CLIP-assisted lineage proposals (graph.clipLineage, off by default)
	// score against smart search's in-memory index, so it exists from here.
	smartIndex := smartsearch.NewIndex()
	engine.SetClipResolver(graph.NewClipSimilarityResolver(clipIndex{idx: smartIndex}, func() graph.ClipLineageConfig {
		return clipLineageConfig(settingsStore.Effective())
	}))
	hub := sse.New()
	tusStore.SetNotify(hub.Broadcast)
	scanTracker := &pipeline.ScanTracker{}

	// Supervisor starts the worker once here and again on every subsequent
	// settings.Store.Apply that changes an Immich field, via Subscribe --
	// see internal/sync.Supervisor's doc comment. Registered before any
	// scan/watch/sweep goroutine starts so a settings write racing early
	// startup can't be missed.
	immichSupervisor := sync.NewSupervisor(database, log)
	peopleEvents, peopleUnsubscribe := hub.Subscribe()
	immichSupervisor.SetPeopleEvents(peopleEvents, func() { hub.BroadcastExcept(peopleEvents) })
	immichSupervisor.Start(ctx, cfg)
	settingsStore.Subscribe(immichSupervisor.Reload)

	watched := watchedFromConfig(cfg.StorageLocations)
	swept := sweptFromConfig(cfg.StorageLocations)
	warnOverlappingWatchAndSweep(log, watched, swept)

	// Multi-user attribution: lazy-provision users rows on first sight,
	// provision the system sentinel once at boot so background workers
	// can attribute their writes to a stable id. Wired into
	// Deps.Attribution / Deps.Audit below; ScanDeps.StartedByUserID uses
	// the system user id for the SweeperSupervisor's INCREMENTAL passes.
	// WithAdminGroups reads authz.groups through settingsStore.Effective()
	// (not a captured cfg snapshot) so a live authz.groups edit is
	// reflected in ResolveOrCreate's is_admin sync on the very next
	// request, same as every other settings-driven closure in this file.
	attributionSvc := attributionusers.NewService(database).
		WithLogger(log).
		WithAdminGroups(func() []string { return settingsStore.Effective().Authz.Groups })
	if _, err := attributionSvc.EnsureSystemUser(ctx); err != nil {
		log.Error("attribution: ensure system user", "err", err)
		os.Exit(1)
	}
	auditSvc := audit.NewService(database, attributionSvc)

	// Keeps the exports folder in step with the publish decisions
	// (docs/curation.md 4). Idle while publish.enabled is false.
	publishWorker := publish.NewWorker(database, guard, log,
		func() bool { return settingsStore.Effective().Publish.Enabled },
		func() string { return settingsStore.Effective().Immich.ExportPath },
		publish.WithScanner(immichSupervisor), publish.WithNotify(hub.Broadcast),
		publish.WithImmich(func() (publish.Immich, bool) {
			client, path, configured := immichSupervisor.AssetAPI()
			if client == nil {
				return publish.Immich{}, configured
			}
			return publish.Immich{API: client, Path: path}, configured
		}),
		publish.WithRules(httpapi.NewPublishRuleFilter(database)),
		// The review list reads which files are published, so it follows each pass.
		publish.WithAfterPass(func(ctx context.Context) (bool, error) {
			return syncReviewList(ctx, database, guard, log, auditSvc, settingsStore.Effective())
		}),
		publish.WithPreviews(prober, func() int { return settingsStore.Effective().Publish.MinPreviewEdge }))
	publishWorker.Start(ctx)

	// Once watchers start, a later boot error may leave live ExifTool
	// processes. Close them explicitly since os.Exit skips defers.
	exitStartup := func() {
		stop()
		prober.Close()
		os.Exit(1)
	}

	captureZones := func() pipeline.ZoneSettings {
		return pipeline.ZoneSettingsFromConfig(*settingsStore.Effective())
	}
	cameraNames := func() *cameramodel.Names {
		return cameramodel.New(settingsStore.Effective().CameraNames)
	}
	// Finish or roll back archive re-path moves a crash interrupted, before
	// any scan or watcher can see a file under two names.
	if err := repath.NewRunner(database, guard, log, nil, nil).RecoverAtStartup(ctx); err != nil {
		log.Error("repath: recovery incomplete; scans of the affected location stay blocked until it succeeds", "err", err)
	} else {
		// One-off: rewrite paths stored before agent paths were cleaned.
		// Not while a re-path move is pending, whose journal names the old
		// spelling.
		_, err := pipeline.RepairNonCanonicalPaths(ctx, database, guard, log, st.skippedLocations)
		if ctx.Err() != nil {
			closeDatabase(log, database, false)
			prober.Close()
			return nil
		}
		if err != nil {
			log.Error("repair non-canonical stored paths", "err", err)
			closeDatabase(log, database, false)
			prober.Close()
			os.Exit(1)
		}
	}

	var supervisor *pipeline.WatcherSupervisor
	if len(watched) > 0 {
		watchedLocs, err := resolveWatchedLocations(ctx, database, watched)
		if err != nil {
			log.Error("resolve watched locations", "err", err)
			exitStartup()
		}
		supervisor = pipeline.NewWatcherSupervisor(pipeline.ScanDeps{
			DB: database, Guard: guard, Prober: prober, Pool: hashPool, Engine: engine,
			// Read only by runScan, i.e. by the self-heal sweep: it is the
			// sweeper's own pass, so it gets the sweeper's probe stage,
			// per-path dedup and per-location read limits.
			ProbePool: probePool, Dedup: ingestDedup, ReadLimiter: readLimiter,
			FullHashPolicy: cfg.Workers.FullHashPolicy, DisablePerceptualHash: !cfg.Workers.PerceptualHash, Log: log,
			AutoInheritFn: func() bool { return settingsStore.Effective().Metadata.AutoInherit },
			CaptureZones:  captureZones,
			CameraNames:   cameraNames,
			// The watcher's self-heal sweeps are background scans like the
			// sweeper's passes: they nudge the SSE hub when they change
			// something, terminalize as CANCELLED once the shutdown begins,
			// and are attributed to the system user.
			Nudge:           func() { hub.Broadcast() },
			Shutdown:        ctx.Done(),
			StartedByUserID: attributionSvc.SystemUserID(),
		}, func() { hub.Broadcast() })
		supervisor.Start(ctx, watchedLocs, 0)
	}

	var sweeper *pipeline.SweeperSupervisor
	if len(swept) > 0 {
		sweptLocs, err := resolveSweptLocations(ctx, database, swept)
		if err != nil {
			log.Error("resolve swept locations", "err", err)
			exitStartup()
		}
		sweepDeps := pipeline.ScanDeps{
			DB: database, Guard: guard, Prober: prober, Pool: hashPool, ProbePool: probePool,
			Dedup: ingestDedup, ReadLimiter: readLimiter, Engine: engine,
			FullHashPolicy: cfg.Workers.FullHashPolicy, DisablePerceptualHash: !cfg.Workers.PerceptualHash, Log: log,
			AutoInheritFn:   func() bool { return settingsStore.Effective().Metadata.AutoInherit },
			CaptureZones:    captureZones,
			CameraNames:     cameraNames,
			Nudge:           func() { hub.Broadcast() },
			Shutdown:        ctx.Done(),
			StartedByUserID: attributionSvc.SystemUserID(),
		}
		// The edit sweep files what it finds with the inbox's matching
		// rules; this poller is only used for that and never started.
		sweepDeps.EditLinker = inbox.NewPoller(database, guard, log,
			inbox.WithFiling(sweepDeps, attributionSvc.SystemUserID()))
		sweeper = pipeline.NewSweeperSupervisor(sweepDeps)
		sweeper.Start(ctx, sweptLocs)
	}

	// Drains event_queue rows POST /api/v1/agent/events persists -- issue
	// #166: the drain logic (internal/agent, Phase 8) had zero production
	// callers until now. Always started, unconditionally: an empty queue
	// costs one indexed COUNT query per DefaultDrainInterval tick, the same
	// shape as WatcherSupervisor/SweeperSupervisor above, which are the
	// ones gated on config (there's no per-location config for the agent
	// queue to gate on -- it's one global queue, not per-storage-location).
	drainer := agent.NewDrainer(database, guard, log,
		agent.WithNudge(func() { hub.Broadcast() }),
		agent.WithEngine(engine),
		agent.WithCameraNames(cameraNames),
		agent.WithImmichScanner(immichSupervisor))
	drainer.Start(ctx, 0)

	return &ingestDeps{
		prober: prober, hashPool: hashPool, probePool: probePool,
		ingestDedup: ingestDedup, readLimiter: readLimiter, engine: engine,
		smartIndex: smartIndex, hub: hub, scanTracker: scanTracker,
		immichSupervisor: immichSupervisor, publishWorker: publishWorker, attributionSvc: attributionSvc,
		auditSvc: auditSvc, captureZones: captureZones, cameraNames: cameraNames,
		supervisor: supervisor, sweeper: sweeper, drainer: drainer,
		peopleUnsubscribe: peopleUnsubscribe, exitStartup: exitStartup,
	}
}
