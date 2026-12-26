//go:build unix

package uwastls

import (
	"crypto/tls"
	"crypto/x509"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
)

// F72912: of two overlapping UpdateDomains the older one could publish its
// client CA pools last, so a domain only the newer one had trusted no clients.
// The older update is held inside its CA read by a FIFO.
func TestOverlappingUpdateDomainsKeepNewestClientCAs(t *testing.T) {
	dir := t.TempDir()
	_, caPEM, _ := generateTestCert(t, "ca.test")
	fifo, ca := filepath.Join(dir, "slow.pem"), filepath.Join(dir, "ca.pem")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skip(err)
	}
	if err := os.WriteFile(ca, caPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewManager(config.ACMEConfig{Storage: t.TempDir()}, nil, logger.New("error", "text"))
	mtls := func(host, pem string) []config.Domain {
		return []config.Domain{{Host: host, SSL: config.SSLConfig{Mode: "off", ClientCA: pem, ClientAuth: "require"}}}
	}
	older, newer := make(chan struct{}), make(chan struct{})
	go func() { m.UpdateDomains(mtls("old.test", fifo)); close(older) }()
	w, err := os.OpenFile(fifo, os.O_WRONLY, 0) // returns once the older update reads it
	if err != nil {
		t.Fatal(err)
	}
	go func() { m.UpdateDomains(mtls("new.test", ca)); close(newer) }()
	select {
	case <-newer: // overtook the older one: the defect
	case <-time.After(500 * time.Millisecond): // waits for it
	}
	w.Write(caPEM)
	w.Close()
	<-older
	<-newer

	c := m.configForHost(&tls.Config{}, "new.test")
	if c == nil || c.ClientCAs == nil || c.ClientCAs.Equal(x509.NewCertPool()) {
		t.Error("new.test lost its client CA to the older update")
	}
	if !m.isDomainConfigured("new.test") || m.isDomainConfigured("old.test") {
		t.Error("the SNI allowlist is not the newest one")
	}
}
