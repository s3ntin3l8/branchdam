package config

import (
	"strings"
	"testing"
)

func TestValidateCameraNames(t *testing.T) {
	long := strings.Repeat("x", MaxCameraNameLen+1)
	for _, c := range []struct {
		name    string
		list    []CameraName
		wantErr string // substring, "" for valid
	}{
		{"empty list", nil, ""},
		{"plain entry", []CameraName{{"PP-101", "Osmo Pocket 3"}}, ""},
		{"name equal to camera switches a default off", []CameraName{{"AC003", "AC003"}}, ""},
		{"max length", []CameraName{{strings.Repeat("x", MaxCameraNameLen), "N"}}, ""},
		{"empty camera", []CameraName{{"A", "B"}, {" ", "N"}}, "cameraNames[1]: camera cannot be empty"},
		{"empty name", []CameraName{{"A", " "}}, "cameraNames[0]: name cannot be empty"},
		{"camera too long", []CameraName{{long, "N"}}, "cameraNames[0]: camera is longer than 128"},
		{"name too long", []CameraName{{"A", "B"}, {"C", long}}, "cameraNames[1]: name is longer than 128"},
		{"duplicate camera", []CameraName{{"A", "B"}, {"A", "C"}}, "cameraNames[1]: duplicate camera"},
		{"duplicate after trimming", []CameraName{{"A", "B"}, {" A ", "C"}}, "cameraNames[1]: duplicate camera"},
		{"slash in name", []CameraName{{"A", "B/C"}}, "cameraNames[0]: name must not contain"},
		{"slash in camera", []CameraName{{"A/B", "C"}}, "cameraNames[0]: camera must not contain"},
		{"control character", []CameraName{{"A", "B\nC"}}, "cameraNames[0]: name must not contain"},
		{"chain", []CameraName{{"A", "B"}, {"B", "C"}}, "cameraNames[0]: name \"B\" is also another entry's camera"},
		{"cycle", []CameraName{{"A", "B"}, {"B", "A"}}, "cameraNames[0]"},
		{"onto an off-switch", []CameraName{{"A", "A"}, {"B", "A"}}, "cameraNames[1]"},
	} {
		err := ValidateCameraNames(c.list)
		switch {
		case c.wantErr == "" && err != nil:
			t.Errorf("%s: unexpected error %v", c.name, err)
		case c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)):
			t.Errorf("%s: error %v, want it to contain %q", c.name, err, c.wantErr)
		}
	}
}
