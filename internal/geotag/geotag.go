// Package geotag keeps node_locations and node_places in step with the
// evidence for where each asset was shot. The Worker resolves, in order of
// precedence:
//
//  1. the node's own GPS point (exiftool node_metadata, written by scans and
//     by the agent drainer);
//  2. DJI flight telemetry: the first fix of a paired DJI .srt telemetry
//     proxy (source 'dji_srt', source_node_id = .srt node) or, when no paired
//     .srt supplies a fix, the first valid fix from the video's embedded djmd
//     telemetry stream (source 'dji_srt', source_node_id = video node). The
//     worker reads the .srt file through storage.Guard.OpenRead and the video's
//     embedded telemetry through TelemetryReader outside any transaction, merges
//     them per frame, downsamples to node_tracks, and caches the points and
//     summaries in node_metadata (source 'internal', DJISRT:* and DJI:* keys).
//     Edge evidence is never trusted for coordinates: a paired device can
//     write it. The .srt edge may be in any review state but REJECTED (a
//     location authorises nothing, unlike prune), but must satisfy the
//     resolver's own rule: an active PROXY_OF from an mp4/mov to an .srt in
//     the same directory with the same stem;
//  3. the winning parent's location (lineage), ranked exactly as
//     pipeline.PickWinningParent, except that a parent with no location that
//     could not pass one on is skipped first: one that is trashed, archived,
//     superseded or not a photo or video (mediatype.LocatableExtensions). A
//     FRAME_OF edge is a location parent too.
//
// Coordinates become city, region and country through internal/geo, fully
// offline. A location a person set (source 'user') outranks all of these:
// the worker only refreshes its names after a geocoder data bump, the same
// way human edge review outranks the resolvers.
//
// The candidate query nominates only nodes whose stored row differs from
// what the evidence calls for, so an idle pass writes nothing. Multi-hop
// lineage (a proxy of an export of a master) converges because a pass that
// changed anything is followed straight away by another.
package geotag

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/cameramodel"
	"github.com/s3ntin3l8/branchdam/internal/captureoffset"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/djisrt"
	"github.com/s3ntin3l8/branchdam/internal/geo"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// node_metadata keys (source 'internal') caching what the worker read from
// a DJI .srt file. Status is "ok" (with the two coordinates) or "none"
// (not telemetry, or no valid fix). Stamp is the node's mtime:size at the
// read, so a file that changed since (a copy still in progress) is read
// again.
const (
	djiStatusKey     = "DJISRT:Status"
	djiStampKey      = "DJISRT:Stamp"
	djiLatKey        = "DJISRT:GPSLatitude"
	djiLonKey        = "DJISRT:GPSLongitude"
	djiTrackStampKey = "DJI:TrackStamp"
	// djiTrackSkippedKey marks an embedded stream over the telemetry size cap:
	// <track stamp>|<probe.Version>, so a changed file or parser reads it again.
	djiTrackSkippedKey = "DJI:TrackSkipped"
	// djiTrackErrorKey marks a failed telemetry read: a JSON telemetryFailure.
	djiTrackErrorKey = "DJI:TelemetryError"
	djiEmbLatKey     = "DJI:GPSLatitude"
	djiEmbLonKey     = "DJI:GPSLongitude"
	djiMaxAltRelKey  = "DJISRT:MaxAltRel"
	djiMaxAltAbsKey  = "DJISRT:MaxAltAbs"
	djiDistanceMKey  = "DJISRT:DistanceM"
	djiBBoxKey       = "DJISRT:BBox"
	djiISOKey        = "DJISRT:ISO"
	djiShutterKey    = "DJISRT:Shutter"
	djiFNumKey       = "DJISRT:FNum"
)

// placeRefreshChunk bounds the nodes RefreshPlace writes per transaction.
const placeRefreshChunk = 500

// DefaultInterval is how long the worker idles between passes. A pass that
// finds nothing is one read query; Kick starts one sooner.
const DefaultInterval = 2 * time.Minute

// DefaultBatchSize bounds the candidates processed per batch (one writer
// transaction per batch in pass, or one per result in readTelemetry).
const DefaultBatchSize = 200

// DefaultInheritBudget bounds how many nodes one Run stamps via exiftool so
// a large initial index does not stall SSE notifications or shutdown.
const DefaultInheritBudget = 20

// DefaultTelemetryBudget bounds how many videos one Run probes for embedded
// telemetry via exiftool -ee3 so a large initial video library does not stall
// a single Run.
const DefaultTelemetryBudget = 20

// DefaultSuggestBudget bounds how many candidate assets one suggestion pass
// examines. A pass over a large catalogue would otherwise examine every
// GPS-less asset on every interval; the budget spreads the work over
// several passes, and the next pass resumes where the previous one stopped.
const DefaultSuggestBudget = 2000

// DefaultZoneBudget bounds how many default-zone nodes one Run re-checks
// against geotagged neighbours, spreading large libraries across passes with
// a resume cursor.
const DefaultZoneBudget = 2000

// maxInheritRetries caps retries for a node whose InheritMetadata call fails
// with a transient error, so a permanently broken file does not spin forever.
const maxInheritRetries = 3

// DefaultMinGap is the shortest time between two kicked passes: during a
// scan the SSE hub fires for every file, and a pass is a full nomination
// query.
const DefaultMinGap = 10 * time.Second

// maxRounds caps back-to-back passes within one run, so a pathological
// nomination that never settles cannot spin the loop.
const maxRounds = 16

type pendingInheritItem struct {
	nodeID   int64
	attempts int
}

// TelemetryReader extracts per-frame embedded telemetry from a video file.
// *probe.Prober satisfies this interface.
type TelemetryReader interface {
	ReadDJITelemetry(ctx context.Context, path string) ([]probe.DJITelemetryFrame, error)
}

