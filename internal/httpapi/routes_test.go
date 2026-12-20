package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sys/unix"

	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/hashing"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/sse"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/sync"
	"github.com/s3ntin3l8/branchdam/internal/workers"
)

const routeTestAgentKey = "01234567890123456789012345678901" // 32 chars

// fullTestServer builds a Server with a live worker pool and a real,
// running goroutine set -- unlike testServer(t) in server_test.go, which
// deliberately skips Pool.Run since the four basic tests never submit
// work. Route tests that trigger a scan need the pool actually consuming
// jobs.
func fullTestServer(t *testing.T) (*Server, *db.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "routes.db")
	database, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	pool := workers.New[string](2, 16)
	pool.Run(ctx)

	srv := New(Deps{
		Config: &config.Config{Agent: config.Agent{}},
		DB:     database, Prober: probe.New(), Pool: pool,
		Engine: graph.NewEngine(database, nil), Hub: sse.New(),
		Version: "test",

		agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})
	return srv, database
}

// doJSON simulates the happy-path browser request: a real deployment always
// sits behind Traefik's ForwardAuth, which asserts X-Authentik-Username
// (see docs/forward-auth.md), so every request that reaches this server has
// one. #164: since RequireAdmin now fails closed on a mutating route when
// that header is absent (Principal.Authenticated), a doJSON call carrying
// no headers at all would no longer represent normal browser traffic.
// Tests that specifically exercise absent-header or non-admin behavior
// (TestMutatingRoutesAuthorization, TestOpenAPIEndpointExposure,
// TestSyncRetryRequiresAdmin) build their requests directly instead of
// through doJSON, so they are unaffected by this default.
func doJSON(t *testing.T, h http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request body: %v", err)
		}
		reader = bytes.NewReader(b)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Authentik-Username", "doJSON-test-user")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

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
			return q.RebaseMissingNodePath(context.Background(), sqlcgen.RebaseMissingNodePathParams{
				ID: child.ID, FilePath: filepath.Join(resolved, "child.jpg"), FileName: "child.jpg",
				StorageLocationID: roLocID, MtimeUnix: time.Now().Unix(),
			})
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
		// resolved edge is the Tier-3 one seeded below -- pickWinningParent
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
	if body.Inherited["XMP-xmpMM:DerivedFrom"] != "uuid-parent" {
		t.Errorf("planned XMP-xmpMM:DerivedFrom = %q, want uuid-parent", body.Inherited["XMP-xmpMM:DerivedFrom"])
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
	if body.Inherited["XMP-xmpMM:DerivedFrom"] != "uuid-refresh-parent" {
		t.Errorf("inherited XMP-xmpMM:DerivedFrom = %q, want uuid-refresh-parent", body.Inherited["XMP-xmpMM:DerivedFrom"])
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
	if body.Inherited["XMP-xmpMM:DerivedFrom"] != "uuid-valid-parent" {
		t.Errorf("inherited XMP-xmpMM:DerivedFrom = %q, want uuid-valid-parent (not the Tier-3 competitor)", body.Inherited["XMP-xmpMM:DerivedFrom"])
	}
	if body.Inherited["EXIF:Make"] != "SONY" {
		t.Errorf("inherited EXIF:Make = %q, want SONY", body.Inherited["EXIF:Make"])
	}
}

// TestLoadTagSetReadsNodeMetadataRows covers finding F's "loadTagSet remains
// untested" gap for its primary path: every tag loadTagSet reads out of
// node_metadata (not just the captured_at_unix fallback below), including
// the GPS float-parse branches, and that a non-exiftool-sourced row for the
// same key is ignored rather than silently overriding the exiftool value.
func TestLoadTagSetReadsNodeMetadataRows(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "loadtagset-metadata.db")
	database, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	ctx := context.Background()
	var node sqlcgen.MediaNode
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "loadtagset-metadata", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		hash := "eeeeeeeeeeeeeeee"
		node, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-loadtagset-metadata", StorageLocationID: loc.ID, FilePath: "/metadata/shot.jpg",
			FileName: "shot.jpg", FileExt: "jpg", SizeBytes: 1, MtimeUnix: time.Now().Unix(), FastHash: &hash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
			CameraModel: sql.NullString{String: "ILCE-7M4", Valid: true},
		})
		if err != nil {
			return err
		}
		for _, kv := range []struct{ source, key, value string }{
			{"exiftool", "EXIF:Make", "SONY"},
			{"exiftool", "EXIF:LensModel", "FE 24-70mm F2.8 GM"},
			{"exiftool", "EXIF:SerialNumber", "1234567"},
			{"exiftool", "EXIF:DateTimeOriginal", "2024:01:01 12:34:56"},
			{"exiftool", "EXIF:OffsetTimeOriginal", "+02:00"},
			{"exiftool", "Composite:GPSLatitude", "48.858222"},
			{"exiftool", "Composite:GPSLongitude", "2.2945"},
			// A non-exiftool row for a key exiftool also supplies must be
			// ignored, not override the exiftool value.
			{"internal", "EXIF:Make", "WRONG-SOURCE"},
		} {
			if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
				NodeID: node.ID, Source: kv.source, Key: kv.key, Value: kv.value,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	ts, err := loadTagSet(context.Background(), database.Reader, node)
	if err != nil {
		t.Fatalf("loadTagSet: %v", err)
	}
	if ts.Make != "SONY" {
		t.Errorf("Make = %q, want SONY (the exiftool-sourced row, not the heuristic one)", ts.Make)
	}
	if ts.LensModel != "FE 24-70mm F2.8 GM" {
		t.Errorf("LensModel = %q, want FE 24-70mm F2.8 GM", ts.LensModel)
	}
	if ts.SerialNumber != "1234567" {
		t.Errorf("SerialNumber = %q, want 1234567", ts.SerialNumber)
	}
	if ts.DateTimeOriginal != "2024:01:01 12:34:56" {
		t.Errorf("DateTimeOriginal = %q, want 2024:01:01 12:34:56 (node_metadata value, not the captured_at_unix fallback)", ts.DateTimeOriginal)
	}
	if ts.OffsetTimeOriginal != "+02:00" {
		t.Errorf("OffsetTimeOriginal = %q, want +02:00", ts.OffsetTimeOriginal)
	}
	if ts.GPSLatitude == nil || *ts.GPSLatitude != 48.858222 {
		t.Errorf("GPSLatitude = %v, want 48.858222", ts.GPSLatitude)
	}
	if ts.GPSLongitude == nil || *ts.GPSLongitude != 2.2945 {
		t.Errorf("GPSLongitude = %v, want 2.2945", ts.GPSLongitude)
	}
	if ts.Model != "ILCE-7M4" {
		t.Errorf("Model = %q, want ILCE-7M4 (from the promoted camera_model column, not node_metadata)", ts.Model)
	}
	if ts.Identifier != node.NodeUuid {
		t.Errorf("Identifier = %q, want %q (always the node's own uuid)", ts.Identifier, node.NodeUuid)
	}
}

// TestLoadTagSetCapturedAtUnixFallbackEmitsExplicitUTCOffset covers finding
// G directly against loadTagSet: a node with no node_metadata rows for
// EXIF:DateTimeOriginal (a catalog indexed before #54 allowlisted the tag)
// must fall back to the promoted captured_at_unix column, and that fallback
// must pair the UTC-formatted wall clock with an explicit +00:00 offset --
// not a bare, offset-less string that exiftool would misread as local time.
func TestLoadTagSetCapturedAtUnixFallbackEmitsExplicitUTCOffset(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "loadtagset-fallback.db")
	database, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	// The instant this stands in for is 2024-01-01 12:34:56 +02:00 -- i.e.
	// 2024-01-01 10:34:56 UTC. captured_at_unix only ever stores the
	// absolute instant (see probe.capturedAt), never the original offset.
	captured := time.Date(2024, 1, 1, 10, 34, 56, 0, time.UTC).Unix()

	ctx := context.Background()
	var node sqlcgen.MediaNode
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "loadtagset-fallback", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		hash := "dddddddddddddddd"
		node, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-loadtagset-fallback", StorageLocationID: loc.ID, FilePath: "/fallback/shot.jpg",
			FileName: "shot.jpg", FileExt: "jpg", SizeBytes: 1, MtimeUnix: time.Now().Unix(), FastHash: &hash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
			CapturedAtUnix: sql.NullInt64{Int64: captured, Valid: true},
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	// Deliberately no node_metadata rows for this node -- exercises the
	// captured_at_unix fallback path, not the node_metadata lookup above it.

	ts, err := loadTagSet(context.Background(), database.Reader, node)
	if err != nil {
		t.Fatalf("loadTagSet: %v", err)
	}
	if ts.DateTimeOriginal != "2024:01:01 10:34:56" {
		t.Errorf("DateTimeOriginal = %q, want 2024:01:01 10:34:56 (captured_at_unix formatted as UTC wall clock)", ts.DateTimeOriginal)
	}
	if ts.OffsetTimeOriginal != "+00:00" {
		t.Errorf("OffsetTimeOriginal = %q, want +00:00 -- without an explicit offset, exiftool reads the bare wall clock as local time, silently shifting the instant when this value gets written into a child's file (finding G)", ts.OffsetTimeOriginal)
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

func TestMeReflectsBrowserPrincipal(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	req.Header.Set("X-Authentik-Username", "alice")
	req.Header.Set("X-Authentik-Groups", "dam-admins")
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var got struct {
		Kind          string   `json:"kind"`
		Name          string   `json:"name"`
		Groups        []string `json:"groups"`
		Authenticated bool     `json:"authenticated"`
		IsAdmin       bool     `json:"isAdmin"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Kind != string(auth.KindUser) || got.Name != "alice" {
		t.Errorf("got %+v, want user alice", got)
	}
	// fullTestServer leaves Authz.Groups empty, which IsAdmin treats as
	// permit-all -- so any authenticated user must come back as admin.
	if !got.Authenticated {
		t.Errorf("authenticated = false, want true (X-Authentik-Username was set)")
	}
	if !got.IsAdmin {
		t.Errorf("isAdmin = false, want true (Authz.Groups empty => permit-all)")
	}
}

// meTestServer builds a minimal Server for /me tests with a specific
// admin-group policy. /me never touches the worker pool, so we skip
// fullTestServer's pool setup -- it would only add a goroutine per test
// for no behavioral payoff.
func meTestServer(t *testing.T, adminGroups []string) *Server {
	t.Helper()
	database, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "me.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return New(Deps{
		Config: &config.Config{Authz: config.Authz{Groups: adminGroups}},
		DB:     database, Hub: sse.New(), Version: "test",

		agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})
}

func TestMeReportsIsAdminFalseWhenUserGroupExcluded(t *testing.T) {
	t.Parallel()
	srv := meTestServer(t, []string{"dam-admins"})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	req.Header.Set("X-Authentik-Username", "alice")
	req.Header.Set("X-Authentik-Groups", "dam-users")
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var got struct {
		Authenticated bool `json:"authenticated"`
		IsAdmin       bool `json:"isAdmin"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !got.Authenticated {
		t.Error("authenticated = false, want true")
	}
	if got.IsAdmin {
		t.Error("isAdmin = true, want false (alice is in dam-users, not dam-admins)")
	}
}

func TestMeReportsIsAdminTrueWhenUserInAdminGroup(t *testing.T) {
	t.Parallel()
	srv := meTestServer(t, []string{"dam-admins"})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	req.Header.Set("X-Authentik-Username", "bob")
	req.Header.Set("X-Authentik-Groups", "dam-admins|dam-users")
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var got struct {
		Authenticated bool `json:"authenticated"`
		IsAdmin       bool `json:"isAdmin"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !got.Authenticated || !got.IsAdmin {
		t.Errorf("got authenticated=%v isAdmin=%v, want both true", got.Authenticated, got.IsAdmin)
	}
}

func TestMeReportsAuthenticatedFalseWhenNoHeaders(t *testing.T) {
	t.Parallel()
	srv := meTestServer(t, []string{"dam-admins"})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	// Decode into a map first so missing keys surface as zero values that
	// we'd otherwise mistake for a correct "false" answer. Both fields
	// must be present and explicitly false.
	var raw map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &raw); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if _, ok := raw["authenticated"]; !ok {
		t.Errorf("response missing %q key: %s", "authenticated", rr.Body.String())
	}
	if _, ok := raw["isAdmin"]; !ok {
		t.Errorf("response missing %q key: %s", "isAdmin", rr.Body.String())
	}
	var got struct {
		Kind          string `json:"kind"`
		Authenticated bool   `json:"authenticated"`
		IsAdmin       bool   `json:"isAdmin"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Authenticated {
		t.Error("authenticated = true, want false (no X-Authentik-* headers)")
	}
	if got.IsAdmin {
		t.Error("isAdmin = true, want false (unauthenticated principal is never admin)")
	}
	if got.Kind != string(auth.KindUser) {
		t.Errorf("kind = %q, want user (BrowserChain always attaches a user principal)", got.Kind)
	}
}

func TestMeReflectsMachinePrincipalOnAgentPath(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/hello", nil)
	req.Header.Set("X-API-Key", routeTestAgentKey)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
}

func TestAgentRoutesRejectMissingKey(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/hello", nil)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rr.Code)
	}
}

func TestConfigReturnsVersion(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/config", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var got struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Version != "test" {
		t.Errorf("version = %q, want test", got.Version)
	}
}

// TestConfigExposesSPABuildID asserts that the SPA build id written
// into web/dist/BUILD_ID by vite's branchdamBuildStamp plugin is
// surfaced through /api/v1/config. fullTestServer doesn't pass an SPA
// to Deps, so the value must be the empty string (no bundle to read).
// The with-SPA case is exercised by TestSPABuildIDReadFromEmbeddedFS
// in spa_test.go.
func TestConfigExposesSPABuildID(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/config", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var got struct {
		SPABuildID string `json:"spaBuildId"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.SPABuildID != "" {
		t.Errorf("spaBuildId = %q, want empty (no SPA supplied to fullTestServer)", got.SPABuildID)
	}
}

func TestGetAssetNotFound(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets/999999", nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404, body = %s", rr.Code, rr.Body.String())
	}
}

func TestGetAssetCaptureTimeMetadata(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()
	locID := seedTestStorageLocation(t, srv, "archive", "/archive", "TIER3_MASTER_ARCHIVE", false)
	captured := time.Unix(1000, 0)
	for i, withProvenance := range []bool{false, true} {
		result := pipeline.Result{
			FileName: fmt.Sprintf("capture-%t.jpg", withProvenance),
			FileExt:  "jpg", Size: 100, ModTime: captured, CapturedAt: &captured,
		}
		result.Path = filepath.Join("/archive", result.FileName)
		result.FastHash = fmt.Sprintf("%016x", i)
		if withProvenance {
			result.CapturedAtSource = probe.CaptureSourceExifLocal
			result.CaptureTZ = "Europe/Berlin"
			result.CaptureTZSource = pipeline.CaptureTZGPS
		}
		if _, err := pipeline.Commit(ctx, database, locID, []pipeline.Result{result}, 0); err != nil {
			t.Fatal(err)
		}
		node, err := database.Reader.GetLiveNodeByPath(ctx, result.Path)
		if err != nil {
			t.Fatal(err)
		}
		rr := doJSON(t, srv.Handler(), http.MethodGet, fmt.Sprintf("/api/v1/assets/%d", node.ID), nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("get asset: %d %s", rr.Code, rr.Body)
		}
		var body map[string]json.RawMessage
		if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		for key, want := range map[string]string{
			"captureTimeSource": "exif_local",
			"captureTz":         "Europe/Berlin",
			"captureTzSource":   "gps",
		} {
			raw, ok := body[key]
			if !withProvenance {
				if ok {
					t.Errorf("asset without provenance returned %s = %s", key, raw)
				}
				continue
			}
			var got string
			if err := json.Unmarshal(raw, &got); err != nil || got != want {
				t.Errorf("%s = %s, want %q", key, raw, want)
			}
		}
	}

	// The list reports the source only on the row that has one. Raw maps, so
	// an omitted key differs from an empty value.
	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("list assets: %d %s", rr.Code, rr.Body)
	}
	var list struct {
		Assets []map[string]json.RawMessage `json:"assets"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	sources := map[string]string{}
	for _, a := range list.Assets {
		if _, ok := a["indexedAtUnix"]; !ok {
			t.Errorf("list row %s has no indexedAtUnix", a["fileName"])
		}
		sources[string(a["fileName"])] = string(a["captureTimeSource"])
	}
	want := map[string]string{`"capture-false.jpg"`: "", `"capture-true.jpg"`: `"exif_local"`}
	if !maps.Equal(sources, want) {
		t.Errorf("list captureTimeSource = %v, want %v", sources, want)
	}
}

func TestGetAssetDuplicateCopies(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()
	locID := seedTestStorageLocation(t, srv, "Backup", "/backup", "TIER2_EXPORTS", false)
	modTime := time.Unix(1000, 0)
	holderPath, copyPath := "/backup/original.jpg", "/backup/copy.jpg"
	if _, err := pipeline.Commit(ctx, database, locID, []pipeline.Result{
		{Path: holderPath, FileName: "original.jpg", FileExt: "jpg", Size: 100, ModTime: modTime, FastHash: strings.Repeat("a", 16), FullHash: strings.Repeat("b", 64)},
		{Path: copyPath, FileName: "copy.jpg", FileExt: "jpg", Size: 100, ModTime: modTime, FastHash: strings.Repeat("a", 16), FullHash: strings.Repeat("b", 64)},
	}, 0); err != nil {
		t.Fatal(err)
	}
	holder, err := database.Reader.GetLiveNodeByPath(ctx, holderPath)
	if err != nil {
		t.Fatal(err)
	}

	getCopies := func() []duplicateCopyDTO {
		t.Helper()
		response := doJSON(t, srv.Handler(), http.MethodGet, fmt.Sprintf("/api/v1/assets/%d", holder.ID), nil)
		if response.Code != http.StatusOK {
			t.Fatalf("get asset: %d %s", response.Code, response.Body)
		}
		var body struct {
			ID              int64              `json:"id"`
			DuplicateCopies []duplicateCopyDTO `json:"duplicateCopies"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body.ID != holder.ID || body.DuplicateCopies == nil {
			t.Fatalf("unexpected asset body: %s", response.Body)
		}
		return body.DuplicateCopies
	}
	if copies := getCopies(); len(copies) != 1 || copies[0].StorageLocation != "Backup" ||
		copies[0].Path != copyPath || copies[0].LastSeen <= 0 {
		t.Fatalf("unexpected duplicateCopies: %+v", copies)
	}

	if _, err := database.ExecInTx(ctx, "UPDATE duplicate_copies SET missing = 1 WHERE holder_node_id = ?", holder.ID); err != nil {
		t.Fatal(err)
	}
	if copies := getCopies(); len(copies) != 0 {
		t.Fatalf("asset detail returned missing copies: %+v", copies)
	}
}

func TestDeleteAsset(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()
	var node sqlcgen.MediaNode
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "delete-test-loc", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		hash := "aaaaaaaaaaaaaaaa"
		node, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-to-delete", StorageLocationID: loc.ID, FilePath: "/media/to_delete.jpg",
			FileName: "to_delete.jpg", FileExt: ".jpg", SizeBytes: 100, MtimeUnix: 1000, FastHash: &hash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	// Verify initially ACTIVE
	rr := doJSON(t, srv.Handler(), http.MethodGet, fmt.Sprintf("/api/v1/assets/%d", node.ID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var before struct {
		LifecycleState string `json:"lifecycleState"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &before); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if before.LifecycleState != "ACTIVE" {
		t.Fatalf("expected ACTIVE, got %s", before.LifecycleState)
	}

	// Delete asset (soft-delete to ARCHIVED)
	rrDel := doJSON(t, srv.Handler(), http.MethodDelete, fmt.Sprintf("/api/v1/assets/%d", node.ID), nil)
	if rrDel.Code != http.StatusOK {
		t.Fatalf("DELETE status = %d, body = %s", rrDel.Code, rrDel.Body.String())
	}

	// Verify state is now ARCHIVED
	rrAfter := doJSON(t, srv.Handler(), http.MethodGet, fmt.Sprintf("/api/v1/assets/%d", node.ID), nil)
	if rrAfter.Code != http.StatusOK {
		t.Fatalf("GET after status = %d, body = %s", rrAfter.Code, rrAfter.Body.String())
	}
	var after struct {
		LifecycleState string `json:"lifecycleState"`
	}
	if err := json.Unmarshal(rrAfter.Body.Bytes(), &after); err != nil {
		t.Fatalf("unmarshal after: %v", err)
	}
	if after.LifecycleState != "TRASHED" {
		t.Fatalf("expected TRASHED after soft-delete, got %s", after.LifecycleState)
	}

	// Soft-deleting an already ARCHIVED asset is an idempotent 200
	rrDelAgain := doJSON(t, srv.Handler(), http.MethodDelete, fmt.Sprintf("/api/v1/assets/%d", node.ID), nil)
	if rrDelAgain.Code != http.StatusOK {
		t.Fatalf("DELETE idempotent status = %d, body = %s", rrDelAgain.Code, rrDelAgain.Body.String())
	}

	// Deleting non-existent asset is 404
	rr404 := doJSON(t, srv.Handler(), http.MethodDelete, "/api/v1/assets/999999", nil)
	if rr404.Code != http.StatusNotFound {
		t.Fatalf("DELETE 999999 status = %d, want 404", rr404.Code)
	}
}

func TestRestoreAsset(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()
	var node sqlcgen.MediaNode
	var loc sqlcgen.StorageLocation
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		loc, err = q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "restore-test-loc", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		hash := "aaaaaaaaaaaaaaaa"
		node, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-to-restore", StorageLocationID: loc.ID, FilePath: "/media/to_restore.jpg",
			FileName: "to_restore.jpg", FileExt: ".jpg", SizeBytes: 100, MtimeUnix: 1000, FastHash: &hash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ARCHIVED",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	// 1. Restore asset -> 200
	rr := doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/assets/%d/restore", node.ID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("POST restore status = %d, body = %s", rr.Code, rr.Body.String())
	}

	// 2. Verify state is now ACTIVE
	rrGet := doJSON(t, srv.Handler(), http.MethodGet, fmt.Sprintf("/api/v1/assets/%d", node.ID), nil)
	if rrGet.Code != http.StatusOK {
		t.Fatalf("GET status = %d", rrGet.Code)
	}
	var after struct {
		LifecycleState string `json:"lifecycleState"`
	}
	if err := json.Unmarshal(rrGet.Body.Bytes(), &after); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if after.LifecycleState != "ACTIVE" {
		t.Fatalf("expected ACTIVE after restore, got %s", after.LifecycleState)
	}

	// 3. Restoring an already ACTIVE asset is an idempotent 200
	rrAgain := doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/assets/%d/restore", node.ID), nil)
	if rrAgain.Code != http.StatusOK {
		t.Fatalf("POST restore idempotent status = %d", rrAgain.Code)
	}

	// 4. Restoring non-existent asset is 404
	rr404 := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/999999/restore", nil)
	if rr404.Code != http.StatusNotFound {
		t.Fatalf("POST 999999 restore status = %d, want 404", rr404.Code)
	}

	// 5. Conflict: if another live asset occupies the same path, restore returns 409
	var archivedNode sqlcgen.MediaNode
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		hash2 := "bbbbbbbbbbbbbbbb"
		var err error
		archivedNode, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-archived-dup", StorageLocationID: loc.ID, FilePath: "/media/to_restore.jpg",
			FileName: "to_restore.jpg", FileExt: ".jpg", SizeBytes: 100, MtimeUnix: 1000, FastHash: &hash2,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ARCHIVED",
		})
		return err
	})
	if err != nil {
		t.Fatalf("insert archivedNode: %v", err)
	}
	rr409 := doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/assets/%d/restore", archivedNode.ID), nil)
	if rr409.Code != http.StatusConflict {
		t.Fatalf("POST restore conflict status = %d, want 409, body = %s", rr409.Code, rr409.Body.String())
	}

	// 6. Conflict: if an archived asset has been superseded by a newer version, restore returns 409
	var supersededNode sqlcgen.MediaNode
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		hash3 := "cccccccccccccccc"
		var err error
		supersededNode, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-superseded", StorageLocationID: loc.ID, FilePath: "/media/different_path.jpg",
			FileName: "different_path.jpg", FileExt: ".jpg", SizeBytes: 100, MtimeUnix: 1000, FastHash: &hash3,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ARCHIVED",
		})
		if err != nil {
			return err
		}
		return q.SetSupersededBy(ctx, sqlcgen.SetSupersededByParams{
			ID:           supersededNode.ID,
			SupersededBy: sql.NullInt64{Int64: node.ID, Valid: true},
		})
	})
	if err != nil {
		t.Fatalf("insert supersededNode: %v", err)
	}
	rrSuperseded := doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/assets/%d/restore", supersededNode.ID), nil)
	if rrSuperseded.Code != http.StatusConflict {
		t.Fatalf("POST restore superseded asset status = %d, want 409, body = %s", rrSuperseded.Code, rrSuperseded.Body.String())
	}

	// 7. Conflict: attempting to restore an asset with MISSING state returns 409
	var missingNode sqlcgen.MediaNode
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		hash4 := "dddddddddddddddd"
		var err error
		missingNode, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-missing", StorageLocationID: loc.ID, FilePath: "/media/missing_node.jpg",
			FileName: "missing_node.jpg", FileExt: ".jpg", SizeBytes: 100, MtimeUnix: 1000, FastHash: &hash4,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "MISSING",
		})
		return err
	})
	if err != nil {
		t.Fatalf("insert missingNode: %v", err)
	}
	rrMissing := doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/assets/%d/restore", missingNode.ID), nil)
	if rrMissing.Code != http.StatusConflict {
		t.Fatalf("POST restore missing asset status = %d, want 409, body = %s", rrMissing.Code, rrMissing.Body.String())
	}
}

