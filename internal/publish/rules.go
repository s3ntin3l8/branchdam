package publish

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// The modes of a saved_search_items row.
const (
	itemInclude = "INCLUDE"
	itemExclude = "EXCLUDE"
)

// ruleBatch bounds the ids one rule query is limited to.
const ruleBatch = 5000

// RuleDef is one publish rule: a collection's stored filters and its
// hand-picked lists.
type RuleDef struct {
	ID   int64
	Name string
	// Query is the stored filter set, a JSON object.
	Query            string
	Include, Exclude []int64
}

// RuleFilter returns the ids among nodeIDs that a rule's stored filters
// match, ignoring hand-picked lists. It is the asset list's own filtering.
type RuleFilter func(ctx context.Context, query string, nodeIDs []int64) ([]int64, error)

// RuleReader is what the rule loads read through.
type RuleReader interface {
	ListPublishRules(ctx context.Context) ([]sqlcgen.ListPublishRulesRow, error)
	ListSavedSearchItems(ctx context.Context, savedSearchID int64) ([]sqlcgen.ListSavedSearchItemsRow, error)
}

// LoadRule builds the rule of one collection from its row and items.
func LoadRule(ctx context.Context, q RuleReader, id int64, name, query string) (RuleDef, error) {
	rule := RuleDef{ID: id, Name: name, Query: query}
	items, err := q.ListSavedSearchItems(ctx, id)
	if err != nil {
		return RuleDef{}, fmt.Errorf("list rule items: %w", err)
	}
	for _, it := range items {
		switch it.Mode {
		case itemInclude:
			rule.Include = append(rule.Include, it.NodeID)
		case itemExclude:
			rule.Exclude = append(rule.Exclude, it.NodeID)
		}
	}
	return rule, nil
}

// LoadRules returns every collection that publishes, by id.
func LoadRules(ctx context.Context, q RuleReader) ([]RuleDef, error) {
	rows, err := q.ListPublishRules(ctx)
	if err != nil {
		return nil, fmt.Errorf("list publish rules: %w", err)
	}
	rules := make([]RuleDef, 0, len(rows))
	for _, r := range rows {
		rule, err := LoadRule(ctx, q, r.ID, r.Name, r.QueryJson)
		if err != nil {
			return nil, err
		}
		rules = append(rules, rule)
	}
	return rules, nil
}

// match returns the ids among nodeIDs that are in the rule: (matches the
// filters AND not excluded) OR included. A rule with no stored filters is
// its hand-picked files only, like the collection.
func (r RuleDef) match(ctx context.Context, filter RuleFilter, nodeIDs []int64) (map[int64]bool, error) {
	stored := map[string]any{}
	if err := json.Unmarshal([]byte(r.Query), &stored); err != nil {
		return nil, fmt.Errorf("decode rule query: %w", err)
	}
	matched := map[int64]bool{}
	if len(stored) > 0 {
		if filter == nil {
			return nil, errors.New("publish: no rule filter is configured")
		}
		for batch := range slices.Chunk(nodeIDs, ruleBatch) {
			ids, err := filter(ctx, r.Query, batch)
			if err != nil {
				return nil, err
			}
			for _, id := range ids {
				matched[id] = true
			}
		}
		for _, id := range r.Exclude {
			delete(matched, id)
		}
	}
	for _, id := range r.Include {
		matched[id] = true
	}
	return matched, nil
}

// Set is the groups of some files, loaded once so that several rule sets can
// be decided over the same library.
type Set struct {
	groups []Group
	// ids is every member of the groups, ordered.
	ids []int64
	// Related holds, per seed, the files its evaluation covers.
	Related map[int64][]int64
	// Failed holds the seeds whose groups could not be read.
	Failed map[int64]error
}

