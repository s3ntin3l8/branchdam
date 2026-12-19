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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"

	"github.com/s3ntin3l8/branchdam/internal/hashing"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/metadata"
)

// Version identifies what this package extracts from files. Bump it
// whenever a change alters what a file yields (a new tag read, a new
// derivation such as cameraMakeModel, or a parsing fix) so existing files
// are re-read by the next differential sweep.
//
// 10 re-reads files so XMP:CreatorTool reaches existing nodes. 9 re-reads files so the GPS altitude (GPSAltitude, and the DJI relative and
// absolute altitudes) reaches existing nodes. 8 re-reads files so the offset a capture time states (CapturedAtOffsetMin,
// internal:capture_file_offset_min) reaches existing nodes. 7 re-reads files so a sweep deletes picture rows an earlier probe stored
// for standalone audio: ffprobe's cover and video-production rows, and
// exiftool's width and height. 6 is the DJI exposure bump and does not.
const Version = "10"

// ErrToolUnavailable is returned by Exif or FFProbe when the underlying
// binary was not found on PATH at Prober construction time.
var ErrToolUnavailable = errors.New("probe: required external tool is not installed")

// Prober resolves exiftool, ffprobe, and ffmpeg's paths once and reuses
// them.
type Prober struct {
	exiftoolPath string
	exiftoolPool *exiftoolPool
	ffprobePath  string
	ffmpegPath   string
	// djiPacketFn overrides extractDJMDFirstPacket in tests.
	djiPacketFn func(ctx context.Context, path string, streamIndex int) ([]byte, error)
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

// sidecarExt is the fixed extension of a standalone XMP sidecar file (issue
// #227, gap 1). Editors that write non-destructive edits to a sidecar
// rather than embedding them in the RAW (Luminar among them) always use
// this extension.
const sidecarExt = ".xmp"

// Two naming forms are in use for a standalone XMP sidecar next to a media
// file, and both must be found (issue #733):
//
//   - "<stem>.xmp"        "IMG_1.xmp"     next to "IMG_1.CR2" (Lightroom,
//     Luminar): the sidecar carries the media file's stem, so it is shared
//     by every media file in the directory with that stem.
//   - "<name>.<ext>.xmp"  "IMG_1.CR2.xmp" next to "IMG_1.CR2" (darktable
//     and others): the sidecar carries the media file's FULL name, so it
//     can only ever describe that one file.
//
// The second form is PREFERRED when both exist: it names exactly one media
// file, while the stem form cannot say which of several same-stem files an
// edit belongs to. Picking the unambiguous name first keeps a merge from
// applying one file's sidecar to a different file that merely shares its
// stem.

// stemSidecarPath returns the "<stem>.xmp" sidecar path for the media file
// at path: same directory, same stem (everything before path's own last
// extension, case preserved), ".xmp" extension. Deliberately NOT built from
// internal/naming.Stem -- that normalizes case and strips duplicate/role
// suffixes for graph-identity comparisons, which would silently break this
// on-disk lookup on a case-sensitive filesystem (a RAW named "DSC01234.ARW"
// would look for "dsc01234.xmp" instead of the sidecar an editor actually
// wrote, "DSC01234.xmp"). The result is derived only from path itself --
// never operator-supplied or accepted from external input -- which is what
// keeps this consistent with exiftoolArgs' fixed-argv allowlist property:
// the sidecar path fed to exiftoolArgs can never be attacker-controlled
// independent of the RAW's own already-trusted path.
func stemSidecarPath(path string) string {
	return strings.TrimSuffix(path, filepath.Ext(path)) + sidecarExt
}

// nameSidecarPath returns the "<name>.<ext>.xmp" sidecar path for the media
// file at path: the media file's full name plus ".xmp" ("IMG_1.CR2.xmp" for
// "IMG_1.CR2"). Derived only from path itself, like stemSidecarPath.
func nameSidecarPath(path string) string {
	return path + sidecarExt
}

// sidecarCandidates returns the sidecar paths that may apply to the media
// file at path, most preferred first: the unambiguous "<name>.<ext>.xmp"
// form, then the ambiguous "<stem>.xmp" form. A media file without an
// extension yields the same path for both forms, so the duplicate is
// collapsed.
func sidecarCandidates(path string) []string {
	name := nameSidecarPath(path)
	stem := stemSidecarPath(path)
	if name == stem {
		return []string{name}
	}
	return []string{name, stem}
}

// SidecarPath returns the XMP sidecar that applies to the media file at
// path: the first of the two naming forms (see sidecarCandidates) that
// exists on disk as a regular file, or "" when the media file has no
// sidecar next to it.
//
// The unambiguous "<name>.<ext>.xmp" form wins over the ambiguous
// "<stem>.xmp" form (see sidecarCandidates).
//
// Exported for internal/pipeline, which resolves the same relationship in
// reverse -- which media file does a given sidecar belong to? -- to refresh
// that media file's metadata when only the sidecar changed.
func SidecarPath(path string) string {
	for _, candidate := range sidecarCandidates(path) {
		if candidate == path {
			continue // a file is never its own sidecar
		}
		// os.Lstat, deliberately not os.Stat -- a symlink is rejected
		// outright rather than followed, so a sidecar path that is really a
		// symlink escape can't get read. (storage.Guard.CheckWrite's own
		// canonicalize step is the opposite mechanism -- it uses
		// filepath.EvalSymlinks to resolve a symlink to its real target
		// before checking that target, not to reject the symlink itself;
		// not the right comparison here.) Mode().IsRegular() rather than a
		// bare !IsDir() additionally rejects a FIFO planted at the sidecar
		// path, which would otherwise block exiftool's read until
		// probeTimeout fires on every scan of the RAW next to it.
		info, err := os.Lstat(candidate)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		return candidate
	}
	return ""
}

// NameSidecarPath is the "<name>.<ext>.xmp" path the sidecar write-back
// creates next to the media file at path: the unambiguous form (see
// SidecarPath), never shared with a sibling that has the same stem.
func NameSidecarPath(path string) string { return nameSidecarPath(path) }

// maxOwnedSidecarBytes bounds how much of a sidecar is read to look for the
// branchDAM write marker. A larger file is not one branchDAM wrote.
const maxOwnedSidecarBytes = 4 << 20

// OwnedSidecar reports whether the sidecar at path is a document the sidecar
// write-back wrote and nobody has changed since (metadata.ParseOwnership), and
// what it says it owns. Reads only.
func OwnedSidecar(path string) (metadata.Ownership, bool) { return ownedSidecar(path) }

func ownedSidecar(path string) (metadata.Ownership, bool) {
	// A deliberate os.Open, not storage.Guard.OpenRead: probe cannot import
	// storage (import cycle), and this is a bounded read-only look at a
	// sidecar, like the exiftool read of the same file.
	f, err := os.Open(path)
	if err != nil {
		return metadata.Ownership{}, false
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxOwnedSidecarBytes+1))
	if err != nil || len(data) > maxOwnedSidecarBytes {
		return metadata.Ownership{}, false
	}
	return metadata.ParseOwnership(data)
}

