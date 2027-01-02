package graph

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

func seedPathHistoryLocation(t *testing.T, database *db.DB, root string) int64 {
	t.Helper()
	var id int64
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		row, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name:     "archive-" + uuid.NewString()[:8],
			RootPath: root,
			Tier:     "TIER3_MASTER_ARCHIVE",
			ReadOnly: 0,
			Prunable: 0,
		})
		if err != nil {
			return err
		}
		id = row.ID
		return nil
	})
	if err != nil {
		t.Fatalf("seed storage location: %v", err)
	}
	return id
}

func TestProjectSidecarResolver_LiveNodeAtOldPathWinsOverHistory(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	root := t.TempDir()
	locID := seedPathHistoryLocation(t, database, root)

	oldPath := filepath.Join(root, "inbox", "C0001.MP4")
	movedPath := filepath.Join(root, "2025", "C0001.MP4")
	var movedNode, liveNode sqlcgen.MediaNode
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		movedNode, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          uuid.NewString(),
			StorageLocationID: locID,
			FilePath:          movedPath,
			FileName:          "C0001.MP4",
			FileExt:           "mp4",
			LifecycleState:    "ACTIVE",
			GraphStatus:       "UNLINKED",
			IndexingStatus:    "INDEXED_SHALLOW",
		})
		if err != nil {
			return err
		}
		if err := db.RecordNodePathHistory(ctx, q, movedNode.ID, oldPath, movedPath, db.PathOriginScan, true); err != nil {
			return err
		}
		liveNode, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          uuid.NewString(),
			StorageLocationID: locID,
			FilePath:          oldPath,
			FileName:          "C0001.MP4",
			FileExt:           "mp4",
			LifecycleState:    "ACTIVE",
			GraphStatus:       "UNLINKED",
			IndexingStatus:    "INDEXED_SHALLOW",
		})
		return err
	}); err != nil {
		t.Fatalf("seed nodes: %v", err)
	}

	damPath := filepath.Join(root, "edit.dam.json")
	content := fmt.Sprintf(`{"version":"1.0","project_name":"Test","media_references":[{"raw_path":%q,"role":"media"}]}`, oldPath)
	if err := os.WriteFile(damPath, []byte(content), 0o600); err != nil {
		t.Fatalf("write dam.json: %v", err)
	}

	resolver := NewProjectSidecarResolver(nil, storage.NewGuard([]storage.Location{{ID: locID, Name: "test", RootPath: root, Tier: "TIER2_EXPORTS"}}))
	candidates, err := resolver.Resolve(ctx, Node{ID: 9999, FilePath: damPath, FileName: "edit.dam.json", FileExt: "dam.json"}, NewLookup(database.Reader))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(candidates) != 1 {
		t.Fatalf("got %d candidates, want 1: %+v", len(candidates), candidates)
	}
	if candidates[0].ParentID != liveNode.ID {
		t.Errorf("ParentID = %d, want live node %d (not moved node %d)", candidates[0].ParentID, liveNode.ID, movedNode.ID)
	}
}

func TestProjectSidecarResolver_AmbiguousPreviousPathSkipsWithWarning(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	root := t.TempDir()
	locID := seedPathHistoryLocation(t, database, root)

	sharedOldPath := filepath.Join(root, "inbox", "C0001.MP4")
	pathA := filepath.Join(root, "a", "C0001.MP4")
	pathB := filepath.Join(root, "b", "C0001.MP4")
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		nodeA, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          uuid.NewString(),
			StorageLocationID: locID,
			FilePath:          pathA,
			FileName:          "C0001.MP4",
			FileExt:           "mp4",
			LifecycleState:    "ACTIVE",
			GraphStatus:       "UNLINKED",
			IndexingStatus:    "INDEXED_SHALLOW",
		})
		if err != nil {
			return err
		}
		if err := db.RecordNodePathHistory(ctx, q, nodeA.ID, sharedOldPath, pathA, db.PathOriginScan, true); err != nil {
			return err
		}
		nodeB, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          uuid.NewString(),
			StorageLocationID: locID,
			FilePath:          pathB,
			FileName:          "C0001.MP4",
			FileExt:           "mp4",
			LifecycleState:    "ACTIVE",
			GraphStatus:       "UNLINKED",
			IndexingStatus:    "INDEXED_SHALLOW",
		})
		if err != nil {
			return err
		}
		return db.RecordNodePathHistory(ctx, q, nodeB.ID, sharedOldPath, pathB, db.PathOriginScan, true)
	}); err != nil {
		t.Fatalf("seed nodes: %v", err)
	}

	damPath := filepath.Join(root, "edit.dam.json")
	content := fmt.Sprintf(`{"version":"1.0","project_name":"Test","media_references":[{"raw_path":%q,"role":"media"}]}`, sharedOldPath)
	if err := os.WriteFile(damPath, []byte(content), 0o600); err != nil {
		t.Fatalf("write dam.json: %v", err)
	}

	var logBuf bytes.Buffer
	oldLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	defer slog.SetDefault(oldLogger)

	resolver := NewProjectSidecarResolver(nil, storage.NewGuard([]storage.Location{{ID: locID, Name: "test", RootPath: root, Tier: "TIER2_EXPORTS"}}))
	candidates, err := resolver.Resolve(ctx, Node{ID: 9999, FilePath: damPath, FileName: "edit.dam.json", FileExt: "dam.json"}, NewLookup(database.Reader))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(candidates) != 0 {
		t.Fatalf("got %d candidates, want 0 for ambiguous previous path: %+v", len(candidates), candidates)
	}
	if !strings.Contains(logBuf.String(), "ambiguous previous-path reference match skipped") {
		t.Errorf("expected ambiguous previous-path warning log, got: %s", logBuf.String())
	}
}

