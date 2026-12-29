// Package config loads branchDAM's YAML configuration file, expanding
// ${VAR} references against the process environment.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/decodebudget"
	"github.com/s3ntin3l8/branchdam/internal/naming"
	"github.com/s3ntin3l8/branchdam/internal/tz"
)

var envVarRe = regexp.MustCompile(`\$\{([^}]+)\}`)
var unresolvedVarRe = regexp.MustCompile(`\$\{[^}]+\}`)

func validateStorageLocations(cfg Config) error {
	for _, loc := range cfg.StorageLocations {
		if loc.RootPath == "" {
			return fmt.Errorf("storage location %q: rootPath must not be empty", loc.Name)
		}
		if !filepath.IsAbs(loc.RootPath) {
			return fmt.Errorf("storage location %q: rootPath %q must be an absolute path", loc.Name, loc.RootPath)
		}
		switch loc.WriteSidecars {
		case "", WriteSidecarsOff, WriteSidecarsCreate, WriteSidecarsMerge:
		default:
			return fmt.Errorf("storage location %q: writeSidecars %q must be one of off, create, merge", loc.Name, loc.WriteSidecars)
		}
		if loc.MaxConcurrentReads < 0 {
			return fmt.Errorf("storage location %q: maxConcurrentReads %d must not be negative (0 means unlimited)", loc.Name, loc.MaxConcurrentReads)
		}
	}
	return validateInbox(cfg.StorageLocations)
}

// validateInbox allows at most one inbox location. It must be writable (a
// filed file is removed from it), on TIER1_LOCAL_SCRATCH, and must not share
// a directory tree with another location: a scan of that location would turn
// inbox files into nodes.
func validateInbox(locations []StorageLocation) error {
	inbox := -1
	for i, loc := range locations {
		if !loc.Inbox {
			continue
		}
		if inbox >= 0 {
			return fmt.Errorf("storage locations %q and %q: only one location may set inbox: true", locations[inbox].Name, loc.Name)
		}
		inbox = i
		if loc.ReadOnly || loc.IsVirtual() {
			return fmt.Errorf("storage location %q: the inbox must be writable (not readOnly, not virtual)", loc.Name)
		}
		if loc.Tier != "TIER1_LOCAL_SCRATCH" {
			return fmt.Errorf("storage location %q: the inbox must have tier TIER1_LOCAL_SCRATCH, not %q", loc.Name, loc.Tier)
		}
	}
	if inbox < 0 {
		return nil
	}
	root := filepath.Clean(locations[inbox].RootPath)
	for i, loc := range locations {
		if i == inbox {
			continue
		}
		if other := filepath.Clean(loc.RootPath); pathContains(root, other) || pathContains(other, root) {
			return fmt.Errorf("storage location %q: the inbox rootPath %q must not overlap storage location %q (%q)",
				locations[inbox].Name, root, loc.Name, other)
		}
	}
	return nil
}

// pathContains reports whether path is dir or lies under it. Both are clean
// absolute paths.
func pathContains(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(rel)
}

// validateIngestWorkers rejects a negative ingest worker count instead of
// letting IngestHashWorkers/IngestProbeWorkers quietly read it as "auto" --
// an operator who typed a negative meant something, and silently ignoring it
// is the same class of mistake validatePruneConfig exists to catch.
func validateIngestWorkers(cfg Config) error {
	if cfg.Ingest.HashWorkers < 0 {
		return fmt.Errorf("ingest.hashWorkers %d must not be negative (0 means auto)", cfg.Ingest.HashWorkers)
	}
	if cfg.Ingest.ProbeWorkers < 0 {
		return fmt.Errorf("ingest.probeWorkers %d must not be negative (0 means auto)", cfg.Ingest.ProbeWorkers)
	}
	return nil
}

// The accepted logFormat values.
const (
	LogFormatText = "text"
	LogFormatJSON = "json"
)

func validateLogFormat(cfg Config) error {
	switch cfg.LogFormat {
	case "", LogFormatText, LogFormatJSON:
		return nil
	}
	return fmt.Errorf("logFormat %q is not valid: must be %q or %q (empty means %q)",
		cfg.LogFormat, LogFormatText, LogFormatJSON, LogFormatText)
}

// validateAuthMode rejects an auth.mode the server doesn't recognise. An
// unknown value used to fall through main's mode switch and boot
// forward-only, silently: a typo such as "Both" or "lcoal" left local
// login switched off with nothing in the log saying why.
func validateAuthMode(cfg Config) error {
	// Empty is accepted and means forward, the first of auth.ValidAuthModes.
	if cfg.Auth.Mode == "" || auth.AuthMode(cfg.Auth.Mode).Valid() {
		return nil
	}
	modes := auth.ValidAuthModes()
	names := make([]string, len(modes))
	for i, m := range modes {
		names[i] = strconv.Quote(string(m))
	}
	return fmt.Errorf("auth.mode %q is not valid: must be one of %s (empty means %q)",
		cfg.Auth.Mode, strings.Join(names, ", "), modes[0])
}

func validateSecretExpansion(cfg Config) error {
	sensitiveFields := []struct {
		path string
		val  string
	}{
		{"immich.apiKey", cfg.Immich.APIKey},
	}
	var unresolved []string
	for _, f := range sensitiveFields {
		if unresolvedVarRe.MatchString(f.val) {
			unresolved = append(unresolved, f.path)
		}
	}
	if len(unresolved) > 0 {
		return fmt.Errorf("unresolved environment variables in security-sensitive fields: %s — either set the corresponding environment variables or remove the ${VAR} references",
			strings.Join(unresolved, ", "))
	}
	return nil
}

// Config is branchDAM's top-level configuration.
//
// Only ListenAddr, LogLevel, Database and HTTP are consumed in increment 1's
// early PRs (PR 0's /healthz). StorageLocations, Workers and Agent are
// defined now so the schema (PR 1), storage.Guard (PR 2), the worker pool
// (PR 4) and auth (PR 8) don't force a config shape change later — see
// docs/schema.md fix #1 for why StorageLocation.Tier's values matter.
type Config struct {
	ListenAddr string `yaml:"listenAddr"`
	LogLevel   string `yaml:"logLevel"`
	// LogFormat is "text" (default) or "json". Restart to change.
	LogFormat string   `yaml:"logFormat"`
	Database  Database `yaml:"database"`
	HTTP      HTTP     `yaml:"http"`
	Workers   Workers  `yaml:"workers"`
	Clock     Clock    `yaml:"clock"`
	Agent     Agent    `yaml:"agent"`
	Authz     Authz    `yaml:"authz"`
	Auth      Auth     `yaml:"auth"`
	Admin     Admin    `yaml:"admin"`
	Immich    Immich   `yaml:"immich"`
	Publish   Publish  `yaml:"-"`

	StorageLocations []StorageLocation `yaml:"storageLocations"`

	// PathRewrites maps host path prefixes to container path prefixes (PR 44/45).
	PathRewrites []PathRewrite `yaml:"pathRewrites"`

	// CameraClockOffsets corrects recorded capture times (by camera serial,
	// or by model for assets without a serial).
	CameraClockOffsets []CameraClockOffset `yaml:"cameraClockOffsets"`

	// CameraTimezones names the IANA zone a camera's zone-less capture times
	// are in (keyed by camera_serial, falling back to camera_model). It is
	// the second step of the capture-zone order, after the node's own GPS.
	CameraTimezones []CameraTimezone `yaml:"cameraTimezones"`

	// CameraNames maps the model name a file reports to the one name its
	// camera is stored and shown under (internal/cameramodel), on top of the
	// built-in DJI defaults. A name equal to its camera switches a default off.
	CameraNames []CameraName `yaml:"cameraNames"`

	Thumbnails Thumbnails `yaml:"thumbnails"`
	Pruning    Pruning    `yaml:"pruning"`
	Ingest     Ingest     `yaml:"ingest"`
	Trash      Trash      `yaml:"trash"`
	Retire     Retire     `yaml:"retire"`
	Metadata   Metadata   `yaml:"metadata"`
	Map        Map        `yaml:"map"`
	AssetList  AssetList  `yaml:"assetList"`
	Faces      Faces      `yaml:"faces"`
	// SmartSearch configures semantic search over footage (docs/smart-search.md).
	SmartSearch SmartSearch `yaml:"smartSearch"`
	// Transcribe configures spoken-word transcription (docs/transcription.md).
	Transcribe Transcribe `yaml:"transcribe"`
	// LLM configures the opt-in server-side language model (docs/llm.md).
	LLM LLM `yaml:"llm"`
	// OCR configures on-screen text recognition (docs/ocr.md).
	OCR OCR `yaml:"ocr"`
	MCP MCP `yaml:"mcp"`
	// Graph configures lineage resolution beyond the deterministic tiers.
	Graph Graph `yaml:"graph"`
}