// Worker is the background geotagger. Create with NewWorker.
type Worker struct {
	db          *db.DB
	guard       *storage.Guard
	log         *slog.Logger
	enabled     func() bool
	autoInherit func() bool

	prober          *probe.Prober
	telemetry       TelemetryReader
	probeVersion    string
	notify          func()
	batchSize       int
	inheritBudget   int
	cameraNames     func() *cameramodel.Names
	captureZones    func() pipeline.ZoneSettings
	zoneBudget      int
	zoneReresolve   func(ctx context.Context, path string) int
	suggestBudget   int
	telemetryBudget int
	readTimeout     time.Duration
	minGap          time.Duration
	kicks           <-chan struct{}

	inheritMu      sync.Mutex
	pendingInherit []pendingInheritItem

	// zoneCursor is the node id the next default-zone pass resumes after.
	// zoneSweep is the zoneState the running sweep started from, zoneDirty
	// whether it saw another or found work, and zoneClean the state of the
	// last sweep that did neither.
	zoneMu     sync.Mutex
	zoneCursor int64
	zoneSweep  string
	zoneClean  string
	zoneDirty  bool

	// zoneLister replaces the neighbour reads in tests that count them.
	zoneLister func(*sqlcgen.Queries) pipeline.ZoneNeighbourLister

	// proposedNothing is whether the last logged pass examined rows and
	// proposed nothing. Only the run goroutine touches it.
	proposedNothing bool

	// suggestCursor is the node id the next suggestion pass resumes
	// after, so a budgeted pass sweeps the candidate set over several
	// passes instead of restarting at the first id every time.
	suggestMu     sync.Mutex
	suggestCursor int64
	rewindSuggest atomic.Bool

	// telemetryCursor is the node id the next budgeted telemetry pass
	// resumes after, so failing candidates at lower ids do not starve
	// later videos across runs.
	telemetryMu     sync.Mutex
	telemetryCursor int64

	kick      chan struct{}
	startOnce sync.Once
	wg        sync.WaitGroup
}

// Option configures a Worker.
type Option func(*Worker)

// WithEnabled sets the live on/off switch (metadata.autoLocation). Nil
// means always on.
func WithEnabled(fn func() bool) Option { return func(w *Worker) { w.enabled = fn } }

// WithAutoInherit re-runs metadata inheritance for each node whose
// node_locations row the worker just wrote, when enabled() is true and
// prober has exiftool. Nil enabled or nil prober leaves it off.
func WithAutoInherit(enabled func() bool, prober *probe.Prober) Option {
	return func(w *Worker) {
		w.autoInherit = enabled
		w.prober = prober
	}
}

// WithCameraNames sets the live camera name table the inherit pass maps a
// backfilled camera_model with. Nil keeps the built-in defaults only.
func WithCameraNames(fn func() *cameramodel.Names) Option {
	return func(w *Worker) { w.cameraNames = fn }
}

// WithCaptureZones enables automatic neighbour-based zone re-resolution for
// exif_local nodes that fell back to the default zone at ingest. It runs
// after the location pass and before suggest(), so any corrected instant is
// seen by the suggestion pass in the same run.
func WithCaptureZones(fn func() pipeline.ZoneSettings) Option {
	return func(w *Worker) { w.captureZones = fn }
}

// WithZoneBudget overrides DefaultZoneBudget.
func WithZoneBudget(n int) Option {
	return func(w *Worker) {
		if n > 0 {
			w.zoneBudget = n
		}
	}
}

// WithZoneReresolve sets the edge re-resolution hook called (outside any
// transaction) for each node whose capture instant changed during automatic
// default-zone re-resolution.
func WithZoneReresolve(fn func(ctx context.Context, path string) int) Option {
	return func(w *Worker) { w.zoneReresolve = fn }
}

// WithTelemetryReader sets the reader used to extract embedded per-frame
// telemetry from DJI video files.
func WithTelemetryReader(r TelemetryReader) Option {
	return func(w *Worker) { w.telemetry = r }
}

// WithProbeVersion overrides probe.Version (tests).
func WithProbeVersion(v string) Option { return func(w *Worker) { w.probeVersion = v } }

// WithNotify sets the callback run after a pass changed anything, normally
// sse.Hub.Broadcast so open pages re-fetch.
func WithNotify(fn func()) Option { return func(w *Worker) { w.notify = fn } }

// WithKicks makes every receive on ch request a pass, debounced by
// DefaultMinGap. Wired to an sse.Hub subscription, an edge review or a new
// GPS point is picked up without waiting for the interval.
func WithKicks(ch <-chan struct{}) Option { return func(w *Worker) { w.kicks = ch } }

// WithMinGap overrides DefaultMinGap (tests).
func WithMinGap(d time.Duration) Option { return func(w *Worker) { w.minGap = d } }

// WithBatchSize overrides DefaultBatchSize.
func WithBatchSize(n int) Option {
	return func(w *Worker) {
		if n > 0 {
			w.batchSize = n
		}
	}
}

// WithInheritBudget overrides DefaultInheritBudget.
func WithInheritBudget(n int) Option {
	return func(w *Worker) {
		if n > 0 {
			w.inheritBudget = n
		}
	}
}

// WithSuggestBudget overrides DefaultSuggestBudget.
func WithSuggestBudget(n int) Option {
	return func(w *Worker) {
		if n > 0 {
			w.suggestBudget = n
		}
	}
}

// WithTelemetryBudget overrides DefaultTelemetryBudget.
func WithTelemetryBudget(n int) Option {
	return func(w *Worker) {
		if n > 0 {
			w.telemetryBudget = n
		}
	}
}

// WithReadTimeout overrides DefaultReadTimeout (tests).
func WithReadTimeout(d time.Duration) Option {
	return func(w *Worker) {
		if d > 0 {
			w.readTimeout = d
		}
	}
}

// NewWorker creates a geotag worker. guard reads DJI .srt files; nil
// skips that source. log may be nil (discarding).
func NewWorker(database *db.DB, guard *storage.Guard, log *slog.Logger, opts ...Option) *Worker {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	w := &Worker{
		db:              database,
		guard:           guard,
		log:             log,
		enabled:         func() bool { return true },
		notify:          func() {},
		probeVersion:    probe.Version,
		batchSize:       DefaultBatchSize,
		inheritBudget:   DefaultInheritBudget,
		zoneBudget:      DefaultZoneBudget,
		suggestBudget:   DefaultSuggestBudget,
		telemetryBudget: DefaultTelemetryBudget,
		readTimeout:     DefaultReadTimeout,
		minGap:          DefaultMinGap,
		kick:            make(chan struct{}, 1),
	}
	for _, opt := range opts {
		opt(w)
	}
	return w
}

// Start begins the background loop and returns immediately. A second call
// is a no-op. A ctx that is already cancelled (shutdown under way) makes
// the loop return before its first pass.
func (w *Worker) Start(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = DefaultInterval
	}
	started := false
	w.startOnce.Do(func() {
		started = true
		w.wg.Add(1)
		go func() {
			defer w.wg.Done()
			w.run(ctx, interval)
		}()
	})
	if !started {
		w.log.Warn("geotag: Worker.Start called after the first start; ignoring")
	}
}

