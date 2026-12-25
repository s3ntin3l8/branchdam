// Package publish decides which files of a group Immich should show
// (docs/curation.md 3). Decide is pure; LoadGroup reads a group.
package publish

import "slices"

// Reason names the rule that decided one file.
type Reason string

// The reasons Decide returns.
const (
	ReasonManualPublish       Reason = "manual_publish"
	ReasonManualUnpublish     Reason = "manual_unpublish"
	ReasonOriginalUnpublished Reason = "original_unpublished"
	ReasonRejected            Reason = "rejected"
	// A device delete hides the file until a person decides on it.
	ReasonDeviceDeleted     Reason = "device_deleted"
	ReasonOriginalPublished Reason = "original_published"
	ReasonRule              Reason = "rule"
	// An automatic export adopted when publishing was turned on, kept until
	// the rules are applied to existing exports.
	ReasonAdopted Reason = "adopted"
	// A used clip hidden while it waits on the review list.
	ReasonInReview    Reason = "in_review"
	ReasonNotSelected Reason = "not_selected"
	// The signals publish the file, but what a group shows leaves it out.
	ReasonReplacedByEdit Reason = "replaced_by_edit"
	ReasonRaw            Reason = "raw"
	ReasonOlderVersion   Reason = "older_edit_version"
	// The RAW would be published from its preview, but the worker could not
	// use it (too small, or none).
	ReasonAwaitingExport Reason = "awaiting_export"
	// The file takes no part in publishing at all.
	ReasonNotActive     Reason = "not_active"
	ReasonCompanion     Reason = "companion"
	ReasonPublishedCopy Reason = "published_copy"
)

// Action is a person's manual choice on one file.
type Action string

// The manual choices. The empty Action is none.
const (
	ActionPublish   Action = "PUBLISH"
	ActionUnpublish Action = "UNPUBLISH"
)

// Member is one file of a group with its signals.
type Member struct {
	ID int64
	// Original marks the group's root file, and with a RAW its camera JPEG.
	Original bool
	Raw      bool
	// MotionOf is the still this Live Photo video belongs to, or 0.
	MotionOf int64
	// Active is false for any lifecycle state but ACTIVE.
	Active bool
	// Live is true for ACTIVE and HIDDEN.
	Live bool
	// EditOf, EditName and Sequence identify one version of an edit
	// (edit_versions); EditOf is 0 for any other file.
	EditOf   int64
	EditName string
	Sequence int64
	// Companion and Copy mark a file that is no member of any group; it is
	// loaded alone so it still gets a reason.
	Companion bool
	Copy      bool
	Action    Action
	Pinned    bool
	Rejected  bool
	// DeviceDeleted marks a file with an open device-delete candidate.
	DeviceDeleted bool
	// Adopted keeps a file published that nothing else publishes. Only a
	// trash, a reject or a manual unpublish removes it.
	Adopted bool
	Trashed bool
	// InReview hides a used clip while its review is open; only a manual
	// publish overrides it.
	InReview bool
}

// Match is one publish rule matching one member.
type Match struct {
	NodeID   int64
	RuleID   int64
	RuleName string
}

// Rule is a publish rule that applies to a group.
type Rule struct {
	ID   int64
	Name string
}

// Decision says whether one file is published, and why.
type Decision struct {
	NodeID    int64
	Published bool
	Reason    Reason
}

// Result is the outcome for one group.
type Result struct {
	// Files holds one Decision per member, in member order.
	Files []Decision
	// Rules lists the rules that match a member that is not rejected.
	Rules []Rule
}

// File returns the decision for one member.
func (r Result) File(id int64) (Decision, bool) {
	for _, d := range r.Files {
		if d.NodeID == id {
			return d, true
		}
	}
	return Decision{}, false
}

// groupSignals are the signals of the original that reach the other files.
type groupSignals struct {
	unpublished, published, rejected, pinned bool
}

// editKey identifies an edit across its versions.
type editKey struct {
	original int64
	name     string
}

