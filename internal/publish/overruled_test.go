package publish

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// Node 1 was re-saved as node 3; node 2 derives from it.
func TestOverruled(t *testing.T) {
	current := map[int64]int64{1: 3, 3: 3}
	row := func(source int64, state string, reviewed int64) sqlcgen.ListPublishParentEdgesRow {
		return sqlcgen.ListPublishParentEdgesRow{
			SourceNodeID: source, TargetNodeID: 2, EdgeTargetID: 2,
			ReviewState: state, Reviewed: reviewed,
		}
	}
	for name, tc := range map[string]struct {
		edge, rejection sqlcgen.ListPublishParentEdgesRow
		want            bool
	}{
		"resolver link":      {row(3, "AUTO_ACCEPTED", 0), row(1, "REJECTED", 10), true},
		"older confirmation": {row(1, "CONFIRMED", 10), row(3, "REJECTED", 20), true},
		"newer confirmation": {row(3, "CONFIRMED", 20), row(1, "REJECTED", 10), false},
		"same versions":      {row(1, "CONFIRMED", 10), row(1, "REJECTED", 20), false},
	} {
		t.Run(name, func(t *testing.T) {
			rows := []sqlcgen.ListPublishParentEdgesRow{tc.edge, tc.rejection}
			assert.Equal(t, tc.want, (&loader{}).overruled(tc.edge, 3, rows, current))
		})
	}
}
