package probe

import "testing"

func TestParseFFProbeJSONVideoStreamDuration(t *testing.T) {
	raw := []byte(`{"format":{"duration":"4.000000"},"streams":[` +
		`{"index":0,"codec_type":"video","codec_name":"h264","duration":"3.000000"},` +
		`{"index":1,"codec_type":"audio","codec_name":"aac","duration":"4.000000"}]}`)
	r, err := parseFFProbeJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if r.DurationSeconds == nil || *r.DurationSeconds != 4 {
		t.Fatalf("format duration = %v, want 4", r.DurationSeconds)
	}
	if r.VideoDurationSeconds == nil || *r.VideoDurationSeconds != 3 {
		t.Fatalf("video duration = %v, want 3", r.VideoDurationSeconds)
	}
}
