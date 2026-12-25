package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/ocr"
	"github.com/s3ntin3l8/branchdam/internal/quality"
	"github.com/s3ntin3l8/branchdam/internal/rehash"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
	"github.com/s3ntin3l8/branchdam/internal/transcribe"
)

const procFarFuture = int64(4_000_000_000)

type countingKicker struct{ n int }

func (k *countingKicker) Kick() { k.n++ }

type procFixture struct {
	t    *testing.T
	srv  *Server
	loc  int64
	root string
	seq  int
}

func newProcFixture(t *testing.T, extra func(*Deps)) *procFixture {
	t.Helper()
	srv := newAuditWiredServer(t, true, true, func(d *Deps) {
		cfg := &config.Config{Authz: config.Authz{Groups: []string{"dam-admins"}}}
		cfg.Transcribe.Model = "whisper"
		cfg.SmartSearch.Model = "clip"
		cfg.Faces.Model = "face"
		cfg.LLM.Model = "llm"
		d.Settings, d.Config = nil, cfg
		if extra != nil {
			extra(d)
		}
	})
	f := &procFixture{t: t, srv: srv, root: t.TempDir()}
	f.tx(func(ctx context.Context, q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "archive", RootPath: f.root, Tier: "TIER3_MASTER_ARCHIVE",
		})
		f.loc = loc.ID
		return err
	})
	return f
}

func (f *procFixture) tx(fn func(context.Context, *sqlcgen.Queries) error) {
	f.t.Helper()
	ctx := context.Background()
	if err := f.srv.db.InTx(ctx, func(q *sqlcgen.Queries) error { return fn(ctx, q) }); err != nil {
		f.t.Fatal(err)
	}
}

func (f *procFixture) node(fullHash *string) sqlcgen.MediaNode {
	f.t.Helper()
	f.seq++
	name := fmt.Sprintf("clip-%d.mp4", f.seq)
	var node sqlcgen.MediaNode
	f.tx(func(ctx context.Context, q *sqlcgen.Queries) error {
		var err error
		node, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          fmt.Sprintf("0198abcd-0000-7000-8000-%012d", f.seq),
			StorageLocationID: f.loc, FilePath: f.root + "/" + name, FileName: name, FileExt: "mp4",
			SizeBytes: 100, MtimeUnix: 200, FullHash: fullHash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		return err
	})
	return node
}

func procStamp(n sqlcgen.MediaNode) string { return fmt.Sprintf("%d:%d", n.MtimeUnix, n.SizeBytes) }

// seed gives a node one capped row of the worker in the given state.
func (f *procFixture) seed(worker, state string) sqlcgen.MediaNode {
	f.t.Helper()
	var hash *string
	if worker == db.WorkerRehash {
		h := fmt.Sprintf("%064d", f.seq+1)
		hash = &h
	}
	n := f.node(hash)
	f.tx(func(ctx context.Context, q *sqlcgen.Queries) error {
		switch worker {
		case db.WorkerTranscription:
			return q.UpsertTranscript(ctx, sqlcgen.UpsertTranscriptParams{
				NodeID: n.ID, Model: "whisper", Stamp: procStamp(n), State: state, Error: "boom", Attempts: 3,
			})
		case db.WorkerOCR:
			return q.UpsertOcrScan(ctx, sqlcgen.UpsertOcrScanParams{
				NodeID: n.ID, Stamp: procStamp(n), State: state, Error: "boom", Attempts: 3,
			})
		case db.WorkerSmartSearch:
			// A current quality row, so only the CLIP state decides the claim.
			if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
				NodeID: n.ID, Source: "internal", Key: "quality:version", Value: quality.Version,
			}); err != nil {
				return err
			}
			return q.UpsertClipScanState(ctx, sqlcgen.UpsertClipScanStateParams{
				NodeID: n.ID, State: state, Reason: "boom", Attempts: 3, Model: "clip", Stamp: procStamp(n), Version: "1",
			})
		case db.WorkerFaces:
			return q.UpsertFaceScanState(ctx, sqlcgen.UpsertFaceScanStateParams{
				NodeID: n.ID, State: state, Reason: "boom", Attempts: 3, Model: "face", Stamp: procStamp(n),
			})
		case db.WorkerSummaries:
			if err := q.UpsertTranscript(ctx, sqlcgen.UpsertTranscriptParams{
				NodeID: n.ID, Model: "whisper", Stamp: procStamp(n), State: "DONE",
			}); err != nil {
				return err
			}
			if err := q.InsertTranscriptSegment(ctx, sqlcgen.InsertTranscriptSegmentParams{
				NodeID: n.ID, EndMs: 1000, Text: "hello",
			}); err != nil {
				return err
			}
			tr, err := q.GetTranscriptStamp(ctx, n.ID)
			if err != nil {
				return err
			}
			_, err = q.UpsertTranscriptSummary(ctx, sqlcgen.UpsertTranscriptSummaryParams{
				NodeID: n.ID, Chapters: "[]", Model: "llm", Stamp: tr.Stamp, State: state, Error: "boom", Attempts: 3,
			})
			return err
		case db.WorkerThumbnails:
			return q.SetThumbState(ctx, sqlcgen.SetThumbStateParams{
				ID: n.ID, ThumbState: state, ThumbAttempts: 5, ThumbCapability: "current",
			})
		case db.WorkerPreviewClips:
			_, err := q.SetPreviewClipState(ctx, sqlcgen.SetPreviewClipStateParams{
				ID: n.ID, FromState: "NONE", State: state, Attempts: 5, Version: "current",
			})
			return err
		case db.WorkerHashBackfill:
			return q.RecordHashBackfillAttempt(ctx, sqlcgen.RecordHashBackfillAttemptParams{
				NodeID: n.ID, State: state, SizeBytes: n.SizeBytes, MtimeUnix: n.MtimeUnix, RetryAt: procFarFuture,
			})
		case db.WorkerRehash:
			if err := db.RecordFullHashSource(ctx, q, n.ID, hash, db.HashSourceAgent); err != nil {
				return err
			}
			if state == "ERROR" {
				_, err := q.RecordRehashError(ctx, sqlcgen.RecordRehashErrorParams{NodeID: n.ID, FullHash: *hash})
				return err
			}
			_, err := q.RecordRehashMismatch(ctx, sqlcgen.RecordRehashMismatchParams{
				NodeID: n.ID, FullHash: *hash, RehashComputed: sql.NullString{String: strings.Repeat("f", 64), Valid: true},
				RehashRetryAt: sql.NullInt64{Int64: procFarFuture, Valid: true},
			})
			return err
		case db.WorkerReprobe:
			return q.UpsertReprobeAttempt(ctx, sqlcgen.UpsertReprobeAttemptParams{
				NodeID: n.ID, SizeBytes: n.SizeBytes, MtimeUnix: n.MtimeUnix, Fingerprint: "fp",
				Attempts: 3, RetryAt: procFarFuture, LastError: "boom",
			})
		}
		return fmt.Errorf("unknown worker %q", worker)
	})
	return n
}

