package probe

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os/exec"
	"slices"
	"strconv"
	"strings"
)

// djiMetaPacketArgs builds ffmpeg's argv for copying only the first packet of
// the djmd metadata stream at streamIndex to stdout. path is placed directly
// after -i (the ffmpeg-side analogue of exiftool's "--" separator).
func djiMetaPacketArgs(path string, streamIndex int) []string {
	return []string{
		"-y", "-nostdin", "-v", "error",
		"-i", path,
		"-map", fmt.Sprintf("0:%d", streamIndex),
		"-c", "copy",
		"-frames:d", "1",
		"-f", "data",
		"pipe:1",
	}
}

func (p *Prober) readDJMDFirstPacket(ctx context.Context, path string, streamIndex int) ([]byte, error) {
	if p.djiPacketFn != nil {
		return p.djiPacketFn(ctx, path, streamIndex)
	}
	return p.extractDJMDFirstPacket(ctx, path, streamIndex)
}

func (p *Prober) extractDJMDFirstPacket(ctx context.Context, path string, streamIndex int) ([]byte, error) {
	if !p.HasFFmpeg() {
		return nil, nil
	}
	cmd := exec.CommandContext(ctx, p.ffmpegPath, djiMetaPacketArgs(path, streamIndex)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("probe: ffmpeg %s: %w", path, ctxErr)
		}
		return nil, nil
	}
	return stdout.Bytes(), nil
}

// ColorProfileMetadataKey is the node_metadata key (under source "internal")
// storing a DJI video's camera-recorded colour profile ("normal", "hlg", or
// "dlog_m"), parsed from the first packet of the djmd metadata track.
const ColorProfileMetadataKey = "internal:color_profile"

// Camera-recorded colour profile values stored under ColorProfileMetadataKey.
const (
	ColorProfileNormal = "normal"
	ColorProfileHLG    = "hlg"
	ColorProfileDLogM  = "dlog_m"
)

// LogColorProfiles lists the camera-recorded colour profile values
// considered log footage (flat gamma needing a LUT before grading).
var LogColorProfiles = []string{
	ColorProfileDLogM,
}

// DJIColorProfile decodes the first packet of a DJI MP4's "djmd" metadata
// stream and returns the camera-recorded colour profile ("normal", "hlg", or
// "dlog_m"), or "" if the proto is unrecognised, the value is unmapped, or
// the packet is malformed.
func DJIColorProfile(header []byte) string {
	if len(header) == 0 {
		return ""
	}

	var field1, field2 []byte
	if !walkProto(header, func(num uint64, wire uint8, _ uint64, b []byte) bool {
		switch num {
		case 1:
			if wire != 2 {
				return false
			}
			field1 = b
		case 2:
			if wire != 2 {
				return false
			}
			field2 = b
		}
		return true
	}) {
		return ""
	}

	protoName, ok := decodeDJIProtoName(field1)
	if !ok || protoName == "" {
		return ""
	}

	colorMode, hasColorMode, ok := decodeDJIColorMode(field2)
	if !ok {
		return ""
	}

	switch protoName {
	case "dvtm_PP-101.proto", "dvtm_ac203.proto":
		if !hasColorMode {
			return ColorProfileNormal
		}
		switch colorMode {
		case 9:
			return ColorProfileHLG
		case 19:
			return ColorProfileDLogM
		default:
			return ""
		}
	case "dvtm_ac206.proto":
		if hasColorMode && colorMode == 19 {
			return ColorProfileDLogM
		}
		return ""
	default:
		return ""
	}
}

// decodeDJIProtoName reads field path 1 -> 1 -> 1 (relative to field 1).
func decodeDJIProtoName(field1 []byte) (string, bool) {
	if field1 == nil {
		return "", false
	}
	var field1_1 []byte
	if !walkProto(field1, func(num uint64, wire uint8, _ uint64, b []byte) bool {
		if num == 1 {
			if wire != 2 {
				return false
			}
			field1_1 = b
		}
		return true
	}) {
		return "", false
	}
	if field1_1 == nil {
		return "", false
	}
	var name string
	if !walkProto(field1_1, func(num uint64, wire uint8, _ uint64, b []byte) bool {
		if num == 1 {
			if wire != 2 {
				return false
			}
			name = string(b)
		}
		return true
	}) {
		return "", false
	}
	return name, true
}

