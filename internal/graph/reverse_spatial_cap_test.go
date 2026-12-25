package graph

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

func TestSpatialTemporalDependentsCap(t *testing.T) {
	captured := time.Unix(1_700_000_000, 0).UTC()
	// Each parent reaches only one of the two lookups.
	for name, parent := range map[string]Node{
		"by serial": {FileName: "IMG.DNG", FileExt: ".DNG", CameraSerial: "S1", CapturedAt: &captured},
		"by model":  {FileName: "CLIP.braw", FileExt: ".braw", CameraModel: "Cam", CapturedAt: &captured},
	} {
		t.Run(name, func(t *testing.T) {
			database := openTestDB(t)
			loc := seedLocation(t, database)
			ctx := context.Background()
			if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
				for i := range spatialTemporalCandidateCap + 1 {
					p := fmt.Sprintf("/b/VID_%03d.MP4", i)
					if _, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
						NodeUuid:          uuid.NewString(),
						StorageLocationID: loc,
						FilePath:          p,
						FileName:          filepath.Base(p),
						FileExt:           ".MP4",
						CapturedAtUnix:    sql.NullInt64{Int64: captured.Unix(), Valid: true},
						CameraModel:       sql.NullString{String: parent.CameraModel, Valid: parent.CameraModel != ""},
						CameraSerial:      sql.NullString{String: parent.CameraSerial, Valid: parent.CameraSerial != ""},
						IndexingStatus:    "INDEXED_SHALLOW",
						GraphStatus:       "UNLINKED",
						LifecycleState:    "ACTIVE",
					}); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				t.Fatalf("seed candidates: %v", err)
			}

			got := NewEngine(database, nil).spatialTemporalDependents(ctx, parent)
			if len(got) != spatialTemporalCandidateCap {
				t.Fatalf("len = %d, want capped at %d", len(got), spatialTemporalCandidateCap)
			}
		})
	}
}

// An editor export cannot be the original of another export, so it is not
// worth a lookup.
func TestSpatialTemporalDependentsSkipsEditorExportParent(t *testing.T) {
	database := openTestDB(t)
	loc := seedLocation(t, database)
	ctx := context.Background()
	captured := time.Unix(1_700_000_000, 0).UTC()

	insert := func(path string) sqlcgen.MediaNode {
		var row sqlcgen.MediaNode
		if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
			var err error
			row, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          uuid.NewString(),
				StorageLocationID: loc,
				FilePath:          path,
				FileName:          filepath.Base(path),
				FileExt:           filepath.Ext(path),
				Phash:             sql.NullInt64{Int64: 42, Valid: true},
				CapturedAtUnix:    sql.NullInt64{Int64: captured.Unix(), Valid: true},
				CameraModel:       sql.NullString{String: "Cam", Valid: true},
				IndexingStatus:    "INDEXED_SHALLOW",
				GraphStatus:       "UNLINKED",
				LifecycleState:    "ACTIVE",
			})
			if err != nil {
				return err
			}
			return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
				NodeID: row.ID, Source: "exiftool", Key: "EXIF:Software", Value: "Adobe Lightroom",
			})
		}); err != nil {
			t.Fatalf("insert %s: %v", path, err)
		}
		return row
	}
	insert("/b/EDIT_1.JPG")
	parent := ToNode(insert("/a/EDIT_2.JPG"))

	if got := NewEngine(database, nil).spatialTemporalDependents(ctx, parent); len(got) != 0 {
		t.Fatalf("dependents = %d, want none for an editor export parent", len(got))
	}
}
