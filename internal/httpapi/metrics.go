package httpapi

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/faces"
	"github.com/s3ntin3l8/branchdam/internal/geo"
	"github.com/s3ntin3l8/branchdam/internal/geotag"
	"github.com/s3ntin3l8/branchdam/internal/llm"
	"github.com/s3ntin3l8/branchdam/internal/ocr"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/quality"
	"github.com/s3ntin3l8/branchdam/internal/rehash"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
	"github.com/s3ntin3l8/branchdam/internal/summarize"
	"github.com/s3ntin3l8/branchdam/internal/transcribe"
	"github.com/s3ntin3l8/branchdam/internal/tzbackfill"
)

const (
	metricsPath = "/api/v1/metrics"
	// metricsTimeout bounds one scrape's queries. Context deadlines run on
	// real time, so a frozen demo clock is no issue.
	metricsTimeout     = 5 * time.Second
	metricsContentType = "text/plain; version=0.0.4; charset=utf-8"
)

// Worker labels of the workers the Processing page has no figures for. The
// others use the db.Worker* names.
const (
	metricsWorkerGeotag        = "geotag"
	metricsWorkerCaptureOffset = "captureOffset"
	metricsWorkerCaptureClock  = "captureClock"
	metricsWorkerCameraNames   = "cameraNames"
	metricsWorkerTZBackfill    = "tzBackfill"
)

var (
	agentEventStatuses = []string{"PENDING", "PROCESSED", "FAILED"}
	immichSyncStatuses = []string{"NOT_QUEUED", "PENDING_CLOUD_PUSH", "PUSHING", "PUSHED", "PUSH_FAILED"}
)

type MetricsOutput struct {
	ContentType string `header:"Content-Type"`
	Body        []byte
}

type workerFigures struct {
	worker          string
	backlog, failed int64
}

type metricsSnapshot struct {
	workers     []workerFigures
	agentEvents map[string]int64
	immichSync  map[string]int64
}

// handleMetrics serves GET /api/v1/metrics in the Prometheus text exposition
// format. Admin only; GET passes RequireAdmin, so it is checked here.
func (s *Server) handleMetrics(ctx context.Context, _ *struct{}) (*MetricsOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, metricsTimeout)
	defer cancel()

	var snap metricsSnapshot
	err := s.db.ReadTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		snap, err = s.readMetrics(ctx, q)
		return err
	})
	if err != nil {
		s.log.Error("read metrics", "err", err)
		return nil, huma.Error503ServiceUnavailable("could not read metrics")
	}
	return &MetricsOutput{ContentType: metricsContentType, Body: snap.render(s.version)}, nil
}

func (s *Server) readMetrics(ctx context.Context, q *sqlcgen.Queries) (metricsSnapshot, error) {
	snap := metricsSnapshot{agentEvents: map[string]int64{}, immichSync: map[string]int64{}}
	scope := s.failedScope()
	backlogs, err := s.processingBacklogs(ctx, q, scope)
	if err != nil {
		return snap, err
	}
	for _, w := range backlogs {
		if w.failed, err = db.CountFailed(ctx, q, w.worker, sql.NullInt64{}, scope); err != nil {
			return snap, fmt.Errorf("count failed %s: %w", w.worker, err)
		}
		snap.workers = append(snap.workers, w)
	}
	others, err := s.otherWorkerFigures(ctx, q)
	if err != nil {
		return snap, err
	}
	snap.workers = append(snap.workers, others...)

	events, err := q.CountAgentEventsByStatus(ctx)
	if err != nil {
		return snap, fmt.Errorf("count agent events: %w", err)
	}
	for _, r := range events {
		snap.agentEvents[r.Status] = r.Total
	}
	syncs, err := q.CountImmichSyncByStatus(ctx)
	if err != nil {
		return snap, fmt.Errorf("count immich sync: %w", err)
	}
	for _, r := range syncs {
		snap.immichSync[r.SyncStatus] = r.Total
	}
	return snap, nil
}

