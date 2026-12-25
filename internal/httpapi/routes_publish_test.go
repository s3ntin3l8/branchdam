package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
)

// publishLibrary seeds an original with two edits.
func publishLibrary(t *testing.T) (srv *Server, original, edit, other int64) {
	t.Helper()
	srv = newAuditWiredServer(t, true, true, nil)
	ctx := context.Background()
	require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "lib", RootPath: "/lib", Tier: "TIER3_MASTER_ARCHIVE",
		})
		if err != nil {
			return err
		}
		ids := []*int64{&original, &edit, &other}
		for i, name := range []string{"a.jpg", "a_edit_1.jpg", "a_edit_2.jpg"} {
			uuid, err := clock.NewV7()
			if err != nil {
				return err
			}
			row, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: uuid.String(), StorageLocationID: loc.ID, FilePath: "/lib/" + name, FileName: name, FileExt: "jpg",
				IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			*ids[i] = row.ID
		}
		for _, target := range []int64{edit, other} {
			if _, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
				SourceNodeID: original, TargetNodeID: target, RelationshipType: "DERIVED_FROM",
				Confidence: 0.9, Tier: 2, Resolver: "filename_stem", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
			}); err != nil {
				return err
			}
		}
		return nil
	}))
	return srv, original, edit, other
}

func publishReq(t *testing.T, srv *Server, method, path, body, group string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-Authentik-Username", "someone")
	req.Header.Set("X-Authentik-Groups", group)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func setPublish(t *testing.T, srv *Server, action string, ids ...int64) PublishOverridesOutput {
	t.Helper()
	body, err := json.Marshal(map[string]any{"ids": ids, "action": action})
	require.NoError(t, err)
	rec := publishReq(t, srv, http.MethodPost, "/api/v1/publish/overrides", string(body), "dam-admins")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out PublishOverridesOutput
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out.Body))
	return out
}

func publishOf(t *testing.T, srv *Server, id int64) publishStateDTO {
	t.Helper()
	rec := publishReq(t, srv, http.MethodGet, "/api/v1/assets/"+strconv.FormatInt(id, 10)+"/publish", "", "dam-admins")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var dto publishStateDTO
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &dto))
	return dto
}

func assertPublish(t *testing.T, srv *Server, id int64, state, reason string) {
	t.Helper()
	got := publishOf(t, srv, id)
	assert.Equal(t, state, got.State, "state of %d", id)
	assert.Equal(t, reason, got.Reason, "reason of %d", id)
}

func TestPublishActions(t *testing.T) {
	t.Parallel()
	srv, original, edit, other := publishLibrary(t)
	assertPublish(t, srv, original, "not_published", "not_selected")
	assert.Empty(t, publishOf(t, srv, original).Rules)

	out := setPublish(t, srv, "publish", original)
	assert.Equal(t, 1, out.Body.Succeeded)
	assertPublish(t, srv, edit, "published", "original_published")
	assertPublish(t, srv, original, "not_published", "replaced_by_edit")

	setPublish(t, srv, "pin", original)
	assertPublish(t, srv, original, "published", "manual_publish")
	setPublish(t, srv, "unpin", original)
	assertPublish(t, srv, original, "not_published", "replaced_by_edit")

	setPublish(t, srv, "clear", original)
	assertPublish(t, srv, edit, "not_published", "not_selected")

	setPublish(t, srv, "unpublish", edit)
	assertPublish(t, srv, edit, "not_published", "manual_unpublish")
	assertPublish(t, srv, other, "not_published", "not_selected")

	_, _, found := findActorAuditRow(t, srv, auditPkg.EventPublishOverridesChanged)
	assert.True(t, found)

	missing := setPublish(t, srv, "publish", 9999)
	assert.Equal(t, 1, missing.Body.Failed)
	assert.Zero(t, missing.Body.Succeeded)
}

func TestPublishByFilter(t *testing.T) {
	t.Parallel()
	srv, original, edit, other := publishLibrary(t)
	rec := publishReq(t, srv, http.MethodPost, "/api/v1/publish/overrides", `{"filter":{},"action":"publish"}`, "dam-admins")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	for _, id := range []int64{edit, other} {
		assertPublish(t, srv, id, "published", "manual_publish")
	}
	assertPublish(t, srv, original, "not_published", "replaced_by_edit")

	for _, body := range []string{`{"action":"publish"}`, `{"ids":[1],"filter":{},"action":"publish"}`, `{"ids":[1],"action":"nope"}`} {
		rec := publishReq(t, srv, http.MethodPost, "/api/v1/publish/overrides", body, "dam-admins")
		assert.Equal(t, http.StatusUnprocessableEntity, rec.Code, body)
	}
}

