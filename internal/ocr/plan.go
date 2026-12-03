package ocr

// PlanTimestamps returns the seconds to sample from a clip of duration
// seconds: the first five seconds densely (one frame per second, starting
// at half a second so a black head frame is not the only look at the
// slate), then a frame every thirty seconds, with at most max frames in
// total. A clip shorter than half a second, or of unknown (<= 0) duration,
// is sampled once at its start.
func PlanTimestamps(duration float64, max int) []float64 {
	if max < 1 {
		max = 1
	}
	if duration <= 0 {
		return []float64{0}
	}
	out := make([]float64, 0, max)
	for i := 0; i < denseSampleSeconds && len(out) < max; i++ {
		sec := float64(i) + 0.5
		if sec >= duration {
			break
		}
		out = append(out, sec)
	}
	for sec := float64(steadySampleSeconds); sec < duration && len(out) < max; sec += steadySampleSeconds {
		out = append(out, sec)
	}
	if len(out) == 0 {
		// A clip shorter than the first dense sample: take its opening
		// frame rather than nothing.
		return []float64{0}
	}
	return out
}
