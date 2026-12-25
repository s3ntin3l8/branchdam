// Package tags owns the projected asset_tags sources: catalog (the pick and
// reject flags of a desktop photo catalog, refreshCatalogTx), embedded (keywords
// the file carries) and lineage (tags copied down the graph). Every function
// here runs inside the caller's writer transaction and does no I/O.
//
// It also writes the auto rows (SetAutoTx) the smart-search tag rules
// compute.
//
// One row per (node_id, tag) and precedence user > assistant > catalog >
// embedded > auto > lineage: a projection never overwrites a higher source, and a tag in
// asset_tags_hidden (a person removed it) is never projected back.
package tags

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/s3ntin3l8/branchdam/internal/publish/dirty"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

// The tags a catalog's pick and reject flags project to.
const (
	TagPick   = "pick"
	TagReject = "reject"
)

// MaxRunes is the longest tag asset_tags accepts.
const MaxRunes = 64

// Normalize applies the tag rules every writer shares: trimmed, lowercase,
// 1 to MaxRunes characters, no '/' (a tag is a path segment of the delete
// route) and no control characters.
func Normalize(raw string) (string, error) {
	tag := strings.ToLower(strings.TrimSpace(raw))
	if tag == "" || utf8.RuneCountInString(tag) > MaxRunes {
		return "", errors.New("tag must be 1 to 64 characters")
	}
	if strings.Contains(tag, "/") {
		return "", errors.New("tag must not contain /")
	}
	for _, r := range tag {
		if unicode.IsControl(r) {
			return "", errors.New("tag must not contain control characters")
		}
	}
	return tag, nil
}

// KeywordTags turns one stored keyword value (node_metadata key, value) into
// tags. A hierarchical keyword ("Places|Portugal|Lisbon") contributes its
// leaf. A keyword the tag rules reject (too long, a '/') is dropped. The
// legacy "[a b c]" form yields nothing: its keyword boundaries are lost.
func KeywordTags(key, value string) []string {
	var out []string
	for _, word := range probe.ParseKeywords(value) {
		if key == "XMP:HierarchicalSubject" {
			if i := strings.LastIndex(word, "|"); i >= 0 {
				word = word[i+1:]
			}
		}
		if tag, err := Normalize(word); err == nil {
			out = append(out, tag)
		}
	}
	return out
}

// RefreshTx re-derives the catalog rows of nodeIDs from catalog_annotations,
// then the embedded rows, then the lineage rows of nodeIDs and every node
// below them, so a write on a node reaches its descendants in the same
// transaction. A descendant's rows also depend on its other parents, so the
// lineage walk starts from every ancestor of that scope
// (refreshLineageBelowTx), never from the whole graph.
//
// The catalog step is what brings a pick or reject back when a higher row
// that held its tag (an assistant's) is deleted: the annotation still stands.
func RefreshTx(ctx context.Context, q *sqlcgen.Queries, nodeIDs []int64) (bool, error) {
	catalog, err := refreshCatalogTx(ctx, q, nodeIDs)
	if err != nil {
		return false, err
	}
	embedded, err := RefreshEmbeddedTx(ctx, q, nodeIDs)
	if err != nil {
		return false, err
	}
	lineage, err := refreshLineageBelowTx(ctx, q, nodeIDs)
	return catalog || embedded || lineage, err
}

