// Package fields owns asset_fields: the editable descriptive fields
// (rating, pick, label, title, caption, creator, copyright), one row per
// (node, field, source).
//
// Precedence is user > catalog > assistant > embedded: the effective value is
// the highest source present (v_asset_fields_effective in the schema,
// Effective here). A scan only ever rewrites embedded rows, which are
// projected from the file's own node_metadata (RefreshEmbeddedTx), so a value
// a person set stays effective while the file's value updates underneath it.
// catalog rows are the rating, pick and label a desktop photo catalog holds
// (internal/catalog), projected by SetCatalogTx.
//
// Every function here runs inside the caller's writer transaction and does
// no I/O.
package fields

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/s3ntin3l8/branchdam/internal/publish/dirty"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// The field names asset_fields accepts.
const (
	Rating    = "rating"
	Pick      = "pick"
	Label     = "label"
	Title     = "title"
	Caption   = "caption"
	Creator   = "creator"
	Copyright = "copyright"
)

// Names lists every field, in display order.
var Names = []string{Rating, Pick, Label, Title, Caption, Creator, Copyright}

// Sources, highest precedence first.
const (
	SourceUser      = "user"
	SourceCatalog   = "catalog"
	SourceAssistant = "assistant"
	SourceEmbedded  = "embedded"
)

// Pick values. A stored PickNone is a person's "neither", which outranks a
// catalog's or a file's flag; a file or catalog never stores it.
const (
	PickPick   = "pick"
	PickReject = "reject"
	PickNone   = "none"
)

// MaxRunes is the longest value asset_fields accepts.
const MaxRunes = 2000

// Labels is the fixed colour-label set a user may set (Lightroom and
// Bridge's names).
var Labels = []string{"Red", "Yellow", "Green", "Blue", "Purple"}

// embeddedKeys maps a field to the node_metadata keys (source exiftool, the
// family-0 group names exiftool -G reports) it is projected from; the first
// key present wins. Migration 00067's backfill uses the same order.
// XMP:Credit (photoshop:Credit, a credit line) is the last resort for the
// creator. pick is not a plain first-present projection: see embeddedPick.
var embeddedKeys = map[string][]string{
	Rating:    {"XMP:Rating"},
	Pick:      {"XMP:Flag", "XMP:Rating"},
	Label:     {"XMP:Label"},
	Title:     {"XMP:Title"},
	Caption:   {"XMP:Description", "EXIF:ImageDescription"},
	Creator:   {"XMP:Creator", "EXIF:Artist", "XMP:Credit"},
	Copyright: {"XMP:Rights", "EXIF:Copyright"},
}

// MetadataKeys is every node_metadata key a field is projected from.
var MetadataKeys = func() map[string]bool {
	out := map[string]bool{}
	for _, keys := range embeddedKeys {
		for _, k := range keys {
			out[k] = true
		}
	}
	return out
}()

// IsField reports whether name is a field asset_fields accepts.
func IsField(name string) bool { return slices.Contains(Names, name) }

// ErrInvalid wraps every validation failure from Normalize.
var ErrInvalid = errors.New("invalid field value")

