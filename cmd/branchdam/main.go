// Command branchdam runs the branchDAM server: it indexes configured storage
// locations into a version node graph, resolves lineage edges between them,
// and serves the SPA + REST/SSE API.
package main

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	stdlog "log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/cameramodel"
	"github.com/s3ntin3l8/branchdam/internal/cameranames"
	"github.com/s3ntin3l8/branchdam/internal/captureclock"
	"github.com/s3ntin3l8/branchdam/internal/captureoffset"
	"github.com/s3ntin3l8/branchdam/internal/clock"

	"github.com/s3ntin3l8/branchdam/internal/agent"
	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/auth/mfa"
	"github.com/s3ntin3l8/branchdam/internal/auth/ratelimit"
	"github.com/s3ntin3l8/branchdam/internal/auth/session"
	"github.com/s3ntin3l8/branchdam/internal/auth/users"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/email"
	"github.com/s3ntin3l8/branchdam/internal/faces"
	"github.com/s3ntin3l8/branchdam/internal/geo"
	"github.com/s3ntin3l8/branchdam/internal/geotag"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/hashbackfill"
	"github.com/s3ntin3l8/branchdam/internal/httpapi"
	"github.com/s3ntin3l8/branchdam/internal/inbox"
	"github.com/s3ntin3l8/branchdam/internal/llm"
	"github.com/s3ntin3l8/branchdam/internal/ocr"
	"github.com/s3ntin3l8/branchdam/internal/pairing"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/prune"
	"github.com/s3ntin3l8/branchdam/internal/rehash"
	"github.com/s3ntin3l8/branchdam/internal/repath"
	"github.com/s3ntin3l8/branchdam/internal/reprobe"
	"github.com/s3ntin3l8/branchdam/internal/secrets"
	"github.com/s3ntin3l8/branchdam/internal/settings"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
	"github.com/s3ntin3l8/branchdam/internal/sse"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/summarize"
	"github.com/s3ntin3l8/branchdam/internal/sync"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
	"github.com/s3ntin3l8/branchdam/internal/transcribe"
	"github.com/s3ntin3l8/branchdam/internal/tusupload"
	"github.com/s3ntin3l8/branchdam/internal/tzbackfill"
	attributionusers "github.com/s3ntin3l8/branchdam/internal/users"
	"github.com/s3ntin3l8/branchdam/internal/workers"
	"github.com/s3ntin3l8/branchdam/web"
)

// version is stamped at build time via -ldflags "-X main.version=...".
// Defaults to "dev" for local builds (see Dockerfile, added in PR 11).
var version = "dev"