// decodeDJIColorMode reads field path 2 -> 4 -> 1 (relative to field 2).
func decodeDJIColorMode(field2 []byte) (uint64, bool, bool) {
	if field2 == nil {
		return 0, false, true
	}
	var field2_4 []byte
	if !walkProto(field2, func(num uint64, wire uint8, _ uint64, b []byte) bool {
		if num == 4 {
			if wire != 2 {
				return false
			}
			field2_4 = b
		}
		return true
	}) {
		return 0, false, false
	}
	if len(field2_4) == 0 {
		return 0, false, true
	}
	var mode uint64
	var hasMode bool
	if !walkProto(field2_4, func(num uint64, wire uint8, val uint64, _ []byte) bool {
		if num == 1 {
			if wire != 0 {
				return false
			}
			mode = val
			hasMode = true
		}
		return true
	}) {
		return 0, false, false
	}
	return mode, hasMode, true
}

// walkProto iterates over wire-format fields in b (wire types 0, 1, 2, 5).
// Returns false on any truncated, overflowing, or unsupported wire-type data.
func walkProto(b []byte, fn func(fieldNum uint64, wireType uint8, val uint64, bytesVal []byte) bool) bool {
	for len(b) > 0 {
		tag, n := consumeVarint(b)
		if n <= 0 {
			return false
		}
		b = b[n:]
		fieldNum := tag >> 3
		wireType := uint8(tag & 0x7)
		if fieldNum == 0 {
			return false
		}
		switch wireType {
		case 0:
			v, n := consumeVarint(b)
			if n <= 0 {
				return false
			}
			b = b[n:]
			if !fn(fieldNum, 0, v, nil) {
				return false
			}
		case 1:
			if len(b) < 8 {
				return false
			}
			b = b[8:]
			if !fn(fieldNum, 1, 0, nil) {
				return false
			}
		case 2:
			l, n := consumeVarint(b)
			if n <= 0 {
				return false
			}
			b = b[n:]
			if l > uint64(len(b)) {
				return false
			}
			sub := b[:l]
			b = b[l:]
			if !fn(fieldNum, 2, 0, sub) {
				return false
			}
		case 5:
			if len(b) < 4 {
				return false
			}
			b = b[4:]
			if !fn(fieldNum, 5, 0, nil) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func consumeVarint(b []byte) (uint64, int) {
	var v uint64
	for i := 0; i < len(b) && i < 10; i++ {
		c := b[i]
		if i == 9 && c > 1 {
			return 0, 0
		}
		v |= uint64(c&0x7f) << (7 * i)
		if c < 0x80 {
			return v, i + 1
		}
	}
	return 0, 0
}

// node_metadata keys (source 'internal') for exposure values summarized from a
// DJI djmd per-frame metadata track via exiftool -ee3.
const (
	DJIKeyISO              = "DJI:ISO"
	DJIKeyISORange         = "DJI:ISORange"
	DJIKeyShutterSpeed     = "DJI:ShutterSpeed"
	DJIKeyColorTemperature = "DJI:ColorTemperature"
	DJIKeyFNumber          = "DJI:FNumber"
)

// DJIExposureSummary holds clip-level median exposure values (and ISO range
// when it varies) summarized from DJI's per-frame djmd metadata track.
type DJIExposureSummary struct {
	ISO              string
	ISORange         string
	ShutterSpeed     string
	ColorTemperature string
	FNumber          string
}

// djiExiftoolArgs builds exiftool's read-only argv for extracting per-frame DJI
// djmd tags with -ee3 -n -j -G3, ending with "--" and path so filenames
// starting with "-" can never be parsed as flags.
func djiExiftoolArgs(path string) []string {
	return []string{
		"-ee3", "-n", "-j", "-G3",
		"-Protocol", "-ISO", "-ShutterSpeed", "-ColorTemperature", "-FNumber",
		"--", path,
	}
}

func (p *Prober) readDJIExposure(ctx context.Context, path string) (*DJIExposureSummary, error) {
	if !p.HasExiftool() {
		return nil, nil
	}
	response, err := p.readExiftool(ctx, djiExiftoolArgs(path))
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("probe: dji exposure exiftool %s: %w", path, ctxErr)
		}
		return nil, fmt.Errorf("probe: dji exposure exiftool %s: %w", path, err)
	}
	if response.status != 0 {
		return nil, fmt.Errorf("probe: dji exposure exiftool %s exited with status %d: %s", path, response.status, strings.TrimSpace(response.stderr))
	}
	var docs []map[string]any
	if err := json.Unmarshal(response.stdout, &docs); err != nil {
		return nil, fmt.Errorf("probe: dji exposure parse json %s: %w", path, err)
	}
	return SummarizeDJIExposure(docs), nil
}

// SummarizeDJIExposure reduces a parsed exiftool -ee3 -n -j -G3 document list
// into a single clip-level summary using medians (and min-max for ISORange
// when min and max differ). Returns nil when there are no Doc entries with
// usable exposure values.
func SummarizeDJIExposure(docs []map[string]any) *DJIExposureSummary {
	if len(docs) == 0 {
		return nil
	}
	var isos, shutters, temps, fnums []float64
	for _, doc := range docs {
		for k, v := range doc {
			tag, ok := parseDJIDocTag(k)
			if !ok {
				continue
			}
			val, ok := parseDJIFloat(v)
			if !ok || val <= 0 {
				continue
			}
			switch tag {
			case "ISO":
				isos = append(isos, val)
			case "ShutterSpeed":
				shutters = append(shutters, val)
			case "ColorTemperature":
				temps = append(temps, val)
			case "FNumber":
				fnums = append(fnums, val)
			}
		}
	}
	if len(isos) == 0 && len(shutters) == 0 && len(temps) == 0 && len(fnums) == 0 {
		return nil
	}
	out := &DJIExposureSummary{}
	if len(isos) > 0 {
		slices.Sort(isos)
		out.ISO = strconv.Itoa(int(math.Round(medianSorted(isos))))
		minISO := int(math.Round(isos[0]))
		maxISO := int(math.Round(isos[len(isos)-1]))
		if minISO != maxISO {
			out.ISORange = fmt.Sprintf("%d-%d", minISO, maxISO)
		}
	}
	if len(shutters) > 0 {
		slices.Sort(shutters)
		out.ShutterSpeed = formatDJIShutter(medianSorted(shutters))
	}
	if len(temps) > 0 {
		slices.Sort(temps)
		out.ColorTemperature = strconv.Itoa(int(math.Round(medianSorted(temps))))
	}
	if len(fnums) > 0 {
		slices.Sort(fnums)
		out.FNumber = strconv.FormatFloat(math.Round(medianSorted(fnums)*100)/100, 'f', -1, 64)
	}
	return out
}

func parseDJIDocKey(key string) (int, string, bool) {
	if !strings.HasPrefix(key, "Doc") {
		return 0, "", false
	}
	colon := strings.IndexByte(key, ':')
	if colon <= 3 {
		return 0, "", false
	}
	n, err := strconv.Atoi(key[3:colon])
	if err != nil || n <= 0 {
		return 0, "", false
	}
	return n, key[colon+1:], true
}

func parseDJIDocTag(key string) (string, bool) {
	_, tag, ok := parseDJIDocKey(key)
	return tag, ok
}

// DJITelemetryFrame is a single per-frame telemetry sample extracted from a
// DJI video's embedded djmd stream via exiftool -ee3.
type DJITelemetryFrame struct {
	TimeOffsetMs int64
	Latitude     float64
	Longitude    float64
	RelAlt       *float64
	AbsAlt       *float64
	Roll         *float64
	Pitch        *float64
	Yaw          *float64
	GimbalPitch  *float64
	GimbalYaw    *float64
	GimbalRoll   *float64
}

func djiTelemetryExiftoolArgs(path string) []string {
	return []string{
		"-ee3", "-n", "-j", "-G3",
		"-SampleTime", "-GPSLatitude", "-GPSLongitude",
		"-RelativeAltitude", "-AbsoluteAltitude",
		"-DroneRoll", "-DronePitch", "-DroneYaw",
		"-GimbalPitch", "-GimbalYaw", "-GimbalRoll",
		"--", path,
	}
}

// ReadDJITelemetry extracts per-frame embedded telemetry from a DJI video's
// djmd metadata stream via exiftool -ee3. Returns ErrToolUnavailable when
// exiftool is absent, or nil, nil when the file has no embedded telemetry
// frames.
func (p *Prober) ReadDJITelemetry(ctx context.Context, path string) ([]DJITelemetryFrame, error) {
	if !p.HasExiftool() {
		return nil, fmt.Errorf("%w: exiftool", ErrToolUnavailable)
	}
	response, err := p.readExiftool(ctx, djiTelemetryExiftoolArgs(path))
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("probe: dji telemetry exiftool %s: %w", path, ctxErr)
		}
		return nil, fmt.Errorf("probe: dji telemetry exiftool %s: %w", path, err)
	}
	if response.status != 0 {
		return nil, fmt.Errorf("probe: dji telemetry exiftool %s exited with status %d: %s", path, response.status, strings.TrimSpace(response.stderr))
	}
	var docs []map[string]any
	if err := json.Unmarshal(response.stdout, &docs); err != nil {
		return nil, fmt.Errorf("probe: dji telemetry parse json %s: %w", path, err)
	}
	return ParseDJITelemetry(docs), nil
}

