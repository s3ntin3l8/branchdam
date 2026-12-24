package httpapi

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
)

// countingUpstream answers every probe and model listing with 200.
func countingUpstream(t *testing.T) (string, *atomic.Int64) {
	t.Helper()
	hits := &atomic.Int64{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"m"}]}`)
	}))
	t.Cleanup(ts.Close)
	return ts.URL, hits
}

func TestStatusRoutesCacheUpstreamCalls(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, path string
		config     func(url string) *config.Config
		clockSeam  func(*Server, func() time.Time)
	}{
		{
			name: "smart search", path: "/api/v1/smart-search/status",
			config: func(url string) *config.Config {
				return &config.Config{
					SmartSearch: config.SmartSearch{Enabled: true, Model: "clip"},
					Faces:       config.Faces{MLURL: url},
				}
			},
			clockSeam: func(s *Server, now func() time.Time) { s.upstream.smartSearch.now = now },
		},
		{
			name: "faces", path: "/api/v1/faces/status",
			config: func(url string) *config.Config {
				return &config.Config{Faces: config.Faces{Enabled: true, MLURL: url, Model: "buffalo_l"}}
			},
			clockSeam: func(s *Server, now func() time.Time) { s.upstream.faces.now = now },
		},
		{
			name: "ocr", path: "/api/v1/ocr/status",
			config: func(url string) *config.Config {
				return &config.Config{OCR: config.OCR{Enabled: true, URL: url}}
			},
			clockSeam: func(s *Server, now func() time.Time) { s.upstream.ocr.now = now },
		},
		{
			name: "transcribe", path: "/api/v1/transcribe/status",
			config: func(url string) *config.Config {
				return &config.Config{Transcribe: config.Transcribe{Enabled: true, URL: url, Model: "whisper"}}
			},
			clockSeam: func(s *Server, now func() time.Time) { s.upstream.transcribe.now = now },
		},
		{
			name: "llm models", path: "/api/v1/llm/models",
			config: func(url string) *config.Config {
				return &config.Config{LLM: config.LLM{Enabled: true, BaseURL: url, Model: "m"}}
			},
			clockSeam: func(s *Server, now func() time.Time) { s.upstream.llmModels.now = now },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv, _ := fullTestServer(t)
			first, firstHits := countingUpstream(t)
			second, secondHits := countingUpstream(t)
			setURL := func(url string) { srv.cfgProvider = staticConfigProvider{cfg: tc.config(url)} }
			setURL(first)
			// The searcher reads the same live config the handlers do.
			srv.smartSearch = smartsearch.NewSearcher(smartsearch.NewIndex(), func() smartsearch.Config {
				c := srv.cfg()
				return smartsearch.Config{Enabled: c.SmartSearch.Enabled, MLURL: c.Faces.MLURL, Model: c.SmartSearch.Model}
			}, nil)
			now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			tc.clockSeam(srv, func() time.Time { return now })
			handler := srv.Handler()
			get := func() {
				t.Helper()
				rr := doJSON(t, handler, http.MethodGet, tc.path, nil)
				require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
			}

			get()
			get()
			assert.EqualValues(t, 1, firstHits.Load(), "two requests inside the TTL")

			now = now.Add(upstreamCacheTTL)
			get()
			assert.EqualValues(t, 2, firstHits.Load(), "after the TTL")

			setURL(second)
			get()
			assert.EqualValues(t, 1, secondHits.Load(), "a changed URL misses at once")
			assert.EqualValues(t, 2, firstHits.Load())
		})
	}
}

func TestTTLCacheSkipsCancelledFetchAndIsConcurrencySafe(t *testing.T) {
	t.Parallel()
	var c ttlCache[int]
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	assert.Equal(t, 1, c.get(cancelled, "k", func(context.Context) int { return 1 }))
	assert.Equal(t, 2, c.get(context.Background(), "k", func(context.Context) int { return 2 }))

	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			assert.Equal(t, 2, c.get(context.Background(), "k", func(context.Context) int { return 3 }))
		})
	}
	wg.Wait()

	// Cold misses: the barrier holds every fetch until all have started, so
	// the stores run concurrently. It also hangs if get holds the lock
	// across fetch.
	var started sync.WaitGroup
	started.Add(16)
	for i := range 16 {
		wg.Go(func() {
			got := c.get(context.Background(), strconv.Itoa(i), func(context.Context) int {
				started.Done()
				started.Wait()
				return i
			})
			assert.Equal(t, i, got)
		})
	}
	wg.Wait()
}
