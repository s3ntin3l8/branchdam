package httpapi

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/retire"
	"github.com/s3ntin3l8/branchdam/internal/settings"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

type retireEnv struct {
	t    *testing.T
	srv  *Server
	root string
	loc  int64
}

// newRetireEnv is a server with publishing on or off and a writable scratch
// location for sources, so a trash really moves the file.
func newRetireEnv(t *testing.T, publishing bool) *retireEnv {
	t.Helper()
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	e := &retireEnv{t: t, root: root}
	e.srv = newAuditWiredServer(t, true, true, func(d *Deps) {
		base := config.Config{Authz: config.Authz{Groups: []string{"dam-admins"}}}
		base.Publish.Enabled = publishing
		base.Trash.RetentionDays = 30
		store, err := settings.NewStore(ctx, d.DB, base, settingsTestKey(t), nil)
		require.NoError(t, err)
		d.Settings = store
		require.NoError(t, d.DB.InTx(ctx, func(q *sqlcgen.Queries) error {
			loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
				Name: "scratch", RootPath: root, Tier: "TIER1_LOCAL_SCRATCH",
			})
			e.loc = loc.ID
			return err
		}))
		d.Guard = storage.NewGuard([]storage.Location{{ID: e.loc, Name: "scratch", RootPath: root, Tier: "TIER1_LOCAL_SCRATCH"}})
	})
	return e
}

func (e *retireEnv) tx(fn func(q *sqlcgen.Queries) error) {
	e.t.Helper()
	require.NoError(e.t, e.srv.db.InTx(context.Background(), fn))
}

func (e *retireEnv) node(name string) int64 {
	e.t.Helper()
	return e.nodeIn(e.loc, name)
}

func (e *retireEnv) nodeIn(location int64, name string) int64 {
	e.t.Helper()
	path := filepath.Join(e.root, name)
	require.NoError(e.t, os.WriteFile(path, []byte(name), 0o600))
	return e.nodeAt(location, path)
}

// nodeAt records a node for a path.
func (e *retireEnv) nodeAt(location int64, path string) int64 {
	e.t.Helper()
	ctx := context.Background()
	name := filepath.Base(path)
	sum := sha256.Sum256([]byte(name))
	hash := hex.EncodeToString(sum[:])
	var id int64
	e.tx(func(q *sqlcgen.Queries) error {
		uuid, err := clock.NewV7()
		if err != nil {
			return err
		}
		row, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: uuid.String(), StorageLocationID: location, FilePath: path, FileName: name,
			FileExt: strings.TrimPrefix(filepath.Ext(name), "."), FullHash: &hash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		id = row.ID
		return err
	})
	return id
}

func (e *retireEnv) reject(id int64) {
	e.t.Helper()
	e.tx(func(q *sqlcgen.Queries) error {
		return q.UpsertEmbeddedAssetField(context.Background(), sqlcgen.UpsertEmbeddedAssetFieldParams{NodeID: id, Field: "pick", Value: "reject"})
	})
}

func (e *retireEnv) edge(source, target int64, relationship string) {
	e.t.Helper()
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := q.CreateMediaEdge(context.Background(), sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: source, TargetNodeID: target, RelationshipType: relationship,
			Confidence: 1, Tier: 1, Resolver: "test", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	})
}

// usedClip is a published clip in a film the server has verified, filed in an
// archive location.
func (e *retireEnv) usedClip() (clip, final int64) {
	e.t.Helper()
	ctx := context.Background()
	var archive int64
	e.tx(func(q *sqlcgen.Queries) error {
		row, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "archive", RootPath: e.root + "-archive", Tier: "TIER3_MASTER_ARCHIVE",
		})
		archive = row.ID
		return err
	})
	clip = e.node("clip.mp4")
	final = e.nodeIn(archive, "film.mp4")
	e.tx(func(q *sqlcgen.Queries) error {
		node, err := q.GetMediaNodeByID(ctx, final)
		if err != nil {
			return err
		}
		if err := db.RecordFullHashSource(ctx, q, final, node.FullHash, db.HashSourceServer); err != nil {
			return err
		}
		_, err = q.ReservePublishedCopy(ctx, sqlcgen.ReservePublishedCopyParams{
			SourceNodeID: clip, Path: "/e/clip.mp4", Method: "LINK", State: "PUBLISHED",
		})
		return err
	})
	e.edge(clip, final, "USED_IN")
	return clip, final
}

func (e *retireEnv) sync() {
	e.t.Helper()
	_, err := retire.Sync(context.Background(), e.srv.db, retire.Config{})
	require.NoError(e.t, err)
}