// ParseDJITelemetry turns a parsed exiftool -ee3 -n -j -G3 document list
// into chronological per-frame telemetry samples. Documents without a
// SampleTime are ignored.
func ParseDJITelemetry(docs []map[string]any) []DJITelemetryFrame {
	if len(docs) == 0 {
		return nil
	}
	type rawFrame struct {
		hasSampleTime bool
		sampleTime    float64
		lat           float64
		lon           float64
		relAlt        *float64
		absAlt        *float64
		roll          *float64
		pitch         *float64
		yaw           *float64
		gimbalPitch   *float64
		gimbalYaw     *float64
		gimbalRoll    *float64
	}
	var out []DJITelemetryFrame
	for _, doc := range docs {
		byNum := make(map[int]*rawFrame)
		for k, v := range doc {
			num, tag, ok := parseDJIDocKey(k)
			if !ok {
				continue
			}
			val, ok := parseDJIFloat(v)
			if !ok {
				continue
			}
			rf := byNum[num]
			if rf == nil {
				rf = &rawFrame{}
				byNum[num] = rf
			}
			switch tag {
			case "SampleTime":
				rf.hasSampleTime = true
				rf.sampleTime = val
			case "GPSLatitude":
				rf.lat = val
			case "GPSLongitude":
				rf.lon = val
			case "RelativeAltitude":
				c := val
				rf.relAlt = &c
			case "AbsoluteAltitude":
				c := val
				rf.absAlt = &c
			case "DroneRoll":
				c := val
				rf.roll = &c
			case "DronePitch":
				c := val
				rf.pitch = &c
			case "DroneYaw":
				c := val
				rf.yaw = &c
			case "GimbalPitch":
				c := val
				rf.gimbalPitch = &c
			case "GimbalYaw":
				c := val
				rf.gimbalYaw = &c
			case "GimbalRoll":
				c := val
				rf.gimbalRoll = &c
			}
		}
		if len(byNum) == 0 {
			continue
		}
		nums := make([]int, 0, len(byNum))
		for num := range byNum {
			nums = append(nums, num)
		}
		slices.Sort(nums)
		for _, num := range nums {
			rf := byNum[num]
			if !rf.hasSampleTime {
				continue
			}
			out = append(out, DJITelemetryFrame{
				TimeOffsetMs: int64(math.Round(rf.sampleTime * 1000)),
				Latitude:     rf.lat,
				Longitude:    rf.lon,
				RelAlt:       rf.relAlt,
				AbsAlt:       rf.absAlt,
				Roll:         rf.roll,
				Pitch:        rf.pitch,
				Yaw:          rf.yaw,
				GimbalPitch:  rf.gimbalPitch,
				GimbalYaw:    rf.gimbalYaw,
				GimbalRoll:   rf.gimbalRoll,
			})
		}
	}
	return out
}

func parseDJIFloat(v any) (float64, bool) {
	var f float64
	switch t := v.(type) {
	case float64:
		f = t
	case int:
		f = float64(t)
	case int64:
		f = float64(t)
	case json.Number:
		var err error
		f, err = t.Float64()
		if err != nil {
			return 0, false
		}
	case string:
		var err error
		f, err = strconv.ParseFloat(strings.TrimSpace(t), 64)
		if err != nil {
			return 0, false
		}
	default:
		return 0, false
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func medianSorted(sorted []float64) float64 {
	n := len(sorted)
	mid := n / 2
	if n%2 == 1 {
		return sorted[mid]
	}
	return (sorted[mid-1] + sorted[mid]) / 2
}

func formatDJIShutter(seconds float64) string {
	if seconds <= 0 {
		return ""
	}
	if seconds < 1 {
		denom := int(math.Round(1 / seconds))
		if denom >= 2 {
			return fmt.Sprintf("1/%d", denom)
		}
	}
	return strconv.FormatFloat(math.Round(seconds*1000)/1000, 'f', -1, 64)
}
