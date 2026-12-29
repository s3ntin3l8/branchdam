package main

import (
	"context"
	"log/slog"
	"slices"
	"strconv"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/cameranames"
	"github.com/s3ntin3l8/branchdam/internal/captureclock"
	"github.com/s3ntin3l8/branchdam/internal/captureoffset"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/faces"
	"github.com/s3ntin3l8/branchdam/internal/geo"
	"github.com/s3ntin3l8/branchdam/internal/geotag"
	"github.com/s3ntin3l8/branchdam/internal/hashbackfill"
	"github.com/s3ntin3l8/branchdam/internal/inbox"
	"github.com/s3ntin3l8/branchdam/internal/llm"
	"github.com/s3ntin3l8/branchdam/internal/ocr"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/prune"
	"github.com/s3ntin3l8/branchdam/internal/rehash"
	"github.com/s3ntin3l8/branchdam/internal/reprobe"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
	"github.com/s3ntin3l8/branchdam/internal/summarize"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
	"github.com/s3ntin3l8/branchdam/internal/transcribe"
	"github.com/s3ntin3l8/branchdam/internal/tzbackfill"
	"github.com/s3ntin3l8/branchdam/internal/uploadhold"
)

// backgroundWorkers is what startBackgroundWorkers hands to the HTTP server and
// the shutdown sequence.
type backgroundWorkers struct {
	thumbWorker         *thumbs.Worker
	thumbCache          *thumbs.Cache
	clipWorker          *thumbs.ClipWorker
	trashWorker         *prune.TrashWorker
	inboxPoller         *inbox.Poller
	rehashWorker        *rehash.Worker
	hashBackfillWorker  *hashbackfill.Worker
	reprobeWorker       *reprobe.Worker
	captureOffsetWorker *captureoffset.Worker
	geotagWorker        *geotag.Worker
	captureClockWorker  *captureclock.Worker
	cameraNamesWorker   *cameranames.Worker
	faceCrops           *faces.Crops
	faceWorker          *faces.Worker
	smartWorker         *smartsearch.Worker
	smartSearcher       *smartsearch.Searcher
	transcribeWorker    *transcribe.Worker
	summaryWorker       *summarize.Worker
	ocrWorker           *ocr.Worker
	uploadHold          *uploadhold.Tracker
	tzBackfillWorker    *tzbackfill.Worker

	// geotagUnsubscribe is for main to defer.
	geotagUnsubscribe func()
}

// startBackgroundWorkers starts every worker from the thumbnailer to the
// capture-time backfill, and re-resolves the nodes whose stem the startup
// backfill changed. Call it after startIngest: the workers attribute their
// writes to the system user it provisions.
func startBackgroundWorkers(ctx context.Context, log *slog.Logger, cfg *config.Config, st *storageDeps, in *ingestDeps) *backgroundWorkers {
	database, guard, settingsStore := st.database, st.guard, st.settingsStore
	secretBox, changedStemIDs := st.secretBox, st.changedStemIDs
	prober, engine, hub := in.prober, in.engine, in.hub
	ingestDedup, readLimiter, smartIndex := in.ingestDedup, in.readLimiter, in.smartIndex
	attributionSvc, auditSvc := in.attributionSvc, in.auditSvc
	captureZones, cameraNames := in.captureZones, in.cameraNames

	thumbWorker, thumbCache := startThumbWorker(ctx, cfg, database, guard, prober, log, hub)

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
		prune.WithTrashHold(pipeline.TrashHoldLookup(database)),
		prune.WithReconcile(pipeline.ReconcilePurgedTrash(database, guard, onTrashPurged)))
	trashWorker.Start(ctx, 0)

	// Takes in finished exports from the inbox location, if one is
	// configured (docs/curation.md 5.1). An idle pass is one directory
	// listing.
	inboxPoller := inbox.NewPoller(database, guard, log, inbox.WithNotify(hub.Broadcast),
		inbox.WithFiling(pipeline.ScanDeps{
			Prober: prober, Engine: engine, FullHashPolicy: cfg.Workers.FullHashPolicy,
			DisablePerceptualHash: !cfg.Workers.PerceptualHash,
			CaptureZones:          captureZones, CameraNames: cameraNames,
		}, attributionSvc.SystemUserID()))
	inboxPoller.Start(ctx, 0)

	// Re-hashes files whose full_hash a paired device only asserted, so
	// they count as verified; only a Tier-3 master authorises pruning
	// (#505). Reads go through guard.OpenRead; always started, an idle
	// pass is one indexed query.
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

	// Face recognition, smart search and on-screen text start no new file
	// while files are being uploaded; the HTTP upload handlers feed it.
	uploadHold := uploadhold.New()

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
		cfg.Faces.Concurrency, log, faces.WithNotify(hub.Broadcast),
		faces.WithUploadHold(uploadHold))
	settingsStore.Subscribe(func(_ *config.Config) { faceWorker.Kick() })
	faceWorker.Start(ctx, 0)

	// Smart search (docs/smart-search.md): opt-in (smartSearch.enabled), CLIP
	// in the same immich-machine-learning service as faces (faces.mlUrl).
	// The worker owns the in-memory index; the searcher only reads it.
	smartCfg := func() smartsearch.Config { return smartSearchConfig(settingsStore.Effective()) }
	smartWorker := smartsearch.NewWorker(database, guard, prober, faceDecoder, smartIndex,
		smartCfg, cfg.SmartSearch.Concurrency, log, smartsearch.WithNotify(hub.Broadcast),
		smartsearch.WithUploadHold(uploadHold),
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
		1, log, ocr.WithNotify(hub.Broadcast), ocr.WithUploadHold(uploadHold))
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

	return &backgroundWorkers{
		thumbWorker: thumbWorker, thumbCache: thumbCache, clipWorker: clipWorker,
		trashWorker: trashWorker, inboxPoller: inboxPoller, rehashWorker: rehashWorker,
		hashBackfillWorker: hashBackfillWorker, reprobeWorker: reprobeWorker,
		captureOffsetWorker: captureOffsetWorker, geotagWorker: geotagWorker,
		captureClockWorker: captureClockWorker, cameraNamesWorker: cameraNamesWorker,
		faceCrops: faceCrops, faceWorker: faceWorker, smartWorker: smartWorker,
		smartSearcher: smartSearcher, transcribeWorker: transcribeWorker,
		summaryWorker: summaryWorker, ocrWorker: ocrWorker, tzBackfillWorker: tzBackfillWorker,
		uploadHold:        uploadHold,
		geotagUnsubscribe: geotagUnsubscribe,
	}
}
