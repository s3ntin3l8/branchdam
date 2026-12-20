package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
)

func TestListAssetsDisplayMetadata(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	userCookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "displayuser", false, "local")
	const model = "ViT-B-32__openai"
	cfg := smartsearch.Config{Enabled: true, MLURL: "http://ml.invalid:3003", Model: model, MinScore: 0.18, MaxResults: 100}
	idx := smartsearch.NewIndex()
	idx.Reset(model)
	srv.smartSearch = smartsearch.NewSearcher(idx, func() smartsearch.Config { return cfg }, func(smartsearch.Config) smartsearch.Encoder { return &fakeCLIP{} })

	type row struct{ source, key, value string }
	assets := []struct {
		name, ext string
		meta      []row
		want      map[string]float64 // the three fields; absent keys are omitted
	}{
		{"photo", ".jpg", []row{
			{"exiftool", "width", "6000"}, {"exiftool", "height", "4000"}, {"exiftool", "EXIF:Orientation", "6"},
		}, map[string]float64{"displayWidth": 4000, "displayHeight": 6000}},
		{"video", ".mp4", []row{
			{"ffprobe", "width", "1920"}, {"ffprobe", "height", "1080"}, {"ffprobe", "duration_seconds", "12.5"},
		}, map[string]float64{"displayWidth": 1920, "displayHeight": 1080, "durationSec": 12.5}},
		// exiftool's unrotated size is stored for videos too and is not used.
		{"rotated", ".mov", []row{
			{"ffprobe", "width", "1920"}, {"ffprobe", "height", "1080"}, {"ffprobe", probe.FFProbeKeyRotation, "-90"},
			{"ffprobe", "duration_seconds", "0"}, {"exiftool", "width", "640"}, {"exiftool", "height", "480"},
		}, map[string]float64{"displayWidth": 1080, "displayHeight": 1920}},
		{"voice", ".wav", []row{{"ffprobe", "duration_seconds", "3.25"}}, map[string]float64{"durationSec": 3.25}},
		// A cover image stored as ffprobe or exiftool size is not the audio's picture.
		{"cover", ".m4a", []row{
			{"ffprobe", "duration_seconds", "8"},
			{"ffprobe", "width", "640"}, {"ffprobe", "height", "480"},
			{"ffprobe", "video_codec", "mjpeg"}, {"ffprobe", probe.FFProbeKeyHDR, "none"},
			{"exiftool", "width", "640"}, {"exiftool", "height", "480"},
		}, map[string]float64{"durationSec": 8}},
		{"bare", ".jpg", nil, map[string]float64{}},
	}

	ids := map[string]int64{}
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "display", RootPath: "/display", Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		for _, a := range assets {
			file := "disp_" + a.name + a.ext
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: "disp-" + a.name, StorageLocationID: loc.ID, FilePath: "/display/" + file, FileName: file,
				FileExt: a.ext, IndexingStatus: "INDEXED_FULL", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			ids[a.name] = n.ID
			for _, m := range a.meta {
				if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{NodeID: n.ID, Source: m.source, Key: m.key, Value: m.value}); err != nil {
					return err
				}
			}
			// A word only the transcript index holds.
			if err := q.InsertTranscriptSegment(ctx, sqlcgen.InsertTranscriptSegmentParams{NodeID: n.ID, EndMs: 1000, Text: "zeppelin"}); err != nil {
				return err
			}
			if err := q.UpsertTranscript(ctx, sqlcgen.UpsertTranscriptParams{NodeID: n.ID, Language: "english", Model: "m", Stamp: "0:0", State: "DONE"}); err != nil {
				return err
			}
		}
		return nil
	}))
	for _, a := range assets {
		require.NoError(t, idx.Set(model, ids[a.name], []smartsearch.Frame{{Vec: scoreVec(0.9)}}))
	}

	handler := srv.Handler()
	// Each query runs on both list statements: graphStatus selects the
	// filtered one.
	for _, search := range []string{"", "q=disp", "smart=beach", "q=zeppelin"} {
		for _, filter := range []string{"", "graphStatus=UNLINKED"} {
			query := search + "&" + filter
			out := getJSON[struct {
				Assets []json.RawMessage `json:"assets"`
			}](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?"+query, userCookie, nil))
			require.Len(t, out.Assets, len(assets), query)
			got := map[string]map[string]float64{}
			for _, raw := range out.Assets {
				var fields map[string]any
				require.NoError(t, json.Unmarshal(raw, &fields))
				present := map[string]float64{}
				for _, key := range []string{"displayWidth", "displayHeight", "durationSec"} {
					if v, ok := fields[key]; ok {
						present[key] = v.(float64)
					}
				}
				got[fields["fileName"].(string)] = present
				if search == "q=zeppelin" {
					require.Contains(t, fields, "transcriptMatch", query)
				}
			}
			for _, a := range assets {
				require.Equal(t, a.want, got["disp_"+a.name+a.ext], "%s %s", query, a.name)
			}
		}
	}
}
