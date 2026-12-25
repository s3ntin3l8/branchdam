package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	auditPkg "github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/inbox"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

type moveLibrary struct {
	t                *testing.T
	srv              *Server
	deps             pipeline.ScanDeps
	archive, exports string
}

func newMoveLibrary(t *testing.T) *moveLibrary {
	t.Helper()
	prober := probe.New()
	if !prober.HasExiftool() {
		t.Skip("exiftool not installed")
	}
	dir := func() string {
		d, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		return d
	}
	l := &moveLibrary{t: t, archive: dir(), exports: dir()}
	ctx := context.Background()
	l.srv = newAuditWiredServer(t, true, true, func(d *Deps) {
		var locations []storage.Location
		require.NoError(t, d.DB.InTx(ctx, func(q *sqlcgen.Queries) error {
			for _, loc := range []struct{ name, root, tier string }{
				{"archive", l.archive, "TIER3_MASTER_ARCHIVE"}, {"exports", l.exports, "TIER2_EXPORTS"},
			} {
				row, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
					Name: loc.name, RootPath: loc.root, Tier: loc.tier,
				})
				if err != nil {
					return err
				}
				locations = append(locations, storage.Location{ID: row.ID, Name: loc.name, RootPath: loc.root, Tier: loc.tier})
			}
			return nil
		}))
		var userID int64
		require.NoError(t, d.DB.InTx(ctx, func(q *sqlcgen.Queries) error {
			var err error
			userID, err = q.EnsureSystemUser(ctx)
			return err
		}))
		d.Guard = storage.NewGuard(locations)
		l.deps = pipeline.ScanDeps{DB: d.DB, Guard: d.Guard, Prober: prober}
		d.Inbox = inbox.NewPoller(d.DB, d.Guard, nil, inbox.WithFiling(l.deps, userID))
	})
	return l
}

func (l *moveLibrary) publishingOn() {
	l.t.Helper()
	require.NoError(l.t, l.srv.settingsStore.ActivatePublishing(context.Background(), "test",
		func(*sqlcgen.Queries) error { return nil }))
}

// file writes a file under root and indexes it as a scan does.
func (l *moveLibrary) file(root, name, content string) int64 {
	l.t.Helper()
	ctx := context.Background()
	path := filepath.Join(root, name)
	require.NoError(l.t, os.WriteFile(path, []byte(content), 0o644))
	info, err := os.Stat(path)
	require.NoError(l.t, err)
	loc, err := l.deps.Guard.Resolve(path)
	require.NoError(l.t, err)
	r, err := pipeline.ProcessFile(ctx, l.deps, loc, indexer.Record{Path: path, Size: info.Size(), ModTime: info.ModTime()})
	require.NoError(l.t, err)
	_, err = pipeline.Commit(ctx, l.srv.db, loc.ID, []pipeline.Result{*r}, 1)
	require.NoError(l.t, err)
	node, err := l.srv.db.Reader.GetLiveNodeByPath(ctx, path)
	require.NoError(l.t, err)
	return node.ID
}

func (l *moveLibrary) move(id int64, body, group string) (int, string) {
	l.t.Helper()
	rec := publishReq(l.t, l.srv, http.MethodPost, "/api/v1/assets/"+strconv.FormatInt(id, 10)+"/move-to-archive", body, group)
	return rec.Code, rec.Body.String()
}

