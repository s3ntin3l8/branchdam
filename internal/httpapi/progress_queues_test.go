package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/workers"
)

// TestProgressAndJobsExposePerStageQueueDepth is the acceptance test for
// exposing both ingest stages' queue depth: /api/v1/progress and
// /api/v1/jobs each carry the hash pool's and the probe pool's depth.
func TestProgressAndJobsExposePerStageQueueDepth(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	probePool := workers.New[string](3, 32)
	probePool.Run(ctx)
	srv.probePool = probePool

	type stageDepth struct {
		Queued   int `json:"queued"`
		InFlight int `json:"inFlight"`
		Capacity int `json:"capacity"`
		Workers  int `json:"workers"`
	}
	type queuesBody struct {
		Queues *struct {
			Hash  stageDepth `json:"hash"`
			Probe stageDepth `json:"probe"`
		} `json:"queues"`
	}

	for _, path := range []string{"/api/v1/progress", "/api/v1/jobs"} {
		rr := doJSON(t, srv.Handler(), http.MethodGet, path, nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s: status = %d, body = %s", path, rr.Code, rr.Body.String())
		}
		var body queuesBody
		if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
			t.Fatalf("GET %s: decode: %v", path, err)
		}
		if body.Queues == nil {
			t.Fatalf("GET %s: queues missing from body %s", path, rr.Body.String())
		}
		if got := body.Queues.Hash.Workers; got != 2 {
			t.Errorf("GET %s: queues.hash.workers = %d, want 2 (fullTestServer's hash pool)", path, got)
		}
		if got := body.Queues.Hash.Capacity; got != 16 {
			t.Errorf("GET %s: queues.hash.capacity = %d, want 16", path, got)
		}
		if got := body.Queues.Probe.Workers; got != 3 {
			t.Errorf("GET %s: queues.probe.workers = %d, want 3", path, got)
		}
		if got := body.Queues.Probe.Capacity; got != 32 {
			t.Errorf("GET %s: queues.probe.capacity = %d, want 32", path, got)
		}
	}
}
