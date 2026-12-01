package probe

import (
	"os"
	"path/filepath"
	"testing"
)

// The fixtures are real ffprobe 6.1 output (-print_format json -show_format
// -show_streams), recorded from clips ffmpeg generated: an SDR 29.97 clip
// with a QuickTime timecode track, a 10-bit HLG HEVC clip, and a phone-style
// clip carrying a -90 Display Matrix (a portrait recording).
func loadFFProbeFixture(t *testing.T, name string) *FFProbeResult {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "ffprobe", name))
	if err != nil {
		t.Fatal(err)
	}
	r, err := parseFFProbeJSON(raw)
	if err != nil {
		t.Fatalf("parseFFProbeJSON(%s): %v", name, err)
	}
	return r
}

func TestParseFFProbeSDR2997WithTimecode(t *testing.T) {
	r := loadFFProbeFixture(t, "sdr_2997_timecode.json")
	if r.FrameRate != "30000/1001" || r.AvgFrameRate != "30000/1001" {
		t.Errorf("frame rates = %q / %q, want 30000/1001", r.FrameRate, r.AvgFrameRate)
	}
	if r.FPS == nil || *r.FPS < 29.97 || *r.FPS > 29.971 {
		t.Errorf("FPS = %v, want 29.97...", r.FPS)
	}
	if r.StartTimecode != "01:02:03;04" {
		t.Errorf("StartTimecode = %q, want 01:02:03;04", r.StartTimecode)
	}
	if r.Rotation != nil {
		t.Errorf("Rotation = %d, want nil", *r.Rotation)
	}
	if r.BitDepth != 8 || r.PixFmt != "yuv420p" {
		t.Errorf("BitDepth/PixFmt = %d/%q, want 8/yuv420p", r.BitDepth, r.PixFmt)
	}
	if r.ColorTransfer != "" {
		t.Errorf("ColorTransfer = %q, want empty", r.ColorTransfer)
	}
	if got := r.HDR(); got != HDRNone {
		t.Errorf("HDR() = %q, want none", got)
	}
	if r.AudioChannels != 2 || r.AudioSampleRate != 48000 {
		t.Errorf("audio = %d ch @ %d, want 2 @ 48000", r.AudioChannels, r.AudioSampleRate)
	}
}

func TestParseFFProbeHLG(t *testing.T) {
	r := loadFFProbeFixture(t, "hlg_10bit.json")
	if r.VideoCodec != "hevc" {
		t.Errorf("VideoCodec = %q, want hevc", r.VideoCodec)
	}
	if r.ColorTransfer != "arib-std-b67" || r.ColorPrimaries != "bt2020" || r.ColorSpace != "bt2020nc" {
		t.Errorf("colour = %q/%q/%q", r.ColorTransfer, r.ColorPrimaries, r.ColorSpace)
	}
	if got := r.HDR(); got != HDRHLG {
		t.Errorf("HDR() = %q, want hlg", got)
	}
	// bits_per_raw_sample is absent for this HEVC stream: the depth comes
	// from pix_fmt.
	if r.BitDepth != 10 {
		t.Errorf("BitDepth = %d, want 10 (from %q)", r.BitDepth, r.PixFmt)
	}
	if r.FPS == nil || *r.FPS != 25 {
		t.Errorf("FPS = %v, want 25", r.FPS)
	}
	if r.StartTimecode != "" {
		t.Errorf("StartTimecode = %q, want empty", r.StartTimecode)
	}
}

func TestParseFFProbeRotatedPhoneClip(t *testing.T) {
	r := loadFFProbeFixture(t, "phone_rotated.json")
	if r.Rotation == nil || *r.Rotation != 90 {
		t.Fatalf("Rotation = %v, want 90 (clockwise, from a -90 display matrix)", r.Rotation)
	}
	if r.AudioChannels != 1 || r.AudioSampleRate != 44100 {
		t.Errorf("audio = %d ch @ %d, want 1 @ 44100", r.AudioChannels, r.AudioSampleRate)
	}
	if r.FPS == nil || *r.FPS != 30 {
		t.Errorf("FPS = %v, want 30", r.FPS)
	}
}

func TestParseFFProbeFallbacks(t *testing.T) {
	// Legacy rotate tag, container timecode, a PQ transfer, and a "0/0"
	// avg_frame_rate falling back to r_frame_rate.
	raw := []byte(`{"streams":[{"codec_type":"video","codec_name":"hevc","r_frame_rate":"24000/1001","avg_frame_rate":"0/0",
		"color_transfer":"smpte2084","pix_fmt":"p010le","tags":{"rotate":"270"}}],
		"format":{"format_name":"mov","tags":{"timecode":"10:00:00:00"}}}`)
	r, err := parseFFProbeJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if r.AvgFrameRate != "" || r.FrameRate != "24000/1001" || r.FPS == nil || *r.FPS < 23.97 || *r.FPS > 23.98 {
		t.Errorf("rates = %q/%q fps %v", r.FrameRate, r.AvgFrameRate, r.FPS)
	}
	if r.Rotation == nil || *r.Rotation != 270 {
		t.Errorf("Rotation = %v, want 270", r.Rotation)
	}
	if r.StartTimecode != "10:00:00:00" {
		t.Errorf("StartTimecode = %q", r.StartTimecode)
	}
	if r.HDR() != HDRPQ || r.BitDepth != 10 {
		t.Errorf("HDR/BitDepth = %q/%d, want pq/10", r.HDR(), r.BitDepth)
	}

	// Cover art is skipped; a timebase-like rate is no fps.
	art, err := parseFFProbeJSON([]byte(`{"streams":[
		{"codec_type":"video","codec_name":"mjpeg","r_frame_rate":"90000/1","avg_frame_rate":"0/0","disposition":{"attached_pic":1}},
		{"codec_type":"video","codec_name":"h264","r_frame_rate":"90000/1","avg_frame_rate":"0/0"}],"format":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	if art.VideoCodec != "h264" || art.FPS != nil {
		t.Errorf("VideoCodec/FPS = %q/%v, want h264/nil", art.VideoCodec, art.FPS)
	}

	audioOnly, err := parseFFProbeJSON([]byte(`{"streams":[{"codec_type":"audio","codec_name":"aac","channels":2,"sample_rate":"48000"}],"format":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	if audioOnly.HDR() != "" {
		t.Errorf("audio-only HDR() = %q, want empty", audioOnly.HDR())
	}
}

func TestPixFmtBitDepth(t *testing.T) {
	for in, want := range map[string]int{
		"yuv420p": 8, "yuvj420p": 8, "nv12": 8, "yuv420p10le": 10, "yuv422p12be": 12,
		"p010le": 10, "gbrp10le": 10, "rgb48le": 0, "": 0, "rgba": 0,
	} {
		if got := pixFmtBitDepth(in); got != want {
			t.Errorf("pixFmtBitDepth(%q) = %d, want %d", in, got, want)
		}
	}
}