// RefreshEmbeddedTx makes the embedded rows of nodeIDs match the keywords
// their node_metadata carries.
func RefreshEmbeddedTx(ctx context.Context, q *sqlcgen.Queries, nodeIDs []int64) (bool, error) {
	if len(nodeIDs) == 0 {
		return false, nil
	}
	ids, err := json.Marshal(nodeIDs)
	if err != nil {
		return false, err
	}
	meta, err := q.ListKeywordMetadata(ctx, string(ids))
	if err != nil {
		return false, err
	}
	want := make(map[int64][]string)
	for _, row := range meta {
		want[row.NodeID] = append(want[row.NodeID], KeywordTags(row.Key, row.Value)...)
	}
	have, err := q.ListNodeTagSources(ctx, string(ids))
	if err != nil {
		return false, err
	}
	held := make(map[lineageKey]bool, len(have))
	changed := false
	for _, row := range have {
		key := lineageKey{row.NodeID, row.Tag}
		switch row.Source {
		case "user", "assistant", "catalog":
			held[key] = true
		case "embedded":
			if slices.Contains(want[row.NodeID], row.Tag) {
				held[key] = true
				continue
			}
			if err := q.DeleteEmbeddedTag(ctx, sqlcgen.DeleteEmbeddedTagParams{NodeID: row.NodeID, Tag: row.Tag}); err != nil {
				return false, err
			}
			if err := dirty.MarkTx(ctx, q, row.NodeID); err != nil {
				return false, err
			}
			changed = true
		}
	}
	var system int64
	for _, id := range nodeIDs {
		tags := want[id]
		slices.Sort(tags)
		for _, tag := range slices.Compact(tags) {
			// A higher (or the same) source already holds it: no write, so
			// an unchanged node costs reads only.
			if held[lineageKey{id, tag}] {
				continue
			}
			if system == 0 {
				if system, err = systemUserID(ctx, q); err != nil {
					return false, err
				}
			}
			n, err := q.UpsertEmbeddedTag(ctx, sqlcgen.UpsertEmbeddedTagParams{NodeID: id, Tag: tag, CreatedByUserID: system})
			if err != nil {
				return false, err
			}
			// 0 when the tag is hidden on the node.
			if n > 0 {
				if err := dirty.MarkTx(ctx, q, id); err != nil {
					return false, err
				}
				changed = true
			}
		}
	}
	return changed, nil
}

// refreshCatalogTx makes the catalog rows of nodeIDs match the pick and
// reject flags catalog_annotations holds (the most recently changed catalog's
// flag per node): a catalog row no longer wanted is deleted, a wanted tag is
// written unless a person removed it (asset_tags_hidden) or a user or
// assistant row holds it. Only catalog rows are deleted. Reports whether
// anything changed.
func refreshCatalogTx(ctx context.Context, q *sqlcgen.Queries, nodeIDs []int64) (bool, error) {
	if len(nodeIDs) == 0 {
		return false, nil
	}
	ids, err := json.Marshal(nodeIDs)
	if err != nil {
		return false, err
	}
	picks, err := q.ListCatalogPicks(ctx, string(ids))
	if err != nil {
		return false, err
	}
	want := make(map[int64]string, len(picks))
	for _, row := range picks {
		if _, ok := want[row.NodeID]; ok {
			continue // most recently changed first
		}
		tag := TagPick
		if row.Pick.String == "reject" {
			tag = TagReject
		}
		want[row.NodeID] = tag
	}
	have, err := q.ListCatalogTags(ctx, string(ids))
	if err != nil {
		return false, err
	}
	held := make(map[lineageKey]bool, len(have))
	changed := false
	for _, row := range have {
		if want[row.NodeID] == row.Tag {
			held[lineageKey{row.NodeID, row.Tag}] = true
			continue
		}
		if err := q.DeleteCatalogTag(ctx, sqlcgen.DeleteCatalogTagParams(row)); err != nil {
			return false, err
		}
		if err := dirty.MarkTx(ctx, q, row.NodeID); err != nil {
			return false, err
		}
		changed = true
	}
	var system int64
	for _, id := range nodeIDs {
		tag, ok := want[id]
		if !ok || held[lineageKey{id, tag}] {
			continue
		}
		if system == 0 {
			if system, err = systemUserID(ctx, q); err != nil {
				return false, err
			}
		}
		n, err := q.UpsertCatalogTag(ctx, sqlcgen.UpsertCatalogTagParams{NodeID: id, Tag: tag, CreatedByUserID: system})
		if err != nil {
			return false, err
		}
		// 0 when the tag is hidden on the node or a higher source holds it.
		if n > 0 {
			if err := dirty.MarkTx(ctx, q, id); err != nil {
				return false, err
			}
			changed = true
		}
	}
	return changed, nil
}

// lineageKey is one (node_id, tag) row identity.
type lineageKey struct {
	node int64
	tag  string
}

// lineageRow is one derived (want) or stored (have) lineage row.
type lineageRow struct {
	node, origin int64
	tag          string
	hasOrigin    bool
}

