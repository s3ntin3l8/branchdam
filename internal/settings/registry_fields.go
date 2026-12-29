package settings

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/naming"
)

// immichFields is the only registered group in this PR -- the rest of
// config.Config's domains (workers, thumbnails, http, storageLocations,
// ...) are added to the registry alongside the settings HTTP API, which is
// what actually needs them. Immich is deliberately first: the sync worker
// already self-disables on an empty apiUrl/libraryId (main.go's
// strings.Contains(v, "${") sentinel), which is exactly the shape live
// reconfiguration needs, so it is the proof case for the whole feature.
var immichFields = []Field{
	{
		Key: "immich.autoExport", Type: KindBool, Label: "Automatically Export Uploads", Group: "Immich",
		Get:   func(cfg *config.Config) any { return cfg.Immich.AutoExport },
		Set:   func(cfg *config.Config, v any) error { cfg.Immich.AutoExport = v.(bool); return nil },
		Apply: ApplyLive, Editable: true,
		Doc: "Create Tier 2 Immich exports for eligible new uploads when a writable exports location exists.",
	},
	{
		Key: "immich.libraryPathPrefix", Type: KindString, Label: "Immich Library Path Prefix", Group: "Immich",
		Get:   func(cfg *config.Config) any { return cfg.Immich.LibraryPathPrefix },
		Set:   func(cfg *config.Config, v any) error { cfg.Immich.LibraryPathPrefix = v.(string); return nil },
		Apply: ApplyLive, Editable: true,
		Doc: "External-library path seen by Immich. Empty uses the export path.",
		Validate: func(v any) error {
			if prefix := v.(string); prefix != "" && !filepath.IsAbs(prefix) {
				return fmt.Errorf("must be an absolute path or empty")
			}
			return nil
		},
	},
	{
		Key:   "immich.apiUrl",
		Type:  KindString,
		Label: "Immich API URL",
		Group: "Immich",
		Apply: ApplyLive,
		Get:   func(cfg *config.Config) any { return cfg.Immich.APIURL },
		Set: func(cfg *config.Config, v any) error {
			cfg.Immich.APIURL = v.(string)
			return nil
		},
		Editable:        true,
		EmptyMeansUnset: true,
		Doc:             "Base URL of the Immich instance the sync worker pushes external-library scan triggers to. Empty disables the worker.",
	},
	{
		Key:    "immich.apiKey",
		Type:   KindString,
		Label:  "Immich API Key",
		Group:  "Immich",
		Secret: true,
		Apply:  ApplyLive,
		Get:    func(cfg *config.Config) any { return cfg.Immich.APIKey },
		Set: func(cfg *config.Config, v any) error {
			cfg.Immich.APIKey = v.(string)
			return nil
		},
		Editable: true,
		Doc:      "Immich API key sent as X-Api-Key on the scan-trigger request.",
	},
	{
		Key:   "immich.libraryId",
		Type:  KindString,
		Label: "Immich Library ID",
		Group: "Immich",
		Apply: ApplyLive,
		Get:   func(cfg *config.Config) any { return cfg.Immich.LibraryID },
		Set: func(cfg *config.Config, v any) error {
			cfg.Immich.LibraryID = v.(string)
			return nil
		},
		Editable:        true,
		EmptyMeansUnset: true,
		Doc:             "External-library ID in Immich to trigger a rescan of. Empty disables the worker.",
	},
	{
		Key:   "immich.exportPath",
		Type:  KindString,
		Label: "Immich Export Path",
		Group: "Immich",
		Apply: ApplyLive,
		Get:   func(cfg *config.Config) any { return cfg.Immich.ExportPath },
		Set: func(cfg *config.Config, v any) error {
			cfg.Immich.ExportPath = v.(string)
			return nil
		},
		Editable: true,
		Doc:      "Tier-2 export directory the sync worker enqueues live nodes under, mounted natively into Immich as an external library.",
	},
}