// Graph configures lineage resolution (internal/graph).
type Graph struct {
	// ClipLineage proposes lineage edges from smart search's CLIP vectors.
	ClipLineage ClipLineage `yaml:"clipLineage"`
}

// ClipLineage configures CLIP-assisted lineage proposals
// (graph.ClipSimilarityResolver, docs/smart-search.md). Off by default.
// Proposals always land in the review queue: their confidence is capped
// below auto-accept, so none ever authorises a prune unconfirmed.
type ClipLineage struct {
	// Enabled turns the proposals on (default false). They also need
	// smart search on, which produces the vectors.
	Enabled bool `yaml:"enabled"`
	// MinScore is the minimum best frame-to-frame cosine similarity, in
	// percent (1-99, default 90), for a master to be proposed.
	MinScore int `yaml:"minScore"`
	// MaxCandidates is the most masters proposed for one export (1-20,
	// default 5).
	MaxCandidates int `yaml:"maxCandidates"`
}

// SmartSearch configures semantic ("smart") search (internal/smartsearch,
// docs/smart-search.md). Off by default. Frames and text queries are
// encoded by the same immich-machine-learning service as faces, at
// Faces.MLURL; the vectors stay on this server.
type SmartSearch struct {
	// Enabled turns the CLIP worker and the asset list's smart parameter
	// on (default false).
	Enabled bool `yaml:"enabled"`
	// Model is the CLIP model the service runs (default ViT-B-32__openai,
	// English only; XLM-Roberta-Large-Vit-B-16Plus is multilingual).
	// Changing it re-indexes everything.
	Model string `yaml:"model"`
	// MinScorePercent is the minimum text-to-frame cosine similarity, in
	// percent (1-99, default 18), for an asset to match.
	MinScorePercent int `yaml:"minScorePercent"`
	// MaxResults caps the matches of one smart search (default 2000).
	MaxResults int `yaml:"maxResults"`
	// FrameIntervalSec is the spacing of sampled video frames (default 5). Changing it re-embeds videos.
	FrameIntervalSec int `yaml:"frameIntervalSec"`
	// MaxFramesPerClip caps the frames sampled from one video (default 360). Changing it re-embeds videos.
	MaxFramesPerClip int `yaml:"maxFramesPerClip"`
	// Concurrency is how many assets are sampled and encoded at once
	// (default 1).
	Concurrency int `yaml:"concurrency"`
}

// Transcribe configures spoken-word transcription (internal/transcribe,
// docs/transcription.md). Off by default. Audio is decoded locally and sent
// to an OpenAI-compatible engine at URL, which has no authentication and
// receives the owner's footage, so it must stay on the private network.
type Transcribe struct {
	// Enabled turns the transcription worker on (default false).
	Enabled bool `yaml:"enabled"`
	// URL is the base URL of an OpenAI-compatible transcription service,
	// e.g. http://branchdam-whisper:8000.
	URL string `yaml:"url"`
	// Model is the engine's model name (default
	// Systran/faster-whisper-large-v3-turbo): multilingual, with automatic
	// language detection.
	Model string `yaml:"model"`
	// Language hints the engine (e.g. "de" or "en"); empty or "auto" lets
	// it detect the language of each clip.
	Language string `yaml:"language"`
	// Languages restricts transcription to these ISO 639-1 codes (e.g.
	// ["de", "en"]). Empty allows any language. Has no effect when
	// Language is a fixed code instead of "auto". The first entry is the
	// main language used when re-asking the engine.
	Languages []string `yaml:"languages"`
	// MaxDurationMin skips clips longer than this many minutes (default
	// 120).
	MaxDurationMin int `yaml:"maxDurationMin"`
	// Concurrency is how many assets are decoded and transcribed at once
	// (default 1).
	Concurrency int `yaml:"concurrency"`
	// WordTimestamps asks the engine for word-level timestamps
	// (timestamp_granularities[]=word) and stores them next to the segments
	// (default false). Turning it on re-transcribes finished transcripts
	// once; turning it off keeps the stored words.
	WordTimestamps bool `yaml:"wordTimestamps"`
	// SpeechFilter asks the engine to skip non-speech with voice activity detection (default true).
	SpeechFilter bool `yaml:"speechFilter"`
}

// LLM configures the opt-in server-side language model (internal/llm,
// internal/summarize, docs/llm.md). Off by default: nothing is sent unless
// Enabled and the feature's own switch are both on. The endpoint is one
// OpenAI-compatible /v1/chat/completions server, local first (Ollama,
// llama.cpp server, vLLM).
type LLM struct {
	// Enabled turns the LLM integration on (default false).
	Enabled bool `yaml:"enabled"`
	// BaseURL is the OpenAI-compatible server, e.g. http://ollama:11434
	// (a trailing /v1 is accepted).
	BaseURL string `yaml:"baseUrl"`
	// Model is the chat model name the server runs, e.g. qwen2.5:7b.
	Model string `yaml:"model"`
	// APIKey is sent as a bearer token when set; local servers need none.
	APIKey string `yaml:"apiKey"`
	// Summaries configures transcript summaries and chapters.
	Summaries LLMSummaries `yaml:"summaries"`
}

// LLMSummaries configures transcript summaries and chapters.
type LLMSummaries struct {
	// Enabled turns the summary worker on (default false); it also needs
	// LLM.Enabled.
	Enabled bool `yaml:"enabled"`
	// Concurrency is how many transcripts are summarised at once (1-8,
	// default 1; missing or 0 means 1). Raise it only for a server that
	// runs several requests in parallel.
	Concurrency int `yaml:"concurrency"`
}

// OCR configures on-screen text recognition (internal/ocr, docs/ocr.md).
// Off by default. Sampled frames are sent to a PaddleOCR serving endpoint at
// URL, which has no authentication and receives frames of the owner's
// footage, so it must stay on the private network.
type OCR struct {
	// Enabled turns the OCR worker on (default false).
	Enabled bool `yaml:"enabled"`
	// URL is the base URL of a PaddleOCR serving endpoint, e.g.
	// http://branchdam-ocr:8080 (the compose `ocr` profile).
	URL string `yaml:"url"`
	// MinConfidencePercent drops recognised lines below this confidence,
	// in percent (1-99, default 60).
	MinConfidencePercent int `yaml:"minConfidence"`
	// MaxFramesPerClip caps the frames sampled from one video (default
	// 20). The first five seconds are sampled densely for slates, then
	// every thirty seconds.
	MaxFramesPerClip int `yaml:"maxFramesPerClip"`
}

