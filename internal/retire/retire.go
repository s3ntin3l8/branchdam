// Package retire keeps the review list of files that could leave Immich or
// the archive (docs/curation.md 6). Actions are a person's, through POST
// /api/v1/retire/actions. The one exception is retire.onReject=trash, which
// trashes a newly listed reject that passes every guard (trash.go).
package retire

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// The triggers a candidate is listed for. TriggerDeviceDelete rows are
// written by device deletes (docs/curation.md 6.3), not by Sync.
const (
	TriggerRejected     = "REJECTED"
	TriggerUsedInFinal  = "USED_IN_FINAL"
	TriggerDeviceDelete = "DEVICE_DELETE"
)

// The states of a candidate.
const (
	StateOpen        = "OPEN"
	StateKept        = "KEPT"
	StateUnpublished = "UNPUBLISHED"
	StateTrashed     = "TRASHED"
	StateWithdrawn   = "WITHDRAWN"
)

// Evidence is what a candidate was listed on.
type Evidence struct {
	// FinalNodeIDs are the films a used clip is in.
	FinalNodeIDs []int64 `json:"finalNodeIds,omitempty"`
	// Lapsed marks a kept or unpublished reject whose flag has been cleared
	// since, so the next reject is listed again.
	Lapsed bool `json:"lapsed,omitempty"`
	// Hide keeps a used clip out of Immich while the candidate is open. It is
	// set when the candidate is listed, so a later setting change leaves it.
	Hide bool `json:"hide,omitempty"`
	// AgentIDs are the devices that deleted the file. The candidate is
	// withdrawn once every one of them has restored it.
	AgentIDs []string `json:"agentIds,omitempty"`
}

// ParseEvidence reads a stored evidence_json. A value that cannot be read is
// no evidence.
func ParseEvidence(s string) Evidence {
	var e Evidence
	if err := json.Unmarshal([]byte(s), &e); err != nil {
		return Evidence{}
	}
	return e
}

func (e Evidence) String() string {
	b, _ := json.Marshal(e) // int64s, strings and bools cannot fail
	return string(b)
}

// Facts is one snapshot of the signals the list and its guards look at.
type Facts struct {
	nodes map[int64]sqlcgen.ListRetireNodesRow
	uses  map[int64][]sqlcgen.ListUsedInPairsRow
}

// LoadFacts reads the signals of nodeIDs and of every used clip through q,
// which is db.Reader or a writer transaction's queries. It reads every film in
// the library: LoadFactsFor is for a caller that asks about a few files.
func LoadFacts(ctx context.Context, q *sqlcgen.Queries, nodeIDs []int64) (*Facts, error) {
	pairs, err := q.ListUsedInPairs(ctx)
	if err != nil {
		return nil, fmt.Errorf("list used clips: %w", err)
	}
	ids := slices.Clone(nodeIDs)
	for _, p := range pairs {
		ids = append(ids, p.ClipID)
	}
	return newFacts(ctx, q, ids, pairs)
}

// LoadFactsFor is LoadFacts for nodeIDs alone.
func LoadFactsFor(ctx context.Context, q *sqlcgen.Queries, nodeIDs []int64) (*Facts, error) {
	rows, err := q.ListUsedInPairsOf(ctx, jsonIDs(nodeIDs))
	if err != nil {
		return nil, fmt.Errorf("list films of files: %w", err)
	}
	pairs := make([]sqlcgen.ListUsedInPairsRow, 0, len(rows))
	for _, r := range rows {
		pairs = append(pairs, sqlcgen.ListUsedInPairsRow(r))
	}
	ids := slices.Clone(nodeIDs)
	for _, p := range pairs {
		ids = append(ids, p.ClipID)
	}
	return newFacts(ctx, q, ids, pairs)
}

func newFacts(ctx context.Context, q *sqlcgen.Queries, ids []int64, pairs []sqlcgen.ListUsedInPairsRow) (*Facts, error) {
	f := &Facts{
		nodes: map[int64]sqlcgen.ListRetireNodesRow{},
		uses:  map[int64][]sqlcgen.ListUsedInPairsRow{},
	}
	for _, p := range pairs {
		f.uses[p.ClipID] = append(f.uses[p.ClipID], p)
	}
	slices.Sort(ids)
	rows, err := q.ListRetireNodes(ctx, jsonIDs(slices.Compact(ids)))
	if err != nil {
		return nil, fmt.Errorf("list retire nodes: %w", err)
	}
	for _, r := range rows {
		f.nodes[r.ID] = r
	}
	return f, nil
}