func main() {
	cfgPath := flag.String("config", envOr("BRANCHDAM_CONFIG", "config.yaml"), "path to config file")
	debug := flag.Bool("debug", os.Getenv("BRANCHDAM_DEBUG") != "", "enable debug logging")
	healthcheck := flag.Bool("healthcheck", false, "probe the local /healthz endpoint and exit (for container HEALTHCHECK)")
	flag.Parse()

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})).Error("load config", "err", err)
		os.Exit(1)
	}

	log := slog.New(logHandler(os.Stdout, cfg.LogFormat, logLevel(cfg.LogLevel, *debug)))
	// Package-level slog calls and the standard log package would leave
	// plain-text lines in a JSON stream. text keeps the defaults as they
	// were.
	if cfg.LogFormat == config.LogFormatJSON {
		setJSONDefaultLogger(os.Stdout, log)
	}

	if *healthcheck {
		os.Exit(runHealthcheck(cfg.ListenAddr))
	}

	log.Info("loaded config", "version", version, "listenAddr", cfg.ListenAddr)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// A demo instance's clock is fixed before anything reads it, the database
	// (whose unixepoch() is the same clock) included.
	if at, ok, _ := cfg.Clock.FixedInstant(); ok {
		clock.Freeze(at)
		log.Warn("clock is FROZEN (clock.fixed, demo instance only)", "at", at.UTC().Format(time.RFC3339))
	}

	database, err := db.Open(ctx, cfg.Database.Path, db.WithPreMigrationBackups(cfg.Database.PreMigrationBackups))
	if err != nil {
		log.Error("open database", "err", err)
		os.Exit(1)
	}

	// BRANCHDAM_SECRET_KEY encrypts settings values that must not sit in
	// app_settings as plaintext (immich.apiKey). Unset is a
	// normal, supported state -- internal/settings falls back to the
	// config/env base value for any secret field rather than failing to
	// boot (see internal/secrets' package doc). A *set but invalid* key is
	// instead an operator mistake worth failing loudly on.
	secretBox, err := secrets.NewBox(os.Getenv("BRANCHDAM_SECRET_KEY"))
	if err != nil {
		log.Error("invalid BRANCHDAM_SECRET_KEY", "err", err)
		os.Exit(1)
	}
	if secretBox == nil {
		log.Warn("BRANCHDAM_SECRET_KEY not set -- UI-configured secrets (e.g. Immich API key) are unavailable until it is")
	}

	// Derive the HMAC pepper for companion pairing key lookup hashes from
	// the same 32-byte secret. This is the defense-in-depth layer that
	// makes a leaked database alone insufficient to match presented API
	// keys. When BRANCHDAM_SECRET_KEY is unset, the pairing service uses
	// a fixed fallback pepper (fine for dev, not for production).
	var pairingPepper []byte
	if rawKey := os.Getenv("BRANCHDAM_SECRET_KEY"); rawKey != "" {
		if k, err := base64.StdEncoding.DecodeString(rawKey); err == nil && len(k) == 32 {
			pairingPepper = k
		}
	}
	// patPepper mirrors pairing.NewService's fallback: without
	// BRANCHDAM_SECRET_KEY the pairing service runs on a fixed,
	// documented dev pepper, and the PAT service must follow the same
	// rule or httpapi.New panics on a nil pepper (round-4 review).
	// Both hash under the identical key either way.
	patPepper := pairingPepper
	if len(patPepper) == 0 {
		patPepper = pairing.DefaultPepper()
	}

	settingsStore, err := settings.NewStore(ctx, database, cfg, secretBox, log)
	if err != nil {
		log.Error("load settings overrides", "err", err)
		os.Exit(1)
	}
	// One-time fill of the per-device delete default from the retired global
	// agent.trashOnDeviceDeletion switch, before the drainer starts. Only
	// NULL rows are touched, so it is a no-op after the first run.
	if legacyTrash, err := settingsStore.LegacyTrashOnDeviceDeletion(ctx); err != nil {
		log.Error("read legacy agent.trashOnDeviceDeletion", "err", err)
	} else if filled, err := pairing.FillDeleteDefaults(ctx, database, legacyTrash); err != nil {
		log.Error("fill pairing delete defaults", "err", err)
	} else if filled > 0 {
		log.Info("filled pairing delete defaults from agent.trashOnDeviceDeletion", "pairings", filled, "trash", legacyTrash)
	}

	// From here on, cfg IS the resolved config: config.yaml/.env as loaded,
	// with any app_settings override applied on top (settings.Resolve's
	// precedence rule). Every existing cfg.X read below picks this up for
	// free -- see docs/configuration.md's precedence section. This is a
	// boot-time snapshot only; live reconfiguration of a running process
	// (Immich, see internal/sync) is wired separately via
	// settingsStore.Subscribe.
	cfg = *settingsStore.Effective()

	// StorageLocations is not a registered Field (it's a dynamic list
	// keyed by rootPath, not the registry's fixed-key model), so
	// Effective() above left it as the raw config.yaml list -- resolve its
	// own storageLocation.* overrides on top separately, still before
	// validatePruneConfig/seedStorageLocations/watchedFromConfig/
	// sweptFromConfig below, all of which must see the same effective
	// list. This is why ResolveStorageLocations validates cacheTtlHours
	// itself rather than leaving a since-invalid override for
	// validatePruneConfig to fatal on -- see its doc comment.
	storageLocationOverrides, err := settings.LoadStorageLocationOverrides(ctx, database.Reader)
	if err != nil {
		log.Error("load storage location overrides", "err", err)
		os.Exit(1)
	}
	cfg.StorageLocations = settings.ResolveStorageLocations(cfg.StorageLocations, storageLocationOverrides, log)

	if err := validatePruneConfig(cfg.StorageLocations); err != nil {
		log.Error("invalid config", "err", err)
		os.Exit(1)
	}
	// dbUnsafeToClose is set by run() if a shutdown wait times out -- a
	// background goroutine may still hold the writer connection, and
	// closing out from under it is worse than leaving it for process exit
	// to reclaim (SQLite's WAL recovery is designed for exactly that;
	// sql.DB.Close() racing an in-flight write is not).
	//
	// Deliberately not a defer: run() already joins every background
	// goroutine before it returns, so by the time we get here it's safe --
	// and necessary -- to close explicitly on both the success and the
	// error path, rather than skip it via os.Exit(1) below (a deferred
	// closeDatabase would never run once os.Exit is called). This doesn't
	// change behavior for the os.Exit(1) calls further up in the setup
	// sequence above (config/DB-open/guard/etc. failures) -- those already
	// ran before run() existed and always skipped a deferred closeDatabase
	// too, for the same reason; they're unrelated to this fix and still
	// rely on process exit for cleanup, same as before.
	var dbUnsafeToClose bool

	// restartRequested is set by the POST /api/v1/restart handler's
	// RequestRestart hook (via requestRestart below) before it calls stop()
	// -- the same cancellation SIGTERM/SIGINT trigger, so the shutdown
	// sequence run() runs is identical either way. Only the post-run()
	// branch at the bottom of main differs: a restart re-execs the process
	// in place instead of letting it exit. atomic because the hook runs on
	// an HTTP handler's goroutine, read from main's goroutine after run()
	// returns.
	var restartRequested atomic.Bool
	requestRestart := func() {
		restartRequested.Store(true)
		stop()
	}

	if _, err := reconcileOrphanedScanJobs(ctx, database, log); err != nil {
		log.Error("reconcile orphaned scan jobs", "err", err)
		os.Exit(1)
	}

	if _, err := pruneOldZeroEventWatchJobs(ctx, database, log); err != nil {
		log.Error("prune old zero-event watch jobs", "err", err)
		os.Exit(1)
	}

	if err := seedStorageLocations(ctx, database, cfg.StorageLocations); err != nil {
		log.Error("seed storage locations", "err", err)
		os.Exit(1)
	}

	// Finish normalization before any resolver can query a mix of old and
	// new stems. The signal context also cancels this synchronous startup step.
	changedStemIDs, err := database.BackfillFilenameStemsChanged(ctx)
	updatedStems := len(changedStemIDs)
	if ctx.Err() != nil {
		closeDatabase(log, database, false)
		return
	}
	if err != nil {
		log.Error("backfill filename stems", "err", err)
		closeDatabase(log, database, false)
		os.Exit(1)
	}
	if updatedStems > 0 {
		log.Info("backfilled filename stems", "nodes", updatedStems)
	}

	retiredStemEdges, err := graph.RetireCrossSetStemEdges(ctx, database)
	if ctx.Err() != nil {
		closeDatabase(log, database, false)
		return
	}
	if err != nil {
		log.Error("retire cross-set filename stem edges", "err", err)
		closeDatabase(log, database, false)
		os.Exit(1)
	}
	if retiredStemEdges > 0 {
		log.Info("retired cross-set filename stem edges", "edges", retiredStemEdges)
	}

	retypedCameraPairs, err := graph.RetypeCameraPairEdges(ctx, database)
	if ctx.Err() != nil {
		closeDatabase(log, database, false)
		return
	}
	if err != nil {
		log.Error("retype in-camera RAW+JPEG pair edges", "err", err)
		closeDatabase(log, database, false)
		os.Exit(1)
	}
	if retypedCameraPairs > 0 {
		log.Info("retyped in-camera RAW+JPEG pair edges to CAMERA_PAIR", "edges", retypedCameraPairs)
	}

	retiredXMPStemEdges, err := graph.RetireXMPStemEdges(ctx, database)
	if ctx.Err() != nil {
		closeDatabase(log, database, false)
		return
	}
	if err != nil {
		log.Error("retire XMP filename stem edges", "err", err)
		closeDatabase(log, database, false)
		os.Exit(1)
	}
	if retiredXMPStemEdges > 0 {
		log.Info("retired XMP filename stem edges", "edges", retiredXMPStemEdges)
	}

	// A single unresolvable mount (M6) does not abort startup -- see
	// storage.LoadGuard's doc comment. skippedLocationIDs are the
	// locations LoadGuard excluded; deactivateStorageLocations persists
	// that (non-fatal if it fails: is_active is an observability field,
	// not a safety gate -- LoadGuard already excluded them from the Guard
	// regardless of whether this write lands).
	guard, skippedLocationIDs, err := storage.LoadGuard(ctx, database, log)
	if err != nil {
		log.Error("load storage guard", "err", err)
		os.Exit(1)
	}
	if len(skippedLocationIDs) > 0 {
		if err := deactivateStorageLocations(ctx, database, skippedLocationIDs); err != nil {
			log.Error("mark unresolvable storage locations inactive", "err", err)
		}
	}
	// The config check compares paths as written; this one sees symlinks.
	if err := inbox.CheckRoots(guard); err != nil {
		log.Error("invalid config", "err", err)
		os.Exit(1)
	}
	pipeline.CleanupStalePartFiles(ctx, guard, pipeline.DefaultStalePartMaxAge, log)

	// Resumable uploads (tus): partial data lives on the /data volume beside
	// the database, never inside a storage location, and the expiry sweep
	// reclaims an abandoned upload after tusupload.DefaultPartialTTL. The
	// maximum size is the single-request upload's, so a client cannot store
	// more through either path. httpapi.New refuses to mount the routes if
	// the root resolves into a storage location.
	tusStore, err := tusupload.NewStore(tusupload.Config{
		Root:    filepath.Join(filepath.Dir(cfg.Database.Path), "tus"),
		MaxSize: httpapi.DefaultMaxUploadSizeBytes,
		Log:     log,
	})
	if err != nil {
		log.Error("tus: create staging store", "err", err)
		os.Exit(1)
	}
	tusStore.Start(ctx, 0)

	hashWorkers := cfg.IngestHashWorkers()
	probeWorkers := cfg.IngestProbeWorkers()
	// Each ExifTool process stays resident between requests. Bound memory
	// use separately from the number of probe workers -- exiftool is a probe
	// stage concern now, not a hash stage one.
	const maxExiftoolProcesses = 8
	prober := probe.NewWithExiftoolPool(min(probeWorkers, maxExiftoolProcesses))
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

	sidecarResolver := graph.NewProjectSidecarResolver(cfg.PathRewrites)
	settingsStore.Subscribe(func(newCfg *config.Config) {
		sidecarResolver.SetRewrites(newCfg.PathRewrites)
	})
	engine := graph.NewEngine(database, log, sidecarResolver, graph.XMPOriginalDocumentIDResolver{}, graph.FilenameStemResolver{}, graph.HeuristicSpatialTemporalResolver{}, graph.PanoramaFramesResolver{}, graph.FrameSetResolver{}, graph.FrameSetResultResolver{})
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
	defer peopleUnsubscribe()
	immichSupervisor.SetPeopleEvents(peopleEvents, hub.Broadcast)
	immichSupervisor.Start(ctx, &cfg)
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
		sweeper = pipeline.NewSweeperSupervisor(pipeline.ScanDeps{
			DB: database, Guard: guard, Prober: prober, Pool: hashPool, ProbePool: probePool,
			Dedup: ingestDedup, ReadLimiter: readLimiter, Engine: engine,
			FullHashPolicy: cfg.Workers.FullHashPolicy, DisablePerceptualHash: !cfg.Workers.PerceptualHash, Log: log,
			AutoInheritFn:   func() bool { return settingsStore.Effective().Metadata.AutoInherit },
			CaptureZones:    captureZones,
			CameraNames:     cameraNames,
			Nudge:           func() { hub.Broadcast() },
			Shutdown:        ctx.Done(),
			StartedByUserID: attributionSvc.SystemUserID(),
		})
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

	thumbWorker, thumbCache := startThumbWorker(ctx, &cfg, database, guard, prober, log, hub)

	// Short preview clips for videos without a proxy, in the thumbnail
	// cache; paused while a scan runs.
	var clipWorker *thumbs.ClipWorker
	if thumbCache != nil && cfg.Thumbnails.Enabled && cfg.Thumbnails.PreviewClips {
		clipWorker = thumbs.NewClipWorker(database, thumbCache, min(cfg.Thumbnails.PreviewClipWorkers, 4), log, hub.Broadcast)
		clipWorker.Start(ctx)
	}

	// The reconcile pass marks expired trash whose bytes are gone as purged:
	// audit each (as the system, like the manual purge's asset.purged),
	// drop their thumbnails and tell open trash views to re-fetch.
	onTrashPurged := func(ctx context.Context, nodes []pipeline.ReconciledPurge) {
		// The purges are committed: audit them even if the pass's context
		// was cancelled by shutdown meanwhile.
		ctx = context.WithoutCancel(ctx)
		for _, n := range nodes {
			if err := auditSvc.WriteActorAudit(ctx, audit.SystemActor, audit.EventAssetPurged, "asset", strconv.FormatInt(n.ID, 10),
				map[string]any{"assetId": n.ID, "filePath": n.FilePath, "reason": "retention: bytes already gone"}); err != nil {
				log.Warn("trash: audit reconciled purge", "assetID", n.ID, "err", err)
			}
			if thumbCache != nil {
				if err := thumbCache.Delete(n.NodeUUID); err != nil {
					log.Warn("trash: delete thumbnail of purged asset", "nodeUuid", n.NodeUUID, "err", err)
				}
			}
		}
		hub.Broadcast()
	}
	trashWorker := prune.NewTrashWorker(guard, func() int {
		return settingsStore.Effective().Trash.RetentionDays
	}, log, prune.WithTrashTimes(pipeline.TrashTimeLookup(database, log)),
		prune.WithReconcile(pipeline.ReconcilePurgedTrash(database, guard, onTrashPurged)))
	trashWorker.Start(ctx, 0)

	// Re-hashes Tier-3 masters whose full_hash a paired device only
	// asserted, so they can authorise pruning again (#505). Reads go
	// through guard.OpenRead; always started, an idle pass is one indexed
	// query.
	// Takes in finished exports from the inbox location, if one is
	// configured (docs/curation.md 5.1). An idle pass is one directory
	// listing.
	inboxPoller := inbox.NewPoller(database, guard, log, inbox.WithNotify(hub.Broadcast))
	inboxPoller.Start(ctx, 0)

	rehashWorker := rehash.NewWorker(database, guard, log)
	rehashWorker.Start(ctx, 0)

	// Computes a missing full_hash for live nodes the full hash policy
	// covers (Tier-3 masters), which a differential scan never does, so a
	// master indexed without one can authorise pruning (#740). One file at
	// a time by default (ingest.hashBackfillConcurrency); paused while a
	// scan runs. Reads go through guard.OpenRead.
	hashBackfillWorker := hashbackfill.NewWorker(database, guard, cfg.Workers.FullHashPolicy,
		cfg.Ingest.HashBackfillConcurrency, log, hashbackfill.WithNotify(hub.Broadcast))
	hashBackfillWorker.Start(ctx, 0)

	// Re-reads files whose probe_fingerprint is stale after a probe.Version
	// bump or an ExifTool/ffprobe install, on every active location whatever
	// its sweep/watch settings (a Tier-3 archive with both off is otherwise
	// never re-read). One file at a time through pipeline.RefreshMetadata
	// (reads via guard.OpenRead, full_hash never touched); paused while a
	// scan runs.
	reprobeWorker := reprobe.NewWorker(pipeline.ScanDeps{
		DB: database, Guard: guard, Prober: prober, Engine: engine,
		Dedup: ingestDedup, ReadLimiter: readLimiter,
		FullHashPolicy: cfg.Workers.FullHashPolicy, DisablePerceptualHash: !cfg.Workers.PerceptualHash,
		AutoInheritFn:   func() bool { return settingsStore.Effective().Metadata.AutoInherit },
		CaptureZones:    captureZones,
		CameraNames:     cameraNames,
		StartedByUserID: attributionSvc.SystemUserID(),
	}, log, reprobe.WithNotify(hub.Broadcast))
	reprobeWorker.Start(ctx, 0)

	// Resolves GPS points (own EXIF, DJI telemetry proxies, lineage) to
	// city/region/country offline and matches named places. Every SSE
	// broadcast (a scan commit, an edge review) is a debounced kick, so a
	// new point is placed within seconds. metadata.autoLocation is live.
	// Parse the embedded place data now, not lazily inside the first
	// writer transaction that geocodes. A broken dataset only disables
	// geotagging (Run refuses to write), never the server.
	if err := geo.Ready(); err != nil {
		log.Error("geotag: embedded place data unusable; locations will not be resolved", "err", err)
	}
	geotagKicks, geotagUnsubscribe := hub.Subscribe()
	defer geotagUnsubscribe()
	// Resolves each asset's local capture offset (media_nodes.capture_utc_offset_min).
	// The geotagger, the clock projection and the zone backfill queue nodes for it
	// and kick it; it also ticks once a minute.
	captureOffsetWorker := captureoffset.Start(ctx, database, log, hub.Broadcast)
	// Shared by the geotag worker's automatic default-zone re-resolution and
	// the manual capture-time zone backfill job.
	tzBackfillDeps := pipeline.ScanDeps{
		DB: database, Guard: guard, Prober: prober, Engine: engine, Log: log,
		AutoInheritFn: func() bool { return settingsStore.Effective().Metadata.AutoInherit },
		CameraNames:   cameraNames,
	}
	reresolveZoneEdges := func(ctx context.Context, path string) int {
		return pipeline.ResolveNodeEdges(ctx, tzBackfillDeps, path, nil)
	}
	geotagWorker := geotag.NewWorker(database, guard, log,
		geotag.WithEnabled(func() bool { return settingsStore.Effective().Metadata.AutoLocation }),
		geotag.WithAutoInherit(func() bool { return settingsStore.Effective().Metadata.AutoInherit }, prober),
		geotag.WithCameraNames(cameraNames),
		geotag.WithCaptureZones(captureZones),
		geotag.WithZoneReresolve(reresolveZoneEdges),
		geotag.WithTelemetryReader(prober),
		geotag.WithNotify(func() { hub.Broadcast(); captureOffsetWorker.Kick() }),
		geotag.WithKicks(geotagKicks))
	settingsStore.Subscribe(func(_ *config.Config) {
		geotagWorker.Kick()
	})
	geotagWorker.Start(ctx, 0)
	captureClockWorker := captureclock.Start(ctx, database, engine, log, func() {
		geotagWorker.RewindSuggestions()
		hub.Broadcast()
		captureOffsetWorker.Kick()
	})
	settingsStore.Subscribe(func(_ *config.Config) {
		captureClockWorker.Kick()
	})
	// Re-applies the camera name table to existing assets: once now (so the
	// built-in defaults reach an existing library) and after every save.
	cameraNamesWorker := cameranames.Start(ctx, database, cameraNames, log, hub.Broadcast)
	// Store.Apply queues the pass in the save's own transaction only when
	// cameraNames changes; requeue here (a batch may have used the old table)
	// only then too, so an unrelated save does not restart a pass.
	prevCameraNames := settingsStore.Effective().CameraNames
	settingsStore.Subscribe(func(c *config.Config) {
		if c == nil || slices.Equal(c.CameraNames, prevCameraNames) {
			return
		}
		prevCameraNames = c.CameraNames
		cameraNamesWorker.Requeue(ctx)
	})

	// Face recognition (docs/people.md): opt-in (faces.enabled), detection in
	// an immich-machine-learning service. Frames and stills are read like
	// thumbnails; crops live next to them on the /data volume.
	faceCacheDir := cfg.Thumbnails.CacheDir
	if faceCacheDir == "" {
		faceCacheDir = "/data/thumbs"
	}
	faceDecoder := thumbCache
	if faceDecoder == nil {
		faceDecoder = thumbs.New(faceCacheDir, guard, prober, 0)
	}
	faceCrops := faces.NewCrops(faces.CropDir(faceCacheDir))
	faceWorker := faces.NewWorker(database, guard, prober, faceDecoder, faceCrops,
		func() faces.Config { return facesConfig(settingsStore.Effective().Faces) },
		cfg.Faces.Concurrency, log, faces.WithNotify(hub.Broadcast))
	settingsStore.Subscribe(func(_ *config.Config) { faceWorker.Kick() })
	faceWorker.Start(ctx, 0)

	// Smart search (docs/smart-search.md): opt-in (smartSearch.enabled), CLIP
	// in the same immich-machine-learning service as faces (faces.mlUrl).
	// The worker owns the in-memory index; the searcher only reads it.
	smartCfg := func() smartsearch.Config { return smartSearchConfig(settingsStore.Effective()) }
	smartWorker := smartsearch.NewWorker(database, guard, prober, faceDecoder, smartIndex,
		smartCfg, cfg.SmartSearch.Concurrency, log, smartsearch.WithNotify(hub.Broadcast),
		smartsearch.WithIndexed(func(ctx context.Context, nodeID int64) {
			n, err := engine.ProposeClipLineage(ctx, nodeID)
			if err != nil {
				log.Warn("graph: clip lineage proposal failed", "node", nodeID, "err", err)
				return
			}
			if n > 0 {
				hub.Broadcast()
			}
		}))
	settingsStore.Subscribe(func(_ *config.Config) { smartWorker.Kick() })
	smartWorker.Start(ctx, 0)
	smartSearcher := smartsearch.NewSearcher(smartIndex, smartCfg, nil)

	// Spoken-word transcription (docs/transcription.md): opt-in
	// (transcribe.enabled), an OpenAI-compatible engine on the private
	// network. ffprobe, ffmpeg and the HTTP call run outside transactions.
	transcribeCfg := func() transcribe.Config { return transcribeConfig(settingsStore.Effective()) }
	transcribeWorker := transcribe.NewWorker(database, guard, prober, transcribeCfg,
		cfg.Transcribe.Concurrency, log, transcribe.WithNotify(hub.Broadcast))
	settingsStore.Subscribe(func(_ *config.Config) { transcribeWorker.Kick() })
	transcribeWorker.Start(ctx, 0)

	// Opt-in LLM summaries and chapters of transcripts (docs/llm.md): the
	// worker always starts and reads the live settings, so it sends and
	// writes nothing until llm.enabled and llm.summaries.enabled are on.
	summaryWorker := summarize.NewWorker(database,
		func() llm.Config { return llm.FromConfig(settingsStore.Effective()) }, log,
		summarize.WithNotify(hub.Broadcast), summarize.WithSecretBox(secretBox))
	settingsStore.Subscribe(func(_ *config.Config) { summaryWorker.Kick() })
	summaryWorker.Start(ctx, 0)

	// On-screen text (docs/ocr.md): opt-in (ocr.enabled), a PaddleOCR
	// serving endpoint on the private network. Frame sampling shares the
	// face worker's decoder; the HTTP call runs outside transactions.
	ocrCfg := func() ocr.Config { return ocrConfig(settingsStore.Effective()) }
	ocrWorker := ocr.NewWorker(database, guard, faces.NewMediaFrames(prober, faceDecoder), ocrCfg,
		1, log, ocr.WithNotify(hub.Broadcast))
	settingsStore.Subscribe(func(_ *config.Config) { ocrWorker.Kick() })
	ocrWorker.Start(ctx, 0)

	// The one-off capture-time zone backfill (docs/configuration.md): started
	// from Settings, joined before the database closes. Its edge
	// re-resolution is the scan's own, so human edge reviews still win.
	// Nodes whose stem the startup backfill rewrote may now match a parent by
	// name (an editor suffix newly recognised), so resolve them again now the
	// engine exists. Each node is the scan's own resolve, so a human edge
	// review still wins.
	if len(changedStemIDs) > 0 {
		created := pipeline.ResolveStemChangedNodes(ctx, tzBackfillDeps, changedStemIDs)
		log.Info("re-resolved nodes with changed filename stems", "nodes", len(changedStemIDs), "edges", created)
	}
	tzBackfillWorker := tzbackfill.New(database, guard, captureZones, log,
		tzbackfill.WithNotify(func() { hub.Broadcast(); captureOffsetWorker.Kick() }),
		tzbackfill.WithOnMoved(func(_ []string) { geotagWorker.RewindSuggestions() }),
		tzbackfill.WithReresolve(reresolveZoneEdges))
	tzBackfillWorker.Start(ctx)

	spa, err := web.Dist()
	if err != nil {
		log.Error("embed spa", "err", err)
		exitStartup()
	}

	// Companion pairing: per-device API keys for /api/v1/agent/*.
	// The service is always constructed -- it's stateless and cheap --
	// but it only matters when the agent routes are reachable (they
	// are, behind the agent key check). Wiring the pairing service's
	// KeyLookup into the AgentConfig (see httpapi/server.go's Handler())
	// is what lets a device-paired API key authenticate. secretBox seals
	// credential material at rest (qr_svg + pairing_url); nil when
	// BRANCHDAM_SECRET_KEY is unset, in which case pairing_url stays
	// NULL and credential re-display degrades to QR-only.
	pairingService := pairing.NewService(database, log, pairingPepper, secretBox)

	// Seal any plaintext qr_svg rows left from before sealing existed.
	// SQL migrations cannot run the crypto, so this runs here, after
	// goose has applied migration 00034 (which added pairing_url).
	// Best-effort at boot: a failure logs but does not block startup --
	// the backfill is idempotent and reruns on the next boot.
	if _, err := pairingService.BackfillSealedCredentials(ctx); err != nil {
		log.Error("seal legacy pairing credentials", "err", err)
	}

	// Admin PATs (issue #453 PR E): the kubeadm-init bootstrap-token
	// pattern for unattended operator tooling. Mint once at startup if
	// configured and the bootstrap file doesn't already exist; refuse
	// to mint again on subsequent starts. The config field
	// (admin.bootstrapPAT, typically ${ADMIN_BOOTSTRAP_PAT}) wins; a
	// direct env var works too, so operators can bootstrap without
	// editing config.yaml.
	bootstrapValue := cfg.Admin.BootstrapPAT
	if bootstrapValue == "" {
		bootstrapValue = os.Getenv(auth.BootstrapMintsPAT)
	}
	if bootstrapValue != "" {
		dataDir := filepath.Dir(cfg.Database.Path)
		if _, err := auth.RunBootstrapPAT(ctx, database, patPepper, bootstrapValue, dataDir, log); err != nil {
			if errors.Is(err, auth.ErrBootstrapAlreadyMinted) {
				// consume-once: file exists from a prior boot, env var
				// still set. Continue silently -- the operator's
				// previous mint is in their vault, not ours.
				log.Info("admin bootstrap: PAT already minted, skipping",
					"path", filepath.Join(dataDir, auth.BootstrapPATFileName))
			} else {
				log.Error("admin bootstrap failed", "err", err.Error())
				exitStartup()
			}
		}
	}

	// Local auth: only built when the configured mode is anything other
	// than "forward". The service is also stateless and cheap, but
	// skipping it in forward-only mode means every existing test (and
	// every existing deployment that doesn't opt in) keeps its
	// current behavior byte-identical. The cookie HMAC key derives
	// from BRANCHDAM_SECRET_KEY via users.CookieKey; a missing or
	// invalid key is a hard error here (Hermes #407 review) because
	// falling back to a public dev constant would mean every session
	// cookie in production is signed with a known key.
	var localAuthDeps *httpapi.LocalAuthDeps
	authMode := auth.AuthMode(cfg.Auth.Mode)
	if authMode != "" && !authMode.Valid() {
		// config.Load already rejects an unknown mode; this is the
		// backstop so a config path that skips Load can't silently
		// fall back to forward-only either.
		log.Error("auth: unknown auth.mode -- refusing to boot. Use forward, local or both.", "mode", cfg.Auth.Mode)
		exitStartup()
	}
	switch authMode {
	case "":
		authMode = auth.AuthModeForward
		cfg.Auth.Mode = string(authMode)
	case auth.AuthModeLocal, auth.AuthModeBoth:
		rawKey := os.Getenv("BRANCHDAM_SECRET_KEY")
		// CookieKey returns nil when the secret is missing/empty/not a
		// 32-byte base64 value. Hand the user a clear error so they
		// don't silently boot with a guessable cookie HMAC.
		if _, err := base64.StdEncoding.DecodeString(rawKey); err != nil || len(rawKey) == 0 {
			log.Error("auth: auth.mode is local or both, but BRANCHDAM_SECRET_KEY is missing or invalid -- refusing to boot. Set a 32-byte base64 key in BRANCHDAM_SECRET_KEY before enabling local auth.")
			exitStartup()
		}
		usersService := users.NewService(database, rawKey, users.ServiceOptions{
			Log:   log,
			Argon: argonParams(cfg.Auth.Local.Argon),
		})
		rlCfg, err := rateLimitConfig(cfg.Auth.Local.RateLimit)
		if err != nil {
			log.Error("auth: invalid rate-limit config", "err", err.Error())
			exitStartup()
		}
		idleTimeout, err := parseOptionalDuration("idleTimeout", cfg.Auth.Local.IdleTimeout)
		if err != nil {
			log.Error("auth: invalid config", "err", err.Error())
			exitStartup()
		}
		absoluteTimeout, err := parseOptionalDuration("absoluteTimeout", cfg.Auth.Local.AbsoluteTimeout)
		if err != nil {
			log.Error("auth: invalid config", "err", err.Error())
			exitStartup()
		}
		loginLimiter := ratelimit.NewFromConfig(rlCfg)
		// resetLimiter is a separate sliding-window failure budget for
		// the password-reset endpoints (PR #409, Hermes review).
		// Rationale: the existing loginLimiter never records failures
		// from the reset endpoints (they don't call RecordFailure),
		// so wrong-token confirms accumulate no cool-off; meanwhile a
		// user who tripped the loginLimiter (the most likely state of
		// someone who forgot their password) gets 429 on
		// /password-reset/request for the cool-off window. A separate
		// budget also gives /confirm its own failure counter, so
		// wrong-token attempts eventually cool off. Per-IP, same
		// defensive posture as loginLimiter (no per-account, to avoid
		// leaking which addresses are registered via lockout timing).
		resetLimiter := ratelimit.NewFromConfig(rlCfg)
		// mfaChallengeLimiter is a per-IP sliding-window failure budget
		// for /api/v1/mfa/challenge (Issue 2, PR #459 review): a 6-digit
		// TOTP with +/-1 drift gives ~333k guesses per step, so a
		// password-holder who reached /mfa/challenge could otherwise
		// brute-force 3 tries per 30s. 5/min/IP matches loginLimiter's
		// default fast threshold (60s cool-off after 5 failures).
		mfaChallengeLimiter := ratelimit.NewFromConfig(rlCfg)
		// mfaDisableLimiter is a per-IP sliding-window failure budget
		// for /api/v1/mfa/disable (PR #459 review follow-up). The
		// endpoint takes password + 6-digit TOTP, so without
		// throttling a password-holder who reaches it could brute-
		// force the TOTP and permanently remove MFA. Same default
		// Config as mfaChallengeLimiter (5 failures/min -> 60s
		// cool-off) -- reusing the threshold keeps operator mental
		// model simple.
		mfaDisableLimiter := ratelimit.NewFromConfig(rlCfg)
		sessionMw := session.New(usersService, session.Config{
			CookieName:      cfg.Auth.Local.CookieName, // blank -> "branchdam_session"
			IdleTimeout:     idleTimeout,               // zero -> 24h
			AbsoluteTimeout: absoluteTimeout,           // zero -> 30d
			Log:             log,
		})
		// Password-reset service: PR #409. tokenTTL defaults to 24h;
		// operators can tighten (homelab) or loosen (1h, with active
		// monitoring) via auth.local.passwordReset.tokenTTL. The
		// service is built unconditionally because the rate-limiter
		// and the admin panel both need access to it regardless of
		// whether any user has actually minted a token yet.
		//
		// Blank value -> 24h: existing local/both-mode deployments that
		// upgrade without adding the new config key would otherwise fail
		// to boot, because time.ParseDuration("") returns an error and
		// the < 0 default at the next line is unreachable for an empty
		// string. The hard-fail is reserved for non-empty malformed
		// values, which are operator typos.
		var resetTTL time.Duration
		if raw := cfg.Auth.Local.PasswordReset.TokenTTL; raw == "" {
			resetTTL = 24 * time.Hour
		} else if d, err := time.ParseDuration(raw); err != nil {
			log.Error("auth: invalid auth.local.passwordReset.tokenTTL -- refusing to boot", "value", raw, "err", err.Error())
			exitStartup()
		} else {
			resetTTL = d
		}
		if resetTTL <= 0 {
			resetTTL = 24 * time.Hour
		}
		passwordResetService := users.NewPasswordResetService(usersService, users.PasswordResetServiceOptions{
			TokenTTL: resetTTL,
		})
		emailNotifier := email.New(email.Config{
			Provider: cfg.Auth.Email.Provider,
			Host:     cfg.Auth.Email.Host,
			Port:     cfg.Auth.Email.Port,
			Username: cfg.Auth.Email.Username,
			Password: cfg.Auth.Email.Password,
			From:     cfg.Auth.Email.From,
			TLS:      cfg.Auth.Email.TLS,
			BaseURL:  cfg.Auth.Email.BaseURL,
		}, log)
		localAuthDeps = &httpapi.LocalAuthDeps{
			Users:               usersService,
			LoginLimiter:        loginLimiter,
			ResetLimiter:        resetLimiter,
			SessionMw:           sessionMw,
			Reset:               passwordResetService,
			Email:               emailNotifier,
			MFA:                 mfa.NewService(database, secretBox, log),
			MFAChallengeLimiter: mfaChallengeLimiter,
			MFADisableLimiter:   mfaDisableLimiter,
			AuthMode:            authMode,
		}
		// Pre-build the JIT provisioner closure so httpapi/Handler()
		// can pass it to auth.RouteWithConfigAndJIT. nil when no admin
		// groups are configured -- the route then skips JIT entirely.
		if len(cfg.Auth.Forward.AdminGroups) > 0 {
			localAuthDeps.JIT = users.JITProvisioner(usersService, cfg.Auth.Forward.AdminGroups, cfg.Auth.Forward.RequireEmailForJIT, log)
			log.Info("auth: forward-JIT provisioning enabled", "adminGroups", cfg.Auth.Forward.AdminGroups, "requireEmail", cfg.Auth.Forward.RequireEmailForJIT)
		}
		log.Info("auth: local auth enabled", "mode", authMode)
	}

	srv := httpapi.New(httpapi.Deps{
		Config: &cfg, Settings: settingsStore, Log: log, DB: database, Guard: guard, Prober: prober,
		Pool: hashPool, ProbePool: probePool, Dedup: ingestDedup, ReadLimiter: readLimiter,
		Engine: engine, Hub: hub, SPA: spa, Version: version,
		Tracker: scanTracker, Shutdown: ctx.Done(), ThumbCache: thumbCache,
		HashBackfillPolicy: cfg.Workers.FullHashPolicy,
		RequestRestart:     requestRestart,
		Pairing:            pairingService,
		PAT:                auth.NewPATService(database, patPepper).WithAdminConfirmMaxAge(time.Duration(cfg.Authz.AdminConfirmMaxAge)),
		LocalAuth:          localAuthDeps,
		Attribution:        attributionSvc,
		Audit:              auditSvc,
		Watcher:            supervisor,
		Geotag:             geotagWorker,
		Faces:              faceWorker,
		SmartSearch:        smartSearcher,
		TagRules:           smartWorker,
		TagSuggestions:     smartWorker,
		CaptureTZBackfill:  tzBackfillWorker,
		Summaries:          summaryWorker,
		Transcriber:        transcribeWorker,
		OCR:                ocrWorker,
		ClipWorker:         smartWorker,
		FaceCrops:          faceCrops,
		ImmichPeople:       immichSupervisor,
		TUS:                tusStore,
	})
	httpServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       time.Duration(cfg.HTTP.ReadTimeoutSecs) * time.Second,
		WriteTimeout:      time.Duration(cfg.HTTP.WriteTimeoutSecs) * time.Second,
	}

	runErr := run(ctx, stop, log, httpServer, supervisor, sweeper, scanTracker, immichSupervisor, drainer, inboxPoller, trashWorker, thumbWorker, clipWorker, rehashWorker, hashBackfillWorker, reprobeWorker, geotagWorker, faceWorker, smartWorker, transcribeWorker, summaryWorker, ocrWorker, tzBackfillWorker, captureClockWorker, captureOffsetWorker, cameraNamesWorker, tusStore, func() { srv.WaitRepath(); srv.WaitSidecars() }, hashPool, probePool, prober, &dbUnsafeToClose)
	closeDatabase(log, database, dbUnsafeToClose)
	if runErr != nil {
		log.Error("run", "err", runErr)
		os.Exit(1)
	}

	// A restart request (POST /api/v1/restart) reached here via the exact
	// same shutdown path as SIGTERM -- run() has already returned cleanly
	// and the database is closed. Re-exec in place rather than falling off
	// the end of main: unlike relying on a supervisor to restart an exited
	// process (compose.yaml's restart: unless-stopped), this works
	// identically under Docker, systemd, and a bare `go run`/`make dev-api`
	// with no supervisor at all. execve replaces the whole process image
	// (all threads, not just this goroutine), so a goroutine leaked by a
	// timed-out waitBounded join inside run() cannot survive into the new
	// process -- strictly safer than the plain-exit path, which merely
	// races the OS reaping the same leak. os.Executable(), not os.Args[0],
	// which can be a relative path that a changed working directory would
	// resolve wrong. Inherits the current environment: config.yaml IS
	// re-read from disk, but .env is NOT (Compose injects it only at
	// container start) -- see docs/operations.md.
	if restartRequested.Load() {
		log.Info("restarting")
		exe, err := os.Executable()
		if err == nil {
			err = syscall.Exec(exe, os.Args, os.Environ())
			// syscall.Exec only returns on failure -- success replaces this
			// process entirely and nothing below ever runs.
		}
		log.Error("restart: exec failed, exiting for a supervisor to restart instead", "err", err)
		os.Exit(1)
	}
}