// ownedFieldKeys are the exiftool keys a sidecar's owned field is read back
// under (the same keys internal/fields projects its embedded rows from).
var ownedFieldKeys = map[string]string{
	"rating": "XMP:Rating", "label": "XMP:Label", "title": "XMP:Title",
	"caption": "XMP:Description", "creator": "XMP:Creator", "copyright": "XMP:Rights",
}

// ownedRowKey flags a sidecar row that went through dropOwnedValues. It never
// reaches a result: mergeSidecarRow consumes it.
const ownedRowKey = "\x00branchdam:owned"

// ownedKeywordKeys are the keyword lists dropOwnedValues filters.
var ownedKeywordKeys = []string{"XMP:Subject", "XMP:HierarchicalSubject"}

// branchdamSidecarKeys are the provenance attributes of branchDAM's own
// namespace, which exiftool reports under generic XMP names.
var branchdamSidecarKeys = []string{
	"XMP:NodeId", "XMP:NodeUuid", "XMP:Marker", "XMP:WrittenAt",
	"XMP:OwnedFields", "XMP:OwnedTags", "XMP:ContentHash",
}

// dropOwnedValues removes from a verified branchDAM sidecar's row the values
// branchDAM itself put there -- the fields and keywords it owns -- so reading
// its own write back does not project them as embedded metadata (the
// feedback loop of issue #745). Anything else the document carries, such as a
// keyword or rating another tool merged in, stays and is ingested as usual.
//
// The shortened keyword lists must not replace the media file's own lists when
// merged, so the row is flagged (ownedRowKey) and mergeSidecarRow unions the
// two instead of overwriting.
func dropOwnedValues(row map[string]any, own metadata.Ownership) {
	row[ownedRowKey] = true
	for _, field := range own.Fields {
		if key := ownedFieldKeys[field]; key != "" {
			delete(row, key)
		}
	}
	for _, key := range ownedKeywordKeys {
		value, ok := row[key]
		if !ok {
			continue
		}
		var kept []any
		for _, word := range ParseKeywords(keywordsJSON(value)) {
			if !slices.Contains(own.Tags, word) {
				kept = append(kept, word)
			}
		}
		if len(kept) == 0 {
			delete(row, key)
		} else {
			row[key] = kept
		}
	}
	for _, key := range branchdamSidecarKeys {
		delete(row, key)
	}
}

// IsSidecarPath reports whether path names a standalone XMP sidecar file --
// the kind whose tags are merged over a media file's own (see SidecarPath).
// It is deliberately narrower than mediatype.IsSidecar, which also covers
// ".srt": a SubRip subtitle is a sidecar of a video, but no tool merges its
// text over the video's metadata.
func IsSidecarPath(path string) bool {
	return strings.EqualFold(filepath.Ext(path), sidecarExt)
}

// sidecarBookkeepingPrefixes are exiftool's own per-file plumbing groups --
// file size/mtime/permissions and exiftool's own version banner -- which
// describe the sidecar file itself, never something a sidecar merge should
// overwrite on the RAW's own result row.
var sidecarBookkeepingPrefixes = []string{"File:", "ExifTool:"}

// mergeSidecarRow overlays sidecar's tags onto row, mutating row in place.
// This mirrors exiftool's own -tagsFromFile precedence when no explicit tag
// list is given: "the same as specifying -all" -- every tag from the
// source (here, the sidecar) is copied into the destination's same-named
// tag, overwriting whatever was already there. row plays the role of the
// -tagsFromFile destination (the RAW's own read), sidecar plays the role of
// the source; sidecar values win for every tag present in both, and
// RAW-only tags (e.g. camera-embedded EXIF the sidecar never touches) are
// left untouched. Conflicts are recorded before the overlay. Flat keyword
// aliases in the embedded file are cleared when the sidecar replaces that
// list. Per-file bookkeeping groups (File:*, ExifTool:*) and the
// "SourceFile" key are never merged -- those describe the sidecar file
// itself, not metadata about the asset.
func mergeSidecarRow(row, sidecar map[string]any) map[string]MetadataConflict {
	if len(sidecar) == 0 {
		return nil
	}
	if _, owned := sidecar[ownedRowKey]; owned {
		// The sidecar's keyword lists lost the words branchDAM owns, so they
		// are partial: add them to the file's own keywords instead of letting
		// them replace (or conflict with) the list.
		for _, key := range ownedKeywordKeys {
			if _, ok := row[key]; ok {
				if _, ok := sidecar[key]; ok {
					sidecar[key] = unionKeywords(row[key], sidecar[key])
				}
			}
		}
	}
	conflicts := recordSidecarConflicts(row, sidecar)

	for k, v := range sidecar {
		if k == "SourceFile" || k == ownedRowKey {
			continue
		}
		bookkeeping := false
		for _, prefix := range sidecarBookkeepingPrefixes {
			if strings.HasPrefix(k, prefix) {
				bookkeeping = true
				break
			}
		}
		if bookkeeping {
			continue
		}
		row[k] = v
	}
	return conflicts
}

