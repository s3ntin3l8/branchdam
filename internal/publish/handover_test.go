package publish_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/immich"
	"github.com/s3ntin3l8/branchdam/internal/publish"
)

const fakeKey = "secret-key"

type copyRequest struct {
	SourceID    string `json:"sourceId"`
	TargetID    string `json:"targetId"`
	Albums      bool   `json:"albums"`
	Favorite    bool   `json:"favorite"`
	SharedLinks bool   `json:"sharedLinks"`
	Sidecar     bool   `json:"sidecar"`
	Stack       bool   `json:"stack"`
}

// fakeImmich lists every file it can find on disk, under its path as id.
type fakeImmich struct {
	t  *testing.T
	mu sync.Mutex
	// hidden counts the searches a path is not listed for yet.
	hidden   map[string]int
	stacked  map[string]bool
	copies   []copyRequest
	searches int
	// copyStatus and copyBody answer a copy that does nothing.
	copyStatus int
	copyBody   string
	// lose makes a copy take effect and then fail.
	lose bool
	// onCopy runs on every copy that succeeds.
	onCopy func()
}

func (i *fakeImmich) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	i.mu.Lock()
	defer i.mu.Unlock()
	switch {
	case r.URL.Path == "/api/search/metadata":
		var in struct {
			OriginalPath string `json:"originalPath"`
		}
		require.NoError(i.t, json.NewDecoder(r.Body).Decode(&in))
		i.searches++
		items := []map[string]any{}
		if i.hidden[in.OriginalPath] > 0 {
			i.hidden[in.OriginalPath]--
		} else if _, err := os.Stat(in.OriginalPath); err == nil {
			// Immich also matches a longer path.
			items = append(items,
				map[string]any{"id": "other", "originalPath": in.OriginalPath + ".bak"},
				map[string]any{"id": in.OriginalPath, "originalPath": in.OriginalPath})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"assets": map[string]any{"items": items}})
	case r.URL.Path == "/api/assets/copy" && r.Method == http.MethodPut:
		var in copyRequest
		require.NoError(i.t, json.NewDecoder(r.Body).Decode(&in))
		if i.copyStatus != 0 {
			i.copies = append(i.copies, in)
			w.WriteHeader(i.copyStatus)
			_, _ = w.Write([]byte(i.copyBody))
			return
		}
		i.copies = append(i.copies, in)
		if in.Stack {
			i.stacked[in.TargetID] = true
		}
		if i.onCopy != nil {
			i.onCopy()
		}
		if i.lose {
			i.lose = false
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case strings.HasPrefix(r.URL.Path, "/api/assets/"):
		id := strings.TrimPrefix(r.URL.Path, "/api/assets/")
		var stack any
		if i.stacked[id] || i.stacked["/"+id] {
			stack = map[string]any{"id": "s"}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "stack": stack})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

type handover struct {
	*fixture
	immich         *fakeImmich
	client         *immich.Client
	original, edit sqlcgen.MediaNode
}

// newHandover publishes an original and then files an edit of it.
func newHandover(t *testing.T) *handover {
	t.Helper()
	f := newFixture(t)
	fake := &fakeImmich{t: t, hidden: map[string]int{}, stacked: map[string]bool{}}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	h := &handover{fixture: f, immich: fake, client: immich.New(immich.Config{APIURL: server.URL, APIKey: fakeKey, LibraryID: "lib"})}
	h.restart()
	h.original = f.source("a.jpg", "photo")
	f.choose(h.original.ID, publish.ActionPublish)
	f.pass()
	h.edit = h.addEdit("a_edit_1.jpg", h.original.ID)
	return h
}

// restart replaces the worker, as a restarted process would.
func (h *handover) restart() {
	h.w = publish.NewWorker(h.db, h.guard, nil,
		func() bool { return h.enabled }, func() string { return h.exports },
		publish.WithScanner(h.fixture),
		publish.WithImmich(func() (publish.Immich, bool) {
			return publish.Immich{API: h.client, Path: func(p string) (string, bool) { return p, true }}, true
		}))
	h.w.SetHandoverDelay(func(int64) time.Duration { return 0 })
}

func (h *handover) addEdit(name string, parent int64) sqlcgen.MediaNode {
	h.t.Helper()
	edit := h.source(name, "edited "+name)
	require.NoError(h.t, h.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		_, err := q.CreateMediaEdge(context.Background(), sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: parent, TargetNodeID: edit.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 1, Tier: 2, Resolver: "filename_stem", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		if err != nil {
			return err
		}
		return q.MarkPublishDirty(context.Background(), parent)
	}))
	return edit
}

func (h *handover) assertKept() sqlcgen.PublishedCopy {
	h.t.Helper()
	assert.ElementsMatch(h.t, []string{h.day("a.jpg"), h.day("a_edit_1.jpg")}, h.files())
	row := h.row(h.original.ID)
	assert.Equal(h.t, publish.StatePublished, row.State)
	return row
}