// Faces configures face recognition (internal/faces, docs/people.md).
// Off by default: face embeddings are biometric data. Detection runs in
// Immich's machine-learning service at MLURL, which receives sampled frames
// unauthenticated, so it must stay on the internal network.
type Faces struct {
	// Enabled turns the face worker on (default false).
	Enabled bool `yaml:"enabled"`
	// MLURL is the base URL of an immich-machine-learning service, e.g.
	// http://immich-machine-learning:3003.
	MLURL string `yaml:"mlUrl"`
	// Model is the facial-recognition model the service runs (default
	// buffalo_l, Immich's default). Fingerprints of two models are not
	// comparable: the worker scans nothing while another model's data exists.
	Model string `yaml:"model"`
	// MinScorePercent is the minimum detection confidence, 1-99 (default 70).
	MinScorePercent int `yaml:"minScorePercent"`
	// AutoAssignPercent is the cosine similarity, 1-99, at or above which a
	// face is tagged with a named person without review (default 60).
	AutoAssignPercent int `yaml:"autoAssignPercent"`
	// FrameIntervalSec is the spacing of sampled video frames (default 3).
	// Changing it rescans existing videos in the background.
	FrameIntervalSec int `yaml:"frameIntervalSec"`
	// MaxFramesPerClip caps the frames sampled from one video (default 200).
	// Changing it rescans existing videos in the background.
	MaxFramesPerClip int `yaml:"maxFramesPerClip"`
	// FrameMaxPx is the longest edge frames are scaled to before detection
	// (default 1600).
	FrameMaxPx int `yaml:"frameMaxPx"`
	// Concurrency is how many assets are sampled and detected at once
	// (default 1).
	Concurrency int `yaml:"concurrency"`
}

// AssetList holds the web UI's asset list defaults. They apply where the
// link and the browser name nothing (docs/asset-list.md, "Asset list views").
type AssetList struct {
	// DefaultView is "table" (default) or "grid".
	DefaultView string `yaml:"defaultView"`
	// DefaultSections is how the grid is split: "day" (default), "month",
	// "year", "place", "camera" or "none".
	DefaultSections string `yaml:"defaultSections"`
	// DefaultRowHeightPx is the grid's row height, 100-400 in steps of 20
	// (default 180).
	DefaultRowHeightPx int `yaml:"defaultRowHeightPx"`
}

// Map configures the asset location map view in the web UI.
type Map struct {
	// Enabled shows the Map view in the web UI and allows the configured
	// tile host in Content-Security-Policy img-src (default true).
	Enabled bool `yaml:"enabled"`
	// TileURL is the raster tile URL template (default OpenStreetMap).
	TileURL string `yaml:"tileUrl"`
	// TileURLDark is an optional raster tile URL template the SPA uses
	// instead of TileURL while it is in dark theme (default empty: TileURL
	// in both themes). The host may contain {s} like TileURL.
	TileURLDark string `yaml:"tileUrlDark"`
	// Renderer is "raster" (Leaflet, the default), "vector" (MapLibre GL
	// with tilted 3D buildings, drawn from StyleURL) or "mapbox" (Mapbox GL
	// with MapboxToken and MapboxStyleURL); browsers without WebGL fall back
	// to raster.
	Renderer string `yaml:"renderer"`
	// StyleURL is the HTTPS MapLibre style JSON the vector renderer loads
	// (default OpenFreeMap "liberty", no token needed).
	StyleURL string `yaml:"styleUrl"`
	// TerrainURL is the raster-DEM tile URL template (Terrarium encoding)
	// the vector maps draw 3D terrain from while the 3D toggle is on. Empty
	// turns terrain off. Default: the free AWS open elevation tiles.
	TerrainURL string `yaml:"terrainUrl"`
	// MapboxToken is a public Mapbox access token (pk.…) for the "mapbox"
	// renderer; sent to every browser, so never a secret token. Empty: the
	// SPA falls back to the raster map.
	MapboxToken string `yaml:"mapboxToken"`
	// MapboxStyleURL is the mapbox://styles/USER/ID style the "mapbox"
	// renderer loads (default Mapbox Standard).
	MapboxStyleURL string `yaml:"mapboxStyleUrl"`
	// ThreeD turns the vector maps' "3D" button (tilt, terrain, flight
	// paths at their real height) on or off (default true). It has no
	// effect on the raster maps.
	ThreeD bool `yaml:"threeD"`
	// Attribution is the attribution text shown on the map
	// (default "© OpenStreetMap contributors").
	Attribution string `yaml:"attribution"`
}

// Metadata configures EXIF/XMP identity metadata inheritance.
type Metadata struct {
	// AutoInherit enables automated metadata inheritance (EXIF/XMP tags)
	// from winning parent edge to child on edge confirmation or auto-acceptance (default true).
	AutoInherit bool `yaml:"autoInherit"`
	// AutoLocation resolves each asset's GPS point (own EXIF, a DJI
	// telemetry proxy, or its winning parent) to a city, region and
	// country offline, and matches it against named places (default true).
	AutoLocation bool `yaml:"autoLocation"`
	// DefaultTimezone is the IANA zone a zone-less capture time falls back
	// to when neither the node's own GPS nor cameraTimezones names one.
	// Empty means UTC, which is how such a time was always read.
	DefaultTimezone string `yaml:"defaultTimezone"`
}

// MCP configures the in-process Model Context Protocol server.
// Changing it requires a process restart: the HTTP mux mounts /mcp
// once, from the config loaded at startup.
type MCP struct {
	// Enabled mounts the Streamable HTTP MCP server at /mcp.
	// Default false: /mcp stays 404 until an operator turns it on.
	// Clients authenticate with a personal access token. When oauth
	// is set they may also present an OAuth access token. A browser
	// session or forward-auth identity is not accepted on its own.
	Enabled bool `yaml:"enabled"`
	// OAuth is the resource-server half of an Authentik provider.
	// Empty issuer or audience leaves /mcp PAT-only.
	OAuth MCPOAuth `yaml:"oauth"`
}

// MCPOAuth configures JWT checks for /mcp. Issuer is copied from the
// provider's OpenID discovery document. Audience is the public MCP
// URL tokens must be bound to, and the resource value published in
// protected-resource metadata.
type MCPOAuth struct {
	Issuer   string `yaml:"issuer"`
	Audience string `yaml:"audience"`
	// ScopeClaims maps a token claim (Authentik's groups claim, by
	// convention) to claim-value to mcp scopes. Only mcp:read,
	// mcp:review and mcp:enrich are kept.
	ScopeClaims map[string]map[string][]string `yaml:"scopeClaims"`
}

// OAuthConfigured reports whether both issuer and audience are set.
func (m MCP) OAuthConfigured() bool {
	return strings.TrimSpace(m.OAuth.Issuer) != "" && strings.TrimSpace(m.OAuth.Audience) != ""
}

// Trash configures the soft-delete trash buffer and automated retention.
type Trash struct {
	RetentionDays int `yaml:"retentionDays"`
	// RemoveFromDevicesDefault is what a server trash does about the copies
	// on paired devices when the request does not say (removeFromDevices
	// omitted): true queues a removal per device that holds a copy.
	RemoveFromDevicesDefault bool `yaml:"removeFromDevicesDefault"`
}

