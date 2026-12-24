package main

import (
	"context"
	"encoding/base64"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/httpapi"
	"github.com/s3ntin3l8/branchdam/internal/inbox"
	"github.com/s3ntin3l8/branchdam/internal/pairing"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/secrets"
	"github.com/s3ntin3l8/branchdam/internal/settings"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/tusupload"
)

// storageDeps is what openStorage hands to the later startup stages.
type storageDeps struct {
	database       *db.DB
	secretBox      *secrets.Box
	pairingPepper  []byte
	patPepper      []byte
	settingsStore  *settings.Store
	guard          *storage.Guard
	tusStore       *tusupload.Store
	changedStemIDs []int64
	// skippedLocations is true when a storage location could not be loaded.
	skippedLocations bool
}

// openStorage fixes a demo clock, opens and normalises the database, resolves
// the settings overrides into *cfg, seeds the storage locations and builds the
// guard and the tus store. A startup failure exits the process. It returns
// false, with the database already closed, when ctx was cancelled during the
// normalisation passes.
func openStorage(ctx context.Context, log *slog.Logger, cfg *config.Config) (*storageDeps, bool) {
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

	settingsStore, err := settings.NewStore(ctx, database, *cfg, secretBox, log)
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
	*cfg = *settingsStore.Effective()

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
		return nil, false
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
		return nil, false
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
		return nil, false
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
		return nil, false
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

	return &storageDeps{
		database: database, secretBox: secretBox,
		pairingPepper: pairingPepper, patPepper: patPepper,
		settingsStore: settingsStore, guard: guard, tusStore: tusStore,
		changedStemIDs: changedStemIDs, skippedLocations: len(skippedLocationIDs) > 0,
	}, true
}
