package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/workers"
)

// TestStorageHealthReportsProbeStageAndReadLimits is the storage-health half
// of the hash/probe split: the health page must be able to tell a hashing
// bottleneck from a probing one, and show the per-location read cap the scan
// producer actually enforces. Before the split the panel read a single pool,
// so a scan whose bottleneck was the probe stage looked idle.
func TestStorageHealthReportsProbeStageAndReadLimits(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	limitedRoot := t.TempDir()
	unlimitedRoot := t.TempDir()
	var limitedID int64
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		limited, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "limited", RootPath: limitedRoot, Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		limitedID = limited.ID
		_, err = q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "unlimited", RootPath: unlimitedRoot, Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed storage locations: %v", err)
	}

	runCtx, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	probePool := workers.New[string](3, 32)
	probePool.Run(runCtx)
	srv.probePool = probePool
	srv.readLimiter = pipeline.NewReadLimiter(map[int64]int{limitedID: 2})

	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/storage-health", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/storage-health status = %d, body = %s", rr.Code, rr.Body.String())
	}

	var got struct {
		Locations []struct {
			ID                 int64 `json:"id"`
			MaxConcurrentReads int   `json:"maxConcurrentReads"`
		} `json:"locations"`
		Queues struct {
			Hash struct {
				Capacity int `json:"capacity"`
				Workers  int `json:"workers"`
			} `json:"hash"`
			Probe struct {
				Capacity int `json:"capacity"`
				Workers  int `json:"workers"`
			} `json:"probe"`
		} `json:"queues"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal storage-health: %v (%s)", err, rr.Body.String())
	}

	// The hash stage is still fullTestServer's pool (2 workers, capacity 16);
	// the probe stage is the separate pool wired above. Both use the same
	// per-stage shape as /api/v1/progress and /api/v1/jobs.
	if got.Queues.Hash.Capacity != 16 || got.Queues.Hash.Workers != 2 {
		t.Errorf("hash stage = %d capacity / %d workers, want 16 / 2",
			got.Queues.Hash.Capacity, got.Queues.Hash.Workers)
	}
	if got.Queues.Probe.Capacity != 32 || got.Queues.Probe.Workers != 3 {
		t.Errorf("probe stage = %d capacity / %d workers, want 32 / 3",
			got.Queues.Probe.Capacity, got.Queues.Probe.Workers)
	}

	limits := make(map[int64]int, len(got.Locations))
	for _, loc := range got.Locations {
		limits[loc.ID] = loc.MaxConcurrentReads
	}
	if got := limits[limitedID]; got != 2 {
		t.Errorf("limited location maxConcurrentReads = %d, want 2", got)
	}
	for id, limit := range limits {
		if id != limitedID && limit != 0 {
			t.Errorf("location %d maxConcurrentReads = %d, want 0 (unlimited)", id, limit)
		}
	}
}
