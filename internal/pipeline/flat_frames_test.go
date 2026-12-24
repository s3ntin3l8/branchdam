package pipeline

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

type flatFrameRig struct {
	t        *testing.T
	database *db.DB
	root     string
	deps     ScanDeps
	location storage.Location
	engine   *graph.Engine
	paths    []string
}

func newFlatFrameRig(t *testing.T) *flatFrameRig {
	t.Helper()
	exiftoolDouble(t) // before scanTestDeps' probe.New() resolves exiftool
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	database := openTestDB(t)
	id := seedPipelineLocation(t, database, root)
	engine := graph.NewEngine(database, nil, graph.FilenameStemResolver{},
		graph.HeuristicSpatialTemporalResolver{}, graph.FrameSetResolver{})
	deps := scanTestDeps(t, database, root, id)
	deps.Engine = engine
	return &flatFrameRig{
		t: t, database: database, root: root, deps: deps, engine: engine,
		location: storage.Location{ID: id, Name: "test-export", RootPath: root, Tier: "TIER2_EXPORTS"},
	}
}

// shot writes a still the exiftool double reports as taken by the camera with
// this serial, seconds after noon. A serial of "model:X" stands for a camera
// of model X that records no serial.
func (r *flatFrameRig) shot(name, serial string, seconds int) {
	r.t.Helper()
	at := time.Date(2026, time.August, 10, 12, 0, 0, 0, time.UTC).Add(time.Duration(seconds) * time.Second)
	path := filepath.Join(r.root, "2026", "08", name)
	camera := "EXIF:Model=FC3582\nEXIF:SerialNumber=" + serial
	if model, ok := strings.CutPrefix(serial, "model:"); ok {
		camera = "EXIF:Model=" + model
	}
	writeFile(r.t, path, fmt.Sprintf("%s\nEXIF:DateTimeOriginal=%s\nframe %s\n",
		camera, at.Format("2006:01:02 15:04:05"), name))
	r.paths = append(r.paths, path)
}

// timelapse writes frames 0001..n, two seconds apart, with the clash suffix.
func (r *flatFrameRig) timelapse(serial, suffix string, n, start int) {
	r.t.Helper()
	for i := 1; i <= n; i++ {
		r.shot(fmt.Sprintf("TIMELAPSE_%04d%s.JPG", i, suffix), serial, start+2*(i-1))
	}
}

func (r *flatFrameRig) scan() sqlcgen.ScanJob {
	r.t.Helper()
	jobID, err := RunScan(context.Background(), r.deps, r.location)
	if err != nil {
		r.t.Fatalf("RunScan: %v", err)
	}
	job := waitJobDone(r.t, r.database, jobID)
	if job.State != "COMPLETED" || job.FilesFailed != 0 {
		r.t.Fatalf("scan job = %s, failed=%d (%v)", job.State, job.FilesFailed, job.LastError)
	}
	return job
}

func (r *flatFrameRig) edges() []sqlcgen.MediaEdge {
	r.t.Helper()
	var ids []int64
	for _, p := range r.paths {
		ids = append(ids, mustGetLiveNode(r.t, r.database, p).ID)
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		r.t.Fatalf("marshal ids: %v", err)
	}
	edges, err := r.database.Reader.ListFrameEdges(context.Background(), string(raw))
	if err != nil {
		r.t.Fatalf("ListFrameEdges: %v", err)
	}
	return edges
}

// sets maps each active set's first frame to its sorted other frames.
func (r *flatFrameRig) sets() map[string][]string {
	r.t.Helper()
	names := map[int64]string{}
	for _, p := range r.paths {
		names[mustGetLiveNode(r.t, r.database, p).ID] = filepath.Base(p)
	}
	sets := map[string][]string{}
	for _, e := range r.edges() {
		if e.IsActive == 1 && e.ReviewState != "REJECTED" {
			sets[names[e.SourceNodeID]] = append(sets[names[e.SourceNodeID]], names[e.TargetNodeID])
		}
	}
	for _, members := range sets {
		slices.Sort(members)
	}
	return sets
}

