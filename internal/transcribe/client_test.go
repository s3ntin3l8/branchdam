package transcribe

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

// fakeService answers like an OpenAI-compatible transcription server, from
// the hand-built fixtures in testdata (see testdata/README.md). It checks
// the multipart fields the contract requires and records the uploaded audio.
func fakeService(t *testing.T, gotAudio *string, gotLanguage *string) *httptest.Server {
	t.Helper()
	de, err := os.ReadFile("testdata/verbose_json_de.json")
	if err != nil {
		t.Fatal(err)
	}
	en, err := os.ReadFile("testdata/verbose_json_en.json")
	if err != nil {
		t.Fatal(err)
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"data":[{"id":"Systran/faster-whisper-large-v3-turbo"}]}`)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/audio/transcriptions":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if r.FormValue("response_format") != "verbose_json" {
				http.Error(w, `{"detail":"response_format must be verbose_json"}`, http.StatusUnprocessableEntity)
				return
			}
			if r.FormValue("model") == "" {
				http.Error(w, `{"detail":"model is required"}`, http.StatusUnprocessableEntity)
				return
			}
			f, _, err := r.FormFile("file")
			if err != nil {
				http.Error(w, `{"detail":"file is required"}`, http.StatusUnprocessableEntity)
				return
			}
			defer func() { _ = f.Close() }()
			audio, err := io.ReadAll(f)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if gotAudio != nil {
				*gotAudio = string(audio)
			}
			lang := r.FormValue("language")
			if gotLanguage != nil {
				*gotLanguage = lang
			}
			w.Header().Set("Content-Type", "application/json")
			if lang == "de" {
				_, _ = w.Write(de)
				return
			}
			_, _ = w.Write(en)
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestTranscribeParsesVerboseJSON(t *testing.T) {
	var audio, language string
	srv := fakeService(t, &audio, &language)
	defer srv.Close()
	c := New(srv.URL)

	res, err := c.Transcribe(context.Background(), strings.NewReader("opus-bytes"), "clip.wav", "Systran/faster-whisper-large-v3-turbo", "de")
	if err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	if audio != "opus-bytes" || language != "de" {
		t.Fatalf("server saw audio %q language %q", audio, language)
	}
	if res.Language != "german" {
		t.Errorf("language = %q, want german", res.Language)
	}
	if len(res.Segments) != 2 {
		t.Fatalf("segments = %+v, want 2", res.Segments)
	}
	first := res.Segments[0]
	if first.StartMs != 0 || first.EndMs != 4120 {
		t.Errorf("first segment %d..%d, want 0..4120", first.StartMs, first.EndMs)
	}
	if !strings.Contains(first.Text, "Guten Tag") {
		t.Errorf("first segment text = %q", first.Text)
	}
	if res.Segments[1].StartMs != 4300 || res.Segments[1].EndMs != 8420 {
		t.Errorf("second segment = %+v", res.Segments[1])
	}
	if res.Text == "" {
		t.Error("whole text is empty")
	}
}

func TestTranscribeEnglishAndAutoDetect(t *testing.T) {
	var language string
	srv := fakeService(t, nil, &language)
	defer srv.Close()
	res, err := New(srv.URL).Transcribe(context.Background(), strings.NewReader("x"), "", "m", "")
	if err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	if language != "" {
		t.Errorf("language hint sent when empty: %q", language)
	}
	if res.Language != "english" || len(res.Segments) != 2 {
		t.Fatalf("result = %+v", res)
	}
	if !strings.Contains(res.Segments[1].Text, "harbor") {
		t.Errorf("second segment = %q", res.Segments[1].Text)
	}
}

func TestTranscribeEngineDown(t *testing.T) {
	srv := fakeService(t, nil, nil)
	url := srv.URL
	srv.Close()
	if _, err := New(url).Transcribe(context.Background(), strings.NewReader("x"), "a.wav", "m", ""); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}

	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "model loading", http.StatusServiceUnavailable)
	}))
	defer down.Close()
	if _, err := New(down.URL).Transcribe(context.Background(), strings.NewReader("x"), "a.wav", "m", ""); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("503 err = %v, want ErrUnavailable", err)
	}
}

func TestTranscribeBadRequestIsNotUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"detail":"unsupported audio"}`, http.StatusUnprocessableEntity)
	}))
	defer srv.Close()
	_, err := New(srv.URL).Transcribe(context.Background(), strings.NewReader("x"), "a.wav", "m", "")
	if err == nil || errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want a plain 422 error", err)
	}
	if !strings.Contains(err.Error(), "422") {
		t.Errorf("err = %v", err)
	}
}

// TestTranscribeRefusesRedirect is the SSRF guard: the engine may answer a
// redirect, but audio must never be sent to another host.
func TestTranscribeRefusesRedirect(t *testing.T) {
	var hits atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()

	_, err := New(redirect.URL).Transcribe(context.Background(), strings.NewReader("secret audio"), "a.wav", "m", "")
	if err == nil {
		t.Fatal("redirecting engine accepted")
	}
	if hits.Load() != 0 {
		t.Fatal("client followed a redirect to another host")
	}
}

func TestPing(t *testing.T) {
	srv := fakeService(t, nil, nil)
	defer srv.Close()
	if err := New(srv.URL).Ping(context.Background()); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	defer down.Close()
	if err := New(down.URL).Ping(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Ping down = %v", err)
	}
}

func TestParseVerboseWithoutSegments(t *testing.T) {
	res, err := ParseVerbose([]byte(`{"language":"german","duration":2.5,"text":"Hallo"}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Segments) != 1 || res.Segments[0].EndMs != 2500 || res.Segments[0].Text != "Hallo" {
		t.Fatalf("segments = %+v", res.Segments)
	}
}
