package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/ocr"
	"github.com/s3ntin3l8/branchdam/internal/transcribe"
)

type enrichEntry struct {
	State     string `json:"state"`
	Reason    string `json:"reason"`
	UpdatedAt *int64 `json:"updatedAt"`
}

type enrichOut struct {
	NodeID      int64       `json:"nodeId"`
	Faces       enrichEntry `json:"faces"`
	SmartSearch enrichEntry `json:"smartSearch"`
	Transcript  enrichEntry `json:"transcript"`
	Ocr         enrichEntry `json:"ocr"`
	Summary     enrichEntry `json:"summary"`
}

// allWorkersOn turns every enrichment worker on, as the Usable checks see it.
func allWorkersOn() *config.Config {
	return &config.Config{
		Faces:       config.Faces{Enabled: true, MLURL: "http://127.0.0.1:1", Model: "buffalo_l"},
		SmartSearch: config.SmartSearch{Enabled: true, Model: "ViT-B-32"},
		Transcribe:  config.Transcribe{Enabled: true, URL: "http://127.0.0.1:1", Model: "whisper"},
		OCR:         config.OCR{Enabled: true, URL: "http://127.0.0.1:1"},
		LLM: config.LLM{Enabled: true, BaseURL: "http://127.0.0.1:1", Model: "llm",
			Summaries: config.LLMSummaries{Enabled: true}},
	}
}

type enrichSeed struct {
	done, failed, skipped, bare, still, master, proxy, archived, trashed sqlcgen.MediaNode
	setResult, export                                                    sqlcgen.MediaNode
}

