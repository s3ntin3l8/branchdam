package faces

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

// testdata/predict.json is a real response recorded from
// ghcr.io/immich-app/immich-machine-learning at the tag pinned in
// compose.yaml (see testdata/README.md for how it was made). If an upgrade
// changes the wire format, re-record it and this test says what broke.
func TestClientContract(t *testing.T) {
	fixture, err := os.ReadFile("testdata/predict.json")
	if err != nil {
		t.Fatal(err)
	}
	var gotEntries map[string]map[string]map[string]any
	var gotImage []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/ping":
			_, _ = io.WriteString(w, "pong")
		case r.Method == http.MethodPost && r.URL.Path == "/predict":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if err := json.Unmarshal([]byte(r.FormValue("entries")), &gotEntries); err != nil {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
			f, _, err := r.FormFile("image")
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
			gotImage, _ = io.ReadAll(f)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(fixture)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL+"/", "buffalo_l", 0.7)
	ctx := context.Background()
	if err := c.Ping(ctx); err != nil {
		t.Fatalf("ping: %v", err)
	}
	faces, err := c.Detect(ctx, []byte("jpeg-bytes"))
	if err != nil {
		t.Fatalf("detect: %v", err)
	}
	if string(gotImage) != "jpeg-bytes" {
		t.Fatalf("image part = %q", gotImage)
	}
	fr := gotEntries["facial-recognition"]
	if fr["detection"]["modelName"] != "buffalo_l" || fr["recognition"]["modelName"] != "buffalo_l" {
		t.Fatalf("entries = %v", gotEntries)
	}
	if opts, _ := fr["detection"]["options"].(map[string]any); opts["minScore"] != 0.7 {
		t.Fatalf("minScore = %v", fr["detection"]["options"])
	}
	if len(faces) == 0 {
		t.Fatal("fixture has no faces")
	}
	for _, f := range faces {
		if len(f.Embedding) != Dim {
			t.Fatalf("embedding length %d", len(f.Embedding))
		}
		if n := f.Embedding.Dot(f.Embedding); n < 0.999 || n > 1.001 {
			t.Fatalf("embedding not normalised: %v", n)
		}
		if f.Box.X2 <= f.Box.X1 || f.Box.Y2 <= f.Box.Y1 || f.Score < 0.7 {
			t.Fatalf("face = %+v", f)
		}
	}
}

func TestClientErrors(t *testing.T) {
	status := http.StatusServiceUnavailable
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", status)
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "buffalo_l", 0.7)
	ctx := context.Background()
	if err := c.Ping(ctx); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("ping 503 = %v", err)
	}
	if _, err := c.Detect(ctx, []byte("x")); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("detect 503 = %v", err)
	}
	status = http.StatusUnprocessableEntity
	if _, err := c.Detect(ctx, []byte("x")); err == nil || errors.Is(err, ErrUnavailable) {
		t.Fatalf("detect 422 = %v, want a plain error", err)
	}
	down := NewClient("http://127.0.0.1:1", "buffalo_l", 0.7)
	if err := down.Ping(ctx); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("ping closed port = %v", err)
	}
	// Frames are never sent on to a redirect target.
	followed := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { followed = true }))
	defer target.Close()
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer redirector.Close()
	if _, err := NewClient(redirector.URL, "m", 0.7).Detect(ctx, []byte("x")); err == nil || followed {
		t.Fatalf("redirect followed (err %v, followed %v)", err, followed)
	}
}
