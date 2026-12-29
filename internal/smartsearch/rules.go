package smartsearch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/tags"
)

// Tag rules (docs/smart-search.md "Tag rules"): an enabled tag_rules row
// assigns its tag (asset_tags source auto, confidence = score, model = the
// CLIP model) to every indexed node whose best frame scores at or above
// its threshold against the rule's prompt. Two paths keep the auto rows
// current, both scoring through the Index so they agree at the boundary:
//
//   - per node, right after a scan commits its frames (process);
//   - a sweep over every indexed node (and every node holding an auto
//     row) after a rule changes, at start, after a model change and after
//     a failed per-node write, in short batched transactions.
//
// Prompts are encoded with no transaction open and cached by (model,
// prompt).

// SweepBatchSize is how many nodes one sweep transaction reconciles.
const SweepBatchSize = 200

// rule is an enabled tag rule with its prompt's text vector. vec is nil
// when the prompt could not be encoded: such a rule scores nothing, and the
// auto rows carrying its tag are kept as they are rather than removed.
type rule struct {
	id        int64
	tag       string
	threshold float64
	vec       []float32
}

// RequestRuleSweep asks for a sweep soon (a rule was created, updated or
// deleted). Never blocks; safe on a nil Worker.
func (w *Worker) RequestRuleSweep() {
	if w == nil {
		return
	}
	w.ruleGen.Add(1)
	w.Kick()
}

// loadRules reads the enabled rules and encodes their prompts (cached).
// ErrUnavailable and a cancelled ctx abort; a prompt the service refuses
// otherwise leaves that rule with a nil vec (logged), so one bad prompt
// neither stalls the embedding of new footage nor costs the rule its
// existing tags. partial reports whether any rule was left unencoded.
func (w *Worker) loadRules(ctx context.Context, enc Encoder, model string) (rules []rule, partial bool, err error) {
	rows, err := w.db.Reader.ListEnabledTagRules(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("list tag rules: %w", err)
	}
	out := make([]rule, 0, len(rows))
	keep := make(map[cacheKey]bool, len(rows))
	for _, r := range rows {
		key := cacheKey{model: model, text: strings.TrimSpace(r.Prompt)}
		keep[key] = true
		w.ruleMu.Lock()
		vec, ok := w.ruleVecs[key]
		w.ruleMu.Unlock()
		if !ok {
			vec, err = enc.EncodeText(ctx, key.text)
			if err != nil {
				if errors.Is(err, ErrUnavailable) || ctx.Err() != nil {
					return nil, false, err
				}
				w.log.Warn("smartsearch: tag rule prompt not encoded; its tags are kept as they are", "rule", r.ID, "err", err)
				vec, partial = nil, true
			} else {
				w.ruleMu.Lock()
				w.ruleVecs[key] = vec
				w.ruleMu.Unlock()
			}
		}
		out = append(out, rule{id: r.ID, tag: r.Tag, threshold: r.Threshold, vec: vec})
	}
	// Forget prompts no enabled rule uses any more.
	w.ruleMu.Lock()
	for key := range w.ruleVecs {
		if !keep[key] {
			delete(w.ruleVecs, key)
		}
	}
	w.ruleMu.Unlock()
	return out, partial, nil
}

