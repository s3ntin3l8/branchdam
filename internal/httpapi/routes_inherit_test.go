package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/hashing"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/sse"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// inheritTestServer builds a Server whose Guard covers rootPath and seeds a
// Tier-2 location + parent/child nodes + a parent edge.
func inheritTestServer(t *testing.T, rootPath string) (*Server, *db.DB, sqlcgen.MediaNode, sqlcgen.MediaNode) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "inherit.db")
	database, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	resolved, err := filepath.EvalSymlinks(rootPath)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	var locID int64
	err = database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name: "inherit-t2", RootPath: resolved, Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		locID = loc.ID
		return err
	})
	if err != nil {
		t.Fatalf("seed location: %v", err)
	}
	guard := storage.NewGuard([]storage.Location{{ID: locID, Name: "inherit-t2", RootPath: resolved, Tier: "TIER2_EXPORTS", ReadOnly: false}})

	srv := New(Deps{
		Config: &config.Config{Agent: config.Agent{}},
		DB:     database, Prober: probe.New(), Guard: guard,
		Engine: graph.NewEngine(database, nil), Hub: sse.New(), Version: "test",

		agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})

	parent := seedInheritNode(t, database, locID, filepath.Join(resolved, "parent.jpg"), "uuid-parent")
	// The child's file exists, as for a live node; tests that need a
	// specific payload overwrite it.
	if err := os.WriteFile(filepath.Join(resolved, "child.jpg"), []byte("child"), 0o600); err != nil {
		t.Fatalf("write child file: %v", err)
	}
	child := seedInheritNode(t, database, locID, filepath.Join(resolved, "child.jpg"), "uuid-child")
	err = database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		_, err := q.CreateMediaEdge(context.Background(), sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: parent.ID, TargetNodeID: child.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 0.9, Tier: 2, Resolver: "test", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed edge: %v", err)
	}
	return srv, database, parent, child
}

func seedInheritNode(t *testing.T, database *db.DB, locID int64, path, uuid string) sqlcgen.MediaNode {
	t.Helper()
	var node sqlcgen.MediaNode
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		n, err := q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid: uuid, StorageLocationID: locID, FilePath: path, FileName: filepath.Base(path),
			FileExt: "jpg", SizeBytes: 1, MtimeUnix: time.Now().Unix(),
			FastHash: &[]string{"aaaaaaaaaaaaaaaa"}[0], IndexingStatus: "INDEXED_SHALLOW",
			GraphStatus: "LINKED", LifecycleState: "ACTIVE", FilenameStem: sql.NullString{String: "x", Valid: true},
		})
		node = n
		return err
	})
	if err != nil {
		t.Fatalf("seed node: %v", err)
	}
	return node
}

