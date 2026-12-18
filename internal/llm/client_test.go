package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// chatFixture is a reply hand-built from the documented OpenAI
// chat-completions response schema.
func chatFixture(content string) string {
	raw, _ := json.Marshal(map[string]any{
		"id":      "chatcmpl-1",
		"object":  "chat.completion",
		"created": 1700000000,
		"model":   "qwen2.5:7b",
		"choices": []any{map[string]any{
			"index":         0,
			"message":       map[string]any{"role": "assistant", "content": content},
			"finish_reason": "stop",
		}},
		"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
	})
	return string(raw)
}

func TestChatNormalReply(t *testing.T) {
	var gotAuth, gotPath string
	var gotBody chatRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		_, _ = io.WriteString(w, chatFixture(`{"summary":"Hallo"}`))
	}))
	defer srv.Close()

	// A trailing /v1 in the configured base is not doubled.
	c := New(srv.URL+"/v1/", "sk-test")
	got, err := c.Chat(context.Background(), "qwen2.5:7b", []Message{{Role: "user", Content: "hi"}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got != `{"summary":"Hallo"}` {
		t.Errorf("content = %q", got)
	}
	if gotPath != "/v1/chat/completions" {
		t.Errorf("path = %q", gotPath)
	}
	if gotAuth != "Bearer sk-test" {
		t.Errorf("Authorization = %q", gotAuth)
	}
	if gotBody.Model != "qwen2.5:7b" || gotBody.Stream || len(gotBody.Messages) != 1 {
		t.Errorf("request body = %+v", gotBody)
	}
}

func TestChatNoKeyNoAuthorizationHeader(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h := r.Header.Get("Authorization"); h != "" {
			t.Errorf("Authorization = %q, want none", h)
		}
		_, _ = io.WriteString(w, chatFixture("ok"))
	}))
	defer srv.Close()
	if _, err := New(srv.URL, "").Chat(context.Background(), "m", nil, 0); err != nil {
		t.Fatal(err)
	}
}

func TestChatFencedJSONReply(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, chatFixture("```json\n{\"summary\":\"Zusammenfassung\",\"chapters\":[{\"startMs\":0,\"title\":\"Start\"}]}\n```"))
	}))
	defer srv.Close()
	content, err := New(srv.URL, "").Chat(context.Background(), "m", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Summary  string `json:"summary"`
		Chapters []struct {
			StartMs int64  `json:"startMs"`
			Title   string `json:"title"`
		} `json:"chapters"`
	}
	if err := DecodeJSON(content, &out); err != nil {
		t.Fatal(err)
	}
	if out.Summary != "Zusammenfassung" || len(out.Chapters) != 1 || out.Chapters[0].Title != "Start" {
		t.Errorf("decoded = %+v", out)
	}
}

func TestDecodeJSON(t *testing.T) {
	var v map[string]any
	for _, ok := range []string{
		`{"a":1}`,
		"```\n{\"a\":1}\n```",
		"```json {\"a\":1}```",
		"Here you go:\n{\"a\":1}\nThanks",
	} {
		if err := DecodeJSON(ok, &v); err != nil {
			t.Errorf("DecodeJSON(%q) = %v", ok, err)
		}
	}
	for _, bad := range []string{"", "no json here", "```\nnot json\n```", "{broken"} {
		if err := DecodeJSON(bad, &v); err == nil {
			t.Errorf("DecodeJSON(%q) = nil, want error", bad)
		}
	}
}

func TestChatUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	c := New(url, "")
	if _, err := c.Chat(context.Background(), "m", nil, 0); !errors.Is(err, ErrUnavailable) {
		t.Errorf("Chat err = %v, want ErrUnavailable", err)
	}
	if err := c.Ping(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Errorf("Ping err = %v, want ErrUnavailable", err)
	}
}

func TestChatRefusesRedirect(t *testing.T) {
	var followed bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		followed = true
		_, _ = io.WriteString(w, chatFixture("leaked"))
	}))
	defer target.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	_, err := New(srv.URL, "sk").Chat(context.Background(), "m", []Message{{Role: "user", Content: "secret transcript"}}, 0)
	if err == nil || !strings.Contains(err.Error(), "redirect") || !errors.Is(err, ErrRejected) {
		t.Errorf("err = %v, want a refused redirect", err)
	}
	if followed {
		t.Error("client followed the redirect")
	}
}

