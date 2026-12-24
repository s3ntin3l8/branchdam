// Package mediatype classifies media by filename and parent folder.
package mediatype

import (
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/projectfile"
)

// "ts" is an MPEG transport stream and "lrf" is DJI's low-resolution video proxy.
// The SQL view companion_edges (migration 00086, recreated by 00088 and 00089) repeats videoExts and
// cameraRawVideoExts to decide which .aac parents are videos.
var videoExts = map[string]bool{
	"mp4": true, "mov": true, "m4v": true, "mkv": true, "avi": true,
	"webm": true, "wmv": true, "mts": true, "m2ts": true, "ts": true,
	"3gp": true, "flv": true, "mpg": true, "mpeg": true, "lrf": true,
}

var cameraRawVideoExts = map[string]bool{
	"braw": true, "r3d": true, "crm": true, "ari": true, "mxf": true,
}

// audioExts are standalone audio files: camera voice notes, recorder
// output and extracted soundtrack files. The transcription worker
// (internal/transcribe) reads them; they carry no picture, so the image
// and frame pipelines leave them alone.
var audioExts = map[string]bool{
	"mp3": true, "wav": true, "flac": true, "m4a": true, "aac": true,
	"ogg": true, "oga": true, "opus": true, "wma": true, "aif": true,
	"aiff": true, "alac": true,
}

var imageExts = map[string]bool{
	"jpg": true, "jpeg": true, "png": true, "gif": true, "webp": true,
	"tif": true, "tiff": true, "bmp": true, "heic": true, "heif": true,
}

// rawExts: migration 00102's version_edges views hardcode this list (RAW+JPEG
// pair cover). Keep the two in sync.
var rawExts = map[string]bool{
	"arw": true, "cr2": true, "cr3": true, "nef": true, "dng": true,
	"raf": true, "rw2": true, "orf": true, "pef": true, "srw": true,
}

var sidecarExts = map[string]bool{
	"xmp": true, "srt": true,
}

func normalize(ext string) string {
	return strings.ToLower(strings.TrimPrefix(ext, "."))
}

// IsVideo reports whether ext is a recognized video extension, including camera originals.
func IsVideo(ext string) bool {
	return videoExts[normalize(ext)] || IsCameraRawVideo(ext)
}

// IsImage reports whether ext is a recognized still image extension, including camera RAW.
func IsImage(ext string) bool {
	ext = normalize(ext)
	return imageExts[ext] || rawExts[ext]
}

// IsHEIC reports whether ext names a HEIF still (HEVC-coded).
func IsHEIC(ext string) bool {
	norm := normalize(ext)
	return norm == "heic" || norm == "heif"
}

// IsAudio reports whether ext is a recognized standalone audio extension.
func IsAudio(ext string) bool {
	return audioExts[normalize(ext)]
}

// Kinds returns the possible results of Classify.
func Kinds() []string {
	return []string{"photo", "video", "audio", "timelapse", "panorama", "other"}
}

// Classify returns the media kind using a parent directory path (relative to
// the storage location root, or a bare folder name) and filename.
func Classify(parentDir, fileName string) string {
	if isFrameStill(fileName) {
		if kind, ok := FrameSet(path.Base(parentDir), fileName); ok {
			return kind
		}
		if IsRenderedFrameSetFolder(parentDir, fileName) {
			return FrameFileKind(fileName)
		}
	}
	ext := path.Ext(fileName)
	if len(ext) == len(fileName) {
		return "other"
	}
	switch {
	case IsVideo(ext):
		return "video"
	case IsImage(ext):
		return "photo"
	case IsAudio(ext):
		return "audio"
	default:
		return "other"
	}
}

// PhotoExtensions returns the extensions recognized by IsImage.
func PhotoExtensions() []string {
	return sortedExtensions(imageExts, rawExts)
}

// VideoExtensions returns the extensions recognized by IsVideo.
func VideoExtensions() []string {
	return sortedExtensions(videoExts, cameraRawVideoExts)
}