func TestInheritMetadataConflicts(t *testing.T) {
	t.Parallel()
	t.Run("unknown asset 404s", func(t *testing.T) {
		srv, _, _, _ := inheritTestServer(t, t.TempDir())
		rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/999999/inherit-metadata", nil)
		if rr.Code != http.StatusNotFound {
			t.Errorf("status = %d, want 404", rr.Code)
		}
	})

	t.Run("read-only location 409s before exiftool", func(t *testing.T) {
		srv, database, _, child := inheritTestServer(t, t.TempDir())
		roRoot := t.TempDir()
		resolved, _ := filepath.EvalSymlinks(roRoot)
		var roLocID int64
		err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			loc, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
				Name: "inherit-t3", RootPath: resolved, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: 1, Prunable: 0,
			})
			roLocID = loc.ID
			return err
		})
		if err != nil {
			t.Fatalf("seed ro location: %v", err)
		}
		err = database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			_, err := q.RebaseMissingNodePath(context.Background(), sqlcgen.RebaseMissingNodePathParams{
				ID: child.ID, FilePath: filepath.Join(resolved, "child.jpg"), FileName: "child.jpg",
				StorageLocationID: roLocID, MtimeUnix: time.Now().Unix(),
			})
			return err
		})
		if err != nil {
			t.Fatalf("rebase child: %v", err)
		}
		srv.guard = storage.NewGuard([]storage.Location{{ID: roLocID, Name: "inherit-t3", RootPath: resolved, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: true}})

		rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/"+fmt.Sprint(child.ID)+"/inherit-metadata", nil)
		if rr.Code != http.StatusConflict {
			t.Errorf("status = %d, want 409", rr.Code)
		}
	})

	t.Run("tier-3-only parent edge 409s", func(t *testing.T) {
		srv, database, _, child := inheritTestServer(t, t.TempDir())
		// Reject the seeded valid Tier-2 edge first, so the only remaining
		// resolved edge is the Tier-3 one seeded below -- pipeline.PickWinningParent
		// must never fall back to a heuristic match just because nothing
		// better is left.
		var locID int64
		if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			rows, err := q.ListEdgesByTarget(context.Background(), child.ID)
			if err != nil {
				return err
			}
			for _, e := range rows {
				if _, err := q.RejectMediaEdge(context.Background(), sqlcgen.RejectMediaEdgeParams{ID: e.ID, ReviewedBy: sql.NullString{}}); err != nil {
					return err
				}
			}
			locID = child.StorageLocationID
			return nil
		}); err != nil {
			t.Fatalf("reject seeded edge: %v", err)
		}
		t3Parent := seedInheritNode(t, database, locID, filepath.Join(t.TempDir(), "t3-parent.jpg"), "uuid-t3-parent")
		err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			_, err := q.CreateMediaEdge(context.Background(), sqlcgen.CreateMediaEdgeParams{
				SourceNodeID: t3Parent.ID, TargetNodeID: child.ID, RelationshipType: "DERIVED_FROM",
				Confidence: 0.99, Tier: 3, Resolver: "heuristic", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
			})
			return err
		})
		if err != nil {
			t.Fatalf("seed tier-3 edge: %v", err)
		}

		rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/"+fmt.Sprint(child.ID)+"/inherit-metadata", nil)
		if rr.Code != http.StatusConflict {
			t.Errorf("status = %d, want 409, body = %s", rr.Code, rr.Body.String())
		}
	})
	t.Run("DUPLICATE_OF-only parent edge 409s", func(t *testing.T) {
		srv, database, _, child := inheritTestServer(t, t.TempDir())
		// Reject the seeded valid Tier-2 edge, add a DUPLICATE_OF edge as the
		// only remaining resolved candidate -- a duplicate is not ancestry and
		// must never be treated as an identity source.
		var locID int64
		if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			rows, err := q.ListEdgesByTarget(context.Background(), child.ID)
			if err != nil {
				return err
			}
			for _, e := range rows {
				if _, err := q.RejectMediaEdge(context.Background(), sqlcgen.RejectMediaEdgeParams{ID: e.ID, ReviewedBy: sql.NullString{}}); err != nil {
					return err
				}
			}
			locID = child.StorageLocationID
			return nil
		}); err != nil {
			t.Fatalf("reject seeded edge: %v", err)
		}
		dup := seedInheritNode(t, database, locID, filepath.Join(t.TempDir(), "dup.jpg"), "uuid-dup")
		err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			_, err := q.CreateMediaEdge(context.Background(), sqlcgen.CreateMediaEdgeParams{
				SourceNodeID: dup.ID, TargetNodeID: child.ID, RelationshipType: "DUPLICATE_OF",
				Confidence: 1.0, Tier: 1, Resolver: "manual", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
			})
			return err
		})
		if err != nil {
			t.Fatalf("seed duplicate-of edge: %v", err)
		}

		rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/"+fmt.Sprint(child.ID)+"/inherit-metadata", nil)
		if rr.Code != http.StatusConflict {
			t.Errorf("status = %d, want 409, body = %s", rr.Code, rr.Body.String())
		}
	})
	t.Run("ARCHIVED parent 409s", func(t *testing.T) {
		srv, database, parent, child := inheritTestServer(t, t.TempDir())
		if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			return q.ArchiveMediaNode(context.Background(), parent.ID)
		}); err != nil {
			t.Fatalf("archive parent: %v", err)
		}

		rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/"+fmt.Sprint(child.ID)+"/inherit-metadata", nil)
		if rr.Code != http.StatusConflict {
			t.Errorf("status = %d, want 409, body = %s", rr.Code, rr.Body.String())
		}
	})
	t.Run("MISSING parent 409s", func(t *testing.T) {
		srv, database, parent, child := inheritTestServer(t, t.TempDir())
		if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			return q.MarkNodeMissing(context.Background(), parent.ID)
		}); err != nil {
			t.Fatalf("mark parent missing: %v", err)
		}

		rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/"+fmt.Sprint(child.ID)+"/inherit-metadata", nil)
		if rr.Code != http.StatusConflict {
			t.Errorf("status = %d, want 409, body = %s", rr.Code, rr.Body.String())
		}
	})
	t.Run("needs-review parent edge 409s", func(t *testing.T) {
		srv, database, _, child := inheritTestServer(t, t.TempDir())
		// Reject the seeded AUTO_ACCEPTED edge, then add a NEEDS_REVIEW edge
		// from a second parent -- an unconfirmed lineage must never be used as
		// an identity source.
		var locID int64
		if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			rows, err := q.ListEdgesByTarget(context.Background(), child.ID)
			if err != nil {
				return err
			}
			for _, e := range rows {
				if _, err := q.RejectMediaEdge(context.Background(), sqlcgen.RejectMediaEdgeParams{ID: e.ID, ReviewedBy: sql.NullString{}}); err != nil {
					return err
				}
			}
			locID = child.StorageLocationID
			return nil
		}); err != nil {
			t.Fatalf("reject seeded edge: %v", err)
		}
		nrParent := seedInheritNode(t, database, locID, filepath.Join(t.TempDir(), "nr-parent.jpg"), "uuid-nr-parent")
		err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			_, err := q.CreateMediaEdge(context.Background(), sqlcgen.CreateMediaEdgeParams{
				SourceNodeID: nrParent.ID, TargetNodeID: child.ID, RelationshipType: "DERIVED_FROM",
				Confidence: 0.8, Tier: 2, Resolver: "test", EvidenceJson: "{}", ReviewState: "NEEDS_REVIEW",
			})
			return err
		})
		if err != nil {
			t.Fatalf("seed needs-review edge: %v", err)
		}

		rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/"+fmt.Sprint(child.ID)+"/inherit-metadata", nil)
		if rr.Code != http.StatusConflict {
			t.Errorf("status = %d, want 409", rr.Code)
		}
	})
}

