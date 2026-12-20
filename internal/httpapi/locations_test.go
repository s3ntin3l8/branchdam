package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/geotag"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

func TestAssetLocationsAndPlaces(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	userSvc := srv.localAuth.users

	adminCookie, adminID := mintSessionForUser(t, database, userSvc, "admin", true, "local")
	enrichToken, _, err := patSvc.Mint(ctx, adminID, "enrich", []string{"mcp:enrich"}, 0)
	require.NoError(t, err)
	readToken, _, err := patSvc.Mint(ctx, adminID, "read", []string{"mcp:read"}, 0)
	require.NoError(t, err)

	var gpsID, plainID int64
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "locs", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		for i, name := range []string{"harbour.jpg", "plain.jpg"} {
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          fmt.Sprintf("0198eeee-0000-7000-8000-00000000000%d", i+1),
				StorageLocationID: loc.ID, FilePath: "/archive/" + name, FileName: name, FileExt: "jpg",
				IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			if i == 0 {
				gpsID = node.ID
			} else {
				plainID = node.ID
			}
		}
		for k, v := range map[string]string{"Composite:GPSLatitude": "38.7223", "Composite:GPSLongitude": "-9.1393"} {
			if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{NodeID: gpsID, Source: "exiftool", Key: k, Value: v}); err != nil {
				return err
			}
		}
		return nil
	})
	require.NoError(t, err)
	_, err = geotag.NewWorker(database, nil, nil).Run(ctx)
	require.NoError(t, err)

	type locOut struct {
		Location *locationDTO `json:"location"`
	}
	got := getJSON[locOut](t, handler, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/location", gpsID), adminCookie, nil))
	require.NotNil(t, got.Location)
	assert.Equal(t, "exif", got.Location.Source)
	assert.Equal(t, "Lisbon", got.Location.City)
	assert.Equal(t, "PT", got.Location.CountryCode)
	assert.Empty(t, got.Location.Places)

	none := getJSON[locOut](t, handler, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/location", plainID), adminCookie, nil))
	assert.Nil(t, none.Location)

	// An mcp:read token reads locations, like tags.
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, bearerJSON(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/location", gpsID), readToken, ""))
	require.Equal(t, http.StatusOK, rr.Code, "read token body: %s", rr.Body.String())
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, bearerJSON(http.MethodGet, "/api/v1/locations", readToken, ""))
	require.Equal(t, http.StatusOK, rr.Code, "facets body: %s", rr.Body.String())

	// Assistants cannot set a location or a place, even with mcp:enrich.
	for _, req := range []*http.Request{
		bearerJSON(http.MethodPut, fmt.Sprintf("/api/v1/assets/%d/location", plainID), enrichToken, `{"lat":52.52,"lon":13.405}`),
		bearerJSON(http.MethodPost, "/api/v1/places", enrichToken, `{"name":"Studio","lat":38.7223,"lon":-9.1393,"radiusM":500}`),
	} {
		rr = httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		assert.Contains(t, []int{http.StatusForbidden, http.StatusUnauthorized}, rr.Code, "%s %s: %s", req.Method, req.URL, rr.Body.String())
	}

	// A person sets a manual location.
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPut, fmt.Sprintf("/api/v1/assets/%d/location", plainID), adminCookie,
		[]byte(`{"lat":52.52,"lon":13.405}`)))
	require.Equal(t, http.StatusOK, rr.Code, "put body: %s", rr.Body.String())
	var put locOut
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &put))
	require.NotNil(t, put.Location)
	assert.Equal(t, "user", put.Location.Source)
	assert.Equal(t, "Berlin", put.Location.City)
	require.NotNil(t, put.Location.SetByUserID)
	assert.Equal(t, adminID, *put.Location.SetByUserID)

	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPut, fmt.Sprintf("/api/v1/assets/%d/location", plainID), adminCookie,
		[]byte(`{"lat":95,"lon":0}`)))
	assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, "out of range: %s", rr.Body.String())

	// The asset list filters by city, country code and (below) place.
	type listOut struct {
		Assets []assetDTO `json:"assets"`
		Total  int64      `json:"total"`
	}
	byCity := getJSON[listOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?location=lisbon", adminCookie, nil))
	require.Len(t, byCity.Assets, 1)
	assert.Equal(t, gpsID, byCity.Assets[0].ID)
	assert.Equal(t, int64(1), byCity.Total)
	byCountry := getJSON[listOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?location=DE&lifecycleState=ACTIVE", adminCookie, nil))
	require.Len(t, byCountry.Assets, 1)
	assert.Equal(t, plainID, byCountry.Assets[0].ID)
	assert.Equal(t, int64(1), byCountry.Total)
	byQ := getJSON[listOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?q=portugal", adminCookie, nil))
	require.Len(t, byQ.Assets, 1)

	// Places.
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, "/api/v1/places", adminCookie,
		[]byte(`{"name":"  Harbour Studio ","lat":38.7223,"lon":-9.1393,"radiusM":500}`)))
	require.Equal(t, http.StatusOK, rr.Code, "create place: %s", rr.Body.String())
	var place placeDTO
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &place))
	assert.Equal(t, "Harbour Studio", place.Name)

	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, "/api/v1/places", adminCookie,
		[]byte(`{"name":"harbour studio","lat":0,"lon":1,"radiusM":500}`)))
	assert.Equal(t, http.StatusConflict, rr.Code, "duplicate name: %s", rr.Body.String())

	got = getJSON[locOut](t, handler, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/location", gpsID), adminCookie, nil))
	require.Len(t, got.Location.Places, 1)
	assert.Equal(t, place.ID, got.Location.Places[0].ID)
	byPlace := getJSON[listOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?location=harbour%20studio", adminCookie, nil))
	require.Len(t, byPlace.Assets, 1)

	facets := getJSON[struct {
		Countries []countryFacetDTO `json:"countries"`
		Cities    []cityFacetDTO    `json:"cities"`
		Places    []placeFacetDTO   `json:"places"`
	}](t, handler, withSessionCookie(http.MethodGet, "/api/v1/locations", adminCookie, nil))
	assert.Len(t, facets.Countries, 2)
	assert.Len(t, facets.Cities, 2)
	require.Len(t, facets.Places, 1)
	assert.Equal(t, int64(1), facets.Places[0].Count)

	// Rename: the FTS index follows.
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPut, fmt.Sprintf("/api/v1/places/%d", place.ID), adminCookie,
		[]byte(`{"name":"Quaywork","lat":38.7223,"lon":-9.1393,"radiusM":500}`)))
	require.Equal(t, http.StatusOK, rr.Code, "rename: %s", rr.Body.String())
	byRenamed := getJSON[listOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?q=quaywork", adminCookie, nil))
	require.Len(t, byRenamed.Assets, 1)

	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodDelete, fmt.Sprintf("/api/v1/places/%d", place.ID), adminCookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, "delete place: %s", rr.Body.String())
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodDelete, fmt.Sprintf("/api/v1/places/%d", place.ID), adminCookie, nil))
	assert.Equal(t, http.StatusNotFound, rr.Code)

	// Clearing the manual location; a second clear is a 404.
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodDelete, fmt.Sprintf("/api/v1/assets/%d/location", plainID), adminCookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, "clear: %s", rr.Body.String())
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodDelete, fmt.Sprintf("/api/v1/assets/%d/location", plainID), adminCookie, nil))
	assert.Equal(t, http.StatusNotFound, rr.Code)
	none = getJSON[locOut](t, handler, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/location", plainID), adminCookie, nil))
	assert.Nil(t, none.Location)

	// Audit rows for the person's changes.
	var events []string
	rows, err := database.Reader.ListActorAudit(ctx, sqlcgen.ListActorAuditParams{Limit: 50})
	require.NoError(t, err)
	for _, r := range rows {
		events = append(events, r.Event)
	}
	assert.Subset(t, events, []string{"location.set", "location.cleared", "place.created", "place.updated", "place.deleted"})
}

