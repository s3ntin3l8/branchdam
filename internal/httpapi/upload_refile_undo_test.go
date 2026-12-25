package httpapi

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/probe"
)

func TestUploadRefile_FailedUndoIsLogged(t *testing.T) {
	t.Parallel()
	srv, loc, dir := setupRefile(t)
	var logs bytes.Buffer
	srv.log = slog.New(slog.NewTextHandler(&logs, nil))
	node := seedUploaded(t, srv, loc.ID, dir, "IMG-20260812-WA0001.jpg", refileUploadTime, refileUploadTime.Unix(), probe.CaptureSourceUploadTime)
	// Something takes the old path while the file is moved, so the
	// move-back cannot rename over it.
	srv.uploadRefileFault = func(string) error {
		require.NoError(t, os.WriteFile(node.FilePath, []byte("squatter"), 0o644))
		return errors.New("injected commit failure")
	}

	resp := runRefile(t, srv, true)
	require.Len(t, resp.Failed, 1)

	assert.Contains(t, logs.String(), `level=ERROR msg="uploadrefile: failed to undo file move; file remains at its moved path" nodeID=`+
		strconv.FormatInt(node.ID, 10))
}
