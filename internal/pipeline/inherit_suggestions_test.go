package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// An inherit that gives the child a capture time expires the proposals
// computed without it.
func TestInheritMetadataExpiresLocationSuggestionWhenCaptureTimeMoves(t *testing.T) {
	// Serial: t.Setenv replaces a tool through PATH, so no t.Parallel.
	ctx := context.Background()
	database := openTestDB(t)
	locID := seedLocation(t, database, "TIER2_EXPORTS", false)
	exiftoolDouble(t)

	dir := t.TempDir()
	childPath := filepath.Join(dir, "child.jpg")
	content := "EXIF:DateTimeOriginal=2001:02:03 04:05:06\nEXIF:OffsetTimeOriginal=+00:00\n"
	if err := os.WriteFile(childPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	parent, child := seedPlaceFixture(t, database, locID, dir, childPath, nil)
	var sugID int64
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		sugID, err = q.InsertLocationSuggestion(ctx, sqlcgen.InsertLocationSuggestionParams{
			NodeID: child.ID, Lat: 1, Lon: 2, BasisNodeID: parent.ID, EvidenceJson: "{}",
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}

	guard := storage.NewGuard([]storage.Location{{ID: locID, Name: "test", RootPath: dir, Tier: "TIER2_EXPORTS"}})
	if _, err := InheritMetadata(ctx, InheritDeps{DB: database, Guard: guard, Prober: probe.New()}, child.ID); err != nil {
		t.Fatalf("InheritMetadata: %v", err)
	}
	got, err := database.Reader.GetMediaNodeByID(ctx, child.ID)
	if err != nil || got.CapturedAtUnix.Int64 != 981173106 {
		t.Fatalf("capture time = %v, %v; want the file's", got.CapturedAtUnix, err)
	}
	row, err := database.Reader.GetLocationSuggestion(ctx, sugID)
	if err != nil {
		t.Fatal(err)
	}
	if !row.ExpiredAt.Valid {
		t.Fatal("the proposal is still pending")
	}
}
