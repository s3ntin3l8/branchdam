// Package llm is the opt-in server-side language model client: one
// OpenAI-compatible chat-completions endpoint (Ollama, llama.cpp server,
// vLLM, or a hosted API), disabled by default. See docs/llm.md for the
// owner decisions it implements: what may be sent, the output contract and
// the settings group.
//
//	POST {base}/v1/chat/completions  {"model":M,"messages":[...],"stream":false}
//	  200: {"choices":[{"message":{"role":"assistant","content":"..."}}]}
//	GET  {base}/v1/models            (health check)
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
	"strings"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/config"
)

// RequestTimeout bounds one chat-completions call. A local CPU-only model
// can take minutes for a long prompt.
const RequestTimeout = 5 * time.Minute

// PingTimeout bounds the health check.
const PingTimeout = 10 * time.Second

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

// Config is the live LLM configuration (settings group "LLM").
type Config struct {
	Enabled          bool
	BaseURL          string
	Model            string
	APIKey           string
	SummariesEnabled bool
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

type chatRequest struct {
	Model       string    `json:"model"`
	Messages    []Message `json:"messages"`
	Temperature float64   `json:"temperature"`
	Stream      bool      `json:"stream"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
}

// Chat posts messages to /v1/chat/completions and returns the first
// choice's content. A transport error, a timeout, a 5xx, a redirect or an
// endpoint-level 4xx (401, 403, 404, 429) wraps ErrUnavailable, the last two
// kinds also ErrRejected; any other 4xx (the request is at fault) is a plain
// error.
func (c *Client) Chat(ctx context.Context, model string, messages []Message) (string, error) {
	body, err := json.Marshal(chatRequest{Model: model, Messages: messages, Temperature: 0.2})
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
	return out.Choices[0].Message.Content, nil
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