func TestGetAssetMetadata(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()
	var node sqlcgen.MediaNode
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "meta-test-loc", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		hash := "bbbbbbbbbbbbbbbb"
		node, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-meta-test", StorageLocationID: loc.ID, FilePath: "/media/meta_test.jpg",
			FileName: "meta_test.jpg", FileExt: ".jpg", SizeBytes: 100, MtimeUnix: 1000, FastHash: &hash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: node.ID,
			Source: "exiftool",
			Key:    "Make",
			Value:  "Sony",
		}); err != nil {
			return err
		}
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: node.ID,
			Source: "exiftool",
			Key:    "Model",
			Value:  "ILCE-7RM5",
		})
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	rr := doJSON(t, srv.Handler(), http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/metadata", node.ID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET metadata status = %d, body = %s", rr.Code, rr.Body.String())
	}

	var got struct {
		Metadata []struct {
			NodeID int64  `json:"nodeId"`
			Source string `json:"source"`
			Key    string `json:"key"`
			Value  string `json:"value"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(got.Metadata) != 2 {
		t.Fatalf("got %d metadata items, want 2", len(got.Metadata))
	}
	if got.Metadata[0].Key != "Make" || got.Metadata[0].Value != "Sony" {
		t.Errorf("metadata[0] = %+v, want Make=Sony", got.Metadata[0])
	}
	if got.Metadata[1].Key != "Model" || got.Metadata[1].Value != "ILCE-7RM5" {
		t.Errorf("metadata[1] = %+v, want Model=ILCE-7RM5", got.Metadata[1])
	}

	// 404 for non-existent node
	rr404 := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets/999999/metadata", nil)
	if rr404.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rr404.Code)
	}
}

// TestGetAssetMetadataVideoProductionFields backs #741: the production
// fields a scan commits are served by the asset detail's metadata route.
func TestGetAssetMetadataVideoProductionFields(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()
	locID := seedTestStorageLocation(t, srv, "Footage", "/footage", "TIER2_EXPORTS", false)
	fps := 30000.0 / 1001.0
	rotation := 90
	clipPath := "/footage/C0001.MP4"
	if _, err := pipeline.Commit(ctx, database, locID, []pipeline.Result{{
		Path: clipPath, FileName: "C0001.MP4", FileExt: "mp4", Size: 100, ModTime: time.Unix(1000, 0),
		FastHash: strings.Repeat("c", 16),
		FFProbe: &probe.FFProbeResult{
			VideoCodec: "hevc", FrameRate: "30000/1001", AvgFrameRate: "30000/1001", FPS: &fps,
			StartTimecode: "01:02:03;04", Rotation: &rotation, ColorTransfer: "smpte2084",
			BitDepth: 10, AudioChannels: 2,
		},
		ExifRaw:    map[string]string{"XMP:TapeName": "A001", "XMP:Scene": "12", "XMP:TakeNumber": "3"},
		ExifProbed: true,
	}}, 0); err != nil {
		t.Fatal(err)
	}
	node, err := database.Reader.GetLiveNodeByPath(ctx, clipPath)
	if err != nil {
		t.Fatal(err)
	}

	rr := doJSON(t, srv.Handler(), http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/metadata", node.ID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET metadata status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var body struct {
		Metadata []nodeMetadatumDTO `json:"metadata"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	got := map[string]string{}
	for _, m := range body.Metadata {
		got[m.Source+"|"+m.Key] = m.Value
	}
	for k, v := range map[string]string{
		"ffprobe|ffprobe:fps":            "29.97",
		"ffprobe|ffprobe:frame_rate":     "30000/1001",
		"ffprobe|ffprobe:start_timecode": "01:02:03;04",
		"ffprobe|ffprobe:rotation":       "90",
		"ffprobe|ffprobe:color_transfer": "smpte2084",
		"ffprobe|ffprobe:hdr":            "pq",
		"ffprobe|ffprobe:bit_depth":      "10",
		"ffprobe|ffprobe:audio_channels": "2",
		"exiftool|XMP:TapeName":          "A001",
		"exiftool|XMP:Scene":             "12",
		"exiftool|XMP:TakeNumber":        "3",
	} {
		if got[k] != v {
			t.Errorf("metadata[%s] = %q, want %q", k, got[k], v)
		}
	}
}

func TestAssetDetailColorProfile(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()
	locID := seedTestStorageLocation(t, srv, "Footage", "/footage", "TIER2_EXPORTS", false)
	djiPath := "/footage/DJI_0001.MP4"
	plainPath := "/footage/PLAIN.MP4"
	if _, err := pipeline.Commit(ctx, database, locID, []pipeline.Result{
		{
			Path: djiPath, FileName: "DJI_0001.MP4", FileExt: "mp4", Size: 100, ModTime: time.Unix(1000, 0),
			FastHash: strings.Repeat("d", 16),
			FFProbe: &probe.FFProbeResult{
				VideoCodec: "hevc", ColorTransfer: "bt709", ColorProfile: probe.ColorProfileDLogM,
			},
		},
		{
			Path: plainPath, FileName: "PLAIN.MP4", FileExt: "mp4", Size: 100, ModTime: time.Unix(1000, 0),
			FastHash: strings.Repeat("e", 16),
			FFProbe: &probe.FFProbeResult{
				VideoCodec: "h264", ColorTransfer: "bt709",
			},
		},
	}, 0); err != nil {
		t.Fatal(err)
	}

	djiNode, err := database.Reader.GetLiveNodeByPath(ctx, djiPath)
	if err != nil {
		t.Fatal(err)
	}
	rr := doJSON(t, srv.Handler(), http.MethodGet, fmt.Sprintf("/api/v1/assets/%d", djiNode.ID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("get dji asset: %d %s", rr.Code, rr.Body.String())
	}
	var djiBody map[string]json.RawMessage
	if err := json.Unmarshal(rr.Body.Bytes(), &djiBody); err != nil {
		t.Fatal(err)
	}
	var gotProfile string
	if err := json.Unmarshal(djiBody["colorProfile"], &gotProfile); err != nil || gotProfile != probe.ColorProfileDLogM {
		t.Errorf("colorProfile = %s, want %q", djiBody["colorProfile"], probe.ColorProfileDLogM)
	}

	plainNode, err := database.Reader.GetLiveNodeByPath(ctx, plainPath)
	if err != nil {
		t.Fatal(err)
	}
	rr = doJSON(t, srv.Handler(), http.MethodGet, fmt.Sprintf("/api/v1/assets/%d", plainNode.ID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("get plain asset: %d %s", rr.Code, rr.Body.String())
	}
	var plainBody map[string]json.RawMessage
	if err := json.Unmarshal(rr.Body.Bytes(), &plainBody); err != nil {
		t.Fatal(err)
	}
	if raw, ok := plainBody["colorProfile"]; ok {
		t.Errorf("plain asset unexpectedly returned colorProfile = %s", raw)
	}
}

func TestAuditQueueEmpty(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/edges/audit", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var got struct {
		Entries []any `json:"entries"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(got.Entries) != 0 {
		t.Errorf("entries = %v, want empty on a fresh database", got.Entries)
	}
}

// seedAuditQueueEntry inserts a NEEDS_REVIEW edge between two nodes in the
// given storage location, with a caller-supplied confidence. Returns the
// edge id so tests can chain further assertions on it. The pair of nodes
// is created on the fly (one parent, one child) since media_edges requires
// both endpoints to exist.
func seedAuditQueueEntry(t *testing.T, database *db.DB, locID int64, confidence float64, tier int64, resolver string) (parentID, childID, edgeID int64) {
	t.Helper()
	ctx := context.Background()
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		uniq := uuid.New().String()
		parent, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: uniq + "-p", StorageLocationID: locID,
			FilePath: "/seed/" + uniq + "-p.jpg", FileName: uniq + "-p.jpg", FileExt: ".jpg",
			SizeBytes: 1, MtimeUnix: 1, IndexingStatus: "INDEXED_SHALLOW",
			GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		parentID = parent.ID
		uniq2 := uuid.New().String()
		child, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: uniq2 + "-c", StorageLocationID: locID,
			FilePath: "/seed/" + uniq2 + "-c.jpg", FileName: uniq2 + "-c.jpg", FileExt: ".jpg",
			SizeBytes: 1, MtimeUnix: 1, IndexingStatus: "INDEXED_SHALLOW",
			GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		childID = child.ID
		row, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: parent.ID, TargetNodeID: child.ID, RelationshipType: "DERIVED_FROM",
			Confidence: confidence, Tier: tier, Resolver: resolver, EvidenceJson: "{}",
			ReviewState: "NEEDS_REVIEW",
		})
		if err != nil {
			return err
		}
		edgeID = row.ID
		return nil
	})
	if err != nil {
		t.Fatalf("seed audit entry (confidence=%.2f): %v", confidence, err)
	}
	return parentID, childID, edgeID
}

// seedAuditLocation creates a single storage location and returns its id.
func seedAuditLocation(t *testing.T, database *db.DB) int64 {
	t.Helper()
	var locID int64
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name: "audit-test", RootPath: t.TempDir(), Tier: "TIER1_LOCAL_SCRATCH",
			ReadOnly: 0, Prunable: 0,
		})
		locID = loc.ID
		return err
	})
	if err != nil {
		t.Fatalf("seed location: %v", err)
	}
	return locID
}

func TestAuditQueueKeysetPagination(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	locID := seedAuditLocation(t, database)

	// Seed five NEEDS_REVIEW edges with distinct confidences so the
	// (confidence DESC, id ASC) order is deterministic. The ordering
	// query is: 0.95, 0.90, 0.85, 0.80, 0.75.
	confidences := []float64{0.75, 0.95, 0.80, 0.90, 0.85}
	var firstID int64
	for _, c := range confidences {
		_, _, id := seedAuditQueueEntry(t, database, locID, c, 2, "test")
		if firstID == 0 {
			firstID = id
		}
	}

	// Fetch the first page with limit=2: should get the two highest-
	// confidence entries (0.95, 0.90) with total=5.
	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/edges/audit?limit=2", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("page 1 status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var page1 struct {
		Entries []struct {
			ID         int64   `json:"id"`
			Confidence float64 `json:"confidence"`
		} `json:"entries"`
		Total int64 `json:"total"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &page1); err != nil {
		t.Fatalf("unmarshal page 1: %v", err)
	}
	if len(page1.Entries) != 2 {
		t.Fatalf("page 1 entries = %d, want 2 (limit=2)", len(page1.Entries))
	}
	if page1.Total != 5 {
		t.Errorf("page 1 total = %d, want 5 (all NEEDS_REVIEW)", page1.Total)
	}
	if page1.Entries[0].Confidence != 0.95 || page1.Entries[1].Confidence != 0.90 {
		t.Errorf("page 1 confidences = [%.2f, %.2f], want [0.95, 0.90] (DESC)",
			page1.Entries[0].Confidence, page1.Entries[1].Confidence)
	}
	lastOnPage1 := page1.Entries[1].ID

	// Fetch the next page using beforeId = last ID of page 1. The keyset
	// comparison (confidence, id) < (0.90, lastOnPage1) must return
	// exactly the 0.85, 0.80, 0.75 entries in that order.
	rr = doJSON(t, srv.Handler(), http.MethodGet,
		fmt.Sprintf("/api/v1/edges/audit?limit=2&beforeId=%d", lastOnPage1), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("page 2 status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var page2 struct {
		Entries []struct {
			ID         int64   `json:"id"`
			Confidence float64 `json:"confidence"`
		} `json:"entries"`
		Total int64 `json:"total"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &page2); err != nil {
		t.Fatalf("unmarshal page 2: %v", err)
	}
	if len(page2.Entries) != 2 {
		t.Fatalf("page 2 entries = %d, want 2", len(page2.Entries))
	}
	if page2.Total != 5 {
		t.Errorf("page 2 total = %d, want 5 (consistent with page 1)", page2.Total)
	}
	if page2.Entries[0].Confidence != 0.85 || page2.Entries[1].Confidence != 0.80 {
		t.Errorf("page 2 confidences = [%.2f, %.2f], want [0.85, 0.80]",
			page2.Entries[0].Confidence, page2.Entries[1].Confidence)
	}
	for _, e := range page1.Entries {
		for _, f := range page2.Entries {
			if e.ID == f.ID {
				t.Errorf("edge %d appears on both page 1 and page 2 (pagination not stable)", e.ID)
			}
		}
	}

	// Fetch the final page (only 0.75 should remain).
	lastOnPage2 := page2.Entries[1].ID
	rr = doJSON(t, srv.Handler(), http.MethodGet,
		fmt.Sprintf("/api/v1/edges/audit?limit=2&beforeId=%d", lastOnPage2), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("page 3 status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var page3 struct {
		Entries []struct {
			ID         int64   `json:"id"`
			Confidence float64 `json:"confidence"`
		} `json:"entries"`
		Total int64 `json:"total"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &page3); err != nil {
		t.Fatalf("unmarshal page 3: %v", err)
	}
	if len(page3.Entries) != 1 {
		t.Fatalf("page 3 entries = %d, want 1 (the last one)", len(page3.Entries))
	}
	if page3.Total != 5 {
		t.Errorf("page 3 total = %d, want 5", page3.Total)
	}
	if page3.Entries[0].Confidence != 0.75 {
		t.Errorf("page 3 confidence = %.2f, want 0.75 (lowest)", page3.Entries[0].Confidence)
	}
}

// TestAuditQueueKeysetSharedConfidenceTieBreak verifies the keyset cursor's
// tie-break behavior when multiple edges share the same confidence. With
// ORDER BY confidence DESC, id ASC, the "after" condition is:
//
//	confidence < cursor.confidence
//	OR (confidence = cursor.confidence AND id > cursor.id)
//
// A naive lexicographic "<" comparison would include same-confidence edges
// with id < cursor.id (duplicates from the previous page) and exclude
// same-confidence edges with id > cursor.id (rows that belong on this
// page). This test seeds 4 edges at the same confidence and verifies
// the page boundary sits cleanly between them.
func TestAuditQueueKeysetSharedConfidenceTieBreak(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	locID := seedAuditLocation(t, database)

	// All 4 edges at confidence 0.90, ordered by id ASC.
	confidences := []float64{0.90, 0.90, 0.90, 0.90}
	var ids []int64
	for _, c := range confidences {
		_, _, id := seedAuditQueueEntry(t, database, locID, c, 2, "test")
		ids = append(ids, id)
	}

	// Page 1: limit=2 should return the two lowest-id edges.
	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/edges/audit?limit=2", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("page 1 status = %d", rr.Code)
	}
	var page1 struct {
		Entries []struct {
			ID int64 `json:"id"`
		} `json:"entries"`
		Total int64 `json:"total"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &page1); err != nil {
		t.Fatalf("unmarshal page 1: %v", err)
	}
	if len(page1.Entries) != 2 {
		t.Fatalf("page 1 entries = %d, want 2", len(page1.Entries))
	}
	if page1.Total != 4 {
		t.Errorf("page 1 total = %d, want 4", page1.Total)
	}
	if page1.Entries[0].ID != ids[0] || page1.Entries[1].ID != ids[1] {
		t.Errorf("page 1 ids = [%d, %d], want [%d, %d]",
			page1.Entries[0].ID, page1.Entries[1].ID, ids[0], ids[1])
	}
	page1LastID := page1.Entries[1].ID

	// Page 2: beforeId=ids[1] should return the two highest-id edges,
	// not the ones already on page 1.
	rr = doJSON(t, srv.Handler(), http.MethodGet,
		fmt.Sprintf("/api/v1/edges/audit?limit=2&beforeId=%d", page1LastID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("page 2 status = %d", rr.Code)
	}
	var page2 struct {
		Entries []struct {
			ID int64 `json:"id"`
		} `json:"entries"`
		Total int64 `json:"total"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &page2); err != nil {
		t.Fatalf("unmarshal page 2: %v", err)
	}
	if len(page2.Entries) != 2 {
		t.Fatalf("page 2 entries = %d, want 2", len(page2.Entries))
	}
	if page2.Entries[0].ID != ids[2] || page2.Entries[1].ID != ids[3] {
		t.Errorf("page 2 ids = [%d, %d], want [%d, %d] (cursor tie-break inverted)",
			page2.Entries[0].ID, page2.Entries[1].ID, ids[2], ids[3])
	}
	for _, e := range page1.Entries {
		for _, f := range page2.Entries {
			if e.ID == f.ID {
				t.Errorf("edge %d appears on both page 1 and page 2 (tie-break inverted)", e.ID)
			}
		}
	}
}

// TestAuditQueueKeysetStableUnderMutation verifies the keyset pagination
// invariant that offset-based pagination violates: confirming an edge on
// page N must not cause page N+1 to duplicate or skip entries. The cursor
// is a row identity, not a position.
func TestAuditQueueKeysetStableUnderMutation(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	locID := seedAuditLocation(t, database)

	// Seed five edges.
	confidences := []float64{0.95, 0.90, 0.85, 0.80, 0.75}
	for _, c := range confidences {
		seedAuditQueueEntry(t, database, locID, c, 2, "test")
	}

	// Page 1: top two.
	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/edges/audit?limit=2", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("page 1 status = %d", rr.Code)
	}
	var page1 struct {
		Entries []struct {
			ID int64 `json:"id"`
		} `json:"entries"`
		Total int64 `json:"total"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &page1); err != nil {
		t.Fatalf("unmarshal page 1: %v", err)
	}
	if page1.Total != 5 {
		t.Errorf("page 1 total = %d, want 5", page1.Total)
	}
	firstID := page1.Entries[0].ID
	lastOnPage1 := page1.Entries[1].ID

	// Confirm the second edge on page 1 (simulating a user clicking
	// Confirm on the second row). Total must drop to 4.
	confirmPath := fmt.Sprintf("/api/v1/edges/%d/confirm", lastOnPage1)
	rr = doJSON(t, srv.Handler(), http.MethodPost, confirmPath, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("confirm status = %d, body = %s", rr.Code, rr.Body.String())
	}

	// Page 2 using the original cursor: must skip the confirmed edge
	// and return the remaining 3 edges, with total=4 (the full
	// NEEDS_REVIEW count, not the cursor-restricted count -- this is
	// the whole point of computing total via a separate subquery).
	// Offset-based pagination would have re-fetched the same window
	// and either duplicated or skipped rows.
	rr = doJSON(t, srv.Handler(), http.MethodGet,
		fmt.Sprintf("/api/v1/edges/audit?limit=10&beforeId=%d", firstID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("page 2 status = %d", rr.Code)
	}
	var page2 struct {
		Entries []struct {
			ID         int64   `json:"id"`
			Confidence float64 `json:"confidence"`
		} `json:"entries"`
		Total int64 `json:"total"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &page2); err != nil {
		t.Fatalf("unmarshal page 2: %v", err)
	}
	// We asked for beforeId=firstID (the highest-confidence edge, 0.95).
	// Rows strictly before (0.95, firstID) are everything except 0.95
	// itself. The confirmed one (0.90) is gone, so we get 3 rows
	// (0.85, 0.80, 0.75) in confidence-DESC order. Total=4 because
	// the full NEEDS_REVIEW set (5) minus the confirmed (1) = 4.
	if page2.Total != 4 {
		t.Errorf("page 2 total = %d, want 4 (full NEEDS_REVIEW count, one confirmed)", page2.Total)
	}
	if len(page2.Entries) != 3 {
		t.Fatalf("page 2 entries = %d, want 3 (one was confirmed, cursor excludes firstID)", len(page2.Entries))
	}
	wantConfs := []float64{0.85, 0.80, 0.75}
	for i, e := range page2.Entries {
		if e.Confidence != wantConfs[i] {
			t.Errorf("page 2 entry %d confidence = %.2f, want %.2f", i, e.Confidence, wantConfs[i])
		}
	}
	// The confirmed edge must not appear.
	for _, e := range page2.Entries {
		if e.ID == lastOnPage1 {
			t.Errorf("confirmed edge %d still appears on page 2", e.ID)
		}
	}
}

// TestAuditQueueTotalConsistentWithEntries guards the COUNT(*) OVER()
// contract: total must match the number of NEEDS_REVIEW rows in the DB,
// regardless of the page size or cursor. A separate COUNT(*) would race
// with a confirm/reject between the two queries and can disagree; the
// single-scan window-count guarantees they cannot.
func TestAuditQueueTotalConsistentWithEntries(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	locID := seedAuditLocation(t, database)

	// 3 NEEDS_REVIEW + 2 AUTO_ACCEPTED. Total must report 3, not 5.
	for _, c := range []float64{0.95, 0.90, 0.85} {
		seedAuditQueueEntry(t, database, locID, c, 2, "test")
	}
	for _, c := range []float64{0.99, 0.98} {
		_, _, _ = seedAuditQueueEntry(t, database, locID, c, 1, "test")
		// Override to AUTO_ACCEPTED below.
	}
	// Set the last two edges to AUTO_ACCEPTED so they don't count.
	if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		// ListAuditQueue returns NEEDS_REVIEW rows ordered by confidence
		// DESC, id ASC. The two highest-confidence seeded edges (0.99, 0.98)
		// are at the top; confirm them so only the 0.95/0.90/0.85 edges
		// remain in NEEDS_REVIEW.
		rows, err := q.ListAuditQueue(context.Background(), sqlcgen.ListAuditQueueParams{Limit: 2, Offset: 0})
		if err != nil {
			return err
		}
		for _, e := range rows {
			if _, err := q.ConfirmMediaEdge(context.Background(), sqlcgen.ConfirmMediaEdgeParams{
				ID: e.ID, ReviewedBy: sql.NullString{String: "test", Valid: true},
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("seed confirm: %v", err)
	}

	for _, limit := range []int{1, 2, 3, 10} {
		rr := doJSON(t, srv.Handler(), http.MethodGet,
			fmt.Sprintf("/api/v1/edges/audit?limit=%d", limit), nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("limit=%d status = %d", limit, rr.Code)
		}
		var got struct {
			Entries []any `json:"entries"`
			Total   int64 `json:"total"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
			t.Fatalf("limit=%d unmarshal: %v", limit, err)
		}
		if got.Total != 3 {
			t.Errorf("limit=%d: total = %d, want 3 (NEEDS_REVIEW only)", limit, got.Total)
		}
	}
}

func setAuditNodeLifecycle(t *testing.T, database *db.DB, nodeID int64, state string) {
	t.Helper()
	if _, err := database.ExecInTx(context.Background(),
		`UPDATE media_nodes SET lifecycle_state = ?, updated_at = unixepoch() WHERE id = ?`, state, nodeID); err != nil {
		t.Fatalf("set lifecycle %s: %v", state, err)
	}
}

type auditHideBody struct {
	Entries []struct {
		ID int64 `json:"id"`
	} `json:"entries"`
	Total     int64    `json:"total"`
	Resolvers []string `json:"resolvers"`
}

func getAuditHide(t *testing.T, srv *Server, path string) auditHideBody {
	t.Helper()
	rr := doJSON(t, srv.Handler(), http.MethodGet, path, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET %s = %d %s", path, rr.Code, rr.Body.String())
	}
	var got auditHideBody
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestAuditQueueHidesTrashedAndArchivedEnds(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	locID := seedAuditLocation(t, database)

	_, _, okEdge := seedAuditQueueEntry(t, database, locID, 0.9, 2, "visible_res")
	trashedParent, _, trashedEdge := seedAuditQueueEntry(t, database, locID, 0.8, 2, "trashed_res")
	_, archivedChild, archivedEdge := seedAuditQueueEntry(t, database, locID, 0.7, 2, "archived_res")
	missingParent, _, missingEdge := seedAuditQueueEntry(t, database, locID, 0.6, 2, "missing_res")
	setAuditNodeLifecycle(t, database, trashedParent, "TRASHED")
	setAuditNodeLifecycle(t, database, archivedChild, "ARCHIVED")
	setAuditNodeLifecycle(t, database, missingParent, "MISSING")

	got := getAuditHide(t, srv, "/api/v1/edges/audit")
	if got.Total != 2 || len(got.Entries) != 2 || got.Entries[0].ID != okEdge || got.Entries[1].ID != missingEdge {
		t.Fatalf("queue = %+v, want edges %d and %d (MISSING stays), total 2", got, okEdge, missingEdge)
	}
	for _, r := range got.Resolvers {
		if r == "trashed_res" || r == "archived_res" {
			t.Errorf("resolver %q of a hidden edge is listed: %v", r, got.Resolvers)
		}
	}
	if len(got.Resolvers) != 2 {
		t.Errorf("resolvers = %v, want visible_res and missing_res", got.Resolvers)
	}

	// Restore: the edge returns with its review state untouched.
	setAuditNodeLifecycle(t, database, trashedParent, "ACTIVE")
	got = getAuditHide(t, srv, "/api/v1/edges/audit")
	found := false
	for _, e := range got.Entries {
		found = found || e.ID == trashedEdge
	}
	if !found || got.Total != 3 {
		t.Fatalf("after restore queue = %+v, want edge %d back, total 3", got, trashedEdge)
	}
	_ = archivedEdge
	edge, err := database.Reader.GetMediaEdge(context.Background(), trashedEdge)
	if err != nil {
		t.Fatal(err)
	}
	state := edge.ReviewState
	if state != "NEEDS_REVIEW" {
		t.Errorf("review_state after hide/restore = %q, want NEEDS_REVIEW", state)
	}
}

func TestAuditQueueAssistantViewHidesTrashedAndArchivedEnds(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	locID := seedAuditLocation(t, database)

	_, _, liveEdge := seedAuditQueueEntry(t, database, locID, 0.9, 2, "assist")
	trashedParent, _, trashedEdge := seedAuditQueueEntry(t, database, locID, 0.8, 2, "assist")
	_, archivedChild, archivedEdge := seedAuditQueueEntry(t, database, locID, 0.7, 2, "assist")
	for _, id := range []int64{liveEdge, trashedEdge, archivedEdge} {
		if _, err := database.ExecInTx(context.Background(),
			`UPDATE media_edges SET review_state = 'CONFIRMED', review_source = 'assistant', reviewed_at = unixepoch() WHERE id = ?`, id); err != nil {
			t.Fatal(err)
		}
	}
	setAuditNodeLifecycle(t, database, trashedParent, "TRASHED")
	setAuditNodeLifecycle(t, database, archivedChild, "ARCHIVED")

	got := getAuditHide(t, srv, "/api/v1/edges/audit?reviewSource=assistant")
	if got.Total != 1 || len(got.Entries) != 1 || got.Entries[0].ID != liveEdge {
		t.Fatalf("assistant view = %+v, want only edge %d, total 1", got, liveEdge)
	}
}

func TestAuditQueueKeysetPagingSkipsHiddenEdges(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	locID := seedAuditLocation(t, database)

	want := map[int64]bool{}
	for i := 0; i < 6; i++ {
		parent, child, id := seedAuditQueueEntry(t, database, locID, 0.9-float64(i)*0.05, 2, "paging")
		switch i % 3 {
		case 1:
			setAuditNodeLifecycle(t, database, parent, "TRASHED")
		case 2:
			setAuditNodeLifecycle(t, database, child, "ARCHIVED")
		default:
			want[id] = true
		}
	}
	seen := map[int64]int{}
	path := "/api/v1/edges/audit?limit=1"
	for i := 0; i < 10; i++ {
		got := getAuditHide(t, srv, path)
		if len(got.Entries) == 0 {
			break
		}
		if got.Total != int64(len(want)) {
			t.Fatalf("total = %d, want %d", got.Total, len(want))
		}
		seen[got.Entries[0].ID]++
		path = fmt.Sprintf("/api/v1/edges/audit?limit=1&beforeId=%d", got.Entries[0].ID)
	}
	if len(seen) != len(want) {
		t.Fatalf("paged %v, want exactly %v", seen, want)
	}
	for id, n := range seen {
		if !want[id] || n != 1 {
			t.Errorf("edge %d seen %d times (visible=%v)", id, n, want[id])
		}
	}
}

func TestListStorageLocations(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	archiveRoot := t.TempDir()
	resolvedArchive, err := filepath.EvalSymlinks(archiveRoot)
	if err != nil {
		t.Fatalf("resolve archive root: %v", err)
	}
	scratchRoot := t.TempDir()
	resolvedScratch, err := filepath.EvalSymlinks(scratchRoot)
	if err != nil {
		t.Fatalf("resolve scratch root: %v", err)
	}

	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		if _, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "archive", RootPath: resolvedArchive, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: 1, Prunable: 0,
		}); err != nil {
			return err
		}
		_, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "scratch", RootPath: resolvedScratch, Tier: "TIER1_LOCAL_SCRATCH", ReadOnly: 0, Prunable: 1,
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed location: %v", err)
	}

	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/storage-locations", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/storage-locations status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var got struct {
		Locations []storageLocationDTO `json:"locations"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(got.Locations) != 2 {
		t.Fatalf("got %d locations, want 2: %+v", len(got.Locations), got.Locations)
	}
	archive, scratch := got.Locations[0], got.Locations[1]
	if archive.Tier != "TIER3_MASTER_ARCHIVE" || !archive.ReadOnly {
		t.Errorf("archive = %+v, want TIER3_MASTER_ARCHIVE readOnly", archive)
	}
	if scratch.Tier != "TIER1_LOCAL_SCRATCH" || scratch.ReadOnly {
		t.Errorf("scratch = %+v, want TIER1_LOCAL_SCRATCH not readOnly", scratch)
	}
	if scratch.Name != "scratch" || scratch.RootPath != resolvedScratch || !scratch.Prunable {
		t.Errorf("scratch = %+v, want name/rootPath round-trip and prunable", scratch)
	}
}

func TestAgentEventEnqueues(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	body := map[string]string{
		"agentId":   "test-device",
		"eventType": "EVENT_NODE_CREATED",
		"payload":   `{"path":"/tmp/example.jpg"}`,
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/events", bytesOfJSON(t, body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", routeTestAgentKey)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusAccepted {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var got struct {
		EventID string `json:"eventId"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.EventID == "" {
		t.Error("eventId is empty")
	}
}

func TestAgentEventVirtualNodeCreatedEnqueues(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	body := map[string]string{
		"agentId":   "test-device",
		"eventType": "EVENT_VIRTUAL_NODE_CREATED",
		"payload":   `{"nodeUuid":"018f3a9b-8d76-7890-a123-456789abcdef","filePath":"/virtual/resolve/workstation-1/test","displayName":"Test","projectType":"resolve_project"}`,
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/events", bytesOfJSON(t, body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", routeTestAgentKey)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusAccepted {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var got struct {
		EventID string `json:"eventId"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.EventID == "" {
		t.Error("eventId is empty")
	}
}

func TestAgentEventIdempotentWithClientUUID(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	eventUUID := "018f3a9b-8d76-7890-a123-456789abcdef"
	body := map[string]string{
		"eventUuid": eventUUID,
		"agentId":   "test-device",
		"eventType": "EVENT_NODE_CREATED",
		"payload":   `{"path":"/tmp/idempotent.jpg"}`,
	}

	// 1. First submission: succeeds with 202 and returns eventUUID.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/events", bytesOfJSON(t, body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", routeTestAgentKey)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusAccepted {
		t.Fatalf("first status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var got struct {
		EventID string `json:"eventId"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.EventID != eventUUID {
		t.Errorf("got eventId = %q, want %q", got.EventID, eventUUID)
	}

	// 2. Duplicate submission with identical eventUuid: returns 202 idempotently.
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/agent/events", bytesOfJSON(t, body))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("X-API-Key", routeTestAgentKey)
	rr2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr2, req2)

	if rr2.Code != http.StatusAccepted {
		t.Fatalf("duplicate status = %d, body = %s", rr2.Code, rr2.Body.String())
	}
	var got2 struct {
		EventID string `json:"eventId"`
	}
	if err := json.Unmarshal(rr2.Body.Bytes(), &got2); err != nil {
		t.Fatalf("unmarshal duplicate: %v", err)
	}
	if got2.EventID != eventUUID {
		t.Errorf("duplicate got eventId = %q, want %q", got2.EventID, eventUUID)
	}

	// 3. Verify exactly one row was created in event_queue.
	event, err := database.Reader.GetAgentEventByUUID(context.Background(), eventUUID)
	if err != nil {
		t.Fatalf("GetAgentEventByUUID: %v", err)
	}
	if event.EventUuid != eventUUID {
		t.Errorf("event.EventUuid = %q, want %q", event.EventUuid, eventUUID)
	}
	count, err := database.Reader.CountPendingAgentEvents(context.Background())
	if err != nil {
		t.Fatalf("CountPendingAgentEvents: %v", err)
	}
	if count != 1 {
		t.Errorf("pending event count = %d, want 1 (idempotency violated)", count)
	}

	// 4. Submission with same eventUuid but differing eventType returns 409 Conflict.
	conflictBody := map[string]string{
		"eventUuid": eventUUID,
		"agentId":   "test-device",
		"eventType": "EVENT_NODE_MOVED",
		"payload":   `{"path":"/tmp/conflict.jpg"}`,
	}
	confReq := httptest.NewRequest(http.MethodPost, "/api/v1/agent/events", bytesOfJSON(t, conflictBody))
	confReq.Header.Set("Content-Type", "application/json")
	confReq.Header.Set("X-API-Key", routeTestAgentKey)
	confRR := httptest.NewRecorder()
	srv.Handler().ServeHTTP(confRR, confReq)

	if confRR.Code != http.StatusConflict {
		t.Errorf("conflicting eventType status = %d, want 409", confRR.Code)
	}

	// 5. Invalid UUID format returns 400 Bad Request.
	badBody := map[string]string{
		"eventUuid": "not-a-valid-uuid",
		"agentId":   "test-device",
		"eventType": "EVENT_NODE_CREATED",
		"payload":   `{"path":"/tmp/bad.jpg"}`,
	}
	badReq := httptest.NewRequest(http.MethodPost, "/api/v1/agent/events", bytesOfJSON(t, badBody))
	badReq.Header.Set("Content-Type", "application/json")
	badReq.Header.Set("X-API-Key", routeTestAgentKey)
	badRR := httptest.NewRecorder()
	srv.Handler().ServeHTTP(badRR, badReq)

	if badRR.Code != http.StatusBadRequest {
		t.Errorf("invalid UUID status = %d, want 400", badRR.Code)
	}
}

func bytesOfJSON(t testing.TB, v any) *bytes.Reader {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return bytes.NewReader(b)
}

// TestScanEndToEndThroughHTTP is the capstone: POST /api/v1/scan against a
// real directory, poll /api/v1/progress until it completes, then confirm
// the resulting nodes are visible through GET /api/v1/assets -- proving
// the HTTP layer actually wires storage.Guard + workers.Pool + pipeline +
// graph.Engine together, not just that each layer works standalone.
func TestScanEndToEndThroughHTTP(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "one.txt"), []byte("alpha"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "two.txt"), []byte("bravo"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}

	var locationID int64
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "http-scan-test", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		locationID = loc.ID
		return err
	})
	if err != nil {
		t.Fatalf("seed location: %v", err)
	}
	guard := storage.NewGuard([]storage.Location{
		{ID: locationID, Name: "http-scan-test", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false},
	})
	srv.guard = guard

	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/scan", map[string]int64{"storageLocationId": locationID})
	if rr.Code != http.StatusAccepted {
		t.Fatalf("POST /api/v1/scan status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var scanResp struct {
		JobID int64 `json:"jobId"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &scanResp); err != nil {
		t.Fatalf("unmarshal scan response: %v", err)
	}
	if scanResp.JobID == 0 {
		t.Fatal("jobId is 0")
	}

	deadline := time.Now().Add(10 * time.Second)
	var job sqlcgen.ScanJob
	for time.Now().Before(deadline) {
		job, err = database.Reader.GetScanJob(ctx, scanResp.JobID)
		if err != nil {
			t.Fatalf("GetScanJob: %v", err)
		}
		if job.State != "RUNNING" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if job.State != "COMPLETED" {
		t.Fatalf("job state = %q, want COMPLETED (last_error=%v)", job.State, job.LastError)
	}
	if job.FilesSeen != 2 {
		t.Errorf("FilesSeen = %d, want 2", job.FilesSeen)
	}

	rr = doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/assets status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var assetsResp struct {
		Assets []assetDTO `json:"assets"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &assetsResp); err != nil {
		t.Fatalf("unmarshal assets response: %v", err)
	}
	if len(assetsResp.Assets) != 2 {
		t.Fatalf("got %d assets, want 2: %+v", len(assetsResp.Assets), assetsResp.Assets)
	}
}

// TestStartScanRejectsDuplicateRunningScan backs #163: POSTing /api/v1/scan
// for a location that already has a RUNNING FULL_SCAN job must return 409,
// not silently start a second walk that starves on workers.Pool.Submit's
// per-path dedup. A terminalized prior job must not block a following scan.
func TestStartScanRejectsDuplicateRunningScan(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}

	var locationID int64
	var runningJobID int64
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "http-scan-dup-test", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		locationID = loc.ID
		job, err := q.CreateScanJob(ctx, sqlcgen.CreateScanJobParams{
			StorageLocationID: sql.NullInt64{Int64: loc.ID, Valid: true},
			Kind:              "FULL_SCAN",
		})
		runningJobID = job.ID
		return err
	})
	if err != nil {
		t.Fatalf("seed location + running job: %v", err)
	}
	srv.guard = storage.NewGuard([]storage.Location{
		{ID: locationID, Name: "http-scan-dup-test", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false},
	})

	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/scan", map[string]int64{"storageLocationId": locationID})
	if rr.Code != http.StatusConflict {
		t.Fatalf("POST /api/v1/scan while a FULL_SCAN is RUNNING: status = %d, body = %s", rr.Code, rr.Body.String())
	}

	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.CompleteScanJob(ctx, runningJobID)
	}); err != nil {
		t.Fatalf("terminalize seeded job: %v", err)
	}

	rr = doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/scan", map[string]int64{"storageLocationId": locationID})
	if rr.Code != http.StatusAccepted {
		t.Fatalf("POST /api/v1/scan after prior job terminalized: status = %d, body = %s", rr.Code, rr.Body.String())
	}
}

// TestStartScanDifferentialRejectedForNonTier3 backs #226's decision: the
// differential fast path is permitted specifically against
// TIER3_MASTER_ARCHIVE locations. A differential:true request against any
// other tier must be rejected (422), not silently fall back to a full scan
// or silently run the sweep anyway -- every other tier already gets a
// differential pass for free via the opt-in background SweeperSupervisor,
// so this field intentionally isn't a general-purpose trigger for that.
func TestStartScanDifferentialRejectedForNonTier3(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}

	var locationID int64
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "http-scan-differential-non-tier3", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		locationID = loc.ID
		return err
	})
	if err != nil {
		t.Fatalf("seed location: %v", err)
	}
	srv.guard = storage.NewGuard([]storage.Location{
		{ID: locationID, Name: "http-scan-differential-non-tier3", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false},
	})

	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/scan", map[string]any{"storageLocationId": locationID, "differential": true})
	if rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("POST /api/v1/scan {differential:true} against TIER2_EXPORTS: status = %d, body = %s", rr.Code, rr.Body.String())
	}

	running, err := database.Reader.CountRunningScanJobs(ctx)
	if err != nil {
		t.Fatalf("CountRunningScanJobs: %v", err)
	}
	if running != 0 {
		t.Errorf("running scan jobs = %d, want 0 (rejected request must not have created a job)", running)
	}
}

// TestStartScanDifferentialOmittedDefaultsToFullScan proves an existing
// caller sending only {"storageLocationId": N} -- with no "differential" key
// at all -- keeps working unchanged: the field must be optional in Huma's
// generated schema (StartScanInput.Differential's `omitempty` json tag), not
// silently required, and its zero value must route through the ordinary
// FULL_SCAN path.
func TestStartScanDifferentialOmittedDefaultsToFullScan(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "one.txt"), []byte("alpha"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}

	var locationID int64
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "http-scan-differential-omitted", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		locationID = loc.ID
		return err
	})
	if err != nil {
		t.Fatalf("seed location: %v", err)
	}
	srv.guard = storage.NewGuard([]storage.Location{
		{ID: locationID, Name: "http-scan-differential-omitted", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false},
	})

	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/scan", map[string]int64{"storageLocationId": locationID})
	if rr.Code != http.StatusAccepted {
		t.Fatalf("POST /api/v1/scan with no differential key: status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var scanResp struct {
		JobID int64 `json:"jobId"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &scanResp); err != nil {
		t.Fatalf("unmarshal scan response: %v", err)
	}

	deadline := time.Now().Add(10 * time.Second)
	var job sqlcgen.ScanJob
	for time.Now().Before(deadline) {
		job, err = database.Reader.GetScanJob(ctx, scanResp.JobID)
		if err != nil {
			t.Fatalf("GetScanJob: %v", err)
		}
		if job.State != "RUNNING" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if job.State != "COMPLETED" {
		t.Fatalf("job state = %q, want COMPLETED (last_error=%v)", job.State, job.LastError)
	}
	if job.Kind != "FULL_SCAN" {
		t.Errorf("job kind = %q, want FULL_SCAN (omitted differential must not route through the sweep path)", job.Kind)
	}
}

// TestStartScanDifferentialAgainstTier3UsesSweepFastPath is #226's HTTP-level
// wiring proof: differential:true against a TIER3_MASTER_ARCHIVE location
// creates an INCREMENTAL job and reuses the same touch-only fast path
// internal/pipeline's sweep tests already cover at the package level --
// verified here via the node id staying stable (proof it never took
// Commit's version-collision branch) and files_hashed counting only the
// file that actually changed, exactly like TestScanEndToEndThroughHTTP's
// full-scan capstone but through the differential branch.
func TestStartScanDifferentialAgainstTier3UsesSweepFastPath(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "master-a.dng"), []byte("master alpha content"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}

	var locationID int64
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "http-scan-differential-tier3", RootPath: resolvedRoot, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: 1, Prunable: 0,
		})
		locationID = loc.ID
		return err
	})
	if err != nil {
		t.Fatalf("seed location: %v", err)
	}
	srv.guard = storage.NewGuard([]storage.Location{
		{ID: locationID, Name: "http-scan-differential-tier3", RootPath: resolvedRoot, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: true},
	})

	// Baseline full scan (differential omitted -- must still work against
	// Tier 3, matching today's only path there).
	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/scan", map[string]int64{"storageLocationId": locationID})
	if rr.Code != http.StatusAccepted {
		t.Fatalf("POST /api/v1/scan (baseline) status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var scanResp struct {
		JobID int64 `json:"jobId"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &scanResp); err != nil {
		t.Fatalf("unmarshal scan response: %v", err)
	}
	waitForHTTPJobDone(t, ctx, database, scanResp.JobID)

	before, err := database.Reader.GetLiveNodeByPath(ctx, filepath.Join(resolvedRoot, "master-a.dng"))
	if err != nil {
		t.Fatalf("GetLiveNodeByPath: %v", err)
	}

	// last_seen_at/updated_at are unixepoch() -- 1s granularity -- so the two
	// scans must cross a second boundary or the "did it advance" assertion
	// below is flaky by construction (mirrors internal/pipeline's own
	// waitForNextSecond helper for the same reason).
	time.Sleep(1100 * time.Millisecond)

	rr = doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/scan", map[string]any{"storageLocationId": locationID, "differential": true})
	if rr.Code != http.StatusAccepted {
		t.Fatalf("POST /api/v1/scan {differential:true} against TIER3_MASTER_ARCHIVE: status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var scanResp2 struct {
		JobID int64 `json:"jobId"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &scanResp2); err != nil {
		t.Fatalf("unmarshal scan response: %v", err)
	}
	job2 := waitForHTTPJobDone(t, ctx, database, scanResp2.JobID)
	if job2.Kind != "INCREMENTAL" {
		t.Errorf("differential job kind = %q, want INCREMENTAL", job2.Kind)
	}
	if job2.FilesHashed != 0 {
		t.Errorf("differential job files_hashed = %d, want 0 (unchanged file must not be re-hashed)", job2.FilesHashed)
	}

	after, err := database.Reader.GetLiveNodeByPath(ctx, filepath.Join(resolvedRoot, "master-a.dng"))
	if err != nil {
		t.Fatalf("GetLiveNodeByPath: %v", err)
	}
	if after.ID != before.ID {
		t.Errorf("node id changed from %d to %d, want unchanged (differential must have touched, not Commit'd)", before.ID, after.ID)
	}
	if after.LastSeenAt <= before.LastSeenAt {
		t.Errorf("last_seen_at did not advance (got %d, was %d)", after.LastSeenAt, before.LastSeenAt)
	}
}

// waitForHTTPJobDone polls a scan_jobs row until it reaches a terminal
// state, failing the test if it doesn't within 10s. Shared by the
// differential-Tier-3 HTTP test above; other tests in this file inline the
// same loop since it predates this helper.
func waitForHTTPJobDone(t *testing.T, ctx context.Context, database *db.DB, jobID int64) sqlcgen.ScanJob {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var job sqlcgen.ScanJob
	var err error
	for time.Now().Before(deadline) {
		job, err = database.Reader.GetScanJob(ctx, jobID)
		if err != nil {
			t.Fatalf("GetScanJob: %v", err)
		}
		if job.State != "RUNNING" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if job.State != "COMPLETED" {
		t.Fatalf("job %d state = %q, want COMPLETED (last_error=%v)", jobID, job.State, job.LastError)
	}
	return job
}

// TestStartScanDifferentialRejectsDuplicateRunningIncremental backs #226's
// widening of createScanJob's already-running guard from FULL_SCAN-only to
// FULL_SCAN-or-INCREMENTAL: before this PR a manual INCREMENTAL job could
// never exist (only SweeperSupervisor created one, and its own ticker loop
// already serializes per location), so this guard's INCREMENTAL branch was
// unreachable. Now an operator can trigger it directly via
// differential:true, so two concurrent differential requests against the
// same Tier-3 location must be rejected exactly like #163 already rejects
// two concurrent full scans -- otherwise both would walk the location
// independently, the same starved-by-per-path-dedup failure mode #163
// fixed for FULL_SCAN.
//
// The second assertion is the deliberate converse: with that INCREMENTAL
// job still RUNNING, a plain (non-differential) POST for the same location
// is accepted (202), not blocked -- the guard is same-kind-only by design.
// A FULL_SCAN and a manually-triggered INCREMENTAL can therefore still run
// concurrently against the same location after this PR (they couldn't
// collide before it, since manual INCREMENTAL didn't exist) -- see the PR
// description for why that's an accepted, fail-safe gap (Pool.Submit's
// per-path dedup marks the loser's paths uncertain, which excludes them
// from the MISSING sweep, rather than corrupting anything) and not
// something this PR closes.
func TestStartScanDifferentialRejectsDuplicateRunningIncremental(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	root := t.TempDir()
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}

	var locationID int64
	var runningJobID int64
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "http-scan-differential-dup-test", RootPath: resolvedRoot, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: 1, Prunable: 0,
		})
		if err != nil {
			return err
		}
		locationID = loc.ID
		job, err := q.CreateScanJob(ctx, sqlcgen.CreateScanJobParams{
			StorageLocationID: sql.NullInt64{Int64: loc.ID, Valid: true},
			Kind:              "INCREMENTAL",
		})
		runningJobID = job.ID
		return err
	})
	if err != nil {
		t.Fatalf("seed location + running INCREMENTAL job: %v", err)
	}
	srv.guard = storage.NewGuard([]storage.Location{
		{ID: locationID, Name: "http-scan-differential-dup-test", RootPath: resolvedRoot, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: true},
	})

	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/scan", map[string]any{"storageLocationId": locationID, "differential": true})
	if rr.Code != http.StatusConflict {
		t.Fatalf("POST /api/v1/scan {differential:true} while an INCREMENTAL is RUNNING: status = %d, body = %s", rr.Code, rr.Body.String())
	}

	// Converse: a plain FULL_SCAN request for the same location is a
	// different kind, so it must NOT be blocked by the RUNNING INCREMENTAL.
	rr = doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/scan", map[string]int64{"storageLocationId": locationID})
	if rr.Code != http.StatusAccepted {
		t.Fatalf("POST /api/v1/scan (full) while an INCREMENTAL is RUNNING: status = %d, body = %s", rr.Code, rr.Body.String())
	}

	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.CompleteScanJob(ctx, runningJobID)
	}); err != nil {
		t.Fatalf("terminalize seeded job: %v", err)
	}
}