// requireExiftoolAndFFmpeg skips the test when either external binary is
// absent, per internal/probe's convention: this package must still build and
// its non-exiftool tests must still pass without them.
func requireExiftoolAndFFmpeg(t *testing.T) (exiftoolPath string) {
	t.Helper()
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed, skipping")
	}
	_ = ffmpegPath
	exiftoolPath, err = exec.LookPath("exiftool")
	if err != nil {
		t.Skip("exiftool not installed, skipping")
	}
	return exiftoolPath
}

// makeTaggedFixtureJPEG generates a tiny real JPEG via ffmpeg and, if tags is
// non-empty, stamps it with exiftool -- mirroring internal/probe's
// makeFixtureJPEG, kept local to this package rather than shared so the two
// packages' test fixtures can drift independently.
func makeTaggedFixtureJPEG(t *testing.T, exiftoolPath, path string, tags map[string]string) {
	t.Helper()
	ffmpeg := exec.Command("ffmpeg", "-y", "-f", "lavfi", "-i", "color=c=red:s=64x64", "-frames:v", "1", path)
	if out, err := ffmpeg.CombinedOutput(); err != nil {
		t.Fatalf("generate fixture jpeg: %v\n%s", err, out)
	}
	if len(tags) == 0 {
		return
	}
	args := []string{"-overwrite_original"}
	for k, v := range tags {
		args = append(args, "-"+k+"="+v)
	}
	args = append(args, path)
	if out, err := exec.Command(exiftoolPath, args...).CombinedOutput(); err != nil {
		t.Fatalf("tag fixture jpeg: %v\n%s", err, out)
	}
}

// fastHashOf re-hashes a file exactly as internal/pipeline's scan path would,
// so the test can assert the DB's fast_hash actually agrees with the file on
// disk -- the property finding A's fix establishes.
func fastHashOf(t *testing.T, path string) (hash string, size, mtimeUnix int64) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open for hash: %v", err)
	}
	defer func() { _ = f.Close() }()
	stat, err := f.Stat()
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	hash, err = hashing.FastHash(f, stat.Size())
	if err != nil {
		t.Fatalf("FastHash: %v", err)
	}
	return hash, stat.Size(), stat.ModTime().Unix()
}

// TestInheritMetadataRefusesProjectFileChild backs #199's defense-in-depth
// guard: even when an AUTO_ACCEPTED DERIVED_FROM edge already exists with a
// project file as the child (e.g. created before handleCreateEdge's guard
// shipped, or via a filename-stem/XMP match during automatic resolution),
// handleInheritMetadata must refuse to run exiftool in-place against the
// project archive. The refusal fires before any exiftool call, so this test
// needs neither exiftool nor ffmpeg installed.
func TestInheritMetadataRefusesProjectFileChild(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	var parent, child sqlcgen.MediaNode
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "loc", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		parent, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-parent", FilePath: "/parent.jpg", FileName: "parent.jpg", FileExt: "jpg", IndexingStatus: "INDEXED_FULL", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		child, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-child", FilePath: "/edit.dam.json", FileName: "edit.dam.json", FileExt: "dam.json", IndexingStatus: "INDEXED_FULL", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		_, err = q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: parent.ID, TargetNodeID: child.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 1.0, Tier: 1, Resolver: "manual", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed nodes: %v", err)
	}

	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/"+fmt.Sprint(child.ID)+"/inherit-metadata", nil)
	if rr.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409, body = %s", rr.Code, rr.Body.String())
	}
	if got := rr.Body.String(); !strings.Contains(got, "project file") {
		t.Errorf("body = %q, want it to mention the project file refusal", got)
	}
}

