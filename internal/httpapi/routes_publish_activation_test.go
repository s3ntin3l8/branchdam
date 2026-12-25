package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	auditPkg "github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/publish"
	"github.com/s3ntin3l8/branchdam/internal/settings"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// activationLib is a ruleLib whose server uploads, exports automatically and
// can turn publishing on.
func activationLib(t *testing.T, autoExport bool) *ruleLib {
	t.Helper()
	ctx := context.Background()
	l := newRuleLib(t)
	rows, err := l.srv.db.Reader.ListStorageLocations(ctx)
	require.NoError(t, err)
	var locations []storage.Location
	for _, r := range rows {
		locations = append(locations, storage.Location{ID: r.ID, Name: r.Name, RootPath: r.RootPath, Tier: r.Tier})
	}
	guard := storage.NewGuard(locations)
	l.srv.guard = guard
	base := *l.srv.cfg()
	base.Immich.AutoExport = autoExport
	store, err := settings.NewStore(ctx, l.srv.db, base, settingsTestKey(t), nil)
	require.NoError(t, err)
	l.srv.cfgProvider, l.srv.settingsStore = store, store
	l.worker = publish.NewWorker(l.srv.db, guard, nil,
		func() bool { return store.Effective().Publish.Enabled }, func() string { return l.exports },
		publish.WithRules(NewPublishRuleFilter(l.srv.db)))
	return l
}

// upload sends a file through the browser upload route and returns its node.
func (l *ruleLib) upload(name, content string) sqlcgen.MediaNode {
	l.t.Helper()
	req, _ := createMultipartUploadRequest(l.t, name, []byte(content), nil)
	req.Header.Set("X-Authentik-Username", "admin")
	req.Header.Set("X-Authentik-Groups", "dam-admins")
	rec := httptest.NewRecorder()
	l.srv.Handler().ServeHTTP(rec, req)
	require.Equal(l.t, http.StatusCreated, rec.Code, rec.Body.String())
	var resp WebUploadResponse
	require.NoError(l.t, json.Unmarshal(rec.Body.Bytes(), &resp))
	node, err := l.srv.db.Reader.GetMediaNodeByUUID(context.Background(), resp.NodeUUID)
	require.NoError(l.t, err)
	return node
}

type exportFile struct {
	content string
	mtime   time.Time
	info    os.FileInfo
}

func (l *ruleLib) exportFiles() map[string]exportFile {
	l.t.Helper()
	out := map[string]exportFile{}
	require.NoError(l.t, filepath.WalkDir(l.exports, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out[path] = exportFile{content: string(content), mtime: info.ModTime(), info: info}
		return nil
	}))
	return out
}

func assertSameExports(t *testing.T, before, after map[string]exportFile) {
	t.Helper()
	require.Len(t, after, len(before))
	for path, b := range before {
		a, ok := after[path]
		require.True(t, ok, path)
		assert.Equal(t, b.content, a.content, path)
		assert.Equal(t, b.mtime, a.mtime, path)
		assert.True(t, os.SameFile(b.info, a.info), path)
	}
}

func (l *ruleLib) previewBody(body map[string]any) publishPreviewDTO {
	l.t.Helper()
	rec := l.admin(http.MethodPost, "/api/v1/publish/preview", body)
	require.Equal(l.t, http.StatusOK, rec.Code, rec.Body.String())
	var dto publishPreviewDTO
	require.NoError(l.t, json.Unmarshal(rec.Body.Bytes(), &dto))
	return dto
}

func (l *ruleLib) activate(photosRule bool) publishPreviewDTO {
	l.t.Helper()
	p := l.previewBody(map[string]any{"activate": map[string]any{"photosRule": photosRule}})
	rec := l.admin(http.MethodPost, "/api/v1/publish/activate", map[string]any{"photosRule": photosRule, "token": p.Token})
	require.Equal(l.t, http.StatusOK, rec.Code, rec.Body.String())
	return p
}

func (l *ruleLib) pass() {
	l.t.Helper()
	require.NoError(l.t, l.worker.Pass(context.Background(), true))
}

func (l *ruleLib) adoptedCopy(source int64) sqlcgen.PublishedCopy {
	l.t.Helper()
	row, err := l.srv.db.Reader.GetPublishedCopyBySource(context.Background(), source)
	require.NoError(l.t, err)
	return row
}

