package httpapi

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/retire"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// The settings of docs/curation.md 8.2, each value through a real write.

func (e *retireEnv) pass(onReject string) []int64 {
	e.t.Helper()
	res, err := retire.Sync(context.Background(), e.srv.db, retire.Config{OnReject: onReject, Guard: e.srv.guard})
	require.NoError(e.t, err)
	return res.Trashed
}

func (e *retireEnv) setField(id int64, field, value string) {
	e.t.Helper()
	rec := publishReq(e.t, e.srv, http.MethodPut, fmt.Sprintf("/api/v1/assets/%d/fields/%s", id, field),
		fmt.Sprintf(`{"value":%q}`, value), "dam-admins")
	require.Equal(e.t, http.StatusOK, rec.Code, rec.Body.String())
}

func TestRetireOnRejectValues(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		value, lifecycle string
		open, trashed    int
	}{
		{config.RetireIgnore, "ACTIVE", 0, 0},
		{config.RetireReview, "ACTIVE", 1, 0},
		{config.RetireTrash, "TRASHED", 0, 1},
	} {
		t.Run(tc.value, func(t *testing.T) {
			t.Parallel()
			e := newRetireEnv(t, true)
			a := e.node("a.jpg")
			e.setField(a, "pick", "reject")
			assert.Len(t, e.pass(tc.value), tc.trashed)
			assert.Len(t, e.list("?trigger=REJECTED"), tc.open)
			assert.Len(t, e.list("?trigger=REJECTED&state=TRASHED"), tc.trashed)
			assert.Equal(t, tc.lifecycle, e.state(a))
			// Nothing is purged: the bytes are in place or in .trash/.
			var files []string
			require.NoError(t, filepath.WalkDir(e.root, func(path string, d fs.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					files = append(files, path)
				}
				return err
			}))
			assert.Len(t, files, 1)
		})
	}
}

// guardArchive adds the archive location usedClip makes to the guard.
func (e *retireEnv) guardArchive(id int64) {
	e.t.Helper()
	require.NoError(e.t, e.srv.guard.ReloadLocations([]storage.Location{
		{ID: e.loc, Name: "scratch", RootPath: e.root, Tier: "TIER1_LOCAL_SCRATCH"},
		{ID: id, Name: "archive", RootPath: e.root + "-archive", Tier: "TIER3_MASTER_ARCHIVE"},
	}))
}

// An automatic trash of an archive file is logical: the bytes stay.
func TestRetireTrashKeepsArchiveBytes(t *testing.T) {
	t.Parallel()
	e := newRetireEnv(t, true)
	_, film := e.usedClip() // makes the archive location
	node, err := e.srv.db.Reader.GetMediaNodeByID(context.Background(), film)
	require.NoError(t, err)
	e.guardArchive(node.StorageLocationID)
	path := filepath.Join(e.root+"-archive", "a.jpg")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte("a"), 0o600))
	a := e.nodeAt(node.StorageLocationID, path)
	e.setField(a, "pick", "reject")
	assert.Equal(t, []int64{a}, e.pass(config.RetireTrash))
	assert.Equal(t, "TRASHED", e.state(a))
	assert.FileExists(t, path)
}

func TestRetireTrashGuards(t *testing.T) {
	t.Parallel()
	e := newRetireEnv(t, true)
	rated, pinned, published, used := e.node("rated.jpg"), e.node("pinned.jpg"), e.node("published.jpg"), e.node("used.jpg")
	e.setField(rated, "rating", "4")
	setPublish(t, e.srv, "pin", pinned)
	setPublish(t, e.srv, "publish", published)
	e.edge(used, e.node("film.mp4"), "USED_IN")
	// A RAW whose camera JPEG is rated: the trash would take the JPEG.
	raw, jpeg := e.node("b.arw"), e.node("b.jpg")
	e.edge(raw, jpeg, "CAMERA_PAIR")
	e.setField(jpeg, "rating", "3")
	// A companion that is used in a film.
	raw2, jpeg2 := e.node("c.arw"), e.node("c.jpg")
	e.edge(raw2, jpeg2, "CAMERA_PAIR")
	e.edge(jpeg2, e.node("film2.mp4"), "USED_IN")
	rejected := []int64{rated, pinned, published, used, raw, raw2}
	for _, id := range rejected {
		e.setField(id, "pick", "reject")
	}

	assert.Empty(t, e.pass(config.RetireTrash))
	assert.Len(t, e.list("?trigger=REJECTED"), len(rejected), "each is listed for review instead")
	for _, id := range append(rejected, jpeg, jpeg2) {
		assert.Equal(t, "ACTIVE", e.state(id))
	}
	for _, name := range []string{"b.arw", "b.jpg", "c.arw", "c.jpg"} {
		assert.FileExists(t, filepath.Join(e.root, name), "a refused trash puts the files back")
	}
}

