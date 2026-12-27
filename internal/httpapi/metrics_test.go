package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/geo"
	"github.com/s3ntin3l8/branchdam/internal/geotag"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/transcribe"
)

// metricValue returns the sample of family{label="value"} in a scrape.
func metricValue(t *testing.T, body, family, label, value string) int64 {
	t.Helper()
	re := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(fmt.Sprintf(`%s{%s="%s"} `, family, label, value)) + `(\d+)$`)
	m := re.FindStringSubmatch(body)
	require.NotNil(t, m, "no sample %s{%s=%q} in:\n%s", family, label, value, body)
	n, err := strconv.ParseInt(m[1], 10, 64)
	require.NoError(t, err)
	return n
}

func (f *procFixture) scrape() string {
	f.t.Helper()
	rr := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(rr, adminReq(http.MethodGet, metricsPath, nil))
	require.Equal(f.t, http.StatusOK, rr.Code, rr.Body.String())
	require.Equal(f.t, metricsContentType, rr.Header().Get("Content-Type"))
	return rr.Body.String()
}

func TestMetricsFamilies(t *testing.T) {
	t.Parallel()
	f := newProcFixture(t, nil)
	body := f.scrape()
	for _, worker := range []string{
		"transcription", "ocr", "smartSearch", "faces", "summaries", "thumbnails", "hashBackfill", "rehash",
		"geotag", "captureOffset", "captureClock", "cameraNames", "tzBackfill",
	} {
		metricValue(t, body, "branchdam_worker_backlog", "worker", worker)
		metricValue(t, body, "branchdam_worker_failed", "worker", worker)
	}
	for _, st := range agentEventStatuses {
		metricValue(t, body, "branchdam_agent_events", "status", st)
	}
	for _, st := range immichSyncStatuses {
		metricValue(t, body, "branchdam_immich_sync", "status", st)
	}
	assert.EqualValues(t, 1, metricValue(t, body, "branchdam_build_info", "version", "test"))
}

func TestMetricsAgentEventCounts(t *testing.T) {
	t.Parallel()
	f := newProcFixture(t, nil)
	var failed int64
	f.tx(func(ctx context.Context, q *sqlcgen.Queries) error {
		for i := range 3 {
			row, err := q.EnqueueAgentEvent(ctx, sqlcgen.EnqueueAgentEventParams{
				EventUuid: fmt.Sprintf("ev-%d", i), AgentID: "a", EventType: "EVENT_NODE_DELETED", PayloadJson: "{}",
			})
			if err != nil {
				return err
			}
			failed = row.ID
		}
		return q.MarkAgentEventFailed(ctx, sqlcgen.MarkAgentEventFailedParams{ID: failed})
	})
	body := f.scrape()
	assert.EqualValues(t, 1, metricValue(t, body, "branchdam_agent_events", "status", "FAILED"))
	assert.EqualValues(t, 2, metricValue(t, body, "branchdam_agent_events", "status", "PENDING"))
	assert.EqualValues(t, 0, metricValue(t, body, "branchdam_agent_events", "status", "PROCESSED"))
}