// TestScanJobOutlivesRequestContext is the C1 regression guard: the scan
// goroutine must outlive the HTTP request context that started it. A real TCP
// server (httptest.NewServer) cancels the request's context the moment the
// handler returns -- unlike doJSON's direct ServeHTTP, which never does -- so
// this test fails if RunScan inherits the request ctx: the walk's per-entry
// check aborts with context.Canceled (job FAILED) or the commit/sweep InTxs
// fail on the canceled ctx (job stuck RUNNING forever).
func TestScanJobOutlivesRequestContext(t *testing.T) {
	srv, database := fullTestServer(t)
	ctx := context.Background()

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "one.txt"), []byte("alpha"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}

	var locationID int64
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "http-scan-request-ctx", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		locationID = loc.ID
		return err
	})
	if err != nil {
		t.Fatalf("seed location: %v", err)
	}
	srv.guard = storage.NewGuard([]storage.Location{
		{ID: locationID, Name: "http-scan-request-ctx", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS", ReadOnly: false},
	})

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	body, err := json.Marshal(map[string]int64{"storageLocationId": locationID})
	if err != nil {
		t.Fatalf("marshal scan request: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/scan", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("build scan request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	// #164: a real deployment always sits behind Traefik's ForwardAuth,
	// which asserts this header -- see doJSON's doc comment.
	req.Header.Set("X-Authentik-Username", "http-scan-request-ctx-test-user")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /api/v1/scan: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /api/v1/scan status = %d", resp.StatusCode)
	}
	var scanResp struct {
		JobID int64 `json:"jobId"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&scanResp); err != nil {
		t.Fatalf("decode scan response: %v", err)
	}
	if scanResp.JobID == 0 {
		t.Fatal("jobId is 0")
	}

	deadline := time.Now().Add(10 * time.Second)
	var job sqlcgen.ScanJob
	for time.Now().Before(deadline) {
		job, err = database.Reader.GetScanJob(ctx, scanResp.JobID)
		if err != nil {
			t.Fatalf("GetScanJob: %v", err)
		}
		if job.State != "RUNNING" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if job.State != "COMPLETED" {
		t.Fatalf("job state = %q, want COMPLETED (last_error=%v) -- scan did not outlive the request context", job.State, job.LastError)
	}
	if job.FilesSeen != 1 {
		t.Errorf("FilesSeen = %d, want 1", job.FilesSeen)
	}
}

func TestCancelScanJobEndpoint(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	// 1. Not Found
	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/jobs/999999/cancel", nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("POST /api/v1/jobs/999999/cancel: status = %d, want 404", rr.Code)
	}

	var locID int64
	var jobCompletedID int64
	var jobRunningID int64
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "test-cancel-loc", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		locID = loc.ID
		jobCompleted, err := q.CreateScanJob(ctx, sqlcgen.CreateScanJobParams{
			StorageLocationID: sql.NullInt64{Int64: locID, Valid: true},
			Kind:              "FULL_SCAN",
		})
		if err != nil {
			return err
		}
		jobCompletedID = jobCompleted.ID
		if err := q.CompleteScanJob(ctx, jobCompleted.ID); err != nil {
			return err
		}
		jobRunning, err := q.CreateScanJob(ctx, sqlcgen.CreateScanJobParams{
			StorageLocationID: sql.NullInt64{Int64: locID, Valid: true},
			Kind:              "FULL_SCAN",
		})
		if err != nil {
			return err
		}
		jobRunningID = jobRunning.ID
		return nil
	}); err != nil {
		t.Fatalf("seed scan jobs: %v", err)
	}

	// 2. Conflict on completed job
	rr = doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/jobs/%d/cancel", jobCompletedID), nil)
	if rr.Code != http.StatusConflict {
		t.Fatalf("POST /api/v1/jobs/%d/cancel: status = %d, want 409", jobCompletedID, rr.Code)
	}

	// 3. Conflict on untracked RUNNING job
	rr = doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/jobs/%d/cancel", jobRunningID), nil)
	if rr.Code != http.StatusConflict {
		t.Fatalf("POST /api/v1/jobs/%d/cancel (untracked): status = %d, want 409", jobRunningID, rr.Code)
	}

	// 4. Cancel succeeds when registered in ScanTracker
	tracker := &pipeline.ScanTracker{}
	srv.tracker = tracker
	cancelledCalled := false
	tracker.Register(jobRunningID, func() {
		cancelledCalled = true
	})

	rr = doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/jobs/%d/cancel", jobRunningID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/jobs/%d/cancel: status = %d, want 200, body = %s", jobRunningID, rr.Code, rr.Body.String())
	}

	var resp struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal cancel response: %v", err)
	}
	if !resp.OK {
		t.Fatalf("resp.OK = false, want true")
	}
	if !cancelledCalled {
		t.Fatalf("tracker cancel func was not called")
	}
}

func TestMutatingRoutesAuthorization(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	srv.cfg().Authz.Groups = []string{"dam-admins"}

	mutatingPaths := []string{
		"/api/v1/scan",
		"/api/v1/jobs/1/cancel",
		"/api/v1/edges/1/confirm",
		"/api/v1/edges/1/reject",
		"/api/v1/prune",
		"/api/v1/repath/plan",
		"/api/v1/repath/apply",
	}

	for _, path := range mutatingPaths {
		t.Run("non-admin forbidden: "+path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString("{}"))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Authentik-Username", "alice")
			req.Header.Set("X-Authentik-Groups", "dam-users")
			rr := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rr, req)

			if rr.Code != http.StatusForbidden {
				t.Errorf("status = %d, want %d for non-admin on %s", rr.Code, http.StatusForbidden, path)
			}
		})

		t.Run("admin allowed: "+path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString("{}"))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Authentik-Username", "bob")
			req.Header.Set("X-Authentik-Groups", "dam-users|dam-admins")
			rr := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rr, req)

			if rr.Code == http.StatusForbidden {
				t.Errorf("status = %d, want non-403 for admin on %s", rr.Code, path)
			}
		})
	}
}

func TestOpenAPIEndpointExposure(t *testing.T) {
	t.Parallel()
	t.Run("disabled by default", func(t *testing.T) {
		srv, _ := fullTestServer(t)
		srv.cfg().HTTP.ExposeOpenAPI = false

		paths := []string{"/openapi.json", "/openapi.yaml", "/docs"}
		for _, p := range paths {
			req := httptest.NewRequest(http.MethodGet, p, nil)
			req.Header.Set("X-Authentik-Username", "alice")
			rr := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rr, req)

			if rr.Code != http.StatusNotFound {
				t.Errorf("GET %s when exposeOpenAPI=false: status = %d, want %d", p, rr.Code, http.StatusNotFound)
			}
		}
	})

	t.Run("enabled and gated by admin check", func(t *testing.T) {
		srv, _ := fullTestServer(t)
		srv.cfg().HTTP.ExposeOpenAPI = true
		srv.cfg().Authz.Groups = []string{"dam-admins"}

		paths := []string{"/openapi.json", "/docs"}
		for _, p := range paths {
			// Non-admin -> 403 Forbidden
			req := httptest.NewRequest(http.MethodGet, p, nil)
			req.Header.Set("X-Authentik-Username", "alice")
			req.Header.Set("X-Authentik-Groups", "dam-users")
			rr := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rr, req)

			if rr.Code != http.StatusForbidden {
				t.Errorf("GET %s non-admin when exposeOpenAPI=true: status = %d, want %d", p, rr.Code, http.StatusForbidden)
			}

			// Admin -> 200 OK
			reqAdmin := httptest.NewRequest(http.MethodGet, p, nil)
			reqAdmin.Header.Set("X-Authentik-Username", "bob")
			reqAdmin.Header.Set("X-Authentik-Groups", "dam-admins")
			rrAdmin := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rrAdmin, reqAdmin)

			if rrAdmin.Code != http.StatusOK {
				t.Errorf("GET %s admin when exposeOpenAPI=true: status = %d, want %d", p, rrAdmin.Code, http.StatusOK)
			}
		}
	})

	// #164: openAPIMiddleware's admin check has its own !ok/group-check
	// logic, separate from RequireAdmin's -- a request with zero identity
	// headers at all must not slip past it via the empty-allowedGroups
	// permits-all path, the same gap this issue closes for mutating routes.
	t.Run("no identity headers denied even with empty allowedGroups", func(t *testing.T) {
		srv, _ := fullTestServer(t)
		srv.cfg().HTTP.ExposeOpenAPI = true

		paths := []string{"/openapi.json", "/docs"}
		for _, p := range paths {
			req := httptest.NewRequest(http.MethodGet, p, nil)
			rr := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rr, req)

			if rr.Code != http.StatusForbidden {
				t.Errorf("GET %s with no identity headers, empty allowedGroups: status = %d, want %d", p, rr.Code, http.StatusForbidden)
			}
		}
	})
}

func TestHandleListPathRewrites(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	srv.cfg().PathRewrites = []config.PathRewrite{
		{From: "D:\\Footage", To: "/storage/footage"},
		{From: "/Volumes/NAS", To: "/storage/nas"},
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/config/path-rewrites", nil)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/config/path-rewrites: status = %d, want %d", rr.Code, http.StatusOK)
	}

	var rewrites []PathRewriteDTO
	if err := json.NewDecoder(rr.Body).Decode(&rewrites); err != nil {
		t.Fatalf("decode json response: %v", err)
	}

	if len(rewrites) != 2 {
		t.Fatalf("got %d path rewrites, want 2", len(rewrites))
	}
	if rewrites[0].From != "D:\\Footage" || rewrites[0].To != "/storage/footage" {
		t.Errorf("rewrite 0 mismatch: %+v", rewrites[0])
	}
	if rewrites[1].From != "/Volumes/NAS" || rewrites[1].To != "/storage/nas" {
		t.Errorf("rewrite 1 mismatch: %+v", rewrites[1])
	}
}

func TestAssetLineageNotFound(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets/999999/lineage", nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404, body = %s", rr.Code, rr.Body.String())
	}
}

func TestAssetLineageInvalidDepth(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets/1/lineage?depth=10", nil)
	if rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422 for out-of-range depth, body = %s", rr.Code, rr.Body.String())
	}
}

func TestAssetLineageTraversalDiamondAndDepth(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	// Seed 4-level deep graph with a diamond and rejected/archived nodes:
	// N1 (Root) -> N2 -> N4 (Diamond)
	// N1 (Root) -> N3 -> N4 (Diamond) -> N5 (Level 4)
	// N6 -> N1 (REJECTED edge)
	// N7 (ARCHIVED node)
	var n1, n2, n3, n4, n5, n6, n7 sqlcgen.MediaNode

	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "test-loc", RootPath: "/tmp/loc", Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}

		createNode := func(name string, state string) (sqlcgen.MediaNode, error) {
			return q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          uuid.New().String(),
				StorageLocationID: loc.ID,
				FilePath:          "/tmp/" + name,
				FileName:          name,
				FileExt:           ".jpg",
				SizeBytes:         100,
				MtimeUnix:         time.Now().Unix(),
				IndexingStatus:    "INDEXED_FULL",
				GraphStatus:       "LINKED",
				LifecycleState:    state,
			})
		}

		if n1, err = createNode("n1.jpg", "ACTIVE"); err != nil {
			return err
		}
		if n2, err = createNode("n2.jpg", "ACTIVE"); err != nil {
			return err
		}
		if n3, err = createNode("n3.jpg", "ACTIVE"); err != nil {
			return err
		}
		if n4, err = createNode("n4.jpg", "ACTIVE"); err != nil {
			return err
		}
		if n5, err = createNode("n5.jpg", "ACTIVE"); err != nil {
			return err
		}
		if n6, err = createNode("n6.jpg", "ACTIVE"); err != nil {
			return err
		}
		if n7, err = createNode("n7.jpg", "ARCHIVED"); err != nil {
			return err
		}

		createEdge := func(src, tgt int64, state string) error {
			e, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
				SourceNodeID:     src,
				TargetNodeID:     tgt,
				RelationshipType: "DERIVED_FROM",
				Confidence:       0.9,
				ReviewState:      "AUTO_ACCEPTED",
				Resolver:         "test",
				Tier:             1,
			})
			if err != nil {
				return err
			}
			if state == "CONFIRMED" {
				_, err := q.ConfirmMediaEdge(ctx, sqlcgen.ConfirmMediaEdgeParams{
					ID:         e.ID,
					ReviewedBy: sql.NullString{String: "tester", Valid: true},
				})
				return err
			}
			if state == "REJECTED" {
				_, err := q.RejectMediaEdge(ctx, sqlcgen.RejectMediaEdgeParams{
					ID:         e.ID,
					ReviewedBy: sql.NullString{String: "tester", Valid: true},
				})
				return err
			}
			return nil
		}

		if err := createEdge(n1.ID, n2.ID, "CONFIRMED"); err != nil {
			return err
		}
		if err := createEdge(n1.ID, n3.ID, "CONFIRMED"); err != nil {
			return err
		}
		if err := createEdge(n2.ID, n4.ID, "CONFIRMED"); err != nil {
			return err
		}
		if err := createEdge(n3.ID, n4.ID, "CONFIRMED"); err != nil {
			return err
		}
		if err := createEdge(n4.ID, n5.ID, "CONFIRMED"); err != nil {
			return err
		}
		if err := createEdge(n6.ID, n1.ID, "REJECTED"); err != nil {
			return err
		}
		if err := createEdge(n1.ID, n7.ID, "CONFIRMED"); err != nil {
			return err
		}

		return nil
	})
	if err != nil {
		t.Fatalf("seed test graph: %v", err)
	}

	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets/"+toStr(n1.ID)+"/lineage?depth=3", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}

	var got struct {
		RootID int64      `json:"rootId"`
		Nodes  []assetDTO `json:"nodes"`
		Edges  []edgeDTO  `json:"edges"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if got.RootID != n1.ID {
		t.Errorf("rootId = %d, want %d", got.RootID, n1.ID)
	}

	// Verify diamond deduplication: n4 should appear exactly ONCE
	n4Count := 0
	nodeIDs := make(map[int64]bool)
	for _, node := range got.Nodes {
		nodeIDs[node.ID] = true
		if node.ID == n4.ID {
			n4Count++
		}
		if node.ID == n6.ID {
			t.Errorf("node %d (REJECTED edge source) should not be included in lineage", n6.ID)
		}
		if node.ID == n7.ID {
			t.Errorf("node %d (ARCHIVED node) should not be included in lineage", n7.ID)
		}
	}

	if n4Count != 1 {
		t.Errorf("node n4 count = %d, want 1 (diamond deduplication failure)", n4Count)
	}

	if !nodeIDs[n1.ID] || !nodeIDs[n2.ID] || !nodeIDs[n3.ID] || !nodeIDs[n4.ID] || !nodeIDs[n5.ID] {
		t.Errorf("nodes set missing expected graph nodes: got %+v", nodeIDs)
	}

	// Verify querying an ARCHIVED root asset returns 404
	rrArchived := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets/"+toStr(n7.ID)+"/lineage", nil)
	if rrArchived.Code != http.StatusNotFound {
		t.Errorf("GET /api/v1/assets/%d/lineage (ARCHIVED) status = %d, want 404", n7.ID, rrArchived.Code)
	}
}

func TestCreateManualEdge(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	var loc sqlcgen.StorageLocation
	var n1, n2 sqlcgen.MediaNode

	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		loc, err = q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "loc", RootPath: t.TempDir(), Tier: "TIER1_LOCAL_SCRATCH", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		n1, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-m1", FilePath: "/m1.raw", FileName: "m1.raw", FileExt: ".raw", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		n2, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-m2", FilePath: "/m2.jpg", FileName: "m2.jpg", FileExt: ".jpg", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed nodes: %v", err)
	}

	// 1. Create valid manual edge n1 -> n2
	body := map[string]any{
		"sourceNodeId":     n1.ID,
		"targetNodeId":     n2.ID,
		"relationshipType": "DERIVED_FROM",
	}
	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/edges", body)
	if rr.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/edges status = %d, want 200, body = %s", rr.Code, rr.Body.String())
	}
	var created edgeDTO
	if err := json.Unmarshal(rr.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if created.SourceNodeID != n1.ID || created.TargetNodeID != n2.ID || created.Resolver != "manual" || created.ReviewState != "CONFIRMED" {
		t.Errorf("created edge = %+v, unexpected fields", created)
	}

	// 2. Self-loop attempt n1 -> n1 returns 422
	selfLoopBody := map[string]any{
		"sourceNodeId":     n1.ID,
		"targetNodeId":     n1.ID,
		"relationshipType": "DERIVED_FROM",
	}
	rrSelf := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/edges", selfLoopBody)
	if rrSelf.Code != http.StatusUnprocessableEntity {
		t.Errorf("self-loop status = %d, want 422", rrSelf.Code)
	}

	// 3. Cycle attempt n2 -> n1 (when n1 -> n2 exists) returns 409 Conflict
	cycleBody := map[string]any{
		"sourceNodeId":     n2.ID,
		"targetNodeId":     n1.ID,
		"relationshipType": "DERIVED_FROM",
	}
	rrCycle := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/edges", cycleBody)
	if rrCycle.Code != http.StatusConflict {
		t.Errorf("cycle status = %d, want 409, body = %s", rrCycle.Code, rrCycle.Body.String())
	}
}

// TestCreateManualEdgeRefusesProjectFileNodes backs #199: a manual edge must
// not use a project file (.drp/.fcpxml/.edl/.dam.json/.prproj) as the
// CHILD/target of an identity-ancestry relationship (DERIVED_FROM/
// FINAL_EXPORT/PROXY_OF) -- the edge is never created CONFIRMED. This is the
// dangerous shape: it would pass pickWinningParent and make
// handleInheritMetadata run exiftool's write in-place against the project
// archive (WriteTags always targets the CHILD's file). There is no
// source-side (parent) refusal -- see
// TestCreateManualEdgeAllowsProjectFileAsSource for why that shape is
// hazard-free and must stay allowed.
func TestCreateManualEdgeRefusesProjectFileNodes(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	var loc sqlcgen.StorageLocation
	var media, media2, proj sqlcgen.MediaNode
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		loc, err = q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "loc", RootPath: t.TempDir(), Tier: "TIER1_LOCAL_SCRATCH", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		media, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-media", FilePath: "/m.raw", FileName: "m.raw", FileExt: "raw", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		media2, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-media2", FilePath: "/m2.jpg", FileName: "m2.jpg", FileExt: "jpg", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		proj, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-project", FilePath: "/proj.drp", FileName: "proj.drp", FileExt: "drp", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed nodes: %v", err)
	}

	// 1. DERIVED_FROM with the project file as the CHILD (target) is refused.
	body := map[string]any{
		"sourceNodeId":     media.ID,
		"targetNodeId":     proj.ID,
		"relationshipType": "DERIVED_FROM",
	}
	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/edges", body)
	if rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("project-file-target status = %d, want 422, body = %s", rr.Code, rr.Body.String())
	}
	if got, want := strings.TrimSpace(rr.Body.String()), "cannot create an identity-ancestry edge targeting a project file"; !strings.Contains(got, want) {
		t.Errorf("project-file-target body = %q, want it to contain %q", got, want)
	}

	// 2. A normal media->media edge is still accepted (the refusal is scoped
	// to project files, not to the manual-edge path in general).
	rrOK := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/edges", map[string]any{
		"sourceNodeId":     media.ID,
		"targetNodeId":     media2.ID,
		"relationshipType": "DERIVED_FROM",
	})
	if rrOK.Code != http.StatusOK {
		t.Fatalf("media->media status = %d, want 200, body = %s", rrOK.Code, rrOK.Body.String())
	}

	// 3. No edge was created targeting the project file.
	byTarget, err := database.Reader.ListEdgesByTarget(ctx, proj.ID)
	if err != nil {
		t.Fatalf("list edges by target: %v", err)
	}
	if len(byTarget) != 0 {
		t.Errorf("expected no edges targeting the project file, got %d", len(byTarget))
	}
}

