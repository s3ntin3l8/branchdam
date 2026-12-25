package geotag

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

type countingLister struct {
	pipeline.ZoneNeighbourLister
	n *int
}

func (c countingLister) ListCaptureZoneNeighbours(ctx context.Context, arg sqlcgen.ListCaptureZoneNeighboursParams) ([]sqlcgen.ListCaptureZoneNeighboursRow, error) {
	*c.n++
	return c.ZoneNeighbourLister.ListCaptureZoneNeighbours(ctx, arg)
}

// zonePhoto inserts a captured node; tzSource "" leaves the zone keys out.
func (e *env) zonePhoto(at time.Time, timeSource, tzSource string, uploader int64) int64 {
	e.t.Helper()
	id := e.node(".jpg")
	e.tx(func(q *sqlcgen.Queries) error {
		ctx := context.Background()
		if err := q.SetNodeCapturedAt(ctx, sqlcgen.SetNodeCapturedAtParams{ID: id, CapturedAtUnix: sql.NullInt64{Int64: at.Unix(), Valid: true}}); err != nil {
			return err
		}
		if uploader != 0 {
			if _, err := q.BackfillMediaNodeUploader(ctx, sqlcgen.BackfillMediaNodeUploaderParams{ID: id, UploadedByUserID: sql.NullInt64{Int64: uploader, Valid: true}}); err != nil {
				return err
			}
		}
		meta := map[string]string{"internal:capture_time_source": timeSource}
		if tzSource != "" {
			meta[pipeline.CaptureTZSourceMetadataKey] = tzSource
			meta[pipeline.CaptureTZMetadataKey] = "UTC"
		}
		for k, v := range meta {
			if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{NodeID: id, Source: "internal", Key: k, Value: v}); err != nil {
				return err
			}
		}
		return nil
	})
	return id
}

var zoneWall = time.Date(2026, 8, 8, 10, 10, 0, 0, time.UTC)

// romeAt is the instant of a Europe/Rome (UTC+2) wall time offset from zoneWall.
func romeAt(d time.Duration) time.Time { return zoneWall.Add(d - 2*time.Hour) }

func (e *env) defaultPhoto() int64 {
	e.t.Helper()
	return e.zonePhoto(zoneWall, probe.CaptureSourceExifLocal, pipeline.CaptureTZDefault, 0)
}

func (e *env) romeNeighbour(at time.Time) int64 {
	e.t.Helper()
	id := e.zonePhoto(at, probe.CaptureSourceExifOffset, "", 0)
	e.gps(id, 46.54, 11.88)
	return id
}

