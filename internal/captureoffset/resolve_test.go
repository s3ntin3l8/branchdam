package captureoffset

import (
	"testing"
	"time"
)

func f(v float64) *float64 { return &v }
func i(v int) *int         { return &v }

// Surabaya (UTC+7), Berlin (UTC+1 winter, UTC+2 summer), Bali (UTC+8).
var (
	surabayaLat, surabayaLon = f(-7.25), f(112.75)
	baliLat, baliLon         = f(-8.65), f(115.2)
	berlinLat, berlinLon     = f(52.52), f(13.4)
)

func at(s string) int64 {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t.Unix()
}

func TestResolveOwnPositionWins(t *testing.T) {
	got, ok := Resolve(Input{
		Unix: at("2026-08-07T22:22:00Z"), Lat: surabayaLat, Lon: surabayaLon,
		RecordedZone: "America/New_York", FileOffsetMin: i(-300),
	})
	if !ok || got != 420 {
		t.Errorf("own position = %d, %v; want 420", got, ok)
	}
}

func TestResolveNoFixIsNoPosition(t *testing.T) {
	zero := f(0)
	got, ok := Resolve(Input{Unix: at("2026-08-07T22:22:00Z"), Lat: zero, Lon: zero, FileOffsetMin: i(120)})
	if !ok || got != 120 {
		t.Errorf("(0,0) fix = %d, %v; want the file offset 120", got, ok)
	}
}

func TestResolveDaylightSavingAtTheInstant(t *testing.T) {
	winter, _ := Resolve(Input{Unix: at("2026-01-15T12:00:00Z"), Lat: berlinLat, Lon: berlinLon})
	summer, _ := Resolve(Input{Unix: at("2026-07-15T12:00:00Z"), Lat: berlinLat, Lon: berlinLon})
	if winter != 60 || summer != 120 {
		t.Errorf("Berlin winter/summer = %d/%d; want 60/120", winter, summer)
	}
	// The recorded zone is read at the instant too, across the change.
	before, _ := Resolve(Input{Unix: at("2026-03-29T00:30:00Z"), RecordedZone: "Europe/Berlin"})
	after, _ := Resolve(Input{Unix: at("2026-03-29T01:30:00Z"), RecordedZone: "Europe/Berlin"})
	if before != 60 || after != 120 {
		t.Errorf("Berlin around the change = %d/%d; want 60/120", before, after)
	}
}

func TestResolveRecordedZone(t *testing.T) {
	got, ok := Resolve(Input{Unix: at("2026-08-07T22:22:00Z"), RecordedZone: "Asia/Jakarta", FileOffsetMin: i(0)})
	if !ok || got != 420 {
		t.Errorf("recorded zone = %d, %v; want 420", got, ok)
	}
	if _, ok := Resolve(Input{Unix: at("2026-08-07T22:22:00Z"), RecordedZone: "Not/AZone"}); ok {
		t.Error("an unloadable recorded zone must yield nothing")
	}
}

func TestResolveFileOffset(t *testing.T) {
	got, ok := Resolve(Input{Unix: at("2026-08-07T22:22:00Z"), FileOffsetMin: i(330)})
	if !ok || got != 330 {
		t.Errorf("file offset = %d, %v; want 330", got, ok)
	}
	// Zero is a valid stated offset.
	got, ok = Resolve(Input{Unix: at("2026-08-07T22:22:00Z"), FileOffsetMin: i(0)})
	if !ok || got != 0 {
		t.Errorf("file offset 0 = %d, %v; want 0, true", got, ok)
	}
}

func TestResolveFileOffsetSkippedWhenClockOffsetApplies(t *testing.T) {
	in := Input{Unix: at("2026-08-07T22:22:00Z"), FileOffsetMin: i(330), ClockOffsetApplies: true}
	if got, ok := Resolve(in); ok {
		t.Errorf("a file offset with a clock offset applied = %d; want none", got)
	}
	// Position still wins even then: it is first-hand.
	in.Lat, in.Lon = surabayaLat, surabayaLon
	if got, ok := Resolve(in); !ok || got != 420 {
		t.Errorf("position with a clock offset = %d, %v; want 420", got, ok)
	}
}

