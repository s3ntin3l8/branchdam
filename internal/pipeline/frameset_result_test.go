package pipeline

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

const (
	resultFirstFrame = "001_0189/TIMELAPSE_0001.JPG"
	resultVideo      = "DJI_001/DJI_20260816125900_0189_D.MP4"
	// A counter that is not the set folder's.
	otherVideo = "DJI_001/DJI_20260816125900_0042_D.MP4"
)

type resultFixture struct {
	t        *testing.T
	database *db.DB
	deps     ScanDeps
	loc      storage.Location
	root     string
}

func newResultFixture(t *testing.T) *resultFixture {
	t.Helper()
	exiftoolDouble(t) // before scanTestDeps' probe.New() resolves exiftool
	database := openTestDB(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	locationID := seedPipelineLocation(t, database, root)
	deps := scanTestDeps(t, database, root, locationID)
	require.True(t, deps.Prober.HasExiftool())
	deps.Engine = graph.NewEngine(database, nil,
		graph.XMPOriginalDocumentIDResolver{}, graph.FilenameStemResolver{},
		graph.HeuristicSpatialTemporalResolver{}, graph.FrameSetResolver{}, graph.FrameSetResultResolver{})
	return &resultFixture{
		t: t, database: database, deps: deps, root: root,
		loc: storage.Location{ID: locationID, Name: "test-export", RootPath: root, Tier: "TIER2_EXPORTS"},
	}
}

// shot writes a file that serial captured at second past 12:00:00.
func (f *resultFixture) shot(rel, serial string, second int) {
	f.t.Helper()
	full := filepath.Join(f.root, rel)
	require.NoError(f.t, os.MkdirAll(filepath.Dir(full), 0o755))
	writeFile(f.t, full, fmt.Sprintf(
		"EXIF:SerialNumber=%s\nEXIF:Model=DJI Pocket 3\nEXIF:DateTimeOriginal=2026:08:16 12:%02d:%02d\nFile:Comment=%s\n",
		serial, second/60, second%60, rel))
}

// frames writes a five-frame set whose last frame is taken at second 40.
func (f *resultFixture) frames(folder, prefix string) {
	f.t.Helper()
	for i := 1; i <= 5; i++ {
		f.shot(fmt.Sprintf("%s/%s_%04d.JPG", folder, prefix, i), "OSMO-1", i*10-10)
	}
}

func (f *resultFixture) scan() {
	f.t.Helper()
	id, err := RunScan(context.Background(), f.deps, f.loc)
	require.NoError(f.t, err)
	require.Equal(f.t, "COMPLETED", waitJobDone(f.t, f.database, id).State)
}

func (f *resultFixture) node(rel string) sqlcgen.MediaNode {
	f.t.Helper()
	return mustGetLiveNode(f.t, f.database, filepath.Join(f.root, rel))
}

// results returns the active FINAL_EXPORT edges as
// "source>target STATE confidence".
func (f *resultFixture) results() []string {
	f.t.Helper()
	out := []string{}
	rows, err := f.database.Reader.ListEdgesTouchingNodes(context.Background(), f.allIDs())
	require.NoError(f.t, err)
	for _, e := range rows {
		if e.RelationshipType != "FINAL_EXPORT" || e.IsActive != 1 {
			continue
		}
		rel := func(id int64) string {
			n, err := f.database.Reader.GetMediaNodeByID(context.Background(), id)
			require.NoError(f.t, err)
			r, err := filepath.Rel(f.root, n.FilePath)
			require.NoError(f.t, err)
			return r
		}
		out = append(out, fmt.Sprintf("%s>%s %s %.2f", rel(e.SourceNodeID), rel(e.TargetNodeID), e.ReviewState, e.Confidence))
	}
	return out
}

// allIDs lists every node under the root, one directory at a time:
// ListFrameDirNodes does not descend.
func (f *resultFixture) allIDs() string {
	f.t.Helper()
	ids := []string{}
	require.NoError(f.t, filepath.WalkDir(f.root, func(dir string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		rows, err := f.database.Reader.ListFrameDirNodes(context.Background(), sqlcgen.ListFrameDirNodesParams{
			StorageLocationID: f.loc.ID, PathFrom: dir + "/", PathTo: dir + "0",
		})
		for _, r := range rows {
			ids = append(ids, fmt.Sprint(r.ID))
		}
		return err
	}))
	return "[" + strings.Join(ids, ",") + "]"
}

func edgeTo(video, rest string) []string {
	return []string{resultFirstFrame + ">" + video + " " + rest}
}

func TestFrameSetResultMatchingCounterIsAccepted(t *testing.T) {
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
	f := newResultFixture(t)
	f.frames("001_0189", "TIMELAPSE")
	f.shot(resultVideo, "OSMO-1", 70)
	f.scan()

	assert.Equal(t, edgeTo(resultVideo, "AUTO_ACCEPTED 0.95"), f.results())
	assert.Equal(t, "LINKED", f.node(resultVideo).GraphStatus)

	// A settled result is not rewritten by a rescan.
	before, err := f.database.Reader.ListEdgesByTarget(context.Background(), f.node(resultVideo).ID)
	require.NoError(t, err)
	f.scan()
	after, err := f.database.Reader.ListEdgesByTarget(context.Background(), f.node(resultVideo).ID)
	require.NoError(t, err)
	assert.Equal(t, before, after)
}

func TestFrameSetResultWithoutCounterGoesToReview(t *testing.T) {
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
	f := newResultFixture(t)
	f.frames("001_0189", "TIMELAPSE")
	f.shot(otherVideo, "OSMO-1", 70)
	f.scan()
	assert.Equal(t, edgeTo(otherVideo, "NEEDS_REVIEW 0.75"), f.results())
	assert.Equal(t, "NEEDS_REVIEW", f.node(otherVideo).GraphStatus)
}

func TestFrameSetResultNeedsSameCameraAndWindow(t *testing.T) {
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
	f := newResultFixture(t)
	f.frames("001_0189", "TIMELAPSE")
	f.shot(resultVideo, "OSMO-2", 70)
	f.shot("DJI_001/late.MP4", "OSMO-1", 40+601)
	// A still is no timelapse result.
	f.shot("DJI_001/photo.JPG", "OSMO-1", 70)
	f.scan()
	assert.Empty(t, f.results())
}

func TestFrameSetResultKeepsOnlyTheBest(t *testing.T) {
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
	for name, order := range map[string][]string{
		"better first": {resultVideo, otherVideo},
		"worse first":  {otherVideo, resultVideo},
	} {
		t.Run(name, func(t *testing.T) {
			f := newResultFixture(t)
			f.frames("001_0189", "TIMELAPSE")
			for _, v := range order {
				f.shot(v, "OSMO-1", 70)
				f.scan()
			}
			assert.Equal(t, edgeTo(resultVideo, "AUTO_ACCEPTED 0.95"), f.results())
			loser := f.node(otherVideo)
			assert.Equal(t, "UNLINKED", loser.GraphStatus)
		})
	}
}

func TestFrameSetResultVideoBeforeFrames(t *testing.T) {
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
	f := newResultFixture(t)
	f.shot(resultVideo, "OSMO-1", 70)
	f.scan()
	assert.Empty(t, f.results())
	f.frames("001_0189", "TIMELAPSE")
	f.scan()
	assert.Equal(t, edgeTo(resultVideo, "AUTO_ACCEPTED 0.95"), f.results())
}

// Resolving the video alone has to find the set: in a scan, a later frame
// rescan would hide a video path that finds nothing.
func TestFrameSetResultFromTheResultAlone(t *testing.T) {
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
	f := newResultFixture(t)
	withResult := f.deps.Engine
	f.deps.Engine = graph.NewEngine(f.database, nil, graph.FrameSetResolver{})
	f.frames("001_0189", "TIMELAPSE")
	f.shot(resultVideo, "OSMO-1", 70)
	f.scan()
	require.Empty(t, f.results())

	_, _, err := withResult.ResolveAndCommit(context.Background(), toGraphNode(f.node(resultVideo)))
	require.NoError(t, err)
	assert.Equal(t, edgeTo(resultVideo, "AUTO_ACCEPTED 0.95"), f.results())
}

func TestFrameSetResultHumanDecisionsWin(t *testing.T) {
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
	human := sql.NullString{String: "human", Valid: true}
	decide := func(t *testing.T, f *resultFixture, confirm bool) {
		t.Helper()
		edges, err := f.database.Reader.ListEdgesByTarget(context.Background(), f.node(otherVideo).ID)
		require.NoError(t, err)
		require.Len(t, edges, 1)
		require.NoError(t, f.database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			if confirm {
				_, err := q.ConfirmMediaEdge(context.Background(), sqlcgen.ConfirmMediaEdgeParams{ID: edges[0].ID, ReviewedBy: human, ReviewSource: human})
				return err
			}
			_, err := q.RejectMediaEdge(context.Background(), sqlcgen.RejectMediaEdgeParams{ID: edges[0].ID, ReviewedBy: human, ReviewSource: human})
			return err
		}))
	}
	setup := func(t *testing.T) *resultFixture {
		t.Helper()
		f := newResultFixture(t)
		f.frames("001_0189", "TIMELAPSE")
		f.shot(otherVideo, "OSMO-1", 70)
		f.scan()
		return f
	}

	t.Run("confirmed result is not displaced", func(t *testing.T) {
		f := setup(t)
		decide(t, f, true)
		f.shot(resultVideo, "OSMO-1", 70)
		f.scan()
		assert.Equal(t, edgeTo(otherVideo, "CONFIRMED 0.75"), f.results())
	})

	t.Run("rejected result is not proposed again", func(t *testing.T) {
		f := setup(t)
		decide(t, f, false)
		f.scan()
		assert.Equal(t, edgeTo(otherVideo, "REJECTED 0.75"), f.results())
		f.shot(resultVideo, "OSMO-1", 90)
		f.scan()
		assert.ElementsMatch(t, append(edgeTo(otherVideo, "REJECTED 0.75"), edgeTo(resultVideo, "AUTO_ACCEPTED 0.95")...), f.results())
	})
}