func TestMetricsHashBacklogMatchesHashStatus(t *testing.T) {
	t.Parallel()
	f := newProcFixture(t, nil)
	f.node(nil)
	f.node(nil)
	hash := fmt.Sprintf("%064d", 1)
	f.node(&hash)

	rr := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(rr, adminReq(http.MethodGet, "/api/v1/processing/hash-status", nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var status struct {
		HashBackfill HashFiguresOut `json:"hashBackfill"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &status))
	require.EqualValues(t, 2, status.HashBackfill.Backlog)
	assert.Equal(t, status.HashBackfill.Backlog,
		metricValue(t, f.scrape(), "branchdam_worker_backlog", "worker", "hashBackfill"))
}

// The geotag counts duplicate the worker's claim queries, so pin them to
// what those return.
func TestMetricsGeotagCountsMatchWorkerQueries(t *testing.T) {
	t.Parallel()
	f := newProcFixture(t, nil)
	located := f.node(nil)
	f.node(nil)
	f.tx(func(ctx context.Context, q *sqlcgen.Queries) error {
		for key, value := range map[string]string{"Composite:GPSLatitude": "48.1", "Composite:GPSLongitude": "11.5"} {
			if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
				NodeID: located.ID, Source: "exiftool", Key: key, Value: value,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	ctx := context.Background()
	q := f.srv.db.Reader

	places, err := q.ListGeotagCandidates(ctx, sqlcgen.ListGeotagCandidatesParams{
		Version: geo.Version, Lim: 100, Exts: geotag.LocatableExtensionsJSON(),
	})
	require.NoError(t, err)
	require.Len(t, places, 1)
	placeCount, err := q.CountGeotagCandidates(ctx, sqlcgen.CountGeotagCandidatesParams{
		Version: geo.Version, Exts: geotag.LocatableExtensionsJSON(),
	})
	require.NoError(t, err)
	assert.EqualValues(t, len(places), placeCount)

	videos, err := q.ListDJITrackCandidates(ctx, sqlcgen.ListDJITrackCandidatesParams{
		IncludeUnpaired: int64(1), ProbeVersion: probe.Version, Lim: 100,
	})
	require.NoError(t, err)
	require.Len(t, videos, 2)
	videoCount, err := q.CountDJITrackCandidates(ctx, sqlcgen.CountDJITrackCandidatesParams{
		IncludeUnpaired: int64(1), ProbeVersion: probe.Version,
	})
	require.NoError(t, err)
	assert.EqualValues(t, len(videos), videoCount)

	f.tx(func(ctx context.Context, q *sqlcgen.Queries) error {
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: videos[0].ID, Source: "internal", Key: "DJI:TelemetryError",
			Value: fmt.Sprintf(`{"stamp":%q,"attempts":1,"retryAt":%d}`, videos[0].TrackStamp, clock.Unix()+3600),
		})
	})
	videos, err = q.ListDJITrackCandidates(ctx, sqlcgen.ListDJITrackCandidatesParams{
		IncludeUnpaired: int64(1), ProbeVersion: probe.Version, Lim: 100,
	})
	require.NoError(t, err)
	require.Len(t, videos, 1)
	videoCount, err = q.CountDJITrackCandidates(ctx, sqlcgen.CountDJITrackCandidatesParams{
		IncludeUnpaired: int64(1), ProbeVersion: probe.Version,
	})
	require.NoError(t, err)
	assert.EqualValues(t, 1, videoCount)
	failed, err := q.CountDJITrackSkipped(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 1, failed)

	// An expired marker is not a failure, and a TrackSkipped value, which is
	// not JSON, still counts beside it.
	expired, skipped := f.node(nil), f.node(nil)
	f.tx(func(ctx context.Context, q *sqlcgen.Queries) error {
		for id, kv := range map[int64][2]string{
			expired.ID: {"DJI:TelemetryError", `{"stamp":"old","attempts":1,"retryAt":1}`},
			skipped.ID: {"DJI:TrackSkipped", "1:1||v"},
		} {
			if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
				NodeID: id, Source: "internal", Key: kv[0], Value: kv[1],
			}); err != nil {
				return err
			}
		}
		return nil
	})
	failed, err = q.CountDJITrackSkipped(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 2, failed)
}

func TestMetricsAuthz(t *testing.T) {
	t.Parallel()
	srv, _, patSvc, userID := newPATTestServer(t)
	handler := srv.Handler()
	mint := func(scope string) string {
		token, _, err := patSvc.Mint(context.Background(), userID, scope, []string{scope}, 0)
		require.NoError(t, err)
		return token
	}
	status := func(headers map[string]string) int {
		req := httptest.NewRequest(http.MethodGet, metricsPath, nil)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		return rr.Code
	}
	bearer := func(token string) map[string]string { return map[string]string{"Authorization": "Bearer " + token} }

	assert.Equal(t, http.StatusOK, status(bearer(mint("metrics:read"))))
	assert.Equal(t, http.StatusForbidden, status(bearer(mint("mcp:read"))))
	assert.Equal(t, http.StatusForbidden, status(bearer(mint("pairings:write"))))
	assert.Equal(t, http.StatusForbidden, status(map[string]string{"X-API-Key": routeTestAgentKey}))
	assert.Equal(t, http.StatusForbidden, status(nil))

	_, _, err := patSvc.Mint(context.Background(), userID+1000, "x", []string{"metrics:read"}, 0)
	require.ErrorIs(t, err, auth.ErrPATOwnerNotAdmin)

	f := newProcFixture(t, nil)
	req := httptest.NewRequest(http.MethodGet, metricsPath, nil)
	req.Header.Set("X-Authentik-Username", "bob")
	req.Header.Set("X-Authentik-Groups", "dam-users")
	rr := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(rr, req)
	assert.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())
}

// Covers the backlog queries that only run for an enabled worker.
func TestMetricsEnabledWorkers(t *testing.T) {
	t.Parallel()
	f := newProcFixture(t, func(d *Deps) {
		d.Config.Transcribe.Enabled = true
		d.Config.Transcribe.URL = "http://127.0.0.1:1"
		d.Config.OCR.Enabled = true
		d.Config.OCR.URL = "http://127.0.0.1:1"
		d.Config.Faces.Enabled = true
		d.Config.Faces.MLURL = "http://127.0.0.1:1"
		d.Config.LLM.Enabled = true
		d.Config.LLM.BaseURL = "http://127.0.0.1:1"
		d.Config.LLM.Summaries.Enabled = true
		d.Config.Thumbnails.Enabled = true
		d.Config.Metadata.AutoLocation = true
	})
	f.node(nil)
	body := f.scrape()
	// A fresh video waits for its thumbnail and its telemetry read.
	assert.EqualValues(t, 1, metricValue(t, body, "branchdam_worker_backlog", "worker", "thumbnails"))
	assert.EqualValues(t, 1, metricValue(t, body, "branchdam_worker_backlog", "worker", "geotag"))
}

// An enabled worker with no engine URL never runs, and the thumbnail worker
// follows the boot setting, so neither may report a backlog.
func TestMetricsIdleWorkersReportNoBacklog(t *testing.T) {
	t.Parallel()
	f := newProcFixture(t, func(d *Deps) {
		d.Config.Transcribe.Enabled = true
		d.Config.OCR.Enabled = true
		d.Config.Faces.Enabled = true
		d.Config.Thumbnails.Enabled = true
		d.ThumbWorkerRunning = new(bool)
	})
	f.node(nil)
	body := f.scrape()
	for _, worker := range []string{"transcription", "ocr", "faces", "thumbnails"} {
		assert.EqualValues(t, 0, metricValue(t, body, "branchdam_worker_backlog", "worker", worker), worker)
	}
}

// With a fixed language hint the worker ignores the allowed-language list, so
// a transcript in another language must not count as backlog.
func TestMetricsTranscriptionBacklogHonoursLanguageHint(t *testing.T) {
	t.Parallel()
	f := newProcFixture(t, func(d *Deps) {
		d.Config.Transcribe.Enabled = true
		d.Config.Transcribe.URL = "http://127.0.0.1:1"
		d.Config.Transcribe.Model = "whisper"
		d.Config.Transcribe.Language = "de"
		d.Config.Transcribe.Languages = []string{"en"}
	})
	n := f.node(nil)
	f.tx(func(ctx context.Context, q *sqlcgen.Queries) error {
		return q.UpsertTranscript(ctx, sqlcgen.UpsertTranscriptParams{
			NodeID: n.ID, Language: "fr", Model: "whisper", Stamp: procStamp(n), State: "DONE",
			FilterVersion: transcribe.FilterVersion,
		})
	})
	assert.EqualValues(t, 0, metricValue(t, f.scrape(), "branchdam_worker_backlog", "worker", "transcription"))
}