// Normalize validates a value a user sets on field and returns the stored
// form. An empty (after trimming) value returns "" and nil: it clears the
// user override. rating is an integer 0 to 5, label one of Labels (any
// case, stored in its canonical spelling), pick one of pick, reject or none
// (any case, stored lower case), the others plain text of at most
// MaxRunes characters without control characters other than newlines and
// tabs.
func Normalize(field, raw string) (string, error) {
	if !IsField(field) {
		return "", fmt.Errorf("%w: unknown field %q", ErrInvalid, field)
	}
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", nil
	}
	switch field {
	case Rating:
		n, err := strconv.Atoi(value)
		if err != nil || n < 0 || n > 5 {
			return "", fmt.Errorf("%w: rating must be an integer from 0 to 5", ErrInvalid)
		}
		return strconv.Itoa(n), nil
	case Pick:
		switch v := strings.ToLower(value); v {
		case PickPick, PickReject, PickNone:
			return v, nil
		}
		return "", fmt.Errorf("%w: pick must be pick, reject or none", ErrInvalid)
	case Label:
		for _, l := range Labels {
			if strings.EqualFold(l, value) {
				return l, nil
			}
		}
		return "", fmt.Errorf("%w: label must be one of %s", ErrInvalid, strings.Join(Labels, ", "))
	}
	if !utf8.ValidString(value) || utf8.RuneCountInString(value) > MaxRunes {
		return "", fmt.Errorf("%w: %s must be at most %d characters", ErrInvalid, field, MaxRunes)
	}
	for _, r := range value {
		if unicode.IsControl(r) && r != '\n' && r != '\t' && r != '\r' {
			return "", fmt.Errorf("%w: %s must not contain control characters", ErrInvalid, field)
		}
	}
	return value, nil
}

// Rank orders sources: lower wins.
func Rank(source string) int {
	switch source {
	case SourceUser:
		return 0
	case SourceCatalog:
		return 1
	case SourceAssistant:
		return 2
	default:
		return 3
	}
}

// Effective returns the row of rows (one node and field) that wins, and
// false when rows is empty.
func Effective(rows []sqlcgen.AssetField) (sqlcgen.AssetField, bool) {
	if len(rows) == 0 {
		return sqlcgen.AssetField{}, false
	}
	best := rows[0]
	for _, r := range rows[1:] {
		if Rank(r.Source) < Rank(best.Source) {
			best = r
		}
	}
	return best, true
}

// embeddedValue sanitises a file's value for storage: trimmed, empty
// dropped, truncated to MaxRunes. A file's value is never rejected: a
// rating of -1 (Lightroom's "rejected") or a label outside Labels is kept
// as the file says.
func embeddedValue(raw string) (string, bool) {
	v := strings.TrimSpace(strings.ToValidUTF8(raw, ""))
	if v == "" {
		return "", false
	}
	if utf8.RuneCountInString(v) > MaxRunes {
		v = strings.TrimSpace(string([]rune(v)[:MaxRunes]))
	}
	return v, v != ""
}

// embeddedPick derives the file's pick flag: LightCraft's lc:flag (XMP:Flag)
// when it says pick or reject, else reject for an XMP:Rating of -1. Any other
// flag value, "none" included, counts as no flag.
func embeddedPick(kv map[string]string) (string, bool) {
	switch v := strings.ToLower(strings.TrimSpace(kv["XMP:Flag"])); v {
	case PickPick, PickReject:
		return v, true
	}
	if strings.TrimSpace(kv["XMP:Rating"]) == "-1" {
		return PickReject, true
	}
	return "", false
}

