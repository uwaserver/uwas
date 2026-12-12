package uwastls

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
)

// F72725: Switching a domain from manual to auto must still allow ObtainCerts
// to replace the held-over manual certificate via ACME.
func TestObtainCertsReplacesHeldOverManualCertAfterModeSwitch(t *testing.T) {
	_, cPEM, kPEM := generateTestCert(t, "shop.test")
	certDir := t.TempDir()
	cFile := filepath.Join(certDir, "shop.crt")
	kFile := filepath.Join(certDir, "shop.key")
	if err := os.WriteFile(cFile, cPEM, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kFile, kPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	var acmeCalls atomic.Int32
	m := NewManager(
		config.ACMEConfig{Email: "a@example.com", Storage: t.TempDir()},
		[]config.Domain{{Host: "shop.test", SSL: config.SSLConfig{Mode: "manual", Cert: cFile, Key: kFile}}},
		logger.New("error", "text"),
	)
	m.acmeObtainFunc = func(ctx context.Context, domains []string) (*tls.Certificate, []byte, []byte, error) {
		acmeCalls.Add(1)
		c, cPEM, kPEM := generateTestCert(t, domains[0])
		return c, cPEM, kPEM, nil
	}
	m.LoadManualCerts()

	m.UpdateDomains([]config.Domain{{Host: "shop.test", SSL: config.SSLConfig{Mode: "auto"}}})
	m.ObtainCerts(context.Background())

	if acmeCalls.Load() == 0 {
		t.Fatal("ObtainCerts skipped shop.test after switching from manual to auto")
	}
	if _, stillManual := m.manualCerts.Load("shop.test"); stillManual {
		t.Error("shop.test still marked as manual after ACME replacement")
	}
}

// F72726: Concurrent on-demand handshakes for the same host must coalesce via
// singleflight and consume only one global onDemandAllow slot.
func TestOnDemandHandshakesCoalesceBeforeRateLimit(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/directory" {
			if calls.Add(1) == 1 {
				close(entered)
				<-release
			}
			_ = json.NewEncoder(w).Encode(map[string]string{
				"newNonce":   srv.URL + "/newNonce",
				"newAccount": srv.URL + "/newAccount",
				"newOrder":   srv.URL + "/newOrder",
			})
			return
		}
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()

	m := NewManager(
		config.ACMEConfig{Email: "a@example.com", CAURL: srv.URL + "/directory", Storage: t.TempDir(), OnDemand: true},
		[]config.Domain{
			{Host: "a.example.com", SSL: config.SSLConfig{Mode: "auto"}},
			{Host: "b.example.com", SSL: config.SSLConfig{Mode: "auto"}},
		},
		logger.New("error", "text"),
	)

	var wg sync.WaitGroup
	var rateLimitErrs atomic.Int32
	gate := make(chan struct{})
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-gate
			_, err := m.GetCertificate(&tls.ClientHelloInfo{ServerName: "a.example.com"})
			if err != nil && strings.Contains(err.Error(), "rate limit exceeded") {
				rateLimitErrs.Add(1)
			}
		}()
	}
	close(gate)
	<-entered
	close(release)
	wg.Wait()

	if rateLimitErrs.Load() != 0 {
		t.Fatalf("coalesced handshakes hit rate limit %d times", rateLimitErrs.Load())
	}
	if _, err := m.GetCertificate(&tls.ClientHelloInfo{ServerName: "b.example.com"}); err != nil && strings.Contains(err.Error(), "rate limit exceeded") {
		t.Fatalf("second domain hit rate limit after single coalesced flight: %v", err)
	}
}
