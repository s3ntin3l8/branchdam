package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/agent"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

func TestAgentEventAfterPathRepairCreatesNoSecondNode(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, database, _, _, archive := errorCodeServer(t, true)

	rows, err := database.Reader.ListStorageLocations(ctx)
	require.NoError(t, err)
	var locations []storage.Location
	var archiveID int64
	for _, l := range rows {
		locations = append(locations, storage.Location{ID: l.ID, Name: l.Name, RootPath: l.RootPath, Tier: l.Tier})
		if l.RootPath == archive {
			archiveID = l.ID
		}
	}
	require.NotZero(t, archiveID)
	guard := storage.NewGuard(locations)

	var stored sqlcgen.MediaNode
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		stored, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: uuid.NewString(), StorageLocationID: archiveID,
			FilePath: archive + "/a/./b.mov", FileName: "b.mov", FileExt: ".mov",
			FilenameStem:   sql.NullString{String: "b", Valid: true},
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		return err
	}))
	_, err = pipeline.RepairNonCanonicalPaths(ctx, database, guard, slog.New(slog.NewTextHandler(io.Discard, nil)), false)
	require.NoError(t, err)

	clean := filepath.Join(archive, "a", "b.mov")
	payload, err := json.Marshal(agent.NodeCreatedPayload{NodeUUID: uuid.NewString(), FilePath: clean})
	require.NoError(t, err)
	rec := agentRequest(t, h, http.MethodPost, "/api/v1/agent/events", routeTestAgentKey, map[string]any{
		"agentId": "test-device", "eventType": agent.EventNodeCreated, "payload": string(payload),
	})
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())

	stats, err := agent.NewDrainer(database, guard, nil).DrainAll(ctx)
	require.NoError(t, err)
	// The event is processed and refused by the live-path unique index.
	assert.Equal(t, 1, stats.Failed)
	assert.Zero(t, stats.Processed)

	nodes, err := database.Reader.ListNodePathsForRepair(ctx, sqlcgen.ListNodePathsForRepairParams{BatchSize: 100})
	require.NoError(t, err)
	require.Len(t, nodes, 1)
	assert.Equal(t, stored.ID, nodes[0].ID)
	assert.Equal(t, clean, nodes[0].FilePath)
}
