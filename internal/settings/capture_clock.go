package settings

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/cameramodel"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

const cameraClockOffsetsKey = "cameraClockOffsets"

// syncCameraClockOffsetsTx publishes the desired offsets and queues affected
// cameras in the same transaction as the settings write. Ingest can use the
// new offsets immediately while the worker brings older rows up to date.
func syncCameraClockOffsetsTx(ctx context.Context, q *sqlcgen.Queries, offsets []config.CameraClockOffset) error {
	rows, err := q.ListCameraClockOffsets(ctx)
	if err != nil {
		return err
	}
	existing := make(map[string]int64, len(rows))
	for _, row := range rows {
		existing[row.Camera] = row.OffsetSeconds
	}
	for _, entry := range offsets {
		// Nodes store the canonical model name, so a configured raw name
		// (PP-101) is keyed by the camera it maps to.
		camera := cameramodel.CanonicalKey(entry.Camera)
		old, found := existing[camera]
		delete(existing, camera)
		if found && old == int64(entry.OffsetSeconds) {
			continue
		}
		if err := q.UpsertCameraClockOffset(ctx, sqlcgen.UpsertCameraClockOffsetParams{
			Camera: camera, OffsetSeconds: int64(entry.OffsetSeconds),
		}); err != nil {
			return err
		}
		if err := q.QueueCameraClockOffset(ctx, camera); err != nil {
			return err
		}
	}
	for camera := range existing {
		if err := q.DeleteCameraClockOffset(ctx, camera); err != nil {
			return err
		}
		if err := q.QueueCameraClockOffset(ctx, camera); err != nil {
			return err
		}
	}
	return nil
}

// CaptureClockReference identifies the target frame and either a reference
// frame or a known instant. Frame positions are relative to each clip's start.
type CaptureClockReference struct {
	NodeID           int64
	FrameMs          int64
	ReferenceNodeID  *int64
	ReferenceFrameMs int64
	TrueTimeMs       *int64
}

// ApplyCaptureClockReference reads both assets and commits the resulting
// settings override and audit together on the writer. The Apply lock also
// protects the in-memory settings snapshot from concurrent settings writes.
func (s *Store) ApplyCaptureClockReference(ctx context.Context, in CaptureClockReference, actor string, audit sqlcgen.InsertActorAuditParams) (config.CameraClockOffset, error) {
	const maxFrameMs = 31 * 24 * 3600 * 1000
	if in.FrameMs < 0 || in.FrameMs > maxFrameMs || in.ReferenceFrameMs < 0 || in.ReferenceFrameMs > maxFrameMs {
		return config.CameraClockOffset{}, fmt.Errorf("%w: frame position is out of range", ErrInvalidInput)
	}
	if in.TrueTimeMs != nil && (*in.TrueTimeMs < -62135596800000 || *in.TrueTimeMs > 253402300799999) {
		return config.CameraClockOffset{}, fmt.Errorf("%w: true time is out of range", ErrInvalidInput)
	}
	s.applyMu.Lock()
	defer s.applyMu.Unlock()

	var entry config.CameraClockOffset
	err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		entry, err = clockOffsetFromReference(ctx, q, in)
		if err != nil {
			return err
		}

		offsets := make([]config.CameraClockOffset, 0, len(s.Effective().CameraClockOffsets)+1)
		for _, prior := range s.Effective().CameraClockOffsets {
			if cameramodel.CanonicalKey(prior.Camera) != entry.Camera {
				offsets = append(offsets, prior)
			}
		}
		offsets = append(offsets, entry)
		value, err := json.Marshal(offsets)
		if err != nil {
			return err
		}
		if _, err := q.UpsertAppSetting(ctx, sqlcgen.UpsertAppSettingParams{
			Key: cameraClockOffsetsKey, Value: string(value), UpdatedBy: actor,
		}); err != nil {
			return err
		}
		if err := syncCameraClockOffsetsTx(ctx, q, offsets); err != nil {
			return err
		}
		details, err := json.Marshal(map[string]any{
			"camera": entry.Camera, "offsetSeconds": entry.OffsetSeconds,
			"frameMs": in.FrameMs, "referenceNodeId": in.ReferenceNodeID,
			"referenceFrameMs": in.ReferenceFrameMs, "trueTimeMs": in.TrueTimeMs,
		})
		if err != nil {
			return err
		}
		audit.DetailsJson = string(details)
		return q.InsertActorAudit(ctx, audit)
	})
	if err != nil {
		return config.CameraClockOffset{}, err
	}
	return entry, s.reloadAndNotify(context.WithoutCancel(ctx))
}

