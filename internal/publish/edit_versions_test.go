package publish_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/s3ntin3l8/branchdam/internal/publish"
)

func TestDecideShowsOnlyTheLatestVersionOfAnEdit(t *testing.T) {
	version := func(id, seq int64, active bool) publish.Member {
		return publish.Member{ID: id, Active: active, Live: true, EditOf: 1, EditName: "img_1.jpg", Sequence: seq}
	}
	original := publish.Member{ID: 1, Original: true, Active: true, Live: true, Action: publish.ActionPublish}

	res := publish.Decide([]publish.Member{original, version(2, 1, true), version(3, 2, true)}, nil)
	old, _ := res.File(2)
	assert.Equal(t, publish.Decision{NodeID: 2, Reason: publish.ReasonOlderVersion}, old)
	latest, _ := res.File(3)
	assert.True(t, latest.Published)

	// A hidden latest version hides the edit without bringing back the older
	// one, so the original shows again.
	res = publish.Decide([]publish.Member{original, version(2, 1, true), version(3, 2, false)}, nil)
	for id, want := range map[int64]bool{1: true, 2: false, 3: false} {
		d, _ := res.File(id)
		assert.Equal(t, want, d.Published, "node %d", id)
	}
}
