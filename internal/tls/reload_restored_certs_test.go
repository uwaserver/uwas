package uwastls

import (
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
)

// A restored backup brings domains and their certificates, then reloads: the
// certificates were not served until the next restart.
func TestReloadLoadsRestoredCertificates(t *testing.T) {
	m := testManager(t, nil)
	save := func(host string, valid time.Duration) {
		c, cp, kp := generateTestCertWithExpiry(t, host, valid)
		if err := m.storage.Save(host, c, kp, cp); err != nil {
			t.Fatal(err)
		}
	}
	save("back.example", 60*24*time.Hour)
	save("expired.example", -time.Hour)
	save("removed.example", 60*24*time.Hour)
	save("plain.example", 60*24*time.Hour)
	save("live.example", 60*24*time.Hour)
	live, _, _ := generateTestCertWithExpiry(t, "live.example", 80*24*time.Hour)
	m.certs.Store("live.example", live)

	auto := config.SSLConfig{Mode: "auto"}
	m.UpdateDomains([]config.Domain{
		{Host: "back.example", SSL: auto}, {Host: "expired.example", SSL: auto},
		{Host: "live.example", SSL: auto}, {Host: "plain.example", SSL: config.SSLConfig{Mode: "off"}},
	})
	for host, want := range map[string]bool{"back.example": true, "expired.example": false, "removed.example": false, "plain.example": false} {
		if _, got := m.certs.Load(host); got != want {
			t.Errorf("%s loaded = %v, want %v", host, got, want)
		}
	}
	if got, _ := m.certs.Load("live.example"); got != any(live) {
		t.Error("the certificate in use was replaced by the one on disk")
	}
}