// TestCreateManualEdgeAllowsProjectSidecarTarget backs #199's scoping of the
// target-side project-file refusal: PROJECT_SIDECAR edges *legitimately*
// target a project file -- ProjectSidecarResolver.Resolve always makes the
// project file the child of such an edge (media node as parent/source). It is
// excluded from validParentRelationships, so it can never reach
// pickWinningParent/handleInheritMetadata's exiftool call, and the manual
// path must keep allowing exactly the shape the automatic resolver emits.
func TestCreateManualEdgeAllowsProjectSidecarTarget(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	var media, proj sqlcgen.MediaNode
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "loc", RootPath: t.TempDir(), Tier: "TIER1_LOCAL_SCRATCH", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		media, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-media", FilePath: "/m.raw", FileName: "m.raw", FileExt: "raw", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		proj, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-project", FilePath: "/proj.drp", FileName: "proj.drp", FileExt: "drp", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed nodes: %v", err)
	}

	// PROJECT_SIDECAR with the project file as the CHILD (target) -- the exact
	// shape ProjectSidecarResolver emits -- is accepted, not refused.
	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/edges", map[string]any{
		"sourceNodeId":     media.ID,
		"targetNodeId":     proj.ID,
		"relationshipType": "PROJECT_SIDECAR",
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("PROJECT_SIDECAR->project-file status = %d, want 200, body = %s", rr.Code, rr.Body.String())
	}
	var created edgeDTO
	if err := json.Unmarshal(rr.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if created.SourceNodeID != media.ID || created.TargetNodeID != proj.ID || created.RelationshipType != "PROJECT_SIDECAR" {
		t.Errorf("created edge = %+v, unexpected fields", created)
	}

	// The edge really landed (CONFIRMED at insert time, manual resolver).
	byTarget, err := database.Reader.ListEdgesByTarget(ctx, proj.ID)
	if err != nil {
		t.Fatalf("list edges by target: %v", err)
	}
	if len(byTarget) != 1 || byTarget[0].RelationshipType != "PROJECT_SIDECAR" || byTarget[0].ReviewState != "CONFIRMED" {
		t.Errorf("edges targeting the project file = %+v, want exactly one CONFIRMED PROJECT_SIDECAR", byTarget)
	}
}

// TestCreateManualEdgeAllowsProjectFileAsSourceForNonAncestryRelationship
// backs the source-side scoping fix: DUPLICATE_OF is excluded from
// validParentRelationships, so it can never reach pickWinningParent/
// handleInheritMetadata's exiftool call regardless of which endpoint is a
// project file -- a user marking two project files (or a project file and a
// media node) as DUPLICATE_OF poses none of the hazard the source-side
// refusal exists to close, and the web UI's ManualLinkModal lets the caller
// pick source/target freely for exactly this relationship type.
// TestCreateManualEdgeAllowsProjectFileAsSource backs Hermes's finding on
// #199's review: unlike the target/child side, a project file as the
// SOURCE/parent of ANY relationship type -- including the identity-ancestry
// ones (DERIVED_FROM/FINAL_EXPORT/PROXY_OF) -- poses no exiftool hazard and
// must be allowed. handleInheritMetadata's loadTagSet reads a node's tags
// entirely from the DB (ListNodeMetadata + promoted columns); it never runs
// exiftool against the PARENT's file, only WriteTags against the CHILD's.
// So a real use case like "this export is the FINAL_EXPORT of this .drp
// project" (ManualLinkModal already exposes source/target freely) must not
// be refused just because the parent happens to be a project file.
func TestCreateManualEdgeAllowsProjectFileAsSource(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	var media, media2, proj sqlcgen.MediaNode
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "loc", RootPath: t.TempDir(), Tier: "TIER1_LOCAL_SCRATCH", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		media, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-media", FilePath: "/m.raw", FileName: "m.raw", FileExt: "raw", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		media2, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-media2", FilePath: "/m2.jpg", FileName: "m2.jpg", FileExt: "jpg", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		proj, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-project", FilePath: "/proj.drp", FileName: "proj.drp", FileExt: "drp", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed nodes: %v", err)
	}

	// DUPLICATE_OF with the project file as the SOURCE (parent) is accepted.
	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/edges", map[string]any{
		"sourceNodeId":     proj.ID,
		"targetNodeId":     media.ID,
		"relationshipType": "DUPLICATE_OF",
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("DUPLICATE_OF project-source status = %d, want 200, body = %s", rr.Code, rr.Body.String())
	}

	// DERIVED_FROM (identity-ancestry) with the project file as the SOURCE
	// (parent) is ALSO accepted -- this is the shape the removed source-side
	// check used to wrongly refuse.
	rrAncestry := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/edges", map[string]any{
		"sourceNodeId":     proj.ID,
		"targetNodeId":     media2.ID,
		"relationshipType": "DERIVED_FROM",
	})
	if rrAncestry.Code != http.StatusOK {
		t.Fatalf("DERIVED_FROM project-source status = %d, want 200, body = %s", rrAncestry.Code, rrAncestry.Body.String())
	}

	bySource, err := database.Reader.ListEdgesBySource(ctx, proj.ID)
	if err != nil {
		t.Fatalf("list edges by source: %v", err)
	}
	if len(bySource) != 2 {
		t.Errorf("edges sourced from the project file = %+v, want 2 (DUPLICATE_OF and DERIVED_FROM)", bySource)
	}
}