func seedEnrichment(t *testing.T, database *db.DB) enrichSeed {
	t.Helper()
	ctx := context.Background()
	var seed enrichSeed
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "enrich", RootPath: "/enrich", Tier: "TIER3_MASTER_ARCHIVE",
		})
		if err != nil {
			return err
		}
		insert := func(name, ext, state string) (sqlcgen.MediaNode, error) {
			return q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: "en-" + name, StorageLocationID: loc.ID, FilePath: "/enrich/" + name + ext,
				FileName: name + ext, FileExt: ext, SizeBytes: 100, MtimeUnix: 1000,
				IndexingStatus: "INDEXED_FULL", GraphStatus: "LINKED", LifecycleState: state,
			})
		}
		for _, n := range []struct {
			dst       *sqlcgen.MediaNode
			name, ext string
			state     string
		}{
			{&seed.done, "done", ".mp4", "ACTIVE"}, {&seed.failed, "failed", ".mp4", "ACTIVE"},
			{&seed.skipped, "skipped", ".mp4", "ACTIVE"}, {&seed.bare, "bare", ".mp4", "ACTIVE"},
			{&seed.still, "still", ".jpg", "ACTIVE"}, {&seed.master, "master", ".mp4", "ACTIVE"},
			{&seed.proxy, "proxy", ".mp4", "ACTIVE"}, {&seed.archived, "archived", ".mp4", "ARCHIVED"},
			{&seed.trashed, "trashed", ".mp4", "TRASHED"},
			{&seed.setResult, "set-result", ".mp4", "ACTIVE"}, {&seed.export, "export", ".mp4", "ACTIVE"},
		} {
			if *n.dst, err = insert(n.name, n.ext, n.state); err != nil {
				return err
			}
		}
		if _, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: seed.master.ID, TargetNodeID: seed.proxy.ID, RelationshipType: "PROXY_OF",
			Confidence: 0.95, Tier: 2, Resolver: "filename_stem", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		}); err != nil {
			return err
		}

		for _, e := range []struct {
			target   sqlcgen.MediaNode
			resolver string
		}{{seed.setResult, "frame_set_result"}, {seed.export, "filename_stem"}} {
			if _, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
				SourceNodeID: seed.master.ID, TargetNodeID: e.target.ID, RelationshipType: "FINAL_EXPORT",
				Confidence: 0.95, Tier: 2, Resolver: e.resolver, EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
			}); err != nil {
				return err
			}
		}

		face := func(n sqlcgen.MediaNode, state, reason string) error {
			return q.UpsertFaceScanState(ctx, sqlcgen.UpsertFaceScanStateParams{
				NodeID: n.ID, State: state, Reason: reason, Model: "buffalo_l", Stamp: "1000:100",
			})
		}
		clip := func(n sqlcgen.MediaNode, state, reason string) error {
			return q.UpsertClipScanState(ctx, sqlcgen.UpsertClipScanStateParams{
				NodeID: n.ID, State: state, Reason: reason, Model: "ViT-B-32", Stamp: "1000:100", Version: "1",
			})
		}
		scan := func(n sqlcgen.MediaNode, state, msg string) error {
			return q.UpsertOcrScan(ctx, sqlcgen.UpsertOcrScanParams{NodeID: n.ID, Stamp: "1000:100", State: state, Error: msg})
		}
		transcript := func(n sqlcgen.MediaNode, state, msg string) error {
			if state == "DONE" {
				if err := q.InsertTranscriptSegment(ctx, sqlcgen.InsertTranscriptSegmentParams{
					NodeID: n.ID, StartMs: 0, EndMs: 1000, Text: "hello",
				}); err != nil {
					return err
				}
			}
			return q.UpsertTranscript(ctx, sqlcgen.UpsertTranscriptParams{
				NodeID: n.ID, Model: "whisper", Stamp: "1000:100", State: state, Error: msg,
			})
		}
		summary := func(n sqlcgen.MediaNode, state, msg string) error {
			tr, err := q.GetTranscript(ctx, n.ID)
			if err != nil {
				return err
			}
			_, err = q.UpsertTranscriptSummary(ctx, sqlcgen.UpsertTranscriptSummaryParams{
				NodeID: n.ID, Chapters: "[]", Model: "llm", Stamp: summaryStamp(tr), State: state, Error: msg,
			})
			return err
		}
		for _, step := range []func() error{
			func() error { return face(seed.done, "DONE", "") },
			func() error { return clip(seed.done, "DONE", "") },
			func() error { return scan(seed.done, "DONE", "") },
			func() error { return transcript(seed.done, "DONE", "") },
			func() error { return summary(seed.done, "DONE", "") },
			func() error { return face(seed.failed, "FAILED", "detector down") },
			func() error { return clip(seed.failed, "FAILED", "encoder down") },
			func() error { return scan(seed.failed, "FAILED", "ocr down") },
			func() error { return transcript(seed.failed, "FAILED", "whisper down") },
			func() error { return summary(seed.failed, "FAILED", "llm down") },
			func() error { return face(seed.skipped, "SKIPPED", "too small") },
			func() error { return clip(seed.skipped, "SKIPPED", "no frames") },
			func() error { return scan(seed.skipped, "SKIPPED", "too long") },
			func() error { return transcript(seed.skipped, "SKIPPED", "no audio stream") },
			func() error { return summary(seed.skipped, "DELETED", "") },
			// The master has a transcript but no OCR scan.
			func() error { return transcript(seed.master, "DONE", "") },
		} {
			if err := step(); err != nil {
				return err
			}
		}
		return nil
	}))
	return seed
}

func getEnrichment(t *testing.T, srv *Server, cookie string, id int64) enrichOut {
	t.Helper()
	return getJSON[enrichOut](t, srv.Handler(),
		withSessionCookie(http.MethodGet, "/api/v1/assets/"+strconv.FormatInt(id, 10)+"/enrichment", cookie, nil))
}

