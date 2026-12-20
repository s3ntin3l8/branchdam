// Package settings resolves UI-configurable overrides on top of the
// config.yaml/.env base config that internal/config loads at startup.
//
// The precedence rule is: a row in app_settings existing IS the override,
// regardless of its value -- an operator explicitly setting a field to ""
// in the UI must beat a populated environment variable (e.g. disabling
// Immich). This is why Registry.Set functions always overwrite when an
// override is present, with no "is it non-empty" branch anywhere in this
// package. See Resolve's doc comment for the full contract.
package settings

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/immich"
	"github.com/s3ntin3l8/branchdam/internal/naming"
)

// Kind is the wire/storage type of a Field's value.
type Kind int

const (
	KindString Kind = iota
	KindInt
	KindBool
	KindStringList
	KindPathRewriteList
	KindCameraClockOffsetList
	KindCameraTimezoneList
	KindCameraNameList
)

func (k Kind) String() string {
	switch k {
	case KindString:
		return "string"
	case KindInt:
		return "int"
	case KindBool:
		return "bool"
	case KindStringList:
		return "stringList"
	case KindPathRewriteList:
		return "pathRewriteList"
	case KindCameraClockOffsetList:
		return "cameraClockOffsetList"
	case KindCameraTimezoneList:
		return "cameraTimezoneList"
	case KindCameraNameList:
		return "cameraNameList"
	default:
		return "unknown"
	}
}

// ApplyMode describes when a Field's new value takes effect.
type ApplyMode int

const (
	// ApplyLive means a Store.Subscribe callback can act on the new value
	// immediately, with no process restart.
	ApplyLive ApplyMode = iota
	// ApplyRestart means the value is stored and reflected by Store.Effective,
	// but nothing in the running process re-reads it until next boot.
	ApplyRestart
	// ApplyNever means the field is never settable through this package at
	// all -- see Field.Editable.
	ApplyNever
)

func (a ApplyMode) String() string {
	switch a {
	case ApplyLive:
		return "live"
	case ApplyRestart:
		return "restart"
	case ApplyNever:
		return "never"
	default:
		return "unknown"
	}
}

// Field is one settable (or, for a non-editable field, merely
// display-only) point in config.Config. The registry is the single source
// of truth an HTTP DTO, a validation rule, and a UI form field are all
// generated from -- see docs/configuration.md's precedence section.
type Field struct {
	// Key identifies the field in app_settings and in the API, e.g.
	// "immich.apiUrl".
	Key   string
	Type  Kind
	Label string
	// Group names the section a UI would render this field under, e.g.
	// "Immich".
	Group  string
	Secret bool
	// Generatable marks a Secret field the UI may offer to fill with a
	// fresh cryptographically random value in place of requiring the
	// operator to paste one in. Only meaningful alongside Secret; ignored
	// otherwise.
	Generatable bool
	Apply       ApplyMode
	// Editable is false for fields this package refuses to ever write --
	// authz.groups (lockout risk), listenAddr/database.path (a running
	// process cannot change them). ReadOnlyReason explains why.
	Editable       bool
	ReadOnlyReason string

	// Get reads the field's current value out of cfg.
	Get func(cfg *config.Config) any
	// Set writes value into cfg. cfg is always a field-scoped shallow copy
	// (see Resolve) -- Set must assign, never mutate a slice/map in place,
	// or it would alias the original config.Config's storage.
	Set func(cfg *config.Config, value any) error
	// Validate checks a value before it is persisted or a stored override is loaded.
	// config.Load itself performs no validation at all (see
	// internal/config's doc comment). A nil Validate accepts any value of the right Kind.
	Validate func(value any) error
	// ValidateOnWriteOnly keeps existing overrides in effect when introducing
	// validation to an existing field whose values can still be applied.
	ValidateOnWriteOnly bool

	// EmptyMeansUnset opts this field into treating a literal, unexpanded
	// "${VAR}" base value the same as an empty one (see
	// IsUnresolvedEnvRef). This is correct for immich.apiUrl/libraryId,
	// where "not configured" and "" are the same state by design -- it
	// would be WRONG for most other fields: config.Load's whole "fails
	// loudly on a typo'd env var" contract (internal/config's doc comment)
	// depends on a literal ${VAR} staying visible downstream instead of
	// being silently emptied. Only set this on a field where "empty"
	// really is the field's own off-switch.
	EmptyMeansUnset bool

	Doc string
}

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

