package publish

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func orig(id int64) Member { return Member{ID: id, Original: true, Active: true} }
func edit(id int64) Member { return Member{ID: id, Active: true} }

func with(m Member, f func(*Member)) Member {
	f(&m)
	return m
}

func publishIt(m *Member)   { m.Action = ActionPublish }
func unpublishIt(m *Member) { m.Action = ActionUnpublish }
func rejectIt(m *Member)    { m.Rejected = true }
func pinIt(m *Member)       { m.Pinned = true }
func rawIt(m *Member)       { m.Raw = true }

type want struct {
	published bool
	reason    Reason
}

func TestDecide(t *testing.T) {
	t.Parallel()
	rule := func(id int64) []Match { return []Match{{NodeID: id, RuleID: 7, RuleName: "Photos"}} }
	no := func(r Reason) want { return want{false, r} }
	yes := func(r Reason) want { return want{true, r} }
	for _, tc := range []struct {
		name    string
		members []Member
		matches []Match
		want    []want
	}{
		{
			name:    "1: manual publish beats an unpublished original and a reject",
			members: []Member{with(orig(1), unpublishIt), with(with(edit(2), publishIt), rejectIt)},
			want:    []want{no(ReasonManualUnpublish), yes(ReasonManualPublish)},
		},
		{
			name:    "1: manual unpublish beats a rule",
			members: []Member{orig(1), with(edit(2), unpublishIt)},
			matches: rule(1),
			want:    []want{yes(ReasonRule), no(ReasonManualUnpublish)},
		},
		{
			name:    "2: unpublish on the original hides the group",
			members: []Member{with(orig(1), unpublishIt), edit(2)},
			matches: rule(2),
			want:    []want{no(ReasonManualUnpublish), no(ReasonOriginalUnpublished)},
		},
		{
			name:    "3: reject beats publish on the original",
			members: []Member{with(orig(1), publishIt), with(edit(2), rejectIt)},
			want:    []want{yes(ReasonManualPublish), no(ReasonRejected)},
		},
		{
			name:    "4: publish on the original publishes the group",
			members: []Member{with(orig(1), publishIt), edit(2)},
			want:    []want{no(ReasonReplacedByEdit), yes(ReasonOriginalPublished)},
		},
		{
			name:    "5: a rule matching one member publishes the group",
			members: []Member{orig(1), edit(2)},
			matches: rule(1),
			want:    []want{no(ReasonReplacedByEdit), yes(ReasonRule)},
		},
		{
			name:    "5: a rule matching only a rejected member does nothing",
			members: []Member{orig(1), with(edit(2), rejectIt)},
			matches: rule(2),
			want:    []want{no(ReasonNotSelected), no(ReasonRejected)},
		},
		{
			name:    "6: otherwise not published",
			members: []Member{orig(1), edit(2)},
			want:    []want{no(ReasonNotSelected), no(ReasonNotSelected)},
		},
		{
			name:    "rejecting an original keeps its edits",
			members: []Member{with(orig(1), rejectIt), edit(2), edit(3)},
			matches: rule(2),
			want:    []want{no(ReasonRejected), yes(ReasonRule), yes(ReasonRule)},
		},
		{
			name:    "rejecting an edit hides only that edit",
			members: []Member{orig(1), with(edit(2), rejectIt), edit(3)},
			matches: rule(1),
			want:    []want{no(ReasonReplacedByEdit), no(ReasonRejected), yes(ReasonRule)},
		},
		{
			name:    "the original returns when no edit is shown",
			members: []Member{orig(1), with(edit(2), unpublishIt)},
			matches: rule(1),
			want:    []want{yes(ReasonRule), no(ReasonManualUnpublish)},
		},
		{
			name:    "pin shows both",
			members: []Member{with(orig(1), pinIt), edit(2)},
			matches: rule(1),
			want:    []want{yes(ReasonRule), yes(ReasonRule)},
		},
		{
			name:    "a RAW is never published, its camera JPEG is",
			members: []Member{with(with(orig(1), rawIt), publishIt), orig(2)},
			want:    []want{no(ReasonRaw), yes(ReasonOriginalPublished)},
		},
		{
			name:    "rejecting the RAW rejects its camera JPEG",
			members: []Member{with(with(orig(1), rawIt), rejectIt), orig(2)},
			matches: rule(2),
			want:    []want{no(ReasonRejected), no(ReasonRejected)},
		},
		{
			name:    "a RAW edit does not replace the original",
			members: []Member{orig(1), with(edit(2), rawIt)},
			matches: rule(1),
			want:    []want{yes(ReasonRule), no(ReasonRaw)},
		},
		{
			name: "the motion half follows its still",
			members: []Member{
				orig(1), with(edit(2), func(m *Member) { m.MotionOf = 1 }),
			},
			matches: rule(1),
			want:    []want{yes(ReasonRule), yes(ReasonRule)},
		},
		{
			name: "the motion half of a replaced still goes with it",
			members: []Member{
				orig(1), with(edit(2), func(m *Member) { m.MotionOf = 1 }), edit(3),
			},
			matches: rule(1),
			want:    []want{no(ReasonReplacedByEdit), no(ReasonReplacedByEdit), yes(ReasonRule)},
		},
		{
			name: "the motion half of a RAW follows the camera JPEG",
			members: []Member{
				with(orig(1), rawIt), orig(2), with(edit(3), func(m *Member) { m.MotionOf = 1 }),
			},
			matches: rule(1),
			want:    []want{no(ReasonRaw), yes(ReasonRule), yes(ReasonRule)},
		},
		{
			name: "files outside publishing",
			members: []Member{
				with(orig(1), func(m *Member) { m.Active = false }),
				with(edit(2), func(m *Member) { m.Companion = true }),
				with(edit(3), func(m *Member) { m.Copy = true }),
			},
			matches: rule(1),
			want:    []want{no(ReasonNotActive), no(ReasonCompanion), no(ReasonPublishedCopy)},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := Decide(tc.members, tc.matches)
			decisions := make([]want, len(got.Files))
			for i, d := range got.Files {
				assert.Equal(t, tc.members[i].ID, d.NodeID)
				decisions[i] = want{d.Published, d.Reason}
			}
			assert.Equal(t, tc.want, decisions)
		})
	}
}