// claimed reports whether the worker's own claim query returns the node.
func (f *procFixture) claimed(worker string, id int64) bool {
	f.t.Helper()
	ctx := context.Background()
	q := f.srv.db.Reader
	now := time.Now().Unix()
	var ids []int64
	var err error
	switch worker {
	case db.WorkerTranscription:
		rows, e := q.ListTranscribeScanCandidates(ctx, sqlcgen.ListTranscribeScanCandidatesParams{
			Model: "whisper", Exts: transcribe.CandidateExtensionsJSON(), MaxAttempts: transcribe.MaxAttempts, Lim: 100,
			AllowedLangs: "[]",
		})
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		err = e
	case db.WorkerOCR:
		rows, e := q.ListOcrScanCandidates(ctx, sqlcgen.ListOcrScanCandidatesParams{
			Exts: ocr.CandidateExtensionsJSON(), MaxAttempts: ocr.MaxAttempts, Lim: 100,
		})
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		err = e
	case db.WorkerSmartSearch:
		rows, e := q.ListClipScanCandidates(ctx, sqlcgen.ListClipScanCandidatesParams{
			Model: "clip", Version: "1", QualityVersion: quality.Version, Lim: 100,
		})
		for _, r := range rows {
			// clip_current != 0 would recompute quality only.
			if r.ClipCurrent == 0 {
				ids = append(ids, r.ID)
			}
		}
		err = e
	case db.WorkerFaces:
		rows, e := q.ListFaceScanCandidates(ctx, sqlcgen.ListFaceScanCandidatesParams{Model: "face", Lim: 100})
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		err = e
	case db.WorkerSummaries:
		rows, e := q.ListSummaryCandidates(ctx, sqlcgen.ListSummaryCandidatesParams{Model: "llm", MaxAttempts: 3, Lim: 100})
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		err = e
	case db.WorkerThumbnails:
		rows, e := q.ListPendingThumbnails(ctx, sqlcgen.ListPendingThumbnailsParams{ThumbAttempts: 5, NowUnix: now, BatchSize: 100})
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		err = e
	case db.WorkerPreviewClips:
		rows, e := q.ListPendingPreviewClips(ctx, sqlcgen.ListPendingPreviewClipsParams{MaxAttempts: thumbs.DefaultMaxAttempts, NowUnix: now, BatchSize: 100})
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		err = e
	case db.WorkerHashBackfill:
		rows, e := q.ListHashBackfillCandidates(ctx, sqlcgen.ListHashBackfillCandidatesParams{NowUnix: now, BatchLimit: 100})
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		err = e
	case db.WorkerRehash:
		rows, e := q.ListRehashCandidates(ctx, sqlcgen.ListRehashCandidatesParams{RetryBefore: sql.NullInt64{Int64: now - 3600, Valid: true}, NowUnix: sql.NullInt64{Int64: now, Valid: true}, BatchLimit: 100})
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		err = e
	case db.WorkerReprobe:
		rows, e := q.ListReprobeCandidates(ctx, sqlcgen.ListReprobeCandidatesParams{Fingerprint: "fp", BatchLimit: 100})
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		err = e
	}
	if err != nil {
		f.t.Fatalf("%s claim query: %v", worker, err)
	}
	return slices.Contains(ids, id)
}

