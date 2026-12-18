// Package llm is the opt-in server-side language model client: one
// OpenAI-compatible chat-completions endpoint (Ollama, llama.cpp server,
// vLLM, or a hosted API), disabled by default. See docs/llm.md for the
// owner decisions it implements: what may be sent, the output contract and
// the settings group.
//
//	POST {base}/v1/chat/completions  {"model":M,"messages":[...],"stream":false,"max_tokens":N}
//	  (max_tokens is optional: omitted unless the caller sets a limit)
//	  200: {"choices":[{"message":{"role":"assistant","content":"..."},"finish_reason":"stop"}]}
//	GET  {base}/v1/models            (health check, model list)
//
// The client follows internal/immichml's conventions: a per-call timeout,
// no redirects (a request must not follow a redirect off the configured
// host), ErrUnavailable when the endpoint cannot be reached, and a bearer
// key only when one is configured.
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/config"
)

// RequestTimeout bounds one chat-completions call. A local CPU-only model
// can take minutes for a long prompt, and time spent waiting in a queueing
// proxy counts towards it.
const RequestTimeout = 15 * time.Minute

// PingTimeout bounds the health check the background worker runs. Listing
// models can take a while when the server is loading one.
const PingTimeout = 15 * time.Second

// HandlerPingTimeout bounds a health check an HTTP handler waits for, which
// must answer inside the server's write timeout (15 s by default).
const HandlerPingTimeout = 10 * time.Second

// maxResponseBytes caps a chat-completions body.
const maxResponseBytes = 4 << 20

// ErrUnavailable wraps every failure to reach the endpoint, a 5xx answer and
// an answer that says the endpoint itself is unusable (bad key, unknown
// model, rate limit, redirect): the worker records nothing for the node and
// waits, so fixing the setting re-queues nothing by hand.
var ErrUnavailable = errors.New("llm endpoint unavailable")

// ErrRejected marks the ErrUnavailable answers that say the endpoint
// refuses this server whatever the request (a redirect, 401, 403, 404 for
// an unknown model, 429 rate limit), as opposed to a transport error,
// timeout or 5xx a single oversized request can cause. Such an error wraps
// both sentinels.
var ErrRejected = errors.New("llm endpoint rejected the request")

// ErrTruncated means the model hit the answer limit (finish_reason "length")
// before it finished. The endpoint answered, so it is not ErrUnavailable: the
// failure belongs to this request.
var ErrTruncated = errors.New("llm answer truncated")

// ErrBusy marks the ErrUnavailable answers that say the endpoint cannot serve
// anything right now, whatever the request: a 503 with a Retry-After header
// (a queueing proxy shedding load) or an error text saying the model was
// unloaded or could not be loaded (LM Studio swapping models). Such an error
// wraps both sentinels. A 503 without Retry-After keeps being a plain
// ErrUnavailable.
var ErrBusy = errors.New("llm endpoint busy")

// Config is the live LLM configuration (settings group "LLM").
type Config struct {
	Enabled          bool
	BaseURL          string
	Model            string
	APIKey           string
	SummariesEnabled bool
	// SummaryConcurrency is how many transcripts the summary worker sends
	// at once (1-8; below 1 means 1).
	SummaryConcurrency int
}

// FromConfig reads the LLM settings out of the effective config (nil gives
// the zero, disabled Config).
func FromConfig(c *config.Config) Config {
	if c == nil {
		return Config{}
	}
	return Config{
		Enabled: c.LLM.Enabled, BaseURL: c.LLM.BaseURL, Model: c.LLM.Model,
		APIKey: c.LLM.APIKey, SummariesEnabled: c.LLM.Summaries.Enabled,
		SummaryConcurrency: c.LLM.Summaries.Concurrency,
	}
}

// Usable reports whether the integration is on and has an endpoint and a
// model.
func (c Config) Usable() bool {
	return c.Enabled && strings.TrimSpace(c.BaseURL) != "" && strings.TrimSpace(c.Model) != ""
}

// SummariesUsable reports whether transcript summaries may run: both
// llm.enabled and llm.summaries.enabled are on and the endpoint is set.
func (c Config) SummariesUsable() bool {
	return c.Usable() && c.SummariesEnabled
}

// Message is one chat message.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Client calls one OpenAI-compatible chat-completions endpoint.
type Client struct {
	base   string
	apiKey string
	http   *http.Client
}

