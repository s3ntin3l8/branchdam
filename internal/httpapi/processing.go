package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/hashbackfill"
	"github.com/s3ntin3l8/branchdam/internal/ocr"
	"github.com/s3ntin3l8/branchdam/internal/rehash"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
	"github.com/s3ntin3l8/branchdam/internal/transcribe"
)

type ProcessingFailuresInput struct {
	Worker  string `query:"worker" enum:"transcription,ocr,smartSearch,faces,summaries,thumbnails,previewClips,hashBackfill,rehash,reprobe,agentEvents"`
	AssetID int64  `query:"assetId" minimum:"1"`
	Limit   int64  `query:"limit" default:"50" minimum:"1" maximum:"500"`
	Offset  int64  `query:"offset" default:"0" minimum:"0"`
}

type processingFailureOut struct {
	Worker  string `json:"worker"`
	AssetID int64  `json:"assetId"`
	Path    string `json:"path"`
	// Error is the stored error text, or the state name for workers that
	// store none.
	Error    string `json:"error"`
	Attempts int64  `json:"attempts"`
	// LastAttemptAt is unix seconds, null where no time is stored.
	LastAttemptAt *int64 `json:"lastAttemptAt"`
	// The fields below are set for agentEvents only, whose items have no
	// asset (assetId 0, path "").
	EventID   int64  `json:"eventId,omitempty"`
	AgentID   string `json:"agentId,omitempty"`
	EventType string `json:"eventType,omitempty"`
	// Superseded: a later event overtook this one, so a retry leaves it.
	Superseded bool `json:"superseded,omitempty"`
}

type ProcessingFailuresOutput struct {
	Body struct {
		Items []processingFailureOut `json:"items"`
		// Total counts the items matching the filters; Counts has every
		// worker's failed count regardless of them.
		Total  int64            `json:"total"`
		Counts map[string]int64 `json:"counts"`
	}
}

type HashFiguresOut struct {
	Done    int64 `json:"done"`
	Backlog int64 `json:"backlog"`
}

type ProcessingHashStatusOutput struct {
	Body struct {
		HashBackfill HashFiguresOut `json:"hashBackfill"`
		Rehash       HashFiguresOut `json:"rehash"`
	}
}

type ProcessingRetryInput struct {
	Body struct {
		Worker  string `json:"worker" enum:"transcription,ocr,smartSearch,faces,summaries,thumbnails,previewClips,hashBackfill,rehash,reprobe,agentEvents"`
		AssetID int64  `json:"assetId,omitempty" minimum:"1"`
		// EventID picks one agent event (worker agentEvents only).
		EventID int64 `json:"eventId,omitempty" minimum:"1"`
	}
}

type ProcessingRetryOutput struct {
	Body struct {
		Requeued int64 `json:"requeued"`
	}
}

// failedScope reads the live models and hash policy the workers run with.
func (s *Server) failedScope() db.FailedScope {
	scope := db.FailedScope{
		TranscribeExts: transcribe.CandidateExtensionsJSON(),
		OCRExts:        ocr.CandidateExtensionsJSON(),
		ClipVersion:    smartsearch.EmbedVersion,
	}
	policy := s.hashPolicy
	if c := s.cfg(); c != nil {
		scope.TranscribeModel = c.Transcribe.Model
		scope.ClipModel = c.SmartSearch.Model
		scope.FaceModel = c.Faces.Model
		scope.SummaryModel = c.LLM.Model
		if policy == "" {
			policy = c.Workers.FullHashPolicy
		}
	}
	scope.HashAllTiers = hashbackfill.AllTiers(policy)
	scope.HashDisabled = hashbackfill.Disabled(policy)
	return scope
}

func nullAssetID(id int64) sql.NullInt64 { return sql.NullInt64{Int64: id, Valid: id > 0} }

// handleProcessingFailures serves GET /api/v1/processing/failures: failed
// background-worker items, grouped by worker and then asset id. Admin only,
// since it lists file paths across the library.
func (s *Server) handleProcessingFailures(ctx context.Context, in *ProcessingFailuresInput) (*ProcessingFailuresOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	scope := s.failedScope()
	node := nullAssetID(in.AssetID)
	out := &ProcessingFailuresOutput{}
	err := s.db.ReadTx(ctx, func(q *sqlcgen.Queries) error {
		out.Body.Items = []processingFailureOut{}
		out.Body.Counts = map[string]int64{}
		out.Body.Total = 0
		offset := in.Offset
		for _, worker := range db.ProcessingWorkers() {
			all, err := db.CountFailed(ctx, q, worker, sql.NullInt64{}, scope)
			if err != nil {
				return err
			}
			out.Body.Counts[worker] = all
			if in.Worker != "" && in.Worker != worker {
				continue
			}
			matching := all
			if node.Valid {
				if matching, err = db.CountFailed(ctx, q, worker, node, scope); err != nil {
					return err
				}
			}
			out.Body.Total += matching
			room := in.Limit - int64(len(out.Body.Items))
			if offset >= matching {
				offset -= matching
				continue
			}
			if room == 0 {
				continue
			}
			if worker == db.WorkerAgentEvents {
				// matching is 0 under an asset filter, so none get here.
				rows, err := failedAgentEvents(ctx, q, room, offset)
				if err != nil {
					return err
				}
				offset = 0
				out.Body.Items = append(out.Body.Items, rows...)
				continue
			}
			items, err := db.ListFailed(ctx, q, worker, node, scope, room, offset)
			if err != nil {
				return err
			}
			offset = 0
			for _, item := range items {
				row := processingFailureOut{
					Worker: worker, AssetID: item.NodeID, Path: item.FilePath,
					Error: item.Error, Attempts: item.Attempts,
				}
				if item.LastAttemptAt > 0 {
					row.LastAttemptAt = &item.LastAttemptAt
				}
				out.Body.Items = append(out.Body.Items, row)
			}
		}
		return nil
	})
	if err != nil {
		s.log.Error("list processing failures", "err", err)
		return nil, huma.Error500InternalServerError("could not list processing failures")
	}
	return out, nil
}

