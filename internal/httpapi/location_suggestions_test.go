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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/geotag"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// seedLocationSuggestion writes a proposal the way the worker writes it:
// an asset with no location of its own, and the point of the clip it was
// matched with. It returns the proposal's id.
func seedLocationSuggestion(t *testing.T, database *db.DB, nodeID, basisID int64, lat, lon float64) int64 {
	t.Helper()
	var id int64
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		row, err := q.InsertLocationSuggestion(context.Background(), sqlcgen.InsertLocationSuggestionParams{
			NodeID: nodeID, Lat: lat, Lon: lon, BasisNodeID: basisID,
			EvidenceJson: `{"windowMinutes":30,"neighbourCount":1,"spreadKm":0}`,
		})
		if err != nil {
			return err
		}
		id = row
		return nil
	})
	require.NoError(t, err)
	return id
}

func TestLocationSuggestionsReviewQueue(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	userSvc := srv.localAuth.users

	adminCookie, adminID := mintSessionForUser(t, database, userSvc, "admin", true, "local")
	enrichToken, _, err := patSvc.Mint(ctx, adminID, "enrich", []string{"mcp:enrich"}, 0)
	require.NoError(t, err)

	// Two assets: one with a location (the clip the point comes from) and
	// one without (the asset the point is proposed for).
	var basisID, nodeID int64
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "suggest", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		for i, name := range []string{"phone.mov", "camera.mp4"} {
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          fmt.Sprintf("0198ffff-0000-7000-8000-00000000000%d", i+1),
				StorageLocationID: loc.ID, FilePath: "/archive/" + name, FileName: name,
				FileExt: "mov", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED",
				LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			if i == 0 {
				basisID = node.ID
			} else {
				nodeID = node.ID
			}
		}
		return nil
	})
	require.NoError(t, err)

	suggestionID := seedLocationSuggestion(t, database, nodeID, basisID, 38.7223, -9.1393)

	// The queue lists the proposal, with the point named.
	type listOut struct {
		Suggestions []locationSuggestionDTO `json:"suggestions"`
		Total       int64                   `json:"total"`
	}
	got := getJSON[listOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/location-suggestions", adminCookie, nil))
	require.Len(t, got.Suggestions, 1)
	assert.Equal(t, int64(1), got.Total)
	row := got.Suggestions[0]
	assert.Equal(t, suggestionID, row.ID)
	assert.Equal(t, nodeID, row.NodeID)
	assert.Equal(t, basisID, row.BasisNodeID)
	assert.Equal(t, "NEEDS_REVIEW", row.State)
	assert.Equal(t, "Lisbon", row.City)
	assert.Equal(t, "PT", row.CountryCode)
	assert.Equal(t, "camera.mp4", row.Node.FileName)
	assert.Equal(t, "phone.mov", row.BasisNode.FileName)
	assert.Equal(t, "nearest", row.Mode)
	assert.Nil(t, row.BasisAfterNode)
	// The clip has no location of its own, so the proposal is not stale.
	assert.False(t, row.Located)

	// An assistant may read the queue but never decide: a suggestion
	// becomes a real location, and only a person sets one.
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, bearerJSON(http.MethodGet, "/api/v1/location-suggestions", enrichToken, ""))
	assert.Equal(t, http.StatusOK, rr.Code, "read body: %s", rr.Body.String())

	for _, req := range []*http.Request{
		bearerJSON(http.MethodPost, fmt.Sprintf("/api/v1/location-suggestions/%d/confirm", suggestionID), enrichToken, ""),
		bearerJSON(http.MethodPost, fmt.Sprintf("/api/v1/location-suggestions/%d/reject", suggestionID), enrichToken, ""),
		bearerJSON(http.MethodPost, "/api/v1/location-suggestions/bulk", enrichToken, fmt.Sprintf(`{"ids":[%d],"action":"confirm"}`, suggestionID)),
	} {
		rr = httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		assert.Contains(t, []int{http.StatusForbidden, http.StatusUnauthorized}, rr.Code,
			"%s %s: %s", req.Method, req.URL, rr.Body.String())
	}

	// A person rejects it.
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, fmt.Sprintf("/api/v1/location-suggestions/%d/reject", suggestionID), adminCookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, "reject body: %s", rr.Body.String())

	// The rejection is remembered and the asset is still unlocated.
	after := getJSON[listOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/location-suggestions?state=decided", adminCookie, nil))
	require.Len(t, after.Suggestions, 1)
	assert.Equal(t, "REJECTED", after.Suggestions[0].State)
	_, err = database.Reader.GetNodeLocation(ctx, nodeID)
	assert.Error(t, err, "a rejected suggestion must not locate the asset")

	// The audit log records the decision.
	rows, err := database.Reader.ListActorAudit(ctx, sqlcgen.ListActorAuditParams{
		Limit: 50, Offset: 0,
		Event: audit.EventLocationSuggestionRejected,
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "asset", rows[0].ResourceType)
	assert.Equal(t, fmt.Sprintf("%d", nodeID), rows[0].ResourceID.String)

	// A second rejection of the same proposal is a conflict, not a
	// second decision.
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, fmt.Sprintf("/api/v1/location-suggestions/%d/reject", suggestionID), adminCookie, nil))
	assert.Equal(t, http.StatusConflict, rr.Code, "body: %s", rr.Body.String())
}

