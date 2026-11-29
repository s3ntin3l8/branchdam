package sync

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/config"
)

func TestPeopleSupervisorCancelsReloadAndJoins(t *testing.T) {
	started := make(chan struct{}, 1)
	cancelled := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/people" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		started <- struct{}{}
		<-r.Context().Done()
		cancelled <- struct{}{}
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	sv := NewSupervisor(openTestDB(t), nil)
	cfg := &config.Config{Immich: config.Immich{APIURL: server.URL, APIKey: "secret", LibraryID: "library", ExportPath: "/exports"}}
	sv.Start(ctx, cfg)
	defer func() { cancel(); sv.Wait() }()
	require.True(t, sv.TriggerPeopleSync())
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("people request did not start")
	}
	cleared := *cfg
	cleared.Immich.APIURL = ""
	sv.Reload(&cleared)
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("reload did not cancel people request")
	}
	require.False(t, sv.TriggerPeopleSync())
	cancel()
	sv.Wait()
	sv.Reload(cfg)
	sv.Start(context.Background(), cfg)
	require.False(t, sv.TriggerPeopleSync(), "shutdown must refuse new work")
}

func TestPeopleSupervisorRefusesCancelledStart(t *testing.T) {
	sv := NewSupervisor(openTestDB(t), nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	sv.Start(ctx, &config.Config{})
	require.Nil(t, sv.rootCtx)
	sv.Wait()
}
