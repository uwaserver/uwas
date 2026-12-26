package uwastls

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
)

// F72909: an ACME order still running when the operator uploaded a certificate
// replaced it when it completed, in memory and in the store directory both use.
func TestACMEOrderDoesNotReplaceCertUploadedMeanwhile(t *testing.T) {
	store := t.TempDir()
	dir := filepath.Join(store, "x.test")
	m := NewManager(config.ACMEConfig{Email: "a@x.test", Storage: store},
		[]config.Domain{{Host: "x.test", SSL: config.SSLConfig{Mode: "auto"}}}, logger.New("error", "text"))
	entered, release := make(chan struct{}), make(chan struct{})
	orders := 0
	m.acmeObtainFunc = func(_ context.Context, names []string) (*tls.Certificate, []byte, []byte, error) {
		if names[0] == "x.test" {
			orders++
			close(entered)
			<-release
		}
		c, cp, kp := generateTestCert(t, names[0])
		return c, cp, kp, nil
	}
	done := make(chan struct{})
	go func() { m.ObtainCerts(context.Background()); close(done) }()
	<-entered

	operator, cp, kp := generateTestCert(t, "x.test")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"cert.pem": cp, "key.pem": kp} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m.UpdateDomains([]config.Domain{{Host: "x.test", SSL: config.SSLConfig{Mode: "manual",
		Cert: filepath.Join(dir, "cert.pem"), Key: filepath.Join(dir, "key.pem")}}})
	close(release)
	<-done

	got, err := m.GetCertificate(&tls.ClientHelloInfo{ServerName: "x.test"})
	if err != nil || !bytes.Equal(got.Certificate[0], operator.Certificate[0]) {
		t.Errorf("the uploaded certificate is no longer served (err=%v)", err)
	}
	if onDisk, _ := os.ReadFile(filepath.Join(dir, "key.pem")); !bytes.Equal(onDisk, kp) {
		t.Error("the uploaded key was overwritten on disk")
	}
	if orders != 1 {
		t.Errorf("orders = %d, want 1", orders)
	}
}

// F72910: a handshake refused by the on-demand budget made no CA order, but was
// remembered as a failed one and backed off for up to an hour.
func TestOnDemandBudgetRefusalIsNotAFailedOrder(t *testing.T) {
	m, calls := onDemandManager(t, func(string) error { return nil })
	m.onDemandReset.Store(time.Now().Unix())
	m.onDemandCount.Store(onDemandMaxPerMinute)
	if err := hello(m, "od.test"); err == nil || calls.Load() != 0 {
		t.Fatalf("err = %v, orders = %d; want a refusal without an order", err, calls.Load())
	}
	m.onDemandReset.Store(time.Now().Unix() - 61)
	if err := hello(m, "od.test"); err != nil {
		t.Errorf("handshake in the next window: %v", err)
	}
}

// F72913: a second interrupted Save replaced the kept .prev pair by the
// mismatched files the first one had left, and no pair loaded any more.
func TestCertStorageRepeatedInterruptedSaveKeepsPreviousPair(t *testing.T) {
	st := NewCertStorage(t.TempDir())
	c1, cert1, key1 := generateTestCert(t, "x.test")
	if err := st.Save("x.test", c1, key1, cert1); err != nil {
		t.Fatal(err)
	}
	c, cp, kp := generateTestCert(t, "x.test")
	afterKeyRename = func() error { return errors.New("simulated crash") }
	for range 3 {
		if err := st.Save("x.test", c, kp, cp); err == nil {
			t.Error("interrupted Save returned nil")
		}
		if got, err := st.Load("x.test"); err != nil || !bytes.Equal(got.Certificate[0], c1.Certificate[0]) {
			t.Errorf("Load after interrupted Save: %v", err)
		}
	}
	afterKeyRename = nil
	if err := st.Save("x.test", c, kp, cp); err != nil {
		t.Fatal(err)
	}
	if got, err := st.Load("x.test"); err != nil || !bytes.Equal(got.Certificate[0], c.Certificate[0]) {
		t.Errorf("Load after the completed Save: %v", err)
	}
}
