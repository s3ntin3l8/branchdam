package geotag

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/djisrt"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

const (
	lisbonLat, lisbonLon = 38.7223, -9.1393
	berlinLat, berlinLon = 52.5200, 13.4050
)

type env struct {
	t      *testing.T
	db     *db.DB
	guard  *storage.Guard
	root   string
	locID  int64
	userID int64
	n      int
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "geotag.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, db: database, root: root}
	err = database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{
			Name: "exports", RootPath: root, Tier: "TIER2_EXPORTS",
		})
		if err != nil {
			return err
		}
		e.locID = loc.ID
		e.userID, err = q.EnsureSystemUser(ctx)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	e.guard = storage.NewGuard([]storage.Location{{ID: e.locID, Name: "exports", RootPath: root, Tier: "TIER2_EXPORTS"}})
	return e
}

func (e *env) tx(fn func(q *sqlcgen.Queries) error) {
	e.t.Helper()
	if err := e.db.InTx(context.Background(), fn); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) node(ext string) int64 {
	e.t.Helper()
	return e.nodeNamed(fmt.Sprintf("clip%d", e.n+1), ext)
}

// nodeNamed inserts a node at <root>/<stem><ext> (no file on disk).
func (e *env) nodeNamed(stem, ext string) int64 {
	e.t.Helper()
	e.n++
	var id int64
	e.tx(func(q *sqlcgen.Queries) error {
		path := filepath.Join(e.root, stem+ext)
		n, err := q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid:          fmt.Sprintf("node-%d", e.n),
			StorageLocationID: e.locID,
			FilePath:          path,
			FileName:          filepath.Base(path),
			FileExt:           ext,
			FilenameStem:      sql.NullString{String: stem, Valid: true},
			SizeBytes:         1,
			IndexingStatus:    "INDEXED_SHALLOW",
			GraphStatus:       "LINKED",
			LifecycleState:    "ACTIVE",
		})
		id = n.ID
		return err
	})
	return id
}

