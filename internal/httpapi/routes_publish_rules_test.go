package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	auditPkg "github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/publish"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// ruleLib is a server with real files and a publish worker over them.
type ruleLib struct {
	t             *testing.T
	srv           *Server
	worker        *publish.Worker
	archive       string
	exports       string
	locationID    int64
	photos, clips []int64
}

func newRuleLib(t *testing.T) *ruleLib {
	t.Helper()
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	l := &ruleLib{t: t, srv: newAuditWiredServer(t, true, true, nil),
		archive: filepath.Join(root, "archive"), exports: filepath.Join(root, "exports")}
	require.NoError(t, os.MkdirAll(l.archive, 0o755))
	require.NoError(t, os.MkdirAll(l.exports, 0o755))
	locations := []storage.Location{
		{Name: "archive", RootPath: l.archive, Tier: "TIER3_MASTER_ARCHIVE"},
		{Name: "exports", RootPath: l.exports, Tier: "TIER2_EXPORTS"},
	}
	require.NoError(t, l.srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		for i, loc := range locations {
			row, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
				Name: loc.Name, RootPath: loc.RootPath, Tier: loc.Tier,
			})
			if err != nil {
				return err
			}
			locations[i].ID = row.ID
		}
		return nil
	}))
	l.locationID = locations[0].ID
	l.worker = publish.NewWorker(l.srv.db, storage.NewGuard(locations), nil,
		func() bool { return true }, func() string { return l.exports },
		publish.WithRules(NewPublishRuleFilter(l.srv.db)))
	l.photos = []int64{l.file("a.jpg"), l.file("b.jpg")}
	l.clips = []int64{l.file("c.mp4")}
	return l
}

func (l *ruleLib) file(name string) int64 {
	l.t.Helper()
	path := filepath.Join(l.archive, name)
	require.NoError(l.t, os.WriteFile(path, []byte(name), 0o644))
	var id int64
	require.NoError(l.t, l.srv.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		uuid, err := clock.NewV7()
		if err != nil {
			return err
		}
		row, err := q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid: uuid.String(), StorageLocationID: l.locationID, FilePath: path, FileName: name,
			FileExt: strings.TrimPrefix(filepath.Ext(name), "."), SizeBytes: int64(len(name)),
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		id = row.ID
		return err
	}))
	return id
}

func (l *ruleLib) req(method, path string, body any, user, group string) *httptest.ResponseRecorder {
	l.t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(l.t, err)
	req := httptest.NewRequest(method, path, strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Authentik-Username", user)
	req.Header.Set("X-Authentik-Groups", group)
	rec := httptest.NewRecorder()
	l.srv.Handler().ServeHTTP(rec, req)
	return rec
}

func (l *ruleLib) admin(method, path string, body any) *httptest.ResponseRecorder {
	return l.req(method, path, body, "admin", "dam-admins")
}

func (l *ruleLib) create(user, group, name string, query map[string]any) string {
	l.t.Helper()
	rec := l.req(http.MethodPost, "/api/v1/collections",
		map[string]any{"name": name, "query": query, "shared": true}, user, group)
	require.Equal(l.t, http.StatusOK, rec.Code, rec.Body.String())
	var dto collectionDTO
	require.NoError(l.t, json.Unmarshal(rec.Body.Bytes(), &dto))
	return strconv.FormatInt(dto.ID, 10)
}

func (l *ruleLib) preview(id string, change map[string]any) publishPreviewDTO {
	l.t.Helper()
	change["collectionId"], _ = strconv.ParseInt(id, 10, 64)
	rec := l.admin(http.MethodPost, "/api/v1/publish/preview", change)
	require.Equal(l.t, http.StatusOK, rec.Code, rec.Body.String())
	var dto publishPreviewDTO
	require.NoError(l.t, json.Unmarshal(rec.Body.Bytes(), &dto))
	return dto
}

func (l *ruleLib) enable(id string) {
	l.t.Helper()
	p := l.preview(id, map[string]any{"enabled": true})
	rec := l.admin(http.MethodPut, "/api/v1/collections/"+id+"/publish", map[string]any{"enabled": true, "token": p.Token})
	require.Equal(l.t, http.StatusOK, rec.Code, rec.Body.String())
}

// apply runs one worker pass and returns how many files appeared and left.
func (l *ruleLib) apply() (added, removed int64) {
	l.t.Helper()
	list := func() map[string]bool {
		out := map[string]bool{}
		require.NoError(l.t, filepath.WalkDir(l.exports, func(path string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				out[d.Name()] = true
			}
			return err
		}))
		return out
	}
	before := list()
	require.NoError(l.t, l.worker.Pass(context.Background(), false))
	after := list()
	for name := range after {
		if !before[name] {
			added++
		}
	}
	for name := range before {
		if !after[name] {
			removed++
		}
	}
	return added, removed
}

func (l *ruleLib) applies(p publishPreviewDTO) {
	l.t.Helper()
	added, removed := l.apply()
	assert.Equal(l.t, p.ToPublish, added, "published")
	assert.Equal(l.t, p.ToUnpublish, removed, "unpublished")
}

