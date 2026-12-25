package thumbs

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

func requireClipTools(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not installed")
		}
	}
}

func runFFmpeg(t *testing.T, args ...string) {
	t.Helper()
	out, err := exec.Command("ffmpeg", append([]string{"-v", "error", "-y"}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("ffmpeg fixture: %v: %s", err, out)
	}
}

// writeTestVideo writes a video with an audio track.
func writeTestVideo(t *testing.T, path, size string, seconds int) {
	t.Helper()
	d := strconv.Itoa(seconds)
	runFFmpeg(t, "-f", "lavfi", "-i", "testsrc=size="+size+":rate=10:duration="+d,
		"-f", "lavfi", "-i", "sine=duration="+d,
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest", path)
}

func TestGenerateClip(t *testing.T) {
	requireClipTools(t)
	dir := t.TempDir()
	cache := New(t.TempDir(), tempDirGuard(t), probe.New(), 0)

	wide := filepath.Join(dir, "wide.mp4")
	writeTestVideo(t, wide, "1280x720", 12)
	short := filepath.Join(dir, "short.mp4")
	writeTestVideo(t, short, "320x240", 3)
	rotated := filepath.Join(dir, "rotated.mp4")
	runFFmpeg(t, "-display_rotation", "90", "-i", short, "-c", "copy", rotated)
	// Just over the clip length: the start moves back so the clip stays 6 s.
	barely := filepath.Join(dir, "barely.mp4")
	writeTestVideo(t, barely, "320x240", 7)

	for _, tc := range []struct {
		name, src     string
		width, height int
		seconds       float64
	}{
		{"scaled to 640", wide, 640, 360, 6},
		{"short source kept whole", short, 320, 240, 3},
		{"rotated", rotated, 240, 320, 3},
		{"barely longer than a clip", barely, 320, 240, 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const id = "0198abcd-1234-7000-8000-000000000001"
			if err := cache.GenerateClip(context.Background(), tc.src, id); err != nil {
				t.Fatalf("GenerateClip: %v", err)
			}
			got, err := probe.New().FFProbe(context.Background(), cache.ClipPath(id))
			if err != nil {
				t.Fatalf("FFProbe: %v", err)
			}
			if got.VideoCodec != "h264" || got.PixFmt != "yuv420p" || got.AudioCodec != "" {
				t.Errorf("codec=%q pix=%q audio=%q, want h264 yuv420p and no audio", got.VideoCodec, got.PixFmt, got.AudioCodec)
			}
			if got.Width != tc.width || got.Height != tc.height {
				t.Errorf("size = %dx%d, want %dx%d", got.Width, got.Height, tc.width, tc.height)
			}
			if got.DurationSeconds == nil || *got.DurationSeconds < tc.seconds-0.2 || *got.DurationSeconds > tc.seconds+0.2 {
				t.Errorf("duration = %v, want about %v", got.DurationSeconds, tc.seconds)
			}
			entries, err := os.ReadDir(filepath.Dir(cache.ClipPath(id)))
			if err != nil || len(entries) != 1 {
				t.Errorf("clip shard dir holds %d entries (%v), want only the clip", len(entries), err)
			}
			if err := cache.Delete(id); err != nil {
				t.Fatalf("Delete: %v", err)
			}
			if _, err := os.Stat(cache.ClipPath(id)); !os.IsNotExist(err) {
				t.Errorf("clip still there after Delete: %v", err)
			}
		})
	}
}

func seedVideoNode(t *testing.T, database *db.DB, locationID int64, suffix, path string) sqlcgen.MediaNode {
	t.Helper()
	var node sqlcgen.MediaNode
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var err error
		node, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid:          "0198abcd-1234-7000-8000-0000000000" + suffix,
			StorageLocationID: locationID,
			FilePath:          path,
			FileName:          filepath.Base(path),
			FileExt:           filepath.Ext(path)[1:],
			IndexingStatus:    "INDEXED_SHALLOW",
			GraphStatus:       "UNLINKED",
			LifecycleState:    "ACTIVE",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed node %s: %v", path, err)
	}
	return node
}

func linkProxy(t *testing.T, database *db.DB, master, proxy int64) {
	t.Helper()
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		_, err := q.CreateMediaEdge(context.Background(), sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: master, TargetNodeID: proxy, RelationshipType: "PROXY_OF",
			Confidence: 0.9, Tier: 1, Resolver: "test", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	})
	if err != nil {
		t.Fatalf("link proxy: %v", err)
	}
}

