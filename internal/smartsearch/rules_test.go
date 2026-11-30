package smartsearch

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// textEncoder answers EncodeText from a fixed prompt table and every image
// with [1,0,0,0].
type textEncoder struct{ vecs map[string][]float32 }

func (textEncoder) Ping(context.Context) error { return nil }
func (textEncoder) EncodeImage(context.Context, []byte) ([]float32, error) {
	return []float32{1, 0, 0, 0}, nil
}

func (t textEncoder) EncodeText(_ context.Context, text string) ([]float32, error) {
	if v, ok := t.vecs[text]; ok {
		return v, nil
	}
	return nil, fmt.Errorf("unknown prompt %q", text)
}

const testModel = "ViT-B-32__openai"

var beachEncoder = textEncoder{vecs: map[string][]float32{"a photo of a beach": {1, 0, 0, 0}}}

func (e *env) ruleWorker(enc Encoder) *Worker {
	return NewWorker(e.db, nil, nil, nil, e.idx, e.config, 1, nil, WithEncoder(func(Config) Encoder { return enc }))
}

func (e *env) addRule(tag, prompt string, threshold float64) int64 {
	e.t.Helper()
	var id int64
	e.tx(func(q *sqlcgen.Queries) error {
		uid, err := q.EnsureSystemUser(context.Background())
		if err != nil {
			return err
		}
		r, err := q.InsertTagRule(context.Background(), sqlcgen.InsertTagRuleParams{
			Tag: tag, Prompt: prompt, Threshold: threshold, Enabled: 1, CreatedByUserID: uid,
		})
		id = r.ID
		return err
	})
	return id
}

func (e *env) updateRule(id int64, tag, prompt string, threshold float64, enabled int64) {
	e.t.Helper()
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := q.UpdateTagRule(context.Background(), sqlcgen.UpdateTagRuleParams{
			ID: id, Tag: tag, Prompt: prompt, Threshold: threshold, Enabled: enabled,
		})
		return err
	})
}

// tagRows maps tag -> row for one node.
func (e *env) tagRows(nodeID int64) map[string]sqlcgen.AssetTag {
	e.t.Helper()
	rows, err := e.db.Reader.ListAssetTags(context.Background(), nodeID)
	if err != nil {
		e.t.Fatal(err)
	}
	out := map[string]sqlcgen.AssetTag{}
	for _, r := range rows {
		out[r.Tag] = r
	}
	return out
}

// indexed registers a node (no file) and gives it one frame vector.
func (e *env) indexed(name string, vec []float32) int64 {
	e.t.Helper()
	id := e.node(filepath.Join(e.root, "archive", name), e.locID)
	if e.idx.Model() != testModel {
		e.idx.Reset(testModel)
	}
	if err := e.idx.Set(testModel, id, []Frame{{Ms: 0, Vec: vec}}); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *env) score(id int64, vec []float32) float64 {
	e.t.Helper()
	m, err := e.idx.Search(Query{Model: testModel, Vec: vec, IDs: []int64{id}, MinScore: -1})
	if err != nil || len(m) != 1 {
		e.t.Fatalf("score %d: %v %v", id, m, err)
	}
	return m[0].Score
}

func (e *env) sweepNow(w *Worker, enc Encoder) {
	e.t.Helper()
	w.RequestRuleSweep()
	if err := w.maybeSweep(context.Background(), enc, testModel); err != nil {
		e.t.Fatal(err)
	}
}

