package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// The publish state of a list row and the published list filter
// (docs/curation.md 7.1), both read from v_publish_state.

var publishFilterStates = []string{"yes", "no", "pending", "conflict"}

// publishedFilterParam validates the published filter and encodes it as the
// JSON array the list queries read.
func publishedFilterParam(in *ListAssetsInput) (sql.NullString, error) {
	states, err := normalizeStringFilterList("published", in.Published, 16, publishFilterStates)
	if err != nil {
		return sql.NullString{}, err
	}
	return encodeStringFilterJSON(states)
}

// fillPublishStates sets PublishState on every asset that is not "no".
func fillPublishStates(ctx context.Context, q interface {
	ListPublishStates(ctx context.Context, nodeIds string) ([]sqlcgen.VPublishState, error)
}, assets []assetDTO) error {
	if len(assets) == 0 {
		return nil
	}
	ids := make([]int64, len(assets))
	for i, a := range assets {
		ids[i] = a.ID
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	rows, err := q.ListPublishStates(ctx, string(raw))
	if err != nil {
		return err
	}
	states := make(map[int64]string, len(rows))
	for _, r := range rows {
		states[r.NodeID] = r.State
	}
	for i := range assets {
		assets[i].PublishState = states[assets[i].ID]
	}
	return nil
}
