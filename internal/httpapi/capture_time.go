package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/captureoffset"
	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/uploadrefile"
)

const (
	// capturePreviousTimeKey and capturePreviousSourceKey remember what a
	// hand-set capture time replaced, so DELETE can put it back.
	capturePreviousTimeKey   = "internal:capture_time_previous"
	capturePreviousSourceKey = "internal:capture_time_previous_source"

	// minCaptureYear is the earliest capture year a person may enter.
	minCaptureYear = 1826
	// maxCaptureFuture is how far ahead of now a capture time may lie.
	maxCaptureFuture = 24 * time.Hour
)

type PutCaptureTimeInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body struct {
		// CapturedAt is an RFC 3339 time with its UTC offset, such as
		// 2026-08-14T15:04:05+02:00.
		CapturedAt string `json:"capturedAt" minLength:"1" maxLength:"64"`
	}
}

// CaptureTimeOutput is the asset's capture time after the change and what
// happened to its file.
type CaptureTimeOutput struct {
	Body struct {
		// CapturedAtUnix is absent when the asset has no capture time again.
		CapturedAtUnix      *int64 `json:"capturedAtUnix,omitempty"`
		CaptureTimeSource   string `json:"captureTimeSource,omitempty"`
		CaptureUtcOffsetMin *int64 `json:"captureUtcOffsetMin,omitempty"`
		// Moved is true when the file and its companions moved to the folder
		// that matches the new time; FilePath is then the new path.
		Moved    bool   `json:"moved"`
		FilePath string `json:"filePath,omitempty"`
		// MoveNote says why a file that should have moved did not.
		MoveNote string `json:"moveNote,omitempty"`
	}
}

// captureTimeEditor admits a person, not a device, as locationEditor does.
func (s *Server) captureTimeEditor(ctx context.Context) error {
	if p, ok := auth.From(ctx); ok && p.Authenticated && p.Kind != auth.KindUser {
		return huma.Error403Forbidden("capture times are set by a person")
	}
	_, err := s.locationEditor(ctx)
	return err
}

func (s *Server) handlePutCaptureTime(ctx context.Context, in *PutCaptureTimeInput) (*CaptureTimeOutput, error) {
	if err := s.captureTimeEditor(ctx); err != nil {
		return nil, err
	}
	t, err := time.Parse(time.RFC3339, in.Body.CapturedAt)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity("capturedAt must be an RFC 3339 time with an offset, such as 2026-08-14T15:04:05+02:00")
	}
	if t.UTC().Year() < minCaptureYear {
		return nil, huma.Error422UnprocessableEntity("capturedAt must not be before " + strconv.Itoa(minCaptureYear))
	}
	if t.After(clock.Now().Add(maxCaptureFuture)) {
		return nil, huma.Error422UnprocessableEntity("capturedAt must not be more than a day in the future")
	}
	if err := s.enrichmentNode(ctx, in.ID); err != nil {
		return nil, err
	}
	_, offsetSec := t.Zone()
	offsetMin := int64(offsetSec / 60)

	if s.guard != nil {
		// A legacy upload has no naming marker; give it one from its old time
		// before that changes, or the move below (and the maintenance action
		// later) could no longer tell the engine placed it.
		if err := uploadrefile.StampLegacyMarker(ctx, s.db, in.ID, s.repathNamingTemplate()); err != nil {
			s.log.Warn("capture time: stamping the upload marker failed", "node", in.ID, "err", err)
		}
	}
	var prevUnix sql.NullInt64
	var prevSource string
	err = s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		node, err := q.GetMediaNodeByID(ctx, in.ID)
		if err != nil {
			return err
		}
		prevUnix = node.CapturedAtUnix
		prevSource, err = captureSourceOf(ctx, q, in.ID)
		if err != nil {
			return err
		}
		if prevSource != probe.CaptureSourceUser {
			// Only the file's own values are remembered; a second hand-set
			// time keeps the first one's memory so a reset restores the file.
			prevTime := ""
			if prevUnix.Valid {
				prevTime = strconv.FormatInt(prevUnix.Int64, 10)
			}
			for k, v := range map[string]string{capturePreviousTimeKey: prevTime, capturePreviousSourceKey: prevSource} {
				if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{NodeID: in.ID, Source: "internal", Key: k, Value: v}); err != nil {
					return err
				}
			}
		}
		n, err := q.SetNodeUserCaptureTime(ctx, sqlcgen.SetNodeUserCaptureTimeParams{
			ID: in.ID, CapturedAtUnix: sql.NullInt64{Int64: t.Unix(), Valid: true},
			CaptureUtcOffsetMin: sql.NullInt64{Int64: offsetMin, Valid: true},
		})
		if err != nil {
			return err
		}
		if n != 1 {
			return errCaptureTimeNodeState
		}
		if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: in.ID, Source: "internal", Key: probe.CaptureTimeSourceMetadataKey, Value: probe.CaptureSourceUser,
		}); err != nil {
			return err
		}
		if err := q.ExpirePendingSuggestionsIfCaptureMoved(ctx, sqlcgen.ExpirePendingSuggestionsIfCaptureMovedParams{
			NodeID: in.ID, PreviousCorrectedUnix: node.CapturedAtCorrectedUnix, PreviousOffsetSeconds: node.CaptureClockOffsetSeconds,
		}); err != nil {
			return err
		}
		return q.QueueCaptureTimeResolution(ctx, in.ID)
	})
	if errors.Is(err, errCaptureTimeNodeState) {
		return nil, huma.Error409Conflict("the asset is not live, so its capture time cannot be changed")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("set capture time", err)
	}
	details := map[string]any{"capturedAt": t.UTC().Format(time.RFC3339), "offsetMin": offsetMin, "previousSource": prevSource}
	if prevUnix.Valid {
		details["previousCapturedAtUnix"] = prevUnix.Int64
	}
	if err := s.writeEnrichmentAudit(ctx, audit.EventCaptureTimeSet, in.ID, details); err != nil {
		return nil, err
	}
	return s.captureTimeResult(ctx, in.ID), nil
}