func TestMCPLocations(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	userSvc := srv.localAuth.users
	_, adminID := mintSessionForUser(t, database, userSvc, "admin", true, "local")
	readToken, _, err := patSvc.Mint(ctx, adminID, "read", []string{"mcp:read"}, 0)
	require.NoError(t, err)

	var nodeID int64
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "m", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS"})
		if err != nil {
			return err
		}
		node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "0198ffff-0000-7000-8000-000000000001", StorageLocationID: loc.ID,
			FilePath: "/archive/pier.jpg", FileName: "pier.jpg", FileExt: "jpg",
			IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		nodeID = node.ID
		return geotag.SetUserLocationTx(ctx, q, node.ID, 41.1579, -8.6291, adminID)
	})
	require.NoError(t, err)

	session := dialMCP(t, handler, readToken)
	listed := callMCP(t, session, "list_locations", map[string]any{})
	require.False(t, listed.IsError, "list_locations: %s", mcpText(listed))
	assert.Contains(t, mcpText(listed), "1 country")
	cities := structuredSlice(t, listed, "cities")
	require.Len(t, cities, 1)
	assert.Equal(t, "Porto", cities[0]["city"])

	search := callMCP(t, session, "search_assets", map[string]any{"location": "porto"})
	require.False(t, search.IsError, "search: %s", mcpText(search))
	assets := structuredSlice(t, search, "assets")
	require.Len(t, assets, 1)

	asset := callMCP(t, session, "get_asset", map[string]any{"id": nodeID})
	require.False(t, asset.IsError, "get_asset: %s", mcpText(asset))
	body, ok := asset.StructuredContent.(map[string]any)
	require.True(t, ok)
	loc, ok := body["location"].(map[string]any)
	require.True(t, ok, "get_asset location: %v", body["location"])
	assert.Equal(t, "user", loc["source"])
}