func neighbours(lat, lon *float64, unix int64, n int, same bool) []Neighbour {
	out := make([]Neighbour, n)
	for k := range out {
		ts := unix + int64(k*60)
		out[k] = Neighbour{Lat: *lat, Lon: *lon, EarliestUnix: ts, LatestUnix: ts, Count: 1, SameUploader: same}
	}
	return out
}

func TestResolveNeighboursAgree(t *testing.T) {
	base := at("2026-08-07T22:22:00Z")
	got, ok := Resolve(Input{Unix: base, Neighbours: neighbours(surabayaLat, surabayaLon, base-3600, 2, false)})
	if !ok || got != 420 {
		t.Errorf("two agreeing neighbours = %d, %v; want 420", got, ok)
	}
}

func TestResolveNeighboursDisagree(t *testing.T) {
	base := at("2026-08-07T22:22:00Z")
	ns := append(neighbours(surabayaLat, surabayaLon, base-3600, 2, false), neighbours(baliLat, baliLon, base+3600, 1, false)...)
	if got, ok := Resolve(Input{Unix: base, Neighbours: ns}); ok {
		t.Errorf("disagreeing neighbours = %d; want none", got)
	}
}

func TestResolveOneNeighbourIsNotEnough(t *testing.T) {
	base := at("2026-08-07T22:22:00Z")
	if got, ok := Resolve(Input{Unix: base, Neighbours: neighbours(surabayaLat, surabayaLon, base, 1, false)}); ok {
		t.Errorf("one neighbour = %d; want none", got)
	}
}

func TestResolveNeighboursOutsideTheWindow(t *testing.T) {
	base := at("2026-08-07T22:22:00Z")
	ns := neighbours(surabayaLat, surabayaLon, base+7*3600, 3, false)
	if got, ok := Resolve(Input{Unix: base, Neighbours: ns}); ok {
		t.Errorf("neighbours 7h away = %d; want none", got)
	}
}

func TestResolveNeighbourWithoutPositionCountsForNothing(t *testing.T) {
	base := at("2026-08-07T22:22:00Z")
	// A (0, 0) neighbour is not a first-hand position, so nothing is lent.
	ns := []Neighbour{
		{Lat: 0, Lon: 0, EarliestUnix: base, LatestUnix: base, Count: 1},
		{Lat: 0, Lon: 0, EarliestUnix: base + 60, LatestUnix: base + 60, Count: 1},
		{Lat: 0, Lon: 0, EarliestUnix: base + 120, LatestUnix: base + 120, Count: 1},
	}
	if got, ok := Resolve(Input{Unix: base, Neighbours: ns}); ok {
		t.Errorf("no-fix neighbours = %d; want none", got)
	}
}

func TestResolveUploaderPreference(t *testing.T) {
	base := at("2026-08-07T22:22:00Z")
	mine := neighbours(baliLat, baliLon, base-600, 2, true)
	others := neighbours(surabayaLat, surabayaLon, base-300, 3, false)
	got, ok := Resolve(Input{Unix: base, HasUploader: true, Neighbours: append(append([]Neighbour{}, others...), mine...)})
	if !ok || got != 480 {
		t.Errorf("uploader with neighbours = %d, %v; want its own 480", got, ok)
	}
	// An uploader with none of its own falls back to everyone's.
	got, ok = Resolve(Input{Unix: base, HasUploader: true, Neighbours: others})
	if !ok || got != 420 {
		t.Errorf("uploader without neighbours = %d, %v; want 420", got, ok)
	}
	// A node without an uploader mixes both and finds them disagreeing.
	if got, ok := Resolve(Input{Unix: base, Neighbours: append(append([]Neighbour{}, others...), mine...)}); ok {
		t.Errorf("no uploader, mixed neighbours = %d; want none", got)
	}
}

func TestResolveOwnIgnoresNeighbours(t *testing.T) {
	base := at("2026-08-07T22:22:00Z")
	if got, ok := ResolveOwn(Input{Unix: base, Neighbours: neighbours(surabayaLat, surabayaLon, base, 3, false)}); ok {
		t.Errorf("ResolveOwn used neighbours: %d", got)
	}
}

