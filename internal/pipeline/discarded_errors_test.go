package pipeline

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/workers"
)

// lockedBuffer collects log output from a scan goroutine that can still be
// logging after its job row reports done.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// Serial: exiftoolDouble replaces PATH and the test sets a package hook.
func TestScanQueuesReprobeWhenPostWriteRefreshFails(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	exiftoolDouble(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	database := openTestDB(t)
	locID := seedPipelineLocation(t, database, root)
	loc := storage.Location{ID: locID, Name: "test-export", RootPath: root, Tier: "TIER2_EXPORTS"}
	deps := scanTestDeps(t, database, root, locID)
	deps.Engine = graph.NewEngine(database, nil, graph.FilenameStemResolver{})
	deps.AutoInheritMetadata = true
	var logs lockedBuffer
	deps.Log = slog.New(slog.NewTextHandler(&logs, nil))
	pool := workers.New[string](1, 8)
	pool.Run(ctx)
	deps.Pool = pool

	// The doubled exiftool reads a file's KEY=value lines back as its tags.
	const tags = "EXIF:DateTimeOriginal=2026:08:17 10:25:18\nEXIF:Model=ILCE-7M4\n"
	writeFile(t, filepath.Join(root, "IMG_0001.tif"), "EXIF:Make=SONY\n"+tags)
	child := filepath.Join(root, "IMG_0001.jpg")
	writeFile(t, child, tags)

	// Removing the file after the write fails the refresh and the fallback.
	var rewritten []int64
	afterInPlaceWrite = func(n sqlcgen.MediaNode) {
		rewritten = append(rewritten, n.ID)
		if err := os.Remove(n.FilePath); err != nil {
			t.Errorf("remove: %v", err)
		}
	}
	defer func() { afterInPlaceWrite = nil }()

	jobID, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}
	waitJobDone(t, database, jobID)
	if len(rewritten) != 1 {
		t.Fatalf("in-place writes = %v, want one; log:\n%s", rewritten, logs.String())
	}

	want := `level=ERROR msg="pipeline: post-write fallback refresh failed; node row is stale, marking for re-probe" nodeID=` +
		strconv.FormatInt(rewritten[0], 10)
	if !strings.Contains(logs.String(), want) {
		t.Errorf("missing ERROR record %q in:\n%s", want, logs.String())
	}
	node, err := database.Reader.GetMediaNodeByID(context.Background(), rewritten[0])
	if err != nil {
		t.Fatalf("get child: %v", err)
	}
	if node.ProbeFingerprint != "" {
		t.Errorf("probe_fingerprint = %q, want it cleared", node.ProbeFingerprint)
	}
}

// Serial: exiftoolDouble replaces PATH.
func TestInheritLogsFailedColumnWrite(t *testing.T) {
	r := newRewriteRace(t)
	if _, err := r.database.ExecInTx(context.Background(),
		`CREATE TRIGGER fail_derived_from BEFORE UPDATE OF derived_from_id ON media_nodes
		 BEGIN SELECT RAISE(ABORT, 'injected'); END`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	var logs bytes.Buffer
	deps := r.deps.InheritDeps()
	deps.Log = slog.New(slog.NewTextHandler(&logs, nil))

	if _, err := InheritMetadataResult(context.Background(), deps, r.child.ID); err != nil {
		t.Fatalf("InheritMetadataResult: %v", err)
	}
	want := `level=WARN msg="inherit-metadata: record inherited columns failed" nodeID=` +
		strconv.FormatInt(r.child.ID, 10)
	if !strings.Contains(logs.String(), want) || !strings.Contains(logs.String(), "injected") {
		t.Errorf("missing WARN record %q in:\n%s", want, logs.String())
	}
}
