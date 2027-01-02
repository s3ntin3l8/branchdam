package pipeline

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// levelRecorder is a slog.Handler that keeps every record at ERROR or above.
type levelRecorder struct {
	mu     *sync.Mutex
	errors *[]string
}

func (levelRecorder) Enabled(context.Context, slog.Level) bool { return true }
func (h levelRecorder) WithAttrs([]slog.Attr) slog.Handler     { return h }
func (h levelRecorder) WithGroup(string) slog.Handler          { return h }
func (h levelRecorder) Handle(_ context.Context, r slog.Record) error {
	if r.Level >= slog.LevelError {
		h.mu.Lock()
		defer h.mu.Unlock()
		*h.errors = append(*h.errors, r.Message)
	}
	return nil
}

// The DJI .LRF proxy, .SRT telemetry and .AAC audio beside a clip
// get lineage edges and keep their original bytes with auto-inherit on.
func TestAutoInheritSkipsCameraCompanions(t *testing.T) {
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
	ctx := context.Background()
	writeLog := exiftoolDouble(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}

	database := openTestDB(t)
	locationID := seedPipelineLocation(t, database, root)
	location := storage.Location{ID: locationID, Name: "test-export", RootPath: root, Tier: "TIER2_EXPORTS"}
	deps := scanTestDeps(t, database, root, locationID)
	deps.Engine = graph.NewEngine(database, nil, graph.FilenameStemResolver{Guard: deps.Guard})
	deps.AutoInheritMetadata = true

	const master = "DJI_20260817102518_0072_D.MP4"
	const audio = "DJI_20260817102518_0072_D.AAC"
	contents := map[string]string{
		master:                          "master bytes\n",
		audio:                           "audio bytes\n",
		"DJI_20260817102518_0072_D.SRT": "1\n00:00:00,000 --> 00:00:00,033\n[latitude: 30.335120] [longitude: -81.655480]\n",
		"DJI_20260817102518_0072_D.LRF": "proxy bytes\n",
	}
	var results []Result
	for name, content := range contents {
		path := filepath.Join(root, name)
		writeFile(t, path, content)
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat %s: %v", name, err)
		}
		res, err := ProcessFile(ctx, deps, location, indexer.Record{Path: path, Size: info.Size(), ModTime: info.ModTime()})
		if err != nil {
			t.Fatalf("ProcessFile %s: %v", name, err)
		}
		// One camera and capture day, as on a card: with the shared directory
		// that puts the stem match over the auto-accept bar.
		capturedAt := time.Date(2026, time.August, 17, 10, 25, 18, 0, time.UTC)
		res.CapturedAt = &capturedAt
		if name != audio {
			res.CameraModel = "FC8482"
		}
		results = append(results, *res)
	}
	if _, err := Commit(ctx, database, locationID, results, 0); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	// The master first, then the companions, so each companion goes through
	// the forward resolve that triggers auto-inherit.
	var errorLogs []string
	deps.Log = slog.New(levelRecorder{mu: &sync.Mutex{}, errors: &errorLogs})
	ResolveNodeEdges(ctx, deps, filepath.Join(root, master), nil)
	for name := range contents {
		if name != master {
			ResolveNodeEdges(ctx, deps, filepath.Join(root, name), nil)
		}
	}

	if !IsExpectedInheritSkip(ErrIsCompanionFile) {
		t.Error("a companion refusal must be an expected skip")
	}

	masterNode, err := database.Reader.GetLiveNodeByPath(ctx, filepath.Join(root, master))
	if err != nil {
		t.Fatalf("get master: %v", err)
	}
	for name, content := range contents {
		if name == master {
			continue
		}
		path := filepath.Join(root, name)
		node, err := database.Reader.GetLiveNodeByPath(ctx, path)
		if err != nil {
			t.Fatalf("get %s: %v", name, err)
		}
		edges, err := database.Reader.ListEdgesByTarget(ctx, node.ID)
		if err != nil {
			t.Fatalf("edges of %s: %v", name, err)
		}
		// Without an eligible edge no inherit is attempted and the checks
		// below would prove nothing.
		if winning := PickWinningParent(edges); winning == nil || winning.SourceNodeID != masterNode.ID {
			t.Fatalf("%s has no eligible edge from the master: %+v", name, edges)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if string(got) != content {
			t.Errorf("%s was rewritten: %q", name, got)
		}

		if _, err := InheritMetadata(ctx, deps.InheritDeps(), node.ID); !errors.Is(err, ErrIsCompanionFile) {
			t.Errorf("InheritMetadata(%s) error = %v, want ErrIsCompanionFile", name, err)
		}
		if _, err := PlanInheritMetadata(ctx, deps.InheritDeps(), node.ID); !errors.Is(err, ErrIsCompanionFile) {
			t.Errorf("PlanInheritMetadata(%s) error = %v, want ErrIsCompanionFile", name, err)
		}
	}
	if got := writtenTags(t, writeLog); len(got) != 0 {
		t.Errorf("exiftool was asked to write: %s", strings.Join(got, ", "))
	}
	if len(errorLogs) != 0 {
		t.Errorf("ERROR logs: %v", errorLogs)
	}
}
