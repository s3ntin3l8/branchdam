package immich

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPeopleClientPaginationAndAuth(t *testing.T) {
	pages := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "secret", r.Header.Get("X-Api-Key"))
		switch r.URL.Path {
		case "/api/people":
			pages++
			require.Equal(t, "GET", r.Method)
			require.Equal(t, "250", r.URL.Query().Get("size"))
			require.Equal(t, "false", r.URL.Query().Get("withHidden"))
			if r.URL.Query().Get("page") == "1" {
				_, _ = w.Write([]byte(`{"people":[{"id":"alice","name":"Alice"},{"id":"hidden","name":"Hidden","isHidden":true},{"id":"unnamed","name":" "}],"hasNextPage":true}`))
			} else {
				_, _ = w.Write([]byte(`{"people":[{"id":"bob","name":"Bob"}],"hasNextPage":false}`))
			}
		case "/api/search/metadata":
			require.Equal(t, "POST", r.Method)
			var payload struct {
				PersonIDs []string `json:"personIds"`
				Page      int      `json:"page"`
				Size      int      `json:"size"`
			}
			require.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
			require.Equal(t, []string{"alice"}, payload.PersonIDs)
			require.Equal(t, 250, payload.Size)
			if payload.Page == 1 {
				_, _ = w.Write([]byte(`{"assets":{"items":[{"id":"one","originalPath":"/photos/a.jpg"}],"nextPage":"2"}}`))
			} else {
				_, _ = w.Write([]byte(`{"assets":{"items":[],"nextPage":null}}`))
			}
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	client := New(Config{APIURL: server.URL, APIKey: "secret", LibraryID: "library"})
	people, err := client.ListPeople(context.Background())
	require.NoError(t, err)
	require.Len(t, people, 2)
	require.Equal(t, "Bob", people[1].Name)
	require.Equal(t, 2, pages)
	page, err := client.ListAssetsForPerson(context.Background(), "alice", 1)
	require.NoError(t, err)
	require.Equal(t, "2", page.NextPage)
	require.Equal(t, Asset{ID: "one", OriginalPath: "/photos/a.jpg"}, page.Items[0])
	page, err = client.ListAssetsForPerson(context.Background(), "alice", 2)
	require.NoError(t, err)
	require.Empty(t, page.NextPage)
}

func TestPeopleClientRetries(t *testing.T) {
	for _, status := range []int{401, 429, 503} {
		for _, assets := range []bool{false, true} {
			t.Run(http.StatusText(status)+map[bool]string{true: "Assets", false: "People"}[assets], func(t *testing.T) {
				calls := 0
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { calls++; w.WriteHeader(status) }))
				defer server.Close()
				client := New(Config{APIURL: server.URL, LibraryID: "library"})
				var err error
				if assets {
					_, err = client.ListAssetsForPerson(context.Background(), "p", 1)
				} else {
					_, err = client.ListPeople(context.Background())
				}
				var httpErr *ErrImmichHTTP
				require.ErrorAs(t, err, &httpErr)
				require.Equal(t, status, httpErr.Status)
				want := 3
				if status == 401 {
					want = 1
				}
				require.Equal(t, want, calls)
			})
		}
	}
}
