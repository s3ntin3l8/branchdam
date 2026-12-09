package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/llm"
	"github.com/s3ntin3l8/branchdam/internal/ocr"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
	"github.com/s3ntin3l8/branchdam/internal/transcribe"
)

// Per-asset enrichment status (docs/api.md "Enrichment status"). A read of
// what the background workers stored for one asset, with "not processed
// yet", "does not apply" and "feature off" told apart.

// Enrichment states of one entry.
const (
	enrichDone          = "done"
	enrichFailed        = "failed"
	enrichSkipped       = "skipped"
	enrichPending       = "pending"
	enrichNotApplicable = "notApplicable"
	enrichDisabled      = "disabled"
)

type enrichmentEntryDTO struct {
	State string `json:"state"`
	// Reason is the stored failure or skip reason, or why the state is what
	// it is (a proxy reporting its master, a worker that is off); may be
	// empty.
	Reason string `json:"reason"`
	// UpdatedAt is the unix time of the stored outcome; only set for done
	// and failed.
	UpdatedAt *int64 `json:"updatedAt,omitempty"`
}

type AssetEnrichmentOutput struct {
	Body struct {
		NodeID      int64              `json:"nodeId"`
		Faces       enrichmentEntryDTO `json:"faces"`
		SmartSearch enrichmentEntryDTO `json:"smartSearch"`
		Transcript  enrichmentEntryDTO `json:"transcript"`
		Ocr         enrichmentEntryDTO `json:"ocr"`
		Summary     enrichmentEntryDTO `json:"summary"`
	}
}

// storedEnrichment is one worker row reduced to what the entry shows.
type storedEnrichment struct {
	state     string // DONE, FAILED, SKIPPED or DELETED
	reason    string
	updatedAt int64
}

func (r storedEnrichment) entry() enrichmentEntryDTO {
	e := enrichmentEntryDTO{Reason: r.reason}
	switch r.state {
	case "DONE":
		e.State = enrichDone
	case "FAILED":
		e.State = enrichFailed
	default: // SKIPPED, and a summary the user removed
		e.State = enrichSkipped
	}
	if e.State != enrichSkipped {
		at := r.updatedAt
		e.UpdatedAt = &at
	}
	return e
}

// enrichmentSwitches is which workers the live settings turn on, decided by
// the same Usable() checks the workers run.
type enrichmentSwitches struct{ faces, clip, transcribe, ocr, summary bool }

func enrichmentSwitchesFor(c *config.Config) enrichmentSwitches {
	if c == nil {
		return enrichmentSwitches{}
	}
	return enrichmentSwitches{
		faces: c.Faces.Enabled && strings.TrimSpace(c.Faces.MLURL) != "",
		clip: smartsearch.Config{
			Enabled: c.SmartSearch.Enabled, MLURL: c.Faces.MLURL, Model: c.SmartSearch.Model,
		}.Usable(),
		transcribe: transcribe.Config{
			Enabled: c.Transcribe.Enabled, URL: c.Transcribe.URL, Model: c.Transcribe.Model,
		}.Usable(),
		ocr:     ocr.Config{Enabled: c.OCR.Enabled, URL: c.OCR.URL}.Usable(),
		summary: llm.FromConfig(c).SummariesUsable(),
	}
}

func entryOf(state, reason string) enrichmentEntryDTO {
	return enrichmentEntryDTO{State: state, Reason: reason}
}

