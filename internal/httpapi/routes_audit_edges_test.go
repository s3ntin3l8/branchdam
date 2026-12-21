package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/google/uuid"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/sse"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

func TestAuditQueueEmpty(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)
	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/edges/audit", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var got struct {
		Entries []any `json:"entries"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(got.Entries) != 0 {
		t.Errorf("entries = %v, want empty on a fresh database", got.Entries)
	}
}

// seedAuditQueueEntry inserts a NEEDS_REVIEW edge between two nodes in the
// given storage location, with a caller-supplied confidence. Returns the
// edge id so tests can chain further assertions on it. The pair of nodes
// is created on the fly (one parent, one child) since media_edges requires
// both endpoints to exist.
func seedAuditQueueEntry(t *testing.T, database *db.DB, locID int64, confidence float64, tier int64, resolver string) (parentID, childID, edgeID int64) {
	t.Helper()
	ctx := context.Background()
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		uniq := uuid.New().String()
		parent, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: uniq + "-p", StorageLocationID: locID,
			FilePath: "/seed/" + uniq + "-p.jpg", FileName: uniq + "-p.jpg", FileExt: ".jpg",
			SizeBytes: 1, MtimeUnix: 1, IndexingStatus: "INDEXED_SHALLOW",
			GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		parentID = parent.ID
		uniq2 := uuid.New().String()
		child, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: uniq2 + "-c", StorageLocationID: locID,
			FilePath: "/seed/" + uniq2 + "-c.jpg", FileName: uniq2 + "-c.jpg", FileExt: ".jpg",
			SizeBytes: 1, MtimeUnix: 1, IndexingStatus: "INDEXED_SHALLOW",
			GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		childID = child.ID
		row, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: parent.ID, TargetNodeID: child.ID, RelationshipType: "DERIVED_FROM",
			Confidence: confidence, Tier: tier, Resolver: resolver, EvidenceJson: "{}",
			ReviewState: "NEEDS_REVIEW",
		})
		if err != nil {
			return err
		}
		edgeID = row.ID
		return nil
	})
	if err != nil {
		t.Fatalf("seed audit entry (confidence=%.2f): %v", confidence, err)
	}
	return parentID, childID, edgeID
}

// seedAuditLocation creates a single storage location and returns its id.
func seedAuditLocation(t *testing.T, database *db.DB) int64 {
	t.Helper()
	var locID int64
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name: "audit-test", RootPath: t.TempDir(), Tier: "TIER1_LOCAL_SCRATCH",
			ReadOnly: 0, Prunable: 0,
		})
		locID = loc.ID
		return err
	})
	if err != nil {
		t.Fatalf("seed location: %v", err)
	}
	return locID
}

func TestAuditQueueKeysetPagination(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	locID := seedAuditLocation(t, database)

	// Seed five NEEDS_REVIEW edges with distinct confidences so the
	// (confidence DESC, id ASC) order is deterministic. The ordering
	// query is: 0.95, 0.90, 0.85, 0.80, 0.75.
	confidences := []float64{0.75, 0.95, 0.80, 0.90, 0.85}
	var firstID int64
	for _, c := range confidences {
		_, _, id := seedAuditQueueEntry(t, database, locID, c, 2, "test")
		if firstID == 0 {
			firstID = id
		}
	}

	// Fetch the first page with limit=2: should get the two highest-
	// confidence entries (0.95, 0.90) with total=5.
	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/edges/audit?limit=2", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("page 1 status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var page1 struct {
		Entries []struct {
			ID         int64   `json:"id"`
			Confidence float64 `json:"confidence"`
		} `json:"entries"`
		Total int64 `json:"total"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &page1); err != nil {
		t.Fatalf("unmarshal page 1: %v", err)
	}
	if len(page1.Entries) != 2 {
		t.Fatalf("page 1 entries = %d, want 2 (limit=2)", len(page1.Entries))
	}
	if page1.Total != 5 {
		t.Errorf("page 1 total = %d, want 5 (all NEEDS_REVIEW)", page1.Total)
	}
	if page1.Entries[0].Confidence != 0.95 || page1.Entries[1].Confidence != 0.90 {
		t.Errorf("page 1 confidences = [%.2f, %.2f], want [0.95, 0.90] (DESC)",
			page1.Entries[0].Confidence, page1.Entries[1].Confidence)
	}
	lastOnPage1 := page1.Entries[1].ID

	// Fetch the next page using beforeId = last ID of page 1. The keyset
	// comparison (confidence, id) < (0.90, lastOnPage1) must return
	// exactly the 0.85, 0.80, 0.75 entries in that order.
	rr = doJSON(t, srv.Handler(), http.MethodGet,
		fmt.Sprintf("/api/v1/edges/audit?limit=2&beforeId=%d", lastOnPage1), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("page 2 status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var page2 struct {
		Entries []struct {
			ID         int64   `json:"id"`
			Confidence float64 `json:"confidence"`
		} `json:"entries"`
		Total int64 `json:"total"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &page2); err != nil {
		t.Fatalf("unmarshal page 2: %v", err)
	}
	if len(page2.Entries) != 2 {
		t.Fatalf("page 2 entries = %d, want 2", len(page2.Entries))
	}
	if page2.Total != 5 {
		t.Errorf("page 2 total = %d, want 5 (consistent with page 1)", page2.Total)
	}
	if page2.Entries[0].Confidence != 0.85 || page2.Entries[1].Confidence != 0.80 {
		t.Errorf("page 2 confidences = [%.2f, %.2f], want [0.85, 0.80]",
			page2.Entries[0].Confidence, page2.Entries[1].Confidence)
	}
	for _, e := range page1.Entries {
		for _, f := range page2.Entries {
			if e.ID == f.ID {
				t.Errorf("edge %d appears on both page 1 and page 2 (pagination not stable)", e.ID)
			}
		}
	}

	// Fetch the final page (only 0.75 should remain).
	lastOnPage2 := page2.Entries[1].ID
	rr = doJSON(t, srv.Handler(), http.MethodGet,
		fmt.Sprintf("/api/v1/edges/audit?limit=2&beforeId=%d", lastOnPage2), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("page 3 status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var page3 struct {
		Entries []struct {
			ID         int64   `json:"id"`
			Confidence float64 `json:"confidence"`
		} `json:"entries"`
		Total int64 `json:"total"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &page3); err != nil {
		t.Fatalf("unmarshal page 3: %v", err)
	}
	if len(page3.Entries) != 1 {
		t.Fatalf("page 3 entries = %d, want 1 (the last one)", len(page3.Entries))
	}
	if page3.Total != 5 {
		t.Errorf("page 3 total = %d, want 5", page3.Total)
	}
	if page3.Entries[0].Confidence != 0.75 {
		t.Errorf("page 3 confidence = %.2f, want 0.75 (lowest)", page3.Entries[0].Confidence)
	}
}

