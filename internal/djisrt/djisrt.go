// Package djisrt parses a DJI drone's ".srt" flight-telemetry sidecar, either
// for a single representative GPS point (ParseFirstPoint) or for the full
// per-frame telemetry track (ParseFrames / ParseTrack).
//
// DJI (and several similar consumer drones) write a subtitle-formatted
// sidecar alongside the flight video -- one .srt "cue" per frame or second,
// each cue's text line embedding flight telemetry (GPS, altitude, camera
// settings) as plain text rather than as real SRT subtitle content.
// This is never muxed into the video container, so exiftool/ffprobe never
// see it when probing the .MP4 itself -- see internal/pipeline's videoExts,
// which deliberately does NOT include ".srt".
//
// Format assumption (researched, not guessed): current-generation DJI
// firmware (Mavic/Air/Mini class, roughly 2020+) embeds coordinates as
// bracketed key-value pairs within each cue's text, e.g.
//
//	[iso: 400] [shutter: 1/320.0] [fnum: 1.7] [ev: 2.0] [ct: 5695]
//	[latitude: 30.123456] [longitude: -81.123456] [rel_alt: 6.500 abs_alt: -32.309]
//
// (field set/order varies by model and firmware -- e.g. some place
// latitude/longitude before the altitude fields, some include a
// [focal_len: ...] entry, some add a trailing font-tag closer). Older
// Phantom/Inspire-generation firmware instead embeds a single
// "GPS(longitude,latitude,altitude)" triple (that ordering -- longitude
// first -- confirmed against a third-party DJI-SRT-to-GPX converter written
// specifically to consume it). This parser accepts either, and is
// deliberately tolerant of whitespace/case variance around the bracketed
// keys (a space before the colon, e.g. "[latitude : ...]", has been observed
// on some firmware).
package djisrt

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
)

// Point is a single geotagged fix extracted from a .srt sidecar.
// Latitude/Longitude are signed decimal degrees, the same convention as
// probe.ExifResult.GPSLatitude/GPSLongitude (hemisphere-corrected, not an
// unsigned EXIF magnitude+ref pair).
type Point struct {
	Latitude  float64
	Longitude float64
}

// Frame is a single telemetry fix extracted from a DJI .srt cue or merged
// with embedded video telemetry. Optional fields are nil / empty when absent.
type Frame struct {
	TimeOffsetMs int64
	Latitude     float64
	Longitude    float64
	RelAlt       *float64
	AbsAlt       *float64
	ISO          *int
	Shutter      string
	FNum         *float64
	Roll         *float64
	Pitch        *float64
	Yaw          *float64
	GimbalPitch  *float64
	GimbalYaw    *float64
	GimbalRoll   *float64
}

// TrackIntervalMs is the minimum spacing between intermediate points when
// downsampling a flight track (at most 1 point per second).
const TrackIntervalMs int64 = 1000

// ErrNoGPSData is returned when no cue in the file carries a GPS point
// recognizable by either supported format (see package doc).
var ErrNoGPSData = errors.New("djisrt: no GPS coordinates found in file")

// latBracketRe/lonBracketRe match the current-generation bracketed
// key-value format, e.g. "[latitude: 30.123456]". Case-insensitive and
// tolerant of a space before the colon -- see package doc.
var (
	srtTimeRe = regexp.MustCompile(`^(\d{2,}):(\d{2}):(\d{2})[,.](\d{3})\s*-->`)

	latBracketRe = regexp.MustCompile(`(?i)\[\s*latitude\s*:\s*(-?\d+(?:\.\d+)?)\s*\]`)
	lonBracketRe = regexp.MustCompile(`(?i)\[\s*longitude\s*:\s*(-?\d+(?:\.\d+)?)\s*\]`)
	relAltRe     = regexp.MustCompile(`(?i)\brel_alt\s*:\s*(-?\d+(?:\.\d+)?)`)
	absAltRe     = regexp.MustCompile(`(?i)\babs_alt\s*:\s*(-?\d+(?:\.\d+)?)`)
	isoRe        = regexp.MustCompile(`(?i)\[\s*iso\s*:\s*(\d+)\s*\]`)
	shutterRe    = regexp.MustCompile(`(?i)\[\s*shutter\s*:\s*([^\]]+?)\s*\]`)
	fnumRe       = regexp.MustCompile(`(?i)\[\s*fnum\s*:\s*(\d+(?:\.\d+)?)\s*\]`)

	// gpsParenRe matches the older "GPS(longitude,latitude,altitude)"
	// inline format -- note the longitude-first ordering, see package doc.
	gpsParenRe = regexp.MustCompile(`(?i)GPS\(\s*(-?\d+(?:\.\d+)?)\s*,\s*(-?\d+(?:\.\d+)?)\s*,\s*(-?\d+(?:\.\d+)?)\s*\)`)
)

