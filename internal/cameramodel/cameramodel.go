// Package cameramodel maps the model name a file reports to one canonical
// name per camera. DJI stills carry an internal model code (PP-101) while its
// videos carry a product name without spaces (OsmoPocket3); both are one
// camera, so the library stores a single name for it.
package cameramodel

import "strings"

// RawKey is the node_metadata key (under source "internal") that keeps the
// file's own model when the stored camera_model is a canonical name that
// differs from it.
const RawKey = "internal:camera_model_raw"

// Entry is one raw-to-canonical pair of the table.
type Entry struct {
	Make, Raw, Canonical string
}

// Table lists every rewrite. Only verified pairs belong here; the migration
// that rewrote existing rows carries the same pairs. Makes are upper-case.
var Table = []Entry{
	{"DJI", "PP-101", "Osmo Pocket 3"},
	{"DJI", "OsmoPocket3", "Osmo Pocket 3"},
	{"DJI", "AC003", "Osmo Action 4"},
	{"DJI", "OsmoAction4", "Osmo Action 4"},
	{"DJI", "Mini4 Pro", "Mini 4 Pro"},
	{"DJI", "NEO2", "Neo 2"},
}

// CanonicalCameraModel returns the canonical name for the camera that reports
// model under make. The make matches case-insensitively and the model exactly
// after trimming. A pair not in the table returns the trimmed model unchanged.
func CanonicalCameraModel(make, model string) string {
	model = strings.TrimSpace(model)
	make = strings.TrimSpace(make)
	for _, e := range Table {
		if e.Raw == model && strings.EqualFold(e.Make, make) {
			return e.Canonical
		}
	}
	return model
}

// Canonicalize is CanonicalCameraModel for callers that may not know the make
// (a device payload, a client-supplied model): without one it falls back to
// CanonicalKey.
func Canonicalize(make, model string) string {
	if strings.TrimSpace(make) == "" {
		return CanonicalKey(model)
	}
	return CanonicalCameraModel(make, model)
}

// CanonicalKey does the same for a settings key (cameraTimezones,
// cameraClockOffsets), which carries no make: a key that is a raw model of any
// table entry becomes its canonical name. Serials and unknown keys come back
// trimmed. Raw models are distinctive enough that a serial never collides.
func CanonicalKey(key string) string {
	key = strings.TrimSpace(key)
	for _, e := range Table {
		if e.Raw == key {
			return e.Canonical
		}
	}
	return key
}

// SameCamera reports whether two settings or node model names denote one
// camera: equal after trimming, or equal once both are canonicalised.
func SameCamera(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	return a == b || CanonicalKey(a) == CanonicalKey(b)
}
