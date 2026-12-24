package pipeline

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/hashing"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// makeFixtureMP4 generates a tiny real H.264/AAC video via ffmpeg, so the
// e2e test exercises the actual probe subprocess path rather than a canned
// fixture file checked into the repo. Mirrors internal/probe's fixture.
func makeFixtureMP4(t *testing.T, dir string) string {
	t.Helper()
	requireTool(t, "ffmpeg")

	path := filepath.Join(dir, "fixture.mp4")
	cmd := exec.Command("ffmpeg", "-y",
		"-f", "lavfi", "-i", "testsrc=size=320x240:duration=1",
		"-f", "lavfi", "-i", "sine=frequency=1000:duration=1",
		"-c:v", "libx264", "-c:a", "aac", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generate fixture mp4: %v\n%s", err, out)
	}
	return path
}

// TestFFProbeVideoFixturePersistsThroughScan is the #34 e2e: a real video
// walked and scanned by the full pipeline (indexer.Walk -> workers.Pool ->
// processFile's probe.FFProbe -> Commit) must land its ffprobe stream
// fields in node_metadata under source='ffprobe'.
func TestFFProbeVideoFixturePersistsThroughScan(t *testing.T) {
	t.Parallel()
	requireTool(t, "ffprobe")
	database := openTestDB(t)
	ctx := context.Background()

	root := t.TempDir()
	vidPath := makeFixtureMP4(t, root)
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	loc := storage.Location{ID: locationID, Name: "test-export", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}

	jobID, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}
	if job := waitJobDone(t, database, jobID); job.State != "COMPLETED" {
		t.Fatalf("scan job state = %q (last_error=%v)", job.State, job.LastError)
	}

	node := mustGetLiveNode(t, database, filepath.Join(resolvedRoot, filepath.Base(vidPath)))
	rows, err := database.Reader.ListNodeMetadata(ctx, node.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata: %v", err)
	}
	var codecVal string
	for _, r := range rows {
		if r.Source == "ffprobe" && r.Key == "video_codec" {
			codecVal = r.Value
		}
	}
	if codecVal != "h264" {
		t.Errorf("video_codec = %q, want h264 (all rows: %+v)", codecVal, rows)
	}
}

func TestScanProbesMXF(t *testing.T) {
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
	binDir := t.TempDir()
	callLog := filepath.Join(binDir, "ffprobe-call")
	t.Setenv("PATH", binDir)
	t.Setenv("FFPROBE_CALL_LOG", callLog)
	if err := os.WriteFile(filepath.Join(binDir, "ffprobe"), []byte(`#!/bin/sh
for arg do path="$arg"; done
printf '%s' "$path" > "$FFPROBE_CALL_LOG"
printf '%s\n' '{"format":{"format_name":"mxf"}}'
`), 0o755); err != nil {
		t.Fatal(err)
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "camera.MXF")
	writeFile(t, path, "camera original video fixture")

	database := openTestDB(t)
	locationID := seedPipelineLocation(t, database, root)
	deps := scanTestDeps(t, database, root, locationID)
	loc := storage.Location{ID: locationID, Name: "test-export", RootPath: root, Tier: "TIER2_EXPORTS"}

	jobID, err := RunScan(context.Background(), deps, loc)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}
	if job := waitJobDone(t, database, jobID); job.State != "COMPLETED" {
		t.Fatalf("scan job state = %q (last_error=%v)", job.State, job.LastError)
	}

	call, err := os.ReadFile(callLog)
	if err != nil {
		t.Fatalf("read fake ffprobe call: %v", err)
	}
	if string(call) != path {
		t.Errorf("ffprobe path = %q, want %q", call, path)
	}
}

