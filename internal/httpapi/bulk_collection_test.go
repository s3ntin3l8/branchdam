package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
)

// newBulkItemsFixture is an items fixture whose two users are admins, which
// the bulk route requires; each still sees only their own private collections.
func newBulkItemsFixture(t *testing.T) itemsFixture {
	t.Helper()
	f := newItemsFixture(t)
	f.alice, f.aliceID = mintSessionForUser(t, f.db, f.srv.localAuth.users, "carol", true, "local")
	f.bob, _ = mintSessionForUser(t, f.db, f.srv.localAuth.users, "dave", true, "local")
	return f
}

type bulkOut struct {
	Total       int   `json:"total"`
	Succeeded   int   `json:"succeeded"`
	HasMore     bool  `json:"hasMore"`
	NextAfterID int64 `json:"nextAfterId"`
}

// bulkTag tags the targets of filter (as the given user) with the tag and
// returns the response; the tag is then the observable set of edited assets.
func (f itemsFixture) bulkTag(cookie, tag string, filter map[string]any, afterID int64) (*httptest.ResponseRecorder, bulkOut) {
	f.t.Helper()
	body := map[string]any{"filter": filter, "operations": map[string]any{"addTags": []string{tag}}}
	if afterID > 0 {
		body["afterId"] = afterID
	}
	b, err := json.Marshal(body)
	require.NoError(f.t, err)
	rr := doCollection(f.t, f.handler, withSessionCookie(http.MethodPost, "/api/v1/assets/bulk", cookie, b))
	var out bulkOut
	if rr.Code == http.StatusOK {
		require.NoError(f.t, json.Unmarshal(rr.Body.Bytes(), &out))
	}
	return rr, out
}

var bulkTagSeq atomic.Int64

// newTag is a fresh tag name, so each check observes only its own edits.
func newTag() string { return fmt.Sprintf("bulkedit%d", bulkTagSeq.Add(1)) }

// tagged is every asset carrying tag.
func (f itemsFixture) tagged(tag string) []int64 {
	f.t.Helper()
	ids, total := f.page("/api/v1/assets?stack=false&limit=500&tag=" + tag)
	require.EqualValues(f.t, len(ids), total)
	return ids
}

// A bulk edit by filter inside a collection changes exactly what the list
// shows for the same filters: includes in, excludes out.
func TestBulkFilterInCollection(t *testing.T) {
	t.Parallel()
	f := newBulkItemsFixture(t)
	ids := f.capturedNodes(1, 12, 15, 25)
	home, flight, beach, late := ids[0], ids[1], ids[2], ids[3]

	listed := func(id int64, query string) []int64 {
		got, _ := f.page(fmt.Sprintf("/api/v1/assets?collection=%d&stack=false%s", id, query))
		return got
	}
	// check edits by filter and returns the edited assets after comparing
	// them with the list.
	check := func(t *testing.T, id int64, filter map[string]any, query string) []int64 {
		t.Helper()
		tag := newTag()
		want := listed(id, query)
		rr, out := f.bulkTag(f.alice, tag, filter, 0)
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		assert.Equal(t, len(want), out.Total)
		got := f.tagged(tag)
		assert.ElementsMatch(t, want, got)
		return got
	}

	t.Run("collection with filters", func(t *testing.T) {
		c := f.create(`{"name":"Trip","query":` + juneTrip + `}`)
		f.items(c.ID, fmt.Sprintf(`{"add":[%d],"remove":[%d]}`, late, flight))
		filter := map[string]any{"collection": c.ID, "capturedFrom": "2025-06-10T00:00:00Z", "capturedTo": "2025-06-20T00:00:00Z"}
		assert.ElementsMatch(t, []int64{beach, late}, check(t, c.ID, filter, juneTripQuery))
	})

	t.Run("empty stored query is hand-picked only", func(t *testing.T) {
		c := f.create(`{"name":"Hand","query":{}}`)
		f.items(c.ID, fmt.Sprintf(`{"add":[%d]}`, home))
		// The request's filters are ignored by the stored {} query.
		filter := map[string]any{"collection": c.ID, "capturedFrom": "2025-06-10T00:00:00Z", "capturedTo": "2025-06-20T00:00:00Z"}
		assert.Equal(t, []int64{home}, check(t, c.ID, filter, juneTripQuery))
	})

	t.Run("collectionPreview follows the request filters", func(t *testing.T) {
		c := f.create(`{"name":"PreviewHand","query":{}}`)
		f.items(c.ID, fmt.Sprintf(`{"add":[%d],"remove":[%d]}`, home, flight))
		filter := map[string]any{"collection": c.ID, "collectionPreview": true, "capturedFrom": "2025-06-10T00:00:00Z", "capturedTo": "2025-06-20T00:00:00Z"}
		assert.ElementsMatch(t, []int64{home, beach}, check(t, c.ID, filter, juneTripQuery+"&collectionPreview=true"))

		// Previewing the other way: stored filters, none in the request.
		c2 := f.create(`{"name":"PreviewTrip","query":` + juneTrip + `}`)
		f.items(c2.ID, fmt.Sprintf(`{"add":[%d]}`, late))
		assert.Equal(t, []int64{late}, check(t, c2.ID, map[string]any{"collection": c2.ID, "collectionPreview": true}, "&collectionPreview=true"))
	})

	t.Run("another user's private collection is a 404 and changes nothing", func(t *testing.T) {
		tag := newTag()
		c := f.create(`{"name":"Private","query":{}}`)
		f.items(c.ID, fmt.Sprintf(`{"add":[%d]}`, home))
		rr, _ := f.bulkTag(f.bob, tag, map[string]any{"collection": c.ID}, 0)
		assert.Equal(t, http.StatusNotFound, rr.Code, rr.Body.String())
		rr, _ = f.bulkTag(f.bob, tag, map[string]any{"collection": c.ID, "collectionPreview": true}, 0)
		assert.Equal(t, http.StatusNotFound, rr.Code, rr.Body.String())
		assert.Empty(t, f.tagged(tag))
	})
}

