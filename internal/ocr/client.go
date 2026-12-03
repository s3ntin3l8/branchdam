// Package ocr is the HTTP client for a private PaddleOCR serving endpoint
// (PaddleX basic serving: POST /ocr) and the background worker that reads
// slates, signs and on-screen text with it (worker.go). See docs/ocr.md.
//
// The client is pinned against PaddleX's documented OCR response shape
// (`result.ocrResults[].prunedResult.rec_texts` / `rec_scores`; testdata/
// holds one German and one English answer), so the engine behind `ocr.url`
// can be swapped for another PaddleX-compatible server. The engine has no
// authentication and receives frames of the owner's footage, so the URL
// must point inside the deployment's private network (compose.yaml's `ocr`
// profile).
package ocr

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// PingTimeout bounds the status endpoint's reachability check. It is
// deliberately short and fixed; it is not the recognition deadline.
const PingTimeout = 10 * time.Second

// maxResponseBytes caps an OCR body. One sampled frame's lines are a few
// kilobytes; anything past this is not an answer.
const maxResponseBytes = 16 << 20

// maxImageBytes caps one sampled frame sent for recognition. The worker
// scales frames to 1920 px, so a JPEG is far below this.
const maxImageBytes = 16 << 20

// ErrUnavailable wraps every failure to reach the service or a 5xx answer:
// the worker treats it as "engine down", records nothing and waits.
var ErrUnavailable = errors.New("ocr service unavailable")

// Client calls one PaddleOCR serving endpoint.
type Client struct {
	base string
	http *http.Client
}

// New returns a client for the service at baseURL. The caller validates the
// URL with immich.ValidateAPIURL (the settings registry does), and the
// client never follows a redirect off that host.
func New(baseURL string) *Client {
	return &Client{
		base: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		http: &http.Client{
			// Recognition is bounded per call by the worker's context.
			Timeout: 0,
			// Frames must not follow a redirect off the configured host.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// Ping reports whether the service answers its health endpoint. It is the
// status endpoint's cheap reachability check.
func (c *Client) Ping(ctx context.Context) error {
	pctx, cancel := context.WithTimeout(ctx, PingTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, c.base+"/health", nil)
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
		return fmt.Errorf("%w: health status %d", ErrUnavailable, resp.StatusCode)
	}
	return nil
}

// Line is one recognised piece of text and its confidence (0..1).
type Line struct {
	Text       string
	Confidence float64
}

// recognizeRequest is PaddleX's POST /ocr body. fileType 1 tells the server
// the base64 payload is an image (it cannot infer a type from base64), and
// visualize false keeps the result images out of the answer.
type recognizeRequest struct {
	File      string `json:"file"`
	FileType  int    `json:"fileType"`
	Visualize bool   `json:"visualize"`
}

// ocrResponse is PaddleX's documented answer. Unknown fields (polys, boxes,
// det params, data info) are ignored.
type ocrResponse struct {
	LogID     string `json:"logId"`
	ErrorCode int    `json:"errorCode"`
	ErrorMsg  string `json:"errorMsg"`
	Result    struct {
		OCRResults []struct {
			PrunedResult struct {
				RecTexts  []string  `json:"rec_texts"`
				RecScores []float64 `json:"rec_scores"`
			} `json:"prunedResult"`
		} `json:"ocrResults"`
	} `json:"result"`
}

// Recognize sends one JPEG frame and returns the recognised lines. A
// transport error or 5xx wraps ErrUnavailable; a 4xx or a non-zero error
// code in a 200 answer is a plain error (the request or the frame is at
// fault).
func (c *Client) Recognize(ctx context.Context, jpeg []byte) ([]Line, error) {
	if len(jpeg) == 0 {
		return nil, errors.New("ocr: empty frame")
	}
	if len(jpeg) > maxImageBytes {
		return nil, fmt.Errorf("ocr: frame is %d bytes, above the %d-byte limit", len(jpeg), maxImageBytes)
	}
	body, err := json.Marshal(recognizeRequest{
		File:     base64.StdEncoding.EncodeToString(jpeg),
		FileType: 1,
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/ocr", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("%w: read response: %v", ErrUnavailable, err)
	}
	if resp.StatusCode >= 500 {
		return nil, fmt.Errorf("%w: ocr status %d", ErrUnavailable, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ocr status %d: %s", resp.StatusCode, truncate(raw, 200))
	}
	return ParseResponse(raw)
}

// ParseResponse decodes a PaddleX /ocr answer into lines. Empty texts are
// dropped; a missing score is kept as 0 so the worker's threshold decides.
func ParseResponse(raw []byte) ([]Line, error) {
	var v ocrResponse
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, fmt.Errorf("decode ocr response: %w", err)
	}
	if v.ErrorCode != 0 {
		return nil, fmt.Errorf("ocr error %d: %s", v.ErrorCode, strings.TrimSpace(v.ErrorMsg))
	}
	var out []Line
	for _, page := range v.Result.OCRResults {
		for i, text := range page.PrunedResult.RecTexts {
			text = strings.TrimSpace(text)
			if text == "" {
				continue
			}
			confidence := 0.0
			if i < len(page.PrunedResult.RecScores) {
				confidence = page.PrunedResult.RecScores[i]
			}
			if confidence < 0 {
				confidence = 0
			}
			if confidence > 1 {
				confidence = 1
			}
			out = append(out, Line{Text: text, Confidence: confidence})
		}
	}
	return out, nil
}

func truncate(b []byte, n int) string {
	if len(b) > n {
		return string(b[:n]) + "..."
	}
	return string(b)
}