func TestLocationSuggestionConfirmLocatesTheAsset(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	userSvc := srv.localAuth.users
	adminCookie, adminID := mintSessionForUser(t, database, userSvc, "admin", true, "local")

	var basisID, nodeID int64
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "suggest", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		for i, name := range []string{"phone.mov", "camera.mp4"} {
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          fmt.Sprintf("0198fffe-0000-7000-8000-00000000000%d", i+1),
				StorageLocationID: loc.ID, FilePath: "/archive/" + name, FileName: name,
				FileExt: "mov", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED",
				LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			if i == 0 {
				basisID = node.ID
			} else {
				nodeID = node.ID
			}
		}
		return nil
	})
	require.NoError(t, err)

	suggestionID := seedLocationSuggestion(t, database, nodeID, basisID, 38.7223, -9.1393)

	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, fmt.Sprintf("/api/v1/location-suggestions/%d/confirm", suggestionID), adminCookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, "confirm body: %s", rr.Body.String())

	// The asset is located, with the reviewer's name on it.
	loc, err := database.Reader.GetNodeLocation(ctx, nodeID)
	require.NoError(t, err)
	assert.Equal(t, "user", loc.Source)
	assert.Equal(t, "Lisbon", loc.City)
	require.True(t, loc.SetByUserID.Valid)
	assert.Equal(t, adminID, loc.SetByUserID.Int64)

	// The proposal is confirmed.
	row, err := database.Reader.GetLocationSuggestion(ctx, suggestionID)
	require.NoError(t, err)
	assert.Equal(t, "CONFIRMED", row.State)
	require.True(t, row.ReviewedAt.Valid)
	require.True(t, row.ReviewedByUserID.Valid)
	assert.Equal(t, adminID, row.ReviewedByUserID.Int64)

	// The audit log records the confirmation.
	rows, err := database.Reader.ListActorAudit(ctx, sqlcgen.ListActorAuditParams{
		Limit: 50, Offset: 0,
		Event: audit.EventLocationSuggestionConfirmed,
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, fmt.Sprintf("%d", nodeID), rows[0].ResourceID.String)
}