// IsTelemetry reports whether r contains DJI flight-telemetry cues in either
// supported format (bracketed [latitude: ...] [longitude: ...] or legacy
// GPS(longitude,latitude,altitude)), whether or not the cues carry a valid
// non-zero GPS fix. Returns false for plain subtitle text or empty input.
func IsTelemetry(r io.Reader) (bool, error) {
	scanner := bufio.NewScanner(r)
	buf := make([]byte, 0, 4096)
	scanner.Buffer(buf, 1<<20)

	for scanner.Scan() {
		if _, _, _, ok := parseTelemetryCoords(scanner.Text()); ok {
			return true, nil
		}
	}
	if err := scanner.Err(); err != nil {
		return false, fmt.Errorf("djisrt: read: %w", err)
	}
	return false, nil
}

// ParseFirstPoint reads a DJI .srt sidecar from r and returns the first GPS
// point found in file order. Returns ErrNoGPSData if the file parses (or at
// least reads) fine but no recognizable coordinate ever appears -- a
// distinct, non-fatal outcome from a read error, since a malformed or
// GPS-less .srt is an expected input, not a bug.
//
// r is read line-by-line rather than as one parsed SRT cue at a time: DJI's
// telemetry line is not standard subtitle prose, so there is no benefit to
// a real SRT cue parser here -- a single-pass regex search of the raw text
// is both simpler and more tolerant of the block-formatting variance
// (blank-line placement, a trailing <font> closing tag on its own line,
// CRLF vs LF) observed across DJI models/firmware. This tolerance is
// specifically about surrounding formatting, not field placement: both
// [latitude: ...] and [longitude: ...] (or both halves of GPS(...,...))
// must appear on the SAME line/cue to be matched together -- every sample
// this package's format research turned up keeps them on one line, but a
// firmware variant that splits them across lines within one cue would not
// be recognized (ParseFirstPoint keeps scanning and eventually returns
// ErrNoGPSData rather than combining a partial match across lines).
func ParseFirstPoint(r io.Reader) (Point, error) {
	scanner := bufio.NewScanner(r)
	// DJI's real per-cue payload line is short, but some firmware wraps the
	// whole telemetry line (all bracketed fields together) well past
	// bufio.Scanner's 64KiB default -- give it generous headroom rather than
	// letting a long line silently fail the scan.
	buf := make([]byte, 0, 4096)
	scanner.Buffer(buf, 1<<20)

	for scanner.Scan() {
		line := scanner.Text()
		if p, ok := extractPoint(line); ok {
			return p, nil
		}
	}
	if err := scanner.Err(); err != nil {
		return Point{}, fmt.Errorf("djisrt: read: %w", err)
	}
	return Point{}, ErrNoGPSData
}