var httpFields = []Field{
	{
		Key:      "http.readTimeoutSecs",
		Type:     KindInt,
		Label:    "HTTP Read Timeout (s)",
		Group:    "HTTP",
		Apply:    ApplyRestart,
		Get:      func(cfg *config.Config) any { return cfg.HTTP.ReadTimeoutSecs },
		Set:      func(cfg *config.Config, v any) error { cfg.HTTP.ReadTimeoutSecs = v.(int); return nil },
		Validate: positiveInt,
		Editable: true,
	},
	{
		Key:      "http.writeTimeoutSecs",
		Type:     KindInt,
		Label:    "HTTP Write Timeout (s)",
		Group:    "HTTP",
		Apply:    ApplyRestart,
		Get:      func(cfg *config.Config) any { return cfg.HTTP.WriteTimeoutSecs },
		Set:      func(cfg *config.Config, v any) error { cfg.HTTP.WriteTimeoutSecs = v.(int); return nil },
		Validate: positiveInt,
		Editable: true,
	},
	{
		Key:      "http.exposeOpenAPI",
		Type:     KindBool,
		Label:    "Expose OpenAPI",
		Group:    "HTTP",
		Apply:    ApplyRestart,
		Get:      func(cfg *config.Config) any { return cfg.HTTP.ExposeOpenAPI },
		Set:      func(cfg *config.Config, v any) error { cfg.HTTP.ExposeOpenAPI = v.(bool); return nil },
		Editable: true,
		Doc:      "Serves /openapi.json, /openapi.yaml, and /docs.",
	},
	{
		Key:   "http.trustedProxies",
		Type:  KindStringList,
		Label: "Trusted Proxies",
		Group: "HTTP",
		Apply: ApplyRestart,
		Get:   func(cfg *config.Config) any { return cfg.HTTP.TrustedProxies },
		Set: func(cfg *config.Config, v any) error {
			list, ok := v.([]string)
			if !ok {
				return fmt.Errorf("must be a string list")
			}
			cfg.HTTP.TrustedProxies = list
			return nil
		},
		Validate: func(v any) error {
			list, ok := v.([]string)
			if !ok {
				return fmt.Errorf("must be a string list")
			}
			for _, entry := range list {
				entry = strings.TrimSpace(entry)
				if entry == "" {
					return fmt.Errorf("proxy entry cannot be empty")
				}
				if entry == "*" {
					continue
				}
				if strings.Contains(entry, "/") {
					if _, err := netip.ParsePrefix(entry); err != nil {
						return fmt.Errorf("invalid CIDR %q: %v", entry, err)
					}
				} else {
					if _, err := netip.ParseAddr(entry); err != nil {
						return fmt.Errorf("invalid IP address %q: %v", entry, err)
					}
				}
			}
			return nil
		},
		Editable: true,
		Doc:      "IP addresses or CIDR ranges of trusted reverse proxies. X-Forwarded-* headers are only honored from these sources. Use '*' to trust all.",
	},
}

var agentFields = []Field{
	{
		Key:   "agent.signedRequests",
		Type:  KindBool,
		Label: "Signed Requests",
		Group: "Agent",
		Apply: ApplyRestart,
		Get:   func(cfg *config.Config) any { return cfg.Agent.SignedRequests },
		Set: func(cfg *config.Config, v any) error {
			cfg.Agent.SignedRequests = v.(bool)
			return nil
		},
		Editable: true,
		Doc:      "When enabled, agent routes require HMAC signature verification. Disable only for debugging.",
	},
	{
		Key:   "agent.replayWindowSecs",
		Type:  KindInt,
		Label: "Replay Window (s)",
		Group: "Agent",
		Apply: ApplyRestart,
		Get:   func(cfg *config.Config) any { return cfg.Agent.ReplayWindowSecs },
		Set: func(cfg *config.Config, v any) error {
			cfg.Agent.ReplayWindowSecs = v.(int)
			return nil
		},
		Validate: positiveInt,
		Editable: true,
		Doc:      "Duration in seconds for which a signed request remains valid. 0 defaults to 300s (5 minutes).",
	},
	{
		Key:   "agent.signedMaxBodyBytes",
		Type:  KindInt,
		Label: "Signed Max Body (bytes)",
		Group: "Agent",
		Apply: ApplyRestart,
		Get:   func(cfg *config.Config) any { return int(cfg.Agent.SignedMaxBodyBytes) },
		Set: func(cfg *config.Config, v any) error {
			cfg.Agent.SignedMaxBodyBytes = int64(v.(int))
			return nil
		},
		Editable: true,
		Doc:      "Maximum request body size in bytes for HMAC-signed agent uploads. 0 means unlimited.",
	},
	{
		Key:   "agent.skipSignaturePaths",
		Type:  KindStringList,
		Label: "Skip Signature Paths",
		Group: "Agent",
		Apply: ApplyRestart,
		Get:   func(cfg *config.Config) any { return cfg.Agent.SkipSignaturePaths },
		Set: func(cfg *config.Config, v any) error {
			list, ok := v.([]string)
			if !ok {
				return fmt.Errorf("must be a string list")
			}
			cfg.Agent.SkipSignaturePaths = list
			return nil
		},
		Editable: true,
		Doc:      "Agent route paths that bypass HMAC signature verification (e.g. /api/v1/agent/hello).",
	},
}

// authzFields is display-only, by decision: authz.groups gates the very
// settings routes that would edit it, and an operator locking themselves
// out of every admin group has no recovery path short of an on-disk config
// edit. See docs/configuration.md's precedence section.
var authzFields = []Field{
	{
		Key:   "authz.groups",
		Type:  KindStringList,
		Label: "Admin Groups",
		Group: "Authorization",
		Apply: ApplyNever,
		Get:   func(cfg *config.Config) any { return cfg.Authz.Groups },
		Set: func(cfg *config.Config, v any) error {
			groups, ok := v.([]string)
			if !ok {
				return fmt.Errorf("must be a string list")
			}
			cfg.Authz.Groups = groups
			return nil
		},
		Editable:       false,
		ReadOnlyReason: "editable only via config.yaml/.env -- a UI edit that locks the operator out of every admin group would have no recovery path",
		Doc:            "Groups permitted admin (write) access. Empty means every authenticated user is admin.",
	},
}

