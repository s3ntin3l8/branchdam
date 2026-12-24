package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	auditPkg "github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/hashbackfill"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/workers"
)

// --- /api/v1/scan ---

type StartScanInput struct {
	Body struct {
		StorageLocationID int64 `json:"storageLocationId"`
		// Differential, if true, uses the touch-only fast path (#60's
		// sweepUnchanged/touchBatcher, the same one the background
		// SweeperSupervisor already uses for other tiers) instead of a full
		// walk that re-hashes every file: a file whose (mtime, size) still
		// match its stored node is never opened or hashed, only touched. #226
		// permits this specifically against TIER3_MASTER_ARCHIVE locations --
		// SweeperSupervisor's own always-on background sweep deliberately
		// never schedules Tier 3 (cmd/branchdam's sweptFromConfig, unchanged
		// by #226), so this is the only way to get a differential pass there
		// short of a full re-hash. Omitted or false is a full, non-
		// differential scan -- today's only behavior, unaffected by this
		// field's addition. `omitempty` (matching PruneInput.Execute's own
		// pattern below) is what keeps this optional in Huma's generated
		// schema: Huma v2's own struct-to-schema walk (schema.go) marks every
		// field required by default and only flips a field to optional when
		// its json tag contains "omitempty" (or "omitzero", or an explicit
		// `required:"false"` tag) -- so an existing `{"storageLocationId": N}`
		// caller with no `differential` key still compiles/validates
		// unchanged. TestStartScanDifferentialOmittedDefaultsToFullScan
		// pins this.
		Differential bool `json:"differential,omitempty"`
	}
}

type StartScanOutput struct {
	Body struct {
		JobID int64 `json:"jobId"`
	}
}

func (s *Server) handleStartScan(ctx context.Context, in *StartScanInput) (*StartScanOutput, error) {
	row, err := s.db.Reader.GetStorageLocationByID(ctx, in.Body.StorageLocationID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("storage location not found")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("get storage location", err)
	}

	if row.Inbox != 0 {
		return nil, huma.Error422UnprocessableEntity("the inbox is never scanned")
	}

	location := storage.Location{
		ID: row.ID, Name: row.Name, RootPath: row.RootPath, Tier: row.Tier, ReadOnly: row.ReadOnly != 0,
	}

	if in.Body.Differential && location.Tier != "TIER3_MASTER_ARCHIVE" {
		// #226: differential is a Tier-3 capability specifically -- every
		// other tier already gets a differential pass for free via the
		// always-on SweeperSupervisor (opt-in per location via config's
		// `sweep: true`), so a manual differential trigger for those tiers
		// would just be a second, redundant path to the same behavior. Tier 3
		// is excluded from that supervisor by design (sweptFromConfig), which
		// is exactly the gap this field closes -- and it closes it only
		// there.
		return nil, huma.Error422UnprocessableEntity("differential scan is only permitted against a TIER3_MASTER_ARCHIVE location (tier " + location.Tier + ")")
	}

	fullHashPolicy := hashbackfill.DefaultPolicy
	disablePHash := false
	if cfg := s.cfg(); cfg != nil {
		fullHashPolicy = cfg.Workers.FullHashPolicy
		disablePHash = !cfg.Workers.PerceptualHash
	}

	deps := pipeline.ScanDeps{
		DB: s.db, Guard: s.guard, Prober: s.prober, Pool: s.pool, ProbePool: s.probePool,
		Dedup: s.dedup, ReadLimiter: s.readLimiter, Engine: s.engine,
		FullHashPolicy: fullHashPolicy, DisablePerceptualHash: disablePHash, Log: s.log,
		AutoInheritFn: func() bool {
			if cfg := s.cfg(); cfg != nil {
				return cfg.Metadata.AutoInherit
			}
			return true
		},
		CaptureZones: s.captureZones,
		CameraNames:  s.cameraNames,
		Tracker:      s.tracker, Shutdown: s.shutdown,
		Nudge: func() {
			if s.hub != nil {
				s.hub.Broadcast()
			}
		},
		StartedByUserID: resolveActorUserID(ctx, s.attribution, s.log),
	}

	var jobID int64
	if in.Body.Differential {
		jobID, err = pipeline.RunSweep(ctx, deps, location)
	} else {
		jobID, err = pipeline.RunScan(ctx, deps, location)
	}
	if errors.Is(err, pipeline.ErrScanAlreadyRunning) {
		return nil, huma.Error409Conflict("a scan is already running for this storage location")
	}
	if errors.Is(err, pipeline.ErrRepathInProgress) {
		return nil, huma.Error409Conflict(err.Error())
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("start scan", err)
	}

	if s.hub != nil {
		s.hub.Broadcast()
	}

	if s.audit != nil {
		details := map[string]any{
			"jobId":             jobID,
			"storageLocationId": in.Body.StorageLocationID,
			"differential":      in.Body.Differential,
		}
		if err := s.audit.WriteActorAudit(ctx, principalFromCtx(ctx), auditPkg.EventScanStarted, "scan_job", strconv.FormatInt(jobID, 10), details); err != nil {
			s.log.Warn("audit: scan.started write failed", "err", err)
		}
	}

	out := &StartScanOutput{}
	out.Body.JobID = jobID
	return out, nil
}

