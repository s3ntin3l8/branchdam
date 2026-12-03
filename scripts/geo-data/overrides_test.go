package main

import (
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/geo/poly"
)

func TestWriteCorrections(t *testing.T) {
	dir := t.TempDir()
	placesPath, countriesPath := filepath.Join(dir, "places.gz"), filepath.Join(dir, "countries.gz")
	curatedPath, out, reportPath := filepath.Join(dir, "curated.tsv"), filepath.Join(dir, "overrides.gz"), filepath.Join(dir, "disagreements.tsv")
	writeGzip := func(path string, data []byte) {
		t.Helper()
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		zw := gzip.NewWriter(f)
		if _, err := zw.Write(data); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	var packed bytes.Buffer
	countries := []poly.Country{poly.NewCountry("CH", [][]poly.Point{{
		{Lon: 0, Lat: 0}, {Lon: 2, Lat: 0}, {Lon: 2, Lat: 2}, {Lon: 0, Lat: 2}, {Lon: 0, Lat: 0},
	}})}
	if err := poly.Encode(&packed, countries); err != nil {
		t.Fatal(err)
	}
	writeGzip(countriesPath, packed.Bytes())
	writeGzip(placesPath, []byte("#places\nCorrection\t1\t1\tDE\tRegion\t1000\nSame\t1\t1\tCH\tRegion\t1000\nSea\t10\t10\tDE\tRegion\t1000\nTerritorial\t1.5\t1.5\tUA\tRegion\t1000\n#countries\nDE\tGermany\n"))
	curated := []byte("#curated subset\nCorrection\t1\t1\tDE\t5\n")
	if err := os.WriteFile(curatedPath, curated, 0o644); err != nil {
		t.Fatal(err)
	}
	var previous []byte
	for range 2 {
		if err := writeCorrections(placesPath, countriesPath, curatedPath, out, reportPath); err != nil {
			t.Fatal(err)
		}
		report, err := os.ReadFile(reportPath)
		if err != nil {
			t.Fatal(err)
		}
		want := "#name\tlat\tlon\tcountry_code\tpolygon_country_code (GeoNames, CC BY 4.0; polygons: Natural Earth, public domain)\nCorrection\t1\t1\tDE\tCH\nTerritorial\t1.5\t1.5\tUA\tCH\n"
		if string(report) != want {
			t.Fatalf("report = %q, want %q", report, want)
		}
		decoded, err := readGzip(out)
		if err != nil || !bytes.Equal(decoded, curated) {
			t.Fatalf("curated output = %q, %v", decoded, err)
		}
		compressed, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		if previous != nil && !bytes.Equal(previous, compressed) {
			t.Fatal("rebuild is not byte-identical")
		}
		previous = compressed
	}
	for _, tc := range []struct {
		row, wantErr string
	}{
		{"Stale\t1\t1\tDE\t1.25\n", "not a foreign-polygon place"},
		{"Correction\t1\t1\tDE\t1,25\n", "invalid override radius"},
		{"Correction\t1\t1\tDE\t5.01\n", "invalid override radius"},
	} {
		if err := os.WriteFile(curatedPath, []byte(tc.row), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := writeCorrections(placesPath, countriesPath, curatedPath, out, reportPath); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("curated row %q: error = %v, want %q", tc.row, err, tc.wantErr)
		}
	}
}