// RefreshEmbeddedTx makes the embedded rows of nodeIDs match their
// node_metadata: a field whose keys are all gone loses its embedded row,
// a changed value is updated in place. user and assistant rows are never
// touched. Reports whether anything was written.
func RefreshEmbeddedTx(ctx context.Context, q *sqlcgen.Queries, nodeIDs []int64) (bool, error) {
	if len(nodeIDs) == 0 {
		return false, nil
	}
	ids, err := json.Marshal(nodeIDs)
	if err != nil {
		return false, err
	}
	keyList := make([]string, 0, len(MetadataKeys))
	for k := range MetadataKeys {
		keyList = append(keyList, k)
	}
	slices.Sort(keyList)
	keys, err := json.Marshal(keyList)
	if err != nil {
		return false, err
	}
	meta, err := q.ListFieldMetadata(ctx, sqlcgen.ListFieldMetadataParams{Keys: string(keys), NodeIds: string(ids)})
	if err != nil {
		return false, err
	}
	byNode := make(map[int64]map[string]string)
	for _, row := range meta {
		if byNode[row.NodeID] == nil {
			byNode[row.NodeID] = map[string]string{}
		}
		byNode[row.NodeID][row.Key] = row.Value
	}
	type fieldKey struct {
		node  int64
		field string
	}
	want := make(map[fieldKey]string)
	for node, kv := range byNode {
		if v, ok := embeddedPick(kv); ok {
			want[fieldKey{node, Pick}] = v
		}
		for field, candidates := range embeddedKeys {
			if field == Pick {
				continue
			}
			for _, k := range candidates {
				if v, ok := embeddedValue(kv[k]); ok {
					want[fieldKey{node, field}] = v
					break
				}
			}
		}
	}
	have, err := q.ListEmbeddedAssetFields(ctx, string(ids))
	if err != nil {
		return false, err
	}
	changed := false
	for _, row := range have {
		key := fieldKey{row.NodeID, row.Field}
		v, ok := want[key]
		if ok && v == row.Value {
			delete(want, key)
			continue
		}
		if !ok {
			if err := q.DeleteEmbeddedAssetField(ctx, sqlcgen.DeleteEmbeddedAssetFieldParams{NodeID: row.NodeID, Field: row.Field}); err != nil {
				return false, err
			}
			if err := dirty.MarkTx(ctx, q, row.NodeID); err != nil {
				return false, err
			}
			changed = true
		}
	}
	// Write in (node, field) order so row ids are deterministic.
	pending := make([]fieldKey, 0, len(want))
	for k := range want {
		pending = append(pending, k)
	}
	slices.SortFunc(pending, func(a, b fieldKey) int {
		if a.node != b.node {
			return cmp.Compare(a.node, b.node)
		}
		return strings.Compare(a.field, b.field)
	})
	for _, k := range pending {
		if err := q.UpsertEmbeddedAssetField(ctx, sqlcgen.UpsertEmbeddedAssetFieldParams{NodeID: k.node, Field: k.field, Value: want[k]}); err != nil {
			return false, err
		}
		if err := dirty.MarkTx(ctx, q, k.node); err != nil {
			return false, err
		}
		changed = true
	}
	return changed, nil
}

// SetCatalogTx makes the catalog rows of nodeIDs match want (node, then
// field, to value): a field missing from want loses its catalog row, a
// changed value is updated in place (an unchanged one is a no-op in SQL). Only catalog rows are touched, never
// user, assistant or embedded ones. Reports whether anything was written.
func SetCatalogTx(ctx context.Context, q *sqlcgen.Queries, nodeIDs []int64, want map[int64]map[string]string) (bool, error) {
	if len(nodeIDs) == 0 {
		return false, nil
	}
	ids, err := json.Marshal(nodeIDs)
	if err != nil {
		return false, err
	}
	have, err := q.ListCatalogAssetFields(ctx, string(ids))
	if err != nil {
		return false, err
	}
	changed := false
	type key struct {
		node  int64
		field string
	}
	held := make(map[key]string, len(have))
	for _, row := range have {
		if _, ok := want[row.NodeID][row.Field]; ok {
			held[key{row.NodeID, row.Field}] = row.Value
			continue
		}
		if err := q.DeleteCatalogAssetField(ctx, sqlcgen.DeleteCatalogAssetFieldParams{NodeID: row.NodeID, Field: row.Field}); err != nil {
			return false, err
		}
		if err := dirty.MarkTx(ctx, q, row.NodeID); err != nil {
			return false, err
		}
		changed = true
	}
	// Write in (node, field) order so row ids are deterministic.
	for _, id := range nodeIDs {
		for _, field := range Names {
			v, ok := want[id][field]
			if !ok {
				continue
			}
			if err := q.UpsertCatalogAssetField(ctx, sqlcgen.UpsertCatalogAssetFieldParams{NodeID: id, Field: field, Value: v}); err != nil {
				return false, err
			}
			if old, ok := held[key{id, field}]; !ok || old != v {
				if err := dirty.MarkTx(ctx, q, id); err != nil {
					return false, err
				}
			}
			changed = true
		}
	}
	return changed, nil
}
