// Package httpapi is branchDAM's HTTP surface: middleware chain, the
// Huma-generated REST API, the SSE progress stream, and the embedded SPA
// fallback.
package httpapi

import (
	"bytes"
	"context"
	"html"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"
	"golang.org/x/sync/singleflight"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/auth/mfa"
	"github.com/s3ntin3l8/branchdam/internal/auth/ratelimit"
	"github.com/s3ntin3l8/branchdam/internal/auth/session"
	"github.com/s3ntin3l8/branchdam/internal/auth/users"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/email"
	"github.com/s3ntin3l8/branchdam/internal/faces"
	"github.com/s3ntin3l8/branchdam/internal/geotag"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/inbox"
	"github.com/s3ntin3l8/branchdam/internal/mcp"
	"github.com/s3ntin3l8/branchdam/internal/pairing"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/repath"
	"github.com/s3ntin3l8/branchdam/internal/settings"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
	"github.com/s3ntin3l8/branchdam/internal/sse"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
	"github.com/s3ntin3l8/branchdam/internal/tusupload"
	"github.com/s3ntin3l8/branchdam/internal/uploadhold"
	attributionusers "github.com/s3ntin3l8/branchdam/internal/users"
	"github.com/s3ntin3l8/branchdam/internal/workers"
)

// configProvider is the seam that lets the HTTP layer read either a fixed,
// process-lifetime config.Config (every existing test and the Deps.Config
// path) or a *settings.Store's live-resolved one, through the same
// s.cfg() call. *settings.Store already satisfies this directly.
type configProvider interface {
	Effective() *config.Config
}

// staticConfigProvider adapts a bare *config.Config (Deps.Config, with no
// Deps.Settings supplied) to configProvider -- this is what keeps every
// existing Server-constructing test compiling unchanged: Deps.Config never
// changed shape, only how it's wrapped internally.
type staticConfigProvider struct{ cfg *config.Config }

func (p staticConfigProvider) Effective() *config.Config { return p.cfg }

// Deps bundles everything the HTTP layer needs. Built once at startup in
// cmd/branchdam and handed to New.
type Deps struct {
	Config *config.Config
	Log    *slog.Logger
	DB     *db.DB
	Guard  *storage.Guard
	Prober *probe.Prober
	// Pool is the ingest hash stage's worker pool; ProbePool is the probe
	// stage's. ProbePool may be nil (probe runs inline on the hash worker),
	// mirroring pipeline.ScanDeps. Both may be nil in tests that never scan.
	Pool      *workers.Pool[string]
	ProbePool *workers.Pool[string]
	// Dedup is the per-path in-flight set shared by both pools and every
	// scan, and ReadLimiter bounds per-location hash concurrency. Both may
	// be nil: a scan then uses its own per-scan dedup and no read limit.
	Dedup       *workers.Deduper[string]
	ReadLimiter *pipeline.ReadLimiter
	Engine      *graph.Engine
	Hub         *sse.Hub
	SPA         fs.FS
	Version     string

	// Settings, if set, is the live-resolved config source: s.cfg() reads
	// through it (Store.Effective()) instead of Config directly, and the
	// GET/PUT /api/v1/settings routes use it for everything Effective()
	// alone can't answer (Apply, PendingRestart, IsOverridden). Config is
	// still required either way -- Settings doesn't replace it, it's what
	// cmd/branchdam builds Settings *from*. Nil (every existing test, and
	// any server built without a *settings.Store) falls back to a fixed
	// wrapper around Config, so s.cfg() never needs a nil check at the
	// call site.
	Settings *settings.Store

	// ThumbCache serves GET /api/v1/assets/{id}/thumbnail. May be nil (a
	// misconfigured/uncreatable cache dir at startup, or thumbnails not
	// wired at all in a test) -- the route 404s rather than panicking.
	ThumbCache *thumbs.Cache

	// HashBackfillPolicy is the workers.fullHashPolicy the running
	// internal/hashbackfill worker booted with (the setting is
	// ApplyRestart), so storage health counts the backlog that worker
	// will actually drain, not one a pending override describes. Empty
	// falls back to the effective config.
	HashBackfillPolicy string

	// ThumbWorkerRunning says whether the thumbnail worker was started
	// (thumbnails.enabled is ApplyRestart). Nil falls back to the effective
	// config.
	ThumbWorkerRunning *bool

	// Tracker, if set, is passed through to every pipeline.ScanDeps this
	// server builds, so cmd/branchdam can join scans started via
	// POST /api/v1/scan before closing the database on shutdown.
	Tracker *pipeline.ScanTracker

	// Shutdown, if set, is passed through to every pipeline.ScanDeps this
	// server builds -- see pipeline.ScanDeps.Shutdown's doc comment. Not the
	// request context: a scan must survive the HTTP request that started it,
	// same reasoning as Tracker.
	Shutdown <-chan struct{}

	// RequestRestart, if set, is POST /api/v1/restart's mechanism for
	// triggering a graceful process restart -- cmd/branchdam wires this to
	// the same stop() SIGTERM/SIGINT already cancel (signal.NotifyContext),
	// so the shutdown sequence that follows is identical either way, plus a
	// flag telling main to re-exec afterward instead of exiting. Nil (every
	// existing test, and any Server built without it) makes the route
	// return 503 rather than silently doing nothing -- see restart.go.
	RequestRestart func()

	// Inbox, if set, files held inbox items by hand. Nil makes that route
	// return 503.
	Inbox *inbox.Poller

	// Pairing, if set, is the companion pairing service. The pairing
	// routes (and the /qr.svg endpoint) return 503 when this is nil --
	// every existing test, plus a deploy that explicitly disables
	// pairing. cmd/branchdam sets this from internal/pairing.NewService.
	Pairing *pairing.Service

	// PAT, if set, wires admin Personal Access Tokens (issue #453 PR E).
	// When nil, the PAT endpoints (POST/GET /api/v1/users/me/pats and
	// revoke) are not registered -- same pattern as Pairing. The PAT
	// middleware is wired into admin routes via the RequirePAT call site
	// in server.go when this is non-nil.
	PAT *auth.PATService

	// agentKeyLookup, when non-nil, overrides Pairing.KeyLookup for
	// the agent auth chain. Unexported so only tests in this package
	// can inject a stub; production wiring (cmd/branchdam) never sets it
	// and always relies on Pairing.KeyLookup.
	agentKeyLookup func(ctx context.Context, presented string) (auth.KeyLookupResult, error)

	// LocalAuth bundles the user service + login rate limiter +
	// session middleware + auth mode. Nil in forward-only mode.
	LocalAuth *LocalAuthDeps

	// Attribution is the multi-user attribution service (lazy-provisioning
	// of users rows from Principal.ExternalUID). cmd/branchdam wires it
	// from internal/users.NewService(...).EnsureSystemUser at boot. The
	// /api/v1/scan, /api/v1/settings, /api/v1/storage-locations/{id},
	// /api/v1/restart, and pairing lifecycle routes use it to resolve
	// the acting user id for media_nodes.uploaded_by_user_id,
	// scan_jobs.started_by_user_id, device_pairings.user_id, and the
	// actor_audit log. Nil in tests; routes that depend on it
	// 503 when nil.
	Attribution *attributionusers.Service

	// Audit is the actor_audit writer. The /api/v1/audit route reads
	// from it. Nil in tests; the route 503s when nil.
	Audit *audit.Service

	// Watcher, if set, is the continuous filesystem watcher supervisor.
	// Used by /api/v1/storage-health to report watcher daemon telemetry.
	Watcher *pipeline.WatcherSupervisor

	// Geotag, if set, is kicked after a manual location is cleared so the
	// automatic one comes back without waiting for the interval.
	Geotag       *geotag.Worker
	ImmichPeople peopleSyncer

	// Faces, if set, is kicked after an admin rescan; FaceCrops serves
	// face crop images and is cleaned when people are forgotten.
	Faces     *faces.Worker
	FaceCrops *faces.Crops
	// UploadHold, if set, is told about uploads in flight so background
	// analysis waits for them.
	UploadHold *uploadhold.Tracker
	// SmartSearch, if set, answers GET /api/v1/assets?smart= and
	// /api/v1/smart-search/status (docs/smart-search.md).
	SmartSearch *smartsearch.Searcher
	// TagRules, if set, is asked to re-sweep the auto tags after a tag
	// rule is created, updated or deleted (the smart-search worker).
	TagRules TagRuleSweeper
	// TagSuggestions, if set, runs the tag-rule suggestion job (the
	// smart-search worker).
	TagSuggestions TagRuleSuggester
	// CaptureTZBackfill, if set, runs the capture-time zone backfill job
	// (internal/tzbackfill).
	CaptureTZBackfill CaptureTZBackfiller
	// Summaries, if set, is asked for a pass after a transcript summary is
	// re-queued (summarize.Worker).
	Summaries Kicker
	// Transcriber, OCR and ClipWorker, if set, are asked for a pass after
	// their failed items are re-queued (POST /api/v1/processing/retry).
	Transcriber Kicker
	OCR         Kicker
	ClipWorker  Kicker

	// TUS, if set, is the resumable-upload (tus) store the
	// /api/v1/uploads/tus and /api/v1/agent/uploads/tus mounts write
	// partials into. Its ingest hook is wired by New (completeTUSUpload),
	// and cmd/branchdam runs its expiry sweep. Nil leaves the mounts
	// answering 503, so the single-request upload stays the only working
	// path.
	TUS *tusupload.Store
}