// listable returns the node when it can be on the list at all: the live,
// latest version of a file that is neither a companion nor a published copy.
func (f *Facts) listable(id int64) (sqlcgen.ListRetireNodesRow, bool) {
	n, ok := f.nodes[id]
	if !ok || n.IsLive == 0 || n.SuccessorID != 0 || n.IsCopy != 0 || isCompanion(n) {
		return n, false
	}
	return n, true
}

func isCompanion(n sqlcgen.ListRetireNodesRow) bool {
	switch strings.ToLower(strings.TrimPrefix(n.FileExt, ".")) {
	case "srt", "lrf", "xmp", "aac":
		return true
	}
	return n.IsFrame != 0
}

// UsedInFinal reports whether the file is in a film that was not trashed.
// It is deliberately wider than what lists a used clip: such a file is never
// trashed from the review list, whatever else is true of it.
func (f *Facts) UsedInFinal(id int64) bool {
	return slices.ContainsFunc(f.uses[id], func(p sqlcgen.ListUsedInPairsRow) bool { return p.Trashed == 0 })
}

// usedInFinalOr is UsedInFinal, counting the films in gone as still there.
func (f *Facts) usedInFinalOr(id int64, gone []int64) bool {
	return slices.ContainsFunc(f.uses[id], func(p sqlcgen.ListUsedInPairsRow) bool {
		return p.Trashed == 0 || slices.Contains(gone, p.FinalID)
	})
}

// AnyUsedInFinal reports whether one of the files just trashed is in a film.
// A film the same trash took still counts.
func (f *Facts) AnyUsedInFinal(trashed []int64) bool {
	return slices.ContainsFunc(trashed, func(id int64) bool { return f.usedInFinalOr(id, trashed) })
}

// qualifyingFinals are the films that list the clip as used, or none when a
// condition of docs/curation.md 6.2 fails.
// A clip hidden for review is not published because of the listing itself, so
// hidden drops that condition.
func (f *Facts) qualifyingFinals(id int64, hidden bool) []int64 {
	n, ok := f.listable(id)
	if !ok || (n.Published == 0 && !hidden) || mediatype.IsRaw(n.FileExt) || mediatype.IsCameraRawVideo(n.FileExt) ||
		n.Picked != 0 || n.Rated != 0 || n.Pinned != 0 || n.Choice == "PUBLISH" {
		return nil
	}
	var finals []int64
	for _, p := range f.uses[id] {
		if p.Qualifies != 0 {
			finals = append(finals, p.FinalID)
		}
	}
	return finals
}

// Reason reports whether the file still belongs on the list for trigger, and
// on what evidence. prior is the open candidate's evidence, or empty for a file
// not listed yet. It is false for a trigger this package does not decide.
func (f *Facts) Reason(trigger string, id int64, prior Evidence) (Evidence, bool) {
	switch trigger {
	case TriggerRejected:
		n, ok := f.listable(id)
		return Evidence{}, ok && n.Rejected != 0
	case TriggerUsedInFinal:
		finals := f.qualifyingFinals(id, prior.Hide)
		return Evidence{FinalNodeIDs: finals, Hide: prior.Hide}, len(finals) > 0
	case TriggerDeviceDelete:
		// The delete itself is the reason, and a MISSING file keeps it: the
		// file must stay hidden if it comes back.
		n, ok := f.nodes[id]
		return Evidence{}, ok && n.IsTrashed == 0 && n.IsArchived == 0 && n.SuccessorID == 0 && n.IsCopy == 0 && !isCompanion(n)
	}
	return Evidence{}, false
}

type key struct {
	node    int64
	trigger string
}

type plan struct {
	withdraw []sqlcgen.RetireCandidate
	evidence []sqlcgen.SetRetireEvidenceParams
	insert   []sqlcgen.InsertRetireCandidateParams
	// trash holds the newly listed rejects to trash, and listed every file
	// that was on the list before, which is never trashed automatically.
	trash  []int64
	listed map[int64]bool
}

func (p plan) empty() bool { return len(p.withdraw)+len(p.evidence)+len(p.insert) == 0 }

// Config is what one pass does about new candidates (docs/curation.md 8.2).
type Config struct {
	OnReject, OnUsedInFinal string
	// RemoveFromDevices queues device removals for what an automatic trash
	// takes, as trash.removeFromDevicesDefault does for any server trash.
	RemoveFromDevices bool
	Guard             *storage.Guard
	Log               *slog.Logger
}