// --- /api/v1/progress ---

type ProgressInput struct {
	Limit int64 `query:"limit" default:"10" minimum:"1" maximum:"100"`
}

type scanJobDTO struct {
	ID             int64  `json:"id"`
	Kind           string `json:"kind"`
	State          string `json:"state"`
	FilesSeen      int64  `json:"filesSeen"`
	FilesHashed    int64  `json:"filesHashed"`
	FilesDuplicate int64  `json:"filesDuplicate"`
	FilesFailed    int64  `json:"filesFailed"`
	EdgesCreated   int64  `json:"edgesCreated"`
	LastError      string `json:"lastError,omitempty"`
	// StorageLocationID is the location the job scanned (the column is
	// nullable, so it is omitted for a row without one).
	StorageLocationID *int64 `json:"storageLocationId,omitempty"`
	// StartedAt / UpdatedAt / FinishedAt are unix seconds. FinishedAt is
	// absent while the job is still running.
	StartedAt  int64  `json:"startedAt"`
	UpdatedAt  int64  `json:"updatedAt"`
	FinishedAt *int64 `json:"finishedAt,omitempty"`
}

// scanJobToDTO is the one scan_jobs row -> DTO mapping, shared by
// /api/v1/progress and /api/v1/jobs.
func scanJobToDTO(r sqlcgen.ScanJob) scanJobDTO {
	dto := scanJobDTO{
		ID: r.ID, Kind: r.Kind, State: r.State,
		FilesSeen: r.FilesSeen, FilesHashed: r.FilesHashed, FilesFailed: r.FilesFailed,
		EdgesCreated: r.EdgesCreated, FilesDuplicate: r.FilesDuplicate,
		StartedAt: r.StartedAt,
		UpdatedAt: r.UpdatedAt,
	}
	if r.LastError.Valid {
		dto.LastError = r.LastError.String
	}
	if r.StorageLocationID.Valid {
		v := r.StorageLocationID.Int64
		dto.StorageLocationID = &v
	}
	if r.FinishedAt.Valid {
		v := r.FinishedAt.Int64
		dto.FinishedAt = &v
	}
	return dto
}

type ProgressOutput struct {
	Body struct {
		Jobs []scanJobDTO `json:"jobs"`
		// Queues is the ingest pool depth per stage at response time -- see
		// ingestQueuesDTO. Omitted when no ingest pool is wired.
		Queues *ingestQueuesDTO `json:"queues,omitempty"`
	}
}

// queueStageDepthDTO is one ingest stage's worker-pool depth: how many jobs
// are buffered in its queue, how many are running or queued, the queue's
// capacity, and how many workers it has. "inFlight" is submitted-and-not-
// finished, so it includes jobs still waiting in the queue.
type queueStageDepthDTO struct {
	Queued   int `json:"queued"`
	InFlight int `json:"inFlight"`
	Capacity int `json:"capacity"`
	Workers  int `json:"workers"`
}

// ingestQueuesDTO reports both ingest stages side by side: the hash pool
// (file I/O) and the probe pool (exiftool/ffprobe/perceptual hashes) a
// hashed file is handed to over the bounded handoff queue. It is the one
// per-stage wire shape: /api/v1/progress and /api/v1/jobs return it as
// "queues", and storage-health embeds it, so a per-stage metric is added
// once and cannot drift between the two endpoints.
type ingestQueuesDTO struct {
	Hash  queueStageDepthDTO `json:"hash"`
	Probe queueStageDepthDTO `json:"probe"`
}

