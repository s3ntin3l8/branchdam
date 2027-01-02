package pipeline

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// TestProjectSidecarScanIntegration verifies end-to-end scanner pipeline
// integration with ProjectSidecarResolver, ensuring that scanning a storage
// location containing project sidecars (.dam.json, .edl) automatically resolves
// and persists PROJECT_SIDECAR edges into the database.
func TestProjectSidecarScanIntegration(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("eval symlinks root: %v", err)
	}

	mediaDir := filepath.Join(resolvedRoot, "01_media")
	projDir := filepath.Join(resolvedRoot, "projects")

	if err := os.MkdirAll(mediaDir, 0755); err != nil {
		t.Fatalf("mkdir media: %v", err)
	}
	if err := os.MkdirAll(projDir, 0755); err != nil {
		t.Fatalf("mkdir projects: %v", err)
	}

	mediaPath := filepath.Join(mediaDir, "A001_C001.mov")
	damJsonPath := filepath.Join(projDir, "project.dam.json")
	edlPath := filepath.Join(projDir, "timeline.edl")

	writeFile(t, mediaPath, "raw video payload")
	damJsonContent := `{"version":"1.0","project_name":"Test","media_references":[{"raw_path":"../01_media/A001_C001.mov","role":"media"}]}`
	writeFile(t, damJsonPath, damJsonContent)

	edlContent := "TITLE: TEST\n* FROM CLIP WITH TRANSFER: ../01_media/A001_C001.mov\n"
	writeFile(t, edlPath, edlContent)

	database := openTestDB(t)
	ctx := context.Background()

	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)

	sidecarResolver := graph.NewProjectSidecarResolver(nil, deps.Guard)
	deps.Engine = graph.NewEngine(database, nil, sidecarResolver)

	location := storage.Location{
		ID:       locationID,
		Name:     "test-sidecar-scan",
		RootPath: resolvedRoot,
		Tier:     "PROJECTS",
		ReadOnly: false,
	}

	jobID, err := RunScan(ctx, deps, location)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}

	job := waitJobDone(t, database, jobID)
	if job.State != "COMPLETED" {
		t.Fatalf("scan job state = %q, want COMPLETED (last_error=%v)", job.State, job.LastError)
	}
	if job.EdgesCreated != 2 {
		t.Fatalf("job.EdgesCreated = %d, want 2 PROJECT_SIDECAR edges (.dam.json and .edl)", job.EdgesCreated)
	}

	// Verify edges in database
	mediaNode, err := database.Reader.GetLiveNodeByPath(ctx, filepath.Join(resolvedRoot, "01_media", "A001_C001.mov"))
	if err != nil {
		t.Fatalf("GetLiveNodeByPath media: %v", err)
	}

	children, err := database.Reader.ListEdgesBySource(ctx, mediaNode.ID)
	if err != nil {
		t.Fatalf("ListEdgesBySource: %v", err)
	}

	if len(children) != 2 {
		t.Fatalf("expected 2 child edges for media node, got %d", len(children))
	}

	for _, edge := range children {
		if edge.RelationshipType != "PROJECT_SIDECAR" || edge.Confidence != 1.00 {
			t.Errorf("unexpected edge properties: %+v", edge)
		}
	}
}

