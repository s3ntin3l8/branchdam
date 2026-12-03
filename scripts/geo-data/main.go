// Command geo-data builds internal/geo/data/places.tsv.gz from the GeoNames
// dumps (https://download.geonames.org/export/dump/, CC BY 4.0):
//
//	go run ./scripts/geo-data -dir <dump dir> -out internal/geo/data/places.tsv.gz
//
// <dump dir> holds cities1000.txt (unzipped), countryInfo.txt and
// admin1CodesASCII.txt. The output has one header line, then one line per
// populated place, sorted by GeoNames id so a rebuild from the same dump
// is byte-identical:
//
//	name \t lat \t lon \t country code \t admin1 name \t population
//
// followed by a "#countries" line and one "code \t name" line per country.
//
// With -ne-dir it also packs the country boundaries from the Natural Earth
// 1:10m admin-0 countries shapefile (public domain) into
// internal/geo/data/countries.bin.gz:
//
//	go run ./scripts/geo-data -dir <dump dir> -ne-dir <shapefile dir>
//
// It also writes disagreements.tsv beside the datasets: every place whose
// centre is in a foreign polygon, with both country codes. Review this report
// to maintain scripts/geo-data/overrides.tsv, a curated subset containing only
// confirmed simplification errors, never territorial stances. Check every
// candidate against the place's country and administrative unit, add the
// confirmed ones to the curated file and record the rows you leave out, with
// the reason, in its comments. The curated input is packed into
// overrides.tsv.gz; the report is not applied automatically.
// Run `make geo-data` and bump geo.Version when the data changes.
package main

import (
	"bufio"
	"compress/gzip"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// skipFeatureCodes drops sections of a city (PPLX), historical (PPLH),
// abandoned (PPLQ) and destroyed (PPLW) places: none names where a clip
// was shot.
var skipFeatureCodes = map[string]bool{"PPLX": true, "PPLH": true, "PPLQ": true, "PPLW": true}

type place struct {
	id       int64
	name     string
	lat, lon string
	cc       string
	admin1   string
	pop      int64
}

func main() {
	dir := flag.String("dir", "", "directory holding the GeoNames dump files")
	out := flag.String("out", "internal/geo/data/places.tsv.gz", "output path")
	neDir := flag.String("ne-dir", "", "directory holding the Natural Earth "+neShapefile+".shp and .dbf")
	countriesOut := flag.String("countries-out", "internal/geo/data/countries.bin.gz", "output path for the packed country boundaries")
	curated := flag.String("overrides", "scripts/geo-data/overrides.tsv", "curated simplification corrections (name, lat, lon, country_code, optional radius_km)")
	flag.Parse()
	if *dir == "" {
		fmt.Fprintln(os.Stderr, "geo-data: -dir is required")
		os.Exit(2)
	}
	if err := run(*dir, *out); err != nil {
		fmt.Fprintln(os.Stderr, "geo-data:", err)
		os.Exit(1)
	}
	if *neDir == "" {
		fmt.Fprintln(os.Stderr, "geo-data: -ne-dir not set, skipping the country boundaries")
		return
	}
	if err := writeCountries(*neDir, *countriesOut); err != nil {
		fmt.Fprintln(os.Stderr, "geo-data:", err)
		os.Exit(1)
	}
	outputDir := filepath.Dir(*out)
	if err := writeCorrections(*out, *countriesOut, *curated,
		filepath.Join(outputDir, "overrides.tsv.gz"), filepath.Join(outputDir, "disagreements.tsv")); err != nil {
		fmt.Fprintln(os.Stderr, "geo-data:", err)
		os.Exit(1)
	}
}

func run(dir, out string) error {
	countries, err := readTSV(filepath.Join(dir, "countryInfo.txt"), func(f []string) (string, string, bool) {
		if len(f) < 5 {
			return "", "", false
		}
		return f[0], f[4], true
	})
	if err != nil {
		return err
	}
	admin1, err := readTSV(filepath.Join(dir, "admin1CodesASCII.txt"), func(f []string) (string, string, bool) {
		if len(f) < 2 {
			return "", "", false
		}
		return f[0], f[1], true
	})
	if err != nil {
		return err
	}

	f, err := os.Open(filepath.Join(dir, "cities1000.txt"))
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	var places []place
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		fields := strings.Split(sc.Text(), "\t")
		if len(fields) < 15 || fields[6] != "P" || skipFeatureCodes[fields[7]] {
			continue
		}
		id, err := strconv.ParseInt(fields[0], 10, 64)
		if err != nil {
			return fmt.Errorf("bad id %q: %w", fields[0], err)
		}
		lat, err1 := strconv.ParseFloat(fields[4], 64)
		lon, err2 := strconv.ParseFloat(fields[5], 64)
		if err1 != nil || err2 != nil {
			return fmt.Errorf("bad coordinates on id %d", id)
		}
		pop, _ := strconv.ParseInt(fields[14], 10, 64)
		cc := fields[8]
		if _, ok := countries[cc]; !ok {
			continue
		}
		places = append(places, place{
			id:     id,
			name:   clean(fields[1]),
			lat:    strconv.FormatFloat(lat, 'f', 4, 64),
			lon:    strconv.FormatFloat(lon, 'f', 4, 64),
			cc:     cc,
			admin1: clean(admin1[cc+"."+fields[10]]),
			pop:    pop,
		})
	}
	if err := sc.Err(); err != nil {
		return err
	}
	sort.Slice(places, func(i, j int) bool { return places[i].id < places[j].id })

	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return err
	}
	w, err := os.Create(out)
	if err != nil {
		return err
	}
	defer func() { _ = w.Close() }() // the success path closes it explicitly below
	zw, err := gzip.NewWriterLevel(w, gzip.BestCompression)
	if err != nil {
		return err
	}
	// Write errors on bw are sticky and surface from bw.Flush below.
	bw := bufio.NewWriter(zw)
	_, _ = fmt.Fprintln(bw, "#places name lat lon cc admin1 population (GeoNames, CC BY 4.0)")
	for _, p := range places {
		_, _ = fmt.Fprintf(bw, "%s\t%s\t%s\t%s\t%s\t%d\n", p.name, p.lat, p.lon, p.cc, p.admin1, p.pop)
	}
	_, _ = fmt.Fprintln(bw, "#countries")
	codes := make([]string, 0, len(countries))
	for cc := range countries {
		codes = append(codes, cc)
	}
	sort.Strings(codes)
	for _, cc := range codes {
		_, _ = fmt.Fprintf(bw, "%s\t%s\n", cc, clean(countries[cc]))
	}
	if err := bw.Flush(); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "geo-data: %d places, %d countries -> %s\n", len(places), len(codes), out)
	return w.Close()
}

func readTSV(path string, pick func([]string) (string, string, bool)) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	m := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if k, v, ok := pick(strings.Split(line, "\t")); ok {
			m[k] = v
		}
	}
	return m, sc.Err()
}

// clean keeps a field on one TSV cell.
func clean(s string) string {
	return strings.TrimSpace(strings.NewReplacer("\t", " ", "\n", " ", "\r", " ").Replace(s))
}