// Retire configures what the review list does about a new reject and a newly
// used clip (docs/curation.md 8.2). An empty or unknown value means review.
type Retire struct {
	OnReject      string `yaml:"onReject"`
	OnUsedInFinal string `yaml:"onUsedInFinal"`
}

// The values of the Retire keys. OnReject takes ignore, review and trash,
// OnUsedInFinal ignore, review and hide_and_review.
const (
	RetireIgnore        = "ignore"
	RetireReview        = "review"
	RetireTrash         = "trash"
	RetireHideAndReview = "hide_and_review"
)

// Ingest configures server-side ingest, folder naming templates and the
// two-stage ingest worker pools.
type Ingest struct {
	NamingTemplate string `yaml:"namingTemplate"`
	// HashBackfillConcurrency is how many files the background full-hash
	// backfill (internal/hashbackfill, #740) reads at once. Default 1; a
	// value below 1 is treated as 1. Applied at restart.
	HashBackfillConcurrency int `yaml:"hashBackfillConcurrency"`

	// HashWorkers is the goroutine count for the hash stage's worker pool
	// (open + fast_hash + optional full_hash). 0 (default) means auto,
	// falling back to workers.hashWorkers when that legacy key is set, and
	// to DefaultIngestWorkers otherwise.
	HashWorkers int `yaml:"hashWorkers"`

	// ProbeWorkers is the goroutine count for the probe stage's worker pool
	// (exiftool, ffprobe, perceptual hashes), which a hashed file is handed
	// to on a bounded queue. 0 (default) means DefaultIngestWorkers. Kept
	// separate from HashWorkers so a long hash on a NAS never holds a slot a
	// quick probe could have used.
	ProbeWorkers int `yaml:"probeWorkers"`
}

// DefaultIngestWorkers is the default size of each ingest worker stage when
// neither ingest.hashWorkers / ingest.probeWorkers nor the legacy
// workers.hashWorkers is set.
const DefaultIngestWorkers = 4

// IngestHashWorkers resolves the effective hash-stage worker count:
// ingest.hashWorkers if set, else the legacy workers.hashWorkers if set, else
// DefaultIngestWorkers. Non-positive values mean "auto" throughout, so a
// negative cannot silently disable hashing.
func (c Config) IngestHashWorkers() int {
	if c.Ingest.HashWorkers > 0 {
		return c.Ingest.HashWorkers
	}
	if c.Workers.HashWorkers > 0 {
		return c.Workers.HashWorkers
	}
	return DefaultIngestWorkers
}

// IngestProbeWorkers resolves the effective probe-stage worker count:
// ingest.probeWorkers if set, else DefaultIngestWorkers.
func (c Config) IngestProbeWorkers() int {
	if c.Ingest.ProbeWorkers > 0 {
		return c.Ingest.ProbeWorkers
	}
	return DefaultIngestWorkers
}

// Pruning configures the cache pruning engine (internal/prune).
type Pruning struct {
	// Enabled turns the pruning engine on or off (default true).
	Enabled bool `yaml:"enabled"`
}

// Admin configures admin-only knobs that don't fit under Auth
// (PATs, bootstrap, settings-store restart endpoints). Admin routes
// require an admin Principal regardless of which auth chain produced
// it -- see internal/auth/RequireAdmin.
type Admin struct {
	// BootstrapPAT, when non-empty, mints a one-shot admin PAT on
	// startup and writes the plaintext to <dataDir>/bootstrap-pat.txt
	// (mode 0600). The kubeadm-init bootstrap-token pattern: a single
	// operator step at install time mints the credential the operator
	// (or their Ansible tooling) needs to do subsequent unattended
	// admin operations. The minted PAT carries scopes=["*"], so it
	// satisfies every scope-gated admin route.
	//
	// One-shot while the sentinel survives: subsequent starts that
	// find the bootstrap file on disk refuse to mint again. The file's
	// PRESENCE is the only consumed state -- nothing else persists a
	// flag -- so deleting the file and restarting with the env var
	// still set mints a second token. That deletion is the documented
	// re-bootstrap path (docs/admin-pats.md), and an operator who
	// wants the old token dead must also revoke its user_pats row.
	// The security property is narrower than "consumed once": a leaked
	// env var can't mint AGAIN while the sentinel survives, but it can
	// re-mint after the file is deleted. Operators who never want a
	// second token must clear the env var after the first boot.
	//
	// Empty (default) disables the bootstrap entirely: no file is
	// written, no service-account user is created. Operators who
	// don't run unattended tooling don't need it.
	BootstrapPAT string `yaml:"bootstrapPAT"`
}

// Thumbnails configures the JPEG thumbnail cache (internal/thumbs). The
// cache directory lives on the app's own data volume, not inside any
// storage_locations tier -- see internal/thumbs' package doc for why it
// deliberately does not route through storage.Guard.
type Thumbnails struct {
	// Enabled turns the thumbnail worker on or off (default true).
	Enabled bool `yaml:"enabled"`
	// CacheDir is the root directory thumbnails are written under, sharded
	// by node UUID. Must be absolute, same as database.path.
	CacheDir string `yaml:"cacheDir"`
	// MaxEdgePx is the longest-edge target in pixels a thumbnail is scaled
	// to (never upscaled). 0 uses thumbs.DefaultMaxEdgePx.
	MaxEdgePx int `yaml:"maxEdgePx"`
	// Workers is the goroutine count for the thumbnail generation worker.
	// 0 means auto, mirroring Workers.HashWorkers.
	Workers int `yaml:"workers"`
	// IntervalSecs is the polling interval between batches when the
	// pending-thumbnail queue is empty. 0 uses the worker's built-in
	// default, mirroring StorageLocation.SweepIntervalSecs.
	IntervalSecs int `yaml:"intervalSecs"`
	// PreviewClips turns preview clip generation for videos without a proxy
	// on or off (default true). It also needs Enabled.
	PreviewClips bool `yaml:"previewClips"`
	// PreviewClipWorkers is how many clips are generated at once, 1-4
	// (default 1; 0 also means 1).
	PreviewClipWorkers int `yaml:"previewClipWorkers"`
}

// PathRewrite maps host path prefixes to container path prefixes.
type PathRewrite struct {
	From string `json:"from" yaml:"from"`
	To   string `json:"to" yaml:"to"`
}

// MaxCameraClockOffsetSeconds bounds the per-camera clock correction to a week.
const MaxCameraClockOffsetSeconds = 7 * 24 * 3600

// CameraClockOffset adds a correction to the camera's recorded capture time.
// Camera is the serial number, or model for assets without a serial.
type CameraClockOffset struct {
	Camera        string `json:"camera" yaml:"camera"`
	OffsetSeconds int    `json:"offsetSeconds" yaml:"offsetSeconds"`
}

// CameraTimezone records the IANA time zone a camera's clock shows when a
// capture time carries no zone of its own. Camera is keyed by
// media_nodes.camera_serial, falling back to media_nodes.camera_model.
type CameraTimezone struct {
	Camera   string `json:"camera" yaml:"camera"`
	Timezone string `json:"timezone" yaml:"timezone"`
}

// CameraName maps one raw camera model (as a file reports it) to the name the
// camera is stored under. Camera is matched exactly after trimming, for any
// make.
type CameraName struct {
	Camera string `json:"camera" yaml:"camera"`
	Name   string `json:"name" yaml:"name"`
}

