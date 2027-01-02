// Package probe wraps exiftool and ffprobe subprocess execution for EXIF/XMP
// and video-stream metadata extraction (spec directive 9.4). Every
// subprocess call goes through storage.Guard's OpenRead first at the caller
// (internal/pipeline) -- this package only shells out with a fixed argv
// allowlist and never asks either tool to modify the file it's reading.
//
// Neither tool is installed on every machine that runs `go test ./...` (CI
// installs them through .github/ci-probe-tools.sh, but a developer machine may
// not have them). Prober resolves both binaries once at construction; Exif and
// FFProbe return ErrToolUnavailable when the corresponding binary is missing,
// and callers are expected to fall back to fast_hash-only indexing per spec
// directive 9.4 -- this package never fails loudly just because a machine
// lacks the tools.
//
// Exif additionally merges in a standalone XMP sidecar's tags when one sits
// next to path (issue #227, gap 1: editors like Luminar write
// non-destructive edits to a sidecar rather than embedding them in the RAW
// itself). The sidecar path is derived deterministically from path alone
// (same directory, "<name>.<ext>.xmp" or "<stem>.xmp" -- see SidecarPath) and read
// through the exact same fixed, never-writes argv as the RAW, so the
// allowlist property holds for both invocations. Registering ".xmp" as its
// own internal/projectfile extension so it stops surfacing as an orphan
// media_nodes row is handled via internal/projectfile.XMPParser and
// ProjectSidecarResolver (#249).
//
// ffmpeg (as opposed to ffprobe) was historically deliberately excluded --
// see the Dockerfile's ffprobe stage comment, prior to #224. ExtractVideoPoster
// revisits that: internal/thumbs needs a real decoded frame, not just stream
// metadata, to give video assets a non-UNSUPPORTED thumbnail, and ffprobe has
// no frame-decoding capability of its own. This is strictly additive --
// FFProbe's stream-metadata extraction is untouched -- and mirrors the same
// resolve-once/ErrToolUnavailable/fixed-argv shape as exiftool and ffprobe
// above, never invoking ffmpeg in any mode that could modify the source file.
package probe

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// Version identifies what this package extracts from files. Bump it
// whenever a change alters what a file yields (a new tag read, a new
// derivation such as cameraMakeModel, or a parsing fix) so existing files
// are re-read by the next differential sweep.
//
// 16 re-reads files so XMP:Settings in an XMP sidecar reaches the edit-state
// marker. 15 re-reads files so XMP:DerivedFromDocumentID reaches existing nodes.
// 14 re-reads files so a HEIC/HEIF still without an EXIF orientation records
// the one its container states (internal:container_orientation). 13 re-reads files so a HEIC/HEIF still that states its rotation only in the
// container gets an upright perceptual hash. 12 re-reads files so HEIC/HEIF
// stills, now decoded through ffmpeg, get the perceptual hash they were
// missing. 11 re-reads files so XMP:Flag (the embedded pick field) reaches
// existing nodes. 10 re-reads files so XMP:CreatorTool reaches existing nodes.
// 9 re-reads files so the GPS altitude (GPSAltitude, and the DJI relative and
// absolute altitudes) reaches existing nodes. 8 re-reads files so the offset a capture time states (CapturedAtOffsetMin,
// internal:capture_file_offset_min) reaches existing nodes. 7 re-reads files so a sweep deletes picture rows an earlier probe stored
// for standalone audio: ffprobe's cover and video-production rows, and
// exiftool's width and height. 6 is the DJI exposure bump and does not.
const Version = "16"

// ErrToolUnavailable is returned by Exif or FFProbe when the underlying
// binary was not found on PATH at Prober construction time.
var ErrToolUnavailable = errors.New("probe: required external tool is not installed")

// ErrNoGuard is returned when a direct media or sidecar read is attempted on a
// Prober that has no storage.Guard configured via WithGuard.
var ErrNoGuard = errors.New("probe: storage guard not configured")

// Prober resolves exiftool, ffprobe, and ffmpeg's paths once and reuses
// them.
type Prober struct {
	exiftoolPath string
	exiftoolPool *exiftoolPool
	ffprobePath  string
	ffmpegPath   string
	guard        *storage.Guard
	// maxExiftoolOutput overrides exiftoolOutputLimit in tests.
	maxExiftoolOutput int
	// maxFrameOutput overrides MaxToolOutputBytes for ffmpeg frames in tests.
	maxFrameOutput int
	// djiPacketFn overrides extractDJMDFirstPacket in tests.
	djiPacketFn func(ctx context.Context, path string, streamIndex int) ([]byte, error)
	// onCommand observes each ffmpeg and ffprobe command in tests.
	onCommand func(*exec.Cmd)
}