type procList struct {
	Items []struct {
		Worker        string `json:"worker"`
		AssetID       int64  `json:"assetId"`
		Path          string `json:"path"`
		Error         string `json:"error"`
		Attempts      int64  `json:"attempts"`
		LastAttemptAt *int64 `json:"lastAttemptAt"`
		EventID       int64  `json:"eventId"`
		AgentID       string `json:"agentId"`
		EventType     string `json:"eventType"`
		Superseded    bool   `json:"superseded"`
	} `json:"items"`
	Total  int64            `json:"total"`
	Counts map[string]int64 `json:"counts"`
}

func (f *procFixture) list(query string) procList {
	f.t.Helper()
	rr := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(rr, adminReq(http.MethodGet, "/api/v1/processing/failures"+query, nil))
	if rr.Code != http.StatusOK {
		f.t.Fatalf("list %q: status = %d, body=%s", query, rr.Code, rr.Body)
	}
	var out procList
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		f.t.Fatal(err)
	}
	return out
}

func (f *procFixture) retry(body string) int64 {
	f.t.Helper()
	rr := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(rr, adminReq(http.MethodPost, "/api/v1/processing/retry", []byte(body)))
	if rr.Code != http.StatusOK {
		f.t.Fatalf("retry %s: status = %d, body=%s", body, rr.Code, rr.Body)
	}
	var out struct{ Requeued int64 }
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		f.t.Fatal(err)
	}
	return out.Requeued
}

func (f *procFixture) retryAudits() int {
	f.t.Helper()
	rows, err := f.srv.db.Reader.ListActorAudit(context.Background(), sqlcgen.ListActorAuditParams{Limit: 200})
	if err != nil {
		f.t.Fatal(err)
	}
	n := 0
	for _, r := range rows {
		if r.Event == audit.EventProcessingRetried {
			n++
		}
	}
	return n
}

func TestProcessingRetryEveryWorker(t *testing.T) {
	t.Parallel()
	cases := []struct{ worker, state, wantError string }{
		{db.WorkerTranscription, "FAILED", "boom"},
		{db.WorkerOCR, "FAILED", "boom"},
		{db.WorkerSmartSearch, "FAILED", "boom"},
		{db.WorkerFaces, "FAILED", "boom"},
		{db.WorkerSummaries, "FAILED", "boom"},
		{db.WorkerThumbnails, "FAILED", "FAILED"},
		{db.WorkerPreviewClips, "FAILED", "failed after 5 attempts"},
		{db.WorkerHashBackfill, "ERROR", "ERROR"},
		{db.WorkerHashBackfill, "CHANGED", "CHANGED"},
		{db.WorkerRehash, "ERROR", "ERROR"},
		{db.WorkerRehash, "MISMATCH", "MISMATCH"},
		{db.WorkerReprobe, "FAILED", "boom"},
	}
	for _, c := range cases {
		t.Run(c.worker+"/"+c.state, func(t *testing.T) {
			f := newProcFixture(t, nil)
			n := f.seed(c.worker, c.state)
			if f.claimed(c.worker, n.ID) {
				t.Fatal("capped row is claimable before the retry")
			}
			got := f.list("")
			if got.Total != 1 || len(got.Items) != 1 || got.Counts[c.worker] != 1 || len(got.Counts) != len(db.ProcessingWorkers()) {
				t.Fatalf("list = %+v, want the one seeded failure", got)
			}
			item := got.Items[0]
			if item.Worker != c.worker || item.AssetID != n.ID || item.Path != n.FilePath || item.Error != c.wantError {
				t.Fatalf("item = %+v", item)
			}
			if (item.LastAttemptAt == nil) != (c.worker == db.WorkerThumbnails || c.worker == db.WorkerPreviewClips) {
				t.Fatalf("lastAttemptAt = %v", item.LastAttemptAt)
			}
			if requeued := f.retry(`{"worker":"` + c.worker + `"}`); requeued != 1 {
				t.Fatalf("requeued = %d, want 1", requeued)
			}
			if !f.claimed(c.worker, n.ID) {
				t.Fatal("retried row is not returned by the claim query")
			}
			if audits := f.retryAudits(); audits != 1 {
				t.Fatalf("audit rows = %d, want 1", audits)
			}
		})
	}
}