// ParseFrames reads a DJI .srt sidecar from r and returns every valid
// telemetry frame in file order. Returns ErrNoGPSData if no recognizable
// coordinate ever appears.
func ParseFrames(r io.Reader) ([]Frame, error) {
	scanner := bufio.NewScanner(r)
	buf := make([]byte, 0, 4096)
	scanner.Buffer(buf, 1<<20)

	var frames []Frame
	var currentOffsetMs int64
	for scanner.Scan() {
		line := scanner.Text()
		if ms, ok := parseSRTTimeMs(line); ok {
			currentOffsetMs = ms
			continue
		}
		if f, ok := extractFrame(line, currentOffsetMs); ok {
			frames = append(frames, f)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("djisrt: read: %w", err)
	}
	if len(frames) == 0 {
		return nil, ErrNoGPSData
	}
	return frames, nil
}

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

// Downsample thins frames so intermediate points are at least minIntervalMs
// apart, while always keeping the first and last frames when len(frames) >= 2.
// Output timestamps remain strictly increasing when the input is non-decreasing:
// if the final frame shares a TimeOffsetMs with the previous kept point, it
// replaces that point rather than emitting a duplicate t_ms.
func Downsample(frames []Frame, minIntervalMs int64) []Frame {
	if len(frames) <= 1 || minIntervalMs <= 0 {
		out := make([]Frame, len(frames))
		copy(out, frames)
		return out
	}
	out := make([]Frame, 0, len(frames))
	out = append(out, frames[0])
	lastKept := frames[0]
	for i := 1; i < len(frames)-1; i++ {
		if frames[i].TimeOffsetMs-lastKept.TimeOffsetMs >= minIntervalMs {
			out = append(out, frames[i])
			lastKept = frames[i]
		}
	}
	last := frames[len(frames)-1]
	if last.TimeOffsetMs == lastKept.TimeOffsetMs {
		out[len(out)-1] = last
	} else {
		out = append(out, last)
	}
	return out
}

func parseSRTTimeMs(line string) (int64, bool) {
	m := srtTimeRe.FindStringSubmatch(strings.TrimSpace(line))
	if m == nil {
		return 0, false
	}
	h, err1 := strconv.ParseInt(m[1], 10, 64)
	min, err2 := strconv.ParseInt(m[2], 10, 64)
	sec, err3 := strconv.ParseInt(m[3], 10, 64)
	ms, err4 := strconv.ParseInt(m[4], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
		return 0, false
	}
	return ((h*3600+min*60+sec)*1000 + ms), true
}

// parseTelemetryCoords extracts syntactically valid, in-range coordinates
// (including (0, 0) pre-lock placeholders) from a single telemetry line in
// either supported format. If the bracketed pair is a (0, 0) placeholder, it
// still checks the legacy GPS(...) form before returning (0, 0) so a line
// carrying both keeps the legacy fix.
func parseTelemetryCoords(text string) (lat, lon float64, relAlt *float64, ok bool) {
	hasZero := false
	latM := latBracketRe.FindStringSubmatch(text)
	lonM := lonBracketRe.FindStringSubmatch(text)
	if latM != nil && lonM != nil {
		lat, errLat := strconv.ParseFloat(latM[1], 64)
		lon, errLon := strconv.ParseFloat(lonM[1], 64)
		if errLat == nil && errLon == nil && inRange(lat, lon) {
			if lat != 0 || lon != 0 {
				return lat, lon, nil, true
			}
			hasZero = true
		}
	}

	if m := gpsParenRe.FindStringSubmatch(text); m != nil {
		lon, errLon := strconv.ParseFloat(m[1], 64)
		lat, errLat := strconv.ParseFloat(m[2], 64)
		if errLat == nil && errLon == nil && inRange(lat, lon) {
			if lat != 0 || lon != 0 {
				var altPtr *float64
				if alt, err := strconv.ParseFloat(m[3], 64); err == nil {
					altPtr = &alt
				}
				return lat, lon, altPtr, true
			}
			hasZero = true
		}
	}

	if hasZero {
		return 0, 0, nil, true
	}
	return 0, 0, nil, false
}

// extractFrame parses a single telemetry line into a Frame at offsetMs.
func extractFrame(text string, offsetMs int64) (Frame, bool) {
	lat, lon, relAlt, ok := parseTelemetryCoords(text)
	if !ok || !isValidFix(lat, lon) {
		return Frame{}, false
	}
	f := Frame{
		TimeOffsetMs: offsetMs,
		Latitude:     lat,
		Longitude:    lon,
		RelAlt:       relAlt,
	}
	populateOptionalFields(&f, text)
	return f, true
}

func populateOptionalFields(f *Frame, text string) {
	if m := relAltRe.FindStringSubmatch(text); m != nil {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil {
			f.RelAlt = &v
		}
	}
	if m := absAltRe.FindStringSubmatch(text); m != nil {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil {
			f.AbsAlt = &v
		}
	}
	if m := isoRe.FindStringSubmatch(text); m != nil {
		if v, err := strconv.Atoi(m[1]); err == nil {
			f.ISO = &v
		}
	}
	if m := shutterRe.FindStringSubmatch(text); m != nil {
		f.Shutter = strings.TrimSpace(m[1])
	}
	if m := fnumRe.FindStringSubmatch(text); m != nil {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil {
			f.FNum = &v
		}
	}
}

// extractPoint tries both supported formats against a single line/cue of
// text and reports whether it found a usable point. A syntactically parsed
// coordinate is still rejected (ok=false, ParseFirstPoint keeps scanning) if
// it fails isValidFix -- see that function's doc comment.
func extractPoint(text string) (Point, bool) {
	f, ok := extractFrame(text, 0)
	if !ok {
		return Point{}, false
	}
	return Point{Latitude: f.Latitude, Longitude: f.Longitude}, true
}

// inRange reports whether lat/lon are valid signed decimal degrees, including (0,0).
func inRange(lat, lon float64) bool {
	return lat >= -90 && lat <= 90 && lon >= -180 && lon <= 180
}

// isValidFix rejects two classes of syntactically-parsed-but-unusable
// coordinates:
//
//  1. Out of range for signed decimal degrees (-90..90 latitude, -180..180
//     longitude) -- a value like "latitude: 3012.5" is not a real fix, just
//     a field this parser's tolerant regex happened to match.
//  2. Exactly (0, 0) -- DJI firmware commonly emits leading cues before GPS
//     lock with a (0,0) placeholder fix while the aircraft is still
//     acquiring satellites. Since ParseFirstPoint returns the FIRST match
//     (correct per this package's single-point contract), treating (0,0) as
//     real would silently return a bogus pre-lock placeholder instead of
//     the aircraft's actual first fix later in the same file. A genuine
//     (0,0) fix (Gulf of Guinea) is not a plausible drone flight location,
//     so this heuristic costs nothing in practice.
func isValidFix(lat, lon float64) bool {
	if !inRange(lat, lon) {
		return false
	}
	if lat == 0 && lon == 0 {
		return false
	}
	return true
}