// New resolves exiftool, ffprobe, and ffmpeg via exec.LookPath. A missing
// tool is not an error here -- it only becomes one if a caller actually
// tries to use it, so a machine with only some of the three tools installed
// can still use the others. Reads use one-shot processes.
func New() *Prober {
	p := &Prober{}
	if path, err := exec.LookPath("exiftool"); err == nil {
		p.exiftoolPath = path
	}
	if path, err := exec.LookPath("ffprobe"); err == nil {
		p.ffprobePath = path
	}
	if path, err := exec.LookPath("ffmpeg"); err == nil {
		p.ffmpegPath = path
	}
	return p
}

// NewWithExiftoolPool reuses up to size ExifTool processes for reads.
// The caller must Close the prober after draining its users.
func NewWithExiftoolPool(size int) *Prober {
	p := New()
	if size > 0 && p.HasExiftool() {
		p.exiftoolPool = newExiftoolPool(p.exiftoolPath, size)
	}
	return p
}

// Close shuts down and reaps this prober's persistent ExifTool processes.
func (p *Prober) Close() {
	if p.exiftoolPool != nil {
		p.exiftoolPool.close()
	}
}

// WithGuard attaches a storage.Guard so direct in-process media and sidecar
// reads (perceptual hashing and sidecar ownership checks) route through
// Guard.OpenRead instead of bare os.Open.
func (p *Prober) WithGuard(guard *storage.Guard) *Prober {
	p.guard = guard
	return p
}

func (p *Prober) openRead(path string) (*os.File, error) {
	if p == nil || p.guard == nil {
		return nil, ErrNoGuard
	}
	return p.guard.OpenRead(path)
}

// HasExiftool reports whether exiftool was found at construction time.
func (p *Prober) HasExiftool() bool { return p.exiftoolPath != "" }

// HasFFProbe reports whether ffprobe was found at construction time.
func (p *Prober) HasFFProbe() bool { return p.ffprobePath != "" }

// Fingerprint returns the probe version together with exiftool and ffprobe
// availability. Stored per node so a differential sweep re-probes unchanged
// files once after a probe change or tool installation without looping when a
// tool remains missing.
func (p *Prober) Fingerprint() string {
	exiftool := p != nil && p.HasExiftool()
	ffprobe := p != nil && p.HasFFProbe()
	return fmt.Sprintf("%s;exiftool=%t;ffprobe=%t", Version, exiftool, ffprobe)
}

// HasFFmpeg reports whether ffmpeg was found at construction time.
func (p *Prober) HasFFmpeg() bool { return p.ffmpegPath != "" }

// exiftoolArgs builds exiftool's argv from a fixed allowlist: JSON output
// (-j), grouped tag names (-G) so e.g. "EXIF:Make" and "XMP:Identifier"
// don't collide, numeric values (-n) so GPS coordinates and similar come
// back as JSON numbers, and "--" before path so a filename that happens to
// start with "-" can never be parsed as a flag. This is a pure function
// specifically so TestExiftoolArgsNeverWrite can assert -- across arbitrary
// path inputs -- that no constructed argv ever contains a write flag
// (-overwrite_original) or a tag-assignment (-TAG=value), independent of
// whatever exec.CommandContext does with the result.
func exiftoolArgs(path string) []string {
	return []string{"-j", "-n", "-G", "--", path}
}

var exiftoolWriteAllowlist = map[string]bool{
	"EXIF:DateTimeOriginal":   true,
	"EXIF:OffsetTimeOriginal": true,
	"Composite:GPSLatitude":   true, // signed decimal degrees -> exiftool derives value + hemisphere ref
	"Composite:GPSLongitude":  true,
	"EXIF:Make":               true,
	"EXIF:Model":              true,
	"EXIF:LensModel":          true,
	"EXIF:SerialNumber":       true,
	"XMP-dc:Identifier":       true,
	// DerivedFrom is a structure, so its document id is what exiftool can
	// set. Inheritance and inbox filing write it.
	"XMP-xmpMM:DerivedFromDocumentID": true,
	// Written into an edit filed from the inbox.
	"XMP-xmpMM:OriginalDocumentID": true,
	// The resolved place of the asset (#673): the IPTC extension's
	// LocationShownCity and the legacy Photoshop City name the same city,
	// and are written under both names because editors read one or the
	// other.
	"XMP-iptcExt:LocationShownCity": true,
	"XMP-photoshop:City":            true,
	"XMP-photoshop:State":           true,
	"XMP-photoshop:Country":         true,
	"XMP-iptcCore:CountryCode":      true,
	// The numeric orientation of a JPEG made from a RAW's embedded preview
	// (internal/publish). "#" writes the number, not exiftool's name for it.
	"EXIF:Orientation#": true,
}