var pathRewriteFields = []Field{
	{
		Key:   "pathRewrites",
		Type:  KindPathRewriteList,
		Label: "Operator Path Rewrites",
		Group: "Path Resolution",
		Apply: ApplyLive,
		Get: func(cfg *config.Config) any {
			if cfg.PathRewrites == nil {
				return []config.PathRewrite{}
			}
			return cfg.PathRewrites
		},
		Set: func(cfg *config.Config, v any) error {
			list, ok := v.([]config.PathRewrite)
			if !ok {
				return fmt.Errorf("must be a list of path rewrites")
			}
			cfg.PathRewrites = list
			return nil
		},
		Validate: func(v any) error {
			list, ok := v.([]config.PathRewrite)
			if !ok {
				return fmt.Errorf("must be a list of path rewrites")
			}
			for i, rw := range list {
				if strings.TrimSpace(rw.From) == "" {
					return fmt.Errorf("item %d: 'from' prefix cannot be empty", i)
				}
				if strings.TrimSpace(rw.To) == "" {
					return fmt.Errorf("item %d: 'to' prefix cannot be empty", i)
				}
			}
			return nil
		},
		Editable: true,
		Doc:      "Host-to-container path transformation rules used when resolving project-file references (Tier-1).",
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

var facesFields = []Field{
	{
		Key:      "faces.enabled",
		Type:     KindBool,
		Label:    "Enable Face Recognition",
		Group:    "Faces",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Faces.Enabled },
		Set:      func(cfg *config.Config, v any) error { cfg.Faces.Enabled = v.(bool); return nil },
		Editable: true,
		Doc:      "Detect and recognise faces in original footage (not proxies or exports). Off by default: face fingerprints are biometric data. They stay on this server and never appear in an API response.",
	},
	{
		Key:      "faces.mlUrl",
		Type:     KindString,
		Label:    "Machine-Learning URL",
		Group:    "Faces",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Faces.MLURL },
		Set:      func(cfg *config.Config, v any) error { cfg.Faces.MLURL = v.(string); return nil },
		Validate: validateFacesMLURL,
		Editable: true,
		Doc:      "Immich ML URL, used by faces and smart search: the base URL of an immich-machine-learning service, e.g. http://immich-machine-learning:3003. It receives sampled frames without authentication: keep it on the internal network.",
	},
	{
		Key:      "faces.model",
		Type:     KindString,
		Label:    "Model",
		Group:    "Faces",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Faces.Model },
		Set:      func(cfg *config.Config, v any) error { cfg.Faces.Model = v.(string); return nil },
		Validate: validateFacesModel,
		Editable: true,
		Doc:      "Facial-recognition model name the service runs (Immich's default is buffalo_l). Fingerprints of two models are not comparable: to switch, delete all face data first, or scanning stops.",
	},
	{
		Key:      "faces.minScorePercent",
		Type:     KindInt,
		Label:    "Minimum Detection Score",
		Group:    "Faces",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Faces.MinScorePercent },
		Set:      func(cfg *config.Config, v any) error { cfg.Faces.MinScorePercent = v.(int); return nil },
		Validate: percentInt,
		Editable: true,
		Doc:      "Minimum face-detection confidence in percent (1-99).",
	},
	{
		Key:      "faces.autoAssignPercent",
		Type:     KindInt,
		Label:    "Auto-Assign Similarity",
		Group:    "Faces",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Faces.AutoAssignPercent },
		Set:      func(cfg *config.Config, v any) error { cfg.Faces.AutoAssignPercent = v.(int); return nil },
		Validate: percentInt,
		Editable: true,
		Doc:      "Similarity in percent (1-99) at or above which a face is tagged with a named person without review. Lower values tag more and make more mistakes.",
	},
	{
		Key:      "faces.frameIntervalSec",
		Type:     KindInt,
		Label:    "Video Frame Interval",
		Group:    "Faces",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Faces.FrameIntervalSec },
		Set:      func(cfg *config.Config, v any) error { cfg.Faces.FrameIntervalSec = v.(int); return nil },
		Validate: positiveInt,
		Editable: true,
		Doc:      "Seconds between sampled video frames. Changing it rescans existing videos in the background; their current faces stay until the rescan replaces them, and faces you assigned are kept while the rescan still finds them.",
	},
	{
		Key:      "faces.maxFramesPerClip",
		Type:     KindInt,
		Label:    "Max Frames per Clip",
		Group:    "Faces",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Faces.MaxFramesPerClip },
		Set:      func(cfg *config.Config, v any) error { cfg.Faces.MaxFramesPerClip = v.(int); return nil },
		Validate: positiveInt,
		Editable: true,
		Doc:      "Upper bound on frames sampled from one video; longer clips are sampled evenly. Changing it rescans existing videos in the background; their current faces stay until the rescan replaces them, and faces you assigned are kept while the rescan still finds them.",
	},
	{
		Key:      "faces.frameMaxPx",
		Type:     KindInt,
		Label:    "Frame Size",
		Group:    "Faces",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Faces.FrameMaxPx },
		Set:      func(cfg *config.Config, v any) error { cfg.Faces.FrameMaxPx = v.(int); return nil },
		Validate: positiveInt,
		Editable: true,
		Doc:      "Longest edge in pixels frames are scaled to before detection.",
	},
	{
		Key:      "faces.concurrency",
		Type:     KindInt,
		Label:    "Concurrency",
		Group:    "Faces",
		Apply:    ApplyRestart,
		Get:      func(cfg *config.Config) any { return cfg.Faces.Concurrency },
		Set:      func(cfg *config.Config, v any) error { cfg.Faces.Concurrency = v.(int); return nil },
		Validate: positiveInt,
		Editable: true,
		Doc:      "Assets sampled and detected at once.",
	},
}

