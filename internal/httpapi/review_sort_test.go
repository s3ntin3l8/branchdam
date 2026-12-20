package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db"
)

// setCapturedAt stamps a node's capture time; nil clears it. The corrected
// time the queues sort on is generated from it.
func setCapturedAt(t *testing.T, database *db.DB, nodeID int64, at *int64) {
	t.Helper()
	_, err := database.ExecInTx(context.Background(),
		`UPDATE media_nodes SET captured_at_unix = ? WHERE id = ?`, at, nodeID)
	require.NoError(t, err)
}

func int64p(v int64) *int64 { return &v }

// gap seeds, in confidence order (0.95 first): gaps 30, 5, undated, 5, 100,
// undated. The default order is by confidence, so it differs from the gap
// order, and two equal gaps and two undated pairs exercise the id tie-break.
var reviewSortGaps = []*int64{int64p(30), int64p(5), nil, int64p(5), int64p(100), nil}

// TestAuditQueueSortByCaptureGap: sort=delta lists the closest pairs first,
// undated pairs last, id as the tie-break, and keyset paging across page
// boundaries neither skips nor repeats a row. The default order, the total
// and the filters are unchanged.
func TestAuditQueueSortByCaptureGap(t *testing.T) {
	t.Parallel()
	srv, database, _ := newReviewTestServer(t)
	locID := seedAuditLocation(t, database)
	conf := []float64{0.95, 0.90, 0.85, 0.80, 0.75, 0.70}
	edgeIDs := make([]int64, len(conf))
	for i, c := range conf {
		parent, child, edge := seedAuditQueueEntry(t, database, locID, c, 2, "stem")
		edgeIDs[i] = edge
		if gap := reviewSortGaps[i]; gap != nil {
			// Source is the parent: put it after the child on odd rows so
			// the absolute value matters.
			if i%2 == 0 {
				setCapturedAt(t, database, parent, int64p(1_000_000+*gap))
				setCapturedAt(t, database, child, int64p(1_000_000))
			} else {
				setCapturedAt(t, database, parent, int64p(1_000_000))
				setCapturedAt(t, database, child, int64p(1_000_000+*gap))
			}
		} else if i == 2 {
			setCapturedAt(t, database, parent, int64p(1_000_000)) // child undated
		}
	}

	// ids in expected gap order: 5 (edge 1), 5 (edge 3), 30, 100, then the
	// undated pairs by id.
	wantDelta := []int64{edgeIDs[1], edgeIDs[3], edgeIDs[0], edgeIDs[4], edgeIDs[2], edgeIDs[5]}

	walk := func(extra url.Values, limit int) (ids []int64, total int64) {
		var before int64
		for pages := 0; pages < 20; pages++ {
			v := url.Values{"limit": {fmt.Sprint(limit)}}
			for k, vs := range extra {
				v[k] = vs
			}
			if before != 0 {
				v.Set("beforeId", fmt.Sprint(before))
			}
			code, body := getQueue(t, srv, v)
			require.Equal(t, http.StatusOK, code)
			if len(body.Entries) == 0 {
				return ids, total
			}
			total = body.Total
			for _, e := range body.Entries {
				ids = append(ids, e.ID)
			}
			before = body.Entries[len(body.Entries)-1].ID
		}
		t.Fatal("paging did not terminate")
		return nil, 0
	}

	for _, limit := range []int{1, 2, 4, 10} {
		ids, total := walk(url.Values{"sort": {"delta"}}, limit)
		assert.Equal(t, wantDelta, ids, "limit=%d", limit)
		assert.Equal(t, int64(6), total)
	}

	// The reported gap is non-decreasing, nulls last.
	_, body := getQueue(t, srv, url.Values{"sort": {"delta"}, "limit": {"10"}})
	require.Len(t, body.Entries, 6)
	rr := serve(srv, adminReq(http.MethodGet, "/api/v1/edges/audit?sort=delta&limit=10", nil))
	var raw struct {
		Entries []struct {
			CaptureDeltaSeconds *int64 `json:"captureDeltaSeconds"`
		} `json:"entries"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &raw))
	var got []string
	for _, e := range raw.Entries {
		if e.CaptureDeltaSeconds == nil {
			got = append(got, "nil")
		} else {
			got = append(got, fmt.Sprint(*e.CaptureDeltaSeconds))
		}
	}
	assert.Equal(t, []string{"5", "5", "30", "100", "nil", "nil"}, got)

	// Default and explicit confidence sort keep the confidence order.
	for _, extra := range []url.Values{{}, {"sort": {"confidence"}}} {
		ids, total := walk(extra, 2)
		assert.Equal(t, edgeIDs, ids)
		assert.Equal(t, int64(6), total)
	}

	// Filters apply to the delta order and its total as well.
	ids, total := walk(url.Values{"sort": {"delta"}, "minConfidence": {"0.8"}}, 2)
	assert.Equal(t, []int64{edgeIDs[1], edgeIDs[3], edgeIDs[0], edgeIDs[2]}, ids)
	assert.Equal(t, int64(4), total)

	code, _ := getQueue(t, srv, url.Values{"sort": {"bogus"}})
	assert.Equal(t, http.StatusUnprocessableEntity, code)
}

// TestLocationSuggestionsSortByCaptureGap: sort=delta orders the pending
// proposals by the gap between the asset and its basis, undated last, with
// offset paging stable across page boundaries.
func TestLocationSuggestionsSortByCaptureGap(t *testing.T) {
	t.Parallel()
	srv, database, _ := newReviewTestServer(t)
	locID := seedAuditLocation(t, database)
	ctx := context.Background()

	// Same gaps as the edge test, created in 0..5 order so the default
	// (newest first) is the reverse.
	sugIDs := make([]int64, len(reviewSortGaps))
	for i, gap := range reviewSortGaps {
		parent, child, _ := seedAuditQueueEntry(t, database, locID, 0.5, 2, "stem")
		switch {
		case gap != nil && i%2 == 0:
			setCapturedAt(t, database, parent, int64p(2_000_000))
			setCapturedAt(t, database, child, int64p(2_000_000+*gap))
		case gap != nil:
			setCapturedAt(t, database, parent, int64p(2_000_000+*gap))
			setCapturedAt(t, database, child, int64p(2_000_000))
		case i == 2:
			setCapturedAt(t, database, parent, int64p(2_000_000)) // basis undated
		}
		sugIDs[i] = seedLocationSuggestion(t, database, child, parent, 38.7, -9.1)
	}
	_, err := database.ExecInTx(ctx,
		`UPDATE node_location_suggestions SET created_at = 1000 + id`)
	require.NoError(t, err)

	list := func(sort string, limit int) (ids []int64, total int64) {
		for off := 0; off < 20*limit; off += limit {
			q := fmt.Sprintf("/api/v1/location-suggestions?limit=%d&offset=%d", limit, off)
			if sort != "" {
				q += "&sort=" + sort
			}
			rr := serve(srv, adminReq(http.MethodGet, q, nil))
			require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
			var body struct {
				Suggestions []locationSuggestionDTO `json:"suggestions"`
				Total       int64                   `json:"total"`
			}
			require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &body))
			total = body.Total
			if len(body.Suggestions) == 0 {
				return ids, total
			}
			for _, s := range body.Suggestions {
				ids = append(ids, s.ID)
			}
		}
		t.Fatal("paging did not terminate")
		return nil, 0
	}

	// Gap 5 twice (ids 1,3 -> id DESC puts 3 first), 30, 100, undated by id DESC.
	wantDelta := []int64{sugIDs[3], sugIDs[1], sugIDs[0], sugIDs[4], sugIDs[5], sugIDs[2]}
	for _, limit := range []int{1, 2, 4, 10} {
		ids, total := list("delta", limit)
		assert.Equal(t, wantDelta, ids, "limit=%d", limit)
		assert.Equal(t, int64(6), total)
	}

	// Default order: newest first.
	wantDefault := []int64{sugIDs[5], sugIDs[4], sugIDs[3], sugIDs[2], sugIDs[1], sugIDs[0]}
	for _, sort := range []string{"", "confidence"} {
		ids, total := list(sort, 2)
		assert.Equal(t, wantDefault, ids)
		assert.Equal(t, int64(6), total)
	}

	rr := serve(srv, adminReq(http.MethodGet, "/api/v1/location-suggestions?sort=bogus", nil))
	assert.Equal(t, http.StatusUnprocessableEntity, rr.Code)
}

func TestLocationSuggestionsFilterByState(t *testing.T) {
	t.Parallel()
	srv, database, _ := newReviewTestServer(t)
	locID := seedAuditLocation(t, database)
	ctx := context.Background()

	var ids []int64
	for _, row := range []struct {
		gap        int64
		state      string
		reviewedAt *int64
	}{
		{30, "NEEDS_REVIEW", nil},
		{20, "CONFIRMED", int64p(2000)},
		{10, "NEEDS_REVIEW", nil},
		{5, "REJECTED", int64p(1000)},
		{50, "NEEDS_REVIEW", nil},
		{40, "CONFIRMED", int64p(2000)},
	} {
		parent, child, _ := seedAuditQueueEntry(t, database, locID, 0.5, 2, "stem")
		setCapturedAt(t, database, parent, int64p(2_000_000))
		setCapturedAt(t, database, child, int64p(2_000_000+row.gap))
		id := seedLocationSuggestion(t, database, child, parent, 38.7, -9.1)
		_, err := database.ExecInTx(ctx, `UPDATE node_location_suggestions
			SET state = ?1, reviewed_at = ?2, created_at = 100 + id,
			    reviewed_by_user_id = CASE WHEN ?2 IS NOT NULL THEN ?3 END
			WHERE id = ?4`, row.state, row.reviewedAt, srv.attribution.SystemUserID(), id)
		require.NoError(t, err)
		ids = append(ids, id)
	}

	for _, tc := range []struct {
		query string
		want  []int64
		total int64
	}{
		{"sort=delta&limit=2", []int64{ids[2], ids[0]}, 3},
		{"sort=delta&limit=2&offset=2", []int64{ids[4]}, 3},
		{"state=pending&sort=delta", []int64{ids[2], ids[0], ids[4]}, 3},
		{"state=decided", []int64{ids[5], ids[1], ids[3]}, 3},
		{"state=decided&sort=delta", []int64{ids[3], ids[1], ids[5]}, 3},
		{"state=all", []int64{ids[4], ids[2], ids[0], ids[5], ids[3], ids[1]}, 6},
		{"state=all&sort=delta", []int64{ids[2], ids[0], ids[4], ids[3], ids[1], ids[5]}, 6},
	} {
		t.Run(tc.query, func(t *testing.T) {
			rr := serve(srv, adminReq(http.MethodGet, "/api/v1/location-suggestions?"+tc.query, nil))
			require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
			var body struct {
				Suggestions []locationSuggestionDTO `json:"suggestions"`
				Total       int64                   `json:"total"`
			}
			require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &body))
			got := make([]int64, 0, len(body.Suggestions))
			for _, row := range body.Suggestions {
				got = append(got, row.ID)
			}
			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.total, body.Total)
		})
	}

	rr := serve(srv, adminReq(http.MethodGet, "/api/v1/location-suggestions?state=bogus", nil))
	assert.Equal(t, http.StatusUnprocessableEntity, rr.Code)
}

// TestAuditQueueOffsetPaging: offset returns the slice of the queue's own
// order, a page past the end is empty but still reports the total, and
// offset together with beforeId is a 422.
func TestAuditQueueOffsetPaging(t *testing.T) {
	t.Parallel()
	srv, database, _ := newReviewTestServer(t)
	locID := seedAuditLocation(t, database)
	conf := []float64{0.95, 0.90, 0.85, 0.80, 0.75}
	edgeIDs := make([]int64, len(conf))
	for i, c := range conf {
		_, _, edgeIDs[i] = seedAuditQueueEntry(t, database, locID, c, 2, "stem")
	}

	code, body := getQueue(t, srv, url.Values{"limit": {"2"}, "offset": {"2"}})
	require.Equal(t, http.StatusOK, code)
	require.Len(t, body.Entries, 2)
	require.Equal(t, edgeIDs[2], body.Entries[0].ID)
	require.Equal(t, edgeIDs[3], body.Entries[1].ID)
	require.EqualValues(t, 5, body.Total)

	code, body = getQueue(t, srv, url.Values{"limit": {"2"}, "offset": {"4"}})
	require.Equal(t, http.StatusOK, code)
	require.Len(t, body.Entries, 1)
	require.Equal(t, edgeIDs[4], body.Entries[0].ID)

	code, body = getQueue(t, srv, url.Values{"limit": {"2"}, "offset": {"10"}})
	require.Equal(t, http.StatusOK, code)
	require.Empty(t, body.Entries)
	require.EqualValues(t, 5, body.Total)

	code, _ = getQueue(t, srv, url.Values{"offset": {"2"}, "beforeId": {fmt.Sprint(edgeIDs[0])}})
	require.Equal(t, http.StatusUnprocessableEntity, code)
}

// TestAuditQueueCarriesCaptureUtcOffset: each end of an entry reports its own
// capture offset, and an end without one omits the field.
func TestAuditQueueCarriesCaptureUtcOffset(t *testing.T) {
	t.Parallel()
	srv, database, _ := newReviewTestServer(t)
	locID := seedAuditLocation(t, database)
	parent, _, _ := seedAuditQueueEntry(t, database, locID, 0.9, 2, "stem")
	_, err := database.ExecInTx(context.Background(),
		`UPDATE media_nodes SET capture_utc_offset_min = 480 WHERE id = ?`, parent)
	require.NoError(t, err)

	rr := serve(srv, adminReq(http.MethodGet, "/api/v1/edges/audit", nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var body struct {
		Entries []struct {
			SourceNodeID int64        `json:"sourceNodeId"`
			SourceNode   auditNodeDTO `json:"sourceNode"`
			TargetNode   auditNodeDTO `json:"targetNode"`
		} `json:"entries"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &body))
	require.Len(t, body.Entries, 1)
	e := body.Entries[0]
	require.Equal(t, parent, e.SourceNodeID)
	require.NotNil(t, e.SourceNode.CaptureUtcOffsetMin)
	assert.Equal(t, int64(480), *e.SourceNode.CaptureUtcOffsetMin)
	assert.Nil(t, e.TargetNode.CaptureUtcOffsetMin)
}