// A non-admin person may set locations and manage places, like tags; an
// assistant token they minted may not.
func TestLocationWritesForNonAdmins(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	userSvc := srv.localAuth.users
	bobCookie, bobID := mintSessionForUser(t, database, userSvc, "bob", false, "local")
	bobEnrich, _, err := patSvc.Mint(ctx, bobID, "enrich", []string{"mcp:enrich"}, 0)
	require.NoError(t, err)

	var nodeID int64
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "n", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS"})
		if err != nil {
			return err
		}
		node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "0198abab-0000-7000-8000-000000000001", StorageLocationID: loc.ID,
			FilePath: "/archive/a.jpg", FileName: "a.jpg", FileExt: "jpg",
			IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		nodeID = node.ID
		return err
	})
	require.NoError(t, err)

	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPut, fmt.Sprintf("/api/v1/assets/%d/location", nodeID), bobCookie,
		[]byte(`{"lat":41.1579,"lon":-8.6291}`)))
	require.Equal(t, http.StatusOK, rr.Code, "non-admin put: %s", rr.Body.String())
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, "/api/v1/places", bobCookie,
		[]byte(`{"name":"Ribeira","lat":41.1408,"lon":-8.6131,"radiusM":300}`)))
	require.Equal(t, http.StatusOK, rr.Code, "non-admin place: %s", rr.Body.String())

	for _, req := range []*http.Request{
		bearerJSON(http.MethodDelete, fmt.Sprintf("/api/v1/assets/%d/location", nodeID), bobEnrich, ""),
		bearerJSON(http.MethodPost, "/api/v1/places", bobEnrich, `{"name":"Cais","lat":41.14,"lon":-8.61,"radiusM":300}`),
	} {
		rr = httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		assert.Contains(t, []int{http.StatusForbidden, http.StatusUnauthorized}, rr.Code, "%s %s: %s", req.Method, req.URL, rr.Body.String())
	}
}

func TestPutLocationRejectsNoFix(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	handler := srv.Handler()
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPut, "/api/v1/assets/1/location", cookie, []byte(`{"lat":0,"lon":0}`)))
	assert.Equal(t, http.StatusBadRequest, rr.Code, "body: %s", rr.Body.String())
}

