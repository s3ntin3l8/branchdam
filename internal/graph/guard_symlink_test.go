package graph

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/storage"
)

func TestSniffDjiTelemetry_RefusesEscapingSymlink(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("eval symlinks root: %v", err)
	}
	target := filepath.Join(outside, "DJI_0001.SRT")
	srtContent := "1\n00:00:00,000 --> 00:00:01,000\n[iso: 100] [latitude: 30.123456] [longitude: -81.123456]\n"
	if err := os.WriteFile(target, []byte(srtContent), 0o600); err != nil {
		t.Fatalf("write outside srt: %v", err)
	}

	link := filepath.Join(resolvedRoot, "DJI_0001.SRT")
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	guard := storage.NewGuard([]storage.Location{
		{ID: 1, Name: "test", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS"},
	})

	if _, _, ok := sniffDjiTelemetry(guard, link); ok {
		t.Fatal("sniffDjiTelemetry accepted symlink escaping storage root; want refused")
	}
	if _, _, ok := sniffDjiTelemetry(nil, target); ok {
		t.Fatal("sniffDjiTelemetry accepted nil guard; want refused")
	}
}

func TestProjectSidecarResolver_RefusesEscapingSymlink(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("eval symlinks root: %v", err)
	}
	target := filepath.Join(outside, "project.dam.json")
	content := `{"version":"1.0","project_name":"Test","media_references":[{"raw_path":"/storage/clip.mov","role":"media"}]}`
	if err := os.WriteFile(target, []byte(content), 0o600); err != nil {
		t.Fatalf("write outside dam.json: %v", err)
	}

	link := filepath.Join(resolvedRoot, "project.dam.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	guard := storage.NewGuard([]storage.Location{
		{ID: 1, Name: "test", RootPath: resolvedRoot, Tier: "TIER2_EXPORTS"},
	})
	resolver := NewProjectSidecarResolver(nil, guard)
	child := Node{ID: 10, FilePath: link, FileName: "project.dam.json", FileExt: "dam.json"}

	candidates, refs, err := resolver.ResolveWithReferences(context.Background(), child, nil)
	if err != nil {
		t.Fatalf("ResolveWithReferences returned unexpected error: %v", err)
	}
	if len(candidates) != 0 || refs != nil {
		t.Fatalf("ResolveWithReferences accepted escaping symlink: candidates=%+v refs=%+v, want empty/nil", candidates, refs)
	}
}
