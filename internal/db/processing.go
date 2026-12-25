package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// The background workers whose failed items can be listed and re-queued.
// The values are part of the /api/v1/processing wire contract.
const (
	WorkerTranscription = "transcription"
	WorkerOCR           = "ocr"
	WorkerSmartSearch   = "smartSearch"
	WorkerFaces         = "faces"
	WorkerSummaries     = "summaries"
	WorkerThumbnails    = "thumbnails"
	WorkerPreviewClips  = "previewClips"
	WorkerHashBackfill  = "hashBackfill"
	WorkerRehash        = "rehash"
	WorkerReprobe       = "reprobe"
	// WorkerAgentEvents is the drainer's FAILED event_queue rows. They belong
	// to no node, so a node filter matches none of them.
	WorkerAgentEvents = "agentEvents"
)

// ProcessingWorkers lists every worker in the order failures are paged.
func ProcessingWorkers() []string {
	return []string{
		WorkerTranscription, WorkerOCR, WorkerSmartSearch, WorkerFaces,
		WorkerSummaries, WorkerThumbnails, WorkerPreviewClips, WorkerHashBackfill,
		WorkerRehash, WorkerReprobe, WorkerAgentEvents,
	}
}

// FailedScope carries the live settings that decide which failed rows still
// matter: a row for another model, or outside the hash backfill's tiers, is
// not one the worker would take up again.
type FailedScope struct {
	TranscribeModel string
	ClipModel       string
	ClipVersion     string
	FaceModel       string
	SummaryModel    string
	// TranscribeExts and OCRExts are the workers' JSON extension arrays.
	TranscribeExts string
	OCRExts        string
	// HashAllTiers is hashbackfill.AllTiers of the full hash policy.
	HashAllTiers int64
	// HashDisabled is hashbackfill.Disabled of that policy: no worker
	// reads the rows, so none of them is listed or re-queued.
	HashDisabled bool
}

// FailedItem is one failed row. LastAttemptAt is 0 where the worker stores
// no time.
type FailedItem struct {
	NodeID        int64
	FilePath      string
	Error         string
	Attempts      int64
	LastAttemptAt int64
}

// CountFailed counts one worker's failed items, optionally for one node.
func CountFailed(ctx context.Context, q *sqlcgen.Queries, worker string, nodeID sql.NullInt64, s FailedScope) (int64, error) {
	switch worker {
	case WorkerTranscription:
		return q.CountFailedTranscript(ctx, sqlcgen.CountFailedTranscriptParams{NodeID: nodeID, Model: s.TranscribeModel, Exts: s.TranscribeExts})
	case WorkerOCR:
		return q.CountFailedOcr(ctx, sqlcgen.CountFailedOcrParams{NodeID: nodeID, Exts: s.OCRExts})
	case WorkerSmartSearch:
		return q.CountFailedClip(ctx, sqlcgen.CountFailedClipParams{NodeID: nodeID, Model: s.ClipModel, Version: s.ClipVersion})
	case WorkerFaces:
		return q.CountFailedFace(ctx, sqlcgen.CountFailedFaceParams{NodeID: nodeID, Model: s.FaceModel})
	case WorkerSummaries:
		return q.CountFailedSummary(ctx, sqlcgen.CountFailedSummaryParams{NodeID: nodeID, Model: s.SummaryModel})
	case WorkerThumbnails:
		return q.CountFailedThumbnail(ctx, nodeID)
	case WorkerPreviewClips:
		return q.CountFailedPreviewClip(ctx, nodeID)
	case WorkerHashBackfill:
		if s.HashDisabled {
			return 0, nil
		}
		return q.CountFailedHashBackfill(ctx, sqlcgen.CountFailedHashBackfillParams{NodeID: nodeID, AllTiers: s.HashAllTiers})
	case WorkerRehash:
		return q.CountFailedRehash(ctx, nodeID)
	case WorkerReprobe:
		return q.CountFailedReprobe(ctx, nodeID)
	case WorkerAgentEvents:
		if nodeID.Valid {
			return 0, nil
		}
		return q.CountFailedAgentEvents(ctx)
	}
	return 0, fmt.Errorf("unknown processing worker %q", worker)
}

