package probe

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/mediatype"
)

// CaptureTimeSourceMetadataKey is the node_metadata key (under source
// "internal") storing which tag produced media_nodes.captured_at_unix.
const CaptureTimeSourceMetadataKey = "internal:capture_time_source"

// CaptureFileOffsetMetadataKey is the node_metadata key (under source
// "internal") holding the UTC offset in minutes the file itself states for its
// capture time (ExifResult.CapturedAtOffsetMin). Absent when it states none.
const CaptureFileOffsetMetadataKey = "internal:capture_file_offset_min"

// PHashSourceMetadataKey is the node_metadata key (under source "internal")
// storing where a video's perceptual hash was sampled from (e.g.
// "video_frame@1000"), or PHashSourceUnavailable when extraction yielded no
// usable frame.
const PHashSourceMetadataKey = "internal:phash_source"

// PHashSourceUnavailable is recorded under PHashSourceMetadataKey when video
// pHash extraction ran with ffmpeg available and yielded no usable frame (e.g.
// unsupported camera-raw video or uniform-only frames), so subsequent scans
// with unchanged size and mtime do not re-spawn ffmpeg.
const PHashSourceUnavailable = "video_frame@unavailable"

// Capture time source values stored on ExifResult.CapturedAtSource and
// persisted as node_metadata (source='internal', key=CaptureTimeSourceMetadataKey).
const (
	CaptureSourceExifOffset      = "exif_offset"
	CaptureSourceExifLocal       = "exif_local"
	CaptureSourceSonyXML         = "sony_xml"
	CaptureSourceKeys            = "keys"
	CaptureSourceXMP             = "xmp"
	CaptureSourceQuickTimeUTC    = "quicktime_utc"
	CaptureSourceQuickTimeUTCEnd = "quicktime_utc_end"
	// The upload engine records these when a file has no embedded time: the
	// client's X-Capture-Timestamp, a date in the file name, or the upload time.
	CaptureSourceClient     = "client"
	CaptureSourceFilename   = "filename"
	CaptureSourceUploadTime = "upload_time"
	// CaptureSourceUser marks a capture time a person typed in for one asset.
	// Nothing that reads the file, a scan or a camera clock offset changes it.
	CaptureSourceUser = "user"
)

// ExifResult holds the fields spec Pillar 4 inherits from parent to child
// (DateTimeOriginal/OffsetTimeOriginal preserved as CapturedAt, GPS,
// Make/Model/LensModel/SerialNumber) plus the graph-relevant XMP identity
// tags, with everything else exiftool reported available in Raw for
// node_metadata overflow (source='exiftool').
type ExifResult struct {
	MetadataConflicts map[string]MetadataConflict

	OriginalDocumentID string // XMP:OriginalDocumentID
	DocumentID         string // XMP:DocumentID
	DerivedFromID      string // XMP:DerivedFromDocumentID, else XMP:DerivedFrom

	CapturedAt       *time.Time // from the precedence list in capturedAt()
	CapturedAtSource string     // CaptureSource* constant identifying which tag produced CapturedAt
	// CapturedAtOffsetMin is the UTC offset in minutes the file itself states
	// for CapturedAt. Only the exif_offset and keys sources state one; nil
	// for any other.
	CapturedAtOffsetMin *int
	Make                string
	Model               string
	LensModel           string
	SerialNumber        string

	// GPSLatitude/GPSLongitude come from the Composite group, NOT the raw
	// EXIF group: EXIF:GPSLatitude/GPSLongitude are unsigned magnitudes --
	// verified against a real exiftool build, a file tagged
	// GPSLatitudeRef=S keeps EXIF:GPSLatitude positive while
	// Composite:GPSLatitude is the correctly hemisphere-signed value. Using
	// the EXIF group directly would silently put southern/western
	// coordinates in the wrong hemisphere.
	GPSLatitude  *float64
	GPSLongitude *float64

	// GPSAltitude is Composite:GPSAltitude, metres above sea level and
	// signed (GPSAltitudeRef=1 makes it negative), the same reason the
	// coordinates come from the Composite group. RelativeAltitude and
	// AbsoluteAltitude are a DJI photo's XMP drone-dji tags: metres above
	// take-off and above sea level. Each is nil when absent, not finite or
	// outside altitudeMinM..altitudeMaxM.
	GPSAltitude      *float64
	RelativeAltitude *float64
	AbsoluteAltitude *float64

	// EditSettingsAt is the mtime of the XMP sidecar that holds develop
	// settings (lc:settings), nil for none. The settings are never kept.
	EditSettingsAt *int64

	Orientation int // EXIF:Orientation (1-8, 0 if absent/invalid)
	// ContainerOrientation is the EXIF-equivalent orientation (1-8) a
	// HEIC/HEIF container's irot and imir state, set only when Orientation is
	// 0. It is derived, not a tag of the file, so it is never stored or
	// inherited as EXIF:Orientation.
	ContainerOrientation int
	// ContainerOrientationUnknown is true when the container read failed, so
	// ContainerOrientation being 0 says nothing about the file.
	ContainerOrientationUnknown bool

	// Width and Height are the stored pixel size, before any orientation is
	// applied (see DisplaySize). Both are 0 when unknown.
	Width, Height int

	Raw map[string]string
}

