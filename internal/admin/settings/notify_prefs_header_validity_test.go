package settings

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

// F70800/F70801: PUT /settings/notifications refuses webhook headers net/http
// cannot send (a name that is not an HTTP token, a value with a control
// character) and names that differ only in case, as the webhook create
// endpoint does; such a webhook saved here failed every delivery or silently
// dropped one of its values.
func TestNotifyPrefsRejectsUnsendableWebhookHeaders(t *testing.T) {
	wh := func(hdrs string) string {
		return `{"webhooks":[{"url":"https://h.example/x","events":["domain.add"],"headers":` + hdrs + `}]}`
	}
	for name, body := range map[string]string{
		"space in name":   wh(`{"X Token":"a"}`),
		"colon in name":   wh(`{"X-Token:":"a"}`),
		"empty name":      wh(`{"":"a"}`),
		"NUL in value":    wh(`{"X-Token":"a\u0000b"}`),
		"DEL in value":    wh(`{"X-Token":"a\u007fb"}`),
		"case-only dup":   wh(`{"X-Token":"a","x-token":"b"}`),
		"bad on 2nd hook": `{"webhooks":[{"url":"https://h.example/x","events":["domain.add"]},{"url":"https://h.example/y","events":["domain.add"],"headers":{"Bad Name":"v"}}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			d := &stubDeps{}
			d.cfg.Global.Webhooks = []config.WebhookConfig{{URL: "https://old.example/e", Events: []string{"domain.add"}}}
			before := append([]config.WebhookConfig(nil), d.cfg.Global.Webhooks...)
			rec := httptest.NewRecorder()
			New(d).NotifyPrefsPut(rec, httptest.NewRequest(http.MethodPut, "/", strings.NewReader(body)))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", rec.Code)
			}
			if !reflect.DeepEqual(d.cfg.Global.Webhooks, before) {
				t.Fatalf("webhooks changed by a refused update: %#v", d.cfg.Global.Webhooks)
			}
		})
	}
	t.Run("control: tab, empty and UTF-8 values and distinct names saved", func(t *testing.T) {
		d := &stubDeps{}
		rec := httptest.NewRecorder()
		New(d).NotifyPrefsPut(rec, httptest.NewRequest(http.MethodPut, "/", strings.NewReader(wh(`{"X-A":"a\tb","X-B":"","x-c":"çğü"}`))))
		if rec.Code != http.StatusOK || len(d.cfg.Global.Webhooks) != 1 || len(d.cfg.Global.Webhooks[0].Headers) != 3 {
			t.Fatalf("status = %d stored = %#v, want 200 with 3 headers", rec.Code, d.cfg.Global.Webhooks)
		}
	})
}
