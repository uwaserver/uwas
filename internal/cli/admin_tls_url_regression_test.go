package cli

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
)

// F72810: with global.admin.tls_cert/tls_key the admin API speaks TLS, but the
// CLI always called http:// and every API command failed. The certificate is
// typically self-signed or issued for a public name, so the CLI trusts exactly
// the one the config names and nothing else.
func TestCLIReachesTLSAdminAPI(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{}`)
	}))
	defer srv.Close()
	own := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	other := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	orig := findConfigFn
	t.Cleanup(func() { findConfigFn = orig })

	call := func(cert []byte, certPath string) error {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "admin.pem"), cert, 0o600); err != nil {
			t.Fatal(err)
		}
		if certPath == "" {
			certPath = filepath.Join(dir, "admin.pem")
		}
		p := filepath.Join(dir, "uwas.yaml")
		body := fmt.Sprintf("global:\n  admin:\n    listen: %q\n    tls_cert: %q\n    tls_key: \"admin.key\"\n", srv.Listener.Addr().String(), certPath)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := config.Load(p); err != nil {
			t.Fatalf("config: %v", err)
		}
		findConfigFn = func(string) (string, bool) { return p, true }
		_, err := apiRequest("GET", adminURLFromConfig()+"/api/v1/health", "key", nil)
		return err
	}

	if err := call(own, ""); err != nil {
		t.Errorf("configured certificate refused: %v", err)
	}
	if err := call(own, "admin.pem"); err != nil {
		t.Errorf("tls_cert relative to the config directory refused: %v", err)
	}
	if err := call(other, ""); err == nil {
		t.Error("API key sent to a server that does not hold the configured certificate")
	}
}