// TagRuleSweeper re-applies the tag rules to every indexed asset in the
// background (smartsearch.Worker).
type TagRuleSweeper interface {
	RequestRuleSweep()
}

// Kicker asks a background worker for a pass soon (its Kick method).
type Kicker interface {
	Kick()
}

// TagRuleSuggester starts a tag-rule suggestion job and returns its
// scan_jobs id (smartsearch.Worker.StartSuggestions).
type TagRuleSuggester interface {
	StartSuggestions(ctx context.Context, userID int64) (int64, error)
}

// CaptureTZBackfiller starts the capture-time zone backfill job and returns
// its scan_jobs id (tzbackfill.Worker.StartBackfill).
type CaptureTZBackfiller interface {
	StartBackfill(ctx context.Context, userID int64) (int64, error)
}

// LocalAuthDeps is the dependency bundle for local-auth endpoints.
type LocalAuthDeps struct {
	Users        *users.Service
	LoginLimiter *ratelimit.Limiter
	// ResetLimiter is a separate per-IP sliding-window budget for the
	// password-reset endpoints (PR #409). Distinct from LoginLimiter
	// so the reset flow's failure accounting doesn't share state with
	// /login and a login cool-off doesn't lock out a forgotten-password
	// recovery. nil only in tests that don't construct Deps.LocalAuth;
	// the HTTP handlers short-circuit to 503 when nil.
	ResetLimiter *ratelimit.Limiter
	SessionMw    *session.Middleware
	// Reset, when non-nil, is the password-reset service (PR #409).
	// Always wired by cmd/branchdam when auth.mode is local/both; nil
	// only in tests that don't construct a Deps.LocalAuth. The HTTP
	// handlers short-circuit to 503 when Reset is nil.
	Reset *users.PasswordResetService
	MFA   *mfa.Service
	// MFAChallengeLimiter is a per-IP sliding-window budget for
	// /api/v1/mfa/challenge (Issue 2, PR #459 review): a 6-digit
	// TOTP with +/-1 drift is ~333k guesses per code window, so a
	// password-holder who reaches /mfa/challenge could otherwise
	// brute-force 3 tries per step. The handler records a failure
	// on every wrong TOTP / recovery code; 5/min/IP matches the
	// /login fast threshold. nil is tolerated only in tests that
	// don't wire MFA -- the handler short-circuits to 503 in that
	// case (matches the LoginLimiter pattern).
	MFAChallengeLimiter *ratelimit.Limiter
	// Email, when non-nil, sends password-reset links via SMTP or
	// logs them (logSender). nil means no email delivery; the handler
	// falls back to slog-only.
	Email email.Notifier
	// MFADisableLimiter is a per-IP sliding-window budget for
	// /api/v1/mfa/disable (review follow-up, PR #459). The disable
	// endpoint takes password + 6-digit TOTP, so without throttling
	// a password-holder who has reached it could brute-force the
	// TOTP and permanently remove MFA. Same Config defaults as
	// MFAChallengeLimiter; nil is tolerated only in tests that
	// don't wire MFA (handler short-circuits to 503).
	MFADisableLimiter *ratelimit.Limiter
	AuthMode          auth.AuthMode
	// JIT, when non-nil, is the forward-JIT provisioner passed to
	// auth.RouteWithConfigAndJIT. Set by cmd/branchdam when
	// auth.mode == "both" AND auth.forward.adminGroups is non-empty;
	// nil otherwise (no JIT, even in "both" mode).
	JIT auth.JITProvisioner
}

// Server bundles the dependencies handlers need.
type Server struct {
	cfgProvider   configProvider
	settingsStore *settings.Store // nil unless Deps.Settings was supplied
	// exportGate keeps the automatic export and publish activation apart:
	// each export holds it shared, activation exclusively.
	exportGate  sync.RWMutex
	log         *slog.Logger
	db          *db.DB
	guard       *storage.Guard
	prober      *probe.Prober
	pool        *workers.Pool[string]
	probePool   *workers.Pool[string]
	dedup       *workers.Deduper[string]
	readLimiter *pipeline.ReadLimiter
	engine      *graph.Engine
	// frameSetLocks serialise the first frame of a new timelapse or panorama
	// set, from the directory lookup to its commit (joinFrameSet).
	frameSetLocks frameSetLocks
	// inboxPlaceMu makes "is this content already waiting?" and the
	// placement of an inbox upload one step.
	inboxPlaceMu sync.Mutex
	// outdatedClientWarned holds the agent ids already warned about as older
	// than agent.minClientVersion.
	outdatedClientWarned sync.Map
	hub                  *sse.Hub
	sseSlot              *limiter
	ssePerKey            *keyedLimiter
	sseCache             ssePayloadCache
	imports              *importRegistry
	spa                  fs.FS
	version              string
	// spaBuildId is the identifier the vite branchdamBuildStamp plugin
	// wrote into web/dist/BUILD_ID at build time (see web/vite.config.ts).
	// Empty when the embedded bundle is the ci-prebuild.sh stub, which
	// has no BUILD_ID file. Surface it via /api/v1/config so the SPA's
	// Settings page can compare against its own inlined __BRANCHDAM_BUILD__
	// and flag a stale local embed (the binary rebuilt but the old
	// web/dist got embedded again).
	spaBuildId string
	tracker    *pipeline.ScanTracker
	watcher    *pipeline.WatcherSupervisor
	geotag     *geotag.Worker
	// sidecars is the opt-in sidecar write-back (issue #745).
	sidecars *sidecarWriter
	repath   *repath.Runner
	// uploadRefileMu keeps one "fix dates and folders of uploads" run at a time.
	uploadRefileMu sync.Mutex
	// uploadRefileFault is a test seam for uploadrefile.Runner.Fault.
	uploadRefileFault func(stage string) error
	immichPeople      peopleSyncer
	faces             *faces.Worker
	faceCrops         *faces.Crops
	uploadHold        *uploadhold.Tracker
	smartSearch       *smartsearch.Searcher
	tagRules          TagRuleSweeper
	tagSuggest        TagRuleSuggester
	captureTZ         CaptureTZBackfiller
	summaries         Kicker
	transcriber       Kicker
	ocrWorker         Kicker
	clipWorker        Kicker
	// upstream caches the status routes' upstream calls (upstream_cache.go).
	upstream upstreamCaches
	// readinessFlights shares in-flight /readyz checks (readiness.go).
	readinessFlights singleflight.Group
	// totals caches asset list totals (asset_list_total.go).
	totals listTotals
	// countFault is a test seam that fails the asset list's total.
	countFault func() error
	// tus is the resumable-upload store the /api/v1/uploads/tus mounts use.
	// Nil when Deps.TUS was not supplied (every test that doesn't exercise
	// tus) or when its staging root turned out to be inside a storage
	// location, in which case the mounts answer 503.
	tus        *tusupload.Store
	shutdown   <-chan struct{}
	thumbs     *thumbs.Cache
	hashPolicy string
	// thumbWorkerRunning is Deps.ThumbWorkerRunning.
	thumbWorkerRunning *bool
	requestRestart     func()
	pairingService     *pairing.Service
	inbox              *inbox.Poller
	// agentKeyLookup, when non-nil, overrides Pairing.KeyLookup for
	// the agent auth chain. Test-only escape hatch (see Deps.agentKeyLookup).
	agentKeyLookup func(ctx context.Context, presented string) (auth.KeyLookupResult, error)
	// patService wires admin Personal Access Tokens (issue #453 PR E).
	// Nil-safe: the HTTP layer skips PAT middleware wiring when nil.
	patService *auth.PATService
	// mcpOAuth validates OAuth access tokens on /mcp when mcp.oauth
	// has an issuer and audience. Nil keeps /mcp PAT-only.
	mcpOAuth *auth.OAuthValidator
	// viewFramesBudget is shortened by the MCP deadline tests.
	viewFramesBudget time.Duration
	// segmentSlots is the server-wide semaphore of segment encodes.
	segmentSlots chan struct{}
	// uploadTimeoutUnit scales the HTTP read and write timeouts for uploads.
	// Zero means time.Second; the upload timeout tests shorten it.
	uploadTimeoutUnit time.Duration

	// localAuth is the bundle the local-auth endpoints depend on.
	// Nil when auth.mode is "forward" -- see registerLocalAuthRoutes
	// for the "503 / no-op" stubs that mount in that case.
	localAuth *localAuthHandlers

	// attribution + audit mirror Deps.Attribution / Deps.Audit.
	// Stored on Server so the multi-user-attribution routes can reach
	// them without re-resolving through Deps.
	attribution *attributionusers.Service
	audit       *audit.Service

	// bulkInheritTimeBudget overrides maxBulkInheritDuration in tests.
	bulkInheritTimeBudget time.Duration

	// bulkInheritNow overrides the clock that budget is measured with in tests.
	bulkInheritNow func() time.Time

	// linkImmichExport overrides the initial Guard.Link attempt in tests.
	linkImmichExport func(src, dst string) error

	// linkUploadFile overrides Guard.Link during staged upload placement in tests.
	linkUploadFile func(src, dst string) error

	// renameNoReplace overrides Guard.RenameNoReplace during staged upload placement in tests.
	renameNoReplace func(src, dst string) error

	// wrapUploadWriter wraps the staged .part file's writer in tests, to
	// fake a write failure such as ENOSPC. Nil in production.
	wrapUploadWriter func(io.Writer) io.Writer

	// diskUsage overrides the statfs read behind freeSpaceCache in tests.
	diskUsage func(path string) (free, total uint64, err error)
	// sameVolume overrides the device comparison behind exceedsTUSFreeSpace in tests.
	sameVolume func(a, b string) bool
	// freeSpaceCache memoizes disk figures per location root for freeSpaceTTL.
	freeSpaceCache freeSpaceCache

	// thumbSizeCache memoizes the thumbnails.cacheDir walk for 10 minutes.
	thumbSizeCache thumbSizeCache
}