func TestProcessingRetryLeavesOtherRowsAlone(t *testing.T) {
	t.Parallel()
	kick := map[string]*countingKicker{db.WorkerTranscription: {}, db.WorkerOCR: {}, db.WorkerSmartSearch: {}, db.WorkerSummaries: {}}
	f := newProcFixture(t, func(d *Deps) {
		d.Transcriber, d.OCR = kick[db.WorkerTranscription], kick[db.WorkerOCR]
		d.ClipWorker, d.Summaries = kick[db.WorkerSmartSearch], kick[db.WorkerSummaries]
	})
	ctx := context.Background()
	failed := f.seed(db.WorkerTranscription, "FAILED")
	second := f.seed(db.WorkerTranscription, "FAILED")
	done := f.seed(db.WorkerTranscription, "DONE")
	other := f.seed(db.WorkerOCR, "FAILED")

	if n := f.retry(fmt.Sprintf(`{"worker":"transcription","assetId":%d}`, failed.ID)); n != 1 {
		t.Fatalf("requeued = %d, want 1", n)
	}
	attempts := func(id int64) int64 {
		row, err := f.srv.db.Reader.GetTranscript(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return row.Attempts
	}
	if attempts(failed.ID) != 0 || attempts(second.ID) != 3 || attempts(done.ID) != 3 {
		t.Fatal("assetId retry touched the wrong transcript rows")
	}
	if n := f.retry(`{"worker":"transcription"}`); n != 2 {
		t.Fatalf("requeued = %d, want 2", n)
	}
	if attempts(second.ID) != 0 || attempts(done.ID) != 3 {
		t.Fatal("worker retry touched the wrong transcript rows")
	}
	if row, err := f.srv.db.Reader.GetOcrScan(ctx, other.ID); err != nil || row.Attempts != 3 {
		t.Fatalf("other worker's row = %+v, err=%v", row, err)
	}
	if kick[db.WorkerTranscription].n != 2 || kick[db.WorkerOCR].n != 0 {
		t.Fatalf("kicks = %d/%d, want 2/0", kick[db.WorkerTranscription].n, kick[db.WorkerOCR].n)
	}
	for _, worker := range []string{db.WorkerOCR, db.WorkerSmartSearch, db.WorkerSummaries, db.WorkerFaces} {
		f.retry(`{"worker":"` + worker + `"}`)
	}
	for worker, k := range kick {
		if worker != db.WorkerTranscription && k.n != 1 {
			t.Fatalf("%s kicks = %d, want 1", worker, k.n)
		}
	}
}

func TestProcessingRetryOneAsset(t *testing.T) {
	t.Parallel()
	states := map[string]string{db.WorkerHashBackfill: "ERROR", db.WorkerRehash: "ERROR"}
	for _, worker := range db.ProcessingWorkers() {
		if worker == db.WorkerAgentEvents {
			continue // no asset; see processing_agent_events_test.go
		}
		t.Run(worker, func(t *testing.T) {
			f := newProcFixture(t, nil)
			state := states[worker]
			if state == "" {
				state = "FAILED"
			}
			picked, other := f.seed(worker, state), f.seed(worker, state)
			if n := f.retry(fmt.Sprintf(`{"worker":%q,"assetId":%d}`, worker, picked.ID)); n != 1 {
				t.Fatalf("requeued = %d, want 1", n)
			}
			if !f.claimed(worker, picked.ID) || f.claimed(worker, other.ID) {
				t.Fatal("assetId retry re-queued the wrong rows")
			}
		})
	}
}

// Struct tags must be literals, so pin them to the Go list.
func TestProcessingWorkerEnumTags(t *testing.T) {
	t.Parallel()
	body, ok := reflect.TypeOf(ProcessingRetryInput{}).FieldByName("Body")
	if !ok {
		t.Fatal("ProcessingRetryInput has no Body")
	}
	for _, typ := range []reflect.Type{reflect.TypeOf(ProcessingFailuresInput{}), body.Type} {
		field, ok := typ.FieldByName("Worker")
		if !ok {
			t.Fatalf("%s has no Worker", typ)
		}
		if got := strings.Split(field.Tag.Get("enum"), ","); !slices.Equal(got, db.ProcessingWorkers()) {
			t.Fatalf("%s enum = %v, want %v", typ, got, db.ProcessingWorkers())
		}
	}
}

func TestProcessingRehashRetryKeepsProvenance(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"ERROR", "MISMATCH"} {
		t.Run(state, func(t *testing.T) {
			f := newProcFixture(t, nil)
			n := f.seed(db.WorkerRehash, state)
			ctx := context.Background()
			before, err := f.srv.db.Reader.GetFullHashProvenance(ctx, n.ID)
			if err != nil {
				t.Fatal(err)
			}
			f.retry(`{"worker":"rehash"}`)
			after, err := f.srv.db.Reader.GetFullHashProvenance(ctx, n.ID)
			if err != nil {
				t.Fatal(err)
			}
			// Only the timestamp that state waits on may move.
			want := before
			zero := sql.NullInt64{Valid: true}
			if state == "ERROR" {
				want.RehashCheckedAt = zero
			} else {
				want.RehashRetryAt = zero
			}
			wantJSON, _ := json.Marshal(want)
			afterJSON, _ := json.Marshal(after)
			if string(wantJSON) != string(afterJSON) {
				t.Fatalf("provenance = %s, want %s", afterJSON, wantJSON)
			}
		})
	}
}

