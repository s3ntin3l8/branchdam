package faces

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
)

// TestRealEngineEndToEnd runs the real pipeline: ffmpeg samples a generated
// video, the real immich-machine-learning service detects, and the worker
// stores the result. Opt-in, because it needs the service and a face photo:
//
//	docker run -d -p 127.0.0.1:33003:3003 ghcr.io/immich-app/immich-machine-learning:<pinned tag>
//	BRANCHDAM_FACES_ML_URL=http://127.0.0.1:33003 BRANCHDAM_FACES_TEST_IMAGE=/path/face.jpg \
//	  go test -tags sqlite_fts5 ./internal/faces -run RealEngine -v
func TestRealEngineEndToEnd(t *testing.T) {
	mlURL, img := os.Getenv("BRANCHDAM_FACES_ML_URL"), os.Getenv("BRANCHDAM_FACES_TEST_IMAGE")
	if mlURL == "" || img == "" {
		t.Skip("set BRANCHDAM_FACES_ML_URL and BRANCHDAM_FACES_TEST_IMAGE")
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	root, _ := filepath.EvalSymlinks(t.TempDir())
	video := filepath.Join(root, "interview.mp4")
	still := filepath.Join(root, "portrait.jpg")
	// 25 s of the photo: three sampled frames at the 10 s interval.
	cmd := exec.Command(ffmpeg, "-v", "error", "-y", "-loop", "1", "-i", img, "-t", "25", "-r", "5",
		"-vf", "scale=1280:-2,format=yuv420p", "-c:v", "libx264", video)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("make video: %v %s", err, out)
	}
	data, _ := os.ReadFile(img)
	if err := os.WriteFile(still, data, 0o644); err != nil {
		t.Fatal(err)
	}

	e := newEnv(t)
	ctx := context.Background()
	var locID int64
	e.tx(func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "real", RootPath: root, Tier: "TIER3_MASTER_ARCHIVE"})
		locID = loc.ID
		return err
	})
	ids := map[string]int64{}
	for _, p := range []string{video, still} {
		e.tx(func(q *sqlcgen.Queries) error {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: p, StorageLocationID: locID, FilePath: p, FileName: filepath.Base(p),
				FileExt: filepath.Ext(p), SizeBytes: 1, MtimeUnix: 1,
				IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
			})
			ids[p] = n.ID
			return err
		})
	}
	guard := storage.NewGuard([]storage.Location{{ID: locID, Name: "real", RootPath: root, Tier: "TIER3_MASTER_ARCHIVE"}})
	prober := probe.New()
	cache := thumbs.New(t.TempDir(), guard, prober, 0)
	e.cfg.MLURL = mlURL
	w := NewWorker(e.db, guard, prober, cache, e.crops, func() Config { return e.cfg }, 1, nil)
	s, err := w.Run(ctx)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if s.Done != 2 {
		t.Fatalf("stats = %+v", s)
	}
	v := e.appearances(ids[video])
	if len(v) != 1 || v[0].Frames < 2 {
		t.Fatalf("video appearances = %+v (want one person across frames)", v)
	}
	if st := e.appearances(ids[still]); len(st) != 1 || st[0].ClusterID != v[0].ClusterID {
		t.Fatalf("the still's face is not the video's person: %+v vs %+v", st, v)
	}
	if _, err := os.Stat(e.crops.Path(v[0].ID)); err != nil {
		t.Fatalf("crop: %v", err)
	}
	t.Logf("video appearance %+v", v[0])
}
