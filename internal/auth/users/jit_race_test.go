package users

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/clock"
)

// Calling the insert half with the row already there is the state a request is
// in after losing the username race.
func TestCreateForwardJITByUsername_LostRace(t *testing.T) {
	svc := newJITTestService(t)
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	_, err := svc.CreateForwardJITUser(ctx, "bob", "bob@example.com", true, clock.Unix(), "forward:bob")
	require.NoError(t, err)
	_, err = createForwardJITByUsername(ctx, svc, "bob", log)
	require.ErrorContains(t, err, "refusing to adopt it")

	winner, err := svc.CreateForwardJITUser(ctx, "carol", "", true, clock.Unix(), "forward:carol")
	require.NoError(t, err)
	got, err := createForwardJITByUsername(ctx, svc, "carol", log)
	require.NoError(t, err)
	assert.Equal(t, winner.ID, got.ID)
}
