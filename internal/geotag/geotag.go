// Package geotag keeps node_locations and node_places in step with the
// evidence for where each asset was shot. The Worker resolves, in order of
// precedence:
//
//  1. the node's own GPS point (exiftool node_metadata, written by scans and
//     by the agent drainer);
//  2. the first fix of a DJI .srt telemetry proxy, read from the PROXY_OF
//     edge's evidence (any review state but REJECTED: a location is
//     descriptive and authorises nothing, unlike prune);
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
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/geo"
)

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
	db        *db.DB
	log       *slog.Logger
	enabled   func() bool
	notify    func()
	batchSize int
	minGap    time.Duration
	kicks     <-chan struct{}

	kick      chan struct{}
	startOnce sync.Once
	wg        sync.WaitGroup
}

// Option configures a Worker.
type Option func(*Worker)

// WithEnabled sets the live on/off switch (metadata.autoLocation). Nil
// means always on.
func WithEnabled(fn func() bool) Option { return func(w *Worker) { w.enabled = fn } }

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

// NewWorker creates a geotag worker. log may be nil (discarding).
func NewWorker(database *db.DB, log *slog.Logger, opts ...Option) *Worker {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	w := &Worker{
		db:        database,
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
	defer func() {
		if total.Written+total.Removed > 0 {
			w.notify()
		}
	}()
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
		err = w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			places, err := q.ListPlaces(ctx)
			if err != nil {
				return fmt.Errorf("list places: %w", err)
			}
			for _, row := range rows {
				if err := applyCandidate(ctx, q, row, places, &stats); err != nil {
					return fmt.Errorf("node %d: %w", row.NodeID, err)
				}
			}
			return nil
		})
		if err != nil {
			return stats, err
		}
		after = rows[len(rows)-1].NodeID
		if len(rows) < w.batchSize {
			return stats, nil
		}
	}
}

func applyCandidate(ctx context.Context, q *sqlcgen.Queries, row sqlcgen.ListGeotagCandidatesRow, places []sqlcgen.Place, stats *Stats) error {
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
			return err
		}
		stats.Written += int(n)
		return nil
	case row.WantSource == "":
		n, err := q.DeleteDerivedNodeLocation(ctx, row.NodeID)
		if err != nil {
			return err
		}
		if n > 0 {
			stats.Removed++
			return q.DeleteNodePlacesForNode(ctx, row.NodeID)
		}
		return nil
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
		return err
	}
	if n == 0 {
		// A person set this node's location after the candidate was read.
		return nil
	}
	stats.Written++
	return syncNodePlaces(ctx, q, row.NodeID, row.WantLat, row.WantLon, places)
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
	if lat < -90 || lat > 90 || lon < -180 || lon > 180 {
		return fmt.Errorf("geotag: coordinate out of range")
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

// RefreshPlaceTx recomputes which located nodes fall inside place, inside
// the caller's transaction. Call after creating or moving a place.
func RefreshPlaceTx(ctx context.Context, q *sqlcgen.Queries, place sqlcgen.Place) error {
	if err := q.DeleteNodePlacesForPlace(ctx, place.ID); err != nil {
		return err
	}
	minLat, maxLat, minLon, maxLon := geo.BoundingBox(place.Lat, place.Lon, place.RadiusM)
	nodes, err := q.ListLocatedNodesInBox(ctx, sqlcgen.ListLocatedNodesInBoxParams{
		MinLat: minLat, MaxLat: maxLat, MinLon: minLon, MaxLon: maxLon,
	})
	if err != nil {
		return err
	}
	for _, n := range nodes {
		if geo.Within(place.Lat, place.Lon, place.RadiusM, n.Lat, n.Lon) {
			if err := q.InsertNodePlace(ctx, sqlcgen.InsertNodePlaceParams{NodeID: n.NodeID, PlaceID: place.ID}); err != nil {
				return err
			}
		}
	}
	return nil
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
