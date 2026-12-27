package reprobe

import (
	"context"
	"database/sql"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

// Re-reading a file expires its pending location proposal when that changes
// its capture time, and only then: a hand-set time differs from the file's own
// on every read but does not move.
func TestReprobeExpiresLocationSuggestionOnlyWhenCaptureTimeMoves(t *testing.T) {
	for _, tc := range []struct {
		name        string
		shift       int64
		handSet     bool
		wantExpired bool
	}{
		{"moved", -600, false, true},
		{"unchanged", 0, false, false},
		{"hand-set", -600, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			ctx := context.Background()
			const tags = "EXIF:Make=Epson\nEXIF:DateTimeOriginal=2001:02:03 04:05:06\nEXIF:OffsetTimeOriginal=+00:00\n"
			n := e.index(t, "photo.jpg", tags)
			basis := e.index(t, "basis.jpg", tags+"EXIF:Model=X\n")
			var sugID int64
			if err := e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
				if err := q.SetNodeCapturedAt(ctx, sqlcgen.SetNodeCapturedAtParams{
					// 2001-02-03T04:05:06Z is the file's own time.
					ID: n.ID, CapturedAtUnix: sql.NullInt64{Int64: 981173106 + tc.shift, Valid: true},
				}); err != nil {
					return err
				}
				if err := q.SetNodeCapturedAt(ctx, sqlcgen.SetNodeCapturedAtParams{
					ID: basis.ID, CapturedAtUnix: sql.NullInt64{Int64: 981173106, Valid: true},
				}); err != nil {
					return err
				}
				if tc.handSet {
					if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
						NodeID: n.ID, Source: "internal", Key: probe.CaptureTimeSourceMetadataKey, Value: probe.CaptureSourceUser,
					}); err != nil {
						return err
					}
				}
				var err error
				sugID, err = q.InsertLocationSuggestion(ctx, sqlcgen.InsertLocationSuggestionParams{
					NodeID: n.ID, Lat: 1, Lon: 2, BasisNodeID: basis.ID, EvidenceJson: "{}",
				})
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if stats, err := e.worker.ProcessBatch(ctx); err != nil || stats.Refreshed != 2 {
				t.Fatalf("reprobe = %+v, %v; want two refreshed", stats, err)
			}
			row, err := e.db.Reader.GetLocationSuggestion(ctx, sugID)
			if err != nil {
				t.Fatal(err)
			}
			if row.ExpiredAt.Valid != tc.wantExpired {
				t.Fatalf("expired = %v, want %v", row.ExpiredAt.Valid, tc.wantExpired)
			}
		})
	}
}