// TestAuditQueueKeysetSharedConfidenceTieBreak verifies the keyset cursor's
// tie-break behavior when multiple edges share the same confidence. With
// ORDER BY confidence DESC, id ASC, the "after" condition is:
//
//	confidence < cursor.confidence
//	OR (confidence = cursor.confidence AND id > cursor.id)
//
// A naive lexicographic "<" comparison would include same-confidence edges
// with id < cursor.id (duplicates from the previous page) and exclude
// same-confidence edges with id > cursor.id (rows that belong on this
// page). This test seeds 4 edges at the same confidence and verifies
// the page boundary sits cleanly between them.
func TestAuditQueueKeysetSharedConfidenceTieBreak(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	locID := seedAuditLocation(t, database)

	// All 4 edges at confidence 0.90, ordered by id ASC.
	confidences := []float64{0.90, 0.90, 0.90, 0.90}
	var ids []int64
	for _, c := range confidences {
		_, _, id := seedAuditQueueEntry(t, database, locID, c, 2, "test")
		ids = append(ids, id)
	}

	// Page 1: limit=2 should return the two lowest-id edges.
	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/edges/audit?limit=2", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("page 1 status = %d", rr.Code)
	}
	var page1 struct {
		Entries []struct {
			ID int64 `json:"id"`
		} `json:"entries"`
		Total int64 `json:"total"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &page1); err != nil {
		t.Fatalf("unmarshal page 1: %v", err)
	}
	if len(page1.Entries) != 2 {
		t.Fatalf("page 1 entries = %d, want 2", len(page1.Entries))
	}
	if page1.Total != 4 {
		t.Errorf("page 1 total = %d, want 4", page1.Total)
	}
	if page1.Entries[0].ID != ids[0] || page1.Entries[1].ID != ids[1] {
		t.Errorf("page 1 ids = [%d, %d], want [%d, %d]",
			page1.Entries[0].ID, page1.Entries[1].ID, ids[0], ids[1])
	}
	page1LastID := page1.Entries[1].ID

	// Page 2: beforeId=ids[1] should return the two highest-id edges,
	// not the ones already on page 1.
	rr = doJSON(t, srv.Handler(), http.MethodGet,
		fmt.Sprintf("/api/v1/edges/audit?limit=2&beforeId=%d", page1LastID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("page 2 status = %d", rr.Code)
	}
	var page2 struct {
		Entries []struct {
			ID int64 `json:"id"`
		} `json:"entries"`
		Total int64 `json:"total"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &page2); err != nil {
		t.Fatalf("unmarshal page 2: %v", err)
	}
	if len(page2.Entries) != 2 {
		t.Fatalf("page 2 entries = %d, want 2", len(page2.Entries))
	}
	if page2.Entries[0].ID != ids[2] || page2.Entries[1].ID != ids[3] {
		t.Errorf("page 2 ids = [%d, %d], want [%d, %d] (cursor tie-break inverted)",
			page2.Entries[0].ID, page2.Entries[1].ID, ids[2], ids[3])
	}
	for _, e := range page1.Entries {
		for _, f := range page2.Entries {
			if e.ID == f.ID {
				t.Errorf("edge %d appears on both page 1 and page 2 (tie-break inverted)", e.ID)
			}
		}
	}
}