func TestRetireSwitchToTrashTrashesNothingListed(t *testing.T) {
	t.Parallel()
	for _, from := range []string{config.RetireReview, config.RetireIgnore} {
		t.Run(from, func(t *testing.T) {
			t.Parallel()
			e := newRetireEnv(t, true)
			var ids []int64
			for i := range 100 {
				ids = append(ids, e.node(fmt.Sprintf("%03d.jpg", i)))
				e.setField(ids[i], "pick", "reject")
			}
			e.pass(config.RetireReview)
			require.Len(t, e.list("?limit=500"), 100)
			// Going to ignore in between withdraws them all.
			e.pass(from)
			assert.Empty(t, e.pass(config.RetireTrash))
			assert.Len(t, e.list("?limit=500"), 100)
			for _, id := range ids {
				assert.Equal(t, "ACTIVE", e.state(id))
			}
			// A reject set again after the flag was cleared is new.
			e.setField(ids[0], "pick", "none")
			e.pass(config.RetireTrash)
			e.setField(ids[0], "pick", "reject")
			assert.Equal(t, []int64{ids[0]}, e.pass(config.RetireTrash))
		})
	}
}

// A file a person restores from the trash is listed, not trashed again.
func TestRetireRestoredFileIsNotTrashedAgain(t *testing.T) {
	t.Parallel()
	e := newRetireEnv(t, true)
	a := e.node("a.jpg")
	e.setField(a, "pick", "reject")
	require.Equal(t, []int64{a}, e.pass(config.RetireTrash))
	_, err := pipeline.RestoreTrashedAsset(context.Background(), e.srv.db, e.srv.guard, e.srv.log, a)
	require.NoError(t, err)
	assert.Empty(t, e.pass(config.RetireTrash))
	assert.Equal(t, "ACTIVE", e.state(a))
	assert.Len(t, e.list(""), 1)
}

func TestRetireKeepShowsAHiddenClipAgain(t *testing.T) {
	t.Parallel()
	e := newRetireEnv(t, true)
	clip, _ := e.usedClip()
	wantReason := func(want string) {
		t.Helper()
		assert.Equal(t, want, publishOf(t, e.srv, clip).Reason)
	}
	ctx := context.Background()
	e.tx(func(q *sqlcgen.Queries) error {
		user, err := q.CreateAttributionUser(ctx, sqlcgen.CreateAttributionUserParams{AuthProvider: "test", ExternalUid: "r", Username: "r"})
		if err != nil {
			return err
		}
		rule, err := q.CreateSavedSearch(ctx, sqlcgen.CreateSavedSearchParams{UserID: user, Name: "published", QueryJson: "{}", Shared: 1})
		if err != nil {
			return err
		}
		if err := q.SetSavedSearchPublish(ctx, sqlcgen.SetSavedSearchPublishParams{ID: rule.ID, PublishEnabled: 1}); err != nil {
			return err
		}
		_, err = q.UpsertSavedSearchItem(ctx, sqlcgen.UpsertSavedSearchItemParams{SavedSearchID: rule.ID, NodeID: clip, Mode: "INCLUDE", AddedByUserID: user})
		return err
	})
	wantReason("rule")
	_, err := retire.Sync(ctx, e.srv.db, retire.Config{OnUsedInFinal: config.RetireHideAndReview})
	require.NoError(t, err)
	wantReason("in_review")
	items := e.list("?trigger=USED_IN_FINAL")
	require.Len(t, items, 1)
	assert.Equal(t, 1, e.act("keep", items[0].ID).Body.Succeeded)
	wantReason("rule")
}