// serverFields covers the two top-level fields that describe the running
// process itself, plus logLevel. listenAddr and database.path are
// deliberately never editable: nothing this package does can rebind a
// listener or move an open SQLite file out from under the process that
// opened it -- see docs/configuration.md's precedence section.
var serverFields = []Field{
	{
		Key:            "listenAddr",
		Type:           KindString,
		Label:          "Listen Address",
		Group:          "Server",
		Apply:          ApplyNever,
		Get:            func(cfg *config.Config) any { return cfg.ListenAddr },
		Set:            func(cfg *config.Config, v any) error { cfg.ListenAddr = v.(string); return nil },
		Editable:       false,
		ReadOnlyReason: "a running process cannot rebind its own listen address",
		Doc:            "The stdlib http.Server bind address.",
	},
	{
		Key:            "database.path",
		Type:           KindString,
		Label:          "Database Path",
		Group:          "Server",
		Apply:          ApplyNever,
		Get:            func(cfg *config.Config) any { return cfg.Database.Path },
		Set:            func(cfg *config.Config, v any) error { cfg.Database.Path = v.(string); return nil },
		Editable:       false,
		ReadOnlyReason: "a running process cannot move its own open database file",
		Doc:            "Path to the SQLite database file.",
	},
	{
		Key:      "logLevel",
		Type:     KindString,
		Label:    "Log Level",
		Group:    "Server",
		Apply:    ApplyRestart,
		Get:      func(cfg *config.Config) any { return cfg.LogLevel },
		Set:      func(cfg *config.Config, v any) error { cfg.LogLevel = v.(string); return nil },
		Validate: oneOf("debug", "info", "warn", "error"),
		Editable: true,
		Doc:      "One of debug/info/warn/error.",
	},
}

var workersFields = []Field{
	{
		Key:      "workers.hashWorkers",
		Type:     KindInt,
		Label:    "Hash Workers (legacy)",
		Group:    "Hashing & indexing",
		Apply:    ApplyRestart,
		Get:      func(cfg *config.Config) any { return cfg.Workers.HashWorkers },
		Set:      func(cfg *config.Config, v any) error { cfg.Workers.HashWorkers = v.(int); return nil },
		Validate: nonNegativeInt,
		Editable: true,
		Doc:      "Legacy hash-pool size, used only when ingest.hashWorkers is 0. 0 = auto (4).",
	},
	{
		Key:      "workers.fullHashPolicy",
		Type:     KindString,
		Label:    "Full Hash Policy",
		Group:    "Hashing & indexing",
		Apply:    ApplyRestart,
		Get:      func(cfg *config.Config) any { return cfg.Workers.FullHashPolicy },
		Set:      func(cfg *config.Config, v any) error { cfg.Workers.FullHashPolicy = v.(string); return nil },
		Validate: oneOf("always", "tier3_and_collision", "never"),
		Editable: true,
		Doc:      "When the expensive BLAKE3-256 full_hash runs.",
	},
	{
		Key:      "workers.perceptualHash",
		Type:     KindBool,
		Label:    "Perceptual Hash",
		Group:    "Hashing & indexing",
		Apply:    ApplyRestart,
		Get:      func(cfg *config.Config) any { return cfg.Workers.PerceptualHash },
		Set:      func(cfg *config.Config, v any) error { cfg.Workers.PerceptualHash = v.(bool); return nil },
		Editable: true,
		Doc:      "Enables pHash extraction for images and sampled video frames. Tier-3 heuristic matching depends on this.",
	},
	{
		Key:      "workers.decodeMemoryMB",
		Type:     KindInt,
		Label:    "Image Decode Memory (MB)",
		Group:    "Hashing & indexing",
		Apply:    ApplyRestart,
		Get:      func(cfg *config.Config) any { return cfg.Workers.DecodeMemoryMB },
		Set:      func(cfg *config.Config, v any) error { cfg.Workers.DecodeMemoryMB = v.(int); return nil },
		Validate: nonNegativeInt,
		Editable: true,
		Doc:      "Memory all image decodes may hold at once: thumbnails, perceptual hashes and analysis wait for room. A larger image runs alone. 0 = default (1024).",
	},
}