// cfg returns the current effective config -- config.yaml/.env as loaded,
// with any settings override resolved on top when Deps.Settings was
// supplied. Every handler reads config through this, never through a
// stored *config.Config, so a settings change is visible on the very next
// request without a restart (for whichever fields Store.Apply already
// updated Effective() with).
func (s *Server) cfg() *config.Config {
	if s.cfgProvider == nil {
		return nil
	}
	return s.cfgProvider.Effective()
}

// New builds the HTTP server handler set.
func New(d Deps) *Server {
	log := d.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	version := d.Version
	if version == "" {
		version = "dev"
	}
	var cfgProvider configProvider = staticConfigProvider{cfg: d.Config}
	if d.Settings != nil {
		cfgProvider = d.Settings
	}
	// Surface the trust-all-proxy default at startup so a security-minded
	// operator notices they're running with the backward-compat branch
	// of isTrustedProxy. isTrustedProxy trusts all only for a nil list
	// (key unset); an explicit empty list ("[]") parses to a non-nil
	// empty slice and denies every X-Forwarded-* source. An explicit
	// non-empty list (even just "*") also means the operator has opted in.
	// The warning below fires for both nil and empty and its text covers
	// both cases; forward-auth identity (mode "both") needs a non-empty list.
	if cfg := cfgProvider.Effective(); cfg != nil {
		if len(cfg.HTTP.TrustedProxies) == 0 {
			log.Warn("http: trustedProxies is empty -- if unset, X-Forwarded-* headers are trusted from any source (backward-compat default); an explicit [] denies all forwarded headers. Set http.trustedProxies to your reverse proxy's IP/CIDR to harden. The companion-pairing QR already refuses a forwarded host without it, so the QR will carry this server's own listen address until you set it.")
		}
		switch auth.AuthMode(cfg.Auth.Mode) {
		case auth.AuthModeBoth:
			if len(cfg.HTTP.TrustedProxies) == 0 {
				log.Error("auth: mode \"both\" with empty http.trustedProxies -- forward-auth identity headers are IGNORED (forward-auth login disabled; local login still works). Set http.trustedProxies to your ForwardAuth proxy's IP/CIDR to enable forward identity.")
			}
		case auth.AuthModeForward, "":
			// Mode "forward" is the documented contract that ForwardAuth is
			// the gate: the server does NOT check the peer against
			// http.trustedProxies in this mode, so the forwarded identity
			// headers are honoured from whoever can reach the port
			// (docs/local-auth.md §1). That
			// is fine behind a proxy that strips those headers and does not
			// expose the app port -- and a full bypass the moment the port
			// is reachable directly. Say so at startup, where the operator
			// can act on it; mode "both" makes the server enforce the
			// allowlist itself.
			//
			// The empty mode is the same case: docs/configuration.md
			// documents it as "treated as forward", and config.Load
			// accepts it. cmd/branchdam normalises the mode on its LOCAL
			// copy of the config, but settings.NewStore snapshotted the
			// base config before that, and s.cfg() reads the store's
			// effective config -- so the empty string reaches this switch
			// unchanged. Without the empty case the warning never fires
			// for exactly the configuration that needs it most (a config
			// that never set auth.mode at all).
			log.Warn("auth: mode \"forward\" -- forward-auth identity headers are honoured from ANY peer, because this mode does not check the peer against http.trustedProxies. The app port must therefore be reachable ONLY through the ForwardAuth proxy (which strips those headers); exposing it directly lets any client assert an admin identity with no credential. Use auth.mode \"both\" to have the server enforce the allowlist itself.")
		}
	}
	s := &Server{
		cfgProvider:   cfgProvider,
		settingsStore: d.Settings,
		log:           log,
		db:            d.DB,
		guard:         d.Guard,
		prober:        d.Prober,
		pool:          d.Pool,
		probePool:     d.ProbePool,
		dedup:         d.Dedup,
		readLimiter:   d.ReadLimiter,
		engine:        d.Engine,
		hub:           d.Hub,
		sseSlot:       newLimiter(maxSSEClients),
		ssePerKey:     newKeyedLimiter(maxSSEClientsPerPrincipal),
		imports:       newImportRegistry(nil, nil),
		spa:           d.SPA,
		version:       version,
		tracker:       d.Tracker,
		watcher:       d.Watcher,
		geotag:        d.Geotag,
		immichPeople:  d.ImmichPeople,
		faces:         d.Faces,
		smartSearch:   d.SmartSearch,
		tagRules:      d.TagRules,
		summaries:     d.Summaries,
		transcriber:   d.Transcriber,
		ocrWorker:     d.OCR,
		clipWorker:    d.ClipWorker,
		tagSuggest:    d.TagSuggestions,
		captureTZ:     d.CaptureTZBackfill,
		faceCrops:     d.FaceCrops,
		uploadHold:    d.UploadHold,
		shutdown:      d.Shutdown,
		thumbs:        d.ThumbCache,
		hashPolicy:    d.HashBackfillPolicy,

		thumbWorkerRunning: d.ThumbWorkerRunning,
		requestRestart:     d.RequestRestart,
		pairingService:     d.Pairing,
		inbox:              d.Inbox,
		agentKeyLookup:     d.agentKeyLookup,
		patService:         d.PAT,
		spaBuildId:         readSPABuildID(d.SPA),
		attribution:        d.Attribution,
		audit:              d.Audit,
		tus:                d.TUS,
	}
	s.viewFramesBudget = viewFramesTimeout
	s.segmentSlots = make(chan struct{}, segmentConcurrency)
	s.removeStaleSegments()
	// Resumable uploads: the store must never keep partial data inside a
	// storage location (it would be indexed as an asset and could be pruned
	// or exported), and it must have an ingest hook before any upload can
	// complete. Both are startup wiring, not per-request checks.
	if s.tus != nil {
		if s.guard != nil {
			if loc, err := s.guard.Resolve(s.tus.Root()); err == nil {
				log.Error("tus: staging root resolves inside a storage location; resumable uploads disabled",
					"root", s.tus.Root(), "location", loc.Name, "tier", loc.Tier)
				s.tus = nil
			}
		}
	}
	if s.tus != nil {
		s.tus.SetComplete(s.completeTUSUpload)
	}
	if cfg := cfgProvider.Effective(); cfg != nil && cfg.MCP.OAuthConfigured() {
		v, err := auth.NewOAuthValidator(cfg.MCP.OAuth.Issuer, cfg.MCP.OAuth.Audience, cfg.MCP.OAuth.ScopeClaims)
		if err != nil {
			log.Error("mcp oauth disabled: invalid issuer or audience", "error", err)
		} else {
			s.mcpOAuth = v
		}
	}
	if d.LocalAuth != nil {
		mailCtx, mailCancel := context.WithCancel(context.Background())
		s.localAuth = &localAuthHandlers{
			users:               d.LocalAuth.Users,
			loginLimiter:        d.LocalAuth.LoginLimiter,
			resetLimiter:        d.LocalAuth.ResetLimiter,
			sessionMw:           d.LocalAuth.SessionMw,
			reset:               d.LocalAuth.Reset,
			email:               d.LocalAuth.Email,
			mfa:                 d.LocalAuth.MFA,
			mfaChallengeLimiter: d.LocalAuth.MFAChallengeLimiter,
			mfaDisableLimiter:   d.LocalAuth.MFADisableLimiter,
			log:                 log,
			authMode:            d.LocalAuth.AuthMode,
			jit:                 d.LocalAuth.JIT,
			resetSlots:          make(chan struct{}, resetJobSlots),
			resetMailCtx:        mailCtx,
			resetMailCancel:     mailCancel,
		}
	}
	s.sidecars = newSidecarWriter(s)
	s.repath = repath.NewRunner(d.DB, d.Guard, log, func() {
		if d.Hub != nil {
			d.Hub.Broadcast()
		}
	}, d.Shutdown)
	return s
}