func TestLocationSuggestionBulk(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	userSvc := srv.localAuth.users
	adminCookie, _ := mintSessionForUser(t, database, userSvc, "admin", true, "local")

	var basisID int64
	var nodeIDs []int64
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "suggest", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		basis, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "0198fffd-0000-7000-8000-000000000001", StorageLocationID: loc.ID,
			FilePath: "/archive/phone.mov", FileName: "phone.mov", FileExt: "mov",
			IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		basisID = basis.ID
		for i := 2; i <= 4; i++ {
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          fmt.Sprintf("0198fffd-0000-7000-8000-00000000000%d", i),
				StorageLocationID: loc.ID,
				FilePath:          fmt.Sprintf("/archive/camera%d.mp4", i),
				FileName:          fmt.Sprintf("camera%d.mp4", i),
				FileExt:           "mp4", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED",
				LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			nodeIDs = append(nodeIDs, node.ID)
		}
		return nil
	})
	require.NoError(t, err)

	ids := make([]int64, 0, len(nodeIDs))
	for _, id := range nodeIDs {
		ids = append(ids, seedLocationSuggestion(t, database, id, basisID, 38.7223, -9.1393))
	}

	// Two confirmed, one rejected, in one call.
	body := fmt.Sprintf(`{"ids":[%d,%d,%d],"action":"confirm"}`, ids[0], ids[1], ids[2])
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, "/api/v1/location-suggestions/bulk", adminCookie, []byte(body)))
	require.Equal(t, http.StatusOK, rr.Code, "bulk body: %s", rr.Body.String())
	var out struct {
		OK        bool `json:"ok"`
		Confirmed int  `json:"confirmed"`
		Rejected  int  `json:"rejected"`
		Failed    int  `json:"failed"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out))
	assert.True(t, out.OK)
	assert.Equal(t, 3, out.Confirmed)
	assert.Equal(t, 0, out.Failed)

	// Every asset is located now.
	for _, id := range nodeIDs {
		loc, err := database.Reader.GetNodeLocation(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, "user", loc.Source)
	}

	// A bulk reject turns a fresh proposal down. The ones confirmed
	// above are already decided, so rejecting them again fails.
	freshID := seedLocationSuggestion(t, database, nodeIDs[0], basisID, 38.7223, -9.1393)
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, "/api/v1/location-suggestions/bulk", adminCookie,
		[]byte(fmt.Sprintf(`{"ids":[%d,%d],"action":"reject"}`, freshID, ids[0]))))
	require.Equal(t, http.StatusOK, rr.Code, "bulk body: %s", rr.Body.String())
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out))
	assert.Equal(t, 1, out.Rejected)
	assert.Equal(t, 1, out.Failed, "the already confirmed one cannot be rejected again")
	assert.False(t, out.OK)
}

func TestLocationSuggestionGeotagSetUserLocationIsUsed(t *testing.T) {
	t.Parallel()
	// The confirm path writes the location through the geotag helper, so
	// a person's location outranks the automatic evidence, exactly like a
	// manual location does.
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	userSvc := srv.localAuth.users
	adminCookie, _ := mintSessionForUser(t, database, userSvc, "admin", true, "local")

	var basisID, nodeID int64
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "suggest", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		for i, name := range []string{"phone.mov", "camera.mp4"} {
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          fmt.Sprintf("0198fffc-0000-7000-8000-00000000000%d", i+1),
				StorageLocationID: loc.ID, FilePath: "/archive/" + name, FileName: name,
				FileExt: "mov", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED",
				LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			if i == 0 {
				basisID = node.ID
			} else {
				nodeID = node.ID
			}
		}
		return nil
	})
	require.NoError(t, err)
	suggestionID := seedLocationSuggestion(t, database, nodeID, basisID, 38.7223, -9.1393)

	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, fmt.Sprintf("/api/v1/location-suggestions/%d/confirm", suggestionID), adminCookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, "confirm body: %s", rr.Body.String())

	// The geotag pass leaves a person's location alone.
	_, err = geotag.NewWorker(database, nil, nil).Run(ctx)
	require.NoError(t, err)
	loc, err := database.Reader.GetNodeLocation(ctx, nodeID)
	require.NoError(t, err)
	assert.Equal(t, "user", loc.Source)
	assert.Equal(t, "Lisbon", loc.City)
}

// A proposal whose asset has been located since -- a scan found GPS in the
// file, or a person set the place by hand -- is stale. Confirming it would
// silently replace the better point, so the decision is refused.
func TestConfirmLocationSuggestionRefusesAnAlreadyLocatedAsset(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	userSvc := srv.localAuth.users
	adminCookie, _ := mintSessionForUser(t, database, userSvc, "admin", true, "local")

	var basisID, nodeID int64
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "suggest", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		for i, name := range []string{"phone.mov", "camera.mp4"} {
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          fmt.Sprintf("0198fffb-0000-7000-8000-00000000000%d", i+1),
				StorageLocationID: loc.ID, FilePath: "/archive/" + name, FileName: name,
				FileExt: "mov", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED",
				LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			if i == 0 {
				basisID = node.ID
			} else {
				nodeID = node.ID
			}
		}
		return nil
	})
	require.NoError(t, err)

	// A person set the place by hand in the meantime.
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		return geotag.SetUserLocationTx(ctx, q, nodeID, 48.8566, 2.3522, 1)
	})
	require.NoError(t, err)

	suggestionID := seedLocationSuggestion(t, database, nodeID, basisID, 38.7223, -9.1393)

	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, fmt.Sprintf("/api/v1/location-suggestions/%d/confirm", suggestionID), adminCookie, nil))
	require.Equal(t, http.StatusConflict, rr.Code, "body: %s", rr.Body.String())

	// The place the person set is untouched, and the proposal waits.
	loc, err := database.Reader.GetNodeLocation(ctx, nodeID)
	require.NoError(t, err)
	assert.Equal(t, "Paris", loc.City)
	row, err := database.Reader.GetLocationSuggestion(ctx, suggestionID)
	require.NoError(t, err)
	assert.Equal(t, "NEEDS_REVIEW", row.State)

	// The queue marks the stale proposal, so the panel can offer only a
	// rejection for it: a confirm would be answered with a conflict.
	type listOut struct {
		Suggestions []locationSuggestionDTO `json:"suggestions"`
		Total       int64                   `json:"total"`
	}
	queue := getJSON[listOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/location-suggestions", adminCookie, nil))
	require.Len(t, queue.Suggestions, 1)
	assert.True(t, queue.Suggestions[0].Located, "a proposal whose clip is located must be marked stale")
}

// installExiftoolDouble puts a test double for exiftool on PATH and
// returns the path of the log it writes every tag it wrote to.
func installExiftoolDouble(t *testing.T) string {
	t.Helper()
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
	return logPath
}

// writtenTagCount counts how often a tag was written to a file.
func writtenTagCount(t *testing.T, logPath, tag string) int {
	t.Helper()
	data, err := os.ReadFile(logPath)
	if os.IsNotExist(err) {
		return 0
	}
	require.NoError(t, err)
	count := 0
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == tag {
			count++
		}
	}
	return count
}

// Confirming a proposal stamps the confirmed asset's own file with the
// place, the way a manual location does: the geotag pass never re-nominates
// a node whose location a person set, so kicking the worker would leave the
// file with an empty place.
func TestConfirmLocationSuggestionStampsTheAssetFile(t *testing.T) {
	logPath := installExiftoolDouble(t)

	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	parentPath := filepath.Join(root, "parent.jpg")
	childPath := filepath.Join(root, "child.jpg")
	require.NoError(t, os.WriteFile(parentPath, []byte("parent\n"), 0o644))
	require.NoError(t, os.WriteFile(childPath, []byte("child\n"), 0o644))

	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()

	var locID, parentID, childID int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "exports", RootPath: root, Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		locID = loc.ID
		parent, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "0198fffa-0000-7000-8000-000000000010", StorageLocationID: loc.ID,
			FilePath: parentPath, FileName: "parent.jpg", FileExt: ".jpg",
			SizeBytes: 7, IndexingStatus: "INDEXED_FULL", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		parentID = parent.ID
		child, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "0198fffa-0000-7000-8000-000000000011", StorageLocationID: loc.ID,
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

	// The camera clip (the child, with a winning parent) gets the point of
	// the clip shot alongside it (the parent).
	suggestionID := seedLocationSuggestion(t, database, childID, parentID, 38.7223, -9.1393)

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, withSessionCookie(http.MethodPost, fmt.Sprintf("/api/v1/location-suggestions/%d/confirm", suggestionID), cookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, "body: %s", rr.Body.String())

	data, err := os.ReadFile(logPath)
	require.NoError(t, err)
	writes := strings.Split(strings.TrimSpace(string(data)), "\n")
	assert.Contains(t, writes, "-XMP-photoshop:City=Lisbon")
	assert.Contains(t, writes, "-XMP-photoshop:Country=Portugal")

	row, err := database.Reader.GetLocationSuggestion(ctx, suggestionID)
	require.NoError(t, err)
	assert.True(t, row.StampedAt.Valid, "single confirm must mark stamped_at after stamping the file")

	// A standalone node (no winning parent edge) is skipped by InheritMetadata
	// and must leave stamped_at NULL.
	var standaloneID int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		standalonePath := filepath.Join(root, "standalone.jpg")
		if err := os.WriteFile(standalonePath, []byte("standalone\n"), 0o644); err != nil {
			return err
		}
		n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "0198fffa-0000-7000-8000-000000000012", StorageLocationID: locID,
			FilePath: standalonePath, FileName: "standalone.jpg", FileExt: ".jpg",
			SizeBytes: 11, IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		standaloneID = n.ID
		return nil
	}))
	skippedSugID := seedLocationSuggestion(t, database, standaloneID, parentID, 38.7223, -9.1393)
	rr = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, withSessionCookie(http.MethodPost, fmt.Sprintf("/api/v1/location-suggestions/%d/confirm", skippedSugID), cookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, "body: %s", rr.Body.String())

	skippedRow, err := database.Reader.GetLocationSuggestion(ctx, skippedSugID)
	require.NoError(t, err)
	assert.False(t, skippedRow.StampedAt.Valid, "skipped single confirm must leave stamped_at NULL")
}

// A bulk confirm decides a page of proposals in one request. The files
// themselves are stamped after the request, by the geotag worker: a page of
// files is a page of exiftool writes, and doing them inside the request
// would outlast the server's write timeout -- the browser would see a
// network error over decisions that were already applied.
func TestBulkLocationSuggestionStampsTheFilesAfterTheRequest(t *testing.T) {
	logPath := installExiftoolDouble(t)

	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()

	// Two proposals, each for an asset with a winning parent, so that
	// each one can be stamped.
	var locID int64
	var basisIDs, nodeIDs []int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "exports", RootPath: root, Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		locID = loc.ID
		for i := range 2 {
			parentPath := filepath.Join(root, fmt.Sprintf("parent%d.jpg", i))
			childPath := filepath.Join(root, fmt.Sprintf("child%d.jpg", i))
			for _, p := range []string{parentPath, childPath} {
				if err := os.WriteFile(p, []byte("bytes\n"), 0o644); err != nil {
					return err
				}
			}
			parent, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          fmt.Sprintf("0198fffb-0000-7000-8000-0000000001%02d", i),
				StorageLocationID: loc.ID, FilePath: parentPath,
				FileName: filepath.Base(parentPath), FileExt: ".jpg",
				SizeBytes: 6, IndexingStatus: "INDEXED_FULL", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			child, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          fmt.Sprintf("0198fffb-0000-7000-8000-0000000002%02d", i),
				StorageLocationID: loc.ID, FilePath: childPath,
				FileName: filepath.Base(childPath), FileExt: ".jpg",
				SizeBytes: 6, IndexingStatus: "INDEXED_FULL", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			if _, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
				SourceNodeID: parent.ID, TargetNodeID: child.ID, RelationshipType: "DERIVED_FROM",
				Confidence: 0.95, Tier: 2, Resolver: "stem", ReviewState: "AUTO_ACCEPTED",
			}); err != nil {
				return err
			}
			basisIDs = append(basisIDs, parent.ID)
			nodeIDs = append(nodeIDs, child.ID)
		}
		return nil
	}))

	srv.guard = storage.NewGuard([]storage.Location{{ID: locID, Name: "exports", RootPath: root, Tier: "TIER2_EXPORTS"}})
	srv.prober = probe.New()
	srv.cfgProvider = staticConfigProvider{cfg: &config.Config{
		Auth:     config.Auth{Mode: "both"},
		Metadata: config.Metadata{AutoInherit: true},
	}}
	worker := geotag.NewWorker(database, srv.guard, nil,
		geotag.WithAutoInherit(func() bool { return true }, srv.prober))
	srv.geotag = worker

	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")

	ids := make([]int64, 0, len(nodeIDs))
	for i, id := range nodeIDs {
		ids = append(ids, seedLocationSuggestion(t, database, id, basisIDs[i], 38.7223, -9.1393))
	}

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, withSessionCookie(http.MethodPost, "/api/v1/location-suggestions/bulk", cookie,
		[]byte(fmt.Sprintf(`{"ids":[%d,%d],"action":"confirm"}`, ids[0], ids[1]))))
	require.Equal(t, http.StatusOK, rr.Code, "body: %s", rr.Body.String())
	var out struct {
		OK        bool `json:"ok"`
		Confirmed int  `json:"confirmed"`
		Failed    int  `json:"failed"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out))
	assert.True(t, out.OK)
	assert.Equal(t, 2, out.Confirmed)
	assert.Equal(t, 0, out.Failed)

	// The decisions are applied, and no file was written inside the
	// request.
	for _, id := range nodeIDs {
		loc, err := database.Reader.GetNodeLocation(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, "user", loc.Source)
	}
	assert.Equal(t, 0, writtenTagCount(t, logPath, "-XMP-photoshop:City=Lisbon"),
		"the bulk confirm must not stamp a file inside the request")
	for _, id := range ids {
		row, err := database.Reader.GetLocationSuggestion(ctx, id)
		require.NoError(t, err)
		assert.False(t, row.StampedAt.Valid, "bulk confirm must leave stamped_at NULL until worker stamps")
	}

	// The worker stamps the files on its next pass.
	if _, err := worker.Run(ctx); err != nil {
		t.Fatalf("worker Run: %v", err)
	}
	assert.Equal(t, 2, writtenTagCount(t, logPath, "-XMP-photoshop:City=Lisbon"),
		"the worker must stamp the confirmed files")
	for _, id := range ids {
		row, err := database.Reader.GetLocationSuggestion(ctx, id)
		require.NoError(t, err)
		assert.True(t, row.StampedAt.Valid, "worker drain must mark stamped_at after stamping")
	}
}