func TestChatStatusClasses(t *testing.T) {
	for _, tc := range []struct {
		status      int
		unavailable bool
		rejected    bool
	}{
		{http.StatusBadRequest, false, false},
		{http.StatusUnprocessableEntity, false, false},
		{http.StatusUnauthorized, true, true},
		{http.StatusNotFound, true, true},
		{http.StatusTooManyRequests, true, true},
		{http.StatusBadGateway, true, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
		}))
		_, err := New(srv.URL, "").Chat(context.Background(), "m", nil, 0)
		srv.Close()
		if err == nil || errors.Is(err, ErrUnavailable) != tc.unavailable || errors.Is(err, ErrRejected) != tc.rejected {
			t.Errorf("status %d: err = %v, want unavailable %v rejected %v", tc.status, err, tc.unavailable, tc.rejected)
		}
	}
}

func TestPing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, `{"object":"list","data":[]}`)
	}))
	defer srv.Close()
	if err := New(srv.URL, "").Ping(context.Background()); err != nil {
		t.Errorf("Ping = %v", err)
	}
}

func TestIsPrivateURL(t *testing.T) {
	for raw, want := range map[string]bool{
		"http://ollama:11434":            true,
		"http://127.0.0.1:11434":         true,
		"http://localhost:8080":          true,
		"http://[::1]:11434":             true,
		"http://10.0.0.5:8000":           true,
		"http://172.16.4.2":              true,
		"http://192.168.1.20:11434/v1":   true,
		"http://[fd00::12]:11434":        true,
		"http://gpu-box.local:8000":      true,
		"http://llm.internal":            true,
		"https://api.openai.com/v1":      false,
		"https://llm.example.com":        false,
		"http://8.8.8.8":                 false,
		"http://[2001:4860:4860::8888]/": false,
		"":                               false,
		"not a url":                      false,
	} {
		if got := IsPrivateURL(raw); got != want {
			t.Errorf("IsPrivateURL(%q) = %v, want %v", raw, got, want)
		}
	}
}

func TestConfigGates(t *testing.T) {
	c := Config{Enabled: true, BaseURL: "http://ollama:11434", Model: "m", SummariesEnabled: true}
	if !c.SummariesUsable() {
		t.Error("all on: SummariesUsable = false")
	}
	off := c
	off.Enabled = false
	if off.SummariesUsable() || off.Usable() {
		t.Error("llm.enabled off still usable")
	}
	off = c
	off.SummariesEnabled = false
	if off.SummariesUsable() {
		t.Error("llm.summaries.enabled off still usable")
	}
}

func TestChatBusyClasses(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		retryAfter string
		body       string
		busy       bool
		unavail    bool
	}{
		{"503 with Retry-After", 503, "30", "", true, true},
		{"503 with Retry-After date", 503, "Wed, 21 Oct 2026 07:28:00 GMT", "", true, true},
		{"503 without Retry-After", 503, "", "", false, true},
		{"500 with Retry-After", 500, "30", "", false, true},
		{"LM Studio model unloaded", 400, "", `{"error":"Model unloaded."}`, true, true},
		{"LM Studio failed to load", 400, "", `{"error":"Failed to load model \"x\". Error: out of memory"}`, true, true},
		{"LM Studio not started loading", 400, "", `{"error":"Model has not started loading"}`, true, true},
		{"OpenAI shape", 400, "", `{"error":{"message":"Model unloaded.","type":"x"}}`, true, true},
		{"5xx with swap text", 500, "", `{"error":"Failed to load model"}`, true, true},
		{"other 400", 400, "", `{"error":"context length exceeded"}`, false, false},
		{"400 without JSON", 400, "", `Model unloaded.`, false, false},
		{"swap words outside the error field", 400, "", `{"error":"bad request","detail":"Model unloaded"}`, false, false},
		{"plain 500", 500, "", `{"error":"boom"}`, false, true},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if tc.retryAfter != "" {
				w.Header().Set("Retry-After", tc.retryAfter)
			}
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, tc.body)
		}))
		_, err := New(srv.URL, "").Chat(context.Background(), "m", nil, 0)
		srv.Close()
		if err == nil || errors.Is(err, ErrBusy) != tc.busy || errors.Is(err, ErrUnavailable) != tc.unavail || errors.Is(err, ErrRejected) {
			t.Errorf("%s: err = %v, want busy %v unavailable %v, not rejected", tc.name, err, tc.busy, tc.unavail)
		}
	}
}