// contentSecurityPolicy builds the Content-Security-Policy header value for
// each request. The frontend build self-hosts its fonts via Tailwind rather
// than pulling from a Google Fonts CDN, so there is no third-party
// style-src/font-src to allow. img-src permits data: and blob: for inline
// thumbnail previews rendered client-side, plus the configured map tile
// origin when map.enabled is true; connect-src 'self' covers the SSE
// stream, which is same-origin.
func (s *Server) contentSecurityPolicy() string {
	imgSrc := "'self' data: blob:"
	connectSrc := "'self'"
	vectorTail := ""
	if cfg := s.cfg(); cfg != nil && cfg.Map.Enabled {
		seen := map[string]bool{}
		for _, tileURL := range []string{cfg.Map.TileURL, cfg.Map.TileURLDark} {
			for _, origin := range tileOrigins(tileURL) {
				if !seen[origin] {
					seen[origin] = true
					imgSrc += " " + origin
				}
			}
		}
		// The vector renderer fetches the style, tiles, glyphs and sprites
		// from the style's origin and starts its bundled same-origin worker (or a blob worker).
		if cfg.Map.Renderer == "mapbox" {
			// Mapbox GL fetches styles, tiles, glyphs and sprites from
			// api.mapbox.com, sends telemetry to events.mapbox.com and runs
			// a blob worker. The MapLibre style and terrain origins stay out.
			connectSrc += " https://api.mapbox.com https://events.mapbox.com"
			imgSrc += " https://api.mapbox.com"
			vectorTail = "worker-src 'self' blob:; child-src 'self' blob:; "
		}
		if cfg.Map.Renderer == "vector" {
			if origin := styleOrigin(cfg.Map.StyleURL); origin != "" {
				connectSrc += " " + origin
				imgSrc += " " + origin
				vectorTail = "worker-src 'self' blob:; child-src 'self' blob:; "
			}
			// The 3D terrain's raster-DEM tiles are fetched (connect-src)
			// and decoded from an image (img-src) from their own origin.
			if origin := styleOrigin(cfg.Map.TerrainURL); origin != "" {
				connectSrc = addSourceOrigin(connectSrc, origin)
				imgSrc = addSourceOrigin(imgSrc, origin)
			}
		}
	}
	return "default-src 'self'; " +
		"img-src " + imgSrc + "; " +
		"style-src 'self' 'unsafe-inline'; " +
		"font-src 'self'; " +
		"connect-src " + connectSrc + "; " +
		vectorTail +
		"frame-ancestors 'none'; base-uri 'self'; form-action 'self'; object-src 'none'"
}

// addSourceOrigin appends origin to a CSP source list unless it is already one
// of its sources.
func addSourceOrigin(sources, origin string) string {
	for _, f := range strings.Fields(sources) {
		if f == origin {
			return sources
		}
	}
	return sources + " " + origin
}

// styleOrigin returns the scheme://host[:port] of an https style URL, or ""
// for anything else.
func styleOrigin(styleURL string) string {
	s := strings.TrimSpace(styleURL)
	if strings.ContainsAny(s, " \t\r\n;") {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return ""
	}
	return "https://" + u.Host
}

// tileSubdomains are the subdomains a "{s}" in a tile URL host expands to.
// Leaflet's default is "abc"; "d" covers providers that run four (CARTO).
// The CSP names each expanded origin rather than a "*." wildcard, so a
// provider's other subdomains stay blocked.
var tileSubdomains = []string{"a", "b", "c", "d"}

// tileOrigins returns the img-src origins a tile URL template needs: one,
// or one per tileSubdomains entry when the host contains "{s}". It returns
// nil for an empty or unusable template.
func tileOrigins(tileURL string) []string {
	s := strings.TrimSpace(tileURL)
	if strings.ContainsAny(s, " \t\r\n;") {
		return nil
	}
	// net/url rejects "{" in a host, so parse with "{s}" filled in and
	// expand the original host afterwards.
	u, err := url.Parse(strings.ReplaceAll(s, "{s}", "a"))
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return nil
	}
	host := strings.TrimPrefix(s, "https://")
	if i := strings.IndexAny(host, "/?#"); i >= 0 {
		host = host[:i]
	}
	if i := strings.LastIndex(host, "@"); i >= 0 {
		host = host[i+1:] // userinfo is not part of an origin
	}
	if !strings.Contains(host, "{s}") {
		if strings.ContainsAny(host, "{}") {
			return nil
		}
		return []string{u.Scheme + "://" + u.Host}
	}
	if strings.ContainsAny(strings.ReplaceAll(host, "{s}", ""), "{}") {
		return nil
	}
	out := make([]string, 0, len(tileSubdomains))
	for _, sub := range tileSubdomains {
		out = append(out, u.Scheme+"://"+strings.ReplaceAll(host, "{s}", sub))
	}
	return out
}