func TestRetireSettingsRefuseUnknownValues(t *testing.T) {
	t.Parallel()
	srv := settingsTestServer(t, settingsTestKey(t), []string{"dam-admins"})
	for key, bad := range map[string]string{"retire.onReject": "hide_and_review", "retire.onUsedInFinal": "trash"} {
		for _, value := range []string{bad, "hide", ""} {
			rec := publishReq(t, srv, http.MethodPut, "/api/v1/settings", fmt.Sprintf(`{"set":{%q:%q}}`, key, value), "dam-admins")
			assert.Equal(t, http.StatusUnprocessableEntity, rec.Code, "%s=%q: %s", key, value, rec.Body.String())
		}
		rec := publishReq(t, srv, http.MethodPut, "/api/v1/settings", fmt.Sprintf(`{"set":{%q:"review"}}`, key), "dam-admins")
		assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}
}

// A film rejected in the same pass as its clip still protects the clip.
func TestRetireTrashedFilmStillProtectsItsClip(t *testing.T) {
	t.Parallel()
	e := newRetireEnv(t, true)
	film, clip := e.node("film.mp4"), e.node("clip.mp4") // the film is trashed first
	e.edge(clip, film, "USED_IN")
	e.setField(film, "pick", "reject")
	e.setField(clip, "pick", "reject")
	assert.Equal(t, []int64{film}, e.pass(config.RetireTrash))
	assert.Equal(t, "ACTIVE", e.state(clip))
}

// A clip listed as used, then withdrawn, has been listed before.
func TestRetireWithdrawnUsedClipIsNotTrashed(t *testing.T) {
	t.Parallel()
	e := newRetireEnv(t, true)
	clip, film := e.usedClip()
	e.pass(config.RetireReview)
	require.Len(t, e.list(""), 1)
	e.tx(func(q *sqlcgen.Queries) error { return q.MarkNodeTrashed(context.Background(), film) })
	e.pass(config.RetireReview)
	require.Empty(t, e.list(""))
	e.setField(clip, "pick", "reject")
	assert.Empty(t, e.pass(config.RetireTrash))
	assert.Equal(t, "ACTIVE", e.state(clip))
}

// A hidden clip that is re-saved stays hidden, under any later setting, even
// when it was saved twice before the next pass.
func TestRetireHiddenClipStaysHiddenWhenResaved(t *testing.T) {
	t.Parallel()
	e := newRetireEnv(t, true)
	ctx := context.Background()
	clip, _ := e.usedClip()
	_, err := retire.Sync(ctx, e.srv.db, retire.Config{OnUsedInFinal: config.RetireHideAndReview})
	require.NoError(t, err)
	resave := func(old int64, name string) int64 {
		next := e.nodeAt(e.loc, filepath.Join(e.root, name))
		e.tx(func(q *sqlcgen.Queries) error {
			if err := q.ArchiveMediaNode(ctx, old); err != nil {
				return err
			}
			return q.SetSupersededBy(ctx, sqlcgen.SetSupersededByParams{ID: old, SupersededBy: sql.NullInt64{Int64: next, Valid: true}})
		})
		return next
	}
	next := resave(resave(clip, "resaved.mp4"), "resaved-again.mp4")
	// Before the pass, the new version is already held back.
	rows, err := e.srv.db.Reader.ListPublishNodes(ctx, fmt.Sprintf("[%d]", next))
	require.NoError(t, err)
	assert.EqualValues(t, 1, rows[0].InReview)
	e.pass(config.RetireReview)
	items := e.list("")
	require.Len(t, items, 1)
	assert.Equal(t, next, items[0].NodeID)
	rows, err = e.srv.db.Reader.ListPublishNodes(ctx, fmt.Sprintf("[%d]", next))
	require.NoError(t, err)
	assert.EqualValues(t, 1, rows[0].InReview)
}

// A device delete counts as listed before: with onReject=trash, a later reject
// of that file is listed for review, not trashed.
func TestRetireTrashSparesDeviceDeletes(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"", "keep", "trash"} {
		t.Run("closed by "+action, func(t *testing.T) {
			t.Parallel()
			e := newRetireEnv(t, true)
			a := e.node("a.jpg")
			e.deviceDelete(a)
			if action != "" {
				require.Equal(t, 1, e.act(action, e.list("")[0].ID).Body.Succeeded)
			}
			if action == "trash" {
				rec := publishReq(t, e.srv, http.MethodPost, fmt.Sprintf("/api/v1/assets/%d/restore", a), "", "dam-admins")
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			}
			e.setField(a, "pick", "reject")
			assert.Empty(t, e.pass(config.RetireTrash))
			assert.Equal(t, "ACTIVE", e.state(a))
			assert.Len(t, e.list("?trigger=REJECTED"), 1)
		})
	}
}
