package uwastls

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
)

// F73112: the renewal of a certificate held over from ssl.mode manual orders
// the host, not every name the operator's old certificate happened to carry.
func TestRenewalOfHeldOverManualCertOrdersOnlyTheHost(t *testing.T) {
	var mu sync.Mutex
	orders := map[string][]string{}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"*.corp.test", "shop.test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(5 * 24 * time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	ssl := config.SSLConfig{Mode: "manual", Cert: filepath.Join(dir, "c.pem"), Key: filepath.Join(dir, "k.pem")}
	os.WriteFile(ssl.Cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
	os.WriteFile(ssl.Key, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600)
	own := config.Domain{Host: "own.test", SSL: config.SSLConfig{Mode: "auto"}}
	m := NewManager(config.ACMEConfig{Storage: t.TempDir()},
		[]config.Domain{{Host: "shop.test", SSL: ssl}, own}, logger.New("error", "text"))
	m.acmeObtainFunc = func(_ context.Context, names []string) (*tls.Certificate, []byte, []byte, error) {
		mu.Lock()
		orders[names[0]] = names
		if slices.Contains(names, "shop.test") {
			orders["shop.test"] = names
		}
		mu.Unlock()
		if slices.Contains(names, "*.corp.test") {
			return nil, nil, nil, errors.New("CA: cannot validate *.corp.test")
		}
		c, certPEM, keyPEM := generateTestCert(t, names[0])
		return c, certPEM, keyPEM, nil
	}
	m.certs.Store("own.test", generateCertWithExpiry(t, "own.test", 5*24*time.Hour))
	m.LoadManualCerts()
	m.UpdateDomains([]config.Domain{{Host: "shop.test", SSL: config.SSLConfig{Mode: "auto"}}, own})
	m.LoadManualCerts()
	manual, _ := m.certs.Load("shop.test")
	if manual == nil {
		t.Fatal("control: the manual certificate is not held over")
	}

	m.checkRenewals(context.Background())

	if !slices.Equal(orders["own.test"], []string{"own.test"}) {
		t.Fatalf("control: %v", orders)
	}
	t.Log("CONTROL OK")
	t.Logf("EXPECTED: [shop.test] ACTUAL: %v", orders["shop.test"])
	if !slices.Equal(orders["shop.test"], []string{"shop.test"}) {
		t.Error("PROBLEM CONFIRMED: the order names what the old certificate carried")
	}
	if cur, _ := m.certs.Load("shop.test"); cur == manual {
		t.Error("the expiring certificate is still served")
	}
}
