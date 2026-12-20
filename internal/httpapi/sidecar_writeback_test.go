package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/metadata"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/settings"
	"github.com/s3ntin3l8/branchdam/internal/sse"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	attributionusers "github.com/s3ntin3l8/branchdam/internal/users"
)

type sidecarFixture struct {
	srv     *Server
	db      *db.DB
	audit   *audit.Service
	dir     string
	userID  int64
	locID   int64
	nodeIDs map[string]int64
}

// newSidecarFixture builds a server over one real storage location with the
// given write-back mode, holding one indexed node per file name.
func newSidecarFixture(t *testing.T, mode string, readOnly bool, files ...string) *sidecarFixture {
	t.Helper()
	ctx := context.Background()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "sidecar.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })

	attr := attributionusers.NewService(database)
	system, err := attr.EnsureSystemUser(ctx)
	require.NoError(t, err)
	auditSvc := audit.NewService(database, attr)

	fx := &sidecarFixture{db: database, audit: auditSvc, dir: dir, userID: system.ID, nodeIDs: map[string]int64{}}
	ro := int64(0)
	if readOnly {
		ro = 1
	}
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "photos", RootPath: dir, Tier: "TIER2_EXPORTS", ReadOnly: ro,
		})
		if err != nil {
			return err
		}
		fx.locID = loc.ID
		for i, name := range files {
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          "0198ffff-0000-7000-8000-00000000075" + string(rune('0'+i)),
				StorageLocationID: loc.ID,
				FilePath:          filepath.Join(dir, name),
				FileName:          name,
				FileExt:           strings.TrimPrefix(filepath.Ext(name), "."),
				IndexingStatus:    "INDEXED_FULL",
				GraphStatus:       "ROOT",
				LifecycleState:    "ACTIVE",
			})
			if err != nil {
				return err
			}
			fx.nodeIDs[name] = node.ID
		}
		return nil
	}))
	for _, name := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("original bytes of "+name), 0o644))
	}

	guard := storage.NewGuard([]storage.Location{{
		ID: fx.locID, Name: "photos", RootPath: dir, Tier: "TIER2_EXPORTS", ReadOnly: readOnly,
	}})
	fx.srv = New(Deps{
		Config: &config.Config{
			Authz: config.Authz{Groups: []string{"dam-admins"}},
			StorageLocations: []config.StorageLocation{{
				Name: "photos", RootPath: dir, Tier: "TIER2_EXPORTS", ReadOnly: readOnly, WriteSidecars: mode,
			}},
		},
		Log: slog.New(slog.DiscardHandler), DB: database, Guard: guard, Audit: auditSvc, Attribution: attr,
		Hub: sse.New(), Version: "test", Prober: probe.New(),
	})
	t.Cleanup(fx.srv.WaitSidecars)
	return fx
}

func (fx *sidecarFixture) tag(t *testing.T, name, tag string) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, fx.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.InsertAssetTag(ctx, sqlcgen.InsertAssetTagParams{
			NodeID: fx.nodeIDs[name], Tag: tag, Source: "user", CreatedByUserID: fx.userID,
		})
		return err
	}))
	fx.srv.markSidecars(fx.nodeIDs[name])
	fx.srv.sidecars.flush(ctx)
}

func (fx *sidecarFixture) read(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(fx.dir, name))
	require.NoError(t, err)
	return string(data)
}

func (fx *sidecarFixture) exists(name string) bool {
	_, err := os.Stat(filepath.Join(fx.dir, name))
	return err == nil
}

func (fx *sidecarFixture) auditRows(t *testing.T) []audit.Entry {
	t.Helper()
	rows, _, err := fx.audit.ListActivity(context.Background(), audit.Filter{Event: audit.EventSidecarWritten}, 50, 0)
	require.NoError(t, err)
	return rows
}