var errCaptureTimeNodeState = errors.New("capture time: asset not live")

func (s *Server) handleDeleteCaptureTime(ctx context.Context, in *AssetPathInput) (*CaptureTimeOutput, error) {
	if err := s.captureTimeEditor(ctx); err != nil {
		return nil, err
	}
	if err := s.enrichmentNode(ctx, in.ID); err != nil {
		return nil, err
	}
	errNotSet := errors.New("capture time: not set by hand")
	var restored sql.NullInt64
	var restoredSource string
	err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		source, err := captureSourceOf(ctx, q, in.ID)
		if err != nil {
			return err
		}
		if source != probe.CaptureSourceUser {
			return errNotSet
		}
		prevTime, err := q.GetNodeMetadataValue(ctx, sqlcgen.GetNodeMetadataValueParams{NodeID: in.ID, Source: "internal", Key: capturePreviousTimeKey})
		if errors.Is(err, sql.ErrNoRows) {
			return errNotSet
		}
		if err != nil {
			return err
		}
		restoredSource, err = q.GetNodeMetadataValue(ctx, sqlcgen.GetNodeMetadataValueParams{NodeID: in.ID, Source: "internal", Key: capturePreviousSourceKey})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if prevTime != "" {
			v, perr := strconv.ParseInt(prevTime, 10, 64)
			if perr != nil {
				return perr
			}
			restored = sql.NullInt64{Int64: v, Valid: true}
		}
		node, err := q.GetMediaNodeByID(ctx, in.ID)
		if err != nil {
			return err
		}
		n, err := q.RestoreNodeCaptureTime(ctx, sqlcgen.RestoreNodeCaptureTimeParams{ID: in.ID, CapturedAtUnix: restored})
		if err != nil {
			return err
		}
		if n != 1 {
			return errCaptureTimeNodeState
		}
		if restoredSource == "" {
			err = q.DeleteNodeMetadataKey(ctx, sqlcgen.DeleteNodeMetadataKeyParams{NodeID: in.ID, Source: "internal", Key: probe.CaptureTimeSourceMetadataKey})
		} else {
			err = q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{NodeID: in.ID, Source: "internal", Key: probe.CaptureTimeSourceMetadataKey, Value: restoredSource})
		}
		if err != nil {
			return err
		}
		for _, k := range []string{capturePreviousTimeKey, capturePreviousSourceKey} {
			if err := q.DeleteNodeMetadataKey(ctx, sqlcgen.DeleteNodeMetadataKeyParams{NodeID: in.ID, Source: "internal", Key: k}); err != nil {
				return err
			}
		}
		if err := captureoffset.Enqueue(ctx, q, in.ID); err != nil {
			return err
		}
		if err := q.ExpirePendingSuggestionsIfCaptureMoved(ctx, sqlcgen.ExpirePendingSuggestionsIfCaptureMovedParams{
			NodeID: in.ID, PreviousCorrectedUnix: node.CapturedAtCorrectedUnix, PreviousOffsetSeconds: node.CaptureClockOffsetSeconds,
		}); err != nil {
			return err
		}
		return q.QueueCaptureTimeResolution(ctx, in.ID)
	})
	switch {
	case errors.Is(err, errNotSet):
		return nil, huma.Error404NotFound("the capture time was not set by hand")
	case errors.Is(err, errCaptureTimeNodeState):
		return nil, huma.Error409Conflict("the asset is not live, so its capture time cannot be changed")
	case err != nil:
		return nil, huma.Error500InternalServerError("reset capture time", err)
	}
	details := map[string]any{"restoredSource": restoredSource}
	if restored.Valid {
		details["restoredCapturedAtUnix"] = restored.Int64
	}
	if err := s.writeEnrichmentAudit(ctx, audit.EventCaptureTimeReset, in.ID, details); err != nil {
		return nil, err
	}
	return s.captureTimeResult(ctx, in.ID), nil
}

