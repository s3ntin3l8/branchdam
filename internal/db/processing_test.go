package db

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

func TestSyncWorkerFingerprintFirstRunDoesNotRequeue(t *testing.T) {
	ctx := context.Background()
	database, err := Open(ctx, filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	var nodeID int64
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "archive", RootPath: "/archive", Tier: "TIER3_MASTER_ARCHIVE",
		})
		if err != nil {
			return err
		}
		n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "n-1", StorageLocationID: loc.ID, FilePath: "/archive/a.mp4",
			FileName: "a.mp4", FileExt: ".mp4", SizeBytes: 100, MtimeUnix: 1000,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		nodeID = n.ID
		return q.UpsertTranscript(ctx, sqlcgen.UpsertTranscriptParams{
			NodeID: nodeID, Stamp: "1000:100", State: "FAILED", Model: "whisper-1",
			Language: "", Error: "boom", Attempts: 3,
		})
	}); err != nil {
		t.Fatal(err)
	}

	scope := FailedScope{TranscribeModel: "whisper-1", TranscribeExts: `["mp4"]`}

	// First run (upgrade with existing FAILED row): stores fingerprint, re-queues nothing.
	n, err := SyncWorkerFingerprint(ctx, database, WorkerTranscription, DigestFingerprint("http://a", "whisper-1", "true", "true"), scope)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("first run requeued %d, want 0", n)
	}
	tr, err := database.Reader.GetTranscript(ctx, nodeID)
	if err != nil {
		t.Fatal(err)
	}
	if tr.Attempts != 3 {
		t.Fatalf("attempts = %d after first run, want 3", tr.Attempts)
	}

	// Same fingerprint: re-queues nothing.
	n, err = SyncWorkerFingerprint(ctx, database, WorkerTranscription, DigestFingerprint("http://a", "whisper-1", "true", "true"), scope)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("unchanged run requeued %d, want 0", n)
	}

	// Changed fingerprint: re-queues FAILED row (attempts -> 0) and updates stored fingerprint.
	fp2 := DigestFingerprint("http://b", "whisper-1", "true", "true")
	n, err = SyncWorkerFingerprint(ctx, database, WorkerTranscription, fp2, scope)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("changed run requeued %d, want 1", n)
	}
	tr, err = database.Reader.GetTranscript(ctx, nodeID)
	if err != nil {
		t.Fatal(err)
	}
	if tr.Attempts != 0 {
		t.Fatalf("attempts = %d after config change, want 0", tr.Attempts)
	}
	stored, err := database.Reader.GetWorkerFingerprint(ctx, WorkerTranscription)
	if err != nil {
		t.Fatal(err)
	}
	if stored != fp2 {
		t.Fatalf("stored fingerprint = %q, want %q", stored, fp2)
	}
}