// MaxToolOutputBytes caps what one exiftool read or one ffmpeg frame may
// return on stdout. The largest legitimate output is an embedded full-size
// JPEG.
const MaxToolOutputBytes = 64 << 20

// MaxTelemetryOutputBytes caps exiftool's per-frame telemetry reads (-ee3),
// whose output grows with clip length: a few hundred bytes per frame, so half
// an hour at a high frame rate already exceeds MaxToolOutputBytes.
const MaxTelemetryOutputBytes = 256 << 20

// ErrExiftoolOutputTooLarge is returned when an exiftool read produces more
// than exiftoolOutputLimit allows.
var ErrExiftoolOutputTooLarge = errors.New("probe: exiftool output exceeds size limit")

var errToolOutputTooLarge = errors.New("probe: tool output exceeds size limit")

// exiftoolOutputLimit returns the stdout cap for a read command's argv.
func exiftoolOutputLimit(args []string) int {
	// The last element is the file path, not an option.
	if slices.Contains(args[:len(args)-1], "-ee3") {
		return MaxTelemetryOutputBytes
	}
	return MaxToolOutputBytes
}

// cappedBuffer collects writes up to limit bytes and fails the write that
// would go over it, which makes os/exec stop reading the child's output.
type cappedBuffer struct {
	buf      bytes.Buffer
	limit    int
	exceeded bool
}

func (b *cappedBuffer) Write(data []byte) (int, error) {
	if len(data) > b.limit-b.buf.Len() {
		b.exceeded = true
		return 0, errToolOutputTooLarge
	}
	return b.buf.Write(data)
}

// readExiftool runs a read command built by the pure argv constructors.
func (p *Prober) readExiftool(ctx context.Context, args []string) (exiftoolResponse, error) {
	args = exiftoolReadArgs(args)
	path := args[len(args)-1]
	limit := p.maxExiftoolOutput
	if limit <= 0 {
		limit = exiftoolOutputLimit(args)
	}
	// ExifTool treats -executeN as a filename after "--", so that
	// separator only works in one-shot argv. Absolute Unix paths start
	// with '/' and cannot be parsed as options, comments, or stdin.
	// Use argv for anything the argument-file parser could reinterpret.
	if p.exiftoolPool != nil && strings.HasPrefix(path, "/") && !strings.ContainsAny(path, "\r\n\x00") {
		return p.exiftoolPool.run(ctx, args[:len(args)-2], path, limit)
	}

	cmd := exec.CommandContext(ctx, p.exiftoolPath, args...)
	stdout := cappedBuffer{limit: limit}
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return exiftoolResponse{}, ctxErr
	}
	// Checked before err: closing the pipe early usually kills exiftool with
	// SIGPIPE, which would hide the reason.
	if stdout.exceeded {
		return exiftoolResponse{}, ErrExiftoolOutputTooLarge
	}
	response := exiftoolResponse{stdout: stdout.buf.Bytes(), stderr: stderr.String()}
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() < 0 {
			return response, err
		}
		response.status = exitErr.ExitCode()
	}
	return response, nil
}

