package geotag

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/djisrt"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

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
	// missing file was not marked and is retried after its backoff.
	pastBackoff(t)
	rows, err := e.db.Reader.ListDJITrackCandidates(context.Background(), sqlcgen.ListDJITrackCandidatesParams{Lim: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].SrtID != ghost {
		t.Fatalf("unread telemetry = %+v, want only the missing file", rows)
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

	// Once .srt for A becomes readable, the first pass after the backoff merges it and stamps DJI:TrackStamp.
	e.writeFile("DJI_0030.srt", []byte(
		"1\n00:00:00,500 --> 00:00:00,533\n[latitude: 30.335100] [longitude: -81.655500] [rel_alt: 25.500 abs_alt: -13.300]\n",
	))
	pastBackoff(t)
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

	// Third Run: cursor wrapped back to 0 so failing candidates are retried
	// once their backoff is over.
	pastBackoff(t)
	if _, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if reader.calls != 5 {
		t.Fatalf("third Run reader.calls = %d, want 5", reader.calls)
	}
}