// unionKeywords returns the words of base followed by those of extra not
// already present, as an exiftool-style list.
func unionKeywords(base, extra any) any {
	var out []any
	seen := map[string]bool{}
	for _, v := range []any{base, extra} {
		if v == nil {
			continue
		}
		for _, word := range ParseKeywords(keywordsJSON(v)) {
			if !seen[word] {
				seen[word] = true
				out = append(out, word)
			}
		}
	}
	return out
}

// exiftoolWriteAllowlist is the closed set of tags the write path may emit.
// It bounds what exiftool can do when invoked for metadata inheritance --
// see TestExiftoolWriteArgsAllowlist. It is deliberately separate from the
// read path's persistence allowlist (exifRawAllowlist in internal/pipeline).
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
	"XMP-xmpMM:DerivedFrom":   true,
	// The resolved place of the asset (#673): the IPTC extension's
	// LocationShownCity and the legacy Photoshop City name the same city,
	// and are written under both names because editors read one or the
	// other.
	"XMP-iptcExt:LocationShownCity": true,
	"XMP-photoshop:City":            true,
	"XMP-photoshop:State":           true,
	"XMP-photoshop:Country":         true,
	"XMP-iptcCore:CountryCode":      true,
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

// WriteTags writes tags into the file at path in place, via exiftool. The
// caller is responsible for storage.Guard.CheckWrite BEFORE calling this --
// this method only shells out and never resolves storage tiers. Returns
// ErrToolUnavailable when exiftool is absent.
func (p *Prober) WriteTags(ctx context.Context, path string, tags map[string]string) error {
	if !p.HasExiftool() {
		return fmt.Errorf("%w: exiftool", ErrToolUnavailable)
	}
	args, err := exiftoolWriteArgs(tags, path)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, p.exiftoolPath, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("probe: exiftool write %s: %w (stderr: %s)", path, err, stderr.String())
	}
	return nil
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
	DerivedFromID      string // XMP:DerivedFrom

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

	Orientation int // EXIF:Orientation (1-8, 0 if absent/invalid)

	// Width and Height are the stored pixel size, before any orientation is
	// applied (see DisplaySize). Both are 0 when unknown.
	Width, Height int

	Raw map[string]string
}

// exiftoolReadArgs adds the API options shared by every read. In stay-open
// mode ExifTool needs these options in each request.
func exiftoolReadArgs(args []string) []string {
	return append([]string{"-api", "LargeFileSupport=1"}, args...)
}