// TestSidecarEdgeRetriedAfterLateMediaCommit backs #169: a project-sidecar
// node committed in an earlier batch than the media node it references
// can't resolve that reference within its own batch -- the target genuinely
// isn't in the DB yet, so ProjectSidecarResolver.resolveReference's lookup
// fails and the candidate is silently dropped (see resolvers.go). Real
// ticker-driven batch timing doesn't reliably reproduce this split (that's
// exactly why TestProjectSidecarScanIntegration alone never pinned it
// down), so this test forces it deterministically: deps.WalkFn emits the
// sidecar record, blocks until it's actually visible in the DB (proof its
// batch's Commit, and so its own first-attempt resolveEdgesForBatch call,
// already ran and already failed to resolve the reference), and only then
// emits the media record. The two can then never land in the same
// drainAndCommit batch. runScan's end-of-scan sidecar retry is what's
// expected to catch the edge that first attempt missed; deleting that
// retry block makes this test fail (job.EdgesCreated stays 0), which is
// what actually distinguishes this test from one that merely re-tests
// resolveNodeEdges/resolveEdgesForBatch's own correctness.
func TestSidecarEdgeRetriedAfterLateMediaCommit(t *testing.T) {
	// Serial: relies on sleeps and wall-clock limits.
	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("eval symlinks root: %v", err)
	}

	mediaDir := filepath.Join(resolvedRoot, "01_media")
	projDir := filepath.Join(resolvedRoot, "projects")
	if err := os.MkdirAll(mediaDir, 0755); err != nil {
		t.Fatalf("mkdir media: %v", err)
	}
	if err := os.MkdirAll(projDir, 0755); err != nil {
		t.Fatalf("mkdir projects: %v", err)
	}

	mediaPath := filepath.Join(mediaDir, "A001_C001.mov")
	damJSONPath := filepath.Join(projDir, "project.dam.json")
	writeFile(t, mediaPath, "raw video payload")
	writeFile(t, damJSONPath, `{"version":"1.0","project_name":"Test","media_references":[{"raw_path":"../01_media/A001_C001.mov","role":"media"}]}`)

	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	deps.Engine = graph.NewEngine(database, nil, graph.NewProjectSidecarResolver(nil, deps.Guard))

	deps.WalkFn = func(ctx context.Context, root string, onFile func(indexer.Record) error, _ func(string, bool, error)) error {
		sidecarInfo, err := os.Stat(damJSONPath)
		if err != nil {
			return err
		}
		if err := onFile(indexer.Record{Path: damJSONPath, Size: sidecarInfo.Size(), ModTime: sidecarInfo.ModTime()}); err != nil {
			return err
		}

		deadline := time.Now().Add(5 * time.Second)
		visible := false
		for time.Now().Before(deadline) {
			if _, err := database.Reader.GetLiveNodeByPath(ctx, damJSONPath); err == nil {
				visible = true
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if !visible {
			// Fail loudly rather than falling through to emit the media
			// record anyway: silently proceeding here would let both
			// records land in the same drainAndCommit batch, same-batch
			// resolution would succeed independent of the #169 retry fix,
			// and the test would pass without ever forcing the two-batch
			// split it exists to force.
			return fmt.Errorf("sidecar node never became visible in the DB; the two-batch split was not forced")
		}

		mediaInfo, err := os.Stat(mediaPath)
		if err != nil {
			return err
		}
		return onFile(indexer.Record{Path: mediaPath, Size: mediaInfo.Size(), ModTime: mediaInfo.ModTime()})
	}

	location := storage.Location{
		ID: locationID, Name: "test-sidecar-race", RootPath: resolvedRoot,
		Tier: "PROJECTS", ReadOnly: false,
	}

	jobID, err := RunScan(ctx, deps, location)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}

	job := waitJobDone(t, database, jobID)
	if job.State != "COMPLETED" {
		t.Fatalf("scan job state = %q, want COMPLETED (last_error=%v)", job.State, job.LastError)
	}
	if job.EdgesCreated != 1 {
		t.Fatalf("job.EdgesCreated = %d, want 1 (the sidecar was committed in an earlier batch than the media node it references)", job.EdgesCreated)
	}

	mediaNode, err := database.Reader.GetLiveNodeByPath(ctx, mediaPath)
	if err != nil {
		t.Fatalf("GetLiveNodeByPath media: %v", err)
	}
	children, err := database.Reader.ListEdgesBySource(ctx, mediaNode.ID)
	if err != nil {
		t.Fatalf("ListEdgesBySource: %v", err)
	}
	if len(children) != 1 || children[0].RelationshipType != "PROJECT_SIDECAR" {
		t.Fatalf("children = %+v, want exactly one PROJECT_SIDECAR edge", children)
	}

	// The sidecar's WalkFn-forced wait shouldn't cost it its liveness: the
	// MISSING sweep compares last_seen_at against the job's startedAt, not
	// against wall-clock time elapsed mid-scan, so the sidecar node (seen
	// and committed well before this scan's sweep runs) must still be
	// ACTIVE, not swept -- GetLiveNodeByPath returns an error for a MISSING
	// node, so this would fail loudly rather than silently passing on a
	// stale edge row (edges are never deleted, so ListEdgesBySource above
	// can't distinguish "live sidecar" from "sidecar swept to MISSING").
	if _, err := database.Reader.GetLiveNodeByPath(ctx, damJSONPath); err != nil {
		t.Errorf("GetLiveNodeByPath sidecar: %v (sidecar should still be ACTIVE, not swept to MISSING)", err)
	}
}

