package cameramodel

import (
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/config"
)

func TestNameDefaults(t *testing.T) {
	var none *Names
	for _, c := range []struct{ make, raw, want string }{
		{"DJI", "PP-101", "Osmo Pocket 3"},
		{"DJI", "OsmoPocket3", "Osmo Pocket 3"},
		{"DJI", "AC003", "Osmo Action 4"},
		{"DJI", "OsmoAction4", "Osmo Action 4"},
		{"DJI", "Mini4 Pro", "Mini 4 Pro"},
		{"DJI", "NEO2", "Neo 2"},
		{"dji", "NEO2", "Neo 2"},
		{" DJI ", " PP-101 ", "Osmo Pocket 3"},
		{"Sony", "AC003", "AC003"},
		{"", "AC003", "AC003"},
		{"DJI", "Mavic 3", "Mavic 3"},
		{"Canon", "  Canon EOS R5 ", "Canon EOS R5"},
	} {
		if got := none.Name(c.make, c.raw); got != c.want {
			t.Errorf("Name(%q, %q) = %q, want %q", c.make, c.raw, got, c.want)
		}
		if got := New(nil).Name(c.make, c.raw); got != c.want {
			t.Errorf("New(nil).Name(%q, %q) = %q, want %q", c.make, c.raw, got, c.want)
		}
	}
}

func TestNameUserEntries(t *testing.T) {
	n := New([]config.CameraName{
		{Camera: "OsmoPocket3", Name: "Pocket 3"},
		{Camera: " AC003 ", Name: "AC003"}, // switches the default off
		{Camera: "X100V", Name: " Fuji X100V "},
	})
	for _, c := range []struct{ make, raw, want, src string }{
		{"DJI", "OsmoPocket3", "Pocket 3", SourceUser},
		{"DJI", "PP-101", "Osmo Pocket 3", SourceDefault},
		{"DJI", "AC003", "AC003", SourceUser},
		{"DJI", "OsmoAction4", "Osmo Action 4", SourceDefault},
		{"Fujifilm", "X100V", "Fuji X100V", SourceUser},
		{"", "X100V", "Fuji X100V", SourceUser},
		{"Sony", "AC003", "AC003", SourceUser},
		{"Canon", "EOS R5", "EOS R5", SourceNone},
	} {
		if got := n.Name(c.make, c.raw); got != c.want {
			t.Errorf("Name(%q, %q) = %q, want %q", c.make, c.raw, got, c.want)
		}
		if got := n.Source(c.make, c.raw); got != c.src {
			t.Errorf("Source(%q, %q) = %q, want %q", c.make, c.raw, got, c.src)
		}
	}
}