func failedAgentEvents(ctx context.Context, q *sqlcgen.Queries, limit, offset int64) ([]processingFailureOut, error) {
	rows, err := q.ListFailedAgentEvents(ctx, sqlcgen.ListFailedAgentEventsParams{Lim: limit, Off: offset})
	if err != nil {
		return nil, err
	}
	out := make([]processingFailureOut, len(rows))
	for i, r := range rows {
		superseded, err := q.IsAgentEventSuperseded(ctx, r.ID)
		if err != nil {
			return nil, err
		}
		out[i] = processingFailureOut{
			Worker: db.WorkerAgentEvents, Error: r.ErrorLog.String,
			// retry_count counts the deferrals before the final attempt.
			Attempts: r.RetryCount + 1,
			EventID:  r.ID, AgentID: r.AgentID, EventType: r.EventType,
			Superseded: superseded != 0,
		}
		if r.ProcessedAt.Valid {
			out[i].LastAttemptAt = &r.ProcessedAt.Int64
		}
	}
	return out, nil
}

// handleProcessingRetry serves POST /api/v1/processing/retry: re-queues one
// worker's failed items and wakes the worker. Thumbnails, preview clips, hash
// backfill, rehash, reprobe and agent events have no wake-up and pick the rows
// up on their next interval.
func (s *Server) handleProcessingRetry(ctx context.Context, in *ProcessingRetryInput) (*ProcessingRetryOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	if s.audit == nil {
		return nil, huma.Error503ServiceUnavailable("processing retry requires an audit service")
	}
	worker, assetID, eventID := in.Body.Worker, in.Body.AssetID, in.Body.EventID
	// Either mismatch would otherwise be ignored and re-queue everything.
	if worker == db.WorkerAgentEvents && assetID != 0 {
		return nil, huma.Error422UnprocessableEntity("agent events have no assetId; use eventId")
	}
	if worker != db.WorkerAgentEvents && eventID != 0 {
		return nil, huma.Error422UnprocessableEntity("eventId applies to agentEvents only")
	}
	resourceID := worker
	entry, err := s.audit.PrepareActorAudit(ctx, principalFromCtx(ctx), audit.EventProcessingRetried, "processing", resourceID, nil)
	if err != nil {
		return nil, huma.Error500InternalServerError("could not prepare processing retry audit", err)
	}

	scope := s.failedScope()
	out := &ProcessingRetryOutput{}
	if err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		var requeued int64
		var err error
		if eventID != 0 {
			requeued, err = db.RequeueFailedAgentEventsTx(ctx, q, sql.NullInt64{Int64: eventID, Valid: true})
		} else {
			requeued, err = db.RetryFailedTx(ctx, q, worker, nullAssetID(assetID), scope)
		}
		if err != nil {
			return err
		}
		out.Body.Requeued = requeued
		details, err := json.Marshal(struct {
			Worker   string `json:"worker"`
			AssetID  int64  `json:"assetId,omitempty"`
			EventID  int64  `json:"eventId,omitempty"`
			Requeued int64  `json:"requeued"`
		}{worker, assetID, eventID, requeued})
		if err != nil {
			return err
		}
		entry.DetailsJson = string(details)
		return q.InsertActorAudit(ctx, entry)
	}); err != nil {
		s.log.Error("retry processing failures", "err", err)
		return nil, huma.Error500InternalServerError("could not retry failed items")
	}
	s.kickWorker(worker)
	s.hub.Broadcast()
	return out, nil
}

// kickWorker asks the worker for a pass soon, where it can be asked.
func (s *Server) kickWorker(worker string) {
	switch worker {
	case db.WorkerTranscription:
		if s.transcriber != nil {
			s.transcriber.Kick()
		}
	case db.WorkerOCR:
		if s.ocrWorker != nil {
			s.ocrWorker.Kick()
		}
	case db.WorkerSmartSearch:
		if s.clipWorker != nil {
			s.clipWorker.Kick()
		}
	case db.WorkerFaces:
		s.faces.Kick() // nil-safe
	case db.WorkerSummaries:
		if s.summaries != nil {
			s.summaries.Kick()
		}
	}
}

// handleProcessingHashStatus serves GET /api/v1/processing/hash-status: the
// done and backlog figures of the hash backfill and rehash workers, which
// have no status route of their own. Admin only, like the failures list.
func (s *Server) handleProcessingHashStatus(ctx context.Context, _ *struct{}) (*ProcessingHashStatusOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	scope := s.failedScope()
	now := clock.Now()
	out := &ProcessingHashStatusOutput{}
	err := s.db.ReadTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		if out.Body.HashBackfill.Done, err = q.CountServerHashed(ctx); err != nil {
			return err
		}
		if !scope.HashDisabled {
			if out.Body.HashBackfill.Backlog, err = q.CountHashBackfillBacklog(ctx, scope.HashAllTiers); err != nil {
				return err
			}
		}
		if out.Body.Rehash.Done, err = q.CountRehashDone(ctx); err != nil {
			return err
		}
		out.Body.Rehash.Backlog, err = q.CountRehashBacklog(ctx, sqlcgen.CountRehashBacklogParams{
			RetryBefore: sql.NullInt64{Int64: now.Add(-rehash.DefaultRetryAfter).Unix(), Valid: true},
			NowUnix:     sql.NullInt64{Int64: now.Unix(), Valid: true},
		})
		return err
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("hash status", err)
	}
	return out, nil
}