var thumbnailsFields = []Field{
	{
		Key:      "thumbnails.enabled",
		Type:     KindBool,
		Label:    "Thumbnails Enabled",
		Group:    "Thumbnails",
		Apply:    ApplyRestart,
		Get:      func(cfg *config.Config) any { return cfg.Thumbnails.Enabled },
		Set:      func(cfg *config.Config, v any) error { cfg.Thumbnails.Enabled = v.(bool); return nil },
		Editable: true,
	},
	{
		Key:      "thumbnails.cacheDir",
		Type:     KindString,
		Label:    "Thumbnail Cache Directory",
		Group:    "Thumbnails",
		Apply:    ApplyRestart,
		Get:      func(cfg *config.Config) any { return cfg.Thumbnails.CacheDir },
		Set:      func(cfg *config.Config, v any) error { cfg.Thumbnails.CacheDir = v.(string); return nil },
		Validate: absolutePath,
		Editable: true,
		Doc:      "Must be absolute. Changing this orphans any thumbnails already cached under the old path.",
	},
	{
		Key:      "thumbnails.maxEdgePx",
		Type:     KindInt,
		Label:    "Thumbnail Max Edge (px)",
		Group:    "Thumbnails",
		Apply:    ApplyRestart,
		Get:      func(cfg *config.Config) any { return cfg.Thumbnails.MaxEdgePx },
		Set:      func(cfg *config.Config, v any) error { cfg.Thumbnails.MaxEdgePx = v.(int); return nil },
		Validate: thumbnailMaxEdge,
		// A size stored before the range existed still applies; dropping it
		// would silently leave the library at the old size under version "1".
		ValidateOnWriteOnly: true,
		Editable:            true,
		Doc:                 "Longest edge of generated thumbnails, 256-2048; 0 = default (512). 1024 keeps large grid tiles and photos in the asset peek sharp on high-density screens, at roughly 3-4x the disk space of 512. Existing thumbnails are regenerated in the background after the restart.",
	},
	{
		Key:      "thumbnails.workers",
		Type:     KindInt,
		Label:    "Thumbnail Workers",
		Group:    "Thumbnails",
		Apply:    ApplyRestart,
		Get:      func(cfg *config.Config) any { return cfg.Thumbnails.Workers },
		Set:      func(cfg *config.Config, v any) error { cfg.Thumbnails.Workers = v.(int); return nil },
		Validate: nonNegativeInt,
		Editable: true,
	},
	{
		Key:      "thumbnails.intervalSecs",
		Type:     KindInt,
		Label:    "Thumbnail Poll Interval (s)",
		Group:    "Thumbnails",
		Apply:    ApplyRestart,
		Get:      func(cfg *config.Config) any { return cfg.Thumbnails.IntervalSecs },
		Set:      func(cfg *config.Config, v any) error { cfg.Thumbnails.IntervalSecs = v.(int); return nil },
		Validate: nonNegativeInt,
		Editable: true,
	},
	{
		Key:      "thumbnails.previewClips",
		Type:     KindBool,
		Label:    "Preview Clips",
		Group:    "Thumbnails",
		Apply:    ApplyRestart,
		Get:      func(cfg *config.Config) any { return cfg.Thumbnails.PreviewClips },
		Set:      func(cfg *config.Config, v any) error { cfg.Thumbnails.PreviewClips = v.(bool); return nil },
		Editable: true,
		Doc:      "Generates a 6-second low-resolution clip for each video without a proxy, about 0.5 MB each. Needs thumbnails enabled.",
	},
	{
		Key:      "thumbnails.previewClipWorkers",
		Type:     KindInt,
		Label:    "Preview Clip Workers",
		Group:    "Thumbnails",
		Apply:    ApplyRestart,
		Get:      func(cfg *config.Config) any { return cfg.Thumbnails.PreviewClipWorkers },
		Set:      func(cfg *config.Config, v any) error { cfg.Thumbnails.PreviewClipWorkers = v.(int); return nil },
		Validate: previewClipWorkers,
		// 0 in config.yaml means 1.
		ValidateOnWriteOnly: true,
		Editable:            true,
		Doc:                 "Videos transcoded at once, 1-4.",
	},
}

var pruningFields = []Field{
	{
		Key:      "pruning.enabled",
		Type:     KindBool,
		Label:    "Pruning Enabled",
		Group:    "Pruning",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Pruning.Enabled },
		Set:      func(cfg *config.Config, v any) error { cfg.Pruning.Enabled = v.(bool); return nil },
		Editable: true,
		Doc:      "Global kill-switch for server-side cache pruning operations (POST /api/v1/prune).",
	},
}

