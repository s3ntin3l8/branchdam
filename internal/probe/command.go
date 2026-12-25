package probe

import (
	"context"
	"os/exec"
	"time"
)

const (
	// ProbeTimeout is the budget for one ffprobe read, shared by the scan
	// path and the background workers.
	ProbeTimeout = 30 * time.Second
	// toolWaitDelay closes a child's pipes if it outlives the kill.
	toolWaitDelay = 10 * time.Second
)

// command builds a one-shot ffmpeg or ffprobe process that is killed when
// ctx ends and whose pipes cannot keep Run waiting long after that.
func (p *Prober) command(ctx context.Context, path string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.WaitDelay = toolWaitDelay
	if p.onCommand != nil {
		p.onCommand(cmd)
	}
	return cmd
}
