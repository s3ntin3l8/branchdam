package probe

import (
	"context"
	"os/exec"
	"testing"
)

func TestFFmpegAndFFprobeCommandsSetWaitDelay(t *testing.T) {
	var cmds []*exec.Cmd
	p := &Prober{
		ffmpegPath:  "/nonexistent/ffmpeg",
		ffprobePath: "/nonexistent/ffprobe",
		onCommand:   func(c *exec.Cmd) { cmds = append(cmds, c) },
	}
	ctx := context.Background()
	// The binaries do not exist, so every run fails; only the command matters.
	_, _ = p.FFProbe(ctx, "clip.mp4")
	_, _ = p.ExtractVideoFrameWithTransform(ctx, "clip.mp4", 1, nil)
	_, _ = p.ExtractAudio(ctx, "clip.mp4", t.TempDir())
	_, _ = p.extractDJMDFirstPacket(ctx, "clip.mp4", 2)
	if len(cmds) != 4 {
		t.Fatalf("commands = %d, want 4", len(cmds))
	}
	for _, c := range cmds {
		if c.WaitDelay != toolWaitDelay {
			t.Errorf("%s: WaitDelay = %v, want %v", c.Path, c.WaitDelay, toolWaitDelay)
		}
	}
}
