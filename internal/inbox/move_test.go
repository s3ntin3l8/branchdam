package inbox

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/hashing"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/publish"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

type moveEnv struct {
	*editEnv
	exports   string
	exportsID int64
	worker    *publish.Worker
	enabled   bool
}

func newMoveEnv(t *testing.T) *moveEnv {
	t.Helper()
	e := &moveEnv{editEnv: newFinalEnv(t), exports: realDir(t), enabled: true}
	if err := e.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name: "exports", RootPath: e.exports, Tier: "TIER2_EXPORTS",
		})
		e.exportsID = loc.ID
		return err
	}); err != nil {
		t.Fatal(err)
	}
	e.guard = storage.NewGuard(append(e.guard.Locations(),
		storage.Location{ID: e.exportsID, Name: "exports", RootPath: e.exports, Tier: "TIER2_EXPORTS"}))
	e.deps.Guard = e.guard
	e.p = NewPoller(e.db, e.guard, nil, WithFiling(e.deps, e.userID))
	e.worker = publish.NewWorker(e.db, e.guard, nil,
		func() bool { return e.enabled },
		func() string { return filepath.Join(e.exports, "immich") })
	return e
}

// exported puts a file in exports and indexes it as a scan does.
func (e *moveEnv) exported(t *testing.T, name, content string) sqlcgen.MediaNode {
	t.Helper()
	path := filepath.Join(e.exports, name)
	write(t, path, content)
	if err := os.Chtimes(path, renderedAt, renderedAt); err != nil {
		t.Fatal(err)
	}
	return e.index(t, path)
}