// Decide returns, for every member of one group, whether it is published.
func Decide(members []Member, matches []Match) Result {
	var g groupSignals
	rejected := make(map[int64]bool, len(members))
	for _, m := range members {
		if m.Original {
			g.unpublished = g.unpublished || m.Action == ActionUnpublish
			g.published = g.published || m.Action == ActionPublish
			g.rejected = g.rejected || m.Rejected
			g.pinned = g.pinned || m.Pinned
		}
		rejected[m.ID] = m.Rejected
	}
	// A rejected original rejects all of its files.
	for _, m := range members {
		if m.Original && g.rejected {
			rejected[m.ID] = true
		}
	}

	var res Result
	seenRule := map[int64]bool{}
	for _, match := range matches {
		isRejected, member := rejected[match.NodeID]
		if !member || isRejected || seenRule[match.RuleID] {
			continue
		}
		seenRule[match.RuleID] = true
		res.Rules = append(res.Rules, Rule{ID: match.RuleID, Name: match.RuleName})
	}

	// Only the latest live version of each edit shows. A hidden one still
	// replaces the older ones; a trashed one does not.
	latest := map[editKey]int64{}
	for _, m := range members {
		if k := (editKey{m.EditOf, m.EditName}); m.EditOf != 0 && m.Live && m.Sequence > latest[k] {
			latest[k] = m.Sequence
		}
	}

	res.Files = make([]Decision, len(members))
	index := make(map[int64]int, len(members))
	editShown := false
	cameraJPEG := slices.ContainsFunc(members, func(m Member) bool {
		return m.Original && !m.Raw && m.MotionOf == 0 && !m.Copy && !m.Companion
	})
	for i, m := range members {
		d := signalDecision(m, g, rejected[m.ID], len(res.Rules) > 0)
		// A RAW is never published itself. An original RAW with no camera
		// JPEG stays published here and the worker writes its embedded
		// preview; any other RAW is left out.
		if d.Published && m.Raw && (!m.Original || cameraJPEG) {
			d.Published, d.Reason = false, ReasonRaw
		}
		if d.Published && m.EditOf != 0 && m.Sequence < latest[editKey{m.EditOf, m.EditName}] {
			d.Published, d.Reason = false, ReasonOlderVersion
		}
		if d.Published && !m.Original && m.MotionOf == 0 {
			editShown = true
		}
		res.Files[i] = d
		index[m.ID] = i
	}
	// The original shows only while no edit does, unless it is pinned.
	for i, m := range members {
		if editShown && m.Original && !g.pinned && res.Files[i].Published {
			res.Files[i].Published, res.Files[i].Reason = false, ReasonReplacedByEdit
		}
	}
	// A clip hidden for review. Applied after the edit rules, so a hidden
	// edit still replaces its original and older versions.
	for i, m := range members {
		if m.InReview && res.Files[i].Published && m.Action != ActionPublish {
			res.Files[i].Published, res.Files[i].Reason = false, ReasonInReview
		}
	}
	// The motion half of a Live Photo follows its still. A RAW still stands
	// for its camera JPEG.
	for i, m := range members {
		// A video deleted on a device by itself keeps its own decision.
		if m.MotionOf == 0 || excluded(m) != "" || m.DeviceDeleted || res.Files[i].Reason == ReasonInReview {
			continue
		}
		j, ok := index[m.MotionOf]
		if !ok {
			continue
		}
		still := res.Files[j]
		if members[j].Raw {
			for k, other := range members {
				if other.Original && !other.Raw && members[j].Original && other.MotionOf == 0 {
					still = res.Files[k]
					break
				}
			}
		}
		res.Files[i].Published, res.Files[i].Reason = still.Published, still.Reason
	}
	// Last, so an adopted export never counts as a shown edit.
	for i, m := range members {
		if m.Adopted && !res.Files[i].Published && keepsAdopted(m, res.Files[i].Reason) {
			res.Files[i].Published, res.Files[i].Reason = true, ReasonAdopted
		}
	}
	return res
}

// keepsAdopted reports whether an adopted export stays although r would leave
// it out: only a person's choice, a reject or a trash overrides adoption.
func keepsAdopted(m Member, r Reason) bool {
	switch r {
	case ReasonManualUnpublish, ReasonOriginalUnpublished, ReasonRejected, ReasonDeviceDeleted, ReasonInReview:
		return false
	}
	return !m.Trashed
}

// excluded is the reason a file takes no part in publishing, or "".
func excluded(m Member) Reason {
	switch {
	case m.Copy:
		return ReasonPublishedCopy
	case m.Companion:
		return ReasonCompanion
	case !m.Active:
		return ReasonNotActive
	}
	return ""
}

// signalDecision applies the signals in order (docs/curation.md 3.2); the
// first that applies decides.
func signalDecision(m Member, g groupSignals, rejected, ruleMatches bool) Decision {
	decide := func(published bool, reason Reason) Decision {
		return Decision{NodeID: m.ID, Published: published, Reason: reason}
	}
	if r := excluded(m); r != "" {
		return decide(false, r)
	}
	switch {
	case m.Action == ActionPublish:
		return decide(true, ReasonManualPublish)
	case m.Action == ActionUnpublish:
		return decide(false, ReasonManualUnpublish)
	case g.unpublished:
		return decide(false, ReasonOriginalUnpublished)
	case rejected:
		return decide(false, ReasonRejected)
	case m.DeviceDeleted:
		return decide(false, ReasonDeviceDeleted)
	case g.published:
		return decide(true, ReasonOriginalPublished)
	case ruleMatches:
		return decide(true, ReasonRule)
	}
	return decide(false, ReasonNotSelected)
}
