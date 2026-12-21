package transcribe

import (
	"context"
	"errors"
	"io"
	"mime/multipart"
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

	res, err := c.Transcribe(context.Background(), strings.NewReader("opus-bytes"), "clip.wav", "Systran/faster-whisper-large-v3-turbo", "de", false, false)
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
	res, err := New(srv.URL).Transcribe(context.Background(), strings.NewReader("x"), "", "m", "", false, false)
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
	if _, err := New(url).Transcribe(context.Background(), strings.NewReader("x"), "a.wav", "m", "", false, false); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}

	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "model loading", http.StatusServiceUnavailable)
	}))
	defer down.Close()
	if _, err := New(down.URL).Transcribe(context.Background(), strings.NewReader("x"), "a.wav", "m", "", false, false); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("503 err = %v, want ErrUnavailable", err)
	}
}

func TestTranscribeBadRequestIsNotUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"detail":"unsupported audio"}`, http.StatusUnprocessableEntity)
	}))
	defer srv.Close()
	_, err := New(srv.URL).Transcribe(context.Background(), strings.NewReader("x"), "a.wav", "m", "", false, false)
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

	_, err := New(redirect.URL).Transcribe(context.Background(), strings.NewReader("secret audio"), "a.wav", "m", "", false, false)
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

// wordsService records the multipart fields of one request and answers with
// the given verbose_json body.
func wordsService(t *testing.T, body string, fields *map[string][]string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("parse form: %v", err)
		}
		*fields = r.MultipartForm.Value
		_, _ = w.Write([]byte(body))
	}))
}

func TestTranscribeWordGranularitiesOnlyWhenAsked(t *testing.T) {
	const body = `{"language":"english","text":"Hello there.","segments":[{"start":0,"end":1.5,"text":" Hello there."}],
		"words":[{"word":" Hello","start":0.1,"end":0.6},{"word":"there.","start":0.7,"end":1.4},{"word":" ","start":1.4,"end":1.4}]}`
	var fields map[string][]string
	srv := wordsService(t, body, &fields)
	defer srv.Close()

	res, err := New(srv.URL).Transcribe(context.Background(), strings.NewReader("x"), "a.wav", "m", "", true, false)
	if err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	got := fields["timestamp_granularities[]"]
	if len(got) != 2 || got[0] != "word" || got[1] != "segment" {
		t.Errorf("granularities = %v, want [word segment]", got)
	}
	want := []Word{{StartMs: 100, EndMs: 600, Word: "Hello"}, {StartMs: 700, EndMs: 1400, Word: "there."}}
	if len(res.Words) != len(want) {
		t.Fatalf("words = %+v, want %+v", res.Words, want)
	}
	for i := range want {
		if res.Words[i] != want[i] {
			t.Errorf("word %d = %+v, want %+v", i, res.Words[i], want[i])
		}
	}

	// Off: the request is unchanged (no granularity field at all).
	if _, err := New(srv.URL).Transcribe(context.Background(), strings.NewReader("x"), "a.wav", "m", "", false, false); err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	if _, ok := fields["timestamp_granularities[]"]; ok {
		t.Errorf("granularities sent with words off: %v", fields)
	}
}

func TestTranscribeReplyWithoutWordsIsAccepted(t *testing.T) {
	var fields map[string][]string
	srv := wordsService(t, `{"language":"en","text":"Hi.","segments":[{"start":0,"end":1,"text":"Hi."}]}`, &fields)
	defer srv.Close()
	res, err := New(srv.URL).Transcribe(context.Background(), strings.NewReader("x"), "a.wav", "m", "", true, false)
	if err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	if len(res.Words) != 0 || len(res.Segments) != 1 {
		t.Errorf("result = %+v, want one segment and no words", res)
	}
}

func TestParseVerboseReadsWordsNestedInSegments(t *testing.T) {
	res, err := ParseVerbose([]byte(`{"text":"Hi you.","segments":[{"start":0,"end":1,"text":"Hi you.",
		"words":[{"word":"Hi","start":0,"end":0.4},{"word":"you.","start":0.5,"end":0.9}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Words) != 2 || res.Words[1].StartMs != 500 {
		t.Errorf("words = %+v", res.Words)
	}
}

func TestWriteMultipartSpeechFilter(t *testing.T) {
	const plainBody = "--test-boundary\r\n" +
		"Content-Disposition: form-data; name=\"model\"\r\n\r\nwhisper\r\n" +
		"--test-boundary\r\n" +
		"Content-Disposition: form-data; name=\"response_format\"\r\n\r\nverbose_json\r\n" +
		"--test-boundary\r\n" +
		"Content-Disposition: form-data; name=\"language\"\r\n\r\nde\r\n" +
		"--test-boundary\r\n" +
		"Content-Disposition: form-data; name=\"file\"; filename=\"clip.wav\"\r\n" +
		"Content-Type: application/octet-stream\r\n\r\naudio\r\n--test-boundary--\r\n"
	for _, enabled := range []bool{false, true} {
		var body strings.Builder
		writer := multipart.NewWriter(&body)
		if err := writer.SetBoundary("test-boundary"); err != nil {
			t.Fatal(err)
		}
		if err := writeMultipart(writer, strings.NewReader("audio"), "clip.wav", "whisper", " de ", false, enabled); err != nil {
			t.Fatal(err)
		}
		want := plainBody
		if enabled {
			const fileHeader = "--test-boundary\r\nContent-Disposition: form-data; name=\"file\""
			const vadField = "--test-boundary\r\nContent-Disposition: form-data; name=\"vad_filter\"\r\n\r\ntrue\r\n"
			want = strings.Replace(plainBody, fileHeader, vadField+fileHeader, 1)
		}
		if body.String() != want {
			t.Errorf("speechFilter=%t: body = %q, want %q", enabled, body.String(), want)
		}
	}
}

func TestParseVerboseSegmentQuality(t *testing.T) {
	for _, tc := range []struct {
		file string
		want [3]*float64
	}{
		{file: "verbose_json_en.json", want: [3]*float64{new(0.004), new(-0.196), new(1.31)}},
		{file: "verbose_json_no_quality.json"},
	} {
		t.Run(tc.file, func(t *testing.T) {
			raw, err := os.ReadFile("testdata/" + tc.file)
			if err != nil {
				t.Fatal(err)
			}
			res, err := ParseVerbose(raw)
			if err != nil || len(res.Segments) == 0 {
				t.Fatalf("ParseVerbose = %+v, %v", res, err)
			}
			seg := res.Segments[0]
			for i, got := range [3]*float64{seg.NoSpeechProb, seg.AvgLogprob, seg.CompressionRatio} {
				want := tc.want[i]
				switch {
				case got == nil || want == nil:
					if got != want {
						t.Errorf("field %d: got %v, want %v", i, got, want)
					}
				case *got != *want:
					t.Errorf("field %d: got %v, want %v", i, *got, *want)
				}
			}
		})
	}
}