// Wait joins the loop started by Start. Called during shutdown, after ctx
// is cancelled and before the database closes.
func (w *Worker) Wait() { w.wg.Wait() }

// Kick asks for a pass soon, e.g. after a person cleared a manual location
// or an edge review changed lineage. Never blocks; safe on a nil Worker.
func (w *Worker) Kick() {
	if w == nil {
		return
	}
	select {
	case w.kick <- struct{}{}:
	default:
	}
}

// QueueInherit asks the worker to stamp the given nodes' files with their
// resolved place on a later pass. It is the worker's own queue -- the one
// the location pass fills -- so the stamp is bounded by the pass budget,
// retried when it fails, and happens outside the request that asked for it.
// A caller that would otherwise stamp a whole page of files inside one
// request uses this instead: a request must not outlast the server's write
// timeout. A nil Worker is a no-op.
func (w *Worker) QueueInherit(nodeIDs []int64) {
	if w == nil {
		return
	}
	w.enqueueInherit(nodeIDs)
}

func (w *Worker) run(ctx context.Context, interval time.Duration) {
	// The stamp queue lives in memory, so a restart between a confirm and
	// the pass that would have drained it loses the pending stamps. The
	// confirmed suggestion rows are the durable record: re-derive the
	// queue from them before the first pass.
	w.requeueConfirmedSuggestions(ctx)
	for {
		if ctx.Err() != nil {
			return
		}
		if w.enabled() {
			s, err := w.Run(ctx)
			if err != nil && ctx.Err() == nil {
				w.log.Warn("geotag: pass failed", "err", err)
			} else if err == nil {
				w.logSuggestionPass(ctx, s)
			}
		} else {
			// The location pass is off, but a queued file stamp still
			// has to happen: the queue holds nodes whose place is known
			// (a person set it), and stamping them writes no location.
			w.drainPendingInherit(ctx)
		}
		if !w.waitNext(ctx, interval) {
			return
		}
	}
}

// logSuggestionPass reports what the suggestion pass did. The per-pass
// detail is a debug line: the default log level is info. The one case
// worth seeing there is a pass that examined rows and proposed nothing --
// the pass ran, and there is nothing in the review queue to show for it.
// It is info only when the pass before did not end the same way. The
// candidate count is not compared: a budgeted sweep alternates it between
// passes, which would log every one of them.
func (w *Worker) logSuggestionPass(ctx context.Context, s Stats) {
	repeat := w.proposedNothing
	w.proposedNothing = s.Suggested == 0 && s.Expired == 0 && s.Candidates > 0
	switch {
	case s.Suggested > 0 || s.Expired > 0:
		w.log.Debug("geotag: suggestion pass", "suggested", s.Suggested, "expired", s.Expired, "candidates", s.Candidates)
	case s.Candidates > 0:
		level := slog.LevelInfo
		if repeat {
			level = slog.LevelDebug
		}
		w.log.Log(ctx, level, "geotag: suggestion pass examined rows and proposed nothing", "candidates", s.Candidates)
	}
}

// waitNext blocks until the interval elapses or a kick arrives (no sooner
// than minGap after the last pass). It reports false on shutdown.
func (w *Worker) waitNext(ctx context.Context, interval time.Duration) bool {
	earliest := time.NewTimer(w.minGap)
	defer earliest.Stop()
	timer := time.NewTimer(interval)
	defer timer.Stop()
	kicked := false
	ready := false
	for {
		if kicked && ready {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
			return true
		case <-earliest.C:
			ready = true
		case <-w.kick:
			kicked = true
		case _, ok := <-w.kicks:
			if !ok {
				w.kicks = nil // hub unsubscribed: stop listening, keep the interval
				continue
			}
			kicked = true
		}
	}
}

// Stats summarizes a Run.
type Stats struct {
	Written int // rows inserted or updated
	Removed int // derived rows deleted (evidence gone)
	Rounds  int
	// Suggested is the number of location suggestions written. A
	// suggestion is a proposal for a person to review, not a location,
	// so it is counted apart from Written.
	Suggested int
	// Expired is the number of pending location suggestions expired
	// or replaced: their asset has a location now, or their clips no
	// longer give that point.
	Expired int
	// Candidates is the number of assets without a pending suggestion
	// the suggestion pass looked at. It is the pass's own measure of the work it did: a pass that
	// examined rows and proposed nothing is still a pass that ran.
	Candidates int
}

// Run makes passes until one changes nothing (or maxRounds), notifying
// once at the end if anything changed.
func (w *Worker) Run(ctx context.Context) (Stats, error) {
	var total Stats
	// A broken embedded dataset must stop the worker rather than stamp
	// every row with the current geocoder_version and empty names.
	if err := geo.Ready(); err != nil {
		return total, err
	}
	var notified, telemetryChanged bool
	var zonesChanged int
	hasChanges := func() bool {
		return telemetryChanged || zonesChanged > 0 || total.Written+total.Removed+total.Suggested+total.Expired > 0
	}
	defer func() {
		if !notified && hasChanges() {
			w.notify()
		}
	}()
	telemetryChanged, err := w.readTelemetry(ctx)
	if err != nil {
		return total, err
	}
	for total.Rounds < maxRounds {
		total.Rounds++
		s, err := w.pass(ctx)
		total.Written += s.Written
		total.Removed += s.Removed
		if err != nil {
			return total, err
		}
		if s.Written+s.Removed == 0 {
			break
		}
	}
	// Re-resolve exif_local nodes stuck in the default zone now that the
	// location pass may have written first-hand geotagged neighbours.
	zonesChanged, err = w.resolveDefaultZones(ctx)
	if err != nil {
		return total, err
	}
	if zonesChanged > 0 {
		w.rewindSuggest.Store(true)
	}
	// Suggestions run after the location pass, so the neighbours they
	// match on already carry their points. They never write
	// node_locations, so they do not feed the pass loop.
	suggest, err := w.suggest(ctx)
	total.Suggested += suggest.Suggested
	total.Expired += suggest.Expired
	total.Candidates += suggest.Candidates
	if err != nil {
		return total, err
	}
	// Notify before the inherit drain below, which is the slow part:
	// SSE listeners learn about changed tracks, locations and proposals
	// without waiting for the file stamping.
	if hasChanges() {
		notified = true
		w.notify()
	}
	w.drainPendingInherit(ctx)
	return total, nil
}