// readExiftool runs a read command built by the pure argv constructors.
func (p *Prober) readExiftool(ctx context.Context, args []string) (exiftoolResponse, error) {
	args = exiftoolReadArgs(args)
	path := args[len(args)-1]
	// ExifTool treats -executeN as a filename after "--", so that
	// separator only works in one-shot argv. Absolute Unix paths start
	// with '/' and cannot be parsed as options, comments, or stdin.
	// Use argv for anything the argument-file parser could reinterpret.
	if p.exiftoolPool != nil && strings.HasPrefix(path, "/") && !strings.ContainsAny(path, "\r\n\x00") {
		return p.exiftoolPool.run(ctx, args[:len(args)-2], path)
	}

	cmd := exec.CommandContext(ctx, p.exiftoolPath, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return exiftoolResponse{}, ctxErr
	}
	response := exiftoolResponse{stdout: stdout.Bytes(), stderr: stderr.String()}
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

	sidecar, err := p.readSidecarRow(ctx, path)
	if err != nil {
		return nil, err
	}
	return exifResultWithSidecar(row, sidecar), nil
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
		DerivedFromID:      valString(row, "XMP:DerivedFrom"),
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
// without dumping full metadata or reading an XMP sidecar. Returns 0 when the
// tag is missing or out of range.
func (p *Prober) ExifOrientation(ctx context.Context, path string) (int, error) {
	if !p.HasExiftool() {
		return 0, fmt.Errorf("%w: exiftool", ErrToolUnavailable)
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
		return 0, nil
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
func (p *Prober) readSidecarRow(ctx context.Context, path string) (map[string]any, error) {
	if IsSidecarPath(path) {
		return nil, nil
	}

	sidecar := SidecarPath(path)
	if sidecar == "" {
		return nil, nil
	}

	response, err := p.readExiftool(ctx, exiftoolArgs(sidecar))
	if err != nil {
		return nil, fmt.Errorf("probe: exiftool sidecar %s: %w", sidecar, err)
	}
	if response.status != 0 {
		return nil, nil
	}

	var rows []map[string]any
	if err := json.Unmarshal(response.stdout, &rows); err != nil || len(rows) == 0 {
		return nil, nil
	}
	if own, ok := ownedSidecar(sidecar); ok {
		dropOwnedValues(rows[0], own)
	}
	return rows[0], nil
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
type FFProbeResult struct {
	FormatName      string
	DurationSeconds *float64
	// VideoDurationSeconds is the first video stream's own duration, nil when
	// ffprobe reports none ("N/A"). It can be shorter than DurationSeconds
	// when the audio or an edit list runs past the picture.
	VideoDurationSeconds *float64
	SizeBytes            *int64
	VideoCodec           string
	Width, Height        int
	AudioCodec           string
	RawJSON              string

	// Video production fields (#741), all from the first video stream unless
	// noted. Empty / nil / zero means ffprobe did not report the field.

	// FrameRate and AvgFrameRate are ffprobe's r_frame_rate and
	// avg_frame_rate rationals ("30000/1001"); only a valid rational (both
	// sides positive) is kept. FPS is their decimal value, avg_frame_rate
	// preferred (r_frame_rate is the stream's base rate, which a
	// variable-frame-rate phone clip reports as 90000/1 or similar).
	FrameRate    string
	AvgFrameRate string
	FPS          *float64
	// StartTimecode is tags.timecode from the video stream, then any other
	// stream (a QuickTime tmcd data track), then the container.
	StartTimecode string
	// Rotation is the clockwise display rotation in degrees, 0-359: the
	// legacy "rotate" stream tag, or the negated Display Matrix side-data
	// rotation (which is counter-clockwise). Nil when neither is present.
	Rotation       *int
	ColorTransfer  string
	ColorPrimaries string
	ColorSpace     string
	PixFmt         string
	// BitDepth is bits_per_raw_sample, or else derived from PixFmt. 0 when
	// neither tells.
	BitDepth int
	// AudioChannels and AudioSampleRate come from the first audio stream.
	AudioChannels   int
	AudioSampleRate int
	// ColorProfile is the camera-recorded colour profile decoded from a DJI
	// djmd metadata stream ("normal", "hlg", "dlog_m"), or "" when absent or
	// unrecognised.
	ColorProfile string
	// DJIExposure is the clip-level exposure summary decoded from a DJI djmd
	// metadata stream via exiftool -ee3, or nil when absent.
	DJIExposure *DJIExposureSummary
	// DJIExposureErr records a non-fatal failure from reading the optional
	// -ee3 exposure track (e.g. exiftool timeout on a long clip or malformed
	// JSON) so callers can debug-log it without discarding the rest of the
	// FFProbeResult.
	DJIExposureErr error

	hasDJMDStream   bool
	djmdStreamIndex int
}

// node_metadata keys (source 'ffprobe') for the video production fields
// (#741). docs/schema.md "Video production fields" lists them; the web UI
// mirrors them in web/src/lib/videoMetadata.ts.
const (
	FFProbeKeyFPS             = "ffprobe:fps"
	FFProbeKeyFrameRate       = "ffprobe:frame_rate"
	FFProbeKeyAvgFrameRate    = "ffprobe:avg_frame_rate"
	FFProbeKeyStartTimecode   = "ffprobe:start_timecode"
	FFProbeKeyRotation        = "ffprobe:rotation"
	FFProbeKeyColorTransfer   = "ffprobe:color_transfer"
	FFProbeKeyColorPrimaries  = "ffprobe:color_primaries"
	FFProbeKeyColorSpace      = "ffprobe:color_space"
	FFProbeKeyPixFmt          = "ffprobe:pix_fmt"
	FFProbeKeyBitDepth        = "ffprobe:bit_depth"
	FFProbeKeyHDR             = "ffprobe:hdr"
	FFProbeKeyAudioChannels   = "ffprobe:audio_channels"
	FFProbeKeyAudioSampleRate = "ffprobe:audio_sample_rate"
)

// HDR classifications of a video's transfer characteristics (#741), stored
// as node_metadata ffprobe:hdr.
const (
	HDRPQ   = "pq"
	HDRHLG  = "hlg"
	HDRNone = "none"
)

// HDR classifies the video's transfer characteristics: SMPTE ST 2084 is PQ
// (HDR10, Dolby Vision), ARIB STD-B67 is HLG, anything else -- including an
// unreported transfer -- is "none". Empty when the file has no video stream.
func (r *FFProbeResult) HDR() string {
	if r == nil || r.VideoCodec == "" {
		return ""
	}
	switch r.ColorTransfer {
	case "smpte2084":
		return HDRPQ
	case "arib-std-b67":
		return HDRHLG
	default:
		return HDRNone
	}
}

type ffprobeStream struct {
	Index            int         `json:"index"`
	CodecName        string      `json:"codec_name"`
	CodecType        string      `json:"codec_type"`
	CodecTagString   string      `json:"codec_tag_string"`
	Width            int         `json:"width"`
	Height           int         `json:"height"`
	RFrameRate       string      `json:"r_frame_rate"`
	AvgFrameRate     string      `json:"avg_frame_rate"`
	PixFmt           string      `json:"pix_fmt"`
	BitsPerRawSample string      `json:"bits_per_raw_sample"`
	ColorTransfer    string      `json:"color_transfer"`
	ColorPrimaries   string      `json:"color_primaries"`
	ColorSpace       string      `json:"color_space"`
	Duration         string      `json:"duration"`
	Channels         int         `json:"channels"`
	SampleRate       string      `json:"sample_rate"`
	Tags             ffprobeTags `json:"tags"`
	Disposition      struct {
		AttachedPic int `json:"attached_pic"`
	} `json:"disposition"`
	SideDataList []ffprobeSideData `json:"side_data_list"`
}

type ffprobeSideData struct {
	SideDataType string   `json:"side_data_type"`
	Rotation     *float64 `json:"rotation"`
}

type ffprobeOutput struct {
	Streams []ffprobeStream `json:"streams"`
	Format  struct {
		FormatName string      `json:"format_name"`
		Duration   string      `json:"duration"`
		Size       string      `json:"size"`
		Tags       ffprobeTags `json:"tags"`
	} `json:"format"`
}

// ffprobeTags is a stream's or the container's tags. ffprobe prints every
// tag value as a string, but it is decoded loosely so one odd value can
// never fail the whole parse (and lose every other ffprobe field).
type ffprobeTags map[string]any

func (t ffprobeTags) get(key string) string {
	if s, ok := t[key].(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

// FFProbe runs ffprobe against path and parses its JSON output. Same ctx
// contract as Exif.
func (p *Prober) FFProbe(ctx context.Context, path string) (*FFProbeResult, error) {
	if !p.HasFFProbe() {
		return nil, fmt.Errorf("%w: ffprobe", ErrToolUnavailable)
	}

	cmd := exec.CommandContext(ctx, p.ffprobePath, ffprobeArgs(path)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("probe: ffprobe %s: %w (stderr: %s)", path, err, stderr.String())
	}

	result, err := parseFFProbeJSON(stdout.Bytes())
	if err != nil {
		return nil, fmt.Errorf("probe: parse ffprobe output for %s: %w", path, err)
	}
	if result.hasDJMDStream {
		pkt, err := p.readDJMDFirstPacket(ctx, path, result.djmdStreamIndex)
		if err != nil {
			return nil, err
		}
		if len(pkt) > 0 {
			result.ColorProfile = DJIColorProfile(pkt)
		}
		exposure, err := p.readDJIExposure(ctx, path)
		if err != nil {
			if errors.Is(ctx.Err(), context.Canceled) {
				return nil, err
			}
			result.DJIExposureErr = err
		} else {
			result.DJIExposure = exposure
		}
	}
	return result, nil
}

// parseFFProbeJSON turns ffprobe's -print_format json -show_format
// -show_streams output into an FFProbeResult.
func parseFFProbeJSON(raw []byte) (*FFProbeResult, error) {
	var parsed ffprobeOutput
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}

	result := &FFProbeResult{
		FormatName: parsed.Format.FormatName,
		RawJSON:    string(raw),
	}
	if parsed.Format.Duration != "" {
		if d, err := strconv.ParseFloat(parsed.Format.Duration, 64); err == nil {
			result.DurationSeconds = &d
		}
	}
	if parsed.Format.Size != "" {
		if sz, err := strconv.ParseInt(parsed.Format.Size, 10, 64); err == nil {
			result.SizeBytes = &sz
		}
	}
	videoSeen, audioSeen := false, false
	for _, s := range parsed.Streams {
		if !result.hasDJMDStream && s.CodecTagString == "djmd" {
			result.hasDJMDStream = true
			result.djmdStreamIndex = s.Index
		}
		switch s.CodecType {
		case "video":
			// An attached picture (cover art) is a "video" stream too, with
			// a placeholder 90000/1 rate: never the clip's picture.
			if !videoSeen && s.Disposition.AttachedPic == 0 {
				videoSeen = true
				applyVideoStream(result, s)
			}
		case "audio":
			if !audioSeen {
				audioSeen = true
				result.AudioCodec = s.CodecName
				if s.Channels > 0 {
					result.AudioChannels = s.Channels
				}
				if sr, err := strconv.Atoi(s.SampleRate); err == nil && sr > 0 {
					result.AudioSampleRate = sr
				}
			}
		}
	}
	// A timecode on the video stream wins (set by applyVideoStream); then
	// any other stream's (QuickTime's tmcd data track carries it), then the
	// container's.
	if result.StartTimecode == "" {
		for _, s := range parsed.Streams {
			if tc := s.Tags.get("timecode"); tc != "" {
				result.StartTimecode = tc
				break
			}
		}
	}
	if result.StartTimecode == "" {
		result.StartTimecode = parsed.Format.Tags.get("timecode")
	}

	return result, nil
}

// applyVideoStream copies the first video stream's fields onto result.
func applyVideoStream(result *FFProbeResult, s ffprobeStream) {
	result.VideoCodec = s.CodecName
	result.Width = s.Width
	result.Height = s.Height
	if d, err := strconv.ParseFloat(s.Duration, 64); err == nil && d > 0 {
		result.VideoDurationSeconds = &d
	}

	if validRational(s.RFrameRate) {
		result.FrameRate = s.RFrameRate
	}
	if validRational(s.AvgFrameRate) {
		result.AvgFrameRate = s.AvgFrameRate
	}
	for _, r := range []string{result.AvgFrameRate, result.FrameRate} {
		if f, ok := rationalValue(r); ok && f <= maxPlausibleFPS {
			result.FPS = &f
			break
		}
	}

	result.StartTimecode = s.Tags.get("timecode")
	result.Rotation = streamRotation(s)

	result.ColorTransfer = knownColorValue(s.ColorTransfer)
	result.ColorPrimaries = knownColorValue(s.ColorPrimaries)
	result.ColorSpace = knownColorValue(s.ColorSpace)
	result.PixFmt = s.PixFmt
	if n, err := strconv.Atoi(s.BitsPerRawSample); err == nil && n > 0 {
		result.BitDepth = n
	} else {
		result.BitDepth = pixFmtBitDepth(s.PixFmt)
	}
}

// maxPlausibleFPS bounds the decimal frame rate: a timebase-like rate such
// as a variable-frame-rate stream's r_frame_rate of 90000/1 is not a frame
// rate (high-speed cameras top out around 1000 fps).
const maxPlausibleFPS = 1000

// knownColorValue drops the placeholders ffprobe prints for an unset colour
// property, so they are not stored as if they were a value.
func knownColorValue(v string) string {
	switch v {
	case "", "unknown", "unspecified", "reserved":
		return ""
	}
	return v
}

// validRational reports whether r is "num/den" with both sides positive
// integers. ffprobe reports "0/0" for an unknown rate.
func validRational(r string) bool {
	_, ok := rationalValue(r)
	return ok
}

func rationalValue(r string) (float64, bool) {
	num, den, ok := strings.Cut(r, "/")
	if !ok {
		return 0, false
	}
	n, err1 := strconv.ParseInt(num, 10, 64)
	d, err2 := strconv.ParseInt(den, 10, 64)
	if err1 != nil || err2 != nil || n <= 0 || d <= 0 {
		return 0, false
	}
	return float64(n) / float64(d), true
}

// streamRotation reads the clockwise rotation in degrees (0-359): the
// legacy "rotate" tag (clockwise) first, then a Display Matrix side-data
// rotation, which ffprobe reports counter-clockwise (an iPhone portrait clip
// is -90 there and rotate=90 in the tag).
func streamRotation(s ffprobeStream) *int {
	if v := s.Tags.get("rotate"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			deg := normalizeDegrees(f)
			return &deg
		}
	}
	for _, sd := range s.SideDataList {
		if sd.SideDataType == "Display Matrix" && sd.Rotation != nil {
			deg := normalizeDegrees(-*sd.Rotation)
			return &deg
		}
	}
	return nil
}

func normalizeDegrees(f float64) int {
	deg := int(math.Round(f)) % 360
	if deg < 0 {
		deg += 360
	}
	return deg
}

// pixFmtBitDepth derives the per-component bit depth from an ffmpeg pixel
// format name when bits_per_raw_sample is absent (HEVC/ProRes often omit
// it): "yuv420p10le" and "p010le" are 10-bit, a plain planar YUV or NV12
// format is 8-bit. Anything else (packed RGB formats name a whole-pixel
// size) returns 0, unknown.
func pixFmtBitDepth(pixFmt string) int {
	if m := pixFmtDepthRE.FindStringSubmatch(pixFmt); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil && n >= 9 && n <= 16 {
			return n
		}
		return 0
	}
	switch {
	case strings.HasPrefix(pixFmt, "yuv") && strings.HasSuffix(pixFmt, "p"),
		strings.HasPrefix(pixFmt, "yuvj"),
		pixFmt == "nv12", pixFmt == "nv21", pixFmt == "nv16", pixFmt == "gray":
		return 8
	}
	return 0
}

var pixFmtDepthRE = regexp.MustCompile(`p0?(\d{1,2})(?:le|be)$`)

// ExtractPreviewJPEG extracts a decodable embedded preview image from path
// via exiftool, trying -PreviewImage, then -JpgFromRaw, then -ThumbnailImage
// in order and returning the bytes of the first one that both produces
// output and decodes successfully via Go's standard image library (a tag
// can be present but corrupt or empty for a given camera/format, so a
// decode failure falls through to the next tag rather than returning bad
// bytes). Returns nil, nil -- not an error -- when exiftool is unavailable
// or none of the three tags yield a decodable image; that is the normal
// case for a file with no embedded preview, not a failure.
func (p *Prober) ExtractPreviewJPEG(ctx context.Context, path string) ([]byte, error) {
	if !p.HasExiftool() {
		return nil, nil
	}
	for _, argsFn := range []func(string) []string{previewImageArgs, jpgFromRawArgs, thumbnailImageArgs} {
		response, err := p.readExiftool(ctx, argsFn(path))
		if err != nil {
			return nil, fmt.Errorf("probe: exiftool preview %s: %w", path, err)
		}
		if response.status != 0 || len(response.stdout) == 0 {
			continue
		}
		if _, _, err := image.Decode(bytes.NewReader(response.stdout)); err != nil {
			continue
		}
		return response.stdout, nil
	}
	return nil, nil
}

// ExtractVideoFrame extracts the frame at seekSeconds from the video at path
// as a JPEG (internal/faces samples several per clip). It uses the same
// argv shape as the poster frame: input-side seek, one frame, MJPEG on
// stdout, never touching the source. Returns nil, nil when ffmpeg is
// missing or produced nothing at that time (past the end, an undecodable
// codec); a ctx cancellation is returned as an error.
func (p *Prober) ExtractVideoFrame(ctx context.Context, path string, seekSeconds float64) ([]byte, error) {
	return p.ExtractVideoFrameWithTransform(ctx, path, seekSeconds, nil)
}

// ExtractVideoFrameWithTransform is ExtractVideoFrame with the display
// transform (see DisplayTransform) applied as a leading filter, so log and
// HDR footage comes out the way the poster path renders it. A nil or empty
// vfPrefix behaves exactly like ExtractVideoFrame. The ffmpeg process is
// killed when ctx ends.
func (p *Prober) ExtractVideoFrameWithTransform(ctx context.Context, path string, seekSeconds float64, vfPrefix []string) ([]byte, error) {
	if !p.HasFFmpeg() {
		return nil, nil
	}
	if seekSeconds < 0 {
		seekSeconds = 0
	}
	cmd := exec.CommandContext(ctx, p.ffmpegPath, videoPosterArgs(path, strconv.FormatFloat(seekSeconds, 'f', 3, 64), vfPrefix...)...)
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

// DefaultAudioTempDir is where ExtractAudio writes its scratch WAV files:
// the /data volume the process already owns (thumbnail cache, database), so
// a transcription never leaves a file on a storage-location mount.
const DefaultAudioTempDir = "/data/tmp"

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

// ExtractAudio decodes path's audio to a mono 16 kHz WAV under dir and
// returns the temporary file's path. dir defaults to DefaultAudioTempDir.
// The caller must remove the returned file when done (success or failure);
// a failed extraction removes its own partial file before returning.
//
// The file at path must already have been opened through storage.Guard by
// the caller (this package never learns about storage locations); ffmpeg
// itself only reads it. ctx bounds the subprocess, so a cancelled scan or
// shutdown kills ffmpeg instead of waiting for a long clip.
func (p *Prober) ExtractAudio(ctx context.Context, path, dir string) (string, error) {
	if !p.HasFFmpeg() {
		return "", fmt.Errorf("%w: ffmpeg", ErrToolUnavailable)
	}
	if dir == "" {
		dir = DefaultAudioTempDir
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("probe: audio temp dir %s: %w", dir, err)
	}
	f, err := os.CreateTemp(dir, "transcribe-*.wav")
	if err != nil {
		return "", fmt.Errorf("probe: audio temp file: %w", err)
	}
	out := f.Name()
	if err := f.Close(); err != nil {
		_ = os.Remove(out)
		return "", fmt.Errorf("probe: audio temp file: %w", err)
	}
	cmd := exec.CommandContext(ctx, p.ffmpegPath, audioExtractArgs(path, out)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		_ = os.Remove(out)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", fmt.Errorf("probe: ffmpeg %s: %w", path, ctxErr)
		}
		return "", fmt.Errorf("probe: ffmpeg extract audio %s: %w (stderr: %s)", path, err, stderr.String())
	}
	info, err := os.Stat(out)
	if err != nil {
		_ = os.Remove(out)
		return "", fmt.Errorf("probe: extracted audio %s: %w", out, err)
	}
	if info.Size() == 0 {
		_ = os.Remove(out)
		return "", fmt.Errorf("probe: ffmpeg wrote no audio for %s", path)
	}
	return out, nil
}

// ExtractVideoPoster extracts a single representative frame from a video at
// path via ffmpeg, encoded as a JPEG, trying videoPosterSeekOffsets in order
// (one second in, then the very first frame) and returning the bytes of the
// first attempt that both produces output and decodes successfully via Go's
// standard image library -- the same "try a few things, verify decodability,
// fall through" shape as ExtractPreviewJPEG above, and for the same reason: a
// seek target past a very short clip's end (or a corrupt/truncated file)
// yields nothing usable from that attempt without making the file itself an
// error.
//
// Returns nil, nil -- not an error -- when ffmpeg is unavailable or every
// seek attempt genuinely produced nothing usable; that is the normal case
// for a non-video/unreadable file, not a failure. This is a single-frame
// poster image only (#224's stated scope) -- no animated preview or contact
// sheet.
//
// A ctx cancellation or deadline is deliberately NOT folded into that
// nil-nil "nothing usable" case, unlike a plain ffmpeg failure (bad codec,
// truncated file, etc.) -- ctx.Err() is checked after every failed attempt
// and, if set, returned as a real error immediately rather than falling
// through to try the next seek offset (which would fail instantly anyway,
// against an already-dead context) or exhausting the loop silently. This
// matters to internal/thumbs.Cache.Generate's caller: a nil-nil result maps
// to the terminal, never-retried UNSUPPORTED thumb_state, while a real error
// maps to FAILED, which IS retried up to the worker's max-attempts bound --
// a shutdown or slow-storage timeout mid-video (the slowest file type this
// package handles, and thus the most likely to be mid-flight when either
// happens) must land on the latter, not silently and permanently give up on
// that node.
func (p *Prober) ExtractVideoPoster(ctx context.Context, path string) ([]byte, error) {
	return p.ExtractVideoPosterWithTransform(ctx, path, nil)
}

// ExtractVideoPosterWithTransform extracts a single representative frame from
// the video at path, prepending vfPrefix to ffmpeg's -vf chain when non-empty.
func (p *Prober) ExtractVideoPosterWithTransform(ctx context.Context, path string, vfPrefix []string) ([]byte, error) {
	poster, _, err := p.extractVideoPosterWithSeek(ctx, path, vfPrefix)
	return poster, err
}

func (p *Prober) extractVideoPosterWithSeek(ctx context.Context, path string, vfPrefix []string) ([]byte, string, error) {
	if !p.HasFFmpeg() {
		return nil, "", nil
	}
	for _, seek := range videoPosterSeekOffsets {
		cmd := exec.CommandContext(ctx, p.ffmpegPath, videoPosterArgs(path, seek, vfPrefix...)...)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		runErr := cmd.Run()
		if runErr != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, "", fmt.Errorf("probe: ffmpeg %s: %w (stderr: %s)", path, ctxErr, stderr.String())
			}
			continue
		}
		if stdout.Len() == 0 {
			continue
		}
		if _, _, err := image.Decode(bytes.NewReader(stdout.Bytes())); err != nil {
			continue
		}
		return stdout.Bytes(), seek, nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, "", fmt.Errorf("probe: ffmpeg %s: %w", path, ctxErr)
	}
	return nil, "", nil
}

// ExtractVideoPHash computes a perceptual hash for the video at path by
// decoding one representative frame via ffmpeg and running hashing.PerceptualHash.
//
// When durationSeconds is positive, it samples at 10% of the duration (skipping
// black lead-in frames). If that seek yields nothing usable (or
// durationSeconds is nil / <= 0), it falls back to ExtractVideoPoster's seek
// offsets ("1", then "0").
//
// Returns (phash, source, nil) on success where source is "video_frame@<ms>".
// Returns (nil, "", nil) when ffmpeg is unavailable or no frame could be
// decoded. A context cancellation/deadline is returned as an error.
func (p *Prober) ExtractVideoPHash(ctx context.Context, path string, durationSeconds *float64) (*int64, string, error) {
	if !p.HasFFmpeg() {
		return nil, "", nil
	}

	if durationSeconds != nil && *durationSeconds > 0 {
		seekSec := *durationSeconds * 0.10
		frame, err := p.ExtractVideoFrame(ctx, path, seekSec)
		if err != nil {
			return nil, "", err
		}
		if ph, ok := hashDecodedJPEG(frame); ok {
			ms := int64(math.Round(seekSec * 1000))
			return ph, fmt.Sprintf("video_frame@%d", ms), nil
		}
	}

	poster, seek, err := p.extractVideoPosterWithSeek(ctx, path, nil)
	if err != nil {
		return nil, "", err
	}
	if ph, ok := hashDecodedJPEG(poster); ok {
		var ms int64
		if s, parseErr := strconv.ParseFloat(seek, 64); parseErr == nil {
			ms = int64(math.Round(s * 1000))
		}
		return ph, fmt.Sprintf("video_frame@%d", ms), nil
	}
	return nil, "", nil
}

func hashDecodedJPEG(data []byte) (*int64, bool) {
	if len(data) == 0 {
		return nil, false
	}
	img, _, err := DecodeBounded(bytes.NewReader(data))
	if err != nil {
		return nil, false
	}
	// Near-uniform frames (all-black lead-ins, fades, solid title slates)
	// produce zero AC DCT coefficients and therefore the exact same constant
	// perceptual hash regardless of content, causing unrelated clips to match
	// at Hamming distance 0. Reject them so callers fall through to poster
	// offsets or leave phash unset.
	if isNearUniform(img) {
		return nil, false
	}
	hash, err := hashing.PerceptualHash(img)
	if err != nil {
		return nil, false
	}
	return &hash, true
}

// minFrameLuminanceVariance is the minimum sampled luminance variance (on a
// 0-255 scale) required for a video frame to be considered non-uniform.
// Solid/fade frames have variance ~0 (or < 1.0 with JPEG ringing), whereas
// real scenes have variance orders of magnitude higher.
const minFrameLuminanceVariance = 4.0

func isNearUniform(img image.Image) bool {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return true
	}
	stepX := max(1, w/64)
	stepY := max(1, h/64)
	var sum, sumSq float64
	var count int
	for y := b.Min.Y; y < b.Max.Y; y += stepY {
		for x := b.Min.X; x < b.Max.X; x += stepX {
			r, g, bl, _ := img.At(x, y).RGBA()
			// RGBA() returns 16-bit premultiplied values [0, 65535]; shift to [0, 255].
			lum := 0.299*float64(r>>8) + 0.587*float64(g>>8) + 0.114*float64(bl>>8)
			sum += lum
			sumSq += lum * lum
			count++
		}
	}
	if count == 0 {
		return true
	}
	mean := sum / float64(count)
	variance := sumSq/float64(count) - mean*mean
	return variance < minFrameLuminanceVariance
}