func TestFrameSetResultFollowsANewFirstFrame(t *testing.T) {
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
	f := newResultFixture(t)
	f.shot("001_0189/TIMELAPSE_0002.JPG", "OSMO-1", 10)
	f.shot("001_0189/TIMELAPSE_0003.JPG", "OSMO-1", 20)
	f.shot(resultVideo, "OSMO-1", 70)
	f.scan()
	require.Len(t, f.results(), 1)
	f.shot(resultFirstFrame, "OSMO-1", 0)
	f.scan()
	got := f.results()
	require.Len(t, got, 1)
	assert.Contains(t, got[0], resultFirstFrame+">"+resultVideo)
}

// A first frame that goes missing, or is replaced by a new version, keeps its
// say: its rejection and confirmation hold for the set, and its own link is
// retired.
func TestFrameSetResultSurvivesALostFirstFrame(t *testing.T) {
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
	human := sql.NullString{String: "human", Valid: true}
	for name, lose := range map[string]func(f *resultFixture){
		"missing": func(f *resultFixture) {
			require.NoError(f.t, os.Remove(filepath.Join(f.root, resultFirstFrame)))
		},
		"new version": func(f *resultFixture) {
			f.shot(resultFirstFrame, "OSMO-1", 1)
		},
	} {
		for _, decision := range []string{"none", "confirm", "reject"} {
			t.Run(name+" "+decision, func(t *testing.T) {
				f := newResultFixture(t)
				f.frames("001_0189", "TIMELAPSE")
				f.shot(otherVideo, "OSMO-1", 70)
				f.scan()
				video := f.node(otherVideo)
				edges, err := f.database.Reader.ListEdgesByTarget(context.Background(), video.ID)
				require.NoError(t, err)
				require.Len(t, edges, 1)
				require.NoError(t, f.database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
					var err error
					switch decision {
					case "confirm":
						_, err = q.ConfirmMediaEdge(context.Background(), sqlcgen.ConfirmMediaEdgeParams{ID: edges[0].ID, ReviewedBy: human, ReviewSource: human})
					case "reject":
						_, err = q.RejectMediaEdge(context.Background(), sqlcgen.RejectMediaEdgeParams{ID: edges[0].ID, ReviewedBy: human, ReviewSource: human})
					}
					return err
				}))

				lose(f)
				f.scan()
				f.scan()

				edges, err = f.database.Reader.ListEdgesByTarget(context.Background(), video.ID)
				require.NoError(t, err)
				active := 0
				for _, e := range edges {
					if e.IsActive == 1 {
						active++
					}
				}
				assert.Equal(t, 1, active, "one link to the video: %v", f.results())
				if decision != "none" {
					assert.Len(t, f.results(), 1, "the decision holds: %v", f.results())
				}
			})
		}
	}
}