// handleGetAssetEnrichment serves GET /api/v1/assets/{id}/enrichment.
func (s *Server) handleGetAssetEnrichment(ctx context.Context, in *AssetPathInput) (*AssetEnrichmentOutput, error) {
	if err := s.enrichmentNode(ctx, in.ID); err != nil {
		return nil, err
	}
	on := enrichmentSwitchesFor(s.cfg())
	out := &AssetEnrichmentOutput{}
	out.Body.NodeID = in.ID

	own, err := s.applicability(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	isProxy := own.IsProxy == 1

	// Faces and CLIP skip a proxy (it is covered through its master), so
	// their rows are the node's own.
	faceRow, err := s.db.Reader.GetFaceScanState(ctx, in.ID)
	hasFace, err := rowFound(err, "get face scan state")
	if err != nil {
		return nil, err
	}
	out.Body.Faces = derive(on.faces, own.Faces == 1, hasFace, isProxy,
		storedEnrichment{faceRow.State, faceRow.Reason, faceRow.ScannedAt}, "")
	clipRow, err := s.db.Reader.GetClipScanState(ctx, in.ID)
	hasClip, err := rowFound(err, "get clip scan state")
	if err != nil {
		return nil, err
	}
	out.Body.SmartSearch = derive(on.clip, own.Clip == 1, hasClip, isProxy,
		storedEnrichment{clipRow.State, clipRow.Reason, clipRow.ScannedAt}, "")

	// Transcript and OCR resolve like their routes (transcriptSource, the
	// OCR handler): the node's own row, else its master's when it is a proxy.
	tr, err := s.db.Reader.GetTranscript(ctx, in.ID)
	hasTr, err := rowFound(err, "get transcript")
	if err != nil {
		return nil, err
	}
	scan, err := s.db.Reader.GetOcrScan(ctx, in.ID)
	hasOcr, err := rowFound(err, "get ocr scan")
	if err != nil {
		return nil, err
	}
	master := int64(0)
	if !hasTr || !hasOcr {
		m, merr := s.db.Reader.GetProxyMasterNodeID(ctx, in.ID)
		if merr != nil && !errors.Is(merr, sql.ErrNoRows) {
			return nil, huma.Error500InternalServerError("get proxy master", merr)
		}
		master = m
	}
	trSource, trApp, trNote := in.ID, own.Transcribe == 1, ""
	if !hasTr && master != 0 {
		trSource, trNote = master, "from the master"
		if tr, err = s.db.Reader.GetTranscript(ctx, master); err == nil {
			hasTr = true
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, huma.Error500InternalServerError("get transcript", err)
		}
		ma, err := s.applicability(ctx, master)
		if err != nil {
			return nil, err
		}
		trApp = ma.Transcribe == 1
	}
	out.Body.Transcript = derive(on.transcribe, trApp, hasTr, false,
		storedEnrichment{tr.State, tr.Error, tr.UpdatedAt}, trNote)

	ocrApp, ocrNote := own.Ocr == 1, ""
	if !hasOcr && master != 0 {
		ocrNote = "from the master"
		if scan, err = s.db.Reader.GetOcrScan(ctx, master); err == nil {
			hasOcr = true
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, huma.Error500InternalServerError("get ocr scan", err)
		}
		ma, err := s.applicability(ctx, master)
		if err != nil {
			return nil, err
		}
		ocrApp = ma.Ocr == 1
	}
	out.Body.Ocr = derive(on.ocr, ocrApp, hasOcr, false,
		storedEnrichment{scan.State, scan.Error, scan.UpdatedAt}, ocrNote)

	if out.Body.Summary, err = s.summaryEntry(ctx, on.summary, trSource, trSource != in.ID, tr, out.Body.Transcript); err != nil {
		return nil, err
	}
	return out, nil
}

// summaryEntry derives the summary from the transcript it is made from. The
// summary worker takes a DONE transcript with segments; a stored row for an
// older transcript version is regenerated, so it reads as pending.
func (s *Server) summaryEntry(ctx context.Context, enabled bool, source int64, fromMaster bool, tr sqlcgen.Transcript, transcript enrichmentEntryDTO) (enrichmentEntryDTO, error) {
	row, err := s.db.Reader.GetTranscriptSummary(ctx, source)
	hasRow, err := rowFound(err, "get transcript summary")
	if err != nil {
		return enrichmentEntryDTO{}, err
	}
	note := ""
	if fromMaster {
		note = "from the master"
	}
	if hasRow && row.Stamp == summaryStamp(tr) {
		reason := row.Error
		if row.State == "DELETED" {
			reason = "removed"
		}
		return derive(enabled, true, true, false, storedEnrichment{row.State, reason, row.CreatedAt}, note), nil
	}
	switch transcript.State {
	case enrichNotApplicable:
		return entryOf(enrichNotApplicable, "no transcript"), nil
	case enrichFailed, enrichSkipped:
		return entryOf(enrichNotApplicable, "no finished transcript"), nil
	case enrichDisabled:
		// No transcript can arrive while transcription is off, so the
		// summary worker's input never appears: not pending. The summary's
		// own switch being off is the more direct answer.
		if !enabled {
			return entryOf(enrichDisabled, ""), nil
		}
		return entryOf(enrichNotApplicable, "transcription is off"), nil
	}
	if transcript.State == enrichDone {
		segs, err := s.db.Reader.ListTranscriptSegments(ctx, source)
		if err != nil {
			return enrichmentEntryDTO{}, huma.Error500InternalServerError("get transcript segments", err)
		}
		if len(segs) == 0 {
			return entryOf(enrichNotApplicable, "the transcript has no speech"), nil
		}
	}
	// A transcript that is pending or off: the summary waits for it.
	if !enabled {
		return entryOf(enrichDisabled, ""), nil
	}
	if transcript.State != enrichDone {
		return entryOf(enrichPending, "waiting for the transcript"), nil
	}
	return entryOf(enrichPending, note), nil
}

// rowFound folds a :one lookup's sql.ErrNoRows into "no row".
func rowFound(err error, what string) (bool, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, huma.Error500InternalServerError(what, err)
	}
	return true, nil
}

func (s *Server) applicability(ctx context.Context, id int64) (sqlcgen.GetEnrichmentApplicabilityRow, error) {
	row, err := s.db.Reader.GetEnrichmentApplicability(ctx, sqlcgen.GetEnrichmentApplicabilityParams{
		TranscribeExts: transcribe.CandidateExtensionsJSON(),
		OcrExts:        ocr.CandidateExtensionsJSON(),
		NodeID:         id,
	})
	if err != nil {
		return row, huma.Error500InternalServerError("get enrichment applicability", err)
	}
	return row, nil
}

// derive turns a worker's setting, the node's applicability and its stored
// row into one entry. A disabled worker never reads as pending. A stored
// row is reported as is, whatever the settings now say: it is what happened.
func derive(enabled, applicable, hasRow, isProxy bool, row storedEnrichment, note string) enrichmentEntryDTO {
	if hasRow {
		e := row.entry()
		switch {
		case e.Reason == "":
			e.Reason = note
		case note != "":
			e.Reason = note + ": " + e.Reason
		}
		return e
	}
	switch {
	case !applicable && isProxy:
		return entryOf(enrichNotApplicable, "covered through its master")
	case !applicable:
		return entryOf(enrichNotApplicable, note)
	case !enabled:
		return entryOf(enrichDisabled, note)
	}
	return entryOf(enrichPending, note)
}
