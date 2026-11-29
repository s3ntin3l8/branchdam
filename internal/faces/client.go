package faces

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Client calls an immich-machine-learning service. Its API is internal to
// Immich and unversioned, so the request and response shapes here are
// pinned against a recorded response (testdata/predict.json) from the image
// tag in compose.yaml:
//
//	POST /predict  multipart: entries=<JSON>, image=<jpeg>
//	  entries: {"facial-recognition":{"detection":{"modelName":M,"options":{"minScore":S}},
//	                                  "recognition":{"modelName":M}}}
//	  200: {"facial-recognition":[{"boundingBox":{"x1","y1","x2","y2"},"score":F,
//	                               "embedding":"[f,f,...]"}],"imageWidth":W,"imageHeight":H}
//	GET /ping  -> "pong"
//
// The service has no authentication. Frames sent to it are footage, so the
// URL must point inside the deployment's network (docs/people.md).
type Client struct {
	base     string
	model    string
	minScore float64
	http     *http.Client
}

// RequestTimeout bounds one /predict call. A CPU-only service loading its
// model on first use can take tens of seconds.
const RequestTimeout = 2 * time.Minute

// NewClient returns a client for the service at baseURL (validated by the
// caller with immich.ValidateAPIURL).
func NewClient(baseURL, model string, minScore float64) *Client {
	return &Client{
		base:     strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		model:    model,
		minScore: minScore,
		http: &http.Client{
			Timeout: RequestTimeout,
			// Frames must not follow a redirect off the configured host.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// ErrUnavailable wraps every failure to reach the service or a 5xx answer:
// the worker treats it as "engine down", records nothing and waits.
var ErrUnavailable = errors.New("faces: machine-learning service unavailable")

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
func (c *Client) Ping(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/ping", nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<10))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: ping status %d", ErrUnavailable, resp.StatusCode)
	}
	return nil
}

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
	entries, err := json.Marshal(map[string]any{
		"facial-recognition": map[string]any{
			"detection": map[string]any{
				"modelName": c.model,
				"options":   map[string]any{"minScore": c.minScore},
			},
			"recognition": map[string]any{"modelName": c.model},
		},
	})
	if err != nil {
		return nil, err
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if err := mw.WriteField("entries", string(entries)); err != nil {
		return nil, err
	}
	part, err := mw.CreateFormFile("image", "frame.jpg")
	if err != nil {
		return nil, err
	}
	if _, err := part.Write(jpeg); err != nil {
		return nil, err
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/predict", &body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, fmt.Errorf("%w: read response: %v", ErrUnavailable, err)
	}
	if resp.StatusCode >= 500 {
		return nil, fmt.Errorf("%w: predict status %d", ErrUnavailable, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("faces: predict status %d: %s", resp.StatusCode, truncate(raw, 200))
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
		// The embedding is the orjson dump of a float32 array, i.e. a
		// JSON array inside a string.
		var vals []float32
		if err := json.Unmarshal([]byte(f.Embedding), &vals); err != nil {
			return nil, fmt.Errorf("faces: decode embedding: %w", err)
		}
		if len(vals) != Dim {
			return nil, fmt.Errorf("faces: embedding has %d values, want %d", len(vals), Dim)
		}
		out = append(out, Detection{
			Box:       Box{X1: f.BoundingBox.X1, Y1: f.BoundingBox.Y1, X2: f.BoundingBox.X2, Y2: f.BoundingBox.Y2},
			Score:     f.Score,
			Embedding: Vec(vals).Normalize(),
		})
	}
	return out, nil
}

func truncate(b []byte, n int) string {
	if len(b) > n {
		return string(b[:n]) + "..."
	}
	return string(b)
}

// ValidBase reports whether s parses as an absolute http(s) URL; full
// validation is immich.ValidateAPIURL at the settings layer.
func ValidBase(s string) bool {
	u, err := url.Parse(strings.TrimSpace(s))
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}