// Exif runs exiftool against path and parses its JSON output. ctx controls
// the request deadline, including any wait for a process in the read pool.
func (p *Prober) Exif(ctx context.Context, path string) (*ExifResult, error) {
	if !p.HasExiftool() {
		return nil, fmt.Errorf("%w: exiftool", ErrToolUnavailable)
	}

	response, err := p.readExiftool(ctx, exiftoolArgs(path))
	if err != nil {
		return nil, fmt.Errorf("probe: exiftool %s: %w (stderr: %s)", path, err, response.stderr)
	}
	if response.status != 0 {
		return nil, fmt.Errorf("probe: exiftool %s: exit status %d (stderr: %s)", path, response.status, response.stderr)
	}

	var rows []map[string]any
	if err := json.Unmarshal(response.stdout, &rows); err != nil {
		return nil, fmt.Errorf("probe: parse exiftool output for %s: %w", path, err)
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("probe: exiftool returned no result for %s", path)
	}
	row := rows[0]

	sidecar, settingsAt, err := p.readSidecarRow(ctx, path)
	if err != nil {
		return nil, err
	}
	delete(row, editSettingsKey)
	result := exifResultWithSidecar(row, sidecar)
	result.EditSettingsAt = settingsAt
	if result.Orientation == 0 && mediatype.IsHEIC(filepath.Ext(path)) {
		// A second read: the -n one above gives irot as a bare number whose
		// unit differs between exiftool releases.
		// A failure here must not cost the metadata already read.
		if result.ContainerOrientation, err = p.heifOrientation(ctx, path); err != nil {
			result.ContainerOrientationUnknown = true
		}
	}
	return result, nil
}

func exifResultWithSidecar(row, sidecar map[string]any) *ExifResult {
	captureTime, captureSource := capturedAt(sidecar)
	if captureSource == CaptureSourceExifLocal {
		// Read the embedded timestamp before overlaying the raw tags so a
		// zone-less sidecar cannot replace an instant with a known offset.
		if t, source := capturedAt(row); t != nil && source != CaptureSourceExifLocal {
			captureTime, captureSource = t, source
		}
	}
	conflicts := mergeSidecarRow(row, sidecar)
	result := exifResultFromRow(row)
	result.MetadataConflicts = conflicts
	if captureTime != nil {
		result.CapturedAt, result.CapturedAtSource = captureTime, captureSource
		result.CapturedAtOffsetMin = statedOffsetMin(captureTime, captureSource)
	}
	if lat, lon := conflictGPS(sidecar); lat != nil && lon != nil {
		result.GPSLatitude, result.GPSLongitude = lat, lon
	}
	// A sidecar's heights replace the embedded ones the same way its GPS does.
	if alt := conflictGPSAltitude(sidecar); alt != nil {
		result.GPSAltitude = alt
	}
	if v := valAltitudePtr(sidecar, "XMP:RelativeAltitude"); v != nil {
		result.RelativeAltitude = v
	}
	if v := valAltitudePtr(sidecar, "XMP:AbsoluteAltitude"); v != nil {
		result.AbsoluteAltitude = v
	}
	return result
}

// Heights outside this range (metres) are treated as bad data: the Dead Sea
// shore is near -430 m and Everest is 8,849 m.
const (
	altitudeMinM = -500
	altitudeMaxM = 9000
)

// valAltitudePtr reads a height in metres. exiftool gives a plain number for
// most tags but a string such as "+85.20" for DJI's XMP altitudes. Non-finite
// and out-of-range values read as absent.
func valAltitudePtr(row map[string]any, key string) *float64 {
	var f float64
	switch t := row[key].(type) {
	case float64:
		f = t
	case string:
		v, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		if err != nil {
			return nil
		}
		f = v
	default:
		return nil
	}
	if math.IsNaN(f) || math.IsInf(f, 0) || f < altitudeMinM || f > altitudeMaxM {
		return nil
	}
	return &f
}

// conflictGPSAltitude reads a standalone XMP sidecar's height: the signed
// Composite value, else XMP:GPSAltitude with its GPSAltitudeRef applied
// (the raw tag is an unsigned magnitude, 1 meaning below sea level).
func conflictGPSAltitude(row map[string]any) *float64 {
	if v := valAltitudePtr(row, "Composite:GPSAltitude"); v != nil {
		return v
	}
	v := valAltitudePtr(row, "XMP:GPSAltitude")
	if v == nil {
		return nil
	}
	if ref, ok := row["XMP:GPSAltitudeRef"]; ok && strings.TrimSpace(fmt.Sprint(ref)) == "1" {
		neg := -*v
		if neg < altitudeMinM {
			return nil
		}
		return &neg
	}
	return v
}