func queueDepthOf(p *workers.Pool[string]) queueStageDepthDTO {
	if p == nil {
		return queueStageDepthDTO{}
	}
	return queueStageDepthDTO{
		Queued:   p.QueueDepth(),
		InFlight: p.InFlight(),
		Capacity: p.QueueCapacity(),
		Workers:  p.WorkerCount(),
	}
}

func queueDepths(hash, probe *workers.Pool[string]) ingestQueuesDTO {
	return ingestQueuesDTO{Hash: queueDepthOf(hash), Probe: queueDepthOf(probe)}
}

// ingestQueues snapshots both ingest pools. Nil only when this server has no
// ingest pool at all (tests that never scan); the probe stage then reports
// zeros, matching a scan that runs probes inline because ProbePool is nil.
func (s *Server) ingestQueues() *ingestQueuesDTO {
	if s.pool == nil {
		return nil
	}
	q := queueDepths(s.pool, s.probePool)
	return &q
}

func (s *Server) handleProgress(ctx context.Context, in *ProgressInput) (*ProgressOutput, error) {
	rows, err := s.db.Reader.ListRecentScanJobs(ctx, in.Limit)
	if err != nil {
		return nil, huma.Error500InternalServerError("list scan jobs", err)
	}
	out := &ProgressOutput{}
	out.Body.Jobs = make([]scanJobDTO, len(rows))
	for i, r := range rows {
		out.Body.Jobs[i] = scanJobToDTO(r)
	}
	out.Body.Queues = s.ingestQueues()
	return out, nil
}

// --- /api/v1/jobs ---

type ListJobsInput struct {
	Limit  int64  `query:"limit" default:"50" minimum:"1" maximum:"500"`
	Offset int64  `query:"offset" default:"0" minimum:"0"`
	Kind   string `query:"kind"`
	State  string `query:"state"`
}

type ListJobsOutput struct {
	Body struct {
		Jobs  []scanJobDTO `json:"jobs"`
		Total int64        `json:"total"`
		// Queues mirrors /api/v1/progress's per-stage ingest queue depth.
		Queues *ingestQueuesDTO `json:"queues,omitempty"`
	}
}

func (s *Server) handleListJobs(ctx context.Context, in *ListJobsInput) (*ListJobsOutput, error) {
	var kind sql.NullString
	if in.Kind != "" {
		kind = sql.NullString{String: in.Kind, Valid: true}
	}
	var state sql.NullString
	if in.State != "" {
		state = sql.NullString{String: in.State, Valid: true}
	}

	rows, err := s.db.Reader.ListScanJobsFiltered(ctx, sqlcgen.ListScanJobsFilteredParams{
		Limit:  in.Limit,
		Offset: in.Offset,
		Kind:   kind,
		State:  state,
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("list scan jobs", err)
	}

	total, err := s.db.Reader.CountScanJobsFiltered(ctx, sqlcgen.CountScanJobsFilteredParams{
		Kind:  kind,
		State: state,
	})
	if err != nil {
		total = int64(len(rows))
	}

	out := &ListJobsOutput{}
	out.Body.Jobs = make([]scanJobDTO, len(rows))
	for i, r := range rows {
		out.Body.Jobs[i] = scanJobToDTO(r)
	}
	out.Body.Total = total
	out.Body.Queues = s.ingestQueues()
	return out, nil
}

// --- /api/v1/jobs/{id}/cancel ---

type CancelJobInput struct {
	ID int64 `path:"id" doc:"Scan job ID"`
}

type CancelJobOutput struct {
	Body struct {
		OK bool `json:"ok"`
	}
}

func (s *Server) handleCancelJob(ctx context.Context, in *CancelJobInput) (*CancelJobOutput, error) {
	job, err := s.db.Reader.GetScanJob(ctx, in.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("scan job not found")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("get scan job", err)
	}
	if job.State != "RUNNING" {
		return nil, huma.Error409Conflict(fmt.Sprintf("cannot cancel scan job in state %s", job.State))
	}

	if s.tracker == nil || !s.tracker.Cancel(in.ID) {
		return nil, huma.Error409Conflict("scan job is not currently cancellable")
	}

	if s.hub != nil {
		s.hub.Broadcast()
	}

	if s.audit != nil {
		if err := s.audit.WriteActorAudit(ctx, principalFromCtx(ctx), auditPkg.EventScanCancelled, "scan_job", strconv.FormatInt(in.ID, 10), map[string]any{"jobId": in.ID}); err != nil {
			return nil, huma.Error500InternalServerError("write actor audit", err)
		}
	}

	out := &CancelJobOutput{}
	out.Body.OK = true
	return out, nil
}