func clipRow(t *testing.T, database *db.DB, id int64) sqlcgen.MediaNode {
	t.Helper()
	n, err := database.Reader.GetMediaNodeByID(context.Background(), id)
	if err != nil {
		t.Fatalf("GetMediaNodeByID: %v", err)
	}
	return n
}

func processClips(t *testing.T, w *ClipWorker) ClipStats {
	t.Helper()
	stats, err := w.ProcessPending(context.Background())
	if err != nil {
		t.Fatalf("ProcessPending: %v", err)
	}
	return stats
}

func TestClipWorkerGeneratesAndRegenerates(t *testing.T) {
	requireClipTools(t)
	database := openWorkerTestDB(t)
	dir := t.TempDir()
	loc := seedTestLocation(t, database, dir)
	path := filepath.Join(dir, "solo.mp4")
	writeTestVideo(t, path, "320x240", 2)
	solo := seedVideoNode(t, database, loc, "01", path)
	proxied := seedVideoNode(t, database, loc, "02", filepath.Join(dir, "DJI_1.mp4"))
	proxy := seedVideoNode(t, database, loc, "03", filepath.Join(dir, "DJI_1.lrf"))
	linkProxy(t, database, proxied.ID, proxy.ID)
	photo := seedVideoNode(t, database, loc, "04", filepath.Join(dir, "photo.png"))

	cache := New(t.TempDir(), tempDirGuard(t), probe.New(), 0)
	w := NewClipWorker(database, cache, 1, nil, nil)
	if stats := processClips(t, w); stats.Generated != 1 || stats.Failed != 0 {
		t.Fatalf("stats = %+v, want one generated", stats)
	}
	if got := clipRow(t, database, solo.ID); got.PreviewClipState != ClipReady || got.PreviewClipVersion != PreviewClipVersion {
		t.Errorf("solo = %s/%s, want READY/%s", got.PreviewClipState, got.PreviewClipVersion, PreviewClipVersion)
	}
	for _, n := range []sqlcgen.MediaNode{proxied, proxy, photo} {
		if got := clipRow(t, database, n.ID).PreviewClipState; got != "NONE" {
			t.Errorf("%s = %s, want NONE", n.FileName, got)
		}
	}

	before, err := os.Stat(cache.ClipPath(solo.NodeUuid))
	if err != nil {
		t.Fatalf("stat clip: %v", err)
	}
	w.version = "next"
	if stats := processClips(t, w); stats.Generated != 1 {
		t.Fatalf("after version bump stats = %+v, want one generated", stats)
	}
	if got := clipRow(t, database, solo.ID); got.PreviewClipState != ClipReady || got.PreviewClipVersion != "next" {
		t.Errorf("solo = %s/%s, want READY/next", got.PreviewClipState, got.PreviewClipVersion)
	}
	after, err := os.Stat(cache.ClipPath(solo.NodeUuid))
	if err != nil || os.SameFile(before, after) {
		t.Errorf("clip was not rewritten (%v)", err)
	}
}

// A queued video that gains a proxy leaves the queue.
func TestClipWorkerUnqueuesProxiedVideo(t *testing.T) {
	database := openWorkerTestDB(t)
	dir := t.TempDir()
	loc := seedTestLocation(t, database, dir)
	master := seedVideoNode(t, database, loc, "01", filepath.Join(dir, "a.mp4"))
	proxy := seedVideoNode(t, database, loc, "02", filepath.Join(dir, "a.lrf"))
	if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		_, err := q.QueuePreviewClips(context.Background(), 10)
		return err
	}); err != nil {
		t.Fatalf("queue: %v", err)
	}
	linkProxy(t, database, master.ID, proxy.ID)

	w := NewClipWorker(database, New(t.TempDir(), tempDirGuard(t), probe.New(), 0), 1, nil, nil)
	if stats := processClips(t, w); stats != (ClipStats{}) {
		t.Errorf("stats = %+v, want nothing done", stats)
	}
	if got := clipRow(t, database, master.ID).PreviewClipState; got != "NONE" {
		t.Errorf("master = %s, want NONE", got)
	}
}