// score returns, per node, the tags the rules assign it: the best score of
// any rule with that tag, when at or above that rule's threshold. ids nil
// scores every indexed node. It also returns the tags of the rules it could
// not score (no vector, or one the index refuses for its dimension): the
// caller keeps those tags' existing auto rows instead of removing them.
func (w *Worker) score(model string, rules []rule, ids []int64) (map[int64]map[string]tags.AutoTag, map[string]bool, error) {
	want := map[int64]map[string]tags.AutoTag{}
	unscored := map[string]bool{}
	for _, r := range rules {
		if r.vec == nil {
			unscored[r.tag] = true
			continue
		}
		matches, err := w.idx.Search(Query{Model: model, Vec: r.vec, IDs: ids, MinScore: r.threshold})
		if errors.Is(err, ErrDimension) {
			w.log.Warn("smartsearch: tag rule vector does not fit the index; its tags are kept as they are", "rule", r.id, "err", err)
			unscored[r.tag] = true
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		for _, m := range matches {
			if want[m.NodeID] == nil {
				want[m.NodeID] = map[string]tags.AutoTag{}
			}
			if cur, ok := want[m.NodeID][r.tag]; !ok || m.Score > cur.Confidence {
				want[m.NodeID][r.tag] = tags.AutoTag{Confidence: m.Score, Model: model}
			}
		}
	}
	return want, unscored, nil
}

// retainAuto adds to want, for the nodes in ids, every existing auto row
// whose tag keep(node) holds: rows that cannot be re-scored right now stay
// as they are (the higher confidence wins where a scored rule also assigns
// the tag). It reads inside the caller's transaction, so the rows it keeps
// are the ones SetAutoTx then reconciles.
func retainAuto(ctx context.Context, q *sqlcgen.Queries, ids []int64, want map[int64]map[string]tags.AutoTag, keep func(nodeID int64, tag string) bool) error {
	if len(ids) == 0 {
		return nil
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	rows, err := q.ListAutoTagsIn(ctx, string(raw))
	if err != nil {
		return fmt.Errorf("list auto tags: %w", err)
	}
	for _, row := range rows {
		if !keep(row.NodeID, row.Tag) {
			continue
		}
		if want[row.NodeID] == nil {
			want[row.NodeID] = map[string]tags.AutoTag{}
		}
		if cur, ok := want[row.NodeID][row.Tag]; !ok || row.Confidence.Float64 > cur.Confidence {
			want[row.NodeID][row.Tag] = tags.AutoTag{Confidence: row.Confidence.Float64, Model: row.Model.String}
		}
	}
	return nil
}

// applyNode reconciles one freshly indexed node's auto rows with rules in
// its own short transaction. A failure asks for a sweep, which repairs it.
func (w *Worker) applyNode(ctx context.Context, model string, rules []rule, nodeID int64) {
	if w.idx == nil {
		return
	}
	want, unscored, err := w.score(model, rules, []int64{nodeID})
	var raws []int64
	if err == nil {
		raws, err = w.db.Reader.ListClipRawsOfStill(ctx, nodeID)
	}
	if err == nil {
		var changed bool
		ids := []int64{nodeID}
		for _, raw := range raws {
			if w.idx.Has(raw) {
				continue
			}
			if t := want[nodeID]; t != nil {
				want[raw] = maps.Clone(t)
			}
			ids = append(ids, raw)
		}
		err = w.db.InTx(ctx, func(q *sqlcgen.Queries) (err error) {
			if len(unscored) > 0 {
				if err := retainAuto(ctx, q, ids, want, func(_ int64, tag string) bool { return unscored[tag] }); err != nil {
					return err
				}
			}
			changed, err = tags.SetAutoTx(ctx, q, ids, want)
			return err
		})
		if err == nil {
			if changed {
				w.notify()
			}
			return
		}
	}
	if ctx.Err() == nil {
		w.log.Warn("smartsearch: auto tags for node", "node", nodeID, "err", err)
	}
	w.ruleGen.Add(1)
}

// maybeSweep runs a sweep when one was requested (or the model changed)
// since the last successful one, or when a rule the last one had to leave
// unscored (its prompt could not be encoded) encodes now, even while other
// prompts still fail.
func (w *Worker) maybeSweep(ctx context.Context, enc Encoder, model string) error {
	gen := w.ruleGen.Load()
	current := gen == w.sweptGen && model == w.sweptModel
	if w.idx == nil || (current && len(w.sweptFailing) == 0) {
		return nil
	}
	rules, _, err := w.loadRules(ctx, enc, model)
	if err != nil {
		return err
	}
	failing := map[int64]bool{}
	for _, r := range rules {
		if r.vec == nil {
			failing[r.id] = true
		}
	}
	if current && !recovered(w.sweptFailing, failing) {
		// No prompt that failed last time encodes now and nothing else
		// changed: a sweep would keep exactly what is there.
		return nil
	}
	if err := w.sweep(ctx, model, rules); err != nil {
		return err
	}
	w.sweptGen, w.sweptModel, w.sweptFailing = gen, model, failing
	return nil
}

// recovered reports whether a rule in before is missing from now: its
// prompt encodes again.
func recovered(before, now map[int64]bool) bool {
	for id := range before {
		if !now[id] {
			return true
		}
	}
	return false
}

// maybePrune runs prune when a rule changed since the last prune. It
// needs neither the service nor the index, so a deleted or disabled rule's
// tags go even while smart search is off or the service is down.
func (w *Worker) maybePrune(ctx context.Context) error {
	gen := w.ruleGen.Load()
	if w.db == nil || gen == w.prunedGen {
		return nil
	}
	if err := w.prune(ctx); err != nil {
		return err
	}
	w.prunedGen = gen
	return nil
}

// prune deletes every auto row whose tag no enabled rule assigns, without
// scoring anything (a raised threshold waits for the next sweep).
func (w *Worker) prune(ctx context.Context) error {
	rows, err := w.db.Reader.ListEnabledTagRules(ctx)
	if err != nil {
		return fmt.Errorf("list tag rules: %w", err)
	}
	ruleTags := make(map[string]bool, len(rows))
	for _, r := range rows {
		ruleTags[r.Tag] = true
	}
	holders, err := w.db.Reader.ListAutoTagNodeIDs(ctx)
	if err != nil {
		return fmt.Errorf("list auto-tagged nodes: %w", err)
	}
	changed := false
	for start := 0; start < len(holders); start += SweepBatchSize {
		batch := holders[start:min(start+SweepBatchSize, len(holders))]
		ids, err := json.Marshal(batch)
		if err != nil {
			return err
		}
		have, err := w.db.Reader.ListAutoTagsIn(ctx, string(ids))
		if err != nil {
			return fmt.Errorf("list auto tags: %w", err)
		}
		want := map[int64]map[string]tags.AutoTag{}
		orphan := false
		for _, row := range have {
			if !ruleTags[row.Tag] {
				orphan = true
				continue
			}
			if want[row.NodeID] == nil {
				want[row.NodeID] = map[string]tags.AutoTag{}
			}
			want[row.NodeID][row.Tag] = tags.AutoTag{Confidence: row.Confidence.Float64, Model: row.Model.String}
		}
		if !orphan {
			continue
		}
		err = w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			c, err := tags.SetAutoTx(ctx, q, batch, want)
			changed = changed || c
			return err
		})
		if err != nil {
			return fmt.Errorf("prune auto tags: %w", err)
		}
	}
	if changed {
		w.notify()
	}
	return nil
}

