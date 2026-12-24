package db

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// viewPosition is v_node_first_hand_position's answer for one node: the
// definition the capture offset queries spell out as key lookups.
type viewPosition struct {
	lat, lon float64
	ok       bool
}

func seedPositions(t *testing.T, database *DB) map[int64]viewPosition {
	t.Helper()
	ctx := t.Context()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := database.ExecInTx(ctx, query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	exec(`INSERT INTO storage_locations(id, name, root_path, tier) VALUES(1, 'a', '/a', 'TIER3_MASTER_ARCHIVE')`)
	exec(`INSERT INTO users(id, username, password_hash, created_at, created_by) VALUES(900, 'u', 'x', 0, 't')`)
	// Every combination of an EXIF latitude, an EXIF longitude and a location row.
	coords := []string{"", "0", "48.5", "junk"}
	locations := []struct {
		source   string
		lat, lon float64
	}{{}, {"dji_srt", 1, 104}, {"dji_srt", 0, 0}, {"dji_srt", 0, 104}, {"exif", 2, 3}}
	id := int64(0)
	for _, lat := range coords {
		for _, lon := range coords {
			for _, loc := range locations {
				id++
				exec(`INSERT INTO media_nodes(id, node_uuid, storage_location_id, file_path, file_name, captured_at_unix)
					VALUES(?, ?, 1, ?, ?, ?)`, id, fmt.Sprintf("n%d", id), fmt.Sprintf("/a/%d", id), fmt.Sprint(id), 1000+id)
				for key, v := range map[string]string{"Composite:GPSLatitude": lat, "Composite:GPSLongitude": lon} {
					if v != "" {
						exec(`INSERT INTO node_metadata(node_id, source, key, value) VALUES(?, 'exiftool', ?, ?)`, id, key, v)
					}
				}
				if loc.source != "" {
					var from any
					if loc.source == "dji_srt" {
						from = id
					}
					exec(`INSERT INTO node_locations(node_id, lat, lon, source, source_node_id, geocoder_version)
						VALUES(?, ?, ?, ?, ?, 1)`, id, loc.lat, loc.lon, loc.source, from)
				}
			}
		}
	}

	want := make(map[int64]viewPosition)
	for n := int64(1); n <= id; n++ {
		var p viewPosition
		err := database.reader.QueryRowContext(ctx, `SELECT lat, lon FROM v_node_first_hand_position
			WHERE node_id = ? ORDER BY priority LIMIT 1`, n).Scan(&p.lat, &p.lon)
		if err != nil && err != sql.ErrNoRows {
			t.Fatalf("read view: %v", err)
		}
		p.ok = err == nil
		want[n] = p
	}
	return want
}

func TestCaptureOffsetQueriesMatchPositionView(t *testing.T) {
	database, err := Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = database.Close() }()
	want := seedPositions(t, database)

	var without []int64
	for id, p := range want {
		row, err := database.Reader.GetCaptureOffsetInputs(t.Context(), id)
		if err != nil {
			t.Fatalf("node %d: %v", id, err)
		}
		if got := (viewPosition{row.OwnLat, row.OwnLon, row.HasOwn}); got != p {
			t.Errorf("GetCaptureOffsetInputs(%d) position = %+v, view says %+v", id, got, p)
		}
		if !p.ok {
			without = append(without, id)
		}

		// A window of 0 around the node's own instant returns that node only.
		rows, err := database.Reader.ListCaptureOffsetNeighbours(t.Context(), sqlcgen.ListCaptureOffsetNeighboursParams{
			Instant: 1000 + id, SelfID: 0, MaxRows: 10,
		})
		if err != nil {
			t.Fatalf("neighbours of %d: %v", id, err)
		}
		var got viewPosition
		if len(rows) == 1 {
			got = viewPosition{rows[0].Lat, rows[0].Lon, true}
		}
		if len(rows) > 1 || got != p {
			t.Errorf("ListCaptureOffsetNeighbours at node %d = %+v, view says %+v", id, rows, p)
		}
	}
	if len(without) == 0 || len(without) == len(want) {
		t.Fatalf("the seed must mix nodes with and without a position, got %d of %d without", len(without), len(want))
	}

	if err := database.InTx(t.Context(), func(q *sqlcgen.Queries) error {
		return q.QueueCaptureOffsetNeighbours(t.Context(), sqlcgen.QueueCaptureOffsetNeighboursParams{
			Instant: 1000, Window: 100000, SelfID: 0,
		})
	}); err != nil {
		t.Fatalf("queue neighbours: %v", err)
	}
	queued, err := database.Reader.ListPendingCaptureOffsets(t.Context(), 1000)
	if err != nil {
		t.Fatalf("list queue: %v", err)
	}
	slices.Sort(without)
	if !slices.Equal(queued, without) {
		t.Errorf("queued nodes = %v, view has no position for %v", queued, without)
	}
}