func TestAssetEnrichmentStoredStates(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	seed := seedEnrichment(t, database)
	srv.cfgProvider = staticConfigProvider{cfg: allWorkersOn()}
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "en-user", false, "local")

	done := getEnrichment(t, srv, cookie, seed.done.ID)
	assert.Equal(t, seed.done.ID, done.NodeID)
	for name, e := range map[string]enrichEntry{
		"faces": done.Faces, "smartSearch": done.SmartSearch, "transcript": done.Transcript,
		"ocr": done.Ocr, "summary": done.Summary,
	} {
		assert.Equal(t, "done", e.State, name)
		assert.NotNil(t, e.UpdatedAt, name)
	}

	failed := getEnrichment(t, srv, cookie, seed.failed.ID)
	for name, c := range map[string]struct {
		e      enrichEntry
		reason string
	}{
		"faces": {failed.Faces, "detector down"}, "smartSearch": {failed.SmartSearch, "encoder down"},
		"transcript": {failed.Transcript, "whisper down"}, "ocr": {failed.Ocr, "ocr down"},
		"summary": {failed.Summary, "llm down"},
	} {
		assert.Equal(t, "failed", c.e.State, name)
		assert.Equal(t, c.reason, c.e.Reason, name)
		assert.NotNil(t, c.e.UpdatedAt, name)
	}

	skipped := getEnrichment(t, srv, cookie, seed.skipped.ID)
	for name, c := range map[string]struct {
		e      enrichEntry
		reason string
	}{
		"faces": {skipped.Faces, "too small"}, "smartSearch": {skipped.SmartSearch, "no frames"},
		"transcript": {skipped.Transcript, "no audio stream"}, "ocr": {skipped.Ocr, "too long"},
		"summary": {skipped.Summary, "removed"},
	} {
		assert.Equal(t, "skipped", c.e.State, name)
		assert.Equal(t, c.reason, c.e.Reason, name)
		assert.Nil(t, c.e.UpdatedAt, name)
	}
}

func TestAssetEnrichmentPendingVersusDisabled(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	seed := seedEnrichment(t, database)
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "en-user", false, "local")

	srv.cfgProvider = staticConfigProvider{cfg: allWorkersOn()}
	on := getEnrichment(t, srv, cookie, seed.bare.ID)
	for name, e := range map[string]enrichEntry{
		"faces": on.Faces, "smartSearch": on.SmartSearch, "transcript": on.Transcript, "ocr": on.Ocr,
		"summary": on.Summary,
	} {
		assert.Equal(t, "pending", e.State, name)
		assert.Nil(t, e.UpdatedAt, name)
	}

	// With the settings off the same asset is disabled, never pending.
	srv.cfgProvider = staticConfigProvider{cfg: &config.Config{}}
	off := getEnrichment(t, srv, cookie, seed.bare.ID)
	for name, e := range map[string]enrichEntry{
		"faces": off.Faces, "smartSearch": off.SmartSearch, "transcript": off.Transcript, "ocr": off.Ocr,
		"summary": off.Summary,
	} {
		assert.Equal(t, "disabled", e.State, name)
	}

	// Summaries need llm.summaries.enabled on top of llm.enabled.
	cfg := allWorkersOn()
	cfg.LLM.Summaries.Enabled = false
	srv.cfgProvider = staticConfigProvider{cfg: cfg}
	assert.Equal(t, "disabled", getEnrichment(t, srv, cookie, seed.bare.ID).Summary.State)
	assert.Equal(t, "pending", getEnrichment(t, srv, cookie, seed.bare.ID).Transcript.State)

	// Transcription off: no transcript can arrive, so the summary is not pending.
	cfg = allWorkersOn()
	cfg.Transcribe.Enabled = false
	srv.cfgProvider = staticConfigProvider{cfg: cfg}
	noTr := getEnrichment(t, srv, cookie, seed.bare.ID)
	assert.Equal(t, "disabled", noTr.Transcript.State)
	assert.NotEqual(t, "pending", noTr.Summary.State)
	assert.Equal(t, "notApplicable", noTr.Summary.State)
}

