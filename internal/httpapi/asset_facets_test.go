package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
)

func facetCountsMap(opts []facetOptionDTO) map[string]int64 {
	m := make(map[string]int64, len(opts))
	for _, o := range opts {
		m[o.Value] = o.Count
	}
	return m
}

func TestAssetFacetsFilterAware(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	adminCookie, adminUser := mintSessionForUser(t, database, srv.localAuth.users, "alice", true, "local")
	_ = adminUser

	var loc1ID, loc2ID int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		l1, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "main", RootPath: "/main", Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		l2, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "archive", RootPath: "/archive", Tier: "TIER3_MASTER_ARCHIVE",
		})
		if err != nil {
			return err
		}
		loc1ID, loc2ID = l1.ID, l2.ID

		insertNode := func(idx int, locID int64, name, ext, make_, model, state, graph string) int64 {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				StorageLocationID: locID,
				NodeUuid:          fmt.Sprintf("uuid-facet-%d", idx),
				FilePath:          "/main/" + name,
				FileName:          name,
				FileExt:           ext,
				IndexingStatus:    "INDEXED_FULL",
				GraphStatus:       graph,
				LifecycleState:    state,
				CameraMake:        sql.NullString{String: make_, Valid: make_ != ""},
				CameraModel:       sql.NullString{String: model, Valid: model != ""},
			})
			require.NoError(t, err)
			return n.ID
		}

		// 1: DJI Mavic 3, Alice, Munich, Red, rating 5, pick, 29.97 fps, pq, dlog_m, video
		n1 := insertNode(1, loc1ID, "dji_1.mp4", ".mp4", "DJI", "Mavic 3", "ACTIVE", "LINKED")
		require.NoError(t, q.InsertNodePerson(ctx, sqlcgen.InsertNodePersonParams{NodeID: n1, PersonName: "Alice", Source: "faces"}))
		_, err = q.UpsertDerivedNodeLocation(ctx, sqlcgen.UpsertDerivedNodeLocationParams{
			NodeID: n1, Lat: 48.13, Lon: 11.58, Source: "exif", City: "Munich", Admin1: "Bavaria", Country: "Germany", CountryCode: "DE", GeocoderVersion: 1,
		})
		require.NoError(t, err)
		require.NoError(t, q.UpsertEmbeddedAssetField(ctx, sqlcgen.UpsertEmbeddedAssetFieldParams{NodeID: n1, Field: "label", Value: "Red"}))
		require.NoError(t, q.UpsertEmbeddedAssetField(ctx, sqlcgen.UpsertEmbeddedAssetFieldParams{NodeID: n1, Field: "rating", Value: "5"}))
		_, err = q.UpsertCatalogAnnotation(ctx, sqlcgen.UpsertCatalogAnnotationParams{
			App: "lightroom", CatalogKey: "cat-1", NodeID: n1, Pick: sql.NullString{String: "pick", Valid: true},
		})
		require.NoError(t, err)
		require.NoError(t, q.UpsertCatalogAssetField(ctx, sqlcgen.UpsertCatalogAssetFieldParams{NodeID: n1, Field: "pick", Value: "pick"}))
		require.NoError(t, q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{NodeID: n1, Source: "ffprobe", Key: "ffprobe:fps", Value: "29.97"}))
		require.NoError(t, q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{NodeID: n1, Source: "ffprobe", Key: "ffprobe:hdr", Value: "pq"}))
		require.NoError(t, q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{NodeID: n1, Source: "internal", Key: "internal:color_profile", Value: "dlog_m"}))

		// 2: Sony A7IV, Bob, Berlin, Green, rating 3, reject, photo
		n2 := insertNode(2, loc1ID, "sony_1.jpg", ".jpg", "Sony", "A7IV", "ACTIVE", "UNLINKED")
		require.NoError(t, q.InsertNodePerson(ctx, sqlcgen.InsertNodePersonParams{NodeID: n2, PersonName: "Bob", Source: "faces"}))
		_, err = q.UpsertDerivedNodeLocation(ctx, sqlcgen.UpsertDerivedNodeLocationParams{
			NodeID: n2, Lat: 52.52, Lon: 13.40, Source: "exif", City: "Berlin", Admin1: "Berlin", Country: "Germany", CountryCode: "DE", GeocoderVersion: 1,
		})
		require.NoError(t, err)
		require.NoError(t, q.UpsertEmbeddedAssetField(ctx, sqlcgen.UpsertEmbeddedAssetFieldParams{NodeID: n2, Field: "label", Value: "Green"}))
		require.NoError(t, q.UpsertEmbeddedAssetField(ctx, sqlcgen.UpsertEmbeddedAssetFieldParams{NodeID: n2, Field: "rating", Value: "3"}))
		_, err = q.UpsertCatalogAnnotation(ctx, sqlcgen.UpsertCatalogAnnotationParams{
			App: "lightroom", CatalogKey: "cat-1", NodeID: n2, Pick: sql.NullString{String: "reject", Valid: true},
		})
		require.NoError(t, err)
		require.NoError(t, q.UpsertCatalogAssetField(ctx, sqlcgen.UpsertCatalogAssetFieldParams{NodeID: n2, Field: "pick", Value: "reject"}))

		// 3: Sony A7IV, Bob, rating 1, audio, loc2 (user tag "pick" without catalog annotation must not count in flag facet)
		n3 := insertNode(3, loc2ID, "sony_2.wav", ".wav", "Sony", "A7IV", "ACTIVE", "UNLINKED")
		require.NoError(t, q.InsertNodePerson(ctx, sqlcgen.InsertNodePersonParams{NodeID: n3, PersonName: "Bob", Source: "faces"}))
		require.NoError(t, q.UpsertEmbeddedAssetField(ctx, sqlcgen.UpsertEmbeddedAssetFieldParams{NodeID: n3, Field: "rating", Value: "1"}))
		_, err = q.InsertAssetTag(ctx, sqlcgen.InsertAssetTagParams{NodeID: n3, Tag: "pick", Source: "user", CreatedByUserID: adminUser})
		require.NoError(t, err)

		// 4: ARCHIVED Canon R5 (hidden by default lifecycle filter)
		n4 := insertNode(4, loc2ID, "canon_arch.jpg", ".jpg", "Canon", "R5", "ARCHIVED", "UNLINKED")
		require.NoError(t, q.InsertNodePerson(ctx, sqlcgen.InsertNodePersonParams{NodeID: n4, PersonName: "Carol", Source: "faces"}))

		// 5: TRASHED Sony A7IV (hidden by default lifecycle filter)
		_ = insertNode(5, loc1ID, "sony_trash.jpg", ".jpg", "Sony", "A7IV", "TRASHED", "UNLINKED")

		return nil
	}))

	getFacets := func(rawQuery string) AssetFacetsOutput {
		t.Helper()
		path := "/api/v1/assets/facets"
		if rawQuery != "" {
			path += "?" + rawQuery
		}
		req := withSessionCookie(http.MethodGet, path, adminCookie, nil)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
		var out AssetFacetsOutput
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out.Body))
		return out
	}

	t.Run("default lifecycle hides archived and trashed", func(t *testing.T) {
		f := getFacets("")
		// Legacy fields preserved.
		assert.Equal(t, []string{"DJI", "Sony"}, f.Body.CameraMakes)
		assert.Equal(t, []string{"A7IV", "Mavic 3"}, f.Body.CameraModels)

		assert.Equal(t, map[string]int64{"DJI": 1, "Sony": 2}, facetCountsMap(f.Body.CameraMake))
		assert.Equal(t, map[string]int64{"Mavic 3": 1, "A7IV": 2}, facetCountsMap(f.Body.CameraModel))
		assert.Equal(t, map[string]int64{"Alice": 1, "Bob": 2}, facetCountsMap(f.Body.Person))
		assert.Equal(t, map[string]int64{"Germany": 2, "Munich": 1, "Bavaria": 1, "Berlin": 1}, facetCountsMap(f.Body.Location))
		assert.Equal(t, map[string]int64{"Red": 1, "Green": 1}, facetCountsMap(f.Body.Label))
		assert.Equal(t, map[string]int64{"1": 3, "2": 2, "3": 2, "4": 1, "5": 1}, facetCountsMap(f.Body.Rating))
		assert.Equal(t, map[string]int64{"pick": 1, "reject": 1}, facetCountsMap(f.Body.Flag))
		assert.Equal(t, map[string]int64{"29.97": 1}, facetCountsMap(f.Body.FPS))
		assert.Equal(t, map[string]int64{"pq": 1}, facetCountsMap(f.Body.HDR))
		assert.Equal(t, map[string]int64{"log": 1}, facetCountsMap(f.Body.ColorProfile))
		assert.Equal(t, map[string]int64{
			fmt.Sprintf("%d", loc1ID): 2,
			fmt.Sprintf("%d", loc2ID): 1,
		}, facetCountsMap(f.Body.StorageLocation))
		assert.Equal(t, map[string]int64{"ACTIVE": 3}, facetCountsMap(f.Body.LifecycleState))
		assert.Equal(t, map[string]int64{"UNLINKED": 2, "LINKED": 1}, facetCountsMap(f.Body.GraphStatus))
		assert.Equal(t, map[string]int64{"photo": 1, "video": 1, "audio": 1}, facetCountsMap(f.Body.MediaType))
	})

	t.Run("self-exclusion with cameraMake=DJI", func(t *testing.T) {
		f := getFacets("cameraMake=DJI")
		// Make facet still lists Sony with its full count.
		assert.Equal(t, map[string]int64{"DJI": 1, "Sony": 2}, facetCountsMap(f.Body.CameraMake))
		// Other facets count only DJI assets; 0-count options (Bob, Green, reject, audio, photo) are omitted.
		assert.Equal(t, map[string]int64{"Alice": 1}, facetCountsMap(f.Body.Person))
		assert.Equal(t, map[string]int64{"Red": 1}, facetCountsMap(f.Body.Label))
		assert.Equal(t, map[string]int64{"pick": 1}, facetCountsMap(f.Body.Flag))
		assert.Equal(t, map[string]int64{"video": 1}, facetCountsMap(f.Body.MediaType))
		assert.Equal(t, map[string]int64{"1": 1, "2": 1, "3": 1, "4": 1, "5": 1}, facetCountsMap(f.Body.Rating))
	})

	t.Run("flag self-excludes pick=pick", func(t *testing.T) {
		f := getFacets("pick=pick")
		assert.Equal(t, map[string]int64{"pick": 1, "reject": 1}, facetCountsMap(f.Body.Flag))
		assert.Equal(t, map[string]int64{"DJI": 1}, facetCountsMap(f.Body.CameraMake))
	})

	t.Run("explicit lifecycleState=ARCHIVED includes archived in other facets", func(t *testing.T) {
		f := getFacets("lifecycleState=ARCHIVED")
		assert.Equal(t, map[string]int64{"Canon": 1}, facetCountsMap(f.Body.CameraMake))
		assert.Equal(t, map[string]int64{"Carol": 1}, facetCountsMap(f.Body.Person))
		// Lifecycle facet excludes its own filter and reverts to default live states.
		assert.Equal(t, map[string]int64{"ACTIVE": 3}, facetCountsMap(f.Body.LifecycleState))
	})

	t.Run("flag uses newest catalog revision and matches pick filter", func(t *testing.T) {
		var nRev int64
		require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				StorageLocationID: loc1ID,
				NodeUuid:          "uuid-facet-rev",
				FilePath:          "/main/rev.jpg",
				FileName:          "rev.jpg",
				FileExt:           ".jpg",
				IndexingStatus:    "INDEXED_FULL",
				GraphStatus:       "UNLINKED",
				LifecycleState:    "ACTIVE",
			})
			if err != nil {
				return err
			}
			nRev = n.ID
			if _, err := q.UpsertCatalogAnnotation(ctx, sqlcgen.UpsertCatalogAnnotationParams{
				App: "lightroom", CatalogKey: "cat-1", NodeID: nRev, Pick: sql.NullString{String: "pick", Valid: true},
			}); err != nil {
				return err
			}
			// Newer catalog revision overrides pick -> reject.
			if _, err := q.UpsertCatalogAnnotation(ctx, sqlcgen.UpsertCatalogAnnotationParams{
				App: "captureone", CatalogKey: "cat-2", NodeID: nRev, Pick: sql.NullString{String: "reject", Valid: true},
			}); err != nil {
				return err
			}
			// What the snapshot projection writes for these two revisions.
			if err := q.UpsertCatalogAssetField(ctx, sqlcgen.UpsertCatalogAssetFieldParams{NodeID: nRev, Field: "pick", Value: "reject"}); err != nil {
				return err
			}
			// User-source pick tag on the same node must not override catalog pick.
			_, err = q.InsertAssetTag(ctx, sqlcgen.InsertAssetTagParams{
				NodeID: nRev, Tag: "pick", Source: "user", CreatedByUserID: adminUser,
			})
			return err
		}))
		f := getFacets("")
		assert.Equal(t, map[string]int64{"pick": 1, "reject": 2}, facetCountsMap(f.Body.Flag))
		req := withSessionCookie(http.MethodGet, "/api/v1/assets?pick=reject", adminCookie, nil)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		require.Equal(t, http.StatusOK, rr.Code)
		var list struct {
			Total int64 `json:"total"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &list))
		assert.Equal(t, int64(2), list.Total)
	})
}

func TestAssetFacetsSmartSelfExclusion(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	adminCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "alice", true, "local")

	const model = "ViT-B-32__openai"
	cfg := smartsearch.Config{Enabled: true, MLURL: "http://ml.invalid:3003", Model: model, MinScore: 0.18, MaxResults: 10}
	idx := smartsearch.NewIndex()
	idx.Reset(model)
	fake := &fakeCLIP{}
	srv.smartSearch = smartsearch.NewSearcher(idx, func() smartsearch.Config { return cfg }, func(smartsearch.Config) smartsearch.Encoder { return fake })

	var djiID, sonyID, canonLowID int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "smart-facets", RootPath: "/smart-facets", Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		insert := func(uuid, name, make_ string) int64 {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				StorageLocationID: loc.ID,
				NodeUuid:          uuid,
				FilePath:          "/smart-facets/" + name,
				FileName:          name,
				FileExt:           ".jpg",
				IndexingStatus:    "INDEXED_FULL",
				GraphStatus:       "UNLINKED",
				LifecycleState:    "ACTIVE",
				CameraMake:        sql.NullString{String: make_, Valid: true},
			})
			require.NoError(t, err)
			return n.ID
		}
		djiID = insert("sf-dji", "dji.jpg", "DJI")
		sonyID = insert("sf-sony", "sony.jpg", "Sony")
		canonLowID = insert("sf-canon", "canon.jpg", "Canon")
		return nil
	}))

	require.NoError(t, idx.Set(model, djiID, []smartsearch.Frame{{Vec: scoreVec(0.8)}}))
	require.NoError(t, idx.Set(model, sonyID, []smartsearch.Frame{{Vec: scoreVec(0.7)}}))
	require.NoError(t, idx.Set(model, canonLowID, []smartsearch.Frame{{Vec: scoreVec(0.05)}}))

	req := withSessionCookie(http.MethodGet, "/api/v1/assets/facets?smart=beach&cameraMake=DJI", adminCookie, nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())

	var out AssetFacetsOutput
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out.Body))

	// cameraMake excludes its own filter so Sony (above MinScore) stays visible,
	// while Canon (below MinScore) is still excluded by the smart query.
	assert.Equal(t, map[string]int64{"DJI": 1, "Sony": 1}, facetCountsMap(out.Body.CameraMake))
	// EncodeText is cached across the base and cleared-filter scoring passes.
	assert.Equal(t, int64(1), fake.calls.Load())
}

func TestAssetFacets10kTiming(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping 10k-row facet timing test in -short mode")
	}
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	adminCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "alice", true, "local")

	const total = 10000
	makes := []string{"DJI", "Sony", "Canon", "Nikon", "Fuji"}
	models := []string{"Mavic 3", "A7IV", "R5", "Z8", "X-T5"}
	people := []string{"Alice", "Bob", "Carol", "Dave", "Eve"}
	labels := []string{"Red", "Green", "Blue", "Yellow"}
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "main", RootPath: "/main", Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		for i := 0; i < total; i++ {
			ext := ".jpg"
			if i%3 == 0 {
				ext = ".mp4"
			}
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				StorageLocationID: loc.ID,
				NodeUuid:          fmt.Sprintf("uuid-bench-%d", i),
				FilePath:          fmt.Sprintf("/main/file_%d%s", i, ext),
				FileName:          fmt.Sprintf("file_%d%s", i, ext),
				FileExt:           ext,
				IndexingStatus:    "INDEXED_FULL",
				GraphStatus:       "UNLINKED",
				LifecycleState:    "ACTIVE",
				CameraMake:        sql.NullString{String: makes[i%len(makes)], Valid: true},
				CameraModel:       sql.NullString{String: models[i%len(models)], Valid: true},
			})
			if err != nil {
				return err
			}
			if i%2 == 0 {
				if err := q.InsertNodePerson(ctx, sqlcgen.InsertNodePersonParams{
					NodeID: n.ID, PersonName: people[i%len(people)], Source: "faces",
				}); err != nil {
					return err
				}
			}
			if i%4 == 0 {
				if err := q.UpsertEmbeddedAssetField(ctx, sqlcgen.UpsertEmbeddedAssetFieldParams{
					NodeID: n.ID, Field: "label", Value: labels[i%len(labels)],
				}); err != nil {
					return err
				}
				if err := q.UpsertEmbeddedAssetField(ctx, sqlcgen.UpsertEmbeddedAssetFieldParams{
					NodeID: n.ID, Field: "rating", Value: fmt.Sprintf("%d", (i%5)+1),
				}); err != nil {
					return err
				}
			}
			if ext == ".mp4" {
				if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
					NodeID: n.ID, Source: "ffprobe", Key: "ffprobe:fps", Value: "29.97",
				}); err != nil {
					return err
				}
			}
		}
		return nil
	}))

	req := withSessionCookie(http.MethodGet, "/api/v1/assets/facets?cameraMake=DJI", adminCookie, nil)
	rr := httptest.NewRecorder()
	start := time.Now()
	handler.ServeHTTP(rr, req)
	elapsed := time.Since(start)
	require.Equal(t, http.StatusOK, rr.Code, "body=%s", rr.Body.String())
	t.Logf("GET /api/v1/assets/facets?cameraMake=DJI on %d rows took %s (budget %s)", total, elapsed, assetFacets10kBudget)
	assert.Less(t, elapsed, assetFacets10kBudget, "facet response exceeded budget")

	reqAll := withSessionCookie(http.MethodGet, "/api/v1/assets/facets", adminCookie, nil)
	rrAll := httptest.NewRecorder()
	startAll := time.Now()
	handler.ServeHTTP(rrAll, reqAll)
	elapsedAll := time.Since(startAll)
	require.Equal(t, http.StatusOK, rrAll.Code, "body=%s", rrAll.Body.String())
	t.Logf("GET /api/v1/assets/facets (unfiltered) on %d rows took %s (budget %s)", total, elapsedAll, assetFacets10kBudget)
	assert.Less(t, elapsedAll, assetFacets10kBudget, "unfiltered facet response exceeded budget")
}
