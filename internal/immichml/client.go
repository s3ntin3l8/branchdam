// Package immichml is the HTTP client for Immich's machine-learning service
// (immich-machine-learning), shared by face recognition (internal/faces) and
// smart search (internal/smartsearch). Its API is internal to Immich and
// unversioned, so the request and response shapes are pinned against
// responses recorded from the image tag in compose.yaml (testdata/):
//
//	POST /predict  multipart: entries=<JSON>, then an image file part or a text field
//	  faces: entries {"facial-recognition":{"detection":{...},"recognition":{...}}} + image
//	  CLIP image: entries {"clip":{"visual":{"modelName":M}}} + image
//	    200: {"clip":"[f,f,...]","imageHeight":H,"imageWidth":W}
//	  CLIP text: entries {"clip":{"textual":{"modelName":M}}} + text
//	    200: {"clip":"[f,f,...]"}
//	  A misspelt key inside entries is a 422.
//	GET /ping  -> "pong"
//
// Embeddings arrive as a JSON array inside a string (the orjson dump of a
// float32 array). The service has no authentication and receives footage,
// so the URL must point inside the deployment's network.
package immichml

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"strings"
	"time"
)

// RequestTimeout bounds one /predict call. A CPU-only service loading its
// model on first use can take tens of seconds.
const RequestTimeout = 2 * time.Minute

// ErrUnavailable wraps every failure to reach the service or a 5xx answer:
// workers treat it as "engine down", record nothing and wait.
var ErrUnavailable = errors.New("machine-learning service unavailable")

// Client calls one immich-machine-learning service.
type Client struct {
	base string
	http *http.Client
}

// New returns a client for the service at baseURL (validated by the caller
// with immich.ValidateAPIURL).
func New(baseURL string) *Client {
	return &Client{
		base: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		http: &http.Client{
			Timeout: RequestTimeout,
			// Frames must not follow a redirect off the configured host.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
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

// Input is one /predict request body besides entries: an image file part
// (Image) or a text field (Text, sent when Image is nil).
type Input struct {
	Image []byte
	Text  string
}

// Predict posts entries plus in to /predict and returns the raw 200 body.
// A transport error or 5xx wraps ErrUnavailable; a 4xx is a plain error
// (the request is at fault, not the service).
func (c *Client) Predict(ctx context.Context, entries any, in Input) ([]byte, error) {
	ej, err := json.Marshal(entries)
	if err != nil {
		return nil, err
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if err := mw.WriteField("entries", string(ej)); err != nil {
		return nil, err
	}
	if in.Image != nil {
		part, err := mw.CreateFormFile("image", "frame.jpg")
		if err != nil {
			return nil, err
		}
		if _, err := part.Write(in.Image); err != nil {
			return nil, err
		}
	} else if err := mw.WriteField("text", in.Text); err != nil {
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
		return nil, fmt.Errorf("predict status %d: %s", resp.StatusCode, truncate(raw, 200))
	}
	return raw, nil
}

// ParseEmbedding decodes an embedding string (a JSON array inside a JSON
// string) and checks its length when dim > 0.
func ParseEmbedding(s string, dim int) ([]float32, error) {
	var vals []float32
	if err := json.Unmarshal([]byte(s), &vals); err != nil {
		return nil, fmt.Errorf("decode embedding: %w", err)
	}
	if len(vals) == 0 || (dim > 0 && len(vals) != dim) {
		return nil, fmt.Errorf("embedding has %d values, want %d", len(vals), dim)
	}
	return vals, nil
}

// Normalize returns v scaled to unit length (a zero vector stays zero).
func Normalize(v []float32) []float32 {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	out := make([]float32, len(v))
	if sum == 0 {
		return out
	}
	inv := 1 / math.Sqrt(sum)
	for i, x := range v {
		out[i] = float32(float64(x) * inv)
	}
	return out
}

func truncate(b []byte, n int) string {
	if len(b) > n {
		return string(b[:n]) + "..."
	}
	return string(b)
}