func (e *env) zoneSource(id int64) string {
	e.t.Helper()
	v, err := e.db.Reader.GetNodeMetadataValue(context.Background(), sqlcgen.GetNodeMetadataValueParams{
		NodeID: id, Source: "internal", Key: pipeline.CaptureTZSourceMetadataKey,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return v
}

func zoneWorker(e *env, zs *pipeline.ZoneSettings, reads *int, opts ...Option) *Worker {
	opts = append(opts, WithCaptureZones(func() pipeline.ZoneSettings { return *zs }))
	w := NewWorker(e.db, nil, nil, opts...)
	w.zoneLister = func(q *sqlcgen.Queries) pipeline.ZoneNeighbourLister { return countingLister{q, reads} }
	return w
}

func TestZoneSweepSkippedUntilSomethingChanges(t *testing.T) {
	// Each case sets up a candidate the neighbour rule cannot yet resolve and
	// returns the change that makes it resolvable.
	cases := []struct {
		name  string
		setup func(e *env) func() (candidate int64)
	}{
		{"neighbour location added", func(e *env) func() int64 {
			c := e.defaultPhoto()
			e.romeNeighbour(romeAt(-10 * time.Minute))
			n := e.zonePhoto(romeAt(10*time.Minute), probe.CaptureSourceExifOffset, "", 0)
			return func() int64 { e.gps(n, 46.545, 11.89); return c }
		}},
		{"neighbour capture time corrected", func(e *env) func() int64 {
			c := e.defaultPhoto()
			e.romeNeighbour(romeAt(-10 * time.Minute))
			n := e.romeNeighbour(romeAt(10 * time.Hour))
			return func() int64 {
				e.tx(func(q *sqlcgen.Queries) error {
					return q.SetNodeCapturedAt(context.Background(), sqlcgen.SetNodeCapturedAtParams{
						ID: n, CapturedAtUnix: sql.NullInt64{Int64: romeAt(10 * time.Minute).Unix(), Valid: true},
					})
				})
				return c
			}
		}},
		{"new default-zone photo", func(e *env) func() int64 {
			e.romeNeighbour(romeAt(-10 * time.Minute))
			e.romeNeighbour(romeAt(10 * time.Minute))
			// Stays a candidate: within the query margin, outside the window.
			e.zonePhoto(zoneWall.Add(12*time.Hour), probe.CaptureSourceExifLocal, pipeline.CaptureTZDefault, 0)
			return func() int64 { return e.defaultPhoto() }
		}},
		{"neighbour restored from trash", func(e *env) func() int64 {
			c := e.defaultPhoto()
			e.romeNeighbour(romeAt(-10 * time.Minute))
			n := e.romeNeighbour(romeAt(10 * time.Minute))
			e.tx(func(q *sqlcgen.Queries) error { return q.MarkNodeTrashed(context.Background(), n) })
			return func() int64 {
				e.tx(func(q *sqlcgen.Queries) error { return q.UntrashNode(context.Background(), n) })
				return c
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			e := newEnv(t)
			zs := &pipeline.ZoneSettings{}
			change := tc.setup(e)
			var reads int
			w := zoneWorker(e, zs, &reads)
			// A first sweep may resolve other photos; run until one finds nothing.
			for range 2 {
				if _, err := w.Run(ctx); err != nil {
					t.Fatal(err)
				}
			}
			if reads == 0 {
				t.Fatal("no neighbour read: the setup has no candidate")
			}
			reads = 0
			if _, err := w.Run(ctx); err != nil {
				t.Fatal(err)
			}
			if reads != 0 {
				t.Fatalf("unchanged sweep issued %d neighbour reads, want 0", reads)
			}
			c := change()
			if _, err := w.Run(ctx); err != nil {
				t.Fatal(err)
			}
			if got := e.zoneSource(c); got != pipeline.CaptureTZNeighbours {
				t.Fatalf("zone source = %q, want neighbours", got)
			}
		})
	}
}

// Only the settings change: the sweep must run again.
func TestZoneSweepRerunsOnSettingsChange(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.defaultPhoto()
	e.romeNeighbour(romeAt(-10 * time.Minute))
	zs := &pipeline.ZoneSettings{}
	var reads int
	w := zoneWorker(e, zs, &reads)
	for _, change := range []func(){
		func() { zs.Default = "Europe/Berlin" },
		func() { zs.Cameras = []config.CameraTimezone{{Camera: "x", Timezone: "Europe/Rome"}} },
	} {
		for range 2 {
			if _, err := w.Run(ctx); err != nil {
				t.Fatal(err)
			}
		}
		reads = 0
		change()
		if _, err := w.Run(ctx); err != nil {
			t.Fatal(err)
		}
		if reads == 0 {
			t.Fatal("settings change did not re-check")
		}
	}
}

// A change behind the cursor of a running sweep is picked up by the next one.
func TestZoneSweepChangeDuringSweepIsNotLost(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	first := e.defaultPhoto()
	e.defaultPhoto()
	e.romeNeighbour(romeAt(-10 * time.Minute))
	var reads int
	w := zoneWorker(e, &pipeline.ZoneSettings{}, &reads, WithZoneBudget(1), WithBatchSize(1))
	run := func() {
		t.Helper()
		if _, err := w.Run(ctx); err != nil {
			t.Fatal(err)
		}
	}
	run() // examines first
	if w.zoneResumePoint() != first {
		t.Fatalf("cursor = %d, want %d", w.zoneResumePoint(), first)
	}
	e.romeNeighbour(romeAt(10 * time.Minute))
	for range 3 { // rest of the sweep, then a new one
		run()
	}
	if got := e.zoneSource(first); got != pipeline.CaptureTZNeighbours {
		t.Fatalf("zone source = %q, want neighbours", got)
	}
}

// A change seen by a middle page and undone before the sweep ends leaves the
// first page's state in place, but that sweep has not proved it clean.
func TestZoneSweepRevertedChangeIsNotRecordedClean(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.defaultPhoto()
	e.defaultPhoto()
	e.romeNeighbour(romeAt(-10 * time.Minute)) // one neighbour resolves nothing
	zs := &pipeline.ZoneSettings{}
	var reads int
	w := zoneWorker(e, zs, &reads, WithZoneBudget(1), WithBatchSize(1))
	run := func() {
		t.Helper()
		if _, err := w.Run(ctx); err != nil {
			t.Fatal(err)
		}
	}
	run()
	zs.Default = "Europe/Berlin"
	run()
	zs.Default = ""
	run() // the empty last page
	if w.zoneResumePoint() != 0 {
		t.Fatalf("cursor = %d, want a finished sweep", w.zoneResumePoint())
	}
	reads = 0
	run()
	if reads == 0 {
		t.Fatal("sweep after a mixed-state sweep was skipped")
	}
}

func TestBatchedZoneNeighboursMatchSingleReads(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	alice, bob := e.attributionUser("alice"), e.attributionUser("bob")
	m := pipeline.NeighbourQueryMargin
	// Both edges of the query margin and of the neighbour window, one second
	// either side, in two zones and from two uploaders.
	i := 0
	for _, d := range []time.Duration{-m - time.Second, -m, -pipeline.NeighbourWindow - time.Second, -pipeline.NeighbourWindow,
		0, time.Minute, pipeline.NeighbourWindow, pipeline.NeighbourWindow + time.Second, m, m + time.Second, 5 * m} {
		for _, p := range []struct {
			uploader int64
			lat, lon float64
		}{{alice, 46.54, 11.88}, {bob, berlinLat, berlinLon}, {0, lisbonLat, lisbonLon}} {
			i++
			id := e.zonePhoto(romeAt(d), probe.CaptureSourceExifOffset, "", p.uploader)
			e.tx(func(q *sqlcgen.Queries) error {
				_, err := q.UpsertDerivedNodeLocation(ctx, sqlcgen.UpsertDerivedNodeLocationParams{NodeID: id, Lat: p.lat, Lon: p.lon, Source: "exif"})
				return err
			})
		}
	}
	var windows []pipeline.ZoneWindow
	var uploaders []int64
	for _, d := range []time.Duration{5 * m, 0, -m, m, 2 * m, -time.Hour, 20 * m} {
		for _, u := range []int64{alice, bob, 0} {
			// ExcludeID walks over stored neighbours so some are excluded.
			windows = append(windows, pipeline.ZoneWindow{Wall: zoneWall.Add(d), ExcludeID: int64(len(windows) % i)})
			uploaders = append(uploaders, u)
		}
	}
	got, err := pipeline.LoadZoneNeighboursBatch(ctx, e.db.Reader, windows)
	if err != nil {
		t.Fatal(err)
	}
	byID := func(a, b pipeline.ZoneNeighbour) int { return int(a.ID - b.ID) }
	for n, win := range windows {
		want, err := pipeline.LoadZoneNeighbours(ctx, e.db.Reader, win.Wall, win.ExcludeID)
		if err != nil {
			t.Fatal(err)
		}
		sorted := slices.SortedFunc(slices.Values(got[n]), byID)
		if fmt.Sprint(sorted) != fmt.Sprint(want) {
			t.Fatalf("window %d: batched %v, single %v", n, sorted, want)
		}
		choose := func(ns []pipeline.ZoneNeighbour) string {
			name, source := pipeline.ChooseCaptureZone(pipeline.ZoneSettings{}, pipeline.ZoneInput{Wall: win.Wall, Uploader: uploaders[n], Neighbours: ns})
			return name + "/" + source
		}
		if a, b := choose(got[n]), choose(want); a != b {
			t.Fatalf("window %d: batched zone %s, single %s", n, a, b)
		}
	}
}

func TestProposedNothingLoggedAtInfoOnce(t *testing.T) {
	var buf bytes.Buffer
	w := NewWorker(nil, nil, slog.New(slog.NewTextHandler(&buf, nil)))
	info := func() int { return strings.Count(buf.String(), "proposed nothing") }
	// A budgeted sweep alternates the candidate count.
	for _, c := range []int{5, 5, 3} {
		w.logSuggestionPass(context.Background(), Stats{Candidates: c})
	}
	if info() != 1 {
		t.Fatalf("info lines = %d, want 1:\n%s", info(), buf.String())
	}
	w.logSuggestionPass(context.Background(), Stats{Candidates: 5, Suggested: 1})
	w.logSuggestionPass(context.Background(), Stats{Candidates: 5})
	if info() != 2 {
		t.Fatalf("info lines = %d, want 2 after the outcome changed", info())
	}
}