var smartSearchFields = []Field{
	{
		Key:      "smartSearch.enabled",
		Type:     KindBool,
		Label:    "Enable Smart Search",
		Group:    "Smart search",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.SmartSearch.Enabled },
		Set:      func(cfg *config.Config, v any) error { cfg.SmartSearch.Enabled = v.(bool); return nil },
		Editable: true,
		Doc:      "Search footage by what it shows (\"red car on a bridge\"): sampled frames of masters and exports are embedded with a CLIP model by the Immich ML service at faces.mlUrl. Off by default; the vectors stay on this server.",
	},
	{
		Key:      "smartSearch.model",
		Type:     KindString,
		Label:    "CLIP Model",
		Group:    "Smart search",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.SmartSearch.Model },
		Set:      func(cfg *config.Config, v any) error { cfg.SmartSearch.Model = v.(string); return nil },
		Validate: validateFacesModel,
		Editable: true,
		Doc:      "CLIP model name the service runs. ViT-B-32__openai (default) understands English only; XLM-Roberta-Large-Vit-B-16Plus understands German, English and many more languages but needs about 2 GB of RAM in the service. Changing it drops the stored vectors from search and re-indexes everything.",
	},
	{
		Key:      "smartSearch.minScorePercent",
		Type:     KindInt,
		Label:    "Minimum Match Score",
		Group:    "Smart search",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.SmartSearch.MinScorePercent },
		Set:      func(cfg *config.Config, v any) error { cfg.SmartSearch.MinScorePercent = v.(int); return nil },
		Validate: percentInt,
		Editable: true,
		Doc:      "Minimum text-to-frame similarity in percent (1-99) for an asset to match. A good match scores about 20-35; lower values return more, weaker results.",
	},
	{
		Key:      "smartSearch.maxResults",
		Type:     KindInt,
		Label:    "Max Results",
		Group:    "Smart search",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.SmartSearch.MaxResults },
		Set:      func(cfg *config.Config, v any) error { cfg.SmartSearch.MaxResults = v.(int); return nil },
		Validate: positiveInt,
		Editable: true,
		Doc:      "Most assets one smart search returns (best first). Combined with other filters, only the filtered assets are ranked.",
	},
	{
		Key:      "smartSearch.frameIntervalSec",
		Type:     KindInt,
		Label:    "Video Frame Interval",
		Group:    "Smart search",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.SmartSearch.FrameIntervalSec },
		Set:      func(cfg *config.Config, v any) error { cfg.SmartSearch.FrameIntervalSec = v.(int); return nil },
		Validate: positiveInt,
		Editable: true,
		Doc:      "Seconds between sampled video frames. Changing it re-embeds existing videos in the background; their old vectors keep answering searches until then.",
	},
	{
		Key:      "smartSearch.maxFramesPerClip",
		Type:     KindInt,
		Label:    "Max Frames per Clip",
		Group:    "Smart search",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.SmartSearch.MaxFramesPerClip },
		Set:      func(cfg *config.Config, v any) error { cfg.SmartSearch.MaxFramesPerClip = v.(int); return nil },
		Validate: positiveInt,
		Editable: true,
		Doc:      "Upper bound on frames sampled from one video; longer clips are sampled evenly. Changing it re-embeds existing videos in the background; their old vectors keep answering searches until then.",
	},
	{
		Key:      "smartSearch.concurrency",
		Type:     KindInt,
		Label:    "Concurrency",
		Group:    "Smart search",
		Apply:    ApplyRestart,
		Get:      func(cfg *config.Config) any { return cfg.SmartSearch.Concurrency },
		Set:      func(cfg *config.Config, v any) error { cfg.SmartSearch.Concurrency = v.(int); return nil },
		Validate: positiveInt,
		Editable: true,
		Doc:      "Assets sampled and encoded at once.",
	},
}

var graphFields = []Field{
	{
		Key:      "graph.clipLineage.enabled",
		Type:     KindBool,
		Label:    "Propose Lineage from Visual Similarity",
		Group:    "Metadata & lineage",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Graph.ClipLineage.Enabled },
		Set:      func(cfg *config.Config, v any) error { cfg.Graph.ClipLineage.Enabled = v.(bool); return nil },
		Editable: true,
		Doc:      "For an export no filename, XMP or camera-time rule could link, propose the visually most similar earlier masters by their smart-search CLIP vectors. Needs smart search on. Off by default; every proposal lands in the review queue and is never auto-accepted.",
	},
	{
		Key:      "graph.clipLineage.minScore",
		Type:     KindInt,
		Label:    "Minimum Visual Similarity",
		Group:    "Metadata & lineage",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Graph.ClipLineage.MinScore },
		Set:      func(cfg *config.Config, v any) error { cfg.Graph.ClipLineage.MinScore = v.(int); return nil },
		Validate: percentInt,
		Editable: true,
		Doc:      "Minimum best frame-to-frame similarity in percent (1-99, default 90) for a master to be proposed. Lower values propose more, weaker matches.",
	},
	{
		Key:      "graph.clipLineage.maxCandidates",
		Type:     KindInt,
		Label:    "Max Proposed Masters",
		Group:    "Metadata & lineage",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Graph.ClipLineage.MaxCandidates },
		Set:      func(cfg *config.Config, v any) error { cfg.Graph.ClipLineage.MaxCandidates = v.(int); return nil },
		Validate: clipCandidatesInt,
		Editable: true,
		Doc:      "Most masters proposed for one export (1-20, default 5), best match first.",
	},
}

func clipCandidatesInt(v any) error {
	n, ok := v.(int)
	if !ok || n < 1 || n > 20 {
		return fmt.Errorf("must be between 1 and 20")
	}
	return nil
}