func TestSidecarWriteBackCreatesASidecarWithTheUserTag(t *testing.T) {
	t.Parallel()
	fx := newSidecarFixture(t, config.WriteSidecarsCreate, false, "IMG_1.CR2")
	fx.tag(t, "IMG_1.CR2", "river")

	doc := fx.read(t, "IMG_1.CR2.xmp")
	assert.Contains(t, doc, "<rdf:li>river</rdf:li>")
	own, ok := metadata.ParseOwnership([]byte(doc))
	require.True(t, ok, "the write must verify:\n%s", doc)
	assert.Equal(t, []string{"river"}, own.Tags)

	// The original is never written, RAW included; the only file added is the
	// sidecar (and no temp file is left behind).
	assert.Equal(t, "original bytes of IMG_1.CR2", fx.read(t, "IMG_1.CR2"))
	entries, err := os.ReadDir(fx.dir)
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	assert.ElementsMatch(t, []string{"IMG_1.CR2", "IMG_1.CR2.xmp"}, names)
	assert.True(t, probe.IsSidecarPath(filepath.Join(fx.dir, "IMG_1.CR2.xmp")))

	rows := fx.auditRows(t)
	require.Len(t, rows, 1)
	assert.Equal(t, "system", rows[0].ActorKind)
	assert.Contains(t, rows[0].DetailsJSON, "IMG_1.CR2.xmp")

	// An unchanged flush writes nothing more.
	fx.srv.markSidecars(fx.nodeIDs["IMG_1.CR2"])
	fx.srv.sidecars.flush(context.Background())
	assert.Len(t, fx.auditRows(t), 1)

	// Removing the only tag keeps the sidecar (it is branchDAM's own) but
	// drops the keyword.
	ctx := context.Background()
	require.NoError(t, fx.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.DeleteAssetTag(ctx, sqlcgen.DeleteAssetTagParams{NodeID: fx.nodeIDs["IMG_1.CR2"], Tag: "river"})
		return err
	}))
	fx.srv.markSidecars(fx.nodeIDs["IMG_1.CR2"])
	fx.srv.sidecars.flush(ctx)
	assert.NotContains(t, fx.read(t, "IMG_1.CR2.xmp"), "river")
}

func TestSidecarWriteBackWritesNothingForANodeWithNothingCurated(t *testing.T) {
	t.Parallel()
	fx := newSidecarFixture(t, config.WriteSidecarsCreate, false, "a.jpg")
	fx.srv.markSidecars(fx.nodeIDs["a.jpg"])
	fx.srv.sidecars.flush(context.Background())
	assert.False(t, fx.exists("a.jpg.xmp"))
}

func TestSidecarWriteBackOffAndReadOnlyNeverWrite(t *testing.T) {
	t.Parallel()
	for name, fx := range map[string]*sidecarFixture{
		"off":       newSidecarFixture(t, "", false, "a.jpg"),
		"read-only": newSidecarFixture(t, config.WriteSidecarsMerge, true, "a.jpg"),
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			require.NoError(t, fx.db.InTx(ctx, func(q *sqlcgen.Queries) error {
				_, err := q.InsertAssetTag(ctx, sqlcgen.InsertAssetTagParams{
					NodeID: fx.nodeIDs["a.jpg"], Tag: "river", Source: "user", CreatedByUserID: fx.userID,
				})
				return err
			}))
			fx.srv.markSidecars(fx.nodeIDs["a.jpg"])
			fx.srv.sidecars.flush(ctx)
			entries, err := os.ReadDir(fx.dir)
			require.NoError(t, err)
			assert.Len(t, entries, 1, "only the original may exist")
			assert.Empty(t, fx.auditRows(t))
		})
	}
}

func TestSidecarWriteBackUsesLiveStorageLocationOverride(t *testing.T) {
	t.Parallel()
	// Config says off; the operator opts in from the Storage Health page
	// after boot. The next write-back must honour it without a restart.
	fx := newSidecarFixture(t, config.WriteSidecarsOff, false, "IMG_live.CR2")
	require.NoError(t, settings.ApplyStorageLocationOverride(context.Background(), fx.db, fx.dir,
		map[string]any{"writeSidecars": config.WriteSidecarsCreate}, nil, "tester"))

	fx.tag(t, "IMG_live.CR2", "river")

	require.True(t, fx.exists("IMG_live.CR2.xmp"), "a live writeSidecars override must take effect on the next write")
	assert.Contains(t, fx.read(t, "IMG_live.CR2.xmp"), "<rdf:li>river</rdf:li>")
	require.Len(t, fx.auditRows(t), 1)
}