// MaxCameraNameLen is the longest camera or name a cameraNames entry may carry.
const MaxCameraNameLen = 128

// ValidateCameraNames reports why list is not a usable cameraNames setting,
// naming the offending entry by index. camera and name must be non-empty, at
// most MaxCameraNameLen characters and free of control characters and "/".
// Cameras are unique, and a name may not be another entry's camera, so there
// are no chains or cycles. A name equal to its own camera is allowed: it
// switches a built-in default off.
func ValidateCameraNames(list []CameraName) error {
	cameras := make(map[string]struct{}, len(list))
	for i, e := range list {
		cam := strings.TrimSpace(e.Camera)
		if _, dup := cameras[cam]; dup {
			return fmt.Errorf("cameraNames[%d]: duplicate camera %q", i, cam)
		}
		for _, f := range []struct{ field, v string }{{"camera", cam}, {"name", strings.TrimSpace(e.Name)}} {
			switch {
			case f.v == "":
				return fmt.Errorf("cameraNames[%d]: %s cannot be empty", i, f.field)
			case utf8.RuneCountInString(f.v) > MaxCameraNameLen:
				return fmt.Errorf("cameraNames[%d]: %s is longer than %d characters", i, f.field, MaxCameraNameLen)
			case strings.ContainsFunc(f.v, func(r rune) bool { return unicode.IsControl(r) || r == '/' }):
				return fmt.Errorf("cameraNames[%d]: %s must not contain control characters or '/'", i, f.field)
			}
		}
		cameras[cam] = struct{}{}
	}
	for i, e := range list {
		name := strings.TrimSpace(e.Name)
		if name != strings.TrimSpace(e.Camera) {
			if _, chained := cameras[name]; chained {
				return fmt.Errorf("cameraNames[%d]: name %q is also another entry's camera (no chains)", i, name)
			}
		}
	}
	return nil
}

// Authz configures group-based authorization (internal/auth, PR 2 / issue 37).
type Authz struct {
	Groups []string `yaml:"groups"`
	// AdminConfirmMaxAge is how long a forward-auth user stays an admin for
	// their personal access tokens after the last browser request that
	// asserted an admin group. 0 disables the check.
	AdminConfirmMaxAge MaxAge `yaml:"adminConfirmMaxAge"`
}

// MaxAge is a duration such as "720h" that also accepts a bare 0, which
// yaml refuses for a time.Duration.
type MaxAge time.Duration

// UnmarshalYAML implements yaml.Unmarshaler.
func (a *MaxAge) UnmarshalYAML(n *yaml.Node) error {
	if n.Tag == "!!int" && n.Value == "0" {
		*a = 0
		return nil
	}
	return n.Decode((*time.Duration)(a))
}

// Auth configures the authentication chain selection and the local-auth
// knobs (cookie, session timeouts, rate limit, argon2id parameters,
// forward-auth JIT admin provisioning).
type Auth struct {
	// Mode selects which chains run: "forward" (today's default,
	// unchanged), "local" (session cookie only), or "both" (either
	// path authenticates; groups unioned; local wins on Name/Email
	// collision). Empty defaults to "forward" so existing configs
	// stay byte-identical at runtime. Any other value fails Load
	// (validateAuthMode) -- values are case-sensitive.
	Mode string `yaml:"mode"`

	Local   AuthLocal   `yaml:"local"`
	Forward AuthForward `yaml:"forward"`
	Email   AuthEmail   `yaml:"email"`
}

// AuthEmail configures outbound email delivery for password-reset
// links and other transactional email. Provider selects the backend:
// "smtp" for real delivery, "log" (default) for slog-only dev mode.
type AuthEmail struct {
	// Provider is "smtp" or "log". Default "log".
	Provider string `yaml:"provider"`
	// Host is the SMTP server hostname.
	Host string `yaml:"host"`
	// Port is the SMTP server port. Default 587.
	Port int `yaml:"port"`
	// Username for SMTP AUTH. Empty = no authentication.
	Username string `yaml:"username"`
	// Password for SMTP AUTH. Supports ${VAR} expansion.
	Password string `yaml:"password"`
	// From is the sender address, e.g. "branchDAM <noreply@example.com>".
	From string `yaml:"from"`
	// TLS selects the TLS mode: "starttls" (default), "implicit", or "none".
	TLS string `yaml:"tls"`
	// BaseURL is the public-facing base URL used to build password-reset
	// links in outbound email, e.g. "https://branchdam.example.com". The
	// link is derived from this value only, NOT from the inbound request's
	// Host header (attacker-controlled in a header-poisoning attack). When
	// empty, the password-reset handler logs a WARN and skips email
	// delivery for that request (including the provider=log preview)
	// rather than embed an untrusted host. Required for reset emails.
	BaseURL string `yaml:"baseURL"`
}

// AuthLocal configures the local-auth chain (only meaningful when
// auth.mode is "local" or "both"). Defaults are safe for any deployment.
type AuthLocal struct {
	// CookieName. Default "branchdam_session".
	CookieName string `yaml:"cookieName"`
	// IdleTimeout. Default "24h".
	IdleTimeout string `yaml:"idleTimeout"`
	// AbsoluteTimeout. Default "720h" (30d).
	AbsoluteTimeout string `yaml:"absoluteTimeout"`
	// Argon2id parameters (defaults: OWASP-recommended baseline).
	Argon Argon2 `yaml:"argon2"`
	// RateLimit thresholds (per source IP).
	RateLimit RateLimit `yaml:"rateLimit"`
	// PasswordReset configures the self-service /api/v1/password-reset/*
	// endpoints (PR #409). Only meaningful when auth.mode is "local"
	// or "both"; in forward-only mode the surface is gated off in the
	// HTTP layer regardless of this config.
	PasswordReset AuthLocalPasswordReset `yaml:"passwordReset"`
}

// AuthLocalPasswordReset configures the password-reset flow.
type AuthLocalPasswordReset struct {
	// TokenTTL is the lifetime of a self-service reset token. Default
	// "24h". The admin reset path is a synchronous in-band flow that
	// returns the new password once; tokens only apply to the
	// self-service request/confirm endpoints.
	TokenTTL string `yaml:"tokenTTL"`
}

// Argon2 mirrors the auth/users.Argon2idParameters YAML shape.
type Argon2 struct {
	MemoryKB    int `yaml:"memoryKB"`
	Iterations  int `yaml:"iterations"`
	Parallelism int `yaml:"parallelism"`
	SaltLength  int `yaml:"saltLength"`
	KeyLength   int `yaml:"keyLength"`
}

// RateLimit mirrors auth/ratelimit.Config YAML shape.
type RateLimit struct {
	MaxFailuresFast int    `yaml:"maxFailuresFast"`
	FastWindow      string `yaml:"fastWindow"`
	CoolOffFast     string `yaml:"coolOffFast"`
	MaxFailuresSlow int    `yaml:"maxFailuresSlow"`
	SlowWindow      string `yaml:"slowWindow"`
	CoolOffSlow     string `yaml:"coolOffSlow"`
}

// AuthForward configures the forward-auth chain's local-side
// integration (only meaningful when auth.mode is "both"). The
// forward-auth header trust itself is governed by Traefik's
// strip-identity + forward-auth middleware, NOT by branchDAM
// config; see docs/forward-auth.md for the boundary.
type AuthForward struct {
	// AdminGroups is the set of forward-auth asserted group names
	// that trigger JIT provisioning of a local is_admin=true account.
	// Empty = no JIT.
	AdminGroups []string `yaml:"adminGroups"`
	// RequireEmailForJIT: when true, refuse JIT provisioning if the
	// forward-auth asserted email is empty/missing. Default true.
	RequireEmailForJIT bool `yaml:"requireEmailForJIT"`
}