func (w *Worker) telemetryResumePoint() int64 {
	w.telemetryMu.Lock()
	defer w.telemetryMu.Unlock()
	return w.telemetryCursor
}

func (w *Worker) setTelemetryResumePoint(nodeID int64) {
	w.telemetryMu.Lock()
	defer w.telemetryMu.Unlock()
	w.telemetryCursor = nodeID
}

// readTelemetry reads each candidate DJI video's paired .srt (through Guard)
// and embedded djmd stream (through TelemetryReader) outside any transaction
// (an NFS read can block for minutes), merges them per frame, downsamples, and
// records the track, summary keys, source stamps, and embedded DJI:GPS* first
// fix in one writer transaction per video. An embedded stream over the size
// cap is recorded as DJI:TrackSkipped instead and not read again. Any other
// failed or timed-out read is recorded as DJI:TelemetryError, which keeps the
// video out of the candidates for a backoff while its files are unchanged. The
// corresponding node_locations and node_places rows are resolved afterwards
// by pass() in the same Run so own-EXIF precedence and lineage propagation
// stay in one place.
//
// When TelemetryReader is configured, each Run is bounded by telemetryBudget
// so a large initial video library does not stall SSE notifications or
// shutdown; remaining candidates are picked up on a kicked follow-up pass.
func (w *Worker) readTelemetry(ctx context.Context) (bool, error) {
	if w.db == nil {
		return false, nil
	}
	if w.guard == nil && w.telemetry == nil {
		return false, nil
	}
	var includeUnpaired int64
	remaining := 0
	var after int64
	budgeted := w.telemetry != nil && w.telemetryBudget > 0
	if w.telemetry != nil {
		includeUnpaired = 1
		remaining = w.telemetryBudget
	}
	if budgeted {
		after = w.telemetryResumePoint()
	}
	var changed, embUnavailable bool
	for {
		lim := w.batchSize
		if remaining > 0 && remaining < lim {
			lim = remaining
		}
		rows, err := w.db.Reader.ListDJITrackCandidates(ctx, sqlcgen.ListDJITrackCandidatesParams{
			AfterID:         after,
			IncludeUnpaired: includeUnpaired,
			ProbeVersion:    w.probeVersion,
			Lim:             int64(lim),
		})
		if err != nil {
			return changed, fmt.Errorf("list dji telemetry: %w", err)
		}
		if len(rows) == 0 {
			if budgeted {
				w.setTelemetryResumePoint(0)
			}
			return changed, nil
		}
		type result struct {
			videoID    int64
			trackStamp string
			stampTrack bool
			srtID      int64
			srtStamp   string
			srtFrames  []djisrt.Frame
			srtOK      bool
			srtReadOK  bool
			embFrames  []probe.DJITelemetryFrame
			embReadOK  bool
			track      []djisrt.Frame
			// embTooLarge records this read's permanent failure; size is
			// for its log line.
			embTooLarge bool
			size        int64
			// readErr is a failed or timed-out read of either source.
			readErr error
			path    string
		}
		var results []result
		for _, row := range rows {
			if err := ctx.Err(); err != nil {
				return changed, err
			}
			var srtFrames []djisrt.Frame
			var srtOK, srtReadOK bool
			var srtID int64
			var readErr error
			if row.SrtID > 0 && w.guard != nil {
				srtID = row.SrtID
				frames, ok, err := w.readSRT(ctx, row.SrtFilePath)
				if err != nil {
					if ctx.Err() != nil {
						return changed, ctx.Err()
					}
					// Treat a per-source read error as an absent source so a
					// readable embedded stream still produces a track; do not
					// stamp the failed source so it is retried later.
					readErr = fmt.Errorf("read .srt: %w", err)
				} else {
					srtFrames = frames
					srtOK = ok
					srtReadOK = true
				}
			}
			var embFrames []probe.DJITelemetryFrame
			var embReadOK, embTooLarge bool
			if row.EmbSkipped != 0 {
				w.log.Debug("geotag: embedded telemetry over size limit, not read", "node", row.ID)
			} else if w.telemetry != nil && !embUnavailable {
				frames, err := w.readEmbedded(ctx, row.FilePath)
				if err != nil {
					if ctx.Err() != nil {
						return changed, ctx.Err()
					}
					if errors.Is(err, probe.ErrToolUnavailable) {
						embUnavailable = true
					}
					// Too large is deterministic: it is recorded below and
					// logged once that record commits.
					embTooLarge = errors.Is(err, probe.ErrExiftoolOutputTooLarge)
					// A missing tool says nothing about the file.
					if !embTooLarge && !embUnavailable {
						readErr = errors.Join(readErr, fmt.Errorf("read embedded telemetry: %w", err))
					}
				} else {
					embFrames = frames
					embReadOK = true
				}
			}
			if !srtReadOK && !embReadOK && !embTooLarge && readErr == nil {
				continue
			}
			merged := MergeTelemetry(srtFrames, embFrames)
			downsampled := djisrt.Downsample(merged, djisrt.TrackIntervalMs)
			stampTrack := (srtID == 0 || srtReadOK) && (w.telemetry == nil || embReadOK)
			results = append(results, result{
				videoID:     row.ID,
				trackStamp:  row.TrackStamp,
				stampTrack:  stampTrack,
				srtID:       srtID,
				srtStamp:    row.SrtStamp,
				srtFrames:   srtFrames,
				srtOK:       srtOK,
				srtReadOK:   srtReadOK,
				embFrames:   embFrames,
				embReadOK:   embReadOK,
				track:       downsampled,
				embTooLarge: embTooLarge,
				size:        row.SizeBytes,
				readErr:     readErr,
				path:        row.FilePath,
			})
		}
		for _, r := range results {
			if err := ctx.Err(); err != nil {
				return changed, err
			}
			var trackChanged bool
			var attempts int64
			if err := w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
				var err error
				// With no source read, the stored track is left alone.
				switch {
				case len(r.track) > 0:
					trackChanged, err = writeVideoTrackTx(ctx, q, r.videoID, r.track)
				case r.srtReadOK || r.embReadOK:
					trackChanged, err = clearVideoTrackTx(ctx, q, r.videoID)
				}
				if err != nil {
					return err
				}
				switch {
				case r.readErr != nil:
					attempts, err = recordTelemetryFailureTx(ctx, q, r.videoID, r.trackStamp)
				default:
					err = writeOptionalMetaTx(ctx, q, r.videoID, djiTrackErrorKey, nil)
				}
				if err != nil {
					return err
				}
				if r.embTooLarge {
					if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
						NodeID: r.videoID, Source: "internal", Key: djiTrackSkippedKey,
						Value: r.trackStamp + "|" + w.probeVersion,
					}); err != nil {
						return err
					}
				}
				if r.srtID > 0 && r.srtReadOK {
					status := "none"
					if r.srtOK && len(r.srtFrames) > 0 {
						status = "ok"
						first := r.srtFrames[0]
						for k, v := range map[string]float64{djiLatKey: first.Latitude, djiLonKey: first.Longitude} {
							if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
								NodeID: r.srtID, Source: "internal", Key: k, Value: strconv.FormatFloat(v, 'f', -1, 64),
							}); err != nil {
								return err
							}
						}
					} else {
						for _, k := range []string{djiLatKey, djiLonKey} {
							if err := writeOptionalMetaTx(ctx, q, r.srtID, k, nil); err != nil {
								return err
							}
						}
					}
					for k, v := range map[string]string{djiStatusKey: status, djiStampKey: r.srtStamp} {
						if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
							NodeID: r.srtID, Source: "internal", Key: k, Value: v,
						}); err != nil {
							return err
						}
					}
				}
				if r.embReadOK {
					if err := writeOptionalMetaTx(ctx, q, r.videoID, djiTrackSkippedKey, nil); err != nil {
						return err
					}
					var embLatStr, embLonStr *string
					for _, f := range r.embFrames {
						if geo.Valid(f.Latitude, f.Longitude) {
							lat := strconv.FormatFloat(f.Latitude, 'f', -1, 64)
							lon := strconv.FormatFloat(f.Longitude, 'f', -1, 64)
							embLatStr = &lat
							embLonStr = &lon
							break
						}
					}
					if err := writeOptionalMetaTx(ctx, q, r.videoID, djiEmbLatKey, embLatStr); err != nil {
						return err
					}
					if err := writeOptionalMetaTx(ctx, q, r.videoID, djiEmbLonKey, embLonStr); err != nil {
						return err
					}
				}
				if r.stampTrack {
					if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
						NodeID: r.videoID, Source: "internal", Key: djiTrackStampKey, Value: r.trackStamp,
					}); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				return changed, fmt.Errorf("record dji telemetry: %w", err)
			}
			if r.embTooLarge {
				w.log.Warn("geotag: embedded telemetry over size limit, skipping until the file or prober changes",
					"node", r.videoID, "sizeBytes", r.size)
			}
			if r.readErr != nil {
				w.logTelemetryFailure(ctx, r.videoID, r.path, attempts, r.readErr)
			}
			changed = changed || trackChanged
		}
		after = rows[len(rows)-1].ID
		if len(rows) < lim {
			if budgeted {
				w.setTelemetryResumePoint(0)
			}
			return changed, nil
		}
		if budgeted {
			remaining -= len(rows)
			if remaining <= 0 {
				w.setTelemetryResumePoint(after)
				if !embUnavailable && ctx.Err() == nil {
					w.Kick()
				}
				return changed, nil
			}
		}
	}
}