func TestFrameSetResultPanoramaStill(t *testing.T) {
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
	f := newResultFixture(t)
	f.frames("001_0023", "PANO")
	stitched := "DJI_001/DJI_20260816125900_0023_D.JPG"
	f.shot(stitched, "OSMO-1", 70)
	// A panorama does not render to a video.
	f.shot(resultVideo, "OSMO-1", 70)
	f.scan()
	assert.Equal(t, []string{"001_0023/PANO_0001.JPG>" + stitched + " AUTO_ACCEPTED 0.95"}, f.results())

	frameEdges, err := f.database.Reader.ListFrameEdges(context.Background(), f.allIDs())
	require.NoError(t, err)
	require.Len(t, frameEdges, 4)
	for _, e := range frameEdges {
		assert.NotEqual(t, f.node(stitched).ID, e.SourceNodeID)
		assert.NotEqual(t, f.node(stitched).ID, e.TargetNodeID)
	}
}

// The result is an original the camera made: trashing the set's first frame
// with keepExports=false leaves it alone, while another reviewed FINAL_EXPORT
// of that frame still goes with it.
func TestTrashAssetKeepsFrameSetResult(t *testing.T) {
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
	human := sql.NullString{String: "human", Valid: true}
	for name, tc := range map[string]struct {
		video   string
		confirm bool
		want    string
	}{
		"auto accepted": {video: resultVideo, want: "AUTO_ACCEPTED 0.95"},
		"confirmed":     {video: otherVideo, confirm: true, want: "CONFIRMED 0.75"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			f := newResultFixture(t)
			f.frames("001_0189", "TIMELAPSE")
			f.shot(tc.video, "OSMO-1", 70)
			// Another camera's still, so no resolver links it on its own.
			f.shot("edits/grade.JPG", "OTHER", 3000)
			f.scan()

			first, result, export := f.node(resultFirstFrame), f.node(tc.video), f.node("edits/grade.JPG")
			require.NoError(t, f.database.InTx(ctx, func(q *sqlcgen.Queries) error {
				if tc.confirm {
					edges, err := q.ListEdgesByTarget(ctx, result.ID)
					if err != nil {
						return err
					}
					require.Len(t, edges, 1)
					if _, err := q.ConfirmMediaEdge(ctx, sqlcgen.ConfirmMediaEdgeParams{ID: edges[0].ID, ReviewedBy: human, ReviewSource: human}); err != nil {
						return err
					}
				}
				_, err := q.CreateManualMediaEdge(ctx, sqlcgen.CreateManualMediaEdgeParams{
					SourceNodeID: first.ID, TargetNodeID: export.ID, RelationshipType: "FINAL_EXPORT",
					ReviewedBy: human, ReviewSource: human,
				})
				return err
			}))
			require.Contains(t, f.results(), edgeTo(tc.video, tc.want)[0])

			_, err := TrashAsset(ctx, f.database, f.deps.Guard, slog.Default(), first.ID, false)
			require.NoError(t, err)

			state := func(id int64) string {
				n, err := f.database.Reader.GetMediaNodeByID(ctx, id)
				require.NoError(t, err)
				return n.LifecycleState
			}
			assert.Equal(t, "TRASHED", state(first.ID))
			assert.Equal(t, "ACTIVE", state(result.ID))
			assert.FileExists(t, result.FilePath)
			assert.Equal(t, "TRASHED", state(export.ID))
			assert.NoFileExists(t, export.FilePath)

			cascaded, err := f.database.Reader.ListOpenTrashCascadeExports(ctx, first.ID)
			require.NoError(t, err)
			assert.Contains(t, cascaded, export.ID)
			assert.NotContains(t, cascaded, result.ID)
		})
	}
}