// ExtractPHash attempts to compute a perceptual hash (pHash) for path.
// It first attempts direct image decoding using Go's standard image library.
// If direct decoding fails (e.g. for camera RAW files like .ARW, .CR2, .NEF, .DNG),
// it falls back to ExtractPreviewJPEG and computes pHash over the decoded
// preview image. Returns nil, nil if the file is not an image or if pHash
// extraction is unsupported.
//
// Note: prior to the ExtractPreviewJPEG extraction (lifted out for reuse by
// internal/thumbs), a failed hash computation after a successful decode
// would try the next exiftool tag; it no longer does, since retrying a
// different tag to work around a hashing-library failure on an already
// -- successfully decoded image is not something a shared preview extractor
// should encode. hashing.PerceptualHash failing on a validly decoded image
// is not observed in practice.
func (p *Prober) ExtractPHash(ctx context.Context, path string) (*int64, error) {
	return p.ExtractPHashWithOrientation(ctx, path, 0)
}

// ExtractPHashWithOrientation is ExtractPHash using a caller-supplied EXIF
// orientation (1-8) so callers that already ran Exif do not spawn a second
// exiftool process. Pass 0 when orientation is unknown.
func (p *Prober) ExtractPHashWithOrientation(ctx context.Context, path string, orientation int) (*int64, error) {
	if ph, err := p.decodeFileAndHash(path, orientation); err == nil {
		return ph, nil
	}

	preview, err := p.ExtractPreviewJPEG(ctx, path)
	if err != nil || len(preview) == 0 {
		return nil, nil
	}
	img, _, err := image.Decode(bytes.NewReader(preview))
	if err != nil {
		return nil, nil
	}
	if orientation == 0 && p.HasExiftool() {
		if ori, err := p.ExifOrientation(ctx, path); err == nil && ori != 0 {
			orientation = ori
		}
	}
	img = orientForPHash(img, orientation)
	hash, err := hashing.PerceptualHash(img)
	if err != nil {
		return nil, nil
	}
	return &hash, nil
}