func TestConfirmLocationSuggestionLeavesStampedAtNullWhenPlaceProbeFails(t *testing.T) {
	binDir := t.TempDir()
	logPath := filepath.Join(binDir, "writes.log")
	script := `#!/bin/sh
for arg in "$@"; do
  if [ "$arg" = "-overwrite_original" ]; then
    for w in "$@"; do
      case "$w" in
        ?*=*) printf '%s\n' "$w" >> "$EXIFTOOL_WRITE_LOG" ;;
      esac
    done
    echo "1 image files updated"
    exit 0
  fi
done
echo "simulated read timeout" >&2
exit 1
`
	require.NoError(t, os.WriteFile(filepath.Join(binDir, "exiftool"), []byte(script), 0o755))
	t.Setenv("EXIFTOOL_WRITE_LOG", logPath)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	parentPath := filepath.Join(root, "parent.jpg")
	childPath := filepath.Join(root, "child.jpg")
	require.NoError(t, os.WriteFile(parentPath, []byte("parent\n"), 0o644))
	require.NoError(t, os.WriteFile(childPath, []byte("child\n"), 0o644))

	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()

	var locID, parentID, childID int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "exports", RootPath: root, Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		locID = loc.ID
		parent, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "0198fffc-0000-7000-8000-000000000010", StorageLocationID: loc.ID,
			FilePath: parentPath, FileName: "parent.jpg", FileExt: ".jpg",
			SizeBytes: 7, IndexingStatus: "INDEXED_FULL", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
		})
		if err != nil {
			return err
		}
		parentID = parent.ID
		child, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid: "0198fffc-0000-7000-8000-000000000011", StorageLocationID: loc.ID,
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
	suggestionID := seedLocationSuggestion(t, database, childID, parentID, 38.7223, -9.1393)

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, withSessionCookie(http.MethodPost, fmt.Sprintf("/api/v1/location-suggestions/%d/confirm", suggestionID), cookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, "body: %s", rr.Body.String())

	row, err := database.Reader.GetLocationSuggestion(ctx, suggestionID)
	require.NoError(t, err)
	assert.False(t, row.StampedAt.Valid, "single confirm must leave stamped_at NULL when place probe failed")
}