// Handler returns the root mux wrapped in the middleware chain: recover ->
// securityHeaders -> log -> compress -> auth.Route -> openAPIMiddleware -> mux. auth.Route is innermost
// among global wrappers because it decides WHICH identity extraction runs before any handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	exposeOpenAPI := false
	var allowedGroups []string
	if cfg := s.cfg(); cfg != nil {
		exposeOpenAPI = cfg.HTTP.ExposeOpenAPI
		allowedGroups = cfg.Authz.Groups
	}

	humaConfig := huma.DefaultConfig("branchDAM", s.version)
	// 5xx bodies lose their errors[] (raw Go error text), and agent routes
	// answer with one error envelope (internal/apierr). Prepended so both see
	// Huma's raw *ErrorModel before the schema-link transformer rewrites it.
	humaConfig.Transformers = append([]huma.Transformer{redactServerErrorTransformer(s.log), agentErrorCodeTransformer}, humaConfig.Transformers...)
	if !exposeOpenAPI {
		humaConfig.OpenAPIPath = ""
		humaConfig.DocsPath = ""
	}

	api := humago.New(mux, humaConfig)
	s.registerRoutes(api)
	s.registerImmichRoutes(api)
	s.registerInboxRoutes(api)
	s.registerPublishRoutes(api)
	s.registerPublishStatusRoute(api)
	s.registerPublishRuleRoutes(api)
	s.registerRetireRoutes(api)
	// Wrap the entire mux with the X-Forwarded-* context injector so
	// Huma handlers (which only see context.Context) can read the
	// externally-reachable URL for QR-payload generation. The mux is
	// wrapped AFTER the Huma routes register themselves on it, so
	// every handler (Huma + direct) inherits the forwarded values.
	wrappedMux := s.pairingForwardedMiddleware(mux)
	_ = wrappedMux // referenced by auth.RouteWithConfigAndJIT below

	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET "+readinessPath, s.handleReady)
	// SSE is registered directly on the mux, not through Huma -- Huma's
	// response model fights a streaming text/event-stream handler.
	mux.HandleFunc("GET /api/v1/events", s.handleEvents)
	// Thumbnails are also registered directly on the mux, for the same
	// reason -- Huma's response model expects a JSON body, not a raw
	// image/jpeg byte stream.
	mux.HandleFunc("GET /api/v1/assets/{id}/thumbnail", s.handleThumbnail)
	// The paired-device twin, keyed by node UUID and authenticated by the
	// agent chain only (it sits under /api/v1/agent).
	mux.HandleFunc("GET /api/v1/agent/assets/{nodeUuid}/thumbnail", s.handleAgentThumbnail)
	mux.HandleFunc("GET /api/v1/assets/{id}/preview-clip", s.handlePreviewClip)
	// Face crops, raw image/jpeg for the same reason.
	mux.HandleFunc("GET /api/v1/faces/appearances/{id}/crop", s.handleFaceCrop)
	// Asset media streaming with HTTP byte-range support for video and full-res preview
	mux.HandleFunc("GET /api/v1/assets/{id}/stream", s.handleAssetStream)
	// A trimmed range of a video, encoded per request.
	mux.HandleFunc("GET /api/v1/assets/{id}/segment", s.handleAssetSegment)
	// The display LUT the browser grades log video with: a raw .cube file.
	mux.HandleFunc("GET /api/v1/luts/{profile}", s.handleGetLUT)
	// Agent original download: raw bytes with Range, so not a Huma route.
	mux.HandleFunc("GET /api/v1/agent/assets/{nodeUuid}/content", s.handleAgentAssetContent)
	// Companion pairing /qr.svg is registered directly on the mux, for
	// the same reason -- Huma's response model is JSON-only and SVG
	// needs raw image/svg+xml.
	s.registerPairingDirectRoutes(mux)
	// Local-auth endpoints (setup, login, logout) -- registered
	// directly on the mux because they need Set-Cookie writes (Huma
	// doesn't expose the underlying writer for cookie ops cleanly).
	s.registerLocalAuthRoutes(mux)
	// Agent streaming upload accepts raw octet stream with custom headers
	mux.HandleFunc("POST /api/v1/agent/upload", s.handleAgentUpload)
	// One file streamed into the inbox by a paired device.
	mux.HandleFunc("POST /api/v1/agent/inbox", s.handleAgentInboxUpload)
	// Web browser multipart upload
	mux.HandleFunc("POST /api/v1/upload", s.handleWebUpload)
	// Admin LUT .cube upload
	mux.HandleFunc("PUT /api/v1/settings/luts/{profile}", s.handlePutSettingsLUT)
	// Resumable uploads (tus), mounted at /api/v1/uploads/tus for browsers
	// and at /api/v1/agent/uploads/tus behind AgentChain. The single-request
	// routes above stay the small-file path.
	s.registerTUSRoutes(mux)
	mux.Handle("GET /", s.spaHandler())
	// /mcp is the in-process MCP server when mcp.enabled is set.
	// Register every method the streamable transport uses. "GET /" is
	// the SPA catch-all: an unregistered GET would be the shell, and
	// an unregistered POST would be 405. A method-unspecified "/mcp"
	// pattern conflicts with "GET /" and panics at registration.
	// Disabled stays 404, including for a PAT that passed the scope
	// gate. Non-PAT requests never get here: openAPIMiddleware answers
	// 401 first.
	if cfg := s.cfg(); cfg != nil && cfg.MCP.Enabled {
		mcpHandler := mcp.New(mcp.Deps{Backend: mcpBackend{s}, Version: s.version, SmartSearchModel: func() string {
			if cfg := s.cfg(); cfg != nil {
				return cfg.SmartSearch.Model
			}
			return ""
		}})
		withDeadline := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Start both clocks here so request parsing also counts toward
			// the tool budget and cannot eat into the response margin.
			toolDeadline := clock.Real().Add(s.viewFramesBudget)
			_ = http.NewResponseController(w).SetWriteDeadline(toolDeadline.Add(mcpResponseMargin))
			ctx := context.WithValue(r.Context(), viewFramesDeadlineKey{}, toolDeadline)
			mcpHandler.ServeHTTP(w, r.WithContext(ctx))
		})
		mux.Handle("GET /mcp", withDeadline)
		mux.Handle("GET /mcp/", withDeadline)
		mux.Handle("POST /mcp", withDeadline)
		mux.Handle("POST /mcp/", withDeadline)
		mux.Handle("DELETE /mcp", withDeadline)
		mux.Handle("DELETE /mcp/", withDeadline)
		metadata := s.handleOAuthProtectedResource
		if s.mcpOAuth == nil {
			metadata = http.NotFound
		}
		for _, path := range oauthMetadataPaths() {
			mux.HandleFunc("GET "+path, metadata)
		}
	} else {
		mux.HandleFunc("GET /mcp", http.NotFound)
		mux.HandleFunc("GET /mcp/", http.NotFound)
		mux.HandleFunc("POST /mcp", http.NotFound)
		mux.HandleFunc("POST /mcp/", http.NotFound)
		for _, path := range oauthMetadataPaths() {
			mux.HandleFunc("GET "+path, http.NotFound)
		}
	}

	var agentCfg auth.AgentConfig
	if cfg := s.cfg(); cfg != nil {
		agentCfg = auth.AgentConfig{
			SignedRequests:     cfg.Agent.SignedRequests,
			ReplayWindow:       cfg.Agent.ReplayWindow(),
			SignedMaxBodyBytes: cfg.Agent.SignedMaxBodyBytes,
			SkipSignaturePaths: cfg.Agent.SkipSignaturePaths,
		}
	}
	// Wire the pairing service's KeyLookup into the agent auth chain
	// when it's configured. Without this, paired devices (whose
	// keys live in device_pairing_keys) get 401'd as "unknown key" --
	// every existing test that doesn't construct a pairing service
	// still passes because AgentConfig.LookupKey defaults to nil.
	if s.agentKeyLookup != nil {
		agentCfg.LookupKey = s.agentKeyLookup
	} else if s.pairingService != nil {
		agentCfg.LookupKey = s.pairingService.KeyLookup
	}

	// Resolve the auth mode from config. Default AuthModeForward keeps
	// every existing deployment's behavior byte-identical.
	authMode := auth.AuthModeForward
	var localBuilder auth.ChainBuilder
	var jit auth.JITProvisioner
	if s.localAuth != nil {
		authMode = s.localAuth.authMode
		jit = s.localAuth.jit
		// localBuilder is JUST the session middleware. The MFA gate
		// (Issue 1, PR #459 review) is wired OUTSIDE the auth.Route
		// chain below, because the gate needs to see the LocalUserView
		// the session middleware attached and then 403 the request
		// BEFORE the requireAdmin gate -- a half-authed user must
		// not get a generic "admin authorization required" 403 that
		// the SPA can't distinguish from "you're not an admin".
		localBuilder = s.localAuth.sessionMw.Middleware
		switch authMode {
		case auth.AuthModeLocal:
			localBuilder = s.localAuth.sessionMw.Middleware
		case auth.AuthModeBoth:
			localBuilder = s.localAuth.sessionMw.Middleware
		}
	}

	authzHandler := openAPIMiddleware(exposeOpenAPI, allowedGroups, s.mcpOAuth, s.log, mux)
	// MFA gate (Issue 1) wraps authzHandler so a half-authed user
	// gets the SPA-actionable 403 with mfaChallengeRequired:true
	// instead of the generic "admin authorization required" 403 that
	// requireAdmin would emit. Must run AFTER auth.Route (which
	// attaches LocalUserView) but BEFORE requireAdmin -- hence
	// wrapping authzHandler and passing the wrapped chain as the
	// auth.Route's `next` argument.
	if s.localAuth != nil && s.localAuth.mfa != nil {
		authzHandler = MFAGate(s.localAuth.mfa, s.log)(authzHandler)
	}
	// Outermost, so every auth source (forward-auth, session, PAT, OAuth)
	// passes it: they all hand the request to authzHandler.
	authzHandler = s.accountGate(authzHandler)
	// Passive: only tells the access log who was authenticated.
	authzHandler = noteAccessPrincipal(authzHandler)
	// Pass adminGroups + requireEmail only when s.cfg() is non-nil;
	// tests that build a Server without Config (see routes_test.go's
	// fullTestServer helper) would otherwise deref a nil cfg here.
	var adminGroups []string
	var requireEmailForJIT bool
	if cfg := s.cfg(); cfg != nil {
		adminGroups = cfg.Auth.Forward.AdminGroups
		requireEmailForJIT = cfg.Auth.Forward.RequireEmailForJIT
	}
	routed := auth.RouteWithConfigAndJIT(agentCfg, authMode, localBuilder, jit, adminGroups, requireEmailForJIT, s.log, authzHandler,
		auth.WithForwardTrust(s.forwardIdentityTrusted))

	// Admin PATs (issue #453 PR E): a request carrying a bdam_pat_
	// Bearer token is authenticated by the PAT middleware and handed
	// to authzHandler directly, BYPASSING auth.Route's forward/local
	// identity extraction -- BrowserChain would otherwise overwrite
	// the PAT principal with an unauthenticated empty one. Requests
	// without a PAT header (and every agent-path request, where a PAT
	// must never short-circuit AgentChain's key validation) continue
	// through auth.Route unchanged.
	//
	// Scope is enforced per admin route group, not globally: the
	// wrapper resolves the route group from the path prefix and hands
	// the request to that group's PAT middleware. The bootstrap PAT
	// (scopes ["*"]) satisfies every group; a narrowly-scoped token
	// like ["pairings:write"] only passes the pairings group. Groups
	// not listed here fall through to the "admin" scope -- the
	// catch-all for admin routes that don't have a dedicated scope
	// yet. Add a new prefix here when a route group grows its own
	// scope.
	if s.patService != nil {
		patHandlers := map[string]http.Handler{
			"admin":          s.patService.Middleware("admin").RequirePAT(authzHandler),
			"pats:write":     s.patService.Middleware("pats:write").RequirePAT(authzHandler),
			"pairings:write": s.patService.Middleware("pairings:write").RequirePAT(authzHandler),
			"metrics:read":   s.patService.Middleware("metrics:read").RequirePAT(authzHandler),
			// Any one mcp:* grant (or "*") reaches /mcp. The per-tool
			// checks live in the MCP layer; demanding mcp:read here
			// would turn away an mcp:review-only token. The key is not
			// the literal scope "mcp:*" -- scopeSatisfied is exact-match.
			"mcp": s.patService.MiddlewareAnyOf("mcp:read", "mcp:review", "mcp:enrich").RequirePAT(authzHandler),
			// Tag routes are the one admin-path exception for MCP-only
			// tokens. Reads admit mcp:read. Writes admit mcp:enrich.
			// "*" and admin still pass because scopeSatisfied treats
			// "*" as every listed scope.
			"tags-read":  s.patService.MiddlewareAnyOf("admin", "mcp:read", "mcp:enrich").RequirePAT(authzHandler),
			"tags-write": s.patService.MiddlewareAnyOf("admin", "mcp:enrich").RequirePAT(authzHandler),
			// Trimmed video ranges, the one media route open to mcp:read.
			"segment": s.patService.MiddlewareAnyOf("admin", "mcp:read").RequirePAT(authzHandler),
		}
		patScopeFor := func(method, path string) string {
			if isSegmentAPI(method, path) {
				return "segment"
			}
			if scope, ok := enrichmentPATScope(method, path); ok {
				return scope
			}
			switch {
			case path == "/mcp" || strings.HasPrefix(path, "/mcp/"):
				return "mcp"
			case strings.HasPrefix(path, "/api/v1/users/me/pats"):
				return "pats:write"
			case strings.HasPrefix(path, "/api/v1/companion/pairings"):
				return "pairings:write"
			case path == metricsPath:
				return "metrics:read"
			default:
				return "admin"
			}
		}
		inner := routed
		oauthOn := s.mcpOAuth != nil && s.cfg() != nil && s.cfg().MCP.Enabled
		routed = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isOAuthMetadataPath(r.URL.Path) {
				inner.ServeHTTP(w, r)
				return
			}
			if auth.PATPresented(r) && !strings.HasPrefix(r.URL.Path, auth.AgentPathPrefix) {
				h := patHandlers[patScopeFor(r.Method, r.URL.Path)]
				if h == nil {
					// patScopeFor drift guard: a future route group
					// without a matching middleware entry falls back
					// to the admin catch-all instead of a nil-handler
					// panic into the recovery middleware.
					h = patHandlers["admin"]
				}
				h.ServeHTTP(w, r)
				return
			}
			if oauthOn && isMCPPath(r.URL.Path) {
				s.authenticateMCPOAuth(w, r, authzHandler)
				return
			}
			inner.ServeHTTP(w, r)
		})
	} else if s.mcpOAuth != nil && s.cfg() != nil && s.cfg().MCP.Enabled {
		inner := routed
		routed = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isOAuthMetadataPath(r.URL.Path) {
				inner.ServeHTTP(w, r)
				return
			}
			if isMCPPath(r.URL.Path) {
				s.authenticateMCPOAuth(w, r, authzHandler)
				return
			}
			inner.ServeHTTP(w, r)
		})
	}

	routed = readinessBypass(mux, routed)
	routed = s.crossSiteGuard(routed)
	routed = s.pairingForwardedMiddleware(routed)
	// Inside the access log, so its byte count is what went on the wire.
	routed = compressMiddleware(routed)

	if cfg := s.cfg(); cfg == nil || cfg.HTTP.AccessLog {
		routed = accessLogMiddleware(s.log, mux, routed)
	}

	return recoverMiddleware(s.log, s.securityHeaders(routed))
}