// RefreshLineageTx makes every lineage row match ListDerivedTagLineage: the
// global pass the coalesced scan/edge loop runs (internal/sync), which also
// catches edge and lifecycle changes no tag write saw.
func RefreshLineageTx(ctx context.Context, q *sqlcgen.Queries) (bool, error) {
	derived, err := q.ListDerivedTagLineage(ctx)
	if err != nil {
		return false, err
	}
	stored, err := q.ListLineageTags(ctx)
	if err != nil {
		return false, err
	}
	want := make([]lineageRow, len(derived))
	for i, row := range derived {
		want[i] = lineageRow{node: row.NodeID, tag: row.Tag, origin: row.OriginID, hasOrigin: true}
	}
	have := make([]lineageRow, len(stored))
	for i, row := range stored {
		have[i] = lineageRow{node: row.NodeID, tag: row.Tag, origin: row.SourceNodeID.Int64, hasOrigin: row.SourceNodeID.Valid}
	}
	return applyLineage(ctx, q, want, have)
}

// refreshLineageBelowTx makes the lineage rows of nodeIDs and every node
// below them match the walk (ListTagLineageScope, ListDerivedTagLineageIn):
// what a tag write on nodeIDs can change. Rows elsewhere are left alone.
func refreshLineageBelowTx(ctx context.Context, q *sqlcgen.Queries, nodeIDs []int64) (bool, error) {
	if len(nodeIDs) == 0 {
		return false, nil
	}
	ids, err := json.Marshal(nodeIDs)
	if err != nil {
		return false, err
	}
	scope, err := q.ListTagLineageScope(ctx, string(ids))
	if err != nil {
		return false, err
	}
	if ids, err = json.Marshal(scope); err != nil {
		return false, err
	}
	derived, err := q.ListDerivedTagLineageIn(ctx, string(ids))
	if err != nil {
		return false, err
	}
	stored, err := q.ListLineageTagsIn(ctx, string(ids))
	if err != nil {
		return false, err
	}
	want := make([]lineageRow, len(derived))
	for i, row := range derived {
		want[i] = lineageRow{node: row.NodeID, tag: row.Tag, origin: row.OriginID, hasOrigin: true}
	}
	have := make([]lineageRow, len(stored))
	for i, row := range stored {
		have[i] = lineageRow{node: row.NodeID, tag: row.Tag, origin: row.SourceNodeID.Int64, hasOrigin: row.SourceNodeID.Valid}
	}
	return applyLineage(ctx, q, want, have)
}

// applyLineage diffs the derived rows (sorted, never on a node already
// holding the tag from another source) against the stored ones: a stored
// row the walk no longer explains (or explains from another origin) goes, a
// missing one is added.
func applyLineage(ctx context.Context, q *sqlcgen.Queries, derived, stored []lineageRow) (bool, error) {
	want := make(map[lineageKey]int64, len(derived))
	for _, row := range derived {
		want[lineageKey{row.node, row.tag}] = row.origin
	}
	changed := false
	for _, row := range stored {
		key := lineageKey{row.node, row.tag}
		if origin, ok := want[key]; ok && row.hasOrigin && row.origin == origin {
			delete(want, key)
			continue
		}
		if err := q.DeleteLineageTag(ctx, sqlcgen.DeleteLineageTagParams{NodeID: row.node, Tag: row.tag}); err != nil {
			return false, err
		}
		if err := dirty.MarkTx(ctx, q, row.node); err != nil {
			return false, err
		}
		changed = true
	}
	if len(want) == 0 {
		return changed, nil
	}
	system, err := systemUserID(ctx, q)
	if err != nil {
		return false, err
	}
	// derived is sorted; insert in that order so ids are deterministic.
	for _, row := range derived {
		origin, ok := want[lineageKey{row.node, row.tag}]
		if !ok {
			continue
		}
		n, err := q.InsertLineageTag(ctx, sqlcgen.InsertLineageTagParams{
			NodeID: row.node, Tag: row.tag, CreatedByUserID: system,
			SourceNodeID: sql.NullInt64{Int64: origin, Valid: true},
		})
		if err != nil {
			return false, err
		}
		if n > 0 {
			if err := dirty.MarkTx(ctx, q, row.node); err != nil {
				return false, err
			}
			changed = true
		}
	}
	return changed, nil
}

// systemUserID returns the system user projected rows are attributed to,
// provisioning it on the writer if boot has not (tests, a fresh database).
func systemUserID(ctx context.Context, q *sqlcgen.Queries) (int64, error) {
	id, err := q.GetSystemUserID(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return q.EnsureSystemUser(ctx)
	}
	return id, err
}
