// Package geotag keeps node_locations and node_places in step with the
// evidence for where each asset was shot. The Worker resolves, in order of
// precedence:
//
//  1. the node's own GPS point (exiftool node_metadata, written by scans and
//     by the agent drainer);
//  2. the first fix of a DJI .srt telemetry proxy. The worker reads the
//     .srt file itself through storage.Guard.OpenRead, outside any
//     transaction, and caches the point as node_metadata (source
//     'internal', DJISRT:* keys). Edge evidence is never trusted for
//     coordinates: a paired device can write it. The edge may be in any
//     review state but REJECTED (a location authorises nothing, unlike
//     prune), but must satisfy the resolver's own rule: an active PROXY_OF
//     from an mp4/mov to an .srt in the same directory with the same stem;
//  3. the winning parent's location (lineage), ranked exactly as
//     pipeline.PickWinningParent.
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
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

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
	djiStatusKey = "DJISRT:Status"
	djiStampKey  = "DJISRT:Stamp"
	djiLatKey    = "DJISRT:GPSLatitude"
	djiLonKey    = "DJISRT:GPSLongitude"
)

// placeRefreshChunk bounds the nodes RefreshPlace writes per transaction.
const placeRefreshChunk = 500

// DefaultInterval is how long the worker idles between passes. A pass that
// finds nothing is one read query; Kick starts one sooner.
const DefaultInterval = 2 * time.Minute

// DefaultBatchSize bounds the nodes written per writer transaction.
const DefaultBatchSize = 200

// DefaultMinGap is the shortest time between two kicked passes: during a
// scan the SSE hub fires for every file, and a pass is a full nomination
// query.
const DefaultMinGap = 10 * time.Second

// maxRounds caps back-to-back passes within one run, so a pathological
// nomination that never settles cannot spin the loop.
const maxRounds = 16