var ingestFields = []Field{
	{
		Key:   "ingest.namingTemplate",
		Type:  KindString,
		Label: "Naming Template",
		Group: "Naming",
		Apply: ApplyLive,
		Get:   func(cfg *config.Config) any { return cfg.Ingest.NamingTemplate },
		Set:   func(cfg *config.Config, v any) error { cfg.Ingest.NamingTemplate = v.(string); return nil },
		Validate: func(v any) error {
			problems := naming.ValidatePathTemplate(v.(string))
			if len(problems) > 0 {
				return errors.New(strings.Join(problems, " "))
			}
			return nil
		},
		ValidateOnWriteOnly: true,
		Editable:            true,
		Doc:                 "Applies to new uploads only. Use Re-organise archive to re-path existing files.",
	},
	{
		Key:      "ingest.hashBackfillConcurrency",
		Type:     KindInt,
		Label:    "Hash Backfill Concurrency",
		Group:    "Hashing & indexing",
		Apply:    ApplyRestart,
		Get:      func(cfg *config.Config) any { return cfg.Ingest.HashBackfillConcurrency },
		Set:      func(cfg *config.Config, v any) error { cfg.Ingest.HashBackfillConcurrency = v.(int); return nil },
		Validate: positiveInt,
		Editable: true,
		Doc:      "Files the background full-hash backfill reads at once (paused while a scan runs).",
	},
	{
		Key:      "ingest.hashWorkers",
		Type:     KindInt,
		Label:    "Ingest Hash Workers",
		Group:    "Hashing & indexing",
		Apply:    ApplyRestart,
		Get:      func(cfg *config.Config) any { return cfg.Ingest.HashWorkers },
		Set:      func(cfg *config.Config, v any) error { cfg.Ingest.HashWorkers = v.(int); return nil },
		Validate: nonNegativeInt,
		Editable: true,
		Doc:      "Worker pool size for the ingest hash stage (open + fast_hash + full_hash). 0 = auto (workers.hashWorkers when set, else 4).",
	},
	{
		Key:      "ingest.probeWorkers",
		Type:     KindInt,
		Label:    "Ingest Probe Workers",
		Group:    "Hashing & indexing",
		Apply:    ApplyRestart,
		Get:      func(cfg *config.Config) any { return cfg.Ingest.ProbeWorkers },
		Set:      func(cfg *config.Config, v any) error { cfg.Ingest.ProbeWorkers = v.(int); return nil },
		Validate: nonNegativeInt,
		Editable: true,
		Doc:      "Worker pool size for the ingest probe stage (exiftool, ffprobe, perceptual hashes). 0 = auto (4).",
	},
}

var trashFields = []Field{
	{
		Key:   "trash.retentionDays",
		Type:  KindInt,
		Label: "Retention Days",
		Group: "Trash & Retention",
		Apply: ApplyLive,
		Get:   func(cfg *config.Config) any { return cfg.Trash.RetentionDays },
		Set:   func(cfg *config.Config, v any) error { cfg.Trash.RetentionDays = v.(int); return nil },
		Validate: func(v any) error {
			n, ok := v.(int)
			if !ok {
				return fmt.Errorf("must be an integer")
			}
			if n < 0 {
				return fmt.Errorf("retention days cannot be negative")
			}
			return nil
		},
		Editable: true,
		Doc:      "Number of days deleted media files are retained in .trash/ buffer before automated purge (0 disables automatic purge).",
	},
	{
		Key:      "trash.removeFromDevicesDefault",
		Type:     KindBool,
		Label:    "Remove From Devices By Default",
		Group:    "Trash & Retention",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Trash.RemoveFromDevicesDefault },
		Set:      func(cfg *config.Config, v any) error { cfg.Trash.RemoveFromDevicesDefault = v.(bool); return nil },
		Editable: true,
		Doc:      "Whether a server trash also queues a removal on each paired device that holds a copy, when the trash request does not say. Restoring the asset cancels removals not yet carried out.",
	},
	{
		Key:      "retire.onReject",
		Type:     KindString,
		Label:    "When A File Is Rejected",
		Group:    "Trash & Retention",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Retire.OnReject },
		Set:      func(cfg *config.Config, v any) error { cfg.Retire.OnReject = v.(string); return nil },
		Validate: oneOf(config.RetireIgnore, config.RetireReview, config.RetireTrash),
		Editable: true,
		Doc:      "While publishing is on, a rejected file is hidden in Immich. ignore does nothing more, review also lists it for review, trash moves it to the trash (archive bytes stay) unless it is picked, rated, pinned, manually published or used in a film. Files already listed are never trashed.",
	},
	{
		Key:      "retire.onUsedInFinal",
		Type:     KindString,
		Label:    "When A Clip Is Used In A Film",
		Group:    "Trash & Retention",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Retire.OnUsedInFinal },
		Set:      func(cfg *config.Config, v any) error { cfg.Retire.OnUsedInFinal = v.(string); return nil },
		Validate: oneOf(config.RetireIgnore, config.RetireReview, config.RetireHideAndReview),
		Editable: true,
		Doc:      "While publishing is on: ignore lists nothing, review lists the clip and leaves it in Immich, hide_and_review hides it and lists it until someone decides. Keep makes it visible again. The archive file is never trashed.",
	},
}

