package geotag

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

// Ingest order must not change a GPS-less, offset-less file's final capture
// instant or its interpolated ("between") location suggestion.
func TestDefaultZoneReResolvedFromNeighboursBothOrders(t *testing.T) {
	ctx := context.Background()
	// Dolomites (Europe/Rome, UTC+2 in August) coordinates bracketing the shot.
	beforePt := [2]float64{46.5400, 11.8800}
	afterPt := [2]float64{46.5450, 11.8900}
	wall := time.Date(2026, 8, 8, 10, 10, 0, 0, time.UTC)
	romeInstant := func(h, m int) time.Time {
		return pipeline.WallToInstant(time.Date(2026, 8, 8, h, m, 0, 0, time.UTC), "Europe/Rome")
	}
	wantInstant := romeInstant(10, 10).Unix()
	beforeTime := romeInstant(10, 0)
	afterTime := romeInstant(10, 20)
	// Default zone UTC is 2h off Europe/Rome in August, well outside the 30m
	// location-suggestion window until the zone is re-resolved.
	zs := pipeline.ZoneSettings{Default: ""}

	insertPhoto := func(e *env, folder, name string, at time.Time, timeSource, tz, tzSource string, gps *[2]float64) int64 {
		t.Helper()
		var id int64
		e.tx(func(q *sqlcgen.Queries) error {
			path := filepath.Join(e.root, folder, name)
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          "zone-" + name,
				StorageLocationID: e.locID,
				FilePath:          path,
				FileName:          name,
				FileExt:           "jpg",
				FilenameStem:      sql.NullString{String: name, Valid: true},
				SizeBytes:         1,
				IndexingStatus:    "INDEXED_SHALLOW",
				GraphStatus:       "LINKED",
				LifecycleState:    "ACTIVE",
				CapturedAtUnix:    sql.NullInt64{Int64: at.Unix(), Valid: true},
			})
			if err != nil {
				return err
			}
			id = n.ID
			meta := map[string]string{
				"internal:capture_time_source": timeSource,
			}
			if tz != "" {
				meta[pipeline.CaptureTZMetadataKey] = tz
			}
			if tzSource != "" {
				meta[pipeline.CaptureTZSourceMetadataKey] = tzSource
			}
			for k, v := range meta {
				if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
					NodeID: id, Source: "internal", Key: k, Value: v,
				}); err != nil {
					return err
				}
			}
			if gps != nil {
				for k, v := range map[string]string{
					"Composite:GPSLatitude":  strconv.FormatFloat(gps[0], 'f', -1, 64),
					"Composite:GPSLongitude": strconv.FormatFloat(gps[1], 'f', -1, 64),
				} {
					if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
						NodeID: id, Source: "exiftool", Key: k, Value: v,
					}); err != nil {
						return err
					}
				}
				if _, err := q.UpsertDerivedNodeLocation(ctx, sqlcgen.UpsertDerivedNodeLocationParams{
					NodeID: id, Lat: gps[0], Lon: gps[1], Source: "exif", GeocoderVersion: 1,
				}); err != nil {
					return err
				}
			}
			return nil
		})
		return id
	}

	type outcome struct {
		capturedAt int64
		tz         string
		tzSource   string
		suggestion sqlcgen.NodeLocationSuggestion
		ev         suggestionEvidence
	}

	readOutcome := func(t *testing.T, e *env, nodeID int64) outcome {
		t.Helper()
		node, err := e.db.Reader.GetMediaNodeByID(ctx, nodeID)
		if err != nil {
			t.Fatal(err)
		}
		tz, err := e.db.Reader.GetNodeMetadataValue(ctx, sqlcgen.GetNodeMetadataValueParams{
			NodeID: nodeID, Source: "internal", Key: pipeline.CaptureTZMetadataKey,
		})
		if err != nil {
			t.Fatal(err)
		}
		tzSrc, err := e.db.Reader.GetNodeMetadataValue(ctx, sqlcgen.GetNodeMetadataValueParams{
			NodeID: nodeID, Source: "internal", Key: pipeline.CaptureTZSourceMetadataKey,
		})
		if err != nil {
			t.Fatal(err)
		}
		suggs := e.suggestions(nodeID)
		if len(suggs) != 1 {
			t.Fatalf("expected 1 suggestion for node %d, got %d", nodeID, len(suggs))
		}
		var ev suggestionEvidence
		if err := json.Unmarshal([]byte(suggs[0].EvidenceJson), &ev); err != nil {
			t.Fatal(err)
		}
		return outcome{
			capturedAt: node.CapturedAtUnix.Int64,
			tz:         tz,
			tzSource:   tzSrc,
			suggestion: suggs[0],
			ev:         ev,
		}
	}

	runAndCheck := func(t *testing.T, name string, setup func(e *env) (targetID, beforeID, afterID int64)) outcome {
		t.Helper()
		var out outcome
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			w := NewWorker(e.db, nil, nil, WithCaptureZones(func() pipeline.ZoneSettings { return zs }))
			targetID, beforeID, afterID := setup(e)
			if _, err := w.Run(ctx); err != nil {
				t.Fatal(err)
			}
			out = readOutcome(t, e, targetID)
			if out.capturedAt != wantInstant {
				t.Fatalf("captured_at_unix = %d, want %d", out.capturedAt, wantInstant)
			}
			if out.tz != "Europe/Rome" {
				t.Fatalf("capture_tz = %q, want Europe/Rome", out.tz)
			}
			if out.tzSource != pipeline.CaptureTZNeighbours {
				t.Fatalf("capture_tz_source = %q, want %q", out.tzSource, pipeline.CaptureTZNeighbours)
			}
			if out.ev.Mode != suggestionModeInterpolated {
				t.Fatalf("suggestion mode = %q, want %q", out.ev.Mode, suggestionModeInterpolated)
			}
			if out.suggestion.BasisNodeID != beforeID {
				t.Fatalf("basis_node_id = %d, want %d", out.suggestion.BasisNodeID, beforeID)
			}
			if !out.suggestion.BasisAfterNodeID.Valid || out.suggestion.BasisAfterNodeID.Int64 != afterID {
				t.Fatalf("basis_after_node_id = %+v, want %d", out.suggestion.BasisAfterNodeID, afterID)
			}
			wantLat := (beforePt[0] + afterPt[0]) / 2
			wantLon := (beforePt[1] + afterPt[1]) / 2
			if math.Abs(out.suggestion.Lat-wantLat) > 1e-6 || math.Abs(out.suggestion.Lon-wantLon) > 1e-6 {
				t.Fatalf("suggested point = (%f, %f), want (%f, %f)", out.suggestion.Lat, out.suggestion.Lon, wantLat, wantLon)
			}
		})
		return out
	}

	gpsLessFirst := runAndCheck(t, "gps_less_first_then_neighbours", func(e *env) (int64, int64, int64) {
		w := NewWorker(e.db, nil, nil, WithCaptureZones(func() pipeline.ZoneSettings { return zs }))
		// GPS-less file arrives alone: falls to default UTC zone, 2h off.
		r := pipeline.Result{Path: filepath.Join(e.root, "phone", "IMG_2041.jpg"), CapturedAt: &wall, CapturedAtSource: probe.CaptureSourceExifLocal}
		pipeline.ResolveCaptureZone(&r, zs, pipeline.ZoneInput{})
		if r.CaptureTZSource != pipeline.CaptureTZDefault {
			t.Fatalf("expected default zone before neighbours exist, got %q", r.CaptureTZSource)
		}
		targetID := insertPhoto(e, "phone", "IMG_2041.jpg", *r.CapturedAt, probe.CaptureSourceExifLocal, r.CaptureTZ, r.CaptureTZSource, nil)
		// First geotag pass sees no neighbours: stays default with no suggestion.
		if _, err := w.Run(ctx); err != nil {
			t.Fatal(err)
		}
		if got := e.suggestions(targetID); len(got) != 0 {
			t.Fatalf("expected 0 suggestions before neighbours exist, got %d", len(got))
		}
		// Now the two geotagged neighbours arrive.
		beforeID := insertPhoto(e, "cam", "before.jpg", beforeTime, probe.CaptureSourceExifOffset, "", "", &beforePt)
		afterID := insertPhoto(e, "cam", "after.jpg", afterTime, probe.CaptureSourceExifOffset, "", "", &afterPt)
		return targetID, beforeID, afterID
	})

	neighboursFirst := runAndCheck(t, "neighbours_first_then_gps_less", func(e *env) (int64, int64, int64) {
		beforeID := insertPhoto(e, "cam", "before.jpg", beforeTime, probe.CaptureSourceExifOffset, "", "", &beforePt)
		afterID := insertPhoto(e, "cam", "after.jpg", afterTime, probe.CaptureSourceExifOffset, "", "", &afterPt)
		ns, err := pipeline.LoadZoneNeighbours(ctx, e.db.Reader, wall, 0)
		if err != nil {
			t.Fatal(err)
		}
		r := pipeline.Result{Path: filepath.Join(e.root, "phone", "IMG_2041.jpg"), CapturedAt: &wall, CapturedAtSource: probe.CaptureSourceExifLocal}
		pipeline.ResolveCaptureZone(&r, zs, pipeline.ZoneInput{Wall: wall, Neighbours: ns})
		if r.CaptureTZSource != pipeline.CaptureTZNeighbours {
			t.Fatalf("expected neighbours zone at ingest, got %q", r.CaptureTZSource)
		}
		targetID := insertPhoto(e, "phone", "IMG_2041.jpg", *r.CapturedAt, probe.CaptureSourceExifLocal, r.CaptureTZ, r.CaptureTZSource, nil)
		return targetID, beforeID, afterID
	})

	if gpsLessFirst.capturedAt != neighboursFirst.capturedAt ||
		gpsLessFirst.tz != neighboursFirst.tz ||
		gpsLessFirst.tzSource != neighboursFirst.tzSource ||
		math.Abs(gpsLessFirst.suggestion.Lat-neighboursFirst.suggestion.Lat) > 1e-9 ||
		math.Abs(gpsLessFirst.suggestion.Lon-neighboursFirst.suggestion.Lon) > 1e-9 {
		t.Fatalf("ingest order changed outcome:\n  gps_less_first:  %+v\n  neighbours_first: %+v", gpsLessFirst, neighboursFirst)
	}
}