// exifResultFromRow maps one exiftool JSON row (already merged with its XMP
// sidecar) onto an ExifResult. Pure, so the tag mapping is testable without
// an exiftool binary.
func exifResultFromRow(row map[string]any) *ExifResult {
	result := &ExifResult{
		OriginalDocumentID: valString(row, "XMP:OriginalDocumentID"),
		DocumentID:         valString(row, "XMP:DocumentID"),
		DerivedFromID:      cmp.Or(valString(row, "XMP:DerivedFromDocumentID"), valString(row, "XMP:DerivedFrom")),
		LensModel:          valString(row, "EXIF:LensModel"),
		GPSLatitude:        valFloatPtr(row, "Composite:GPSLatitude"),
		GPSLongitude:       valFloatPtr(row, "Composite:GPSLongitude"),
		GPSAltitude:        valAltitudePtr(row, "Composite:GPSAltitude"),
		RelativeAltitude:   valAltitudePtr(row, "XMP:RelativeAltitude"),
		AbsoluteAltitude:   valAltitudePtr(row, "XMP:AbsoluteAltitude"),
		Orientation:        valOrientation(row, "EXIF:Orientation"),
		Raw:                flattenToStrings(row),
	}
	result.Width, result.Height = imageSize(row)
	result.CapturedAt, result.CapturedAtSource = capturedAt(row)
	result.CapturedAtOffsetMin = statedOffsetMin(result.CapturedAt, result.CapturedAtSource)
	result.Make, result.Model = cameraMakeModel(row)
	result.SerialNumber = cameraSerial(row)
	return result
}

// cameraMakeModelSources are the (make, model) tag pairs cameraMakeModel
// tries in order (#726). EXIF wins when it carries either half; phone and
// action-camera videos have no EXIF block, so their identity lives in
// container tags instead: Sony XAVC's XML metadata, Android's
// QuickTime keys, then Apple's QuickTime/Keys atoms. The pair is taken
// from one source as a unit, never mixed across these sources; only a
// make-only pair whose make matches the DJI encoder's may take its model
// from that encoder.
type makeModelSource struct {
	makes []string
	model string
}

var cameraMakeModelSources = []makeModelSource{
	{makes: []string{"EXIF:Make"}, model: "EXIF:Model"},
	{makes: []string{"XML:DeviceManufacturer"}, model: "XML:DeviceModelName"},
	{makes: []string{"QuickTime:AndroidMake", "QuickTime:AndroidManufacturer"}, model: "QuickTime:AndroidModel"},
	{makes: []string{"QuickTime:Make"}, model: "QuickTime:Model"},
	// Under -G (family 0) exiftool reports Apple's Keys atoms as
	// QuickTime:Make/Model, matched above; this pair only matters if the
	// args ever switch to -G1.
	{makes: []string{"Keys:Make"}, model: "Keys:Model"},
}

// djiEncoderPrefix marks a DJI clip's QuickTime:Encoder ("DJI NEO2",
// "DJI OsmoPocket3"): the remainder is the model name.
const djiEncoderPrefix = "DJI "

// cameraMakeModel derives the camera make and model from row, falling back
// through cameraMakeModelSources and finally a DJI QuickTime:Encoder; a
// GoPro clip's model-only pair gets make "GoPro" (isGoProClip). The
// probe never writes them back to the probed file; like any EXIF make/model
// they are persisted (EXIF:Make in node_metadata, camera_model) and so are
// what inherit-metadata copies into a derived child.
func cameraMakeModel(row map[string]any) (cameraMake, cameraModel string) {
	encMake, encModel := djiEncoderMakeModel(row)
	for _, src := range cameraMakeModelSources {
		var mk string
		for _, k := range src.makes {
			if mk = strings.TrimSpace(valString(row, k)); mk != "" {
				break
			}
		}
		md := strings.TrimSpace(valString(row, src.model))
		if mk != "" || md != "" {
			// A make-only pair ("DJI" with no model) may still take its
			// model from the DJI encoder, but only when the makes agree:
			// the encoder never lends a model to another vendor's make.
			if md == "" && encModel != "" && strings.EqualFold(mk, encMake) {
				md = encModel
			}
			// GoPro writes no make tag at all: its GPMF box carries only
			// the model ("HERO13 Black"), which exiftool reports as
			// QuickTime:Model. A model-only pair from a clip GoPro's own
			// encoder or metadata track wrote takes make "GoPro".
			if mk == "" && md != "" && (isGoProClip(row) || goProModel.MatchString(md)) {
				mk = goProMake
			}
			return mk, md
		}
	}
	return encMake, encModel
}

// goProMake is the make given to a GoPro clip, which names no make itself.
const goProMake = "GoPro"

// goProModel matches GoPro's own model names ("HERO13 Black", "HERO9 Black",
// "GoPro Max"), so a remuxed clip (ffmpeg -c copy rewrites the compressor and
// handler names but keeps QuickTime:Model) still gets make "GoPro".
var goProModel = regexp.MustCompile(`^(HERO\d+\b|GoPro )`)

