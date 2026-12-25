package httpapi

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func previewListPath(set, token string, photosRule bool, offset int) string {
	q := url.Values{"set": {set}, "token": {token}, "offset": {strconv.Itoa(offset)}}
	if photosRule {
		q.Set("photosRule", "true")
	}
	return "/api/v1/publish/preview/assets?" + q.Encode()
}

func (l *ruleLib) previewList(set, token string, photosRule bool, offset int, limit ...string) (ids []int64, total int64) {
	l.t.Helper()
	path := previewListPath(set, token, photosRule, offset)
	if len(limit) > 0 {
		path += "&limit=" + limit[0]
	}
	rec := l.admin(http.MethodGet, path, nil)
	require.Equal(l.t, http.StatusOK, rec.Code, rec.Body.String())
	var body struct {
		Assets []assetDTO `json:"assets"`
		Total  int64      `json:"total"`
	}
	require.NoError(l.t, json.Unmarshal(rec.Body.Bytes(), &body))
	for _, a := range body.Assets {
		ids = append(ids, a.ID)
	}
	return ids, body.Total
}

func (l *ruleLib) reject(id int64) {
	l.t.Helper()
	rec := l.admin(http.MethodPut, "/api/v1/assets/"+strconv.FormatInt(id, 10)+"/fields/pick",
		map[string]any{"value": "reject"})
	require.Equal(l.t, http.StatusOK, rec.Code, rec.Body.String())
}

func TestPublishPreviewAssetsMatchCounts(t *testing.T) {
	t.Parallel()
	l := activationLib(t, true)
	// An adopted export that a reject removes. A video is not rejected, so
	// the photos rule leaves it alone.
	removed := l.upload("removed.jpg", "exported, then rejected")
	l.upload("clip.mp4", "exported and kept")
	l.reject(removed.ID)
	// Rejected but never exported: hidden, and not removed.
	l.reject(l.photos[0])

	p := l.previewBody(map[string]any{"activate": map[string]any{"photosRule": true}})
	require.NotNil(t, p.Activation)
	for set, want := range map[string]int64{
		"published": p.ToPublish, "removed": p.ToUnpublish, "rejected": p.Activation.Rejected,
	} {
		require.Positive(t, want, set)
		ids, total := l.previewList(set, p.Token, true, 0)
		assert.Equal(t, want, total, set)
		assert.Len(t, ids, int(want), set)
		past, total := l.previewList(set, p.Token, true, int(want))
		assert.Empty(t, past, set)
		assert.Equal(t, want, total, set)
	}
	ids, _ := l.previewList("removed", p.Token, true, 0)
	assert.Equal(t, []int64{removed.ID}, ids)
	ids, _ = l.previewList("rejected", p.Token, true, 0)
	assert.ElementsMatch(t, []int64{removed.ID, l.photos[0]}, ids)
	ids, _ = l.previewList("published", p.Token, true, 0)
	assert.Equal(t, []int64{l.photos[1]}, ids)

	// Pages are newest first, and the total stays that of the whole set.
	for offset, want := range [][]int64{{removed.ID}, {l.photos[0]}, nil} {
		ids, total := l.previewList("rejected", p.Token, true, offset, "1")
		assert.Equal(t, want, ids, offset)
		assert.Equal(t, int64(2), total, offset)
	}

	// The rule choice is part of the preview.
	rec := l.admin(http.MethodGet, previewListPath("published", p.Token, false, 0), nil)
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())

	assert.Equal(t, http.StatusForbidden,
		l.req(http.MethodGet, previewListPath("published", p.Token, true, 0), nil, "bob", "users").Code)

	// A change to the rejected set alone makes the preview stale.
	l.reject(l.photos[1])
	rec = l.admin(http.MethodGet, previewListPath("rejected", p.Token, true, 0), nil)
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.False(t, l.srv.cfg().Publish.Enabled)
}