// processingBacklogs returns the backlog of each worker with Processing
// figures. A worker that does not run (disabled, or with no engine URL or
// model) reports 0: an alert on its backlog would never clear.
func (s *Server) processingBacklogs(ctx context.Context, q *sqlcgen.Queries, scope db.FailedScope) ([]workerFigures, error) {
	var (
		transcription, ocrLeft, clip, face, summary, thumbs, hash int64
		err                                                       error
	)
	c := s.cfg()
	if c != nil {
		cfg := transcribe.Config{
			Enabled: c.Transcribe.Enabled, URL: c.Transcribe.URL,
			Model: c.Transcribe.Model, Language: c.Transcribe.Language, Languages: c.Transcribe.Languages,
			MaxDurationMin: c.Transcribe.MaxDurationMin,
			WordTimestamps: c.Transcribe.WordTimestamps, SpeechFilter: c.Transcribe.SpeechFilter,
		}
		if cfg.Usable() {
			if transcription, err = q.CountTranscribeScanBacklog(ctx, sqlcgen.CountTranscribeScanBacklogParams{
				Model: cfg.Model, Exts: transcribe.CandidateExtensionsJSON(),
				MaxAttempts: transcribe.MaxAttempts, MaxDuration: int64(cfg.MaxDurationMinutes()),
				Words: boolInt64(cfg.WordTimestamps), FilterVersion: transcribe.FilterVersion,
				AllowedLangs: cfg.AllowedLanguagesJSON(),
			}); err != nil {
				return nil, fmt.Errorf("transcription backlog: %w", err)
			}
		}
	}
	if c != nil {
		cfg := ocr.Config{
			Enabled: c.OCR.Enabled, URL: c.OCR.URL,
			MinConfidencePercent: c.OCR.MinConfidencePercent, MaxFramesPerClip: c.OCR.MaxFramesPerClip,
		}
		if !cfg.Usable() {
			ocrLeft = 0
		} else if ocrLeft, err = q.CountOcrScanBacklog(ctx, sqlcgen.CountOcrScanBacklogParams{
			Exts: ocr.CandidateExtensionsJSON(), MaxAttempts: ocr.MaxAttempts,
			MaxFrames: int64(cfg.MaxFrames()), MinConfidence: cfg.MinConfidence(),
		}); err != nil {
			return nil, fmt.Errorf("ocr backlog: %w", err)
		}
	}
	if s.smartSearch != nil {
		if cfg := s.smartSearch.Config(); cfg.Usable() {
			if clip, err = q.CountClipScanBacklog(ctx, sqlcgen.CountClipScanBacklogParams{
				Model: cfg.Model, Version: smartsearch.EmbedVersion, Sampling: cfg.Sampling(), QualityVersion: quality.Version,
			}); err != nil {
				return nil, fmt.Errorf("smart search backlog: %w", err)
			}
		}
	}
	if c != nil && c.Faces.Enabled && strings.TrimSpace(c.Faces.MLURL) != "" {
		if face, err = q.CountFaceScanBacklog(ctx, sqlcgen.CountFaceScanBacklogParams{
			Model: c.Faces.Model, Sampling: faces.Sampling(c.Faces.FrameIntervalSec, c.Faces.MaxFramesPerClip),
		}); err != nil {
			return nil, fmt.Errorf("faces backlog: %w", err)
		}
	}
	if cfg := llm.FromConfig(c); cfg.SummariesUsable() {
		if summary, err = q.CountSummaryBacklog(ctx, sqlcgen.CountSummaryBacklogParams{
			Model: cfg.Model, MaxAttempts: summarize.MaxAttempts,
		}); err != nil {
			return nil, fmt.Errorf("summaries backlog: %w", err)
		}
	}
	if s.thumbWorkerEnabled() {
		if thumbs, err = q.CountThumbnailBacklog(ctx); err != nil {
			return nil, fmt.Errorf("thumbnail backlog: %w", err)
		}
	}
	if !scope.HashDisabled {
		if hash, err = q.CountHashBackfillBacklog(ctx, scope.HashAllTiers); err != nil {
			return nil, fmt.Errorf("hash backfill backlog: %w", err)
		}
	}
	now := clock.Now()
	rehashLeft, err := q.CountRehashBacklog(ctx, sqlcgen.CountRehashBacklogParams{
		RetryBefore: sql.NullInt64{Int64: now.Add(-rehash.DefaultRetryAfter).Unix(), Valid: true},
		NowUnix:     sql.NullInt64{Int64: now.Unix(), Valid: true},
	})
	if err != nil {
		return nil, fmt.Errorf("rehash backlog: %w", err)
	}
	return []workerFigures{
		{worker: db.WorkerTranscription, backlog: transcription},
		{worker: db.WorkerOCR, backlog: ocrLeft},
		{worker: db.WorkerSmartSearch, backlog: clip},
		{worker: db.WorkerFaces, backlog: face},
		{worker: db.WorkerSummaries, backlog: summary},
		{worker: db.WorkerThumbnails, backlog: thumbs},
		{worker: db.WorkerHashBackfill, backlog: hash},
		{worker: db.WorkerRehash, backlog: rehashLeft},
	}, nil
}