func modelsServer(t *testing.T, status int, retryAfter, body string, gotAuth *string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if gotAuth != nil {
			*gotAuth = r.Header.Get("Authorization")
		}
		if r.URL.Path != "/v1/models" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if retryAfter != "" {
			w.Header().Set("Retry-After", retryAfter)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestListModels(t *testing.T) {
	var auth string
	srv := modelsServer(t, 200, "", `{"object":"list","data":[{"id":"zeta"},{"id":"alpha"},{"id":""},{"id":"alpha"},{"id":"google/gemma"}]}`, &auth)
	got, err := New(srv.URL+"/v1", "sk-x").ListModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "alpha,google/gemma,zeta" {
		t.Errorf("models = %v", got)
	}
	if auth != "Bearer sk-x" {
		t.Errorf("Authorization = %q", auth)
	}
}

func TestListModelsEmpty(t *testing.T) {
	srv := modelsServer(t, 200, "", `{"data":[]}`, nil)
	got, err := New(srv.URL, "").ListModels(context.Background())
	if err != nil || got == nil || len(got) != 0 {
		t.Errorf("got %v, %v; want empty non-nil list", got, err)
	}
}

func TestListModelsMalformed(t *testing.T) {
	srv := modelsServer(t, 200, "", `not json`, nil)
	if _, err := New(srv.URL, "").ListModels(context.Background()); err == nil {
		t.Error("want error for a malformed body")
	}
}

func TestListModelsStatus(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		retryAfter string
		busy       bool
		unavail    bool
	}{
		{"400", 400, "", false, false},
		{"401", 401, "", false, true},
		{"500", 500, "", false, true},
		{"503 with Retry-After", 503, "30", true, true},
		{"503 without Retry-After", 503, "", false, true},
	} {
		srv := modelsServer(t, tc.status, tc.retryAfter, `{"data":[{"id":"m"}]}`, nil)
		_, err := New(srv.URL, "").ListModels(context.Background())
		if err == nil || errors.Is(err, ErrBusy) != tc.busy || errors.Is(err, ErrUnavailable) != tc.unavail {
			t.Errorf("%s: err = %v, want busy %v unavailable %v", tc.name, err, tc.busy, tc.unavail)
		}
	}
}

func TestListModelsUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	if _, err := New(url, "").ListModels(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Errorf("err = %v, want ErrUnavailable", err)
	}
}

func TestChatMaxTokens(t *testing.T) {
	for _, tc := range []struct {
		name string
		max  int
		want bool
	}{{"set", 4096, true}, {"zero omits the field", 0, false}} {
		var raw map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &raw)
			_, _ = io.WriteString(w, chatFixture("ok"))
		}))
		_, err := New(srv.URL, "").Chat(context.Background(), "m", nil, tc.max)
		srv.Close()
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		v, has := raw["max_tokens"]
		if has != tc.want || (tc.want && v != float64(tc.max)) {
			t.Errorf("%s: max_tokens = %v (present %v)", tc.name, v, has)
		}
	}
}

func TestChatFinishReasonLength(t *testing.T) {
	for _, tc := range []struct {
		reason    string
		truncated bool
	}{{"length", true}, {"stop", false}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, strings.Replace(chatFixture("partial"), `"finish_reason":"stop"`, `"finish_reason":"`+tc.reason+`"`, 1))
		}))
		got, err := New(srv.URL, "").Chat(context.Background(), "m", nil, 10)
		srv.Close()
		if errors.Is(err, ErrTruncated) != tc.truncated || errors.Is(err, ErrUnavailable) {
			t.Errorf("%s: err = %v", tc.reason, err)
		}
		if tc.truncated && got != "" {
			t.Errorf("truncated answer returned content %q", got)
		}
		if !tc.truncated && (err != nil || got != "partial") {
			t.Errorf("%s: got %q, %v", tc.reason, got, err)
		}
	}
}
