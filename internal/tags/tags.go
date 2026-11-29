// Package tags owns the projected asset_tags sources: embedded (keywords
// the file carries) and lineage (tags copied down the graph). Every function
// here runs inside the caller's writer transaction and does no I/O.
//
// One row per (node_id, tag) and precedence user > assistant > embedded >
// auto > lineage: a projection never overwrites a higher source, and a tag in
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

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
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

// RefreshTx re-derives the embedded rows of nodeIDs, then every lineage row,
// so a write on a node reaches its descendants in the same transaction.
// Lineage is recomputed for the whole graph rather than only below nodeIDs:
// a descendant's rows also depend on its other parents, and one walk is
// cheaper than computing ancestor sets per write.
func RefreshTx(ctx context.Context, q *sqlcgen.Queries, nodeIDs []int64) (bool, error) {
	embedded, err := RefreshEmbeddedTx(ctx, q, nodeIDs)
	if err != nil {
		return false, err
	}
	lineage, err := RefreshLineageTx(ctx, q)
	return embedded || lineage, err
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
		case "user", "assistant":
			held[key] = true
		case "embedded":
			if slices.Contains(want[row.NodeID], row.Tag) {
				held[key] = true
				continue
			}
			if err := q.DeleteEmbeddedTag(ctx, sqlcgen.DeleteEmbeddedTagParams{NodeID: row.NodeID, Tag: row.Tag}); err != nil {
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
			changed = changed || n > 0
		}
	}
	return changed, nil
}

// lineageKey is one (node_id, tag) row identity.
type lineageKey struct {
	node int64
	tag  string
}

// RefreshLineageTx makes the lineage rows match ListDerivedTagLineage: rows
// the walk no longer explains (or explains from another origin) go, missing
// ones are added. An existing row of any other source wins over lineage.
func RefreshLineageTx(ctx context.Context, q *sqlcgen.Queries) (bool, error) {
	derived, err := q.ListDerivedTagLineage(ctx)
	if err != nil {
		return false, err
	}
	want := make(map[lineageKey]int64, len(derived))
	for _, row := range derived {
		want[lineageKey{row.NodeID, row.Tag}] = row.OriginID
	}
	have, err := q.ListLineageTags(ctx)
	if err != nil {
		return false, err
	}
	changed := false
	for _, row := range have {
		key := lineageKey{row.NodeID, row.Tag}
		if origin, ok := want[key]; ok && row.SourceNodeID.Valid && row.SourceNodeID.Int64 == origin {
			delete(want, key)
			continue
		}
		if err := q.DeleteLineageTag(ctx, sqlcgen.DeleteLineageTagParams{NodeID: row.NodeID, Tag: row.Tag}); err != nil {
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
		origin, ok := want[lineageKey{row.NodeID, row.Tag}]
		if !ok {
			continue
		}
		n, err := q.InsertLineageTag(ctx, sqlcgen.InsertLineageTagParams{
			NodeID: row.NodeID, Tag: row.Tag, CreatedByUserID: system,
			SourceNodeID: sql.NullInt64{Int64: origin, Valid: true},
		})
		if err != nil {
			return false, err
		}
		changed = changed || n > 0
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