func TestResolveNothing(t *testing.T) {
	if got, ok := Resolve(Input{Unix: at("2026-08-07T22:22:00Z")}); ok {
		t.Errorf("empty input = %d; want none", got)
	}
}

func TestResolveTruncatedReadIsNotAllAgree(t *testing.T) {
	base := at("2026-08-07T22:22:00Z")
	mine := neighbours(baliLat, baliLon, base-600, 2, true)
	others := neighbours(surabayaLat, surabayaLon, base-300, 3, false)
	// The cut fell among everyone's neighbours: a disagreeing one may be hidden.
	if got, ok := Resolve(Input{Unix: base, Neighbours: others, Truncated: true}); ok {
		t.Errorf("truncated, no uploader = %d; want none", got)
	}
	// The uploader's own set fits whole before the cut: it still decides.
	in := Input{Unix: base, HasUploader: true, Neighbours: append(append([]Neighbour{}, mine...), others...), Truncated: true}
	if got, ok := Resolve(in); !ok || got != 480 {
		t.Errorf("truncated after the uploader's set = %d, %v; want 480", got, ok)
	}
	// The cut fell inside the uploader's own set.
	in.Neighbours = mine
	in.TruncatedSame = true
	if got, ok := Resolve(in); ok {
		t.Errorf("truncated inside the uploader's set = %d; want none", got)
	}
}

// Exactly MaxNeighbours agreeing same-uploader rows plus one other uploader's
// row: the read is cut, but the omitted row is not the uploader's, so the
// complete same-uploader set decides.
func TestResolveTruncatedAtTheUploaderBoundary(t *testing.T) {
	base := at("2026-08-07T22:22:00Z")
	mine := neighbours(baliLat, baliLon, base-600, MaxNeighbours, true)
	in := Input{Unix: base, HasUploader: true, Neighbours: mine, Truncated: true}
	if got, ok := Resolve(in); !ok || got != 480 {
		t.Errorf("full same-uploader set, other row omitted = %d, %v; want 480", got, ok)
	}
	in.TruncatedSame = true
	if got, ok := Resolve(in); ok {
		t.Errorf("cut inside the uploader's set = %d; want none", got)
	}
}

func TestResolveNeighbourGroupStraddlesDST(t *testing.T) {
	// Europe/Berlin switches from UTC+1 to UTC+2 at 2026-03-29T01:00:00Z.
	base := at("2026-03-29T01:00:00Z")
	ns := []Neighbour{{
		Lat: *berlinLat, Lon: *berlinLon,
		EarliestUnix: base - 30*60,
		LatestUnix:   base + 30*60,
		Count:        10,
	}}
	if got, ok := Resolve(Input{Unix: base, Neighbours: ns}); ok {
		t.Errorf("group straddling DST = %d; want none", got)
	}
}

func TestResolveNeighbourCountsFilesNotGroups(t *testing.T) {
	base := at("2026-08-07T22:22:00Z")
	// One group holding 2 files satisfies MinNeighbours.
	ns := []Neighbour{{Lat: *surabayaLat, Lon: *surabayaLon, EarliestUnix: base - 60, LatestUnix: base, Count: 2}}
	if got, ok := Resolve(Input{Unix: base, Neighbours: ns}); !ok || got != 420 {
		t.Errorf("one group with 2 files = %d, %v; want 420", got, ok)
	}
	// Two groups with 1 file each also satisfy MinNeighbours.
	ns = []Neighbour{
		{Lat: *surabayaLat, Lon: *surabayaLon, EarliestUnix: base - 60, LatestUnix: base - 60, Count: 1},
		{Lat: *surabayaLat + 0.05, Lon: *surabayaLon, EarliestUnix: base + 60, LatestUnix: base + 60, Count: 1},
	}
	if got, ok := Resolve(Input{Unix: base, Neighbours: ns}); !ok || got != 420 {
		t.Errorf("two groups with 1 file each = %d, %v; want 420", got, ok)
	}
}
