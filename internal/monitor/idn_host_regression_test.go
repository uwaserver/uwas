package monitor

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
)

type f73731Transport func(*http.Request) (*http.Response, error)

func (f f73731Transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// F73731: the probe URL carried the host as configured. The resolver behind the
// pre-check refuses a name that is not ASCII, so a site configured as
// "müller.example" was skipped at every sweep and never appeared on the board.
func TestInternationalizedHostIsMonitored(t *testing.T) {
	old := monitorURLSafetyCheck
	t.Cleanup(func() { monitorURLSafetyCheck = old })
	// As net.LookupIP: a non-ASCII name is "no such host".
	monitorURLSafetyCheck = func(raw string) error {
		u, err := url.Parse(raw)
		if err != nil {
			return err
		}
		if strings.ContainsFunc(u.Hostname(), func(r rune) bool { return r > 127 }) {
			return errors.New("cannot resolve: no such host")
		}
		return nil
	}
	for _, tc := range []struct{ host, asked string }{
		{"müller.example", "xn--mller-kva.example"},
		{"control.example", "control.example"},
	} {
		d := config.Domain{Host: tc.host}
		m := New([]config.Domain{d}, logger.New("error", "text"))
		var asked string
		m.client = &http.Client{Transport: f73731Transport(func(r *http.Request) (*http.Response, error) {
			asked = r.URL.Host
			return &http.Response{StatusCode: 200, Body: http.NoBody, Request: r}, nil
		})}
		m.checkDomain(context.Background(), d)
		res := m.Results()
		if len(res) != 1 || res[0].Host != tc.host || res[0].Status != "up" || asked != tc.asked {
			t.Errorf("%s: asked %q, results %+v; want one \"up\" result for the configured host", tc.host, asked, res)
		}
	}
}