var metadataFields = []Field{
	{
		Key:      "metadata.autoInherit",
		Type:     KindBool,
		Label:    "Auto Inherit Metadata",
		Group:    "Metadata & lineage",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Metadata.AutoInherit },
		Set:      func(cfg *config.Config, v any) error { cfg.Metadata.AutoInherit = v.(bool); return nil },
		Editable: true,
		Doc:      "Automatically propagate EXIF/XMP identity metadata from parent to child on edge confirmation or auto-acceptance.",
	},
	{
		Key:      "metadata.autoLocation",
		Type:     KindBool,
		Label:    "Auto Location",
		Group:    "Metadata & lineage",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Metadata.AutoLocation },
		Set:      func(cfg *config.Config, v any) error { cfg.Metadata.AutoLocation = v.(bool); return nil },
		Editable: true,
		Doc:      "Resolve each asset's GPS point (own EXIF, a DJI telemetry proxy, or its parent) to city, region and country offline, and match it against named places. Manual locations are never changed.",
	},
	{
		Key:   cameraClockOffsetsKey,
		Type:  KindCameraClockOffsetList,
		Label: "Camera Clock Offsets",
		Group: "Cameras & time",
		Apply: ApplyLive,
		Get: func(cfg *config.Config) any {
			if cfg.CameraClockOffsets == nil {
				return []config.CameraClockOffset{}
			}
			return cfg.CameraClockOffsets
		},
		Set: func(cfg *config.Config, v any) error {
			list, ok := v.([]config.CameraClockOffset)
			if !ok {
				return fmt.Errorf("must be a list of camera clock offsets")
			}
			cfg.CameraClockOffsets = list
			return nil
		},
		Validate: func(v any) error {
			list, ok := v.([]config.CameraClockOffset)
			if !ok {
				return fmt.Errorf("must be a list of camera clock offsets")
			}
			seen := make(map[string]struct{}, len(list))
			for i, item := range list {
				cam := strings.TrimSpace(item.Camera)
				if cam == "" {
					return fmt.Errorf("item %d: 'camera' cannot be empty", i)
				}
				if _, dup := seen[cam]; dup {
					return fmt.Errorf("item %d: duplicate camera %q", i, cam)
				}
				if item.OffsetSeconds < -config.MaxCameraClockOffsetSeconds || item.OffsetSeconds > config.MaxCameraClockOffsetSeconds {
					return fmt.Errorf("item %d: 'offsetSeconds' must be between %d and %d",
						i, -config.MaxCameraClockOffsetSeconds, config.MaxCameraClockOffsetSeconds)
				}
				seen[cam] = struct{}{}
			}
			return nil
		},
		Editable: true,
		Doc:      "Seconds added to recorded capture time. Keyed by camera serial, or by model for assets without a serial.",
	},
	{
		Key:      "metadata.defaultTimezone",
		Type:     KindString,
		Label:    "Default Time Zone",
		Group:    "Cameras & time",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Metadata.DefaultTimezone },
		Set:      func(cfg *config.Config, v any) error { cfg.Metadata.DefaultTimezone = v.(string); return nil },
		Validate: validTimezoneOrEmpty,
		Editable: true,
		Doc:      "IANA time zone (e.g. Europe/Berlin) a capture time with no zone of its own is read in, when neither the asset's own GPS position, a per-camera time zone nor geotagged files shot around the same wall-clock time (at least 2, one UTC offset) name one. Empty means UTC. Applies to files indexed from now on; use the capture-time backfill to fix existing ones.",
	},
	{
		Key:   cameraNamesKey,
		Type:  KindCameraNameList,
		Label: "Camera Names",
		Group: "Cameras & time",
		Apply: ApplyLive,
		Get: func(cfg *config.Config) any {
			if cfg.CameraNames == nil {
				return []config.CameraName{}
			}
			return cfg.CameraNames
		},
		Set: func(cfg *config.Config, v any) error {
			list, ok := v.([]config.CameraName)
			if !ok {
				return fmt.Errorf("must be a list of camera names")
			}
			cfg.CameraNames = list
			return nil
		},
		Validate: func(v any) error {
			list, ok := v.([]config.CameraName)
			if !ok {
				return fmt.Errorf("must be a list of camera names")
			}
			return config.ValidateCameraNames(list)
		},
		Editable: true,
		Doc:      "The one name a camera is stored and shown under, keyed by the model a file reports, on top of built-in DJI defaults. A name equal to its camera switches a default off. Existing assets follow in the background.",
	},
	{
		Key:   "cameraTimezones",
		Type:  KindCameraTimezoneList,
		Label: "Camera Time Zones",
		Group: "Cameras & time",
		Apply: ApplyLive,
		Get: func(cfg *config.Config) any {
			if cfg.CameraTimezones == nil {
				return []config.CameraTimezone{}
			}
			return cfg.CameraTimezones
		},
		Set: func(cfg *config.Config, v any) error {
			list, ok := v.([]config.CameraTimezone)
			if !ok {
				return fmt.Errorf("must be a list of camera time zones")
			}
			cfg.CameraTimezones = list
			return nil
		},
		Validate: func(v any) error {
			list, ok := v.([]config.CameraTimezone)
			if !ok {
				return fmt.Errorf("must be a list of camera time zones")
			}
			seen := make(map[string]struct{}, len(list))
			for i, item := range list {
				cam := strings.TrimSpace(item.Camera)
				if cam == "" {
					return fmt.Errorf("item %d: 'camera' cannot be empty", i)
				}
				if _, dup := seen[cam]; dup {
					return fmt.Errorf("item %d: duplicate camera %q", i, cam)
				}
				if err := config.ValidateTimezoneName(strings.TrimSpace(item.Timezone)); err != nil {
					return fmt.Errorf("item %d: 'timezone': %w", i, err)
				}
				seen[cam] = struct{}{}
			}
			return nil
		},
		Editable: true,
		Doc:      "IANA time zone each camera's clock shows, for capture times with no zone of their own and no GPS position. Keyed by camera serial, falling back to camera model.",
	},
}

