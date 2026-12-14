package probe

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	djiFixtureNormalHex = "0a600a580a116476746d5f50502d3130312e70726f746f120830322e30312e30301a05322e302e302a0e5445535453455249414c30303031320b31302e30302e35302e35314885e4dac448520f444a49204f736d6f506f636b65743312040801100112220a071a05766964656f1a1308801e10f0101d8fc2ef41200128083004400122002a001a2b0a061085e4dac44812214a050d0000b94352040a020164ba01050d0000803fc2010308a732ca0100d20100"
	djiFixtureHLGHex    = "0a600a580a116476746d5f50502d3130312e70726f746f120830322e30312e30301a05322e302e302a0e5445535453455249414c30303031320b31302e30302e35302e353148af8b9cc848520f444a49204f736d6f506f636b65743312040801100112240a071a05766964656f1a1308801e10f0101d8fc2ef412001280a30044001220208092a001a2b0a0610af8b9cc84812214a050d0000024352040a020132ba01050d0000803fc2010308ec32ca0100d20100"
	djiFixtureDLogMHex  = "0a600a580a116476746d5f50502d3130312e70726f746f120830322e30312e30301a05322e302e302a0e5445535453455249414c30303031320b31302e30302e35302e353148abd0cdcb48520f444a49204f736d6f506f636b65743312040801100112240a071a05766964656f1a1308801e10f0101d8fc2ef412001280a30044001220208132a001a300a0610abd0cdcb4812264a050d0000024352040a020132ba01050d0000803fc2010308c632ca01050d000080bfd20100"
)

func mustDecodeHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatalf("hex.DecodeString: %v", err)
	}
	return b
}

func pbField(num uint64, wire uint8, payload []byte) []byte {
	tag := (num << 3) | uint64(wire)
	var out []byte
	out = appendVarint(out, tag)
	if wire == 2 {
		out = appendVarint(out, uint64(len(payload)))
	}
	out = append(out, payload...)
	return out
}

func appendVarint(b []byte, v uint64) []byte {
	for v >= 0x80 {
		b = append(b, byte(v)|0x80)
		v >>= 7
	}
	return append(b, byte(v))
}

func buildTestDJIHeader(protoName string, field2_4 []byte, include2_4 bool) []byte {
	f111 := pbField(1, 2, []byte(protoName))
	f11 := pbField(1, 2, f111)
	f1 := pbField(1, 2, f11)
	var f2Inner []byte
	if include2_4 {
		f2Inner = pbField(4, 2, field2_4)
	}
	f2 := pbField(2, 2, f2Inner)
	return append(f1, f2...)
}

func TestDJIColorProfileFixtures(t *testing.T) {
	cases := []struct {
		name string
		hex  string
		want string
	}{
		{"normal", djiFixtureNormalHex, ColorProfileNormal},
		{"hlg", djiFixtureHLGHex, ColorProfileHLG},
		{"dlog_m", djiFixtureDLogMHex, ColorProfileDLogM},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := DJIColorProfile(mustDecodeHex(t, tc.hex))
			if got != tc.want {
				t.Errorf("DJIColorProfile(%s) = %q, want %q", tc.name, got, tc.want)
			}
		})
	}
}

