package faces

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/immichml"
)

// Client detects faces with an immich-machine-learning service. The HTTP
// plumbing (multipart /predict, /ping, no redirects, ErrUnavailable) is
// immichml's; this is the facial-recognition request and response, pinned
// against a recorded response (testdata/predict.json) from the image tag in
// compose.yaml:
//
//	entries: {"facial-recognition":{"detection":{"modelName":M,"options":{"minScore":S}},
//	                                "recognition":{"modelName":M}}}
//	200: {"facial-recognition":[{"boundingBox":{"x1","y1","x2","y2"},"score":F,
//	                             "embedding":"[f,f,...]"}],"imageWidth":W,"imageHeight":H}
//
// The service has no authentication. Frames sent to it are footage, so the
// URL must point inside the deployment's network (docs/people.md).
type Client struct {
	ml       *immichml.Client
	model    string
	minScore float64
}

// RequestTimeout bounds one /predict call.
const RequestTimeout = immichml.RequestTimeout

// NewClient returns a client for the service at baseURL (validated by the
// caller with immich.ValidateAPIURL).
func NewClient(baseURL, model string, minScore float64) *Client {
	return &Client{ml: immichml.New(baseURL), model: model, minScore: minScore}
}

// ErrUnavailable wraps every failure to reach the service or a 5xx answer:
// the worker treats it as "engine down", records nothing and waits. It is
// immichml.ErrUnavailable, shared with smart search.
var ErrUnavailable = immichml.ErrUnavailable

// Box is a face bounding box in pixels of the submitted image.
type Box struct {
	X1, Y1, X2, Y2 float64
}

// Detection is one face the service found.
type Detection struct {
	Box       Box
	Score     float64
	Embedding Vec // normalised
}

// Ping reports whether the service answers GET /ping.
func (c *Client) Ping(ctx context.Context) error { return c.ml.Ping(ctx) }

type predictBox struct {
	X1 float64 `json:"x1"`
	Y1 float64 `json:"y1"`
	X2 float64 `json:"x2"`
	Y2 float64 `json:"y2"`
}

type predictFace struct {
	BoundingBox predictBox `json:"boundingBox"`
	Score       float64    `json:"score"`
	Embedding   string     `json:"embedding"`
}

type predictResponse struct {
	Faces       []predictFace `json:"facial-recognition"`
	ImageWidth  int           `json:"imageWidth"`
	ImageHeight int           `json:"imageHeight"`
}

// Detect sends one JPEG frame and returns the faces in it. A transport
// error or 5xx wraps ErrUnavailable; a 4xx or a malformed response is a
// plain error (the frame or the request is at fault, not the service).
func (c *Client) Detect(ctx context.Context, jpeg []byte) ([]Detection, error) {
	raw, err := c.ml.Predict(ctx, map[string]any{
		"facial-recognition": map[string]any{
			"detection": map[string]any{
				"modelName": c.model,
				"options":   map[string]any{"minScore": c.minScore},
			},
			"recognition": map[string]any{"modelName": c.model},
		},
	}, immichml.Input{Image: jpeg})
	if err != nil {
		return nil, fmt.Errorf("faces: %w", err)
	}
	return parsePredict(raw)
}

func parsePredict(raw []byte) ([]Detection, error) {
	var pr predictResponse
	if err := json.Unmarshal(raw, &pr); err != nil {
		return nil, fmt.Errorf("faces: decode predict response: %w", err)
	}
	out := make([]Detection, 0, len(pr.Faces))
	for _, f := range pr.Faces {
		vals, err := immichml.ParseEmbedding(f.Embedding, Dim)
		if err != nil {
			return nil, fmt.Errorf("faces: %w", err)
		}
		out = append(out, Detection{
			Box:       Box{X1: f.BoundingBox.X1, Y1: f.BoundingBox.Y1, X2: f.BoundingBox.X2, Y2: f.BoundingBox.Y2},
			Score:     f.Score,
			Embedding: Vec(vals).Normalize(),
		})
	}
	return out, nil
}

// ValidBase reports whether s parses as an absolute http(s) URL; full
// validation is immich.ValidateAPIURL at the settings layer.
func ValidBase(s string) bool {
	u, err := url.Parse(strings.TrimSpace(s))
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}
