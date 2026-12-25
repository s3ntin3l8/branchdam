package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/pairing"
)

func TestAgentHandshake_ReportsOwnFailedEventsCount(t *testing.T) {
	t.Parallel()
	e := newRemovalsEnv(t)
	ctx := context.Background()

	seed := func(agentID, eventUUID string, failed bool) {
		require.NoError(t, e.database.InTx(ctx, func(q *sqlcgen.Queries) error {
			ev, err := q.EnqueueAgentEvent(ctx, sqlcgen.EnqueueAgentEventParams{
				EventUuid:   eventUUID,
				AgentID:     agentID,
				EventType:   "EVENT_NODE_CREATED",
				PayloadJson: `{}`,
			})
			if err != nil || !failed {
				return err
			}
			return q.MarkAgentEventFailed(ctx, sqlcgen.MarkAgentEventFailedParams{ID: ev.ID})
		}))
	}
	handshake := func(p *pairing.Pairing, key string) int64 {
		rec := agentRequest(t, e.srv.Handler(), http.MethodPost, "/api/v1/agent/handshake", key, map[string]any{"agentId": p.AgentID})
		require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
		var hs struct {
			FailedEventsCount *int64 `json:"failedEventsCount"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &hs))
		require.NotNil(t, hs.FailedEventsCount, "failedEventsCount is always present")
		return *hs.FailedEventsCount
	}

	assert.Equal(t, int64(0), handshake(e.a, e.keyA))

	seed(e.a.AgentID, "018f0000-0000-7000-8000-0000000000a1", true)
	seed(e.a.AgentID, "018f0000-0000-7000-8000-0000000000a2", true)
	seed(e.a.AgentID, "018f0000-0000-7000-8000-0000000000a3", false)
	seed(e.b.AgentID, "018f0000-0000-7000-8000-0000000000b1", true)

	assert.Equal(t, int64(2), handshake(e.a, e.keyA))
	assert.Equal(t, int64(1), handshake(e.b, e.keyB))
}