func TestPublishUnpublishingAnOriginalClearsEditPublishes(t *testing.T) {
	t.Parallel()
	srv, original, edit, other := publishLibrary(t)
	setPublish(t, srv, "publish", edit, other)
	ctx := context.Background()
	// A file that is not live loses its choice too, so a return does not show it.
	require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error { return q.ArchiveMediaNode(ctx, other) }))

	// Unpublishing an edit touches only that edit.
	assert.Empty(t, setPublish(t, srv, "unpublish", edit).Body.Cleared)
	setPublish(t, srv, "publish", edit)

	out := setPublish(t, srv, "unpublish", original)
	assert.Equal(t, []int64{edit, other}, out.Body.Cleared)
	assertPublish(t, srv, edit, "not_published", "original_unpublished")
	row, err := srv.db.Reader.GetPublishOverride(ctx, other)
	require.NoError(t, err)
	assert.False(t, row.Action.Valid)
}

func TestPublishRefusals(t *testing.T) {
	t.Parallel()
	srv, original, _, _ := publishLibrary(t)
	get := "/api/v1/assets/" + strconv.FormatInt(original, 10) + "/publish"
	body := `{"ids":[` + strconv.FormatInt(original, 10) + `],"action":"publish"}`
	assert.Equal(t, http.StatusForbidden, publishReq(t, srv, http.MethodGet, get, "", "viewers").Code)
	assert.Equal(t, http.StatusForbidden, publishReq(t, srv, http.MethodPost, "/api/v1/publish/overrides", body, "viewers").Code)

	// An assistant acting for an admin is refused too.
	asAssistant := auth.ContextWithOAuth(context.Background(), auth.Principal{
		Kind: auth.KindUser, Name: "alice", ExternalUID: "uid-alice",
		AuthProvider: auth.AuthProviderOAuth, UserID: 1, Authenticated: true,
	}, []string{"mcp:review"}, true)
	require.True(t, srv.callerIsAdmin(asAssistant))
	in := &PublishOverridesInput{}
	in.Body.IDs, in.Body.Action = []int64{original}, "publish"
	_, err := srv.handlePublishOverrides(asAssistant, in)
	require.ErrorContains(t, err, "managed by an admin")
	_, err = srv.handleGetAssetPublish(asAssistant, &AssetPublishInput{ID: original})
	require.ErrorContains(t, err, "managed by an admin")

	_, err = srv.db.Reader.GetPublishOverride(context.Background(), original)
	require.Error(t, err, "nothing was written")
}

func TestPublishStateOfARawPreview(t *testing.T) {
	t.Parallel()
	srv, original, _, _ := publishLibrary(t)
	ctx := context.Background()
	var raw, rowID int64
	require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		node, err := q.GetMediaNodeByID(ctx, original)
		if err != nil {
			return err
		}
		uuid, err := clock.NewV7()
		if err != nil {
			return err
		}
		inserted, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: uuid.String(), StorageLocationID: node.StorageLocationID, FilePath: "/lib/b.dng", FileName: "b.dng", FileExt: "dng",
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		raw = inserted.ID
		row, err := q.ReservePublishedCopy(ctx, sqlcgen.ReservePublishedCopyParams{
			SourceNodeID: raw, Path: "/exports/b.jpg", Method: publish.MethodPreview, State: publish.StatePending,
		})
		rowID = row.ID
		return err
	}))
	setPublish(t, srv, "publish", raw)
	setRow := func(state, msg string) {
		require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			return q.SetPublishedCopyState(ctx, sqlcgen.SetPublishedCopyStateParams{ID: rowID, State: state, Error: msg})
		}))
	}

	const awaiting = "awaiting export: the RAW has no embedded preview"
	setRow(publish.StateRemoved, awaiting)
	assertPublish(t, srv, raw, "not_published", "awaiting_export")
	assert.Equal(t, awaiting, publishOf(t, srv, raw).Detail)

	const failed = "cannot publish a RAW preview: exiftool is not installed"
	setRow(publish.StateFailed, failed)
	assertPublish(t, srv, raw, "published", "manual_publish")
	assert.Equal(t, failed, publishOf(t, srv, raw).Detail)
}