// TestInheritMetadataDryRunWritesNothing covers ?dryRun=1: the SPA's
// confirmation preview. It must report the tags the real call would stamp
// (and which parent they come from) while leaving both the file on disk and
// the media_nodes row byte-for-byte untouched -- and it must still refuse a
// read-only location, so the preview never promises a write the confirm
// click would then be denied.
func TestInheritMetadataDryRunWritesNothing(t *testing.T) {
	fakeExiftoolOnPath(t)
	root := t.TempDir()
	srv, database, parent, child := inheritTestServer(t, root)
	resolved, _ := filepath.EvalSymlinks(root)
	childBytes := []byte("not really a jpeg, but nothing may read or rewrite it")
	if err := os.WriteFile(filepath.Join(resolved, "child.jpg"), childBytes, 0o600); err != nil {
		t.Fatalf("write child: %v", err)
	}
	if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		return q.InsertNodeMetadata(context.Background(), sqlcgen.InsertNodeMetadataParams{
			NodeID: parent.ID, Source: "exiftool", Key: "EXIF:Make", Value: "SONY",
		})
	}); err != nil {
		t.Fatalf("seed parent metadata: %v", err)
	}
	before, err := database.Reader.GetMediaNodeByID(context.Background(), child.ID)
	if err != nil {
		t.Fatalf("get child before: %v", err)
	}

	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/"+fmt.Sprint(child.ID)+"/inherit-metadata?dryRun=1", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body = %s", rr.Code, rr.Body.String())
	}
	var body struct {
		Inherited      map[string]string `json:"inherited"`
		DryRun         bool              `json:"dryRun"`
		ParentID       int64             `json:"parentId"`
		ParentFileName string            `json:"parentFileName"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !body.DryRun {
		t.Errorf("dryRun = false, want true")
	}
	if body.Inherited["EXIF:Make"] != "SONY" {
		t.Errorf("planned EXIF:Make = %q, want SONY (body %s)", body.Inherited["EXIF:Make"], rr.Body.String())
	}
	if body.Inherited["XMP-xmpMM:DerivedFromDocumentID"] != "uuid-parent" {
		t.Errorf("planned XMP-xmpMM:DerivedFromDocumentID = %q, want uuid-parent", body.Inherited["XMP-xmpMM:DerivedFromDocumentID"])
	}
	if body.ParentID != parent.ID || body.ParentFileName != "parent.jpg" {
		t.Errorf("parent = (%d, %q), want (%d, parent.jpg)", body.ParentID, body.ParentFileName, parent.ID)
	}

	got, err := os.ReadFile(filepath.Join(resolved, "child.jpg"))
	if err != nil {
		t.Fatalf("read child after: %v", err)
	}
	if !bytes.Equal(got, childBytes) {
		t.Errorf("child file changed on a dry run")
	}
	after, err := database.Reader.GetMediaNodeByID(context.Background(), child.ID)
	if err != nil {
		t.Fatalf("get child after: %v", err)
	}
	if after.DerivedFromID != before.DerivedFromID || after.SizeBytes != before.SizeBytes ||
		after.MtimeUnix != before.MtimeUnix || *after.FastHash != *before.FastHash || after.ThumbState != before.ThumbState {
		t.Errorf("child row changed on a dry run: before %+v, after %+v", before, after)
	}
	meta, err := database.Reader.ListNodeMetadata(context.Background(), child.ID)
	if err != nil {
		t.Fatalf("list child metadata: %v", err)
	}
	if len(meta) != 0 {
		t.Errorf("child node_metadata gained %d rows on a dry run", len(meta))
	}

	t.Run("read-only location still 409s", func(t *testing.T) {
		srv.guard = storage.NewGuard([]storage.Location{{ID: child.StorageLocationID, Name: "inherit-t2", RootPath: resolved, Tier: "TIER2_EXPORTS", ReadOnly: true}})
		rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/"+fmt.Sprint(child.ID)+"/inherit-metadata?dryRun=1", nil)
		if rr.Code != http.StatusConflict {
			t.Errorf("status = %d, want 409, body = %s", rr.Code, rr.Body.String())
		}
	})
}

// TestInheritMetadataRefreshesNodeStateAfterWrite is the happy-path test:
// exiftool actually rewrites the child's file, and the endpoint must update
// media_nodes.size_bytes/mtime_unix/fast_hash to match the rewritten file --
// otherwise the next scan would see a changed fast_hash at an unchanged path
// and treat it as a version collision (finding A).
func TestInheritMetadataRefreshesNodeStateAfterWrite(t *testing.T) {
	t.Parallel()
	exiftoolPath := requireExiftoolAndFFmpeg(t)

	root := t.TempDir()
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	parentPath := filepath.Join(resolved, "parent.jpg")
	childPath := filepath.Join(resolved, "child.jpg")
	makeTaggedFixtureJPEG(t, exiftoolPath, parentPath, map[string]string{
		"EXIF:Make": "SONY", "EXIF:LensModel": "FE 24-70mm F2.8 GM", "EXIF:SerialNumber": "1234567",
	})
	makeTaggedFixtureJPEG(t, exiftoolPath, childPath, nil) // untagged: room to inherit into

	childHashBefore, childSizeBefore, _ := fastHashOf(t, childPath)

	path := filepath.Join(t.TempDir(), "inherit-refresh.db")
	database, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	var locID int64
	var parent, child sqlcgen.MediaNode
	err = database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name: "inherit-refresh", RootPath: resolved, Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		locID = loc.ID

		parentHash, parentSize, parentMtime := fastHashOf(t, parentPath)
		parent, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-refresh-parent", StorageLocationID: locID, FilePath: parentPath, FileName: "parent.jpg",
			FileExt: "jpg", SizeBytes: parentSize, MtimeUnix: parentMtime, FastHash: &parentHash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
			CameraModel: sql.NullString{String: "ILCE-7M4", Valid: true},
		})
		if err != nil {
			return err
		}
		for _, kv := range []struct{ k, v string }{
			{"EXIF:Make", "SONY"}, {"EXIF:LensModel", "FE 24-70mm F2.8 GM"}, {"EXIF:SerialNumber", "1234567"},
		} {
			if err := q.InsertNodeMetadata(context.Background(), sqlcgen.InsertNodeMetadataParams{
				NodeID: parent.ID, Source: "exiftool", Key: kv.k, Value: kv.v,
			}); err != nil {
				return err
			}
		}

		// Seeded as INDEXED_FULL with a full_hash, as if an earlier scan had
		// escalated this node (a prior fast_hash collision, say) -- the write
		// is about to change the file's bytes, so this stale full_hash must
		// not survive the refresh (see the RefreshMediaNodeAfterInPlaceWrite
		// query comment).
		staleFullHash := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		child, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-refresh-child", StorageLocationID: locID, FilePath: childPath, FileName: "child.jpg",
			FileExt: "jpg", SizeBytes: childSizeBefore, MtimeUnix: time.Now().Unix(), FastHash: &childHashBefore,
			FullHash: &staleFullHash, IndexingStatus: "INDEXED_FULL", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}

		// As if a thumbnail had already been generated for the pre-write
		// bytes and a prior generation attempt had failed once -- the write
		// below must reset both back to a fresh PENDING, not leave the old
		// cached thumbnail's state believing it still matches the file.
		if err := q.SetThumbState(context.Background(), sqlcgen.SetThumbStateParams{
			ID: child.ID, ThumbState: "READY", ThumbAttempts: 1,
		}); err != nil {
			return err
		}

		_, err = q.CreateMediaEdge(context.Background(), sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: parent.ID, TargetNodeID: child.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 1.0, Tier: 1, Resolver: "test", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	guard := storage.NewGuard([]storage.Location{{ID: locID, Name: "inherit-refresh", RootPath: resolved, Tier: "TIER2_EXPORTS", ReadOnly: false}})
	srv := New(Deps{
		Config: &config.Config{Agent: config.Agent{}},
		DB:     database, Prober: probe.New(), Guard: guard,
		Engine: graph.NewEngine(database, nil), Hub: sse.New(), Version: "test",

		agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})

	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/"+fmt.Sprint(child.ID)+"/inherit-metadata", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body = %s", rr.Code, rr.Body.String())
	}
	var body struct {
		Inherited map[string]string `json:"inherited"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if body.Inherited["EXIF:Make"] != "SONY" {
		t.Errorf("inherited EXIF:Make = %q, want SONY", body.Inherited["EXIF:Make"])
	}
	if body.Inherited["XMP-xmpMM:DerivedFromDocumentID"] != "uuid-refresh-parent" {
		t.Errorf("inherited XMP-xmpMM:DerivedFromDocumentID = %q, want uuid-refresh-parent", body.Inherited["XMP-xmpMM:DerivedFromDocumentID"])
	}

	wantHash, wantSize, wantMtime := fastHashOf(t, childPath)
	if wantHash == childHashBefore {
		t.Fatalf("test setup: exiftool write did not change the file's bytes, fast_hash comparison is meaningless")
	}

	after, err := database.Reader.GetMediaNodeByID(context.Background(), child.ID)
	if err != nil {
		t.Fatalf("get child after inherit: %v", err)
	}
	if after.LifecycleState != "ACTIVE" {
		t.Errorf("child lifecycle_state = %q, want ACTIVE (must not be a fresh row -- same node)", after.LifecycleState)
	}
	if after.ID != child.ID || after.NodeUuid != child.NodeUuid {
		t.Errorf("child id/uuid changed (id %d->%d, uuid %s->%s) -- inherit-metadata must update the existing row, not fabricate a successor",
			child.ID, after.ID, child.NodeUuid, after.NodeUuid)
	}
	if after.FastHash == nil || *after.FastHash != wantHash {
		got := "nil"
		if after.FastHash != nil {
			got = *after.FastHash
		}
		t.Errorf("child fast_hash = %s, want %s (DB must agree with the rewritten file)", got, wantHash)
	}
	if after.SizeBytes != wantSize {
		t.Errorf("child size_bytes = %d, want %d", after.SizeBytes, wantSize)
	}
	if after.MtimeUnix != wantMtime {
		t.Errorf("child mtime_unix = %d, want %d", after.MtimeUnix, wantMtime)
	}
	if after.FullHash != nil {
		t.Errorf("child full_hash = %q, want nil (stale full_hash from before the write must not survive it)", *after.FullHash)
	}
	if after.IndexingStatus != "INDEXED_SHALLOW" {
		t.Errorf("child indexing_status = %q, want INDEXED_SHALLOW (downgraded from INDEXED_FULL, whose full_hash is now stale)", after.IndexingStatus)
	}
	if after.ThumbState != "PENDING" {
		t.Errorf("child thumb_state = %q, want PENDING (a thumbnail cached from the pre-write bytes no longer represents the file)", after.ThumbState)
	}
	if after.ThumbAttempts != 0 {
		t.Errorf("child thumb_attempts = %d, want 0 (fresh retry budget after invalidation)", after.ThumbAttempts)
	}
}