// TestSidecarPartialResolutionRetriedWithoutDoubleCounting backs #169's
// design choice to retry every sidecar path unconditionally, not just the
// ones whose first attempt resolved zero edges (see the comment at the
// runScan retry block in scan.go): a sidecar can reference more than one
// media node, and only some of those references may still be unresolved
// when its own batch runs. This drives a sidecar with two references
// through three forced batches -- media A, then the sidecar (which can
// resolve only the media-A reference), then media B, later -- and asserts
// exactly 2 edges land with no double count of the one that already
// resolved in-batch (ResolveAndCommit's MediaEdgeExists-gated created++ is
// what's supposed to prevent that).
func TestSidecarPartialResolutionRetriedWithoutDoubleCounting(t *testing.T) {
	// Serial: relies on sleeps and wall-clock limits.
	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("eval symlinks root: %v", err)
	}

	mediaDir := filepath.Join(resolvedRoot, "01_media")
	projDir := filepath.Join(resolvedRoot, "projects")
	if err := os.MkdirAll(mediaDir, 0755); err != nil {
		t.Fatalf("mkdir media: %v", err)
	}
	if err := os.MkdirAll(projDir, 0755); err != nil {
		t.Fatalf("mkdir projects: %v", err)
	}

	mediaAPath := filepath.Join(mediaDir, "A001_C001.mov")
	mediaBPath := filepath.Join(mediaDir, "A001_C002.mov")
	damJSONPath := filepath.Join(projDir, "project.dam.json")
	writeFile(t, mediaAPath, "raw video payload A")
	writeFile(t, mediaBPath, "raw video payload B")
	writeFile(t, damJSONPath, `{"version":"1.0","project_name":"Test","media_references":[{"raw_path":"../01_media/A001_C001.mov","role":"media"},{"raw_path":"../01_media/A001_C002.mov","role":"media"}]}`)

	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	deps.Engine = graph.NewEngine(database, nil, graph.NewProjectSidecarResolver(nil, deps.Guard))

	waitVisible := func(path string) error {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := database.Reader.GetLiveNodeByPath(ctx, path); err == nil {
				return nil
			}
			time.Sleep(10 * time.Millisecond)
		}
		return fmt.Errorf("%s never became visible in the DB", path)
	}
	emit := func(onFile func(indexer.Record) error, path string) error {
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		return onFile(indexer.Record{Path: path, Size: info.Size(), ModTime: info.ModTime()})
	}

	deps.WalkFn = func(ctx context.Context, root string, onFile func(indexer.Record) error, _ func(string, bool, error)) error {
		// Batch 1: media A alone.
		if err := emit(onFile, mediaAPath); err != nil {
			return err
		}
		if err := waitVisible(mediaAPath); err != nil {
			return err
		}

		// Batch 2: the sidecar. Its first-pass resolution can find media A
		// (already committed) but not media B (not committed yet) --
		// resolving exactly one of its two references.
		if err := emit(onFile, damJSONPath); err != nil {
			return err
		}
		if err := waitVisible(damJSONPath); err != nil {
			return err
		}

		// Batch 3: media B, later. Only the end-of-scan retry can resolve
		// the sidecar's second reference against it.
		return emit(onFile, mediaBPath)
	}

	location := storage.Location{
		ID: locationID, Name: "test-sidecar-partial-race", RootPath: resolvedRoot,
		Tier: "PROJECTS", ReadOnly: false,
	}

	jobID, err := RunScan(ctx, deps, location)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}

	job := waitJobDone(t, database, jobID)
	if job.State != "COMPLETED" {
		t.Fatalf("scan job state = %q, want COMPLETED (last_error=%v)", job.State, job.LastError)
	}
	if job.EdgesCreated != 2 {
		t.Fatalf("job.EdgesCreated = %d, want 2 (one resolved in-batch against media A, one only via the #169 retry against media B -- no double count of the first)", job.EdgesCreated)
	}

	sidecarNode, err := database.Reader.GetLiveNodeByPath(ctx, damJSONPath)
	if err != nil {
		t.Fatalf("GetLiveNodeByPath sidecar: %v", err)
	}
	parents, err := database.Reader.ListEdgesByTarget(ctx, sidecarNode.ID)
	if err != nil {
		t.Fatalf("ListEdgesByTarget: %v", err)
	}
	if len(parents) != 2 {
		t.Fatalf("parents = %+v, want exactly 2 PROJECT_SIDECAR edges (one per media reference)", parents)
	}
	for _, edge := range parents {
		if edge.RelationshipType != "PROJECT_SIDECAR" || edge.Confidence != 1.00 {
			t.Errorf("unexpected edge properties: %+v", edge)
		}
	}
}