func TestDJIColorProfileSyntheticHeaders(t *testing.T) {
	mode19 := pbField(1, 0, appendVarint(nil, 19))
	mode9 := pbField(1, 0, appendVarint(nil, 9))
	mode2 := pbField(1, 0, appendVarint(nil, 2))

	cases := []struct {
		name   string
		header []byte
		want   string
	}{
		{
			name:   "ac203 empty 2->4 is normal",
			header: buildTestDJIHeader("dvtm_ac203.proto", nil, true),
			want:   ColorProfileNormal,
		},
		{
			name:   "ac203 mode 19 is dlog_m",
			header: buildTestDJIHeader("dvtm_ac203.proto", mode19, true),
			want:   ColorProfileDLogM,
		},
		{
			name:   "ac203 mode 9 is hlg",
			header: buildTestDJIHeader("dvtm_ac203.proto", mode9, true),
			want:   ColorProfileHLG,
		},
		{
			name:   "ac206 mode 19 is dlog_m",
			header: buildTestDJIHeader("dvtm_ac206.proto", mode19, true),
			want:   ColorProfileDLogM,
		},
		{
			name:   "ac206 absent mode is unknown",
			header: buildTestDJIHeader("dvtm_ac206.proto", nil, false),
			want:   "",
		},
		{
			name:   "NEO2 mode 2 is unknown",
			header: buildTestDJIHeader("dvtm_NEO2.proto", mode2, true),
			want:   "",
		},
		{
			name:   "unknown proto is unknown",
			header: buildTestDJIHeader("dvtm_unknown.proto", mode19, true),
			want:   "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := DJIColorProfile(tc.header); got != tc.want {
				t.Errorf("DJIColorProfile = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDJIColorProfileMalformedAndTruncated(t *testing.T) {
	dlogm := mustDecodeHex(t, djiFixtureDLogMHex)
	inputs := [][]byte{
		nil,
		{},
		{0x00},                   // field number 0
		{0x0b, 0x00},             // wire type 3 (deprecated/unsupported)
		{0x0c, 0x00},             // wire type 4
		{0x0e, 0x00},             // wire type 6
		{0x0f, 0x00},             // wire type 7
		{0x08, 0x80},             // truncated varint
		{0x0a, 0x05, 0x01, 0x02}, // truncated length-delimited
		{0x08, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x02}, // overflowing varint
		[]byte("not a protobuf packet at all"),
		dlogm[:1],
		dlogm[:10],
		dlogm[:len(dlogm)/2],
		dlogm[:len(dlogm)-1],
	}
	for i, in := range inputs {
		if got := DJIColorProfile(in); got != "" {
			t.Errorf("case %d: DJIColorProfile(%x) = %q, want empty", i, in, got)
		}
	}
}

func TestDJIMetaPacketArgs(t *testing.T) {
	for _, path := range []string{"/media/DJI_0001.MP4", "-leading-dash.mp4"} {
		args := djiMetaPacketArgs(path, 2)
		idx := slices.Index(args, "-i")
		if idx < 0 || idx+1 >= len(args) || args[idx+1] != path {
			t.Errorf("djiMetaPacketArgs(%q, 2) does not place path immediately after -i: %v", path, args)
		}
		if !slices.Contains(args, "-y") || !slices.Contains(args, "-nostdin") {
			t.Errorf("djiMetaPacketArgs(%q, 2) missing -y or -nostdin: %v", path, args)
		}
		mapIdx := slices.Index(args, "-map")
		if mapIdx < 0 || mapIdx+1 >= len(args) || args[mapIdx+1] != "0:2" {
			t.Errorf("djiMetaPacketArgs(%q, 2) missing -map 0:2: %v", path, args)
		}
		if args[len(args)-1] != "pipe:1" {
			t.Errorf("djiMetaPacketArgs(%q, 2) last arg = %q, want pipe:1", path, args[len(args)-1])
		}
	}
}

func TestFFProbeDJIDetectionAndNoExtraCall(t *testing.T) {
	// Non-DJI video: real ffmpeg-generated MP4 has no djmd stream and must
	// not invoke the djmd extraction seam.
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	mp4Path := filepath.Join(dir, "plain.mp4")
	cmd := exec.Command("ffmpeg", "-y", "-nostdin", "-v", "error",
		"-f", "lavfi", "-i", "color=black:s=64x64:d=0.1",
		"-c:v", "libx264", mp4Path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg generate plain.mp4: %v (%s)", err, out)
	}

	p := New()
	defer p.Close()
	called := 0
	p.djiPacketFn = func(context.Context, string, int) ([]byte, error) {
		called++
		return nil, nil
	}
	res, err := p.FFProbe(context.Background(), mp4Path)
	if err != nil {
		t.Fatalf("FFProbe(plain.mp4): %v", err)
	}
	if res.ColorProfile != "" {
		t.Errorf("plain.mp4 ColorProfile = %q, want empty", res.ColorProfile)
	}
	if called != 0 {
		t.Errorf("djiPacketFn called %d times for non-DJI video, want 0", called)
	}

	// DJI video: ffmpeg 6.1 cannot mux a raw djmd data stream ("Could not find
	// tag for codec none"), so inject the ffprobe JSON listing codec_tag_string
	// "djmd" at stream index 2 and return the dlog_m packet from the extraction seam.
	fakeFFProbe := filepath.Join(dir, "ffprobe-djmd.sh")
	script := `#!/bin/sh
cat <<'EOF'
{"streams":[
  {"index":0,"codec_type":"video","codec_name":"hevc","width":3840,"height":2160,"r_frame_rate":"30000/1001","avg_frame_rate":"30000/1001","color_transfer":"bt709","color_primaries":"bt709","pix_fmt":"yuv420p10le"},
  {"index":1,"codec_type":"audio","codec_name":"aac","channels":2,"sample_rate":"48000"},
  {"index":2,"codec_type":"data","codec_name":"bin_data","codec_tag_string":"djmd"}
],"format":{"format_name":"mov,mp4,m4a,3gp,3g2,mj2","duration":"1.0"}}
EOF
`
	if err := os.WriteFile(fakeFFProbe, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	djiProber := &Prober{ffprobePath: fakeFFProbe}
	var gotIndex int
	djiCalls := 0
	djiProber.djiPacketFn = func(_ context.Context, _ string, streamIndex int) ([]byte, error) {
		djiCalls++
		gotIndex = streamIndex
		return mustDecodeHex(t, djiFixtureDLogMHex), nil
	}
	djiRes, err := djiProber.FFProbe(context.Background(), mp4Path)
	if err != nil {
		t.Fatalf("FFProbe(dji): %v", err)
	}
	if djiCalls != 1 || gotIndex != 2 {
		t.Errorf("djiPacketFn calls=%d index=%d, want calls=1 index=2", djiCalls, gotIndex)
	}
	if djiRes.ColorProfile != ColorProfileDLogM {
		t.Errorf("djiRes.ColorProfile = %q, want %q", djiRes.ColorProfile, ColorProfileDLogM)
	}
	if djiRes.HDR() != HDRNone {
		t.Errorf("djiRes.HDR() = %q, want %q (container view unchanged)", djiRes.HDR(), HDRNone)
	}

	// Context cancellation / deadline errors from djmd extraction must
	// propagate rather than being silently swallowed as an empty profile.
	djiProber.djiPacketFn = func(context.Context, string, int) ([]byte, error) {
		return nil, context.DeadlineExceeded
	}
	if _, err := djiProber.FFProbe(context.Background(), mp4Path); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("FFProbe(dji timeout) error = %v, want context.DeadlineExceeded", err)
	}
}

func loadDJIFixture(t *testing.T, name string) []map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "dji", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	var docs []map[string]any
	if err := json.Unmarshal(raw, &docs); err != nil {
		t.Fatalf("unmarshal fixture %s: %v", name, err)
	}
	return docs
}

func TestSummarizeDJIExposureFixtures(t *testing.T) {
	cases := []struct {
		fixture string
		want    DJIExposureSummary
	}{
		{
			fixture: "pocket3.json",
			want: DJIExposureSummary{
				ISO:              "130",
				ShutterSpeed:     "1/50",
				ColorTemperature: "6475",
			},
		},
		{
			fixture: "action4.json",
			want: DJIExposureSummary{
				ISO:              "830",
				ShutterSpeed:     "1/366",
				ColorTemperature: "5088",
			},
		},
		{
			fixture: "mini4pro.json",
			want: DJIExposureSummary{
				ISO:              "100",
				ShutterSpeed:     "1/3200",
				ColorTemperature: "5600",
				FNumber:          "1.7",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.fixture, func(t *testing.T) {
			got := SummarizeDJIExposure(loadDJIFixture(t, tc.fixture))
			if got == nil {
				t.Fatalf("SummarizeDJIExposure(%s) = nil, want %+v", tc.fixture, tc.want)
			}
			if *got != tc.want {
				t.Errorf("SummarizeDJIExposure(%s) = %+v, want %+v", tc.fixture, *got, tc.want)
			}
		})
	}
}

func TestSummarizeDJIExposureEmptyAndRange(t *testing.T) {
	if got := SummarizeDJIExposure(nil); got != nil {
		t.Errorf("nil docs = %+v, want nil", got)
	}
	if got := SummarizeDJIExposure([]map[string]any{}); got != nil {
		t.Errorf("empty docs = %+v, want nil", got)
	}
	if got := SummarizeDJIExposure([]map[string]any{{
		"SourceFile":    "/media/DJI_0001.MP4",
		"Doc1:Protocol": "dvtm_PP-101.proto",
	}}); got != nil {
		t.Errorf("docs without exposure tags = %+v, want nil", got)
	}

	got := SummarizeDJIExposure([]map[string]any{{
		"Doc1:ISO":  100.0,
		"Doc2:ISO":  200.0,
		"Doc3:ISO":  400.0,
		"Doc4:ISO":  800.0,
		"Doc10:ISO": 0.0, // invalid zero ignored
	}})
	if got == nil {
		t.Fatal("SummarizeDJIExposure(range) = nil")
	}
	if got.ISO != "300" || got.ISORange != "100-800" {
		t.Errorf("got ISO=%q ISORange=%q, want ISO=300 ISORange=100-800", got.ISO, got.ISORange)
	}
}

func TestFFProbeDJIExposureNoEE3ForPlainVideo(t *testing.T) {
	exiftool := requireTool(t, "exiftool")
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}

	dir := t.TempDir()
	mp4Path := filepath.Join(dir, "plain.mp4")
	cmd := exec.Command("ffmpeg", "-y", "-nostdin", "-v", "error",
		"-f", "lavfi", "-i", "color=black:s=64x64:d=0.1",
		"-c:v", "libx264", mp4Path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg generate plain.mp4: %v (%s)", err, out)
	}

	wrapper := filepath.Join(dir, "exiftool")
	logPath := filepath.Join(dir, "exiftool-args.log")
	t.Setenv("REAL_EXIFTOOL", exiftool)
	t.Setenv("EXIFTOOL_ARG_LOG", logPath)
	wrapperScript := `#!/bin/sh
if [ "$1" = "-stay_open" ]; then
    while IFS= read -r arg; do
        printf '%s\n' "$arg" >> "$EXIFTOOL_ARG_LOG"
        printf '%s\n' "$arg"
        [ "$arg" != "False" ] || break
    done | "$REAL_EXIFTOOL" "$@"
else
    printf '%s\n' "$@" >> "$EXIFTOOL_ARG_LOG"
    exec "$REAL_EXIFTOOL" "$@"
fi
`
	if err := os.WriteFile(wrapper, []byte(wrapperScript), 0o755); err != nil {
		t.Fatal(err)
	}

	p := NewWithExiftoolPool(1)
	p.exiftoolPath = wrapper
	p.exiftoolPool = newExiftoolPool(wrapper, 1)
	defer p.Close()

	res, err := p.FFProbe(context.Background(), mp4Path)
	if err != nil {
		t.Fatalf("FFProbe(plain.mp4): %v", err)
	}
	if res.DJIExposure != nil {
		t.Errorf("plain.mp4 DJIExposure = %+v, want nil", res.DJIExposure)
	}
	if logData, err := os.ReadFile(logPath); err == nil && strings.Contains(string(logData), "-ee3") {
		t.Errorf("plain.mp4 unexpectedly invoked exiftool -ee3: %s", logData)
	}

	// Now test with a djmd stream reported by ffprobe and a fake stay-open
	// exiftool returning the Mini 4 Pro fixture.
	fakeFFProbe := filepath.Join(dir, "ffprobe-djmd.sh")
	ffprobeScript := `#!/bin/sh
cat <<'EOF'
{"streams":[
  {"index":0,"codec_type":"video","codec_name":"hevc","width":3840,"height":2160,"r_frame_rate":"30000/1001","avg_frame_rate":"30000/1001"},
  {"index":1,"codec_type":"data","codec_name":"bin_data","codec_tag_string":"djmd"}
],"format":{"format_name":"mov,mp4,m4a,3gp,3g2,mj2","duration":"1.0"}}
EOF
`
	if err := os.WriteFile(fakeFFProbe, []byte(ffprobeScript), 0o755); err != nil {
		t.Fatal(err)
	}
	fixtureBytes, err := os.ReadFile(filepath.Join("testdata", "dji", "mini4pro.json"))
	if err != nil {
		t.Fatal(err)
	}
	fakeExiftool := filepath.Join(dir, "fake-exiftool.sh")
	exifLogPath := filepath.Join(dir, "fake-exiftool.log")
	t.Setenv("DJI_FIXTURE_JSON", string(fixtureBytes))
	t.Setenv("FAKE_EXIFTOOL_LOG", exifLogPath)
	fakeExifScript := `#!/bin/sh
if [ "$1" = "-stay_open" ]; then
    while IFS= read -r arg; do
        printf '%s\n' "$arg" >> "$FAKE_EXIFTOOL_LOG"
        case "$arg" in
            False) break ;;
            -execute*)
                id="${arg#-execute}"
                printf '%s\n' "$DJI_FIXTURE_JSON"
                printf '%s\n' "$marker"
                printf '{ready%s}\n' "$id"
                printf '%s:0\n' "$marker" >&2
                ;;
            -echo3)
                IFS= read -r marker
                printf '%s\n' "$marker" >> "$FAKE_EXIFTOOL_LOG"
                ;;
            -echo4)
                IFS= read -r _e4
                printf '%s\n' "$_e4" >> "$FAKE_EXIFTOOL_LOG"
                ;;
        esac
    done
fi
`
	if err := os.WriteFile(fakeExiftool, []byte(fakeExifScript), 0o755); err != nil {
		t.Fatal(err)
	}

	djiProber := &Prober{
		ffprobePath:  fakeFFProbe,
		exiftoolPath: fakeExiftool,
		exiftoolPool: newExiftoolPool(fakeExiftool, 1),
		djiPacketFn: func(context.Context, string, int) ([]byte, error) {
			return mustDecodeHex(t, djiFixtureDLogMHex), nil
		},
	}
	defer djiProber.Close()

	djiRes, err := djiProber.FFProbe(context.Background(), mp4Path)
	if err != nil {
		t.Fatalf("FFProbe(dji): %v", err)
	}
	if djiRes.DJIExposure == nil {
		t.Fatal("djiRes.DJIExposure = nil, want populated summary")
	}
	want := DJIExposureSummary{
		ISO:              "100",
		ShutterSpeed:     "1/3200",
		ColorTemperature: "5600",
		FNumber:          "1.7",
	}
	if *djiRes.DJIExposure != want {
		t.Errorf("djiRes.DJIExposure = %+v, want %+v", *djiRes.DJIExposure, want)
	}
	logged, err := os.ReadFile(exifLogPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"-ee3", "-n", "-j", "-G3", "-Protocol", "-ISO", "-ShutterSpeed", "-ColorTemperature", "-FNumber"} {
		if !strings.Contains(string(logged), flag) {
			t.Errorf("stay-open exiftool request missing %s in log:\n%s", flag, logged)
		}
	}
}

func TestFFProbeDJIExposureNonFatalFailures(t *testing.T) {
	dir := t.TempDir()
	fakeFFProbe := filepath.Join(dir, "ffprobe-djmd.sh")
	ffprobeScript := `#!/bin/sh
cat <<'EOF'
{"streams":[
  {"index":0,"codec_type":"video","codec_name":"hevc","width":3840,"height":2160,"r_frame_rate":"30000/1001","avg_frame_rate":"30000/1001"},
  {"index":1,"codec_type":"data","codec_name":"bin_data","codec_tag_string":"djmd"}
],"format":{"format_name":"mov,mp4,m4a,3gp,3g2,mj2","duration":"1.0"}}
EOF
`
	if err := os.WriteFile(fakeFFProbe, []byte(ffprobeScript), 0o755); err != nil {
		t.Fatal(err)
	}
	dummyMP4 := filepath.Join(dir, "clip.mp4")
	if err := os.WriteFile(dummyMP4, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	t.Run("timeout preserves FFProbeResult", func(t *testing.T) {
		slowExiftool := filepath.Join(dir, "slow-exiftool.sh")
		if err := os.WriteFile(slowExiftool, []byte("#!/bin/sh\nexec sleep 2\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		p := &Prober{
			ffprobePath:  fakeFFProbe,
			exiftoolPath: slowExiftool,
			djiPacketFn: func(context.Context, string, int) ([]byte, error) {
				return mustDecodeHex(t, djiFixtureDLogMHex), nil
			},
		}
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()

		res, err := p.FFProbe(ctx, dummyMP4)
		if err != nil {
			t.Fatalf("FFProbe(timeout) = %v, want non-fatal nil error", err)
		}
		if res.VideoCodec != "hevc" || res.ColorProfile != ColorProfileDLogM {
			t.Errorf("FFProbeResult fields lost: codec=%q profile=%q", res.VideoCodec, res.ColorProfile)
		}
		if res.DJIExposure != nil {
			t.Errorf("res.DJIExposure = %+v, want nil", res.DJIExposure)
		}
		if !errors.Is(res.DJIExposureErr, context.DeadlineExceeded) {
			t.Errorf("res.DJIExposureErr = %v, want context.DeadlineExceeded", res.DJIExposureErr)
		}
	})

	t.Run("non-zero status and invalid json record DJIExposureErr", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			script string
		}{
			{name: "nonzero", script: "#!/bin/sh\necho 'bad input' >&2\nexit 1\n"},
			{name: "invalid_json", script: "#!/bin/sh\nprintf 'not-json'\n"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				exPath := filepath.Join(dir, "exiftool-"+tc.name+".sh")
				if err := os.WriteFile(exPath, []byte(tc.script), 0o755); err != nil {
					t.Fatal(err)
				}
				p := &Prober{
					ffprobePath:  fakeFFProbe,
					exiftoolPath: exPath,
					djiPacketFn: func(context.Context, string, int) ([]byte, error) {
						return mustDecodeHex(t, djiFixtureDLogMHex), nil
					},
				}
				res, err := p.FFProbe(context.Background(), dummyMP4)
				if err != nil {
					t.Fatalf("FFProbe(%s) = %v, want non-fatal nil error", tc.name, err)
				}
				if res.VideoCodec != "hevc" || res.ColorProfile != ColorProfileDLogM {
					t.Errorf("FFProbeResult fields lost: codec=%q profile=%q", res.VideoCodec, res.ColorProfile)
				}
				if res.DJIExposure != nil {
					t.Errorf("res.DJIExposure = %+v, want nil", res.DJIExposure)
				}
				if res.DJIExposureErr == nil {
					t.Errorf("res.DJIExposureErr = nil, want non-nil error")
				}
			})
		}
	})
}

func TestParseDJITelemetry(t *testing.T) {
	docs := []map[string]any{
		{
			"SourceFile":            "/tmp/DJI_0001.MP4",
			"Doc2:SampleTime":       1.033,
			"Doc2:GPSLatitude":      30.3352,
			"Doc2:GPSLongitude":     -81.6554,
			"Doc2:RelativeAltitude": 25.5,
			"Doc2:AbsoluteAltitude": -13.3,
			"Doc2:DroneRoll":        1.2,
			"Doc2:DronePitch":       -2.4,
			"Doc2:DroneYaw":         180.0,
			"Doc2:GimbalPitch":      -15.0,
			"Doc2:GimbalYaw":        179.5,
			"Doc2:GimbalRoll":       0.2,
			"Doc1:SampleTime":       0.0,
			"Doc1:GPSLatitude":      30.3351,
			"Doc1:GPSLongitude":     -81.6555,
			"Doc1:DroneYaw":         90.0,
		},
	}
	frames := ParseDJITelemetry(docs)
	if len(frames) != 2 {
		t.Fatalf("len(frames) = %d, want 2", len(frames))
	}
	if frames[0].TimeOffsetMs != 0 || frames[0].Latitude != 30.3351 || frames[0].Yaw == nil || *frames[0].Yaw != 90.0 {
		t.Errorf("frames[0] = %+v", frames[0])
	}
	if frames[1].TimeOffsetMs != 1033 || frames[1].RelAlt == nil || *frames[1].RelAlt != 25.5 ||
		frames[1].AbsAlt == nil || *frames[1].AbsAlt != -13.3 ||
		frames[1].Roll == nil || *frames[1].Roll != 1.2 ||
		frames[1].Pitch == nil || *frames[1].Pitch != -2.4 ||
		frames[1].Yaw == nil || *frames[1].Yaw != 180.0 ||
		frames[1].GimbalPitch == nil || *frames[1].GimbalPitch != -15.0 ||
		frames[1].GimbalYaw == nil || *frames[1].GimbalYaw != 179.5 ||
		frames[1].GimbalRoll == nil || *frames[1].GimbalRoll != 0.2 {
		t.Errorf("frames[1] = %+v", frames[1])
	}
}

func TestReadDJITelemetryUnavailable(t *testing.T) {
	p := &Prober{} // HasExiftool() == false
	_, err := p.ReadDJITelemetry(context.Background(), "/nonexistent/DJI_0001.MP4")
	if !errors.Is(err, ErrToolUnavailable) {
		t.Fatalf("err = %v, want ErrToolUnavailable", err)
	}
}
