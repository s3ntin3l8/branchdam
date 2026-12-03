package ocr

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

// fakeService answers like a PaddleX basic-serving OCR endpoint, from the
// recorded fixtures in testdata (see testdata/README.md). It checks the
// JSON fields the contract requires and records the uploaded frame.
func fakeService(t *testing.T, fixture string, gotFrame *string) *httptest.Server {
	t.Helper()
	answer, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/health":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"logId":"x","errorCode":0,"errorMsg":"Healthy"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/ocr":
			var req struct {
				File      string `json:"file"`
				FileType  int    `json:"fileType"`
				Visualize *bool  `json:"visualize"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if req.FileType != 1 || req.Visualize == nil || *req.Visualize {
				http.Error(w, `{"errorCode":422,"errorMsg":"bad request"}`, http.StatusUnprocessableEntity)
				return
			}
			frame, err := base64.StdEncoding.DecodeString(req.File)
			if err != nil {
				http.Error(w, `{"errorCode":422,"errorMsg":"Invalid input file"}`, http.StatusUnprocessableEntity)
				return
			}
			if gotFrame != nil {
				*gotFrame = string(frame)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(answer)
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestRecognizeParsesGermanAndEnglish(t *testing.T) {
	cases := []struct {
		name    string
		fixture string
		first   string
		second  string
		minLen  int
	}{
		{name: "german", fixture: "testdata/ocr_de.json", first: "SZENE 12 TAKE 3", second: "AUSSENAUFNAHME HAFEN", minLen: 3},
		{name: "english", fixture: "testdata/ocr_en.json", first: "SCENE 4 TAKE 2", second: "HARBOR STREET COFFEE", minLen: 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var frame string
			srv := fakeService(t, tc.fixture, &frame)
			defer srv.Close()

			lines, err := New(srv.URL).Recognize(context.Background(), []byte("jpeg-bytes"))
			if err != nil {
				t.Fatalf("Recognize: %v", err)
			}
			if frame != "jpeg-bytes" {
				t.Fatalf("server saw frame %q", frame)
			}
			if len(lines) != tc.minLen {
				t.Fatalf("lines = %+v, want %d", lines, tc.minLen)
			}
			if lines[0].Text != tc.first {
				t.Errorf("first line = %q, want %q", lines[0].Text, tc.first)
			}
			if lines[1].Text != tc.second {
				t.Errorf("second line = %q, want %q", lines[1].Text, tc.second)
			}
			if lines[0].Confidence <= 0.9 || lines[0].Confidence > 1 {
				t.Errorf("confidence = %v, want a value in (0.9, 1]", lines[0].Confidence)
			}
		})
	}
}

func TestRecognizeEngineDown(t *testing.T) {
	srv := fakeService(t, "testdata/ocr_en.json", nil)
	url := srv.URL
	srv.Close()
	if _, err := New(url).Recognize(context.Background(), []byte("x")); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}

	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "model loading", http.StatusServiceUnavailable)
	}))
	defer down.Close()
	if _, err := New(down.URL).Recognize(context.Background(), []byte("x")); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("503 err = %v, want ErrUnavailable", err)
	}
}

func TestRecognizeBadRequestIsNotUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"errorCode":422,"errorMsg":"Invalid input file"}`, http.StatusUnprocessableEntity)
	}))
	defer srv.Close()
	_, err := New(srv.URL).Recognize(context.Background(), []byte("x"))
	if err == nil || errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want a plain 422 error", err)
	}
	if !strings.Contains(err.Error(), "422") {
		t.Errorf("err = %v", err)
	}
}

func TestRecognizeErrorCodeInOKAnswerIsNotUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"errorCode":422,"errorMsg":"File type cannot be determined"}`)
	}))
	defer srv.Close()
	_, err := New(srv.URL).Recognize(context.Background(), []byte("x"))
	if err == nil || errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want a plain decode error", err)
	}
	if !strings.Contains(err.Error(), "File type cannot be determined") {
		t.Errorf("err = %v", err)
	}
}

// TestRecognizeRefusesRedirect is the SSRF guard: the engine may answer a
// redirect, but frames must never be sent to another host.
func TestRecognizeRefusesRedirect(t *testing.T) {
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

	_, err := New(redirect.URL).Recognize(context.Background(), []byte("secret frame"))
	if err == nil {
		t.Fatal("redirecting engine accepted")
	}
	if hits.Load() != 0 {
		t.Fatal("client followed a redirect to another host")
	}
}

func TestPing(t *testing.T) {
	srv := fakeService(t, "testdata/ocr_en.json", nil)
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

func TestParseResponseWithoutScores(t *testing.T) {
	lines, err := ParseResponse([]byte(`{"errorCode":0,"result":{"ocrResults":[{"prunedResult":{"rec_texts":["  Szene 7 Take 1 ",""]}}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 1 || lines[0].Text != "Szene 7 Take 1" || lines[0].Confidence != 0 {
		t.Fatalf("lines = %+v", lines)
	}
}

func TestRecognizeRejectsEmptyFrame(t *testing.T) {
	if _, err := New("http://127.0.0.1:1").Recognize(context.Background(), nil); err == nil {
		t.Fatal("empty frame accepted")
	}
}