func writeVideoTrackTx(ctx context.Context, q *sqlcgen.Queries, videoID int64, track []djisrt.Frame) (bool, error) {
	existing, err := q.ListNodeTrack(ctx, videoID)
	if err != nil {
		return false, fmt.Errorf("list node track %d: %w", videoID, err)
	}
	if tracksEqual(existing, track) {
		return false, nil
	}
	if _, err := q.DeleteNodeTrack(ctx, videoID); err != nil {
		return false, fmt.Errorf("delete node track %d: %w", videoID, err)
	}
	for _, pt := range track {
		if err := q.InsertNodeTrackPoint(ctx, sqlcgen.InsertNodeTrackPointParams{
			NodeID:      videoID,
			TMs:         pt.TimeOffsetMs,
			Lat:         pt.Latitude,
			Lon:         pt.Longitude,
			AltRel:      nullFloat64Ptr(pt.RelAlt),
			AltAbs:      nullFloat64Ptr(pt.AbsAlt),
			Roll:        nullFloat64Ptr(pt.Roll),
			Pitch:       nullFloat64Ptr(pt.Pitch),
			Yaw:         nullFloat64Ptr(pt.Yaw),
			GimbalPitch: nullFloat64Ptr(pt.GimbalPitch),
			GimbalYaw:   nullFloat64Ptr(pt.GimbalYaw),
			GimbalRoll:  nullFloat64Ptr(pt.GimbalRoll),
		}); err != nil {
			return false, fmt.Errorf("insert node track point %d: %w", videoID, err)
		}
	}
	if err := writeTrackSummaryTx(ctx, q, videoID, summarizeTrack(track)); err != nil {
		return false, err
	}
	return true, nil
}

func tracksEqual(existing []sqlcgen.ListNodeTrackRow, track []djisrt.Frame) bool {
	if len(existing) != len(track) {
		return false
	}
	for i, pt := range track {
		row := existing[i]
		if row.TMs != pt.TimeOffsetMs ||
			row.Lat != pt.Latitude ||
			row.Lon != pt.Longitude ||
			!nullFloatEqual(row.AltRel, pt.RelAlt) ||
			!nullFloatEqual(row.AltAbs, pt.AbsAlt) ||
			!nullFloatEqual(row.Roll, pt.Roll) ||
			!nullFloatEqual(row.Pitch, pt.Pitch) ||
			!nullFloatEqual(row.Yaw, pt.Yaw) ||
			!nullFloatEqual(row.GimbalPitch, pt.GimbalPitch) ||
			!nullFloatEqual(row.GimbalYaw, pt.GimbalYaw) ||
			!nullFloatEqual(row.GimbalRoll, pt.GimbalRoll) {
			return false
		}
	}
	return true
}

func nullFloatEqual(a sql.NullFloat64, b *float64) bool {
	if b == nil {
		return !a.Valid
	}
	return a.Valid && a.Float64 == *b
}

func clearVideoTrackTx(ctx context.Context, q *sqlcgen.Queries, videoID int64) (bool, error) {
	rows, err := q.DeleteNodeTrack(ctx, videoID)
	if err != nil {
		return false, fmt.Errorf("delete node track %d: %w", videoID, err)
	}
	if rows == 0 {
		return false, nil
	}
	for _, k := range []string{
		djiMaxAltRelKey, djiMaxAltAbsKey, djiDistanceMKey, djiBBoxKey,
		djiISOKey, djiShutterKey, djiFNumKey,
	} {
		if err := writeOptionalMetaTx(ctx, q, videoID, k, nil); err != nil {
			return false, err
		}
	}
	return true, nil
}