// When DNG frames and a video with a non-matching folder counter share the
// first frame's capture time, heuristic_spatial_temporal owns the FINAL_EXPORT
// row instead of frame_set_result. Trashing the first frame still keeps the
// camera-rendered video in place, while a manual FINAL_EXPORT from the same
// frame and a confirmed heuristic FINAL_EXPORT on a non-frame-set DNG both
// still cascade.
func TestTrashAssetKeepsHeuristicFrameSetResult(t *testing.T) {
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
	const dngFirstFrame = "001_0189/TIMELAPSE_0001.DNG"
	human := sql.NullString{String: "human", Valid: true}

	stateOf := func(t *testing.T, ctx context.Context, database *db.DB, id int64) string {
		t.Helper()
		n, err := database.Reader.GetMediaNodeByID(ctx, id)
		require.NoError(t, err)
		return n.LifecycleState
	}

	for name, tc := range map[string]struct {
		autoAccept bool
	}{
		"confirmed":     {autoAccept: false},
		"auto accepted": {autoAccept: true},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			f := newResultFixture(t)
			shotWithLens := func(rel, serial string, second int) {
				full := filepath.Join(f.root, rel)
				require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
				writeFile(t, full, fmt.Sprintf(
					"EXIF:SerialNumber=%s\nEXIF:Model=DJI Pocket 3\nEXIF:LensModel=DJI 20mm F2\nEXIF:DateTimeOriginal=2026:08:16 12:%02d:%02d\nFile:Comment=%s\n",
					serial, second/60, second%60, rel))
			}
			for i := 1; i <= 5; i++ {
				shotWithLens(fmt.Sprintf("001_0189/TIMELAPSE_%04d.DNG", i), "OSMO-1", i*10-10)
			}
			// Stamped at the first frame's capture time with a counter that
			// does not match 0189, so heuristic_spatial_temporal (0.79 with
			// matching lens, no pHash) beats frame_set_result (0.70).
			shotWithLens(otherVideo, "OSMO-1", 0)
			// Another camera's still, linked manually as a normal export.
			f.shot("edits/grade.JPG", "OTHER", 3000)
			f.scan()

			first, result, export := f.node(dngFirstFrame), f.node(otherVideo), f.node("edits/grade.JPG")
			edges, err := f.database.Reader.ListEdgesByTarget(ctx, result.ID)
			require.NoError(t, err)
			require.Len(t, edges, 1)
			assert.Equal(t, "heuristic_spatial_temporal", edges[0].Resolver)
			assert.Equal(t, "FINAL_EXPORT", edges[0].RelationshipType)
			assert.Equal(t, "NEEDS_REVIEW", edges[0].ReviewState)
			assert.InDelta(t, 0.79, edges[0].Confidence, 0.001)

			require.NoError(t, f.database.InTx(ctx, func(q *sqlcgen.Queries) error {
				if tc.autoAccept {
					if _, err := q.UpsertMediaEdge(ctx, sqlcgen.UpsertMediaEdgeParams{
						SourceNodeID:     first.ID,
						TargetNodeID:     result.ID,
						RelationshipType: "FINAL_EXPORT",
						Confidence:       0.89,
						Tier:             3,
						Resolver:         "heuristic_spatial_temporal",
						EvidenceJson:     edges[0].EvidenceJson,
						ReviewState:      "AUTO_ACCEPTED",
					}); err != nil {
						return err
					}
				} else {
					if _, err := q.ConfirmMediaEdge(ctx, sqlcgen.ConfirmMediaEdgeParams{
						ID: edges[0].ID, ReviewedBy: human, ReviewSource: human,
					}); err != nil {
						return err
					}
				}
				_, err := q.CreateManualMediaEdge(ctx, sqlcgen.CreateManualMediaEdgeParams{
					SourceNodeID: first.ID, TargetNodeID: export.ID, RelationshipType: "FINAL_EXPORT",
					ReviewedBy: human, ReviewSource: human,
				})
				return err
			}))

			_, err = TrashAsset(ctx, f.database, f.deps.Guard, slog.Default(), first.ID, false)
			require.NoError(t, err)

			assert.Equal(t, "TRASHED", stateOf(t, ctx, f.database, first.ID))
			assert.Equal(t, "ACTIVE", stateOf(t, ctx, f.database, result.ID))
			assert.FileExists(t, result.FilePath)
			assert.Equal(t, "TRASHED", stateOf(t, ctx, f.database, export.ID))
			assert.NoFileExists(t, export.FilePath)

			cascaded, err := f.database.Reader.ListOpenTrashCascadeExports(ctx, first.ID)
			require.NoError(t, err)
			assert.Contains(t, cascaded, export.ID)
			assert.NotContains(t, cascaded, result.ID)
		})
	}

	t.Run("non-frame-set heuristic export still cascades", func(t *testing.T) {
		ctx := context.Background()
		f := newResultFixture(t)
		// The RAW is indexed first: a video committed in an earlier scan batch
		// than its RAW gets no heuristic edge.
		f.shot("DJI_001/IMG_0001.DNG", "OSMO-1", 0)
		f.scan()
		f.shot(otherVideo, "OSMO-1", 0)
		f.scan()

		parent, video := f.node("DJI_001/IMG_0001.DNG"), f.node(otherVideo)
		edges, err := f.database.Reader.ListEdgesByTarget(ctx, video.ID)
		require.NoError(t, err)
		require.Len(t, edges, 1)
		assert.Equal(t, "heuristic_spatial_temporal", edges[0].Resolver)
		require.NoError(t, f.database.InTx(ctx, func(q *sqlcgen.Queries) error {
			_, err := q.ConfirmMediaEdge(ctx, sqlcgen.ConfirmMediaEdgeParams{
				ID: edges[0].ID, ReviewedBy: human, ReviewSource: human,
			})
			return err
		}))

		_, err = TrashAsset(ctx, f.database, f.deps.Guard, slog.Default(), parent.ID, false)
		require.NoError(t, err)

		assert.Equal(t, "TRASHED", stateOf(t, ctx, f.database, parent.ID))
		assert.Equal(t, "TRASHED", stateOf(t, ctx, f.database, video.ID))
		assert.NoFileExists(t, video.FilePath)

		cascaded, err := f.database.Reader.ListOpenTrashCascadeExports(ctx, parent.ID)
		require.NoError(t, err)
		assert.Contains(t, cascaded, video.ID)
	})

	t.Run("former first frame after lower frame arrives", func(t *testing.T) {
		ctx := context.Background()
		f := newResultFixture(t)
		shotWithLens := func(rel, serial string, second int) {
			full := filepath.Join(f.root, rel)
			require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
			writeFile(t, full, fmt.Sprintf(
				"EXIF:SerialNumber=%s\nEXIF:Model=DJI Pocket 3\nEXIF:LensModel=DJI 20mm F2\nEXIF:DateTimeOriginal=2026:08:16 12:%02d:%02d\nFile:Comment=%s\n",
				serial, second/60, second%60, rel))
		}
		// Start with 0002..0005 so 0002 heads the set when the video is linked.
		for i := 2; i <= 5; i++ {
			shotWithLens(fmt.Sprintf("001_0189/TIMELAPSE_%04d.DNG", i), "OSMO-1", i*10-10)
		}
		shotWithLens(otherVideo, "OSMO-1", 10)
		f.scan()

		const secondFrame = "001_0189/TIMELAPSE_0002.DNG"
		oldHead, result := f.node(secondFrame), f.node(otherVideo)
		edges, err := f.database.Reader.ListEdgesBySource(ctx, oldHead.ID)
		require.NoError(t, err)
		var heuristic sqlcgen.MediaEdge
		for _, e := range edges {
			if e.TargetNodeID == result.ID && e.RelationshipType == "FINAL_EXPORT" {
				heuristic = e
			}
		}
		require.NotZero(t, heuristic.ID, "expected heuristic FINAL_EXPORT from 0002 to video")
		assert.Equal(t, "heuristic_spatial_temporal", heuristic.Resolver)
		require.NoError(t, f.database.InTx(ctx, func(q *sqlcgen.Queries) error {
			_, err := q.ConfirmMediaEdge(ctx, sqlcgen.ConfirmMediaEdgeParams{
				ID: heuristic.ID, ReviewedBy: human, ReviewSource: human,
			})
			return err
		}))

		// A lower-numbered frame arrives later and becomes the new head; the
		// old head's heuristic FINAL_EXPORT stays active.
		shotWithLens(dngFirstFrame, "OSMO-1", 0)
		f.scan()

		newHead := f.node(dngFirstFrame)
		newHeadEdges, err := f.database.Reader.ListEdgesBySource(ctx, newHead.ID)
		require.NoError(t, err)
		var frameOfOldHead sqlcgen.MediaEdge
		for _, e := range newHeadEdges {
			if e.TargetNodeID == oldHead.ID && e.RelationshipType == "FRAME_OF" {
				frameOfOldHead = e
			}
		}
		require.NotZero(t, frameOfOldHead.ID, "expected FRAME_OF edge from new head 0001 to old head 0002")
		assert.Equal(t, int64(1), frameOfOldHead.IsActive)

		oldHeadEdges, err := f.database.Reader.ListEdgesBySource(ctx, oldHead.ID)
		require.NoError(t, err)
		var refreshedHeuristic sqlcgen.MediaEdge
		for _, e := range oldHeadEdges {
			if e.ID == heuristic.ID {
				refreshedHeuristic = e
			}
		}
		require.NotZero(t, refreshedHeuristic.ID, "expected old head heuristic edge to still exist")
		assert.Equal(t, int64(1), refreshedHeuristic.IsActive)
		assert.Equal(t, "CONFIRMED", refreshedHeuristic.ReviewState)

		_, err = TrashAsset(ctx, f.database, f.deps.Guard, slog.Default(), oldHead.ID, false)
		require.NoError(t, err)

		assert.Equal(t, "TRASHED", stateOf(t, ctx, f.database, oldHead.ID))
		assert.Equal(t, "ACTIVE", stateOf(t, ctx, f.database, result.ID))
		assert.FileExists(t, result.FilePath)

		cascaded, err := f.database.Reader.ListOpenTrashCascadeExports(ctx, oldHead.ID)
		require.NoError(t, err)
		assert.NotContains(t, cascaded, result.ID)
	})

	t.Run("depth two frame_of chain includes all members in window", func(t *testing.T) {
		ctx := context.Background()
		f := newResultFixture(t)
		shotWithLens := func(rel, serial string, second int) {
			full := filepath.Join(f.root, rel)
			require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
			writeFile(t, full, fmt.Sprintf(
				"EXIF:SerialNumber=%s\nEXIF:Model=DJI Pocket 3\nEXIF:LensModel=DJI 20mm F2\nEXIF:DateTimeOriginal=2026:08:16 12:%02d:%02d\nFile:Comment=%s\n",
				serial, second/60, second%60, rel))
		}
		shotWithLens(dngFirstFrame, "OSMO-1", 0)
		shotWithLens("001_0189/TIMELAPSE_0002.DNG", "OSMO-1", 10)
		shotWithLens("001_0189/TIMELAPSE_0003.DNG", "OSMO-1", 20*60)
		shotWithLens(otherVideo, "OSMO-1", 20*60+1)
		f.scan()

		n1 := f.node(dngFirstFrame)
		n2 := f.node("001_0189/TIMELAPSE_0002.DNG")
		n3 := f.node("001_0189/TIMELAPSE_0003.DNG")
		video := f.node(otherVideo)

		// Re-parent 0003 under 0002 (0001 -> 0002 -> 0003) and confirm a
		// heuristic FINAL_EXPORT from 0003 to the video.
		require.NoError(t, f.database.InTx(ctx, func(q *sqlcgen.Queries) error {
			edges, err := q.ListEdgesByTarget(ctx, n3.ID)
			if err != nil {
				return err
			}
			for _, e := range edges {
				if e.RelationshipType == "FRAME_OF" && e.SourceNodeID == n1.ID {
					if err := q.DeactivateFrameEdge(ctx, e.ID); err != nil {
						return err
					}
				}
			}
			if _, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
				SourceNodeID:     n2.ID,
				TargetNodeID:     n3.ID,
				RelationshipType: "FRAME_OF",
				Tier:             3,
				Confidence:       0.95,
				Resolver:         "manual",
				ReviewState:      "AUTO_ACCEPTED",
				EvidenceJson:     "{}",
			}); err != nil {
				return err
			}
			expEdges, err := q.ListEdgesBySource(ctx, n3.ID)
			if err != nil {
				return err
			}
			for _, e := range expEdges {
				if e.TargetNodeID == video.ID && e.RelationshipType == "FINAL_EXPORT" {
					if _, err := q.ConfirmMediaEdge(ctx, sqlcgen.ConfirmMediaEdgeParams{
						ID: e.ID, ReviewedBy: human, ReviewSource: human,
					}); err != nil {
						return err
					}
				}
			}
			return nil
		}))

		_, err := TrashAsset(ctx, f.database, f.deps.Guard, slog.Default(), n3.ID, false)
		require.NoError(t, err)

		assert.Equal(t, "TRASHED", stateOf(t, ctx, f.database, n3.ID))
		assert.Equal(t, "ACTIVE", stateOf(t, ctx, f.database, video.ID))
		assert.FileExists(t, video.FilePath)
	})
}

