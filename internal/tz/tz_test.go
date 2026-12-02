package tz

import (
	"testing"
	"time"
)

func TestLookup(t *testing.T) {
	cases := []struct {
		name     string
		lat, lon float64
		want     string
	}{
		{"Bali (Ubud)", -8.5069, 115.2625, "Asia/Makassar"},
		{"Munich", 48.1374, 11.5755, "Europe/Berlin"},
		{"Phoenix", 33.4484, -112.0740, "America/Phoenix"},
		{"Denver", 39.7392, -104.9903, "America/Denver"},
		{"Sydney", -33.8688, 151.2093, "Australia/Sydney"},
		{"Perth", -31.9523, 115.8613, "Australia/Perth"},
		{"Vladivostok", 43.1155, 131.8855, "Asia/Vladivostok"},
		{"mid-Atlantic", 0, -30, "Etc/GMT+2"},
	}
	for _, c := range cases {
		got, ok := Lookup(c.lat, c.lon)
		if !ok || got != c.want {
			t.Errorf("%s: Lookup(%v, %v) = %q, %v; want %q", c.name, c.lat, c.lon, got, ok, c.want)
		}
	}
}

// Bali is UTC+8 all year; Phoenix has no DST, so in summer it is an hour
// behind Denver and in winter the same as Denver.
func TestLookupOffsets(t *testing.T) {
	offset := func(lat, lon float64, at time.Time) int {
		name, ok := Lookup(lat, lon)
		if !ok {
			t.Fatalf("no zone at %v,%v", lat, lon)
		}
		loc, err := time.LoadLocation(name)
		if err != nil {
			t.Fatalf("LoadLocation(%q): %v", name, err)
		}
		_, off := at.In(loc).Zone()
		return off
	}
	summer := time.Date(2017, 7, 22, 12, 0, 0, 0, time.UTC)
	winter := time.Date(2017, 1, 22, 12, 0, 0, 0, time.UTC)
	if got := offset(-8.65, 115.2167, summer); got != 8*3600 {
		t.Errorf("Bali summer offset = %d, want +8h", got)
	}
	if got := offset(48.1374, 11.5755, summer); got != 2*3600 {
		t.Errorf("Munich summer offset = %d, want +2h", got)
	}
	if got := offset(48.1374, 11.5755, winter); got != 3600 {
		t.Errorf("Munich winter offset = %d, want +1h", got)
	}
	ph, de := offset(33.4484, -112.0740, summer), offset(39.7392, -104.9903, summer)
	if ph != -7*3600 || de != -6*3600 {
		t.Errorf("summer Phoenix/Denver offsets = %d/%d, want -7h/-6h", ph, de)
	}
	ph, de = offset(33.4484, -112.0740, winter), offset(39.7392, -104.9903, winter)
	if ph != de || ph != -7*3600 {
		t.Errorf("winter Phoenix/Denver offsets = %d/%d, want both -7h", ph, de)
	}
}

func TestLookupOutOfRange(t *testing.T) {
	for _, c := range [][2]float64{{91, 0}, {-91, 0}, {0, 181}, {0, -181}} {
		if z, ok := Lookup(c[0], c[1]); ok {
			t.Errorf("Lookup(%v) = %q, want none", c, z)
		}
	}
}

func TestValid(t *testing.T) {
	for name, want := range map[string]bool{"Europe/Berlin": true, "UTC": true, "": false, "Local": false, "Mars/Olympus": false} {
		if Valid(name) != want {
			t.Errorf("Valid(%q) = %v, want %v", name, !want, want)
		}
	}
}