// sweep reconciles the auto rows of every indexed node, and of every node
// holding one, with rules. A node without vectors for model (not embedded
// yet, or not embeddable) cannot be scored: it keeps the auto rows whose
// tag an enabled rule still assigns, and loses the rest. A rule that could
// not be scored keeps its tag's existing auto rows on every node.
func (w *Worker) sweep(ctx context.Context, model string, rules []rule) error {
	want, unscored, err := w.score(model, rules, nil)
	if err != nil {
		return err
	}
	indexed := w.idx.NodeIDs()
	raws, err := w.pairRuleTags(ctx, want, indexed)
	if err != nil {
		return err
	}
	// A paired RAW is scored through its still, so it counts as indexed.
	indexed = mergeSorted(indexed, raws)
	inIndex := make(map[int64]bool, len(indexed))
	for _, id := range indexed {
		inIndex[id] = true
	}
	holders, err := w.db.Reader.ListAutoTagNodeIDs(ctx)
	if err != nil {
		return fmt.Errorf("list auto-tagged nodes: %w", err)
	}
	var stale []int64
	for _, id := range holders {
		if !inIndex[id] {
			stale = append(stale, id)
		}
	}
	ruleTags := make(map[string]bool, len(rules))
	for _, r := range rules {
		ruleTags[r.tag] = true
	}
	keep := func(nodeID int64, tag string) bool {
		if inIndex[nodeID] {
			return unscored[tag]
		}
		return ruleTags[tag]
	}
	scope := mergeSorted(indexed, stale)
	changed := false
	for start := 0; start < len(scope); start += SweepBatchSize {
		if err := ctx.Err(); err != nil {
			return err
		}
		batch := scope[start:min(start+SweepBatchSize, len(scope))]
		err := w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			if len(stale) > 0 || len(unscored) > 0 {
				if err := retainAuto(ctx, q, batch, want, keep); err != nil {
					return err
				}
			}
			c, err := tags.SetAutoTx(ctx, q, batch, want)
			changed = changed || c
			return err
		})
		if err != nil {
			return fmt.Errorf("sweep tag rules: %w", err)
		}
	}
	if changed {
		w.notify()
	}
	return nil
}

// mergeSorted merges two ascending id lists without duplicates.
func mergeSorted(a, b []int64) []int64 {
	out := make([]int64, 0, len(a)+len(b))
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case j >= len(b) || (i < len(a) && a[i] < b[j]):
			out = append(out, a[i])
			i++
		case i >= len(a) || b[j] < a[i]:
			out = append(out, b[j])
			j++
		default:
			out = append(out, a[i])
			i, j = i+1, j+1
		}
	}
	return out
}