func TestProcessingFailuresExclusions(t *testing.T) {
	t.Parallel()
	f := newProcFixture(t, nil)
	ctx := context.Background()
	f.seed(db.WorkerTranscription, "DONE")
	f.seed(db.WorkerTranscription, "SKIPPED")
	f.seed(db.WorkerThumbnails, "UNSUPPORTED")
	f.seed(db.WorkerHashBackfill, "DUPLICATE")
	deleted := f.seed(db.WorkerSummaries, "DELETED")
	missing := f.seed(db.WorkerOCR, "FAILED")
	superseded := f.seed(db.WorkerOCR, "FAILED")
	replacement := f.node(nil)
	oldModel := f.node(nil)
	f.tx(func(ctx context.Context, q *sqlcgen.Queries) error {
		return q.UpsertFaceScanState(ctx, sqlcgen.UpsertFaceScanStateParams{
			NodeID: oldModel.ID, State: "FAILED", Attempts: 3, Model: "retired", Stamp: procStamp(oldModel),
		})
	})
	if _, err := f.srv.db.ExecInTx(ctx, `UPDATE media_nodes SET lifecycle_state = 'MISSING' WHERE id = ?`, missing.ID); err != nil {
		t.Fatal(err)
	}
	// A superseded node is always ARCHIVED (schema CHECK).
	if _, err := f.srv.db.ExecInTx(ctx, `UPDATE media_nodes SET lifecycle_state = 'ARCHIVED', superseded_by = ? WHERE id = ?`,
		replacement.ID, superseded.ID); err != nil {
		t.Fatal(err)
	}

	if got := f.list(""); got.Total != 0 || got.Items == nil || len(got.Items) != 0 {
		t.Fatalf("list = %+v, want empty items", got)
	}
	for _, worker := range db.ProcessingWorkers() {
		if n := f.retry(`{"worker":"` + worker + `"}`); n != 0 {
			t.Fatalf("%s requeued = %d, want 0", worker, n)
		}
	}
	if row, err := f.srv.db.Reader.GetTranscriptSummary(ctx, deleted.ID); err != nil || row.State != "DELETED" {
		t.Fatalf("tombstone = %+v, err=%v", row, err)
	}
	if audits := f.retryAudits(); audits != len(db.ProcessingWorkers()) {
		t.Fatalf("audit rows = %d, want one per call", audits)
	}
}

