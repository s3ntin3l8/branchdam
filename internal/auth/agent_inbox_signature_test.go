package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/apierr"
)

func TestUnsignedInboxStream(t *testing.T) {
	t.Parallel()
	upload := []string{"/api/v1/agent/upload"}
	for _, c := range []struct {
		method, path string
		skip         []string
		want         bool
	}{
		{"POST", "/api/v1/agent/inbox", defaultSkipSignaturePaths, true},
		{"POST", "/api/v1/agent/inbox", upload, true},
		{"GET", "/api/v1/agent/inbox", upload, false},
		{"POST", "/api/v1/agent/inbox", []string{}, false},
		{"POST", "/api/v1/agent/events", upload, false},
	} {
		if got := isUnsignedInboxStream(httptest.NewRequest(c.method, c.path, nil), c.skip); got != c.want {
			t.Errorf("%s %s with %v = %v, want %v", c.method, c.path, c.skip, got, c.want)
		}
	}
}

func TestAgentChainInboxSignature(t *testing.T) {
	t.Parallel()
	chain := chainWithTestKeyAndSigning(AgentConfig{
		SignedRequests:     true,
		SkipSignaturePaths: []string{"/api/v1/agent/upload"},
	})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	serve := func(method string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/v1/agent/inbox", strings.NewReader("bytes"))
		req.Header.Set(apiKeyHeader, testKey)
		rr := httptest.NewRecorder()
		chain.ServeHTTP(rr, req)
		return rr
	}

	if rr := serve(http.MethodPost); rr.Code != http.StatusOK {
		t.Errorf("unsigned POST status = %d, want 200", rr.Code)
	}
	rr := serve(http.MethodGet)
	if rr.Code != http.StatusUnauthorized || !strings.Contains(rr.Body.String(), string(apierr.CodeAuthInvalidSignature)) {
		t.Errorf("unsigned GET = %d %s, want 401 %s", rr.Code, rr.Body.String(), apierr.CodeAuthInvalidSignature)
	}
}