func captureSourceOf(ctx context.Context, q *sqlcgen.Queries, id int64) (string, error) {
	v, err := q.GetNodeMetadataValue(ctx, sqlcgen.GetNodeMetadataValueParams{NodeID: id, Source: "internal", Key: probe.CaptureTimeSourceMetadataKey})
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// captureTimeResult moves the file to the folder of its new time when the
// upload engine placed it, then reports the node. The time is already saved: a
// move that fails or is not allowed leaves the file where it was.
func (s *Server) captureTimeResult(ctx context.Context, id int64) *CaptureTimeOutput {
	out := &CaptureTimeOutput{}
	switch {
	case s.guard == nil:
	case !s.uploadRefileMu.TryLock():
		out.Body.MoveNote = "The file was not moved: an upload folder fix is running."
	default:
		res, err := func() (uploadrefile.MoveResult, error) {
			defer s.uploadRefileMu.Unlock()
			runner := &uploadrefile.Runner{DB: s.db, Guard: s.guard, Fault: s.uploadRefileFault, Blocked: s.uploadRefileBlocked, Log: s.log}
			return runner.MoveNode(ctx, id, s.repathNamingTemplate())
		}()
		switch {
		case err != nil:
			s.log.Warn("capture time: moving the file failed", "node", id, "err", err)
			out.Body.MoveNote = "The date was saved, but the file could not be moved."
		case res.Moved:
			out.Body.Moved, out.Body.FilePath = true, res.FilePath
			if s.hub != nil {
				s.hub.Broadcast()
			}
		case res.Reason != "":
			out.Body.MoveNote = "The file was not moved: " + res.Reason + "."
		}
	}
	if node, err := s.db.Reader.GetMediaNodeByID(ctx, id); err == nil {
		if node.CapturedAtUnix.Valid {
			v := node.CapturedAtUnix.Int64
			out.Body.CapturedAtUnix = &v
		}
		if node.CaptureUtcOffsetMin.Valid {
			v := node.CaptureUtcOffsetMin.Int64
			out.Body.CaptureUtcOffsetMin = &v
		}
		if src, err := captureSourceOf(ctx, s.db.Reader, id); err == nil {
			out.Body.CaptureTimeSource = src
		}
	}
	return out
}
