// Package transcribe is the HTTP client for a private, OpenAI-compatible
// speech-to-text engine (POST /v1/audio/transcriptions), such as
// speaches/faster-whisper, and the background worker that transcribes
// footage with it (worker.go). See docs/transcription.md.
//
// The client is pinned against the documented OpenAI `verbose_json`
// response shape (testdata/ holds one German and one English clip), so the
// engine behind `transcribe.url` can be swapped for another
// OpenAI-compatible server. The engine has no authentication and receives
// audio of the owner's footage, so the URL must point inside the
// deployment's private network (compose.yaml's `transcribe` profile).
package transcribe

import (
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

// DefaultModel is the multilingual Whisper model the compose profile
// serves: German and English, with automatic language detection.
const DefaultModel = "Systran/faster-whisper-large-v3-turbo"

// PingTimeout bounds the status endpoint's reachability check. It is
// deliberately short and fixed; it is not the transcription deadline.
const PingTimeout = 10 * time.Second

// Transcribe has no fixed client timeout: a CPU-only engine can run at
// roughly real time or slower, so the caller derives a per-call deadline
// from the clip's length (see the worker's transcribeTimeout). A fixed
// 30-minute timeout would make any clip the worker's maxDurationMin allows
// but the engine needs longer than 30 minutes for impossible to finish.

// maxResponseBytes caps a verbose_json body (a 2 h clip's segments are a
// few megabytes; anything past this is not a transcript).
const maxResponseBytes = 64 << 20

// ErrUnavailable wraps every failure to reach the service or a 5xx answer:
// the worker treats it as "engine down", records nothing and waits.
var ErrUnavailable = errors.New("transcription service unavailable")

// Client calls one OpenAI-compatible transcription service.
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
			// No fixed overall timeout: Transcribe's caller supplies a
			// deadline scaled to the clip. Ping bounds itself separately.
			Timeout: 0,
			// Audio must not follow a redirect off the configured host.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// Ping reports whether the service answers the OpenAI model listing. It is
// the status endpoint's cheap reachability check.
func (c *Client) Ping(ctx context.Context) error {
	pctx, cancel := context.WithTimeout(ctx, PingTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, c.base+"/v1/models", nil)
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
		return fmt.Errorf("%w: models status %d", ErrUnavailable, resp.StatusCode)
	}
	return nil
}

// Segment is one time-coded piece of a transcript. Times are milliseconds
// from the start of the audio.
type Segment struct {
	StartMs          int64
	EndMs            int64
	Text             string
	NoSpeechProb     *float64
	AvgLogprob       *float64
	CompressionRatio *float64
}

// Word is one spoken word with its own time span, in milliseconds from the
// start of the audio. The engine returns words only when asked for them
// (timestamp_granularities[]=word) and supports them.
type Word struct {
	StartMs int64
	EndMs   int64
	Word    string
}

// Result is one verbose_json answer: the detected (or forced) language, the
// whole text, its segments and, when requested and supported, its words.
type Result struct {
	Language string
	Text     string
	Segments []Segment
	Words    []Word
}

// verboseWord is one entry of the OpenAI `words` list.
type verboseWord struct {
	Word  string  `json:"word"`
	Start float64 `json:"start"`
	End   float64 `json:"end"`
}

// verboseResponse is the documented OpenAI verbose_json answer. Unknown
// fields (tokens, logprobs) are ignored. Words are the top-level list OpenAI
// returns for timestamp_granularities[]=word; some engines (faster-whisper
// servers) nest them in each segment instead, which is read as a fallback.
type verboseResponse struct {
	Task     string  `json:"task"`
	Language string  `json:"language"`
	Duration float64 `json:"duration"`
	Text     string  `json:"text"`
	Segments []struct {
		Start            float64       `json:"start"`
		End              float64       `json:"end"`
		Text             string        `json:"text"`
		Words            []verboseWord `json:"words"`
		NoSpeechProb     *float64      `json:"no_speech_prob"`
		AvgLogprob       *float64      `json:"avg_logprob"`
		CompressionRatio *float64      `json:"compression_ratio"`
	} `json:"segments"`
	Words []verboseWord `json:"words"`
}