// thumbWorkerEnabled reports whether the thumbnail worker runs.
// thumbnails.enabled applies on restart, so the boot value wins over an
// override still waiting for one.
func (s *Server) thumbWorkerEnabled() bool {
	if s.thumbWorkerRunning != nil {
		return *s.thumbWorkerRunning
	}
	c := s.cfg()
	return c != nil && c.Thumbnails.Enabled
}

// otherWorkerFigures covers the workers without Processing figures. The
// capture offset, capture clock and camera name workers record no failed
// state (they retry their queue), so their failed count is always 0.
func (s *Server) otherWorkerFigures(ctx context.Context, q *sqlcgen.Queries) ([]workerFigures, error) {
	locatable := geotag.LocatableExtensionsJSON() // before geotag is shadowed
	geotag := workerFigures{worker: metricsWorkerGeotag}
	offset := workerFigures{worker: metricsWorkerCaptureOffset}
	clockWork := workerFigures{worker: metricsWorkerCaptureClock}
	names := workerFigures{worker: metricsWorkerCameraNames}
	tzJob := workerFigures{worker: metricsWorkerTZBackfill}
	var err error
	if c := s.cfg(); c != nil && c.Metadata.AutoLocation {
		places, err := q.CountGeotagCandidates(ctx, sqlcgen.CountGeotagCandidatesParams{
			Version: geo.Version, Exts: locatable,
		})
		if err != nil {
			return nil, fmt.Errorf("geotag backlog: %w", err)
		}
		telemetry, err := q.CountDJITrackCandidates(ctx, sqlcgen.CountDJITrackCandidatesParams{
			IncludeUnpaired: int64(1), ProbeVersion: probe.Version,
		})
		if err != nil {
			return nil, fmt.Errorf("geotag telemetry backlog: %w", err)
		}
		geotag.backlog = places + telemetry
	}
	if geotag.failed, err = q.CountDJITrackSkipped(ctx); err != nil {
		return nil, fmt.Errorf("geotag failed: %w", err)
	}
	if offset.backlog, err = q.CountPendingCaptureOffsets(ctx); err != nil {
		return nil, fmt.Errorf("capture offset backlog: %w", err)
	}
	if clockWork.backlog, err = q.CountPendingCaptureClockWork(ctx); err != nil {
		return nil, fmt.Errorf("capture clock backlog: %w", err)
	}
	if names.backlog, err = q.CountPendingCameraNameReapply(ctx); err != nil {
		return nil, fmt.Errorf("camera names backlog: %w", err)
	}
	if tzJob.backlog, err = q.CountCaptureTZBackfillPending(ctx); err != nil {
		return nil, fmt.Errorf("timezone backfill backlog: %w", err)
	}
	if tzJob.failed, err = q.CountLatestScanJobFailed(ctx, tzbackfill.JobKind); err != nil {
		return nil, fmt.Errorf("timezone backfill failed: %w", err)
	}
	return []workerFigures{geotag, offset, clockWork, names, tzJob}, nil
}

var metricsLabelEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

// render writes the snapshot in the text exposition format, version 0.0.4.
func (m metricsSnapshot) render(version string) []byte {
	var b strings.Builder
	family := func(name, help string) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s gauge\n", name, help, name)
	}
	sample := func(name, label, value string, n int64) {
		fmt.Fprintf(&b, "%s{%s=\"%s\"} %d\n", name, label, metricsLabelEscaper.Replace(value), n)
	}

	family("branchdam_worker_backlog", "Items waiting for a background worker.")
	for _, w := range m.workers {
		sample("branchdam_worker_backlog", "worker", w.worker, w.backlog)
	}
	family("branchdam_worker_failed", "Failed items of a background worker; 0 for workers that record no failures.")
	for _, w := range m.workers {
		sample("branchdam_worker_failed", "worker", w.worker, w.failed)
	}
	family("branchdam_agent_events", "Rows of the agent event queue by status.")
	for _, st := range agentEventStatuses {
		sample("branchdam_agent_events", "status", st, m.agentEvents[st])
	}
	family("branchdam_immich_sync", "Immich sync rows by status.")
	for _, st := range immichSyncStatuses {
		sample("branchdam_immich_sync", "status", st, m.immichSync[st])
	}
	family("branchdam_build_info", "Server version; the value is always 1.")
	sample("branchdam_build_info", "version", version, 1)
	return []byte(b.String())
}