func (r *flatFrameRig) assertProposed() {
	r.t.Helper()
	for _, e := range r.edges() {
		if e.IsActive == 1 && (e.ReviewState != "NEEDS_REVIEW" || e.Confidence != 0.85 || e.Resolver != "frame_set_flat") {
			r.t.Errorf("edge %d->%d = %s %v %s, want NEEDS_REVIEW 0.85 frame_set_flat",
				e.SourceNodeID, e.TargetNodeID, e.ReviewState, e.Confidence, e.Resolver)
		}
	}
}

func assertSets(t *testing.T, got, want map[string][]string) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("sets = %v, want %v", got, want)
	}
}

var twoTimelapses = map[string][]string{
	"TIMELAPSE_0001.JPG":   {"TIMELAPSE_0002.JPG", "TIMELAPSE_0003.JPG", "TIMELAPSE_0004.JPG"},
	"TIMELAPSE_0001_1.JPG": {"TIMELAPSE_0002_1.JPG", "TIMELAPSE_0003_1.JPG", "TIMELAPSE_0004_1.JPG"},
}

func TestScanGroupsFlatTimelapsesAsSuggestions(t *testing.T) {
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
	r := newFlatFrameRig(t)
	r.timelapse("SN1", "", 4, 0)
	r.timelapse("SN1", "_1", 4, 3600)
	r.shot("IMG_0100.JPG", "SN1", 3) // a normal photo in the middle of the first
	r.scan()

	assertSets(t, r.sets(), twoTimelapses)
	r.assertProposed()
}

func TestScanSeparatesFlatFramesByCamera(t *testing.T) {
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
	r := newFlatFrameRig(t)
	r.timelapse("SN1", "", 3, 0)
	r.timelapse("SN2", "_1", 3, 1)
	r.scan()

	assertSets(t, r.sets(), map[string][]string{
		"TIMELAPSE_0001.JPG":   {"TIMELAPSE_0002.JPG", "TIMELAPSE_0003.JPG"},
		"TIMELAPSE_0001_1.JPG": {"TIMELAPSE_0002_1.JPG", "TIMELAPSE_0003_1.JPG"},
	})
}

func TestScanSeparatesFlatFramesByModelWithoutSerial(t *testing.T) {
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
	r := newFlatFrameRig(t)
	r.timelapse("model:FC3582", "", 3, 0)
	r.timelapse("model:FC8482", "_1", 3, 1)
	r.scan()

	assertSets(t, r.sets(), map[string][]string{
		"TIMELAPSE_0001.JPG":   {"TIMELAPSE_0002.JPG", "TIMELAPSE_0003.JPG"},
		"TIMELAPSE_0001_1.JPG": {"TIMELAPSE_0002_1.JPG", "TIMELAPSE_0003_1.JPG"},
	})
}

func TestScanLeavesTwoFlatFramesAlone(t *testing.T) {
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
	r := newFlatFrameRig(t)
	r.timelapse("SN1", "", 2, 0)
	r.scan()

	if edges := r.edges(); len(edges) != 0 {
		t.Errorf("edges = %v, want none", edges)
	}
}

func TestScanFlatFallbackLeavesFrameSetFolderAlone(t *testing.T) {
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
	r := newFlatFrameRig(t)
	for i := 1; i <= 3; i++ {
		r.shot(filepath.Join("001_0189", fmt.Sprintf("TIMELAPSE_%04d.JPG", i)), "SN1", 2*i)
		// A clash rename inside a card folder is not a loose frame.
		r.shot(filepath.Join("001_0189", fmt.Sprintf("TIMELAPSE_%04d_1.JPG", i)), "SN1", 3600+2*i)
	}
	r.scan()
	r.scan()

	edges := r.edges()
	if len(edges) != 2 {
		t.Fatalf("edges = %v, want the folder rule's two", edges)
	}
	for _, e := range edges {
		if e.Resolver != "frame_set" || e.ReviewState != "AUTO_ACCEPTED" || e.Confidence != 1 {
			t.Errorf("edge = %s %s %v, want the folder rule's", e.Resolver, e.ReviewState, e.Confidence)
		}
	}
}

