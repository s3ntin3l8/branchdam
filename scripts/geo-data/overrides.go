package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/geo/poly"
)

// Keep this cap in sync with internal/geo/overrides.go.
const maxOverrideRadiusKm = 5.0

// writeCorrections reports every foreign-polygon centre for human curation.
// The report is deliberately separate from the curated input: territorial
// disagreements must never become overrides just because they were reported.
func writeCorrections(placesPath, countriesPath, curatedPath, out, reportPath string) error {
	places, err := readGzip(placesPath)
	if err != nil {
		return err
	}
	packed, err := readGzip(countriesPath)
	if err != nil {
		return err
	}
	countries, err := poly.Decode(bytes.NewReader(packed))
	if err != nil {
		return err
	}
	curated, err := os.ReadFile(curatedPath)
	if err != nil {
		return err
	}
	report, rows, err := disagreements(places, countries)
	if err != nil {
		return err
	}
	for _, line := range strings.Split(string(curated), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) != 4 && len(fields) != 5 {
			return fmt.Errorf("malformed override %q", line)
		}
		if len(fields) == 5 {
			radiusKm, err := strconv.ParseFloat(fields[4], 64)
			if err != nil || radiusKm <= 0 || radiusKm > maxOverrideRadiusKm || math.IsNaN(radiusKm) {
				return fmt.Errorf("invalid override radius %q", line)
			}
		}
		if !rows[strings.Join(fields[:4], "\t")] {
			return fmt.Errorf("override is not a foreign-polygon place in this dataset: %q", line)
		}
	}
	if err := os.WriteFile(reportPath, report, 0o644); err != nil {
		return err
	}
	f, err := os.Create(out)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	zw, err := gzip.NewWriterLevel(f, gzip.BestCompression)
	if err != nil {
		return err
	}
	if _, err := zw.Write(curated); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "geo-data: %d foreign-polygon places -> %s; curated overrides -> %s\n", len(rows), reportPath, out)
	return f.Close()
}

func readGzip(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	defer func() { _ = zr.Close() }()
	return io.ReadAll(zr)
}

func disagreements(places []byte, countries []poly.Country) ([]byte, map[string]bool, error) {
	var report bytes.Buffer
	report.WriteString("#name\tlat\tlon\tcountry_code\tpolygon_country_code (GeoNames, CC BY 4.0; polygons: Natural Earth, public domain)\n")
	rows := map[string]bool{}
	sc := bufio.NewScanner(bytes.NewReader(places))
	for sc.Scan() {
		line := sc.Text()
		if line == "#countries" {
			break
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 6 {
			return nil, nil, fmt.Errorf("malformed place %q", line)
		}
		lat, err1 := strconv.ParseFloat(f[1], 64)
		lon, err2 := strconv.ParseFloat(f[2], 64)
		if err1 != nil || err2 != nil {
			return nil, nil, fmt.Errorf("bad coordinates in %q", line)
		}
		cc, _ := poly.Contains(countries, lon, lat)
		if cc == "" || cc == f[3] {
			continue
		}
		row := strings.Join(f[:4], "\t")
		rows[row] = true
		fmt.Fprintf(&report, "%s\t%s\n", row, cc)
	}
	return report.Bytes(), rows, sc.Err()
}
