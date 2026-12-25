// Package pipeline turns indexer.Records and computed hashes into
// media_nodes/media_edges rows. It owns the ONLY write access to those
// tables outside migrations: internal/graph (edge resolution) and
// internal/httpapi both go through Commit, never sqlcgen directly.
package pipeline

import (
	"strings"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/cameramodel"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

// Result is one file's fully-computed index data, ready to commit. It is
// produced by a worker job (indexer.Walk/Watch -> workers.Pool -> hashing +
// probe), entirely OUTSIDE any database transaction -- Commit only reads and
// writes rows given an already-resolved Result, so the single writer
// connection is never held during file I/O or subprocess execution.
type Result struct {
	// rewriteMark is inPlaceRewrites' mark from before the file was read; 0
	// for a Result the hash stage did not produce.
	rewriteMark uint64

	Path     string
	FileName string
	FileExt  string
	Size     int64
	ModTime  time.Time

	FastHash string // always populated -- xxHash64, 16 hex chars
	FullHash string // empty means "not computed for this pass" (see docs/schema.md fix #8's policy)
	// FullHashDisabled is true when workers.fullHashPolicy is "never", so an
	// empty FullHash means no pass will ever compare the file's bytes.
	FullHashDisabled bool
	PHash            *int64
	PHashSource      string // non-empty for video pHash (e.g. "video_frame@1000"), stored as internal:phash_source

	// Promoted EXIF fields -- exactly the set the schema has columns for
	// (docs/schema.md's media_nodes). CameraMake is deliberately absent:
	// only camera_model is a promoted column (it's what the Tier-2
	// "same camera" resolver signal uses); Make lives in node_metadata
	// overflow once that's wired up, not here. Empty/nil when probe.Exif
	// wasn't run or found nothing -- Commit never requires these to be
	// present.
	OriginalDocumentID string
	DocumentID         string
	DerivedFromID      string
	CapturedAt         *time.Time
	CapturedAtSource   string
	// CaptureFileOffsetMin is the UTC offset in minutes the file itself states
	// for its capture time (probe.ExifResult.CapturedAtOffsetMin), stored as
	// internal:capture_file_offset_min.
	CaptureFileOffsetMin *int
	// CaptureTZ and CaptureTZSource record the zone a zone-less capture time
	// was read in and the step that chose it (CaptureTZ* constants); empty
	// unless CapturedAtSource is exif_local. See ResolveCaptureZone.
	CaptureTZ       string
	CaptureTZSource string
	CameraModel     string
	// CameraModelRaw is the model the file itself reported, set only when it
	// differs from CameraModel (the canonical name, internal/cameramodel).
	// Stored as node_metadata internal:camera_model_raw.
	CameraModelRaw string

	// New in #33. Typed fields mirror probe.ExifResult; persisted as
	// node_metadata rows with source='exiftool' (keyed by the same grouped tag
	// names exiftool reports), alongside a bounded allowlist of Raw tags.
	// CameraModel is not repeated here -- it's the promoted camera_model column.
	Make         string
	LensModel    string
	SerialNumber string
	GPSLatitude  *float64
	GPSLongitude *float64
	// GPSAltitude is metres above sea level (signed); RelativeAltitude and
	// AbsoluteAltitude are a DJI photo's heights above take-off and above sea
	// level. Persisted as Composite:GPSAltitude, DJI:RelativeAltitude and
	// DJI:AbsoluteAltitude.
	GPSAltitude, RelativeAltitude, AbsoluteAltitude *float64

	// ImageWidth and ImageHeight are exiftool's stored pixel size, 0 when
	// unknown; persisted as node_metadata (source='exiftool', width/height).
	ImageWidth, ImageHeight int

	// ContainerOrientation is probe.ExifResult.ContainerOrientation, stored as
	// internal:container_orientation; 0 when there is none.
	ContainerOrientation int
	// EditSettingsAt is probe.ExifResult.EditSettingsAt, stored as
	// internal:lc_settings_at.
	EditSettingsAt *int64
	// ContainerOrientationUnknown keeps a stored row when this pass could not
	// read the container.
	ContainerOrientationUnknown bool

	// ExifRaw is the bounded, explicit allowlist subset of probe.ExifResult.Raw
	// the scan decided to persist. Empty means "nothing persisted". The full
	// Raw map is deliberately never dumped -- see exifRawAllowlist.
	ExifRaw map[string]string

	MetadataConflicts map[string]probe.MetadataConflict

	// ExifProbed is true when exiftool ran on the file and reported
	// successfully, even if nothing it reported is allowlisted. It is what
	// lets a pass tell "the file no longer carries a keyword" from "no
	// exiftool output this pass" (refreshEmbeddedTags).
	ExifProbed bool

	// FFProbe holds the parsed stream probe for this file; nil when the file
	// is neither video nor audio, ffprobe is absent, or probing failed.
	// Persisted as node_metadata rows with source='ffprobe'. An audio file
	// keeps duration and audio-stream rows only: a cover image is not stored
	// as dimensions or video production fields. RawJSON is deliberately not
	// persisted (#34).
	FFProbe *probe.FFProbeResult

	// ProbeFingerprint records Prober.Fingerprint() when the probe stage ran.
	// Empty means probing did not run and must never overwrite a stored
	// probe_fingerprint on commit.
	ProbeFingerprint string

	// Optional upload-originated fields persisted when inserting a new node.
	SourcePathHash string
	CreatorAgentID string
	// BrowserUpload marks a file a person uploaded in the web app, so the
	// node it creates records origin "browser" rather than "scan". A set
	// CreatorAgentID (a paired device) takes precedence.
	BrowserUpload        bool
	IngestOverNonLive    bool
	UploadCameraModel    string
	UploadCapturedAtUnix *int64
}

// Stats summarizes what a Commit call actually did, for scan_jobs progress
// reporting and test assertions.
type Stats struct {
	Inserted                 int // brand new nodes
	Touched                  int // same content at the same path, no new row
	VersionCollisions        int // docs/schema.md fix #3: old archived, new inserted
	Moved                    int // Pillar 5: MISSING node's path rebased
	Duplicates               int // byte-identical copy of an already-indexed live node at another path: not indexed
	EdgesCreated             int // graph.Engine.ResolveAndCommit's newly-created (not merely refreshed) edges
	MetadataWritten          int // #105: node_metadata rows actually upserted on touched/rebased nodes (0 when unchanged)
	PromotedColumnsRefreshed int // #197: nodes whose promoted columns or phash were refreshed on a touched/rebased pass (0 when nothing differed)
}

// exifRawAllowlist is the closed set of exiftool tag names persisted into
// node_metadata. Everything else exiftool reports is discarded -- an explicit
// allowlist, not the full map, so tag sets we never query are never written.
var exifRawAllowlist = map[string]bool{
	"EXIF:ExposureTime":            true,
	"EXIF:FNumber":                 true,
	"EXIF:ISO":                     true,
	"EXIF:FocalLength":             true,
	"EXIF:FocalLengthIn35mmFormat": true,
	"EXIF:WhiteBalance":            true,
	"EXIF:ColorSpace":              true,
	"EXIF:Orientation":             true,
	"EXIF:Software":                true,
	"XMP:CreatorTool":              true, // the editor-export resolver (internal/graph) reads it
	"EXIF:Artist":                  true,
	"EXIF:Copyright":               true,
	"EXIF:ImageDescription":        true,
	"EXIF:DateTimeOriginal":        true, // persisted so #54 can inherit the parent's raw capture time + offset
	"EXIF:OffsetTimeOriginal":      true,
	"XMP:Flag":                     true, // LightCraft lc:flag, the embedded pick field
	"XMP:Rating":                   true,
	"XMP:Label":                    true,
	// Lightroom/Bridge captions and rights (XMP-dc, XMP-photoshop; exiftool
	// -G reports them under the family-0 group "XMP"). Projected into
	// asset_fields as the embedded title, caption, creator and copyright.
	"XMP:Title":       true,
	"XMP:Description": true,
	"XMP:Creator":     true,
	"XMP:Rights":      true,
	"XMP:Credit":      true,
	"XMP:Subject":     true,
	// The other keyword lists (probe.KeywordKeys): IPTC-IIM keywords and
	// Lightroom's hierarchical keywords ("Places|Portugal|Lisbon"). All
	// three feed the search index and are stored as a JSON array.
	"XMP:HierarchicalSubject": true,
	"IPTC:Keywords":           true,
	// The IPTC/XMP location the file itself carries (#673). Persisted so
	// the inheritance plan can tell a file that already names its place
	// from one that has room for the resolved place names. The IPTC-IIM
	// names are the same fields in another group: a file that carries only
	// "IPTC:City" names its place just as much as one that carries
	// "XMP:City". The "LocationShown" names are the members of the IPTC
	// extension's location STRUCTURE, which an editor writes as a unit
	// (Lightroom, Capture One): a file carrying the struct names its
	// region and country too, and those must not be written over.
	"XMP:City":                         true,
	"XMP:LocationShownCity":            true,
	"XMP:LocationShownProvinceState":   true,
	"XMP:LocationShownCountryName":     true,
	"XMP:LocationShownCountryCode":     true,
	"XMP:State":                        true,
	"XMP:Country":                      true,
	"XMP:CountryCode":                  true,
	"IPTC:City":                        true,
	"IPTC:Province-State":              true,
	"IPTC:Country-PrimaryLocationName": true,
	"IPTC:Country-PrimaryLocationCode": true,
	// Video production fields (#741). ffprobe's own rows (ffprobe:fps,
	// ffprobe:start_timecode, ...) carry the stream facts; these are what
	// the camera or an editor recorded beside them:
	//   - QuickTime:StartTimecode is the user-data start timecode
	//     (QuickTime:TimeCode / QuickTime:TimecodeTrack are only the tmcd
	//     track's reference, not a timecode, so both are deliberately absent).
	//   - The XML:* tags come from a Sony XAVC NRT sidecar/embedded XML:
	//     the capture fps (which differs from the playback fps in slow
	//     motion), the format fps, and the LTC change table.
	//   - QuickTime:AndroidCaptureFPS is a Pixel/Android clip's capture fps.
	//   - The XMP:* names are Adobe's xmpDM dynamic-media fields (exiftool
	//     -G reports XMP-xmpDM:TapeName as XMP:TapeName). xmpDM has no
	//     "Reel" property: the reel is xmpDM:tapeName (Premiere's Tape Name),
	//     and AltTapeName is the alternate reel/clip name. XMP:Scene may also
	//     be an IPTC Core scene code; both are stored under the one key.
	"QuickTime:StartTimecode":               true,
	"QuickTime:AndroidCaptureFPS":           true,
	"XML:VideoFormatVideoFrameCaptureFps":   true,
	"XML:VideoFormatVideoFrameFormatFps":    true,
	"XML:LtcChangeTableTcFps":               true,
	"XML:LtcChangeTableLtcChangeValue":      true,
	"XML:LtcChangeTableLtcChangeFrameCount": true,
	"XML:LtcChangeTableLtcChangeStatus":     true,
	"XMP:StartTimecodeTimeValue":            true,
	"XMP:StartTimecodeTimeFormat":           true,
	"XMP:TapeName":                          true,
	"XMP:AltTapeName":                       true,
	"XMP:Scene":                             true,
	"XMP:TakeNumber":                        true,
	"XMP:ShotName":                          true,
	"XMP:CameraLabel":                       true,
}

func selectExifRaw(raw map[string]string) map[string]string {
	out := make(map[string]string)
	for k, v := range raw {
		if exifRawAllowlist[k] {
			out[k] = v
		}
	}
	return out
}

// SetCameraModel stores the name names gives the camera that reported raw
// under r.Make, and keeps the file's own value in CameraModelRaw when the two
// differ. A nil names holds the built-in defaults only.
func (r *Result) SetCameraModel(names *cameramodel.Names, raw string) {
	raw = strings.TrimSpace(raw)
	r.CameraModel = names.Name(r.Make, raw)
	r.CameraModelRaw = ""
	if r.CameraModel != raw {
		r.CameraModelRaw = raw
	}
}