// Transcribe uploads audio as a multipart file part and asks for a
// verbose_json transcript, hinting at language when it is set (empty lets
// the engine auto-detect). With words set it also asks for word timestamps
// (timestamp_granularities[]=word next to segment); an engine without
// support may answer without words. With speechFilter set it asks the
// engine to skip non-speech via vad_filter=true. A transport error or 5xx
// wraps ErrUnavailable; a 4xx is a plain error.
func (c *Client) Transcribe(ctx context.Context, audio io.Reader, filename, model, language string, words, speechFilter bool) (Result, error) {
	if filename == "" {
		filename = "audio.wav"
	}
	// Stream the multipart body through a pipe: a two-hour WAV is hundreds
	// of megabytes and must not be buffered in memory.
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		_ = pw.CloseWithError(writeMultipart(mw, audio, filename, model, language, words, speechFilter))
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/v1/audio/transcriptions", pr)
	if err != nil {
		_ = pr.CloseWithError(err)
		return Result{}, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := c.http.Do(req)
	if err != nil {
		_ = pr.CloseWithError(err)
		return Result{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return Result{}, fmt.Errorf("%w: read response: %v", ErrUnavailable, err)
	}
	if resp.StatusCode >= 500 {
		return Result{}, fmt.Errorf("%w: transcribe status %d", ErrUnavailable, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return Result{}, fmt.Errorf("transcribe status %d: %s", resp.StatusCode, truncate(raw, 200))
	}
	return ParseVerbose(raw)
}

// writeMultipart writes the request body: model, response_format and the
// optional language hint, word granularities and VAD flag, then audio.
func writeMultipart(mw *multipart.Writer, audio io.Reader, filename, model, language string, words, speechFilter bool) error {
	if err := mw.WriteField("model", model); err != nil {
		return err
	}
	if err := mw.WriteField("response_format", "verbose_json"); err != nil {
		return err
	}
	if language = strings.TrimSpace(language); language != "" {
		if err := mw.WriteField("language", language); err != nil {
			return err
		}
	}
	if words {
		for _, g := range []string{"word", "segment"} {
			if err := mw.WriteField("timestamp_granularities[]", g); err != nil {
				return err
			}
		}
	}
	if speechFilter {
		if err := mw.WriteField("vad_filter", "true"); err != nil {
			return err
		}
	}
	part, err := mw.CreateFormFile("file", filename)
	if err != nil {
		return err
	}
	if _, err := io.Copy(part, audio); err != nil {
		return err
	}
	return mw.Close()
}

// ParseVerbose decodes a verbose_json body into a Result: segments in
// milliseconds, empty segments and words dropped. An answer with text but no segments
// (some engines omit them for very short audio) becomes one segment over the
// reported duration, so the text is still searchable.
func ParseVerbose(raw []byte) (Result, error) {
	var v verboseResponse
	if err := json.Unmarshal(raw, &v); err != nil {
		return Result{}, fmt.Errorf("decode verbose_json: %w", err)
	}
	res := Result{Language: strings.ToLower(strings.TrimSpace(v.Language)), Text: strings.TrimSpace(v.Text)}
	var nested []verboseWord
	for _, s := range v.Segments {
		nested = append(nested, s.Words...)
		text := strings.TrimSpace(s.Text)
		if text == "" {
			continue
		}
		start := ms(s.Start)
		end := ms(s.End)
		if end < start {
			end = start
		}
		res.Segments = append(res.Segments, Segment{
			StartMs: start, EndMs: end, Text: text,
			NoSpeechProb: s.NoSpeechProb, AvgLogprob: s.AvgLogprob, CompressionRatio: s.CompressionRatio,
		})
	}
	wl := v.Words
	if len(wl) == 0 {
		wl = nested
	}
	for _, w := range wl {
		word := strings.TrimSpace(w.Word)
		if word == "" {
			continue
		}
		start := ms(w.Start)
		end := ms(w.End)
		if end < start {
			end = start
		}
		res.Words = append(res.Words, Word{StartMs: start, EndMs: end, Word: word})
	}
	if len(res.Segments) == 0 && res.Text != "" {
		res.Segments = []Segment{{StartMs: 0, EndMs: ms(v.Duration), Text: res.Text}}
	}
	if res.Text == "" && len(res.Segments) > 0 {
		parts := make([]string, len(res.Segments))
		for i, s := range res.Segments {
			parts[i] = s.Text
		}
		res.Text = strings.Join(parts, " ")
	}
	return res, nil
}

// ms converts seconds to whole milliseconds.
func ms(seconds float64) int64 {
	if seconds <= 0 {
		return 0
	}
	return int64(math.Round(seconds * 1000))
}

func truncate(b []byte, n int) string {
	if len(b) > n {
		return string(b[:n]) + "..."
	}
	return string(b)
}