var transcribeFields = []Field{
	{
		Key:      "transcribe.enabled",
		Type:     KindBool,
		Label:    "Enable Transcription",
		Group:    "Transcription",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Transcribe.Enabled },
		Set:      func(cfg *config.Config, v any) error { cfg.Transcribe.Enabled = v.(bool); return nil },
		Editable: true,
		Doc:      "Transcribe the spoken word in video and audio files, so q= finds what was said. Off by default; audio is sent only to the engine at transcribe.url.",
	},
	{
		Key:      "transcribe.url",
		Type:     KindString,
		Label:    "Transcription Engine URL",
		Group:    "Transcription",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Transcribe.URL },
		Set:      func(cfg *config.Config, v any) error { cfg.Transcribe.URL = v.(string); return nil },
		Validate: validateTranscribeURL,
		Editable: true,
		Doc:      "Base URL of an OpenAI-compatible transcription service, e.g. http://branchdam-whisper:8000 (the compose `transcribe` profile). It has no authentication and receives audio of your footage: keep it on the internal network.",
	},
	{
		Key:      "transcribe.model",
		Type:     KindString,
		Label:    "Model",
		Group:    "Transcription",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Transcribe.Model },
		Set:      func(cfg *config.Config, v any) error { cfg.Transcribe.Model = v.(string); return nil },
		Validate: validateTranscribeModel,
		Editable: true,
		Doc:      "Engine model name. Systran/faster-whisper-large-v3-turbo (default) is multilingual with automatic language detection; changing it re-transcribes every asset.",
	},
	{
		Key:      "transcribe.language",
		Type:     KindString,
		Label:    "Language Hint",
		Group:    "Transcription",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Transcribe.Language },
		Set:      func(cfg *config.Config, v any) error { cfg.Transcribe.Language = v.(string); return nil },
		Validate: validateTranscribeLanguage,
		Editable: true,
		Doc:      "Optional language hint: an ISO 639-1 code such as de or en. auto (the default) lets the engine detect each clip's language.",
	},
	{
		Key:      "transcribe.maxDurationMin",
		Type:     KindInt,
		Label:    "Maximum Clip Length (minutes)",
		Group:    "Transcription",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Transcribe.MaxDurationMin },
		Set:      func(cfg *config.Config, v any) error { cfg.Transcribe.MaxDurationMin = v.(int); return nil },
		Validate: positiveInt,
		Editable: true,
		Doc:      "Clips longer than this are skipped rather than transcribed, so a long interview recording does not occupy the engine for hours. Raising it re-queues the clips that were skipped for length.",
	},
	{
		Key:      "transcribe.concurrency",
		Type:     KindInt,
		Label:    "Concurrency",
		Group:    "Transcription",
		Apply:    ApplyRestart,
		Get:      func(cfg *config.Config) any { return cfg.Transcribe.Concurrency },
		Set:      func(cfg *config.Config, v any) error { cfg.Transcribe.Concurrency = v.(int); return nil },
		Validate: positiveInt,
		Editable: true,
		Doc:      "Assets decoded and transcribed at once. Applies on restart.",
	},
	{
		Key:      "transcribe.wordTimestamps",
		Type:     KindBool,
		Label:    "Word Timestamps",
		Group:    "Transcription",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Transcribe.WordTimestamps },
		Set:      func(cfg *config.Config, v any) error { cfg.Transcribe.WordTimestamps = v.(bool); return nil },
		Editable: true,
		Doc:      "Ask the engine for the time of every spoken word, so an agent can cut on a sentence (get_transcript with words=true). The engine must support timestamp_granularities; one without it still works, just without words. Turning it on re-transcribes finished transcripts once; turning it off keeps the stored words. The same audio is sent as before.",
	},
}

// llmFields is the opt-in server-side LLM (docs/llm.md). Every field is
// live: the summary worker and the status/test routes read the effective
// config on each pass and call.
var llmFields = []Field{
	{
		Key:      "llm.enabled",
		Type:     KindBool,
		Label:    "Enable LLM",
		Group:    "LLM",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.LLM.Enabled },
		Set:      func(cfg *config.Config, v any) error { cfg.LLM.Enabled = v.(bool); return nil },
		Editable: true,
		Doc:      "Allow the server to call the language model at llm.baseUrl. Off by default; each use (such as transcript summaries) has its own switch as well. Sent: transcript text with segment times and the file name. Never sent: paths, face or CLIP vectors, file bytes, credentials or accounts (docs/llm.md).",
	},
	{
		Key:             "llm.baseUrl",
		Type:            KindString,
		Label:           "LLM Endpoint URL",
		Group:           "LLM",
		Apply:           ApplyLive,
		Get:             func(cfg *config.Config) any { return cfg.LLM.BaseURL },
		Set:             func(cfg *config.Config, v any) error { cfg.LLM.BaseURL = v.(string); return nil },
		Validate:        validateTranscribeURL,
		Editable:        true,
		EmptyMeansUnset: true,
		Doc:             "Base URL of an OpenAI-compatible chat-completions server, e.g. http://ollama:11434 (a trailing /v1 is fine). Prefer a server on your own network; a public host receives your transcripts. While an API key is stored, revert the key before changing this URL, then enter it again.",
	},
	{
		Key:      "llm.model",
		Type:     KindString,
		Label:    "LLM Model",
		Group:    "LLM",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.LLM.Model },
		Set:      func(cfg *config.Config, v any) error { cfg.LLM.Model = v.(string); return nil },
		Validate: validateLLMModel,
		Editable: true,
		Doc:      "Chat model name as the server knows it, e.g. qwen2.5:7b on Ollama. Changing it regenerates summaries.",
	},
	{
		Key:      "llm.apiKey",
		Type:     KindString,
		Label:    "LLM API Key",
		Group:    "LLM",
		Secret:   true,
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.LLM.APIKey },
		Set:      func(cfg *config.Config, v any) error { cfg.LLM.APIKey = v.(string); return nil },
		Editable: true,
		Doc:      "Optional bearer token for the endpoint; local servers need none. Stored encrypted and never shown again.",
	},
	{
		Key:      "llm.summaries.enabled",
		Type:     KindBool,
		Label:    "Transcript Summaries",
		Group:    "LLM",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.LLM.Summaries.Enabled },
		Set:      func(cfg *config.Config, v any) error { cfg.LLM.Summaries.Enabled = v.(bool); return nil },
		Editable: true,
		Doc:      "Write a generated summary and chapters for each transcript (needs Enable LLM). Off by default.",
	},
	{
		Key:   "llm.summaries.concurrency",
		Type:  KindInt,
		Label: "Summary concurrency",
		Group: "LLM",
		Apply: ApplyLive,
		Get: func(cfg *config.Config) any {
			if cfg.LLM.Summaries.Concurrency < 1 {
				return 1
			}
			return cfg.LLM.Summaries.Concurrency
		},
		Set:      func(cfg *config.Config, v any) error { cfg.LLM.Summaries.Concurrency = v.(int); return nil },
		Validate: summaryConcurrency,
		Editable: true,
		Doc:      "Summary requests sent to the LLM endpoint at once. Raise it only if the server runs several requests in parallel (for example LM Studio's parallel slots or a queueing proxy); 1 sends one at a time.",
	},
}