// ListFailed pages one worker's failed items in node id order.
func ListFailed(ctx context.Context, q *sqlcgen.Queries, worker string, nodeID sql.NullInt64, s FailedScope, limit, offset int64) ([]FailedItem, error) {
	switch worker {
	case WorkerTranscription:
		rows, err := q.ListFailedTranscript(ctx, sqlcgen.ListFailedTranscriptParams{NodeID: nodeID, Model: s.TranscribeModel, Exts: s.TranscribeExts, Lim: limit, Off: offset})
		return failedItems(rows, err, func(r sqlcgen.ListFailedTranscriptRow) FailedItem { return FailedItem(r) })
	case WorkerOCR:
		rows, err := q.ListFailedOcr(ctx, sqlcgen.ListFailedOcrParams{NodeID: nodeID, Exts: s.OCRExts, Lim: limit, Off: offset})
		return failedItems(rows, err, func(r sqlcgen.ListFailedOcrRow) FailedItem { return FailedItem(r) })
	case WorkerSmartSearch:
		rows, err := q.ListFailedClip(ctx, sqlcgen.ListFailedClipParams{NodeID: nodeID, Model: s.ClipModel, Version: s.ClipVersion, Lim: limit, Off: offset})
		return failedItems(rows, err, func(r sqlcgen.ListFailedClipRow) FailedItem { return FailedItem(r) })
	case WorkerFaces:
		rows, err := q.ListFailedFace(ctx, sqlcgen.ListFailedFaceParams{NodeID: nodeID, Model: s.FaceModel, Lim: limit, Off: offset})
		return failedItems(rows, err, func(r sqlcgen.ListFailedFaceRow) FailedItem { return FailedItem(r) })
	case WorkerSummaries:
		rows, err := q.ListFailedSummary(ctx, sqlcgen.ListFailedSummaryParams{NodeID: nodeID, Model: s.SummaryModel, Lim: limit, Off: offset})
		return failedItems(rows, err, func(r sqlcgen.ListFailedSummaryRow) FailedItem { return FailedItem(r) })
	case WorkerThumbnails:
		rows, err := q.ListFailedThumbnail(ctx, sqlcgen.ListFailedThumbnailParams{NodeID: nodeID, Lim: limit, Off: offset})
		return failedItems(rows, err, func(r sqlcgen.ListFailedThumbnailRow) FailedItem { return FailedItem(r) })
	case WorkerPreviewClips:
		rows, err := q.ListFailedPreviewClip(ctx, sqlcgen.ListFailedPreviewClipParams{NodeID: nodeID, Lim: limit, Off: offset})
		return failedItems(rows, err, func(r sqlcgen.ListFailedPreviewClipRow) FailedItem { return FailedItem(r) })
	case WorkerHashBackfill:
		if s.HashDisabled {
			return nil, nil
		}
		rows, err := q.ListFailedHashBackfill(ctx, sqlcgen.ListFailedHashBackfillParams{NodeID: nodeID, AllTiers: s.HashAllTiers, Lim: limit, Off: offset})
		return failedItems(rows, err, func(r sqlcgen.ListFailedHashBackfillRow) FailedItem { return FailedItem(r) })
	case WorkerRehash:
		rows, err := q.ListFailedRehash(ctx, sqlcgen.ListFailedRehashParams{NodeID: nodeID, Lim: limit, Off: offset})
		return failedItems(rows, err, func(r sqlcgen.ListFailedRehashRow) FailedItem { return FailedItem(r) })
	case WorkerReprobe:
		rows, err := q.ListFailedReprobe(ctx, sqlcgen.ListFailedReprobeParams{NodeID: nodeID, Lim: limit, Off: offset})
		return failedItems(rows, err, func(r sqlcgen.ListFailedReprobeRow) FailedItem { return FailedItem(r) })
	}
	return nil, fmt.Errorf("unknown processing worker %q", worker)
}

func failedItems[T any](rows []T, err error, item func(T) FailedItem) ([]FailedItem, error) {
	if err != nil {
		return nil, err
	}
	out := make([]FailedItem, len(rows))
	for i, r := range rows {
		out[i] = item(r)
	}
	return out, nil
}