type trackSummary struct {
	hasMaxRel bool
	maxRel    float64
	hasMaxAbs bool
	maxAbs    float64
	distanceM float64
	bbox      string
	iso       *int
	shutter   string
	fnum      *float64
}

func summarizeTrack(track []djisrt.Frame) trackSummary {
	var s trackSummary
	minLat, maxLat := track[0].Latitude, track[0].Latitude
	minLon, maxLon := track[0].Longitude, track[0].Longitude
	expFrame := track[0]
	for i, pt := range track {
		if pt.Latitude < minLat {
			minLat = pt.Latitude
		}
		if pt.Latitude > maxLat {
			maxLat = pt.Latitude
		}
		if pt.Longitude < minLon {
			minLon = pt.Longitude
		}
		if pt.Longitude > maxLon {
			maxLon = pt.Longitude
		}
		if pt.RelAlt != nil && (!s.hasMaxRel || *pt.RelAlt > s.maxRel) {
			s.maxRel = *pt.RelAlt
			s.hasMaxRel = true
			expFrame = pt
		}
		if pt.AbsAlt != nil && (!s.hasMaxAbs || *pt.AbsAlt > s.maxAbs) {
			s.maxAbs = *pt.AbsAlt
			s.hasMaxAbs = true
			if !s.hasMaxRel {
				expFrame = pt
			}
		}
		if i > 0 {
			s.distanceM += geo.DistanceKm(track[i-1].Latitude, track[i-1].Longitude, pt.Latitude, pt.Longitude) * 1000.0
		}
	}
	s.iso = expFrame.ISO
	s.shutter = expFrame.Shutter
	s.fnum = expFrame.FNum
	s.bbox = fmt.Sprintf("%s,%s,%s,%s",
		strconv.FormatFloat(minLon, 'f', -1, 64),
		strconv.FormatFloat(minLat, 'f', -1, 64),
		strconv.FormatFloat(maxLon, 'f', -1, 64),
		strconv.FormatFloat(maxLat, 'f', -1, 64),
	)
	return s
}

func writeOptionalMetaTx(ctx context.Context, q *sqlcgen.Queries, nodeID int64, key string, val *string) error {
	if val != nil {
		return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
			NodeID: nodeID, Source: "internal", Key: key, Value: *val,
		})
	}
	return q.DeleteNodeMetadataKey(ctx, sqlcgen.DeleteNodeMetadataKeyParams{
		NodeID: nodeID, Source: "internal", Key: key,
	})
}

func writeTrackSummaryTx(ctx context.Context, q *sqlcgen.Queries, nodeID int64, s trackSummary) error {
	var maxRelStr, maxAbsStr, isoStr, shutterStr, fnumStr *string
	if s.hasMaxRel {
		v := strconv.FormatFloat(s.maxRel, 'f', 3, 64)
		maxRelStr = &v
	}
	if s.hasMaxAbs {
		v := strconv.FormatFloat(s.maxAbs, 'f', 3, 64)
		maxAbsStr = &v
	}
	if s.iso != nil {
		v := strconv.Itoa(*s.iso)
		isoStr = &v
	}
	if s.shutter != "" {
		v := s.shutter
		shutterStr = &v
	}
	if s.fnum != nil {
		v := strconv.FormatFloat(*s.fnum, 'f', -1, 64)
		fnumStr = &v
	}
	for _, kv := range []struct {
		key string
		val *string
	}{
		{djiMaxAltRelKey, maxRelStr},
		{djiMaxAltAbsKey, maxAbsStr},
		{djiISOKey, isoStr},
		{djiShutterKey, shutterStr},
		{djiFNumKey, fnumStr},
	} {
		if err := writeOptionalMetaTx(ctx, q, nodeID, kv.key, kv.val); err != nil {
			return err
		}
	}
	if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
		NodeID: nodeID, Source: "internal", Key: djiDistanceMKey, Value: strconv.FormatFloat(s.distanceM, 'f', 2, 64),
	}); err != nil {
		return err
	}
	return q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
		NodeID: nodeID, Source: "internal", Key: djiBBoxKey, Value: s.bbox,
	})
}

func nullFloat64Ptr(v *float64) sql.NullFloat64 {
	if v == nil {
		return sql.NullFloat64{}
	}
	return sql.NullFloat64{Float64: *v, Valid: true}
}

// pass walks every candidate once, in node-id order, one writer
// transaction per batch.
func (w *Worker) pass(ctx context.Context) (Stats, error) {
	var stats Stats
	if w.db == nil {
		return stats, fmt.Errorf("geotag: database not configured")
	}
	var after int64
	for {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		rows, err := w.db.Reader.ListGeotagCandidates(ctx, sqlcgen.ListGeotagCandidatesParams{
			AfterID: after,
			Version: geo.Version,
			Lim:     int64(w.batchSize),
			Exts:    LocatableExtensionsJSON(),
		})
		if err != nil {
			return stats, fmt.Errorf("list geotag candidates: %w", err)
		}
		if len(rows) == 0 {
			return stats, nil
		}
		var written []int64
		err = w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			places, err := q.ListPlaces(ctx)
			if err != nil {
				return fmt.Errorf("list places: %w", err)
			}
			for _, row := range rows {
				wrote, err := applyCandidate(ctx, q, row, places, &stats)
				if err != nil {
					return fmt.Errorf("node %d: %w", row.NodeID, err)
				}
				if wrote {
					written = append(written, row.NodeID)
				}
			}
			return nil
		})
		if err != nil {
			return stats, err
		}
		if len(written) > 0 {
			w.enqueueInherit(w.withoutFrameOnly(ctx, written))
		}
		after = rows[len(rows)-1].NodeID
		if len(rows) < w.batchSize {
			return stats, nil
		}
	}
}