// TestCreateManualEdgeRefusesArchivedEndpoint backs the #115 lifecycle-state
// guard: an ARCHIVED node passes the existence/FK check handleCreateEdge
// already performs, but a manual edge to or from it is never traversed by
// anything (v_media_edges_resolved / lineage walks all key off a live node),
// so it would be a dead write masquerading as a real link.
func TestCreateManualEdgeRefusesArchivedEndpoint(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	var live, archived sqlcgen.MediaNode
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "loc", RootPath: t.TempDir(), Tier: "TIER1_LOCAL_SCRATCH", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		live, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-live", FilePath: "/live.raw", FileName: "live.raw", FileExt: "raw", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		archived, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-archived", FilePath: "/archived.jpg", FileName: "archived.jpg", FileExt: "jpg", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ARCHIVED",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed nodes: %v", err)
	}

	rrTarget := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/edges", map[string]any{
		"sourceNodeId":     live.ID,
		"targetNodeId":     archived.ID,
		"relationshipType": "DERIVED_FROM",
	})
	if rrTarget.Code != http.StatusNotFound {
		t.Errorf("archived-target status = %d, want 404, body = %s", rrTarget.Code, rrTarget.Body.String())
	}

	rrSource := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/edges", map[string]any{
		"sourceNodeId":     archived.ID,
		"targetNodeId":     live.ID,
		"relationshipType": "DERIVED_FROM",
	})
	if rrSource.Code != http.StatusNotFound {
		t.Errorf("archived-source status = %d, want 404, body = %s", rrSource.Code, rrSource.Body.String())
	}
}

// TestCreateManualEdgeMissingNodeReturns404 covers the node lookups
// handleCreateEdge now performs for its project-file check: a nonexistent
// source or target is a 404, not the 500 a foreign-key violation used to
// produce.
func TestCreateManualEdgeMissingNodeReturns404(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	var node sqlcgen.MediaNode
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "loc", RootPath: t.TempDir(), Tier: "TIER1_LOCAL_SCRATCH", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		node, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-m", FilePath: "/m.raw", FileName: "m.raw", FileExt: "raw", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed node: %v", err)
	}

	rrMissingTarget := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/edges", map[string]any{
		"sourceNodeId":     node.ID,
		"targetNodeId":     node.ID + 1,
		"relationshipType": "DERIVED_FROM",
	})
	if rrMissingTarget.Code != http.StatusNotFound {
		t.Errorf("missing target status = %d, want 404, body = %s", rrMissingTarget.Code, rrMissingTarget.Body.String())
	}

	rrMissingSource := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/edges", map[string]any{
		"sourceNodeId":     node.ID + 1,
		"targetNodeId":     node.ID,
		"relationshipType": "DERIVED_FROM",
	})
	if rrMissingSource.Code != http.StatusNotFound {
		t.Errorf("missing source status = %d, want 404, body = %s", rrMissingSource.Code, rrMissingSource.Body.String())
	}
}

// TestCreateManualEdgeSetsGraphStatusLinked backs M3's third fix: a manual
// edge is CONFIRMED at insert time (CreateManualMediaEdge), the same
// review_state write confirm/reject makes -- the target node's
// graph_status must reflect that immediately, not stay UNLINKED until an
// unrelated resolve pass happens to touch it.
func TestCreateManualEdgeSetsGraphStatusLinked(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	n1, n2 := seedTwoUnlinkedNodes(t, database)

	body := map[string]any{
		"sourceNodeId":     n1.ID,
		"targetNodeId":     n2.ID,
		"relationshipType": "DERIVED_FROM",
	}
	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/edges", body)
	if rr.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/edges status = %d, want 200, body = %s", rr.Code, rr.Body.String())
	}

	target, err := database.Reader.GetMediaNodeByID(ctx, n2.ID)
	if err != nil {
		t.Fatalf("get target node: %v", err)
	}
	if target.GraphStatus != "LINKED" {
		t.Errorf("target graph_status = %q, want LINKED", target.GraphStatus)
	}
}

// seedTwoUnlinkedNodes is a small shared fixture for the confirm/reject/
// manual-create tests below: two UNLINKED nodes in one storage location, no
// edge between them yet.
func seedTwoUnlinkedNodes(t *testing.T, database *db.DB) (n1, n2 sqlcgen.MediaNode) {
	t.Helper()
	ctx := context.Background()
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: t.Name(), RootPath: t.TempDir(), Tier: "TIER1_LOCAL_SCRATCH", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		n1, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-" + t.Name() + "-1", FilePath: "/p-" + t.Name() + ".raw",
			FileName: "p.raw", FileExt: "raw", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		n2, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-" + t.Name() + "-2", FilePath: "/c-" + t.Name() + ".jpg",
			FileName: "c.jpg", FileExt: "jpg", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed nodes: %v", err)
	}
	return n1, n2
}

func TestConfirmRejectEdgeNotFoundReturns404(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)

	rrConfirm := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/edges/999999/confirm", nil)
	if rrConfirm.Code != http.StatusNotFound {
		t.Errorf("confirm nonexistent edge status = %d, want 404, body = %s", rrConfirm.Code, rrConfirm.Body.String())
	}

	rrReject := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/edges/999999/reject", nil)
	if rrReject.Code != http.StatusNotFound {
		t.Errorf("reject nonexistent edge status = %d, want 404, body = %s", rrReject.Code, rrReject.Body.String())
	}
}

// TestConfirmEdgeRecomputesGraphStatus backs M3: confirming a NEEDS_REVIEW
// edge must flip the target node's graph_status to LINKED in the same
// request, not leave it stale until the next scan happens to re-resolve it.
func TestConfirmEdgeRecomputesGraphStatus(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	n1, n2 := seedTwoUnlinkedNodes(t, database)

	var edge sqlcgen.MediaEdge
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		edge, err = q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: n1.ID, TargetNodeID: n2.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 0.60, Tier: 2, Resolver: "test", ReviewState: "NEEDS_REVIEW",
		})
		return err
	}); err != nil {
		t.Fatalf("seed edge: %v", err)
	}

	before, err := database.Reader.GetMediaNodeByID(ctx, n2.ID)
	if err != nil {
		t.Fatalf("get target before confirm: %v", err)
	}
	if before.GraphStatus != "UNLINKED" {
		t.Fatalf("target graph_status before confirm = %q, want UNLINKED", before.GraphStatus)
	}

	rr := doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/edges/%d/confirm", edge.ID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("confirm status = %d, want 200, body = %s", rr.Code, rr.Body.String())
	}

	after, err := database.Reader.GetMediaNodeByID(ctx, n2.ID)
	if err != nil {
		t.Fatalf("get target after confirm: %v", err)
	}
	if after.GraphStatus != "LINKED" {
		t.Errorf("target graph_status after confirm = %q, want LINKED", after.GraphStatus)
	}
}

func TestConfirmEdgeTriggersAutoInherit(t *testing.T) {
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
	makeTaggedFixtureJPEG(t, exiftoolPath, childPath, nil)

	path := filepath.Join(t.TempDir(), "confirm-inherit.db")
	database, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	var locID int64
	var parent, child sqlcgen.MediaNode
	var edge sqlcgen.MediaEdge
	ctx := context.Background()
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "confirm-inherit-t2", RootPath: resolved, Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		locID = loc.ID

		parentHash, parentSize, parentMtime := fastHashOf(t, parentPath)
		parent, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-confirm-parent", StorageLocationID: locID, FilePath: parentPath, FileName: "parent.jpg",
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
			if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
				NodeID: parent.ID, Source: "exiftool", Key: kv.k, Value: kv.v,
			}); err != nil {
				return err
			}
		}

		childHash, childSize, childMtime := fastHashOf(t, childPath)
		child, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-confirm-child", StorageLocationID: locID, FilePath: childPath, FileName: "child.jpg",
			FileExt: "jpg", SizeBytes: childSize, MtimeUnix: childMtime, FastHash: &childHash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}

		edge, err = q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: parent.ID, TargetNodeID: child.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 0.65, Tier: 2, Resolver: "stem", ReviewState: "NEEDS_REVIEW",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	guard := storage.NewGuard([]storage.Location{{ID: locID, Name: "confirm-inherit-t2", RootPath: resolved, Tier: "TIER2_EXPORTS", ReadOnly: false}})
	srv := New(Deps{
		Config: &config.Config{
			Agent:    config.Agent{},
			Metadata: config.Metadata{AutoInherit: true},
		},
		DB: database, Prober: probe.New(), Guard: guard,
		Engine: graph.NewEngine(database, nil), Hub: sse.New(), Version: "test",

		agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})

	rr := doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/edges/%d/confirm", edge.ID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("confirm status = %d, want 200, body = %s", rr.Code, rr.Body.String())
	}

	rows, err := database.Reader.ListNodeMetadata(ctx, child.ID)
	if err != nil {
		t.Fatalf("list child node metadata: %v", err)
	}
	tagMap := map[string]string{}
	for _, r := range rows {
		tagMap[r.Key] = r.Value
	}
	if tagMap["EXIF:Make"] != "SONY" {
		t.Errorf("child EXIF:Make = %q, want SONY", tagMap["EXIF:Make"])
	}
	if tagMap["EXIF:LensModel"] != "FE 24-70mm F2.8 GM" {
		t.Errorf("child EXIF:LensModel = %q, want FE 24-70mm F2.8 GM", tagMap["EXIF:LensModel"])
	}
}

func TestConfirmEdgeTier3DoesNotInherit(t *testing.T) {
	t.Parallel()
	exiftoolPath := requireExiftoolAndFFmpeg(t)

	root := t.TempDir()
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	parentPath := filepath.Join(resolved, "parent.jpg")
	childPath := filepath.Join(resolved, "child.jpg")
	makeTaggedFixtureJPEG(t, exiftoolPath, parentPath, map[string]string{"EXIF:Make": "SONY"})
	makeTaggedFixtureJPEG(t, exiftoolPath, childPath, nil)

	path := filepath.Join(t.TempDir(), "confirm-t3.db")
	database, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	var locID int64
	var parent, child sqlcgen.MediaNode
	var edge sqlcgen.MediaEdge
	ctx := context.Background()
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "confirm-t3-loc", RootPath: resolved, Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		locID = loc.ID

		parentHash, parentSize, parentMtime := fastHashOf(t, parentPath)
		parent, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-t3-parent", StorageLocationID: locID, FilePath: parentPath, FileName: "parent.jpg",
			FileExt: "jpg", SizeBytes: parentSize, MtimeUnix: parentMtime, FastHash: &parentHash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: parent.ID, Source: "exiftool", Key: "EXIF:Make", Value: "SONY",
		}); err != nil {
			return err
		}

		childHash, childSize, childMtime := fastHashOf(t, childPath)
		child, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-t3-child", StorageLocationID: locID, FilePath: childPath, FileName: "child.jpg",
			FileExt: "jpg", SizeBytes: childSize, MtimeUnix: childMtime, FastHash: &childHash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}

		edge, err = q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: parent.ID, TargetNodeID: child.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 0.65, Tier: 3, Resolver: "heuristic", ReviewState: "NEEDS_REVIEW",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	guard := storage.NewGuard([]storage.Location{{ID: locID, Name: "confirm-t3-loc", RootPath: resolved, Tier: "TIER2_EXPORTS", ReadOnly: false}})
	srv := New(Deps{
		Config: &config.Config{
			Agent:    config.Agent{},
			Metadata: config.Metadata{AutoInherit: true},
		},
		DB: database, Prober: probe.New(), Guard: guard,
		Engine: graph.NewEngine(database, nil), Hub: sse.New(), Version: "test",

		agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})

	rr := doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/edges/%d/confirm", edge.ID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("confirm status = %d, want 200", rr.Code)
	}

	rows, err := database.Reader.ListNodeMetadata(ctx, child.ID)
	if err != nil {
		t.Fatalf("list child node metadata: %v", err)
	}
	for _, r := range rows {
		if r.Key == "EXIF:Make" {
			t.Errorf("child should not have inherited EXIF:Make from Tier 3 parent")
		}
	}
}

func TestConfirmTier3EdgeDoesNotTriggerAutoInheritEvenWithEligibleTier1Parent(t *testing.T) {
	t.Parallel()
	exiftoolPath := requireExiftoolAndFFmpeg(t)

	root := t.TempDir()
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	parent1Path := filepath.Join(resolved, "parent1.jpg")
	parent2Path := filepath.Join(resolved, "parent2.jpg")
	childPath := filepath.Join(resolved, "child.jpg")
	makeTaggedFixtureJPEG(t, exiftoolPath, parent1Path, map[string]string{"EXIF:Make": "SONY"})
	makeTaggedFixtureJPEG(t, exiftoolPath, parent2Path, map[string]string{"EXIF:Make": "NIKON"})
	makeTaggedFixtureJPEG(t, exiftoolPath, childPath, nil)

	path := filepath.Join(t.TempDir(), "confirm-t3-gate.db")
	database, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	var locID int64
	var child sqlcgen.MediaNode
	var t3Edge sqlcgen.MediaEdge
	ctx := context.Background()
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "confirm-t3-gate-loc", RootPath: resolved, Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		locID = loc.ID

		p1Hash, p1Size, p1Mtime := fastHashOf(t, parent1Path)
		p1, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-gate-p1", StorageLocationID: locID, FilePath: parent1Path, FileName: "parent1.jpg",
			FileExt: "jpg", SizeBytes: p1Size, MtimeUnix: p1Mtime, FastHash: &p1Hash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: p1.ID, Source: "exiftool", Key: "EXIF:Make", Value: "SONY",
		}); err != nil {
			return err
		}

		p2Hash, p2Size, p2Mtime := fastHashOf(t, parent2Path)
		p2, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-gate-p2", StorageLocationID: locID, FilePath: parent2Path, FileName: "parent2.jpg",
			FileExt: "jpg", SizeBytes: p2Size, MtimeUnix: p2Mtime, FastHash: &p2Hash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}

		childHash, childSize, childMtime := fastHashOf(t, childPath)
		child, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-gate-child", StorageLocationID: locID, FilePath: childPath, FileName: "child.jpg",
			FileExt: "jpg", SizeBytes: childSize, MtimeUnix: childMtime, FastHash: &childHash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}

		// Existing eligible Tier-1 parent (e.g. AUTO_ACCEPTED when autoInherit was disabled)
		if _, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: p1.ID, TargetNodeID: child.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 0.95, Tier: 1, Resolver: "sidecar", ReviewState: "AUTO_ACCEPTED",
		}); err != nil {
			return err
		}

		// Unconfirmed Tier-3 edge being acted on
		t3Edge, err = q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: p2.ID, TargetNodeID: child.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 0.65, Tier: 3, Resolver: "heuristic", ReviewState: "NEEDS_REVIEW",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	guard := storage.NewGuard([]storage.Location{{ID: locID, Name: "confirm-t3-gate-loc", RootPath: resolved, Tier: "TIER2_EXPORTS", ReadOnly: false}})
	srv := New(Deps{
		Config: &config.Config{
			Agent:    config.Agent{},
			Metadata: config.Metadata{AutoInherit: true},
		},
		DB: database, Prober: probe.New(), Guard: guard,
		Engine: graph.NewEngine(database, nil), Hub: sse.New(), Version: "test",

		agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})

	rr := doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/edges/%d/confirm", t3Edge.ID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("confirm status = %d, want 200", rr.Code)
	}

	// Confirming the Tier-3 edge must NOT trigger autoInherit even though an eligible Tier-1 parent exists
	rows, err := database.Reader.ListNodeMetadata(ctx, child.ID)
	if err != nil {
		t.Fatalf("list child node metadata: %v", err)
	}
	for _, r := range rows {
		if r.Key == "EXIF:Make" {
			t.Errorf("child unexpectedly inherited EXIF:Make when confirming a Tier-3 edge")
		}
	}
}

func TestConfirmEdgeAutoInheritDisabled(t *testing.T) {
	t.Parallel()
	exiftoolPath := requireExiftoolAndFFmpeg(t)

	root := t.TempDir()
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	parentPath := filepath.Join(resolved, "parent.jpg")
	childPath := filepath.Join(resolved, "child.jpg")
	makeTaggedFixtureJPEG(t, exiftoolPath, parentPath, map[string]string{"EXIF:Make": "SONY"})
	makeTaggedFixtureJPEG(t, exiftoolPath, childPath, nil)

	path := filepath.Join(t.TempDir(), "confirm-disabled.db")
	database, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	var locID int64
	var parent, child sqlcgen.MediaNode
	var edge sqlcgen.MediaEdge
	ctx := context.Background()
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "confirm-disabled-loc", RootPath: resolved, Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		locID = loc.ID

		parentHash, parentSize, parentMtime := fastHashOf(t, parentPath)
		parent, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-dis-parent", StorageLocationID: locID, FilePath: parentPath, FileName: "parent.jpg",
			FileExt: "jpg", SizeBytes: parentSize, MtimeUnix: parentMtime, FastHash: &parentHash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: parent.ID, Source: "exiftool", Key: "EXIF:Make", Value: "SONY",
		}); err != nil {
			return err
		}

		childHash, childSize, childMtime := fastHashOf(t, childPath)
		child, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-dis-child", StorageLocationID: locID, FilePath: childPath, FileName: "child.jpg",
			FileExt: "jpg", SizeBytes: childSize, MtimeUnix: childMtime, FastHash: &childHash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}

		edge, err = q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: parent.ID, TargetNodeID: child.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 0.65, Tier: 2, Resolver: "stem", ReviewState: "NEEDS_REVIEW",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	guard := storage.NewGuard([]storage.Location{{ID: locID, Name: "confirm-disabled-loc", RootPath: resolved, Tier: "TIER2_EXPORTS", ReadOnly: false}})
	srv := New(Deps{
		Config: &config.Config{
			Agent:    config.Agent{},
			Metadata: config.Metadata{AutoInherit: false},
		},
		DB: database, Prober: probe.New(), Guard: guard,
		Engine: graph.NewEngine(database, nil), Hub: sse.New(), Version: "test",

		agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})

	rr := doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/edges/%d/confirm", edge.ID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("confirm status = %d, want 200", rr.Code)
	}

	rows, err := database.Reader.ListNodeMetadata(ctx, child.ID)
	if err != nil {
		t.Fatalf("list child node metadata: %v", err)
	}
	for _, r := range rows {
		if r.Key == "EXIF:Make" {
			t.Errorf("child should not have inherited EXIF:Make when AutoInherit is false")
		}
	}
}

// TestRejectEdgeRecomputesGraphStatus backs M3: rejecting a node's only
// AUTO_ACCEPTED edge must revert graph_status to UNLINKED, not leave it
// stuck at LINKED with nothing in the audit queue to explain why.
func TestRejectEdgeRecomputesGraphStatus(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	n1, n2 := seedTwoUnlinkedNodes(t, database)

	var edge sqlcgen.MediaEdge
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		edge, err = q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: n1.ID, TargetNodeID: n2.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 0.95, Tier: 1, Resolver: "test", ReviewState: "AUTO_ACCEPTED",
		})
		if err != nil {
			return err
		}
		// Simulate the graph engine having already set LINKED for this
		// AUTO_ACCEPTED edge, the state a real resolve pass would leave.
		return q.UpdateMediaNodeGraphStatus(ctx, sqlcgen.UpdateMediaNodeGraphStatusParams{ID: n2.ID, GraphStatus: "LINKED"})
	}); err != nil {
		t.Fatalf("seed edge: %v", err)
	}

	rr := doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/edges/%d/reject", edge.ID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("reject status = %d, want 200, body = %s", rr.Code, rr.Body.String())
	}

	after, err := database.Reader.GetMediaNodeByID(ctx, n2.ID)
	if err != nil {
		t.Fatalf("get target after reject: %v", err)
	}
	if after.GraphStatus != "UNLINKED" {
		t.Errorf("target graph_status after reject = %q, want UNLINKED (its only edge was just rejected)", after.GraphStatus)
	}
}

// TestRejectEdgeRecomputesGraphStatus_MixedEdges verifies that when a node
// has multiple parent candidate edges, rejecting one while another remains
// pending (NEEDS_REVIEW) recomputes graph_status to NEEDS_REVIEW (not UNLINKED).
func TestRejectEdgeRecomputesGraphStatus_MixedEdges(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	var loc sqlcgen.StorageLocation
	var n1, n2, n3 sqlcgen.MediaNode
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		loc, err = q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: t.Name(), RootPath: t.TempDir(), Tier: "TIER1_LOCAL_SCRATCH", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		n1, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-" + t.Name() + "-1", FilePath: "/p1-" + t.Name() + ".raw",
			FileName: "p1.raw", FileExt: "raw", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		n2, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-" + t.Name() + "-2", FilePath: "/target-" + t.Name() + ".jpg",
			FileName: "target.jpg", FileExt: "jpg", IndexingStatus: "INDEXED_FULL", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		n3, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-" + t.Name() + "-3", FilePath: "/p2-" + t.Name() + ".raw",
			FileName: "p2.raw", FileExt: "raw", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed nodes: %v", err)
	}

	var edge1, edge2 sqlcgen.MediaEdge
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		edge1, err = q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: n1.ID, TargetNodeID: n2.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 0.95, Tier: 1, Resolver: "test", ReviewState: "AUTO_ACCEPTED",
		})
		if err != nil {
			return err
		}
		edge2, err = q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: n3.ID, TargetNodeID: n2.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 0.60, Tier: 2, Resolver: "test", ReviewState: "NEEDS_REVIEW",
		})
		return err
	}); err != nil {
		t.Fatalf("seed edges: %v", err)
	}

	// Reject edge1 (the AUTO_ACCEPTED one). Edge2 is still pending (NEEDS_REVIEW).
	rr := doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/edges/%d/reject", edge1.ID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("reject status = %d, want 200, body = %s", rr.Code, rr.Body.String())
	}

	after, err := database.Reader.GetMediaNodeByID(ctx, n2.ID)
	if err != nil {
		t.Fatalf("get target after reject: %v", err)
	}
	if after.GraphStatus != "NEEDS_REVIEW" {
		t.Errorf("target graph_status after reject = %q, want NEEDS_REVIEW (edge2 is still pending review)", after.GraphStatus)
	}

	// 2. Reject edge2 as well: all parent candidate edges are now REJECTED -> graph_status reverts to UNLINKED.
	rr2 := doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/edges/%d/reject", edge2.ID), nil)
	if rr2.Code != http.StatusOK {
		t.Fatalf("reject edge2 status = %d, want 200, body = %s", rr2.Code, rr2.Body.String())
	}

	afterAllRejected, err := database.Reader.GetMediaNodeByID(ctx, n2.ID)
	if err != nil {
		t.Fatalf("get target after all rejected: %v", err)
	}
	if afterAllRejected.GraphStatus != "UNLINKED" {
		t.Errorf("target graph_status after all edges rejected = %q, want UNLINKED", afterAllRejected.GraphStatus)
	}
}