// validateLLMModel accepts an empty model (unset) or a model name without
// whitespace, such as qwen2.5:7b or meta-llama/Llama-3.1-8B-Instruct.
func validateLLMModel(v any) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("must be a string")
	}
	if s == "" {
		return nil
	}
	if len(s) > 200 || strings.ContainsAny(s, "\\ \t\r\n") {
		return fmt.Errorf("must be a model name without spaces or backslashes, e.g. qwen2.5:7b")
	}
	return nil
}

var ocrFields = []Field{
	{
		Key:      "ocr.enabled",
		Type:     KindBool,
		Label:    "Enable OCR",
		Group:    "OCR",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.OCR.Enabled },
		Set:      func(cfg *config.Config, v any) error { cfg.OCR.Enabled = v.(bool); return nil },
		Editable: true,
		Doc:      "Recognise slates, signs and on-screen text so q= finds it. Off by default; sampled frames are sent only to the engine at ocr.url.",
	},
	{
		Key:      "ocr.url",
		Type:     KindString,
		Label:    "OCR Engine URL",
		Group:    "OCR",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.OCR.URL },
		Set:      func(cfg *config.Config, v any) error { cfg.OCR.URL = v.(string); return nil },
		Validate: validateOcrURL,
		Editable: true,
		Doc:      "Base URL of a PaddleOCR serving endpoint, e.g. http://branchdam-ocr:8080 (the compose `ocr` profile). It has no authentication and receives frames of your footage: keep it on the internal network.",
	},
	{
		Key:      "ocr.minConfidence",
		Type:     KindInt,
		Label:    "Minimum Confidence (%)",
		Group:    "OCR",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.OCR.MinConfidencePercent },
		Set:      func(cfg *config.Config, v any) error { cfg.OCR.MinConfidencePercent = v.(int); return nil },
		Validate: percentInt,
		Editable: true,
		Doc:      "Recognised lines below this confidence (1-99, default 60) are dropped. Lowering it re-scans assets that found no text above the previous threshold.",
	},
	{
		Key:      "ocr.maxFramesPerClip",
		Type:     KindInt,
		Label:    "Maximum Frames per Clip",
		Group:    "OCR",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.OCR.MaxFramesPerClip },
		Set:      func(cfg *config.Config, v any) error { cfg.OCR.MaxFramesPerClip = v.(int); return nil },
		Validate: ocrFramesInt,
		Editable: true,
		Doc:      "Frames sampled from one video (1-200, default 20): the first five seconds densely for slates, then every thirty seconds. Raising it re-scans skipped clips.",
	},
}

func validateOcrURL(v any) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("must be a string")
	}
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return immich.ValidateAPIURL(s)
}

func ocrFramesInt(v any) error {
	n, ok := v.(int)
	if !ok || n < 1 || n > 200 {
		return fmt.Errorf("must be between 1 and 200")
	}
	return nil
}

// validateTranscribeModel accepts a Hugging Face-style engine model id such
// as Systran/faster-whisper-large-v3-turbo. Unlike the CLIP model name in
// validateFacesModel, a slash is required in practice, so it is allowed;
// whitespace and backslashes are not.
func validateTranscribeModel(v any) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("must be a string")
	}
	if s == "" || len(s) > 200 || s != strings.TrimSpace(s) || strings.ContainsAny(s, "\\ \t\r\n") {
		return fmt.Errorf("must be a model name without spaces or backslashes, e.g. Systran/faster-whisper-large-v3-turbo")
	}
	return nil
}

func validateTranscribeURL(v any) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("must be a string")
	}
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return immich.ValidateAPIURL(s)
}

func validateTranscribeLanguage(v any) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("must be a string")
	}
	s = strings.TrimSpace(s)
	if s == "" || strings.EqualFold(s, "auto") {
		return nil
	}
	if len(s) > 16 {
		return fmt.Errorf("must be a language code or auto")
	}
	for _, r := range s {
		if r != '-' && (r < 'a' || r > 'z') {
			return fmt.Errorf("must be a lowercase language code such as de or en, or auto")
		}
	}
	return nil
}

func validateFacesMLURL(v any) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("must be a string")
	}
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return immich.ValidateAPIURL(s)
}