// noAuthLocalAuthPaths are the local-auth endpoints that MUST be reachable
// without any session cookie or admin principal. A user who forgot their
// password has no session and no admin status; gating these behind
// requireAdmin (the default of openAPIMiddleware) makes them unreachable
// (Hermes re-review on PR #416, 2026-09-07). The set is intentionally
// narrow: only the four endpoints that are no-auth by design. The
// admin-side POST /api/v1/admin/users/{id}/reset-password is NOT in
// this set -- it requires RequireAdmin and belongs on the gated path.
var noAuthLocalAuthPaths = map[string]struct{}{
	"GET /api/v1/setup/status":            {},
	"POST /api/v1/setup/admin":            {},
	"POST /api/v1/login":                  {},
	"DELETE /api/v1/session":              {},
	"POST /api/v1/password-reset/request": {},
	"POST /api/v1/password-reset/confirm": {},
}

// localSelfServicePaths are mutating endpoints that act only on the
// caller's own local account (each handler resolves the target from the
// session's LocalUserView, never from the request). They skip
// requireAdmin for an authenticated local-session principal: since a
// local principal's admin status comes from users.is_admin alone (see
// auth.IsAdmin), a non-admin local user would otherwise be unable to
// enrol MFA or -- worse -- answer the TOTP challenge at login, locking
// out every non-admin account with MFA enrolled. MFAGate still runs
// first, so a half-authed session reaches only its allowlisted subset.
var localSelfServicePaths = map[string]struct{}{
	"POST /api/v1/mfa/setup":     {},
	"POST /api/v1/mfa/enable":    {},
	"POST /api/v1/mfa/disable":   {},
	"POST /api/v1/mfa/challenge": {},
}

// isLocalSelfService reports whether r is a self-service request from an
// authenticated local-session user (see localSelfServicePaths).
func isLocalSelfService(r *http.Request, key string) bool {
	if _, ok := localSelfServicePaths[key]; !ok {
		return false
	}
	p, ok := auth.From(r.Context())
	if !ok || p.Kind != auth.KindUser || !p.Authenticated || p.AuthProvider != auth.AuthProviderLocal {
		return false
	}
	view, ok := auth.FromUser(r.Context())
	return ok && view.UserID != 0
}

