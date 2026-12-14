package geotag

import (
	"slices"

	"github.com/s3ntin3l8/branchdam/internal/djisrt"
	"github.com/s3ntin3l8/branchdam/internal/geo"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

const defaultFrameIntervalMs int64 = 50

// MergeTelemetry merges per-frame .SRT telemetry with per-frame embedded
// video telemetry. Points are aligned 1-to-1 by time offset to their nearest
// partner within one frame interval. Field precedence when paired:
//   - lat/lon: video when valid (not 0,0), else .SRT
//   - alt_rel: .SRT, else video
//   - alt_abs: .SRT, else video
//   - roll/pitch/yaw/gimbal_*: video only
//   - ISO/Shutter/FNum: .SRT only
//
// Frames without valid coordinates (e.g. an unpaired 0,0 video frame) are
// omitted. The returned slice is ordered by TimeOffsetMs.
func MergeTelemetry(srt []djisrt.Frame, embedded []probe.DJITelemetryFrame) []djisrt.Frame {
	if len(srt) == 0 && len(embedded) == 0 {
		return nil
	}
	if len(embedded) == 0 {
		out := make([]djisrt.Frame, 0, len(srt))
		for _, f := range srt {
			if geo.Valid(f.Latitude, f.Longitude) {
				out = append(out, f)
			}
		}
		return out
	}
	if len(srt) == 0 {
		out := make([]djisrt.Frame, 0, len(embedded))
		for _, e := range embedded {
			if f, ok := frameFromEmbedded(e); ok {
				out = append(out, f)
			}
		}
		slices.SortStableFunc(out, compareFrameTime)
		return out
	}

	srtSorted := make([]djisrt.Frame, len(srt))
	copy(srtSorted, srt)
	slices.SortStableFunc(srtSorted, compareFrameTime)

	embSorted := make([]probe.DJITelemetryFrame, len(embedded))
	copy(embSorted, embedded)
	slices.SortStableFunc(embSorted, func(a, b probe.DJITelemetryFrame) int {
		if a.TimeOffsetMs < b.TimeOffsetMs {
			return -1
		}
		if a.TimeOffsetMs > b.TimeOffsetMs {
			return 1
		}
		return 0
	})

	interval := estimateFrameIntervalMs(srtSorted, embSorted)
	out := make([]djisrt.Frame, 0, max(len(srtSorted), len(embSorted)))

	emitSRT := func(s djisrt.Frame) {
		if geo.Valid(s.Latitude, s.Longitude) {
			out = append(out, s)
		}
	}
	emitEmb := func(e probe.DJITelemetryFrame) {
		if f, ok := frameFromEmbedded(e); ok {
			out = append(out, f)
		}
	}
	emitMerged := func(s djisrt.Frame, e probe.DJITelemetryFrame) {
		lat, lon := s.Latitude, s.Longitude
		if geo.Valid(e.Latitude, e.Longitude) {
			lat, lon = e.Latitude, e.Longitude
		}
		if !geo.Valid(lat, lon) {
			return
		}
		relAlt := s.RelAlt
		if relAlt == nil {
			relAlt = e.RelAlt
		}
		absAlt := s.AbsAlt
		if absAlt == nil {
			absAlt = e.AbsAlt
		}
		out = append(out, djisrt.Frame{
			TimeOffsetMs: s.TimeOffsetMs,
			Latitude:     lat,
			Longitude:    lon,
			RelAlt:       relAlt,
			AbsAlt:       absAlt,
			ISO:          s.ISO,
			Shutter:      s.Shutter,
			FNum:         s.FNum,
			Roll:         e.Roll,
			Pitch:        e.Pitch,
			Yaw:          e.Yaw,
			GimbalPitch:  e.GimbalPitch,
			GimbalYaw:    e.GimbalYaw,
			GimbalRoll:   e.GimbalRoll,
		})
	}

	i, j := 0, 0
	for i < len(srtSorted) && j < len(embSorted) {
		st := srtSorted[i].TimeOffsetMs
		et := embSorted[j].TimeOffsetMs
		diff := absInt64(st - et)
		if diff > interval {
			if st < et {
				emitSRT(srtSorted[i])
				i++
			} else {
				emitEmb(embSorted[j])
				j++
			}
			continue
		}
		if j+1 < len(embSorted) && absInt64(st-embSorted[j+1].TimeOffsetMs) < diff {
			emitEmb(embSorted[j])
			j++
			continue
		}
		if i+1 < len(srtSorted) && absInt64(srtSorted[i+1].TimeOffsetMs-et) < diff {
			emitSRT(srtSorted[i])
			i++
			continue
		}
		emitMerged(srtSorted[i], embSorted[j])
		i++
		j++
	}
	for ; i < len(srtSorted); i++ {
		emitSRT(srtSorted[i])
	}
	for ; j < len(embSorted); j++ {
		emitEmb(embSorted[j])
	}

	slices.SortStableFunc(out, compareFrameTime)
	return out
}

func frameFromEmbedded(e probe.DJITelemetryFrame) (djisrt.Frame, bool) {
	if !geo.Valid(e.Latitude, e.Longitude) {
		return djisrt.Frame{}, false
	}
	return djisrt.Frame{
		TimeOffsetMs: e.TimeOffsetMs,
		Latitude:     e.Latitude,
		Longitude:    e.Longitude,
		RelAlt:       e.RelAlt,
		AbsAlt:       e.AbsAlt,
		Roll:         e.Roll,
		Pitch:        e.Pitch,
		Yaw:          e.Yaw,
		GimbalPitch:  e.GimbalPitch,
		GimbalYaw:    e.GimbalYaw,
		GimbalRoll:   e.GimbalRoll,
	}, true
}

func compareFrameTime(a, b djisrt.Frame) int {
	if a.TimeOffsetMs < b.TimeOffsetMs {
		return -1
	}
	if a.TimeOffsetMs > b.TimeOffsetMs {
		return 1
	}
	return 0
}

func absInt64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func estimateFrameIntervalMs(srt []djisrt.Frame, emb []probe.DJITelemetryFrame) int64 {
	var srtDeltas []int64
	for i := 1; i < len(srt); i++ {
		if d := srt[i].TimeOffsetMs - srt[i-1].TimeOffsetMs; d > 0 {
			srtDeltas = append(srtDeltas, d)
		}
	}
	var embDeltas []int64
	for i := 1; i < len(emb); i++ {
		if d := emb[i].TimeOffsetMs - emb[i-1].TimeOffsetMs; d > 0 {
			embDeltas = append(embDeltas, d)
		}
	}
	switch {
	case len(srtDeltas) > 0 && len(embDeltas) > 0:
		return min(medianInt64(srtDeltas), medianInt64(embDeltas))
	case len(srtDeltas) > 0:
		return medianInt64(srtDeltas)
	case len(embDeltas) > 0:
		return medianInt64(embDeltas)
	default:
		return defaultFrameIntervalMs
	}
}

func medianInt64(vals []int64) int64 {
	slices.Sort(vals)
	return vals[len(vals)/2]
}