func TestRunScanResolvesXMPSidecar(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}

	rawPath := filepath.Join(resolvedRoot, "photo.arw")
	if err := os.WriteFile(rawPath, []byte("raw image data"), 0o644); err != nil {
		t.Fatalf("write raw: %v", err)
	}

	xmpPath := filepath.Join(resolvedRoot, "photo.xmp")
	xmpContent := `<x:xmpmeta xmlns:x="adobe:ns:meta/">
		<rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">
			<rdf:Description rdf:about="" xmlns:crs="http://ns.adobe.com/camera-raw-settings/1.0/"/>
		</rdf:RDF>
	</x:xmpmeta>`
	if err := os.WriteFile(xmpPath, []byte(xmpContent), 0o644); err != nil {
		t.Fatalf("write xmp: %v", err)
	}

	database := openTestDB(t)
	locationID := seedPipelineLocation(t, database, resolvedRoot)
	deps := scanTestDeps(t, database, resolvedRoot, locationID)
	deps.Engine = graph.NewEngine(database, nil, graph.NewProjectSidecarResolver(nil, deps.Guard))

	location := storage.Location{
		ID: locationID, Name: "test-xmp-scan", RootPath: resolvedRoot,
		Tier: "TIER1_LOCAL_SCRATCH", ReadOnly: false,
	}

	jobID, err := RunScan(ctx, deps, location)
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}

	job := waitJobDone(t, database, jobID)
	if job.State != "COMPLETED" {
		t.Fatalf("scan job state = %q, want COMPLETED (last_error=%v)", job.State, job.LastError)
	}

	rawNode, err := database.Reader.GetLiveNodeByPath(ctx, rawPath)
	if err != nil {
		t.Fatalf("GetLiveNodeByPath raw: %v", err)
	}
	xmpNode, err := database.Reader.GetLiveNodeByPath(ctx, xmpPath)
	if err != nil {
		t.Fatalf("GetLiveNodeByPath xmp: %v", err)
	}

	edges, err := database.Reader.ListEdgesByTarget(ctx, xmpNode.ID)
	if err != nil {
		t.Fatalf("ListEdgesByTarget: %v", err)
	}
	if len(edges) != 1 {
		t.Fatalf("edges = %+v, want exactly 1 edge pointing to xmp", edges)
	}
	if edges[0].SourceNodeID != rawNode.ID || edges[0].RelationshipType != "PROJECT_SIDECAR" || edges[0].Confidence != 1.00 {
		t.Fatalf("unexpected edge: %+v", edges[0])
	}
}
