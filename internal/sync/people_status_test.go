package sync

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/immich"
	"github.com/s3ntin3l8/branchdam/internal/testutil"
)

type statusPeopleClient struct {
	err    error
	people []immich.Person
	assets []immich.Asset
}

func (c statusPeopleClient) ListPeople(context.Context) ([]immich.Person, error) {
	return c.people, c.err
}

func (c statusPeopleClient) ListAssetsForPerson(context.Context, string, int) (immich.AssetPage, error) {
	return immich.AssetPage{Items: c.assets}, nil
}

func TestPeopleSyncStatusRecordsOutcome(t *testing.T) {
	sv := NewSupervisor(openTestDB(t), nil)
	notified := 0
	sv.SetPeopleEvents(nil, func() { notified++ })
	ctx := context.Background()
	params := immichParams{exportPath: "/exports"}
	require.Equal(t, PeopleStatus{}, sv.PeopleSyncStatus())

	sv.runPeopleImport(ctx, ctx, statusPeopleClient{err: errors.New("immich: status 401")}, params)
	got := sv.PeopleSyncStatus()
	require.False(t, got.Running)
	require.Equal(t, "immich: status 401", got.LastError)
	require.NotZero(t, got.LastStartedAt)
	require.NotZero(t, got.LastFinishedAt)
	require.Equal(t, 1, notified)

	sv.runPeopleImport(ctx, ctx, statusPeopleClient{
		people: []immich.Person{{ID: "alice", Name: "Alice"}},
		assets: []immich.Asset{{OriginalPath: "/exports/missing.jpg"}, {OriginalPath: "/elsewhere/x.jpg"}},
	}, params)
	got = sv.PeopleSyncStatus()
	require.Empty(t, got.LastError)
	require.Zero(t, got.Imported)
	require.Equal(t, 2, got.Unmatched)
	require.Equal(t, 2, notified)

	// An asset with several people counts once, and a name a user removed
	// from the only matching file is not counted as imported.
	node := seedNode(t, sv.database, seedLocation(t, sv.database, "TIER2_EXPORTS", false), "/exports/a.jpg")
	require.NoError(t, sv.database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.HideNodePerson(ctx, sqlcgen.HideNodePersonParams{NodeID: node.ID, PersonName: "Alice"})
	}))
	two := statusPeopleClient{
		people: []immich.Person{{ID: "alice", Name: "Alice"}, {ID: "bob", Name: "Bob"}},
		assets: []immich.Asset{{OriginalPath: "/exports/a.jpg"}, {OriginalPath: "/elsewhere/x.jpg"}},
	}
	sv.runPeopleImport(ctx, ctx, two, params)
	got = sv.PeopleSyncStatus()
	require.Equal(t, 1, got.Imported)
	require.Equal(t, 1, got.Unmatched)

	// A cancelled import keeps the previous outcome.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	sv.runPeopleImport(ctx, cancelled, statusPeopleClient{err: context.Canceled}, params)
	after := sv.PeopleSyncStatus()
	require.False(t, after.Running)
	require.Empty(t, after.LastError)
	require.Equal(t, 1, after.Unmatched)
}

// The triggered path, raced against status reads.
func TestPeopleSyncStatusAfterTrigger(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/people" {
			<-release
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	sv := NewSupervisor(openTestDB(t), nil)
	sv.Start(ctx, &config.Config{Immich: config.Immich{APIURL: server.URL, APIKey: "secret", LibraryID: "library", ExportPath: "/exports"}})
	defer func() { cancel(); sv.Wait() }()

	require.True(t, sv.PeopleSyncStatus().Configured)
	require.True(t, sv.TriggerPeopleSync())
	require.True(t, sv.PeopleSyncStatus().Running, "a queued pass counts as running")
	close(release)
	require.Eventually(t, func() bool {
		got := sv.PeopleSyncStatus()
		return !got.Running && got.LastError != ""
	}, testutil.Timeout(t, 30*time.Second), 5*time.Millisecond)
	require.Contains(t, sv.PeopleSyncStatus().LastError, "401")
}