func TestPutAssetLocationAutoInheritsChild(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "writes.log")
	script := `#!/bin/sh
mode=read
path=""
seen=0
for arg in "$@"; do
  if [ "$arg" = "-overwrite_original" ]; then
    mode=write
  fi
  if [ "$seen" = 1 ]; then
    path="$arg"
    break
  fi
  if [ "$arg" = "--" ]; then
    seen=1
  fi
done
if [ "$mode" = write ]; then
  for arg in "$@"; do
    case "$arg" in
      ?*=*)
        printf '%s\n' "$arg" >> "$EXIFTOOL_WRITE_LOG"
        printf '%s\n' "${arg#-}" >> "$path"
        ;;
    esac
  done
  echo "1 image files updated"
  exit 0
fi
printf '[{"SourceFile":"%s"}]\n' "$path"
exit 0
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "exiftool"), []byte(script), 0o755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("EXIFTOOL_WRITE_LOG", logPath)

	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	parentPath := filepath.Join(root, "parent.jpg")
	childPath := filepath.Join(root, "child.jpg")
	require.NoError(t, os.WriteFile(parentPath, []byte("parent\n"), 0o644))
	require.NoError(t, os.WriteFile(childPath, []byte("child\n"), 0o644))

	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()

	var locID, childID int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "exports", RootPath: root, Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		locID = loc.ID
		parent, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "0198abab-0000-7000-8000-000000000010", StorageLocationID: loc.ID,
			FilePath: parentPath, FileName: "parent.jpg", FileExt: ".jpg",
			SizeBytes: 7, IndexingStatus: "INDEXED_FULL", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		child, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "0198abab-0000-7000-8000-000000000011", StorageLocationID: loc.ID,
			FilePath: childPath, FileName: "child.jpg", FileExt: ".jpg",
			SizeBytes: 6, IndexingStatus: "INDEXED_FULL", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		childID = child.ID
		_, err = q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: parent.ID, TargetNodeID: child.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 0.95, Tier: 2, Resolver: "stem", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	}))

	srv.guard = storage.NewGuard([]storage.Location{{ID: locID, Name: "exports", RootPath: root, Tier: "TIER2_EXPORTS"}})
	srv.prober = probe.New()
	srv.cfgProvider = staticConfigProvider{cfg: &config.Config{
		Auth:     config.Auth{Mode: "both"},
		Metadata: config.Metadata{AutoInherit: true},
	}}
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, withSessionCookie(http.MethodPut, fmt.Sprintf("/api/v1/assets/%d/location", childID), cookie,
		[]byte(`{"lat":48.8566,"lon":2.3522}`)))
	require.Equal(t, http.StatusOK, rr.Code, "body: %s", rr.Body.String())

	data, err := os.ReadFile(logPath)
	require.NoError(t, err)
	writes := strings.Split(strings.TrimSpace(string(data)), "\n")
	assert.Contains(t, writes, "-XMP-photoshop:City=Paris")
	assert.Contains(t, writes, "-XMP-photoshop:Country=France")
}

func TestLocationPoints(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	handler := srv.Handler()
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")

	ctx := t.Context()
	// Seed nodes:
	// 1, 2: live nodes close together in Lisbon (cluster at low zoom)
	// 3: live node in Tokyo (outside Lisbon bbox, inside antimeridian bbox)
	// 4: live node in Hawaii (inside antimeridian bbox 130,-30,-150,40)
	// 5: ARCHIVED node in Lisbon (must be excluded)
	// 6: TRASHED node in Lisbon (must be excluded)
	// 7: superseded node in Lisbon (must be excluded; DB CHECK requires ARCHIVED when superseded_by is set)
	var locID int64
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		sl, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "map-locs", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		locID = sl.ID
		return nil
	})
	require.NoError(t, err)

	seq := 0
	insertLocNode := func(name, state string, supersededBy *int64, lat, lon float64) int64 {
		seq++
		var id int64
		err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          fmt.Sprintf("0198ffff-0000-7000-8000-%012d", seq),
				StorageLocationID: locID,
				FilePath:          "/storage/" + name,
				FileName:          name,
				FileExt:           "jpg",
				IndexingStatus:    "INDEXED_FULL",
				GraphStatus:       "UNLINKED",
				LifecycleState:    state,
			})
			if err != nil {
				return err
			}
			id = n.ID
			if supersededBy != nil {
				if err := q.SetSupersededBy(ctx, sqlcgen.SetSupersededByParams{
					ID:           id,
					SupersededBy: sql.NullInt64{Int64: *supersededBy, Valid: true},
				}); err != nil {
					return err
				}
			}
			_, err = q.UpsertDerivedNodeLocation(ctx, sqlcgen.UpsertDerivedNodeLocationParams{
				NodeID:          id,
				Lat:             lat,
				Lon:             lon,
				Source:          "exif",
				GeocoderVersion: 1,
			})
			return err
		})
		require.NoError(t, err)
		return id
	}

	id1 := insertLocNode("lisbon1.jpg", "ACTIVE", nil, 38.7223, -9.1393)
	_ = insertLocNode("lisbon2.jpg", "ACTIVE", nil, 38.7224, -9.1394)
	idTokyo := insertLocNode("tokyo.jpg", "ACTIVE", nil, 35.6762, 139.6503)
	idHawaii := insertLocNode("hawaii.jpg", "ACTIVE", nil, 21.3069, -157.8583)
	_ = insertLocNode("archived.jpg", "ARCHIVED", nil, 38.7223, -9.1393)
	_ = insertLocNode("trashed.jpg", "TRASHED", nil, 38.7223, -9.1393)
	_ = insertLocNode("superseded.jpg", "ARCHIVED", &id1, 38.7223, -9.1393)

	// 1. Lisbon bbox at zoom 10: lisbon1 + lisbon2 cluster into 1 point with count=2, no assetId.
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/locations/points?bbox=-10,38,-8,39&zoom=10", cookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, "body: %s", rr.Body.String())
	var pts []locationPointDTO
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &pts))
	require.Len(t, pts, 1)
	assert.Equal(t, int64(2), pts[0].Count)
	assert.Nil(t, pts[0].AssetID)

	// 2. Antimeridian bbox (minLon > maxLon): 130,-30,-150,40 includes Tokyo and Hawaii, excludes Lisbon.
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/locations/points?bbox=130,-30,-150,40&zoom=4", cookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, "body: %s", rr.Body.String())
	pts = nil
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &pts))
	require.Len(t, pts, 2)
	gotIDs := make(map[int64]bool)
	for _, p := range pts {
		assert.Equal(t, int64(1), p.Count)
		require.NotNil(t, p.AssetID)
		gotIDs[*p.AssetID] = true
	}
	assert.True(t, gotIDs[idTokyo])
	assert.True(t, gotIDs[idHawaii])

	// 3. Invalid bbox / zoom returns 400.
	for _, path := range []string{
		"/api/v1/locations/points?bbox=bad&zoom=4",
		"/api/v1/locations/points?bbox=-10,40,-8,30&zoom=4",
		"/api/v1/locations/points?bbox=-10,38,-8,39&zoom=abc",
	} {
		rr = httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, path, cookie, nil))
		assert.Equal(t, http.StatusBadRequest, rr.Code, "path %s: %s", path, rr.Body.String())
	}

	// 4. Cluster cap of 2000.
	rows := make([]sqlcgen.ListLocationsInBBoxRow, 2500)
	for i := range rows {
		rows[i] = sqlcgen.ListLocationsInBBoxRow{
			NodeID: int64(i + 1),
			Lat:    -80.0 + float64(i/50)*2.0,
			Lon:    -170.0 + float64(i%50)*6.0,
		}
	}
	capped := clusterPointsByGrid(rows, 14, maxLocationClusters)
	assert.Len(t, capped, maxLocationClusters)
}

func TestAssetTrackRoute(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	userSvc := srv.localAuth.users

	cookie, adminID := mintSessionForUser(t, database, userSvc, "admin", true, "local")
	readToken, _, err := patSvc.Mint(ctx, adminID, "read", []string{"mcp:read"}, 0)
	require.NoError(t, err)

	var droneID, photoID, archivedID int64
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "tracks", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		mkNode := func(uuid, name, ext, state string) (int64, error) {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: uuid, StorageLocationID: loc.ID, FilePath: "/archive/" + name,
				FileName: name, FileExt: ext, IndexingStatus: "INDEXED_FULL",
				GraphStatus: "UNLINKED", LifecycleState: state,
			})
			return n.ID, err
		}
		if droneID, err = mkNode("0198eeee-1000-7000-8000-000000000001", "DJI_0001.mp4", "mp4", "ACTIVE"); err != nil {
			return err
		}
		if photoID, err = mkNode("0198eeee-1000-7000-8000-000000000002", "plain.jpg", "jpg", "ACTIVE"); err != nil {
			return err
		}
		if archivedID, err = mkNode("0198eeee-1000-7000-8000-000000000003", "old.mp4", "mp4", "ARCHIVED"); err != nil {
			return err
		}
		pts := []sqlcgen.InsertNodeTrackPointParams{
			{NodeID: droneID, TMs: 0, Lat: 30.335100, Lon: -81.655500, AltRel: sql.NullFloat64{Float64: 5.0, Valid: true}, AltAbs: sql.NullFloat64{Float64: -33.8, Valid: true}},
			{NodeID: droneID, TMs: 1000, Lat: 30.335200, Lon: -81.655400, AltRel: sql.NullFloat64{Float64: 25.5, Valid: true}, AltAbs: sql.NullFloat64{Float64: -13.3, Valid: true}},
		}
		for _, pt := range pts {
			if err := q.InsertNodeTrackPoint(ctx, pt); err != nil {
				return err
			}
		}
		for _, location := range []sqlcgen.UpsertDerivedNodeLocationParams{
			{NodeID: droneID, Lat: 30.335100, Lon: -81.655500, Source: "exif", GeocoderVersion: 1},
			{NodeID: photoID, Lat: 31, Lon: -82, Source: "exif", GeocoderVersion: 1},
		} {
			if _, err := q.UpsertDerivedNodeLocation(ctx, location); err != nil {
				return err
			}
		}
		return nil
	})
	require.NoError(t, err)

	// 1. Drone asset returns GeoJSON FeatureCollection with LineString + properties.
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/track", droneID), cookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	var fc struct {
		Type     string    `json:"type"`
		BBox     []float64 `json:"bbox"`
		Features []struct {
			Type     string `json:"type"`
			Geometry struct {
				Type        string      `json:"type"`
				Coordinates [][]float64 `json:"coordinates"`
			} `json:"geometry"`
			Properties struct {
				NodeID     int64    `json:"nodeId"`
				PointCount int      `json:"pointCount"`
				MaxAltRel  *float64 `json:"maxAltRel"`
				MaxAltAbs  *float64 `json:"maxAltAbs"`
				DistanceM  float64  `json:"distanceM"`
				Points     []struct {
					TMs    int64    `json:"tMs"`
					Lat    float64  `json:"lat"`
					Lon    float64  `json:"lon"`
					AltRel *float64 `json:"altRel"`
					AltAbs *float64 `json:"altAbs"`
				} `json:"points"`
			} `json:"properties"`
		} `json:"features"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &fc))
	assert.Equal(t, "FeatureCollection", fc.Type)
	require.Len(t, fc.BBox, 4)
	assert.InDelta(t, -81.6555, fc.BBox[0], 1e-6)
	assert.InDelta(t, 30.3351, fc.BBox[1], 1e-6)
	require.Len(t, fc.Features, 1)
	feat := fc.Features[0]
	assert.Equal(t, "Feature", feat.Type)
	assert.Equal(t, "LineString", feat.Geometry.Type)
	require.Len(t, feat.Geometry.Coordinates, 2)
	assert.Equal(t, []float64{-81.6555, 30.3351, 5.0}, feat.Geometry.Coordinates[0])
	assert.Equal(t, droneID, feat.Properties.NodeID)
	assert.Equal(t, 2, feat.Properties.PointCount)
	require.NotNil(t, feat.Properties.MaxAltRel)
	assert.Equal(t, 25.5, *feat.Properties.MaxAltRel)
	require.NotNil(t, feat.Properties.MaxAltAbs)
	assert.Equal(t, -13.3, *feat.Properties.MaxAltAbs)
	assert.Greater(t, feat.Properties.DistanceM, 0.0)
	require.Len(t, feat.Properties.Points, 2)

	// 2. PAT with mcp:read may GET /track.
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, bearerJSON(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/track", droneID), readToken, ""))
	assert.Equal(t, http.StatusOK, rr.Code)

	// 3. Asset without a track returns an empty FeatureCollection.
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/track", photoID), cookie, nil))
	require.Equal(t, http.StatusOK, rr.Code)
	var emptyFC struct {
		Type     string `json:"type"`
		Features []any  `json:"features"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &emptyFC))
	assert.Equal(t, "FeatureCollection", emptyFC.Type)
	assert.Empty(t, emptyFC.Features)

	// 4. Missing or archived asset returns 404.
	for _, id := range []int64{archivedID, 999999} {
		rr = httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/track", id), cookie, nil))
		assert.Equal(t, http.StatusNotFound, rr.Code)
	}

	// 5. The points route exposes track presence for individual asset pins.
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/locations/points?bbox=-83,30,-81,32&zoom=12", cookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, "body: %s", rr.Body.String())
	var pins []struct {
		AssetID  int64 `json:"assetId"`
		HasTrack *bool `json:"hasTrack"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &pins))
	require.Len(t, pins, 2)
	want := map[int64]bool{droneID: true, photoID: false}
	for _, pin := range pins {
		require.Contains(t, want, pin.AssetID)
		require.NotNil(t, pin.HasTrack)
		assert.Equal(t, want[pin.AssetID], *pin.HasTrack)
		delete(want, pin.AssetID)
	}
}