// A proposal expired because its asset has since been located reports the
// already-located conflict rather than blaming the capture clock.
func TestExpiredLocatedSuggestionReportsAlreadyLocated(t *testing.T) {
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	adminCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")

	var basisID, nodeID int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "suggest", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		for i, name := range []string{"phone.mov", "camera.mp4"} {
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          fmt.Sprintf("0198fffc-0000-7000-8000-00000000000%d", i+1),
				StorageLocationID: loc.ID, FilePath: "/archive/" + name, FileName: name,
				FileExt: "mp4", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED",
				LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			if i == 0 {
				basisID = node.ID
			} else {
				nodeID = node.ID
			}
		}
		return nil
	}))

	suggestionID := seedLocationSuggestion(t, database, nodeID, basisID, 38.7223, -9.1393)
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		if err := geotag.SetUserLocationTx(ctx, q, nodeID, 48.8566, 2.3522, 1); err != nil {
			return err
		}
		n, err := q.ExpireLocatedPendingSuggestions(ctx, "[]")
		require.Equal(t, int64(1), n)
		return err
	}))

	for _, action := range []string{"confirm", "reject"} {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, fmt.Sprintf("/api/v1/location-suggestions/%d/%s", suggestionID, action), adminCookie, nil))
		require.Equal(t, http.StatusConflict, rr.Code, "%s body: %s", action, rr.Body.String())
		assert.Contains(t, rr.Body.String(), "the asset already has a location", "%s body", action)
		assert.NotContains(t, rr.Body.String(), "capture clock changed", "%s body", action)
	}

	// Clearing the asset's location leaves the suggestion expired; stale
	// decisions must report the neutral expiry rather than blaming the clock.
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		cleared, err := geotag.ClearUserLocationTx(ctx, q, nodeID)
		require.True(t, cleared)
		return err
	}))

	for _, action := range []string{"confirm", "reject"} {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, fmt.Sprintf("/api/v1/location-suggestions/%d/%s", suggestionID, action), adminCookie, nil))
		require.Equal(t, http.StatusConflict, rr.Code, "%s body: %s", action, rr.Body.String())
		assert.Contains(t, rr.Body.String(), "the suggestion expired and is no longer open for review", "%s body", action)
		assert.NotContains(t, rr.Body.String(), "capture clock changed", "%s body", action)
	}
}

// A proposal on a timelapse's first frame says it covers the whole set.
func TestLocationSuggestionsMarkAFrameSet(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	adminCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")

	var basisID, firstID int64
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "frames", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		ids := make([]int64, 0, 4)
		for i, name := range []string{"phone.mov", "TIMELAPSE_0001.JPG", "TIMELAPSE_0002.JPG", "TIMELAPSE_0003.JPG"} {
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          fmt.Sprintf("0198ffff-0000-7000-8000-0000000001%02d", i),
				StorageLocationID: loc.ID, FilePath: "/archive/001_0189/" + name, FileName: name,
				FileExt: strings.TrimPrefix(filepath.Ext(name), "."), IndexingStatus: "INDEXED_FULL",
				GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			ids = append(ids, node.ID)
		}
		basisID, firstID = ids[0], ids[1]
		for _, frame := range ids[2:] {
			if _, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
				SourceNodeID: firstID, TargetNodeID: frame, RelationshipType: "FRAME_OF",
				Confidence: 1, Tier: 1, Resolver: "frame_set", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
			}); err != nil {
				return err
			}
		}
		return nil
	})
	require.NoError(t, err)
	seedLocationSuggestion(t, database, firstID, basisID, 38.7223, -9.1393)

	type listOut struct {
		Suggestions []locationSuggestionDTO `json:"suggestions"`
	}
	got := getJSON[listOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/location-suggestions", adminCookie, nil))
	require.Len(t, got.Suggestions, 1)
	require.NotNil(t, got.Suggestions[0].FrameSet)
	assert.Equal(t, "timelapse", got.Suggestions[0].FrameSet.Kind)
	assert.Equal(t, 3, got.Suggestions[0].FrameSet.FrameCount)
}

