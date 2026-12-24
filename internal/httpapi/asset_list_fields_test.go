package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// countingDB counts the statements sqlc sends through it.
type countingDB struct {
	sqlcgen.DBTX
	n *atomic.Int64 // the list runs its page and total side by side
}

func (c countingDB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	c.n.Add(1)
	return c.DBTX.QueryContext(ctx, query, args...)
}

func (c countingDB) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	c.n.Add(1)
	return c.DBTX.QueryRowContext(ctx, query, args...)
}

func TestListAssetsColumnFields(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	cookie, userID := mintSessionForUser(t, database, srv.localAuth.users, "columnuser", false, "local")

	ids := map[string]int64{}
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "columns", RootPath: "/columns", Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		for _, file := range []string{"clip.mp4", "still.jpg", "bare.jpg"} {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: "col-" + file, StorageLocationID: loc.ID, FilePath: "/columns/" + file, FileName: file,
				FileExt: file[len(file)-4:], IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			ids[file] = n.ID
		}
		for _, m := range []struct{ source, key, value string }{
			{"ffprobe", "width", "3840"}, {"ffprobe", "height", "2160"},
			{"ffprobe", "duration_seconds", "83.5"}, {"ffprobe", "ffprobe:fps", "29.97"},
		} {
			if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{NodeID: ids["clip.mp4"], Source: m.source, Key: m.key, Value: m.value}); err != nil {
				return err
			}
		}
		// An embedded value under a user one, and an embedded value alone.
		for _, f := range []struct{ file, field, value string }{
			{"clip.mp4", "rating", "2"}, {"clip.mp4", "label", "Red"}, {"still.jpg", "rating", "4"},
		} {
			if err := q.UpsertEmbeddedAssetField(ctx, sqlcgen.UpsertEmbeddedAssetFieldParams{NodeID: ids[f.file], Field: f.field, Value: f.value}); err != nil {
				return err
			}
		}
		for field, value := range map[string]string{"rating": "5", "label": "Blue"} {
			if _, err := q.UpsertUserAssetField(ctx, sqlcgen.UpsertUserAssetFieldParams{
				NodeID: ids["clip.mp4"], Field: field, Value: value, UserID: sql.NullInt64{Int64: userID, Valid: true},
			}); err != nil {
				return err
			}
		}
		for _, tag := range []string{"sunset", "drone"} {
			if _, err := q.InsertAssetTag(ctx, sqlcgen.InsertAssetTagParams{NodeID: ids["clip.mp4"], Tag: tag, Source: "user", CreatedByUserID: userID}); err != nil {
				return err
			}
		}
		return q.SetUserNodeLocation(ctx, sqlcgen.SetUserNodeLocationParams{
			NodeID: ids["clip.mp4"], Lat: 48.1, Lon: 11.6, CountryCode: "DE", Country: "Germany", City: "Munich",
			SetByUserID: sql.NullInt64{Int64: userID, Valid: true},
		})
	}))

	handler := srv.Handler()
	get := func(path string) map[string]map[string]any {
		out := getJSON[struct {
			Assets []map[string]any `json:"assets"`
		}](t, handler, withSessionCookie(http.MethodGet, path, cookie, nil))
		byName := map[string]map[string]any{}
		for _, a := range out.Assets {
			byName[a["fileName"].(string)] = a
		}
		return byName
	}
	got := get("/api/v1/assets")

	clip, still, bare := got["clip.mp4"], got["still.jpg"], got["bare.jpg"]
	require.Equal(t, 83.5, clip["durationSeconds"])
	require.Contains(t, still, "durationSeconds")
	require.Nil(t, still["durationSeconds"])
	require.Equal(t, 3840.0, clip["width"])
	require.Equal(t, 2160.0, clip["height"])
	require.Equal(t, 29.97, clip["fps"])
	require.Equal(t, []any{"drone", "sunset"}, clip["tags"])
	require.Equal(t, []any{}, bare["tags"])
	require.Equal(t, "Munich, Germany", clip["place"])
	require.Equal(t, "", bare["place"])
	require.NotContains(t, bare, "rating")
	require.NotContains(t, bare, "label")

	for name, asset := range map[string]map[string]any{"clip.mp4": clip, "still.jpg": still} {
		out := getJSON[struct {
			Fields []assetFieldDTO `json:"fields"`
		}](t, handler, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/fields", ids[name]), cookie, nil))
		for _, f := range out.Fields {
			if f.Field != "rating" && f.Field != "label" {
				continue
			}
			if f.Effective == nil {
				require.NotContains(t, asset, f.Field, name)
				continue
			}
			require.Equal(t, f.Effective.Value, asset[f.Field], "%s %s", name, f.Field)
		}
	}
	require.Equal(t, "5", clip["rating"])

	// Other responses leave the list-only fields out.
	one := getJSON[map[string]json.RawMessage](t, handler, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d", ids["clip.mp4"]), cookie, nil))
	require.NotContains(t, one, "tags")
	require.NotContains(t, one, "durationSeconds")

	// The extra fields cost the same number of queries for one row or many:
	// count every statement the list handler sends to the reader.
	path := filepath.Join(t.TempDir(), "count.db")
	counted, err := db.Open(ctx, path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = counted.Close() })
	require.NoError(t, counted.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "count", RootPath: "/count", Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		for i := range 5 {
			file := fmt.Sprintf("clip%d.mp4", i)
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: file, StorageLocationID: loc.ID, FilePath: "/count/" + file, FileName: file,
				FileExt: ".mp4", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{NodeID: n.ID, Source: "ffprobe", Key: "ffprobe:fps", Value: "25"}); err != nil {
				return err
			}
			if err := q.UpsertEmbeddedAssetField(ctx, sqlcgen.UpsertEmbeddedAssetFieldParams{NodeID: n.ID, Field: "rating", Value: "3"}); err != nil {
				return err
			}
		}
		return nil
	}))
	// Use the reader driver registered by db.Open so the instrumented
	// connection has the same SQLite functions as the real reader pool.
	raw, err := sql.Open("sqlite3_branchdam_ro", path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = raw.Close() })
	var n atomic.Int64
	counted.Reader = sqlcgen.New(countingDB{DBTX: raw, n: &n})
	count := func(limit int64) int64 {
		n.Store(0)
		out, err := (&Server{db: counted}).handleListAssets(ctx, &ListAssetsInput{Limit: limit})
		require.NoError(t, err)
		require.Len(t, out.Body.Assets, int(limit))
		require.Equal(t, "3", out.Body.Assets[0].Rating)
		return n.Load()
	}
	require.Equal(t, count(1), count(5))
}