func validateFacesModel(v any) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("must be a string")
	}
	if s == "" || len(s) > 64 || strings.ContainsAny(s, "/\\ \t\n") {
		return fmt.Errorf("must be a model name without separators or spaces")
	}
	return nil
}

func percentInt(v any) error {
	n, ok := v.(int)
	if !ok || n < 1 || n > 99 {
		return fmt.Errorf("must be between 1 and 99")
	}
	return nil
}

var mapFields = []Field{
	{
		Key:      "map.enabled",
		Type:     KindBool,
		Label:    "Enable Map View",
		Group:    "Map",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Map.Enabled },
		Set:      func(cfg *config.Config, v any) error { cfg.Map.Enabled = v.(bool); return nil },
		Editable: true,
		Doc:      "Show the Map view in the web UI and permit the configured tile host in Content-Security-Policy.",
	},
	{
		Key:      "map.tileUrl",
		Type:     KindString,
		Label:    "Tile URL",
		Group:    "Map",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Map.TileURL },
		Set:      func(cfg *config.Config, v any) error { cfg.Map.TileURL = v.(string); return nil },
		Validate: validateMapTileURL,
		Editable: true,
		Doc:      "HTTPS raster tile URL template containing {z}, {x}, and {y} placeholders. The host may contain {s} for a tile subdomain (a to d), e.g. https://{s}.basemaps.cartocdn.com/light_all/{z}/{x}/{y}.png.",
	},
	{
		Key:      "map.tileUrlDark",
		Type:     KindString,
		Label:    "Dark theme tile URL",
		Group:    "Map",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Map.TileURLDark },
		Set:      func(cfg *config.Config, v any) error { cfg.Map.TileURLDark = v.(string); return nil },
		Validate: validateMapTileURLDark,
		Editable: true,
		Doc:      "Optional tile URL template used instead of the Tile URL while the web UI is in dark theme. Same format as the Tile URL; leave empty to use the Tile URL in both themes.",
	},
	{
		Key:      "map.renderer",
		Type:     KindString,
		Label:    "Map renderer",
		Group:    "Map",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Map.Renderer },
		Set:      func(cfg *config.Config, v any) error { cfg.Map.Renderer = v.(string); return nil },
		Validate: oneOf("raster", "vector", "mapbox"),
		Editable: true,
		Doc:      "`vector` draws the Map page, the flight path and the location maps with MapLibre GL (tilted 3D buildings) from the style below; `mapbox` does the same with Mapbox GL, a public access token and a mapbox:// style. Browsers without WebGL, and `mapbox` without a token, fall back to raster.",
	},
	{
		Key:      "map.styleUrl",
		Type:     KindString,
		Label:    "Vector style URL",
		Group:    "Map",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Map.StyleURL },
		Set:      func(cfg *config.Config, v any) error { cfg.Map.StyleURL = v.(string); return nil },
		Validate: validateMapStyleURL,
		Editable: true,
		Doc:      "HTTPS URL of a MapLibre style JSON used by the vector renderer, e.g. https://tiles.openfreemap.org/styles/liberty (no token needed). Its origin is allowed in Content-Security-Policy connect-src and img-src.",
	},
	{
		Key:      "map.terrainUrl",
		Type:     KindString,
		Label:    "Terrain tile URL",
		Group:    "Map",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Map.TerrainURL },
		Set:      func(cfg *config.Config, v any) error { cfg.Map.TerrainURL = v.(string); return nil },
		Validate: validateMapTerrainURL,
		Editable: true,
		Doc:      "HTTPS raster-DEM tile URL template in Terrarium encoding, with {z}, {x} and {y} placeholders, e.g. https://s3.amazonaws.com/elevation-tiles-prod/terrarium/{z}/{x}/{y}.png (free, no key). With the vector renderer, the 3D toggle draws hills and mountains as relief and a drone flight path at its real height. Leave empty to turn terrain off. Its origin is allowed in Content-Security-Policy connect-src and img-src.",
	},
	{
		Key:      "map.mapboxToken",
		Type:     KindString,
		Label:    "Mapbox access token",
		Group:    "Map",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Map.MapboxToken },
		Set:      func(cfg *config.Config, v any) error { cfg.Map.MapboxToken = v.(string); return nil },
		Validate: validateMapboxToken,
		Editable: true,
		Doc:      "Public Mapbox access token (pk.…) for the `mapbox` renderer, from mapbox.com → Access tokens; limit it to this site's URL in your Mapbox account. It is sent to every browser, so a secret token (sk.…) is refused. Empty: the `mapbox` renderer falls back to the raster map.",
	},
	{
		Key:      "map.mapboxStyleUrl",
		Type:     KindString,
		Label:    "Mapbox style URL",
		Group:    "Map",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Map.MapboxStyleURL },
		Set:      func(cfg *config.Config, v any) error { cfg.Map.MapboxStyleURL = v.(string); return nil },
		Validate: validateMapboxStyleURL,
		Editable: true,
		Doc:      "Mapbox style for the `mapbox` renderer as mapbox://styles/USER/ID, e.g. mapbox://styles/mapbox/standard (3D landmark buildings) or mapbox://styles/mapbox/outdoors-v12.",
	},
	{
		Key:      "map.threeD",
		Type:     KindBool,
		Label:    "3D buildings & terrain",
		Group:    "Map",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Map.ThreeD },
		Set:      func(cfg *config.Config, v any) error { cfg.Map.ThreeD = v.(bool); return nil },
		Editable: true,
		Doc:      "Show the \"3D\" tilt button on the vector maps (Map page, flight path, location maps). Off keeps them flat: no tilt and no terrain tiles are requested. Has no effect with the raster renderer.",
	},
	{
		Key:      "map.attribution",
		Type:     KindString,
		Label:    "Attribution",
		Group:    "Map",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Map.Attribution },
		Set:      func(cfg *config.Config, v any) error { cfg.Map.Attribution = v.(string); return nil },
		Editable: true,
		Doc:      "Attribution text displayed on the map.",
	},
}