func TestStorageHealth(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	tmpDir := t.TempDir()
	invalidDir := filepath.Join(tmpDir, "nonexistent-mount-path")

	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc1, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "valid", RootPath: tmpDir, Tier: "TIER1_LOCAL_SCRATCH", ReadOnly: 0, Prunable: 1,
		})
		if err != nil {
			return err
		}
		loc2, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "invalid", RootPath: invalidDir, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: 1, Prunable: 0,
		})
		if err != nil {
			return err
		}
		_, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc1.ID, NodeUuid: "uuid-s1", FilePath: filepath.Join(tmpDir, "f1.raw"), FileName: "f1.raw", FileExt: ".raw", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		// A Tier-3 master without a full_hash: the hash backfill's backlog
		// under the default policy (the Tier-1 node above is not).
		_, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc2.ID, NodeUuid: "uuid-s2", FilePath: filepath.Join(invalidDir, "m1.raw"), FileName: "m1.raw", FileExt: ".raw", IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed storage health test data: %v", err)
	}

	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/storage-health", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/storage-health status = %d, want 200, body = %s", rr.Code, rr.Body.String())
	}

	var got struct {
		Locations []struct {
			Name            string  `json:"name"`
			NodeCount       int64   `json:"nodeCount"`
			TotalBytes      uint64  `json:"totalBytes"`
			IsDegraded      bool    `json:"isDegraded"`
			DegradedMessage *string `json:"degradedMessage"`
		} `json:"locations"`
		Queues struct {
			Hash struct {
				Capacity int `json:"capacity"`
			} `json:"hash"`
			RunningScanJobs     int64 `json:"runningScanJobs"`
			HashBackfillBacklog int64 `json:"hashBackfillBacklog"`
		} `json:"queues"`
	}

	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal storage health response: %v", err)
	}

	if got.Queues.HashBackfillBacklog != 1 {
		t.Errorf("got HashBackfillBacklog = %d, want 1 (the Tier-3 master without a full_hash)", got.Queues.HashBackfillBacklog)
	}

	if len(got.Locations) != 2 {
		t.Fatalf("got %d locations, want 2", len(got.Locations))
	}

	var validLoc, invalidLoc *struct {
		Name            string  `json:"name"`
		NodeCount       int64   `json:"nodeCount"`
		TotalBytes      uint64  `json:"totalBytes"`
		IsDegraded      bool    `json:"isDegraded"`
		DegradedMessage *string `json:"degradedMessage"`
	}

	for i := range got.Locations {
		switch got.Locations[i].Name {
		case "valid":
			validLoc = &got.Locations[i]
		case "invalid":
			invalidLoc = &got.Locations[i]
		}
	}

	if validLoc == nil || invalidLoc == nil {
		t.Fatalf("locations missing valid or invalid entry: %+v", got.Locations)
	}

	if validLoc.IsDegraded || validLoc.NodeCount != 1 || validLoc.TotalBytes == 0 {
		t.Errorf("valid location unexpected state: %+v", validLoc)
	}

	if !invalidLoc.IsDegraded || invalidLoc.DegradedMessage == nil {
		t.Errorf("invalid location should be degraded: %+v", invalidLoc)
	}

	if got.Queues.Hash.Capacity != 16 {
		t.Errorf("got queues.hash.capacity = %d, want 16", got.Queues.Hash.Capacity)
	}

	if got.Queues.RunningScanJobs != 0 {
		t.Errorf("got RunningScanJobs = %d, want 0", got.Queues.RunningScanJobs)
	}

	// Verify server with nil pool handles request cleanly
	nilPoolServer := New(Deps{DB: database, agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})
	rrNil := doJSON(t, nilPoolServer.Handler(), http.MethodGet, "/api/v1/storage-health", nil)
	if rrNil.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/storage-health nil pool status = %d, want 200", rrNil.Code)
	}
}

// TestStatfsWithTimeoutSucceedsOnFastPath is statfsWithTimeout's happy
// path: a real, existing directory with a generous timeout must behave
// exactly like a direct unix.Statfs call.
func TestStatfsWithTimeoutSucceedsOnFastPath(t *testing.T) {
	t.Parallel()
	stat, err := statfsWithTimeout(t.TempDir(), 5*time.Second)
	if err != nil {
		t.Fatalf("statfsWithTimeout: %v", err)
	}
	if stat.Blocks == 0 {
		t.Error("stat.Blocks = 0, want a real filesystem stat for an existing directory")
	}
}

// TestStatfsWithTimeoutReturnsErrorWhenExceeded backs M4: a hung NFS/SMB
// mount must degrade the location, not block the whole /api/v1/
// storage-health response indefinitely. Statfs itself can't be reproduced
// hanging in a portable unit test (it would need a genuinely wedged
// mount), so this uses statfsWithTimeoutFn to substitute a stub that
// blocks forever, forcing the timeout branch deterministically against a
// real, non-degenerate timeout -- an earlier version of this test raced a
// 1ns timeout against the real syscall instead, which was flaky in CI: a
// fast enough real Statfs call occasionally won that race, so the test
// would flip-flop between exercising the timeout branch and the success
// branch depending on runner load, not the code under test.
func TestStatfsWithTimeoutReturnsErrorWhenExceeded(t *testing.T) {
	t.Parallel()
	blockForever := func(_ string, _ *unix.Statfs_t) error {
		select {}
	}
	_, err := statfsWithTimeoutFn(blockForever, "/irrelevant", 20*time.Millisecond)
	if err == nil {
		t.Fatal("statfsWithTimeoutFn with a permanently-blocked syscall returned nil error, want a timeout error")
	}
	if !strings.Contains(err.Error(), "timed out") {
		t.Errorf("err = %q, want it to mention a timeout", err.Error())
	}
}

// TestProbeStorageLocationHealthBoundedByTimeout backs #149: handleStorageHealth
// probes each location's root path concurrently, so N simultaneously-hung
// mounts add ~statfsTimeout to the total latency instead of N*statfsTimeout.
// Each probe is the real statfsWithTimeoutFn wrapped around a stub syscall
// that blocks forever, forcing the timeout branch deterministically (the same
// technique TestStatfsWithTimeoutReturnsErrorWhenExceeded uses) -- with a real
// syscall the probe would resolve instantly and the test would pass trivially
// regardless of whether the probes run sequentially or in parallel.
// Asserts a wall-clock bound, so it stays serial (see the 400-node batch test).
func TestProbeStorageLocationHealthBoundedByTimeout(t *testing.T) {
	blockForever := func(_ string, _ *unix.Statfs_t) error {
		select {}
	}
	const timeout = 100 * time.Millisecond
	probe := func(path string) (unix.Statfs_t, error) {
		return statfsWithTimeoutFn(blockForever, path, timeout)
	}
	locations := make([]sqlcgen.StorageLocation, 4)
	for i := range locations {
		locations[i] = sqlcgen.StorageLocation{RootPath: "/irrelevant"}
	}
	dtos := make([]storageLocationHealthDTO, len(locations))
	start := time.Now()
	probeStorageLocationHealth(dtos, locations, probe)
	elapsed := time.Since(start)
	if elapsed >= 2*timeout {
		t.Errorf("probed %d hung locations in %v, want < 2*%v (concurrent, not sequential)", len(locations), elapsed, timeout)
	}
	for i := range dtos {
		if !dtos[i].IsDegraded || dtos[i].DegradedMessage == nil || !strings.Contains(*dtos[i].DegradedMessage, "timed out") {
			t.Errorf("dtos[%d]: IsDegraded=%v, DegradedMessage=%v, want degraded with the statfsWithTimeoutFn timeout message", i, dtos[i].IsDegraded, dtos[i].DegradedMessage)
		}
	}
}

func TestProbeStorageLocationHealthSkipsVirtualLocation(t *testing.T) {
	t.Parallel()
	locations := []sqlcgen.StorageLocation{
		{ID: 1, Name: "virtual-staging", RootPath: "/storage/staging", Tier: "TIER0_LOCAL_STAGING", IsVirtual: 1},
		{ID: 2, Name: "physical-exports", RootPath: "/storage/exports", Tier: "TIER2_EXPORTS", IsVirtual: 0},
	}
	dtos := make([]storageLocationHealthDTO, len(locations))

	probeCalled := make(map[string]bool)
	probe := func(path string) (unix.Statfs_t, error) {
		probeCalled[path] = true
		return unix.Statfs_t{
			Bsize:  4096,
			Blocks: 1000,
			Bfree:  400,
			Bavail: 300,
		}, nil
	}

	probeStorageLocationHealth(dtos, locations, probe)

	if probeCalled["/storage/staging"] {
		t.Errorf("probe was called for virtual location /storage/staging, want skipped")
	}
	if !probeCalled["/storage/exports"] {
		t.Errorf("probe was not called for physical location /storage/exports")
	}

	if !dtos[0].IsVirtual || dtos[0].IsDegraded {
		t.Errorf("dtos[0] (virtual): IsVirtual=%v, IsDegraded=%v, want IsVirtual=true, IsDegraded=false", dtos[0].IsVirtual, dtos[0].IsDegraded)
	}
	if dtos[1].IsVirtual || dtos[1].IsDegraded || dtos[1].TotalBytes != 1000*4096 {
		t.Errorf("dtos[1] (physical): got %+v, want TotalBytes=4096000", dtos[1])
	}
}

func TestFilteredAssetsAndFacets(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "scratch", RootPath: "/scratch", Tier: "TIER1_LOCAL_SCRATCH", ReadOnly: 0, Prunable: 1,
		})
		if err != nil {
			return err
		}
		_, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-c1", FilePath: "/scratch/c1.jpg", FileName: "c1.jpg", FileExt: ".jpg",
			IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			CameraMake: sql.NullString{String: "Sony", Valid: true}, CameraModel: sql.NullString{String: "Sony A7IV", Valid: true},
		})
		if err != nil {
			return err
		}
		_, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-c2", FilePath: "/scratch/c2.jpg", FileName: "c2.jpg", FileExt: ".jpg",
			IndexingStatus: "INDEXED_FULL", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
			CameraMake: sql.NullString{String: "Canon", Valid: true}, CameraModel: sql.NullString{String: "Canon R5", Valid: true},
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed test nodes: %v", err)
	}

	// 1. Facets endpoint
	rrFacets := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets/facets", nil)
	if rrFacets.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/assets/facets status = %d, want 200", rrFacets.Code)
	}
	var facets struct {
		CameraMakes  []string `json:"cameraMakes"`
		CameraModels []string `json:"cameraModels"`
	}
	if err := json.Unmarshal(rrFacets.Body.Bytes(), &facets); err != nil {
		t.Fatalf("unmarshal facets: %v", err)
	}
	if len(facets.CameraMakes) != 2 {
		t.Errorf("got %d camera makes %v, want 2", len(facets.CameraMakes), facets.CameraMakes)
	}
	if len(facets.CameraModels) != 2 {
		t.Errorf("got %d camera models %v, want 2", len(facets.CameraModels), facets.CameraModels)
	}

	// 2. Filtered assets: unlinkedOnly=true
	rrUnlinked := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets?unlinkedOnly=true", nil)
	if rrUnlinked.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/assets?unlinkedOnly=true status = %d, want 200", rrUnlinked.Code)
	}
	var unlinkedRes struct {
		Assets []assetDTO `json:"assets"`
		Total  int64      `json:"total"`
	}
	if err := json.Unmarshal(rrUnlinked.Body.Bytes(), &unlinkedRes); err != nil {
		t.Fatalf("unmarshal unlinked res: %v", err)
	}
	if len(unlinkedRes.Assets) != 1 || unlinkedRes.Total != 1 {
		t.Errorf("unlinked filter got %d assets (total %d), want 1", len(unlinkedRes.Assets), unlinkedRes.Total)
	}

	// 3. Filtered assets: cameraModel=Canon R5
	rrCamera := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets?cameraModel=Canon+R5", nil)
	if rrCamera.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/assets?cameraModel=Canon+R5 status = %d, want 200", rrCamera.Code)
	}
	var cameraRes struct {
		Assets []assetDTO `json:"assets"`
		Total  int64      `json:"total"`
	}
	if err := json.Unmarshal(rrCamera.Body.Bytes(), &cameraRes); err != nil {
		t.Fatalf("unmarshal camera res: %v", err)
	}
	if len(cameraRes.Assets) != 1 || cameraRes.Assets[0].CameraModel != "Canon R5" {
		t.Errorf("camera filter got %+v, want Canon R5", cameraRes.Assets)
	}

	// 4. Filtered assets: cameraMake=Sony
	rrMake := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets?cameraMake=Sony", nil)
	if rrMake.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/assets?cameraMake=Sony status = %d, want 200", rrMake.Code)
	}
	var makeRes struct {
		Assets []assetDTO `json:"assets"`
		Total  int64      `json:"total"`
	}
	if err := json.Unmarshal(rrMake.Body.Bytes(), &makeRes); err != nil {
		t.Fatalf("unmarshal make res: %v", err)
	}
	if len(makeRes.Assets) != 1 || makeRes.Assets[0].CameraMake != "Sony" {
		t.Errorf("cameraMake filter got %+v, want Sony", makeRes.Assets)
	}
}

func TestListAssetsExcludesArchivedFromTotalCount(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "test-loc", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		hash1 := "1111111111111111"
		_, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-active", StorageLocationID: loc.ID, FilePath: "/media/active.jpg",
			FileName: "active.jpg", FileExt: ".jpg", SizeBytes: 100, MtimeUnix: 1000, FastHash: &hash1,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		hash2 := "2222222222222222"
		_, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-archived", StorageLocationID: loc.ID, FilePath: "/media/archived.jpg",
			FileName: "archived.jpg", FileExt: ".jpg", SizeBytes: 100, MtimeUnix: 1000, FastHash: &hash2,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ARCHIVED",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/assets status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var res struct {
		Assets []assetDTO `json:"assets"`
		Total  int64      `json:"total"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(res.Assets) != 1 {
		t.Errorf("got %d assets, want 1", len(res.Assets))
	}
	if res.Total != 1 {
		t.Errorf("got total = %d, want 1 (archived node must be excluded from total)", res.Total)
	}
}

// TestListAssetsStructuredFilterHidesTrashedAndArchived pins that a
// structured filter (unlinkedOnly here, which also backs the nav badge)
// lists the same lifecycle states as the unfiltered path: ARCHIVED and
// TRASHED only when lifecycleState names them.
func TestListAssetsStructuredFilterHidesTrashedAndArchived(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "test-loc", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		for i, state := range []string{"ACTIVE", "MISSING", "ARCHIVED", "TRASHED", "TRASHED"} {
			hash := fmt.Sprintf("%016d", i+1)
			name := fmt.Sprintf("n%d.jpg", i)
			if _, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: fmt.Sprintf("uuid-%d", i), StorageLocationID: loc.ID, FilePath: "/media/" + name,
				FileName: name, FileExt: ".jpg", SizeBytes: 100, MtimeUnix: 1000, FastHash: &hash,
				IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: state,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	for _, tc := range []struct {
		query string
		want  int64
	}{
		{"/api/v1/assets", 2},
		{"/api/v1/assets?unlinkedOnly=true&limit=1", 2},
		{"/api/v1/assets?graphStatus=UNLINKED", 2},
		{"/api/v1/assets?lifecycleState=TRASHED", 2},
		{"/api/v1/assets?lifecycleState=TRASHED&unlinkedOnly=true", 2},
		{"/api/v1/assets?lifecycleState=ARCHIVED", 1},
		{"/api/v1/assets?lifecycleState=MISSING", 1},
	} {
		rr := doJSON(t, srv.Handler(), http.MethodGet, tc.query, nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, body = %s", tc.query, rr.Code, rr.Body.String())
		}
		var res struct {
			Total int64 `json:"total"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
			t.Fatalf("unmarshal %s: %v", tc.query, err)
		}
		if res.Total != tc.want {
			t.Errorf("GET %s total = %d, want %d", tc.query, res.Total, tc.want)
		}
	}
}

func TestListJobsFiltered(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "loc", RootPath: "/loc", Tier: "TIER1_LOCAL_SCRATCH", ReadOnly: 0, Prunable: 1,
		})
		if err != nil {
			return err
		}
		_, err = q.CreateScanJob(ctx, sqlcgen.CreateScanJobParams{
			StorageLocationID: sql.NullInt64{Int64: loc.ID, Valid: true}, Kind: "FULL_SCAN",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed scan job: %v", err)
	}

	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/jobs?kind=FULL_SCAN", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/jobs status = %d, want 200", rr.Code)
	}

	var res struct {
		Jobs  []scanJobDTO `json:"jobs"`
		Total int64        `json:"total"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal jobs res: %v", err)
	}

	if len(res.Jobs) != 1 || res.Total != 1 || res.Jobs[0].Kind != "FULL_SCAN" {
		t.Errorf("jobs filter got %+v (total %d), want 1 FULL_SCAN job", res.Jobs, res.Total)
	}
}

func toStr(v int64) string {
	return fmt.Sprintf("%d", v)
}

// serverWithGuard passes a bare &config.Config, not config.Load, so settings that
// default to on (immich.autoExport, metadata.autoInherit) are off here. Set what
// a test relies on.
func serverWithGuard(t *testing.T) (*Server, *db.DB, *storage.Guard, string, string, string) {
	t.Helper()
	root := t.TempDir()
	staging := filepath.Join(root, "staging")
	exports := filepath.Join(root, "exports")
	archive := filepath.Join(root, "archive")
	for _, d := range []string{staging, exports, archive} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	resStaging, _ := filepath.EvalSymlinks(staging)
	resExports, _ := filepath.EvalSymlinks(exports)
	resArchive, _ := filepath.EvalSymlinks(archive)

	dbPath := filepath.Join(root, "routes.db")
	database, err := db.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	ctx := context.Background()
	var loc1, loc2, loc3 sqlcgen.StorageLocation
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		loc1, err = q.UpsertStorageLocation(ctx, sqlcgen.UpsertStorageLocationParams{
			Name: "staging", RootPath: resStaging, Tier: "TIER0_LOCAL_STAGING", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		loc2, err = q.UpsertStorageLocation(ctx, sqlcgen.UpsertStorageLocationParams{
			Name: "exports", RootPath: resExports, Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		loc3, err = q.UpsertStorageLocation(ctx, sqlcgen.UpsertStorageLocationParams{
			Name: "archive", RootPath: resArchive, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: 1, Prunable: 0,
		})
		return err
	})
	if err != nil {
		t.Fatalf("upsert locations: %v", err)
	}

	guard := storage.NewGuard([]storage.Location{
		{ID: loc1.ID, Name: "staging", RootPath: resStaging, Tier: "TIER0_LOCAL_STAGING", ReadOnly: false},
		{ID: loc2.ID, Name: "exports", RootPath: resExports, Tier: "TIER2_EXPORTS", ReadOnly: false},
		{ID: loc3.ID, Name: "archive", RootPath: resArchive, Tier: "TIER3_MASTER_ARCHIVE", ReadOnly: true},
	})

	srv := New(Deps{
		Config:  &config.Config{Agent: config.Agent{}, Workers: config.Workers{PerceptualHash: true}},
		DB:      database,
		Guard:   guard,
		Prober:  probe.New(),
		Engine:  graph.NewEngine(database, nil),
		Hub:     sse.New(),
		Version: "test",

		agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})

	return srv, database, guard, resStaging, resExports, resArchive
}

func TestAgentHandshake_Success_And_Auth(t *testing.T) {
	t.Parallel()
	srv, database, _, _, _, _ := serverWithGuard(t)
	ctx := context.Background()

	// Enqueue and mark an event processed for agent-alpha
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		ev, err := q.EnqueueAgentEvent(ctx, sqlcgen.EnqueueAgentEventParams{
			EventUuid:   "018f0000-0000-7000-8000-000000000001",
			AgentID:     "test-device",
			EventType:   "EVENT_NODE_CREATED",
			PayloadJson: `{"filePath":"/test.raw"}`,
		})
		if err != nil {
			return err
		}
		return q.MarkAgentEventProcessed(ctx, ev.ID)
	})
	if err != nil {
		t.Fatalf("setup event: %v", err)
	}

	// 1. Missing auth header -> 401
	reqNoAuth := httptest.NewRequest(http.MethodPost, "/api/v1/agent/handshake", bytesOfJSON(t, map[string]string{
		"agentId": "test-device",
	}))
	reqNoAuth.Header.Set("Content-Type", "application/json")
	rrNoAuth := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rrNoAuth, reqNoAuth)
	if rrNoAuth.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 Unauthorized", rrNoAuth.Code)
	}

	// 2. Valid handshake request -> 200 OK with server version and acknowledged event
	reqAuth := httptest.NewRequest(http.MethodPost, "/api/v1/agent/handshake", bytesOfJSON(t, map[string]string{
		"agentId":       "test-device",
		"clientVersion": "0.1.0",
	}))
	reqAuth.Header.Set("Content-Type", "application/json")
	reqAuth.Header.Set("X-API-Key", routeTestAgentKey)
	rrAuth := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rrAuth, reqAuth)

	if rrAuth.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body = %s", rrAuth.Code, rrAuth.Body.String())
	}

	var res struct {
		OK                    bool   `json:"ok"`
		ServerVersion         string `json:"serverVersion"`
		ServerTimeUnix        int64  `json:"serverTimeUnix"`
		AcknowledgedEventUUID string `json:"acknowledgedEventUuid"`
		PendingEventsCount    int64  `json:"pendingEventsCount"`
	}
	if err := json.Unmarshal(rrAuth.Body.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal handshake response: %v", err)
	}

	if !res.OK || res.ServerVersion != "test" || res.AcknowledgedEventUUID != "018f0000-0000-7000-8000-000000000001" {
		t.Errorf("unexpected handshake response: %+v", res)
	}
}

// claimForTestDevice records the stub agent ("test-device") as the creator of
// nodes a test seeded directly, since devices may only rebase nodes they created.
func claimForTestDevice(t *testing.T, database *db.DB, nodeUUIDs ...string) {
	t.Helper()
	ctx := context.Background()
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		for _, u := range nodeUUIDs {
			if err := q.SetNodeCreator(ctx, sqlcgen.SetNodeCreatorParams{NodeUuid: u, AgentID: "test-device"}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("claim nodes for test device: %v", err)
	}
}

func TestAgentRebase_Known_And_Unknown_Nodes_And_Tier3_Safety(t *testing.T) {
	t.Parallel()
	srv, database, _, staging, exports, archive := serverWithGuard(t)
	ctx := context.Background()

	// Insert existing node on staging with an edge
	knownUUID := "018f0000-0000-7000-8000-000000000010"
	childUUID := "018f0000-0000-7000-8000-000000000011"
	stagingPath := filepath.Join(staging, "clip_orig.mov")

	var parentID, childID int64
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		p, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          knownUUID,
			StorageLocationID: 1,
			FilePath:          stagingPath,
			FileName:          "clip_orig.mov",
			LifecycleState:    "ACTIVE",
			GraphStatus:       "UNLINKED",
			IndexingStatus:    "INDEXED_SHALLOW",
		})
		if err != nil {
			return err
		}
		parentID = p.ID

		c, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          childUUID,
			StorageLocationID: 1,
			FilePath:          filepath.Join(staging, "clip_proxy.mov"),
			FileName:          "clip_proxy.mov",
			LifecycleState:    "ACTIVE",
			GraphStatus:       "UNLINKED",
			IndexingStatus:    "INDEXED_SHALLOW",
		})
		if err != nil {
			return err
		}
		childID = c.ID

		_, err = q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID:     parentID,
			TargetNodeID:     childID,
			RelationshipType: "PROXY_OF",
			Confidence:       1.0,
			Tier:             1,
			Resolver:         "manual",
			EvidenceJson:     "{}",
			ReviewState:      "AUTO_ACCEPTED",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed nodes & edge: %v", err)
	}
	claimForTestDevice(t, database, knownUUID, childUUID)

	// 1. Rebase known node from staging to exports -> preserves node ID and edges
	rebasedExportPath := filepath.Join(exports, "clip_final.mov")
	reqRebaseKnown := httptest.NewRequest(http.MethodPost, "/api/v1/agent/rebase", bytesOfJSON(t, map[string]any{
		"nodeUuid":   knownUUID,
		"targetPath": rebasedExportPath,
		"fileName":   "clip_final.mov",
	}))
	reqRebaseKnown.Header.Set("Content-Type", "application/json")
	reqRebaseKnown.Header.Set("X-API-Key", routeTestAgentKey)
	rrRebaseKnown := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rrRebaseKnown, reqRebaseKnown)

	if rrRebaseKnown.Code != http.StatusOK {
		t.Fatalf("rebase known status = %d, body = %s", rrRebaseKnown.Code, rrRebaseKnown.Body.String())
	}
	var outKnown struct {
		ID       int64  `json:"id"`
		NodeUUID string `json:"nodeUuid"`
		FilePath string `json:"filePath"`
		Status   string `json:"status"`
	}
	if err := json.Unmarshal(rrRebaseKnown.Body.Bytes(), &outKnown); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if outKnown.ID != parentID || outKnown.Status != "REBASED" || outKnown.FilePath != rebasedExportPath {
		t.Errorf("rebase known unexpected: %+v, want ID=%d status=REBASED", outKnown, parentID)
	}

	// Verify edges survived untouched
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		edges, err := q.ListEdgesBySource(ctx, parentID)
		if err != nil {
			return err
		}
		if len(edges) != 1 || edges[0].TargetNodeID != childID {
			t.Errorf("edges after rebase = %+v, want 1 edge to childID %d", edges, childID)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("check edges: %v", err)
	}

	// 2. Rebase unknown node -> creates new node (agent is source of truth)
	unknownUUID := "018f0000-0000-7000-8000-000000000099"
	unknownExportPath := filepath.Join(exports, "staged_offline.arw")
	reqRebaseUnknown := httptest.NewRequest(http.MethodPost, "/api/v1/agent/rebase", bytesOfJSON(t, map[string]any{
		"nodeUuid":   unknownUUID,
		"targetPath": unknownExportPath,
		"fileName":   "staged_offline.arw",
		"fileExt":    ".arw",
		"sizeBytes":  2048,
	}))
	reqRebaseUnknown.Header.Set("Content-Type", "application/json")
	reqRebaseUnknown.Header.Set("X-API-Key", routeTestAgentKey)
	rrRebaseUnknown := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rrRebaseUnknown, reqRebaseUnknown)

	if rrRebaseUnknown.Code != http.StatusOK {
		t.Fatalf("rebase unknown status = %d, body = %s", rrRebaseUnknown.Code, rrRebaseUnknown.Body.String())
	}
	var outUnknown struct {
		ID       int64  `json:"id"`
		NodeUUID string `json:"nodeUuid"`
		FilePath string `json:"filePath"`
		Status   string `json:"status"`
	}
	if err := json.Unmarshal(rrRebaseUnknown.Body.Bytes(), &outUnknown); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if outUnknown.Status != "CREATED" || outUnknown.NodeUUID != unknownUUID {
		t.Errorf("rebase unknown unexpected: %+v, want status=CREATED", outUnknown)
	}

	// 3. Rebase target resolving to Tier 3 (read-only archive) -> Refused!
	tier3Path := filepath.Join(archive, "forbidden.raw")
	reqTier3 := httptest.NewRequest(http.MethodPost, "/api/v1/agent/rebase", bytesOfJSON(t, map[string]any{
		"nodeUuid":   knownUUID,
		"targetPath": tier3Path,
	}))
	reqTier3.Header.Set("Content-Type", "application/json")
	reqTier3.Header.Set("X-API-Key", routeTestAgentKey)
	rrTier3 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rrTier3, reqTier3)

	if rrTier3.Code != http.StatusBadRequest {
		t.Fatalf("rebase to tier 3 status = %d, want 400 Bad Request", rrTier3.Code)
	}
}

// TestAgentRebase_Spec9Scenario_LocalStagingToCentralTier3 is the spec
// §9-named test issue #58 quoted but did not implement, resolved by issue
// #167: "path rebasing when an offline node's location changes from
// LOCAL_STAGING to CENTRAL_TIER3". Once the workstation agent has already
// copied the node's bytes into the archive, POST /api/v1/agent/rebase must
// succeed -- this call only records the new location in the database, it
// never writes to Tier 3 itself.
func TestAgentRebase_Spec9Scenario_LocalStagingToCentralTier3(t *testing.T) {
	t.Parallel()
	srv, database, _, staging, _, archive := serverWithGuard(t)
	ctx := context.Background()

	nodeUUID := "018f0000-0000-7000-8000-0000000000bb"
	stagingPath := filepath.Join(staging, "master.raw")
	var nodeID int64
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          nodeUUID,
			StorageLocationID: 1,
			FilePath:          stagingPath,
			FileName:          "master.raw",
			LifecycleState:    "ACTIVE",
			GraphStatus:       "UNLINKED",
			IndexingStatus:    "INDEXED_SHALLOW",
		})
		nodeID = n.ID
		return err
	})
	if err != nil {
		t.Fatalf("seed node: %v", err)
	}
	claimForTestDevice(t, database, nodeUUID)

	// The workstation agent has already copied the bytes into the archive.
	tier3Path := filepath.Join(archive, "master.raw")
	if err := os.WriteFile(tier3Path, []byte("archived bytes"), 0o644); err != nil {
		t.Fatalf("seed archived file: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/rebase", bytesOfJSON(t, map[string]any{
		"nodeUuid":   nodeUUID,
		"targetPath": tier3Path,
	}))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", routeTestAgentKey)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("rebase LOCAL_STAGING -> CENTRAL_TIER3 status = %d, want 200 OK, body = %s", rr.Code, rr.Body.String())
	}
	var out struct {
		ID       int64  `json:"id"`
		NodeUUID string `json:"nodeUuid"`
		FilePath string `json:"filePath"`
		Status   string `json:"status"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if out.ID != nodeID || out.Status != "REBASED" || out.FilePath != tier3Path {
		t.Errorf("rebase to Tier 3 unexpected: %+v, want ID=%d status=REBASED filePath=%q", out, nodeID, tier3Path)
	}

	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		node, err := q.GetMediaNodeByUUID(ctx, nodeUUID)
		if err != nil {
			return err
		}
		if node.FilePath != tier3Path {
			t.Errorf("node file_path = %q, want %q", node.FilePath, tier3Path)
		}
		if node.LifecycleState != "ACTIVE" {
			t.Errorf("node lifecycle_state = %q, want ACTIVE", node.LifecycleState)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("verify rebased node: %v", err)
	}
}