func (p *Prober) decodeFileAndHash(path string, orientation int) (*int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	if orientation == 0 {
		orientation = ReadExifOrientation(f)
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
	}

	img, _, err := DecodeBoundedForPath(f, path)
	if err != nil {
		return nil, err
	}
	img = orientForPHash(img, orientation)
	hash, err := hashing.PerceptualHash(img)
	if err != nil {
		return nil, err
	}
	return &hash, nil
}

// MaxDecodePixels caps the decoded size of an image the server will
// rasterize (~150 megapixels; a 100MP medium-format RAW-derived JPEG fits).
// A tiny file can declare enormous dimensions, and image.Decode would
// allocate width*height*4 bytes for it.
const MaxDecodePixels = 150_000_000

// ErrImageTooLarge is returned by DecodeBounded when the declared dimensions
// exceed MaxDecodePixels.
var ErrImageTooLarge = errors.New("probe: image dimensions exceed decode limit")

// errRawTIFF is returned internally by decodeBounded when a camera RAW filename
// has a TIFF header, so callers fall back to ExtractPreviewJPEG instead of
// decoding an uncompressed CFA mosaic.
var errRawTIFF = errors.New("probe: skipping native TIFF decode for camera RAW file")

// DecodeBounded is image.Decode that first reads only the header
// (image.DecodeConfig) and refuses images over MaxDecodePixels, so a
// decompression bomb never reaches the allocating decode.
func DecodeBounded(r io.ReadSeeker) (image.Image, string, error) {
	return decodeBounded(r, true)
}

// DecodeBoundedForPath is DecodeBounded that also refuses native TIFF decoding
// for camera RAW extensions (mediatype.IsRaw), preventing uncompressed DNG/RAW
// IFD0 mosaics from bypassing embedded-preview extraction.
func DecodeBoundedForPath(r io.ReadSeeker, path string) (image.Image, string, error) {
	return decodeBounded(r, !mediatype.IsRaw(filepath.Ext(path)))
}

func decodeBounded(r io.ReadSeeker, allowRawTIFF bool) (image.Image, string, error) {
	cfg, format, err := image.DecodeConfig(r)
	if err != nil {
		return nil, "", err
	}
	if !allowRawTIFF && format == "tiff" {
		return nil, "", errRawTIFF
	}
	if int64(cfg.Width)*int64(cfg.Height) > MaxDecodePixels {
		return nil, "", ErrImageTooLarge
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return nil, "", err
	}
	return image.Decode(r)
}