func (e *retireEnv) list(query string) []retireCandidateDTO {
	e.t.Helper()
	rec := publishReq(e.t, e.srv, http.MethodGet, "/api/v1/retire"+query, "", "dam-admins")
	require.Equal(e.t, http.StatusOK, rec.Code, rec.Body.String())
	var out ListRetireOutput
	require.NoError(e.t, json.Unmarshal(rec.Body.Bytes(), &out.Body))
	return out.Body.Items
}

func (e *retireEnv) act(action string, ids ...int64) RetireActionsOutput {
	e.t.Helper()
	body, err := json.Marshal(map[string]any{"ids": ids, "action": action})
	require.NoError(e.t, err)
	rec := publishReq(e.t, e.srv, http.MethodPost, "/api/v1/retire/actions", string(body), "dam-admins")
	require.Equal(e.t, http.StatusOK, rec.Code, rec.Body.String())
	var out RetireActionsOutput
	require.NoError(e.t, json.Unmarshal(rec.Body.Bytes(), &out.Body))
	return out
}

func (e *retireEnv) state(id int64) string {
	e.t.Helper()
	node, err := e.srv.db.Reader.GetMediaNodeByID(context.Background(), id)
	require.NoError(e.t, err)
	return node.LifecycleState
}

func TestRetireTrash(t *testing.T) {
	t.Parallel()
	e := newRetireEnv(t, true)
	a, b := e.node("a.jpg"), e.node("b.jpg")
	e.reject(a)
	e.reject(b)
	e.sync()
	items := e.list("?trigger=REJECTED")
	require.Len(t, items, 2)

	// A guard that starts to fail after listing stops only that file.
	film := e.node("film.mp4")
	e.edge(a, film, "USED_IN")
	out := e.act("trash", items[0].ID, items[1].ID)
	assert.Equal(t, 1, out.Body.Succeeded)
	assert.Equal(t, 1, out.Body.Failed)
	assert.False(t, out.Body.Results[0].OK)
	assert.Contains(t, out.Body.Results[0].Error, "used in a film")
	assert.Equal(t, "ACTIVE", e.state(a))
	assert.FileExists(t, filepath.Join(e.root, "a.jpg"))
	assert.Equal(t, "TRASHED", e.state(b))
	assert.NoFileExists(t, filepath.Join(e.root, "b.jpg"))

	assert.Contains(t, e.act("unpublish", items[0].ID).Body.Results[0].Error, "already hidden")

	open := e.list("")
	require.Len(t, open, 1)
	assert.True(t, open[0].UsedInFinal, "a rejected file in a film is marked")
	assert.Len(t, e.list("?state=TRASHED"), 1)
	_, _, found := findActorAuditRow(t, e.srv, "retire.actions")
	assert.True(t, found)

	again := e.act("trash", items[1].ID)
	assert.Equal(t, 1, again.Body.Failed)
}

func TestRetireUsedClipIsNeverTrashed(t *testing.T) {
	t.Parallel()
	e := newRetireEnv(t, true)
	clip, final := e.usedClip()
	e.sync()
	items := e.list("")
	require.Len(t, items, 1)
	assert.Equal(t, retire.TriggerUsedInFinal, items[0].Trigger)
	assert.Equal(t, []int64{final}, items[0].FinalNodeIDs)

	out := e.act("trash", items[0].ID)
	assert.Equal(t, 1, out.Body.Failed)
	assert.Equal(t, "ACTIVE", e.state(clip))
	assert.FileExists(t, filepath.Join(e.root, "clip.mp4"))

	out = e.act("unpublish", items[0].ID)
	require.Equal(t, 1, out.Body.Succeeded, out.Body.Results)
	override, err := e.srv.db.Reader.GetPublishOverride(context.Background(), clip)
	require.NoError(t, err)
	assert.Equal(t, sql.NullString{String: "UNPUBLISH", Valid: true}, override.Action)
	assert.Len(t, e.list("?state=UNPUBLISHED"), 1)
	e.sync()
	assert.Empty(t, e.list(""))
}

func TestRetireRejectedCompanionUsedInFinal(t *testing.T) {
	t.Parallel()
	e := newRetireEnv(t, true)
	raw, jpeg, film := e.node("p.arw"), e.node("p.jpg"), e.node("film.mp4")
	e.edge(raw, jpeg, "CAMERA_PAIR")
	e.edge(jpeg, film, "USED_IN")
	e.reject(raw)
	e.sync()
	items := e.list("?trigger=REJECTED")
	require.Len(t, items, 1)
	require.NotNil(t, items[0].PairedWith)
	assert.Equal(t, jpeg, items[0].PairedWith.NodeID)

	out := e.act("trash", items[0].ID)
	assert.Equal(t, 1, out.Body.Failed)
	assert.Equal(t, "ACTIVE", e.state(raw))
	assert.Equal(t, "ACTIVE", e.state(jpeg))
}

