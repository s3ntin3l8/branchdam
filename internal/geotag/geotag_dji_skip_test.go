package geotag

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

func tooLargeReader(path string) *fakeTelemetryReader {
	return &fakeTelemetryReader{errByPath: map[string]error{
		path: fmt.Errorf("probe: dji telemetry: %w", probe.ErrExiftoolOutputTooLarge),
	}}
}

func (e *env) run1(w *Worker) {
	e.t.Helper()
	if _, err := w.Run(context.Background()); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) internalMeta(node int64, key string) (string, bool) {
	e.t.Helper()
	meta, err := e.db.Reader.ListNodeMetadata(context.Background(), node)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, m := range meta {
		if m.Source == "internal" && m.Key == key {
			return m.Value, true
		}
	}
	return "", false
}

func TestDJITelemetryTooLargeIsNotReRead(t *testing.T) {
	e := newEnv(t)
	vid := e.nodeNamed("DJI_0100", ".mp4")
	reader := tooLargeReader(filepath.Join(e.root, "DJI_0100.mp4"))
	w := NewWorker(e.db, e.guard, nil, WithTelemetryReader(reader))

	e.run1(w)
	e.run1(w)
	if reader.calls != 1 {
		t.Fatalf("calls = %d, want 1", reader.calls)
	}
	if _, ok := e.internalMeta(vid, djiTrackSkippedKey); !ok {
		t.Fatalf("%s not set", djiTrackSkippedKey)
	}
	if v, ok := e.internalMeta(vid, djiTrackStampKey); ok {
		t.Fatalf("%s = %q, want unset", djiTrackStampKey, v)
	}
	// The query itself drops the node, not only the worker's guard.
	rows, err := e.db.Reader.ListDJITrackCandidates(context.Background(), sqlcgen.ListDJITrackCandidatesParams{
		IncludeUnpaired: 1, ProbeVersion: probe.Version, Lim: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.ID == vid {
			t.Fatalf("node %d still a candidate: %+v", vid, r)
		}
	}

	// A newer prober reads it again, once.
	newer := NewWorker(e.db, e.guard, nil, WithTelemetryReader(reader), WithProbeVersion(probe.Version+"-next"))
	e.run1(newer)
	e.run1(newer)
	if reader.calls != 2 {
		t.Fatalf("calls after version bump = %d, want 2", reader.calls)
	}

	// So does a changed file.
	e.tx(func(q *sqlcgen.Queries) error {
		hash := "fedcba9876543210"
		return q.RefreshMediaNodeAfterInPlaceWrite(context.Background(), sqlcgen.RefreshMediaNodeAfterInPlaceWriteParams{
			ID: vid, SizeBytes: 4242, MtimeUnix: 1_700_000_001, FastHash: &hash,
		})
	})
	e.run1(newer)
	e.run1(newer)
	if reader.calls != 3 {
		t.Fatalf("calls after file change = %d, want 3", reader.calls)
	}

	// A read that succeeds drops the marker and stamps the track.
	delete(reader.errByPath, filepath.Join(e.root, "DJI_0100.mp4"))
	fixed := NewWorker(e.db, e.guard, nil, WithTelemetryReader(reader), WithProbeVersion(probe.Version+"-fixed"))
	e.run1(fixed)
	if reader.calls != 4 {
		t.Fatalf("calls after the cap is lifted = %d, want 4", reader.calls)
	}
	if v, ok := e.internalMeta(vid, djiTrackSkippedKey); ok {
		t.Fatalf("%s = %q, want removed", djiTrackSkippedKey, v)
	}
	if _, ok := e.internalMeta(vid, djiTrackStampKey); !ok {
		t.Fatalf("%s not set", djiTrackStampKey)
	}
}

func TestDJITelemetryOrdinaryErrorIsRetried(t *testing.T) {
	e := newEnv(t)
	vid := e.nodeNamed("DJI_0101", ".mp4")
	reader := &fakeTelemetryReader{errByPath: map[string]error{
		filepath.Join(e.root, "DJI_0101.mp4"): errors.New("exiftool failed"),
	}}
	w := NewWorker(e.db, e.guard, nil, WithTelemetryReader(reader))

	e.run1(w)
	pastBackoff(t)
	e.run1(w)
	if reader.calls != 2 {
		t.Fatalf("calls = %d, want 2", reader.calls)
	}
	if v, ok := e.internalMeta(vid, djiTrackSkippedKey); ok {
		t.Fatalf("%s = %q, want unset", djiTrackSkippedKey, v)
	}
}

func TestDJITelemetryTooLargeKeepsSRTTrack(t *testing.T) {
	e := newEnv(t)
	vid := e.nodeNamed("DJI_0102", ".mp4")
	srt := e.nodeNamed("DJI_0102", ".srt")
	e.edge(vid, srt, "PROXY_OF", "AUTO_ACCEPTED", 0.9, "filename_stem", "")
	reader := tooLargeReader(filepath.Join(e.root, "DJI_0102.mp4"))
	w := NewWorker(e.db, e.guard, nil, WithTelemetryReader(reader))

	// The .srt is not readable yet, so it keeps nominating the video
	// without the embedded stream being read again.
	e.run1(w)
	e.run1(w)
	if reader.calls != 1 {
		t.Fatalf("calls = %d, want 1", reader.calls)
	}

	e.writeFile("DJI_0102.srt", []byte(
		"1\n00:00:00,500 --> 00:00:00,533\n[latitude: 30.335100] [longitude: -81.655500] [rel_alt: 15.000 abs_alt: -13.300]\n",
	))
	pastBackoff(t)
	e.run1(w)
	if reader.calls != 1 {
		t.Fatalf("calls after .srt became readable = %d, want 1", reader.calls)
	}
	track, err := e.db.Reader.ListNodeTrack(context.Background(), vid)
	if err != nil || len(track) != 1 {
		t.Fatalf("track = %+v, err = %v; want the .srt point", track, err)
	}
	e.mustLoc(vid, "dji_srt", "Jacksonville")
	if v, ok := e.internalMeta(vid, djiTrackStampKey); ok {
		t.Fatalf("%s = %q, want unset", djiTrackStampKey, v)
	}

	// Readable .srt on the first pass: track and marker are written together.
	vid2 := e.nodeNamed("DJI_0103", ".mp4")
	srt2 := e.nodeNamed("DJI_0103", ".srt")
	e.edge(vid2, srt2, "PROXY_OF", "AUTO_ACCEPTED", 0.9, "filename_stem", "")
	e.writeFile("DJI_0103.srt", []byte(
		"1\n00:00:00,500 --> 00:00:00,533\n[latitude: 30.335100] [longitude: -81.655500] [rel_alt: 15.000 abs_alt: -13.300]\n",
	))
	reader2 := tooLargeReader(filepath.Join(e.root, "DJI_0103.mp4"))
	w2 := NewWorker(e.db, e.guard, nil, WithTelemetryReader(reader2))
	e.run1(w2)
	e.run1(w2)
	if reader2.calls != 1 {
		t.Fatalf("calls = %d, want 1", reader2.calls)
	}
	if track, err := e.db.Reader.ListNodeTrack(context.Background(), vid2); err != nil || len(track) != 1 {
		t.Fatalf("track = %+v, err = %v; want the .srt point", track, err)
	}
}