// TestInheritMetadataPrefersValidParentOverHigherConfidenceTier3 covers
// finding B end to end: a Tier-3 (heuristic) edge with higher confidence
// than a valid Tier-1/2 ancestry edge must not shadow it -- the request
// should succeed using the valid parent, not 409 because Tier-3 "won".
func TestInheritMetadataPrefersValidParentOverHigherConfidenceTier3(t *testing.T) {
	t.Parallel()
	exiftoolPath := requireExiftoolAndFFmpeg(t)

	root := t.TempDir()
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	validParentPath := filepath.Join(resolved, "valid-parent.jpg")
	childPath := filepath.Join(resolved, "child.jpg")
	makeTaggedFixtureJPEG(t, exiftoolPath, validParentPath, map[string]string{"EXIF:Make": "SONY"})
	makeTaggedFixtureJPEG(t, exiftoolPath, childPath, nil)

	path := filepath.Join(t.TempDir(), "inherit-tier3-shadow.db")
	database, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	var locID int64
	var validParent, child sqlcgen.MediaNode
	err = database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name: "inherit-tier3-shadow", RootPath: resolved, Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		locID = loc.ID

		validHash, validSize, validMtime := fastHashOf(t, validParentPath)
		validParent, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-valid-parent", StorageLocationID: locID, FilePath: validParentPath, FileName: "valid-parent.jpg",
			FileExt: "jpg", SizeBytes: validSize, MtimeUnix: validMtime, FastHash: &validHash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		if err := q.InsertNodeMetadata(context.Background(), sqlcgen.InsertNodeMetadataParams{
			NodeID: validParent.ID, Source: "exiftool", Key: "EXIF:Make", Value: "SONY",
		}); err != nil {
			return err
		}

		// A Tier-3 competitor at a much higher confidence than the valid
		// parent below -- it must never be selected regardless.
		t3Parent, err := q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-t3-competitor", StorageLocationID: locID, FilePath: filepath.Join(resolved, "t3.jpg"),
			FileName: "t3.jpg", FileExt: "jpg", SizeBytes: 1, MtimeUnix: time.Now().Unix(),
			FastHash: &[]string{"cccccccccccccccc"}[0], IndexingStatus: "INDEXED_SHALLOW",
			GraphStatus: "LINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}

		childHash, childSize, _ := fastHashOf(t, childPath)
		child, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-tier3-shadow-child", StorageLocationID: locID, FilePath: childPath, FileName: "child.jpg",
			FileExt: "jpg", SizeBytes: childSize, MtimeUnix: time.Now().Unix(), FastHash: &childHash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}

		if _, err := q.CreateMediaEdge(context.Background(), sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: t3Parent.ID, TargetNodeID: child.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 0.99, Tier: 3, Resolver: "heuristic", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		}); err != nil {
			return err
		}
		_, err = q.CreateMediaEdge(context.Background(), sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: validParent.ID, TargetNodeID: child.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 0.70, Tier: 2, Resolver: "test", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	guard := storage.NewGuard([]storage.Location{{ID: locID, Name: "inherit-tier3-shadow", RootPath: resolved, Tier: "TIER2_EXPORTS", ReadOnly: false}})
	srv := New(Deps{
		Config: &config.Config{Agent: config.Agent{}},
		DB:     database, Prober: probe.New(), Guard: guard,
		Engine: graph.NewEngine(database, nil), Hub: sse.New(), Version: "test",

		agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})

	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/"+fmt.Sprint(child.ID)+"/inherit-metadata", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (the valid Tier-2 parent must win despite the higher-confidence Tier-3 edge), body = %s", rr.Code, rr.Body.String())
	}
	var body struct {
		Inherited map[string]string `json:"inherited"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if body.Inherited["XMP-xmpMM:DerivedFromDocumentID"] != "uuid-valid-parent" {
		t.Errorf("inherited XMP-xmpMM:DerivedFromDocumentID = %q, want uuid-valid-parent (not the Tier-3 competitor)", body.Inherited["XMP-xmpMM:DerivedFromDocumentID"])
	}
	if body.Inherited["EXIF:Make"] != "SONY" {
		t.Errorf("inherited EXIF:Make = %q, want SONY", body.Inherited["EXIF:Make"])
	}
}

// TestInheritMetadataWritesConsistentUTCTimestampFromCapturedAtUnixFallback
// is finding G's end-to-end regression test: a parent indexed before #54
// (captured_at_unix set, no node_metadata EXIF:DateTimeOriginal row) must
// still cause the child's file to receive a self-consistent
// DateTimeOriginal+OffsetTimeOriginal pair naming the exact same instant --
// not a wall-clock value silently shifted by the original capture's offset.
func TestInheritMetadataWritesConsistentUTCTimestampFromCapturedAtUnixFallback(t *testing.T) {
	t.Parallel()
	exiftoolPath := requireExiftoolAndFFmpeg(t)

	root := t.TempDir()
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	parentPath := filepath.Join(resolved, "parent.jpg")
	childPath := filepath.Join(resolved, "child.jpg")
	makeTaggedFixtureJPEG(t, exiftoolPath, parentPath, nil) // untagged: DateTimeOriginal comes from captured_at_unix, not the file
	makeTaggedFixtureJPEG(t, exiftoolPath, childPath, nil)

	captured := time.Date(2024, 1, 1, 10, 34, 56, 0, time.UTC).Unix()

	path := filepath.Join(t.TempDir(), "inherit-utc-fallback.db")
	database, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	var locID int64
	var parent, child sqlcgen.MediaNode
	err = database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name: "inherit-utc-fallback", RootPath: resolved, Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		locID = loc.ID

		parentHash, parentSize, parentMtime := fastHashOf(t, parentPath)
		parent, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-utc-fallback-parent", StorageLocationID: locID, FilePath: parentPath, FileName: "parent.jpg",
			FileExt: "jpg", SizeBytes: parentSize, MtimeUnix: parentMtime, FastHash: &parentHash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
			CapturedAtUnix: sql.NullInt64{Int64: captured, Valid: true},
		})
		if err != nil {
			return err
		}
		// No node_metadata row for EXIF:DateTimeOriginal -- pre-#54 catalog.

		childHash, childSize, _ := fastHashOf(t, childPath)
		child, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-utc-fallback-child", StorageLocationID: locID, FilePath: childPath, FileName: "child.jpg",
			FileExt: "jpg", SizeBytes: childSize, MtimeUnix: time.Now().Unix(), FastHash: &childHash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}

		_, err = q.CreateMediaEdge(context.Background(), sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: parent.ID, TargetNodeID: child.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 1.0, Tier: 1, Resolver: "test", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	guard := storage.NewGuard([]storage.Location{{ID: locID, Name: "inherit-utc-fallback", RootPath: resolved, Tier: "TIER2_EXPORTS", ReadOnly: false}})
	srv := New(Deps{
		Config: &config.Config{Agent: config.Agent{}},
		DB:     database, Prober: probe.New(), Guard: guard,
		Engine: graph.NewEngine(database, nil), Hub: sse.New(), Version: "test",

		agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})

	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/"+fmt.Sprint(child.ID)+"/inherit-metadata", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body = %s", rr.Code, rr.Body.String())
	}
	var body struct {
		Inherited map[string]string `json:"inherited"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if body.Inherited["EXIF:DateTimeOriginal"] != "2024:01:01 10:34:56" {
		t.Errorf("inherited EXIF:DateTimeOriginal = %q, want 2024:01:01 10:34:56", body.Inherited["EXIF:DateTimeOriginal"])
	}
	if body.Inherited["EXIF:OffsetTimeOriginal"] != "+00:00" {
		t.Errorf("inherited EXIF:OffsetTimeOriginal = %q, want +00:00", body.Inherited["EXIF:OffsetTimeOriginal"])
	}

	// Read back what actually landed in the file, not just the response
	// body -- this is what proves the tags reached WriteTags and were
	// accepted by exiftool as a valid, self-consistent pair.
	out, err := exec.Command(exiftoolPath, "-j", "-EXIF:DateTimeOriginal", "-EXIF:OffsetTimeOriginal", childPath).CombinedOutput()
	if err != nil {
		t.Fatalf("read back child tags: %v\n%s", err, out)
	}
	var reread []struct {
		DateTimeOriginal   string `json:"DateTimeOriginal"`
		OffsetTimeOriginal string `json:"OffsetTimeOriginal"`
	}
	if err := json.Unmarshal(out, &reread); err != nil || len(reread) != 1 {
		t.Fatalf("unmarshal exiftool -j output: %v\n%s", err, out)
	}
	if reread[0].DateTimeOriginal != "2024:01:01 10:34:56" {
		t.Errorf("child file's DateTimeOriginal = %q, want 2024:01:01 10:34:56", reread[0].DateTimeOriginal)
	}
	if reread[0].OffsetTimeOriginal != "+00:00" {
		t.Errorf("child file's OffsetTimeOriginal = %q, want +00:00 (a bare wall clock with no offset would be misread as local time by any later reader, silently shifting the instant)", reread[0].OffsetTimeOriginal)
	}
}

