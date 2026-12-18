// Package cameramodel maps the model name a file reports to the one name its
// camera is stored and shown under. DJI stills carry an internal model code
// (PP-101) while its videos carry a product name without spaces
// (OsmoPocket3); both are one camera. The mapping is a table with built-in
// defaults the user can edit (config cameraNames), for any brand.
package cameramodel

import (
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/config"
)

// RawKey is the node_metadata key (under source "internal") that keeps the
// file's own model when the stored camera_model is a name that differs from
// it. The row exists exactly when camera_model differs from the raw model.
const RawKey = "internal:camera_model_raw"

// Source values of Names.Source.
const (
	SourceDefault = "default"
	SourceUser    = "user"
	SourceNone    = "none"
)

// defaultMake is the make the built-in defaults apply to.
const defaultMake = "DJI"

// defaults are the verified built-in pairs (make DJI). Add no others.
var defaults = map[string]string{
	"PP-101":      "Osmo Pocket 3",
	"OsmoPocket3": "Osmo Pocket 3",
	"AC003":       "Osmo Action 4",
	"OsmoAction4": "Osmo Action 4",
	"Mini4 Pro":   "Mini 4 Pro",
	"NEO2":        "Neo 2",
}

// Names is the effective table: the built-in defaults plus the user's
// cameraNames entries. The zero value and a nil *Names hold the defaults only.
type Names struct {
	user map[string]string
}

// New builds the effective table from the configured entries. Entries are
// keyed by the trimmed camera; a later entry for the same camera wins.
func New(entries []config.CameraName) *Names {
	n := &Names{user: make(map[string]string, len(entries))}
	for _, e := range entries {
		cam, name := strings.TrimSpace(e.Camera), strings.TrimSpace(e.Name)
		if cam != "" && name != "" {
			n.user[cam] = name
		}
	}
	return n
}

// Name returns the name the camera that reports rawModel under make is stored
// as. A user entry (exact after trimming, any make) beats a default; a default
// applies to make DJI (case-insensitive). Anything else maps to itself,
// trimmed.
func (n *Names) Name(make, rawModel string) string {
	name, _ := n.resolve(make, rawModel)
	return name
}

// Source says where Name's answer came from: SourceUser for a user entry,
// SourceDefault for a built-in pair, SourceNone when the model maps to itself.
func (n *Names) Source(make, rawModel string) string {
	_, src := n.resolve(make, rawModel)
	return src
}

func (n *Names) resolve(make, rawModel string) (string, string) {
	raw := strings.TrimSpace(rawModel)
	if n != nil {
		if name, ok := n.user[raw]; ok {
			return name, SourceUser
		}
	}
	if name, ok := defaults[raw]; ok && strings.EqualFold(strings.TrimSpace(make), defaultMake) {
		return name, SourceDefault
	}
	return raw, SourceNone
}