// djiClockSet writes a DNG timelapse set whose EXIF wall times are the
// camera's clock (zone Etc/GMT stored, as when the real zone is unknown) and
// a DJI video whose QuickTime time is a true UTC instant.
func (f *resultFixture) djiClockSet(folder, rawModel string, firstWall time.Time) {
	f.t.Helper()
	f.deps.CaptureZones = func() ZoneSettings { return ZoneSettings{Default: "Etc/GMT"} }
	for i := 0; i < 5; i++ {
		rel := fmt.Sprintf("%s/TIMELAPSE_%04d.DNG", folder, i+1)
		full := filepath.Join(f.root, rel)
		require.NoError(f.t, os.MkdirAll(filepath.Dir(full), 0o755))
		writeFile(f.t, full, fmt.Sprintf(
			"EXIF:SerialNumber=\nEXIF:Make=DJI\nEXIF:Model=%s\nEXIF:DateTimeOriginal=%s\nFile:Comment=%s\n",
			rawModel, firstWall.Add(time.Duration(i*2)*time.Second).Format("2006:01:02 15:04:05"), rel))
	}
}

func (f *resultFixture) djiVideo(rel, rawModel string, utc time.Time) {
	f.t.Helper()
	full := filepath.Join(f.root, rel)
	require.NoError(f.t, os.MkdirAll(filepath.Dir(full), 0o755))
	writeFile(f.t, full, fmt.Sprintf("EXIF:Make=DJI\nEXIF:Model=%s\nQuickTime:CreateDate=%s\nFile:Comment=%s\n",
		rawModel, utc.Format("2006:01:02 15:04:05"), rel))
}