func TestPublishRuleDryRunMatchesApply(t *testing.T) {
	t.Parallel()
	l := newRuleLib(t)
	id := l.create("admin", "dam-admins", "photos", map[string]any{"mediaType": "photo"})
	path := "/api/v1/collections/" + id

	p := l.preview(id, map[string]any{"enabled": true})
	assert.Equal(t, int64(2), p.ToPublish)
	assert.Equal(t, map[string]int64{"rule": 2}, p.ByReason)
	added, _ := l.apply()
	assert.Zero(t, added, "a preview changes nothing")
	rec := l.admin(http.MethodPut, path+"/publish", map[string]any{"enabled": true, "token": p.Token})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"publishEnabled":true`)
	l.applies(p)
	_, _, found := findActorAuditRow(t, l.srv, auditPkg.EventCollectionPublishChanged)
	assert.True(t, found)

	got := publishOf(t, l.srv, l.photos[0])
	assert.Equal(t, "rule", got.Reason)
	require.Len(t, got.Rules, 1)
	assert.Equal(t, "photos", got.Rules[0].Name)

	// New filters.
	query := map[string]any{"mediaType": "video"}
	body := map[string]any{"name": "photos", "query": query, "shared": true}
	assert.Equal(t, http.StatusUnprocessableEntity, l.admin(http.MethodPut, path, body).Code, "no token")
	p = l.preview(id, map[string]any{"query": query})
	assert.Equal(t, int64(1), p.ToPublish)
	assert.Equal(t, int64(2), p.ToUnpublish)
	body["token"] = p.Token
	rec = l.admin(http.MethodPut, path, body)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	l.applies(p)

	// Item changes.
	items := map[string]any{"add": []int64{l.photos[0]}}
	assert.Equal(t, http.StatusUnprocessableEntity, l.admin(http.MethodPost, path+"/items", items).Code, "no token")
	p = l.preview(id, map[string]any{"add": []int64{l.photos[0]}})
	assert.Equal(t, int64(1), p.ToPublish)
	items["token"] = p.Token
	rec = l.admin(http.MethodPost, path+"/items", items)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	l.applies(p)

	// Off.
	p = l.preview(id, map[string]any{"enabled": false})
	assert.Equal(t, int64(2), p.ToUnpublish)
	rec = l.admin(http.MethodPut, path+"/publish", map[string]any{"enabled": false, "token": p.Token})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	l.applies(p)
}

func TestPublishRuleStaleToken(t *testing.T) {
	t.Parallel()
	l := newRuleLib(t)
	id := l.create("admin", "dam-admins", "photos", map[string]any{"mediaType": "photo"})
	p := l.preview(id, map[string]any{"enabled": true})
	l.file("new.jpg")
	rec := l.admin(http.MethodPut, "/api/v1/collections/"+id+"/publish", map[string]any{"enabled": true, "token": p.Token})
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	added, _ := l.apply()
	assert.Zero(t, added)
}

func TestPublishRuleRefusals(t *testing.T) {
	t.Parallel()
	l := newRuleLib(t)
	for name, query := range map[string]map[string]any{
		"smart": {"smart": "a red car"}, "trashed": {"lifecycleState": "TRASHED"},
		"published": {"published": "yes"},
	} {
		id := l.create("admin", "dam-admins", name, query)
		rec := l.admin(http.MethodPost, "/api/v1/publish/preview",
			map[string]any{"collectionId": json.Number(id), "enabled": true})
		assert.Equal(t, http.StatusUnprocessableEntity, rec.Code, "%s: %s", name, rec.Body.String())
	}

	// A non-admin's collection, once it publishes, is frozen for them.
	id := l.create("bob", "viewers", "bobs", map[string]any{"mediaType": "photo"})
	path := "/api/v1/collections/" + id
	assert.Equal(t, http.StatusForbidden, l.req(http.MethodPut, path+"/publish",
		map[string]any{"enabled": true, "token": "x"}, "bob", "viewers").Code)
	assert.Equal(t, http.StatusForbidden, l.req(http.MethodPost, "/api/v1/publish/preview",
		map[string]any{"collectionId": json.Number(id), "enabled": true}, "bob", "viewers").Code)
	l.enable(id)
	private := l.req(http.MethodPost, "/api/v1/collections",
		map[string]any{"name": "private", "query": map[string]any{"mediaType": "video"}}, "admin", "dam-admins")
	require.Equal(t, http.StatusOK, private.Code, private.Body.String())
	var dto collectionDTO
	require.NoError(t, json.Unmarshal(private.Body.Bytes(), &dto))
	require.False(t, dto.Shared)
	privateID := strconv.FormatInt(dto.ID, 10)
	p := l.preview(privateID, map[string]any{"enabled": true})
	enabled := l.admin(http.MethodPut, "/api/v1/collections/"+privateID+"/publish",
		map[string]any{"enabled": true, "token": p.Token})
	require.Equal(t, http.StatusOK, enabled.Code, enabled.Body.String())
	require.NoError(t, json.Unmarshal(enabled.Body.Bytes(), &dto))
	assert.True(t, dto.Shared, "enabling shares")
	assert.True(t, dto.PublishEnabled)
	off := l.preview(privateID, map[string]any{"enabled": false})
	require.Equal(t, http.StatusOK, l.admin(http.MethodPut, "/api/v1/collections/"+privateID+"/publish",
		map[string]any{"enabled": false, "token": off.Token}).Code)
	rename := map[string]any{"name": "renamed", "query": map[string]any{"mediaType": "photo"}, "shared": true}
	assert.Equal(t, http.StatusForbidden, l.req(http.MethodPut, path, rename, "bob", "viewers").Code)
	assert.Equal(t, http.StatusForbidden, l.req(http.MethodPost, path+"/items",
		map[string]any{"add": l.photos, "token": "x"}, "bob", "viewers").Code)
	assert.Equal(t, http.StatusForbidden, l.req(http.MethodDelete, path, nil, "bob", "viewers").Code)

	rename["shared"] = false
	assert.Equal(t, http.StatusUnprocessableEntity, l.admin(http.MethodPut, path, rename).Code, "stays shared")
	rename["shared"] = true
	rec := l.admin(http.MethodPut, path, rename)
	assert.Equal(t, http.StatusOK, rec.Code, "a rename needs no token: %s", rec.Body.String())

	// An assistant acting for an admin is refused.
	asAssistant := auth.ContextWithOAuth(context.Background(), auth.Principal{
		Kind: auth.KindUser, Name: "alice", ExternalUID: "uid-alice",
		AuthProvider: auth.AuthProviderOAuth, UserID: 1, Authenticated: true,
	}, []string{"mcp:review"}, true)
	_, err := l.srv.handleCollectionPublish(asAssistant, &CollectionPublishInput{ID: 1})
	require.ErrorContains(t, err, "managed by an admin")
	_, err = l.srv.handlePublishPreview(asAssistant, &PublishPreviewInput{})
	require.ErrorContains(t, err, "managed by an admin")

	// Deleting a publishing collection unpublishes its files.
	added, _ := l.apply()
	assert.Equal(t, int64(2), added)
	require.Equal(t, http.StatusOK, l.admin(http.MethodDelete, path, nil).Code)
	_, removed := l.apply()
	assert.Equal(t, int64(2), removed)
}

func TestPublishRulePreviewWithABrokenRule(t *testing.T) {
	t.Parallel()
	l := newRuleLib(t)
	id := l.create("admin", "dam-admins", "photos", map[string]any{"mediaType": "photo"})
	l.enable(id)
	added, _ := l.apply()
	require.Equal(t, int64(2), added)

	// A stored filter the server no longer knows.
	require.NoError(t, l.srv.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		rules, err := q.ListPublishRules(context.Background())
		if err != nil {
			return err
		}
		row, err := q.GetVisibleSavedSearch(context.Background(), sqlcgen.GetVisibleSavedSearchParams{ID: rules[0].ID})
		if err != nil {
			return err
		}
		_, err = q.UpdateSavedSearch(context.Background(), sqlcgen.UpdateSavedSearchParams{
			ID: row.ID, UserID: row.UserID, Name: row.Name, QueryJson: `{"nope":true}`, Shared: 1,
		})
		return err
	}))

	// The held files report their copies, not a decision without the rule.
	require.NoError(t, l.worker.Pass(context.Background(), true))
	assertPublish(t, l.srv, l.photos[0], publishStatePublished, publishReasonRuleError)
	assertPublish(t, l.srv, l.clips[0], publishStateNotPublished, publishReasonRuleError)

	// Switching another rule on: its matches that have no copy yet are counted.
	l.file("d.mp4")
	videos := l.create("admin", "dam-admins", "videos", map[string]any{"mediaType": "video"})
	p := l.preview(videos, map[string]any{"enabled": true})
	assert.Equal(t, int64(2), p.ToPublish)

	// Switching the broken one off removes what it had kept published.
	p = l.preview(id, map[string]any{"enabled": false})
	assert.Equal(t, int64(2), p.ToUnpublish)
	rec := l.admin(http.MethodPut, "/api/v1/collections/"+id+"/publish", map[string]any{"enabled": false, "token": p.Token})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	l.applies(p)
}

// The web's "Photos only" suggestion previews new filters with the switch,
// saves them, then applies with that preview's token.
func TestPublishRulePreviewWithFiltersAppliesAfterSaving(t *testing.T) {
	t.Parallel()
	l := newRuleLib(t)
	id := l.create("admin", "dam-admins", "all", map[string]any{})
	p := l.preview(id, map[string]any{"enabled": true, "query": map[string]any{"mediaType": "photo"}})
	saved := l.admin(http.MethodPut, "/api/v1/collections/"+id,
		map[string]any{"name": "all", "query": map[string]any{"mediaType": "photo"}, "shared": true})
	require.Equal(t, http.StatusOK, saved.Code, saved.Body.String())
	rec := l.admin(http.MethodPut, "/api/v1/collections/"+id+"/publish", map[string]any{"enabled": true, "token": p.Token})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	l.applies(p)
}
