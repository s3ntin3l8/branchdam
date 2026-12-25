// Package catalog applies a snapshot of a desktop photo catalog's curation
// work (Luminar Neo first): star ratings, pick and reject flags, colour
// labels and edit state, for the nodes branchDAM knows.
//
// catalog_annotations (one row per (app, catalog key, node)) is the source of
// truth. ApplyTx writes it and derives two projections from it in the same
// writer transaction: the rating and label asset_fields rows (source
// catalog) and the pick and reject asset_tags rows (source catalog). When
// several catalogs annotate one node, the most recently changed annotation
// with a non-empty value wins per field. Edit state stays only in catalog_annotations.
//
// Everything here runs inside the caller's writer transaction and does no
// I/O.
package catalog

import (
	"context"
	"database/sql"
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
	"github.com/s3ntin3l8/branchdam/internal/fields"
	"github.com/s3ntin3l8/branchdam/internal/tags"
)

// Apps is the allow-list of catalog.app values. Adding a catalog is one more
// entry.
var Apps = []string{"luminar-neo", "xmp-sidecar"}

// Limits of one snapshot and its items.
const (
	MaxItems     = 50_000
	MaxKeyRunes  = 128
	MaxEditTools = 50
	MaxToolRunes = 64
)

// Pick values.
const (
	Pick   = "pick"
	Reject = "reject"
)

// ErrInvalid wraps every validation failure.
var ErrInvalid = errors.New("invalid catalog value")

// ValidApp reports whether app is on the allow-list.
func ValidApp(app string) bool { return slices.Contains(Apps, app) }

// ValidKey reports whether key is 1 to MaxKeyRunes printable characters.
func ValidKey(key string) bool { return printable(key, MaxKeyRunes) }

func printable(s string, maxRunes int) bool {
	n := utf8.RuneCountInString(s)
	if n < 1 || n > maxRunes || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// Annotation is one validated item. Zero values mean none.
type Annotation struct {
	NodeUUID   string
	Rating     int // 0 none, else 1 to 5
	Pick       string
	ColorLabel string // a canonical fields.Labels entry
	EditedAt   *int64
	EditTools  []string
}

// Validate normalises the loosely typed wire values of one item: rating
// 0 to 5 (0 or nil is none), pick "pick", "reject" or empty, colour label
// one of fields.Labels (any case, empty is none), editedAt unix seconds (not
// negative), at most MaxEditTools tools of 1 to MaxToolRunes printable
// characters. The node UUID is the caller's to check.
func Validate(rating *int, pick, colorLabel *string, editedAt *int64, tools []string) (Annotation, error) {
	var a Annotation
	if rating != nil {
		if *rating < 0 || *rating > 5 {
			return a, fmt.Errorf("%w: rating must be an integer from 0 to 5", ErrInvalid)
		}
		a.Rating = *rating
	}
	if pick != nil && *pick != "" {
		if *pick != Pick && *pick != Reject {
			return a, fmt.Errorf("%w: pick must be %q, %q or null", ErrInvalid, Pick, Reject)
		}
		a.Pick = *pick
	}
	if colorLabel != nil && strings.TrimSpace(*colorLabel) != "" {
		label, err := fields.Normalize(fields.Label, *colorLabel)
		if err != nil {
			return a, fmt.Errorf("%w: colorLabel must be one of %s", ErrInvalid, strings.Join(fields.Labels, ", "))
		}
		a.ColorLabel = label
	}
	if editedAt != nil {
		if *editedAt < 0 {
			return a, fmt.Errorf("%w: edit.editedAt must be unix seconds", ErrInvalid)
		}
		v := *editedAt
		a.EditedAt = &v
	}
	if len(tools) > MaxEditTools {
		return a, fmt.Errorf("%w: edit.tools has more than %d entries", ErrInvalid, MaxEditTools)
	}
	for _, t := range tools {
		if !printable(t, MaxToolRunes) {
			return a, fmt.Errorf("%w: an edit tool must be 1 to %d printable characters", ErrInvalid, MaxToolRunes)
		}
	}
	a.EditTools = slices.Clone(tools)
	return a, nil
}

// Result counts what ApplyTx did.
type Result struct {
	Applied int
	// Changed is true when any annotation row was inserted, updated or
	// removed (an unchanged re-send leaves it false).
	Changed bool
	// TagsChanged is true when the tag refresh inserted, deleted or replaced
	// a tag row, so only then does the auto-tag rule sweep have work to do.
	TagsChanged        bool
	SkippedUnknownNode int
	Removed            int
}

// ApplyTx writes one catalog's snapshot in the caller's writer transaction.
// items are validated and carry canonical (lowercase) UUIDs. Items whose node
// is unknown or not live are counted and skipped. With complete, rows of this
// (app, key) for nodes not in named are removed; named is every UUID the
// request mentions, including items that were skipped as invalid, so a bad
// item never removes the node's existing annotation. Only this catalog's rows
// and only catalog-source projections are ever deleted. The projections of
// every touched node are then re-derived from catalog_annotations.
func ApplyTx(ctx context.Context, q *sqlcgen.Queries, app, key string, complete bool, items []Annotation, named []string) (Result, error) {
	var res Result
	uuids, err := json.Marshal(uuidsOf(items))
	if err != nil {
		return res, err
	}
	live, err := q.ListLiveNodesByUUID(ctx, string(uuids))
	if err != nil {
		return res, err
	}
	nodeByUUID := make(map[string]int64, len(live))
	for _, n := range live {
		nodeByUUID[n.NodeUuid] = n.ID
	}
	touched := make(map[int64]bool, len(items))
	for _, it := range items {
		id, ok := nodeByUUID[it.NodeUUID]
		if !ok {
			res.SkippedUnknownNode++
			continue
		}
		params := sqlcgen.UpsertCatalogAnnotationParams{App: app, CatalogKey: key, NodeID: id}
		if it.Rating > 0 {
			params.Rating = sql.NullInt64{Int64: int64(it.Rating), Valid: true}
		}
		if it.Pick != "" {
			params.Pick = sql.NullString{String: it.Pick, Valid: true}
		}
		if it.ColorLabel != "" {
			params.ColorLabel = sql.NullString{String: it.ColorLabel, Valid: true}
		}
		if it.EditedAt != nil {
			params.EditedAt = sql.NullInt64{Int64: *it.EditedAt, Valid: true}
		}
		if len(it.EditTools) > 0 {
			b, err := json.Marshal(it.EditTools)
			if err != nil {
				return res, err
			}
			params.EditToolsJson = sql.NullString{String: string(b), Valid: true}
		}
		n, err := q.UpsertCatalogAnnotation(ctx, params)
		if err != nil {
			return res, err
		}
		res.Applied++
		if n > 0 {
			res.Changed = true
			touched[id] = true
		}
	}
	if complete {
		removed, err := removeUnnamedTx(ctx, q, app, key, named)
		if err != nil {
			return res, err
		}
		res.Removed = len(removed)
		if len(removed) > 0 {
			res.Changed = true
		}
		for _, id := range removed {
			touched[id] = true
		}
	}
	ids := make([]int64, 0, len(touched))
	for id := range touched {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	// Touched are only rows that changed, the edit state included, which
	// projects to no field or tag.
	if err := dirty.MarkTx(ctx, q, ids...); err != nil {
		return res, err
	}
	res.TagsChanged, err = projectTx(ctx, q, ids)
	return res, err
}

func uuidsOf(items []Annotation) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.NodeUUID
	}
	return out
}