// seedSyncLocation creates a storage location for seeding nodes.
func seedSyncLocation(t *testing.T, database *db.DB) int64 {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	var locID int64
	err = database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name: "sync-loc", RootPath: root, Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		locID = loc.ID
		return err
	})
	if err != nil {
		t.Fatalf("seed location: %v", err)
	}
	return locID
}

// seedSyncState inserts a remote_sync_state row via UpsertRemoteSyncState (the
// only sanctioned row-creation path). Returns the upserted row.
func seedSyncState(t *testing.T, database *db.DB, nodeID int64, remote, status string, lastError string, lastAttemptAt int64) sqlcgen.RemoteSyncState {
	t.Helper()
	var row sqlcgen.RemoteSyncState
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var errStr sql.NullString
		if lastError != "" {
			errStr = sql.NullString{String: lastError, Valid: true}
		}
		var attempt sql.NullInt64
		if lastAttemptAt != 0 {
			attempt = sql.NullInt64{Int64: lastAttemptAt, Valid: true}
		}
		var err error
		row, err = q.UpsertRemoteSyncState(context.Background(), sqlcgen.UpsertRemoteSyncStateParams{
			NodeID: nodeID, Remote: remote, SyncStatus: status,
			RemoteAssetID: sql.NullString{}, LastError: errStr, LastAttemptAt: attempt,
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed sync state: %v", err)
	}
	return row
}

func TestAssetSyncStatus(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	locID := seedSyncLocation(t, database)
	node := seedInheritNode(t, database, locID, filepath.Join(t.TempDir(), "asset.jpg"), "uuid-sync-status")

	now := time.Now().Unix()
	seedSyncState(t, database, node.ID, "IMMICH", "PUSH_FAILED", "boom: 500", now)
	seedSyncState(t, database, node.ID, "GOOGLE_PHOTOS", "PUSHED", "", now)

	t.Run("returns both remotes with expected fields", func(t *testing.T) {
		rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets/"+fmt.Sprint(node.ID)+"/sync-status", nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
		}
		var got struct {
			Sync []syncStateDTO `json:"sync"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(got.Sync) != 2 {
			t.Fatalf("got %d sync rows, want 2: %+v", len(got.Sync), got.Sync)
		}
		byRemote := map[string]syncStateDTO{}
		for _, r := range got.Sync {
			byRemote[r.Remote] = r
		}
		immich, ok := byRemote["IMMICH"]
		if !ok {
			t.Fatalf("missing IMMICH row: %+v", byRemote)
		}
		if immich.SyncStatus != "PUSH_FAILED" {
			t.Errorf("IMMICH syncStatus = %q, want PUSH_FAILED", immich.SyncStatus)
		}
		if immich.LastError == nil || *immich.LastError != "boom: 500" {
			t.Errorf("IMMICH lastError = %v, want boom: 500", immich.LastError)
		}
		if immich.LastAttemptAt == nil || *immich.LastAttemptAt != now {
			t.Errorf("IMMICH lastAttemptAt = %v, want %d", immich.LastAttemptAt, now)
		}

		gp, ok := byRemote["GOOGLE_PHOTOS"]
		if !ok {
			t.Fatalf("missing GOOGLE_PHOTOS row: %+v", byRemote)
		}
		if gp.SyncStatus != "PUSHED" {
			t.Errorf("GOOGLE_PHOTOS syncStatus = %q, want PUSHED", gp.SyncStatus)
		}
		if gp.LastError != nil {
			t.Errorf("GOOGLE_PHOTOS lastError = %v, want nil", gp.LastError)
		}
	})

	t.Run("surfaces retryCount and exhausted once a row hits the retry bound", func(t *testing.T) {
		below := seedInheritNode(t, database, locID, filepath.Join(t.TempDir(), "below-bound.jpg"), "uuid-sync-status-below")
		atBound := seedInheritNode(t, database, locID, filepath.Join(t.TempDir(), "at-bound.jpg"), "uuid-sync-status-at-bound")
		seedSyncState(t, database, below.ID, "IMMICH", "PUSH_FAILED", "boom", now)
		seedSyncState(t, database, atBound.ID, "IMMICH", "PUSH_FAILED", "boom", now)

		markFailed := func(t *testing.T, nodeID int64, times int) {
			t.Helper()
			for i := 0; i < times; i++ {
				if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
					return q.MarkRemoteSyncStateFailed(context.Background(), sqlcgen.MarkRemoteSyncStateFailedParams{
						NodeID: nodeID, Remote: "IMMICH", LastError: sql.NullString{String: "boom", Valid: true},
					})
				}); err != nil {
					t.Fatalf("mark failed (%d): %v", i, err)
				}
			}
		}
		markFailed(t, below.ID, sync.DefaultMaxSyncRetries-1)
		markFailed(t, atBound.ID, sync.DefaultMaxSyncRetries)

		get := func(t *testing.T, nodeID int64) syncStateDTO {
			t.Helper()
			rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets/"+fmt.Sprint(nodeID)+"/sync-status", nil)
			if rr.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
			}
			var got struct {
				Sync []syncStateDTO `json:"sync"`
			}
			if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			for _, r := range got.Sync {
				if r.Remote == "IMMICH" {
					return r
				}
			}
			t.Fatalf("missing IMMICH row: %+v", got.Sync)
			return syncStateDTO{}
		}

		belowDTO := get(t, below.ID)
		if belowDTO.RetryCount != int64(sync.DefaultMaxSyncRetries-1) {
			t.Errorf("below-bound retryCount = %d, want %d", belowDTO.RetryCount, sync.DefaultMaxSyncRetries-1)
		}
		if belowDTO.Exhausted {
			t.Errorf("below-bound exhausted = true, want false")
		}

		atBoundDTO := get(t, atBound.ID)
		if atBoundDTO.RetryCount != int64(sync.DefaultMaxSyncRetries) {
			t.Errorf("at-bound retryCount = %d, want %d", atBoundDTO.RetryCount, sync.DefaultMaxSyncRetries)
		}
		if !atBoundDTO.Exhausted {
			t.Errorf("at-bound exhausted = false, want true")
		}
	})

	t.Run("unknown asset 404s", func(t *testing.T) {
		rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets/999999/sync-status", nil)
		if rr.Code != http.StatusNotFound {
			t.Errorf("status = %d, want 404", rr.Code)
		}
	})

	// Finding K: handleSyncRetry and handleInheritMetadata both 404 an
	// ARCHIVED node; handleAssetSyncStatus previously didn't, despite the
	// three handlers sitting adjacent.
	t.Run("ARCHIVED asset 404s", func(t *testing.T) {
		archived := seedInheritNode(t, database, locID, filepath.Join(t.TempDir(), "archived-status.jpg"), "uuid-sync-status-archived")
		if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			return q.ArchiveMediaNode(context.Background(), archived.ID)
		}); err != nil {
			t.Fatalf("archive node: %v", err)
		}
		rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets/"+fmt.Sprint(archived.ID)+"/sync-status", nil)
		if rr.Code != http.StatusNotFound {
			t.Errorf("status = %d, want 404 for ARCHIVED node", rr.Code)
		}
	})
}

func TestSyncRetryRequeuesFailed(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	locID := seedSyncLocation(t, database)
	node := seedInheritNode(t, database, locID, filepath.Join(t.TempDir(), "retry.jpg"), "uuid-sync-retry")

	now := time.Now().Unix()
	seedSyncState(t, database, node.ID, "IMMICH", "PUSH_FAILED", "boom: 500", now)
	seedSyncState(t, database, node.ID, "GOOGLE_PHOTOS", "PUSHED", "", now)

	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/"+fmt.Sprint(node.ID)+"/sync/retry", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var out struct {
		Requeued int64 `json:"requeued"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if out.Requeued != 1 {
		t.Errorf("requeued = %d, want 1 (only the PUSH_FAILED row)", out.Requeued)
	}

	rows, err := database.Reader.ListRemoteSyncStateByNode(context.Background(), node.ID)
	if err != nil {
		t.Fatalf("list sync state: %v", err)
	}
	byRemote := map[string]sqlcgen.RemoteSyncState{}
	for _, r := range rows {
		byRemote[r.Remote] = r
	}
	immich, ok := byRemote["IMMICH"]
	if !ok {
		t.Fatalf("missing IMMICH row after retry: %+v", byRemote)
	}
	if immich.SyncStatus != "PENDING_CLOUD_PUSH" {
		t.Errorf("IMMICH syncStatus after retry = %q, want PENDING_CLOUD_PUSH", immich.SyncStatus)
	}
	if immich.LastError.Valid {
		t.Errorf("IMMICH lastError after retry = %q, want cleared", immich.LastError.String)
	}
	if gp, ok := byRemote["GOOGLE_PHOTOS"]; !ok || gp.SyncStatus != "PUSHED" {
		t.Errorf("GOOGLE_PHOTOS should stay PUSHED and uncounted: %+v", gp)
	}
}

// TestSyncRetryResetsRetryCount covers the gap an independent review of #200
// found: a manual retry must restore a full automatic-retry budget, not just
// buy one more attempt before immediately re-hitting
// ResetRemoteSyncStateFailed's bound on the very next failure.
func TestSyncRetryResetsRetryCount(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	locID := seedSyncLocation(t, database)
	node := seedInheritNode(t, database, locID, filepath.Join(t.TempDir(), "retry-count.jpg"), "uuid-sync-retry-count")

	now := time.Now().Unix()
	seedSyncState(t, database, node.ID, "IMMICH", "PUSH_FAILED", "boom", now)
	// Drive retry_count above 0 via the real failure transition, mirroring
	// internal/sync's own tests -- not a direct column poke.
	for i := 0; i < 3; i++ {
		if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			return q.MarkRemoteSyncStateFailed(context.Background(), sqlcgen.MarkRemoteSyncStateFailedParams{
				NodeID: node.ID, Remote: "IMMICH", LastError: sql.NullString{String: "boom", Valid: true},
			})
		}); err != nil {
			t.Fatalf("mark failed (%d): %v", i, err)
		}
	}
	before, err := database.Reader.GetRemoteSyncState(context.Background(), sqlcgen.GetRemoteSyncStateParams{NodeID: node.ID, Remote: "IMMICH"})
	if err != nil {
		t.Fatalf("get before retry: %v", err)
	}
	if before.RetryCount != 3 {
		t.Fatalf("test setup: retry_count = %d, want 3", before.RetryCount)
	}

	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/"+fmt.Sprint(node.ID)+"/sync/retry", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}

	after, err := database.Reader.GetRemoteSyncState(context.Background(), sqlcgen.GetRemoteSyncStateParams{NodeID: node.ID, Remote: "IMMICH"})
	if err != nil {
		t.Fatalf("get after retry: %v", err)
	}
	if after.RetryCount != 0 {
		t.Errorf("retry_count after manual retry = %d, want 0 (operator's fix must restore a full retry budget)", after.RetryCount)
	}
	if after.SyncStatus != "PENDING_CLOUD_PUSH" {
		t.Errorf("sync_status after manual retry = %q, want PENDING_CLOUD_PUSH", after.SyncStatus)
	}
}

// TestSyncRetryLeavesLastAttemptAtUntouched covers finding K: a manual retry
// must not bump last_attempt_at, or ListRemoteSyncStateByStatus's
// oldest-attempt-first claim ordering sends the row an operator just
// explicitly asked to retry to the BACK of the queue -- behind every row the
// automatic ResetRemoteSyncStateFailed recovery already reset (which leaves
// last_attempt_at alone). This is the property that makes the two retry
// paths for the same transition agree.
func TestSyncRetryLeavesLastAttemptAtUntouched(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	locID := seedSyncLocation(t, database)
	node := seedInheritNode(t, database, locID, filepath.Join(t.TempDir(), "retry-attempt-at.jpg"), "uuid-sync-retry-attempt-at")

	oldAttempt := time.Now().Add(-1 * time.Hour).Unix()
	seedSyncState(t, database, node.ID, "IMMICH", "PUSH_FAILED", "boom", oldAttempt)

	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/"+fmt.Sprint(node.ID)+"/sync/retry", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}

	after, err := database.Reader.GetRemoteSyncState(context.Background(), sqlcgen.GetRemoteSyncStateParams{NodeID: node.ID, Remote: "IMMICH"})
	if err != nil {
		t.Fatalf("get after retry: %v", err)
	}
	if !after.LastAttemptAt.Valid || after.LastAttemptAt.Int64 != oldAttempt {
		t.Errorf("last_attempt_at after manual retry = %+v, want unchanged at %d -- a manual retry must claim promptly, not sort behind rows the automatic recovery already reset",
			after.LastAttemptAt, oldAttempt)
	}
	if after.SyncStatus != "PENDING_CLOUD_PUSH" {
		t.Errorf("sync_status after manual retry = %q, want PENDING_CLOUD_PUSH", after.SyncStatus)
	}
}

func TestSyncRetrySkipsInFlightAndQueued(t *testing.T) {
	t.Parallel()
	// A PUSHING (in-flight) or PENDING_CLOUD_PUSH (already queued) row must
	// never be regressed by a manual retry -- only PUSH_FAILED rows are
	// re-claimed. The remote CHECK constraint allows only IMMICH /
	// GOOGLE_PHOTOS, so use a separate node to hold these statuses.
	srv, database := fullTestServer(t)
	locID := seedSyncLocation(t, database)
	node := seedInheritNode(t, database, locID, filepath.Join(t.TempDir(), "inflight.jpg"), "uuid-sync-inflight")

	now := time.Now().Unix()
	seedSyncState(t, database, node.ID, "IMMICH", "PUSHING", "", now)
	seedSyncState(t, database, node.ID, "GOOGLE_PHOTOS", "PENDING_CLOUD_PUSH", "", now)

	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/"+fmt.Sprint(node.ID)+"/sync/retry", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var out struct {
		Requeued int64 `json:"requeued"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if out.Requeued != 0 {
		t.Errorf("requeued = %d, want 0 (PUSHING/PENDING rows are never re-claimed)", out.Requeued)
	}

	rows, err := database.Reader.ListRemoteSyncStateByNode(context.Background(), node.ID)
	if err != nil {
		t.Fatalf("list sync state: %v", err)
	}
	byRemote := map[string]sqlcgen.RemoteSyncState{}
	for _, r := range rows {
		byRemote[r.Remote] = r
	}
	if imm, ok := byRemote["IMMICH"]; !ok || imm.SyncStatus != "PUSHING" {
		t.Errorf("IMMICH should stay PUSHING (in flight): %+v", imm)
	}
	if gp, ok := byRemote["GOOGLE_PHOTOS"]; !ok || gp.SyncStatus != "PENDING_CLOUD_PUSH" {
		t.Errorf("GOOGLE_PHOTOS should stay PENDING_CLOUD_PUSH (already queued): %+v", gp)
	}
}

func TestSyncRetryArchived404(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	locID := seedSyncLocation(t, database)
	node := seedInheritNode(t, database, locID, filepath.Join(t.TempDir(), "archived.jpg"), "uuid-sync-archived")
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		return q.ArchiveMediaNode(context.Background(), node.ID)
	})
	if err != nil {
		t.Fatalf("archive node: %v", err)
	}

	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/"+fmt.Sprint(node.ID)+"/sync/retry", nil)
	if rr.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404 for ARCHIVED node", rr.Code)
	}
}

func TestSyncRetryNoRowsRequeuesZero(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	locID := seedSyncLocation(t, database)
	node := seedInheritNode(t, database, locID, filepath.Join(t.TempDir(), "norows.jpg"), "uuid-sync-norows")

	rr := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/assets/"+fmt.Sprint(node.ID)+"/sync/retry", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var out struct {
		Requeued int64 `json:"requeued"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if out.Requeued != 0 {
		t.Errorf("requeued = %d, want 0 for a node with no remote_sync_state rows", out.Requeued)
	}

	rrGet := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/assets/"+fmt.Sprint(node.ID)+"/sync-status", nil)
	if rrGet.Code != http.StatusOK {
		t.Fatalf("sync-status status = %d, body = %s", rrGet.Code, rrGet.Body.String())
	}
	var got struct {
		Sync []syncStateDTO `json:"sync"`
	}
	if err := json.Unmarshal(rrGet.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Sync == nil || len(got.Sync) != 0 {
		t.Errorf("sync array = %+v, want empty", got.Sync)
	}
}

func TestSyncRetryRequiresAdmin(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	srv.cfg().Authz.Groups = []string{"dam-admins"}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/assets/1/sync/retry", bytes.NewBufferString("{}"))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Authentik-Username", "alice")
	req.Header.Set("X-Authentik-Groups", "dam-users")
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403 for non-admin on sync/retry", rr.Code)
	}
}

func TestPickWinningParentTieBreaksByID(t *testing.T) {
	t.Parallel()
	edges := []sqlcgen.MediaEdge{
		{ID: 5, Confidence: 0.9, ReviewState: "AUTO_ACCEPTED", RelationshipType: "DERIVED_FROM"},
		{ID: 3, Confidence: 0.9, ReviewState: "CONFIRMED", RelationshipType: "DERIVED_FROM"},
		{ID: 7, Confidence: 0.9, ReviewState: "REJECTED", RelationshipType: "DERIVED_FROM"},
		{ID: 9, Confidence: 0.9, ReviewState: "NEEDS_REVIEW", RelationshipType: "DERIVED_FROM"},
		{ID: 2, Confidence: 0.99, ReviewState: "REJECTED", RelationshipType: "DERIVED_FROM"},
	}

	got := pickWinningParent(edges)
	if got == nil {
		t.Fatal("pickWinningParent = nil, want the lowest-ID eligible edge")
	}
	if got.ID != 3 {
		t.Errorf("winning edge id = %d, want 3 (id 2's 0.99 REJECTED edge must be excluded by the review_state filter, not the tie-break)", got.ID)
	}
	if got.ReviewState != "CONFIRMED" {
		t.Errorf("winning review state = %q, want CONFIRMED", got.ReviewState)
	}

	edges = append(edges, sqlcgen.MediaEdge{ID: 1, Confidence: 0.95, ReviewState: "AUTO_ACCEPTED", RelationshipType: "DERIVED_FROM"})
	got = pickWinningParent(edges)
	if got == nil {
		t.Fatal("pickWinningParent = nil, want the higher-confidence edge")
	}
	if got.ID != 1 {
		t.Errorf("winning edge id = %d, want 1 (higher confidence beats the tie-break)", got.ID)
	}
}

