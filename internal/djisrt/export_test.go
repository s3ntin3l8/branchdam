package djisrt

import (
	"io"
)

// ParseTrack reads a DJI .srt sidecar from r and returns its telemetry frames
// downsampled to at most one point per second (TrackIntervalMs), always
// preserving the first and last valid points.
func ParseTrack(r io.Reader) ([]Frame, error) {
	frames, err := ParseFrames(r)
	if err != nil {
		return nil, err
	}
	return Downsample(frames, TrackIntervalMs), nil
}