func (e *moveEnv) index(t *testing.T, path string) sqlcgen.MediaNode {
	t.Helper()
	ctx := context.Background()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	loc, err := e.guard.Resolve(path)
	if err != nil {
		t.Fatal(err)
	}
	r, err := pipeline.ProcessFile(ctx, e.deps, loc, indexer.Record{Path: path, Size: info.Size(), ModTime: info.ModTime()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pipeline.Commit(ctx, e.db, loc.ID, []pipeline.Result{*r}, e.userID); err != nil {
		t.Fatal(err)
	}
	n, err := e.db.Reader.GetLiveNodeByPath(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func (e *moveEnv) move(t *testing.T, node, original int64) (int64, error) {
	t.Helper()
	return e.p.MoveToArchive(context.Background(), MoveRequest{
		NodeID: node, OriginalID: original, UserID: e.userID, ReviewedBy: "admin",
	})
}

func (e *moveEnv) pass(t *testing.T) {
	t.Helper()
	if err := e.worker.Pass(context.Background(), false); err != nil {
		t.Fatal(err)
	}
}

func (e *moveEnv) node(t *testing.T, id int64) sqlcgen.MediaNode {
	t.Helper()
	n, err := e.db.Reader.GetMediaNodeByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func (e *moveEnv) copyOf(t *testing.T, id int64) sqlcgen.PublishedCopy {
	t.Helper()
	row, err := e.db.Reader.GetPublishedCopyBySource(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func (e *moveEnv) moveRow(t *testing.T, source int64) sqlcgen.ArchiveMove {
	t.Helper()
	m, err := e.db.Reader.GetLatestArchiveMove(context.Background(), source)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func content(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestMoveAsFinalRemovesOnlyAfterPublishing(t *testing.T) {
	e := newMoveEnv(t)
	clip := e.clip(t, "A001.mp4")
	manifest := `{"version":"1","project_name":"trip","files":["D:\\footage\\A001.mp4"]}`
	write(t, filepath.Join(e.exports, "trip.mp4.dam.json"), manifest)
	render := e.exported(t, "trip.mp4", "the film")

	// Publishing off: the file is filed here (the route refuses), and stays.
	e.enabled = false
	copyID, err := e.move(t, render.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	film := e.node(t, copyID)
	want := filepath.Join(e.archive, "finals", "2026", "2026-05-04", "trip.mp4")
	if film.FilePath != want || content(t, want) != "the film" {
		t.Fatalf("film = %s", film.FilePath)
	}
	if content(t, want+".dam.json") != manifest {
		t.Fatal("the manifest was not taken along")
	}
	if final, err := e.db.Reader.IsFinal(context.Background(), copyID); err != nil || !final {
		t.Fatalf("final = %v, %v", final, err)
	}
	if got := e.usedIn(t, copyID); len(got) != 1 || got[0] != clip.ID {
		t.Fatalf("clips = %v", got)
	}
	e.pass(t)
	if !exists(render.FilePath) {
		t.Fatal("removed while publishing is off")
	}
	if _, err := e.move(t, render.ID, 0); !errors.Is(err, ErrMovePending) {
		t.Fatalf("second move = %v", err)
	}

	// The pending removal survives a restart: a new worker finishes it.
	e.enabled = true
	e.worker = publish.NewWorker(e.db, e.guard, nil, func() bool { return true },
		func() string { return filepath.Join(e.exports, "immich") })
	e.pass(t)

	row := e.copyOf(t, copyID)
	if row.State != publish.StatePublished || content(t, row.Path) != "the film" {
		t.Fatalf("copy = %+v", row)
	}
	if exists(render.FilePath) || exists(render.FilePath+".dam.json") {
		t.Fatal("the exports file or its manifest is still there")
	}
	if got := e.node(t, render.ID).LifecycleState; got != "ARCHIVED" {
		t.Fatalf("old node = %s", got)
	}
	if m := e.moveRow(t, render.ID); m.State != "REMOVED" {
		t.Fatalf("move = %+v", m)
	}
}

func TestMoveAsEditCarriesOver(t *testing.T) {
	e := newMoveEnv(t)
	ctx := context.Background()
	original := e.original(t, "IMG_1.jpg", camera("R5", shot)...)
	path := filepath.Join(e.exports, "IMG_1_web.jpg")
	e.photo(t, path, camera("R5", shot)...)
	render := e.index(t, path)
	var collection int64
	if err := e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		c, err := q.CreateSavedSearch(ctx, sqlcgen.CreateSavedSearchParams{
			Name: "best", QueryJson: "{}", UserID: e.userID,
		})
		if err != nil {
			return err
		}
		collection = c.ID
		if _, err := q.UpsertSavedSearchItem(ctx, sqlcgen.UpsertSavedSearchItemParams{
			SavedSearchID: c.ID, NodeID: render.ID, Mode: "INCLUDE", AddedByUserID: e.userID,
		}); err != nil {
			return err
		}
		if _, err := q.InsertAssetTag(ctx, sqlcgen.InsertAssetTagParams{
			NodeID: render.ID, Tag: "holiday", Source: "user", CreatedByUserID: e.userID,
		}); err != nil {
			return err
		}
		_, err = q.UpsertUserAssetField(ctx, sqlcgen.UpsertUserAssetFieldParams{
			NodeID: render.ID, Field: "rating", Value: "5", UserID: sql.NullInt64{Int64: e.userID, Valid: true},
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}

	copyID, err := e.move(t, render.ID, original.ID)
	if err != nil {
		t.Fatal(err)
	}
	edit := e.node(t, copyID)
	if want := filepath.Join(e.archive, "IMG_1_edit_1.jpg"); edit.FilePath != want {
		t.Fatalf("edit = %s, want %s", edit.FilePath, want)
	}
	if got := e.edge(t, original.ID, copyID); got.ReviewState != "CONFIRMED" || got.IsActive != 1 {
		t.Fatalf("edge = %+v", got)
	}
	tags, err := e.db.Reader.ListAssetTags(ctx, copyID)
	if err != nil || len(tags) != 1 || tags[0].Tag != "holiday" {
		t.Fatalf("tags = %+v, %v", tags, err)
	}
	items, err := e.db.Reader.ListSavedSearchItems(ctx, collection)
	if err != nil || !slices.ContainsFunc(items, func(i sqlcgen.ListSavedSearchItemsRow) bool { return i.NodeID == copyID }) {
		t.Fatalf("collection items = %+v, %v", items, err)
	}
	fields, err := e.db.Reader.ListAssetFields(ctx, copyID)
	if err != nil || !slices.ContainsFunc(fields, func(f sqlcgen.AssetField) bool { return f.Field == "rating" && f.Value == "5" }) {
		t.Fatalf("fields = %+v, %v", fields, err)
	}
	// Only the move's own edges are dropped; none makes the old file a parent.
	parents, err := e.db.Reader.ListEdgesByTarget(ctx, copyID)
	if err != nil {
		t.Fatal(err)
	}
	for _, edge := range parents {
		if edge.SourceNodeID == render.ID && edge.IsActive == 1 {
			t.Fatalf("the exports file is a parent of its copy: %+v", edge)
		}
	}

	e.pass(t)
	row := e.copyOf(t, copyID)
	if row.State != publish.StatePublished || content(t, row.Path) != content(t, edit.FilePath) {
		t.Fatalf("copy = %+v", row)
	}
	if exists(render.FilePath) {
		t.Fatal("the exports file is still there")
	}
}

func TestMoveFailedFilingLeavesExportsFile(t *testing.T) {
	for _, step := range []string{"copy", "tags", "hash", "rename", "commit"} {
		t.Run(step, func(t *testing.T) {
			e := newMoveEnv(t)
			original := e.original(t, "IMG_1.jpg", camera("R5", shot)...)
			path := filepath.Join(e.exports, "IMG_1_web.jpg")
			e.photo(t, path, camera("R5", shot)...)
			render := e.index(t, path)
			before := content(t, path)
			e.p.failStep = func(s string) error {
				if s == step {
					return errors.New("boom")
				}
				return nil
			}
			if _, err := e.move(t, render.ID, original.ID); err == nil {
				t.Fatal("moved")
			}
			e.pass(t)
			if content(t, path) != before {
				t.Fatal("the exports file changed")
			}
			if left := e.files(t, e.archive); len(left) != 1 {
				t.Fatalf("archive = %v", left)
			}
			if got := e.node(t, render.ID); got.LifecycleState != "ACTIVE" || got.FullHash == nil && render.FullHash != nil {
				t.Fatalf("node = %+v", got)
			}
			if _, err := e.db.Reader.GetLatestArchiveMove(context.Background(), render.ID); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("move recorded: %v", err)
			}
		})
	}
}

// A render with a manifest, filed as a final and as an edit: whichever step
// fails, the archive keeps nothing of it and exports keeps both files.
func TestMoveFailedFilingWithManifest(t *testing.T) {
	shared := []string{
		"copy", "hash", "manifest-stage", "index", "manifest-move", "manifest-index", "rename", "commit",
	}
	for as, steps := range map[string][]string{"final": shared, "edit": append([]string{"tags"}, shared...)} {
		for _, step := range steps {
			t.Run(as+" "+step, func(t *testing.T) {
				e := newMoveEnv(t)
				var original sqlcgen.MediaNode
				path := filepath.Join(e.exports, "trip.mp4")
				if as == "edit" {
					// exiftool writes the edit's lineage tags, so the video
					// has to be a file it can write.
					e.photo(t, filepath.Join(e.archive, "A001.mp4"))
					original = e.scan(t, filepath.Join(e.archive, "A001.mp4"))
					e.photo(t, path)
				} else {
					write(t, path, "the film")
				}
				manifest := path + ".dam.json"
				write(t, manifest, `{"version":"1","project_name":"trip","files":["A001.mp4"]}`)
				render := e.index(t, path)
				film, described := content(t, path), content(t, manifest)
				archived := e.tree(t, e.archive)
				failed := false
				e.p.failStep = func(s string) error {
					if s == step {
						failed = true
						return errors.New("boom")
					}
					return nil
				}
				if _, err := e.move(t, render.ID, original.ID); err == nil || !failed {
					t.Fatalf("err = %v, step reached = %v", err, failed)
				}
				e.pass(t)
				if content(t, path) != film || content(t, manifest) != described {
					t.Fatal("the exports files changed")
				}
				if left := e.tree(t, e.archive); !slices.Equal(left, archived) {
					t.Fatalf("archive = %v, want %v", left, archived)
				}
				if _, err := e.db.Reader.GetLatestArchiveMove(context.Background(), render.ID); !errors.Is(err, sql.ErrNoRows) {
					t.Fatalf("move recorded: %v", err)
				}
			})
		}
	}
}

// A manifest move that reports an error after the file arrived at its new name,
// as a link whose old name cannot be dropped does, leaves nothing behind.
func TestMoveAsEditManifestLeftByFailedMove(t *testing.T) {
	e := newMoveEnv(t)
	e.photo(t, filepath.Join(e.archive, "A001.mp4"))
	original := e.scan(t, filepath.Join(e.archive, "A001.mp4"))
	path := filepath.Join(e.exports, "trip.mp4")
	e.photo(t, path)
	write(t, path+".dam.json", `{"version":"1","project_name":"trip","files":["A001.mp4"]}`)
	render := e.index(t, path)
	archived := e.tree(t, e.archive)
	failed := false
	e.p.moveOps = storage.MoveOps{
		RenameNoReplace: func(string, string) error { return syscall.ENOSYS },
		Link: func(from, to string) error {
			err := os.Link(from, to)
			if err != nil || !strings.HasSuffix(to, manifestSuffix) {
				return err
			}
			failed = true
			// Any other error would fall back to a rename.
			return fs.ErrExist
		},
	}
	if _, err := e.move(t, render.ID, original.ID); err == nil || !failed {
		t.Fatalf("err = %v, step reached = %v", err, failed)
	}
	if left := e.tree(t, e.archive); !slices.Equal(left, archived) {
		t.Fatalf("archive = %v, want %v", left, archived)
	}
}

// tree lists the files under dir, hidden ones included.
func (e *moveEnv) tree(t *testing.T, dir string) []string {
	t.Helper()
	var files []string
	if err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, path)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return files
}

func TestMoveKeepsExportsFile(t *testing.T) {
	setup := func(t *testing.T) (*moveEnv, sqlcgen.MediaNode, int64) {
		e := newMoveEnv(t)
		render := e.exported(t, "trip.mp4", "the film")
		copyID, err := e.move(t, render.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		return e, render, copyID
	}
	t.Run("never published", func(t *testing.T) {
		e, render, _ := setup(t)
		// A foreign file takes the export folder's name, so publishing fails.
		write(t, filepath.Join(e.exports, "immich"), "in the way")
		e.pass(t)
		e.pass(t)
		if !exists(render.FilePath) || e.moveRow(t, render.ID).State != "PENDING" {
			t.Fatal("removed without a published copy")
		}
	})
	t.Run("changed on disk", func(t *testing.T) {
		e, render, _ := setup(t)
		write(t, render.FilePath, "the FILM")
		if err := os.Chtimes(render.FilePath, renderedAt, renderedAt); err != nil {
			t.Fatal(err)
		}
		e.pass(t)
		if content(t, render.FilePath) != "the FILM" {
			t.Fatal("a changed file was removed")
		}
		if m := e.moveRow(t, render.ID); m.State != "KEPT" || m.Note == "" {
			t.Fatalf("move = %+v", m)
		}
	})
	t.Run("archive copy damaged", func(t *testing.T) {
		e, render, copyID := setup(t)
		write(t, e.node(t, copyID).FilePath, "the fil")
		e.pass(t)
		if !exists(render.FilePath) {
			t.Fatal("removed although the archive copy differs")
		}
	})
	t.Run("archive copy rewritten and recorded", func(t *testing.T) {
		e, render, copyID := setup(t)
		node := e.node(t, copyID)
		write(t, node.FilePath, "another film")
		// What a rescan or the hash backfill records.
		hash, err := hashing.FullHash(strings.NewReader("another film"))
		if err != nil {
			t.Fatal(err)
		}
		if err := e.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			return q.UpdateMediaNodeFullHash(context.Background(), sqlcgen.UpdateMediaNodeFullHashParams{
				ID: copyID, FullHash: &hash,
			})
		}); err != nil {
			t.Fatal(err)
		}
		e.pass(t)
		e.pass(t)
		row := e.copyOf(t, copyID)
		if row.State != publish.StatePublished || content(t, row.Path) != "another film" {
			t.Fatalf("copy = %+v", row)
		}
		if content(t, render.FilePath) != "the film" || e.moveRow(t, render.ID).State != "PENDING" {
			t.Fatal("removed although neither copy holds the filed bytes")
		}
	})
	t.Run("archive copy trashed", func(t *testing.T) {
		e, render, copyID := setup(t)
		if err := e.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			return q.ArchiveMediaNode(context.Background(), copyID)
		}); err != nil {
			t.Fatal(err)
		}
		e.pass(t)
		if !exists(render.FilePath) {
			t.Fatal("removed without a live archive copy")
		}
	})
	t.Run("another video shares the manifest", func(t *testing.T) {
		e := newMoveEnv(t)
		manifest := filepath.Join(e.exports, "trip.dam.json")
		write(t, manifest, `{"version":"1","project_name":"trip","files":["A001.mp4"]}`)
		write(t, filepath.Join(e.exports, "trip.mov"), "another cut")
		render := e.exported(t, "trip.mp4", "the film")
		if _, err := e.move(t, render.ID, 0); err != nil {
			t.Fatal(err)
		}
		e.pass(t)
		if exists(render.FilePath) || !exists(manifest) {
			t.Fatalf("render %v, manifest %v", exists(render.FilePath), exists(manifest))
		}
	})
}

func TestMoveRefusals(t *testing.T) {
	e := newMoveEnv(t)
	archived := e.clip(t, "A001.mp4")
	if _, err := e.move(t, archived.ID, 0); !errors.Is(err, ErrNotMovable) {
		t.Fatalf("archive file = %v", err)
	}
	// The archive holds these bytes already.
	duplicate := e.exported(t, "copy.mp4", "the same bytes")
	if err := e.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		return q.ReleaseExportFullHash(context.Background(), duplicate.ID)
	}); err != nil {
		t.Fatal(err)
	}
	e.env.node(t, "held.mov", "the same bytes", "the same bytes")
	if _, err := e.move(t, duplicate.ID, 0); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("duplicate = %v", err)
	}
	// A video is no edit of a photo.
	photo := e.original(t, "IMG_1.jpg", camera("R5", shot)...)
	cut := e.exported(t, "cut.mp4", "a cut")
	if _, err := e.move(t, cut.ID, photo.ID); !errors.Is(err, ErrBadOriginal) {
		t.Fatalf("video under a photo = %v", err)
	}
	// A RAW would be published as a preview, so its move could never end.
	raw := e.exported(t, "DSC_0001.dng", "sensor data")
	if _, err := e.move(t, raw.ID, photo.ID); !errors.Is(err, ErrNotMovable) {
		t.Fatalf("raw = %v", err)
	}
	// A managed copy.
	render := e.exported(t, "trip.mp4", "the film")
	copyID, err := e.move(t, render.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	e.pass(t)
	row := e.copyOf(t, copyID)
	if _, err := e.move(t, row.CopyNodeID.Int64, 0); !errors.Is(err, ErrNotMovable) {
		t.Fatalf("managed copy = %v", err)
	}
}
