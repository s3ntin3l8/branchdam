package geotag

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/djisrt"
	"github.com/s3ntin3l8/branchdam/internal/geo"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

// DefaultReadTimeout bounds one telemetry read (a .srt or a video's embedded
// stream), so a hung file cannot hold a pass or an exiftool slot.
const DefaultReadTimeout = 2 * time.Minute

const (
	// telemetryBackoffBase is the wait after a video's first failed read; it
	// doubles with each further one, up to telemetryBackoffMax.
	telemetryBackoffBase = time.Hour
	telemetryBackoffMax  = 7 * 24 * time.Hour
)

// telemetryFailure is the DJI:TelemetryError value. ListDJITrackCandidates
// reads Stamp (the track stamp the read failed on) and RetryAt (unix seconds).
type telemetryFailure struct {
	Stamp    string `json:"stamp"`
	Attempts int64  `json:"attempts"`
	RetryAt  int64  `json:"retryAt"`
}

func telemetryBackoff(attempts int64) time.Duration {
	d := telemetryBackoffBase
	for i := int64(1); i < attempts && d < telemetryBackoffMax; i++ {
		d *= 2
	}
	return min(d, telemetryBackoffMax)
}

// recordTelemetryFailureTx marks a video whose read failed and returns how
// many reads in a row have failed on this stamp.
func recordTelemetryFailureTx(ctx context.Context, q *sqlcgen.Queries, videoID int64, stamp string) (int64, error) {
	attempts := int64(1)
	prev, err := q.GetNodeMetadataValue(ctx, sqlcgen.GetNodeMetadataValueParams{
		NodeID: videoID, Source: "internal", Key: djiTrackErrorKey,
	})
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return 0, fmt.Errorf("get telemetry failure %d: %w", videoID, err)
	default:
		var f telemetryFailure
		if json.Unmarshal([]byte(prev), &f) == nil && f.Stamp == stamp {
			attempts = f.Attempts + 1
		}
	}
	value, err := json.Marshal(telemetryFailure{
		Stamp: stamp, Attempts: attempts,
		RetryAt: clock.Now().Add(telemetryBackoff(attempts)).Unix(),
	})
	if err != nil {
		return 0, err
	}
	return attempts, q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
		NodeID: videoID, Source: "internal", Key: djiTrackErrorKey, Value: string(value),
	})
}

// logTelemetryFailure reports a video's first failed read at Warn, later ones
// at Debug.
func (w *Worker) logTelemetryFailure(ctx context.Context, videoID int64, path string, attempts int64, cause error) {
	level := slog.LevelWarn
	if attempts > 1 {
		level = slog.LevelDebug
	}
	w.log.Log(ctx, level, "geotag: telemetry read failed; will retry after a backoff",
		"node", videoID, "path", path, "attempts", attempts, "err", cause)
}

func (w *Worker) readEmbedded(ctx context.Context, path string) ([]probe.DJITelemetryFrame, error) {
	ctx, cancel := context.WithTimeout(ctx, w.readTimeout)
	defer cancel()
	return w.telemetry.ReadDJITelemetry(ctx, path)
}

// readSRT parses the per-frame flight telemetry of a DJI .srt. ok is false for
// a readable file that is not telemetry or has no valid fix; err is set when
// the file could not be opened or read, or the read outlasted readTimeout.
//
// A blocked open or read of a file cannot be interrupted, so it runs on its
// own goroutine, which is left behind on timeout and ends when the call does.
func (w *Worker) readSRT(ctx context.Context, path string) ([]djisrt.Frame, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, w.readTimeout)
	defer cancel()
	type result struct {
		frames []djisrt.Frame
		err    error
	}
	done := make(chan result, 1)
	go func() {
		f, err := w.guard.OpenRead(path)
		if err != nil {
			done <- result{err: err}
			return
		}
		defer func() { _ = f.Close() }()
		r := &srtReader{ctx: ctx, r: f}
		frames, err := djisrt.ParseFrames(r)
		if err != nil {
			frames = nil // not telemetry, unless the read itself failed
		}
		done <- result{frames: frames, err: r.err}
	}()
	select {
	case <-ctx.Done():
		return nil, false, ctx.Err()
	case res := <-done:
		if res.err != nil {
			return nil, false, res.err
		}
		if len(res.frames) == 0 || !geo.Valid(res.frames[0].Latitude, res.frames[0].Longitude) {
			return nil, false, nil
		}
		return res.frames, true, nil
	}
}

// srtReader keeps the first read error apart from a parse error, and stops
// reading once ctx is done.
type srtReader struct {
	ctx context.Context
	r   io.Reader
	err error
}

func (s *srtReader) Read(p []byte) (int, error) {
	if err := s.ctx.Err(); err != nil {
		s.err = err
		return 0, err
	}
	n, err := s.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		s.err = err
	}
	return n, err
}