func TestProcessingPreviewClipExclusions(t *testing.T) {
	t.Parallel()
	f := newProcFixture(t, nil)
	f.seed(db.WorkerPreviewClips, "UNSUPPORTED")
	trashed := f.seed(db.WorkerPreviewClips, "FAILED")
	if _, err := f.srv.db.ExecInTx(context.Background(), `UPDATE media_nodes SET lifecycle_state = 'TRASHED' WHERE id = ?`, trashed.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.list("?worker=previewClips"); got.Total != 0 || len(got.Items) != 0 || got.Counts[db.WorkerPreviewClips] != 0 {
		t.Fatalf("list = %+v, want nothing", got)
	}
	if n := f.retry(`{"worker":"previewClips"}`); n != 0 {
		t.Fatalf("requeued = %d, want 0", n)
	}
}

// Rows that failed before the worker recorded the attempt count hold 0.
func TestProcessingPreviewClipWithoutAttempts(t *testing.T) {
	t.Parallel()
	f := newProcFixture(t, nil)
	n := f.seed(db.WorkerPreviewClips, "FAILED")
	if _, err := f.srv.db.ExecInTx(context.Background(), `UPDATE media_nodes SET preview_clip_attempts = 0 WHERE id = ?`, n.ID); err != nil {
		t.Fatal(err)
	}
	got := f.list("?worker=previewClips")
	want := fmt.Sprintf("failed after %d attempts", thumbs.DefaultMaxAttempts)
	if len(got.Items) != 1 || got.Items[0].Attempts != thumbs.DefaultMaxAttempts || got.Items[0].Error != want {
		t.Fatalf("list = %+v, want %q", got, want)
	}
}

func TestProcessingHashBackfillDisabled(t *testing.T) {
	t.Parallel()
	f := newProcFixture(t, func(d *Deps) { d.HashBackfillPolicy = "never" })
	n := f.seed(db.WorkerHashBackfill, "ERROR")
	if got := f.list(""); got.Total != 0 || got.Counts[db.WorkerHashBackfill] != 0 {
		t.Fatalf("list = %+v, want nothing while the worker is off", got)
	}
	if requeued := f.retry(`{"worker":"hashBackfill"}`); requeued != 0 {
		t.Fatalf("requeued = %d, want 0", requeued)
	}
	row, err := f.srv.db.Reader.GetHashBackfillAttempt(context.Background(), n.ID)
	if err != nil || row.RetryAt != procFarFuture {
		t.Fatalf("attempt = %+v, err=%v", row, err)
	}
}

func TestProcessingFailuresPagingAndFilters(t *testing.T) {
	t.Parallel()
	f := newProcFixture(t, nil)
	a := f.seed(db.WorkerTranscription, "FAILED")
	b := f.seed(db.WorkerTranscription, "FAILED")
	c := f.seed(db.WorkerOCR, "FAILED")
	d := f.seed(db.WorkerRehash, "ERROR")

	var paged []int64
	for offset := 0; offset < 4; offset += 3 {
		got := f.list(fmt.Sprintf("?limit=3&offset=%d", offset))
		if got.Total != 4 {
			t.Fatalf("total = %d, want 4", got.Total)
		}
		for _, item := range got.Items {
			paged = append(paged, item.AssetID)
		}
	}
	if want := []int64{a.ID, b.ID, c.ID, d.ID}; !slices.Equal(paged, want) {
		t.Fatalf("paged ids = %v, want %v", paged, want)
	}
	for _, query := range []string{"?worker=ocr", fmt.Sprintf("?assetId=%d", c.ID)} {
		got := f.list(query)
		if got.Total != 1 || len(got.Items) != 1 || got.Items[0].AssetID != c.ID {
			t.Fatalf("%s: list = %+v", query, got)
		}
		if got.Counts[db.WorkerTranscription] != 2 || got.Counts[db.WorkerRehash] != 1 {
			t.Fatalf("%s: counts follow the filters: %v", query, got.Counts)
		}
	}
}

func TestProcessingHashStatus(t *testing.T) {
	t.Parallel()
	f := newProcFixture(t, nil)
	get := func() (int, ProcessingHashStatusOutput) {
		rr := httptest.NewRecorder()
		f.srv.Handler().ServeHTTP(rr, adminReq(http.MethodGet, "/api/v1/processing/hash-status", nil))
		var out ProcessingHashStatusOutput
		if rr.Code == http.StatusOK {
			if err := json.Unmarshal(rr.Body.Bytes(), &out.Body); err != nil {
				t.Fatal(err)
			}
		}
		return rr.Code, out
	}
	if code, out := get(); code != http.StatusOK || out.Body != (ProcessingHashStatusOutput{}).Body {
		t.Fatalf("empty library: %d %+v", code, out.Body)
	}

	hashFor := func(n int) *string { h := fmt.Sprintf("%064d", n); return &h }
	// Rehash: one waiting, one matched, one mismatched and backing off, one
	// read error not yet due for a retry.
	waiting := f.node(hashFor(901))
	matched := f.node(hashFor(902))
	f.seed(db.WorkerRehash, "MISMATCH")
	f.seed(db.WorkerRehash, "ERROR")
	trashed := f.node(hashFor(905))
	// Hash backfill: one node without a hash, one hashed by the server, and
	// a live Tier-3 node whose hash the device asserted (never "done").
	f.node(nil)
	served := f.node(hashFor(903))
	f.tx(func(ctx context.Context, q *sqlcgen.Queries) error {
		if err := db.RecordFullHashSource(ctx, q, waiting.ID, waiting.FullHash, db.HashSourceAgent); err != nil {
			return err
		}
		if err := db.RecordFullHashSource(ctx, q, matched.ID, matched.FullHash, db.HashSourceAgent); err != nil {
			return err
		}
		if _, err := q.MarkRehashMatched(ctx, sqlcgen.MarkRehashMatchedParams{NodeID: matched.ID, FullHash: *matched.FullHash}); err != nil {
			return err
		}
		if err := db.RecordFullHashSource(ctx, q, served.ID, served.FullHash, db.HashSourceServer); err != nil {
			return err
		}
		// A trashed node counts nowhere.
		if err := db.RecordFullHashSource(ctx, q, trashed.ID, trashed.FullHash, db.HashSourceAgent); err != nil {
			return err
		}
		if _, err := q.MarkRehashMatched(ctx, sqlcgen.MarkRehashMatchedParams{NodeID: trashed.ID, FullHash: *trashed.FullHash}); err != nil {
			return err
		}
		return q.MarkNodeTrashed(ctx, trashed.ID)
	})

	code, out := get()
	if code != http.StatusOK {
		t.Fatalf("status = %d", code)
	}
	if out.Body.Rehash.Backlog != 1 || out.Body.Rehash.Done != 1 {
		t.Fatalf("rehash = %+v, want backlog 1 done 1", out.Body.Rehash)
	}
	if out.Body.HashBackfill.Backlog != 1 || out.Body.HashBackfill.Done != 2 {
		t.Fatalf("hashBackfill = %+v, want backlog 1 done 2", out.Body.HashBackfill)
	}
	// The backlog figure is what the worker's own claim query would take.
	if !f.claimed(db.WorkerRehash, waiting.ID) || f.claimed(db.WorkerRehash, matched.ID) {
		t.Fatal("claim query disagrees with the backlog count")
	}
}

// TestProcessingHashStatusRehashDueAndSticky covers the two things the main
// hash-status test cannot: a backed-off ERROR/MISMATCH row joining the backlog
// once its retry is due, and a matched row staying "done" when a later scan
// records the same server-computed hash again.
func TestProcessingHashStatusRehashDueAndSticky(t *testing.T) {
	f := newProcFixture(t, nil)
	status := func() ProcessingHashStatusOutput {
		rr := httptest.NewRecorder()
		f.srv.Handler().ServeHTTP(rr, adminReq(http.MethodGet, "/api/v1/processing/hash-status", nil))
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d", rr.Code)
		}
		var out ProcessingHashStatusOutput
		if err := json.Unmarshal(rr.Body.Bytes(), &out.Body); err != nil {
			t.Fatal(err)
		}
		return out
	}

	f.seed(db.WorkerRehash, "ERROR")
	f.seed(db.WorkerRehash, "MISMATCH") // backed off until procFarFuture
	due := f.seed(db.WorkerRehash, "MISMATCH")
	f.tx(func(ctx context.Context, q *sqlcgen.Queries) error {
		_, err := q.RecordRehashMismatch(ctx, sqlcgen.RecordRehashMismatchParams{
			NodeID: due.ID, FullHash: *due.FullHash,
			RehashComputed: sql.NullString{String: strings.Repeat("e", 64), Valid: true},
			RehashRetryAt:  sql.NullInt64{Int64: 1, Valid: true},
		})
		return err
	})
	if got := status().Body.Rehash.Backlog; got != 1 {
		t.Fatalf("backlog = %d, want 1 (only the MISMATCH whose retry has come)", got)
	}
	if !f.claimed(db.WorkerRehash, due.ID) {
		t.Fatal("claim query disagrees with the backlog count")
	}

	// Past the ERROR retry window the read-error row is due again; the
	// MISMATCH still backed off to procFarFuture stays out.
	clock.Freeze(time.Now().Add(2 * rehash.DefaultRetryAfter))
	t.Cleanup(clock.Unfreeze)
	if got := status().Body.Rehash.Backlog; got != 2 {
		t.Fatalf("backlog after the ERROR retry window = %d, want 2", got)
	}

	// A matched row stays done when a scan re-records the same hash.
	h := fmt.Sprintf("%064d", 777)
	matched := f.node(&h)
	f.tx(func(ctx context.Context, q *sqlcgen.Queries) error {
		if err := db.RecordFullHashSource(ctx, q, matched.ID, matched.FullHash, db.HashSourceAgent); err != nil {
			return err
		}
		_, err := q.MarkRehashMatched(ctx, sqlcgen.MarkRehashMatchedParams{NodeID: matched.ID, FullHash: *matched.FullHash})
		return err
	})
	if got := status().Body.Rehash.Done; got != 1 {
		t.Fatalf("done after match = %d, want 1", got)
	}
	f.tx(func(ctx context.Context, q *sqlcgen.Queries) error {
		return db.RecordFullHashSource(ctx, q, matched.ID, matched.FullHash, db.HashSourceServer)
	})
	if got := status().Body.Rehash.Done; got != 1 {
		t.Fatalf("done after a scan re-recorded the hash = %d, want 1", got)
	}
}