// Result is what a pass did.
type Result struct {
	Changed bool
	// Trashed holds the rejected files the pass trashed, for the audit log.
	Trashed []int64
}

// Sync brings the open candidates in step with the data: it lists what is
// newly rejected or used and withdraws what no longer is, or what cfg now
// ignores. It writes only when something differs. With OnReject trash it then
// trashes the newly listed rejects that pass every guard. The caller runs it
// only while publishing is on.
func Sync(ctx context.Context, database *db.DB, cfg Config) (Result, error) {
	var p plan
	if err := database.ReadTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		p, err = makePlan(ctx, q, cfg)
		return err
	}); err != nil || p.empty() {
		return Result{}, err
	}
	err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		// Again on the writer: the data may have moved since.
		var err error
		if p, err = makePlan(ctx, q, cfg); err != nil {
			return err
		}
		for _, c := range p.withdraw {
			if _, err := q.ResolveRetireCandidate(ctx, sqlcgen.ResolveRetireCandidateParams{ID: c.ID, State: StateWithdrawn}); err != nil {
				return fmt.Errorf("withdraw candidate %d: %w", c.ID, err)
			}
			// A clip hidden for review shows again.
			if err := q.MarkPublishDirty(ctx, c.NodeID); err != nil {
				return err
			}
		}
		for _, e := range p.evidence {
			if err := q.SetRetireEvidence(ctx, e); err != nil {
				return fmt.Errorf("update candidate %d: %w", e.ID, err)
			}
		}
		for _, i := range p.insert {
			if err := q.InsertRetireCandidate(ctx, i); err != nil {
				return fmt.Errorf("list node %d: %w", i.NodeID, err)
			}
			if ParseEvidence(i.EvidenceJson).Hide {
				if err := q.MarkPublishDirty(ctx, i.NodeID); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil || p.empty() {
		return Result{}, err
	}
	res := Result{Changed: true}
	res.Trashed = trashNew(ctx, database, cfg, p)
	return res, nil
}

func makePlan(ctx context.Context, q *sqlcgen.Queries, cfg Config) (plan, error) {
	p := plan{listed: map[int64]bool{}}
	rejected, err := q.ListRejectedNodeIDs(ctx)
	if err != nil {
		return p, fmt.Errorf("list rejected: %w", err)
	}
	open, err := q.ListOpenRetireCandidates(ctx)
	if err != nil {
		return p, fmt.Errorf("list open candidates: %w", err)
	}
	decided, err := q.ListDecidedRetireCandidates(ctx)
	if err != nil {
		return p, fmt.Errorf("list decided candidates: %w", err)
	}
	// A decision, a listing and a film already seen count for later versions too.
	var older []int64
	for _, c := range decided {
		older = append(older, c.NodeID)
		older = append(older, ParseEvidence(c.EvidenceJson).FinalNodeIDs...)
	}
	for _, c := range open {
		older = append(older, c.NodeID)
	}
	slices.Sort(older)
	chain, err := q.ListNodeSuccessors(ctx, jsonIDs(slices.Compact(older)))
	if err != nil {
		return p, fmt.Errorf("list successors: %w", err)
	}
	versions := map[int64][]int64{}
	ids := slices.Clone(rejected)
	for _, r := range chain {
		versions[r.OriginID] = append(versions[r.OriginID], r.NodeID)
		ids = append(ids, r.NodeID)
	}
	for _, c := range open {
		ids = append(ids, c.NodeID)
	}
	facts, err := LoadFacts(ctx, q, ids)
	if err != nil {
		return p, err
	}

	stillRejected := func(node int64) bool {
		return slices.ContainsFunc(versions[node], func(id int64) bool {
			n := facts.nodes[id]
			return n.SuccessorID == 0 && n.Rejected != 0
		})
	}

	listed := map[key]bool{}
	add := func(id int64, trigger string, evidence Evidence) {
		p.insert = append(p.insert, sqlcgen.InsertRetireCandidateParams{NodeID: id, TriggerName: trigger, EvidenceJson: evidence.String()})
	}
	for _, c := range open {
		for _, id := range versions[c.NodeID] {
			p.listed[id] = true
		}
		// A device delete stays until the device restores the file or a
		// person decides, so a trash and restore keeps it hidden.
		if c.Trigger == TriggerDeviceDelete {
			continue
		}
		prior := ParseEvidence(c.EvidenceJson)
		evidence, ok := facts.Reason(c.Trigger, c.NodeID, prior)
		if !ok || (c.Trigger == TriggerRejected && cfg.OnReject == config.RetireIgnore) ||
			(c.Trigger == TriggerUsedInFinal && cfg.OnUsedInFinal == config.RetireIgnore) {
			p.withdraw = append(p.withdraw, c)
			// A flag cleared with the withdrawal makes the next reject new.
			if c.Trigger == TriggerRejected && !stillRejected(c.NodeID) {
				prior.Lapsed = true
				p.evidence = append(p.evidence, sqlcgen.SetRetireEvidenceParams{ID: c.ID, EvidenceJson: prior.String()})
			}
			// A hidden clip that was re-saved stays hidden.
			if prior.Hide && cfg.OnUsedInFinal != config.RetireIgnore {
				for _, v := range versions[c.NodeID] {
					if next, ok := facts.Reason(c.Trigger, v, prior); ok && v != c.NodeID && !listed[key{v, c.Trigger}] {
						listed[key{v, c.Trigger}] = true
						add(v, c.Trigger, next)
					}
				}
			}
			continue
		}
		listed[key{c.NodeID, c.Trigger}] = true
		if evidence.String() != c.EvidenceJson {
			p.evidence = append(p.evidence, sqlcgen.SetRetireEvidenceParams{ID: c.ID, EvidenceJson: evidence.String()})
		}
	}

	keptReject := map[int64]bool{}
	seenFinals := map[int64]map[int64]bool{}
	for _, c := range decided {
		evidence := ParseEvidence(c.EvidenceJson)
		switch c.Trigger {
		case TriggerRejected:
			if evidence.Lapsed {
				continue
			}
			if !stillRejected(c.NodeID) {
				evidence.Lapsed = true
				p.evidence = append(p.evidence, sqlcgen.SetRetireEvidenceParams{ID: c.ID, EvidenceJson: evidence.String()})
				continue
			}
			decidedByPerson := c.State == StateKept || c.State == StateUnpublished
			for _, id := range versions[c.NodeID] {
				p.listed[id] = true
				keptReject[id] = keptReject[id] || decidedByPerson
			}
		case TriggerUsedInFinal:
			for _, id := range versions[c.NodeID] {
				p.listed[id] = true
				// A withdrawn clip is listed again for the same films.
				if c.State == StateWithdrawn {
					continue
				}
				if seenFinals[id] == nil {
					seenFinals[id] = map[int64]bool{}
				}
				for _, final := range evidence.FinalNodeIDs {
					for _, v := range versions[final] {
						seenFinals[id][v] = true
					}
				}
			}
		case TriggerDeviceDelete:
			// Listed before, so a later reject stays for review.
			for _, id := range versions[c.NodeID] {
				p.listed[id] = true
			}
		}
	}

	for _, id := range rejected {
		if cfg.OnReject == config.RetireIgnore {
			break
		}
		if evidence, ok := facts.Reason(TriggerRejected, id, Evidence{}); ok && !listed[key{id, TriggerRejected}] && !keptReject[id] {
			add(id, TriggerRejected, evidence)
			if cfg.OnReject == config.RetireTrash && !p.listed[id] {
				p.trash = append(p.trash, id)
			}
		}
	}
	clips := make([]int64, 0, len(facts.uses))
	for id := range facts.uses {
		clips = append(clips, id)
	}
	slices.Sort(clips) // candidate ids must not depend on map order
	for _, id := range clips {
		if cfg.OnUsedInFinal == config.RetireIgnore {
			break
		}
		evidence, ok := facts.Reason(TriggerUsedInFinal, id, Evidence{})
		if !ok || listed[key{id, TriggerUsedInFinal}] {
			continue
		}
		seen := seenFinals[id]
		if slices.ContainsFunc(evidence.FinalNodeIDs, func(final int64) bool { return !seen[final] }) {
			evidence.Hide = cfg.OnUsedInFinal == config.RetireHideAndReview
			add(id, TriggerUsedInFinal, evidence)
		}
	}
	return p, nil
}

func jsonIDs(ids []int64) string {
	if len(ids) == 0 {
		return "[]"
	}
	b, _ := json.Marshal(ids) // a slice of int64 cannot fail
	return string(b)
}