// TestScanVideoCaptureTimeAndOverwriteOnDiffer covers both pipeline acceptance
// criteria for video capture time:
//  1. Scanning a video through RunScan -> Commit with a fake exiftool row sets
//     media_nodes.captured_at_unix and persists internal:capture_time_source
//     under source='internal' in node_metadata.
//  2. A node scanned earlier with NULL captured_at_unix gets it filled (along
//     with internal:capture_time_source) on the next scan pass via
//     overwrite-on-differ.
func TestScanVideoCaptureTimeAndOverwriteOnDiffer(t *testing.T) {
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
	binDir := t.TempDir()
	jsonPath := filepath.Join(binDir, "exiftool.json")
	exiftoolScript := filepath.Join(binDir, "exiftool")
	scriptBody := "#!/bin/sh\ncat \"" + jsonPath + "\"\n"
	if err := os.WriteFile(exiftoolScript, []byte(scriptBody), 0o755); err != nil {
		t.Fatalf("write fake exiftool: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	videoPath := filepath.Join(resolvedRoot, "DJI_20260812162000_0038_D.MP4")
	writeFile(t, videoPath, "fake mp4 payload")

	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	deps.Prober = probe.New()
	if !deps.Prober.HasExiftool() {
		t.Fatal("expected fake exiftool on PATH")
	}
	location := storage.Location{ID: locationID, Name: "video-scan", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}

	// Pass 1: zero QuickTime:CreateDate -> captured_at_unix must remain NULL.
	if err := os.WriteFile(jsonPath, []byte(`[{"QuickTime:CreateDate":"0000:00:00 00:00:00"}]`), 0o644); err != nil {
		t.Fatalf("write pass-1 exiftool json: %v", err)
	}
	job1, err := RunScan(ctx, deps, location)
	if err != nil {
		t.Fatalf("RunScan pass 1: %v", err)
	}
	if res := waitJobDone(t, database, job1); res.State != "COMPLETED" {
		t.Fatalf("pass 1 state = %q, want COMPLETED (err=%v)", res.State, res.LastError)
	}

	node, err := database.Reader.GetLiveNodeByPath(ctx, videoPath)
	if err != nil {
		t.Fatalf("GetLiveNodeByPath pass 1: %v", err)
	}
	if node.CapturedAtUnix.Valid {
		t.Fatalf("pass 1 captured_at_unix = %+v, want NULL", node.CapturedAtUnix)
	}

	// Pass 2: valid QuickTime:CreateDate -> overwrite-on-differ fills both
	// captured_at_unix and node_metadata(internal:capture_time_source).
	if err := os.WriteFile(jsonPath, []byte(`[{"QuickTime:CreateDate":"2026:08:12 08:20:00","QuickTime:Encoder":"DJI NEO2"}]`), 0o644); err != nil {
		t.Fatalf("write pass-2 exiftool json: %v", err)
	}
	job2, err := RunScan(ctx, deps, location)
	if err != nil {
		t.Fatalf("RunScan pass 2: %v", err)
	}
	if res := waitJobDone(t, database, job2); res.State != "COMPLETED" {
		t.Fatalf("pass 2 state = %q, want COMPLETED (err=%v)", res.State, res.LastError)
	}

	node, err = database.Reader.GetLiveNodeByPath(ctx, videoPath)
	if err != nil {
		t.Fatalf("GetLiveNodeByPath pass 2: %v", err)
	}
	wantUnix := time.Date(2026, 8, 12, 8, 20, 0, 0, time.UTC).Unix()
	if !node.CapturedAtUnix.Valid || node.CapturedAtUnix.Int64 != wantUnix {
		t.Fatalf("pass 2 captured_at_unix = %+v, want %d", node.CapturedAtUnix, wantUnix)
	}

	meta, err := database.Reader.ListNodeMetadata(ctx, node.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata: %v", err)
	}
	foundSource := ""
	for _, m := range meta {
		if m.Source == "internal" && m.Key == "internal:capture_time_source" {
			foundSource = m.Value
		}
	}
	if foundSource != probe.CaptureSourceQuickTimeUTC {
		t.Errorf("internal:capture_time_source = %q, want %q", foundSource, probe.CaptureSourceQuickTimeUTC)
	}
}

func TestVideoPerceptualHashInScan(t *testing.T) {
	t.Parallel()
	ffmpeg := requireTool(t, "ffmpeg")
	requireTool(t, "ffprobe")

	database := openTestDB(t)
	ctx := context.Background()

	root := t.TempDir()
	origPath := filepath.Join(root, "clip.mp4")
	reencPath := filepath.Join(root, "clip_reencoded.mp4")

	gen := exec.Command(ffmpeg, "-v", "error", "-y",
		"-f", "lavfi", "-i", "testsrc=size=320x240:rate=10:duration=2",
		"-pix_fmt", "yuv420p", origPath,
	)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg generate clip.mp4: %v (%s)", err, string(out))
	}

	reenc := exec.Command(ffmpeg, "-v", "error", "-y",
		"-i", origPath,
		"-c:v", "libx264", "-crf", "28", "-preset", "ultrafast",
		"-pix_fmt", "yuv420p", reencPath,
	)
	if out, err := reenc.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg re-encode clip_reencoded.mp4: %v (%s)", err, string(out))
	}

	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	loc := storage.Location{ID: locationID, Name: "test-video-phash", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}

	jobID, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}
	if job := waitJobDone(t, database, jobID); job.State != "COMPLETED" {
		t.Fatalf("scan job state = %q (last_error=%v)", job.State, job.LastError)
	}

	origNode := mustGetLiveNode(t, database, filepath.Join(resolvedRoot, "clip.mp4"))
	reencNode := mustGetLiveNode(t, database, filepath.Join(resolvedRoot, "clip_reencoded.mp4"))
	if !origNode.Phash.Valid || origNode.Phash.Int64 == 0 {
		t.Fatalf("origNode.Phash = %+v, want valid non-zero pHash", origNode.Phash)
	}
	if !reencNode.Phash.Valid || reencNode.Phash.Int64 == 0 {
		t.Fatalf("reencNode.Phash = %+v, want valid non-zero pHash", reencNode.Phash)
	}

	dist := hashing.HammingDistance(origNode.Phash.Int64, reencNode.Phash.Int64)
	if dist > 10 {
		t.Errorf("HammingDistance(orig, reencoded) = %d, want <= 10", dist)
	}

	meta, err := database.Reader.ListNodeMetadata(ctx, origNode.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata: %v", err)
	}
	var phashSource string
	for _, m := range meta {
		if m.Source == "internal" && m.Key == probe.PHashSourceMetadataKey {
			phashSource = m.Value
		}
	}
	if !strings.HasPrefix(phashSource, "video_frame@") {
		t.Errorf("%s = %q, want prefix video_frame@", probe.PHashSourceMetadataKey, phashSource)
	}
}