func (f *resultFixture) resultEvidence(rel string) string {
	f.t.Helper()
	edges, err := f.database.Reader.ListEdgesByTarget(context.Background(), f.node(rel).ID)
	require.NoError(f.t, err)
	for _, e := range edges {
		if e.RelationshipType == "FINAL_EXPORT" && e.IsActive == 1 {
			return e.EvidenceJson
		}
	}
	return ""
}

func TestFrameSetResultCameraClock(t *testing.T) {
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
	wall := func(h, m, s int) time.Time { return time.Date(2026, 8, 9, h, m, s, 0, time.UTC) }
	cases := []struct {
		name, folder, framesModel, videoModel, video string
		utc                                          time.Time
	}{
		{"Osmo Action 4 (UTC+3)", "timelapse_AC003_001_0022", "AC003", "OsmoAction4",
			"DJI_001/DJI_20260809060137_0022_D.MP4", wall(3, 1, 38)},
		{"Osmo Pocket 3 (UTC+8)", "timelapse_PP-101_001_0022", "PP-101", "OsmoPocket3",
			"DJI_001/DJI_20260809060137_0022_D.MP4", wall(6, 1, 38).Add(-8 * time.Hour)},
	}
	for _, tc := range cases {
		for _, videoFirst := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s videoFirst=%v", tc.name, videoFirst), func(t *testing.T) {
				f := newResultFixture(t)
				first := tc.folder + "/TIMELAPSE_0001.DNG"
				if videoFirst {
					f.djiVideo(tc.video, tc.videoModel, tc.utc)
					f.scan()
					assert.Empty(t, f.results())
					f.djiClockSet(tc.folder, tc.framesModel, wall(6, 1, 38))
				} else {
					// Frames first, scanned alone: no video yet, so no result.
					f.djiClockSet(tc.folder, tc.framesModel, wall(6, 1, 38))
					f.scan()
					assert.Empty(t, f.results())
					f.djiVideo(tc.video, tc.videoModel, tc.utc)
				}
				f.scan()
				assert.Equal(t, []string{first + ">" + tc.video + " AUTO_ACCEPTED 0.90"}, f.results())
				ev := f.resultEvidence(tc.video)
				assert.Contains(t, ev, `"time_match":"camera_clock"`)
				assert.Contains(t, ev, `"counter_match":"0022"`)
			})
		}
	}
}