func TestBulkFilterInCollectionSmart(t *testing.T) {
	t.Parallel()
	f := newBulkItemsFixture(t)
	ids := seedCollectionNodes(t, f.db, "coast-best.jpg", "coast-good.jpg", "inland.jpg", "unindexed.jpg")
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
	c := f.create(`{"name":"Smart","query":{"smart":"beach","q":"coast"}}`)
	// ids[3] has no vectors at all: hand-picked, it is listed regardless.
	f.items(c.ID, fmt.Sprintf(`{"add":[%d,%d],"remove":[%d]}`, ids[2], ids[3], ids[0]))

	want, _ := f.page(fmt.Sprintf("/api/v1/assets?collection=%d&stack=false&smart=beach&q=coast", c.ID))
	require.ElementsMatch(t, []int64{ids[1], ids[2], ids[3]}, want)
	tag := newTag()
	rr, _ := f.bulkTag(f.alice, tag, map[string]any{"collection": c.ID, "smart": "beach", "q": "coast"}, 0)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.ElementsMatch(t, want, f.tagged(tag))
}

// A text only the transcript holds finds the asset in a bulk edit too.
func TestBulkFilterSearchesTranscripts(t *testing.T) {
	t.Parallel()
	f := newBulkItemsFixture(t)
	ids := seedCollectionNodes(t, f.db, "alpha.jpg", "beta.jpg")
	f.exec(func(q *sqlcgen.Queries) error {
		ctx := context.Background()
		if err := q.InsertTranscriptSegment(ctx, sqlcgen.InsertTranscriptSegmentParams{NodeID: ids[0], EndMs: 1000, Text: "zeppelin"}); err != nil {
			return err
		}
		return q.UpsertTranscript(ctx, sqlcgen.UpsertTranscriptParams{NodeID: ids[0], Language: "english", Model: "m", Stamp: "0:0", State: "DONE"})
	})
	listed, _ := f.page("/api/v1/assets?stack=false&q=zeppelin")
	require.Equal(t, []int64{ids[0]}, listed)

	tag := newTag()
	rr, out := f.bulkTag(f.alice, tag, map[string]any{"q": "zeppelin"}, 0)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Equal(t, 1, out.Total)
	assert.Equal(t, []int64{ids[0]}, f.tagged(tag))

	// Inside a collection that does not list it by hand, the same rule.
	tag = newTag()
	c := f.create(`{"name":"Words","query":{"q":"zeppelin"}}`)
	rr, _ = f.bulkTag(f.alice, tag, map[string]any{"collection": c.ID, "q": "zeppelin"}, 0)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Equal(t, []int64{ids[0]}, f.tagged(tag))
}

// Paging over a collection larger than one batch edits each asset once.
func TestBulkFilterInCollectionPaging(t *testing.T) {
	t.Parallel()
	f := newBulkItemsFixture(t)
	names := make([]string, maxBulkFilterBatch+20)
	for i := range names {
		names[i] = fmt.Sprintf("page-%04d.jpg", i)
	}
	ids := seedCollectionNodes(t, f.db, names...)
	c := f.create(`{"name":"Big","query":{"graphStatus":"UNLINKED"}}`)
	f.items(c.ID, fmt.Sprintf(`{"remove":[%d]}`, ids[0]))
	want, total := f.page(fmt.Sprintf("/api/v1/assets?collection=%d&stack=false&graphStatus=UNLINKED&limit=500", c.ID))
	require.EqualValues(t, len(ids)-1, total)
	require.Len(t, want, maxBulkFilterBatch)

	filter := map[string]any{"collection": c.ID, "graphStatus": "UNLINKED"}
	tag := newTag()
	succeeded, rounds := 0, 0
	var after int64
	for {
		rr, out := f.bulkTag(f.alice, tag, filter, after)
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		succeeded += out.Succeeded
		rounds++
		if !out.HasMore {
			break
		}
		require.Greater(t, out.NextAfterID, after)
		after = out.NextAfterID
		require.Less(t, rounds, 10)
	}
	assert.Equal(t, len(ids)-1, succeeded, "each asset once")
	assert.Equal(t, 2, rounds)
	_, taggedTotal := f.page("/api/v1/assets?stack=false&limit=1&tag=" + tag)
	assert.EqualValues(t, len(ids)-1, taggedTotal)
	hit, _ := f.page(fmt.Sprintf("/api/v1/assets?stack=false&limit=500&tag=%s&sort=name_asc", tag))
	assert.NotContains(t, hit, ids[0], "the excluded asset is untouched")
}