func TestTagRuleThresholdBoundaryAndRemoval(t *testing.T) {
	e := newEnv(t)
	strong := e.indexed("strong.mp4", []float32{1, 0, 0, 0})
	weak := e.indexed("weak.mp4", []float32{0.6, 0.8, 0, 0})
	weakScore := e.score(weak, []float32{1, 0, 0, 0})
	w := e.ruleWorker(beachEncoder)

	// Exactly at the threshold: assigned, with the score and the model.
	rule := e.addRule("beach", "a photo of a beach", weakScore)
	e.sweepNow(w, beachEncoder)
	for _, id := range []int64{strong, weak} {
		row, ok := e.tagRows(id)["beach"]
		if !ok || row.Source != "auto" || !row.Model.Valid || row.Model.String != testModel {
			t.Fatalf("node %d: %+v", id, row)
		}
	}
	if got := e.tagRows(weak)["beach"].Confidence.Float64; got != weakScore {
		t.Fatalf("confidence %v, want %v", got, weakScore)
	}

	// Raised just past the weak node's score: it loses the tag.
	e.updateRule(rule, "beach", "a photo of a beach", math.Nextafter(weakScore, 2), 1)
	e.sweepNow(w, beachEncoder)
	if _, ok := e.tagRows(weak)["beach"]; ok {
		t.Fatal("weak node kept the tag above its score")
	}
	if _, ok := e.tagRows(strong)["beach"]; !ok {
		t.Fatal("strong node lost the tag")
	}

	// Disabled: every auto row goes.
	e.updateRule(rule, "beach", "a photo of a beach", weakScore, 0)
	e.sweepNow(w, beachEncoder)
	if len(e.tagRows(strong)) != 0 || len(e.tagRows(weak)) != 0 {
		t.Fatal("disabled rule left tags")
	}

	// Re-enabled, then deleted: back, then gone again.
	e.updateRule(rule, "beach", "a photo of a beach", weakScore, 1)
	e.sweepNow(w, beachEncoder)
	if len(e.tagRows(weak)) != 1 {
		t.Fatal("re-enabled rule did not tag")
	}
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := q.DeleteTagRule(context.Background(), rule)
		return err
	})
	e.sweepNow(w, beachEncoder)
	if len(e.tagRows(strong)) != 0 || len(e.tagRows(weak)) != 0 {
		t.Fatal("deleted rule left tags")
	}
}

func TestTagRuleRemovalReachesUnindexedNodes(t *testing.T) {
	e := newEnv(t)
	id := e.indexed("a.mp4", []float32{1, 0, 0, 0})
	w := e.ruleWorker(beachEncoder)
	rule := e.addRule("beach", "a photo of a beach", 0.5)
	e.sweepNow(w, beachEncoder)
	// The node leaves the index (another model, say): its rows stay while
	// the rule does, and go with it.
	if err := e.idx.Set(testModel, id, nil); err != nil {
		t.Fatal(err)
	}
	e.idx.Set(testModel, e.node(filepath.Join(e.root, "archive", "other.mp4"), e.locID), []Frame{{Vec: []float32{0, 0, 1, 0}}}) //nolint:errcheck
	e.sweepNow(w, beachEncoder)
	if _, ok := e.tagRows(id)["beach"]; !ok {
		t.Fatal("unindexed node lost a tag its rule still assigns")
	}
	e.updateRule(rule, "beach", "a photo of a beach", 0.5, 0)
	e.sweepNow(w, beachEncoder)
	if _, ok := e.tagRows(id)["beach"]; ok {
		t.Fatal("unindexed node kept a disabled rule's tag")
	}
}