// TestSidecarWriteBackCacheInvalidatedByStorageLocationPut pins the wiring
// that makes a live override live: the writer caches the override set, and
// the PUT handler must drop that cache after a successful write. Without the
// invalidation the writer would keep serving config's off until a restart.
func TestSidecarWriteBackCacheInvalidatedByStorageLocationPut(t *testing.T) {
	t.Parallel()
	fx := newSidecarFixture(t, config.WriteSidecarsOff, false, "IMG_put.CR2")
	// Warm the cache while the config mode is still off, the way an earlier
	// edit would have.
	fx.srv.markSidecars(fx.nodeIDs["IMG_put.CR2"])
	fx.srv.sidecars.flush(context.Background())
	require.False(t, fx.srv.sidecars.anyEnabled(), "the warmed cache must still see config's off")

	rr := httptest.NewRecorder()
	fx.srv.Handler().ServeHTTP(rr, adminReq(http.MethodPut, "/api/v1/storage-locations/"+itoa(fx.locID),
		settingsGetJSON(map[string]any{"set": map[string]any{"writeSidecars": config.WriteSidecarsCreate}})))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.True(t, fx.srv.sidecars.anyEnabled(), "the PUT must invalidate the cached override set")

	fx.tag(t, "IMG_put.CR2", "river")
	require.True(t, fx.exists("IMG_put.CR2.xmp"), "the next write-back must use the mode just saved")
}

func TestSidecarWriteBackReadOnlyLocationRefusesLiveOverride(t *testing.T) {
	t.Parallel()
	// A readOnly location must never write, even with writeSidecars
	// overridden to create: storage.Guard is the backstop and refuses
	// before any syscall.
	fx := newSidecarFixture(t, config.WriteSidecarsOff, true, "IMG_ro.CR2")
	require.NoError(t, settings.ApplyStorageLocationOverride(context.Background(), fx.db, fx.dir,
		map[string]any{"writeSidecars": config.WriteSidecarsCreate}, nil, "tester"))

	// Prove the override actually resolves to create first: the fixture's
	// config mode is off, so a writer that ignored the override would write
	// nothing and the no-write assertion below would pass for the wrong
	// reason (the mode, not the Guard, having refused it).
	ctx := context.Background()
	overrides, err := settings.LoadStorageLocationOverrides(ctx, fx.db.Reader)
	require.NoError(t, err)
	require.Equal(t, config.WriteSidecarsCreate, fx.srv.sidecars.locationMode(ctx, fx.locID, overrides),
		"the override must resolve to create, so only storage.Guard can explain the missing write")

	fx.tag(t, "IMG_ro.CR2", "river")

	assert.False(t, fx.exists("IMG_ro.CR2.xmp"), "a read-only location must never write a sidecar")
	assert.Empty(t, fx.auditRows(t))
}

const foreignSidecar = `<x:xmpmeta xmlns:x="adobe:ns:meta/">
 <rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">
  <rdf:Description rdf:about="" xmlns:xmp="http://ns.adobe.com/xap/1.0/"
    xmlns:crs="http://ns.adobe.com/camera-raw-settings/1.0/" xmp:Rating="1" crs:Exposure2012="+0.50"/>
 </rdf:RDF>
</x:xmpmeta>
`

func TestSidecarWriteBackMergePreservesForeignFields(t *testing.T) {
	t.Parallel()
	fx := newSidecarFixture(t, config.WriteSidecarsMerge, false, "IMG_2.CR2")
	require.NoError(t, os.WriteFile(filepath.Join(fx.dir, "IMG_2.CR2.xmp"), []byte(foreignSidecar), 0o644))
	fx.tag(t, "IMG_2.CR2", "harbour")

	doc := fx.read(t, "IMG_2.CR2.xmp")
	assert.Contains(t, doc, `crs:Exposure2012="+0.50"`)
	assert.Contains(t, doc, `xmp:Rating="1"`, "a rating nobody set in branchDAM is not ours to touch")
	assert.Contains(t, doc, "<rdf:li>harbour</rdf:li>")
	_, ok := metadata.ParseOwnership([]byte(doc))
	assert.True(t, ok)
}

func TestSidecarWriteBackCreateLeavesAForeignSidecarAlone(t *testing.T) {
	t.Parallel()
	fx := newSidecarFixture(t, config.WriteSidecarsCreate, false, "IMG_3.CR2")
	require.NoError(t, os.WriteFile(filepath.Join(fx.dir, "IMG_3.CR2.xmp"), []byte(foreignSidecar), 0o644))
	fx.tag(t, "IMG_3.CR2", "harbour")
	assert.Equal(t, foreignSidecar, fx.read(t, "IMG_3.CR2.xmp"))
	assert.Empty(t, fx.auditRows(t))
}