var (
	mapboxTokenRE    = regexp.MustCompile(`^pk\.[A-Za-z0-9_.-]+$`)
	mapboxStyleURLRE = regexp.MustCompile(`^mapbox://styles/[A-Za-z0-9_-]+/[A-Za-z0-9_-]+$`)
)

// validateMapboxToken accepts "" (unset) or a public pk. token. The token is
// sent to every browser, so a secret sk. token is refused by name.
func validateMapboxToken(v any) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("must be a string")
	}
	if s == "" {
		return nil
	}
	if strings.HasPrefix(s, "sk.") {
		return errors.New("Use a public token (pk.…); a secret token would be exposed to every browser.") //nolint:staticcheck // the message is the user-facing copy
	}
	if !mapboxTokenRE.MatchString(s) {
		return fmt.Errorf("must be a public Mapbox token starting with pk. and containing no whitespace")
	}
	return nil
}

// validateMapboxStyleURL accepts only mapbox://styles/USER/ID.
func validateMapboxStyleURL(v any) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("must be a string")
	}
	if !mapboxStyleURLRE.MatchString(s) {
		return fmt.Errorf("must look like mapbox://styles/USER/ID")
	}
	return nil
}

func validateMapTileURL(v any) error { return validateTileTemplate(v, false) }

// validateMapTileURLDark is validateMapTileURL that also accepts "" (unset).
func validateMapTileURLDark(v any) error { return validateTileTemplate(v, true) }

// validateMapTerrainURL accepts "" (terrain off) or an https:// tile template
// with {z}, {x} and {y} and no other placeholder (not even a host {s}: the
// CSP names one origin).
func validateMapTerrainURL(v any) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("must be a string")
	}
	if s == "" {
		return nil
	}
	if strings.Contains(s, "{s}") {
		return fmt.Errorf("unsupported placeholder {s} (only {z}, {x} and {y} are allowed)")
	}
	return validateTileTemplate(s, false)
}

// validateMapStyleURL accepts an https:// URL with a host and no whitespace
// or semicolons (the origin goes into the Content-Security-Policy).
func validateMapStyleURL(v any) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("must be a string")
	}
	if strings.ContainsAny(s, " \t\r\n;") {
		return fmt.Errorf("must not contain whitespace or semicolons")
	}
	if !strings.HasPrefix(s, "https://") {
		return fmt.Errorf("must start with https://")
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return fmt.Errorf("must be a valid https:// URL with a host")
	}
	return nil
}

func validateTileTemplate(v any, allowEmpty bool) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("must be a string")
	}
	if allowEmpty && s == "" {
		return nil
	}
	if strings.ContainsAny(s, " \t\r\n;") {
		return fmt.Errorf("must not contain whitespace or semicolons")
	}
	if !strings.HasPrefix(s, "https://") {
		return fmt.Errorf("must start with https://")
	}
	// The authority of the template, up to the path, query or fragment.
	hostEnd := len(s)
	if i := strings.IndexAny(s[len("https://"):], "/?#"); i >= 0 {
		hostEnd = len("https://") + i
	}
	host := s[len("https://"):hostEnd]
	// The host may carry {s} (tile subdomain) and nothing else templated:
	// the CSP expands {s} to a fixed set of origins.
	if strings.ContainsAny(strings.ReplaceAll(host, "{s}", ""), "{}") {
		return fmt.Errorf("host may only contain the {s} placeholder")
	}
	// net/url rejects "{" in a host, so parse with {s} filled in.
	u, err := url.Parse(strings.ReplaceAll(s, "{s}", "a"))
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return fmt.Errorf("must be a valid https:// URL with a host")
	}
	for _, ph := range []string{"{z}", "{x}", "{y}"} {
		if !strings.Contains(s, ph) {
			return fmt.Errorf("must contain %s placeholder", ph)
		}
	}
	// Reject any {...} placeholder other than {z}, {x}, {y} and a host {s}
	// ({r} and a path {s} have no CSP host to expand to).
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '{':
			end := strings.IndexByte(s[i:], '}')
			if end < 0 {
				return fmt.Errorf("unclosed placeholder")
			}
			ph := s[i : i+end+1]
			switch {
			case ph == "{z}", ph == "{x}", ph == "{y}":
			case ph == "{s}" && i < hostEnd:
			default:
				return fmt.Errorf("unsupported placeholder %s (only {z}, {x}, {y} and {s} in the host are allowed)", ph)
			}
			i += end
		case '}':
			return fmt.Errorf("unmatched '}' in URL")
		}
	}
	return nil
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

// Fields returns every registered field, in registration order.
func Fields() []Field {
	groups := [][]Field{immichFields, serverFields, workersFields, thumbnailsFields, pruningFields, ingestFields, trashFields, metadataFields, mapFields, assetListFields, facesFields, smartSearchFields, graphFields, transcribeFields, llmFields, ocrFields, httpFields, agentFields, authzFields, pathRewriteFields}
	n := 0
	for _, g := range groups {
		n += len(g)
	}
	out := make([]Field, 0, n)
	for _, g := range groups {
		out = append(out, g...)
	}
	return out
}

// Lookup returns the field registered under key, or false if none is.
func Lookup(key string) (Field, bool) {
	for _, f := range Fields() {
		if f.Key == key {
			return f, true
		}
	}
	return Field{}, false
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