// removeUnnamedTx deletes the (app, key) rows of nodes not in named and
// returns those nodes.
func removeUnnamedTx(ctx context.Context, q *sqlcgen.Queries, app, key string, named []string) ([]int64, error) {
	existing, err := q.ListCatalogAnnotationNodes(ctx, sqlcgen.ListCatalogAnnotationNodesParams{App: app, CatalogKey: key})
	if err != nil || len(existing) == 0 {
		return nil, err
	}
	b, err := json.Marshal(named)
	if err != nil {
		return nil, err
	}
	rows, err := q.ListNodeIDsByUUID(ctx, string(b))
	if err != nil {
		return nil, err
	}
	keep := make(map[int64]bool, len(rows))
	for _, r := range rows {
		keep[r.ID] = true
	}
	var gone []int64
	for _, id := range existing {
		if !keep[id] {
			gone = append(gone, id)
		}
	}
	if len(gone) == 0 {
		return nil, nil
	}
	ids, err := json.Marshal(gone)
	if err != nil {
		return nil, err
	}
	if _, err := q.DeleteCatalogAnnotationsForNodes(ctx, sqlcgen.DeleteCatalogAnnotationsForNodesParams{App: app, CatalogKey: key, NodeIds: string(ids)}); err != nil {
		return nil, err
	}
	return gone, nil
}

// projectTx re-derives the catalog asset_fields and asset_tags rows of
// nodeIDs from every catalog's annotation of them. Per field the most
// recently changed catalog with a non-empty value wins: a catalog that clears
// a field (rating 0, no pick) stops contributing it, so an older catalog's
// value for the node can show through.
func projectTx(ctx context.Context, q *sqlcgen.Queries, nodeIDs []int64) (bool, error) {
	if len(nodeIDs) == 0 {
		return false, nil
	}
	b, err := json.Marshal(nodeIDs)
	if err != nil {
		return false, err
	}
	rows, err := q.ListCatalogAnnotationsForNodes(ctx, string(b))
	if err != nil {
		return false, err
	}
	wantFields := make(map[int64]map[string]string)
	set := func(id int64, field, value string) {
		if wantFields[id] == nil {
			wantFields[id] = map[string]string{}
		}
		// Rows come most recently changed first: the first value wins.
		if _, ok := wantFields[id][field]; !ok {
			wantFields[id][field] = value
		}
	}
	for _, r := range rows {
		if r.Rating.Valid {
			set(r.NodeID, fields.Rating, strconv.FormatInt(r.Rating.Int64, 10))
		}
		if r.Pick.Valid {
			set(r.NodeID, fields.Pick, r.Pick.String)
		}
		if r.ColorLabel.Valid {
			set(r.NodeID, fields.Label, r.ColorLabel.String)
		}
	}
	if _, err := fields.SetCatalogTx(ctx, q, nodeIDs, wantFields); err != nil {
		return false, err
	}
	// The pick and reject tags are derived from catalog_annotations by the
	// shared tag refresh, which every tag write also runs.
	return tags.RefreshTx(ctx, q, nodeIDs)
}