// Database configures the SQLite file both pools open (internal/db, PR 1).
type Database struct {
	Path string `yaml:"path"`
	// PreMigrationBackups is how many snapshots taken before a schema
	// migration are kept in backups/ next to Path (default 3; 0 takes none).
	PreMigrationBackups int `yaml:"preMigrationBackups"`
}

// HTTP configures the stdlib http.Server wrapping the mux.
type HTTP struct {
	ReadTimeoutSecs  int      `yaml:"readTimeoutSecs"`
	WriteTimeoutSecs int      `yaml:"writeTimeoutSecs"`
	ExposeOpenAPI    bool     `yaml:"exposeOpenAPI"`
	TrustedProxies   []string `yaml:"trustedProxies"`
	// AccessLog logs one line per HTTP request (default true).
	AccessLog bool `yaml:"accessLog"`
}

// Workers configures the bounded hash worker pool (internal/workers, PR 4).
type Workers struct {
	// HashWorkers is the legacy goroutine count for the hash pool. New
	// deployments should set ingest.hashWorkers instead; this key is still
	// honored as its fallback when ingest.hashWorkers is 0, so existing
	// configs keep their pool size. 0 (default) means auto: the effective
	// count then comes from config.DefaultIngestWorkers.
	HashWorkers int `yaml:"hashWorkers"`
	// FullHashPolicy is one of "always", "tier3_and_collision" (default),
	// "never" — see docs/schema.md fix #8.
	FullHashPolicy string `yaml:"fullHashPolicy"`
	// PerceptualHash enables pHash extraction for images and videos (default true).
	PerceptualHash bool `yaml:"perceptualHash"`
	// DecodeMemoryMB bounds the memory all image decodes in the process hold
	// at once (internal/decodebudget). 0 means the default, 1024.
	DecodeMemoryMB int `yaml:"decodeMemoryMB"`
}

// Clock fixes the server's clock for a demo instance (internal/clock). Only
// scripts/demo sets it, and the server refuses it unless BRANCHDAM_DEMO=1.
type Clock struct {
	// Fixed is an RFC 3339 instant (with an offset, e.g. 2026-10-15T09:00:00Z).
	// Every timestamp the server writes or shows, and every UUIDv7 it
	// generates, is derived from it and no longer advances. Empty (default) is
	// the system clock.
	Fixed string `yaml:"fixed"`
}

// FixedInstant is Clock.Fixed parsed; ok is false when the clock is not fixed.
func (c Clock) FixedInstant() (t time.Time, ok bool, err error) {
	if c.Fixed == "" {
		return time.Time{}, false, nil
	}
	t, err = time.Parse(time.RFC3339, c.Fixed)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("clock.fixed %q is not an RFC 3339 instant (e.g. 2026-10-15T09:00:00Z)", c.Fixed)
	}
	return t, true, nil
}

func validateClock(cfg Config) error {
	if _, ok, err := cfg.Clock.FixedInstant(); err != nil {
		return err
	} else if ok && os.Getenv("BRANCHDAM_DEMO") != "1" {
		return errors.New("clock.fixed freezes the server's clock and is only for the demo instance (BRANCHDAM_DEMO=1)")
	}
	return nil
}

// Agent configures the machine-principal auth chain (internal/auth, PR 8).
// The historical shared-secret `apiKey` field (env-var
// BRANCHDAM_AGENT_API_KEY, env-bootstrap principal) was retired in
// issue #453 PR F once Companion Pairing (PRs B/C) and admin PATs
// (PR E) covered every operator-flow that the shared secret used to
// serve. Agent routes now authenticate strictly via the pairing
// service's LookupKey callback wired at server startup -- there is
// no server-wide fallback. signedRequests and replayWindowSecs live
// under `agent:` (not `server:`) because they are agent-route-
// specific; issue #376's spec used `server.signedRequests`/
// `server.replayWindow` and the keys were deliberately renamed during
// implementation so the config mirrors the code path
// (internal/auth.AgentConfig) that consumes them.
type Agent struct {
	SignedRequests     bool     `yaml:"signedRequests"`
	ReplayWindowSecs   int      `yaml:"replayWindowSecs"`
	SignedMaxBodyBytes int64    `yaml:"signedMaxBodyBytes"`
	SkipSignaturePaths []string `yaml:"skipSignaturePaths"`
	// TrashOnDeviceDeletion is deprecated: each pairing now has its own
	// delete_default. The value is read once at startup, only to fill the
	// default of a pairing that has none yet, and nowhere else. Kept so an
	// existing config.yaml still loads.
	TrashOnDeviceDeletion bool `yaml:"trashOnDeviceDeletion"`
	// MinClientVersion is the oldest companion client (branchdam-agent or
	// branchdam-mobile) the operator considers current, as MAJOR.MINOR.PATCH.
	// Empty (the default) means no minimum. Older clients are still served;
	// they are only logged and marked on the Companion pairing page.
	MinClientVersion string `yaml:"minClientVersion"`
}

// ReplayWindow returns the configured replay window as a time.Duration.
// If ReplayWindowSecs is <= 0, it defaults to 5 minutes (300s).
func (a Agent) ReplayWindow() time.Duration {
	if a.ReplayWindowSecs <= 0 {
		return 5 * time.Minute
	}
	return time.Duration(a.ReplayWindowSecs) * time.Second
}

// Immich configures automatic upload exports and the external-library scan
// trigger. Leave APIURL empty to disable the sync worker.
type Immich struct {
	LibraryPathPrefix string `yaml:"libraryPathPrefix"`
	APIURL            string `yaml:"apiUrl"`
	APIKey            string `yaml:"apiKey"`
	LibraryID         string `yaml:"libraryId"`
	ExportPath        string `yaml:"exportPath"`
	AutoExport        bool   `yaml:"autoExport"`
}

// Publish configures the publish reconciler (docs/curation.md 4). It is not
// read from config.yaml: publishing is turned on by activation (9), stored as
// the publish.enabled settings row.
type Publish struct {
	Enabled bool
	// MinPreviewEdge is the shortest long edge, in pixels, a RAW's embedded
	// preview needs to be published. Set in the settings UI.
	MinPreviewEdge int
}

// DefaultMinPreviewEdge is Publish.MinPreviewEdge until it is changed.
const DefaultMinPreviewEdge = 2000

