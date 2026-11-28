package main

// The country boundaries: Natural Earth 1:10m admin-0 countries (public
// domain, https://www.naturalearthdata.com/downloads/10m-cultural-vectors/).
// They are packed into internal/geo/data/countries.bin.gz, which internal/geo
// embeds to name the country of a coordinate before naming the city.

import (
	"bufio"
	"compress/gzip"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/s3ntin3l8/branchdam/internal/geo/poly"
)

// neShapefile is the base name of the Natural Earth admin-0 countries file.
const neShapefile = "ne_10m_admin_0_countries"

// writeCountries packs the Natural Earth admin-0 boundaries into the
// embedded country dataset.
func writeCountries(dir, out string) error {
	countries, err := buildCountries(
		filepath.Join(dir, neShapefile+".shp"),
		filepath.Join(dir, neShapefile+".dbf"),
	)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return err
	}
	f, err := os.Create(out)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }() // the success path closes it explicitly below
	zw, err := gzip.NewWriterLevel(f, gzip.BestCompression)
	if err != nil {
		return err
	}
	bw := bufio.NewWriter(zw)
	if err := poly.Encode(bw, countries); err != nil {
		return err
	}
	if err := bw.Flush(); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	rings := 0
	for _, c := range countries {
		rings += len(c.Rings)
	}
	fmt.Fprintf(os.Stderr, "geo-data: %d countries, %d rings -> %s\n", len(countries), rings, out)
	return f.Close()
}

// buildCountries turns the Natural Earth admin-0 countries shapefile into the
// country polygons. Every entity with an ISO 3166-1 alpha-2 code becomes one
// country; the entities Natural Earth marks with "-99" (disputed and
// indeterminate areas such as Somaliland) have no country to name and are
// left out.
func buildCountries(shpPath, dbfPath string) ([]poly.Country, error) {
	shapes, err := readShapes(shpPath)
	if err != nil {
		return nil, err
	}
	fields, records, err := readDBF(dbfPath)
	if err != nil {
		return nil, err
	}
	if len(shapes) != len(records) {
		return nil, fmt.Errorf("%s: %d shapes but %d attribute records", dbfPath, len(shapes), len(records))
	}
	codeAt, ok := column(fields, "ISO_A2_EH")
	if !ok {
		return nil, fmt.Errorf("%s: no ISO_A2_EH column", dbfPath)
	}
	ringsByCode := map[string][][]poly.Point{}
	for i, s := range shapes {
		code := records[i][codeAt]
		if code == "" || code == "-99" {
			continue
		}
		ringsByCode[code] = append(ringsByCode[code], s.rings...)
	}
	codes := make([]string, 0, len(ringsByCode))
	for code := range ringsByCode {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	countries := make([]poly.Country, 0, len(codes))
	for _, code := range codes {
		c := poly.NewCountry(code, ringsByCode[code])
		if len(c.Rings) == 0 {
			continue
		}
		countries = append(countries, c)
	}
	if len(countries) == 0 {
		return nil, fmt.Errorf("%s: no countries with a usable code", dbfPath)
	}
	return countries, nil
}