// AudioExtensions returns the extensions recognized by IsAudio.
func AudioExtensions() []string {
	return sortedExtensions(audioExts)
}

// TranscribableExtensions returns every extension the transcription worker
// considers: video (including camera-original video) and standalone audio,
// lowercased and without a leading dot. The candidate query takes this list
// as a JSON array, so this registry is the single source of truth for what
// can carry speech.
func TranscribableExtensions() []string {
	return sortedExtensions(videoExts, cameraRawVideoExts, audioExts)
}

func visualMediaExtensions() []string {
	return sortedExtensions(videoExts, cameraRawVideoExts, imageExts, rawExts)
}

func sortedExtensions(groups ...map[string]bool) []string {
	var exts []string
	for _, group := range groups {
		for ext := range group {
			exts = append(exts, ext)
		}
	}
	sort.Strings(exts)
	return exts
}

// OcrExtensions returns every extension the OCR worker considers: video
// (including camera-original video) and still images (including camera RAW,
// whose embedded preview the thumbnail decoder reads), lowercased and
// without a leading dot. Standalone audio and sidecars are excluded: they
// carry no picture. The candidate query takes this list as a JSON array, so
// this registry is the single source of truth for what can carry on-screen
// text.
func OcrExtensions() []string {
	return visualMediaExtensions()
}

// LocatableExtensions returns every extension eligible for location
// suggestions: photos (including camera RAW) and videos (including
// camera-original video), lowercased and without a leading dot. Sidecars,
// standalone audio and project files are excluded. The candidate queries take
// this list as a JSON array so this registry stays the single source of truth.
func LocatableExtensions() []string {
	return visualMediaExtensions()
}

// IsRaw reports whether ext is a still camera RAW extension.
func IsRaw(ext string) bool {
	return rawExts[normalize(ext)]
}

// IsCameraRawVideo reports whether ext is a camera-original video extension.
func IsCameraRawVideo(ext string) bool {
	return cameraRawVideoExts[normalize(ext)]
}

// IsSidecar reports whether ext identifies an XMP or SubRip sidecar format.
func IsSidecar(ext string) bool {
	return sidecarExts[normalize(ext)]
}

// KindOrder is the canonical display order of media kinds returned by Kind.
var KindOrder = []string{"photo", "raw", "video", "proxy", "audio", "sidecar", "project", "other"}

// Kind classifies a file extension (case-insensitively, with or without a
// leading dot) into one of KindOrder: photo, raw, video, proxy, audio, sidecar,
// project, or other.
func Kind(ext string) string {
	norm := normalize(ext)
	switch {
	case norm == "lrf":
		return "proxy"
	case IsRaw(norm):
		return "raw"
	case IsImage(norm):
		return "photo"
	case IsVideo(norm):
		return "video"
	case IsAudio(norm):
		return "audio"
	case IsSidecar(norm):
		return "sidecar"
	case isProjectExt(norm):
		return "project"
	default:
		return "other"
	}
}

func isProjectExt(norm string) bool {
	if norm == "" {
		return false
	}
	_, ok := projectfile.GetParser("." + norm)
	return ok
}

// cameraDBPattern matches camera-generated SQLite gallery index databases such
// as DJI's PP-101.db or AC203.db, case-insensitively.
var cameraDBPattern = regexp.MustCompile(`(?i)^[a-z]{2,4}-?\d{2,4}\.db$`)

// IsHousekeepingFile reports whether name is a camera preview, camera index
// database, or OS folder housekeeping file that must never be uploaded or
// indexed as a media asset. Keep in sync with
// web/src/components/ManualUploadZone.tsx (isHousekeepingFile).
func IsHousekeepingFile(name string) bool {
	base := path.Base(strings.ReplaceAll(name, `\`, `/`))
	if base == "." || base == "/" {
		return false
	}
	lower := strings.ToLower(base)
	switch path.Ext(lower) {
	case ".thm", ".scr":
		return true
	}
	if lower == "thumbs.db" || lower == "desktop.ini" {
		return true
	}
	return cameraDBPattern.MatchString(base)
}