func (h *handover) assertReplaced(note string) {
	h.t.Helper()
	assert.Equal(h.t, []string{h.day("a_edit_1.jpg")}, h.files())
	row := h.row(h.original.ID)
	assert.Equal(h.t, publish.StateRemoved, row.State, row.Error)
	assert.Empty(h.t, row.Error)
	assert.Contains(h.t, row.HandoverNote, note)
}

func TestHandoverCopiesBeforeRemoving(t *testing.T) {
	t.Parallel()
	h := newHandover(t)
	h.immich.onCopy = func() {
		_, err := os.Stat(h.day("a.jpg"))
		assert.NoError(t, err, "the original is removed only after the copy")
	}
	h.pass()
	h.assertReplaced("copied to the edit")
	assert.Equal(t, []copyRequest{{
		SourceID: h.day("a.jpg"), TargetID: h.day("a_edit_1.jpg"),
		Albums: true, Favorite: true, SharedLinks: true, Sidecar: false, Stack: true,
	}}, h.immich.copies)

	// Publishing the original again forgets the hand-over.
	h.choose(h.edit.ID, publish.ActionUnpublish)
	h.pass()
	row := h.row(h.original.ID)
	assert.Equal(t, publish.StatePublished, row.State)
	assert.Empty(t, row.HandoverNote)
	assert.Empty(t, row.HandoverDone)
}

func TestHandoverWaitsForImmichToListTheEdit(t *testing.T) {
	t.Parallel()
	h := newHandover(t)
	h.immich.hidden[h.day("a_edit_1.jpg")] = 3
	scans := h.scans
	for range 3 {
		h.pass()
		row := h.assertKept()
		assert.Equal(t, "waiting for Immich to list the edit", row.HandoverNote)
		assert.Empty(t, row.Error)
		assert.Empty(t, h.immich.copies)
	}
	assert.Greater(t, h.scans, scans+1, "a later poll scans again")
	h.pass()
	h.assertReplaced("copied to the edit")
	assert.Len(t, h.immich.copies, 1)
}

func TestHandoverRetriesAFailedCopy(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		status int
		body   string
		want   string
	}{
		"server error": {http.StatusInternalServerError, "boom " + fakeKey, "http 500"},
		"forbidden":    {http.StatusForbidden, "no", "asset.copy permissions"},
		"bad request":  {http.StatusBadRequest, `{"message":["sourceId must be a UUID"]}`, "http 400"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHandover(t)
			h.immich.copyStatus, h.immich.copyBody = tc.status, tc.body
			for i := 1; i <= 2; i++ {
				h.pass()
				row := h.assertKept()
				assert.Contains(t, row.Error, tc.want)
				assert.NotContains(t, row.Error, fakeKey)
				assert.NotContains(t, row.HandoverNote, fakeKey)
				assert.EqualValues(t, i, row.RetryCount)
				assert.Len(t, h.immich.copies, i, "one attempt per pass")
			}
			h.immich.copyStatus = 0
			h.pass()
			h.assertReplaced("copied to the edit")
		})
	}
}

// A copy that took effect but whose answer was lost must not send the stack
// again: that deletes it.
func TestHandoverDoesNotCopyAStackTwice(t *testing.T) {
	t.Parallel()
	h := newHandover(t)
	h.immich.lose = true
	h.pass()
	h.assertKept()
	h.pass()
	h.assertReplaced("copied to the edit")
	require.Len(t, h.immich.copies, 2)
	assert.True(t, h.immich.copies[0].Stack)
	assert.False(t, h.immich.copies[1].Stack)
}

func TestHandoverSurvivesARestart(t *testing.T) {
	t.Parallel()
	h := newHandover(t)
	h.immich.hidden[h.day("a_edit_1.jpg")] = 1
	h.pass()
	h.assertKept()
	h.restart()
	// Stops after the copy, before the removal.
	h.w.SetStep(func(name string) error {
		if name == "copied" {
			return errors.New("crash")
		}
		return nil
	})
	require.Error(t, h.w.Pass(context.Background(), false))
	h.assertKept()
	h.restart()
	h.pass()
	h.assertReplaced("copied to the edit")
	assert.Len(t, h.immich.copies, 1)
}

func TestHandoverWithoutAnAPIReplacesAtOnce(t *testing.T) {
	t.Parallel()
	h := newHandover(t)
	h.w = publish.NewWorker(h.db, h.guard, nil,
		func() bool { return true }, func() string { return h.exports },
		publish.WithImmich(func() (publish.Immich, bool) { return publish.Immich{}, false }))
	h.pass()
	h.assertReplaced("no Immich API is configured")
	assert.Zero(t, h.immich.searches)
}

// An API that is set up but cannot be used is a failure, not a missing one.
func TestHandoverKeepsBothWhileTheClientIsNotRunning(t *testing.T) {
	t.Parallel()
	h := newHandover(t)
	h.w = publish.NewWorker(h.db, h.guard, nil,
		func() bool { return true }, func() string { return h.exports },
		publish.WithImmich(func() (publish.Immich, bool) { return publish.Immich{}, true }))
	h.pass()
	assert.Contains(t, h.assertKept().Error, "not running")
}