// run starts httpServer, blocks until ctx is cancelled (SIGTERM/SIGINT, or a
// serve-time error below calling stop()), then runs the bounded shutdown
// sequence: httpServer.Shutdown followed by joining every background
// goroutine that might still hold the writer DB connection. It returns a
// non-nil error when ListenAndServe fails for a reason other than a normal
// Shutdown-triggered close (e.g. the configured listenAddr is already in
// use) -- previously such a failure logged an error and fell through this
// exact same shutdown path with a nil result, so the process exited 0 even
// though it never successfully started serving (#123).
func run(ctx context.Context, stop context.CancelFunc, log *slog.Logger, httpServer *http.Server,
	supervisor *pipeline.WatcherSupervisor, sweeper *pipeline.SweeperSupervisor, scanTracker *pipeline.ScanTracker,
	immichSupervisor *sync.Supervisor, drainer *agent.Drainer, inboxPoller *inbox.Poller, trashWorker *prune.TrashWorker, thumbWorker *thumbs.Worker, clipWorker *thumbs.ClipWorker, rehashWorker *rehash.Worker,
	hashBackfillWorker *hashbackfill.Worker,
	reprobeWorker *reprobe.Worker,
	geotagWorker *geotag.Worker, faceWorker *faces.Worker, smartWorker *smartsearch.Worker, transcribeWorker *transcribe.Worker, summaryWorker *summarize.Worker, ocrWorker *ocr.Worker, tzBackfillWorker *tzbackfill.Worker, captureClockWorker *captureclock.Worker, captureOffsetWorker *captureoffset.Worker, cameraNamesWorker *cameranames.Worker, tusStore *tusupload.Store,
	waitSidecars func(),
	hashPool, probePool *workers.Pool[string], prober *probe.Prober, dbUnsafeToClose *bool,
) error {
	// Buffered so the goroutine never blocks sending its result, whether or
	// not run() is still around to receive it by the time it does.
	serveErr := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", httpServer.Addr)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("http server", "err", err)
			serveErr <- err
			stop()
			return
		}
		serveErr <- nil
	}()

	<-ctx.Done()
	log.Info("shutting down")

	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		// Deliberately NOT returning here: a scan or watcher goroutine
		// started before shutdown began may still be running and holding
		// the writer connection (pipeline.ScanTracker / WatcherSupervisor),
		// and returning early would skip joining them below -- tearing the
		// process down mid-write exactly like an unclean crash, the thing
		// this whole sequence exists to avoid. httpServer.Shutdown has two
		// distinct failure modes, not one: an early listener-Close error
		// (returned while shutdownCtx still has most of its budget left),
		// or -- the realistic case -- shutdownCtx's own deadline firing,
		// which means requests/connections were still active when the
		// timeout hit. Either way, joining the background work below is
		// exactly what should happen next, not a reason to skip past it.
		log.Error("shutdown error, continuing to join background work before exit", "err", err)
	}

	// The joins below get their OWN fresh deadline, deliberately NOT
	// shutdownCtx: in the realistic failure case above, shutdownCtx is
	// already expired by the time Shutdown returns its error, so reusing it
	// here would give every waitBounded call effectively zero real time
	// before giving up -- silently defeating the whole point of falling
	// through instead of exiting immediately, while still logging
	// "timed out" as if each component had gotten a real drain window.
	joinCtx, joinCancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer joinCancel()
	if supervisor != nil {
		// Watchers already stopped on ctx.Done; Wait() joins each location's
		// consumer goroutine, which holds the writer DB and calls Commit
		// directly (never Pool.Submit), so it must finish before db.Close.
		if !waitBounded(joinCtx, log, "supervisor.Wait()", supervisor.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if sweeper != nil {
		// Sweepers already stopped scheduling new passes on ctx.Done; Wait()
		// joins each location's in-flight pass (runOneSweep), which holds
		// the writer DB, so it must finish before db.Close.
		if !waitBounded(joinCtx, log, "sweeper.Wait()", sweeper.Wait) {
			*dbUnsafeToClose = true
		}
	}
	// scanTracker.Wait() joins every in-flight RunScan goroutine (started
	// via POST /api/v1/scan) before the database closes.
	if !waitBounded(joinCtx, log, "scanTracker.Wait()", scanTracker.Wait) {
		*dbUnsafeToClose = true
	}
	if immichSupervisor != nil {
		// The worker immichSupervisor currently owns, if any, is ctx-bound
		// (Start's derived context is cancelled by ctx.Done()); Wait joins
		// it before the database closes, matching the supervisor/scan
		// paths. Wait() itself is also a safe no-op when Immich was never
		// configured or Reload last left it stopped.
		if !waitBounded(joinCtx, log, "immichSupervisor.Wait()", immichSupervisor.Wait) {
			*dbUnsafeToClose = true
		}
	}
	// drainer.Start's loop already stopped scheduling new passes on
	// ctx.Done; Wait() joins its current pass (each event its own
	// transaction against the writer DB) before the database closes.
	if !waitBounded(joinCtx, log, "drainer.Wait()", drainer.Wait) {
		*dbUnsafeToClose = true
	}
	// The trash worker's reconcile pass records purges on the writer DB
	// (one short transaction per node); join it before the database closes.
	if inboxPoller != nil {
		if !waitBounded(joinCtx, log, "inboxPoller.Wait()", inboxPoller.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if trashWorker != nil {
		if !waitBounded(joinCtx, log, "trashWorker.Wait()", trashWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if thumbWorker != nil {
		// Same reasoning as drainer.Wait() above: thumbWorker's own pass
		// holds the writer DB connection (each node's SetThumbState is its
		// own transaction) and must finish before db.Close.
		if !waitBounded(joinCtx, log, "thumbWorker.Wait()", thumbWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if clipWorker != nil {
		// An in-flight ffmpeg is killed on ctx.Done without recording
		// anything; Wait joins the loop and drains the pool before db.Close.
		if !waitBounded(joinCtx, log, "clipWorker.Wait()", clipWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if rehashWorker != nil {
		// The in-flight file hash aborts on ctx.Done without recording
		// anything; Wait joins the loop (each outcome its own short
		// writer transaction) before db.Close.
		if !waitBounded(joinCtx, log, "rehashWorker.Wait()", rehashWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if hashBackfillWorker != nil {
		// Same shape as rehashWorker: an in-flight read aborts on ctx.Done
		// without recording anything; Wait joins the loop and drains the
		// pool (each outcome its own short writer transaction) before
		// db.Close.
		if !waitBounded(joinCtx, log, "hashBackfillWorker.Wait()", hashBackfillWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if reprobeWorker != nil {
		// The in-flight file's commit is one short writer transaction; the
		// loop stops on ctx.Done and Wait joins it before db.Close.
		if !waitBounded(joinCtx, log, "reprobeWorker.Wait()", reprobeWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if geotagWorker != nil {
		// Its loop stops on ctx.Done; Wait joins the current pass (which
		// may include an in-flight InheritMetadata call) before db.Close.
		if !waitBounded(joinCtx, log, "geotagWorker.Wait()", geotagWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if faceWorker != nil {
		// The pass loop stops on ctx.Done; Wait joins it and drains the
		// pool, whose in-flight scans end with one short writer transaction.
		if !waitBounded(joinCtx, log, "faceWorker.Wait()", faceWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if smartWorker != nil {
		// Same shape as the face worker: each in-flight embed ends with one
		// short writer transaction.
		if !waitBounded(joinCtx, log, "smartWorker.Wait()", smartWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if transcribeWorker != nil {
		// Same shape as the smart-search worker: each in-flight
		// transcription ends with one short writer transaction, and the
		// temporary audio file is removed outside it.
		if !waitBounded(joinCtx, log, "transcribeWorker.Wait()", transcribeWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if summaryWorker != nil {
		// Each summary ends with one short writer transaction; the LLM
		// call itself runs outside it.
		if !waitBounded(joinCtx, log, "summaryWorker.Wait()", summaryWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if ocrWorker != nil {
		// Same shape as the transcription worker: each in-flight scan ends
		// with one short writer transaction.
		if !waitBounded(joinCtx, log, "ocrWorker.Wait()", ocrWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if tzBackfillWorker != nil {
		// Each page of the capture-time backfill ends with one short writer
		// transaction; Wait also refuses new jobs.
		if !waitBounded(joinCtx, log, "tzBackfillWorker.Wait()", tzBackfillWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if captureClockWorker != nil {
		if !waitBounded(joinCtx, log, "captureClockWorker.Wait()", captureClockWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if captureOffsetWorker != nil {
		if !waitBounded(joinCtx, log, "captureOffsetWorker.Wait()", captureOffsetWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if cameraNamesWorker != nil {
		if !waitBounded(joinCtx, log, "cameraNamesWorker.Wait()", cameraNamesWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if waitSidecars != nil {
		// The sidecar write-back's debounce timer and an in-flight flush
		// (file writes, then one actor_audit write each) end before db.Close.
		if !waitBounded(joinCtx, log, "sidecar write-back", waitSidecars) {
			*dbUnsafeToClose = true
		}
	}
	if tusStore != nil {
		// The expiry sweep stops on ctx.Done; Wait joins it before the
		// process exits. It touches only the staging directory, never the
		// database, so a slow pass cannot block the writer.
		if !waitBounded(joinCtx, log, "tusStore.Wait()", tusStore.Wait) {
			*dbUnsafeToClose = true
		}
	}

	// Drain waits for worker goroutines to finish their current job before the
	// database closes. The hash pool goes first: a hash job may be blocked
	// handing its result to the probe pool, and that SubmitWait returns false
	// immediately once the (already cancelled) probe pool's context is done.
	if !waitBounded(joinCtx, log, "hashPool.Drain()", hashPool.Drain) {
		*dbUnsafeToClose = true
	}
	if !waitBounded(joinCtx, log, "probePool.Drain()", probePool.Drain) {
		*dbUnsafeToClose = true
	}
	// Close the shared read pool after both scan and thumbnail work joins.
	prober.Close()
	log.Info("server stopped")

	// By this point httpServer.Shutdown has returned, which per net/http's
	// own contract means ListenAndServe has already (or is about to have)
	// returned too -- so serveErr is either already populated or about to
	// be, well within this bound. A genuine serve-time error (e.g. a bind
	// failure) takes priority over a nil/clean result: it's the reason ctx
	// was cancelled in the first place, and the caller needs to know
	// startup never actually succeeded.
	select {
	case err := <-serveErr:
		return err
	case <-time.After(100 * time.Millisecond):
		return nil
	}
}

// waitBounded blocks on waitFunc until it returns or ctx is done, whichever
// comes first, returning whether waitFunc completed within ctx's deadline.
// The goroutine running waitFunc is leaked if ctx's deadline wins (it may
// still be blocked on real work) -- acceptable here since this only runs
// once, immediately before process exit.
func waitBounded(ctx context.Context, log *slog.Logger, name string, waitFunc func()) bool {
	done := make(chan struct{})
	go func() {
		waitFunc()
		close(done)
	}()

	select {
	case <-done:
		return true
	case <-ctx.Done():
		log.Warn("shutdown wait timed out", "component", name, "err", ctx.Err())
		return false
	}
}

// closeDatabase is main()'s single database.Close() call site, skipped
// when unsafe is true (see dbUnsafeToClose's doc comment above).
func closeDatabase(log *slog.Logger, database *db.DB, unsafe bool) {
	if unsafe {
		log.Error("shutdown: skipping database close -- a background goroutine may still hold the writer connection")
		return
	}
	if err := database.Close(); err != nil {
		log.Error("close database", "err", err)
	}
}

// facesConfig converts the settings view into the worker's config.
func facesConfig(c config.Faces) faces.Config {
	return faces.Config{
		Enabled: c.Enabled, MLURL: c.MLURL, Model: c.Model,
		MinScore: float64(c.MinScorePercent) / 100, AutoAssign: float64(c.AutoAssignPercent) / 100,
		FrameIntervalSec: c.FrameIntervalSec, MaxFramesPerClip: c.MaxFramesPerClip, FrameMaxPx: c.FrameMaxPx,
	}
}

// smartSearchConfig converts the settings view into smart search's config.
// The engine URL is faces.mlUrl: one Immich ML service serves both.
// config.yaml values bypass the registry validators, so an out-of-range
// minScorePercent or maxResults falls back to its default here instead of
// matching everything or lifting the documented cap, and a non-positive
// frameIntervalSec or maxFramesPerClip falls back instead of silently
// indexing every clip from a single frame.
// transcribeConfig converts the settings view into the worker's config.
// config.yaml values bypass the registry validators, so an out-of-range
// maxDurationMin falls back to its default here.
func transcribeConfig(c *config.Config) transcribe.Config {
	maxDuration := c.Transcribe.MaxDurationMin
	if maxDuration < 1 {
		maxDuration = 120 // config.go default
	}
	return transcribe.Config{
		Enabled: c.Transcribe.Enabled, URL: c.Transcribe.URL, Model: c.Transcribe.Model,
		Language: c.Transcribe.Language, Languages: c.Transcribe.Languages,
		MaxDurationMin: maxDuration,
		WordTimestamps: c.Transcribe.WordTimestamps, SpeechFilter: c.Transcribe.SpeechFilter,
	}
}

// ocrConfig converts the settings view into the worker's config. config.yaml
// values bypass the registry validators, so an out-of-range confidence or
// frame cap falls back to the documented default in ocr.Config.
func ocrConfig(c *config.Config) ocr.Config {
	return ocr.Config{
		Enabled: c.OCR.Enabled, URL: c.OCR.URL,
		MinConfidencePercent: c.OCR.MinConfidencePercent,
		MaxFramesPerClip:     c.OCR.MaxFramesPerClip,
	}
}

func smartSearchConfig(c *config.Config) smartsearch.Config {
	minScore, maxResults := c.SmartSearch.MinScorePercent, c.SmartSearch.MaxResults
	if minScore < 1 || minScore > 99 {
		minScore = 18 // config.go default
	}
	if maxResults < 1 {
		maxResults = 2000 // config.go default
	}
	frameInterval, maxFrames := c.SmartSearch.FrameIntervalSec, c.SmartSearch.MaxFramesPerClip
	if frameInterval < 1 {
		frameInterval = 5 // config.go default
	}
	if maxFrames < 1 {
		maxFrames = 360 // config.go default
	}
	return smartsearch.Config{
		Enabled: c.SmartSearch.Enabled, MLURL: c.Faces.MLURL, Model: c.SmartSearch.Model,
		MinScore: float64(minScore) / 100, MaxResults: maxResults,
		FrameIntervalSec: frameInterval, MaxFramesPerClip: maxFrames,
	}
}

// clipLineageConfig converts the settings view into the CLIP lineage
// resolver's config. config.yaml values bypass the registry validators, so
// an out-of-range minScore or maxCandidates falls back to its default.
func clipLineageConfig(c *config.Config) graph.ClipLineageConfig {
	minScore, maxCand := c.Graph.ClipLineage.MinScore, c.Graph.ClipLineage.MaxCandidates
	if minScore < 1 || minScore > 99 {
		minScore = graph.DefaultClipLineageMinScorePercent
	}
	if maxCand < 1 || maxCand > 20 {
		maxCand = graph.DefaultClipLineageMaxCandidates
	}
	return graph.ClipLineageConfig{
		Enabled:           c.Graph.ClipLineage.Enabled,
		SmartSearchUsable: smartSearchConfig(c).Usable(),
		MinScore:          float64(minScore) / 100,
		MaxCandidates:     maxCand,
	}
}

// clipIndex adapts smart search's index to graph.ClipIndex.
type clipIndex struct{ idx *smartsearch.Index }

func (c clipIndex) Has(nodeID int64) bool { return c.idx.Has(nodeID) }

func (c clipIndex) SimilarTo(source int64, candidates []int64, k int) ([]graph.ClipMatch, error) {
	matches, err := c.idx.Similar(smartsearch.SimilarQuery{
		Model: c.idx.Model(), Source: source, IDs: candidates, Max: k,
	})
	if errors.Is(err, smartsearch.ErrNoVectors) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]graph.ClipMatch, len(matches))
	for i, m := range matches {
		out[i] = graph.ClipMatch{NodeID: m.NodeID, Score: m.Score, FrameMs: m.SourceMs, CandFrameMs: m.FrameMs}
	}
	return out, nil
}

// startThumbWorker builds the thumbnail cache and, if thumbnails.enabled,
// the background generation worker. cacheDir is created here (not left to
// Cache.Write's own per-shard MkdirAll) so a misconfigured/unwritable path
// fails loudly at startup rather than on the worker's first pass or a
// client's first GET.
//
// The cache is built regardless of thumbnails.enabled: GET
// /api/v1/assets/{id}/thumbnail (internal/httpapi) must still be able to
// serve thumbnails generated while the worker was previously running, even
// if it's since been turned off -- only new generation is gated on the
// config flag. worker is nil when disabled or the cache dir couldn't be
// created; cache is nil only in the latter case.
func startThumbWorker(ctx context.Context, cfg *config.Config, database *db.DB, guard *storage.Guard, prober *probe.Prober, log *slog.Logger, hub *sse.Hub) (worker *thumbs.Worker, cache *thumbs.Cache) {
	cacheDir := cfg.Thumbnails.CacheDir
	if cacheDir == "" {
		cacheDir = "/data/thumbs"
	}
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		log.Error("thumbs: create cache dir, thumbnails unavailable", "cacheDir", cacheDir, "err", err)
		return nil, nil
	}
	cache = thumbs.New(cacheDir, guard, prober, cfg.Thumbnails.MaxEdgePx)
	dataDir := filepath.Dir(cacheDir)
	if cfg.Database.Path != "" && cfg.Database.Path != ":memory:" {
		dataDir = filepath.Dir(cfg.Database.Path)
	}
	cache.SetLUTDir(filepath.Join(dataDir, "luts"))
	if !cfg.Thumbnails.Enabled {
		return nil, cache
	}
	worker = thumbs.NewWorker(database, cache, log,
		thumbs.WithNudge(func() { hub.Broadcast() }),
		thumbs.WithConcurrency(cfg.Thumbnails.Workers))
	worker.Start(ctx, time.Duration(cfg.Thumbnails.IntervalSecs)*time.Second)
	log.Info("thumbs: worker started", "cacheDir", cacheDir)
	return worker, cache
}

// reconcileOrphanedScanJobs moves every scan_jobs row still RUNNING to
// FAILED before this process creates any scan_jobs row of its own --
// neither seedStorageLocations nor anything before this call writes
// scan_jobs, and the three producers that do (WatcherSupervisor.Start,
// SweeperSupervisor.Start, POST /api/v1/scan) all run later in startup --
// so every RUNNING row found here unambiguously predates this process. It
// was left behind by a crash (SIGKILL, OOM-kill, container hard-stop,
// power loss), not genuinely still in flight: a WATCH row is RUNNING for
// its entire process lifetime by design, and a FULL_SCAN/INCREMENTAL row
// only reaches a terminal state via the same process that created it. Must
// run before WatcherSupervisor.Start/SweeperSupervisor.Start below, or a
// reconciled row and a fresh row for the same location could momentarily
// both claim to represent "the" watch/sweep state for it.
//
// This assumes exclusive single-process ownership of the database file --
// there is no flock/pid guard anywhere in this codebase, and SQLite's WAL
// mode plus busy_timeout make concurrent access from two branchdam
// instances workable at the driver level, just not safe at this
// invariant's level: a second instance started against the same DB (e.g.
// running `go run ./cmd/branchdam` against a database a running container
// already owns) would mark the first instance's genuinely-live rows
// FAILED out from under it. Documented as a deployment assumption
// (single instance per database file), not enforced in code.
func reconcileOrphanedScanJobs(ctx context.Context, database *db.DB, log *slog.Logger) (int64, error) {
	var n int64
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		n, err = q.ReconcileOrphanedScanJobs(ctx, sql.NullString{
			String: "reconciled at startup: process restarted while this job was still RUNNING",
			Valid:  true,
		})
		return err
	})
	if err != nil {
		return 0, err
	}
	if n > 0 {
		log.Warn("pipeline: reconciled orphaned scan_jobs rows from a previous process", "count", n)
	}
	return n, nil
}

// pruneOldZeroEventWatchJobs deletes historical finished/cancelled WATCH rows
// older than 7 days that saw 0 files. A continuous WATCH job starts on every
// boot and ends CANCELLED on every clean shutdown, so over time repeated
// container/process restarts can accumulate many empty rows. Active jobs,
// recent jobs (< 7 days), and jobs that recorded activity (files_seen > 0)
// are retained.
func pruneOldZeroEventWatchJobs(ctx context.Context, database *db.DB, log *slog.Logger) (int64, error) {
	cutoff := clock.Now().Add(-7 * 24 * time.Hour).Unix()
	var n int64
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		n, err = q.PruneOldZeroEventWatchJobs(ctx, sql.NullInt64{Int64: cutoff, Valid: true})
		return err
	})
	if err != nil {
		return 0, err
	}
	if n > 0 {
		log.Info("pipeline: pruned old zero-event watch job records", "count", n)
	}
	return n, nil
}

// seedStorageLocations applies config.yaml's storageLocations list
// idempotently on every startup (UpsertStorageLocation, keyed on
// root_path's UNIQUE constraint) -- so branchDAM never depends on an
// operator running a separate migration/seed step when a mount is added or
// a tier is reconfigured.
func seedStorageLocations(ctx context.Context, database *db.DB, locations []config.StorageLocation) error {
	if len(locations) == 0 {
		return nil
	}
	return database.InTx(ctx, func(q *sqlcgen.Queries) error {
		rootPaths := make([]string, 0, len(locations))
		for _, loc := range locations {
			isVirtual := int64(0)
			if loc.IsVirtual() {
				isVirtual = 1
			}
			readOnly := int64(0)
			if loc.ReadOnly || isVirtual == 1 {
				readOnly = 1
			}
			prunable := int64(0)
			ttlHours := loc.CacheTTLHours
			inbox := int64(0)
			if loc.Prunable {
				prunable = 1
			}
			if loc.Inbox {
				inbox, prunable, ttlHours = 1, 0, 0
			}
			if _, err := q.UpsertStorageLocation(ctx, sqlcgen.UpsertStorageLocationParams{
				Name: loc.Name, RootPath: loc.RootPath, Tier: loc.Tier,
				ReadOnly: readOnly, Prunable: prunable,
				CacheTtlHours: int64(ttlHours),
				IsVirtual:     isVirtual,
				Inbox:         inbox,
			}); err != nil {
				return err
			}
			rootPaths = append(rootPaths, loc.RootPath)
		}
		// M6: deactivate any previously active location whose root_path is
		// no longer configured -- an operator removing a location from
		// config.yaml should self-heal storage-health/UI state without a
		// manual DB edit, the same as a mount that simply vanished
		// (storage.LoadGuard, below). Safe to call unconditionally here:
		// rootPaths has at least one entry because of the len(locations)
		// == 0 early return above -- see DeactivateStorageLocationsNotIn's
		// doc comment for why an empty array would be dangerous.
		jsonRootPaths, err := json.Marshal(rootPaths)
		if err != nil {
			return fmt.Errorf("marshal configured root paths: %w", err)
		}
		_, err = q.DeactivateStorageLocationsNotIn(ctx, string(jsonRootPaths))
		return err
	})
}

// deactivateStorageLocations marks each given storage_locations row
// inactive (M6) -- called for locations storage.LoadGuard could not
// resolve at startup. A separate transaction from seedStorageLocations'
// since it depends on LoadGuard's result, which itself runs after (and
// depends on) seedStorageLocations having already committed.
func deactivateStorageLocations(ctx context.Context, database *db.DB, ids []int64) error {
	return database.InTx(ctx, func(q *sqlcgen.Queries) error {
		for _, id := range ids {
			if err := q.SetStorageLocationActive(ctx, sqlcgen.SetStorageLocationActiveParams{ID: id, IsActive: 0}); err != nil {
				return err
			}
		}
		return nil
	})
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func parseLogLevel(s string) slog.Level {
	switch strings.ToLower(s) {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// logLevel resolves the slog level from config, letting -debug override it.
func logLevel(cfgLevel string, debug bool) slog.Level {
	if debug {
		return slog.LevelDebug
	}
	return parseLogLevel(cfgLevel)
}

// logHandler builds the server's log handler for the logFormat setting.
func logHandler(w io.Writer, format string, level slog.Level) slog.Handler {
	opts := &slog.HandlerOptions{Level: level}
	if format == config.LogFormatJSON {
		return slog.NewJSONHandler(w, opts)
	}
	return slog.NewTextHandler(w, opts)
}

// setJSONDefaultLogger makes log the slog default and keeps the standard log
// package (net/http's server errors, goose's migration output) in JSON on w.
// Those lines have no level of their own, so they are written at INFO whatever
// logLevel says, as they are in text format. SetDefault's own bridge would
// drop them at warn or error.
func setJSONDefaultLogger(w io.Writer, log *slog.Logger) {
	slog.SetDefault(log)
	std := logHandler(w, config.LogFormatJSON, slog.LevelInfo)
	stdlog.SetOutput(slog.NewLogLogger(std, slog.LevelInfo).Writer())
}

// watchedFromConfig returns the config locations to watch: opt-in via config
// (`watch: true`) and never Tier 3 or virtual locations, regardless of config
// -- the master archive is not watched (spec Pillar 3's continuous ingest is
// for working tiers).
func watchedFromConfig(cfgs []config.StorageLocation) []config.StorageLocation {
	out := make([]config.StorageLocation, 0, len(cfgs))
	for _, c := range cfgs {
		if c.Watch && !c.Inbox && c.Tier != "TIER3_MASTER_ARCHIVE" && !c.IsVirtual() {
			out = append(out, c)
		}
	}
	return out
}

// resolveWatchedLocations looks up each watched config entry's storage_locations
// row (upserted by seedStorageLocations a moment earlier) and builds the
// storage.Location slice the supervisor needs. A watched entry with no row is
// a configuration error, surfaced immediately.
func resolveWatchedLocations(ctx context.Context, database *db.DB, cfgs []config.StorageLocation) ([]storage.Location, error) {
	out := make([]storage.Location, 0, len(cfgs))
	for _, c := range cfgs {
		row, err := database.Reader.GetStorageLocationByPath(ctx, c.RootPath)
		if err != nil {
			return nil, fmt.Errorf("watched location %q (%s): %w", c.Name, c.RootPath, err)
		}
		out = append(out, storage.Location{
			ID: row.ID, Name: row.Name, RootPath: row.RootPath, Tier: row.Tier, ReadOnly: row.ReadOnly != 0,
		})
	}
	return out, nil
}

// validatePruneConfig rejects a config where cacheTtlHours can never
// actually make a location eligible for TTL cache pruning (#61): set on a
// non-prunable location (the schema's own CHECK already restricts prunable
// to TIER1_LOCAL_SCRATCH, so this also catches every non-Tier-1 location),
// or negative. handlePrune's own ttlHours <= 0 check already treats a
// negative value the same as zero ("never eligible"), so a negative value
// would otherwise pass validation and then silently no-op forever --
// caught at startup instead, same as the positive-but-non-prunable case,
// so an operator's typo surfaces as a config error, not a purge that
// quietly never fires.
func validatePruneConfig(cfgs []config.StorageLocation) error {
	for _, c := range cfgs {
		if c.CacheTTLHours < 0 {
			return fmt.Errorf("storage location %q: cacheTtlHours must not be negative", c.Name)
		}
		// The inbox is never pruned; seeding clears both settings, so a config
		// value there is ignored rather than fatal. The settings API and its
		// overrides still refuse one, as on any non-prunable row.
		if c.CacheTTLHours > 0 && !c.Prunable && !c.Inbox {
			return fmt.Errorf("storage location %q: cacheTtlHours is set but prunable is false", c.Name)
		}
	}
	return nil
}

// sweptFromConfig returns the config locations to sweep: opt-in via config
// (`sweep: true`) and never Tier 3 or virtual locations, regardless of config.
// Unlike watchedFromConfig's rationale (continuous ingest is for working tiers),
// Tier 3 is the master archive -- the differential sweep there would only
// ever drive the MISSING sweep (which a manual POST /api/v1/scan already
// covers), so we never sweep it automatically.
func sweptFromConfig(cfgs []config.StorageLocation) []config.StorageLocation {
	out := make([]config.StorageLocation, 0, len(cfgs))
	for _, c := range cfgs {
		if c.Sweep && !c.Inbox && c.Tier != "TIER3_MASTER_ARCHIVE" && !c.IsVirtual() {
			out = append(out, c)
		}
	}
	return out
}

// resolveSweptLocations mirrors resolveWatchedLocations for swept
// locations, pairing each resolved storage.Location with its configured
// (or zero, meaning "use SweeperSupervisor's default") sweep interval.
func resolveSweptLocations(ctx context.Context, database *db.DB, cfgs []config.StorageLocation) ([]pipeline.SweptLocation, error) {
	out := make([]pipeline.SweptLocation, 0, len(cfgs))
	for _, c := range cfgs {
		row, err := database.Reader.GetStorageLocationByPath(ctx, c.RootPath)
		if err != nil {
			return nil, fmt.Errorf("swept location %q (%s): %w", c.Name, c.RootPath, err)
		}
		out = append(out, pipeline.SweptLocation{
			Location: storage.Location{
				ID: row.ID, Name: row.Name, RootPath: row.RootPath, Tier: row.Tier, ReadOnly: row.ReadOnly != 0,
			},
			Interval: time.Duration(c.SweepIntervalSecs) * time.Second,
		})
	}
	return out, nil
}

// warnOverlappingWatchAndSweep logs when a location has both fsnotify
// watching and the differential sweep enabled. Not a config error: the
// watcher bypasses the worker pool entirely (handleWatchItem calls
// processFile/Commit directly on its own consumer goroutine, never
// Pool.Submit), so the two mechanisms' per-key dedup windows never overlap
// -- a location can legitimately want both, e.g. while migrating a share
// from local disk to SMB. The combination is merely wasteful, not
// corrupting, for a quiescent file: the writer connection is
// SetMaxOpenConns(1), so both Commits serialize and the second sees a
// matching fast_hash and takes the Touch branch, not a version collision.
// A file still being copied mid-write is a pre-existing watcher exposure
// either way (handleWatchItem already hashes mid-copy files) -- not
// something this combination introduces.
func warnOverlappingWatchAndSweep(log *slog.Logger, watched, swept []config.StorageLocation) {
	sweptPaths := make(map[string]bool, len(swept))
	for _, c := range swept {
		sweptPaths[c.RootPath] = true
	}
	for _, c := range watched {
		if sweptPaths[c.RootPath] {
			log.Warn("pipeline: location has both watch and sweep enabled -- wasteful but not corrupting for a quiescent file (see AGENTS.md)",
				"location", c.Name, "rootPath", c.RootPath)
		}
	}
}