func (e *env) gps(nodeID int64, lat, lon float64) {
	e.t.Helper()
	e.tx(func(q *sqlcgen.Queries) error {
		for k, v := range map[string]float64{"Composite:GPSLatitude": lat, "Composite:GPSLongitude": lon} {
			if err := q.InsertNodeMetadata(context.Background(), sqlcgen.InsertNodeMetadataParams{
				NodeID: nodeID, Source: "exiftool", Key: k, Value: strconv.FormatFloat(v, 'f', -1, 64),
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

func (e *env) edge(parent, child int64, rel, state string, confidence float64, resolver, evidence string) int64 {
	e.t.Helper()
	var id int64
	e.tx(func(q *sqlcgen.Queries) error {
		if evidence == "" {
			evidence = "{}"
		}
		create := state
		if state == "CONFIRMED" {
			create = "NEEDS_REVIEW" // CONFIRMED needs reviewed_at: confirm below
		}
		edge, err := q.CreateMediaEdge(context.Background(), sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: parent, TargetNodeID: child, RelationshipType: rel,
			Confidence: confidence, Tier: 2, Resolver: resolver, EvidenceJson: evidence, ReviewState: create,
		})
		if err != nil {
			return err
		}
		id = edge.ID
		if state == "CONFIRMED" {
			_, err = q.ConfirmMediaEdge(context.Background(), sqlcgen.ConfirmMediaEdgeParams{
				ID: edge.ID, ReviewedBy: sql.NullString{String: "alice", Valid: true},
				ReviewSource: sql.NullString{String: "human", Valid: true},
			})
		}
		return err
	})
	return id
}

func (e *env) run() Stats {
	e.t.Helper()
	s, err := NewWorker(e.db, e.guard, nil, WithBatchSize(2)).Run(context.Background())
	if err != nil {
		e.t.Fatalf("Run: %v", err)
	}
	return s
}

func (e *env) loc(nodeID int64) (sqlcgen.NodeLocation, bool) {
	e.t.Helper()
	l, err := e.db.Reader.GetNodeLocation(context.Background(), nodeID)
	if errors.Is(err, sql.ErrNoRows) {
		return l, false
	}
	if err != nil {
		e.t.Fatal(err)
	}
	return l, true
}

func (e *env) mustLoc(nodeID int64, source, city string) sqlcgen.NodeLocation {
	e.t.Helper()
	l, ok := e.loc(nodeID)
	if !ok {
		e.t.Fatalf("node %d has no location, want %s/%s", nodeID, source, city)
	}
	if l.Source != source || l.City != city {
		e.t.Fatalf("node %d location = %s/%s, want %s/%s", nodeID, l.Source, l.City, source, city)
	}
	return l
}

func TestOwnGPSResolvesToCity(t *testing.T) {
	e := newEnv(t)
	a := e.node(".jpg")
	e.gps(a, lisbonLat, lisbonLon)
	noGPS := e.node(".jpg")

	if s := e.run(); s.Written != 1 {
		t.Fatalf("written = %d, want 1", s.Written)
	}
	l := e.mustLoc(a, "exif", "Lisbon")
	if l.CountryCode != "PT" || l.Country != "Portugal" || l.Admin1 == "" || l.SourceNodeID.Valid {
		t.Fatalf("location = %+v", l)
	}
	if _, ok := e.loc(noGPS); ok {
		t.Fatal("node without GPS got a location")
	}
	// Idle pass: nothing nominated.
	if s := e.run(); s.Written+s.Removed != 0 || s.Rounds != 1 {
		t.Fatalf("second run = %+v, want idle", s)
	}
}

func TestInvalidGPSIsIgnored(t *testing.T) {
	e := newEnv(t)
	zero := e.node(".jpg")
	e.gps(zero, 0, 0)
	ocean := e.node(".jpg")
	e.gps(ocean, 30, -40)
	e.run()
	if _, ok := e.loc(zero); ok {
		t.Fatal("(0,0) stored as a location")
	}
	// Mid-ocean is a real point with no nearby place: kept, unnamed.
	l, ok := e.loc(ocean)
	if !ok || l.City != "" || l.Country != "" {
		t.Fatalf("ocean location = %+v (ok %v)", l, ok)
	}
}

func (e *env) writeFile(name string, data []byte) {
	e.t.Helper()
	if err := os.WriteFile(filepath.Join(e.root, name), data, 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func sampleSRT(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("../djisrt/testdata/sample.srt")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// forgedDJIEvidence is what a paired device could put on an edge: the
// worker must never take coordinates from it.
var forgedDJIEvidence = fmt.Sprintf(`{"dji_telemetry":true,"gps_latitude":%v,"gps_longitude":%v}`, berlinLat, berlinLon)

func TestDJITelemetryProxyLocatesTheVideo(t *testing.T) {
	e := newEnv(t)
	video := e.nodeNamed("DJI_0001", ".mp4")
	srt := e.nodeNamed("DJI_0001", ".srt")
	e.writeFile("DJI_0001.srt", sampleSRT(t))
	// The evidence says Berlin; the file says Jacksonville. The file wins.
	edgeID := e.edge(video, srt, "PROXY_OF", "NEEDS_REVIEW", 0.85, "filename_stem", forgedDJIEvidence)

	e.run()
	l := e.mustLoc(video, "dji_srt", "Jacksonville")
	if l.SourceNodeID.Int64 != srt || l.CountryCode != "US" {
		t.Fatalf("location = %+v, want Jacksonville from srt %d", l, srt)
	}

	// A person rejects the pairing: the location goes with it.
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := q.RejectMediaEdge(context.Background(), sqlcgen.RejectMediaEdgeParams{
			ID: edgeID, ReviewedBy: sql.NullString{String: "alice", Valid: true},
			ReviewSource: sql.NullString{String: "human", Valid: true},
		})
		return err
	})
	if s := e.run(); s.Removed != 1 {
		t.Fatalf("removed = %d, want 1", s.Removed)
	}
	if _, ok := e.loc(video); ok {
		t.Fatal("location survived a rejected DJI edge")
	}
}

func TestDJITelemetryStoresTrackAndSummaryOnVideo(t *testing.T) {
	e := newEnv(t)
	video := e.nodeNamed("DJI_0010", ".mp4")
	srt := e.nodeNamed("DJI_0010", ".srt")
	b, err := os.ReadFile("../djisrt/testdata/sample_track.srt")
	if err != nil {
		t.Fatal(err)
	}
	e.writeFile("DJI_0010.srt", b)
	e.edge(video, srt, "PROXY_OF", "AUTO_ACCEPTED", 0.9, "filename_stem", "")

	e.run()

	track, err := e.db.Reader.ListNodeTrack(context.Background(), video)
	if err != nil {
		t.Fatal(err)
	}
	if len(track) != 3 {
		t.Fatalf("len(track) = %d, want 3 downsampled points", len(track))
	}
	if track[0].TMs != 500 || track[len(track)-1].TMs != 2350 {
		t.Fatalf("track t_ms endpoints = [%d, %d], want [500, 2350]", track[0].TMs, track[len(track)-1].TMs)
	}

	meta, err := e.db.Reader.ListNodeMetadata(context.Background(), video)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, m := range meta {
		if m.Source == "internal" {
			got[m.Key] = m.Value
		}
	}
	if got[djiMaxAltRelKey] != "25.500" {
		t.Errorf("DJISRT:MaxAltRel = %q, want 25.500", got[djiMaxAltRelKey])
	}
	if got[djiMaxAltAbsKey] != "-13.300" {
		t.Errorf("DJISRT:MaxAltAbs = %q, want -13.300", got[djiMaxAltAbsKey])
	}
	if got[djiDistanceMKey] == "" || got[djiDistanceMKey] == "0.00" {
		t.Errorf("DJISRT:DistanceM = %q, want > 0", got[djiDistanceMKey])
	}
	if got[djiBBoxKey] == "" {
		t.Errorf("DJISRT:BBox missing")
	}
	if got[djiISOKey] != "800" {
		t.Errorf("DJISRT:ISO = %q, want 800", got[djiISOKey])
	}
	if got[djiShutterKey] != "1/250.0" {
		t.Errorf("DJISRT:Shutter = %q, want 1/250.0", got[djiShutterKey])
	}
	if got[djiFNumKey] != "1.7" {
		t.Errorf("DJISRT:FNum = %q, want 1.7", got[djiFNumKey])
	}

	// Re-reading an updated .srt without exposure fields must delete stale
	// exposure keys via writeOptionalMetaTx.
	e.writeFile("DJI_0010.srt", []byte(
		"1\n00:00:00,500 --> 00:00:00,533\n[latitude: 30.335100] [longitude: -81.655500] [rel_alt: 12.000 abs_alt: -26.800]\n",
	))
	e.tx(func(q *sqlcgen.Queries) error {
		return q.InsertNodeMetadata(context.Background(), sqlcgen.InsertNodeMetadataParams{
			NodeID: srt, Source: "internal", Key: djiStampKey, Value: "stale",
		})
	})
	e.run()

	meta, err = e.db.Reader.ListNodeMetadata(context.Background(), video)
	if err != nil {
		t.Fatal(err)
	}
	got = map[string]string{}
	for _, m := range meta {
		if m.Source == "internal" {
			got[m.Key] = m.Value
		}
	}
	if got[djiMaxAltRelKey] != "12.000" {
		t.Errorf("DJISRT:MaxAltRel after re-read = %q, want 12.000", got[djiMaxAltRelKey])
	}
	for _, k := range []string{djiISOKey, djiShutterKey, djiFNumKey} {
		if v, ok := got[k]; ok {
			t.Errorf("%s survived re-read without exposure fields: %q", k, v)
		}
	}

	// Replacing the .srt with an ordinary non-telemetry subtitle must remove
	// previously derived node_tracks rows and DJISRT:* summary keys.
	e.writeFile("DJI_0010.srt", []byte("1\n00:00:00,000 --> 00:00:01,000\njust a subtitle\n"))
	e.tx(func(q *sqlcgen.Queries) error {
		return q.InsertNodeMetadata(context.Background(), sqlcgen.InsertNodeMetadataParams{
			NodeID: srt, Source: "internal", Key: djiStampKey, Value: "stale-again",
		})
	})
	e.run()

	track, err = e.db.Reader.ListNodeTrack(context.Background(), video)
	if err != nil {
		t.Fatal(err)
	}
	if len(track) != 0 {
		t.Errorf("len(track) after non-telemetry re-read = %d, want 0", len(track))
	}
	meta, err = e.db.Reader.ListNodeMetadata(context.Background(), video)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range meta {
		if m.Source != "internal" {
			continue
		}
		switch m.Key {
		case djiMaxAltRelKey, djiMaxAltAbsKey, djiDistanceMKey, djiBBoxKey, djiISOKey, djiShutterKey, djiFNumKey:
			t.Errorf("%s survived non-telemetry re-read: %q", m.Key, m.Value)
		}
	}
	srtMeta, err := e.db.Reader.ListNodeMetadata(context.Background(), srt)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range srtMeta {
		if m.Source == "internal" && (m.Key == djiLatKey || m.Key == djiLonKey) {
			t.Errorf("%s on srt survived non-telemetry re-read: %q", m.Key, m.Value)
		}
	}
}

func TestDJITelemetryDuplicateTimestampDoesNotAbortWorker(t *testing.T) {
	e := newEnv(t)
	video := e.nodeNamed("DJI_0011", ".mp4")
	srt := e.nodeNamed("DJI_0011", ".srt")
	e.writeFile("DJI_0011.srt", []byte(
		"1\n00:00:00,500 --> 00:00:00,600\n[latitude: 30.335100] [longitude: -81.655500] [rel_alt: 5.000]\n\n"+
			"2\n00:00:01,500 --> 00:00:01,600\n[latitude: 30.335200] [longitude: -81.655400] [rel_alt: 10.000]\n\n"+
			"3\n00:00:01,500 --> 00:00:01,700\n[latitude: 30.335300] [longitude: -81.655300] [rel_alt: 12.000]\n",
	))
	e.edge(video, srt, "PROXY_OF", "AUTO_ACCEPTED", 0.9, "filename_stem", "")

	e.run()

	track, err := e.db.Reader.ListNodeTrack(context.Background(), video)
	if err != nil {
		t.Fatal(err)
	}
	if len(track) != 2 {
		t.Fatalf("len(track) = %d, want 2", len(track))
	}
	if track[0].TMs != 500 || track[1].TMs != 1500 || track[0].TMs >= track[1].TMs {
		t.Fatalf("track t_ms = [%d, %d], want strictly increasing [500, 1500]", track[0].TMs, track[1].TMs)
	}
	if track[1].Lat != 30.3353 || track[1].Lon != -81.6553 {
		t.Fatalf("surviving duplicate-t_ms point = (%v, %v), want last cue (30.3353, -81.6553)", track[1].Lat, track[1].Lon)
	}
	if _, ok := e.loc(video); !ok {
		t.Fatal("video has no node_locations row after duplicate-t_ms .srt")
	}
	if s := e.run(); s.Written+s.Removed != 0 || s.Rounds != 1 {
		t.Fatalf("second run = %+v, want idle", s)
	}
}

func TestRecordTrackForPairedVideosTx_DuplicateTimestampUpserts(t *testing.T) {
	e := newEnv(t)
	video := e.nodeNamed("DJI_0012", ".mp4")
	srt := e.nodeNamed("DJI_0012", ".srt")
	e.edge(video, srt, "PROXY_OF", "AUTO_ACCEPTED", 0.9, "filename_stem", "")

	track := []djisrt.Frame{
		{TimeOffsetMs: 1500, Latitude: 30.3352, Longitude: -81.6554},
		{TimeOffsetMs: 1500, Latitude: 30.3353, Longitude: -81.6553},
	}
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := writeVideoTrackTx(context.Background(), q, video, track)
		return err
	})

	rows, err := e.db.Reader.ListNodeTrack(context.Background(), video)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1", len(rows))
	}
	if rows[0].Lat != 30.3353 || rows[0].Lon != -81.6553 {
		t.Fatalf("upserted row = (%v, %v), want (30.3353, -81.6553)", rows[0].Lat, rows[0].Lon)
	}
}

// A device can attach a PROXY_OF edge with any evidence to a node it does
// not own. Without telemetry in a file next to the video, nothing happens.
func TestDJIEvidenceAloneLocatesNothing(t *testing.T) {
	e := newEnv(t)
	victim := e.nodeNamed("victim", ".mp4")
	plain := e.nodeNamed("victim", ".srt")
	e.writeFile("victim.srt", []byte("1\n00:00:01,000 --> 00:00:02,000\nJust a subtitle\n"))
	e.edge(victim, plain, "PROXY_OF", "AUTO_ACCEPTED", 0.9, "filename_stem", forgedDJIEvidence)
	missing := e.nodeNamed("nofile", ".mp4")
	ghost := e.nodeNamed("nofile", ".srt") // no file on disk
	e.edge(missing, ghost, "PROXY_OF", "AUTO_ACCEPTED", 0.9, "filename_stem", forgedDJIEvidence)
	elsewhere := e.nodeNamed("other", ".mp4")
	e.edge(elsewhere, plain, "PROXY_OF", "AUTO_ACCEPTED", 0.9, "agent", forgedDJIEvidence) // stem differs

	w := NewWorker(e.db, e.guard, nil, WithNotify(func() {
		t.Error("classifying an ordinary subtitle should not notify")
	}))
	if _, err := w.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{victim, missing, elsewhere} {
		if l, ok := e.loc(id); ok {
			t.Fatalf("node %d located from forged evidence: %+v", id, l)
		}
	}
	// The subtitle was read once and remembered as not telemetry; the
	// missing file was not marked and will be retried.
	rows, err := e.db.Reader.ListDJITrackCandidates(context.Background(), sqlcgen.ListDJITrackCandidatesParams{Lim: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].SrtID != ghost {
		t.Fatalf("unread telemetry = %+v, want only the missing file", rows)
	}
}

func TestOwnGPSBeatsDJI(t *testing.T) {
	e := newEnv(t)
	video := e.nodeNamed("DJI_0002", ".mp4")
	e.gps(video, lisbonLat, lisbonLon)
	srt := e.nodeNamed("DJI_0002", ".srt")
	e.edge(video, srt, "PROXY_OF", "AUTO_ACCEPTED", 0.9, "filename_stem", "")
	e.run()
	e.writeFile("DJI_0002.srt", sampleSRT(t))

	// A new track must refresh the browser even when EXIF already supplied
	// the video's pin and no location row changes.
	notifications := 0
	w := NewWorker(e.db, e.guard, nil, WithNotify(func() { notifications++ }))
	runAndCheck := func() {
		t.Helper()
		notifications = 0
		stats, err := w.Run(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if stats.Written != 0 || stats.Removed != 0 || stats.Suggested != 0 {
			t.Fatalf("unexpected location changes: %+v", stats)
		}
		if notifications != 1 {
			t.Fatalf("notifications = %d, want 1 after changing the track", notifications)
		}
	}
	runAndCheck()

	// Clearing a previous track must also refresh the browser even when
	// the EXIF location remains.
	e.writeFile("DJI_0002.srt", []byte("1\n00:00:00,000 --> 00:00:01,000\njust a subtitle\n"))
	e.tx(func(q *sqlcgen.Queries) error {
		return q.InsertNodeMetadata(t.Context(), sqlcgen.InsertNodeMetadataParams{
			NodeID: srt, Source: "internal", Key: djiStampKey, Value: "stale",
		})
	})
	runAndCheck()
	e.mustLoc(video, "exif", "Lisbon")
}

// Resolve snapshots deactivate edges (is_active = 0) instead of deleting
// them; an inactive edge must not carry a location.
func TestInactiveEdgesAreIgnored(t *testing.T) {
	e := newEnv(t)
	parent := e.node(".mov")
	e.gps(parent, lisbonLat, lisbonLon)
	child := e.node(".mp4")
	edgeID := e.edge(parent, child, "DERIVED_FROM", "AUTO_ACCEPTED", 1, "resolve_project_db", "")
	e.run()
	e.mustLoc(child, "lineage", "Lisbon")

	e.tx(func(q *sqlcgen.Queries) error {
		return q.InactivateResolveEdge(context.Background(), edgeID)
	})
	e.run()
	if l, ok := e.loc(child); ok {
		t.Fatalf("inactive edge still locates the child: %+v", l)
	}
}

func TestLineageMultiHopAndPropagation(t *testing.T) {
	e := newEnv(t)
	master := e.node(".mov")
	export := e.node(".mp4")
	proxy := e.node(".mp4")
	// Inserted child-first so convergence needs a second round, not just
	// node-id order.
	e.edge(export, proxy, "PROXY_OF", "AUTO_ACCEPTED", 0.95, "filename_stem", "")
	e.edge(master, export, "DERIVED_FROM", "CONFIRMED", 0.9, "manual", "")
	e.gps(master, lisbonLat, lisbonLon)

	e.run()
	e.mustLoc(master, "exif", "Lisbon")
	if l := e.mustLoc(export, "lineage", "Lisbon"); l.SourceNodeID.Int64 != master {
		t.Fatalf("export source = %v, want master", l.SourceNodeID)
	}
	if l := e.mustLoc(proxy, "lineage", "Lisbon"); l.SourceNodeID.Int64 != export {
		t.Fatalf("proxy source = %v, want export", l.SourceNodeID)
	}

	// The master's GPS is corrected: the whole chain follows.
	e.tx(func(q *sqlcgen.Queries) error {
		for k, v := range map[string]float64{"Composite:GPSLatitude": berlinLat, "Composite:GPSLongitude": berlinLon} {
			if err := q.InsertNodeMetadata(context.Background(), sqlcgen.InsertNodeMetadataParams{
				NodeID: master, Source: "exiftool", Key: k, Value: strconv.FormatFloat(v, 'f', -1, 64),
			}); err != nil {
				return err
			}
		}
		return nil
	})
	e.run()
	e.mustLoc(proxy, "lineage", "Berlin")
}

func TestLineageIgnoresUnreviewedAndTier3Parents(t *testing.T) {
	e := newEnv(t)
	parent := e.node(".mov")
	e.gps(parent, lisbonLat, lisbonLon)
	child := e.node(".mp4")
	e.edge(parent, child, "DERIVED_FROM", "NEEDS_REVIEW", 0.8, "filename_stem", "")
	dup := e.node(".mp4")
	e.edge(parent, dup, "DUPLICATE_OF", "AUTO_ACCEPTED", 0.99, "hash", "")
	e.run()
	if _, ok := e.loc(child); ok {
		t.Fatal("child located through a NEEDS_REVIEW edge")
	}
	if _, ok := e.loc(dup); ok {
		t.Fatal("DUPLICATE_OF is not ancestry")
	}
}

// The SQL winner must agree with pipeline.PickWinningParent, the rule
// metadata inheritance uses.
func TestWinningParentMatchesPipeline(t *testing.T) {
	cases := []struct {
		name  string
		edges []struct {
			conf     float64
			resolver string
		}
	}{
		{"higher confidence", []struct {
			conf     float64
			resolver string
		}{{0.91, "sidecar"}, {0.95, "sidecar"}}},
		{"manual beats automatic at equal confidence", []struct {
			conf     float64
			resolver string
		}{{0.95, "sidecar"}, {0.95, "manual"}}},
		{"newest manual wins", []struct {
			conf     float64
			resolver string
		}{{0.95, "manual"}, {0.95, "manual"}}},
		{"oldest automatic wins", []struct {
			conf     float64
			resolver string
		}{{0.95, "sidecar"}, {0.95, "xmp"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			child := e.node(".mp4")
			cities := [][2]float64{{lisbonLat, lisbonLon}, {berlinLat, berlinLon}}
			for i, ed := range tc.edges {
				p := e.node(".mov")
				e.gps(p, cities[i][0], cities[i][1])
				e.edge(p, child, "DERIVED_FROM", "CONFIRMED", ed.conf, ed.resolver, "")
			}
			e.run()
			edges, err := e.db.Reader.ListEdgesByTarget(context.Background(), child)
			if err != nil {
				t.Fatal(err)
			}
			want := pipeline.PickWinningParent(edges)
			l, ok := e.loc(child)
			if !ok || want == nil || l.SourceNodeID.Int64 != want.SourceNodeID {
				t.Fatalf("location source %v, PickWinningParent %+v", l.SourceNodeID, want)
			}
		})
	}
}

func TestUserLocationOutranksAndClears(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a := e.node(".jpg")
	e.gps(a, lisbonLat, lisbonLon)
	e.run()

	e.tx(func(q *sqlcgen.Queries) error { return SetUserLocationTx(ctx, q, a, berlinLat, berlinLon, e.userID) })
	if s := e.run(); s.Written+s.Removed != 0 {
		t.Fatalf("worker touched a user location: %+v", s)
	}
	l := e.mustLoc(a, "user", "Berlin")
	if l.SetByUserID.Int64 != e.userID {
		t.Fatalf("set_by = %v", l.SetByUserID)
	}

	// A stale geocoder version refreshes the names, keeps the coordinates.
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := q.RegeocodeUserNodeLocation(ctx, sqlcgen.RegeocodeUserNodeLocationParams{NodeID: a, City: "Old", GeocoderVersion: 0})
		return err
	})
	e.run()
	if l := e.mustLoc(a, "user", "Berlin"); l.Lat != berlinLat {
		t.Fatalf("user coordinates changed: %+v", l)
	}

	var cleared bool
	e.tx(func(q *sqlcgen.Queries) (err error) { cleared, err = ClearUserLocationTx(ctx, q, a); return err })
	if !cleared {
		t.Fatal("ClearUserLocationTx reported nothing to clear")
	}
	e.run()
	e.mustLoc(a, "exif", "Lisbon")
}

func TestTrashedNodesAreSkipped(t *testing.T) {
	e := newEnv(t)
	a := e.node(".jpg")
	e.gps(a, lisbonLat, lisbonLon)
	e.tx(func(q *sqlcgen.Queries) error { return q.MarkNodeTrashed(context.Background(), a) })
	e.run()
	if _, ok := e.loc(a); ok {
		t.Fatal("trashed node located")
	}
}

func TestPlacesMembershipAndSearch(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	inside := e.node(".jpg")
	e.gps(inside, lisbonLat, lisbonLon)
	outside := e.node(".jpg")
	e.gps(outside, lisbonLat+0.01, lisbonLon) // ~1.1 km north
	e.run()

	var place sqlcgen.Place
	e.tx(func(q *sqlcgen.Queries) (err error) {
		place, err = q.InsertPlace(ctx, sqlcgen.InsertPlaceParams{
			Name: "Studio", Lat: lisbonLat, Lon: lisbonLon, RadiusM: 500, CreatedByUserID: e.userID,
		})
		return err
	})
	if err := RefreshPlace(ctx, e.db, place); err != nil {
		t.Fatal(err)
	}
	places := func(id int64) []sqlcgen.ListNodePlacesRow {
		rows, err := e.db.Reader.ListNodePlaces(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	if got := places(inside); len(got) != 1 || got[0].Name != "Studio" {
		t.Fatalf("inside places = %+v", got)
	}
	if got := places(outside); len(got) != 0 {
		t.Fatalf("outside places = %+v", got)
	}

	search := func(location string) []int64 {
		rows, err := e.db.Reader.ListMediaNodes(ctx, sqlcgen.ListMediaNodesParams{
			Limit: 50, Location: sql.NullString{String: location, Valid: true},
		})
		if err != nil {
			t.Fatal(err)
		}
		var ids []int64
		for _, r := range rows {
			ids = append(ids, r.MediaNode.ID)
		}
		return ids
	}
	if got := search("studio"); len(got) != 1 || got[0] != inside {
		t.Fatalf("location=studio -> %v", got)
	}
	if got := search("pt"); len(got) != 2 {
		t.Fatalf("location=pt -> %v", got)
	}

	// Grow the place: both inside. A later GPS point picks it up through
	// the worker, too.
	e.tx(func(q *sqlcgen.Queries) (err error) {
		place, err = q.UpdatePlace(ctx, sqlcgen.UpdatePlaceParams{ID: place.ID, Name: "Studio", Lat: lisbonLat, Lon: lisbonLon, RadiusM: 2000})
		if err != nil {
			return err
		}
		return q.DeleteNodePlacesForPlace(ctx, place.ID)
	})
	if err := RefreshPlace(ctx, e.db, place); err != nil {
		t.Fatal(err)
	}
	if got := places(outside); len(got) != 1 {
		t.Fatalf("after growing, outside places = %+v", got)
	}
	late := e.node(".jpg")
	e.gps(late, lisbonLat, lisbonLon+0.001)
	e.run()
	if got := places(late); len(got) != 1 {
		t.Fatalf("late node places = %+v", got)
	}

	var deleted bool
	e.tx(func(q *sqlcgen.Queries) (err error) { deleted, err = DeletePlaceTx(ctx, q, place.ID); return err })
	if !deleted || len(places(inside)) != 0 {
		t.Fatalf("delete place: deleted=%v places=%v", deleted, places(inside))
	}
}

func TestStartWaitAndKick(t *testing.T) {
	e := newEnv(t)
	a := e.node(".jpg")
	e.gps(a, lisbonLat, lisbonLon)
	notified := make(chan struct{}, 4)
	kicks := make(chan struct{}, 1)
	w := NewWorker(e.db, e.guard, nil, WithMinGap(time.Millisecond), WithKicks(kicks),
		WithNotify(func() { notified <- struct{}{} }))
	ctx, cancel := context.WithCancel(context.Background())
	w.Start(ctx, time.Hour)
	select {
	case <-notified:
	case <-time.After(5 * time.Second):
		t.Fatal("first pass never notified")
	}
	b := e.node(".jpg")
	e.gps(b, berlinLat, berlinLon)
	kicks <- struct{}{}
	select {
	case <-notified:
	case <-time.After(5 * time.Second):
		t.Fatal("kicked pass never notified")
	}
	e.mustLoc(b, "exif", "Berlin")
	cancel()
	done := make(chan struct{})
	go func() { w.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Wait did not return after cancel")
	}
}

func TestDisabledWorkerDoesNothing(t *testing.T) {
	e := newEnv(t)
	a := e.node(".jpg")
	e.gps(a, lisbonLat, lisbonLon)
	w := NewWorker(e.db, e.guard, nil, WithEnabled(func() bool { return false }))
	ctx, cancel := context.WithCancel(context.Background())
	w.Start(ctx, time.Hour)
	time.Sleep(50 * time.Millisecond)
	cancel()
	w.Wait()
	if _, ok := e.loc(a); ok {
		t.Fatal("disabled worker wrote a location")
	}
}

// A .srt read mid-copy (no fix yet) is cached as "none", but once a scan
// records the finished file's new mtime/size it is read again.
func TestDJITelemetryRereadAfterFileChanges(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	video := e.nodeNamed("DJI_0003", ".mp4")
	srt := e.nodeNamed("DJI_0003", ".srt")
	full := sampleSRT(t)
	e.writeFile("DJI_0003.srt", full[:40]) // truncated before the first fix
	e.edge(video, srt, "PROXY_OF", "AUTO_ACCEPTED", 0.9, "filename_stem", "")
	e.run()
	if _, ok := e.loc(video); ok {
		t.Fatal("located from a truncated .srt")
	}
	e.run() // cached as none: not read again while unchanged
	rows, err := e.db.Reader.ListDJITrackCandidates(ctx, sqlcgen.ListDJITrackCandidatesParams{Lim: 10})
	if err != nil || len(rows) != 0 {
		t.Fatalf("unread = %+v, %v; want none while the file is unchanged", rows, err)
	}

	e.writeFile("DJI_0003.srt", full)
	e.tx(func(q *sqlcgen.Queries) error {
		// What a rescan records for the finished copy.
		hash := "fedcba9876543210"
		return q.RefreshMediaNodeAfterInPlaceWrite(ctx, sqlcgen.RefreshMediaNodeAfterInPlaceWriteParams{
			ID: srt, SizeBytes: int64(len(full)), MtimeUnix: 1_700_000_000, FastHash: &hash,
		})
	})
	e.run()
	e.mustLoc(video, "dji_srt", "Jacksonville")
}

// RefreshPlace pages: a place bigger than one chunk still gets every node.
func TestRefreshPlaceAcrossChunks(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	const n = placeRefreshChunk + 37
	e.tx(func(q *sqlcgen.Queries) error {
		for i := 0; i < n; i++ {
			node, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: fmt.Sprintf("bulk-%d", i), StorageLocationID: e.locID,
				FilePath: filepath.Join(e.root, fmt.Sprintf("bulk%d.jpg", i)), FileName: fmt.Sprintf("bulk%d.jpg", i),
				FileExt: ".jpg", IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			if err := SetUserLocationTx(ctx, q, node.ID, lisbonLat, lisbonLon+float64(i)*1e-6, e.userID); err != nil {
				return err
			}
		}
		return nil
	})
	var place sqlcgen.Place
	e.tx(func(q *sqlcgen.Queries) (err error) {
		place, err = q.InsertPlace(ctx, sqlcgen.InsertPlaceParams{Name: "Big", Lat: lisbonLat, Lon: lisbonLon, RadiusM: 1000, CreatedByUserID: e.userID})
		return err
	})
	if err := RefreshPlace(ctx, e.db, place); err != nil {
		t.Fatal(err)
	}
	facets, err := e.db.Reader.ListPlaceFacets(ctx)
	if err != nil || len(facets) != 1 || facets[0].Count != n {
		t.Fatalf("place facets = %+v, %v; want %d members", facets, err, n)
	}
}

func TestSetUserLocationRejectsNoFix(t *testing.T) {
	e := newEnv(t)
	a := e.node(".jpg")
	err := e.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		return SetUserLocationTx(context.Background(), q, a, 0, 0, e.userID)
	})
	if !errors.Is(err, ErrInvalidCoordinate) {
		t.Fatalf("err = %v, want ErrInvalidCoordinate", err)
	}
}

const parisLat, parisLon = 48.8566, 2.3522

// exiftoolDouble installs a test double for exiftool on PATH, matching the
// double in internal/pipeline/inherit_test.go.
func exiftoolDouble(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	logPath := filepath.Join(dir, "writes.log")
	script := `#!/bin/sh
mode=read
path=""
seen=0
for arg in "$@"; do
  if [ "$arg" = "-overwrite_original" ]; then
    mode=write
  fi
  if [ "$seen" = 1 ]; then
    path="$arg"
    break
  fi
  if [ "$arg" = "--" ]; then
    seen=1
  fi
done
if [ "$mode" = write ]; then
  for arg in "$@"; do
    case "$arg" in
      ?*=*)
        printf '%s\n' "$arg" >> "$EXIFTOOL_WRITE_LOG"
        printf '%s\n' "${arg#-}" >> "$path"
        ;;
    esac
  done
  echo "1 image files updated"
  exit 0
fi
tags=""
while IFS= read -r line; do
  case "$line" in
    *:*=*)
      name="${line%%=*}"
      value="${line#*=}"
      case "$name" in
        XMP-*:*) key="XMP:${name#*:}" ;;
        *) key="$name" ;;
      esac
      value=$(printf '%s' "$value" | sed 's/\\/\\\\/g; s/"/\\"/g')
      if [ -z "$tags" ]; then
        tags="\"$key\":\"$value\""
      else
        tags="$tags,\"$key\":\"$value\""
      fi
      ;;
  esac
done < "$path"
if [ -z "$tags" ]; then
  printf '[{"SourceFile":"%s"}]\n' "$path"
else
  printf '[{"SourceFile":"%s",%s}]\n' "$path" "$tags"
fi
exit 0
`
	if err := os.WriteFile(filepath.Join(dir, "exiftool"), []byte(script), 0o755); err != nil {
		t.Fatalf("write exiftool double: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("EXIFTOOL_WRITE_LOG", logPath)
	return logPath
}

func writtenTags(t *testing.T, logPath string) []string {
	t.Helper()
	data, err := os.ReadFile(logPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatalf("read exiftool write log: %v", err)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func hasWrittenTag(tags []string, want string) bool {
	for _, t := range tags {
		if t == want {
			return true
		}
	}
	return false
}

func hasWrittenKeyPrefix(tags []string, prefix string) bool {
	for _, t := range tags {
		if strings.HasPrefix(t, prefix) {
			return true
		}
	}
	return false
}

// waitForWrittenTag waits until the exiftool double has logged the tag. The
// worker stamps in the background, so the write lands a moment after the
// queue is handed over.
func waitForWrittenTag(t *testing.T, logPath, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		tags := writtenTags(t, logPath)
		if hasWrittenTag(tags, want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %q, got %v", want, tags)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestWorkerStampsResolvedPlaceIntoInheritanceChild(t *testing.T) {
	t.Run("stamps child's own resolved place, not parent's", func(t *testing.T) {
		e := newEnv(t)
		writeLog := exiftoolDouble(t)
		prober := probe.New()

		parent := e.nodeNamed("parent", ".jpg")
		child := e.nodeNamed("child", ".jpg")
		e.writeFile("parent.jpg", []byte("parent bytes\n"))
		e.writeFile("child.jpg", []byte("child bytes\n"))

		// Parent was shot in Berlin, child has its own GPS in Paris.
		e.gps(parent, berlinLat, berlinLon)
		e.gps(child, parisLat, parisLon)
		e.edge(parent, child, "DERIVED_FROM", "AUTO_ACCEPTED", 0.95, "test", "")

		w := NewWorker(e.db, e.guard, nil, WithBatchSize(10), WithAutoInherit(func() bool { return true }, prober))
		stats, err := w.Run(context.Background())
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if stats.Written != 2 {
			t.Fatalf("stats.Written = %d, want 2", stats.Written)
		}

		// Child must be stamped with Paris (its own resolved place), not Berlin.
		writes := writtenTags(t, writeLog)
		for _, want := range []string{
			"-XMP-iptcExt:LocationShownCity=Paris",
			"-XMP-photoshop:City=Paris",
			"-XMP-photoshop:Country=France",
			"-XMP-iptcCore:CountryCode=FR",
		} {
			if !hasWrittenTag(writes, want) {
				t.Errorf("missing write %q in %v", want, writes)
			}
		}
		if hasWrittenTag(writes, "-XMP-photoshop:City=Berlin") {
			t.Errorf("child was stamped with parent's place Berlin: %v", writes)
		}

		// A second pass changes nothing and must not re-inherit.
		if err := os.RemoveAll(writeLog); err != nil {
			t.Fatal(err)
		}
		stats, err = w.Run(context.Background())
		if err != nil {
			t.Fatalf("second Run: %v", err)
		}
		if stats.Written != 0 {
			t.Fatalf("second stats.Written = %d, want 0", stats.Written)
		}
		if got := writtenTags(t, writeLog); len(got) != 0 {
			t.Errorf("second pass must not write anything, got %v", got)
		}
	})

	t.Run("does not overwrite a place field the file already carries", func(t *testing.T) {
		e := newEnv(t)
		writeLog := exiftoolDouble(t)
		prober := probe.New()

		parent := e.nodeNamed("parent", ".jpg")
		child := e.nodeNamed("child", ".jpg")
		e.writeFile("parent.jpg", []byte("parent bytes\n"))
		e.writeFile("child.jpg", []byte("XMP-photoshop:City=Montmartre\n"))

		e.gps(parent, berlinLat, berlinLon)
		e.gps(child, parisLat, parisLon)
		e.edge(parent, child, "DERIVED_FROM", "AUTO_ACCEPTED", 0.95, "test", "")

		w := NewWorker(e.db, e.guard, nil, WithBatchSize(10), WithAutoInherit(func() bool { return true }, prober))
		if _, err := w.Run(context.Background()); err != nil {
			t.Fatalf("Run: %v", err)
		}

		writes := writtenTags(t, writeLog)
		if hasWrittenKeyPrefix(writes, "-XMP-photoshop:City=") || hasWrittenKeyPrefix(writes, "-XMP-iptcExt:LocationShownCity=") {
			t.Errorf("must not overwrite city the file already carries, got %v", writes)
		}
		if !hasWrittenTag(writes, "-XMP-photoshop:Country=France") || !hasWrittenTag(writes, "-XMP-iptcCore:CountryCode=FR") {
			t.Errorf("missing missing-field writes in %v", writes)
		}
	})

	t.Run("writes no file when metadata.autoInherit is off", func(t *testing.T) {
		e := newEnv(t)
		writeLog := exiftoolDouble(t)
		prober := probe.New()

		parent := e.nodeNamed("parent", ".jpg")
		child := e.nodeNamed("child", ".jpg")
		e.writeFile("parent.jpg", []byte("parent bytes\n"))
		e.writeFile("child.jpg", []byte("child bytes\n"))

		e.gps(parent, berlinLat, berlinLon)
		e.gps(child, parisLat, parisLon)
		e.edge(parent, child, "DERIVED_FROM", "AUTO_ACCEPTED", 0.95, "test", "")

		w := NewWorker(e.db, e.guard, nil, WithBatchSize(10), WithAutoInherit(func() bool { return false }, prober))
		stats, err := w.Run(context.Background())
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if stats.Written != 2 {
			t.Fatalf("stats.Written = %d, want 2", stats.Written)
		}
		if got := writtenTags(t, writeLog); len(got) != 0 {
			t.Errorf("autoInherit off must write no file, got %v", got)
		}
	})

	t.Run("writes no file on a read-only tier", func(t *testing.T) {
		e := newEnv(t)
		writeLog := exiftoolDouble(t)
		prober := probe.New()

		roRoot, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		var roLocID int64
		e.tx(func(q *sqlcgen.Queries) error {
			loc, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
				Name: "ro-exports", RootPath: roRoot, Tier: "TIER2_EXPORTS", ReadOnly: 1,
			})
			roLocID = loc.ID
			return err
		})
		guard := storage.NewGuard([]storage.Location{
			{ID: e.locID, Name: "exports", RootPath: e.root, Tier: "TIER2_EXPORTS"},
			{ID: roLocID, Name: "ro-exports", RootPath: roRoot, Tier: "TIER2_EXPORTS", ReadOnly: true},
		})

		parent := e.nodeNamed("parent", ".jpg")
		e.writeFile("parent.jpg", []byte("parent bytes\n"))
		e.gps(parent, berlinLat, berlinLon)

		roChildPath := filepath.Join(roRoot, "ro_child.jpg")
		if err := os.WriteFile(roChildPath, []byte("ro child bytes\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		var roChild int64
		e.tx(func(q *sqlcgen.Queries) error {
			n, err := q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
				NodeUuid: "ro-child-uuid", StorageLocationID: roLocID,
				FilePath: roChildPath, FileName: "ro_child.jpg", FileExt: ".jpg",
				SizeBytes: 15, IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
			})
			roChild = n.ID
			return err
		})
		e.gps(roChild, parisLat, parisLon)
		e.edge(parent, roChild, "DERIVED_FROM", "AUTO_ACCEPTED", 0.95, "test", "")

		w := NewWorker(e.db, guard, nil, WithBatchSize(10), WithAutoInherit(func() bool { return true }, prober))
		stats, err := w.Run(context.Background())
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if stats.Written != 2 {
			t.Fatalf("stats.Written = %d, want 2", stats.Written)
		}
		if got := writtenTags(t, writeLog); len(got) != 0 {
			t.Errorf("read-only tier must not be written to, got %v", got)
		}
	})

	t.Run("does not touch a node with no winning parent edge", func(t *testing.T) {
		e := newEnv(t)
		writeLog := exiftoolDouble(t)
		prober := probe.New()

		standalone := e.nodeNamed("standalone", ".jpg")
		e.writeFile("standalone.jpg", []byte("standalone bytes\n"))
		e.gps(standalone, parisLat, parisLon)

		w := NewWorker(e.db, e.guard, nil, WithBatchSize(10), WithAutoInherit(func() bool { return true }, prober))
		stats, err := w.Run(context.Background())
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if stats.Written != 1 {
			t.Fatalf("stats.Written = %d, want 1", stats.Written)
		}
		if got := writtenTags(t, writeLog); len(got) != 0 {
			t.Errorf("standalone node must not be written to, got %v", got)
		}
	})

	t.Run("retries queued node when autoInherit is toggled off then back on", func(t *testing.T) {
		e := newEnv(t)
		writeLog := exiftoolDouble(t)
		prober := probe.New()

		parent := e.nodeNamed("parent", ".jpg")
		child := e.nodeNamed("child", ".jpg")
		e.writeFile("parent.jpg", []byte("parent bytes\n"))
		e.writeFile("child.jpg", []byte("child bytes\n"))

		e.gps(parent, berlinLat, berlinLon)
		e.gps(child, parisLat, parisLon)
		e.edge(parent, child, "DERIVED_FROM", "AUTO_ACCEPTED", 0.95, "test", "")

		enabled := false
		w := NewWorker(e.db, e.guard, nil, WithBatchSize(10), WithAutoInherit(func() bool { return enabled }, prober))
		stats, err := w.Run(context.Background())
		if err != nil {
			t.Fatalf("first Run: %v", err)
		}
		if stats.Written != 2 {
			t.Fatalf("first stats.Written = %d, want 2", stats.Written)
		}
		if got := writtenTags(t, writeLog); len(got) != 0 {
			t.Fatalf("autoInherit off must write no file, got %v", got)
		}

		// Re-enabling autoInherit must stamp the queued child on the next Run.
		enabled = true
		if _, err := w.Run(context.Background()); err != nil {
			t.Fatalf("second Run: %v", err)
		}
		writes := writtenTags(t, writeLog)
		if !hasWrittenTag(writes, "-XMP-photoshop:City=Paris") {
			t.Errorf("expected queued child to be stamped with Paris after re-enabling, got %v", writes)
		}
	})

	t.Run("retries when exiftool fails transiently", func(t *testing.T) {
		e := newEnv(t)
		dir := t.TempDir()
		logPath := filepath.Join(dir, "writes.log")
		failFlag := filepath.Join(dir, "fail")
		if err := os.WriteFile(failFlag, []byte("1"), 0o644); err != nil {
			t.Fatal(err)
		}
		script := `#!/bin/sh
if [ -f "$EXIFTOOL_FAIL_FLAG" ]; then
  echo "transient exiftool error" >&2
  exit 1
fi
mode=read
path=""
seen=0
for arg in "$@"; do
  if [ "$arg" = "-overwrite_original" ]; then
    mode=write
  fi
  if [ "$seen" = 1 ]; then
    path="$arg"
    break
  fi
  if [ "$arg" = "--" ]; then
    seen=1
  fi
done
if [ "$mode" = write ]; then
  for arg in "$@"; do
    case "$arg" in
      ?*=*)
        printf '%s\n' "$arg" >> "$EXIFTOOL_WRITE_LOG"
        printf '%s\n' "${arg#-}" >> "$path"
        ;;
    esac
  done
  echo "1 image files updated"
  exit 0
fi
printf '[{"SourceFile":"%s"}]\n' "$path"
exit 0
`
		if err := os.WriteFile(filepath.Join(dir, "exiftool"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
		t.Setenv("EXIFTOOL_WRITE_LOG", logPath)
		t.Setenv("EXIFTOOL_FAIL_FLAG", failFlag)
		prober := probe.New()

		parent := e.nodeNamed("parent", ".jpg")
		child := e.nodeNamed("child", ".jpg")
		e.writeFile("parent.jpg", []byte("parent bytes\n"))
		e.writeFile("child.jpg", []byte("child bytes\n"))
		e.gps(parent, berlinLat, berlinLon)
		e.gps(child, parisLat, parisLon)
		e.edge(parent, child, "DERIVED_FROM", "AUTO_ACCEPTED", 0.95, "test", "")

		w := NewWorker(e.db, e.guard, nil, WithBatchSize(10), WithAutoInherit(func() bool { return true }, prober))
		if _, err := w.Run(context.Background()); err != nil {
			t.Fatalf("first Run: %v", err)
		}
		if got := writtenTags(t, logPath); len(got) != 0 {
			t.Fatalf("expected no writes on failed exiftool run, got %v", got)
		}

		// Clear transient failure and run again.
		if err := os.Remove(failFlag); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Run(context.Background()); err != nil {
			t.Fatalf("second Run: %v", err)
		}
		writes := writtenTags(t, logPath)
		if !hasWrittenTag(writes, "-XMP-photoshop:City=Paris") {
			t.Errorf("expected retry to stamp Paris, got %v", writes)
		}
	})

	t.Run("caps inheritance per Run by inheritBudget and drains the rest next Run", func(t *testing.T) {
		e := newEnv(t)
		writeLog := exiftoolDouble(t)
		prober := probe.New()

		parent := e.nodeNamed("parent", ".jpg")
		child1 := e.nodeNamed("child1", ".jpg")
		child2 := e.nodeNamed("child2", ".jpg")
		e.writeFile("parent.jpg", []byte("parent bytes\n"))
		e.writeFile("child1.jpg", []byte("child1 bytes\n"))
		e.writeFile("child2.jpg", []byte("child2 bytes\n"))

		e.gps(parent, berlinLat, berlinLon)
		e.gps(child1, parisLat, parisLon)
		e.gps(child2, lisbonLat, lisbonLon)
		e.edge(parent, child1, "DERIVED_FROM", "AUTO_ACCEPTED", 0.95, "test", "")
		e.edge(parent, child2, "DERIVED_FROM", "AUTO_ACCEPTED", 0.95, "test", "")

		// Budget of 2 covers parent (expected skip) + child1; child2 waits for the next Run.
		w := NewWorker(e.db, e.guard, nil, WithBatchSize(10), WithInheritBudget(2), WithAutoInherit(func() bool { return true }, prober))
		if _, err := w.Run(context.Background()); err != nil {
			t.Fatalf("first Run: %v", err)
		}
		writes := writtenTags(t, writeLog)
		if !hasWrittenTag(writes, "-XMP-photoshop:City=Paris") {
			t.Errorf("expected child1 (Paris) in first Run, got %v", writes)
		}
		if hasWrittenTag(writes, "-XMP-photoshop:City=Lisbon") {
			t.Errorf("child2 (Lisbon) exceeded inheritBudget=2 in first Run: %v", writes)
		}

		if _, err := w.Run(context.Background()); err != nil {
			t.Fatalf("second Run: %v", err)
		}
		writes = writtenTags(t, writeLog)
		if !hasWrittenTag(writes, "-XMP-photoshop:City=Lisbon") {
			t.Errorf("expected child2 (Lisbon) in second Run, got %v", writes)
		}
	})
}

// QueueInherit is how a caller that decided a location outside the worker
// (a person confirmed a location suggestion) gets the file stamped without
// doing the write inside the request: the node is queued, and the worker
// stamps it on a later pass, in its own budget.
func TestQueueInheritStampsTheQueuedNodeOnALaterPass(t *testing.T) {
	e := newEnv(t)
	writeLog := exiftoolDouble(t)
	prober := probe.New()

	parent := e.nodeNamed("parent", ".jpg")
	child := e.nodeNamed("child", ".jpg")
	e.writeFile("parent.jpg", []byte("parent bytes\n"))
	e.writeFile("child.jpg", []byte("child bytes\n"))
	e.edge(parent, child, "DERIVED_FROM", "AUTO_ACCEPTED", 0.95, "test", "")

	// A person set the child's place by hand.
	e.tx(func(q *sqlcgen.Queries) error {
		return SetUserLocationTx(context.Background(), q, child, lisbonLat, lisbonLon, e.userID)
	})

	w := NewWorker(e.db, e.guard, nil, WithBatchSize(10), WithAutoInherit(func() bool { return true }, prober))
	w.QueueInherit([]int64{child})

	// The queue only holds the node: nothing is written until the worker
	// drains it.
	if got := writtenTags(t, writeLog); len(got) != 0 {
		t.Fatalf("queueing must write no file, got %v", got)
	}

	if _, err := w.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	writes := writtenTags(t, writeLog)
	if !hasWrittenTag(writes, "-XMP-photoshop:City=Lisbon") {
		t.Errorf("expected the queued child to be stamped with Lisbon, got %v", writes)
	}
}

// A nil worker is a no-op: the queue is optional wiring.
func TestQueueInheritOnANilWorker(t *testing.T) {
	var w *Worker
	w.QueueInherit([]int64{1, 2, 3})
	w.Kick()
}

// The location pass can be off while a queued stamp still has to happen:
// the queue holds assets whose place a person set, and stamping one writes
// no location.
func TestQueuedStampRunsWithTheLocationPassDisabled(t *testing.T) {
	e := newEnv(t)
	writeLog := exiftoolDouble(t)
	prober := probe.New()

	parent := e.nodeNamed("parent", ".jpg")
	child := e.nodeNamed("child", ".jpg")
	e.writeFile("parent.jpg", []byte("parent bytes\n"))
	e.writeFile("child.jpg", []byte("child bytes\n"))
	e.edge(parent, child, "DERIVED_FROM", "AUTO_ACCEPTED", 0.95, "test", "")

	// A person set the child's place by hand.
	e.tx(func(q *sqlcgen.Queries) error {
		return SetUserLocationTx(context.Background(), q, child, lisbonLat, lisbonLon, e.userID)
	})

	w := NewWorker(e.db, e.guard, nil, WithEnabled(func() bool { return false }),
		WithAutoInherit(func() bool { return true }, prober))
	w.QueueInherit([]int64{child})

	ctx, cancel := context.WithCancel(context.Background())
	w.Start(ctx, time.Hour)
	defer func() { cancel(); w.Wait() }()

	waitForWrittenTag(t, writeLog, "-XMP-photoshop:City=Lisbon")

	// The disabled worker wrote no location of its own: the child's row is
	// still the person's.
	loc := e.mustLoc(child, "user", "Lisbon")
	if !loc.SetByUserID.Valid || loc.SetByUserID.Int64 != e.userID {
		t.Errorf("location set_by_user_id = %v, want %d", loc.SetByUserID, e.userID)
	}
}

// The stamp queue lives in memory, so a restart between a confirm and the
// pass that would have drained it loses the pending stamp. The confirmed
// suggestion row is the durable record: a worker that starts after the
// restart re-queues every unstamped confirmed suggestion (regardless of age)
// and marks stamped_at once the file is stamped, leaving skipped ones NULL.
func TestWorkerRequeuesAConfirmedSuggestionAfterARestart(t *testing.T) {
	confirmSuggestion := func(t *testing.T, e *env, nodeID, basisID int64) int64 {
		t.Helper()
		var sugID int64
		e.tx(func(q *sqlcgen.Queries) error {
			if err := SetUserLocationTx(context.Background(), q, nodeID, lisbonLat, lisbonLon, e.userID); err != nil {
				return err
			}
			id, err := q.InsertLocationSuggestion(context.Background(), sqlcgen.InsertLocationSuggestionParams{
				NodeID: nodeID, Lat: lisbonLat, Lon: lisbonLon, BasisNodeID: basisID, EvidenceJson: "{}",
			})
			if err != nil {
				return err
			}
			_, err = q.ConfirmLocationSuggestion(context.Background(), sqlcgen.ConfirmLocationSuggestionParams{
				ID: id, ReviewedByUserID: sql.NullInt64{Int64: e.userID, Valid: true},
			})
			sugID = id
			return err
		})
		return sugID
	}

	waitForStamped := func(t *testing.T, e *env, sugID int64) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			row, err := e.db.Reader.GetLocationSuggestion(context.Background(), sugID)
			if err == nil && row.StampedAt.Valid {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for suggestion %d stamped_at to be set", sugID)
			}
			time.Sleep(15 * time.Millisecond)
		}
	}

	t.Run("re-queues unstamped confirmed suggestions with no time window and marks stamped_at", func(t *testing.T) {
		e := newEnv(t)
		writeLog := exiftoolDouble(t)
		prober := probe.New()

		parent := e.nodeNamed("parent", ".jpg")
		child := e.nodeNamed("child", ".jpg")
		oldChild := e.nodeNamed("old_child", ".jpg")
		alreadyStamped := e.nodeNamed("already_stamped", ".jpg")
		standalone := e.nodeNamed("standalone", ".jpg")
		e.writeFile("parent.jpg", []byte("parent bytes\n"))
		e.writeFile("child.jpg", []byte("child bytes\n"))
		e.writeFile("old_child.jpg", []byte("old child bytes\n"))
		e.writeFile("already_stamped.jpg", []byte("already stamped bytes\n"))
		e.writeFile("standalone.jpg", []byte("standalone bytes\n"))
		e.edge(parent, child, "DERIVED_FROM", "AUTO_ACCEPTED", 0.95, "test", "")
		e.edge(parent, oldChild, "DERIVED_FROM", "AUTO_ACCEPTED", 0.95, "test", "")
		e.edge(parent, alreadyStamped, "DERIVED_FROM", "AUTO_ACCEPTED", 0.95, "test", "")

		// Confirm sugOld 8 days ago (well past any 24h window).
		clock.Freeze(time.Now().Add(-8 * 24 * time.Hour))
		t.Cleanup(clock.Unfreeze)
		sugOld := confirmSuggestion(t, e, oldChild, parent)
		clock.Unfreeze()

		sugRecent := confirmSuggestion(t, e, child, parent)
		sugAlreadyStamped := confirmSuggestion(t, e, alreadyStamped, parent)
		sugStandalone := confirmSuggestion(t, e, standalone, parent)

		e.tx(func(q *sqlcgen.Queries) error {
			return q.MarkLocationSuggestionStamped(context.Background(), alreadyStamped)
		})
		if err := e.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			// Verify before Start that recent/old/standalone are unstamped.
			for _, id := range []int64{sugRecent, sugOld, sugStandalone} {
				row, err := q.GetLocationSuggestion(context.Background(), id)
				if err != nil {
					return err
				}
				if row.StampedAt.Valid {
					t.Fatalf("suggestion %d unexpectedly stamped before worker start", id)
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}

		// A worker that starts now knows nothing about the pending stamps: it
		// re-derives the queue from the unstamped confirmed suggestions.
		w := NewWorker(e.db, e.guard, nil, WithEnabled(func() bool { return false }),
			WithAutoInherit(func() bool { return true }, prober))
		ctx, cancel := context.WithCancel(context.Background())
		w.Start(ctx, time.Hour)
		defer func() { cancel(); w.Wait() }()

		waitForStamped(t, e, sugRecent)
		waitForStamped(t, e, sugOld)

		// Both recent and old children were stamped; alreadyStamped and standalone were not.
		writes := writtenTags(t, writeLog)
		cityWrites := 0
		for _, line := range writes {
			if line == "-XMP-photoshop:City=Lisbon" {
				cityWrites++
			}
		}
		if cityWrites != 2 {
			t.Errorf("expected 2 City=Lisbon writes (recent + old), got %d in %v", cityWrites, writes)
		}

		// Standalone node has no winning parent edge, so its stamp was skipped and stamped_at stays NULL.
		standaloneRow, err := e.db.Reader.GetLocationSuggestion(context.Background(), sugStandalone)
		if err != nil {
			t.Fatal(err)
		}
		if standaloneRow.StampedAt.Valid {
			t.Errorf("skipped standalone suggestion must leave stamped_at NULL, got %v", standaloneRow.StampedAt)
		}
		alreadyRow, err := e.db.Reader.GetLocationSuggestion(context.Background(), sugAlreadyStamped)
		if err != nil {
			t.Fatal(err)
		}
		if !alreadyRow.StampedAt.Valid {
			t.Errorf("already-stamped suggestion lost stamped_at")
		}
	})

	t.Run("does not rewrite a file that already carries the place, and still marks stamped_at", func(t *testing.T) {
		e := newEnv(t)
		writeLog := exiftoolDouble(t)
		prober := probe.New()

		parent := e.nodeNamed("parent", ".jpg")
		child := e.nodeNamed("child", ".jpg")
		e.writeFile("parent.jpg", []byte("parent bytes\n"))
		e.writeFile("child.jpg", []byte("XMP-photoshop:City=Lisbon\nXMP-photoshop:State=Lisbon\nXMP-photoshop:Country=Portugal\nXMP-iptcCore:CountryCode=PT\nXMP-dc:Identifier=node-2\nXMP-xmpMM:DerivedFrom=node-1\n"))
		e.edge(parent, child, "DERIVED_FROM", "AUTO_ACCEPTED", 0.95, "test", "")

		sugID := confirmSuggestion(t, e, child, parent)

		w := NewWorker(e.db, e.guard, nil, WithEnabled(func() bool { return false }),
			WithAutoInherit(func() bool { return true }, prober))
		ctx, cancel := context.WithCancel(context.Background())
		w.Start(ctx, time.Hour)
		defer func() { cancel(); w.Wait() }()

		waitForStamped(t, e, sugID)

		writes := writtenTags(t, writeLog)
		for _, prefix := range []string{
			"-XMP-photoshop:City=",
			"-XMP-photoshop:State=",
			"-XMP-photoshop:Country=",
			"-XMP-iptcCore:CountryCode=",
			"-XMP-iptcExt:LocationShown",
		} {
			if hasWrittenKeyPrefix(writes, prefix) {
				t.Errorf("file already carrying place must not rewrite %s, got %v", prefix, writes)
			}
		}
	})

	t.Run("leaves stamped_at NULL when place probe fails even if identity tags write", func(t *testing.T) {
		e := newEnv(t)

		binDir := t.TempDir()
		logPath := filepath.Join(binDir, "writes.log")
		script := `#!/bin/sh
for arg in "$@"; do
  if [ "$arg" = "-overwrite_original" ]; then
    for w in "$@"; do
      case "$w" in
        ?*=*) printf '%s\n' "$w" >> "$EXIFTOOL_WRITE_LOG" ;;
      esac
    done
    echo "1 image files updated"
    exit 0
  fi
done
echo "simulated read timeout" >&2
exit 1
`
		if err := os.WriteFile(filepath.Join(binDir, "exiftool"), []byte(script), 0o755); err != nil {
			t.Fatalf("write exiftool double: %v", err)
		}
		t.Setenv("EXIFTOOL_WRITE_LOG", logPath)
		t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
		prober := probe.New()

		parent := e.nodeNamed("parent", ".jpg")
		child := e.nodeNamed("child", ".jpg")
		e.writeFile("parent.jpg", []byte("parent bytes\n"))
		e.writeFile("child.jpg", []byte("child bytes\n"))
		e.edge(parent, child, "DERIVED_FROM", "AUTO_ACCEPTED", 0.95, "test", "")

		sugID := confirmSuggestion(t, e, child, parent)

		w := NewWorker(e.db, e.guard, nil, WithEnabled(func() bool { return false }),
			WithAutoInherit(func() bool { return true }, prober))
		ctx, cancel := context.WithCancel(context.Background())
		w.Start(ctx, time.Hour)
		defer func() { cancel(); w.Wait() }()

		// Wait until the identity tag write has happened (meaning drainPendingInherit ran).
		deadline := time.Now().Add(10 * time.Second)
		for len(writtenTags(t, logPath)) == 0 {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for drainPendingInherit to run")
			}
			time.Sleep(15 * time.Millisecond)
		}

		row, err := e.db.Reader.GetLocationSuggestion(context.Background(), sugID)
		if err != nil {
			t.Fatal(err)
		}
		if row.StampedAt.Valid {
			t.Errorf("stamped_at must stay NULL when place probe failed, got %v", row.StampedAt)
		}
	})

	t.Run("ListUnstampedConfirmedSuggestions respects limit", func(t *testing.T) {
		e := newEnv(t)
		parent := e.nodeNamed("parent", ".jpg")
		c1 := e.nodeNamed("c1", ".jpg")
		c2 := e.nodeNamed("c2", ".jpg")
		c3 := e.nodeNamed("c3", ".jpg")
		confirmSuggestion(t, e, c1, parent)
		confirmSuggestion(t, e, c2, parent)
		confirmSuggestion(t, e, c3, parent)

		got, err := e.db.Reader.ListUnstampedConfirmedSuggestions(context.Background(), 2)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 || got[0] != c1 || got[1] != c2 {
			t.Errorf("expected [%d, %d] with limit=2, got %v", c1, c2, got)
		}
	})
}

// The default log level is info, so the pass detail stays a debug line --
// except for the one case worth seeing there: a pass that examined rows
// and proposed nothing.
func TestSuggestionPassLogsTheEmptyPassAtInfo(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	w := NewWorker(nil, nil, logger)

	w.logSuggestionPass(Stats{Candidates: 3})
	if !strings.Contains(buf.String(), `"level":"INFO"`) {
		t.Errorf("a pass that examined rows and proposed nothing logged no info line: %s", buf.String())
	}

	buf.Reset()
	w.logSuggestionPass(Stats{Suggested: 2, Candidates: 3})
	if strings.Contains(buf.String(), `"level":"INFO"`) {
		t.Errorf("a pass that proposed something logged at info: %s", buf.String())
	}
}

type fakeTelemetryReader struct {
	calls     int
	byPath    map[string][]probe.DJITelemetryFrame
	errByPath map[string]error
}

func (f *fakeTelemetryReader) ReadDJITelemetry(_ context.Context, path string) ([]probe.DJITelemetryFrame, error) {
	f.calls++
	if err := f.errByPath[path]; err != nil {
		return nil, err
	}
	return f.byPath[path], nil
}

func TestDJIMergedTelemetryWorker(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	// 1. Video with both .srt and embedded telemetry: merges .srt alt_rel + video yaw.
	videoBoth := e.nodeNamed("DJI_0020", ".mp4")
	srtBoth := e.nodeNamed("DJI_0020", ".srt")
	e.writeFile("DJI_0020.srt", []byte(
		"1\n00:00:00,500 --> 00:00:00,533\n[latitude: 30.335100] [longitude: -81.655500] [rel_alt: 25.500 abs_alt: -13.300]\n\n"+
			"2\n00:00:01,500 --> 00:00:01,533\n[latitude: 30.335200] [longitude: -81.655400] [rel_alt: 30.000 abs_alt: -8.800]\n",
	))
	e.edge(videoBoth, srtBoth, "PROXY_OF", "AUTO_ACCEPTED", 0.9, "filename_stem", "")

	// 2. Video without .srt: gets track, summary keys and location from embedded telemetry.
	videoEmbOnly := e.nodeNamed("DJI_0021", ".mp4")

	// 3. Plain video without telemetry: checked once, no track, not re-read on idle pass.
	videoPlain := e.nodeNamed("PLAIN_0001", ".mp4")

	bothPath := filepath.Join(e.root, "DJI_0020.mp4")
	embOnlyPath := filepath.Join(e.root, "DJI_0021.mp4")
	reader := &fakeTelemetryReader{
		byPath: map[string][]probe.DJITelemetryFrame{
			bothPath: {
				{TimeOffsetMs: 500, Latitude: 30.335111, Longitude: -81.655511, RelAlt: fptr(99.0), Yaw: fptr(123.4)},
				{TimeOffsetMs: 1500, Latitude: 30.335222, Longitude: -81.655422, RelAlt: fptr(99.0), Yaw: fptr(135.6)},
			},
			embOnlyPath: {
				{TimeOffsetMs: 0, Latitude: 30.3351, Longitude: -81.6555, RelAlt: fptr(18.0), AbsAlt: fptr(-20.0), Yaw: fptr(45.0), GimbalPitch: fptr(-15.0)},
				{TimeOffsetMs: 1000, Latitude: 30.3352, Longitude: -81.6554, RelAlt: fptr(22.0), AbsAlt: fptr(-16.0), Yaw: fptr(50.0), GimbalPitch: fptr(-12.0)},
			},
		},
	}

	w := NewWorker(e.db, e.guard, nil, WithTelemetryReader(reader))
	if _, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}

	// Verify merged track for videoBoth: .srt rel_alt (25.5, 30.0) + video yaw (123.4, 135.6).
	trackBoth, err := e.db.Reader.ListNodeTrack(ctx, videoBoth)
	if err != nil {
		t.Fatal(err)
	}
	if len(trackBoth) != 2 {
		t.Fatalf("len(trackBoth) = %d, want 2", len(trackBoth))
	}
	if !trackBoth[0].AltRel.Valid || trackBoth[0].AltRel.Float64 != 25.5 {
		t.Errorf("trackBoth[0].AltRel = %+v, want 25.5", trackBoth[0].AltRel)
	}
	if !trackBoth[0].Yaw.Valid || trackBoth[0].Yaw.Float64 != 123.4 {
		t.Errorf("trackBoth[0].Yaw = %+v, want 123.4", trackBoth[0].Yaw)
	}

	// Verify embedded-only video got track, summary keys and location.
	trackEmb, err := e.db.Reader.ListNodeTrack(ctx, videoEmbOnly)
	if err != nil {
		t.Fatal(err)
	}
	if len(trackEmb) != 2 {
		t.Fatalf("len(trackEmb) = %d, want 2", len(trackEmb))
	}
	if !trackEmb[0].GimbalPitch.Valid || trackEmb[0].GimbalPitch.Float64 != -15.0 {
		t.Errorf("trackEmb[0].GimbalPitch = %+v, want -15.0", trackEmb[0].GimbalPitch)
	}
	metaEmb, err := e.db.Reader.ListNodeMetadata(ctx, videoEmbOnly)
	if err != nil {
		t.Fatal(err)
	}
	gotMeta := map[string]string{}
	for _, m := range metaEmb {
		if m.Source == "internal" {
			gotMeta[m.Key] = m.Value
		}
	}
	if gotMeta[djiMaxAltRelKey] != "22.000" {
		t.Errorf("emb-only MaxAltRel = %q, want 22.000", gotMeta[djiMaxAltRelKey])
	}
	if gotMeta[djiDistanceMKey] == "" || gotMeta[djiBBoxKey] == "" {
		t.Errorf("emb-only summary missing distance/bbox: %+v", gotMeta)
	}
	e.mustLoc(videoEmbOnly, "dji_srt", "Jacksonville")

	// Plain video got no track.
	trackPlain, err := e.db.Reader.ListNodeTrack(ctx, videoPlain)
	if err != nil {
		t.Fatal(err)
	}
	if len(trackPlain) != 0 {
		t.Errorf("len(trackPlain) = %d, want 0", len(trackPlain))
	}

	// Second pass writes nothing and does not re-read telemetry.
	callsAfterFirst := reader.calls
	s2, err := w.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if s2.Written+s2.Removed != 0 || s2.Rounds != 1 {
		t.Errorf("second pass = %+v, want idle", s2)
	}
	if reader.calls != callsAfterFirst {
		t.Errorf("second pass called telemetry reader %d more times, want 0", reader.calls-callsAfterFirst)
	}

	// Changing the .srt rebuilds the track.
	newSRT := []byte("1\n00:00:00,500 --> 00:00:00,533\n[latitude: 30.335100] [longitude: -81.655500] [rel_alt: 42.000 abs_alt: -10.000]\n")
	e.writeFile("DJI_0020.srt", newSRT)
	e.tx(func(q *sqlcgen.Queries) error {
		return q.RefreshMediaNodeAfterInPlaceWrite(ctx, sqlcgen.RefreshMediaNodeAfterInPlaceWriteParams{
			ID: srtBoth, SizeBytes: int64(len(newSRT)), MtimeUnix: 1_700_000_001,
		})
	})
	if _, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
	trackUpdated, err := e.db.Reader.ListNodeTrack(ctx, videoBoth)
	if err != nil {
		t.Fatal(err)
	}
	if len(trackUpdated) != 2 || !trackUpdated[0].AltRel.Valid || trackUpdated[0].AltRel.Float64 != 42.0 {
		t.Errorf("updated track[0].AltRel = %+v, want 42.0", trackUpdated[0].AltRel)
	}
}

func TestDJITelemetryPerSourceErrorDegrades(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	// Video A: valid embedded telemetry + unreadable/missing .srt file on disk.
	vidA := e.nodeNamed("DJI_0030", ".mp4")
	srtA := e.nodeNamed("DJI_0030", ".srt")
	e.edge(vidA, srtA, "PROXY_OF", "AUTO_ACCEPTED", 0.9, "filename_stem", "")

	// Video B: valid .srt + embedded reader error.
	vidB := e.nodeNamed("DJI_0031", ".mp4")
	srtB := e.nodeNamed("DJI_0031", ".srt")
	e.writeFile("DJI_0031.srt", []byte(
		"1\n00:00:00,500 --> 00:00:00,533\n[latitude: 30.335100] [longitude: -81.655500] [rel_alt: 15.000 abs_alt: -13.300]\n",
	))
	e.edge(vidB, srtB, "PROXY_OF", "AUTO_ACCEPTED", 0.9, "filename_stem", "")

	pathA := filepath.Join(e.root, "DJI_0030.mp4")
	pathB := filepath.Join(e.root, "DJI_0031.mp4")
	reader := &fakeTelemetryReader{
		byPath: map[string][]probe.DJITelemetryFrame{
			pathA: {
				{TimeOffsetMs: 500, Latitude: 30.335111, Longitude: -81.655511, RelAlt: fptr(99.0), Yaw: fptr(123.4)},
			},
		},
		errByPath: map[string]error{
			pathB: errors.New("exiftool failed"),
		},
	}

	notifications := 0
	w := NewWorker(e.db, e.guard, nil, WithTelemetryReader(reader), WithNotify(func() { notifications++ }))
	if _, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}

	// Both videos got tracks and locations from the surviving source.
	trackA, err := e.db.Reader.ListNodeTrack(ctx, vidA)
	if err != nil || len(trackA) != 1 || !trackA[0].Yaw.Valid || trackA[0].Yaw.Float64 != 123.4 {
		t.Fatalf("trackA = %+v, err=%v", trackA, err)
	}
	e.mustLoc(vidA, "dji_srt", "Jacksonville")

	trackB, err := e.db.Reader.ListNodeTrack(ctx, vidB)
	if err != nil || len(trackB) != 1 || !trackB[0].AltRel.Valid || trackB[0].AltRel.Float64 != 15.0 {
		t.Fatalf("trackB = %+v, err=%v", trackB, err)
	}
	e.mustLoc(vidB, "dji_srt", "Jacksonville")

	// Neither video got DJI:TrackStamp because one source failed on each.
	for _, vid := range []int64{vidA, vidB} {
		meta, err := e.db.Reader.ListNodeMetadata(ctx, vid)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range meta {
			if m.Source == "internal" && m.Key == djiTrackStampKey {
				t.Errorf("video %d unexpectedly stamped with %s", vid, djiTrackStampKey)
			}
		}
	}

	// Second pass with persistent errors is a no-op for tracks/locations (no notify).
	notifications = 0
	s2, err := w.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if s2.Written+s2.Removed != 0 || notifications != 0 {
		t.Errorf("second pass = %+v, notifications=%d; want no-op", s2, notifications)
	}

	// Once .srt for A becomes readable, next pass merges it and stamps DJI:TrackStamp.
	e.writeFile("DJI_0030.srt", []byte(
		"1\n00:00:00,500 --> 00:00:00,533\n[latitude: 30.335100] [longitude: -81.655500] [rel_alt: 25.500 abs_alt: -13.300]\n",
	))
	if _, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
	trackA2, err := e.db.Reader.ListNodeTrack(ctx, vidA)
	if err != nil || len(trackA2) != 1 || !trackA2[0].AltRel.Valid || trackA2[0].AltRel.Float64 != 25.5 {
		t.Fatalf("merged trackA2 = %+v, err=%v; want AltRel=25.5", trackA2, err)
	}
}

func TestDJITelemetryToolUnavailableRevisitsLater(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	vid := e.nodeNamed("DJI_0040", ".mp4")
	path := filepath.Join(e.root, "DJI_0040.mp4")

	// First Run: exiftool is unavailable -> video must NOT be stamped.
	unavailReader := &fakeTelemetryReader{
		errByPath: map[string]error{path: probe.ErrToolUnavailable},
	}
	w1 := NewWorker(e.db, e.guard, nil, WithTelemetryReader(unavailReader))
	if _, err := w1.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.loc(vid); ok {
		t.Fatal("located when exiftool unavailable")
	}
	meta, err := e.db.Reader.ListNodeMetadata(ctx, vid)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range meta {
		if m.Source == "internal" && m.Key == djiTrackStampKey {
			t.Fatalf("video stamped with %s despite ErrToolUnavailable", djiTrackStampKey)
		}
	}

	// Second Run: exiftool is now available -> video is revisited and located.
	okReader := &fakeTelemetryReader{
		byPath: map[string][]probe.DJITelemetryFrame{
			path: {
				{TimeOffsetMs: 0, Latitude: 30.3351, Longitude: -81.6555, RelAlt: fptr(10.0)},
			},
		},
	}
	w2 := NewWorker(e.db, e.guard, nil, WithTelemetryReader(okReader))
	if _, err := w2.Run(ctx); err != nil {
		t.Fatal(err)
	}
	e.mustLoc(vid, "dji_srt", "Jacksonville")
}

func TestDJITelemetryBudget(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	v1 := e.nodeNamed("DJI_0050", ".mp4")
	v2 := e.nodeNamed("DJI_0051", ".mp4")
	v3 := e.nodeNamed("DJI_0052", ".mp4")
	reader := &fakeTelemetryReader{
		byPath: map[string][]probe.DJITelemetryFrame{
			filepath.Join(e.root, "DJI_0050.mp4"): {{TimeOffsetMs: 0, Latitude: 30.3351, Longitude: -81.6555}},
			filepath.Join(e.root, "DJI_0051.mp4"): {{TimeOffsetMs: 0, Latitude: 30.3351, Longitude: -81.6555}},
			filepath.Join(e.root, "DJI_0052.mp4"): {{TimeOffsetMs: 0, Latitude: 30.3351, Longitude: -81.6555}},
		},
	}
	w := NewWorker(e.db, e.guard, nil, WithTelemetryReader(reader), WithTelemetryBudget(2))
	if _, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if reader.calls != 2 {
		t.Fatalf("first Run reader.calls = %d, want 2", reader.calls)
	}
	e.mustLoc(v1, "dji_srt", "Jacksonville")
	e.mustLoc(v2, "dji_srt", "Jacksonville")
	if _, ok := e.loc(v3); ok {
		t.Fatal("v3 exceeded telemetryBudget=2 in first Run")
	}

	if _, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if reader.calls != 3 {
		t.Fatalf("second Run reader.calls = %d, want 3", reader.calls)
	}
	e.mustLoc(v3, "dji_srt", "Jacksonville")
}

func TestDJITelemetryBudgetCursorAdvancesPastFailures(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	e.nodeNamed("DJI_0060", ".mp4")
	e.nodeNamed("DJI_0061", ".mp4")
	v3 := e.nodeNamed("DJI_0062", ".mp4")

	boom := errors.New("persistent exiftool error")
	reader := &fakeTelemetryReader{
		errByPath: map[string]error{
			filepath.Join(e.root, "DJI_0060.mp4"): boom,
			filepath.Join(e.root, "DJI_0061.mp4"): boom,
		},
		byPath: map[string][]probe.DJITelemetryFrame{
			filepath.Join(e.root, "DJI_0062.mp4"): {{TimeOffsetMs: 0, Latitude: 30.3351, Longitude: -81.6555}},
		},
	}
	w := NewWorker(e.db, e.guard, nil, WithTelemetryReader(reader), WithTelemetryBudget(2))

	// First Run: both budgeted slots fail and stamp nothing, yet the cursor
	// must advance and a follow-up kick must be queued.
	if _, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if reader.calls != 2 {
		t.Fatalf("first Run reader.calls = %d, want 2", reader.calls)
	}
	select {
	case <-w.kick:
	default:
		t.Fatal("expected follow-up Kick after budget exhaustion on failing batch")
	}
	if _, ok := e.loc(v3); ok {
		t.Fatal("v3 exceeded telemetryBudget=2 in first Run")
	}

	// Second Run: resumes after v2, reaches v3, and resets cursor at end of sweep.
	if _, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if reader.calls != 3 {
		t.Fatalf("second Run reader.calls = %d, want 3", reader.calls)
	}
	e.mustLoc(v3, "dji_srt", "Jacksonville")
	select {
	case <-w.kick:
		t.Fatal("unexpected Kick after reaching end of candidate sweep")
	default:
	}

	// Third Run: cursor wrapped back to 0 so failing candidates are retried.
	if _, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if reader.calls != 5 {
		t.Fatalf("third Run reader.calls = %d, want 5", reader.calls)
	}
}