// The rehash figures cover every active, non-virtual tier, like the worker's
// claim query.
func TestProcessingRehashCoversEveryReadableTier(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"ERROR", "MISMATCH"} {
		t.Run(state, func(t *testing.T) {
			f := newProcFixture(t, nil)
			cache := f.seed(db.WorkerRehash, state)
			inactive := f.seed(db.WorkerRehash, state)
			virtual := f.seed(db.WorkerRehash, state)
			move := func(id int64, name, flags string) {
				var loc int64
				f.tx(func(ctx context.Context, q *sqlcgen.Queries) error {
					row, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
						Name: name, RootPath: t.TempDir(), Tier: "TIER1_LOCAL_SCRATCH",
					})
					loc = row.ID
					return err
				})
				ctx := context.Background()
				if _, err := f.srv.db.ExecInTx(ctx, `UPDATE media_nodes SET storage_location_id = ? WHERE id = ?`, loc, id); err != nil {
					t.Fatal(err)
				}
				if flags != "" {
					if _, err := f.srv.db.ExecInTx(ctx, `UPDATE storage_locations SET `+flags+` WHERE id = ?`, loc); err != nil {
						t.Fatal(err)
					}
				}
			}
			move(cache.ID, "cache", "")
			move(inactive.ID, "inactive", "is_active = 0")
			move(virtual.ID, "virtual", "is_virtual = 1")

			got := f.list("?worker=rehash")
			if got.Total != 1 || len(got.Items) != 1 || got.Items[0].AssetID != cache.ID || got.Counts[db.WorkerRehash] != 1 {
				t.Fatalf("list = %+v, want only asset %d", got, cache.ID)
			}
			if n := f.retry(`{"worker":"rehash"}`); n != 1 {
				t.Fatalf("requeued = %d, want 1", n)
			}
			rr := httptest.NewRecorder()
			f.srv.Handler().ServeHTTP(rr, adminReq(http.MethodGet, "/api/v1/processing/hash-status", nil))
			var status ProcessingHashStatusOutput
			if err := json.Unmarshal(rr.Body.Bytes(), &status.Body); rr.Code != http.StatusOK || err != nil {
				t.Fatalf("hash-status: %d, err=%v, body=%s", rr.Code, err, rr.Body)
			}
			if status.Body.Rehash.Backlog != 1 {
				t.Fatalf("backlog = %d, want 1", status.Body.Rehash.Backlog)
			}
			if !f.claimed(db.WorkerRehash, cache.ID) || f.claimed(db.WorkerRehash, inactive.ID) || f.claimed(db.WorkerRehash, virtual.ID) {
				t.Fatal("claim query disagrees with the Processing figures")
			}
		})
	}
}