func TestDecideRules(t *testing.T) {
	t.Parallel()
	got := Decide(
		[]Member{orig(1), with(edit(2), rejectIt)},
		[]Match{{NodeID: 1, RuleID: 7, RuleName: "a"}, {NodeID: 1, RuleID: 7, RuleName: "a"}, {NodeID: 2, RuleID: 8, RuleName: "b"}, {NodeID: 9, RuleID: 9}},
	)
	assert.Equal(t, []Rule{{ID: 7, Name: "a"}}, got.Rules)
	_, ok := got.File(9)
	assert.False(t, ok)
}

// An original RAW with no camera JPEG is published from its preview, until an
// edit shows.
func TestDecideRawPreview(t *testing.T) {
	t.Parallel()
	raw := Member{ID: 1, Original: true, Raw: true, Active: true, Action: ActionPublish}
	d, ok := Decide([]Member{raw}, nil).File(1)
	assert.True(t, ok)
	assert.True(t, d.Published)

	edit := Member{ID: 2, Active: true}
	d, _ = Decide([]Member{raw, edit}, nil).File(1)
	assert.Equal(t, ReasonReplacedByEdit, d.Reason)

	jpg := Member{ID: 3, Original: true, Active: false}
	d, _ = Decide([]Member{raw, jpg}, nil).File(1)
	assert.Equal(t, ReasonRaw, d.Reason)
}

func TestDecideHidesAClipInReview(t *testing.T) {
	members := []Member{
		{ID: 1, Original: true, Active: true, Live: true, Adopted: true, InReview: true},
		{ID: 2, MotionOf: 1, Active: true, Live: true},
	}
	matches := []Match{{NodeID: 1, RuleID: 1, RuleName: "all"}}
	for _, d := range Decide(members, matches).Files {
		assert.False(t, d.Published, "adopted, rule-matched and motion half")
		assert.Equal(t, ReasonInReview, d.Reason)
	}
	// A person's publish wins.
	members[0].Action = ActionPublish
	assert.True(t, Decide(members, matches).Files[0].Published)
}

// A device delete hides the file like a reject, except that a manual publish
// wins and adoption does not keep it.
func TestDecideDeviceDeleted(t *testing.T) {
	deleted := Member{ID: 1, Original: true, Active: true, DeviceDeleted: true, Adopted: true}
	d, _ := Decide([]Member{deleted}, []Match{{NodeID: 1, RuleID: 1}}).File(1)
	if d.Published || d.Reason != ReasonDeviceDeleted {
		t.Fatalf("got %+v, want hidden as device deleted", d)
	}
	deleted.Action = ActionPublish
	d, _ = Decide([]Member{deleted}, nil).File(1)
	if !d.Published || d.Reason != ReasonManualPublish {
		t.Fatalf("got %+v, want the manual publish to win", d)
	}
}

// The motion half of a Live Photo stays hidden when only it was deleted.
func TestDecideDeviceDeletedMotion(t *testing.T) {
	still := Member{ID: 1, Original: true, Active: true, Action: ActionPublish}
	video := Member{ID: 2, MotionOf: 1, Active: true, DeviceDeleted: true}
	d, _ := Decide([]Member{still, video}, nil).File(2)
	if d.Published || d.Reason != ReasonDeviceDeleted {
		t.Fatalf("got %+v, want hidden as device deleted", d)
	}
}