// RetryFailedTx re-queues one worker's failed items (all of them, or one
// node's) and returns how many. It only clears the attempt cap or backoff
// timestamp, so the row stays failed until the worker reaches it. q must be
// a writer transaction (DB.InTx); each worker is a single UPDATE so a mass
// failure does not hold the writer for a statement per row.
func RetryFailedTx(ctx context.Context, q *sqlcgen.Queries, worker string, nodeID sql.NullInt64, s FailedScope) (int64, error) {
	switch worker {
	case WorkerTranscription:
		return q.RetryTranscript(ctx, sqlcgen.RetryTranscriptParams{NodeID: nodeID, Model: s.TranscribeModel, Exts: s.TranscribeExts})
	case WorkerOCR:
		return q.RetryOcr(ctx, sqlcgen.RetryOcrParams{NodeID: nodeID, Exts: s.OCRExts})
	case WorkerSmartSearch:
		return q.RetryClip(ctx, sqlcgen.RetryClipParams{NodeID: nodeID, Model: s.ClipModel, Version: s.ClipVersion})
	case WorkerFaces:
		return q.RetryFace(ctx, sqlcgen.RetryFaceParams{NodeID: nodeID, Model: s.FaceModel})
	case WorkerSummaries:
		return q.RetrySummary(ctx, sqlcgen.RetrySummaryParams{NodeID: nodeID, Model: s.SummaryModel})
	case WorkerThumbnails:
		return q.RetryThumbnail(ctx, nodeID)
	case WorkerPreviewClips:
		return q.RetryPreviewClip(ctx, nodeID)
	case WorkerHashBackfill:
		if s.HashDisabled {
			return 0, nil
		}
		return q.RetryHashBackfill(ctx, sqlcgen.RetryHashBackfillParams{NodeID: nodeID, AllTiers: s.HashAllTiers})
	case WorkerRehash:
		return q.RetryRehash(ctx, nodeID)
	case WorkerReprobe:
		return q.RetryReprobe(ctx, nodeID)
	case WorkerAgentEvents:
		if nodeID.Valid {
			return 0, nil
		}
		return RequeueFailedAgentEventsTx(ctx, q, sql.NullInt64{})
	}
	return 0, fmt.Errorf("unknown processing worker %q", worker)
}

// DigestFingerprint returns a stable hex-encoded SHA-256 digest of the
// length-prefixed parts, so field boundaries cannot collide.
func DigestFingerprint(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		_, _ = fmt.Fprintf(h, "%d:%s\n", len(p), p)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// SyncWorkerFingerprint compares fingerprint against the last-seen usable
// fingerprint stored for worker. On the first run (no stored row), it stores
// fingerprint and re-queues nothing. On a mismatch, it resets that worker's
// FAILED items via RetryFailedTx and stores the new fingerprint atomically in
// one writer transaction, returning how many rows were re-queued.
func SyncWorkerFingerprint(ctx context.Context, database *DB, worker, fingerprint string, scope FailedScope) (int64, error) {
	if database == nil {
		return 0, nil
	}
	stored, err := database.Reader.GetWorkerFingerprint(ctx, worker)
	if err == nil && stored == fingerprint {
		return 0, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("read worker fingerprint %s: %w", worker, err)
	}

	var requeued int64
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		stored, err := q.GetWorkerFingerprint(ctx, worker)
		if errors.Is(err, sql.ErrNoRows) {
			return q.UpsertWorkerFingerprint(ctx, sqlcgen.UpsertWorkerFingerprintParams{
				Worker:      worker,
				Fingerprint: fingerprint,
			})
		}
		if err != nil {
			return fmt.Errorf("read worker fingerprint %s: %w", worker, err)
		}
		if stored == fingerprint {
			return nil
		}
		n, err := RetryFailedTx(ctx, q, worker, sql.NullInt64{}, scope)
		if err != nil {
			return fmt.Errorf("requeue failed %s: %w", worker, err)
		}
		requeued = n
		return q.UpsertWorkerFingerprint(ctx, sqlcgen.UpsertWorkerFingerprintParams{
			Worker:      worker,
			Fingerprint: fingerprint,
		})
	})
	return requeued, err
}

// SyncStillDecoder rescans the HEIC/HEIF files worker skipped as undecodable
// when its still-decoder fingerprint differs from the stored one, so a new
// decoder (or a newly installed tool) reaches them. Unlike
// SyncWorkerFingerprint, a worker with no stored fingerprint is requeued too:
// its skips may predate the fingerprint. It returns how many were requeued.
func SyncStillDecoder(ctx context.Context, database *DB, worker, fingerprint string) (int64, error) {
	if database == nil {
		return 0, nil
	}
	key := worker + ":stillDecoder"
	stored, err := database.Reader.GetWorkerFingerprint(ctx, key)
	if err == nil && stored == fingerprint {
		return 0, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("read still decoder fingerprint %s: %w", worker, err)
	}

	var requeued int64
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		switch worker {
		case WorkerFaces:
			requeued, err = q.RequeueSkippedHEICFaceScans(ctx)
		case WorkerSmartSearch:
			requeued, err = q.RequeueSkippedHEICClipScans(ctx)
		case WorkerOCR:
			requeued, err = q.RequeueSkippedHEICOcrScans(ctx)
		default:
			return fmt.Errorf("worker %s decodes no stills", worker)
		}
		if err != nil {
			return fmt.Errorf("requeue skipped HEIC %s: %w", worker, err)
		}
		return q.UpsertWorkerFingerprint(ctx, sqlcgen.UpsertWorkerFingerprintParams{
			Worker:      key,
			Fingerprint: fingerprint,
		})
	})
	return requeued, err
}
