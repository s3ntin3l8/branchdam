package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
)

// itemsFixture is a server with alice and bob, and helpers over the
// hand-picked collection routes (#998).
type itemsFixture struct {
	t        *testing.T
	srv      *Server
	db       *db.DB
	handler  http.Handler
	alice    string
	aliceID  int64
	bob      string
	mcpToken string
}

func newItemsFixture(t *testing.T) itemsFixture {
	t.Helper()
	srv, database, patSvc, _ := newMCPReviewServer(t)
	alice, aliceID := mintSessionForUser(t, database, srv.localAuth.users, "alice", false, "local")
	bob, _ := mintSessionForUser(t, database, srv.localAuth.users, "bob", false, "local")
	token, _, err := patSvc.Mint(context.Background(), aliceID, "enrich", []string{"mcp:read", "mcp:enrich"}, 0)
	require.NoError(t, err)
	return itemsFixture{t: t, srv: srv, db: database, handler: srv.Handler(), alice: alice, aliceID: aliceID, bob: bob, mcpToken: token}
}

func (f itemsFixture) create(body string) collectionDTO {
	f.t.Helper()
	rr := doCollection(f.t, f.handler, withSessionCookie(http.MethodPost, "/api/v1/collections", f.alice, []byte(body)))
	require.Equal(f.t, http.StatusOK, rr.Code, rr.Body.String())
	var c collectionDTO
	require.NoError(f.t, json.Unmarshal(rr.Body.Bytes(), &c))
	return c
}

func (f itemsFixture) items(id int64, body string) collectionDTO {
	f.t.Helper()
	rr := doCollection(f.t, f.handler, withSessionCookie(http.MethodPost, fmt.Sprintf("/api/v1/collections/%d/items", id), f.alice, []byte(body)))
	require.Equal(f.t, http.StatusOK, rr.Code, rr.Body.String())
	var c collectionDTO
	require.NoError(f.t, json.Unmarshal(rr.Body.Bytes(), &c))
	return c
}

func (f itemsFixture) page(path string) ([]int64, int64) {
	f.t.Helper()
	out := getJSON[collectionAssetsOut](f.t, f.handler, withSessionCookie(http.MethodGet, path, f.alice, nil))
	ids := []int64{}
	for _, a := range out.Assets {
		ids = append(ids, a.ID)
	}
	return ids, out.Total
}

// members is the collection's asset page, checked against /count and
// against the asset list with the collection param and its stored filters.
func (f itemsFixture) members(id int64, listQuery string) []int64 {
	f.t.Helper()
	ids, total := f.page(fmt.Sprintf("/api/v1/collections/%d/assets", id))
	assert.EqualValues(f.t, len(ids), total)
	count := getJSON[collectionCountOut](f.t, f.handler, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/collections/%d/count", id), f.alice, nil))
	assert.Equal(f.t, total, count.Total)
	listed, listTotal := f.page(fmt.Sprintf("/api/v1/assets?collection=%d%s", id, listQuery))
	assert.Equal(f.t, ids, listed)
	assert.Equal(f.t, total, listTotal)
	return ids
}

func (f itemsFixture) exec(fn func(q *sqlcgen.Queries) error) {
	f.t.Helper()
	require.NoError(f.t, f.db.InTx(context.Background(), fn))
}

// capturedNodes seeds one node per day, captured on that day of June 2025.
func (f itemsFixture) capturedNodes(days ...int) []int64 {
	f.t.Helper()
	var ids []int64
	f.exec(func(q *sqlcgen.Queries) error {
		ctx := context.Background()
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "captured", RootPath: f.t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		for i, day := range days {
			name := fmt.Sprintf("clip-%d.jpg", i)
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: fmt.Sprintf("0198dddd-0000-7000-8000-%012d", i), StorageLocationID: loc.ID,
				FilePath: "/captured/" + name, FileName: name, FileExt: "jpg",
				IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
				CapturedAtUnix: sql.NullInt64{Int64: time.Date(2025, 6, day, 12, 0, 0, 0, time.UTC).Unix(), Valid: true},
			})
			if err != nil {
				return err
			}
			ids = append(ids, node.ID)
		}
		return nil
	})
	return ids
}

const juneTrip = `{"capturedFrom":"2025-06-10T00:00:00Z","capturedTo":"2025-06-20T00:00:00Z"}`
const juneTripQuery = "&capturedFrom=2025-06-10T00:00:00Z&capturedTo=2025-06-20T00:00:00Z"

