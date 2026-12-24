package pipeline

import (
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/probe/probetest"
)

// TestProbeFileHashesHEICByContainerRotation covers the scan, which hands the
// pHash step an orientation it already read instead of letting it look.
func TestProbeFileHashesHEICByContainerRotation(t *testing.T) {
	const path = "../probe/testdata/heic_grid_irot.heic"
	probetest.RequireHEIC(t, path)
	prober := probe.New()
	want, err := prober.ExtractPHashWithOrientation(t.Context(), path, 6)
	if err != nil || want == nil {
		t.Fatalf("ExtractPHashWithOrientation = %v, %v", want, err)
	}
	result := &Result{FileExt: "heic"}
	probeFile(t.Context(), ScanDeps{Prober: prober}, indexer.Record{Path: path}, result, false)
	if result.PHash == nil || *result.PHash != *want {
		t.Errorf("PHash = %v, want %x", result.PHash, *want)
	}
}