func TestDefaultZoneMoveExpiresProposalsAndCallsReresolve(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	zs := pipeline.ZoneSettings{Default: ""}
	beforePt := [2]float64{46.5400, 11.8800}
	afterPt := [2]float64{46.5450, 11.8900}
	wall := time.Date(2026, 8, 8, 10, 10, 0, 0, time.UTC)
	romeInstant := func(h, m int) time.Time {
		return pipeline.WallToInstant(time.Date(2026, 8, 8, h, m, 0, 0, time.UTC), "Europe/Rome")
	}

	insertNode := func(name string, at time.Time, timeSource, tz, tzSource string, gps *[2]float64) (int64, string) {
		t.Helper()
		path := filepath.Join(e.root, "mixed", name)
		var id int64
		e.tx(func(q *sqlcgen.Queries) error {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          "exp-" + name,
				StorageLocationID: e.locID,
				FilePath:          path,
				FileName:          name,
				FileExt:           "jpg",
				FilenameStem:      sql.NullString{String: name, Valid: true},
				SizeBytes:         1,
				IndexingStatus:    "INDEXED_SHALLOW",
				GraphStatus:       "LINKED",
				LifecycleState:    "ACTIVE",
				CapturedAtUnix:    sql.NullInt64{Int64: at.Unix(), Valid: true},
			})
			if err != nil {
				return err
			}
			id = n.ID
			meta := map[string]string{"internal:capture_time_source": timeSource}
			if tz != "" {
				meta[pipeline.CaptureTZMetadataKey] = tz
			}
			if tzSource != "" {
				meta[pipeline.CaptureTZSourceMetadataKey] = tzSource
			}
			for k, v := range meta {
				if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
					NodeID: id, Source: "internal", Key: k, Value: v,
				}); err != nil {
					return err
				}
			}
			if gps != nil {
				for k, v := range map[string]string{
					"Composite:GPSLatitude":  strconv.FormatFloat(gps[0], 'f', -1, 64),
					"Composite:GPSLongitude": strconv.FormatFloat(gps[1], 'f', -1, 64),
				} {
					if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
						NodeID: id, Source: "exiftool", Key: k, Value: v,
					}); err != nil {
						return err
					}
				}
				if _, err := q.UpsertDerivedNodeLocation(ctx, sqlcgen.UpsertDerivedNodeLocationParams{
					NodeID: id, Lat: gps[0], Lon: gps[1], Source: "exif", GeocoderVersion: 1,
				}); err != nil {
					return err
				}
			}
			return nil
		})
		return id, path
	}

	targetID, targetPath := insertNode("target.jpg", wall, probe.CaptureSourceExifLocal, "UTC", pipeline.CaptureTZDefault, nil)
	beforeID, _ := insertNode("before.jpg", romeInstant(10, 0), probe.CaptureSourceExifOffset, "", "", &beforePt)
	_, _ = insertNode("after.jpg", romeInstant(10, 20), probe.CaptureSourceExifOffset, "", "", &afterPt)
	otherBasisID, _ := insertNode("other_basis.jpg", romeInstant(10, 5), probe.CaptureSourceExifOffset, "", "", nil)
	otherAfterID, _ := insertNode("other_after.jpg", romeInstant(10, 6), probe.CaptureSourceExifOffset, "", "", nil)

	var selfSuggID, basisSuggID, afterSuggID int64
	e.tx(func(q *sqlcgen.Queries) error {
		var err error
		selfSuggID, err = q.InsertLocationSuggestion(ctx, sqlcgen.InsertLocationSuggestionParams{
			NodeID: targetID, Lat: 46.54, Lon: 11.88, BasisNodeID: beforeID, EvidenceJson: `{"mode":"nearest"}`,
		})
		if err != nil {
			return err
		}
		basisSuggID, err = q.InsertLocationSuggestion(ctx, sqlcgen.InsertLocationSuggestionParams{
			NodeID: otherBasisID, Lat: 46.54, Lon: 11.88, BasisNodeID: targetID, EvidenceJson: `{"mode":"nearest"}`,
		})
		if err != nil {
			return err
		}
		afterSuggID, err = q.InsertLocationSuggestion(ctx, sqlcgen.InsertLocationSuggestionParams{
			NodeID: otherAfterID, Lat: 46.54, Lon: 11.88, BasisNodeID: beforeID,
			BasisAfterNodeID: sql.NullInt64{Int64: targetID, Valid: true}, EvidenceJson: `{"mode":"interpolated"}`,
		})
		return err
	})

	var reresolved []string
	w := NewWorker(e.db, nil, nil,
		WithCaptureZones(func() pipeline.ZoneSettings { return zs }),
		WithZoneReresolve(func(_ context.Context, path string) int {
			reresolved = append(reresolved, path)
			return 0
		}),
	)
	if _, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		id   int64
	}{
		{"self", selfSuggID},
		{"basis_node_id", basisSuggID},
		{"basis_after_node_id", afterSuggID},
	} {
		s, err := e.db.Reader.GetLocationSuggestion(ctx, tc.id)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if !s.ExpiredAt.Valid {
			t.Fatalf("expected %s suggestion %d to be expired after target moved", tc.name, tc.id)
		}
	}
	if len(reresolved) != 1 || reresolved[0] != targetPath {
		t.Fatalf("reresolved = %v, want [%s]", reresolved, targetPath)
	}
}