func TestTagRulePrecedenceAndHidden(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	user := e.indexed("user.mp4", []float32{1, 0, 0, 0})
	assistant := e.indexed("assistant.mp4", []float32{1, 0, 0, 0})
	embedded := e.indexed("embedded.mp4", []float32{1, 0, 0, 0})
	hidden := e.indexed("hidden.mp4", []float32{1, 0, 0, 0})
	e.tx(func(q *sqlcgen.Queries) error {
		uid, err := q.EnsureSystemUser(ctx)
		if err != nil {
			return err
		}
		for id, src := range map[int64]string{user: "user", assistant: "assistant"} {
			if _, err := q.InsertAssetTag(ctx, sqlcgen.InsertAssetTagParams{NodeID: id, Tag: "beach", Source: src, CreatedByUserID: uid}); err != nil {
				return err
			}
		}
		if _, err := q.UpsertEmbeddedTag(ctx, sqlcgen.UpsertEmbeddedTagParams{NodeID: embedded, Tag: "beach", CreatedByUserID: uid}); err != nil {
			return err
		}
		return q.HideAssetTag(ctx, sqlcgen.HideAssetTagParams{NodeID: hidden, Tag: "beach"})
	})
	w := e.ruleWorker(beachEncoder)
	rule := e.addRule("beach", "a photo of a beach", 0.2)
	e.sweepNow(w, beachEncoder)
	for id, want := range map[int64]string{user: "user", assistant: "assistant", embedded: "embedded"} {
		row := e.tagRows(id)["beach"]
		if row.Source != want || row.Confidence.Valid || row.Model.Valid {
			t.Fatalf("%s row downgraded: %+v", want, row)
		}
	}
	if len(e.tagRows(hidden)) != 0 {
		t.Fatal("hidden tag re-added")
	}
	// Deleting the rule never touches a higher source.
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := q.DeleteTagRule(ctx, rule)
		return err
	})
	e.sweepNow(w, beachEncoder)
	for id, want := range map[int64]string{user: "user", assistant: "assistant", embedded: "embedded"} {
		if row := e.tagRows(id)["beach"]; row.Source != want {
			t.Fatalf("%s row removed with the rule: %+v", want, row)
		}
	}
}

func TestTagRuleLineageCopiesToProxy(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	master := e.indexed("a.mp4", []float32{1, 0, 0, 0})
	proxy := e.node(filepath.Join(e.root, "archive", "a_proxy.mp4"), e.locID)
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: master, TargetNodeID: proxy, RelationshipType: "PROXY_OF",
			Confidence: 0.95, Tier: 2, Resolver: "filename_stem", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	})
	w := e.ruleWorker(beachEncoder)
	rule := e.addRule("beach", "a photo of a beach", 0.2)
	e.sweepNow(w, beachEncoder)
	row, ok := e.tagRows(proxy)["beach"]
	if !ok || row.Source != "lineage" || row.SourceNodeID.Int64 != master {
		t.Fatalf("proxy row %+v", row)
	}
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := q.DeleteTagRule(ctx, rule)
		return err
	})
	e.sweepNow(w, beachEncoder)
	if len(e.tagRows(proxy)) != 0 {
		t.Fatal("proxy kept the lineage copy of a removed auto tag")
	}
}

func TestTagRuleAppliedWhenNodeIsIndexed(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	export := filepath.Join(e.root, "exports", "still.png")
	writePNG(t, export)
	id := e.node(export, e.expID)
	// Images encode to [1,0,0,0]; the prompt to [0.6,0.8,0,0].
	enc := textEncoder{vecs: map[string][]float32{"sea": {0.6, 0.8, 0, 0}}}
	e.addRule("sea", "sea", 0.5)
	e.addRule("sky", "sea", 0.99) // same prompt, threshold out of reach
	w := NewWorker(e.db, nil, nil, nil, e.idx, e.config, 1, nil, WithEncoder(func(Config) Encoder { return enc }))
	w.frames = e.worker().frames
	notified := 0
	w.notify = func() { notified++ }
	if _, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
	rows := e.tagRows(id)
	if row, ok := rows["sea"]; !ok || row.Source != "auto" || row.Confidence.Float64 < 0.5 {
		t.Fatalf("rows %+v", rows)
	}
	if _, ok := rows["sky"]; ok {
		t.Fatal("rule below threshold tagged")
	}
	if notified == 0 {
		t.Fatal("no notify after auto tags changed")
	}
}