func TestFrameSetResultCameraClockRejects(t *testing.T) {
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
	wall := func(h, m, s int) time.Time { return time.Date(2026, 8, 9, h, m, s, 0, time.UTC) }
	const folder = "timelapse_AC003_001_0022"
	t.Run("another model", func(t *testing.T) {
		f := newResultFixture(t)
		f.djiClockSet(folder, "AC003", wall(6, 1, 38))
		f.djiVideo("DJI_001/DJI_20260809060137_0022_D.MP4", "NEO2", wall(3, 1, 38))
		f.scan()
		assert.Empty(t, f.results())
	})
	t.Run("name time outside the window", func(t *testing.T) {
		f := newResultFixture(t)
		f.djiClockSet(folder, "AC003", wall(6, 1, 38))
		// Last frame 06:01:46: the window ends at 06:11:46; the start is 06:01:33.
		f.djiVideo("DJI_001/DJI_20260809061147_0022_D.MP4", "OsmoAction4", wall(3, 11, 47))
		f.djiVideo("DJI_001/DJI_20260809060132_0023_D.MP4", "OsmoAction4", wall(3, 1, 32))
		f.scan()
		assert.Empty(t, f.results())
	})
}

// gpsFirstFrame rewrites the set's first frame with a Berlin GPS position, so
// its capture zone resolves to Europe/Berlin while the other frames fall back
// to the default zone.
func (f *resultFixture) gpsFirstFrame(folder, rawModel string, wall time.Time) {
	f.t.Helper()
	rel := folder + "/TIMELAPSE_0001.DNG"
	writeFile(f.t, filepath.Join(f.root, rel), fmt.Sprintf(
		"EXIF:SerialNumber=\nEXIF:Make=DJI\nEXIF:Model=%s\nEXIF:DateTimeOriginal=%s\nComposite:GPSLatitude=52.52\nComposite:GPSLongitude=13.405\nFile:Comment=%s\n",
		rawModel, wall.Format("2006:01:02 15:04:05"), rel))
}