func TestRetireRejectedExportUsedInFinal(t *testing.T) {
	t.Parallel()
	e := newRetireEnv(t, true)
	var exports int64
	root := e.root + "-exports"
	require.NoError(t, os.MkdirAll(root, 0o755))
	e.tx(func(q *sqlcgen.Queries) error {
		row, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name: "exports", RootPath: root, Tier: "TIER2_EXPORTS",
		})
		exports = row.ID
		return err
	})
	require.NoError(t, e.srv.guard.ReloadLocations([]storage.Location{
		{ID: e.loc, Name: "scratch", RootPath: e.root, Tier: "TIER1_LOCAL_SCRATCH"},
		{ID: exports, Name: "exports", RootPath: root, Tier: "TIER2_EXPORTS"},
	}))
	master, film := e.node("m.mp4"), e.node("film.mp4")
	path := filepath.Join(root, "graded.mp4")
	require.NoError(t, os.WriteFile(path, []byte("graded"), 0o600))
	export := e.nodeAt(exports, path)
	e.edge(master, export, "FINAL_EXPORT")
	e.edge(export, film, "USED_IN")
	e.reject(master)
	e.sync()

	out := e.act("trash", e.list("?trigger=REJECTED")[0].ID)
	assert.Equal(t, 1, out.Body.Failed)
	assert.Equal(t, "ACTIVE", e.state(master))
	assert.Equal(t, "ACTIVE", e.state(export))
	assert.FileExists(t, filepath.Join(e.root, "m.mp4"))
	assert.FileExists(t, path)
	assert.Len(t, e.list(""), 1)
}

func TestRetireKeepAndStaleCandidate(t *testing.T) {
	t.Parallel()
	e := newRetireEnv(t, true)
	a, b := e.node("a.jpg"), e.node("b.jpg")
	e.reject(a)
	e.reject(b)
	e.sync()
	items := e.list("?limit=1")
	require.Len(t, items, 1)
	second := e.list("?limit=1&afterId=" + strconv.FormatInt(items[0].ID, 10))
	require.Len(t, second, 1)

	assert.Equal(t, 1, e.act("keep", items[0].ID).Body.Succeeded)
	// The flag is cleared between listing and acting.
	e.tx(func(q *sqlcgen.Queries) error {
		return q.UpsertEmbeddedAssetField(context.Background(), sqlcgen.UpsertEmbeddedAssetFieldParams{NodeID: b, Field: "pick", Value: "none"})
	})
	out := e.act("trash", second[0].ID)
	assert.Equal(t, 1, out.Body.Failed)
	assert.Equal(t, "ACTIVE", e.state(b))
	assert.Len(t, e.list("?state=WITHDRAWN"), 1)
}

// A request whose only effect was a withdrawal is still audited.
func TestRetireWithdrawalOnlyIsAudited(t *testing.T) {
	t.Parallel()
	e := newRetireEnv(t, true)
	a := e.node("a.jpg")
	e.reject(a)
	e.sync()
	e.tx(func(q *sqlcgen.Queries) error {
		return q.UpsertEmbeddedAssetField(context.Background(), sqlcgen.UpsertEmbeddedAssetFieldParams{NodeID: a, Field: "pick", Value: "none"})
	})
	assert.Equal(t, 1, e.act("keep", e.list("")[0].ID).Body.Failed)
	_, _, found := findActorAuditRow(t, e.srv, "retire.actions")
	assert.True(t, found)
}

func TestRetireTrashTakesCameraJPEG(t *testing.T) {
	t.Parallel()
	e := newRetireEnv(t, true)
	raw, jpeg := e.node("p.arw"), e.node("p.jpg")
	e.edge(raw, jpeg, "CAMERA_PAIR")
	e.reject(raw)
	e.sync()

	out := e.act("trash", e.list("?trigger=REJECTED")[0].ID)
	require.Equal(t, 1, out.Body.Succeeded, out.Body.Results)
	assert.Equal(t, "TRASHED", e.state(raw))
	assert.Equal(t, "TRASHED", e.state(jpeg))
	assert.NoFileExists(t, filepath.Join(e.root, "p.jpg"))
}

// A CAMERA_PAIR edge made by hand between other files is not a RAW+JPEG pair.
func TestRetirePairedWithNeedsRawAndJPEG(t *testing.T) {
	t.Parallel()
	e := newRetireEnv(t, true)
	a, b := e.node("a.mp4"), e.node("b.mp4")
	e.edge(a, b, "CAMERA_PAIR")
	e.reject(a)
	e.reject(b)
	e.sync()
	items := e.list("")
	require.Len(t, items, 2)
	assert.Nil(t, items[0].PairedWith)
	assert.Nil(t, items[1].PairedWith)
}