func TestPublishActivationReplacesAutoExport(t *testing.T) {
	t.Parallel()
	l := activationLib(t, true)
	before := l.upload("before.jpg", "before activation")
	edges, err := l.srv.db.Reader.ListEdgesBySource(context.Background(), before.ID)
	require.NoError(t, err)
	require.Len(t, edges, 1)
	assert.Equal(t, "immich_export", edges[0].Resolver)
	exports := l.exportFiles()
	require.Len(t, exports, 1)

	p := l.activate(false)
	assert.Zero(t, p.ToPublish)
	assert.Zero(t, p.ToUnpublish)
	require.NotNil(t, p.Activation)
	assert.EqualValues(t, 1, p.Activation.Adopted)
	assert.True(t, p.Activation.PhotosRuleOffered)
	_, _, found := findActorAuditRow(t, l.srv, auditPkg.EventPublishActivated)
	assert.True(t, found)

	l.upload("after.jpg", "after activation")
	l.pass()
	assertSameExports(t, exports, l.exportFiles())
	assert.Equal(t, "adopted", publishOf(t, l.srv, before.ID).Reason)

	// Once only.
	rec := l.admin(http.MethodPost, "/api/v1/publish/activate", map[string]any{"token": p.Token})
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	rec = l.admin(http.MethodPost, "/api/v1/publish/preview", map[string]any{"activate": map[string]any{}})
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())

	// The automatic export is shown as replaced, and publishing cannot be
	// switched off by dropping its row.
	rec = l.admin(http.MethodGet, "/api/v1/settings", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	autoExport := findField(t, decodeSettingsBody(t, rec), "immich.autoExport")
	assert.False(t, autoExport.Editable)
	assert.Contains(t, autoExport.ReadOnlyReason, "replaced by publishing")
	err = l.srv.settingsStore.Apply(context.Background(), nil, []string{"publish.enabled"}, "test")
	assert.ErrorIs(t, err, settings.ErrNotEditable)
	for _, write := range []struct {
		set   map[string]any
		unset []string
	}{{set: map[string]any{"immich.autoExport": false}}, {unset: []string{"immich.autoExport"}}} {
		err := l.srv.settingsStore.Apply(context.Background(), write.set, write.unset, "test")
		assert.ErrorIs(t, err, settings.ErrNotEditable)
	}
	assert.True(t, l.srv.cfg().Publish.Enabled)
}

func TestPublishActivationPhotosRule(t *testing.T) {
	t.Parallel()
	l := activationLib(t, true)
	p := l.activate(true)
	// The two photos the library already had.
	assert.EqualValues(t, 2, p.ToPublish)
	l.upload("new.jpg", "new photo")
	l.pass()
	assert.Len(t, l.exportFiles(), 3)

	// Collection names are unique ignoring case.
	taken := activationLib(t, true)
	taken.create("admin", "dam-admins", "photos to immich", map[string]any{})
	refused := taken.admin(http.MethodPost, "/api/v1/publish/preview", map[string]any{"activate": map[string]any{"photosRule": true}})
	assert.Equal(t, http.StatusUnprocessableEntity, refused.Code, refused.Body.String())

	off := activationLib(t, false)
	rec := off.admin(http.MethodPost, "/api/v1/publish/preview", map[string]any{"activate": map[string]any{"photosRule": true}})
	assert.Equal(t, http.StatusUnprocessableEntity, rec.Code, rec.Body.String())
	assert.Zero(t, off.activate(false).ToPublish)
	off.pass()
	assert.Empty(t, off.exportFiles())
}

