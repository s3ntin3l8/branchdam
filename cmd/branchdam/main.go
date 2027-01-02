// Command branchdam runs the branchDAM server: it indexes configured storage
// locations into a version node graph, resolves lineage edges between them,
// and serves the SPA + REST/SSE API.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	stdlog "log"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/faces"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/ocr"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
	"github.com/s3ntin3l8/branchdam/internal/sse"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
	"github.com/s3ntin3l8/branchdam/internal/transcribe"
	"github.com/s3ntin3l8/branchdam/web"
)

// version is stamped at build time via -ldflags "-X main.version=...".
// Defaults to "dev" for local builds (see Dockerfile, added in PR 11).
var version = "dev"

func main() {
	cfgPath := flag.String("config", envOr("BRANCHDAM_CONFIG", "config.yaml"), "path to config file")
	debug := flag.Bool("debug", os.Getenv("BRANCHDAM_DEBUG") != "", "enable debug logging")
	healthcheck := flag.Bool("healthcheck", false, "probe the local /readyz endpoint and exit (for container HEALTHCHECK)")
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

	st, ok := openStorage(ctx, log, &cfg)
	if !ok {
		return
	}
	in := startIngest(ctx, stop, log, &cfg, st)
	if in == nil {
		return
	}
	defer in.peopleUnsubscribe()
	bg := startBackgroundWorkers(ctx, log, &cfg, st, in)
	defer bg.geotagUnsubscribe()

	spa, err := web.Dist()
	if err != nil {
		log.Error("embed spa", "err", err)
		in.exitStartup()
	}

	au := wireAuth(ctx, log, &cfg, st, in.exitStartup)

	srv, httpServer := newHTTPServer(ctx, log, &cfg, st, in, bg, au, spa, requestRestart)

	svc := newServices(st, in, bg, func() { srv.WaitRepath(); srv.WaitSidecars() }, srv.WaitBackgroundJobs)
	if err := runAndClose(ctx, stop, log, httpServer, svc, st.database); err != nil {
		log.Error("run", "err", err)
		os.Exit(1)
	}

	if restartRequested.Load() {
		reexec(log)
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
// covers), so we never sweep it automatically. `sweepEdits` is the one Tier-3
// opt-in: resolveSweptLocations marks it for the edit sweep instead, which
// has no MISSING sweep.
func sweptFromConfig(cfgs []config.StorageLocation) []config.StorageLocation {
	out := make([]config.StorageLocation, 0, len(cfgs))
	for _, c := range cfgs {
		archive := c.Tier == "TIER3_MASTER_ARCHIVE"
		if !c.Inbox && !c.IsVirtual() && ((c.Sweep && !archive) || (c.SweepEdits && archive)) {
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
			Edits:    c.Tier == "TIER3_MASTER_ARCHIVE",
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