func TestListAssetsAltitudeFilters(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")

	var lowID, midID, highID int64
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "alt", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		mk := func(uuid, name string, alt *string) (int64, error) {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: uuid, StorageLocationID: loc.ID, FilePath: "/archive/" + name,
				FileName: name, FileExt: "mp4", IndexingStatus: "INDEXED_FULL",
				GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return 0, err
			}
			if alt != nil {
				if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
					NodeID: n.ID, Source: "internal", Key: "DJISRT:MaxAltRel", Value: *alt,
				}); err != nil {
					return 0, err
				}
			}
			return n.ID, nil
		}
		s10, s50, s120 := "10.000", "50.000", "120.000"
		if lowID, err = mk("0198eeee-2000-7000-8000-000000000001", "low.mp4", &s10); err != nil {
			return err
		}
		if midID, err = mk("0198eeee-2000-7000-8000-000000000002", "mid.mp4", &s50); err != nil {
			return err
		}
		if highID, err = mk("0198eeee-2000-7000-8000-000000000003", "high.mp4", &s120); err != nil {
			return err
		}
		if _, err = mk("0198eeee-2000-7000-8000-000000000004", "plain.mp4", nil); err != nil {
			return err
		}
		return nil
	})
	require.NoError(t, err)

	listIDs := func(qs string) []int64 {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/assets?"+qs, cookie, nil))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var out struct {
			Assets []struct {
				ID int64 `json:"id"`
			} `json:"assets"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out))
		ids := make([]int64, len(out.Assets))
		for i, a := range out.Assets {
			ids[i] = a.ID
		}
		return ids
	}

	assert.ElementsMatch(t, []int64{lowID, midID, highID}, listIDs("minAltitude=0"))
	assert.ElementsMatch(t, []int64{midID, highID}, listIDs("minAltitude=40"))
	assert.ElementsMatch(t, []int64{lowID, midID}, listIDs("maxAltitude=60"))
	assert.ElementsMatch(t, []int64{midID}, listIDs("minAltitude=20&maxAltitude=100"))
	assert.ElementsMatch(t, []int64{midID}, listIDs("minAltitude=20&maxAltitude=100&lifecycleState=ACTIVE"))

	for _, bad := range []string{"minAltitude=abc", "maxAltitude=NaN", "minAltitude=100&maxAltitude=50"} {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/assets?"+bad, cookie, nil))
		assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, bad)
	}
}

func TestLocationPointsInputMatchesListAssetsInput(t *testing.T) {
	t.Parallel()
	excluded := map[string]bool{
		"limit": true, "offset": true, "sort": true, "groupBy": true, "tzOffsetMin": true, "stack": true, "personId": true,
		// Edit mode previews a collection on the list; the map takes none.
		"collectionPreview": true,
	}
	listType := reflect.TypeFor[ListAssetsInput]()
	ptsType := reflect.TypeFor[ListLocationPointsInput]()
	ptsByQuery := map[string]reflect.StructField{}
	for i := range ptsType.NumField() {
		f := ptsType.Field(i)
		if q := f.Tag.Get("query"); q != "" {
			ptsByQuery[q] = f
		}
	}
	for i := range listType.NumField() {
		lf := listType.Field(i)
		q := lf.Tag.Get("query")
		if q == "" || excluded[q] {
			continue
		}
		pf, ok := ptsByQuery[q]
		require.True(t, ok, "ListLocationPointsInput missing query param %q", q)
		assert.Equal(t, lf.Type, pf.Type, "type mismatch for %q", q)
		for _, tag := range []string{"enum", "maxLength", "minimum", "maximum", "default"} {
			assert.Equal(t, lf.Tag.Get(tag), pf.Tag.Get(tag), "%s tag mismatch for %q", tag, q)
		}
	}
}

func TestLocationPointsFilters(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	cookie, userID := mintSessionForUser(t, database, srv.localAuth.users, "mapuser", true, "local")

	var juneID, augID, sepID, collID int64
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "map-filter", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		mk := func(uuid, name string, capTime time.Time, lat, lon float64) (int64, error) {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: uuid, StorageLocationID: loc.ID, FilePath: "/exports/" + name,
				FileName: name, FileExt: "jpg", IndexingStatus: "INDEXED_FULL",
				GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
				CapturedAtUnix: sql.NullInt64{Int64: capTime.Unix(), Valid: true},
			})
			if err != nil {
				return 0, err
			}
			if _, err := q.UpsertDerivedNodeLocation(ctx, sqlcgen.UpsertDerivedNodeLocationParams{
				NodeID: n.ID, Lat: lat, Lon: lon, Source: "exif",
				CountryCode: "IT", Country: "Italy", City: "Cortina",
			}); err != nil {
				return 0, err
			}
			return n.ID, nil
		}
		if juneID, err = mk("0198ffff-1000-7000-8000-000000000001", "june.jpg", time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC), 46.50, 12.10); err != nil {
			return err
		}
		if augID, err = mk("0198ffff-1000-7000-8000-000000000002", "aug.jpg", time.Date(2026, 8, 15, 12, 0, 0, 0, time.UTC), 46.60, 12.20); err != nil {
			return err
		}
		if sepID, err = mk("0198ffff-1000-7000-8000-000000000003", "sep.jpg", time.Date(2026, 9, 15, 12, 0, 0, 0, time.UTC), 46.70, 12.30); err != nil {
			return err
		}
		if err := q.InsertNodePerson(ctx, sqlcgen.InsertNodePersonParams{
			NodeID: augID, PersonName: "Anna", Source: "immich",
			ImmichPersonID: sql.NullString{String: "anna", Valid: true},
		}); err != nil {
			return err
		}
		ss, err := q.CreateSavedSearch(ctx, sqlcgen.CreateSavedSearchParams{
			UserID: userID, Name: "June trip", QueryJson: "{}",
		})
		if err != nil {
			return err
		}
		collID = ss.ID
		_, err = q.UpsertSavedSearchItem(ctx, sqlcgen.UpsertSavedSearchItemParams{
			SavedSearchID: collID, NodeID: juneID, Mode: "INCLUDE", AddedByUserID: userID,
		})
		return err
	})
	require.NoError(t, err)

	getIDs := func(qs string) []int64 {
		rr := httptest.NewRecorder()
		url := "/api/v1/locations/points?bbox=11,45,13,48&zoom=14"
		if qs != "" {
			url += "&" + qs
		}
		handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, url, cookie, nil))
		require.Equal(t, http.StatusOK, rr.Code, "qs=%s body=%s", qs, rr.Body.String())
		var pts []locationPointDTO
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &pts))
		ids := make([]int64, 0, len(pts))
		for _, p := range pts {
			if p.AssetID != nil {
				ids = append(ids, *p.AssetID)
			}
		}
		return ids
	}

	// Without filters, all three points are returned.
	assert.ElementsMatch(t, []int64{juneID, augID, sepID}, getIDs(""))

	// capturedFrom/capturedTo returns only points inside the range.
	assert.ElementsMatch(t, []int64{augID}, getIDs("capturedFrom=2026-08-01T00:00:00Z&capturedTo=2026-09-01T00:00:00Z"))
	assert.ElementsMatch(t, []int64{augID, sepID}, getIDs("capturedFrom=2026-08-01T00:00:00Z"))

	// person= returns only that person's assets' points.
	assert.ElementsMatch(t, []int64{augID}, getIDs("person=Anna"))

	// collection= returns only the collection's points.
	assert.ElementsMatch(t, []int64{juneID}, getIDs(fmt.Sprintf("collection=%d", collID)))

	// Invalid filters return 422 like on the list.
	for _, bad := range []string{
		"capturedFrom=2026-08-01",
		"capturedFrom=2026-09-01T00:00:00Z&capturedTo=2026-08-01T00:00:00Z",
		"minRating=9",
		"minAltitude=abc",
		"mediaType=bogus",
	} {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/locations/points?bbox=11,45,13,48&zoom=14&"+bad, cookie, nil))
		assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, bad)
	}
}

func TestAssetTrackAnglesAndEmbeddedMaxAltitude(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")

	var withAnglesID, withoutAnglesID int64
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "tracks-angles", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		mkNode := func(uuid, name string) (int64, error) {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: uuid, StorageLocationID: loc.ID, FilePath: "/archive/" + name,
				FileName: name, FileExt: "mp4", IndexingStatus: "INDEXED_FULL",
				GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			return n.ID, err
		}
		if withAnglesID, err = mkNode("0198eeee-2000-7000-8000-000000000001", "DJI_EMB.mp4"); err != nil {
			return err
		}
		if withoutAnglesID, err = mkNode("0198eeee-2000-7000-8000-000000000002", "DJI_SRT.mp4"); err != nil {
			return err
		}
		if err := q.InsertNodeTrackPoint(ctx, sqlcgen.InsertNodeTrackPointParams{
			NodeID: withAnglesID, TMs: 0, Lat: 30.3351, Lon: -81.6555,
			AltRel:      sql.NullFloat64{Float64: 18.0, Valid: true},
			Roll:        sql.NullFloat64{Float64: 1.5, Valid: true},
			Pitch:       sql.NullFloat64{Float64: -2.5, Valid: true},
			Yaw:         sql.NullFloat64{Float64: 90.0, Valid: true},
			GimbalPitch: sql.NullFloat64{Float64: -15.0, Valid: true},
			GimbalYaw:   sql.NullFloat64{Float64: 89.5, Valid: true},
			GimbalRoll:  sql.NullFloat64{Float64: 0.1, Valid: true},
		}); err != nil {
			return err
		}
		if err := q.InsertNodeTrackPoint(ctx, sqlcgen.InsertNodeTrackPointParams{
			NodeID: withoutAnglesID, TMs: 0, Lat: 30.3352, Lon: -81.6554,
			AltRel: sql.NullFloat64{Float64: 60.0, Valid: true},
		}); err != nil {
			return err
		}
		if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: withAnglesID, Source: "internal", Key: "DJISRT:MaxAltRel", Value: "18.000",
		}); err != nil {
			return err
		}
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: withoutAnglesID, Source: "internal", Key: "DJISRT:MaxAltRel", Value: "60.000",
		})
	})
	require.NoError(t, err)

	// 1. Track with angles returns the angle fields.
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/track", withAnglesID), cookie, nil))
	require.Equal(t, http.StatusOK, rr.Code)
	var bodyWith map[string]any
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &bodyWith))
	ptWith := bodyWith["features"].([]any)[0].(map[string]any)["properties"].(map[string]any)["points"].([]any)[0].(map[string]any)
	assert.Equal(t, 1.5, ptWith["roll"])
	assert.Equal(t, -2.5, ptWith["pitch"])
	assert.Equal(t, 90.0, ptWith["yaw"])
	assert.Equal(t, -15.0, ptWith["gimbalPitch"])
	assert.Equal(t, 89.5, ptWith["gimbalYaw"])
	assert.Equal(t, 0.1, ptWith["gimbalRoll"])

	// 2. Track without angles omits the angle fields.
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/track", withoutAnglesID), cookie, nil))
	require.Equal(t, http.StatusOK, rr.Code)
	var bodyWithout map[string]any
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &bodyWithout))
	ptWithout := bodyWithout["features"].([]any)[0].(map[string]any)["properties"].(map[string]any)["points"].([]any)[0].(map[string]any)
	for _, key := range []string{"roll", "pitch", "yaw", "gimbalPitch", "gimbalYaw", "gimbalRoll"} {
		_, present := ptWithout[key]
		assert.False(t, present, "expected %s to be omitted when NULL", key)
	}

	// 3. maxAltitude filters the embedded-telemetry video by DJISRT:MaxAltRel.
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/assets?maxAltitude=30", cookie, nil))
	require.Equal(t, http.StatusOK, rr.Code)
	var listResp struct {
		Assets []struct {
			ID int64 `json:"id"`
		} `json:"assets"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &listResp))
	require.Len(t, listResp.Assets, 1)
	assert.Equal(t, withAnglesID, listResp.Assets[0].ID)
}