// TestInheritMetadataDryRunRefusesWhatTheWriteWould: the preview must not
// promise a write the confirm click would be denied -- neither without
// exiftool nor for a MISSING or TRASHED child whose file is not at its
// recorded path.
func TestInheritMetadataDryRunRefusesWhatTheWriteWould(t *testing.T) {
	seedParentMake := func(t *testing.T, database *db.DB, parentID int64) {
		t.Helper()
		if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			return q.InsertNodeMetadata(context.Background(), sqlcgen.InsertNodeMetadataParams{
				NodeID: parentID, Source: "exiftool", Key: "EXIF:Make", Value: "SONY",
			})
		}); err != nil {
			t.Fatalf("seed parent metadata: %v", err)
		}
	}

	t.Run("no exiftool", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		srv, database, parent, child := inheritTestServer(t, t.TempDir())
		seedParentMake(t, database, parent.ID)
		for _, q := range []string{"?dryRun=1", ""} {
			rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/"+fmt.Sprint(child.ID)+"/inherit-metadata"+q, nil)
			if rr.Code != http.StatusServiceUnavailable {
				t.Errorf("%q: status = %d, want 503, body = %s", q, rr.Code, rr.Body.String())
			}
		}
	})

	t.Run("MISSING child", func(t *testing.T) {
		fakeExiftoolOnPath(t)
		srv, database, parent, child := inheritTestServer(t, t.TempDir())
		seedParentMake(t, database, parent.ID)
		if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			return q.MarkNodeMissing(context.Background(), child.ID)
		}); err != nil {
			t.Fatalf("mark child MISSING: %v", err)
		}
		for _, q := range []string{"?dryRun=1", ""} {
			rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/"+fmt.Sprint(child.ID)+"/inherit-metadata"+q, nil)
			if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "MISSING") {
				t.Errorf("%q: status = %d, want 409 naming MISSING, body = %s", q, rr.Code, rr.Body.String())
			}
		}
	})

	t.Run("ACTIVE child whose file is gone", func(t *testing.T) {
		fakeExiftoolOnPath(t)
		srv, database, parent, child := inheritTestServer(t, t.TempDir())
		seedParentMake(t, database, parent.ID)
		if err := os.Remove(child.FilePath); err != nil {
			t.Fatalf("remove child file: %v", err)
		}
		for _, q := range []string{"?dryRun=1", ""} {
			rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/"+fmt.Sprint(child.ID)+"/inherit-metadata"+q, nil)
			if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "not on disk") {
				t.Errorf("%q: status = %d, want 409 naming the missing file, body = %s", q, rr.Code, rr.Body.String())
			}
		}
	})

	t.Run("ACTIVE child whose path is a dangling symlink", func(t *testing.T) {
		fakeExiftoolOnPath(t)
		srv, database, parent, child := inheritTestServer(t, t.TempDir())
		seedParentMake(t, database, parent.ID)
		if err := os.Remove(child.FilePath); err != nil {
			t.Fatalf("remove child file: %v", err)
		}
		if err := os.Symlink(filepath.Join(filepath.Dir(child.FilePath), "gone.jpg"), child.FilePath); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		for _, q := range []string{"?dryRun=1", ""} {
			rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/"+fmt.Sprint(child.ID)+"/inherit-metadata"+q, nil)
			if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "not on disk") {
				t.Errorf("%q: status = %d, want 409 naming the missing file, body = %s", q, rr.Code, rr.Body.String())
			}
		}
	})

	t.Run("ACTIVE child whose file cannot be opened", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root bypasses file modes")
		}
		fakeExiftoolOnPath(t)
		srv, database, parent, child := inheritTestServer(t, t.TempDir())
		seedParentMake(t, database, parent.ID)
		if err := os.Chmod(child.FilePath, 0); err != nil {
			t.Fatalf("chmod child file: %v", err)
		}
		t.Cleanup(func() { _ = os.Chmod(child.FilePath, 0o600) })
		for _, q := range []string{"?dryRun=1", ""} {
			rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/"+fmt.Sprint(child.ID)+"/inherit-metadata"+q, nil)
			if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "cannot be opened") {
				t.Errorf("%q: status = %d, want 409 naming the unopenable file, body = %s", q, rr.Code, rr.Body.String())
			}
		}
	})

	t.Run("TRASHED child", func(t *testing.T) {
		fakeExiftoolOnPath(t)
		srv, database, parent, child := inheritTestServer(t, t.TempDir())
		seedParentMake(t, database, parent.ID)
		if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			return q.MarkNodeTrashed(context.Background(), child.ID)
		}); err != nil {
			t.Fatalf("mark child TRASHED: %v", err)
		}
		for _, q := range []string{"?dryRun=1", ""} {
			rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/"+fmt.Sprint(child.ID)+"/inherit-metadata"+q, nil)
			if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "TRASHED") {
				t.Errorf("%q: status = %d, want 409 naming TRASHED, body = %s", q, rr.Code, rr.Body.String())
			}
		}
	})
}