// Worker is the background geotagger. Create with NewWorker.
type Worker struct {
	db          *db.DB
	guard       *storage.Guard
	log         *slog.Logger
	enabled     func() bool
	autoInherit func() bool
	prober      *probe.Prober
	notify      func()
	batchSize   int
	minGap      time.Duration
	kicks       <-chan struct{}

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

// NewWorker creates a geotag worker. guard reads DJI .srt files; nil
// skips that source. log may be nil (discarding).
func NewWorker(database *db.DB, guard *storage.Guard, log *slog.Logger, opts ...Option) *Worker {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	w := &Worker{
		db:        database,
		guard:     guard,
		log:       log,
		enabled:   func() bool { return true },
		notify:    func() {},
		batchSize: DefaultBatchSize,
		minGap:    DefaultMinGap,
		kick:      make(chan struct{}, 1),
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

func (w *Worker) run(ctx context.Context, interval time.Duration) {
	for {
		if ctx.Err() != nil {
			return
		}
		if w.enabled() {
			if _, err := w.Run(ctx); err != nil && ctx.Err() == nil {
				w.log.Warn("geotag: pass failed", "err", err)
			}
		}
		if !w.waitNext(ctx, interval) {
			return
		}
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
	defer func() {
		if total.Written+total.Removed > 0 {
			w.notify()
		}
	}()
	if err := w.readTelemetry(ctx); err != nil {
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
	return total, nil
}

// readTelemetry reads each unread DJI .srt candidate through the Guard,
// with no transaction open (an NFS read can block for minutes), then
// records the results in one short writer transaction per batch.
func (w *Worker) readTelemetry(ctx context.Context) error {
	if w.guard == nil || w.db == nil {
		return nil
	}
	var after int64
	for {
		rows, err := w.db.Reader.ListUnreadDJITelemetry(ctx, sqlcgen.ListUnreadDJITelemetryParams{
			AfterID: after, Lim: int64(w.batchSize),
		})
		if err != nil {
			return fmt.Errorf("list dji telemetry: %w", err)
		}
		if len(rows) == 0 {
			return nil
		}
		type result struct {
			nodeID int64
			stamp  string
			point  djisrt.Point
			ok     bool
		}
		var results []result
		for _, row := range rows {
			if err := ctx.Err(); err != nil {
				return err
			}
			pt, ok, err := w.readSRT(row.FilePath)
			if err != nil {
				// Unmounted share or permission problem: record nothing,
				// retry on a later pass.
				w.log.Debug("geotag: read .srt failed", "node", row.ID, "err", err)
				continue
			}
			results = append(results, result{nodeID: row.ID, stamp: row.Stamp, point: pt, ok: ok})
		}
		err = w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			for _, r := range results {
				status := "none"
				if r.ok {
					status = "ok"
					for k, v := range map[string]float64{djiLatKey: r.point.Latitude, djiLonKey: r.point.Longitude} {
						if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
							NodeID: r.nodeID, Source: "internal", Key: k, Value: strconv.FormatFloat(v, 'f', -1, 64),
						}); err != nil {
							return err
						}
					}
				}
				for k, v := range map[string]string{djiStatusKey: status, djiStampKey: r.stamp} {
					if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
						NodeID: r.nodeID, Source: "internal", Key: k, Value: v,
					}); err != nil {
						return err
					}
				}
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("record dji telemetry: %w", err)
		}
		after = rows[len(rows)-1].ID
		if len(rows) < w.batchSize {
			return nil
		}
	}
}

// readSRT parses the first fix of a DJI .srt. ok is false for a readable
// file that is not telemetry or has no valid fix; err is set only when the
// file could not be opened.
func (w *Worker) readSRT(path string) (djisrt.Point, bool, error) {
	f, err := w.guard.OpenRead(path)
	if err != nil {
		return djisrt.Point{}, false, err
	}
	defer func() { _ = f.Close() }()
	pt, err := djisrt.ParseFirstPoint(f)
	if err != nil || !geo.Valid(pt.Latitude, pt.Longitude) {
		return djisrt.Point{}, false, nil
	}
	return pt, true, nil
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
			w.inheritNodes(ctx, written)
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
	return true, syncNodePlaces(ctx, q, row.NodeID, row.WantLat, row.WantLon, places)
}

// inheritNodes re-runs metadata inheritance for each node whose node_locations
// row was just written, outside the writer transaction so exiftool I/O never
// holds the SQLite writer connection.
func (w *Worker) inheritNodes(ctx context.Context, nodeIDs []int64) {
	if w.autoInherit == nil || !w.autoInherit() || w.prober == nil || !w.prober.HasExiftool() {
		return
	}
	deps := pipeline.InheritDeps{
		DB:     w.db,
		Guard:  w.guard,
		Prober: w.prober,
		Log:    w.log,
	}
	for _, nodeID := range nodeIDs {
		if ctx.Err() != nil {
			return
		}
		if _, err := pipeline.InheritMetadata(ctx, deps, nodeID); err != nil {
			var rErr *pipeline.ErrPostWriteRefreshFailed
			switch {
			case errors.As(err, &rErr):
				w.log.Error("geotag: CRITICAL: auto-inherit wrote file but post-write refresh failed; retrying immediate fallback refresh to prevent version collision", "nodeID", nodeID, "err", err)
				if node, nErr := w.db.Reader.GetMediaNodeByID(ctx, nodeID); nErr == nil {
					_ = pipeline.RefreshNodeAfterInPlaceWrite(ctx, w.db, w.guard, node)
				}
			case isExpectedInheritSkip(err):
				// Not an inheritance child, read-only tier, project file, or missing: nothing to stamp.
			default:
				w.log.Warn("geotag: auto-inherit metadata failed", "nodeID", nodeID, "err", err)
			}
		}
	}
}

func isExpectedInheritSkip(err error) bool {
	var parentUnavail *pipeline.ErrParentUnavailable
	var readOnlyTier *storage.ErrReadOnlyTier
	return errors.Is(err, pipeline.ErrNoParent) ||
		errors.Is(err, pipeline.ErrIneligibleParent) ||
		errors.Is(err, pipeline.ErrIsProjectFile) ||
		errors.Is(err, pipeline.ErrChildMissing) ||
		errors.Is(err, pipeline.ErrChildTrashed) ||
		errors.Is(err, pipeline.ErrNodeNotFound) ||
		errors.As(err, &readOnlyTier) ||
		errors.As(err, &parentUnavail)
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