func TestClipWorkerWithoutFFmpeg(t *testing.T) {
	database := openWorkerTestDB(t)
	dir := t.TempDir()
	loc := seedTestLocation(t, database, dir)
	path := filepath.Join(dir, "a.mp4")
	if err := os.WriteFile(path, []byte("not really a video"), 0o600); err != nil {
		t.Fatal(err)
	}
	node := seedVideoNode(t, database, loc, "01", path)

	// A zero Prober has no tools.
	w := NewClipWorker(database, New(t.TempDir(), tempDirGuard(t), &probe.Prober{}, 0), 1, nil, nil)
	if err := w.requeueTerminal(context.Background()); err != nil {
		t.Fatal(err)
	}
	if stats := processClips(t, w); stats.Unsupported != 1 {
		t.Fatalf("stats = %+v, want one unsupported", stats)
	}
	// Same capability: not retried, also after a restart.
	if err := w.requeueTerminal(context.Background()); err != nil {
		t.Fatal(err)
	}
	if stats := processClips(t, w); stats != (ClipStats{}) {
		t.Errorf("stats = %+v, want no retry", stats)
	}
	if got := clipRow(t, database, node.ID).PreviewClipState; got != ClipUnsupported {
		t.Errorf("state = %s, want UNSUPPORTED", got)
	}

	// With ffmpeg present the capability differs and the row is queued again.
	if !probe.New().HasFFmpeg() {
		return
	}
	w2 := NewClipWorker(database, New(t.TempDir(), tempDirGuard(t), probe.New(), 0), 1, nil, nil)
	if err := w2.requeueTerminal(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := clipRow(t, database, node.ID).PreviewClipState; got != ClipPending {
		t.Errorf("state = %s, want PENDING", got)
	}
}

// A broken file is retried with a delay, not failed at once, and a running
// scan pauses the worker.
func TestClipWorkerRetryAndScanPause(t *testing.T) {
	requireClipTools(t)
	database := openWorkerTestDB(t)
	dir := t.TempDir()
	loc := seedTestLocation(t, database, dir)
	path := filepath.Join(dir, "broken.mp4")
	if err := os.WriteFile(path, []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	node := seedVideoNode(t, database, loc, "01", path)
	w := NewClipWorker(database, New(t.TempDir(), tempDirGuard(t), probe.New(), 0), 1, nil, nil)

	var job sqlcgen.ScanJob
	if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var err error
		job, err = q.CreateScanJob(context.Background(), sqlcgen.CreateScanJobParams{StorageLocationID: sql.NullInt64{Int64: loc, Valid: true}, Kind: "FULL_SCAN"})
		return err
	}); err != nil {
		t.Fatalf("create scan job %v: %v", job.ID, err)
	}
	if stats := processClips(t, w); !stats.Paused {
		t.Errorf("stats = %+v, want paused", stats)
	}
	if got := clipRow(t, database, node.ID).PreviewClipState; got != "NONE" {
		t.Errorf("state during scan = %s, want NONE", got)
	}

	if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		return q.CompleteScanJob(context.Background(), job.ID)
	}); err != nil {
		t.Fatalf("complete scan job: %v", err)
	}
	if stats := processClips(t, w); stats.Failed != 1 {
		t.Fatalf("stats = %+v, want one failed attempt", stats)
	}
	got := clipRow(t, database, node.ID)
	if got.PreviewClipState != ClipPending || got.PreviewClipAttempts != 1 || got.PreviewClipNextAttemptUnix == 0 {
		t.Errorf("row = %s attempts=%d next=%d, want PENDING with a delayed retry",
			got.PreviewClipState, got.PreviewClipAttempts, got.PreviewClipNextAttemptUnix)
	}
	if stats := processClips(t, w); stats != (ClipStats{}) {
		t.Errorf("stats = %+v, want the retry to wait", stats)
	}
}

// A camera raw file is retried like any other before it is called
// unsupported: a timeout or a read error looks like a decode failure.
func TestClipWorkerRetriesCameraRaw(t *testing.T) {
	requireClipTools(t)
	database := openWorkerTestDB(t)
	dir := t.TempDir()
	loc := seedTestLocation(t, database, dir)
	path := filepath.Join(dir, "broken.mxf")
	if err := os.WriteFile(path, []byte("not a video"), 0o644); err != nil {
		t.Fatal(err)
	}
	node := seedVideoNode(t, database, loc, "01", path)
	w := NewClipWorker(database, New(t.TempDir(), tempDirGuard(t), probe.New(), 0), 1, nil, nil)

	processClips(t, w)
	if got := clipRow(t, database, node.ID); got.PreviewClipState != ClipPending || got.PreviewClipAttempts != 1 {
		t.Fatalf("after one attempt = %s/%d, want PENDING/1", got.PreviewClipState, got.PreviewClipAttempts)
	}

	w.maxAttempts = 2
	clock.Freeze(time.Now().Add(time.Hour))
	t.Cleanup(clock.Unfreeze)
	processClips(t, w)
	if got := clipRow(t, database, node.ID); got.PreviewClipState != ClipUnsupported || got.PreviewClipAttempts != 2 {
		t.Errorf("after the last attempt = %s/%d, want UNSUPPORTED/2", got.PreviewClipState, got.PreviewClipAttempts)
	}
}