func clockOffsetFromReference(ctx context.Context, q *sqlcgen.Queries, in CaptureClockReference) (config.CameraClockOffset, error) {
	target, err := captureClockNode(ctx, q, in.NodeID)
	if err != nil {
		return config.CameraClockOffset{}, err
	}
	camera := cameraClockKey(target)
	if camera == "" || strings.TrimSpace(camera) != camera {
		return config.CameraClockOffset{}, fmt.Errorf("%w: target asset has no usable camera serial or model", ErrInvalidInput)
	}
	var trueMs int64
	switch {
	case in.ReferenceNodeID != nil && in.TrueTimeMs == nil:
		ref, err := captureClockNode(ctx, q, *in.ReferenceNodeID)
		if err != nil {
			return config.CameraClockOffset{}, err
		}
		if ref.ID == target.ID || sameClockCamera(target, ref) {
			return config.CameraClockOffset{}, fmt.Errorf("%w: choose a reference from a different camera", ErrInvalidInput)
		}
		offset, err := q.GetNodeDesiredClockOffset(ctx, ref.ID)
		if err != nil {
			return config.CameraClockOffset{}, err
		}
		trueMs = (ref.CapturedAtUnix.Int64+offset)*1000 + in.ReferenceFrameMs
	case in.TrueTimeMs != nil && in.ReferenceNodeID == nil:
		trueMs = *in.TrueTimeMs
	default:
		return config.CameraClockOffset{}, fmt.Errorf("%w: provide either a reference asset or the true time", ErrInvalidInput)
	}
	rawMs := target.CapturedAtUnix.Int64*1000 + in.FrameMs
	deltaMs := trueMs - rawMs
	bound := int64(config.MaxCameraClockOffsetSeconds) * 1000
	if deltaMs < -bound || deltaMs > bound {
		return config.CameraClockOffset{}, fmt.Errorf("%w: computed offset exceeds seven days", ErrInvalidInput)
	}
	// Settings store whole seconds. Round nearest, with ties away from zero.
	round := int64(500)
	if deltaMs < 0 {
		round = -round
	}
	return config.CameraClockOffset{Camera: camera, OffsetSeconds: int((deltaMs + round) / 1000)}, nil
}

func captureClockNode(ctx context.Context, q *sqlcgen.Queries, id int64) (sqlcgen.MediaNode, error) {
	node, err := q.GetMediaNodeByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return node, fmt.Errorf("%w: asset %d was not found", ErrInvalidInput, id)
	}
	if err != nil {
		return node, err
	}
	// Bound imported epoch values before multiplying by 1000. These are the
	// same year bounds a browser can format as a four-digit date.
	const minUnix, maxUnix = -62135596800, 253402300799
	if !node.CapturedAtUnix.Valid || node.CapturedAtUnix.Int64 < minUnix || node.CapturedAtUnix.Int64 > maxUnix {
		return node, fmt.Errorf("%w: asset %d has no usable capture time", ErrInvalidInput, id)
	}
	return node, nil
}

func cameraClockKey(node sqlcgen.MediaNode) string {
	if node.CameraSerial.String != "" {
		return node.CameraSerial.String
	}
	return node.CameraModel.String
}

func sameClockCamera(a, b sqlcgen.MediaNode) bool {
	if a.CameraSerial.String != "" && b.CameraSerial.String != "" {
		return a.CameraSerial.String == b.CameraSerial.String
	}
	return a.CameraModel.String != "" && a.CameraModel.String == b.CameraModel.String
}