// TestLocationSuggestionsSortInterpolatedUsesCloserClip: sort=delta ranks an
// interpolated proposal by the smaller of its before and after gaps, and the
// card's captureDeltaSeconds reports the same number.
func TestLocationSuggestionsSortInterpolatedUsesCloserClip(t *testing.T) {
	t.Parallel()
	srv, database, _ := newReviewTestServer(t)
	locID := seedAuditLocation(t, database)
	ctx := context.Background()

	const base = int64(2_000_000)
	// (a) nearest mode, 10 min gap.
	pa, ca, _ := seedAuditQueueEntry(t, database, locID, 0.5, 2, "stem")
	setCapturedAt(t, database, ca, int64p(base))
	setCapturedAt(t, database, pa, int64p(base+600))
	a := seedLocationSuggestion(t, database, ca, pa, 38.7, -9.1)
	// (b) interpolated: before 2 h away, after 1 min away.
	pb, cb, _ := seedAuditQueueEntry(t, database, locID, 0.5, 2, "stem")
	_, afterB, _ := seedAuditQueueEntry(t, database, locID, 0.5, 2, "stem")
	setCapturedAt(t, database, cb, int64p(base))
	setCapturedAt(t, database, pb, int64p(base-7200))
	setCapturedAt(t, database, afterB, int64p(base+60))
	b := seedLocationSuggestion(t, database, cb, pb, 38.7, -9.1)
	_, err := database.ExecInTx(ctx,
		`UPDATE node_location_suggestions SET basis_after_node_id = ? WHERE id = ?`, afterB, b)
	require.NoError(t, err)
	// (c) nearest mode, 30 min gap.
	pc, cc, _ := seedAuditQueueEntry(t, database, locID, 0.5, 2, "stem")
	setCapturedAt(t, database, cc, int64p(base))
	setCapturedAt(t, database, pc, int64p(base+1800))
	c := seedLocationSuggestion(t, database, cc, pc, 38.7, -9.1)

	page := func(offset int) []locationSuggestionDTO {
		q := fmt.Sprintf("/api/v1/location-suggestions?sort=delta&limit=2&offset=%d", offset)
		rr := serve(srv, adminReq(http.MethodGet, q, nil))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var body struct {
			Suggestions []locationSuggestionDTO `json:"suggestions"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &body))
		return body.Suggestions
	}
	p1, p2 := page(0), page(2)
	require.Len(t, p1, 2)
	require.Len(t, p2, 1)
	assert.Equal(t, []int64{b, a}, []int64{p1[0].ID, p1[1].ID})
	assert.Equal(t, c, p2[0].ID)
	require.NotNil(t, p1[0].CaptureDeltaSeconds)
	assert.EqualValues(t, 60, *p1[0].CaptureDeltaSeconds)
	assert.EqualValues(t, 600, *p1[1].CaptureDeltaSeconds)
}

func TestCaptureDeltaSeconds(t *testing.T) {
	t.Parallel()
	nv := func(v int64) sql.NullInt64 { return sql.NullInt64{Int64: v, Valid: true} }
	none := sql.NullInt64{}
	got := func(p *int64) any {
		if p == nil {
			return nil
		}
		return *p
	}
	assert.Nil(t, captureDeltaSeconds(none, nv(5), nv(6)))
	assert.Nil(t, captureDeltaSeconds(nv(100), none, none))
	assert.EqualValues(t, 40, got(captureDeltaSeconds(nv(100), nv(60), none)))
	assert.EqualValues(t, 10, got(captureDeltaSeconds(nv(100), nv(0), nv(110))))
	assert.EqualValues(t, 110, got(captureDeltaSeconds(nv(100), none, nv(210))))
}