func TestMoveToArchiveRoute(t *testing.T) {
	t.Parallel()
	l := newMoveLibrary(t)
	original := l.file(l.archive, "clip.mp4", "footage")
	render := l.file(l.exports, "trip.mp4", "the film")
	require.NoError(t, os.WriteFile(filepath.Join(l.exports, "trip.mp4.dam.json"),
		[]byte(`{"version":"1","project_name":"trip","files":["clip.mp4"]}`), 0o644))

	code, body := l.move(render, `{"as":"final"}`, "dam-admins")
	assert.Equal(t, http.StatusConflict, code, body)
	assert.Contains(t, body, "publishing is off")
	l.publishingOn()

	code, body = l.move(render, `{"as":"final"}`, "viewers")
	assert.Equal(t, http.StatusForbidden, code, body)
	assistant := auth.ContextWithOAuth(context.Background(), auth.Principal{
		Kind: auth.KindUser, Name: "alice", ExternalUID: "uid-alice",
		AuthProvider: auth.AuthProviderOAuth, UserID: 1, Authenticated: true,
	}, []string{"mcp:review"}, true)
	_, err := l.srv.handleMoveToArchive(assistant, &MoveToArchiveInput{ID: render})
	require.ErrorContains(t, err, "managed by an admin")

	code, body = l.move(render, `{"as":"edit"}`, "dam-admins")
	assert.Equal(t, http.StatusUnprocessableEntity, code, body)
	code, body = l.move(original, `{"as":"final"}`, "dam-admins")
	assert.Equal(t, http.StatusConflict, code, body)
	assert.Contains(t, body, "not in an exports location")
	assert.Equal(t, moveAvailable, publishOf(t, l.srv, render).Move)
	assert.True(t, publishOf(t, l.srv, render).MoveFinal, "a video can be a final")
	assert.Empty(t, publishOf(t, l.srv, original).Move)

	// As final, with its manifest. Filing outlasts the server's write
	// timeout, so the route clears it.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/assets/"+strconv.FormatInt(render, 10)+"/move-to-archive",
		strings.NewReader(`{"as":"final"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Authentik-Username", "someone")
	req.Header.Set("X-Authentik-Groups", "dam-admins")
	rec := httptest.NewRecorder()
	w := &deadlineRecordingWriter{ResponseWriter: rec}
	l.srv.Handler().ServeHTTP(w, req)
	code, body = rec.Code, rec.Body.String()
	require.Equal(t, http.StatusOK, code, body)
	require.NotEmpty(t, w.deadlines, "the route did not touch the write deadline")
	assert.True(t, w.deadlines[len(w.deadlines)-1].IsZero(), "write deadline = %v", w.deadlines)
	var out struct{ NodeID int64 }
	require.NoError(t, json.Unmarshal([]byte(body), &out))
	film, err := l.srv.db.Reader.GetMediaNodeByID(context.Background(), out.NodeID)
	require.NoError(t, err)
	assert.Contains(t, film.FilePath, filepath.Join(l.archive, "finals"))
	assert.FileExists(t, film.FilePath+".dam.json")
	assert.FileExists(t, filepath.Join(l.exports, "trip.mp4"))
	assert.Equal(t, movePending, publishOf(t, l.srv, render).Move)
	assert.Equal(t, "manual_publish", publishOf(t, l.srv, out.NodeID).Reason)
	_, _, found := findActorAuditRow(t, l.srv, auditPkg.EventMovedToArchive)
	assert.True(t, found)

	// As an edit of a photo.
	photo := l.file(l.archive, "IMG_1.jpg", jpegBytes(t, 10))
	web := l.file(l.exports, "IMG_1_web.jpg", jpegBytes(t, 200))
	code, body = l.move(web, `{"as":"edit","originalId":`+strconv.FormatInt(photo, 10)+`}`, "dam-admins")
	require.Equal(t, http.StatusOK, code, body)
	assert.FileExists(t, filepath.Join(l.archive, "IMG_1_edit_1.jpg"))
	assert.FileExists(t, filepath.Join(l.exports, "IMG_1_web.jpg"))

	// A copy publishing manages.
	require.NoError(t, l.srv.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		_, err := q.ReservePublishedCopy(context.Background(), sqlcgen.ReservePublishedCopyParams{
			SourceNodeID: original, Path: filepath.Join(l.exports, "managed.mp4"), Method: "LINK", State: "PENDING",
		})
		return err
	}))
	managed := l.file(l.exports, "managed.mp4", "a published copy")
	code, body = l.move(managed, `{"as":"final"}`, "dam-admins")
	assert.Equal(t, http.StatusConflict, code, body)
	assert.Contains(t, body, "publishing manages")
}

func jpegBytes(t *testing.T, shade uint8) string {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, 16, 16))
	for i := range img.Pix {
		img.Pix[i] = shade + uint8(i%16)
	}
	var buf bytes.Buffer
	require.NoError(t, jpeg.Encode(&buf, img, nil))
	return buf.String()
}