func TestCollectionItemsMembership(t *testing.T) {
	t.Parallel()
	f := newItemsFixture(t)
	ids := f.capturedNodes(1, 12, 15)
	home, flight, beach := ids[0], ids[1], ids[2]
	c := f.create(`{"name":"Trip","query":` + juneTrip + `}`)
	assert.ElementsMatch(t, []int64{flight, beach}, f.members(c.ID, juneTripQuery))

	got := f.items(c.ID, fmt.Sprintf(`{"add":[%d,%d],"remove":[%d]}`, home, home, flight))
	assert.EqualValues(t, 1, got.IncludedCount)
	assert.EqualValues(t, 1, got.ExcludedCount)
	assert.ElementsMatch(t, []int64{home, beach}, f.members(c.ID, juneTripQuery))

	// add after remove flips the row back, and the other way round.
	got = f.items(c.ID, fmt.Sprintf(`{"add":[%d],"remove":[%d]}`, flight, home))
	assert.EqualValues(t, 1, got.IncludedCount)
	assert.EqualValues(t, 1, got.ExcludedCount)
	assert.ElementsMatch(t, []int64{flight, beach}, f.members(c.ID, juneTripQuery))

	// The structured-filter query path applies the same rule.
	structured := f.create(`{"name":"Unlinked trip","query":{"graphStatus":"UNLINKED","capturedFrom":"2025-06-10T00:00:00Z","capturedTo":"2025-06-20T00:00:00Z"}}`)
	f.items(structured.ID, fmt.Sprintf(`{"add":[%d],"remove":[%d]}`, home, beach))
	assert.ElementsMatch(t, []int64{home, flight}, f.members(structured.ID, "&graphStatus=UNLINKED"+juneTripQuery))

	// An include also wins over a text search.
	search := f.create(`{"name":"Search","query":{"q":"clip-1"}}`)
	f.items(search.ID, fmt.Sprintf(`{"add":[%d]}`, home))
	assert.ElementsMatch(t, []int64{home, flight}, f.members(search.ID, "&q=clip-1"))

	// Without the param the list is unchanged.
	all, total := f.page("/api/v1/assets")
	assert.Len(t, all, 3)
	assert.EqualValues(t, 3, total)
}

func TestCollectionItemsHandPicked(t *testing.T) {
	t.Parallel()
	f := newItemsFixture(t)
	ids := f.capturedNodes(1, 12, 15)
	c := f.create(`{"name":"Picks","query":{}}`)
	assert.Empty(t, f.members(c.ID, ""))

	f.items(c.ID, fmt.Sprintf(`{"add":[%d,%d]}`, ids[0], ids[2]))
	assert.ElementsMatch(t, []int64{ids[0], ids[2]}, f.members(c.ID, ""))

	// An included TRASHED node is not listed, on either query path.
	f.exec(func(q *sqlcgen.Queries) error {
		return q.MarkNodeTrashed(context.Background(), ids[0])
	})
	assert.ElementsMatch(t, []int64{ids[2]}, f.members(c.ID, ""))

	structured := f.create(`{"name":"Structured picks","query":{"graphStatus":"LINKED"}}`)
	f.items(structured.ID, fmt.Sprintf(`{"add":[%d,%d]}`, ids[0], ids[2]))
	assert.ElementsMatch(t, []int64{ids[2]}, f.members(structured.ID, "&graphStatus=LINKED"))

	// ... unless the filter names that state.
	trashed := f.create(`{"name":"Trash picks","query":{"lifecycleState":"TRASHED"}}`)
	f.items(trashed.ID, fmt.Sprintf(`{"add":[%d,%d]}`, ids[0], ids[2]))
	assert.ElementsMatch(t, []int64{ids[0], ids[2]}, f.members(trashed.ID, "&lifecycleState=TRASHED"))
}

