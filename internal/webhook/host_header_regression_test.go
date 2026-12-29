package webhook

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type f73730Logger struct{}

func (f73730Logger) Debug(string, ...any) {}
func (f73730Logger) Info(string, ...any)  {}
func (f73730Logger) Warn(string, ...any)  {}
func (f73730Logger) Error(string, ...any) {}

// F73730: net/http takes the Host header from Request.Host and ignores one in
// the header map, so a webhook's custom Host header was accepted, stored and
// never sent.
func TestDeliverSendsCustomHostHeader(t *testing.T) {
	for _, tc := range []struct {
		name    string
		headers map[string]string
		host    string // "" = the address in the URL
	}{
		{"custom host", map[string]string{"Host": "hooks.example.com", "X-Env": "prod"}, "hooks.example.com"},
		{"lower case name", map[string]string{"host": "hooks.example.com", "X-Env": "prod"}, "hooks.example.com"},
		{"control_no_host", map[string]string{"X-Env": "prod"}, ""},
		{"control_empty_host", map[string]string{"Host": "", "X-Env": "prod"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := make(chan [2]string, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got <- [2]string{r.Host, r.Header.Get("X-Env")}
			}))
			defer srv.Close()
			m := &Manager{logger: f73730Logger{}}
			m.urlSafe = func(string) error { return nil }
			m.deliver(&queuedEvent{
				webhook: WebhookConfig{URL: srv.URL, Headers: tc.headers, RetryMax: -1, Timeout: 5 * time.Second},
				event:   Event{ID: "e", Type: EventTest},
			})
			want := tc.host
			if want == "" {
				want = strings.TrimPrefix(srv.URL, "http://")
			}
			select {
			case r := <-got:
				if r[0] != want || r[1] != "prod" {
					t.Fatalf("receiver saw Host %q, X-Env %q; want %q, prod", r[0], r[1], want)
				}
			default:
				t.Fatal("nothing delivered")
			}
		})
	}
}