// isOwnPATManagement reports whether r is an authenticated user
// managing their own PATs (mint, list, revoke). MCP-only tokens are
// excluded so a non-admin assistant credential cannot slip past
// RequireAdmin on this prefix.
func isOwnPATManagement(r *http.Request) bool {
	path := r.URL.Path
	if path != "/api/v1/users/me/pats" && !strings.HasPrefix(path, "/api/v1/users/me/pats/") {
		return false
	}
	p, ok := auth.From(r.Context())
	if !ok || p.Kind != auth.KindUser || !p.Authenticated {
		return false
	}
	if scopes, ok := auth.PATScopesFrom(r.Context()); ok && auth.MCPOnlyScopes(scopes) {
		return false
	}
	return true
}

// isUserEnrichment reports whether r is an authenticated user writing
// or reading tags, annotations, a manual location, named places, asset
// fields, collections or saved filters, other than the admin-only revert.
// Location, place and field handlers still refuse assistants
// (locationEditor, handlePutAssetField), and their PAT writes stay in
// the admin group, so only a person gets through for those. Collection
// and saved filter handlers likewise refuse assistants (collectionEditor,
// savedFilterOwner). POST /api/v1/trash/purge refuses assistants and lets
// a non-admin delete only assets they uploaded (handlePurgeTrash).
// GET already bypasses RequireAdmin; the skip matters for POST, PUT
// and DELETE, which a non-admin session and a non-admin mcp:enrich
// token must be able to perform.
func isUserEnrichment(r *http.Request) bool {
	if r.URL.Path == "/api/v1/tags/revert" || (!isEnrichmentAPI(r.URL.Path) && !isLocationWriteAPI(r.URL.Path) && !isPeopleWriteAPI(r.URL.Path) && !isFacesWriteAPI(r.URL.Path) && !isCollectionsAPI(r.URL.Path) && !isSavedFiltersAPI(r.URL.Path) && !isFieldsAPI(r.URL.Path) && r.URL.Path != trashPurgePath) {
		return false
	}
	p, ok := auth.From(r.Context())
	return ok && p.Kind == auth.KindUser && p.Authenticated
}

// isPATOnMCP reports whether this request is a PAT-authenticated call
// to the MCP endpoint. The scope middleware has already admitted it.
func isPATOnMCP(r *http.Request) bool {
	if !isMCPPath(r.URL.Path) {
		return false
	}
	p, ok := auth.From(r.Context())
	if !ok || p.AuthProvider != auth.AuthProviderPAT {
		return false
	}
	_, ok = auth.PATScopesFrom(r.Context())
	return ok
}

func isOAuthOnMCP(r *http.Request) bool {
	if !isMCPPath(r.URL.Path) {
		return false
	}
	p, ok := auth.From(r.Context())
	if !ok || !p.Authenticated || p.AuthProvider != auth.AuthProviderOAuth {
		return false
	}
	_, ok = auth.PATScopesFrom(r.Context())
	return ok
}

func isMCPPath(path string) bool {
	return path == "/mcp" || strings.HasPrefix(path, "/mcp/")
}

func isOAuthMetadataPath(path string) bool {
	switch path {
	case oauthProtectedResourcePath, oauthProtectedResourcePath + "/",
		oauthProtectedResourcePath + "/mcp", oauthProtectedResourcePath + "/mcp/":
		return true
	default:
		return false
	}
}

func openAPIMiddleware(exposeOpenAPI bool, allowedGroups []string, oauth *auth.OAuthValidator, log *slog.Logger, next http.Handler) http.Handler {
	requireAdmin := auth.RequireAdmin(allowedGroups, log)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		isOpenAPI := path == "/openapi.json" || path == "/openapi.yaml" || path == "/openapi" || path == "/docs" || strings.HasPrefix(path, "/docs/") || strings.HasPrefix(path, "/openapi/")
		// No-auth local-auth paths skip requireAdmin entirely.
		// A request to one of these paths with no session cookie
		// is the design state (forgotten password, fresh setup)
		// and must NOT 403. The handlers themselves enforce any
		// per-endpoint policy (e.g. password-reset/confirm is
		// 200 on success and 404 on failure; session DELETE is a
		// no-op without a cookie).
		key := r.Method + " " + path
		if _, ok := noAuthLocalAuthPaths[key]; ok {
			next.ServeHTTP(w, r)
			return
		}
		// Resumable uploads authenticate in tusAuthGuard, not here: a tus
		// client must get 401 (which it retries) rather than RequireAdmin's
		// 403, and HEAD (offset discovery for a resume) is passed through for
		// any authenticated principal while POST/PATCH/DELETE are gated on
		// admin. Those routes also answer with tus's own error shape.
		if isTUSUploadPath(path) {
			next.ServeHTTP(w, r)
			return
		}
		if isOAuthMetadataPath(path) {
			next.ServeHTTP(w, r)
			return
		}
		if isLocalSelfService(r, key) {
			next.ServeHTTP(w, r)
			return
		}
		// A live non-admin may mint (mcp:read and mcp:enrich), list
		// and revoke their own tokens. RequireAdmin would 403 the POST. The
		// handler still refuses any scope a non-admin may not hold. MCP-only
		// tokens themselves are not exempted: they must not pass
		// RequireAdmin anywhere, and they lack pats:write so the
		// route gate already 403s them before this runs.
		if isOwnPATManagement(r) {
			next.ServeHTTP(w, r)
			return
		}
		// Tag and annotation writes are user self-service, same idea as
		// own-PAT management. RequireAdmin would 403 a non-admin session
		// and a non-admin mcp:enrich token (IsAdmin stays the owner's
		// real flag). Revert is not in this set: it stays admin-only,
		// and the handler also calls requireSettingsAdmin.
		if isUserEnrichment(r) {
			next.ServeHTTP(w, r)
			return
		}
		// Any authenticated browser user can dismiss an agent import.
		if isImportDismissal(r) {
			next.ServeHTTP(w, r)
			return
		}
		// /mcp is not an admin route, and it is not a session or
		// forward-auth route. The PAT scope gate (any mcp:* grant, or
		// *) already ran when a token was presented. Anything else --
		// no credential, a session cookie, forward-auth headers -- is
		// 401, even when that credential would pass RequireAdmin on
		// the rest of the API. IsAdmin on the LocalUserView stays the
		// owner's real flag, so the token still fails RequireAdmin
		// on every other path.
		if isMCPPath(path) {
			if isPATOnMCP(r) || isOAuthOnMCP(r) {
				next.ServeHTTP(w, r)
				return
			}
			if oauth != nil {
				auth.OAuthUnauthorized(w, oauth.MetadataURL(), false)
				return
			}
			http.Error(w, "personal access token required", http.StatusUnauthorized)
			return
		}
		if isOpenAPI {
			if !exposeOpenAPI {
				http.NotFound(w, r)
				return
			}
			p, ok := auth.From(r.Context())
			if !ok {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"$schema":"https://huma.rocks/schema/error.json","title":"Forbidden","status":403,"detail":"authentication required"}` + "\n"))
				return
			}
			// #164: same reasoning as auth.RequireAdmin -- a browser
			// principal with no identity headers at all must not pass this
			// stricter (GET-included) admin check as if it were a real
			// logged-in user.
			if p.Kind != auth.KindMachine && !p.Authenticated {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"$schema":"https://huma.rocks/schema/error.json","title":"Forbidden","status":403,"detail":"authentication required"}` + "\n"))
				return
			}
			if p.Kind != auth.KindMachine && len(allowedGroups) > 0 {
				isAdmin := false
				for _, g := range p.Groups {
					if slices.Contains(allowedGroups, g) {
						isAdmin = true
						break
					}
				}
				if !isAdmin {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusForbidden)
					_, _ = w.Write([]byte(`{"$schema":"https://huma.rocks/schema/error.json","title":"Forbidden","status":403,"detail":"admin authorization required"}` + "\n"))
					return
				}
			}
		}
		// The SPA shell and /healthz carry no data and must load without
		// a session (see isPublicShellRequest).
		if isPublicShellRequest(r) {
			next.ServeHTTP(w, r)
			return
		}
		requireAdmin(next).ServeHTTP(w, r)
	})
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", s.contentSecurityPolicy())
		next.ServeHTTP(w, r)
	})
}