// TestAuditQueueKeysetStableUnderMutation verifies the keyset pagination
// invariant that offset-based pagination violates: confirming an edge on
// page N must not cause page N+1 to duplicate or skip entries. The cursor
// is a row identity, not a position.
func TestAuditQueueKeysetStableUnderMutation(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	locID := seedAuditLocation(t, database)

	// Seed five edges.
	confidences := []float64{0.95, 0.90, 0.85, 0.80, 0.75}
	for _, c := range confidences {
		seedAuditQueueEntry(t, database, locID, c, 2, "test")
	}

	// Page 1: top two.
	rr := doJSON(t, srv.Handler(), http.MethodGet, "/api/v1/edges/audit?limit=2", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("page 1 status = %d", rr.Code)
	}
	var page1 struct {
		Entries []struct {
			ID int64 `json:"id"`
		} `json:"entries"`
		Total int64 `json:"total"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &page1); err != nil {
		t.Fatalf("unmarshal page 1: %v", err)
	}
	if page1.Total != 5 {
		t.Errorf("page 1 total = %d, want 5", page1.Total)
	}
	firstID := page1.Entries[0].ID
	lastOnPage1 := page1.Entries[1].ID

	// Confirm the second edge on page 1 (simulating a user clicking
	// Confirm on the second row). Total must drop to 4.
	confirmPath := fmt.Sprintf("/api/v1/edges/%d/confirm", lastOnPage1)
	rr = doJSON(t, srv.Handler(), http.MethodPost, confirmPath, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("confirm status = %d, body = %s", rr.Code, rr.Body.String())
	}

	// Page 2 using the original cursor: must skip the confirmed edge
	// and return the remaining 3 edges, with total=4 (the full
	// NEEDS_REVIEW count, not the cursor-restricted count -- this is
	// the whole point of computing total via a separate subquery).
	// Offset-based pagination would have re-fetched the same window
	// and either duplicated or skipped rows.
	rr = doJSON(t, srv.Handler(), http.MethodGet,
		fmt.Sprintf("/api/v1/edges/audit?limit=10&beforeId=%d", firstID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("page 2 status = %d", rr.Code)
	}
	var page2 struct {
		Entries []struct {
			ID         int64   `json:"id"`
			Confidence float64 `json:"confidence"`
		} `json:"entries"`
		Total int64 `json:"total"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &page2); err != nil {
		t.Fatalf("unmarshal page 2: %v", err)
	}
	// We asked for beforeId=firstID (the highest-confidence edge, 0.95).
	// Rows strictly before (0.95, firstID) are everything except 0.95
	// itself. The confirmed one (0.90) is gone, so we get 3 rows
	// (0.85, 0.80, 0.75) in confidence-DESC order. Total=4 because
	// the full NEEDS_REVIEW set (5) minus the confirmed (1) = 4.
	if page2.Total != 4 {
		t.Errorf("page 2 total = %d, want 4 (full NEEDS_REVIEW count, one confirmed)", page2.Total)
	}
	if len(page2.Entries) != 3 {
		t.Fatalf("page 2 entries = %d, want 3 (one was confirmed, cursor excludes firstID)", len(page2.Entries))
	}
	wantConfs := []float64{0.85, 0.80, 0.75}
	for i, e := range page2.Entries {
		if e.Confidence != wantConfs[i] {
			t.Errorf("page 2 entry %d confidence = %.2f, want %.2f", i, e.Confidence, wantConfs[i])
		}
	}
	// The confirmed edge must not appear.
	for _, e := range page2.Entries {
		if e.ID == lastOnPage1 {
			t.Errorf("confirmed edge %d still appears on page 2", e.ID)
		}
	}
}

