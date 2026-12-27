package cli

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// F73216: `uwas cert renew --api-url U example.com` took "--api-url" for the
// domain; the other commands accept flags before the name.
func TestCertRenewFlagsBeforeDomain(t *testing.T) {
	var path, auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, auth = r.URL.Path, r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"status":"renewed"}`))
	}))
	defer srv.Close()
	t.Setenv("UWAS_ADMIN_KEY", "")
	const want = "/api/v1/certs/example.com/renew"

	if err := (&CertCommand{}).Run([]string{"renew", "example.com", "--api-url", srv.URL, "--api-key", "k"}); err != nil || path != want || auth == "" {
		t.Fatalf("CONTROL FAILED: err=%v path=%q", err, path)
	}
	t.Log("CONTROL OK")
	path = ""
	if err := (&CertCommand{}).Run([]string{"renew", "--api-url", srv.URL, "--api-key", "k", "example.com"}); err != nil || path != want {
		t.Fatalf("PROBLEM CONFIRMED\nEXPECTED: %s\nACTUAL:   path=%q err=%v", want, path, err)
	}
	path = ""
	for _, args := range [][]string{{"renew"}, {"renew", "--api-url", srv.URL}, {"renew", "--api-url", srv.URL, "a.test", "b.test"}} {
		if err := (&CertCommand{}).Run(args); err == nil || path != "" {
			t.Errorf("%v: err=%v path=%q, want a usage error and no request", args, err, path)
		}
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
