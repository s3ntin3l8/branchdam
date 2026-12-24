package pipeline

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
)

type displayState struct {
	thumbState, thumbVersion, clipState string
}

func readDisplayState(t *testing.T, database *db.DB, path string) displayState {
	t.Helper()
	n := mustGetLiveNode(t, database, path)
	return displayState{n.ThumbState, n.ThumbVersion, n.PreviewClipState}
}

func displayResult(path, profile, transfer string) Result {
	return Result{
		Path: path, FileName: "clip.mp4", FileExt: "mp4", Size: 50,
		ModTime: time.Unix(1700000000, 0), FastHash: "abababababababab",
		FFProbe: &probe.FFProbeResult{VideoCodec: "hevc", ColorTransfer: transfer, ColorProfile: profile},
	}
}

// A re-read that changes internal:color_profile or ffprobe:hdr resets the
// thumbnail and READY preview clip; an unchanged re-read and a NONE clip are
// left alone.
func TestReReadRegeneratesThumbnailOnDisplayChange(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		first, next Result
		clip        string
		want        displayState
	}{
		{"colour profile appears", displayResult("/x/a.mp4", "", ""), displayResult("/x/a.mp4", "dlog_m", ""), "READY",
			displayState{"PENDING", "", "PENDING"}},
		{"hdr none to hlg", displayResult("/x/b.mp4", "", ""), displayResult("/x/b.mp4", "", "arib-std-b67"), "READY",
			displayState{"PENDING", "", "PENDING"}},
		{"unchanged", displayResult("/x/c.mp4", "dlog_m", "arib-std-b67"), displayResult("/x/c.mp4", "dlog_m", "arib-std-b67"), "READY",
			displayState{"READY", thumbs.GenerationVersion, "READY"}},
		{"clip NONE stays NONE", displayResult("/x/d.mp4", "", ""), displayResult("/x/d.mp4", "dlog_m", ""), "NONE",
			displayState{"PENDING", "", "NONE"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			database := openTestDB(t)
			ctx := context.Background()
			locationID := seedLocation(t, database, "TIER2_EXPORTS", false)
			if _, err := Commit(ctx, database, locationID, []Result{tc.first}, 0); err != nil {
				t.Fatalf("Commit insert: %v", err)
			}
			path := tc.first.Path
			if _, err := database.ExecInTx(ctx,
				`UPDATE media_nodes SET thumb_state='READY', thumb_version=?, preview_clip_state=?, preview_clip_version='3' WHERE id = (SELECT id FROM media_nodes WHERE file_path=? AND lifecycle_state IN ('ACTIVE','HIDDEN'))`,
				thumbs.GenerationVersion, tc.clip, path); err != nil {
				t.Fatalf("seed states: %v", err)
			}
			stats, err := Commit(ctx, database, locationID, []Result{tc.next}, 0)
			if err != nil {
				t.Fatalf("Commit re-read: %v", err)
			}
			if stats.Touched != 1 {
				t.Fatalf("stats = %+v, want Touched=1", stats)
			}
			if got := readDisplayState(t, database, path); got != tc.want {
				t.Errorf("state = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// The differential sweep path: a stale probe_fingerprint re-submits the file,
// the re-probe returns a colour profile, and reconcileAllMetadata resets the
// thumbnail and READY preview clip.
func TestSweepReprobeRegeneratesThumbnailOnColourProfile(t *testing.T) {
	t.Parallel()
	database := openTestDB(t)
	ctx := context.Background()
	root := t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	locationID := seedTier3Location(t, database, root)
	deps := tier3ScanTestDeps(t, database, root, locationID)
	// A zero Prober still yields a non-empty fingerprint, so a node with an
	// empty one is stale.
	deps.Prober = &probe.Prober{}
	profile := ""
	deps.hashFn = func(ctx context.Context, d ScanDeps, loc storage.Location, rec indexer.Record) (*Result, error) {
		r, err := hashFile(ctx, d, loc, rec, false)
		if err != nil {
			return nil, err
		}
		r.FFProbe = &probe.FFProbeResult{VideoCodec: "hevc", ColorProfile: profile}
		return r, nil
	}
	loc := storage.Location{ID: locationID, Name: "test-tier3", RootPath: root, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: true}
	path := filepath.Join(root, "clip.mp4")
	writeFile(t, path, "dummy video bytes")

	scanID, err := RunScan(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}
	if job := waitJobDone(t, database, scanID); job.State != "COMPLETED" {
		t.Fatalf("scan state = %q (last_error=%v)", job.State, job.LastError)
	}
	node := mustGetLiveNode(t, database, path)
	if _, err := database.ExecInTx(ctx,
		`UPDATE media_nodes SET thumb_state='READY', thumb_version=?, preview_clip_state='READY', preview_clip_version=? WHERE id=?`,
		thumbs.GenerationVersion, thumbs.PreviewClipVersion, node.ID); err != nil {
		t.Fatalf("seed states: %v", err)
	}
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.UpdateMediaNodeProbeFingerprint(ctx, sqlcgen.UpdateMediaNodeProbeFingerprintParams{ID: node.ID, ProbeFingerprint: ""})
	}); err != nil {
		t.Fatalf("stale fingerprint: %v", err)
	}

	profile = "dlog_m"
	sweepID, err := RunSweep(ctx, deps, loc)
	if err != nil {
		t.Fatalf("RunSweep: %v", err)
	}
	if job := waitJobDone(t, database, sweepID); job.State != "COMPLETED" {
		t.Fatalf("sweep state = %q (last_error=%v)", job.State, job.LastError)
	}

	if got, want := readDisplayState(t, database, path), (displayState{"PENDING", "", "PENDING"}); got != want {
		t.Errorf("state = %+v, want %+v", got, want)
	}
	if v := mustGetLiveNode(t, database, path).PreviewClipVersion; v != "" {
		t.Errorf("preview_clip_version = %q, want cleared", v)
	}
	rows, err := database.Reader.ListNodeMetadata(ctx, node.ID)
	if err != nil {
		t.Fatalf("ListNodeMetadata: %v", err)
	}
	found := false
	for _, row := range rows {
		if row.Source == "internal" && row.Key == probe.ColorProfileMetadataKey && row.Value == "dlog_m" {
			found = true
		}
	}
	if !found {
		t.Errorf("internal:color_profile=dlog_m row not written")
	}
}
