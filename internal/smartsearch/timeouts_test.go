package smartsearch

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/faces"
	"github.com/s3ntin3l8/branchdam/internal/testutil"
	"github.com/s3ntin3l8/branchdam/internal/testutil/framestest"
)

var blockingCalls = []struct{ call, name, reason string }{
	{"duration", "a.mp4", "probe: timed out after"},
	{"frame", "a.mp4", "extract frame at"},
	{"still", "a.png", "decode still: timed out after"},
}

func TestHungMediaCallFailsTheScan(t *testing.T) {
	timeouts := faces.SourceTimeouts{Probe: 50 * time.Millisecond, Frame: 50 * time.Millisecond, Decode: 50 * time.Millisecond}
	for _, tc := range blockingCalls {
		t.Run(tc.call, func(t *testing.T) {
			e := newEnv(t)
			path := filepath.Join(e.root, "archive", tc.name)
			src := framestest.BlockingFrames{Block: tc.call}
			writePNG(t, path)
			id := e.node(path, e.locID)
			w := NewWorker(e.db, nil, nil, nil, e.idx, e.config, 1, nil, WithFrameSource(src), WithSourceTimeouts(timeouts))
			ctx, cancel := context.WithTimeout(context.Background(), testutil.Timeout(t, 10*time.Second))
			defer cancel()
			s, err := w.Run(ctx)
			if err != nil || s.Failed != 1 {
				t.Fatalf("run = %+v, %v", s, err)
			}
			st := e.states()[id]
			if st.State != "FAILED" || st.Attempts != 1 || !strings.Contains(st.Reason, tc.reason) || !strings.Contains(st.Reason, "timed out") {
				t.Fatalf("state = %+v", st)
			}
		})
	}
}

func TestShutdownDuringMediaCallRecordsNothing(t *testing.T) {
	timeouts := faces.SourceTimeouts{}
	for _, tc := range blockingCalls {
		t.Run(tc.call, func(t *testing.T) {
			e := newEnv(t)
			path := filepath.Join(e.root, "archive", tc.name)
			started := make(chan struct{}, 1)
			src := framestest.BlockingFrames{Block: tc.call, Started: started}
			writePNG(t, path)
			id := e.node(path, e.locID)
			w := NewWorker(e.db, nil, nil, nil, e.idx, e.config, 1, nil, WithFrameSource(src), WithSourceTimeouts(timeouts))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go func() {
				<-started
				cancel()
			}()
			if _, err := w.Run(ctx); !errors.Is(err, context.Canceled) {
				t.Fatalf("run err = %v", err)
			}
			if st, ok := e.states()[id]; ok {
				t.Fatalf("shutdown recorded %+v", st)
			}
		})
	}
}