func TestHandoverOnAVersionWithoutTheCopyRoute(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		status int
		body   string
	}{
		"not found":      {http.StatusNotFound, "Cannot PUT /api/assets/copy"},
		"taken as an id": {http.StatusBadRequest, `{"message":["id must be a UUID"]}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHandover(t)
			h.immich.copyStatus, h.immich.copyBody = tc.status, tc.body
			h.pass()
			h.assertReplaced("cannot copy")
		})
	}
}

func TestHandoverKeepsTheOriginalWhileImmichDoesNotListIt(t *testing.T) {
	t.Parallel()
	h := newHandover(t)
	h.immich.hidden[h.day("a.jpg")] = 1000
	for range 12 {
		h.pass()
	}
	row := h.assertKept()
	assert.Equal(t, "Immich does not list the replaced file", row.Error, "a long wait is shown")
	assert.Empty(t, h.immich.copies)
}

func TestHandoverKeepsTheOriginalUntilTheEditIsPublished(t *testing.T) {
	t.Parallel()
	h := newHandover(t)
	require.NoError(t, os.Remove(h.edit.FilePath))
	h.pass()
	assert.Equal(t, []string{h.day("a.jpg")}, h.files())
	row := h.row(h.original.ID)
	assert.Equal(t, publish.StatePublished, row.State)
	assert.Equal(t, "waiting for the edit to be published", row.HandoverNote)
}

func TestHandoverFromAnOlderVersionOfAnEdit(t *testing.T) {
	t.Parallel()
	h := newHandover(t)
	h.pass()
	h.assertReplaced("copied to the edit")

	newer := h.addEdit("a_edit_2.jpg", h.original.ID)
	require.NoError(t, h.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		for i, id := range []int64{h.edit.ID, newer.ID} {
			if err := q.InsertEditVersion(context.Background(), sqlcgen.InsertEditVersionParams{
				NodeID: id, OriginalNodeID: h.original.ID, ExportName: "a.jpg", Sequence: int64(i + 1),
			}); err != nil {
				return err
			}
		}
		return nil
	}))
	h.immich.copies = nil
	h.pass()
	assert.Equal(t, []string{h.day("a_edit_2.jpg")}, h.files())
	require.Len(t, h.immich.copies, 1)
	assert.Equal(t, h.day("a_edit_1.jpg"), h.immich.copies[0].SourceID)
	assert.Equal(t, h.day("a_edit_2.jpg"), h.immich.copies[0].TargetID)
}

// With two edits shown, both get the albums and one the stack.
func TestHandoverToTwoEdits(t *testing.T) {
	t.Parallel()
	h := newHandover(t)
	second := h.addEdit("a_bw.jpg", h.original.ID)
	h.immich.hidden[h.day("a_bw.jpg")] = 1
	h.pass()
	assert.Len(t, h.files(), 3)
	h.pass()
	assert.ElementsMatch(t, []string{h.day("a_edit_1.jpg"), h.day("a_bw.jpg")}, h.files())
	require.Len(t, h.immich.copies, 2, "the first edit is not copied to again")
	assert.True(t, h.immich.copies[0].Stack)
	assert.False(t, h.immich.copies[1].Stack)
	targets := []string{h.immich.copies[0].TargetID, h.immich.copies[1].TargetID}
	slices.Sort(targets)
	assert.Equal(t, []string{h.day("a_bw.jpg"), h.day("a_edit_1.jpg")}, targets)
	assert.Equal(t, publish.StateRemoved, h.row(h.original.ID).State)
	assert.Equal(t, publish.StatePublished, h.row(second.ID).State)
}

// A status a proxy could answer with is not a missing route.
func TestHandoverKeepsTheOriginalOnAProxyError(t *testing.T) {
	t.Parallel()
	for _, status := range []int{http.StatusNotFound, http.StatusMethodNotAllowed} {
		h := newHandover(t)
		h.immich.copyStatus, h.immich.copyBody = status, "not here"
		h.pass()
		h.assertKept()
	}
}

func TestHandoverKeepsAWaitingOriginalWhileTheEditIsInReview(t *testing.T) {
	t.Parallel()
	h := newHandover(t)
	h.immich.hidden[h.day("a_edit_1.jpg")] = 1
	h.pass()
	h.assertKept()
	require.NoError(t, h.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		if err := q.InsertRetireCandidate(context.Background(), sqlcgen.InsertRetireCandidateParams{
			NodeID: h.edit.ID, TriggerName: "USED_IN_FINAL", EvidenceJson: `{"hide":true}`,
		}); err != nil {
			return err
		}
		return q.MarkPublishDirty(context.Background(), h.edit.ID)
	}))
	h.pass()
	assert.Equal(t, []string{h.day("a.jpg")}, h.files())
	assert.Empty(t, h.immich.copies)
}
