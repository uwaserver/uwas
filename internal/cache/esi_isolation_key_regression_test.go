package cache

import (
	"context"
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/uwaserver/uwas/internal/logger"
)

type isoVaryFetcher struct {
	calls int
}

func (f *isoVaryFetcher) FetchFragment(_ string, _ string, parentReq *http.Request) ([]byte, int, http.Header, error) {
	f.calls++
	scheme := "http"
	auth := ""
	lang := "en"
	if parentReq != nil {
		if parentReq.TLS != nil {
			scheme = "https"
		}
		auth = parentReq.Header.Get("Authorization")
		if v := parentReq.Header.Get("Accept-Language"); v != "" {
			lang = v
		}
	}
	h := http.Header{
		"Cache-Control": []string{"public, max-age=60"},
		"Vary":          []string{"Accept-Language"},
	}
	if auth != "" {
		return []byte("AUTH:" + auth), http.StatusOK, h, nil
	}
	return []byte(scheme + "|" + lang), http.StatusOK, h, nil
}

// F72723: Credentialed requests carrying Authorization must neither populate
// nor read from the shared ESI fragment cache.
func TestESIAuthorizationHeaderBypassesSharedCache(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	eng := NewEngine(ctx, 1<<20, "", 0, logger.New("error", "text"))
	f := &isoVaryFetcher{}
	esi := NewESIProcessor(eng, f, logger.New("error", "text"), 0)
	page := []byte(`<!--esi <esi:include src="/account"/> -->`)

	reqA := httptest.NewRequest(http.MethodGet, "http://example.com/", nil)
	reqA.Header.Set("Authorization", "Bearer secret-A")
	outA, err := esi.Process(page, "example.com", reqA, nil, 0)
	if err != nil || string(outA) != "AUTH:Bearer secret-A" {
		t.Fatalf("reqA = %q, %v", outA, err)
	}

	reqAnon := httptest.NewRequest(http.MethodGet, "http://example.com/", nil)
	outAnon, err := esi.Process(page, "example.com", reqAnon, nil, 0)
	if err != nil || string(outAnon) != "http|en" {
		t.Fatalf("reqAnon = %q, %v (leaked credentialed fragment)", outAnon, err)
	}
}

// F72724: ESI fragment keys must distinguish scheme, normalized host, and Vary headers.
func TestESIFragmentKeySeparatesSchemeAndVary(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	eng := NewEngine(ctx, 1<<20, "", 0, logger.New("error", "text"))
	eng.SetVaryHeaders([]string{"Accept-Language"})
	f := &isoVaryFetcher{}
	esi := NewESIProcessor(eng, f, logger.New("error", "text"), 0)
	page := []byte(`<!--esi <esi:include src="/hdr"/> -->`)

	rHTTPS := httptest.NewRequest(http.MethodGet, "https://example.com/", nil)
	rHTTPS.TLS = &tls.ConnectionState{}
	rHTTPS.Header.Set("Accept-Language", "fr")
	out1, err := esi.Process(page, "example.com", rHTTPS, nil, 0)
	if err != nil || string(out1) != "https|fr" {
		t.Fatalf("rHTTPS = %q, %v", out1, err)
	}

	rHTTP := httptest.NewRequest(http.MethodGet, "http://example.com/", nil)
	rHTTP.Header.Set("Accept-Language", "en")
	out2, err := esi.Process(page, "example.com", rHTTP, nil, 0)
	if err != nil || string(out2) != "http|en" {
		t.Fatalf("rHTTP = %q, %v (cross-scheme/vary cache poisoning)", out2, err)
	}
}