func TestAssetLocationAltitude(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	adminCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")

	ids := map[string]int64{}
	meta := map[string]map[string]string{
		"high.jpg":  {"Composite:GPSAltitude": "2312.4", "DJI:AbsoluteAltitude": "9", "DJI:RelativeAltitude": "85.2"},
		"dji.jpg":   {"DJI:AbsoluteAltitude": "2300", "DJI:RelativeAltitude": "85.2"},
		"below.jpg": {"Composite:GPSAltitude": "-12"},
		"none.jpg":  {},
	}
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "alt", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS"})
		if err != nil {
			return err
		}
		i := 0
		for name, kv := range meta {
			i++
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          fmt.Sprintf("0198eeee-0000-7000-8000-00000000010%d", i),
				StorageLocationID: loc.ID, FilePath: "/archive/" + name, FileName: name, FileExt: "jpg",
				IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			ids[name] = node.ID
			kv["Composite:GPSLatitude"], kv["Composite:GPSLongitude"] = "38.7223", "-9.1393"
			for k, v := range kv {
				if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{NodeID: node.ID, Source: "exiftool", Key: k, Value: v}); err != nil {
					return err
				}
			}
		}
		return nil
	}))
	_, err := geotag.NewWorker(database, nil, nil).Run(ctx)
	require.NoError(t, err)

	get := func(name string) map[string]any {
		type out struct {
			Location map[string]any `json:"location"`
		}
		got := getJSON[out](t, handler, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/location", ids[name]), adminCookie, nil))
		require.NotNil(t, got.Location, name)
		return got.Location
	}

	loc := get("high.jpg")
	assert.InDelta(t, 2312.4, loc["altitudeM"], 1e-9)
	assert.InDelta(t, 85.2, loc["relativeAltitudeM"], 1e-9)

	loc = get("dji.jpg")
	assert.InDelta(t, 2300.0, loc["altitudeM"], 1e-9)
	assert.InDelta(t, 85.2, loc["relativeAltitudeM"], 1e-9)

	loc = get("below.jpg")
	assert.InDelta(t, -12.0, loc["altitudeM"], 1e-9)
	assert.NotContains(t, loc, "relativeAltitudeM")

	loc = get("none.jpg")
	assert.NotContains(t, loc, "altitudeM")
	assert.NotContains(t, loc, "relativeAltitudeM")
}
