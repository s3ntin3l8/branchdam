package config

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadSnapsAssetListRowHeight(t *testing.T) {
	for in, want := range map[int]int{-5: 180, 0: 180, 1: 100, 189: 180, 190: 200, 260: 260, 1000: 400} {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, fmt.Appendf(nil, "assetList:\n  defaultRowHeightPx: %d\n", in), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(path)
		if err != nil {
			t.Fatalf("Load(%d): %v", in, err)
		}
		if got := cfg.AssetList.DefaultRowHeightPx; got != want {
			t.Errorf("row height %d loaded as %d, want %d", in, got, want)
		}
	}
}
