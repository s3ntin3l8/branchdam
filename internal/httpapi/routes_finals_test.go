package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// A rule with final=true publishes a finished film and none of its clips, and
// the clip does not pull the film into its group.
func TestPublishRuleForFinals(t *testing.T) {
	t.Parallel()
	l := newRuleLib(t)
	film := l.file("film.mp4")
	require.NoError(t, l.srv.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		return q.InsertFinal(context.Background(), sqlcgen.InsertFinalParams{NodeID: film, RenderedAt: 1})
	}))
	// A person links a clip through the ordinary edge route.
	rec := l.admin(http.MethodPost, "/api/v1/edges", map[string]any{
		"sourceNodeId": l.clips[0], "targetNodeId": film, "relationshipType": "USED_IN",
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = l.admin(http.MethodGet, "/api/v1/assets?final=true", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"film.mp4"`)
	assert.NotContains(t, rec.Body.String(), `"c.mp4"`)
	assert.Contains(t, rec.Body.String(), `"total":1`)

	id := l.create("admin", "dam-admins", "films", map[string]any{"final": true})
	p := l.preview(id, map[string]any{"enabled": true})
	assert.Equal(t, int64(1), p.ToPublish)
	l.enable(id)
	l.applies(p)
	assert.Equal(t, "rule", publishOf(t, l.srv, film).Reason)
	assert.Equal(t, "not_selected", publishOf(t, l.srv, l.clips[0]).Reason, "clip "+strconv.FormatInt(l.clips[0], 10))
}