func TestVideoPerceptualHashSkipsUnchangedOnRescan(t *testing.T) {
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
	ffmpeg := requireTool(t, "ffmpeg")

	database := openTestDB(t)
	ctx := context.Background()

	root := t.TempDir()
	videoPath := filepath.Join(root, "clip.mp4")
	gen := exec.Command(ffmpeg, "-v", "error", "-y",
		"-f", "lavfi", "-i", "testsrc=size=320x240:rate=10:duration=2",
		"-pix_fmt", "yuv420p", videoPath,
	)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg generate clip.mp4: %v (%s)", err, string(out))
	}

	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	loc := storage.Location{ID: locationID, Name: "test-video-phash-rescan", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}

	// Pass 1: initial full scan computes the video pHash.
	job1, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan pass 1: %v", err)
	}
	if job := waitJobDone(t, database, job1); job.State != "COMPLETED" {
		t.Fatalf("pass 1 state = %q (last_error=%v)", job.State, job.LastError)
	}

	node1 := mustGetLiveNode(t, database, filepath.Join(resolvedRoot, "clip.mp4"))
	if !node1.Phash.Valid {
		t.Fatal("pass 1 node.Phash.Valid = false, want true")
	}

	// Pass 2: full scan with a fake ffmpeg on PATH that records any invocation.
	// Because the file is unchanged, processFile must skip ExtractVideoPHash.
	fakeBin := t.TempDir()
	marker := filepath.Join(fakeBin, "ffmpeg-called")
	fakeFFmpeg := filepath.Join(fakeBin, "ffmpeg")
	script := fmt.Sprintf("#!/bin/sh\ntouch %q\nexit 1\n", marker)
	if err := os.WriteFile(fakeFFmpeg, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake ffmpeg: %v", err)
	}
	t.Setenv("PATH", fakeBin)
	deps.Prober = probe.New()

	job2, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan pass 2: %v", err)
	}
	if job := waitJobDone(t, database, job2); job.State != "COMPLETED" {
		t.Fatalf("pass 2 state = %q (last_error=%v)", job.State, job.LastError)
	}

	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("fake ffmpeg was invoked on unchanged video rescan (marker stat err=%v)", err)
	}

	node2 := mustGetLiveNode(t, database, filepath.Join(resolvedRoot, "clip.mp4"))
	if !node2.Phash.Valid || node2.Phash.Int64 != node1.Phash.Int64 {
		t.Errorf("pass 2 Phash = %+v, want %+v", node2.Phash, node1.Phash)
	}
}

