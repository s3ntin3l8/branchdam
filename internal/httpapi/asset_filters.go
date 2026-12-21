package httpapi

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"
)

// maxMultiFilterValues caps each repeated/multi-value asset list filter.
// Checked in the handlers (not via Huma's maxItems tag) so exceeding it
// returns HTTP 400 with the standard problem+json body rather than 422.
const maxMultiFilterValues = 50

// stringList accepts either a single JSON string ("DJI") or an array of
// strings (["DJI", "SONY"]) in JSON bodies such as BulkAssetFilter.
type stringList []string

func (s *stringList) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*s = nil
		return nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var vals []string
		if err := json.Unmarshal(data, &vals); err != nil {
			return err
		}
		*s = vals
		return nil
	}
	var single string
	if err := json.Unmarshal(data, &single); err != nil {
		return err
	}
	*s = []string{single}
	return nil
}

// Schema tells Huma's body validator to accept either a single string or an
// array of strings before UnmarshalJSON runs.
func (stringList) Schema(_ huma.Registry) *huma.Schema {
	return &huma.Schema{
		OneOf: []*huma.Schema{
			{Type: huma.TypeString},
			{Type: huma.TypeArray, Items: &huma.Schema{Type: huma.TypeString}},
		},
	}
}

// int64List accepts either a single JSON integer (1) or an array of integers
// ([1, 2]) in JSON bodies such as BulkAssetFilter.
type int64List []int64

func (s *int64List) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*s = nil
		return nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var vals []int64
		if err := json.Unmarshal(data, &vals); err != nil {
			return err
		}
		*s = vals
		return nil
	}
	var single int64
	if err := json.Unmarshal(data, &single); err != nil {
		return err
	}
	*s = []int64{single}
	return nil
}

// Schema tells Huma's body validator to accept either a single integer or an
// array of integers before UnmarshalJSON runs.
func (int64List) Schema(_ huma.Registry) *huma.Schema {
	return &huma.Schema{
		OneOf: []*huma.Schema{
			{Type: huma.TypeInteger},
			{Type: huma.TypeArray, Items: &huma.Schema{Type: huma.TypeInteger}},
		},
	}
}

func checkMultiFilterCap(name string, n int) error {
	if n > maxMultiFilterValues {
		return huma.Error400BadRequest(fmt.Sprintf("%s accepts at most %d values", name, maxMultiFilterValues))
	}
	return nil
}

// normalizeStringFilterList validates cap (400), trims each value, drops
// blanks, validates maxLen and enum per value (422), and deduplicates while
// preserving order.
func normalizeStringFilterList(name string, raw []string, maxLen int, enum []string) ([]string, error) {
	if err := checkMultiFilterCap(name, len(raw)); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if maxLen > 0 && utf8.RuneCountInString(v) > maxLen {
			return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("%s must be at most %d characters", name, maxLen))
		}
		if len(enum) > 0 && !slices.Contains(enum, v) {
			return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("%s must be one of %s", name, strings.Join(enum, ", ")))
		}
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out, nil
}

// encodeStringFilterJSON marshals non-empty string values as a JSON array,
// returning an invalid sql.NullString when empty.
func encodeStringFilterJSON(values []string) (sql.NullString, error) {
	if len(values) == 0 {
		return sql.NullString{}, nil
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return sql.NullString{}, huma.Error500InternalServerError("encode filter values", err)
	}
	return sql.NullString{String: string(raw), Valid: true}, nil
}

// encodeExactStringFilterList checks the 50-value cap, drops empty strings,
// deduplicates while preserving order, and returns a JSON array parameter.
func encodeExactStringFilterList(name string, raw []string) (sql.NullString, error) {
	if err := checkMultiFilterCap(name, len(raw)); err != nil {
		return sql.NullString{}, err
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		if v == "" {
			continue
		}
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return encodeStringFilterJSON(out)
}

// encodeInt64FilterList checks the 50-value cap, keeps positive ids,
// deduplicates, and returns a JSON array parameter.
func encodeInt64FilterList(name string, raw []int64) (sql.NullString, error) {
	if err := checkMultiFilterCap(name, len(raw)); err != nil {
		return sql.NullString{}, err
	}
	out := make([]int64, 0, len(raw))
	for _, v := range raw {
		if v <= 0 {
			continue
		}
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		return sql.NullString{}, nil
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return sql.NullString{}, huma.Error500InternalServerError("encode filter values", err)
	}
	return sql.NullString{String: string(encoded), Valid: true}, nil
}

// encodeFloat64FilterList marshals non-empty float values as a JSON array.
func encodeFloat64FilterList(values []float64) (sql.NullString, error) {
	if len(values) == 0 {
		return sql.NullString{}, nil
	}
	encoded, err := json.Marshal(values)
	if err != nil {
		return sql.NullString{}, huma.Error500InternalServerError("encode filter values", err)
	}
	return sql.NullString{String: string(encoded), Valid: true}, nil
}
