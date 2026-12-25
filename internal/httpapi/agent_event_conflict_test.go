package httpapi

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/agent"
	"github.com/s3ntin3l8/branchdam/internal/apierr"
)

// TestAgentEvents_UUIDOfAnotherDeviceIsAConflict: event_uuid is unique across
// all agents, so a second device posting a taken uuid can never be accepted.
// It must get a permanent 409 rather than a retryable 500, and learn nothing
// about the device that holds the uuid.
func TestAgentEvents_UUIDOfAnotherDeviceIsAConflict(t *testing.T) {
	t.Parallel()
	srv, _, _, _, _ := aliasTestServer(t)
	h := srv.Handler()

	ev := map[string]any{
		"eventUuid": "018f9a00-0000-7000-8000-00000000e201", "agentId": aliasTestWorkstation,
		"eventType": agent.EventNodeDeleted, "payload": `{"nodeUuid":"018f9a00-0000-7000-8000-00000000c201"}`,
	}
	rec := aliasPostJSON(t, h, aliasTestAgentKey, "/api/v1/agent/events", ev)
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())

	ev["agentId"] = aliasTestMobileID
	rec = aliasPostJSON(t, h, aliasTestMobileKey, "/api/v1/agent/events", ev)
	p := requireAgentProblem(t, rec, http.StatusConflict, apierr.CodeEventConflict)
	assert.Equal(t, "eventUuid already used by another device", p.Detail)
	assert.NotContains(t, rec.Body.String(), aliasTestWorkstation)
}
