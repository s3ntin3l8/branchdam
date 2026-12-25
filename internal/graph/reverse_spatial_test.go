package graph

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/google/uuid"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// The pairs the resolver accepts without a shared serial are found from the
// parent's side too.
func TestResolveDependentsSpatialTemporalModelFallback(t *testing.T) {
	type file struct {
		path, serial, software string
	}
	for name, tc := range map[string]struct {
		parent, child file
		want          int
	}{
		"camera video, child without serial": {
			parent: file{path: "/a/CLIP_1.braw", serial: "S1"}, child: file{path: "/b/VID_2.MP4"}, want: 1,
		},
		"camera video, parent without serial": {
			parent: file{path: "/a/CLIP_1.braw"}, child: file{path: "/b/VID_2.MP4", serial: "S1"}, want: 1,
		},
		"editor export": {
			parent: file{path: "/a/IMG_1.HEIC"}, child: file{path: "/b/EDIT_2.JPG", software: "Adobe Lightroom"}, want: 1,
		},
		"still without an editor": {
			parent: file{path: "/a/IMG_1.HEIC"}, child: file{path: "/b/OTHER_2.JPG"}, want: 0,
		},
		"two different serials": {
			parent: file{path: "/a/CLIP_1.braw", serial: "S1"}, child: file{path: "/b/VID_2.MP4", serial: "S2"}, want: 0,
		},
	} {
		t.Run(name, func(t *testing.T) {
			database := openTestDB(t)
			loc := seedLocation(t, database)
			ctx := context.Background()
			insert := func(f file) Node {
				var row sqlcgen.MediaNode
				if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
					var err error
					row, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
						NodeUuid:          uuid.NewString(),
						StorageLocationID: loc,
						FilePath:          f.path,
						FileName:          filepath.Base(f.path),
						FileExt:           filepath.Ext(f.path),
						Phash:             sql.NullInt64{Int64: 42, Valid: true},
						CapturedAtUnix:    sql.NullInt64{Int64: 1_700_000_000, Valid: true},
						CameraModel:       sql.NullString{String: "Cam", Valid: true},
						CameraSerial:      sql.NullString{String: f.serial, Valid: f.serial != ""},
						IndexingStatus:    "INDEXED_SHALLOW",
						GraphStatus:       "UNLINKED",
						LifecycleState:    "ACTIVE",
					})
					if err != nil || f.software == "" {
						return err
					}
					return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
						NodeID: row.ID, Source: "exiftool", Key: "EXIF:Software", Value: f.software,
					})
				}); err != nil {
					t.Fatalf("insert %s: %v", f.path, err)
				}
				return ToNode(row)
			}
			child := insert(tc.child)
			parent := insert(tc.parent)

			engine := NewEngine(database, nil, HeuristicSpatialTemporalResolver{})
			created, err := engine.ResolveDependents(ctx, parent, nil)
			if err != nil {
				t.Fatalf("ResolveDependents: %v", err)
			}
			edges, err := database.Reader.ListEdgesByTarget(ctx, child.ID)
			if err != nil {
				t.Fatalf("list edges: %v", err)
			}
			if created != tc.want || len(edges) != tc.want {
				t.Fatalf("created %d, edges %d; want %d", created, len(edges), tc.want)
			}
		})
	}
}
