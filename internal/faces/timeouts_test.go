package faces

import (
	"context"
	"database/sql"
	"errors"
	"image"
	"strings"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/testutil"
	"github.com/s3ntin3l8/branchdam/internal/testutil/framestest"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
)

var blockingCalls = []struct{ call, ext, reason string }{
	{"duration", ".mp4", "probe: timed out after"},
	{"frame", ".mp4", "extract frame at"},
	{"still", ".jpg", "decode still: timed out after"},
}

func TestHungMediaCallFailsTheScan(t *testing.T) {
	short := SourceTimeouts{Probe: 50 * time.Millisecond, Frame: 50 * time.Millisecond, Decode: 50 * time.Millisecond}
	for _, tc := range blockingCalls {
		t.Run(tc.call, func(t *testing.T) {
			e := newEnv(t)
			id, _ := e.node(tc.ext, e.locID, []int{1})
			w := e.worker(WithFrameSource(framestest.BlockingFrames{Block: tc.call}), WithSourceTimeouts(short))
			ctx, cancel := context.WithTimeout(context.Background(), testutil.Timeout(t, 10*time.Second))
			defer cancel()
			s, err := w.Run(ctx)
			if err != nil || s.Failed != 1 {
				t.Fatalf("run = %+v, %v", s, err)
			}
			st := e.scanState(id)
			if st.State != "FAILED" || st.Attempts != 1 || !strings.Contains(st.Reason, tc.reason) || !strings.Contains(st.Reason, "timed out") {
				t.Fatalf("state = %+v", st)
			}
		})
	}
}

func TestShutdownDuringMediaCallRecordsNothing(t *testing.T) {
	for _, tc := range blockingCalls {
		t.Run(tc.call, func(t *testing.T) {
			e := newEnv(t)
			id, _ := e.node(tc.ext, e.locID, []int{1})
			started := make(chan struct{}, 1)
			w := e.worker(WithFrameSource(framestest.BlockingFrames{Block: tc.call, Started: started}))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go func() {
				<-started
				cancel()
			}()
			if _, err := w.Run(ctx); !errors.Is(err, context.Canceled) {
				t.Fatalf("run err = %v", err)
			}
			if st, err := e.db.Reader.GetFaceScanState(context.Background(), id); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("shutdown recorded %+v, %v", st, err)
			}
		})
	}
}

// lateStill returns an image only after its budget has run out.
type lateStill struct{ framestest.BlockingFrames }

func (lateStill) Still(ctx context.Context, _ string, maxPx int) (thumbs.Still, error) {
	<-ctx.Done()
	return thumbs.Still{Image: image.NewRGBA(image.Rect(0, 0, 4, 4))}, nil
}

func TestStillDecodedAfterTheBudgetIsRefused(t *testing.T) {
	still, err := SourceTimeouts{Decode: time.Millisecond}.Still(context.Background(), lateStill{}, "a.heic", 1600)
	if still.Image != nil || err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("Still = %v, %v", still, err)
	}
}