func TestAssetEnrichmentStillImage(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	seed := seedEnrichment(t, database)
	srv.cfgProvider = staticConfigProvider{cfg: allWorkersOn()}
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "en-user", false, "local")

	got := getEnrichment(t, srv, cookie, seed.still.ID)
	assert.Equal(t, "notApplicable", got.Transcript.State)
	assert.Equal(t, "notApplicable", got.Summary.State)
	assert.Equal(t, "pending", got.Faces.State)
	assert.Equal(t, "pending", got.SmartSearch.State)
	assert.Equal(t, "pending", got.Ocr.State)

	// Not applicable wins over a worker that is off.
	srv.cfgProvider = staticConfigProvider{cfg: &config.Config{}}
	assert.Equal(t, "notApplicable", getEnrichment(t, srv, cookie, seed.still.ID).Transcript.State)
}

func TestAssetEnrichmentProxyReportsMaster(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	seed := seedEnrichment(t, database)
	srv.cfgProvider = staticConfigProvider{cfg: allWorkersOn()}
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "en-user", false, "local")

	got := getEnrichment(t, srv, cookie, seed.proxy.ID)
	// The master's DONE transcript, said so; the master has no OCR scan yet.
	assert.Equal(t, "done", got.Transcript.State)
	assert.Equal(t, "from the master", got.Transcript.Reason)
	assert.Equal(t, "pending", got.Ocr.State)
	assert.Equal(t, "from the master", got.Ocr.Reason)
	// Faces and CLIP skip a proxy: it is covered through its master.
	assert.Equal(t, "notApplicable", got.Faces.State)
	assert.NotEmpty(t, got.Faces.Reason)
	assert.Equal(t, "notApplicable", got.SmartSearch.State)

	// Same answer the transcript route gives for the proxy.
	tr := getJSON[struct {
		State        string `json:"state"`
		SourceNodeID int64  `json:"sourceNodeId"`
	}](t, srv.Handler(), withSessionCookie(http.MethodGet,
		"/api/v1/assets/"+strconv.FormatInt(seed.proxy.ID, 10)+"/transcript", cookie, nil))
	assert.Equal(t, seed.master.ID, tr.SourceNodeID)
	assert.Equal(t, "DONE", tr.State)
}

func TestAssetEnrichmentUnknownAndArchived(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	seed := seedEnrichment(t, database)
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "en-user", false, "local")
	handler := srv.Handler()
	for _, id := range []int64{987654, seed.archived.ID} {
		for _, suffix := range []string{"enrichment", "ocr"} {
			rr := httptest.NewRecorder()
			handler.ServeHTTP(rr, withSessionCookie(http.MethodGet,
				"/api/v1/assets/"+strconv.FormatInt(id, 10)+"/"+suffix, cookie, nil))
			assert.Equal(t, http.StatusNotFound, rr.Code, "%s of %d", suffix, id)
		}
	}
}

// A trashed node has no stored rows, so the sibling routes 404 on it; the
// enrichment route answers 200 with nothing applicable (pinned, not assumed).
func TestAssetEnrichmentTrashed(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	seed := seedEnrichment(t, database)
	srv.cfgProvider = staticConfigProvider{cfg: allWorkersOn()}
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "en-user", false, "local")
	got := getEnrichment(t, srv, cookie, seed.trashed.ID)
	for name, e := range map[string]enrichEntry{
		"faces": got.Faces, "smartSearch": got.SmartSearch, "transcript": got.Transcript, "ocr": got.Ocr,
	} {
		assert.Equal(t, "notApplicable", e.State, name)
	}
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, withSessionCookie(http.MethodGet,
		"/api/v1/assets/"+strconv.FormatInt(seed.trashed.ID, 10)+"/transcript", cookie, nil))
	assert.Equal(t, http.StatusNotFound, rr.Code)
}

