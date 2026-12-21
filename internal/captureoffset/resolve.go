// Package captureoffset resolves each asset's local capture offset: the UTC
// offset, in minutes, of the wall clock at the place and moment of capture
// (media_nodes.capture_utc_offset_min). The instant stays captured_at_unix;
// this only says what a person standing there would have read, so day groups
// follow the place of the shot, not the viewer.
//
// Resolve is pure and imports only tz and geo, so the ingest pipeline and the
// background Worker share one order.
package captureoffset

import (
	"time"

	"github.com/s3ntin3l8/branchdam/internal/geo"
	"github.com/s3ntin3l8/branchdam/internal/tz"
)

const (
	// NeighbourWindow is how far, either side of a node's capture instant, a
	// geotagged neighbour may be shot to lend its offset.
	NeighbourWindow = 6 * time.Hour
	// MinNeighbours is how many agreeing neighbour files (summed across place
	// groups) the last step needs.
	MinNeighbours = 2
	// MaxNeighbours bounds how many neighbour place groups are read per node,
	// nearest in time first.
	MaxNeighbours = 200
)

// Neighbour is a place group of live nodes with their own first-hand
// position, shot near the node being resolved.
type Neighbour struct {
	Lat, Lon float64
	// EarliestUnix and LatestUnix are the group's earliest and latest
	// corrected capture instants.
	EarliestUnix int64
	LatestUnix   int64
	// Count is the number of files in the group.
	Count int
	// SameUploader is true when the group and the node share an uploader.
	SameUploader bool
}

// Input is what the order may read for one node.
type Input struct {
	// Unix is the node's corrected capture instant.
	Unix int64
	// Lat and Lon are the node's OWN first-hand position (its EXIF GPS or its
	// own DJI .srt sidecar), nil when it has none. Never an inherited,
	// suggested or user-set location.
	Lat, Lon *float64
	// RecordedZone is the IANA zone recorded for a zone-less (exif_local)
	// capture time (internal:capture_tz); empty for any other node.
	RecordedZone string
	// FileOffsetMin is the offset the file itself states (exif_offset or the
	// QuickTime keys source); nil when it states none.
	FileOffsetMin *int
	// ClockOffsetApplies is true when a camera clock offset applies to the
	// node: the camera's own zone was not trusted, so a file-stated offset is
	// not either.
	ClockOffsetApplies bool
	// HasUploader is true when the node has an uploader.
	HasUploader bool
	// Neighbours are the geotagged neighbour place groups near the instant,
	// the same uploader's first.
	Neighbours []Neighbour
	// Truncated is true when more neighbour place groups existed than were
	// read.
	Truncated bool
	// TruncatedSame is true when the first place group left out was the same
	// uploader's, so the read was cut inside that uploader's set. A cut among
	// other uploaders' groups leaves a complete same-uploader set.
	TruncatedSame bool
}

// Resolve applies the order and reports the offset in minutes, false when
// nothing yields one:
//
//  1. the zone at the node's own position, at the capture instant;
//  2. the recorded zone of an exif_local node, at the capture instant;
//  3. the offset the file states, unless a clock offset applies to the node;
//  4. geotagged neighbour place groups within NeighbourWindow, used only when
//     at least MinNeighbours files (summed across groups) exist and all agree.
//     A node with an uploader uses that uploader's groups when it has any, else
//     everyone's. Each group counts by the zone at its representative position,
//     checked at both EarliestUnix and LatestUnix so a daylight-saving change
//     inside the window disagrees; a stored offset, which may itself be
//     borrowed, never counts.
func Resolve(in Input) (int, bool) {
	if in.Lat != nil && in.Lon != nil {
		if off, ok := offsetAt(*in.Lat, *in.Lon, in.Unix); ok {
			return off, true
		}
	}
	if in.RecordedZone != "" {
		if off, ok := zoneOffset(in.RecordedZone, in.Unix); ok {
			return off, true
		}
	}
	if in.FileOffsetMin != nil && !in.ClockOffsetApplies {
		return *in.FileOffsetMin, true
	}
	return fromNeighbours(in)
}

// ResolveOwn is Resolve without the neighbour step: what the node's own data
// says, for the ingest path that has no neighbours to read.
func ResolveOwn(in Input) (int, bool) {
	in.Neighbours = nil
	return Resolve(in)
}

func fromNeighbours(in Input) (int, bool) {
	pool := in.Neighbours
	useSame := false
	if in.HasUploader {
		var same []Neighbour
		for _, n := range pool {
			if n.SameUploader {
				same = append(same, n)
			}
		}
		if len(same) > 0 {
			pool, useSame = same, true
		}
	}
	// A cut-short read may hide a disagreeing neighbour in the pool in use:
	// everyone's pool always, the uploader's when the cut fell inside it (the
	// rows are ordered same-uploader first).
	if in.Truncated {
		if !useSame || in.TruncatedSame {
			return 0, false
		}
	}
	window := int64(NeighbourWindow / time.Second)
	var (
		offset int
		count  int
	)
	for _, n := range pool {
		if n.Count <= 0 {
			continue
		}
		if d := n.EarliestUnix - in.Unix; d > window || d < -window {
			continue
		}
		if d := n.LatestUnix - in.Unix; d > window || d < -window {
			continue
		}
		offEarly, ok := offsetAt(n.Lat, n.Lon, n.EarliestUnix)
		if !ok {
			continue
		}
		offLate, ok := offsetAt(n.Lat, n.Lon, n.LatestUnix)
		if !ok {
			continue
		}
		if offEarly != offLate {
			return 0, false
		}
		if count > 0 && offEarly != offset {
			return 0, false
		}
		offset = offEarly
		count += n.Count
	}
	if count < MinNeighbours {
		return 0, false
	}
	return offset, true
}

// offsetAt is the offset of the zone at a position, at the instant. A (0, 0)
// position is a camera's "no fix" (geo.Valid) and counts as none.
func offsetAt(lat, lon float64, unix int64) (int, bool) {
	if !geo.Valid(lat, lon) {
		return 0, false
	}
	name, ok := tz.Lookup(lat, lon)
	if !ok {
		return 0, false
	}
	return zoneOffset(name, unix)
}

// zoneOffset is the named zone's UTC offset in minutes at the instant, so a
// daylight-saving change is read at the moment of capture.
func zoneOffset(name string, unix int64) (int, bool) {
	if !tz.Valid(name) {
		return 0, false
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return 0, false
	}
	_, secs := time.Unix(unix, 0).In(loc).Zone()
	return secs / 60, true
}
