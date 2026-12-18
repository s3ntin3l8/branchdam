package pipeline

import (
	"context"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/probe"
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
			displayState{"READY", "7", "READY"}},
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
				`UPDATE media_nodes SET thumb_state='READY', thumb_version='7', preview_clip_state=?, preview_clip_version='3' WHERE id = (SELECT id FROM media_nodes WHERE file_path=? AND lifecycle_state IN ('ACTIVE','HIDDEN'))`,
				tc.clip, path); err != nil {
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
