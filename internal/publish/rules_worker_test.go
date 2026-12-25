package publish_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/httpapi"
	"github.com/s3ntin3l8/branchdam/internal/publish"
)

// ruleWorker is the fixture's worker with the real rule filter.
func (f *fixture) ruleWorker() {
	f.w = publish.NewWorker(f.db, f.guard, nil,
		func() bool { return f.enabled }, func() string { return f.exports },
		publish.WithScanner(f), publish.WithRules(httpapi.NewPublishRuleFilter(f.db)))
}

// rule adds a publishing collection and marks the library, as switching it on does.
func (f *fixture) rule(name, query string) int64 {
	f.t.Helper()
	ctx := context.Background()
	var id int64
	require.NoError(f.t, f.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		row, err := q.CreateSavedSearch(ctx, sqlcgen.CreateSavedSearchParams{
			UserID: f.userID, Name: name, QueryJson: query, Shared: 1,
		})
		if err != nil {
			return err
		}
		id = row.ID
		if err := q.SetSavedSearchPublish(ctx, sqlcgen.SetSavedSearchPublishParams{ID: id, PublishEnabled: 1}); err != nil {
			return err
		}
		return q.MarkPublishDirtyLibrary(ctx)
	}))
	return id
}

// field sets a user value and marks the file, as a signal write does.
func (f *fixture) field(id int64, field, value string) {
	f.t.Helper()
	ctx := context.Background()
	require.NoError(f.t, f.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		if _, err := q.UpsertUserAssetField(ctx, sqlcgen.UpsertUserAssetFieldParams{
			NodeID: id, Field: field, Value: value, UserID: sql.NullInt64{Int64: f.userID, Valid: true},
		}); err != nil {
			return err
		}
		return q.MarkPublishDirty(ctx, id)
	}))
}

func (f *fixture) published() []string {
	f.t.Helper()
	out := []string{}
	for _, path := range f.files() {
		out = append(out, path[strings.LastIndex(path, "/")+1:])
	}
	return out
}

func TestWorkerRules(t *testing.T) {
	f := newFixture(t)
	f.ruleWorker()
	a := f.source("a.jpg", "a")
	b := f.source("b.jpg", "bb")
	f.field(a.ID, "rating", "5")
	f.rule("five stars", `{"minRating":5}`)
	f.pass()
	assert.Equal(t, []string{"a.jpg"}, f.published())

	// Entering and leaving.
	f.field(b.ID, "rating", "5")
	f.pass()
	assert.Equal(t, []string{"a.jpg", "b.jpg"}, f.published())
	f.field(b.ID, "rating", "1")
	f.pass()
	assert.Equal(t, []string{"a.jpg"}, f.published())

	// Rules add up: the file stays while either matches.
	f.field(a.ID, "label", "Red")
	f.rule("red", `{"label":"Red"}`)
	f.field(a.ID, "rating", "1")
	f.pass()
	assert.Equal(t, []string{"a.jpg"}, f.published())

	// A manual unpublish beats a rule.
	f.choose(a.ID, publish.ActionUnpublish)
	f.pass()
	assert.Empty(t, f.published())
	require.NoError(t, f.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		if _, err := q.ClearPublishAction(context.Background(), sqlcgen.ClearPublishActionParams{NodeID: a.ID, UserID: f.userID}); err != nil {
			return err
		}
		return q.MarkPublishDirty(context.Background(), a.ID)
	}))
	f.pass()
	assert.Equal(t, []string{"a.jpg"}, f.published())

	// A rejected file stays hidden.
	f.field(a.ID, "pick", "reject")
	f.pass()
	assert.Empty(t, f.published())
	require.NoError(t, f.w.Pass(context.Background(), true))
	assert.Empty(t, f.published())
}

func TestWorkerFullPassSeesUnmarkedMatches(t *testing.T) {
	f := newFixture(t)
	f.ruleWorker()
	f.rule("photos", `{"mediaType":"photo"}`)
	f.pass()
	f.source("late.jpg", "late")
	f.pass()
	assert.Empty(t, f.published(), "nothing marked the new file")
	require.NoError(t, f.w.Pass(context.Background(), true))
	assert.Equal(t, []string{"late.jpg"}, f.published())
}

func TestWorkerVideoNeedsARule(t *testing.T) {
	f := newFixture(t)
	f.ruleWorker()
	photo := f.source("a.jpg", "a")
	video := f.sourceExt("clip.mp4", "video", "mp4")
	f.rule("photos", `{"mediaType":"photo"}`)
	f.pass()
	assert.Equal(t, []string{"a.jpg"}, f.published())
	_, err := f.db.Reader.GetPublishedCopyBySource(context.Background(), video.ID)
	require.ErrorIs(t, err, sql.ErrNoRows)
	assert.Equal(t, publish.StatePublished, f.row(photo.ID).State)

	f.rule("videos", `{"mediaType":"video"}`)
	f.pass()
	assert.ElementsMatch(t, []string{"a.jpg", "clip.mp4"}, f.published())
}

func TestWorkerHandPickedRule(t *testing.T) {
	f := newFixture(t)
	f.ruleWorker()
	a := f.source("a.jpg", "a")
	f.source("b.jpg", "bb")
	rule := f.rule("picked", `{}`)
	f.pass()
	assert.Empty(t, f.published())
	require.NoError(t, f.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		if _, err := q.UpsertSavedSearchItem(context.Background(), sqlcgen.UpsertSavedSearchItemParams{
			SavedSearchID: rule, NodeID: a.ID, Mode: "INCLUDE", AddedByUserID: f.userID,
		}); err != nil {
			return err
		}
		return q.MarkPublishDirtyLibrary(context.Background())
	}))
	f.pass()
	assert.Equal(t, []string{"a.jpg"}, f.published())
}

func TestWorkerFailingRuleUnpublishesNothing(t *testing.T) {
	f := newFixture(t)
	f.ruleWorker()
	a := f.source("a.jpg", "a")
	b := f.source("b.jpg", "bb")
	photos := f.rule("photos", `{"mediaType":"photo"}`)
	f.pass()
	require.Len(t, f.published(), 2)

	// The only rule now filters by something the server no longer knows.
	_, err := f.db.Reader.ListPublishRules(context.Background())
	require.NoError(t, err)
	require.NoError(t, f.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		row, err := q.UpdateSavedSearch(context.Background(), sqlcgen.UpdateSavedSearchParams{
			ID: photos, UserID: f.userID, Name: "photos", QueryJson: `{"nope":true}`, Shared: 1,
		})
		if err != nil {
			return err
		}
		require.Equal(t, int64(1), row.PublishEnabled)
		return q.MarkPublishDirtyLibrary(context.Background())
	}))
	require.NoError(t, f.w.Pass(context.Background(), true))
	assert.Len(t, f.published(), 2)
	assert.NotZero(t, f.dirty(), "the groups stay dirty")

	// A manual choice does not wait for the rule.
	f.choose(a.ID, publish.ActionUnpublish)
	f.pass()
	assert.Equal(t, []string{"b.jpg"}, f.published())
	assert.Equal(t, publish.StatePublished, f.row(b.ID).State)
}