func TestCollectionItemsValidationAndAuth(t *testing.T) {
	t.Parallel()
	f := newItemsFixture(t)
	ids := seedCollectionNodes(t, f.db, "a.jpg")
	private := f.create(`{"name":"Private","query":{}}`)
	shared := f.create(`{"name":"Shared","query":{},"shared":true}`)

	post := func(cookie string, id int64, body string) int {
		return doCollection(t, f.handler, withSessionCookie(http.MethodPost, fmt.Sprintf("/api/v1/collections/%d/items", id), cookie, []byte(body))).Code
	}
	tooMany := "[1" + strings.Repeat(",1", 500) + "]"
	for _, body := range []string{
		`{}`,
		`{"add":[],"remove":[]}`,
		fmt.Sprintf(`{"add":[%d],"remove":[%d]}`, ids[0], ids[0]),
		`{"add":` + tooMany + `}`,
		`{"remove":` + tooMany + `}`,
		`{"add":[999999]}`,
		fmt.Sprintf(`{"add":[%d],"remove":[999999]}`, ids[0]),
	} {
		assert.Equal(t, http.StatusUnprocessableEntity, post(f.alice, private.ID, body), body)
	}
	// The failed request above rolled back its valid half.
	assert.Empty(t, f.members(private.ID, ""))

	body := fmt.Sprintf(`{"add":[%d]}`, ids[0])
	assert.Equal(t, http.StatusNotFound, post(f.bob, private.ID, body))
	assert.Equal(t, http.StatusForbidden, post(f.bob, shared.ID, body))
	rr := doCollection(t, f.handler, bearerJSON(http.MethodPost, fmt.Sprintf("/api/v1/collections/%d/items", private.ID), f.mcpToken, body))
	assert.Contains(t, []int{http.StatusForbidden, http.StatusUnauthorized}, rr.Code, rr.Body.String())

	// Another user's private collection is a 404 on the list too.
	rr = doCollection(t, f.handler, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/assets?collection=%d", private.ID), f.bob, nil))
	assert.Equal(t, http.StatusNotFound, rr.Code, rr.Body.String())
	rr = doCollection(t, f.handler, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/assets?collection=%d", shared.ID), f.bob, nil))
	assert.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	// collection is never stored in a query.
	stored := f.create(fmt.Sprintf(`{"name":"Nested","query":{"collection":%d,"q":"a"}}`, private.ID))
	assert.Equal(t, map[string]any{"q": "a"}, stored.Query)
}

func TestCollectionItemsDelete(t *testing.T) {
	t.Parallel()
	f := newItemsFixture(t)
	ids := seedCollectionNodes(t, f.db, "a.jpg", "b.jpg")
	c := f.create(`{"name":"Gone","query":{}}`)
	f.items(c.ID, fmt.Sprintf(`{"add":[%d],"remove":[%d]}`, ids[0], ids[1]))

	rr := doCollection(t, f.handler, withSessionCookie(http.MethodDelete, fmt.Sprintf("/api/v1/collections/%d", c.ID), f.alice, nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	// The items' foreign key on the collection is RESTRICT with foreign keys
	// on, so the delete succeeding means no item row is left.
	rr = doCollection(t, f.handler, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/assets?collection=%d", c.ID), f.alice, nil))
	assert.Equal(t, http.StatusNotFound, rr.Code, rr.Body.String())
	included, err := f.db.Reader.ListSavedSearchIncludedIDs(context.Background(), c.ID)
	require.NoError(t, err)
	assert.Empty(t, included)

	var events []string
	rows, err := f.db.Reader.ListActorAudit(context.Background(), sqlcgen.ListActorAuditParams{Limit: 50})
	require.NoError(t, err)
	for _, r := range rows {
		events = append(events, r.Event)
	}
	assert.Contains(t, events, "collection.items_changed")
}

// The audit records what changed, not what was asked for.
func TestCollectionItems_AuditCountsChanges(t *testing.T) {
	t.Parallel()
	f := newItemsFixture(t)
	ids := seedCollectionNodes(t, f.db, "lisbon.jpg", "porto.jpg")
	c := f.create(`{"name":"Lisbon","query":{}}`)

	lastDetails := func() string {
		rows, err := f.db.Reader.ListActorAudit(context.Background(), sqlcgen.ListActorAuditParams{Limit: 1})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, "collection.items_changed", rows[0].Event)
		return rows[0].DetailsJson
	}
	f.items(c.ID, fmt.Sprintf(`{"add":[%d]}`, ids[0]))
	assert.JSONEq(t, `{"added":1,"removed":0}`, lastDetails())
	f.items(c.ID, fmt.Sprintf(`{"add":[%d],"remove":[%d]}`, ids[0], ids[1]))
	assert.JSONEq(t, `{"added":0,"removed":1}`, lastDetails())
}

func TestMCPCollectionItems(t *testing.T) {
	t.Parallel()
	f := newItemsFixture(t)
	ids := seedCollectionNodes(t, f.db, "lisbon.jpg", "porto.jpg")
	c := f.create(`{"name":"Lisbon","query":{"q":"lisbon"}}`)
	f.items(c.ID, fmt.Sprintf(`{"add":[%d]}`, ids[1]))

	session := dialMCP(t, f.handler, f.mcpToken)
	res := callMCP(t, session, "get_collection_assets", map[string]any{"id": c.ID})
	require.False(t, res.IsError, mcpText(res))
	assert.Len(t, structuredSlice(t, res, "assets"), 2)
	assert.Equal(t, float64(2), structuredMap(t, res)["total"])
}

// The id-only queries that feed smart search apply the same membership, on
// both query paths.
func TestCollectionItemsSmartSearch(t *testing.T) {
	t.Parallel()
	f := newItemsFixture(t)
	ids := seedCollectionNodes(t, f.db, "coast-best.jpg", "coast-good.jpg", "inland.jpg")
	const model = "ViT-B-32__openai"
	cfg := smartsearch.Config{Enabled: true, MLURL: "http://ml.invalid:3003", Model: model, MinScore: 0.18, MaxResults: 10}
	idx := smartsearch.NewIndex()
	idx.Reset(model)
	f.srv.smartSearch = smartsearch.NewSearcher(idx, func() smartsearch.Config { return cfg }, func(smartsearch.Config) smartsearch.Encoder {
		return &fakeCLIP{}
	})
	for i, score := range []float64{0.9, 0.8, 0.7} {
		require.NoError(t, idx.Set(model, ids[i], []smartsearch.Frame{{Vec: scoreVec(score)}}))
	}
	for _, c := range []struct{ name, query, listQuery string }{
		{"Smart", `{"smart":"beach","q":"coast"}`, "&smart=beach&q=coast"},
		{"Smart structured", `{"smart":"beach","q":"coast","graphStatus":"UNLINKED"}`, "&smart=beach&q=coast&graphStatus=UNLINKED"},
	} {
		col := f.create(`{"name":"` + c.name + `","query":` + c.query + `}`)
		f.items(col.ID, fmt.Sprintf(`{"add":[%d],"remove":[%d]}`, ids[2], ids[0]))
		assert.ElementsMatch(t, []int64{ids[1], ids[2]}, f.members(col.ID, c.listQuery), c.name)

		// An excluded asset takes no maxResults slot.
		cfg.MaxResults = 1
		assert.Contains(t, f.members(col.ID, c.listQuery), ids[1], c.name)
		// Nor does an included one, even when it outranks every match.
		f.items(col.ID, fmt.Sprintf(`{"add":[%d]}`, ids[0]))
		assert.ElementsMatch(t, ids, f.members(col.ID, c.listQuery), c.name)
		f.items(col.ID, fmt.Sprintf(`{"add":[%d],"remove":[%d]}`, ids[0], ids[2]))
		assert.ElementsMatch(t, []int64{ids[0], ids[1]}, f.members(col.ID, c.listQuery), c.name)
		cfg.MaxResults = 10
	}
}

// An id read before a rescan superseded it still picks the asset.
func TestCollectionItemsFollowSuccessor(t *testing.T) {
	t.Parallel()
	f := newItemsFixture(t)
	ids := seedCollectionNodes(t, f.db, "old.jpg", "new.jpg")
	f.exec(func(q *sqlcgen.Queries) error {
		ctx := context.Background()
		if err := q.ArchiveMediaNode(ctx, ids[0]); err != nil {
			return err
		}
		return q.SetSupersededBy(ctx, sqlcgen.SetSupersededByParams{ID: ids[0], SupersededBy: sql.NullInt64{Int64: ids[1], Valid: true}})
	})
	c := f.create(`{"name":"Picks","query":{}}`)
	got := f.items(c.ID, fmt.Sprintf(`{"add":[%d]}`, ids[0]))
	assert.EqualValues(t, 1, got.IncludedCount)
	assert.Equal(t, []int64{ids[1]}, f.members(c.ID, ""))

	// Both versions are one asset, so it cannot be added and removed at once.
	rr := doCollection(t, f.handler, withSessionCookie(http.MethodPost, fmt.Sprintf("/api/v1/collections/%d/items", c.ID), f.alice,
		[]byte(fmt.Sprintf(`{"add":[%d],"remove":[%d]}`, ids[0], ids[1]))))
	assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, rr.Body.String())
}