func TestPublishActivationAdoptsWithoutTouchingFiles(t *testing.T) {
	t.Parallel()
	l := activationLib(t, true)
	linked := l.upload("linked.jpg", "linked export")
	l.srv.linkImmichExport = func(src, dst string) error {
		return &os.LinkError{Op: "link", Old: src, New: dst, Err: syscall.EXDEV}
	}
	copied := l.upload("copied.jpg", "copied export")
	overwritten := l.upload("overwritten.jpg", "overwritten export")
	over := l.adoptableCopy(overwritten.ID)
	require.NoError(t, os.WriteFile(over, []byte("a render saved over the export"), 0o644))
	// The archive file is rewritten, as a metadata write does.
	require.NoError(t, os.Remove(linked.FilePath))
	require.NoError(t, os.WriteFile(linked.FilePath, []byte("linked export, stamped"), 0o644))
	hand := filepath.Join(l.exports, "immich", "render.jpg")
	require.NoError(t, os.WriteFile(hand, []byte("dropped by hand"), 0o644))
	// A scan found it, and its edge names the export resolver: the node's
	// origin alone keeps it from being taken for an export.
	l.scannedExport(l.photos[0], hand)
	exports := l.exportFiles()

	l.activate(false)
	l.pass()
	assertSameExports(t, exports, l.exportFiles())
	assert.Equal(t, publish.StatePublished, l.adoptedCopy(linked.ID).State)
	assert.Equal(t, publish.StatePublished, l.adoptedCopy(copied.ID).State)
	assert.Equal(t, publish.StateConflict, l.adoptedCopy(overwritten.ID).State)
	held, err := l.srv.db.Reader.PublishPathReserved(context.Background(), hand)
	require.NoError(t, err)
	assert.Zero(t, held, "a file put there by hand gets no row")

	// Only copies that nothing publishes go.
	rec := l.admin(http.MethodPost, "/api/v1/publish/overrides", map[string]any{"ids": []int64{copied.ID}, "action": "publish"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	p := l.previewBody(map[string]any{"applyRules": true})
	// linked and overwritten.
	assert.EqualValues(t, 2, p.ToUnpublish)
	rec = l.admin(http.MethodPost, "/api/v1/publish/apply-rules", map[string]any{"token": "stale"})
	assert.Equal(t, http.StatusConflict, rec.Code)
	rec = l.admin(http.MethodPost, "/api/v1/publish/apply-rules", map[string]any{"token": p.Token})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	l.pass()
	after := l.exportFiles()
	assert.Len(t, after, 3)
	assert.Contains(t, after, l.adoptedCopy(copied.ID).Path)
	assert.Contains(t, after, over, "the only copy of that render stays")
	assert.Contains(t, after, hand)
	_, _, found := findActorAuditRow(t, l.srv, auditPkg.EventPublishRulesApplied)
	assert.True(t, found)
}

// scannedExport records a file in exports the way a scan does, then hangs it
// on source with the automatic export's edge.
func (l *ruleLib) scannedExport(source int64, path string) {
	l.t.Helper()
	ctx := context.Background()
	info, err := os.Stat(path)
	require.NoError(l.t, err)
	require.NoError(l.t, l.srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		locations, err := q.ListStorageLocations(ctx)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(locations, func(r sqlcgen.StorageLocation) bool { return r.Tier == "TIER2_EXPORTS" })
		uuid, err := clock.NewV7()
		if err != nil {
			return err
		}
		node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: uuid.String(), StorageLocationID: locations[i].ID, FilePath: path,
			FileName: filepath.Base(path), FileExt: "jpg", SizeBytes: info.Size(),
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		if err := q.SetNodeOrigin(ctx, sqlcgen.SetNodeOriginParams{
			NodeID: node.ID, Kind: sql.NullString{String: "scan", Valid: true},
		}); err != nil {
			return err
		}
		_, err = q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: source, TargetNodeID: node.ID, RelationshipType: "FINAL_EXPORT",
			Confidence: 1, Tier: 1, Resolver: "immich_export", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	}))
}

// A rule keeps the adopted copy it selects; the others go.
func TestPublishActivationApplyRulesKeepsRuleMatches(t *testing.T) {
	t.Parallel()
	l := activationLib(t, true)
	photo := l.upload("matched.jpg", "matched by the rule")
	clip := l.upload("unmatched.mp4", "selected by nothing")
	matched, unmatched := l.adoptableCopy(photo.ID), l.adoptableCopy(clip.ID)
	l.activate(false)
	l.enable(l.create("admin", "dam-admins", "photos", map[string]any{"mediaType": "photo"}))
	l.pass()
	require.Contains(t, l.exportFiles(), unmatched, "adopted copies stay until the rules are applied")

	p := l.previewBody(map[string]any{"applyRules": true})
	assert.EqualValues(t, 1, p.ToUnpublish)
	rec := l.admin(http.MethodPost, "/api/v1/publish/apply-rules", map[string]any{"token": p.Token})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	l.pass()
	after := l.exportFiles()
	assert.Contains(t, after, matched)
	assert.NotContains(t, after, unmatched)
}

