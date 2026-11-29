package immichml

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

// fakeService answers like the pinned immich-machine-learning image, from
// the recorded fixtures in testdata (see testdata/README.md). It checks the
// entries the way the service does: anything but clip.visual + image or
// clip.textual + text is a 422.
func fakeService(t *testing.T, got *map[string]any) *httptest.Server {
	t.Helper()
	text, err := os.ReadFile("testdata/clip_text.json")
	if err != nil {
		t.Fatal(err)
	}
	img, err := os.ReadFile("testdata/clip_image.json")
	if err != nil {
		t.Fatal(err)
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/ping":
			_, _ = io.WriteString(w, "pong")
		case r.Method == http.MethodPost && r.URL.Path == "/predict":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			var entries map[string]map[string]map[string]any
			if err := json.Unmarshal([]byte(r.FormValue("entries")), &entries); err != nil {
				http.Error(w, `{"detail":"Invalid request format."}`, http.StatusUnprocessableEntity)
				return
			}
			if got != nil {
				var m map[string]any
				_ = json.Unmarshal([]byte(r.FormValue("entries")), &m)
				*got = m
			}
			w.Header().Set("Content-Type", "application/json")
			clip := entries["clip"]
			switch {
			case clip["visual"] != nil && len(clip) == 1:
				f, _, err := r.FormFile("image")
				if err != nil {
					http.Error(w, `{"detail":"Invalid request format."}`, http.StatusUnprocessableEntity)
					return
				}
				_ = f.Close()
				_, _ = w.Write(img)
			case clip["textual"] != nil && len(clip) == 1 && r.FormValue("text") != "":
				_, _ = w.Write(text)
			default:
				http.Error(w, `{"detail":"Invalid request format."}`, http.StatusUnprocessableEntity)
			}
		default:
			http.NotFound(w, r)
		}
	}))
}

func norm(v []float32) float64 {
	var s float64
	for _, x := range v {
		s += float64(x) * float64(x)
	}
	return math.Sqrt(s)
}

func TestCLIPContract(t *testing.T) {
	var entries map[string]any
	srv := fakeService(t, &entries)
	defer srv.Close()
	c := NewCLIP(srv.URL+"/", "ViT-B-32__openai")
	ctx := context.Background()
	if err := c.Ping(ctx); err != nil {
		t.Fatalf("ping: %v", err)
	}
	iv, err := c.EncodeImage(ctx, []byte("jpeg"))
	if err != nil {
		t.Fatalf("image: %v", err)
	}
	want := map[string]any{"clip": map[string]any{"visual": map[string]any{"modelName": "ViT-B-32__openai"}}}
	if b1, b2 := mustJSON(entries), mustJSON(want); b1 != b2 {
		t.Fatalf("image entries = %s, want %s", b1, b2)
	}
	tv, err := c.EncodeText(ctx, "red car on a bridge")
	if err != nil {
		t.Fatalf("text: %v", err)
	}
	want = map[string]any{"clip": map[string]any{"textual": map[string]any{"modelName": "ViT-B-32__openai"}}}
	if b1, b2 := mustJSON(entries), mustJSON(want); b1 != b2 {
		t.Fatalf("text entries = %s, want %s", b1, b2)
	}
	for name, v := range map[string][]float32{"image": iv, "text": tv} {
		if len(v) != 512 {
			t.Fatalf("%s: %d dims", name, len(v))
		}
		if n := norm(v); n < 0.999 || n > 1.001 {
			t.Fatalf("%s: norm %v", name, n)
		}
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestCLIPErrors(t *testing.T) {
	ctx := context.Background()
	// A wrong entries key (here a model the fake does not know how to
	// route) is the service's 422: a plain error, not "engine down".
	srv := fakeService(t, nil)
	defer srv.Close()
	c := NewCLIP(srv.URL, "ViT-B-32__openai")
	if _, err := c.Predict(ctx, map[string]any{"clip": map[string]any{"visal": map[string]any{"modelName": "m"}}}, Input{Text: "x"}); err == nil || errors.Is(err, ErrUnavailable) {
		t.Fatalf("422 = %v, want a plain error", err)
	}
	if _, err := c.EncodeImage(ctx, nil); err == nil {
		t.Fatal("empty image accepted")
	}

	status := http.StatusServiceUnavailable
	body := ""
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if body != "" {
			_, _ = io.WriteString(w, body)
			return
		}
		http.Error(w, "nope", status)
	}))
	defer down.Close()
	d := NewCLIP(down.URL, "m")
	if err := d.Ping(ctx); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("ping 503 = %v", err)
	}
	if _, err := d.EncodeText(ctx, "x"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("text 503 = %v", err)
	}
	if _, err := d.EncodeImage(ctx, []byte("x")); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("image 503 = %v", err)
	}
	status = http.StatusUnprocessableEntity
	if _, err := d.EncodeText(ctx, "x"); err == nil || errors.Is(err, ErrUnavailable) {
		t.Fatalf("text 422 = %v, want a plain error", err)
	}
	body = `{"clip":"not json"}`
	if _, err := d.EncodeText(ctx, "x"); err == nil || errors.Is(err, ErrUnavailable) {
		t.Fatalf("malformed embedding = %v", err)
	}
	if err := NewCLIP("http://127.0.0.1:1", "m").Ping(ctx); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("closed port = %v", err)
	}
	// Frames are never sent on to a redirect target.
	followed := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { followed = true }))
	defer target.Close()
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer redirector.Close()
	if _, err := NewCLIP(redirector.URL, "m").EncodeImage(ctx, []byte("x")); err == nil || followed {
		t.Fatalf("redirect followed (err %v, followed %v)", err, followed)
	}
}

func TestNormalize(t *testing.T) {
	v := Normalize([]float32{3, 4})
	if math.Abs(float64(v[0])-0.6) > 1e-6 || math.Abs(float64(v[1])-0.8) > 1e-6 {
		t.Fatalf("normalize = %v", v)
	}
	if z := Normalize([]float32{0, 0}); z[0] != 0 || z[1] != 0 {
		t.Fatalf("zero = %v", z)
	}
}