// StorageLocation is one row to seed into storage_locations at startup.
type StorageLocation struct {
	Name     string `yaml:"name"`
	RootPath string `yaml:"rootPath"`
	Tier     string `yaml:"tier"`
	ReadOnly bool   `yaml:"readOnly"`
	Prunable bool   `yaml:"prunable"`

	// Inbox marks the one location finished exports are dropped into
	// (docs/curation.md 5.1). The server polls it (internal/inbox) and never
	// scans, watches, sweeps or prunes it. See ValidateInbox.
	Inbox bool `yaml:"inbox"`

	// Watch opts this location into a continuous fsnotify watcher at startup
	// (kind='WATCH' scan job), off by default. Never honored for Tier 3 --
	// the master archive is never watched regardless of this flag. Local NVMe
	// volumes only; fsnotify does not fire reliably over SMB/NFS -- Sweep
	// below is the polling adjunct for those mounts instead (#60).
	Watch bool `yaml:"watch"`

	// Sweep opts this location into a low-priority differential mtime sweep
	// (kind='INCREMENTAL' scan job), off by default. Never honored for
	// Tier 3 -- the master archive is read-only, so nothing on it can ever
	// be ingested, and a sweep there would only ever drive the MISSING
	// sweep, which a manual scan already covers. Intended for SMB/NFS
	// shares where fsnotify (Watch above) does not fire reliably: unchanged
	// files (matching mtime_unix and size_bytes) are touched, never
	// re-hashed (#60).
	Sweep bool `yaml:"sweep"`

	// SweepIntervalSecs overrides the 10-minute default between sweep
	// passes for this location. Zero (the default) means "use the default";
	// a negative value also falls back to the default (SweeperSupervisor.Start
	// treats interval<=0 uniformly) rather than producing a busy-looping
	// sweep, but is not itself a meaningful config value -- avoid it.
	SweepIntervalSecs int `yaml:"sweepIntervalSecs"`

	// SweepEdits opts a Tier-3 location into the edit sweep, off by default:
	// every SweepIntervalSecs it looks for new photos and videos and changed
	// ".xmp" sidecars saved straight into the archive. It never marks
	// anything MISSING and never writes to the location. Ignored on any
	// other tier and on virtual or inbox locations.
	SweepEdits bool `yaml:"sweepEdits"`

	// CacheTTLHours is the age (by mtime_unix, not last_seen_at -- scan
	// recency is not the same as file age) past which an ACTIVE node on
	// this location becomes eligible for TTL cache pruning (#61), provided
	// it also has a verified Tier-3 ancestor (see ListPrunableNodes). Zero
	// (the default) means "never eligible" -- prunable alone does not imply
	// a TTL. Only meaningful when Prunable is true; validated at startup
	// (validatePruneConfig, cmd/branchdam) against Prunable and Tier both,
	// since the DB schema itself already restricts Prunable to
	// TIER1_LOCAL_SCRATCH.
	CacheTTLHours int `yaml:"cacheTtlHours"`

	// Virtual marks this location as a virtual metadata-only namespace (no physical
	// directory or volume mount required on host). When omitted/nil, defaults to true
	// for TIER0_LOCAL_STAGING and false for other tiers.
	Virtual *bool `yaml:"virtual,omitempty"`

	// MaxConcurrentReads caps how many hash-stage reads (open + fast_hash +
	// optional full_hash) this location may have in flight at once. 0 (the
	// default) means unlimited. The limit is enforced by the scan producer
	// (internal/pipeline.ReadLimiter), keyed on the storage_locations row,
	// so a slow NAS location cannot occupy every hash worker while a fast
	// local SSD waits behind it. Probes are bounded separately by
	// ingest.probeWorkers.
	MaxConcurrentReads int `yaml:"maxConcurrentReads"`

	// WriteSidecars opts this location into writing the curated metadata
	// (ratings, labels, captions, tags a person set in branchDAM) to an XMP
	// sidecar next to each original: "off" (the default), "create" (write a
	// sidecar where none exists, and keep refreshing the ones branchDAM wrote)
	// or "merge" (additionally update the branchDAM-owned properties of a
	// sidecar another tool wrote, leaving every other property alone).
	// Original files are never written. The config.yaml value is the
	// default; the Storage Health page can override it per location (a
	// storageLocation.* app_settings row, applied on the next write). See
	// docs/configuration.md.
	WriteSidecars string `yaml:"writeSidecars"`
}

// WriteSidecars values.
const (
	WriteSidecarsOff    = "off"
	WriteSidecarsCreate = "create"
	WriteSidecarsMerge  = "merge"
)

// SidecarMode returns the location's write-back mode, "off" when unset.
func (s StorageLocation) SidecarMode() string {
	if s.WriteSidecars == "" {
		return WriteSidecarsOff
	}
	return s.WriteSidecars
}

// IsVirtual returns whether the storage location is virtual. If Virtual is
// explicitly set in config, that value is used; otherwise, it defaults to true
// for TIER0_LOCAL_STAGING and false for all other tiers.
func (s StorageLocation) IsVirtual() bool {
	if s.Virtual != nil {
		return *s.Virtual
	}
	return s.Tier == "TIER0_LOCAL_STAGING"
}

func defaultConfig() Config {
	return Config{
		ListenAddr: ":8080",
		LogLevel:   "info",
		LogFormat:  LogFormatText,
		Database: Database{
			Path:                "/data/branchdam.db",
			PreMigrationBackups: 3,
		},
		HTTP: HTTP{
			ReadTimeoutSecs:  15,
			WriteTimeoutSecs: 15,
			AccessLog:        true,
		},
		Workers: Workers{
			HashWorkers:    0,
			FullHashPolicy: "tier3_and_collision",
			PerceptualHash: true,
			DecodeMemoryMB: decodebudget.DefaultMB,
		},
		Thumbnails: Thumbnails{
			Enabled:      true,
			CacheDir:     "/data/thumbs",
			MaxEdgePx:    0,
			Workers:      0,
			IntervalSecs: 0,

			PreviewClips:       true,
			PreviewClipWorkers: 1,
		},
		Pruning: Pruning{
			Enabled: true,
		},
		Ingest: Ingest{
			NamingTemplate:          naming.DefaultPathTemplate,
			HashBackfillConcurrency: 1,
		},
		Agent: Agent{
			SignedRequests:   false,
			ReplayWindowSecs: 300,
		},
		Authz: Authz{
			Groups:             nil,
			AdminConfirmMaxAge: MaxAge(30 * 24 * time.Hour),
		},
		Auth: Auth{
			Mode: "forward",
		},
		Trash: Trash{
			RetentionDays: 30,
		},
		Retire: Retire{OnReject: RetireReview, OnUsedInFinal: RetireReview},
		Immich: Immich{
			AutoExport: true,
		},
		Publish: Publish{MinPreviewEdge: DefaultMinPreviewEdge},
		Metadata: Metadata{
			AutoInherit:  true,
			AutoLocation: true,
		},
		Transcribe: Transcribe{
			Model:          "Systran/faster-whisper-large-v3-turbo",
			SpeechFilter:   true,
			Language:       "auto",
			MaxDurationMin: 120,
			Concurrency:    1,
		},
		OCR: OCR{
			MinConfidencePercent: 60,
			MaxFramesPerClip:     20,
		},
		Faces: Faces{
			Model:             "buffalo_l",
			MinScorePercent:   70,
			AutoAssignPercent: 60,
			FrameIntervalSec:  3,
			MaxFramesPerClip:  200,
			FrameMaxPx:        1600,
			Concurrency:       1,
		},
		SmartSearch: SmartSearch{
			Model:            "ViT-B-32__openai",
			MinScorePercent:  18,
			MaxResults:       2000,
			FrameIntervalSec: 5,
			MaxFramesPerClip: 360,
			Concurrency:      1,
		},
		Graph: Graph{ClipLineage: ClipLineage{MinScore: 90, MaxCandidates: 5}},
		AssetList: AssetList{
			DefaultView:        "table",
			DefaultSections:    "day",
			DefaultRowHeightPx: 180,
		},
		Map: Map{
			Enabled:     true,
			TileURL:     "https://tile.openstreetmap.org/{z}/{x}/{y}.png",
			Attribution: "© OpenStreetMap contributors",
			Renderer:    "raster",
			StyleURL:    "https://tiles.openfreemap.org/styles/liberty",
			TerrainURL:  "https://s3.amazonaws.com/elevation-tiles-prod/terrarium/{z}/{x}/{y}.png",
			ThreeD:      true,

			MapboxStyleURL: "mapbox://styles/mapbox/standard",
		},
	}
}