// Frames of one set can resolve different capture zones (only some carry GPS):
// the wall span uses each frame's own zone, not the first frame's.
func TestFrameSetResultCameraClockMixedZones(t *testing.T) {
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
	wall := func(h, m, s int) time.Time { return time.Date(2026, 8, 9, h, m, s, 0, time.UTC) }
	const folder = "timelapse_AC003_001_0022"
	setup := func(t *testing.T) *resultFixture {
		f := newResultFixture(t)
		f.djiClockSet(folder, "AC003", wall(6, 1, 38))
		f.gpsFirstFrame(folder, "AC003", wall(6, 1, 38))
		return f
	}
	t.Run("name time two hours past the last frame is not linked", func(t *testing.T) {
		f := setup(t)
		f.djiVideo("DJI_001/DJI_20260809080400_0022_D.MP4", "OsmoAction4", wall(9, 30, 0))
		f.scan()
		first := f.node(folder + "/TIMELAPSE_0001.DNG")
		tz, err := f.database.Reader.GetNodeMetadataValue(context.Background(), sqlcgen.GetNodeMetadataValueParams{
			NodeID: first.ID, Source: "internal", Key: "internal:capture_tz"})
		require.NoError(t, err)
		require.Equal(t, "Europe/Berlin", tz, "fixture must give the first frame its own zone")
		assert.Empty(t, f.results())
	})
	t.Run("name time inside the true window is linked", func(t *testing.T) {
		f := setup(t)
		f.djiVideo("DJI_001/DJI_20260809060137_0022_D.MP4", "OsmoAction4", wall(3, 1, 38))
		f.scan()
		assert.Len(t, f.results(), 1)
		assert.Contains(t, f.resultEvidence("DJI_001/DJI_20260809060137_0022_D.MP4"), `"time_match":"camera_clock"`)
	})
}
