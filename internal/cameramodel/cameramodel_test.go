package cameramodel

import "testing"

func TestCanonicalCameraModel(t *testing.T) {
	tests := []struct{ make, model, want string }{
		{"DJI", "PP-101", "Osmo Pocket 3"},
		{"DJI", "OsmoPocket3", "Osmo Pocket 3"},
		{"DJI", "AC003", "Osmo Action 4"},
		{"DJI", "OsmoAction4", "Osmo Action 4"},
		{"DJI", "Mini4 Pro", "Mini 4 Pro"},
		{"DJI", "NEO2", "Neo 2"},
		{"dji", "PP-101", "Osmo Pocket 3"},
		{" Dji ", "NEO2", "Neo 2"},
		{"DJI", "  PP-101\t", "Osmo Pocket 3"},
		{"Sony", "AC003", "AC003"},
		{"", "AC003", "AC003"},
		{"DJI", "Mavic 3", "Mavic 3"},
		{"DJI", " Mavic 3 ", "Mavic 3"},
		{"DJI", "pp-101", "pp-101"},
		{"Canon", "Canon EOS R5", "Canon EOS R5"},
		{"DJI", "", ""},
	}
	for _, tc := range tests {
		if got := CanonicalCameraModel(tc.make, tc.model); got != tc.want {
			t.Errorf("CanonicalCameraModel(%q, %q) = %q, want %q", tc.make, tc.model, got, tc.want)
		}
	}
}

func TestCanonicalKeyAndSameCamera(t *testing.T) {
	if got := CanonicalKey(" PP-101 "); got != "Osmo Pocket 3" {
		t.Errorf("CanonicalKey = %q", got)
	}
	if got := CanonicalKey("SN12345"); got != "SN12345" {
		t.Errorf("CanonicalKey serial = %q", got)
	}
	if !SameCamera("PP-101", "Osmo Pocket 3") || !SameCamera("Osmo Pocket 3", "OsmoPocket3") || !SameCamera("PP-101", "OsmoPocket3") {
		t.Error("expected same camera")
	}
	if SameCamera("PP-101", "AC003") || SameCamera("", "PP-101") {
		t.Error("expected different cameras")
	}
}