// isGoProClip reports whether row is from a GoPro camera: its video track's
// QuickTime:CompressorName ("GoPro H.265 encoder", "GoPro AVC encoder") or
// its metadata track's QuickTime:HandlerDescription ("GoPro MET") names
// GoPro.
func isGoProClip(row map[string]any) bool {
	for _, key := range []string{"QuickTime:CompressorName", "QuickTime:HandlerDescription"} {
		if strings.HasPrefix(strings.TrimSpace(valString(row, key)), goProMake+" ") {
			return true
		}
	}
	return false
}

// djiEncoderMakeModel reads a DJI QuickTime:Encoder ("DJI NEO2") as make
// "DJI" and the remainder as the model, or returns empty strings.
func djiEncoderMakeModel(row map[string]any) (cameraMake, cameraModel string) {
	enc := strings.TrimSpace(valString(row, "QuickTime:Encoder"))
	if model, ok := strings.CutPrefix(enc, djiEncoderPrefix); ok {
		if model = strings.TrimSpace(model); model != "" {
			return "DJI", model
		}
	}
	return "", ""
}

// cameraSerialSources are the serial-number tags cameraSerial tries in
// order (#726): EXIF, then the maker notes (Canon video keeps its body
// serial in InternalSerialNumber only), then Sony XAVC's XML.
//
// A GoPro clip's QuickTime:CameraSerialNumber is deliberately not read:
// clock offsets key on camera_serial before camera_model, so a GoPro offset
// configured by model would silently stop applying once its clips gained a
// serial.
var cameraSerialSources = []string{
	"EXIF:SerialNumber",
	"MakerNotes:SerialNumber",
	"MakerNotes:InternalSerialNumber",
	"XML:DeviceSerialNo",
}

// cameraSerial returns the first real serial number in row. A placeholder
// (all zeros, or 4294967295 -- 0xFFFFFFFF, which Sony XAVC writes when the
// body has no serial to report) is skipped, so it never keys a per-camera
// clock offset or matches two unrelated bodies as "the same camera".
func cameraSerial(row map[string]any) string {
	for _, key := range cameraSerialSources {
		if s := strings.TrimSpace(valString(row, key)); !isPlaceholderSerial(s) {
			return s
		}
	}
	return ""
}

func isPlaceholderSerial(s string) bool {
	return s == "" || s == "4294967295" || strings.Trim(s, "0") == ""
}

// ExifOrientation reads only EXIF:Orientation (1-8) from path via exiftool
// without dumping full metadata or reading an XMP sidecar. A HEIC/HEIF file
// without the tag yields the orientation its container states instead. Returns
// 0 when there is none, or the tag is out of range.
func (p *Prober) ExifOrientation(ctx context.Context, path string) (int, error) {
	if !p.HasExiftool() {
		return 0, fmt.Errorf("%w: exiftool", ErrToolUnavailable)
	}
	if mediatype.IsHEIC(filepath.Ext(path)) {
		return p.heifOrientation(ctx, path)
	}
	response, err := p.readExiftool(ctx, []string{"-n", "-s3", "-EXIF:Orientation", "--", path})
	if err != nil {
		return 0, fmt.Errorf("probe: exiftool orientation %s: %w (stderr: %s)", path, err, response.stderr)
	}
	if response.status != 0 {
		return 0, fmt.Errorf("probe: exiftool orientation %s: exit status %d (stderr: %s)", path, response.status, response.stderr)
	}
	val, err := strconv.Atoi(strings.TrimSpace(string(response.stdout)))
	if err != nil || val < 1 || val > 8 {
		return 0, nil //nolint:nilerr // no usable orientation means unknown (0)
	}
	return val, nil
}