// assetListBrowserNote follows the doc of the defaults a browser can override.
const assetListBrowserNote = " Each browser remembers its last choice; this is the default for browsers that haven't chosen."

var assetListFields = []Field{
	{
		Key:      "assetList.defaultView",
		Type:     KindString,
		Label:    "Default View",
		Group:    "Asset list",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.AssetList.DefaultView },
		Set:      func(cfg *config.Config, v any) error { cfg.AssetList.DefaultView = v.(string); return nil },
		Validate: oneOf("table", "grid"),
		Editable: true,
		Doc:      "The asset list's view when the link names none." + assetListBrowserNote,
	},
	{
		Key:      "assetList.defaultSections",
		Type:     KindString,
		Label:    "Default Sections",
		Group:    "Asset list",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.AssetList.DefaultSections },
		Set:      func(cfg *config.Config, v any) error { cfg.AssetList.DefaultSections = v.(string); return nil },
		Validate: oneOf("day", "month", "year", "place", "camera", "none"),
		Editable: true,
		Doc:      "How the grid view is split into sections when the link names none.",
	},
	{
		Key:      "assetList.defaultRowHeightPx",
		Type:     KindInt,
		Label:    "Default Row Height (px)",
		Group:    "Asset list",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.AssetList.DefaultRowHeightPx },
		Set:      func(cfg *config.Config, v any) error { cfg.AssetList.DefaultRowHeightPx = v.(int); return nil },
		Validate: validateRowHeight,
		Editable: true,
		Doc:      "The grid view's row height, 100-400 in steps of 20." + assetListBrowserNote,
	},
}

// validTimezoneOrEmpty accepts "" (unset) or an IANA zone name this build can
// load.
func validTimezoneOrEmpty(v any) error {
	name, ok := v.(string)
	if !ok {
		return fmt.Errorf("must be a string")
	}
	if strings.TrimSpace(name) == "" {
		return nil
	}
	return config.ValidateTimezoneName(strings.TrimSpace(name))
}