// sanitizeForLog replaces CR/LF in a user-controlled value (such as
// r.URL.Path or an error string derived from request input) with their
// visible escape sequences before it's written to a log record. CodeQL's
// go/log-injection flags the request-path call sites below:
// net/http's ServeMux/Huma reject a raw CR/LF in the request line itself,
// but nothing stops a client from percent-encoding one (%0d%0a), which
// net/url decodes back into r.URL.Path -- so this is a real
// client-controlled forged-log-entry vector, not just a lint nit.
// Replacing rather than deleting keeps the line break visible (as literal
// `\r`/`\n`) instead of silently concatenating the forged suffix onto the
// path with no separator -- matching the go/log-injection alert's own
// recommended fix (CWE-117): a forged log line is defused by removing the
// ACTUAL line breaks that would let it masquerade as a separate entry,
// without changing request handling or losing the rest of the value.
func sanitizeForLog(s string) string {
	s = strings.ReplaceAll(s, "\r", `\r`)
	return strings.ReplaceAll(s, "\n", `\n`)
}

func recoverMiddleware(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				log.Error("panic in handler", "path", sanitizeForLog(r.URL.Path), "err", v)
				http.Error(w, "internal server error", http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

func init() {
	// Go's builtin extension->MIME table has no entry for .webmanifest, so
	// http.FileServer would otherwise sniff web/dist/site.webmanifest as
	// text/plain. Browsers are lenient about this, but Lighthouse's PWA
	// installability check looks at it.
	_ = mime.AddExtensionType(".webmanifest", "application/manifest+json")
}

// spaHandler serves embedded assets, falling back to index.html for client
// routes (so deep links work). web.Dist() provides the embedded FS
// (web/embed.go); a nil s.spa (tests that don't build an SPA) yields a 404,
// not the SPA shell. index.html itself is never handed to fileServer
// unmodified -- see serveIndexHTML.
func (s *Server) spaHandler() http.Handler {
	if s.spa == nil {
		return http.NotFoundHandler()
	}
	fileServer := http.FileServer(http.FS(s.spa))
	compressed := &spaGzipCache{fsys: s.spa}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p == "" {
			p = "index.html"
		}
		if _, err := fs.Stat(s.spa, p); err != nil {
			p = "index.html"
		}
		if p == "index.html" {
			s.serveIndexHTML(w, r)
			return
		}
		// Vite emits content-hashed filenames under /assets/ -- safe to
		// cache forever at the edge because the hash changes every build.
		// Setting the header BEFORE fileServer.ServeHTTP matters: the
		// http server writes headers on the first Write/WriteHeader, so
		// anything we set here is visible to the client unless fileServer
		// explicitly overwrites it (it doesn't, for Cache-Control).
		// Everything else at the root (favicon, manifest, theme-init.js) has
		// a stable, unhashed name, so it is revalidated like the shell:
		// heuristic caching from Last-Modified could serve an old
		// theme-init.js against a new build.
		if strings.HasPrefix(p, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		if compressed.serve(w, r, p) {
			return
		}
		fileServer.ServeHTTP(w, r)
	})
}

// serveIndexHTML serves the SPA shell with __BRANCHDAM_ORIGIN__ substituted
// for the request's own scheme+host, computed per request rather than baked
// in at build time: branchDAM is self-hosted behind an operator-chosen
// reverse proxy (AGENTS.md: Traefik v3 + Authentik ForwardAuth) with no
// fixed public domain, so the Open Graph/Twitter card image and url tags
// can only be made absolute -- as the OG/Twitter spec requires -- from the
// incoming request's Host/X-Forwarded-* headers.
//
// requestOrigin's output is attacker-influenceable (Host/X-Forwarded-* are
// request headers, not validated hostnames) and lands inside HTML attribute
// values below, so it's HTML-escaped before substitution -- without this, a
// crafted header (e.g. `X-Forwarded-Host: x"><script>...`) would be a
// reflected-XSS vector.
//
// Cache-Control is no-cache: the shell references hashed asset filenames,
// so on every build those URLs change and we want every browser to
// revalidate -- not to serve a stale shell that points at hashed asset
// names from a previous deploy. no-cache (not no-store) so the shell can
// still be cached, just revalidated; the file is small enough that the
// extra round-trip is cheaper than the operational surprise of a stale
// UI.
func (s *Server) serveIndexHTML(w http.ResponseWriter, r *http.Request) {
	data, err := fs.ReadFile(s.spa, "index.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	var trustedProxies []string
	if s.cfg() != nil {
		trustedProxies = s.cfg().HTTP.TrustedProxies
	}
	origin := html.EscapeString(requestOrigin(r, trustedProxies))
	page := bytes.ReplaceAll(data, []byte("__BRANCHDAM_ORIGIN__"), []byte(origin))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Length", strconv.Itoa(len(page)))
	_, _ = w.Write(page)
}

// requestOrigin reconstructs the scheme+host the client used to reach this
// request, honoring the X-Forwarded-* headers Traefik sets when proxying,
// and falling back to the direct connection's own Host/TLS state (e.g. for
// `make dev-api`, which has no proxy in front).
func requestOrigin(r *http.Request, trustedProxies []string) string {
	scheme := "http"
	host := r.Host
	if isTrustedProxy(r.RemoteAddr, trustedProxies) {
		if proto := r.Header.Get("X-Forwarded-Proto"); proto != "" {
			scheme = proto
		} else if r.TLS != nil {
			scheme = "https"
		}
		if fwdHost := r.Header.Get("X-Forwarded-Host"); fwdHost != "" {
			host = fwdHost
		}
	} else if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + host
}

// readSPABuildID returns the identifier the vite branchdamBuildStamp
// plugin wrote into web/dist/BUILD_ID at build time, or "" when the
// embedded bundle is the ci-prebuild.sh stub (which has no BUILD_ID
// file) or when no SPA was supplied to Deps. Embedded FS errors are
// treated as "not built" rather than fatal -- a misconfigured embed
// path must not prevent the API from starting.
func readSPABuildID(spa fs.FS) string {
	if spa == nil {
		return ""
	}
	data, err := fs.ReadFile(spa, "BUILD_ID")
	if err != nil {
		return ""
	}
	id := strings.TrimSpace(string(data))
	// Cap to a sane identifier length; a malformed value is still a
	// valid string but worth bounding so a stray web/dist with a giant
	// file doesn't get echoed verbatim to clients. Truncating
	// mid-UTF-8 can split a rune, and the value lands verbatim inside
	// /api/v1/config's JSON body -- ToValidUTF8 drops the broken
	// suffix rather than emit invalid UTF-8 to lenient parsers.
	if len(id) > 128 {
		id = strings.ToValidUTF8(id[:128], "")
	}
	return id
}

// forwardIdentityTrusted reports whether forward-auth identity headers
// may be honoured for r in auth.mode "both". Unlike X-Forwarded-*, where an
// unset trustedProxies list means "trust all" for backward compatibility,
// identity headers need an explicitly configured proxy allowlist: in both
// mode the port is reachable directly, so trust-all would let any client
// assert an admin identity.
func (s *Server) forwardIdentityTrusted(r *http.Request) bool {
	cfg := s.cfg()
	if cfg == nil || len(cfg.HTTP.TrustedProxies) == 0 {
		return false
	}
	return isTrustedProxy(r.RemoteAddr, cfg.HTTP.TrustedProxies)
}

// isTrustedProxy checks whether remoteAddr belongs to a trusted proxy range.
// When trusted is nil, all proxies are trusted for backward compatibility:
// the original behavior honored X-Forwarded-* headers unconditionally.
// An explicitly empty list denies all forwarded headers.
func isTrustedProxy(remoteAddr string, trusted []string) bool {
	if trusted == nil {
		return true
	}

	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	remoteIP, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	remoteIP = remoteIP.Unmap()

	for _, entry := range trusted {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if entry == "*" {
			return true
		}
		if strings.Contains(entry, "/") {
			prefix, err := netip.ParsePrefix(entry)
			if err != nil {
				continue
			}
			if prefix.Contains(remoteIP) {
				return true
			}
		} else {
			addr, err := netip.ParseAddr(entry)
			if err != nil {
				continue
			}
			if addr == remoteIP {
				return true
			}
		}
	}
	return false
}