func applyCandidate(ctx context.Context, q *sqlcgen.Queries, row sqlcgen.ListGeotagCandidatesRow, places []sqlcgen.Place, stats *Stats) (bool, error) {
	switch {
	case row.CurSource == "user":
		// Only nominated for a stale geocoder_version: refresh the names,
		// keep the person's coordinates.
		p, _ := geo.Lookup(row.CurLat, row.CurLon)
		n, err := q.RegeocodeUserNodeLocation(ctx, sqlcgen.RegeocodeUserNodeLocationParams{
			NodeID: row.NodeID, CountryCode: p.CountryCode, Country: p.Country,
			Admin1: p.Admin1, City: p.City, GeocoderVersion: geo.Version,
		})
		if err != nil {
			return false, err
		}
		stats.Written += int(n)
		return n > 0, nil
	case row.WantSource == "":
		n, err := q.DeleteDerivedNodeLocation(ctx, row.NodeID)
		if err != nil {
			return false, err
		}
		if n > 0 {
			stats.Removed++
			if err := captureoffset.Enqueue(ctx, q, row.NodeID); err != nil {
				return false, err
			}
			return false, q.DeleteNodePlacesForNode(ctx, row.NodeID)
		}
		return false, nil
	}
	p, _ := geo.Lookup(row.WantLat, row.WantLon)
	n, err := q.UpsertDerivedNodeLocation(ctx, sqlcgen.UpsertDerivedNodeLocationParams{
		NodeID:          row.NodeID,
		Lat:             row.WantLat,
		Lon:             row.WantLon,
		Source:          row.WantSource,
		SourceNodeID:    sql.NullInt64{Int64: row.WantSourceNodeID, Valid: row.WantSourceNodeID > 0},
		CountryCode:     p.CountryCode,
		Country:         p.Country,
		Admin1:          p.Admin1,
		City:            p.City,
		GeocoderVersion: geo.Version,
	})
	if err != nil {
		return false, err
	}
	if n == 0 {
		// A person set this node's location after the candidate was read.
		return false, nil
	}
	stats.Written++
	// A DJI sidecar fix is a first-hand position (captureoffset). Other
	// derived rows are not, but the node is cheap to revisit.
	if err := captureoffset.Enqueue(ctx, q, row.NodeID); err != nil {
		return false, err
	}
	return true, syncNodePlaces(ctx, q, row.NodeID, row.WantLat, row.WantLon, places)
}

// enqueueInherit records node IDs whose node_locations row was just written so
// drainPendingInherit can re-run metadata inheritance outside any writer
// transaction. Nodes are queued even when autoInherit is currently toggled off
// so re-enabling the setting picks them up on the next Run.
// withoutFrameOnly drops the frames of a timelapse or panorama set from the
// ids: a frame's only lineage parent is FRAME_OF, which metadata inheritance
// never writes, so queueing it only spends inherit budget on a certain skip.
// On a lookup error the ids pass through unchanged.
func (w *Worker) withoutFrameOnly(ctx context.Context, ids []int64) []int64 {
	if w.autoInherit == nil || len(ids) == 0 {
		return ids
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return ids
	}
	frames, err := w.db.Reader.ListFrameOnlyNodeIDs(ctx, string(raw))
	if err != nil || len(frames) == 0 {
		return ids
	}
	skip := make(map[int64]struct{}, len(frames))
	for _, id := range frames {
		skip[id] = struct{}{}
	}
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if _, ok := skip[id]; !ok {
			out = append(out, id)
		}
	}
	return out
}

func (w *Worker) enqueueInherit(nodeIDs []int64) {
	if w.autoInherit == nil || w.prober == nil || !w.prober.HasExiftool() {
		return
	}
	w.inheritMu.Lock()
	defer w.inheritMu.Unlock()
	seen := make(map[int64]struct{}, len(w.pendingInherit))
	for _, item := range w.pendingInherit {
		seen[item.nodeID] = struct{}{}
	}
	for _, id := range nodeIDs {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		w.pendingInherit = append(w.pendingInherit, pendingInheritItem{nodeID: id})
	}
}

// requeueConfirmedLimit bounds how many unstamped confirmed suggestions
// are re-queued at worker startup so a backlog of un-stampable rows cannot
// grow the in-memory queue without limit.
const requeueConfirmedLimit = DefaultSuggestBudget

// requeueConfirmedSuggestions re-queues the assets whose confirmed
// suggestion has not been stamped into their file yet. The stamp queue
// lives in memory, so a restart between a confirm and the pass that would
// have drained it loses the pending stamps; the confirmed suggestion rows
// are the durable record, and this re-derives the queue from them.
//
// A file that already carries the place is planned away -- the place is
// never written over what the file has -- so re-queuing one costs a couple
// of reads and no write.
func (w *Worker) requeueConfirmedSuggestions(ctx context.Context) {
	if w.db == nil || w.autoInherit == nil || w.prober == nil || !w.prober.HasExiftool() {
		return
	}
	rows, err := w.db.Reader.ListUnstampedConfirmedSuggestions(ctx, requeueConfirmedLimit)
	if err != nil {
		w.log.Warn("geotag: re-queue confirmed suggestions failed", "err", err)
		return
	}
	if len(rows) == 0 {
		return
	}
	w.enqueueInherit(rows)
	w.log.Info("geotag: re-queued confirmed suggestions for stamping", "nodes", len(rows))
}

// drainPendingInherit processes up to inheritBudget queued nodes, preserving
// any unattempted or transiently-failing items for the next Run.
func (w *Worker) drainPendingInherit(ctx context.Context) {
	if w.autoInherit == nil || !w.autoInherit() || w.prober == nil || !w.prober.HasExiftool() {
		return
	}
	w.inheritMu.Lock()
	if len(w.pendingInherit) == 0 {
		w.inheritMu.Unlock()
		return
	}
	n := len(w.pendingInherit)
	if w.inheritBudget > 0 && n > w.inheritBudget {
		n = w.inheritBudget
	}
	batch := make([]pendingInheritItem, n)
	copy(batch, w.pendingInherit[:n])
	w.pendingInherit = w.pendingInherit[n:]
	moreBudget := len(w.pendingInherit) > 0
	w.inheritMu.Unlock()

	deps := pipeline.InheritDeps{
		DB:          w.db,
		Guard:       w.guard,
		Prober:      w.prober,
		Log:         w.log,
		CameraNames: w.cameraNames,
	}
	var retry []pendingInheritItem
	for i, item := range batch {
		if ctx.Err() != nil {
			retry = append(retry, batch[i:]...)
			break
		}
		if res, err := pipeline.InheritMetadataResult(ctx, deps, item.nodeID); err != nil {
			var rErr *pipeline.ErrPostWriteRefreshFailed
			switch {
			case errors.As(err, &rErr):
				w.log.Error("geotag: CRITICAL: auto-inherit wrote file but post-write refresh failed; retrying immediate fallback refresh to prevent version collision", "nodeID", item.nodeID, "err", err)
				pipeline.RetryPostWriteRefresh(ctx, w.db, w.guard, w.log, item.nodeID)
			case pipeline.IsExpectedInheritSkip(err):
				// Not an inheritance child, read-only tier, project file, or missing: nothing to stamp.
				w.log.Debug("geotag: auto-inherit skipped", "nodeID", item.nodeID, "reason", err)
			default:
				w.log.Warn("geotag: auto-inherit metadata failed", "nodeID", item.nodeID, "err", err)
				item.attempts++
				if item.attempts < maxInheritRetries {
					retry = append(retry, item)
				}
			}
		} else if res.PlaceStamped {
			detachedCtx := context.WithoutCancel(ctx)
			if err := w.db.InTx(detachedCtx, func(q *sqlcgen.Queries) error {
				return q.MarkLocationSuggestionStamped(detachedCtx, item.nodeID)
			}); err != nil {
				w.log.Warn("geotag: mark location suggestion stamped failed", "nodeID", item.nodeID, "err", err)
			}
		}
	}
	if len(retry) > 0 {
		w.inheritMu.Lock()
		w.pendingInherit = append(retry, w.pendingInherit...)
		w.inheritMu.Unlock()
	}
	if moreBudget && ctx.Err() == nil {
		w.Kick()
	}
}

