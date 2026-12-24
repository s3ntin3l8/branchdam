package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// groupAsset is one seeded node. Zero values mean "no capture time", "no
// camera" and "no node_locations row".
type groupAsset struct {
	name          string
	captured      string // RFC 3339
	make, model   string
	cc, ctry, cty string
	located       bool
	// offsetMin is the node's capture_utc_offset_min; nil leaves it NULL.
	offsetMin *int64
}

type groupsFixture struct {
	itemsFixture
	ids map[string]int64
}

// newGroupsFixture inserts assets in order, so ids ascend with the slice.
func newGroupsFixture(t *testing.T, assets []groupAsset) groupsFixture {
	t.Helper()
	f := groupsFixture{itemsFixture: newItemsFixture(t), ids: map[string]int64{}}
	ctx := context.Background()
	f.exec(func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "groups", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		for i, a := range assets {
			p := sqlcgen.InsertMediaNodeParams{
				NodeUuid: fmt.Sprintf("0198eeee-0000-7000-8000-%012d", i), StorageLocationID: loc.ID,
				FilePath: "/g/" + a.name, FileName: a.name, FileExt: strings.TrimPrefix(filepath.Ext(a.name), "."),
				IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
				CameraMake:  sql.NullString{String: a.make, Valid: a.make != ""},
				CameraModel: sql.NullString{String: a.model, Valid: a.model != ""},
			}
			if a.captured != "" {
				at, err := time.Parse(time.RFC3339, a.captured)
				if err != nil {
					return err
				}
				p.CapturedAtUnix = sql.NullInt64{Int64: at.Unix(), Valid: true}
			}
			node, err := q.InsertMediaNode(ctx, p)
			if err != nil {
				return err
			}
			f.ids[a.name] = node.ID
			if a.offsetMin != nil {
				if err := q.SetNodeCaptureUTCOffset(ctx, sqlcgen.SetNodeCaptureUTCOffsetParams{
					ID: node.ID, CaptureUtcOffsetMin: sql.NullInt64{Int64: *a.offsetMin, Valid: true},
				}); err != nil {
					return err
				}
			}
			if a.located || a.cc != "" || a.cty != "" {
				if _, err := q.UpsertDerivedNodeLocation(ctx, sqlcgen.UpsertDerivedNodeLocationParams{
					NodeID: node.ID, Lat: 1, Lon: 1, Source: "exif",
					CountryCode: a.cc, Country: a.ctry, City: a.cty, GeocoderVersion: 1,
				}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return f
}

type groupsOut struct {
	Groups    []assetGroupDTO `json:"groups"`
	Truncated bool            `json:"truncated"`
	Total     *int64          `json:"total"`
}

func (f groupsFixture) names(query url.Values) ([]string, int64) {
	f.t.Helper()
	out := getJSON[struct {
		Assets []assetDTO `json:"assets"`
		Total  int64      `json:"total"`
	}](f.t, f.handler, withSessionCookie(http.MethodGet, "/api/v1/assets?"+query.Encode(), f.alice, nil))
	names := []string{}
	for _, a := range out.Assets {
		names = append(names, a.FileName)
	}
	return names, out.Total
}

func (f groupsFixture) groups(query url.Values) []assetGroupDTO {
	f.t.Helper()
	out := getJSON[groupsOut](f.t, f.handler, withSessionCookie(http.MethodGet, "/api/v1/assets/groups?"+query.Encode(), f.alice, nil))
	assert.False(f.t, out.Truncated)
	return out.Groups
}

// sections fetches the groups, then each group's page by its offset, and
// checks they tile the whole list. It returns "key: names" per group.
func (f groupsFixture) sections(query url.Values) []string {
	f.t.Helper()
	all, total := f.names(query)
	out, joined := []string{}, []string{}
	var offset int64
	for _, g := range f.groups(query) {
		require.NotNil(f.t, g.Offset, "offset of %s", g.Key)
		assert.Equal(f.t, offset, *g.Offset, "offset of %s", g.Key)
		page := url.Values{}
		for k, v := range query {
			page[k] = v
		}
		page.Set("offset", fmt.Sprint(*g.Offset))
		page.Set("limit", fmt.Sprint(g.Count))
		names, _ := f.names(page)
		assert.Len(f.t, names, int(g.Count))
		out = append(out, fmt.Sprintf("%s: %v", g.Key, names))
		joined = append(joined, names...)
		offset += g.Count
	}
	assert.Equal(f.t, total, offset, "counts sum to the list total")
	assert.Equal(f.t, all, joined, "groups tile the list")
	return out
}

func TestAssetGroupsByDate(t *testing.T) {
	t.Parallel()
	f := newGroupsFixture(t, []groupAsset{
		{name: "undated1.jpg"},
		{name: "aug16a.jpg", captured: "2026-08-16T10:00:00Z", cc: "PT", ctry: "Portugal", cty: "Porto"},
		{name: "jul.jpg", captured: "2026-07-01T10:00:00Z"},
		{name: "aug16b.jpg", captured: "2026-08-16T10:00:00Z", cc: "PT", ctry: "Portugal", cty: "Lisbon"},
		{name: "aug16c.jpg", captured: "2026-08-16T08:00:00Z", cc: "PT", ctry: "Portugal", cty: "Lisbon"},
		{name: "aug16d.jpg", captured: "2026-08-16T07:00:00Z"},
		{name: "aug16e.jpg", captured: "2026-08-16T06:00:00Z"},
		{name: "old.jpg", captured: "2025-12-31T12:00:00Z"},
		{name: "undated2.jpg"},
	})

	assert.Equal(t, []string{
		"2026-08-16: [aug16b.jpg aug16a.jpg aug16c.jpg aug16d.jpg aug16e.jpg]",
		"2026-07-01: [jul.jpg]",
		"2025-12-31: [old.jpg]",
		"none: [undated2.jpg undated1.jpg]",
	}, f.sections(url.Values{"groupBy": {"day"}}))
	assert.Equal(t, []string{
		"2025-12-31: [old.jpg]",
		"2026-07-01: [jul.jpg]",
		"2026-08-16: [aug16e.jpg aug16d.jpg aug16c.jpg aug16a.jpg aug16b.jpg]",
		"none: [undated1.jpg undated2.jpg]",
	}, f.sections(url.Values{"groupBy": {"day"}, "sort": {"captured_asc"}}))
	assert.Equal(t, []string{
		"2026-08: [aug16b.jpg aug16a.jpg aug16c.jpg aug16d.jpg aug16e.jpg]",
		"2026-07: [jul.jpg]",
		"2025-12: [old.jpg]",
		"none: [undated2.jpg undated1.jpg]",
	}, f.sections(url.Values{"groupBy": {"month"}, "sort": {"name_asc"}}))
	assert.Equal(t, []string{
		"2026: [aug16b.jpg aug16a.jpg aug16c.jpg aug16d.jpg aug16e.jpg jul.jpg]",
		"2025: [old.jpg]",
		"none: [undated2.jpg undated1.jpg]",
	}, f.sections(url.Values{"groupBy": {"year"}}))

	// A day's place is its most common one; days without a location and the
	// other groupings have none.
	days := f.groups(url.Values{"groupBy": {"day"}})
	assert.Equal(t, "Lisbon, Portugal", days[0].Place)
	assert.Equal(t, "2026-08-16", days[0].Label)
	assert.Empty(t, days[1].Place)
	assert.Empty(t, f.groups(url.Values{"groupBy": {"month"}})[0].Place)

	// Without groupBy the order stays id DESC.
	names, _ := f.names(url.Values{})
	assert.Equal(t, "undated2.jpg", names[0])
	assert.Equal(t, "undated1.jpg", names[len(names)-1])
}

// A capture time SQLite cannot format groups as undated, and the list puts
// it there too, so later offsets do not shift.
func TestAssetGroupsOutOfRangeCapture(t *testing.T) {
	t.Parallel()
	f := newGroupsFixture(t, []groupAsset{
		{name: "undated.jpg"},
		{name: "millis.jpg"},
		{name: "ancient.jpg"},
		{name: "ok.jpg", captured: "2023-11-14T10:00:00Z"},
	})
	f.exec(func(q *sqlcgen.Queries) error {
		for name, at := range map[string]int64{"millis.jpg": 1700000000000, "ancient.jpg": -100000000000} {
			if err := q.UpdateMediaNodePromotedColumns(context.Background(), sqlcgen.UpdateMediaNodePromotedColumnsParams{
				ID: f.ids[name], CapturedAtUnix: sql.NullInt64{Int64: at, Valid: true},
			}); err != nil {
				return err
			}
		}
		return nil
	})
	for _, groupBy := range []string{"day", "month", "year"} {
		for _, sort := range []string{"", "captured_asc"} {
			groups := f.sections(url.Values{"groupBy": {groupBy}, "sort": {sort}})
			require.Len(t, groups, 2)
			assert.Contains(t, groups[0], "[ok.jpg]")
			assert.Contains(t, groups[1], "none: [")
			assert.Contains(t, groups[1], "millis.jpg")
			assert.Contains(t, groups[1], "ancient.jpg")
		}
	}
}

func TestAssetGroupsTimeZone(t *testing.T) {
	t.Parallel()
	f := newGroupsFixture(t, []groupAsset{
		{name: "late.jpg", captured: "2025-12-31T23:30:00Z"},
		{name: "early.jpg", captured: "2025-12-31T00:30:00Z"},
	})
	assert.Equal(t, []string{"2025-12-31: [late.jpg early.jpg]"}, f.sections(url.Values{"groupBy": {"day"}}))
	assert.Equal(t, []string{"2026-01-01: [late.jpg]", "2025-12-31: [early.jpg]"},
		f.sections(url.Values{"groupBy": {"day"}, "tzOffsetMin": {"60"}}))
	assert.Equal(t, []string{"2025-12-31: [late.jpg]", "2025-12-30: [early.jpg]"},
		f.sections(url.Values{"groupBy": {"day"}, "tzOffsetMin": {"-60"}}))
	assert.Equal(t, []string{"2026: [late.jpg]", "2025: [early.jpg]"},
		f.sections(url.Values{"groupBy": {"year"}, "tzOffsetMin": {"60"}}))
}

func TestAssetGroupsByPlace(t *testing.T) {
	t.Parallel()
	f := newGroupsFixture(t, []groupAsset{
		{name: "nowhere.jpg", captured: "2026-05-09T10:00:00Z"},
		{name: "porto.jpg", captured: "2026-05-01T10:00:00Z", cc: "PT", ctry: "Portugal", cty: "Porto"},
		{name: "lisbon-old.jpg", captured: "2026-05-01T10:00:00Z", cc: "PT", ctry: "Portugal", cty: "Lisbon"},
		{name: "lisbon-new.jpg", captured: "2026-05-02T10:00:00Z", cc: "PT", ctry: "Portugal", cty: "Lisbon"},
		{name: "lisbon-undated.jpg", cc: "PT", ctry: "Portugal", cty: "Lisbon"},
		{name: "berlin.jpg", captured: "2026-04-01T10:00:00Z", cc: "DE", ctry: "Germany", cty: "Berlin"},
		{name: "portugal.jpg", captured: "2026-05-03T10:00:00Z", cc: "PT", ctry: "Portugal"},
		// A location row with neither country nor city has no value.
		{name: "sea.jpg", captured: "2026-05-10T10:00:00Z", located: true},
	})
	for _, sort := range []string{"", "captured_asc"} {
		assert.Equal(t, []string{
			"DE/Berlin: [berlin.jpg]",
			"PT/: [portugal.jpg]",
			"PT/Lisbon: [lisbon-new.jpg lisbon-old.jpg lisbon-undated.jpg]",
			"PT/Porto: [porto.jpg]",
			"none: [sea.jpg nowhere.jpg]",
		}, f.sections(url.Values{"groupBy": {"place"}, "sort": {sort}}))
	}
	groups := f.groups(url.Values{"groupBy": {"place"}})
	assert.Equal(t, "Portugal", groups[1].Label)
	assert.Equal(t, "Lisbon, Portugal", groups[2].Label)
}

func TestAssetGroupsByPlaceSpellings(t *testing.T) {
	t.Parallel()
	f := newGroupsFixture(t, []groupAsset{
		{name: "old.jpg", captured: "2026-05-01T10:00:00Z", cc: "TR", ctry: "Turkey", cty: "Izmir"},
		{name: "new.jpg", captured: "2026-05-02T10:00:00Z", cc: "TR", ctry: "Türkiye", cty: "Izmir"},
		{name: "lower.jpg", captured: "2026-05-03T10:00:00Z", cc: "TR", ctry: "turkey", cty: "Izmir"},
	})
	assert.Equal(t, []string{
		"TR/Izmir: [old.jpg]",
		"TR/Izmir~2: [lower.jpg]",
		"TR/Izmir~3: [new.jpg]",
	}, f.sections(url.Values{"groupBy": {"place"}}))
}

func TestAssetGroupsByCamera(t *testing.T) {
	t.Parallel()
	f := newGroupsFixture(t, []groupAsset{
		{name: "none.jpg", captured: "2026-05-09T10:00:00Z"},
		// Both render as "DJI Pocket 3".
		{name: "pocket-old.jpg", captured: "2026-05-01T10:00:00Z", make: "DJI", model: "DJI Pocket 3"},
		{name: "pocket-new.jpg", captured: "2026-05-02T10:00:00Z", model: "DJI Pocket 3"},
		{name: "sony.jpg", captured: "2026-05-03T10:00:00Z", make: "Sony", model: "ILCE-7M4"},
		{name: "apple.jpg", captured: "2026-05-04T10:00:00Z", make: "Apple"},
	})
	assert.Equal(t, []string{
		"Apple: [apple.jpg]",
		"DJI Pocket 3: [pocket-new.jpg pocket-old.jpg]",
		"Sony ILCE-7M4: [sony.jpg]",
		"none: [none.jpg]",
	}, f.sections(url.Values{"groupBy": {"camera"}}))

	// A structural filter (the filtered query path) changes both alike.
	assert.Equal(t, []string{"DJI Pocket 3: [pocket-new.jpg pocket-old.jpg]"},
		f.sections(url.Values{"groupBy": {"camera"}, "cameraModel": {"DJI Pocket 3"}}))
	assert.Equal(t, []string{"2026-05-02: [pocket-new.jpg]", "2026-05-01: [pocket-old.jpg]"},
		f.sections(url.Values{"groupBy": {"day"}, "cameraModel": {"DJI Pocket 3"}}))
	// So does q=, whose own relevance order gives way to the grouping.
	assert.Equal(t, []string{"DJI Pocket 3: [pocket-new.jpg pocket-old.jpg]"},
		f.sections(url.Values{"groupBy": {"camera"}, "q": {"pocket"}}))
	assert.Equal(t, []string{"2026-05-03: [sony.jpg]"},
		f.sections(url.Values{"groupBy": {"day"}, "q": {"sony"}, "lifecycleState": {"ACTIVE"}}))
	assert.Empty(t, f.sections(url.Values{"groupBy": {"day"}, "q": {"nothingmatches"}}))
}

// The list's media type and duration filters reach the groups through both id
// queries, with and without a structural filter.
func TestAssetGroupsMediaTypeAndDuration(t *testing.T) {
	t.Parallel()
	f := newGroupsFixture(t, []groupAsset{
		{name: "photo.jpg", captured: "2026-05-01T10:00:00Z", model: "A"},
		{name: "clip.mp4", captured: "2026-05-02T10:00:00Z", model: "A"},
	})
	for _, structural := range []url.Values{{}, {"cameraModel": {"A"}}} {
		query := url.Values{"groupBy": {"day"}}
		maps.Copy(query, structural)
		query.Set("mediaType", "video")
		assert.Equal(t, []string{"2026-05-02: [clip.mp4]"}, f.sections(query))
		// Neither asset has a probed duration, so any bound excludes both.
		query.Del("mediaType")
		query.Set("minDuration", "0")
		assert.Empty(t, f.sections(query))
		query.Del("minDuration")
		query.Set("maxDuration", "60")
		assert.Empty(t, f.sections(query))
	}
}

func TestAssetGroupsCollection(t *testing.T) {
	t.Parallel()
	f := newGroupsFixture(t, []groupAsset{
		{name: "a.jpg", captured: "2026-05-01T10:00:00Z", make: "Sony"},
		{name: "b.jpg", captured: "2026-05-02T10:00:00Z", make: "Sony"},
		{name: "c.jpg", captured: "2026-05-03T10:00:00Z", make: "Apple"},
	})
	c := f.create(`{"name":"sony","query":{"cameraMake":"Sony","groupBy":"day","tzOffsetMin":60}}`)
	assert.Equal(t, map[string]any{"cameraMake": "Sony"}, c.Query, "grouping is not stored in a collection")
	f.items(c.ID, fmt.Sprintf(`{"add":[%d],"remove":[%d]}`, f.ids["c.jpg"], f.ids["a.jpg"]))

	id := fmt.Sprint(c.ID)
	assert.Equal(t, []string{"2026-05-03: [c.jpg]", "2026-05-02: [b.jpg]"},
		f.sections(url.Values{"groupBy": {"day"}, "collection": {id}, "cameraMake": {"Sony"}}))
}

func TestAssetGroupsErrors(t *testing.T) {
	t.Parallel()
	f := newGroupsFixture(t, nil)
	assert.Equal(t, []assetGroupDTO{}, f.groups(url.Values{"groupBy": {"day"}}))
	for _, path := range []string{
		"/api/v1/assets?groupBy=day&smart=car",
		"/api/v1/assets?groupBy=place&sort=relevance",
		"/api/v1/assets/groups?groupBy=day&smart=car",
		"/api/v1/assets/groups?groupBy=day&sort=relevance",
		"/api/v1/assets/groups",
		"/api/v1/assets?groupBy=person",
		"/api/v1/assets/groups?groupBy=person&personId=abc",
		"/api/v1/assets/groups?groupBy=person&smart=car",
		"/api/v1/assets/groups?groupBy=person&sort=relevance",
		"/api/v1/assets?groupBy=day&tzOffsetMin=841",
		"/api/v1/assets/groups?groupBy=day&tzOffsetMin=-841",
	} {
		rr := httptest.NewRecorder()
		f.handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, path, f.alice, nil))
		require.Equal(t, http.StatusUnprocessableEntity, rr.Code, path+" "+rr.Body.String())
		assert.True(t, json.Valid(rr.Body.Bytes()))
	}
}

func TestFoldAssetGroupsTruncates(t *testing.T) {
	t.Parallel()
	rows := make([]sqlcgen.CountAssetGroupsRow, maxAssetGroups+1)
	for i := range rows {
		rows[i] = sqlcgen.CountAssetGroupsRow{GroupOrder: fmt.Sprint(i), NodeCount: 1}
	}
	groups, truncated := foldAssetGroups("year", rows[:maxAssetGroups])
	assert.Len(t, groups, maxAssetGroups)
	assert.False(t, truncated)
	groups, truncated = foldAssetGroups("year", rows)
	assert.Len(t, groups, maxAssetGroups)
	assert.True(t, truncated)
}

// seedPeople names clusters and tags assets with them. people maps an asset
// to the names it shows; a name in hidden is a hidden cluster. It also adds
// an unnamed cluster, which must not become a group.
func (f groupsFixture) seedPeople(people map[string][]string, hidden ...string) map[string]int64 {
	f.t.Helper()
	ctx := context.Background()
	clusters := map[string]int64{}
	f.exec(func(q *sqlcgen.Queries) error {
		for _, names := range people {
			for _, name := range names {
				if _, ok := clusters[name]; ok {
					continue
				}
				id, err := q.InsertFaceCluster(ctx, sqlcgen.InsertFaceClusterParams{
					PersonName: sql.NullString{String: name, Valid: true}, EmbeddingSum: []byte{0}, N: 1,
				})
				if err != nil {
					return err
				}
				clusters[name] = id
			}
		}
		for _, name := range hidden {
			if _, err := q.SetFaceClusterHidden(ctx, sqlcgen.SetFaceClusterHiddenParams{ID: clusters[name], Hidden: 1}); err != nil {
				return err
			}
		}
		// An unnamed cluster: not a group.
		if _, err := q.InsertFaceCluster(ctx, sqlcgen.InsertFaceClusterParams{EmbeddingSum: []byte{0}, N: 3}); err != nil {
			return err
		}
		for asset, names := range people {
			for _, name := range names {
				if err := q.InsertNodePerson(ctx, sqlcgen.InsertNodePersonParams{
					NodeID: f.ids[asset], PersonName: name, Source: "faces",
				}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return clusters
}

func TestAssetGroupsByPerson(t *testing.T) {
	t.Parallel()
	f := newGroupsFixture(t, []groupAsset{{name: "both.jpg"}, {name: "anna.jpg"}, {name: "nobody.jpg"}})
	ids := f.seedPeople(map[string][]string{
		"both.jpg": {"Anna", "Ben"},
		"anna.jpg": {"Anna"},
	})

	out := getJSON[groupsOut](t, f.handler, withSessionCookie(http.MethodGet, "/api/v1/assets/groups?groupBy=person", f.alice, nil))
	require.NotNil(t, out.Total)
	assert.EqualValues(t, 3, *out.Total, "distinct assets, not the sum of the counts")
	groups := out.Groups
	require.Len(t, groups, 3)
	assert.Equal(t, assetGroupDTO{Key: fmt.Sprint(ids["Anna"]), Label: "Anna", Count: 2}, groups[0])
	assert.Equal(t, assetGroupDTO{Key: fmt.Sprint(ids["Ben"]), Label: "Ben", Count: 1}, groups[1])
	assert.Equal(t, assetGroupDTO{Key: "none", Label: "none", Count: 1}, groups[2])
	for _, g := range groups {
		assert.Nil(t, g.Offset, "person groups have no offset")
	}

	// Each section loads through personId, a shared asset in both.
	byID := func(id string) []string {
		names, total := f.names(url.Values{"personId": {id}, "groupBy": {""}})
		assert.EqualValues(t, len(names), total)
		slices.Sort(names)
		return names
	}
	assert.Equal(t, []string{"anna.jpg", "both.jpg"}, byID(groups[0].Key))
	assert.Equal(t, []string{"both.jpg"}, byID(groups[1].Key))
	assert.Equal(t, []string{"nobody.jpg"}, byID("none"))
	// The id-list queries behind the groups honour the none sentinel too.
	noneGroups := f.groups(url.Values{"groupBy": {"day"}, "personId": {"none"}})
	require.Len(t, noneGroups, 1)
	assert.EqualValues(t, 1, noneGroups[0].Count)
	onlyNone := f.groups(url.Values{"groupBy": {"person"}, "personId": {"none"}})
	require.Len(t, onlyNone, 1)
	assert.Equal(t, "none", onlyNone[0].Key)
	assert.Empty(t, byID("99999"), "an unknown person matches nothing")

	// The list's other filters narrow the groups too.
	narrowed := f.groups(url.Values{"groupBy": {"person"}, "q": {"both"}})
	require.Len(t, narrowed, 2)
	assert.Equal(t, "Anna", narrowed[0].Label)
	assert.EqualValues(t, 1, narrowed[0].Count)
	assert.Equal(t, "Ben", narrowed[1].Label)
}

func TestAssetGroupsByPersonTies(t *testing.T) {
	t.Parallel()
	f := newGroupsFixture(t, []groupAsset{{name: "a.jpg"}, {name: "b.jpg"}})
	f.seedPeople(map[string][]string{"a.jpg": {"Zed"}, "b.jpg": {"Amy"}}, "Zed")
	groups := f.groups(url.Values{"groupBy": {"person"}})
	// A hidden cluster tags nothing, so its assets fall into none.
	labels := []string{}
	for _, g := range groups {
		labels = append(labels, g.Label)
	}
	assert.Equal(t, []string{"Amy", "none"}, labels)
	assert.EqualValues(t, 1, groups[1].Count)
}

// The person joins find clusters through a NOCASE index but match names
// exactly: a name that differs from the cluster's only in case is not it.
func TestAssetGroupsByPersonMatchNamesExactly(t *testing.T) {
	t.Parallel()
	f := newGroupsFixture(t, []groupAsset{{name: "exact.jpg"}, {name: "lower.jpg"}})
	f.seedPeople(map[string][]string{"exact.jpg": {"Anna"}})
	f.exec(func(q *sqlcgen.Queries) error {
		return q.InsertNodePerson(context.Background(), sqlcgen.InsertNodePersonParams{
			NodeID: f.ids["lower.jpg"], PersonName: "anna", Source: "immich",
		})
	})

	groups := f.groups(url.Values{"groupBy": {"person"}})
	require.Len(t, groups, 2)
	assert.Equal(t, "Anna", groups[0].Label)
	assert.EqualValues(t, 1, groups[0].Count)
	assert.Equal(t, "none", groups[1].Key)
	assert.EqualValues(t, 1, groups[1].Count)

	for _, stack := range []string{"true", "false"} {
		names, total := f.names(url.Values{"personId": {"none"}, "groupBy": {""}, "stack": {stack}})
		assert.Equal(t, []string{"lower.jpg"}, names, "stack=%s", stack)
		assert.EqualValues(t, 1, total, "stack=%s", stack)
	}
}

func TestAssetGroupsByPersonNoPeople(t *testing.T) {
	t.Parallel()
	f := newGroupsFixture(t, []groupAsset{{name: "a.jpg"}})
	groups := f.groups(url.Values{"groupBy": {"person"}})
	require.Len(t, groups, 1)
	assert.Equal(t, "none", groups[0].Key)
}

func off(v int64) *int64 { return &v }

// A node's own capture offset decides its day; a node without one falls back
// to the caller's tzOffsetMin. The list behind a group agrees with the group's
// count even where the offsets make the days interleave in capture order
// (h, the 02:00 Aug 10 shot at +10:00, is older than c, the 23:30 Aug 9 one).
func TestAssetGroupsByDateUseTheNodesOwnOffset(t *testing.T) {
	t.Parallel()
	f := newGroupsFixture(t, []groupAsset{
		{name: "a.jpg", captured: "2026-08-07T22:00:00Z", offsetMin: off(420)}, // 05:00 Aug 8 in UTC+7
		{name: "b.jpg", captured: "2026-08-08T21:00:00Z", offsetMin: off(480)}, // 05:00 Aug 9 in UTC+8
		{name: "n.jpg", captured: "2026-08-08T23:30:00Z"},                      // no offset: tzOffsetMin=60 -> 00:30 Aug 9
		{name: "h.jpg", captured: "2026-08-09T16:00:00Z", offsetMin: off(600)}, // 02:00 Aug 10 in UTC+10
		{name: "c.jpg", captured: "2026-08-09T16:30:00Z", offsetMin: off(420)}, // 23:30 Aug 9 in UTC+7
		{name: "d.jpg", captured: "2026-08-09T17:15:00Z", offsetMin: off(-300)},
		{name: "e.jpg", captured: "2026-08-09T17:30:00Z", offsetMin: off(480)}, // 01:30 Aug 10 in UTC+8
	})
	q := url.Values{"groupBy": {"day"}, "tzOffsetMin": {"60"}}
	assert.Equal(t, []string{
		"2026-08-10: [e.jpg h.jpg]",
		"2026-08-09: [d.jpg c.jpg n.jpg b.jpg]",
		"2026-08-08: [a.jpg]",
	}, f.sections(q))
	q.Set("sort", "captured_asc")
	assert.Equal(t, []string{
		"2026-08-08: [a.jpg]",
		"2026-08-09: [b.jpg n.jpg c.jpg d.jpg]",
		"2026-08-10: [h.jpg e.jpg]",
	}, f.sections(q))

	// A filtered list pages by the same buckets the groups were counted in.
	q = url.Values{"groupBy": {"day"}, "tzOffsetMin": {"60"}, "lifecycleState": {"ACTIVE"}}
	assert.Equal(t, []string{
		"2026-08-10: [e.jpg h.jpg]",
		"2026-08-09: [d.jpg c.jpg n.jpg b.jpg]",
		"2026-08-08: [a.jpg]",
	}, f.sections(q))

	// The viewer's offset only moves the node without its own.
	q = url.Values{"groupBy": {"day"}, "tzOffsetMin": {"-600"}}
	assert.Equal(t, []string{
		"2026-08-10: [e.jpg h.jpg]",
		"2026-08-09: [d.jpg c.jpg b.jpg]",
		"2026-08-08: [n.jpg a.jpg]",
	}, f.sections(q))

	// The offset reaches the asset DTO; a node without one omits it.
	out := getJSON[struct {
		Assets []assetDTO `json:"assets"`
	}](t, f.handler, withSessionCookie(http.MethodGet, "/api/v1/assets?sort=captured_asc", f.alice, nil))
	got := map[string]*int64{}
	for _, a := range out.Assets {
		got[a.FileName] = a.CaptureUtcOffsetMin
	}
	require.NotNil(t, got["a.jpg"])
	assert.Equal(t, int64(420), *got["a.jpg"])
	assert.Nil(t, got["n.jpg"])
}