// seedSuggestionPair makes the unlocated asset and the clip its proposal is
// taken from, and returns their ids.
func seedSuggestionPair(t *testing.T, database *db.DB, prefix string) (basisID, nodeID int64) {
	t.Helper()
	ctx := context.Background()
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "suggest", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		for i, name := range []string{"phone.mov", "camera.mp4"} {
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          fmt.Sprintf("%s-0000-7000-8000-00000000000%d", prefix, i+1),
				StorageLocationID: loc.ID, FilePath: "/archive/" + prefix + "/" + name, FileName: name,
				FileExt: "mov", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED",
				LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			if i == 0 {
				basisID = node.ID
			} else {
				nodeID = node.ID
			}
		}
		return nil
	})
	require.NoError(t, err)
	return basisID, nodeID
}

func TestAssetLocationSuggestionEndpoint(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	handler := srv.Handler()
	adminCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")
	basisID, nodeID := seedSuggestionPair(t, database, "0198fffd")

	path := fmt.Sprintf("/api/v1/assets/%d/location-suggestion", nodeID)

	// Nothing pending yet.
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, path, adminCookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	assert.Equal(t, "null", strings.TrimSpace(rr.Body.String()))

	suggestionID := seedLocationSuggestion(t, database, nodeID, basisID, 38.7223, -9.1393)
	got := getJSON[locationSuggestionDTO](t, handler, withSessionCookie(http.MethodGet, path, adminCookie, nil))
	assert.Equal(t, suggestionID, got.ID)
	assert.Equal(t, nodeID, got.NodeID)
	assert.Equal(t, basisID, got.BasisNodeID)
	assert.Equal(t, "NEEDS_REVIEW", got.State)
	assert.Equal(t, "Lisbon", got.City)
	assert.False(t, got.Located)

	// Decided: null again.
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, fmt.Sprintf("/api/v1/location-suggestions/%d/reject", suggestionID), adminCookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, path, adminCookie, nil))
	require.Equal(t, http.StatusOK, rr.Code)
	assert.Equal(t, "null", strings.TrimSpace(rr.Body.String()))

	// An unknown asset is a 404.
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/assets/999999/location-suggestion", adminCookie, nil))
	assert.Equal(t, http.StatusNotFound, rr.Code)
}

func TestLocationSuggestionConfirmAtAMovedPoint(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	adminCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")
	basisID, nodeID := seedSuggestionPair(t, database, "0198fffc")
	suggestionID := seedLocationSuggestion(t, database, nodeID, basisID, 38.7223, -9.1393)
	confirm := fmt.Sprintf("/api/v1/location-suggestions/%d/confirm", suggestionID)

	// Out of range: 422, and nothing changes.
	for _, body := range []string{`{"lat":91,"lon":0.5}`, `{"lat":10,"lon":181}`} {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, confirm, adminCookie, []byte(body)))
		assert.Equal(t, http.StatusUnprocessableEntity, rr.Code, "%s: %s", body, rr.Body.String())
	}
	row, err := database.Reader.GetLocationSuggestion(ctx, suggestionID)
	require.NoError(t, err)
	assert.Equal(t, "NEEDS_REVIEW", row.State)
	_, err = database.Reader.GetNodeLocation(ctx, nodeID)
	require.Error(t, err)

	// A moved point is what gets written.
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, confirm, adminCookie, []byte(`{"lat":41.1579,"lon":-8.6291}`)))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	loc, err := database.Reader.GetNodeLocation(ctx, nodeID)
	require.NoError(t, err)
	assert.Equal(t, "user", loc.Source)
	assert.InDelta(t, 41.1579, loc.Lat, 1e-9)
	assert.InDelta(t, -8.6291, loc.Lon, 1e-9)
	assert.False(t, loc.SuggestionID.Valid, "a moved pin is not an estimate")

	row, err = database.Reader.GetLocationSuggestion(ctx, suggestionID)
	require.NoError(t, err)
	assert.Equal(t, "CONFIRMED", row.State)
	var evidence map[string]any
	require.NoError(t, json.Unmarshal([]byte(row.EvidenceJson), &evidence))
	assert.Equal(t, true, evidence["adjusted"])
	assert.InDelta(t, 38.7223, evidence["originalLat"], 1e-9)
	assert.InDelta(t, -9.1393, evidence["originalLon"], 1e-9)
	assert.EqualValues(t, 30, evidence["windowMinutes"], "the worker's evidence is kept")
}

func TestLocationSuggestionConfirmWithoutBodyOrAtTheProposedPointIsNotAdjusted(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	adminCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")

	for i, body := range [][]byte{nil, []byte(`{"lat":38.7223,"lon":-9.1393}`)} {
		basisID, nodeID := seedSuggestionPair(t, database, fmt.Sprintf("0198ffa%d", i))
		id := seedLocationSuggestion(t, database, nodeID, basisID, 38.7223, -9.1393)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, fmt.Sprintf("/api/v1/location-suggestions/%d/confirm", id), adminCookie, body))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

		loc, err := database.Reader.GetNodeLocation(ctx, nodeID)
		require.NoError(t, err)
		assert.InDelta(t, 38.7223, loc.Lat, 1e-9)
		type locationOut struct {
			Location struct {
				Estimated            bool    `json:"estimated"`
				EstimatedFromNodeIDs []int64 `json:"estimatedFromNodeIds"`
			} `json:"location"`
		}
		path := fmt.Sprintf("/api/v1/assets/%d/location", nodeID)
		got := getJSON[locationOut](t, handler, withSessionCookie(http.MethodGet, path, adminCookie, nil))
		assert.True(t, got.Location.Estimated)
		assert.Equal(t, []int64{basisID}, got.Location.EstimatedFromNodeIDs)

		// Saving the same point by hand vouches for it.
		put := httptest.NewRecorder()
		handler.ServeHTTP(put, withSessionCookie(http.MethodPut, path, adminCookie, []byte(`{"lat":38.7223,"lon":-9.1393}`)))
		require.Equal(t, http.StatusOK, put.Code, put.Body.String())
		got = getJSON[locationOut](t, handler, withSessionCookie(http.MethodGet, path, adminCookie, nil))
		assert.False(t, got.Location.Estimated)
		assert.Empty(t, got.Location.EstimatedFromNodeIDs)

		row, err := database.Reader.GetLocationSuggestion(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, "CONFIRMED", row.State)
		assert.NotContains(t, row.EvidenceJson, "adjusted")
	}
}