// Load reads and parses the config file at path, expanding ${VAR} references
// against the environment first. Unset variables are left as literal ${VAR}
// text (matching go-http-template's behavior) rather than silently emptied,
// so a typo'd variable name fails loudly downstream instead of producing an
// empty path or key.
func Load(path string) (Config, error) {
	cfg := defaultConfig()

	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, fmt.Errorf("read config: %w", err)
	}

	if info, err := os.Stat(path); err == nil {
		mode := info.Mode().Perm()
		if mode&0007 != 0 {
			slog.Warn("config file is world-readable — consider tightening permissions to 0600",
				"path", path,
				"mode", fmt.Sprintf("%04o", mode))
		}
	}

	expanded := expandEnv(string(data))

	if err := yaml.Unmarshal([]byte(expanded), &cfg); err != nil {
		return cfg, fmt.Errorf("parse config: %w", err)
	}

	// An unresolved ${VAR} in admin.bootstrapPAT is the documented
	// "bootstrap off" shape (the variable simply isn't set). Treat it as
	// empty rather than letting the literal "${...}" text count as a
	// secret and mint a wildcard admin PAT from it.
	if unresolvedVarRe.MatchString(cfg.Admin.BootstrapPAT) {
		cfg.Admin.BootstrapPAT = ""
	}

	// An unresolved ${VAR} in immich.apiUrl (e.g. IMMICH_API_URL unset)
	// means "no Immich": treat it as empty so the sync worker stays off
	// instead of failing startup. immich.apiKey stays fatal-when-unresolved
	// only while an apiUrl is set (see validateSecretExpansion).
	if unresolvedVarRe.MatchString(cfg.Immich.APIURL) {
		slog.Warn("immich.apiUrl references an unset environment variable; Immich sync disabled",
			"value", cfg.Immich.APIURL)
		cfg.Immich.APIURL = ""
	}
	if cfg.Immich.APIURL == "" && unresolvedVarRe.MatchString(cfg.Immich.APIKey) {
		cfg.Immich.APIKey = ""
	}

	if px := snapRowHeight(cfg.AssetList.DefaultRowHeightPx); px != cfg.AssetList.DefaultRowHeightPx {
		slog.Warn("assetList.defaultRowHeightPx is not 100-400 in steps of 20; adjusted",
			"value", cfg.AssetList.DefaultRowHeightPx, "using", px)
		cfg.AssetList.DefaultRowHeightPx = px
	}

	if err := validateSecretExpansion(cfg); err != nil {
		return cfg, fmt.Errorf("config validation: %w", err)
	}

	if err := validateStorageLocations(cfg); err != nil {
		return cfg, fmt.Errorf("config validation: %w", err)
	}

	if cfg.Database.PreMigrationBackups < 0 {
		return cfg, fmt.Errorf("config validation: database.preMigrationBackups must be 0 or more")
	}

	if err := validateIngestWorkers(cfg); err != nil {
		return cfg, fmt.Errorf("config validation: %w", err)
	}

	if err := validateLogFormat(cfg); err != nil {
		return cfg, fmt.Errorf("config validation: %w", err)
	}

	if cfg.Authz.AdminConfirmMaxAge < 0 {
		return cfg, fmt.Errorf("config validation: authz.adminConfirmMaxAge must not be negative")
	}

	if err := validateMinClientVersion(cfg); err != nil {
		return cfg, fmt.Errorf("config validation: %w", err)
	}

	if err := validateAuthMode(cfg); err != nil {
		return cfg, fmt.Errorf("config validation: %w", err)
	}

	if err := validateClock(cfg); err != nil {
		return cfg, fmt.Errorf("config validation: %w", err)
	}

	if err := validateCameraClockOffsets(cfg); err != nil {
		return cfg, fmt.Errorf("config validation: %w", err)
	}

	if err := validateCaptureTimezones(cfg); err != nil {
		return cfg, fmt.Errorf("config validation: %w", err)
	}

	// The map token is served to every browser, so a secret one is refused.
	if strings.HasPrefix(strings.TrimSpace(cfg.Map.MapboxToken), "sk.") {
		return cfg, fmt.Errorf("config validation: map.mapboxToken: use a public token (pk.…); a secret token would be exposed to every browser")
	}

	if err := ValidateCameraNames(cfg.CameraNames); err != nil {
		return cfg, fmt.Errorf("config validation: %w", err)
	}

	return cfg, nil
}

// snapRowHeight moves a row height to the nearest position of the asset grid's
// slider, the same way the web does (clampRowHeight in web/src/lib/assetView.ts),
// so the API reports the height the grid renders.
func snapRowHeight(px int) int {
	if px <= 0 {
		return 180
	}
	px = min(max(px, 100), 400)
	return (px + 10) / 20 * 20
}

// ValidateTimezoneName reports why name is not usable as a capture time
// zone: it must be an IANA name this build can load. Empty is allowed by the
// callers that treat it as "unset"; "Local" is refused because it would make
// the stored time depend on the server's own zone.
func ValidateTimezoneName(name string) error {
	if !tz.Valid(name) {
		return fmt.Errorf("%q is not an IANA time zone name (e.g. Europe/Berlin)", name)
	}
	return nil
}

func validateCaptureTimezones(cfg Config) error {
	if d := strings.TrimSpace(cfg.Metadata.DefaultTimezone); d != "" {
		if err := ValidateTimezoneName(d); err != nil {
			return fmt.Errorf("metadata.defaultTimezone: %w", err)
		}
	}
	seen := make(map[string]struct{}, len(cfg.CameraTimezones))
	for i, entry := range cfg.CameraTimezones {
		cam := strings.TrimSpace(entry.Camera)
		if cam == "" {
			return fmt.Errorf("cameraTimezones[%d]: camera cannot be empty", i)
		}
		if _, dup := seen[cam]; dup {
			return fmt.Errorf("cameraTimezones[%d]: duplicate camera %q", i, cam)
		}
		if err := ValidateTimezoneName(strings.TrimSpace(entry.Timezone)); err != nil {
			return fmt.Errorf("cameraTimezones[%d]: %w", i, err)
		}
		seen[cam] = struct{}{}
	}
	return nil
}

func validateCameraClockOffsets(cfg Config) error {
	seen := make(map[string]struct{}, len(cfg.CameraClockOffsets))
	for i, entry := range cfg.CameraClockOffsets {
		cam := strings.TrimSpace(entry.Camera)
		if cam == "" {
			return fmt.Errorf("cameraClockOffsets[%d]: camera cannot be empty", i)
		}
		if _, dup := seen[cam]; dup {
			return fmt.Errorf("cameraClockOffsets[%d]: duplicate camera %q", i, cam)
		}
		if entry.OffsetSeconds < -MaxCameraClockOffsetSeconds || entry.OffsetSeconds > MaxCameraClockOffsetSeconds {
			return fmt.Errorf("cameraClockOffsets[%d]: offsetSeconds %d must be between %d and %d",
				i, entry.OffsetSeconds, -MaxCameraClockOffsetSeconds, MaxCameraClockOffsetSeconds)
		}
		seen[cam] = struct{}{}
	}
	return nil
}

func expandEnv(s string) string {
	return envVarRe.ReplaceAllStringFunc(s, func(match string) string {
		key := strings.TrimSpace(envVarRe.FindStringSubmatch(match)[1])
		if v, ok := os.LookupEnv(key); ok {
			return v
		}
		return match
	})
}