func TestSidecarWriteBackCreateStopsRefreshingAnEditedOwnSidecar(t *testing.T) {
	t.Parallel()
	fx := newSidecarFixture(t, config.WriteSidecarsCreate, false, "IMG_4.CR2")
	fx.tag(t, "IMG_4.CR2", "one")
	edited := strings.Replace(fx.read(t, "IMG_4.CR2.xmp"), "</x:xmpmeta>", "<!-- edited elsewhere --></x:xmpmeta>", 1)
	require.NoError(t, os.WriteFile(filepath.Join(fx.dir, "IMG_4.CR2.xmp"), []byte(edited), 0o644))
	fx.tag(t, "IMG_4.CR2", "two")
	assert.Equal(t, edited, fx.read(t, "IMG_4.CR2.xmp"), "a sidecar another tool changed is no longer ours in create mode")
}

func TestSidecarWriteBackSharedStemSidecarIsLeftAlone(t *testing.T) {
	t.Parallel()
	fx := newSidecarFixture(t, config.WriteSidecarsMerge, false, "IMG_5.CR2", "IMG_5.jpg")
	require.NoError(t, os.WriteFile(filepath.Join(fx.dir, "IMG_5.xmp"), []byte(foreignSidecar), 0o644))
	fx.tag(t, "IMG_5.jpg", "harbour")
	assert.Equal(t, foreignSidecar, fx.read(t, "IMG_5.xmp"), "IMG_5.xmp belongs to the RAW and the JPEG alike")
}

func TestSidecarWriteBackIgnoresNonMediaAndTrashedNodes(t *testing.T) {
	t.Parallel()
	fx := newSidecarFixture(t, config.WriteSidecarsCreate, false, "notes.xmp", "gone.jpg")
	ctx := context.Background()
	require.NoError(t, fx.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		for _, name := range []string{"notes.xmp", "gone.jpg"} {
			if _, err := q.InsertAssetTag(ctx, sqlcgen.InsertAssetTagParams{NodeID: fx.nodeIDs[name], Tag: "x", Source: "user", CreatedByUserID: fx.userID}); err != nil {
				return err
			}
		}
		return q.MarkNodeTrashed(ctx, fx.nodeIDs["gone.jpg"])
	}))
	fx.srv.markSidecars(fx.nodeIDs["notes.xmp"], fx.nodeIDs["gone.jpg"])
	fx.srv.sidecars.flush(ctx)
	entries, err := os.ReadDir(fx.dir)
	require.NoError(t, err)
	assert.Len(t, entries, 2)
}

func TestSidecarWriteBackIsMarkedByPersonEditsOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fx := newSidecarFixture(t, config.WriteSidecarsCreate, false, "a.jpg")
	id := fx.nodeIDs["a.jpg"]
	pending := func() int {
		fx.srv.sidecars.mu.Lock()
		defer fx.srv.sidecars.mu.Unlock()
		return len(fx.srv.sidecars.dirty)
	}

	require.NoError(t, fx.srv.writeEnrichmentAudit(ctx, audit.EventDescriptionSet, id, nil))
	assert.Zero(t, pending(), "a description is not written to the sidecar")
	for _, event := range []string{audit.EventFieldSet, audit.EventFieldCleared, audit.EventTagAdded, audit.EventTagRemoved} {
		fx.srv.sidecars.mu.Lock()
		fx.srv.sidecars.dirty = map[int64]struct{}{}
		fx.srv.sidecars.mu.Unlock()
		require.NoError(t, fx.srv.writeEnrichmentAudit(ctx, event, id, nil))
		assert.Equal(t, 1, pending(), event)
	}

	off := newSidecarFixture(t, "", false, "a.jpg")
	require.NoError(t, off.srv.writeEnrichmentAudit(ctx, audit.EventTagAdded, off.nodeIDs["a.jpg"], nil))
	assert.Nil(t, off.srv.sidecars.timer, "no location opted in: no timer, no work")
}

func TestSidecarWriteBackFollowsABulkCreatorEdit(t *testing.T) {
	t.Parallel()
	fx := newSidecarFixture(t, config.WriteSidecarsCreate, false, "a.jpg")
	ctx := auth.WithPrincipal(context.Background(), adminPrincipal())
	creator, copyright := "Ada Lovelace", "© 2026 Ada"
	in := &BulkAssetsInput{}
	in.Body.NodeIDs = []int64{fx.nodeIDs["a.jpg"]}
	in.Body.Operations = BulkOperations{Creator: &creator, Copyright: &copyright}
	out, err := fx.srv.handleBulkAssets(ctx, in)
	require.NoError(t, err)
	require.Equal(t, 1, out.Body.Succeeded, "%+v", out.Body.Errors)

	fx.srv.sidecars.flush(context.Background())
	doc := fx.read(t, "a.jpg.xmp")
	assert.Contains(t, doc, "Ada Lovelace")
	assert.Contains(t, doc, "© 2026 Ada")
}