// The per-node queries must not read the whole library, and the person join
// must find a cluster through ux_face_clusters_name.
func TestPerNodeQueriesDoNotScan(t *testing.T) {
	database, err := Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = database.Close() }()

	for _, tc := range []struct {
		file, query string
		want        []string
	}{
		{"queries/capture_offset.sql", "GetCaptureOffsetInputs", []string{"SEARCH n USING INTEGER PRIMARY KEY", "SEARCH la USING INDEX", "SEARCH lo USING INDEX", "SEARCH dl USING INTEGER PRIMARY KEY"}},
		{"queries/capture_offset.sql", "ListCaptureOffsetNeighbours", []string{"SEARCH n USING INDEX ix_media_nodes_corrected_time", "SEARCH la USING INDEX", "SEARCH lo USING INDEX", "SEARCH dl USING INTEGER PRIMARY KEY"}},
		{"queries/capture_offset.sql", "QueueCaptureOffsetNeighbours", []string{"SEARCH n USING INDEX ix_media_nodes_corrected_time", "SEARCH la USING INDEX", "SEARCH lo USING INDEX", "SEARCH dl USING INTEGER PRIMARY KEY"}},
		{"queries/asset_groups.sql", "CountAssetPersonGroups", []string{"ux_face_clusters_name"}},
		{"queries/asset_groups.sql", "CountAssetsWithoutNamedPerson", []string{"ux_face_clusters_name"}},
		{"queries/media_nodes_filtered.sql", "ListMediaNodesFiltered", []string{"ux_face_clusters_name"}},
		{"queries/media_nodes_filtered.sql", "ListMediaNodesFilteredUnstacked", []string{"ux_face_clusters_name"}},
		{"queries/media_nodes_filtered.sql", "ListMediaNodesFilteredUnstackedDefault", []string{"ux_face_clusters_name"}},
		{"queries/media_nodes_filtered_count.sql", "CountMediaNodesFiltered", []string{"ux_face_clusters_name"}},
		{"queries/media_nodes_filtered_count.sql", "CountMediaNodesFilteredUnstacked", []string{"ux_face_clusters_name"}},
		{"queries/media_nodes_list.sql", "ListMediaNodes", []string{"ux_face_clusters_name"}},
		{"queries/media_nodes_list.sql", "ListMediaNodesUnstacked", []string{"ux_face_clusters_name"}},
		{"queries/media_nodes_list.sql", "ListMediaNodesUnstackedDefault", []string{"ux_face_clusters_name"}},
		{"queries/media_nodes_list_count.sql", "CountMediaNodesSearch", []string{"ux_face_clusters_name"}},
		{"queries/media_nodes_list_count.sql", "CountMediaNodesSearchUnstacked", []string{"ux_face_clusters_name"}},
		{"queries/media_nodes_stacks.sql", "ListStackPairsSearch", []string{"ux_face_clusters_name"}},
		{"queries/media_nodes_stacks.sql", "ListStackPairsFiltered", []string{"ux_face_clusters_name"}},
		{"queries/smart_search.sql", "ListMediaNodeIDsSearch", []string{"ux_face_clusters_name"}},
		{"queries/smart_search.sql", "ListMediaNodeIDsSearchUnstacked", []string{"ux_face_clusters_name"}},
		{"queries/smart_search.sql", "ListMediaNodeIDsFiltered", []string{"ux_face_clusters_name"}},
		{"queries/smart_search.sql", "ListMediaNodeIDsFilteredUnstacked", []string{"ux_face_clusters_name"}},
	} {
		t.Run(tc.query, func(t *testing.T) {
			query := extractNamedQuery(t, tc.file, tc.query)
			query = regexp.MustCompile(`sqlc\.n?arg\('?(\w+)'?\)`).ReplaceAllString(query, "@$1")
			query = strings.ReplaceAll(query, "sqlc.embed(media_nodes)", "media_nodes.*")
			names := map[string]bool{}
			var args []any
			for _, m := range regexp.MustCompile(`@(\w+)`).FindAllStringSubmatch(query, -1) {
				if !names[m[1]] {
					names[m[1]] = true
					args = append(args, sql.Named(m[1], nil))
				}
			}
			if len(args) == 0 {
				args = append(args, 1)
			}
			rows, err := database.reader.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+query, args...)
			if err != nil {
				t.Fatalf("EXPLAIN QUERY PLAN: %v", err)
			}
			defer func() { _ = rows.Close() }()
			var plan strings.Builder
			for rows.Next() {
				var id, parent, unused int
				var detail string
				if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
					t.Fatal(err)
				}
				plan.WriteString(detail + "\n")
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			got := plan.String()
			for _, bad := range []string{"SCAN la", "SCAN lo", "SCAN dl", "SCAN node_locations", "SCAN c\n", "SCAN fc"} {
				if strings.Contains(got, bad) {
					t.Errorf("plan has %q:\n%s", bad, got)
				}
			}
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Errorf("plan lacks %q:\n%s", want, got)
				}
			}
		})
	}
}
