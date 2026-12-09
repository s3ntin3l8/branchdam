package db

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

var sqlcArgRe = regexp.MustCompile(`sqlc\.arg\('([^']+)'\)`)

// extractNamedQuery reads a single sqlc statement body from a .sql file and
// rewrites sqlc.arg('name') placeholders to @name for database/sql.
func extractNamedQuery(t *testing.T, relPath, queryName string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Clean(relPath))
	if err != nil {
		t.Fatalf("read %s: %v", relPath, err)
	}
	marker := "-- name: " + queryName + " "
	idx := strings.Index(string(raw), marker)
	if idx < 0 {
		t.Fatalf("query %q not found in %s", queryName, relPath)
	}
	rest := string(raw)[idx:]
	if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
		rest = rest[nl+1:]
	}
	if next := strings.Index(rest, "\n-- name:"); next >= 0 {
		rest = rest[:next]
	}
	return sqlcArgRe.ReplaceAllString(rest, "@$1")
}

// TestLocationSuggestionQueriesUseCapturedAtIndex enforces that both
// location-suggestion queries keep using ix_media_nodes_corrected_time as a
// range scan on captured_at_corrected_unix rather than falling back to a full table or
// index scan over media_nodes when per-camera clock offsets are applied.
func TestLocationSuggestionQueriesUseCapturedAtIndex(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()

	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		sl, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name:     "seed_loc_suggest",
			RootPath: "/tmp/seed_loc_suggest",
			Tier:     "PROJECTS",
		})
		if err != nil {
			return err
		}
		if err := q.UpsertCameraClockOffset(ctx, sqlcgen.UpsertCameraClockOffsetParams{
			Camera:        "CAM-A",
			OffsetSeconds: 3600,
		}); err != nil {
			return err
		}
		for i := range 4 {
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          uuidForIndex(i),
				StorageLocationID: sl.ID,
				FilePath:          "/tmp/seed_loc_suggest/file" + string(rune('0'+i)) + ".jpg",
				FileName:          "file.jpg",
				FileExt:           "jpg",
				SizeBytes:         1,
				MtimeUnix:         1,
				CapturedAtUnix:    sql.NullInt64{Int64: int64(1700000000 + i*10000), Valid: true},
				CameraModel:       sql.NullString{String: "CAM-A", Valid: true},
				IndexingStatus:    "INDEXED_SHALLOW",
				GraphStatus:       "UNLINKED",
				LifecycleState:    "ACTIVE",
			})
			if err != nil {
				return err
			}
			if i%2 == 0 {
				if _, err := q.UpsertDerivedNodeLocation(ctx, sqlcgen.UpsertDerivedNodeLocationParams{
					NodeID: node.ID,
					Lat:    48.1351,
					Lon:    11.5820,
					Source: "exif",
				}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed location suggestion rows: %v", err)
	}

	cases := []struct {
		name           string
		neighbourAlias string
		args           []any
	}{
		{
			name:           "ListLocationSuggestionCandidates",
			neighbourAlias: "m",
			args: []any{
				sql.Named("after_id", 0),
				sql.Named("exts", `["jpg","mp4"]`),
				sql.Named("window_seconds", 1800),
				sql.Named("lim", 100),
			},
		},
		{
			name:           "ListLocationSuggestionNeighbours",
			neighbourAlias: "n",
			args: []any{
				sql.Named("after_id", 0),
				sql.Named("max_id", 100),
				sql.Named("exts", `["jpg","mp4"]`),
				sql.Named("window_seconds", 1800),
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			query := extractNamedQuery(t, "queries/node_location_suggestions.sql", tc.name)
			rows, err := database.reader.Query("EXPLAIN QUERY PLAN "+query, tc.args...)
			if err != nil {
				t.Fatalf("EXPLAIN QUERY PLAN: %v", err)
			}
			defer func() { _ = rows.Close() }()

			var plan strings.Builder
			for rows.Next() {
				var id, parent, notUsed int
				var detail string
				if err := rows.Scan(&id, &parent, &notUsed, &detail); err != nil {
					t.Fatalf("scan query plan row: %v", err)
				}
				plan.WriteString(detail)
				plan.WriteString("\n")
			}
			if err := rows.Err(); err != nil {
				t.Fatalf("iterate query plan: %v", err)
			}

			got := plan.String()
			if !strings.Contains(got, "ix_media_nodes_corrected_time") {
				t.Errorf("query plan does not use ix_media_nodes_corrected_time:\n%s", got)
			}
			if !strings.Contains(got, "captured_at_corrected_unix>") || !strings.Contains(got, "captured_at_corrected_unix<") {
				t.Errorf("query plan does not range-scan captured_at_corrected_unix:\n%s", got)
			}
			if strings.Contains(got, "SCAN media_nodes") {
				t.Errorf("query plan falls back to full table scan of media_nodes:\n%s", got)
			}
			if strings.Contains(got, "SCAN "+tc.neighbourAlias+" USING INDEX") {
				t.Errorf("query plan falls back to full index scan on %s:\n%s", tc.neighbourAlias, got)
			}
		})
	}
}