// LoadSet reads the groups of seeds. A group is read with its trashed and
// missing files first, so a seed that left the group still brings the files
// it left behind.
func LoadSet(ctx context.Context, database *db.DB, seeds []int64) (*Set, error) {
	s := &Set{Related: map[int64][]int64{}, Failed: map[int64]error{}}
	loaded := map[int64]bool{}
	// relatedOf maps a file to the list of the seed that first covered it.
	relatedOf := map[int64][]int64{}
	for _, seed := range seeds {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if ids, done := relatedOf[seed]; done {
			s.Related[seed] = ids
			continue
		}
		ids := []int64{seed}
		var groups []Group
		err := database.ReadTx(ctx, func(q *sqlcgen.Queries) error {
			wide, err := LoadGroup(ctx, q, seed, true)
			if err != nil {
				return err
			}
			for _, m := range wide.Members {
				ids = append(ids, m.ID)
			}
			seen := map[int64]bool{}
			for _, id := range ids {
				if loaded[id] || seen[id] {
					continue
				}
				group, err := LoadGroup(ctx, q, id, false)
				if err != nil {
					return err
				}
				for _, m := range group.Members {
					seen[m.ID] = true
				}
				groups = append(groups, group)
			}
			return nil
		})
		s.Related[seed] = ids
		if err != nil {
			s.Failed[seed] = err
			continue
		}
		s.groups = append(s.groups, groups...)
		for _, g := range groups {
			for _, m := range g.Members {
				loaded[m.ID] = true
			}
		}
		for _, id := range ids {
			relatedOf[id] = ids
		}
	}
	s.ids = make([]int64, 0, len(loaded))
	for id := range loaded {
		s.ids = append(s.ids, id)
	}
	slices.Sort(s.ids)
	return s, nil
}

// SetOf is the set of one group already loaded.
func SetOf(g Group) *Set {
	s := &Set{groups: []Group{g}}
	for _, m := range g.Members {
		s.ids = append(s.ids, m.ID)
	}
	return s
}

// SetAdopted marks the files that have, or are to have, an adopted copy: ids
// in the set get the mark, all others lose it. Used to preview a change.
func (s *Set) SetAdopted(ids map[int64]bool) {
	for _, g := range s.groups {
		for i := range g.Members {
			g.Members[i].Adopted = ids[g.Members[i].ID]
		}
	}
}

// Outcome is the decisions over a Set.
type Outcome struct {
	Decisions map[int64]Decision
	// Rules lists, per file, the rules that match its group.
	Rules map[int64][]Rule
	// Held marks the files whose decision depends on a rule that could not be
	// run: what is published of them stays as it is.
	Held map[int64]bool
	// Errors holds the failed rules by id.
	Errors map[int64]error
	// replaced marks the files left out because another one takes their place.
	replaced map[int64]replacement
}

// Decide runs the rules over the set's files and decides every group.
func (s *Set) Decide(ctx context.Context, filter RuleFilter, rules []RuleDef) Outcome {
	out := Outcome{Decisions: map[int64]Decision{}, Rules: map[int64][]Rule{}, Held: map[int64]bool{}, Errors: map[int64]error{},
		replaced: map[int64]replacement{}}
	matched := map[int64][]Match{}
	var failed []RuleDef
	for _, rule := range rules {
		ids, err := rule.match(ctx, filter, s.ids)
		if err != nil {
			out.Errors[rule.ID] = err
			failed = append(failed, rule)
			continue
		}
		for id := range ids {
			matched[id] = append(matched[id], Match{NodeID: id, RuleID: rule.ID, RuleName: rule.Name})
		}
	}
	for _, group := range s.groups {
		var matches, possible []Match
		for _, m := range group.Members {
			matches = append(matches, matched[m.ID]...)
			for _, rule := range failed {
				possible = append(possible, Match{NodeID: m.ID, RuleID: rule.ID, RuleName: rule.Name})
			}
		}
		result := Decide(group.Members, matches)
		for _, d := range result.Files {
			out.Decisions[d.NodeID] = d
			out.Rules[d.NodeID] = result.Rules
		}
		maps.Copy(out.replaced, replacements(group.Members, result.Files))
		if len(failed) == 0 {
			continue
		}
		// What a failed rule could change is left alone; a manual choice or a
		// reject still applies.
		for _, d := range Decide(group.Members, append(possible, matches...)).Files {
			if d.Published != out.Decisions[d.NodeID].Published {
				out.Held[d.NodeID] = true
			}
		}
	}
	return out
}