func TestTagRuleRemovalWhileSmartSearchIsOff(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id := e.indexed("a.mp4", []float32{1, 0, 0, 0})
	w := e.ruleWorker(beachEncoder)
	rule := e.addRule("beach", "a photo of a beach", 0.5)
	keep := e.addRule("sea", "a photo of a beach", 0.5)
	e.sweepNow(w, beachEncoder)
	if len(e.tagRows(id)) != 2 {
		t.Fatalf("rows %v", e.tagRows(id))
	}
	// Smart search off (no service either): deleting a rule still removes
	// its tags on the next pass; the other rule's tag stays.
	e.cfgMu.Lock()
	e.cfg.Enabled = false
	e.cfgMu.Unlock()
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := q.DeleteTagRule(ctx, rule)
		return err
	})
	w.RequestRuleSweep()
	if _, err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
	rows := e.tagRows(id)
	if _, ok := rows["beach"]; ok {
		t.Fatal("deleted rule's tag kept while smart search is off")
	}
	if _, ok := rows["sea"]; !ok || keep == 0 {
		t.Fatal("remaining rule's tag removed")
	}
}

// A rule whose prompt cannot be encoded keeps its tags (the sweep must not
// read it as deleted), and the next sweep after the prompt encodes again
// re-scores it without a rule change.
func TestTagRuleUnencodablePromptKeepsTags(t *testing.T) {
	e := newEnv(t)
	strong := e.indexed("strong.mp4", []float32{1, 0, 0, 0})
	other := e.indexed("other.mp4", []float32{0, 1, 0, 0})
	e.addRule("beach", "a photo of a beach", 0.5)
	e.sweepNow(e.ruleWorker(beachEncoder), beachEncoder)
	if _, ok := e.tagRows(strong)["beach"]; !ok {
		t.Fatal("rule did not tag")
	}

	// A fresh worker (empty prompt cache) whose service refuses the prompt.
	broken := textEncoder{vecs: map[string][]float32{}}
	w := e.ruleWorker(broken)
	e.sweepNow(w, broken)
	if _, ok := e.tagRows(strong)["beach"]; !ok {
		t.Fatal("rule's tag was deleted while its prompt could not be encoded")
	}
	if len(w.sweptFailing) != 1 {
		t.Fatal("partial sweep not recorded")
	}
	// Per-node assignment keeps it too.
	rules, partial, err := w.loadRules(context.Background(), broken, testModel)
	if err != nil || !partial {
		t.Fatalf("loadRules: partial=%v err=%v", partial, err)
	}
	w.applyNode(context.Background(), testModel, rules, strong)
	if _, ok := e.tagRows(strong)["beach"]; !ok {
		t.Fatal("per-node pass deleted an unscored rule's tag")
	}

	// The prompt encodes again, and the node now scores below the
	// threshold: the retry sweep runs with no rule change and removes it.
	if err := e.idx.Set(testModel, strong, []Frame{{Vec: []float32{0, 0, 1, 0}}}); err != nil {
		t.Fatal(err)
	}
	if err := w.maybeSweep(context.Background(), beachEncoder, testModel); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.tagRows(strong)["beach"]; ok {
		t.Fatal("retry sweep did not re-score the rule")
	}
	if len(e.tagRows(other)) != 0 || len(w.sweptFailing) != 0 {
		t.Fatal("unexpected state after the retry sweep")
	}
}

// One prompt that keeps failing does not hold back the retry sweep of
// another that encodes again.
func TestTagRuleRetrySweepWhileAnotherPromptFails(t *testing.T) {
	e := newEnv(t)
	strong := e.indexed("strong.mp4", []float32{1, 0, 0, 0})
	e.addRule("beach", "a photo of a beach", 0.5)
	dog := e.addRule("dog", "a dog", 0.5)

	broken := textEncoder{vecs: map[string][]float32{}}
	w := e.ruleWorker(broken)
	e.sweepNow(w, broken)
	if len(w.sweptFailing) != 2 {
		t.Fatalf("failing after first sweep: %v", w.sweptFailing)
	}

	// "a photo of a beach" encodes now, "a dog" still does not.
	if err := w.maybeSweep(context.Background(), beachEncoder, testModel); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.tagRows(strong)["beach"]; !ok {
		t.Fatal("recovered rule not swept while another prompt still fails")
	}
	if len(w.sweptFailing) != 1 || !w.sweptFailing[dog] {
		t.Fatalf("failing after retry sweep: %v", w.sweptFailing)
	}
}
