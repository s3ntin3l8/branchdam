package httpapi

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCollectionPreview covers collectionPreview: the request's own filters
// stand in for the collection's stored query (#1018).
func TestCollectionPreview(t *testing.T) {
	t.Parallel()
	f := newItemsFixture(t)
	ids := f.capturedNodes(1, 12, 15, 25)
	home, flight, beach, late := ids[0], ids[1], ids[2], ids[3]

	list := func(id int64, query string) []int64 {
		got, total := f.page(fmt.Sprintf("/api/v1/assets?collection=%d%s&sort=captured_asc", id, query))
		assert.EqualValues(t, len(got), total)
		return got
	}

	t.Run("stored {} with filters previews the filter plus includes minus excludes", func(t *testing.T) {
		c := f.create(`{"name":"Hand","query":{}}`)
		f.items(c.ID, fmt.Sprintf(`{"add":[%d]}`, home))
		assert.Equal(t, []int64{home}, list(c.ID, ""), "stored {} is hand-picked only")
		assert.Equal(t, []int64{home}, list(c.ID, juneTripQuery), "without the param the filters are ignored")

		preview := list(c.ID, juneTripQuery+"&collectionPreview=true")
		assert.ElementsMatch(t, []int64{home, flight, beach}, preview)

		f.items(c.ID, fmt.Sprintf(`{"remove":[%d]}`, flight))
		preview = list(c.ID, juneTripQuery+"&collectionPreview=true")
		assert.ElementsMatch(t, []int64{home, beach}, preview)

		// Saving that filter makes the collection list the same set.
		rr := doCollection(t, f.handler, withSessionCookie(http.MethodPut, fmt.Sprintf("/api/v1/collections/%d", c.ID), f.alice,
			[]byte(`{"name":"Hand","query":`+juneTrip+`}`)))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		assert.ElementsMatch(t, preview, list(c.ID, juneTripQuery))
		ids, _ := f.page(fmt.Sprintf("/api/v1/collections/%d/assets", c.ID))
		assert.ElementsMatch(t, preview, ids)
	})

	t.Run("stored filters with none in the request preview only the includes", func(t *testing.T) {
		c := f.create(`{"name":"Trip","query":` + juneTrip + `}`)
		f.items(c.ID, fmt.Sprintf(`{"add":[%d]}`, late))
		assert.ElementsMatch(t, []int64{flight, beach, late}, list(c.ID, juneTripQuery))
		assert.Equal(t, []int64{late}, list(c.ID, "&collectionPreview=true"))
	})

	t.Run("groups honour it", func(t *testing.T) {
		c := f.create(`{"name":"GroupsHand","query":{}}`)
		f.items(c.ID, fmt.Sprintf(`{"add":[%d]}`, home))
		total := func(query string) int64 {
			out := getJSON[groupsOut](t, f.handler, withSessionCookie(http.MethodGet,
				fmt.Sprintf("/api/v1/assets/groups?groupBy=day&collection=%d%s", c.ID, query), f.alice, nil))
			var n int64
			for _, g := range out.Groups {
				n += g.Count
			}
			return n
		}
		assert.EqualValues(t, 1, total(juneTripQuery))
		assert.EqualValues(t, 3, total(juneTripQuery+"&collectionPreview=true"))
	})

	t.Run("no effect without collection", func(t *testing.T) {
		a, _ := f.page("/api/v1/assets?sort=captured_asc" + juneTripQuery)
		b, _ := f.page("/api/v1/assets?sort=captured_asc&collectionPreview=true" + juneTripQuery)
		assert.Equal(t, a, b)
	})

	t.Run("another user's private collection is still 404", func(t *testing.T) {
		c := f.create(`{"name":"Private","query":{}}`)
		rr := doCollection(t, f.handler, withSessionCookie(http.MethodGet,
			fmt.Sprintf("/api/v1/assets?collection=%d&collectionPreview=true", c.ID), f.bob, nil))
		assert.Equal(t, http.StatusNotFound, rr.Code, rr.Body.String())
	})

	t.Run("it is never stored in a collection's query", func(t *testing.T) {
		c := f.create(`{"name":"Stored","query":{"collectionPreview":true,"minRating":3}}`)
		assert.Equal(t, map[string]any{"minRating": float64(3)}, c.Query)
	})
}