func TestResolveDefaultZonesBudgetAndCursor(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	zs := pipeline.ZoneSettings{Default: ""}
	beforePt := [2]float64{46.5400, 11.8800}
	afterPt := [2]float64{46.5450, 11.8900}
	wall := time.Date(2026, 8, 8, 10, 10, 0, 0, time.UTC)
	farWall := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	romeInstant := func(h, m int) time.Time {
		return pipeline.WallToInstant(time.Date(2026, 8, 8, h, m, 0, 0, time.UTC), "Europe/Rome")
	}

	insertNode := func(name string, at time.Time, timeSource, tz, tzSource string, gps *[2]float64) int64 {
		t.Helper()
		var id int64
		e.tx(func(q *sqlcgen.Queries) error {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          "bud-" + name,
				StorageLocationID: e.locID,
				FilePath:          filepath.Join(e.root, "bud", name),
				FileName:          name,
				FileExt:           "jpg",
				FilenameStem:      sql.NullString{String: name, Valid: true},
				SizeBytes:         1,
				IndexingStatus:    "INDEXED_SHALLOW",
				GraphStatus:       "LINKED",
				LifecycleState:    "ACTIVE",
				CapturedAtUnix:    sql.NullInt64{Int64: at.Unix(), Valid: true},
			})
			if err != nil {
				return err
			}
			id = n.ID
			meta := map[string]string{"internal:capture_time_source": timeSource}
			if tz != "" {
				meta[pipeline.CaptureTZMetadataKey] = tz
			}
			if tzSource != "" {
				meta[pipeline.CaptureTZSourceMetadataKey] = tzSource
			}
			for k, v := range meta {
				if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
					NodeID: id, Source: "internal", Key: k, Value: v,
				}); err != nil {
					return err
				}
			}
			if gps != nil {
				for k, v := range map[string]string{
					"Composite:GPSLatitude":  strconv.FormatFloat(gps[0], 'f', -1, 64),
					"Composite:GPSLongitude": strconv.FormatFloat(gps[1], 'f', -1, 64),
				} {
					if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
						NodeID: id, Source: "exiftool", Key: k, Value: v,
					}); err != nil {
						return err
					}
				}
				if _, err := q.UpsertDerivedNodeLocation(ctx, sqlcgen.UpsertDerivedNodeLocationParams{
					NodeID: id, Lat: gps[0], Lon: gps[1], Source: "exif", GeocoderVersion: 1,
				}); err != nil {
					return err
				}
			}
			return nil
		})
		return id
	}

	// Far-away node with no geotagged neighbours must be excluded by EXISTS.
	_ = insertNode("lonely.jpg", farWall, probe.CaptureSourceExifLocal, "UTC", pipeline.CaptureTZDefault, nil)
	firstID := insertNode("first.jpg", wall, probe.CaptureSourceExifLocal, "UTC", pipeline.CaptureTZDefault, nil)
	secondID := insertNode("second.jpg", wall, probe.CaptureSourceExifLocal, "UTC", pipeline.CaptureTZDefault, nil)
	_ = insertNode("before.jpg", romeInstant(10, 0), probe.CaptureSourceExifOffset, "", "", &beforePt)
	_ = insertNode("after.jpg", romeInstant(10, 20), probe.CaptureSourceExifOffset, "", "", &afterPt)

	candidates, err := e.db.Reader.ListDefaultCaptureTZCandidates(ctx, sqlcgen.ListDefaultCaptureTZCandidatesParams{
		AfterID:       0,
		MarginSeconds: sql.NullInt64{Int64: defaultZoneMarginSeconds, Valid: true},
		PageSize:      10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 2 || candidates[0].ID != firstID || candidates[1].ID != secondID {
		t.Fatalf("candidates = %+v, want [%d, %d] (lonely excluded)", candidates, firstID, secondID)
	}

	w := NewWorker(e.db, nil, nil,
		WithCaptureZones(func() pipeline.ZoneSettings { return zs }),
		WithZoneBudget(1),
		WithBatchSize(1),
	)
	changed, err := w.resolveDefaultZones(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if changed != 1 {
		t.Fatalf("first budgeted pass changed %d, want 1", changed)
	}
	if got := w.zoneResumePoint(); got != firstID {
		t.Fatalf("zoneCursor = %d, want %d", got, firstID)
	}
	changed, err = w.resolveDefaultZones(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if changed != 1 {
		t.Fatalf("second budgeted pass changed %d, want 1", changed)
	}
	if got := w.zoneResumePoint(); got != secondID {
		t.Fatalf("zoneCursor = %d, want %d after second budgeted pass", got, secondID)
	}
	changed, err = w.resolveDefaultZones(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if changed != 0 {
		t.Fatalf("third pass changed %d, want 0", changed)
	}
	if got := w.zoneResumePoint(); got != 0 {
		t.Fatalf("zoneCursor = %d, want 0 after reaching end", got)
	}
}