// TestPickWinningParentExcludesIneligibleCandidates covers findings B: a
// Tier-3 (heuristic) edge and a DUPLICATE_OF/PROJECT_SIDECAR edge are never
// eligible identity sources, regardless of confidence -- and a lower-
// confidence valid Tier-1/2 ancestry edge must win over them, not be
// shadowed by them.
func TestPickWinningParentExcludesIneligibleCandidates(t *testing.T) {
	t.Parallel()
	t.Run("tier-3 alone is not eligible", func(t *testing.T) {
		edges := []sqlcgen.MediaEdge{
			{ID: 1, Confidence: 0.99, ReviewState: "AUTO_ACCEPTED", RelationshipType: "DERIVED_FROM", Tier: 3},
		}
		if got := pickWinningParent(edges); got != nil {
			t.Errorf("pickWinningParent = %+v, want nil (Tier-3 is never an identity source)", got)
		}
		if !hasResolvedButIneligibleParent(edges) {
			t.Error("hasResolvedButIneligibleParent = false, want true")
		}
	})

	t.Run("DUPLICATE_OF alone is not eligible", func(t *testing.T) {
		edges := []sqlcgen.MediaEdge{
			{ID: 1, Confidence: 1.0, ReviewState: "CONFIRMED", RelationshipType: "DUPLICATE_OF", Tier: 1},
		}
		if got := pickWinningParent(edges); got != nil {
			t.Errorf("pickWinningParent = %+v, want nil (a duplicate is not ancestry)", got)
		}
		if !hasResolvedButIneligibleParent(edges) {
			t.Error("hasResolvedButIneligibleParent = false, want true")
		}
	})

	t.Run("PROJECT_SIDECAR alone is not eligible", func(t *testing.T) {
		edges := []sqlcgen.MediaEdge{
			{ID: 1, Confidence: 1.0, ReviewState: "AUTO_ACCEPTED", RelationshipType: "PROJECT_SIDECAR", Tier: 1},
		}
		if got := pickWinningParent(edges); got != nil {
			t.Errorf("pickWinningParent = %+v, want nil", got)
		}
	})

	t.Run("a lower-confidence valid parent wins over a higher-confidence Tier-3 edge", func(t *testing.T) {
		edges := []sqlcgen.MediaEdge{
			{ID: 1, Confidence: 0.99, ReviewState: "AUTO_ACCEPTED", RelationshipType: "DERIVED_FROM", Tier: 3},
			{ID: 2, Confidence: 0.70, ReviewState: "AUTO_ACCEPTED", RelationshipType: "DERIVED_FROM", Tier: 2},
		}
		got := pickWinningParent(edges)
		if got == nil {
			t.Fatal("pickWinningParent = nil, want edge 2 (the Tier-3 edge must not shadow the valid one)")
		}
		if got.ID != 2 {
			t.Errorf("winning edge id = %d, want 2", got.ID)
		}
	})

	t.Run("no edges at all is distinct from a resolved-but-ineligible edge", func(t *testing.T) {
		if hasResolvedButIneligibleParent(nil) {
			t.Error("hasResolvedButIneligibleParent(nil) = true, want false")
		}
	})
}

func TestAgentRebase_RefusesArchivedNode(t *testing.T) {
	t.Parallel()
	srv, database, _, staging, exports, _ := serverWithGuard(t)
	ctx := context.Background()

	archivedUUID := "018f0000-0000-7000-8000-0000000000aa"
	originalPath := filepath.Join(staging, "old_version.mov")
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          archivedUUID,
			StorageLocationID: 1,
			FilePath:          originalPath,
			FileName:          "old_version.mov",
			LifecycleState:    "ACTIVE",
			GraphStatus:       "UNLINKED",
			IndexingStatus:    "INDEXED_SHALLOW",
		})
		if err != nil {
			return err
		}
		return q.ArchiveMediaNode(ctx, n.ID)
	})
	if err != nil {
		t.Fatalf("seed archived node: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/rebase", bytesOfJSON(t, map[string]any{
		"nodeUuid":   archivedUUID,
		"targetPath": filepath.Join(exports, "resurrected.mov"),
	}))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", routeTestAgentKey)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusNotFound {
		t.Fatalf("rebase of archived node status = %d, want 404 Not Found, body = %s", rr.Code, rr.Body.String())
	}

	// The row must be untouched: still ARCHIVED, still at its original path.
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		node, err := q.GetMediaNodeByUUID(ctx, archivedUUID)
		if err != nil {
			return err
		}
		if node.LifecycleState != "ARCHIVED" {
			t.Errorf("archived node lifecycle_state = %q, want ARCHIVED", node.LifecycleState)
		}
		if node.FilePath != originalPath {
			t.Errorf("archived node file_path = %q, want unchanged %q", node.FilePath, originalPath)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("verify archived node untouched: %v", err)
	}
}

// TestAgentRebase_NonTier3ReadOnlyRefusedEvenWithFile is handleAgentRebase's
// half of the same scoping guarantee covered on the drainer side by
// TestDrainer_NonTier3ReadOnlyStaysRefusedEvenWithFile (issue #167): the
// file-already-present exemption applies only to TIER3_MASTER_ARCHIVE, not
// to read-only locations in general, even when the target file genuinely
// exists.
func TestAgentRebase_NonTier3ReadOnlyRefusedEvenWithFile(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	staging := filepath.Join(root, "staging")
	roDir := filepath.Join(root, "readonly-import")
	for _, d := range []string{staging, roDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	resStaging, _ := filepath.EvalSymlinks(staging)
	resRoDir, _ := filepath.EvalSymlinks(roDir)

	dbPath := filepath.Join(root, "routes.db")
	database, err := db.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	ctx := context.Background()
	var stagingLoc, roLoc sqlcgen.StorageLocation
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		stagingLoc, err = q.UpsertStorageLocation(ctx, sqlcgen.UpsertStorageLocationParams{
			Name: "staging", RootPath: resStaging, Tier: "TIER0_LOCAL_STAGING", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		roLoc, err = q.UpsertStorageLocation(ctx, sqlcgen.UpsertStorageLocationParams{
			Name: "readonly_import", RootPath: resRoDir, Tier: "TIER2_EXPORTS", ReadOnly: 1, Prunable: 0,
		})
		return err
	})
	if err != nil {
		t.Fatalf("upsert locations: %v", err)
	}

	guard := storage.NewGuard([]storage.Location{
		{ID: stagingLoc.ID, Name: "staging", RootPath: resStaging, Tier: "TIER0_LOCAL_STAGING", ReadOnly: false},
		{ID: roLoc.ID, Name: "readonly_import", RootPath: resRoDir, Tier: "TIER2_EXPORTS", ReadOnly: true},
	})
	srv := New(Deps{
		Config:  &config.Config{Agent: config.Agent{}, Workers: config.Workers{PerceptualHash: true}},
		DB:      database,
		Guard:   guard,
		Prober:  probe.New(),
		Engine:  graph.NewEngine(database, nil),
		Hub:     sse.New(),
		Version: "test",

		agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})

	nodeUUID := "018f0000-0000-7000-8000-0000000000cc"
	originalPath := filepath.Join(resStaging, "orig.raw")
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          nodeUUID,
			StorageLocationID: stagingLoc.ID,
			FilePath:          originalPath,
			FileName:          "orig.raw",
			LifecycleState:    "ACTIVE",
			GraphStatus:       "UNLINKED",
			IndexingStatus:    "INDEXED_SHALLOW",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed node: %v", err)
	}

	// The file genuinely exists at the read-only target -- must still be
	// refused, unlike the Tier-3 case.
	targetPath := filepath.Join(resRoDir, "already_here.raw")
	if err := os.WriteFile(targetPath, []byte("bytes"), 0o644); err != nil {
		t.Fatalf("seed existing file: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/rebase", bytesOfJSON(t, map[string]any{
		"nodeUuid":   nodeUUID,
		"targetPath": targetPath,
	}))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", routeTestAgentKey)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("rebase to non-Tier3 read-only location with existing file status = %d, want 400 Bad Request, body = %s", rr.Code, rr.Body.String())
	}

	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		node, err := q.GetMediaNodeByUUID(ctx, nodeUUID)
		if err != nil {
			return err
		}
		if node.FilePath != originalPath {
			t.Errorf("node file_path = %q, want unchanged %q -- refused rebase must not take effect", node.FilePath, originalPath)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("verify node untouched: %v", err)
	}
}

func TestAgentNodeStatus_MissingKey_Unauthorized(t *testing.T) {
	t.Parallel()
	srv, _, _, _, _, _ := serverWithGuard(t)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/node-status", bytesOfJSON(t, map[string]any{
		"nodeUuids": []string{"018f0000-0000-7000-8000-000000000001"},
	}))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 Unauthorized", rr.Code)
	}
}

func TestAgentNodeStatus_EmptyAndOversizedBatch_BadRequest(t *testing.T) {
	t.Parallel()
	srv, _, _, _, _, _ := serverWithGuard(t)

	// Empty batch -> 400
	reqEmpty := httptest.NewRequest(http.MethodPost, "/api/v1/agent/node-status", bytesOfJSON(t, map[string]any{
		"nodeUuids": []string{},
	}))
	reqEmpty.Header.Set("Content-Type", "application/json")
	reqEmpty.Header.Set("X-API-Key", routeTestAgentKey)
	rrEmpty := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rrEmpty, reqEmpty)
	if rrEmpty.Code != http.StatusBadRequest {
		t.Fatalf("empty batch status = %d, want 400", rrEmpty.Code)
	}

	// Over the 400-item cap -> 400
	uuids := make([]string, 401)
	for i := range uuids {
		uuids[i] = fmt.Sprintf("018f0000-0000-7000-8000-%012d", i)
	}
	reqBig := httptest.NewRequest(http.MethodPost, "/api/v1/agent/node-status", bytesOfJSON(t, map[string]any{
		"nodeUuids": uuids,
	}))
	reqBig.Header.Set("Content-Type", "application/json")
	reqBig.Header.Set("X-API-Key", routeTestAgentKey)
	rrBig := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rrBig, reqBig)
	if rrBig.Code != http.StatusBadRequest {
		t.Fatalf("oversized batch status = %d, want 400", rrBig.Code)
	}
}

// TestAgentNodeStatus_ReportsLifecycleAndVerification is the core contract
// test for the new POST /api/v1/agent/node-status endpoint: it's the first
// agent-reachable read endpoint (every other /api/v1/agent/* route is
// POST-only and write-oriented), and it exists so an agent can decide
// whether its own local-edit mirror of an already-archived file is safe to
// delete. Four nodes, one call, covering every branch a caller needs to
// distinguish.
func TestAgentNodeStatus_ReportsLifecycleAndVerification(t *testing.T) {
	t.Parallel()
	srv, database, _, staging, _, archive := serverWithGuard(t)
	ctx := context.Background()

	verifiedUUID := "018f0000-0000-7000-8000-0000000000a1"
	unverifiedUUID := "018f0000-0000-7000-8000-0000000000a2"
	archivedLifecycleUUID := "018f0000-0000-7000-8000-0000000000a3"
	unknownUUID := "018f0000-0000-7000-8000-0000000000a4"

	fullHash := strings.Repeat("ab", 32) // 64 hex chars, matching the CHECK constraint

	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		// 1. Live, on the Tier-3 archive location, hash verified -> the
		// exact predicate ListPrunableNodes uses to authorize a purge.
		verified, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          verifiedUUID,
			StorageLocationID: 3, // archive, see serverWithGuard
			FilePath:          filepath.Join(archive, "verified.mov"),
			FileName:          "verified.mov",
			FullHash:          &fullHash,
			LifecycleState:    "ACTIVE",
			GraphStatus:       "UNLINKED",
			IndexingStatus:    "INDEXED_SHALLOW",
		})
		if err != nil {
			return err
		}
		// Server-computed (#505): only such a hash reports verified.
		if err := db.RecordFullHashSource(ctx, q, verified.ID, &fullHash, db.HashSourceServer); err != nil {
			return err
		}

		// 2. Live, on staging (not yet rebased to Tier 3), full_hash never
		// populated -- must report Verified=false.
		if _, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          unverifiedUUID,
			StorageLocationID: 1, // staging
			FilePath:          filepath.Join(staging, "unverified.mov"),
			FileName:          "unverified.mov",
			LifecycleState:    "ACTIVE",
			GraphStatus:       "UNLINKED",
			IndexingStatus:    "INDEXED_SHALLOW",
		}); err != nil {
			return err
		}

		// 3. Found, no full_hash at all (the schema's own length CHECK makes
		// writing anything shorter than 64 hex chars structurally
		// impossible -- see AGENTS.md), lifecycle ARCHIVED (superseded) --
		// must report Found=true, LifecycleState=ARCHIVED, Verified=false.
		_, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          archivedLifecycleUUID,
			StorageLocationID: 3,
			FilePath:          filepath.Join(archive, "superseded.mov"),
			FileName:          "superseded.mov",
			LifecycleState:    "ARCHIVED",
			GraphStatus:       "UNLINKED",
			IndexingStatus:    "INDEXED_SHALLOW",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed nodes: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/node-status", bytesOfJSON(t, map[string]any{
		"nodeUuids": []string{verifiedUUID, unverifiedUUID, archivedLifecycleUUID, unknownUUID},
	}))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", routeTestAgentKey)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body = %s", rr.Code, rr.Body.String())
	}

	var res struct {
		Statuses []struct {
			NodeUUID       string `json:"nodeUuid"`
			Found          bool   `json:"found"`
			LifecycleState string `json:"lifecycleState"`
			Tier           string `json:"tier"`
			Verified       bool   `json:"verified"`
		} `json:"statuses"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(res.Statuses) != 4 {
		t.Fatalf("got %d statuses, want 4", len(res.Statuses))
	}

	byUUID := make(map[string]struct {
		NodeUUID       string `json:"nodeUuid"`
		Found          bool   `json:"found"`
		LifecycleState string `json:"lifecycleState"`
		Tier           string `json:"tier"`
		Verified       bool   `json:"verified"`
	})
	for _, s := range res.Statuses {
		byUUID[s.NodeUUID] = s
	}

	if v := byUUID[verifiedUUID]; !v.Found || !v.Verified || v.LifecycleState != "ACTIVE" || v.Tier != "TIER3_MASTER_ARCHIVE" {
		t.Errorf("verified node status = %+v, want found+verified ACTIVE on TIER3_MASTER_ARCHIVE", v)
	}
	if v := byUUID[unverifiedUUID]; !v.Found || v.Verified || v.LifecycleState != "ACTIVE" {
		t.Errorf("unverified node status = %+v, want found, not verified, ACTIVE", v)
	}
	if v := byUUID[archivedLifecycleUUID]; !v.Found || v.Verified || v.LifecycleState != "ARCHIVED" {
		t.Errorf("archived-lifecycle node status = %+v, want found, not verified (no hash), ARCHIVED", v)
	}
	if v := byUUID[unknownUUID]; v.Found {
		t.Errorf("unknown node status = %+v, want Found=false", v)
	}
}

// TestAgentNodeStatus_400NodeBatch_Performance backs #366: tests that querying
// a full batch of 400 node UUIDs completes well under 100ms using the bulk query.
// Asserts a wall-clock budget, so it stays serial: parallel tests would
// compete for CPU and make it flaky.
func TestAgentNodeStatus_400NodeBatch_Performance(t *testing.T) {
	srv, database, _, _, _, archive := serverWithGuard(t)
	ctx := context.Background()

	uuids := make([]string, 400)

	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		for i := range uuids {
			uuids[i] = fmt.Sprintf("018f0000-0000-7000-8000-%012d", i+1)
			fullHash := fmt.Sprintf("%064x", i+1)
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          uuids[i],
				StorageLocationID: 3, // archive
				FilePath:          filepath.Join(archive, fmt.Sprintf("node-%04d.mov", i+1)),
				FileName:          fmt.Sprintf("node-%04d.mov", i+1),
				FullHash:          &fullHash,
				LifecycleState:    "ACTIVE",
				GraphStatus:       "UNLINKED",
				IndexingStatus:    "INDEXED_SHALLOW",
			})
			if err != nil {
				return err
			}
			if err := db.RecordFullHashSource(ctx, q, n.ID, &fullHash, db.HashSourceServer); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed 400 nodes: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/node-status", bytesOfJSON(t, map[string]any{
		"nodeUuids": uuids,
	}))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", routeTestAgentKey)

	start := time.Now()
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	elapsed := time.Since(start)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body = %s", rr.Code, rr.Body.String())
	}
	if elapsed > 100*time.Millisecond {
		t.Errorf("400-node batch took %v, want <100ms", elapsed)
	}

	var res struct {
		Statuses []AgentNodeStatusEntry `json:"statuses"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(res.Statuses) != 400 {
		t.Fatalf("got %d statuses, want 400", len(res.Statuses))
	}
	for i, entry := range res.Statuses {
		if entry.NodeUUID != uuids[i] {
			t.Errorf("[%d] NodeUUID = %q, want %q", i, entry.NodeUUID, uuids[i])
		}
		if !entry.Found || !entry.Verified || entry.LifecycleState != "ACTIVE" || entry.Tier != "TIER3_MASTER_ARCHIVE" {
			t.Errorf("[%d] status = %+v, want found+verified ACTIVE on TIER3_MASTER_ARCHIVE", i, entry)
		}
	}
}

func TestAgentRebase_SetsIndexedFullWhenFullHashKnown(t *testing.T) {
	t.Parallel()
	srv, database, _, staging, exports, _ := serverWithGuard(t)

	fullHash1 := "1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef"
	fullHash2 := "abcdef1234567890abcdef1234567890abcdef1234567890abcdef1234567890"

	// 1. Unknown node rebased with fullHash -> created as INDEXED_FULL
	unknownUUID := "018f0000-0000-7000-8000-000000000999"
	targetPath1 := filepath.Join(exports, "unknown_full.jpg")
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/agent/rebase", bytesOfJSON(t, map[string]any{
		"nodeUuid":   unknownUUID,
		"targetPath": targetPath1,
		"fileName":   "unknown_full.jpg",
		"fileExt":    ".jpg",
		"sizeBytes":  1024,
		"fullHash":   fullHash1,
	}))
	req1.Header.Set("Content-Type", "application/json")
	req1.Header.Set("X-API-Key", routeTestAgentKey)
	rr1 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr1, req1)

	if rr1.Code != http.StatusOK {
		t.Fatalf("rebase unknown status = %d, body = %s", rr1.Code, rr1.Body.String())
	}

	// 2. Known node with INDEXED_SHALLOW rebased with fullHash -> updated to INDEXED_FULL
	knownUUID := "018f0000-0000-7000-8000-000000000888"
	var knownID int64
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		n, err := q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid:          knownUUID,
			StorageLocationID: 1,
			FilePath:          filepath.Join(staging, "known_shallow.jpg"),
			FileName:          "known_shallow.jpg",
			FileExt:           ".jpg",
			IndexingStatus:    "INDEXED_SHALLOW",
			GraphStatus:       "UNLINKED",
			LifecycleState:    "ACTIVE",
		})
		if err == nil {
			knownID = n.ID
		}
		return err
	})
	if err != nil {
		t.Fatalf("insert known node: %v", err)
	}
	claimForTestDevice(t, database, knownUUID)

	targetPath2 := filepath.Join(exports, "known_rebased_full.jpg")
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/agent/rebase", bytesOfJSON(t, map[string]any{
		"nodeUuid":   knownUUID,
		"targetPath": targetPath2,
		"fullHash":   fullHash2,
	}))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("X-API-Key", routeTestAgentKey)
	rr2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr2, req2)

	if rr2.Code != http.StatusOK {
		t.Fatalf("rebase known status = %d, body = %s", rr2.Code, rr2.Body.String())
	}

	// Verify both nodes in DB have indexing_status = INDEXED_FULL and full_hash set
	err = database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		node1, err := q.GetMediaNodeByUUID(context.Background(), unknownUUID)
		if err != nil {
			return err
		}
		if node1.IndexingStatus != "INDEXED_FULL" {
			t.Errorf("unknown node indexing_status = %q, want INDEXED_FULL", node1.IndexingStatus)
		}
		if node1.FullHash == nil || *node1.FullHash != fullHash1 {
			t.Errorf("unknown node full_hash = %v, want %q", node1.FullHash, fullHash1)
		}

		node2, err := q.GetMediaNodeByID(context.Background(), knownID)
		if err != nil {
			return err
		}
		if node2.IndexingStatus != "INDEXED_FULL" {
			t.Errorf("known node indexing_status = %q, want INDEXED_FULL", node2.IndexingStatus)
		}
		if node2.FullHash == nil || *node2.FullHash != fullHash2 {
			t.Errorf("known node full_hash = %v, want %q", node2.FullHash, fullHash2)
		}
		if node2.FilePath != targetPath2 {
			t.Errorf("known node file_path = %q, want %q", node2.FilePath, targetPath2)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("verify nodes: %v", err)
	}
}

func agentRebaseRequest(t *testing.T, body map[string]any) *http.Request {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/rebase", bytesOfJSON(t, body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", routeTestAgentKey)
	return req
}

func TestAgentRebase_RefusesNodeNotCreatedByThisDevice(t *testing.T) {
	t.Parallel()
	srv, database, _, staging, exports, _ := serverWithGuard(t)
	ctx := context.Background()

	// A server-scanned node: no creator row.
	nodeUUID := "018f0000-0000-7000-8000-0000000000c1"
	orig := filepath.Join(staging, "scanned.mov")
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: nodeUUID, StorageLocationID: 1, FilePath: orig, FileName: "scanned.mov",
			LifecycleState: "ACTIVE", GraphStatus: "UNLINKED", IndexingStatus: "INDEXED_SHALLOW",
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, agentRebaseRequest(t, map[string]any{
		"nodeUuid": nodeUUID, "targetPath": filepath.Join(exports, "stolen.mov"),
		"fullHash": strings.Repeat("c", 64),
	}))
	if rr.Code != http.StatusForbidden {
		t.Fatalf("rebase of a node the device did not create: status = %d, want 403, body = %s", rr.Code, rr.Body.String())
	}
	_ = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		n, err := q.GetMediaNodeByUUID(ctx, nodeUUID)
		if err != nil {
			t.Fatal(err)
		}
		if n.FilePath != orig {
			t.Errorf("node was re-pointed to %q despite the 403", n.FilePath)
		}
		if n.FullHash != nil {
			t.Errorf("node full_hash was set to %q despite the 403", *n.FullHash)
		}
		return nil
	})
}

func TestAgentRebase_CannotReplaceExistingFullHash_ButMayRepeatIt(t *testing.T) {
	t.Parallel()
	srv, database, _, staging, exports, _ := serverWithGuard(t)
	ctx := context.Background()

	nodeUUID := "018f0000-0000-7000-8000-0000000000c2"
	real := strings.Repeat("a", 64)
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: nodeUUID, StorageLocationID: 1, FilePath: filepath.Join(staging, "h.mov"), FileName: "h.mov",
			FullHash: &real, LifecycleState: "ACTIVE", GraphStatus: "UNLINKED", IndexingStatus: "INDEXED_FULL",
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	claimForTestDevice(t, database, nodeUUID)

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, agentRebaseRequest(t, map[string]any{
		"nodeUuid": nodeUUID, "targetPath": filepath.Join(exports, "h1.mov"), "fullHash": strings.Repeat("b", 64),
	}))
	if rr.Code != http.StatusConflict {
		t.Fatalf("forged hash: status = %d, want 409, body = %s", rr.Code, rr.Body.String())
	}

	rr = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, agentRebaseRequest(t, map[string]any{
		"nodeUuid": nodeUUID, "targetPath": filepath.Join(exports, "h2.mov"), "fullHash": real,
	}))
	if rr.Code != http.StatusOK {
		t.Fatalf("repeating the same hash: status = %d, want 200, body = %s", rr.Code, rr.Body.String())
	}
}

func TestAgentRebase_RejectsMalformedNodeUUIDAndHash(t *testing.T) {
	t.Parallel()
	srv, _, _, _, exports, _ := serverWithGuard(t)
	for name, body := range map[string]map[string]any{
		"path traversal uuid": {"nodeUuid": "../../x", "targetPath": filepath.Join(exports, "a.mov")},
		"short uuid":          {"nodeUuid": "uuid-1", "targetPath": filepath.Join(exports, "a.mov")},
		"short hash":          {"nodeUuid": "018f0000-0000-7000-8000-0000000000c3", "targetPath": filepath.Join(exports, "a.mov"), "fullHash": "abc"},
	} {
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, agentRebaseRequest(t, body))
		if rr.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400, body = %s", name, rr.Code, rr.Body.String())
		}
	}
}

// fakeExiftoolOnPath puts a do-nothing "exiftool" first on PATH so a
// probe.New() built afterwards reports exiftool as available. Only for
// paths that never run it (the dry run plans from stored metadata).
func fakeExiftoolOnPath(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "exiftool"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write fake exiftool: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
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
