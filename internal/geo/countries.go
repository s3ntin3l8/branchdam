package geo

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"fmt"

	"github.com/s3ntin3l8/branchdam/internal/geo/poly"
)

// countriesGz holds the packed country boundaries: the Natural Earth 1:10m
// admin-0 countries (public domain), packed by scripts/geo-data.

//go:embed data/countries.bin.gz
var countriesGz []byte

// parseCountries reads the embedded country boundaries.
func parseCountries(gz []byte) ([]poly.Country, error) {
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return nil, fmt.Errorf("geo: open country dataset: %w", err)
	}
	defer func() { _ = zr.Close() }()
	countries, err := poly.Decode(zr)
	if err != nil {
		return nil, fmt.Errorf("geo: country dataset: %w", err)
	}
	if len(countries) == 0 {
		return nil, fmt.Errorf("geo: empty country dataset")
	}
	return countries, nil
}
