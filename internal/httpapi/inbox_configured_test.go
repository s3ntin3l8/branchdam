package httpapi

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/s3ntin3l8/branchdam/internal/storage"
)

func TestListInboxSaysWhetherAnInboxIsConfigured(t *testing.T) {
	t.Parallel()
	srv := newAuditWiredServer(t, true, true, nil)
	list := func() string {
		rec := inboxReq(t, srv, http.MethodGet, "/api/v1/inbox", "dam-admins")
		assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		return rec.Body.String()
	}
	assert.Contains(t, list(), `"configured":false`)

	srv.guard = storage.NewGuard([]storage.Location{
		{ID: 1, Name: "box", RootPath: t.TempDir(), Tier: "TIER1_LOCAL_SCRATCH", Inbox: true},
	})
	assert.Contains(t, list(), `"configured":true`)
}