// TestAuditQueueTotalConsistentWithEntries guards the COUNT(*) OVER()
// contract: total must match the number of NEEDS_REVIEW rows in the DB,
// regardless of the page size or cursor. A separate COUNT(*) would race
// with a confirm/reject between the two queries and can disagree; the
// single-scan window-count guarantees they cannot.
func TestAuditQueueTotalConsistentWithEntries(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	locID := seedAuditLocation(t, database)

	// 3 NEEDS_REVIEW + 2 AUTO_ACCEPTED. Total must report 3, not 5.
	for _, c := range []float64{0.95, 0.90, 0.85} {
		seedAuditQueueEntry(t, database, locID, c, 2, "test")
	}
	for _, c := range []float64{0.99, 0.98} {
		_, _, _ = seedAuditQueueEntry(t, database, locID, c, 1, "test")
		// Override to AUTO_ACCEPTED below.
	}
	// Set the last two edges to AUTO_ACCEPTED so they don't count.
	if err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		// ListAuditQueue returns NEEDS_REVIEW rows ordered by confidence
		// DESC, id ASC. The two highest-confidence seeded edges (0.99, 0.98)
		// are at the top; confirm them so only the 0.95/0.90/0.85 edges
		// remain in NEEDS_REVIEW.
		rows, err := q.ListAuditQueue(context.Background(), sqlcgen.ListAuditQueueParams{Limit: 2, Offset: 0})
		if err != nil {
			return err
		}
		for _, e := range rows {
			if _, err := q.ConfirmMediaEdge(context.Background(), sqlcgen.ConfirmMediaEdgeParams{
				ID: e.ID, ReviewedBy: sql.NullString{String: "test", Valid: true},
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("seed confirm: %v", err)
	}

	for _, limit := range []int{1, 2, 3, 10} {
		rr := doJSON(t, srv.Handler(), http.MethodGet,
			fmt.Sprintf("/api/v1/edges/audit?limit=%d", limit), nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("limit=%d status = %d", limit, rr.Code)
		}
		var got struct {
			Entries []any `json:"entries"`
			Total   int64 `json:"total"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
			t.Fatalf("limit=%d unmarshal: %v", limit, err)
		}
		if got.Total != 3 {
			t.Errorf("limit=%d: total = %d, want 3 (NEEDS_REVIEW only)", limit, got.Total)
		}
	}
}

func setAuditNodeLifecycle(t *testing.T, database *db.DB, nodeID int64, state string) {
	t.Helper()
	if _, err := database.ExecInTx(context.Background(),
		`UPDATE media_nodes SET lifecycle_state = ?, updated_at = unixepoch() WHERE id = ?`, state, nodeID); err != nil {
		t.Fatalf("set lifecycle %s: %v", state, err)
	}
}

type auditHideBody struct {
	Entries []struct {
		ID int64 `json:"id"`
	} `json:"entries"`
	Total     int64    `json:"total"`
	Resolvers []string `json:"resolvers"`
}

func getAuditHide(t *testing.T, srv *Server, path string) auditHideBody {
	t.Helper()
	rr := doJSON(t, srv.Handler(), http.MethodGet, path, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET %s = %d %s", path, rr.Code, rr.Body.String())
	}
	var got auditHideBody
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestAuditQueueHidesTrashedAndArchivedEnds(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	locID := seedAuditLocation(t, database)

	_, _, okEdge := seedAuditQueueEntry(t, database, locID, 0.9, 2, "visible_res")
	trashedParent, _, trashedEdge := seedAuditQueueEntry(t, database, locID, 0.8, 2, "trashed_res")
	_, archivedChild, archivedEdge := seedAuditQueueEntry(t, database, locID, 0.7, 2, "archived_res")
	missingParent, _, missingEdge := seedAuditQueueEntry(t, database, locID, 0.6, 2, "missing_res")
	setAuditNodeLifecycle(t, database, trashedParent, "TRASHED")
	setAuditNodeLifecycle(t, database, archivedChild, "ARCHIVED")
	setAuditNodeLifecycle(t, database, missingParent, "MISSING")

	got := getAuditHide(t, srv, "/api/v1/edges/audit")
	if got.Total != 2 || len(got.Entries) != 2 || got.Entries[0].ID != okEdge || got.Entries[1].ID != missingEdge {
		t.Fatalf("queue = %+v, want edges %d and %d (MISSING stays), total 2", got, okEdge, missingEdge)
	}
	for _, r := range got.Resolvers {
		if r == "trashed_res" || r == "archived_res" {
			t.Errorf("resolver %q of a hidden edge is listed: %v", r, got.Resolvers)
		}
	}
	if len(got.Resolvers) != 2 {
		t.Errorf("resolvers = %v, want visible_res and missing_res", got.Resolvers)
	}

	// Restore: the edge returns with its review state untouched.
	setAuditNodeLifecycle(t, database, trashedParent, "ACTIVE")
	got = getAuditHide(t, srv, "/api/v1/edges/audit")
	found := false
	for _, e := range got.Entries {
		found = found || e.ID == trashedEdge
	}
	if !found || got.Total != 3 {
		t.Fatalf("after restore queue = %+v, want edge %d back, total 3", got, trashedEdge)
	}
	_ = archivedEdge
	edge, err := database.Reader.GetMediaEdge(context.Background(), trashedEdge)
	if err != nil {
		t.Fatal(err)
	}
	state := edge.ReviewState
	if state != "NEEDS_REVIEW" {
		t.Errorf("review_state after hide/restore = %q, want NEEDS_REVIEW", state)
	}
}

func TestAuditQueueAssistantViewHidesTrashedAndArchivedEnds(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	locID := seedAuditLocation(t, database)

	_, _, liveEdge := seedAuditQueueEntry(t, database, locID, 0.9, 2, "assist")
	trashedParent, _, trashedEdge := seedAuditQueueEntry(t, database, locID, 0.8, 2, "assist")
	_, archivedChild, archivedEdge := seedAuditQueueEntry(t, database, locID, 0.7, 2, "assist")
	for _, id := range []int64{liveEdge, trashedEdge, archivedEdge} {
		if _, err := database.ExecInTx(context.Background(),
			`UPDATE media_edges SET review_state = 'CONFIRMED', review_source = 'assistant', reviewed_at = unixepoch() WHERE id = ?`, id); err != nil {
			t.Fatal(err)
		}
	}
	setAuditNodeLifecycle(t, database, trashedParent, "TRASHED")
	setAuditNodeLifecycle(t, database, archivedChild, "ARCHIVED")

	got := getAuditHide(t, srv, "/api/v1/edges/audit?reviewSource=assistant")
	if got.Total != 1 || len(got.Entries) != 1 || got.Entries[0].ID != liveEdge {
		t.Fatalf("assistant view = %+v, want only edge %d, total 1", got, liveEdge)
	}
}

func TestAuditQueueKeysetPagingSkipsHiddenEdges(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	locID := seedAuditLocation(t, database)

	want := map[int64]bool{}
	for i := 0; i < 6; i++ {
		parent, child, id := seedAuditQueueEntry(t, database, locID, 0.9-float64(i)*0.05, 2, "paging")
		switch i % 3 {
		case 1:
			setAuditNodeLifecycle(t, database, parent, "TRASHED")
		case 2:
			setAuditNodeLifecycle(t, database, child, "ARCHIVED")
		default:
			want[id] = true
		}
	}
	seen := map[int64]int{}
	path := "/api/v1/edges/audit?limit=1"
	for i := 0; i < 10; i++ {
		got := getAuditHide(t, srv, path)
		if len(got.Entries) == 0 {
			break
		}
		if got.Total != int64(len(want)) {
			t.Fatalf("total = %d, want %d", got.Total, len(want))
		}
		seen[got.Entries[0].ID]++
		path = fmt.Sprintf("/api/v1/edges/audit?limit=1&beforeId=%d", got.Entries[0].ID)
	}
	if len(seen) != len(want) {
		t.Fatalf("paged %v, want exactly %v", seen, want)
	}
	for id, n := range seen {
		if !want[id] || n != 1 {
			t.Errorf("edge %d seen %d times (visible=%v)", id, n, want[id])
		}
	}
}

func TestConfirmRejectEdgeNotFoundReturns404(t *testing.T) {
	t.Parallel()
	srv, _ := fullTestServer(t)

	rrConfirm := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/edges/999999/confirm", nil)
	if rrConfirm.Code != http.StatusNotFound {
		t.Errorf("confirm nonexistent edge status = %d, want 404, body = %s", rrConfirm.Code, rrConfirm.Body.String())
	}

	rrReject := doJSON(t, srv.Handler(), http.MethodPost, "/api/v1/edges/999999/reject", nil)
	if rrReject.Code != http.StatusNotFound {
		t.Errorf("reject nonexistent edge status = %d, want 404, body = %s", rrReject.Code, rrReject.Body.String())
	}
}

// TestConfirmEdgeRecomputesGraphStatus backs M3: confirming a NEEDS_REVIEW
// edge must flip the target node's graph_status to LINKED in the same
// request, not leave it stale until the next scan happens to re-resolve it.
func TestConfirmEdgeRecomputesGraphStatus(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	n1, n2 := seedTwoUnlinkedNodes(t, database)

	var edge sqlcgen.MediaEdge
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		edge, err = q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: n1.ID, TargetNodeID: n2.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 0.60, Tier: 2, Resolver: "test", ReviewState: "NEEDS_REVIEW",
		})
		return err
	}); err != nil {
		t.Fatalf("seed edge: %v", err)
	}

	before, err := database.Reader.GetMediaNodeByID(ctx, n2.ID)
	if err != nil {
		t.Fatalf("get target before confirm: %v", err)
	}
	if before.GraphStatus != "UNLINKED" {
		t.Fatalf("target graph_status before confirm = %q, want UNLINKED", before.GraphStatus)
	}

	rr := doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/edges/%d/confirm", edge.ID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("confirm status = %d, want 200, body = %s", rr.Code, rr.Body.String())
	}

	after, err := database.Reader.GetMediaNodeByID(ctx, n2.ID)
	if err != nil {
		t.Fatalf("get target after confirm: %v", err)
	}
	if after.GraphStatus != "LINKED" {
		t.Errorf("target graph_status after confirm = %q, want LINKED", after.GraphStatus)
	}
}

func TestConfirmEdgeTriggersAutoInherit(t *testing.T) {
	t.Parallel()
	exiftoolPath := requireExiftoolAndFFmpeg(t)

	root := t.TempDir()
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	parentPath := filepath.Join(resolved, "parent.jpg")
	childPath := filepath.Join(resolved, "child.jpg")
	makeTaggedFixtureJPEG(t, exiftoolPath, parentPath, map[string]string{
		"EXIF:Make": "SONY", "EXIF:LensModel": "FE 24-70mm F2.8 GM", "EXIF:SerialNumber": "1234567",
	})
	makeTaggedFixtureJPEG(t, exiftoolPath, childPath, nil)

	path := filepath.Join(t.TempDir(), "confirm-inherit.db")
	database, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	var locID int64
	var parent, child sqlcgen.MediaNode
	var edge sqlcgen.MediaEdge
	ctx := context.Background()
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "confirm-inherit-t2", RootPath: resolved, Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		locID = loc.ID

		parentHash, parentSize, parentMtime := fastHashOf(t, parentPath)
		parent, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-confirm-parent", StorageLocationID: locID, FilePath: parentPath, FileName: "parent.jpg",
			FileExt: "jpg", SizeBytes: parentSize, MtimeUnix: parentMtime, FastHash: &parentHash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
			CameraModel: sql.NullString{String: "ILCE-7M4", Valid: true},
		})
		if err != nil {
			return err
		}
		for _, kv := range []struct{ k, v string }{
			{"EXIF:Make", "SONY"}, {"EXIF:LensModel", "FE 24-70mm F2.8 GM"}, {"EXIF:SerialNumber", "1234567"},
		} {
			if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
				NodeID: parent.ID, Source: "exiftool", Key: kv.k, Value: kv.v,
			}); err != nil {
				return err
			}
		}

		childHash, childSize, childMtime := fastHashOf(t, childPath)
		child, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-confirm-child", StorageLocationID: locID, FilePath: childPath, FileName: "child.jpg",
			FileExt: "jpg", SizeBytes: childSize, MtimeUnix: childMtime, FastHash: &childHash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}

		edge, err = q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: parent.ID, TargetNodeID: child.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 0.65, Tier: 2, Resolver: "stem", ReviewState: "NEEDS_REVIEW",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	guard := storage.NewGuard([]storage.Location{{ID: locID, Name: "confirm-inherit-t2", RootPath: resolved, Tier: "TIER2_EXPORTS", ReadOnly: false}})
	srv := New(Deps{
		Config: &config.Config{
			Agent:    config.Agent{},
			Metadata: config.Metadata{AutoInherit: true},
		},
		DB: database, Prober: probe.New(), Guard: guard,
		Engine: graph.NewEngine(database, nil), Hub: sse.New(), Version: "test",

		agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})

	rr := doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/edges/%d/confirm", edge.ID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("confirm status = %d, want 200, body = %s", rr.Code, rr.Body.String())
	}

	rows, err := database.Reader.ListNodeMetadata(ctx, child.ID)
	if err != nil {
		t.Fatalf("list child node metadata: %v", err)
	}
	tagMap := map[string]string{}
	for _, r := range rows {
		tagMap[r.Key] = r.Value
	}
	if tagMap["EXIF:Make"] != "SONY" {
		t.Errorf("child EXIF:Make = %q, want SONY", tagMap["EXIF:Make"])
	}
	if tagMap["EXIF:LensModel"] != "FE 24-70mm F2.8 GM" {
		t.Errorf("child EXIF:LensModel = %q, want FE 24-70mm F2.8 GM", tagMap["EXIF:LensModel"])
	}
}

func TestConfirmEdgeTier3DoesNotInherit(t *testing.T) {
	t.Parallel()
	exiftoolPath := requireExiftoolAndFFmpeg(t)

	root := t.TempDir()
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	parentPath := filepath.Join(resolved, "parent.jpg")
	childPath := filepath.Join(resolved, "child.jpg")
	makeTaggedFixtureJPEG(t, exiftoolPath, parentPath, map[string]string{"EXIF:Make": "SONY"})
	makeTaggedFixtureJPEG(t, exiftoolPath, childPath, nil)

	path := filepath.Join(t.TempDir(), "confirm-t3.db")
	database, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	var locID int64
	var parent, child sqlcgen.MediaNode
	var edge sqlcgen.MediaEdge
	ctx := context.Background()
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "confirm-t3-loc", RootPath: resolved, Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		locID = loc.ID

		parentHash, parentSize, parentMtime := fastHashOf(t, parentPath)
		parent, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-t3-parent", StorageLocationID: locID, FilePath: parentPath, FileName: "parent.jpg",
			FileExt: "jpg", SizeBytes: parentSize, MtimeUnix: parentMtime, FastHash: &parentHash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: parent.ID, Source: "exiftool", Key: "EXIF:Make", Value: "SONY",
		}); err != nil {
			return err
		}

		childHash, childSize, childMtime := fastHashOf(t, childPath)
		child, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-t3-child", StorageLocationID: locID, FilePath: childPath, FileName: "child.jpg",
			FileExt: "jpg", SizeBytes: childSize, MtimeUnix: childMtime, FastHash: &childHash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}

		edge, err = q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: parent.ID, TargetNodeID: child.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 0.65, Tier: 3, Resolver: "heuristic", ReviewState: "NEEDS_REVIEW",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	guard := storage.NewGuard([]storage.Location{{ID: locID, Name: "confirm-t3-loc", RootPath: resolved, Tier: "TIER2_EXPORTS", ReadOnly: false}})
	srv := New(Deps{
		Config: &config.Config{
			Agent:    config.Agent{},
			Metadata: config.Metadata{AutoInherit: true},
		},
		DB: database, Prober: probe.New(), Guard: guard,
		Engine: graph.NewEngine(database, nil), Hub: sse.New(), Version: "test",

		agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})

	rr := doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/edges/%d/confirm", edge.ID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("confirm status = %d, want 200", rr.Code)
	}

	rows, err := database.Reader.ListNodeMetadata(ctx, child.ID)
	if err != nil {
		t.Fatalf("list child node metadata: %v", err)
	}
	for _, r := range rows {
		if r.Key == "EXIF:Make" {
			t.Errorf("child should not have inherited EXIF:Make from Tier 3 parent")
		}
	}
}

func TestConfirmTier3EdgeDoesNotTriggerAutoInheritEvenWithEligibleTier1Parent(t *testing.T) {
	t.Parallel()
	exiftoolPath := requireExiftoolAndFFmpeg(t)

	root := t.TempDir()
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	parent1Path := filepath.Join(resolved, "parent1.jpg")
	parent2Path := filepath.Join(resolved, "parent2.jpg")
	childPath := filepath.Join(resolved, "child.jpg")
	makeTaggedFixtureJPEG(t, exiftoolPath, parent1Path, map[string]string{"EXIF:Make": "SONY"})
	makeTaggedFixtureJPEG(t, exiftoolPath, parent2Path, map[string]string{"EXIF:Make": "NIKON"})
	makeTaggedFixtureJPEG(t, exiftoolPath, childPath, nil)

	path := filepath.Join(t.TempDir(), "confirm-t3-gate.db")
	database, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	var locID int64
	var child sqlcgen.MediaNode
	var t3Edge sqlcgen.MediaEdge
	ctx := context.Background()
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "confirm-t3-gate-loc", RootPath: resolved, Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		locID = loc.ID

		p1Hash, p1Size, p1Mtime := fastHashOf(t, parent1Path)
		p1, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-gate-p1", StorageLocationID: locID, FilePath: parent1Path, FileName: "parent1.jpg",
			FileExt: "jpg", SizeBytes: p1Size, MtimeUnix: p1Mtime, FastHash: &p1Hash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: p1.ID, Source: "exiftool", Key: "EXIF:Make", Value: "SONY",
		}); err != nil {
			return err
		}

		p2Hash, p2Size, p2Mtime := fastHashOf(t, parent2Path)
		p2, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-gate-p2", StorageLocationID: locID, FilePath: parent2Path, FileName: "parent2.jpg",
			FileExt: "jpg", SizeBytes: p2Size, MtimeUnix: p2Mtime, FastHash: &p2Hash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}

		childHash, childSize, childMtime := fastHashOf(t, childPath)
		child, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-gate-child", StorageLocationID: locID, FilePath: childPath, FileName: "child.jpg",
			FileExt: "jpg", SizeBytes: childSize, MtimeUnix: childMtime, FastHash: &childHash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}

		// Existing eligible Tier-1 parent (e.g. AUTO_ACCEPTED when autoInherit was disabled)
		if _, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: p1.ID, TargetNodeID: child.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 0.95, Tier: 1, Resolver: "sidecar", ReviewState: "AUTO_ACCEPTED",
		}); err != nil {
			return err
		}

		// Unconfirmed Tier-3 edge being acted on
		t3Edge, err = q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: p2.ID, TargetNodeID: child.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 0.65, Tier: 3, Resolver: "heuristic", ReviewState: "NEEDS_REVIEW",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	guard := storage.NewGuard([]storage.Location{{ID: locID, Name: "confirm-t3-gate-loc", RootPath: resolved, Tier: "TIER2_EXPORTS", ReadOnly: false}})
	srv := New(Deps{
		Config: &config.Config{
			Agent:    config.Agent{},
			Metadata: config.Metadata{AutoInherit: true},
		},
		DB: database, Prober: probe.New(), Guard: guard,
		Engine: graph.NewEngine(database, nil), Hub: sse.New(), Version: "test",

		agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})

	rr := doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/edges/%d/confirm", t3Edge.ID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("confirm status = %d, want 200", rr.Code)
	}

	// Confirming the Tier-3 edge must NOT trigger autoInherit even though an eligible Tier-1 parent exists
	rows, err := database.Reader.ListNodeMetadata(ctx, child.ID)
	if err != nil {
		t.Fatalf("list child node metadata: %v", err)
	}
	for _, r := range rows {
		if r.Key == "EXIF:Make" {
			t.Errorf("child unexpectedly inherited EXIF:Make when confirming a Tier-3 edge")
		}
	}
}

func TestConfirmEdgeAutoInheritDisabled(t *testing.T) {
	t.Parallel()
	exiftoolPath := requireExiftoolAndFFmpeg(t)

	root := t.TempDir()
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve root: %v", err)
	}
	parentPath := filepath.Join(resolved, "parent.jpg")
	childPath := filepath.Join(resolved, "child.jpg")
	makeTaggedFixtureJPEG(t, exiftoolPath, parentPath, map[string]string{"EXIF:Make": "SONY"})
	makeTaggedFixtureJPEG(t, exiftoolPath, childPath, nil)

	path := filepath.Join(t.TempDir(), "confirm-disabled.db")
	database, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	var locID int64
	var parent, child sqlcgen.MediaNode
	var edge sqlcgen.MediaEdge
	ctx := context.Background()
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "confirm-disabled-loc", RootPath: resolved, Tier: "TIER2_EXPORTS", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		locID = loc.ID

		parentHash, parentSize, parentMtime := fastHashOf(t, parentPath)
		parent, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-dis-parent", StorageLocationID: locID, FilePath: parentPath, FileName: "parent.jpg",
			FileExt: "jpg", SizeBytes: parentSize, MtimeUnix: parentMtime, FastHash: &parentHash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: parent.ID, Source: "exiftool", Key: "EXIF:Make", Value: "SONY",
		}); err != nil {
			return err
		}

		childHash, childSize, childMtime := fastHashOf(t, childPath)
		child, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "uuid-dis-child", StorageLocationID: locID, FilePath: childPath, FileName: "child.jpg",
			FileExt: "jpg", SizeBytes: childSize, MtimeUnix: childMtime, FastHash: &childHash,
			IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}

		edge, err = q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: parent.ID, TargetNodeID: child.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 0.65, Tier: 2, Resolver: "stem", ReviewState: "NEEDS_REVIEW",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	guard := storage.NewGuard([]storage.Location{{ID: locID, Name: "confirm-disabled-loc", RootPath: resolved, Tier: "TIER2_EXPORTS", ReadOnly: false}})
	srv := New(Deps{
		Config: &config.Config{
			Agent:    config.Agent{},
			Metadata: config.Metadata{AutoInherit: false},
		},
		DB: database, Prober: probe.New(), Guard: guard,
		Engine: graph.NewEngine(database, nil), Hub: sse.New(), Version: "test",

		agentKeyLookup: DefaultTestAgentKeyLookup(routeTestAgentKey)})

	rr := doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/edges/%d/confirm", edge.ID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("confirm status = %d, want 200", rr.Code)
	}

	rows, err := database.Reader.ListNodeMetadata(ctx, child.ID)
	if err != nil {
		t.Fatalf("list child node metadata: %v", err)
	}
	for _, r := range rows {
		if r.Key == "EXIF:Make" {
			t.Errorf("child should not have inherited EXIF:Make when AutoInherit is false")
		}
	}
}

// TestRejectEdgeRecomputesGraphStatus backs M3: rejecting a node's only
// AUTO_ACCEPTED edge must revert graph_status to UNLINKED, not leave it
// stuck at LINKED with nothing in the audit queue to explain why.
func TestRejectEdgeRecomputesGraphStatus(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	n1, n2 := seedTwoUnlinkedNodes(t, database)

	var edge sqlcgen.MediaEdge
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		edge, err = q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: n1.ID, TargetNodeID: n2.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 0.95, Tier: 1, Resolver: "test", ReviewState: "AUTO_ACCEPTED",
		})
		if err != nil {
			return err
		}
		// Simulate the graph engine having already set LINKED for this
		// AUTO_ACCEPTED edge, the state a real resolve pass would leave.
		return q.UpdateMediaNodeGraphStatus(ctx, sqlcgen.UpdateMediaNodeGraphStatusParams{ID: n2.ID, GraphStatus: "LINKED"})
	}); err != nil {
		t.Fatalf("seed edge: %v", err)
	}

	rr := doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/edges/%d/reject", edge.ID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("reject status = %d, want 200, body = %s", rr.Code, rr.Body.String())
	}

	after, err := database.Reader.GetMediaNodeByID(ctx, n2.ID)
	if err != nil {
		t.Fatalf("get target after reject: %v", err)
	}
	if after.GraphStatus != "UNLINKED" {
		t.Errorf("target graph_status after reject = %q, want UNLINKED (its only edge was just rejected)", after.GraphStatus)
	}
}

// TestRejectEdgeRecomputesGraphStatus_MixedEdges verifies that when a node
// has multiple parent candidate edges, rejecting one while another remains
// pending (NEEDS_REVIEW) recomputes graph_status to NEEDS_REVIEW (not UNLINKED).
func TestRejectEdgeRecomputesGraphStatus_MixedEdges(t *testing.T) {
	t.Parallel()
	srv, database := fullTestServer(t)
	ctx := context.Background()

	var loc sqlcgen.StorageLocation
	var n1, n2, n3 sqlcgen.MediaNode
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		loc, err = q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: t.Name(), RootPath: t.TempDir(), Tier: "TIER1_LOCAL_SCRATCH", ReadOnly: 0, Prunable: 0,
		})
		if err != nil {
			return err
		}
		n1, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-" + t.Name() + "-1", FilePath: "/p1-" + t.Name() + ".raw",
			FileName: "p1.raw", FileExt: "raw", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		n2, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-" + t.Name() + "-2", FilePath: "/target-" + t.Name() + ".jpg",
			FileName: "target.jpg", FileExt: "jpg", IndexingStatus: "INDEXED_FULL", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		n3, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			StorageLocationID: loc.ID, NodeUuid: "uuid-" + t.Name() + "-3", FilePath: "/p2-" + t.Name() + ".raw",
			FileName: "p2.raw", FileExt: "raw", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed nodes: %v", err)
	}

	var edge1, edge2 sqlcgen.MediaEdge
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		edge1, err = q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: n1.ID, TargetNodeID: n2.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 0.95, Tier: 1, Resolver: "test", ReviewState: "AUTO_ACCEPTED",
		})
		if err != nil {
			return err
		}
		edge2, err = q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: n3.ID, TargetNodeID: n2.ID, RelationshipType: "DERIVED_FROM",
			Confidence: 0.60, Tier: 2, Resolver: "test", ReviewState: "NEEDS_REVIEW",
		})
		return err
	}); err != nil {
		t.Fatalf("seed edges: %v", err)
	}

	// Reject edge1 (the AUTO_ACCEPTED one). Edge2 is still pending (NEEDS_REVIEW).
	rr := doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/edges/%d/reject", edge1.ID), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("reject status = %d, want 200, body = %s", rr.Code, rr.Body.String())
	}

	after, err := database.Reader.GetMediaNodeByID(ctx, n2.ID)
	if err != nil {
		t.Fatalf("get target after reject: %v", err)
	}
	if after.GraphStatus != "NEEDS_REVIEW" {
		t.Errorf("target graph_status after reject = %q, want NEEDS_REVIEW (edge2 is still pending review)", after.GraphStatus)
	}

	// 2. Reject edge2 as well: all parent candidate edges are now REJECTED -> graph_status reverts to UNLINKED.
	rr2 := doJSON(t, srv.Handler(), http.MethodPost, fmt.Sprintf("/api/v1/edges/%d/reject", edge2.ID), nil)
	if rr2.Code != http.StatusOK {
		t.Fatalf("reject edge2 status = %d, want 200, body = %s", rr2.Code, rr2.Body.String())
	}

	afterAllRejected, err := database.Reader.GetMediaNodeByID(ctx, n2.ID)
	if err != nil {
		t.Fatalf("get target after all rejected: %v", err)
	}
	if afterAllRejected.GraphStatus != "UNLINKED" {
		t.Errorf("target graph_status after all edges rejected = %q, want UNLINKED", afterAllRejected.GraphStatus)
	}
}