func TestVideoPerceptualHashUnavailableSkipsRescan(t *testing.T) {
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
	ffmpeg := requireTool(t, "ffmpeg")

	database := openTestDB(t)
	ctx := context.Background()

	root := t.TempDir()
	videoPath := filepath.Join(root, "black.mp4")
	gen := exec.Command(ffmpeg, "-v", "error", "-y",
		"-f", "lavfi", "-i", "color=c=black:size=64x64:rate=10:duration=2",
		"-pix_fmt", "yuv420p", videoPath,
	)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg generate black.mp4: %v (%s)", err, string(out))
	}

	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	loc := storage.Location{ID: locationID, Name: "test-video-phash-unavail", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false}

	// Pass 1: uniform-only video yields no pHash and records unavailable marker.
	job1, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan pass 1: %v", err)
	}
	if job := waitJobDone(t, database, job1); job.State != "COMPLETED" {
		t.Fatalf("pass 1 state = %q (last_error=%v)", job.State, job.LastError)
	}

	node1 := mustGetLiveNode(t, database, filepath.Join(resolvedRoot, "black.mp4"))
	if node1.Phash.Valid {
		t.Fatalf("pass 1 node.Phash.Valid = true (%d), want false for uniform black video", node1.Phash.Int64)
	}
	src, err := database.Reader.GetNodeMetadataValue(ctx, sqlcgen.GetNodeMetadataValueParams{
		NodeID: node1.ID,
		Source: "internal",
		Key:    probe.PHashSourceMetadataKey,
	})
	if err != nil {
		t.Fatalf("GetNodeMetadataValue: %v", err)
	}
	if src != probe.PHashSourceUnavailable {
		t.Errorf("%s = %q, want %q", probe.PHashSourceMetadataKey, src, probe.PHashSourceUnavailable)
	}

	// Pass 2: unchanged size/mtime must not re-invoke ffmpeg.
	fakeBin := t.TempDir()
	marker := filepath.Join(fakeBin, "ffmpeg-called")
	fakeFFmpeg := filepath.Join(fakeBin, "ffmpeg")
	script := fmt.Sprintf("#!/bin/sh\ntouch %q\nexit 1\n", marker)
	if err := os.WriteFile(fakeFFmpeg, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake ffmpeg: %v", err)
	}
	t.Setenv("PATH", fakeBin)
	deps.Prober = probe.New()

	job2, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan pass 2: %v", err)
	}
	if job := waitJobDone(t, database, job2); job.State != "COMPLETED" {
		t.Fatalf("pass 2 state = %q (last_error=%v)", job.State, job.LastError)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("fake ffmpeg was invoked on unchanged unavailable video rescan (marker stat err=%v)", err)
	}
}