// readSidecarRow looks for a standalone XMP sidecar next to path (see
// SidecarPath for the two naming forms and which one wins) and, if one
// exists, reads it through exiftool the same read-only way as the RAW
// itself -- exiftoolArgs, unchanged, so the never-writes property
// TestExiftoolArgsNeverWrite proves stays intact for this second invocation
// too. SidecarPath's stat check is what keeps exiftool's behavior/exit code
// unchanged for the common case of no sidecar: exiftool is never invoked a
// second time unless a sidecar file actually exists. An absent, unreadable
// or malformed sidecar contributes no tags. Transport errors still fail the
// probe for this file.
//
// path itself already being a ".xmp" short-circuits: even with .xmp
// registered in internal/projectfile, a direct probe on an .xmp can still
// reach here, and an .xmp never has a sidecar of its own -- without this
// check "x.xmp" would look for "x.xmp.xmp" and, worse, the stem form of
// "x.xmp" is "x.xmp" itself, which would merge the file's own row into
// itself at twice the subprocess cost. The symlink/FIFO rejection lives in
// SidecarPath.
func (p *Prober) readSidecarRow(ctx context.Context, path string) (map[string]any, *int64, error) {
	if IsSidecarPath(path) {
		return nil, nil, nil
	}

	sidecar := SidecarPath(path)
	if sidecar == "" {
		return nil, nil, nil
	}

	response, err := p.readExiftool(ctx, exiftoolArgs(sidecar))
	if err != nil {
		return nil, nil, fmt.Errorf("probe: exiftool sidecar %s: %w", sidecar, err)
	}
	if response.status != 0 {
		return nil, nil, nil
	}

	var rows []map[string]any
	if err := json.Unmarshal(response.stdout, &rows); err != nil || len(rows) == 0 {
		return nil, nil, nil //nolint:nilerr // an unreadable sidecar contributes no metadata
	}
	if own, ok := p.ownedSidecar(sidecar); ok {
		dropOwnedValues(rows[0], own)
	}
	return rows[0], takeEditSettings(rows[0], sidecar), nil
}

// exifTimeLayout matches exiftool's "YYYY:MM:DD HH:MM:SS[+-]HH:MM" (or Z) format.
// Go's time layout is token-positional (2006/01/02/etc.), so the literal
// colons and space here are matched literally against the input -- this is
// not a coincidence of exiftool's format resembling Go's reference time.
// Z07:00 accepts both "Z" and numeric offsets while still requiring an
// explicit zone/offset to be present.
const exifTimeLayout = "2006:01:02 15:04:05Z07:00"

// exifTimeLayoutNoOffset is used when a tag carries no UTC offset (parsed as
// UTC, since that's Go's default for an unzoned layout -- callers should
// consult CapturedAtSource to distinguish local wall-clock times from UTC).
const exifTimeLayoutNoOffset = "2006:01:02 15:04:05"

const isoTimeLayoutNoOffset = "2006-01-02T15:04:05"

func parseExifOffsetTime(s string) (time.Time, bool) {
	if t, err := time.Parse(exifTimeLayout, s); err == nil {
		return t, true
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, true
	}
	return time.Time{}, false
}

func parseExifLocalTime(s string) (time.Time, bool) {
	if t, err := time.Parse(exifTimeLayoutNoOffset, s); err == nil {
		return t, true
	}
	if t, err := time.Parse(isoTimeLayoutNoOffset, s); err == nil {
		return t, true
	}
	return time.Time{}, false
}

func parseQuickTimeUTCTime(s string) (time.Time, bool) {
	if t, ok := parseExifLocalTime(s); ok {
		return t, true
	}
	if t, ok := parseExifOffsetTime(s); ok {
		return t.UTC(), true
	}
	return time.Time{}, false
}

func isAndroidVideo(row map[string]any) bool {
	return valString(row, "QuickTime:AndroidVersion") != "" || valString(row, "QuickTime:AndroidModel") != ""
}

func valDurationSeconds(row map[string]any, key string) (float64, bool) {
	v, ok := row[key]
	if !ok || v == nil {
		return 0, false
	}
	var dur float64
	switch t := v.(type) {
	case float64:
		dur = t
	case int:
		dur = float64(t)
	case int64:
		dur = float64(t)
	case string:
		s := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(t), "s"))
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return 0, false
		}
		dur = f
	default:
		return 0, false
	}
	if math.IsNaN(dur) || math.IsInf(dur, 0) {
		return 0, false
	}
	return dur, true
}

// maxPlausibleVideoDurationSeconds bounds QuickTime:Duration before
// subtracting it from an Android video's end-of-recording CreateDate.
// Corrupt mvhd headers can report huge durations that would overflow
// time.Duration or shift the timestamp by decades.
const maxPlausibleVideoDurationSeconds = 7 * 24 * 60 * 60

