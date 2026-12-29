package httpapi

import (
	"context"
	"image"
	"net/http"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/faces"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
)

type pairStills struct{}

func (pairStills) Duration(context.Context, string) float64 { return 0 }
func (pairStills) VideoFrame(context.Context, string, float64, int) ([]byte, error) {
	return nil, nil
}

func (pairStills) Still(context.Context, string, int) (thumbs.Still, error) {
	return thumbs.Still{Image: image.NewRGBA(image.Rect(0, 0, 16, 16))}, nil
}

type pairCLIP struct{ fakeCLIP }

func (*pairCLIP) EncodeImage(context.Context, []byte) ([]float32, error) {
	return []float32{1, 0}, nil
}

// A RAW with an accepted camera pair is never analysed, yet the routes show
// it everywhere its JPEG shows up.
func TestCameraPairShowsItsJPEGsResults(t *testing.T) {
	t.Parallel()
	srv, database, _, _ := newMCPReviewServer(t)
	ctx := context.Background()
	cookie, _ := mintSessionForUser(t, database, srv.localAuth.users, "pair-user", false, "local")

	const model = "ViT-B-32__openai"
	cfg := smartsearch.Config{Enabled: true, MLURL: "http://ml.invalid:3003", Model: model, MinScore: 0.18, MaxResults: 100}
	idx := smartsearch.NewIndex()
	enc := &pairCLIP{}
	srv.smartSearch = smartsearch.NewSearcher(idx, func() smartsearch.Config { return cfg }, func(smartsearch.Config) smartsearch.Encoder { return enc })

	var raw, still int64
	require.NoError(t, database.InTx(ctx, func(q *sqlcgen.Queries) error {
		loc, err := q.CreateStorageLocation(ctx, sqlcgen.CreateStorageLocationParams{Name: "pair", RootPath: "/pair", Tier: "TIER3_MASTER_ARCHIVE"})
		if err != nil {
			return err
		}
		for _, f := range []struct {
			id  *int64
			ext string
		}{{&raw, ".dng"}, {&still, ".jpg"}} {
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid: "pair" + f.ext, StorageLocationID: loc.ID, FilePath: "/pair/shot" + f.ext, FileName: "shot" + f.ext,
				FileExt: f.ext, SizeBytes: 100, MtimeUnix: 1000,
				IndexingStatus: "INDEXED_FULL", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
			})
			if err != nil {
				return err
			}
			*f.id = n.ID
		}
		if _, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: raw, TargetNodeID: still, RelationshipType: "CAMERA_PAIR",
			Confidence: 0.95, Tier: 2, Resolver: "filename_stem", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		}); err != nil {
			return err
		}
		emb := make(faces.Vec, 512)
		emb[0] = 1
		track := faces.Track{Frames: 1, BestScore: 0.9, Sum: emb, BestBox: faces.NormBox{X1: 0.1, Y1: 0.1, X2: 0.4, Y2: 0.5}}
		_, apps, err := new(faces.Worker).RescanTx(ctx, q, still, []faces.Track{track}, "buffalo_l", 0.6)
		if err != nil {
			return err
		}
		row, err := q.GetFaceAppearance(ctx, apps[0])
		if err != nil {
			return err
		}
		if _, err := faces.NameClusterTx(ctx, q, row.ClusterID.Int64, "Anna"); err != nil {
			return err
		}
		if err := q.InsertOcrLine(ctx, sqlcgen.InsertOcrLineParams{NodeID: still, Text: "HARBOR STREET COFFEE", Confidence: 0.9}); err != nil {
			return err
		}
		return q.UpsertOcrScan(ctx, sqlcgen.UpsertOcrScanParams{NodeID: still, Stamp: "1000:100", State: "DONE", MaxFrames: 20, MinConfidence: 0.6})
	}))
	worker := smartsearch.NewWorker(database, nil, nil, nil, idx, func() smartsearch.Config { return cfg }, 1, nil,
		smartsearch.WithFrameSource(pairStills{}), smartsearch.WithEncoder(func(smartsearch.Config) smartsearch.Encoder { return enc }))
	stats, err := worker.Run(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Done, "only the JPEG is embedded")

	handler := srv.Handler()
	type list struct {
		Assets []assetDTO `json:"assets"`
		Total  int64      `json:"total"`
	}
	find := func(query string) map[int64]assetDTO {
		t.Helper()
		out := getJSON[list](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets?stack=false&"+query, cookie, nil))
		byID := map[int64]assetDTO{}
		for _, a := range out.Assets {
			byID[a.ID] = a
		}
		return byID
	}

	person := find("person=Anna")
	// The list folds the pair's JPEG under its RAW.
	require.Contains(t, person, raw)

	text := find("q=Harbor")
	require.Contains(t, text, raw)
	require.NotNil(t, text[raw].OcrMatch)
	assert.Equal(t, "HARBOR STREET COFFEE", text[raw].OcrMatch.Text)

	smart := find("smart=coffee")
	require.Contains(t, smart, raw)
	require.NotNil(t, smart[raw].QualityScore)
	stillAsset := getJSON[assetDTO](t, handler, withSessionCookie(http.MethodGet, "/api/v1/assets/"+strconv.FormatInt(still, 10), cookie, nil))
	require.NotNil(t, stillAsset.QualityScore)
	assert.Equal(t, *stillAsset.QualityScore, *smart[raw].QualityScore)
	require.Contains(t, find("minQuality=1&sort=quality"), raw)

	rawPath := "/api/v1/assets/" + strconv.FormatInt(raw, 10)
	ocr := getJSON[struct {
		SourceNodeID int64        `json:"sourceNodeId"`
		Lines        []ocrLineDTO `json:"lines"`
	}](t, handler, withSessionCookie(http.MethodGet, rawPath+"/ocr", cookie, nil))
	assert.Equal(t, still, ocr.SourceNodeID)
	require.Len(t, ocr.Lines, 1)

	enrich := getJSON[struct {
		Faces       enrichmentEntryDTO `json:"faces"`
		SmartSearch enrichmentEntryDTO `json:"smartSearch"`
		Ocr         enrichmentEntryDTO `json:"ocr"`
	}](t, handler, withSessionCookie(http.MethodGet, rawPath+"/enrichment", cookie, nil))
	for _, e := range []enrichmentEntryDTO{enrich.Faces, enrich.SmartSearch} {
		assert.Equal(t, enrichNotApplicable, e.State)
		assert.Equal(t, "covered by its JPEG", e.Reason)
	}
	assert.Contains(t, enrich.Ocr.Reason, "from its JPEG")
}
