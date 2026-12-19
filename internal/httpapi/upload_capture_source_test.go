package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

// TestAgentUpload_CaptureTimeSourcePrecedence uploads through the real
// handler and checks the date the file is filed under and the recorded source:
// EXIF, then X-Capture-Timestamp, then a filename date, then upload time.
func TestAgentUpload_CaptureTimeSourcePrecedence(t *testing.T) {
	installUploadExiftoolDouble(t)
	srv, _, _ := setupUploadTestArchive(t)
	srv.prober = probe.New()
	clock.Freeze(time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC))
	t.Cleanup(clock.Unfreeze)

	header := strconv.FormatInt(time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC).Unix(), 10)
	exif := "EXIF:DateTimeOriginal=2024:06:07 08:09:10\nEXIF:OffsetTimeOriginal=+00:00\n"

	tests := []struct {
		name       string
		filename   string
		payload    string
		header     string
		wantDate   string
		wantSource string
	}{
		{"filename date without header", "IMG-20260817-WA0002.jpg", "whatsapp image", "", "2026-08-17", probe.CaptureSourceFilename},
		{"client time beats filename", "IMG-20260817-WA0003.jpg", "whatsapp image 2", header, "2025-03-04", probe.CaptureSourceClient},
		{"client time with unrecognised name", "holiday.jpg", "holiday photo", header, "2025-03-04", probe.CaptureSourceClient},
		{"upload time with unrecognised name", "holiday2.jpg", "holiday photo 2", "", "2026-12-19", probe.CaptureSourceUploadTime},
		{"exif beats header and filename", "IMG-20260817-WA0004.jpg", exif + "exif image", header, "2024-06-07", probe.CaptureSourceExifOffset},
		{"exif beats filename", "IMG-20260817-WA0005.jpg", exif + "exif image 2", "", "2024-06-07", probe.CaptureSourceExifOffset},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", strings.NewReader(tc.payload))
			req.Header.Set("X-API-Key", routeTestAgentKey)
			req.Header.Set("X-Filename", tc.filename)
			if tc.header != "" {
				req.Header.Set("X-Capture-Timestamp", tc.header)
			}
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)
			require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
			var resp AgentUploadResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))

			year, month := tc.wantDate[:4], tc.wantDate[5:7]
			assert.True(t, strings.HasPrefix(resp.RelativePath, year+"/"), "path %q should start with the year %s", resp.RelativePath, year)
			assert.Contains(t, resp.RelativePath, tc.wantDate, "path %q: %s", resp.RelativePath, month)

			ctx := context.Background()
			node, err := srv.db.Reader.GetMediaNodeByUUID(ctx, resp.NodeUUID)
			require.NoError(t, err)
			require.True(t, node.CapturedAtUnix.Valid)
			assert.Equal(t, tc.wantDate, time.Unix(node.CapturedAtUnix.Int64, 0).UTC().Format("2006-01-02"))
			sources, err := internalMetadataByKey(ctx, srv.db.Reader, []int64{node.ID}, probe.CaptureTimeSourceMetadataKey)
			require.NoError(t, err)
			assert.Equal(t, tc.wantSource, sources[node.ID])
		})
	}
}

// TestAgentUpload_FilenameTimeResolvesCaptureZone: a filename time has no
// offset, so it is read in the configured zone like a zone-less EXIF time, and
// the zone is recorded while the source stays "filename".
func TestAgentUpload_FilenameTimeResolvesCaptureZone(t *testing.T) {
	installUploadExiftoolDouble(t)
	srv, _, _ := setupUploadTestArchive(t)
	srv.prober = probe.New()
	srv.cfgProvider = staticConfigProvider{cfg: &config.Config{
		Metadata: config.Metadata{DefaultTimezone: "America/New_York"},
	}}
	clock.Freeze(time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC))
	t.Cleanup(clock.Unfreeze)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/upload", strings.NewReader("whatsapp image"))
	req.Header.Set("X-API-Key", routeTestAgentKey)
	req.Header.Set("X-Filename", "IMG-20260817-WA0002.jpg")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var resp AgentUploadResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.Contains(t, resp.RelativePath, "2026-08-17")

	ctx := context.Background()
	node, err := srv.db.Reader.GetMediaNodeByUUID(ctx, resp.NodeUUID)
	require.NoError(t, err)
	require.True(t, node.CapturedAtUnix.Valid)
	// 12:00 New York (EDT, UTC-4) is 16:00 UTC.
	assert.Equal(t, time.Date(2026, 8, 17, 16, 0, 0, 0, time.UTC).Unix(), node.CapturedAtUnix.Int64)
	sources, err := internalMetadataByKey(ctx, srv.db.Reader, []int64{node.ID}, probe.CaptureTimeSourceMetadataKey)
	require.NoError(t, err)
	assert.Equal(t, probe.CaptureSourceFilename, sources[node.ID])
	zones, err := internalMetadataByKey(ctx, srv.db.Reader, []int64{node.ID}, pipeline.CaptureTZMetadataKey)
	require.NoError(t, err)
	assert.Equal(t, "America/New_York", zones[node.ID])
}