func TestProcessingRoutesRequireAdmin(t *testing.T) {
	t.Parallel()
	f := newProcFixture(t, nil)
	f.seed(db.WorkerOCR, "FAILED")
	for _, route := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/v1/processing/failures", ""},
		{http.MethodGet, "/api/v1/processing/hash-status", ""},
		{http.MethodPost, "/api/v1/processing/retry", `{"worker":"ocr"}`},
	} {
		for _, username := range []string{"", "reader"} {
			req := httptest.NewRequest(route.method, route.path, strings.NewReader(route.body))
			req.Header.Set("Content-Type", "application/json")
			if username != "" {
				req.Header.Set("X-Authentik-Username", username)
				req.Header.Set("X-Authentik-Groups", "dam-users")
			}
			rr := httptest.NewRecorder()
			f.srv.Handler().ServeHTTP(rr, req)
			if rr.Code != http.StatusForbidden || strings.Contains(rr.Body.String(), f.root) {
				t.Fatalf("%s user %q: status = %d, body=%s", route.method, username, rr.Code, rr.Body)
			}
		}
	}
	// BrowserChain never produces a machine principal, so call the handlers
	// directly to pin their own refusal.
	machine := auth.WithPrincipal(context.Background(), auth.Principal{Kind: auth.KindMachine, Name: "agent-1", Authenticated: true})
	if _, err := f.srv.handleProcessingFailures(machine, &ProcessingFailuresInput{Limit: 50}); !isForbidden(err) {
		t.Fatalf("machine list err = %v, want 403", err)
	}
	in := &ProcessingRetryInput{}
	in.Body.Worker = db.WorkerOCR
	if _, err := f.srv.handleProcessingRetry(machine, in); !isForbidden(err) {
		t.Fatalf("machine retry err = %v, want 403", err)
	}
	if audits := f.retryAudits(); audits != 0 {
		t.Fatalf("forbidden requests wrote %d audit rows", audits)
	}
}

func isForbidden(err error) bool {
	var se huma.StatusError
	return errors.As(err, &se) && se.GetStatus() == http.StatusForbidden
}

func TestThumbnailStatusPreviewClipsEnabled(t *testing.T) {
	t.Parallel()
	for _, enabled := range []bool{true, false} {
		f := newProcFixture(t, func(d *Deps) {
			d.Config.Thumbnails.Enabled, d.Config.Thumbnails.PreviewClips = true, enabled
		})
		rr := httptest.NewRecorder()
		f.srv.Handler().ServeHTTP(rr, adminReq(http.MethodGet, "/api/v1/thumbnails/status", nil))
		var out struct{ PreviewClipsEnabled bool }
		if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil || rr.Code != http.StatusOK {
			t.Fatalf("status = %d, err=%v, body=%s", rr.Code, err, rr.Body)
		}
		if out.PreviewClipsEnabled != enabled {
			t.Fatalf("previewClipsEnabled = %v, want %v", out.PreviewClipsEnabled, enabled)
		}
	}
}
