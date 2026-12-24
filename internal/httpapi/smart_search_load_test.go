package httpapi

import (
	"context"
	"net/http"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
)

func TestSmartSearchStatusReindexingWhileLoading(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "loaduser", false, "local")
	const model = "ViT-B-32__openai"
	cfg := smartsearch.Config{Enabled: true, MLURL: "http://ml.invalid:3003", Model: model}
	config := func() smartsearch.Config { return cfg }
	idx := smartsearch.NewIndex()
	fake := &fakeCLIP{}
	srv.smartSearch = smartsearch.NewSearcher(idx, config, func(smartsearch.Config) smartsearch.Encoder { return fake })

	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "load", RootPath: "/load", Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		for _, name := range []string{"a", "b"} {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: "load-" + name, StorageLocationID: loc.ID, FilePath: "/load/" + name + ".mp4", FileName: name + ".mp4",
				FileExt: ".mp4", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			if err := q.InsertClipFrame(ctx, sqlcgen.InsertClipFrameParams{
				NodeID: n.ID, Embedding: smartsearch.EncodeVec([]float32{1, 0}), Model: model,
			}); err != nil {
				return err
			}
		}
		return nil
	}))

	// Hold the load after its first page of one node.
	paged, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	worker := smartsearch.NewWorker(database, nil, nil, nil, idx, config, 1, nil,
		smartsearch.WithLoadPages(1, func([]sqlcgen.ListClipFramesPageRow) {
			once.Do(func() {
				close(paged)
				<-release
			})
		}))

	handler := srv.Handler()
	reindexing := func() bool {
		t.Helper()
		return getJSON[struct {
			Reindexing bool `json:"reindexing"`
		}](t, handler, withSessionCookie(http.MethodGet, "/api/v1/smart-search/status", cookie, nil)).Reindexing
	}

	done := make(chan error, 1)
	go func() { done <- worker.LoadIndex(ctx, model) }()
	<-paged
	during := reindexing()
	close(release)
	require.NoError(t, <-done)
	require.True(t, during, "reindexing during the load")
	require.False(t, reindexing(), "reindexing after the load")
}