// ErrTagNotAllowed is returned by exiftoolWriteArgs when a caller asks to
// write a tag outside exiftoolWriteAllowlist. Surfaced as a hard error (not a
// silent drop) because a tag outside the allowlist is a programming error.
var ErrTagNotAllowed = errors.New("probe: tag not on exiftool write allowlist")

// exiftoolWriteArgs builds exiftool's argv for an in-place metadata write:
// -overwrite_original -api LargeFileSupport=1 -TAG=value ... -- path. Deliberately SEPARATE from
// exiftoolArgs (the read path), so the read path's prove-never-writes
// property is never contaminated. Tags are sorted for a deterministic argv,
// and every tag is validated against exiftoolWriteAllowlist before it is emitted.
func exiftoolWriteArgs(tags map[string]string, path string) ([]string, error) {
	keys := make([]string, 0, len(tags))
	for k := range tags {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	// LargeFileSupport lets exiftool rewrite a QuickTime/MP4 file with an atom
	// over 4 GiB; without it the write fails ("End of processing at large
	// atom"). It is a write-side flag kept apart from the read arguments.
	args := []string{"-overwrite_original", "-api", "LargeFileSupport=1"}
	for _, k := range keys {
		if !exiftoolWriteAllowlist[k] {
			return nil, fmt.Errorf("%w: %s", ErrTagNotAllowed, k)
		}
		args = append(args, "-"+k+"="+tags[k])
	}
	args = append(args, "--", path)
	return args, nil
}

// ffprobeArgs mirrors exiftoolArgs' path-injection protection even though
// ffprobe has no write mode of its own to guard against.
func ffprobeArgs(path string) []string {
	return []string{"-v", "quiet", "-print_format", "json", "-show_format", "-show_streams", "--", path}
}

func previewImageArgs(path string) []string {
	return []string{"-b", "-PreviewImage", "--", path}
}

func jpgFromRawArgs(path string) []string {
	return []string{"-b", "-JpgFromRaw", "--", path}
}

func thumbnailImageArgs(path string) []string {
	return []string{"-b", "-ThumbnailImage", "--", path}
}

// videoPosterSeekOffsets are the -ss timestamps ExtractVideoPoster tries in
// order. "1" (one second in) is preferred -- it skips a common all-black or
// fade-in opening frame -- but a clip shorter than one second has nothing
// there, so "0" (the very first frame) is the guaranteed-to-exist fallback.
var videoPosterSeekOffsets = []string{"1", "0"}

// videoPosterArgs builds ffmpeg's argv for extracting a single representative
// frame as an MJPEG stream on stdout: -ss (input-side, fast) seek before -i,
// -frames:v 1 to stop after exactly one frame, "-f image2pipe -vcodec mjpeg"
// to encode that frame as JPEG and write it to the pipe:1 (stdout) sink
// rather than a file on disk. -y suppresses ffmpeg's interactive
// overwrite-prompt (irrelevant here since there's no output file to
// overwrite, but keeps the invocation non-interactive regardless of ffmpeg
// version defaults). -nostdin additionally guarantees ffmpeg never tries to
// read from stdin and blocks. path is always ffmpeg's -i argument's own
// value -- consumed positionally as that flag's required argument by
// ffmpeg's own parser, never re-parsed as a flag itself, so a path starting
// with "-" can't be misread the way it could in a flag-value-ambiguous
// context.
func videoPosterArgs(path, seekSeconds string, vfPrefix ...string) []string {
	args := []string{
		"-y", "-nostdin", "-v", "error",
		"-ss", seekSeconds,
		"-i", path,
	}
	if len(vfPrefix) > 0 {
		args = append(args, "-vf", strings.Join(vfPrefix, ","))
	}
	return append(args,
		"-frames:v", "1",
		"-q:v", "3",
		"-f", "image2pipe",
		"-vcodec", "mjpeg",
		"pipe:1",
	)
}

// exiftoolReadArgs adds the API options shared by every read. In stay-open
// mode ExifTool needs these options in each request.
func exiftoolReadArgs(args []string) []string {
	return append([]string{"-api", "LargeFileSupport=1"}, args...)
}

// audioExtractArgs builds ffmpeg's argv for decoding the first audio
// stream of path to a mono 16 kHz 16-bit WAV at out. Whisper-era engines
// expect exactly that shape, and a WAV avoids depending on a container
// codec the engine may not decode. -vn drops any video stream, so a long
// clip costs no image decode. out is written by ffmpeg only; path is read
// only (the caller already opened it through storage.Guard).
func audioExtractArgs(path, out string) []string {
	return []string{
		"-y", "-nostdin", "-v", "error",
		"-i", path,
		"-vn", "-ac", "1", "-ar", "16000",
		"-c:a", "pcm_s16le", "-f", "wav",
		out,
	}
}