// TestEnrichmentApplicabilityMatchesCandidates keeps the applicability SQL in
// step with the workers' candidate queries: for nodes with no stored row, a
// worker would pick the node up exactly when the applicability says yes.
func TestEnrichmentApplicabilityMatchesCandidates(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	seed := seedEnrichment(t, database)
	ctx := context.Background()
	q := database.Reader

	// A RAW covered by its camera JPEG.
	var raw, jpeg sqlcgen.MediaNode
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		for _, n := range []struct {
			dst *sqlcgen.MediaNode
			ext string
		}{{&raw, ".dng"}, {&jpeg, ".jpg"}} {
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: "en-pair" + n.ext, StorageLocationID: seed.still.StorageLocationID, FilePath: "/enrich/pair" + n.ext,
				FileName: "pair" + n.ext, FileExt: n.ext, SizeBytes: 100, MtimeUnix: 1000,
				IndexingStatus: "INDEXED_FULL", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			*n.dst = node
		}
		_, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: raw.ID, TargetNodeID: jpeg.ID, RelationshipType: "CAMERA_PAIR",
			Confidence: 0.95, Tier: 2, Resolver: "filename_stem", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	}))

	tr, err := q.ListTranscribeScanCandidates(ctx, sqlcgen.ListTranscribeScanCandidatesParams{
		Model: "whisper", Exts: transcribe.CandidateExtensionsJSON(), MaxAttempts: 3, MaxDuration: 120, Lim: 1000,
		AllowedLangs: "[]",
	})
	require.NoError(t, err)
	oc, err := q.ListOcrScanCandidates(ctx, sqlcgen.ListOcrScanCandidatesParams{
		Exts: ocr.CandidateExtensionsJSON(), MaxAttempts: 3, MaxFrames: 20, MinConfidence: 0.6, Lim: 1000,
	})
	require.NoError(t, err)
	fc, err := q.ListFaceScanCandidates(ctx, sqlcgen.ListFaceScanCandidatesParams{Model: "buffalo_l", Lim: 1000})
	require.NoError(t, err)
	cl, err := q.ListClipScanCandidates(ctx, sqlcgen.ListClipScanCandidatesParams{Model: "ViT-B-32", Version: "1", QualityVersion: "x", Lim: 1000})
	require.NoError(t, err)
	want := map[string]map[int64]bool{"transcribe": {}, "ocr": {}, "faces": {}, "clip": {}}
	for _, r := range tr {
		want["transcribe"][r.ID] = true
	}
	for _, r := range oc {
		want["ocr"][r.ID] = true
	}
	for _, r := range fc {
		want["faces"][r.ID] = true
	}
	for _, r := range cl {
		want["clip"][r.ID] = true
	}
	// Only nodes without stored rows are comparable: the candidate queries
	// also list rows that went stale.
	for _, n := range []sqlcgen.MediaNode{seed.bare, seed.still, seed.proxy, seed.archived, seed.setResult, seed.export, raw, jpeg} {
		a, err := srv.applicability(ctx, n.ID)
		require.NoError(t, err)
		got := map[string]bool{"transcribe": a.Transcribe == 1, "ocr": a.Ocr == 1, "faces": a.Faces == 1, "clip": a.Clip == 1}
		for name, applicable := range got {
			assert.Equal(t, want[name][n.ID], applicable, "%s of %s", name, n.FileName)
		}
	}
	paired, err := srv.applicability(ctx, raw.ID)
	require.NoError(t, err)
	assert.EqualValues(t, []int64{1, 1, 1}, []int64{paired.FacesPaired, paired.OcrPaired, paired.ClipPaired})
	// Agreement alone would pass if both sides skipped the set's rendered
	// result, so pin which FINAL_EXPORT target faces apply to.
	assert.True(t, want["faces"][seed.setResult.ID], "a frame set's rendered result is scanned")
	assert.False(t, want["faces"][seed.export.ID], "other exports are skipped")
}