// An edge of a replaced version counts for the version that replaced it.
func TestRetireRejectedSuccessorOfUsedClip(t *testing.T) {
	t.Parallel()
	e := newRetireEnv(t, true)
	old, next, film := e.node("old.mp4"), e.node("next.mp4"), e.node("film.mp4")
	e.edge(old, film, "USED_IN")
	e.tx(func(q *sqlcgen.Queries) error {
		if err := q.ArchiveMediaNode(context.Background(), old); err != nil {
			return err
		}
		return q.SetSupersededBy(context.Background(), sqlcgen.SetSupersededByParams{
			ID: old, SupersededBy: sql.NullInt64{Int64: next, Valid: true},
		})
	})
	e.reject(next)
	e.sync()
	items := e.list("?trigger=REJECTED")
	require.Len(t, items, 1)
	assert.True(t, items[0].UsedInFinal)
	assert.Equal(t, 1, e.act("trash", items[0].ID).Body.Failed)
	assert.Equal(t, "ACTIVE", e.state(next))
}

func TestRetireWhilePublishingIsOff(t *testing.T) {
	t.Parallel()
	e := newRetireEnv(t, false)
	e.reject(e.node("a.jpg"))
	e.sync() // a row from when publishing was on
	assert.Empty(t, e.list(""))
	out := e.act("trash", 1)
	assert.Equal(t, 1, out.Body.Failed)
	assert.FileExists(t, filepath.Join(e.root, "a.jpg"))
}

func TestRetireActionsNeedAnAdmin(t *testing.T) {
	t.Parallel()
	e := newRetireEnv(t, true)
	rec := publishReq(t, e.srv, http.MethodPost, "/api/v1/retire/actions", `{"ids":[1],"action":"keep"}`, "viewers")
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	// An assistant token is refused though its owner is an admin.
	asAssistant := auth.ContextWithOAuth(context.Background(), auth.Principal{
		Kind: auth.KindUser, Authenticated: true, AuthProvider: auth.AuthProviderOAuth,
		Groups: []string{"dam-admins"}, UserID: 1, Name: "admin",
	}, []string{"mcp:review"}, true)
	require.True(t, e.srv.callerIsAdmin(asAssistant))
	in := &RetireActionsInput{}
	in.Body.IDs, in.Body.Action = []int64{1}, "trash"
	_, err := e.srv.handleRetireActions(asAssistant, in)
	var status huma.StatusError
	require.ErrorAs(t, err, &status)
	assert.Equal(t, http.StatusForbidden, status.GetStatus())
}

func (e *retireEnv) deviceDelete(id int64) {
	e.t.Helper()
	e.tx(func(q *sqlcgen.Queries) error {
		return q.InsertRetireCandidate(context.Background(), sqlcgen.InsertRetireCandidateParams{
			NodeID: id, TriggerName: retire.TriggerDeviceDelete,
			EvidenceJson: retire.Evidence{AgentIDs: []string{"phone-1"}}.String(),
		})
	})
}

func TestRetireDeviceDelete(t *testing.T) {
	t.Parallel()
	e := newRetireEnv(t, true)
	kept, unpublished, trashed := e.node("a.jpg"), e.node("b.jpg"), e.node("c.jpg")
	for _, id := range []int64{kept, unpublished, trashed} {
		e.deviceDelete(id)
	}
	// The pass neither withdraws a device delete nor rewrites its evidence.
	e.sync()
	items := e.list("?trigger=DEVICE_DELETE")
	require.Len(t, items, 3)
	assert.Equal(t, []string{"phone-1"}, items[0].AgentIDs)

	for action, id := range map[string]int64{"keep": items[0].ID, "unpublish": items[1].ID, "trash": items[2].ID} {
		out := e.act(action, id)
		assert.Equal(t, 1, out.Body.Succeeded, "%s: %+v", action, out.Body.Results)
	}
	assert.Empty(t, e.list(""))
	assert.Equal(t, "ACTIVE", e.state(kept))
	assert.Equal(t, "TRASHED", e.state(trashed))
	override, err := e.srv.db.Reader.GetPublishOverride(context.Background(), unpublished)
	require.NoError(t, err)
	assert.Equal(t, sql.NullString{String: "UNPUBLISH", Valid: true}, override.Action)
}

// A trash and restore keeps a device delete, so the file stays hidden.
func TestRetireDeviceDeleteOutlivesTrash(t *testing.T) {
	t.Parallel()
	e := newRetireEnv(t, true)
	a := e.node("a.jpg")
	e.deviceDelete(a)
	id := e.list("")[0].ID
	ctx := context.Background()
	e.tx(func(q *sqlcgen.Queries) error { return q.MarkNodeTrashed(ctx, a) })
	e.sync()
	assert.Empty(t, e.list(""), "a trashed file is not listed")
	assert.Equal(t, 1, e.act("keep", id).Body.Failed)
	e.tx(func(q *sqlcgen.Queries) error { return q.UnarchiveMediaNode(ctx, a) })
	e.sync()
	assert.Len(t, e.list(""), 1)
}