// capturedAt extracts the capture timestamp and its source tag class using a
// fixed precedence list (first hit wins):
//  1. Composite:SubSecDateTimeOriginal with an offset (exif_offset)
//  2. EXIF:DateTimeOriginal + EXIF:OffsetTimeOriginal (exif_offset)
//  3. XML:CreationDateValue (sony_xml) and QuickTime:CreationDate / Keys:CreationDate (keys), with an offset
//  4. XMP:DateTimeOriginal / XMP-exif:DateTimeOriginal (xmp when offset present, exif_local otherwise)
//  5. EXIF:DateTimeOriginal without an offset (exif_local)
//  6. QuickTime:CreateDate, falling back to QuickTime:MediaCreateDate, as UTC
//     (quicktime_utc; skips zero/pre-1990 dates). When QuickTime:AndroidVersion
//     or QuickTime:AndroidModel is present and QuickTime:Duration > 0, subtracts
//     the rounded duration to correct end-of-recording timestamps (quicktime_utc_end).
func capturedAt(row map[string]any) (*time.Time, string) {
	// 1. Composite:SubSecDateTimeOriginal already combines DateTimeOriginal and
	// OffsetTimeOriginal (and sub-seconds, when present) into one string.
	if s := valString(row, "Composite:SubSecDateTimeOriginal"); s != "" {
		if t, ok := parseExifOffsetTime(s); ok {
			return &t, CaptureSourceExifOffset
		}
	}

	// 2. EXIF:DateTimeOriginal + EXIF:OffsetTimeOriginal.
	dto := valString(row, "EXIF:DateTimeOriginal")
	if dto != "" {
		if offset := valString(row, "EXIF:OffsetTimeOriginal"); offset != "" {
			if t, ok := parseExifOffsetTime(dto + offset); ok {
				return &t, CaptureSourceExifOffset
			}
		}
	}

	// 3. Sony XAVC NRT XML (XML:CreationDateValue) and Apple QuickTime/Keys
	// CreationDate (both carry an explicit offset).
	if s := valString(row, "XML:CreationDateValue"); s != "" {
		if t, ok := parseExifOffsetTime(s); ok {
			return &t, CaptureSourceSonyXML
		}
	}
	for _, key := range []string{"QuickTime:CreationDate", "Keys:CreationDate"} {
		if s := valString(row, key); s != "" {
			if t, ok := parseExifOffsetTime(s); ok {
				return &t, CaptureSourceKeys
			}
		}
	}

	// 4. XMP:DateTimeOriginal / XMP-exif:DateTimeOriginal (offset if present).
	for _, key := range []string{"XMP:DateTimeOriginal", "XMP-exif:DateTimeOriginal"} {
		if s := valString(row, key); s != "" {
			if t, ok := parseExifOffsetTime(s); ok {
				return &t, CaptureSourceXMP
			}
			if t, ok := parseExifLocalTime(s); ok {
				return &t, CaptureSourceExifLocal
			}
		}
	}

	// 5. EXIF:DateTimeOriginal without an offset (UTC fallback until zone resolution).
	if dto != "" {
		if t, ok := parseExifLocalTime(dto); ok {
			return &t, CaptureSourceExifLocal
		}
	}

	// 6. QuickTime:CreateDate, falling back to QuickTime:MediaCreateDate, as UTC.
	for _, key := range []string{"QuickTime:CreateDate", "QuickTime:MediaCreateDate"} {
		s := valString(row, key)
		if s == "" || s == "0000:00:00 00:00:00" {
			continue
		}
		t, ok := parseQuickTimeUTCTime(s)
		if !ok || t.Year() < 1990 {
			continue
		}
		if isAndroidVideo(row) {
			if dur, ok := valDurationSeconds(row, "QuickTime:Duration"); ok && dur > 0 && dur <= maxPlausibleVideoDurationSeconds {
				t = t.Add(-time.Duration(math.Round(dur)) * time.Second)
				return &t, CaptureSourceQuickTimeUTCEnd
			}
		}
		return &t, CaptureSourceQuickTimeUTC
	}

	return nil, ""
}

// statedOffsetMin is the UTC offset a capture time carries in the file: only
// the exif_offset and keys sources (EXIF OffsetTime*, QuickTime CreationDate)
// state a zone for the place of the shot. The parsed time keeps that zone;
// the other sources are UTC or zone-less and say nothing about it.
func statedOffsetMin(t *time.Time, source string) *int {
	if t == nil || (source != CaptureSourceExifOffset && source != CaptureSourceKeys) {
		return nil
	}
	_, secs := t.Zone()
	m := secs / 60
	return &m
}

func valString(row map[string]any, key string) string {
	v, ok := row[key]
	if !ok || v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return t
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	default:
		return fmt.Sprint(t)
	}
}

func valFloatPtr(row map[string]any, key string) *float64 {
	v, ok := row[key]
	if !ok {
		return nil
	}
	f, ok := v.(float64)
	if !ok {
		return nil
	}
	return &f
}

func valOrientation(row map[string]any, key string) int {
	v, ok := row[key]
	if !ok || v == nil {
		return 0
	}
	var n int
	switch t := v.(type) {
	case float64:
		n = int(t)
	case int:
		n = t
	case int64:
		n = int(t)
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(t))
		if err != nil {
			return 0
		}
		n = parsed
	default:
		return 0
	}
	if n < 1 || n > 8 {
		return 0
	}
	return n
}

