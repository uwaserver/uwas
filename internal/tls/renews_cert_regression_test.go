package uwastls

import (
	"context"
	"crypto/tls"
	"errors"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
)

// F73337: the expiry alert has to tell a certificate whose renewal failed from
// one UWAS does not renew.
func TestF73337RenewsCert(t *testing.T) {
	domains := []config.Domain{
		{Host: "auto.test", SSL: config.SSLConfig{Mode: "auto"}},
		{Host: "manual.test", SSL: config.SSLConfig{Mode: "manual"}},
		{Host: "off.test", SSL: config.SSLConfig{Mode: "off"}},
	}
	for _, c := range []struct {
		name               string
		acme, onDemand     bool
		auto, manual, offR bool
	}{
		{"acme", true, false, true, false, false},
		{"on demand", true, true, true, false, true},
		{"no acme", false, true, false, false, false},
	} {
		m := NewManager(config.ACMEConfig{Storage: t.TempDir(), OnDemand: c.onDemand}, domains, logger.New("error", "text"))
		if c.acme {
			m.acmeObtainFunc = func(context.Context, []string) (*tls.Certificate, []byte, []byte, error) {
				return nil, nil, nil, errors.New("no CA in this test")
			}
		}
		if a, b, o := m.RenewsCert("www.auto.test"), m.RenewsCert("manual.test"), m.RenewsCert("off.test"); a != c.auto || b != c.manual || o != c.offR {
			t.Errorf("%s: auto=%v manual=%v off=%v", c.name, a, b, o)
		}
	}
}
