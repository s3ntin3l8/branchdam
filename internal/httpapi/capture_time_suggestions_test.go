package httpapi

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

// Setting a capture time by hand, and resetting it, expires the location
// proposal that was made for the old time.
func TestCaptureTime_ChangeExpiresPendingLocationSuggestion(t *testing.T) {
	t.Parallel()
	srv, loc, dir := setupCaptureTime(t)
	ctx := context.Background()
	at := time.Date(2026, 8, 12, 12, 0, 0, 0, time.UTC)
	node := seedUploaded(t, srv, loc.ID, dir, "photo.jpg", at, at.Unix(), probe.CaptureSourceExifLocal)
	basis := seedUploaded(t, srv, loc.ID, dir, "basis.jpg", at, at.Unix(), probe.CaptureSourceExifLocal)
	propose := func() (id int64) {
		t.Helper()
		require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
			var err error
			id, err = q.InsertLocationSuggestion(ctx, sqlcgen.InsertLocationSuggestionParams{
				NodeID: node.ID, Lat: 1, Lon: 2, BasisNodeID: basis.ID, EvidenceJson: "{}",
			})
			return err
		}))
		return id
	}
	expired := func(id int64) bool {
		t.Helper()
		row, err := srv.db.Reader.GetLocationSuggestion(ctx, id)
		require.NoError(t, err)
		return row.ExpiredAt.Valid
	}

	first := propose()
	_, code := putCaptureTime(t, srv, node.ID, "2026-08-12T12:10:00Z")
	require.Equal(t, http.StatusOK, code)
	assert.True(t, expired(first), "set by hand")

	second := propose()
	_, code = putCaptureTime(t, srv, node.ID, "2026-08-12T12:10:00Z")
	require.Equal(t, http.StatusOK, code)
	assert.False(t, expired(second), "saving the same time again changes nothing")
	_, code = deleteCaptureTime(t, srv, node.ID)
	require.Equal(t, http.StatusOK, code)
	assert.True(t, expired(second), "reset")
}

// Re-dating an upload from its file name does the same.
func TestUploadRefile_RedateExpiresPendingLocationSuggestion(t *testing.T) {
	t.Parallel()
	srv, loc, dir := setupRefile(t)
	ctx := context.Background()
	uploaded := refileUploadTime
	node := seedUploaded(t, srv, loc.ID, dir, "IMG-20260812-WA0001.jpg", uploaded, uploaded.Unix(), probe.CaptureSourceUploadTime)
	basis := seedUploaded(t, srv, loc.ID, dir, "basis.jpg", uploaded, uploaded.Unix(), probe.CaptureSourceExifLocal)
	var id int64
	require.NoError(t, srv.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		id, err = q.InsertLocationSuggestion(ctx, sqlcgen.InsertLocationSuggestionParams{
			NodeID: node.ID, Lat: 1, Lon: 2, BasisNodeID: basis.ID, EvidenceJson: "{}",
		})
		return err
	}))
	require.Equal(t, 1, runRefile(t, srv, true).Redated)
	row, err := srv.db.Reader.GetLocationSuggestion(ctx, id)
	require.NoError(t, err)
	assert.True(t, row.ExpiredAt.Valid)
}