// syncNodePlaces replaces the node's place memberships with the places
// whose radius contains (lat, lon).
func syncNodePlaces(ctx context.Context, q *sqlcgen.Queries, nodeID int64, lat, lon float64, places []sqlcgen.Place) error {
	if err := q.DeleteNodePlacesForNode(ctx, nodeID); err != nil {
		return err
	}
	for _, pl := range places {
		if geo.Within(pl.Lat, pl.Lon, pl.RadiusM, lat, lon) {
			if err := q.InsertNodePlace(ctx, sqlcgen.InsertNodePlaceParams{NodeID: nodeID, PlaceID: pl.ID}); err != nil {
				return err
			}
		}
	}
	return nil
}

// SetUserLocationTx records a person's location for a node, inside the
// caller's transaction. It outranks every automatic source until cleared.
func SetUserLocationTx(ctx context.Context, q *sqlcgen.Queries, nodeID int64, lat, lon float64, userID int64) error {
	return setUserLocationTx(ctx, q, nodeID, lat, lon, userID, sql.NullInt64{})
}

// SetSuggestedLocationTx is SetUserLocationTx for a suggestion confirmed at
// its proposed point. The location is marked as an estimate, so it is shown as
// one and never becomes the basis of another suggestion.
func SetSuggestedLocationTx(ctx context.Context, q *sqlcgen.Queries, s sqlcgen.NodeLocationSuggestion, userID int64) error {
	return setUserLocationTx(ctx, q, s.NodeID, s.Lat, s.Lon, userID, sql.NullInt64{Int64: s.ID, Valid: true})
}

func setUserLocationTx(ctx context.Context, q *sqlcgen.Queries, nodeID int64, lat, lon float64, userID int64, suggestionID sql.NullInt64) error {
	if !geo.Valid(lat, lon) {
		return ErrInvalidCoordinate
	}
	if err := geo.Ready(); err != nil {
		return err
	}
	p, _ := geo.Lookup(lat, lon)
	if err := q.SetUserNodeLocation(ctx, sqlcgen.SetUserNodeLocationParams{
		NodeID: nodeID, Lat: lat, Lon: lon,
		CountryCode: p.CountryCode, Country: p.Country, Admin1: p.Admin1, City: p.City,
		GeocoderVersion: geo.Version,
		SetByUserID:     sql.NullInt64{Int64: userID, Valid: true},
		SuggestionID:    suggestionID,
	}); err != nil {
		return err
	}
	places, err := q.ListPlaces(ctx)
	if err != nil {
		return err
	}
	return syncNodePlaces(ctx, q, nodeID, lat, lon, places)
}

// ClearUserLocationTx removes a person's location for a node. It reports
// false when the node had none. The worker recomputes the automatic one on
// its next pass (call Worker.Kick after the commit).
func ClearUserLocationTx(ctx context.Context, q *sqlcgen.Queries, nodeID int64) (bool, error) {
	n, err := q.DeleteUserNodeLocation(ctx, nodeID)
	if err != nil || n == 0 {
		return false, err
	}
	return true, q.DeleteNodePlacesForNode(ctx, nodeID)
}

// ErrInvalidCoordinate is returned for a coordinate out of range or (0, 0),
// which cameras write when GPS never locked.
var ErrInvalidCoordinate = errors.New("geotag: invalid coordinate")

// RefreshPlace adds the located nodes inside place to node_places, paging
// by node id in chunks of placeRefreshChunk, each its own short writer
// transaction, so a 50 km place over a large library never holds the
// writer for long. The caller has already saved the place and cleared its
// old memberships (DeleteNodePlacesForPlace) in its own transaction. A node
// whose location changes meanwhile is re-matched by the worker, which
// rewrites that node's memberships with its location.
func RefreshPlace(ctx context.Context, database *db.DB, place sqlcgen.Place) error {
	minLat, maxLat, minLon, maxLon := geo.BoundingBox(place.Lat, place.Lon, place.RadiusM)
	var after int64
	for {
		var n int
		err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
			nodes, err := q.ListLocatedNodesInBox(ctx, sqlcgen.ListLocatedNodesInBoxParams{
				MinLat: minLat, MaxLat: maxLat, MinLon: minLon, MaxLon: maxLon,
				AfterID: after, Lim: placeRefreshChunk,
			})
			if err != nil {
				return err
			}
			n = len(nodes)
			for _, node := range nodes {
				after = node.NodeID
				if geo.Within(place.Lat, place.Lon, place.RadiusM, node.Lat, node.Lon) {
					if err := q.InsertNodePlace(ctx, sqlcgen.InsertNodePlaceParams{NodeID: node.NodeID, PlaceID: place.ID}); err != nil {
						return err
					}
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		if n < placeRefreshChunk {
			return nil
		}
	}
}

// DeletePlaceTx removes a place and its memberships. It reports false when
// no such place exists.
func DeletePlaceTx(ctx context.Context, q *sqlcgen.Queries, placeID int64) (bool, error) {
	if err := q.DeleteNodePlacesForPlace(ctx, placeID); err != nil {
		return false, err
	}
	n, err := q.DeletePlace(ctx, placeID)
	return n > 0, err
}