// adoptableCopy is the path of a source's automatic export.
func (l *ruleLib) adoptableCopy(source int64) string {
	l.t.Helper()
	rows, err := l.srv.db.Reader.ListAdoptableExports(context.Background())
	require.NoError(l.t, err)
	for _, r := range rows {
		if r.SourceNodeID == source {
			return r.CopyPath
		}
	}
	l.t.Fatalf("no export of node %d", source)
	return ""
}

func TestPublishActivationRejectsAndTrash(t *testing.T) {
	t.Parallel()
	l := activationLib(t, true)
	kept := l.upload("kept.jpg", "kept")
	rejected := l.upload("rejected.jpg", "rejected")
	rec := l.admin(http.MethodPut, "/api/v1/assets/"+strconv.FormatInt(rejected.ID, 10)+"/fields/pick",
		map[string]any{"value": "reject"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	path := l.adoptableCopy(kept.ID)

	p := l.activate(false)
	assert.EqualValues(t, 1, p.ToUnpublish)
	assert.EqualValues(t, 1, p.Activation.Rejected)
	l.pass()
	exports := l.exportFiles()
	assert.Len(t, exports, 1)
	assert.Contains(t, exports, path)

	id := strconv.FormatInt(kept.ID, 10)
	rec = l.admin(http.MethodDelete, "/api/v1/assets/"+id, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	l.pass()
	assert.Empty(t, l.exportFiles())
	rec = l.admin(http.MethodPost, "/api/v1/assets/"+id+"/restore", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	l.pass()
	assert.Contains(t, l.exportFiles(), path)
}

func TestPublishActivationFailureChangesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	l := activationLib(t, true)
	first := l.upload("first.jpg", "first")
	adopter := &publish.Adopter{Guard: l.srv.guard}
	adoptions, err := adopter.Find(ctx, l.srv.db.Reader)
	require.NoError(t, err)
	require.Len(t, adoptions, 1)

	boom := errors.New("boom")
	err = l.srv.settingsStore.ActivatePublishing(ctx, "test", func(q *sqlcgen.Queries) error {
		require.NoError(t, publish.AdoptTx(ctx, q, adoptions))
		require.NoError(t, createPhotosRuleTx(ctx, q, first.UploadedByUserID.Int64))
		return boom
	})
	require.ErrorIs(t, err, boom)
	assert.False(t, l.srv.cfg().Publish.Enabled)
	_, err = l.srv.db.Reader.GetPublishedCopyBySource(ctx, first.ID)
	assert.Error(t, err)
	rules, err := l.srv.db.Reader.ListPublishRules(ctx)
	require.NoError(t, err)
	assert.Empty(t, rules)
	l.upload("second.jpg", "second")
	assert.Len(t, l.exportFiles(), 2, "the automatic export still runs")
}

func TestPublishActivationSuccessorsForeignFilesAndUnmounted(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	l := activationLib(t, true)
	old := l.upload("edited.jpg", "as uploaded")
	export := l.adoptableCopy(old.ID)

	// Rewritten and picked up by a scan: the export hangs on the old version.
	successor := l.file("edited-v2.jpg")
	require.NoError(t, l.srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		if err := q.ArchiveMediaNode(ctx, old.ID); err != nil {
			return err
		}
		return q.SetSupersededBy(ctx, sqlcgen.SetSupersededByParams{
			ID: old.ID, SupersededBy: sql.NullInt64{Int64: successor, Valid: true},
		})
	}))
	assert.Equal(t, export, l.adoptableCopy(successor))

	// An exports folder that is not there fails activation as a whole.
	away := l.exports + ".away"
	require.NoError(t, os.Rename(l.exports, away))
	require.NoError(t, os.MkdirAll(l.exports, 0o755))
	p := l.previewBody(map[string]any{"activate": map[string]any{}})
	rec := l.admin(http.MethodPost, "/api/v1/publish/activate", map[string]any{"token": p.Token})
	assert.Equal(t, http.StatusInternalServerError, rec.Code, rec.Body.String())
	assert.False(t, l.srv.cfg().Publish.Enabled)
	require.NoError(t, os.Remove(l.exports))
	require.NoError(t, os.Rename(away, l.exports))

	l.activate(false)
	assert.Equal(t, publish.StatePublished, l.adoptedCopy(successor).State)
}