func TestProjectSidecarResolver_AmbiguousRewrittenHistoryFallsBackToRawHistory(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	root := t.TempDir()
	locID := seedPathHistoryLocation(t, database, root)

	scratchPath := filepath.Join(root, "scratch", "inbox", "A.mp4")
	archivePath := filepath.Join(root, "archive", "inbox", "A.mp4")
	pathX := filepath.Join(root, "final", "X.mp4")
	pathY := filepath.Join(root, "final", "Y.mp4")

	var nodeXID int64
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		nodeX, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          uuid.NewString(),
			StorageLocationID: locID,
			FilePath:          pathX,
			FileName:          "X.mp4",
			FileExt:           "mp4",
			LifecycleState:    "ACTIVE",
			GraphStatus:       "UNLINKED",
			IndexingStatus:    "INDEXED_SHALLOW",
		})
		if err != nil {
			return err
		}
		nodeXID = nodeX.ID
		if err := db.RecordNodePathHistory(ctx, q, nodeX.ID, scratchPath, archivePath, db.PathOriginScan, true); err != nil {
			return err
		}
		if err := db.RecordNodePathHistory(ctx, q, nodeX.ID, archivePath, pathX, db.PathOriginScan, true); err != nil {
			return err
		}

		nodeY, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          uuid.NewString(),
			StorageLocationID: locID,
			FilePath:          pathY,
			FileName:          "Y.mp4",
			FileExt:           "mp4",
			LifecycleState:    "ACTIVE",
			GraphStatus:       "UNLINKED",
			IndexingStatus:    "INDEXED_SHALLOW",
		})
		if err != nil {
			return err
		}
		return db.RecordNodePathHistory(ctx, q, nodeY.ID, archivePath, pathY, db.PathOriginScan, true)
	}); err != nil {
		t.Fatalf("seed nodes: %v", err)
	}

	damPath := filepath.Join(root, "edit.dam.json")
	content := fmt.Sprintf(`{"version":"1.0","project_name":"Test","media_references":[{"raw_path":%q,"role":"media"}]}`, scratchPath)
	if err := os.WriteFile(damPath, []byte(content), 0o600); err != nil {
		t.Fatalf("write dam.json: %v", err)
	}

	var logBuf bytes.Buffer
	oldLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	defer slog.SetDefault(oldLogger)

	rewrites := []config.PathRewrite{
		{From: filepath.Join(root, "scratch"), To: filepath.Join(root, "archive")},
	}
	resolver := NewProjectSidecarResolver(rewrites, storage.NewGuard([]storage.Location{{ID: locID, Name: "test", RootPath: root, Tier: "TIER2_EXPORTS"}}))
	candidates, err := resolver.Resolve(ctx, Node{ID: 9999, FilePath: damPath, FileName: "edit.dam.json", FileExt: "dam.json"}, NewLookup(database.Reader))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(candidates) != 1 || candidates[0].ParentID != nodeXID {
		t.Fatalf("got candidates %+v, want 1 candidate with ParentID=%d", candidates, nodeXID)
	}
	if !strings.Contains(logBuf.String(), "ambiguous previous-path reference match skipped") {
		t.Errorf("expected ambiguous previous-path warning for rewritten path, got: %s", logBuf.String())
	}
}
