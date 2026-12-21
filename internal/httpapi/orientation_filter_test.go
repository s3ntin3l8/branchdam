package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

func TestListAssetsOrientationFilter(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	cookie, adminID := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")
	readToken, _, err := patSvc.Mint(ctx, adminID, "read", []string{"mcp:read"}, 0)
	require.NoError(t, err)

	var rotVideoID, landVideoID, rotStillID, squareImgID, unknownID, mixedVideoID, mixedStillID int64
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "media", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		mk := func(uuid, name, ext string, meta [][3]string) (int64, error) {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: uuid, StorageLocationID: loc.ID, FilePath: "/archive/" + name,
				FileName: name, FileExt: ext, IndexingStatus: "INDEXED_FULL",
				GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return 0, err
			}
			for _, m := range meta {
				if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
					NodeID: n.ID, Source: m[0], Key: m[1], Value: m[2],
				}); err != nil {
					return 0, err
				}
			}
			return n.ID, nil
		}
		if rotVideoID, err = mk("0198ffff-1000-7000-8000-000000000001", "rot90.mp4", "mp4", [][3]string{
			{"ffprobe", "width", "3840"}, {"ffprobe", "height", "2160"}, {"ffprobe", probe.FFProbeKeyRotation, "90"},
		}); err != nil {
			return err
		}
		if landVideoID, err = mk("0198ffff-1000-7000-8000-000000000002", "rot0.mp4", "mp4", [][3]string{
			{"ffprobe", "width", "3840"}, {"ffprobe", "height", "2160"}, {"ffprobe", probe.FFProbeKeyRotation, "0"},
		}); err != nil {
			return err
		}
		if rotStillID, err = mk("0198ffff-1000-7000-8000-000000000003", "exif6.jpg", "jpg", [][3]string{
			{"exiftool", "width", "4000"}, {"exiftool", "height", "3000"}, {"exiftool", "EXIF:Orientation", "6"},
		}); err != nil {
			return err
		}
		if squareImgID, err = mk("0198ffff-1000-7000-8000-000000000004", "square.png", "png", [][3]string{
			{"exiftool", "width", "2000"}, {"exiftool", "height", "2000"},
		}); err != nil {
			return err
		}
		if unknownID, err = mk("0198ffff-1000-7000-8000-000000000005", "nosize.jpg", "jpg", nil); err != nil {
			return err
		}
		// Video with conflicting exiftool size: must follow ffprobe only (portrait).
		if mixedVideoID, err = mk("0198ffff-1000-7000-8000-000000000006", "mixed.mp4", "mp4", [][3]string{
			{"ffprobe", "width", "1080"}, {"ffprobe", "height", "1920"},
			{"exiftool", "width", "3840"}, {"exiftool", "height", "2160"},
		}); err != nil {
			return err
		}
		// Still with conflicting ffprobe size: must follow exiftool only (landscape).
		if mixedStillID, err = mk("0198ffff-1000-7000-8000-000000000007", "mixed.jpg", "jpg", [][3]string{
			{"exiftool", "width", "4000"}, {"exiftool", "height", "3000"},
			{"ffprobe", "width", "1080"}, {"ffprobe", "height", "1920"},
		}); err != nil {
			return err
		}
		return nil
	})
	require.NoError(t, err)

	list := func(qs string) ([]int64, int64) {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/assets?"+qs, cookie, nil))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var out struct {
			Assets []struct {
				ID int64 `json:"id"`
			} `json:"assets"`
			Total int64 `json:"total"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out))
		ids := make([]int64, len(out.Assets))
		for i, a := range out.Assets {
			ids[i] = a.ID
		}
		return ids, out.Total
	}

	allIDs := []int64{rotVideoID, landVideoID, rotStillID, squareImgID, unknownID, mixedVideoID, mixedStillID}
	portraitIDs := []int64{rotVideoID, rotStillID, mixedVideoID}
	landscapeIDs := []int64{landVideoID, mixedStillID}
	squareIDs := []int64{squareImgID}

	for _, tc := range []struct {
		qs   string
		want []int64
	}{
		{"", allIDs},
		{"orientation=portrait", portraitIDs},
		{"orientation=landscape", landscapeIDs},
		{"orientation=square", squareIDs},
		// Filtered query paths (stacked, unstacked, sorted).
		{"orientation=portrait&lifecycleState=ACTIVE", portraitIDs},
		{"orientation=portrait&lifecycleState=ACTIVE&stack=false", portraitIDs},
		{"orientation=portrait&lifecycleState=ACTIVE&stack=false&sort=name_asc", portraitIDs},
		{"orientation=landscape&lifecycleState=ACTIVE&stack=false", landscapeIDs},
		{"orientation=square&stack=false", squareIDs},
	} {
		ids, total := list(tc.qs)
		assert.ElementsMatch(t, tc.want, ids, tc.qs)
		assert.Equal(t, int64(len(tc.want)), total, tc.qs+" total")
	}

	for _, bad := range []string{"orientation=vertical", "orientation=LANDSCAPE", "orientation=wide"} {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/assets?"+bad, cookie, nil))
		assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, bad)
		assert.Contains(t, rr.Body.String(), "landscape", bad)
		assert.Contains(t, rr.Body.String(), "portrait", bad)
		assert.Contains(t, rr.Body.String(), "square", bad)
	}

	// MCP: search_assets (with total), group_assets, and validation error.
	session := dialMCP(t, handler, readToken)
	search := callMCP(t, session, "search_assets", map[string]any{"orientation": "portrait"})
	require.False(t, search.IsError, "search: %s", mcpText(search))
	assets := structuredSlice(t, search, "assets")
	assert.Len(t, assets, len(portraitIDs))
	var searchBody struct {
		Total int64 `json:"total"`
	}
	require.NoError(t, json.Unmarshal([]byte(search.StructuredContent.(map[string]any)["total"].(json.Number).String()), &searchBody.Total))
	assert.Equal(t, int64(len(portraitIDs)), searchBody.Total)

	grouped := callMCP(t, session, "group_assets", map[string]any{"groupBy": "camera", "orientation": "portrait"})
	require.False(t, grouped.IsError, "group_assets: %s", mcpText(grouped))
	groups := structuredSlice(t, grouped, "groups")
	require.Len(t, groups, 1)
	assert.EqualValues(t, len(portraitIDs), groups[0]["count"])

	badMCP := callMCP(t, session, "search_assets", map[string]any{"orientation": "diagonal"})
	assert.True(t, badMCP.IsError, "expected error for invalid MCP orientation")
	assert.Contains(t, mcpText(badMCP), "landscape")
	assert.Contains(t, mcpText(badMCP), "portrait")
	assert.Contains(t, mcpText(badMCP), "square")
}

func TestOrientationFilterMatchesDisplaySize(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")

	type sample struct {
		name        string
		ext         string
		width       int
		height      int
		orientation int
		rotation    int
		id          int64
		want        string // "landscape", "portrait", "square", or ""
	}
	samples := []sample{}
	for _, rot := range []int{0, 90, 180, 270, -90} {
		w, h, ok := probe.DisplaySize(3840, 2160, 0, rot)
		require.True(t, ok)
		want := "landscape"
		if h > w {
			want = "portrait"
		} else if w == h {
			want = "square"
		}
		samples = append(samples, sample{
			name:     fmt.Sprintf("vid_%d.mp4", rot),
			ext:      "mp4",
			width:    3840,
			height:   2160,
			rotation: rot,
			want:     want,
		})
	}
	for ori := 1; ori <= 8; ori++ {
		w, h, ok := probe.DisplaySize(4000, 3000, ori, 0)
		require.True(t, ok)
		want := "landscape"
		if h > w {
			want = "portrait"
		} else if w == h {
			want = "square"
		}
		samples = append(samples, sample{
			name:        fmt.Sprintf("img_%d.jpg", ori),
			ext:         "jpg",
			width:       4000,
			height:      3000,
			orientation: ori,
			want:        want,
		})
	}
	// Out-of-range EXIF orientation must match none.
	samples = append(samples, sample{
		name: "img_bad_ori.jpg", ext: "jpg", width: 4000, height: 3000, orientation: 9, want: "",
	})

	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "table", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		for i := range samples {
			s := &samples[i]
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          fmt.Sprintf("0198ffff-2000-7000-8000-%012d", i+1),
				StorageLocationID: loc.ID,
				FilePath:          "/archive/" + s.name,
				FileName:          s.name,
				FileExt:           s.ext,
				IndexingStatus:    "INDEXED_FULL",
				GraphStatus:       "UNLINKED",
				LifecycleState:    "ACTIVE",
			})
			if err != nil {
				return err
			}
			s.id = n.ID
			src := "exiftool"
			if s.ext == "mp4" {
				src = "ffprobe"
			}
			for _, kv := range [][2]string{
				{"width", strconv.Itoa(s.width)},
				{"height", strconv.Itoa(s.height)},
			} {
				if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
					NodeID: n.ID, Source: src, Key: kv[0], Value: kv[1],
				}); err != nil {
					return err
				}
			}
			if s.ext == "mp4" {
				if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
					NodeID: n.ID, Source: "ffprobe", Key: probe.FFProbeKeyRotation, Value: strconv.Itoa(s.rotation),
				}); err != nil {
					return err
				}
			} else {
				if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
					NodeID: n.ID, Source: "exiftool", Key: "EXIF:Orientation", Value: strconv.Itoa(s.orientation),
				}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	require.NoError(t, err)

	for _, orient := range []string{"landscape", "portrait", "square"} {
		var want []int64
		for _, s := range samples {
			if s.want == orient {
				want = append(want, s.id)
			}
		}
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/assets?orientation="+orient, cookie, nil))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var out struct {
			Assets []struct {
				ID int64 `json:"id"`
			} `json:"assets"`
			Total int64 `json:"total"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out))
		got := make([]int64, len(out.Assets))
		for i, a := range out.Assets {
			got[i] = a.ID
		}
		assert.ElementsMatch(t, want, got, "orientation="+orient)
		assert.Equal(t, int64(len(want)), out.Total, "orientation="+orient+" total")
	}
}