func TestRescanGroupsExistingFlatFramesOnce(t *testing.T) {
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
	r := newFlatFrameRig(t)
	r.timelapse("SN1", "", 4, 0)
	r.timelapse("SN1", "_1", 4, 3600)
	r.deps.Engine = nil // indexed before the fallback existed
	r.scan()
	if edges := r.edges(); len(edges) != 0 {
		t.Fatalf("edges before rescan = %v", edges)
	}

	r.deps.Engine = r.engine
	r.scan()
	assertSets(t, r.sets(), twoTimelapses)
	r.assertProposed()
	before := r.edges()

	if job := r.scan(); job.EdgesCreated != 0 {
		t.Errorf("second rescan created %d edges", job.EdgesCreated)
	}
	after := r.edges()
	if len(after) != len(before) {
		t.Fatalf("edge rows %d -> %d across a rescan", len(before), len(after))
	}
	for i := range after {
		if after[i].ID != before[i].ID || after[i].IsActive != before[i].IsActive {
			t.Errorf("edge row changed: %+v -> %+v", before[i], after[i])
		}
	}
}

func TestRescanKeepsHumanReviewOfFlatFrames(t *testing.T) {
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
	r := newFlatFrameRig(t)
	for i := 2; i <= 5; i++ {
		r.shot(fmt.Sprintf("TIMELAPSE_%04d.JPG", i), "SN1", 2*i)
	}
	r.scan()
	edges := r.edges()
	var active []sqlcgen.MediaEdge
	for _, e := range edges {
		if e.IsActive == 1 {
			active = append(active, e)
		}
	}
	if len(active) != 3 {
		t.Fatalf("active edges = %v, want 3", active)
	}
	ctx := context.Background()
	by := sql.NullString{String: "tester", Valid: true}
	source := sql.NullString{String: "human", Valid: true}
	err := r.database.InTx(ctx, func(q *sqlcgen.Queries) error {
		if _, err := q.ConfirmMediaEdge(ctx, sqlcgen.ConfirmMediaEdgeParams{ID: active[0].ID, ReviewedBy: by, ReviewSource: source}); err != nil {
			return err
		}
		_, err := q.RejectMediaEdge(ctx, sqlcgen.RejectMediaEdgeParams{ID: active[1].ID, ReviewedBy: by, ReviewSource: source})
		return err
	})
	if err != nil {
		t.Fatalf("review: %v", err)
	}

	// The first frame arrives late: the set moves under it.
	r.shot("TIMELAPSE_0001.JPG", "SN1", 2)
	r.scan()
	r.scan()

	// The confirmed frame also joins the new first frame, the rejected one
	// stays out.
	confirmed, rejected, plain := active[0], active[1], active[2]
	newFirst := mustGetLiveNode(t, r.database, r.paths[len(r.paths)-1]).ID
	var targets []int64
	for _, e := range r.edges() {
		switch e.ID {
		case confirmed.ID:
			if e.ReviewState != "CONFIRMED" || e.IsActive != 1 {
				t.Errorf("confirmed edge changed: %+v", e)
			}
		case rejected.ID:
			if e.ReviewState != "REJECTED" {
				t.Errorf("rejected edge changed: %+v", e)
			}
		case plain.ID:
			if e.IsActive != 0 {
				t.Errorf("unreviewed edge of the former first frame still active: %+v", e)
			}
		default:
			if e.SourceNodeID != newFirst {
				t.Errorf("unexpected edge: %+v", e)
			} else if e.IsActive == 1 {
				targets = append(targets, e.TargetNodeID)
			}
		}
	}
	// Every frame but the rejected one: the former first, the confirmed and
	// the unreviewed.
	want := []int64{confirmed.SourceNodeID, confirmed.TargetNodeID, plain.TargetNodeID}
	slices.Sort(targets)
	slices.Sort(want)
	if !slices.Equal(targets, want) {
		t.Errorf("targets under the new first frame = %v, want %v", targets, want)
	}
}