func flattenToStrings(row map[string]any) map[string]string {
	out := make(map[string]string, len(row))
	for k, v := range row {
		if KeywordKeys[k] {
			out[k] = keywordsJSON(v)
			continue
		}
		if arr, ok := v.([]any); ok && joinedListKeys[k] {
			out[k] = joinList(arr)
			continue
		}
		if FirstValueKeys[k] {
			if arr, ok := v.([]any); ok {
				if len(arr) == 0 {
					continue
				}
				v = arr[0]
			}
		}
		out[k] = fmt.Sprint(v)
	}
	return out
}

// FirstValueKeys are repeated tags where only the first entry is kept.
// Sony NRT XML lists one LtcChange element per timecode discontinuity;
// exiftool -j reports several as a JSON array, which fmt.Sprint would store
// as "[08160000 11480100]". The first entry is the clip's starting LTC,
// which is what docs/schema.md documents for these keys.
var FirstValueKeys = map[string]bool{
	"XML:LtcChangeTableLtcChangeValue":      true,
	"XML:LtcChangeTableLtcChangeFrameCount": true,
	"XML:LtcChangeTableLtcChangeStatus":     true,
}

// joinedListKeys are list-valued text tags (dc:creator is an ordered list
// of authors) stored as one "A; B" string: fmt.Sprint would flatten them to
// "[A B]", losing where one name ends.
var joinedListKeys = map[string]bool{
	"XMP:Creator": true,
}

// joinList joins a list value's non-empty items with "; ".
func joinList(items []any) string {
	parts := make([]string, 0, len(items))
	for _, it := range items {
		if it == nil {
			continue
		}
		var s string
		switch t := it.(type) {
		case string:
			s = t
		case float64:
			s = strconv.FormatFloat(t, 'f', -1, 64)
		default:
			s = fmt.Sprint(t)
		}
		if s = strings.TrimSpace(s); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "; ")
}

// KeywordKeys are the list-valued keyword tags. exiftool reports several
// keywords as a JSON array and a single one as a bare scalar; fmt.Sprint
// would flatten an array to "[a b multi word]", losing where one keyword
// ends. These keys are stored as a JSON array of strings instead, whatever
// exiftool reported, so a reader can split them exactly (ParseKeywords).
var KeywordKeys = map[string]bool{
	"XMP:Subject":             true,
	"XMP:HierarchicalSubject": true,
	"IPTC:Keywords":           true,
}

// keywordsJSON encodes a keyword tag's value as a JSON array of strings.
// Numbers (exiftool -n reports a keyword such as "2025" as a number) are
// formatted the way valString formats them.
func keywordsJSON(v any) string {
	var items []any
	if arr, ok := v.([]any); ok {
		items = arr
	} else {
		items = []any{v}
	}
	words := make([]string, 0, len(items))
	for _, it := range items {
		var s string
		switch t := it.(type) {
		case nil:
			continue
		case string:
			s = t
		case float64:
			s = strconv.FormatFloat(t, 'f', -1, 64)
		default:
			s = fmt.Sprint(t)
		}
		if s = strings.TrimSpace(s); s != "" {
			words = append(words, s)
		}
	}
	// No HTML escaping: json.Marshal would store "B&W" as "B\u0026W",
	// which FTS then indexes as the tokens "b" and "u0026w".
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(words); err != nil {
		return "[]"
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

// ParseKeywords reads a stored keyword value back into its keywords. A
// JSON array (the stored form since migration 00057) splits exactly. Any other
// value is a single keyword, except the legacy fmt.Sprint form of an
// array ("[a b multi word]"), whose boundaries are lost: it yields nil,
// and the next full scan's re-probe rewrites it in the JSON form.
func ParseKeywords(value string) []string {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	if strings.HasPrefix(value, "[") {
		var words []string
		if err := json.Unmarshal([]byte(value), &words); err == nil {
			return words
		}
		if strings.HasSuffix(value, "]") {
			return nil
		}
	}
	return []string{value}
}

// FFProbeResult holds the video/audio stream shape spec directive 9.4
// extracts. ffprobe's JSON schema is stable and well-documented (unlike
// exiftool's dynamic per-file tag set), so this is parsed onto typed Go
// structs rather than a generic map; RawJSON keeps the full output for
// node_metadata overflow (source='ffprobe') without needing to model every
// field ffprobe can report.