// An interpolated proposal reports both clips it lies between.
func TestLocationSuggestionsReportAnInterpolatedProposal(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	adminCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")

	ids := map[string]int64{}
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "suggest", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		for i, name := range []string{"before.mov", "after.mov", "camera.mp4"} {
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          fmt.Sprintf("0198ffff-0000-7000-8000-00000000010%d", i+1),
				StorageLocationID: loc.ID, FilePath: "/archive/" + name, FileName: name,
				FileExt: "mov", IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED",
				LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			ids[name] = node.ID
		}
		_, err = q.InsertLocationSuggestion(ctx, sqlcgen.InsertLocationSuggestionParams{
			NodeID: ids["camera.mp4"], Lat: 38.7223, Lon: -9.1393, BasisNodeID: ids["before.mov"],
			BasisAfterNodeID: sql.NullInt64{Int64: ids["after.mov"], Valid: true},
			EvidenceJson:     `{"windowMinutes":30,"neighbourCount":2,"spreadKm":11,"mode":"interpolated","fraction":0.25}`,
		})
		return err
	})
	require.NoError(t, err)

	type listOut struct {
		Suggestions []locationSuggestionDTO `json:"suggestions"`
	}
	got := getJSON[listOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/location-suggestions", adminCookie, nil))
	require.Len(t, got.Suggestions, 1)
	row := got.Suggestions[0]
	assert.Equal(t, "interpolated", row.Mode)
	assert.Equal(t, ids["before.mov"], row.BasisNodeID)
	require.NotNil(t, row.BasisAfterNode)
	assert.Equal(t, ids["after.mov"], row.BasisAfterNode.ID)
	assert.Equal(t, "after.mov", row.BasisAfterNode.FileName)

	one := getJSON[*locationSuggestionDTO](t, handler, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/location-suggestion", ids["camera.mp4"]), adminCookie, nil))
	require.NotNil(t, one)
	assert.Equal(t, "interpolated", one.Mode)
	require.NotNil(t, one.BasisAfterNode)
	assert.Equal(t, "after.mov", one.BasisAfterNode.FileName)
}

// TestLocationSuggestionCarriesCaptureUtcOffset: the node's offset reaches the
// browser on each end of a proposal, and an end without one omits the field.
func TestLocationSuggestionCarriesCaptureUtcOffset(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	handler := srv.Handler()
	adminCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")
	basisID, nodeID := seedSuggestionPair(t, database, "0198fffc")
	_, err := database.ExecInTx(context.Background(),
		`UPDATE media_nodes SET capture_utc_offset_min = 480 WHERE id = ?`, nodeID)
	require.NoError(t, err)
	seedLocationSuggestion(t, database, nodeID, basisID, 38.7223, -9.1393)

	check := func(dto locationSuggestionDTO) {
		t.Helper()
		require.NotNil(t, dto.Node.CaptureUtcOffsetMin)
		assert.Equal(t, int64(480), *dto.Node.CaptureUtcOffsetMin)
		assert.Nil(t, dto.BasisNode.CaptureUtcOffsetMin)
	}
	list := getJSON[struct {
		Suggestions []locationSuggestionDTO `json:"suggestions"`
	}](t, handler, withSessionCookie(http.MethodGet, "/api/v1/location-suggestions", adminCookie, nil))
	require.Len(t, list.Suggestions, 1)
	check(list.Suggestions[0])
	check(getJSON[locationSuggestionDTO](t, handler, withSessionCookie(http.MethodGet,
		fmt.Sprintf("/api/v1/assets/%d/location-suggestion", nodeID), adminCookie, nil)))

	// On the wire the unset end has no key at all.
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, "/api/v1/location-suggestions", adminCookie, nil))
	var raw struct {
		Suggestions []struct {
			Node, BasisNode map[string]any
		} `json:"suggestions"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &raw))
	assert.EqualValues(t, 480, raw.Suggestions[0].Node["captureUtcOffsetMin"])
	assert.NotContains(t, raw.Suggestions[0].BasisNode, "captureUtcOffsetMin")
}

// Trashed or archived assets, bases, and after-bases are hidden from the
// location suggestions queue, total count, and asset-page hint without
// mutating the suggestion rows; restoring brings them back. MISSING stays
// listed. Confirming a hidden suggestion returns 409; rejecting succeeds.
func TestLocationSuggestionsFilterTrashedAndArchivedNodes(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	handler := srv.Handler()
	adminCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "admin", true, "local")

	setState := func(nodeID int64, state string) {
		t.Helper()
		_, err := database.ExecInTx(ctx, `UPDATE media_nodes SET lifecycle_state = ? WHERE id = ?`, state, nodeID)
		require.NoError(t, err)
	}

	var locID int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "suggest-lifecycle", RootPath: t.TempDir(), Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		locID = loc.ID
		return nil
	}))
	nextUUID := 0
	insertNode := func(name, state string) int64 {
		t.Helper()
		nextUUID++
		var id int64
		require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          fmt.Sprintf("0198ffee-0000-7000-8000-%012d", nextUUID),
				StorageLocationID: locID,
				FilePath:          "/archive/" + name,
				FileName:          name,
				FileExt:           "mp4",
				IndexingStatus:    "INDEXED_FULL",
				GraphStatus:       "UNLINKED",
				LifecycleState:    state,
			})
			if err != nil {
				return err
			}
			id = n.ID
			return nil
		}))
		return id
	}

	activeBasis := insertNode("active_basis.mov", "ACTIVE")
	activeNode := insertNode("active_asset.mp4", "ACTIVE")
	trashedNode := insertNode("trashed_asset.mp4", "TRASHED")
	afterNode := insertNode("after_asset.mp4", "ACTIVE")
	trashedAfterBasis := insertNode("trashed_after.mov", "TRASHED")

	activeSug := seedLocationSuggestion(t, database, activeNode, activeBasis, 38.7223, -9.1393)
	trashedAssetSug := seedLocationSuggestion(t, database, trashedNode, activeBasis, 38.7223, -9.1393)
	var trashedAfterSug int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		id, err := q.InsertLocationSuggestion(ctx, sqlcgen.InsertLocationSuggestionParams{
			NodeID:           afterNode,
			Lat:              38.7223,
			Lon:              -9.1393,
			BasisNodeID:      activeBasis,
			BasisAfterNodeID: sql.NullInt64{Int64: trashedAfterBasis, Valid: true},
			EvidenceJson:     `{"windowMinutes":30,"neighbourCount":2,"spreadKm":1,"mode":"interpolated","fraction":0.5}`,
		})
		if err != nil {
			return err
		}
		trashedAfterSug = id
		return nil
	}))

	type listOut struct {
		Suggestions []locationSuggestionDTO `json:"suggestions"`
		Total       int64                   `json:"total"`
	}
	listIDs := func(query string) ([]int64, int64) {
		t.Helper()
		got := getJSON[listOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/location-suggestions"+query, adminCookie, nil))
		ids := make([]int64, len(got.Suggestions))
		for i, s := range got.Suggestions {
			ids[i] = s.ID
		}
		return ids, got.Total
	}

	// Only the active suggestion is listed, with total = 1.
	ids, total := listIDs("")
	assert.Equal(t, []int64{activeSug}, ids)
	assert.Equal(t, int64(1), total)

	// suggestedPlace on the asset list tracks the basis lifecycle too:
	// present while the basis is ACTIVE, gone when TRASHED, back on restore.
	suggestedPlaceFor := func(nodeID int64) string {
		t.Helper()
		type assetListOut struct {
			Assets []struct {
				ID             int64  `json:"id"`
				SuggestedPlace string `json:"suggestedPlace"`
			} `json:"assets"`
		}
		got := getJSON[assetListOut](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?limit=50", adminCookie, nil))
		for _, a := range got.Assets {
			if a.ID == nodeID {
				return a.SuggestedPlace
			}
		}
		t.Fatalf("asset %d missing from /api/v1/assets", nodeID)
		return ""
	}
	assert.NotEmpty(t, suggestedPlaceFor(activeNode))
	assert.Empty(t, suggestedPlaceFor(afterNode))
	setState(activeBasis, "TRASHED")
	assert.Empty(t, suggestedPlaceFor(activeNode))
	setState(activeBasis, "ACTIVE")
	assert.NotEmpty(t, suggestedPlaceFor(activeNode))

	// Asset-page hint is null for the trashed asset and the asset with a trashed after-basis.
	for _, hiddenNodeID := range []int64{trashedNode, afterNode} {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, withSessionCookie(http.MethodGet, fmt.Sprintf("/api/v1/assets/%d/location-suggestion", hiddenNodeID), adminCookie, nil))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		assert.Equal(t, "null", strings.TrimSpace(rr.Body.String()))
	}

	// Confirming the trashed-asset suggestion is refused with 409 and writes no location.
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, fmt.Sprintf("/api/v1/location-suggestions/%d/confirm", trashedAssetSug), adminCookie, nil))
	require.Equal(t, http.StatusConflict, rr.Code, rr.Body.String())
	assert.Contains(t, rr.Body.String(), "trashed")
	_, err := database.Reader.GetNodeLocation(ctx, trashedNode)
	assert.ErrorIs(t, err, sql.ErrNoRows)

	// Confirming the suggestion with a trashed after-basis is also refused.
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, fmt.Sprintf("/api/v1/location-suggestions/%d/confirm", trashedAfterSug), adminCookie, nil))
	require.Equal(t, http.StatusConflict, rr.Code, rr.Body.String())
	_, err = database.Reader.GetNodeLocation(ctx, afterNode)
	assert.ErrorIs(t, err, sql.ErrNoRows)

	// Restoring the trashed asset brings its suggestion back unchanged.
	setState(trashedNode, "ACTIVE")
	ids, total = listIDs("")
	assert.ElementsMatch(t, []int64{activeSug, trashedAssetSug}, ids)
	assert.Equal(t, int64(2), total)

	// MISSING stays listed.
	setState(activeNode, "MISSING")
	ids, total = listIDs("")
	assert.ElementsMatch(t, []int64{activeSug, trashedAssetSug}, ids)
	assert.Equal(t, int64(2), total)

	// ARCHIVED is hidden and confirm is refused.
	setState(trashedNode, "ARCHIVED")
	ids, total = listIDs("")
	assert.Equal(t, []int64{activeSug}, ids)
	assert.Equal(t, int64(1), total)
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, fmt.Sprintf("/api/v1/location-suggestions/%d/confirm", trashedAssetSug), adminCookie, nil))
	require.Equal(t, http.StatusConflict, rr.Code, rr.Body.String())

	// Reject stays allowed on a trashed asset, and the decided row stays hidden while trashed.
	setState(trashedNode, "TRASHED")
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, withSessionCookie(http.MethodPost, fmt.Sprintf("/api/v1/location-suggestions/%d/reject", trashedAssetSug), adminCookie, nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	ids, total = listIDs("?state=decided")
	assert.Empty(t, ids)
	assert.Equal(t, int64(0), total)
	ids, total = listIDs("?state=all")
	assert.Equal(t, []int64{activeSug}, ids)
	assert.Equal(t, int64(1), total)
}