// New returns a client for the server at baseURL (validated by the settings
// registry). A trailing "/v1" is accepted and not doubled.
func New(baseURL, apiKey string) *Client {
	return &Client{
		base:   normalizeBase(baseURL),
		apiKey: strings.TrimSpace(apiKey),
		http: &http.Client{
			Timeout: RequestTimeout,
			// Transcript text must not follow a redirect off the
			// configured host.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

func normalizeBase(raw string) string {
	b := strings.TrimRight(strings.TrimSpace(raw), "/")
	b = strings.TrimSuffix(b, "/v1")
	return b
}

func (c *Client) newRequest(ctx context.Context, method, path string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return nil, err
	}
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	return req, nil
}

// Ping is the health check: GET /v1/models must answer 200.
func (c *Client) Ping(ctx context.Context) error {
	pctx, cancel := context.WithTimeout(ctx, PingTimeout)
	defer cancel()
	req, err := c.newRequest(pctx, http.MethodGet, "/v1/models", nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: models status %d", ErrUnavailable, resp.StatusCode)
	}
	return nil
}

// maxModelsBytes caps a /v1/models body.
const maxModelsBytes = 1 << 20

// ListModels returns the model ids the endpoint offers (GET /v1/models,
// OpenAI shape {"data":[{"id":"..."}]}), sorted, de-duplicated, empty ids
// dropped. Failures map like Chat (minus its LM Studio swap-text ErrBusy arm): transport errors, redirects, 401/403/404/
// 429 and 5xx wrap ErrUnavailable (a 503 with Retry-After also ErrBusy);
// any other non-200 or an undecodable body is a plain error.
func (c *Client) ListModels(ctx context.Context) ([]string, error) {
	pctx, cancel := context.WithTimeout(ctx, PingTimeout)
	defer cancel()
	req, err := c.newRequest(pctx, http.MethodGet, "/v1/models", nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxModelsBytes))
	if err != nil {
		return nil, fmt.Errorf("%w: read response: %v", ErrUnavailable, err)
	}
	switch {
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return nil, fmt.Errorf("%w: %w: redirect refused (status %d)", ErrUnavailable, ErrRejected, resp.StatusCode)
	case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusForbidden,
		resp.StatusCode == http.StatusNotFound, resp.StatusCode == http.StatusTooManyRequests:
		return nil, fmt.Errorf("%w: %w: models status %d", ErrUnavailable, ErrRejected, resp.StatusCode)
	case resp.StatusCode == http.StatusServiceUnavailable && resp.Header.Get("Retry-After") != "":
		return nil, fmt.Errorf("%w: %w: models status %d (retry after %s)", ErrUnavailable, ErrBusy, resp.StatusCode,
			truncate([]byte(resp.Header.Get("Retry-After")), 40))
	case resp.StatusCode >= 500:
		return nil, fmt.Errorf("%w: models status %d", ErrUnavailable, resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("models status %d", resp.StatusCode)
	}
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("decode models response: %w", err)
	}
	seen := map[string]bool{}
	ids := []string{}
	for _, m := range out.Data {
		id := strings.TrimSpace(m.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, nil
}

type chatRequest struct {
	Model       string    `json:"model"`
	Messages    []Message `json:"messages"`
	Temperature float64   `json:"temperature"`
	Stream      bool      `json:"stream"`
	// MaxTokens caps the answer length; zero omits the field.
	MaxTokens int `json:"max_tokens,omitempty"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
}

// Chat posts messages to /v1/chat/completions and returns the first
// choice's content. A transport error, a timeout, a 5xx, a redirect or an
// endpoint-level 4xx (401, 403, 404, 429) wraps ErrUnavailable, the last two
// kinds also ErrRejected. A 503 with Retry-After and an answer whose error
// text says the model was unloaded or failed to load wrap ErrUnavailable and
// ErrBusy. Any other 4xx (the request is at fault) is a plain
// error. maxTokens caps the answer length (zero sends no limit); an answer
// the model cut off at that limit returns ErrTruncated, not the partial
// content.
func (c *Client) Chat(ctx context.Context, model string, messages []Message, maxTokens int) (string, error) {
	body, err := json.Marshal(chatRequest{Model: model, Messages: messages, Temperature: 0.2, MaxTokens: maxTokens})
	if err != nil {
		return "", err
	}
	req, err := c.newRequest(ctx, http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return "", fmt.Errorf("%w: read response: %v", ErrUnavailable, err)
	}
	switch {
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return "", fmt.Errorf("%w: %w: redirect refused (status %d)", ErrUnavailable, ErrRejected, resp.StatusCode)
	case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusForbidden,
		resp.StatusCode == http.StatusNotFound, resp.StatusCode == http.StatusTooManyRequests:
		return "", fmt.Errorf("%w: %w: chat status %d", ErrUnavailable, ErrRejected, resp.StatusCode)
	case resp.StatusCode == http.StatusServiceUnavailable && resp.Header.Get("Retry-After") != "":
		return "", fmt.Errorf("%w: %w: chat status %d (retry after %s)", ErrUnavailable, ErrBusy, resp.StatusCode,
			truncate([]byte(resp.Header.Get("Retry-After")), 40))
	case resp.StatusCode != http.StatusOK && modelSwapText(errorText(raw)):
		return "", fmt.Errorf("%w: %w: chat status %d: %s", ErrUnavailable, ErrBusy, resp.StatusCode,
			truncate([]byte(errorText(raw)), 200))
	case resp.StatusCode >= 500:
		return "", fmt.Errorf("%w: chat status %d", ErrUnavailable, resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return "", fmt.Errorf("chat status %d: %s", resp.StatusCode, truncate(raw, 200))
	}
	var out chatResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", fmt.Errorf("decode chat response: %w", err)
	}
	if len(out.Choices) == 0 {
		return "", errors.New("chat response has no choices")
	}
	if r := out.Choices[0].FinishReason; r == "length" {
		return "", fmt.Errorf("%w: finish_reason %q", ErrTruncated, r)
	}
	return out.Choices[0].Message.Content, nil
}

// errorText extracts the error message of a non-200 body: LM Studio sends
// {"error":"text"}, OpenAI {"error":{"message":"text"}}. Only that field is
// read, never the rest of the body.
func errorText(raw []byte) string {
	var body struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(raw, &body) != nil || len(body.Error) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(body.Error, &text) == nil {
		return text
	}
	var obj struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(body.Error, &obj) == nil {
		return obj.Message
	}
	return ""
}

// modelSwapText reports whether an error text says the model was unloaded or
// could not be loaded (LM Studio).
func modelSwapText(text string) bool {
	t := strings.ToLower(text)
	for _, m := range []string{"model unloaded", "failed to load model", "model has not started loading"} {
		if strings.Contains(t, m) {
			return true
		}
	}
	return false
}

// DecodeJSON decodes a model reply that should be one JSON object into v.
// It tolerates a reply wrapped in a Markdown code fence (```json ... ```)
// or surrounded by prose, by falling back to the outermost {...}; anything
// else is an error.
func DecodeJSON(content string, v any) error {
	s := strings.TrimSpace(content)
	if strings.HasPrefix(s, "```") {
		s = strings.TrimPrefix(s, "```")
		if nl := strings.IndexByte(s, '\n'); nl >= 0 {
			s = s[nl+1:]
		} else {
			s = strings.TrimPrefix(s, "json")
		}
		s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "```"))
	}
	if err := json.Unmarshal([]byte(s), v); err == nil {
		return nil
	}
	start, end := strings.IndexByte(s, '{'), strings.LastIndexByte(s, '}')
	if start >= 0 && end > start {
		if err := json.Unmarshal([]byte(s[start:end+1]), v); err == nil {
			return nil
		}
	}
	return fmt.Errorf("reply is not a JSON object: %s", truncate([]byte(content), 120))
}

// Host returns the host[:port] of baseURL, or "" when it does not parse.
func Host(baseURL string) string {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return ""
	}
	return u.Host
}

// IsPrivateURL reports whether baseURL points at a private network: a
// loopback, RFC 1918 or IPv6 ULA address, localhost, or a single-label,
// .local or .internal host name (a compose service name such as "ollama").
// It never resolves DNS. Settings shows a warning when it is false: the
// transcript text then leaves the owner's network.
func IsPrivateURL(baseURL string) bool {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || u.Host == "" {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return false
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		return addr.IsLoopback() || addr.IsPrivate()
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	if !strings.Contains(host, ".") {
		return true
	}
	return strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal")
}

func truncate(b []byte, n int) string {
	if len(b) > n {
		return string(b[:n]) + "..."
	}
	return string(b)
}
