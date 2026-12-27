package domain

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/webhook"
)

type firedEvent struct {
	event webhook.EventType
	host  any
}

// webhookDeps records the events the handler fires.
type webhookDeps struct {
	*addAliasDeps
	fired []firedEvent
}

func (d *webhookDeps) WebhookFire(e webhook.EventType, p map[string]any) {
	d.fired = append(d.fired, firedEvent{e, p["host"]})
}

func (d *webhookDeps) DomainFilePath(host string) (string, error) {
	return filepath.Join(filepath.Dir(d.file), host+".yaml"), nil
}

func (d *webhookDeps) AtomicWriteFile(path string, data []byte, perm os.FileMode) error {
	return os.WriteFile(path, data, perm)
}

func (d *webhookDeps) Reload() error { return nil }

// F73056: domain.update is offered on the Webhooks page and accepted as a
// subscription, but nothing ever fired it.
func TestDomainUpdateFiresWebhook(t *testing.T) {
	deps := &webhookDeps{addAliasDeps: newAddAliasDeps(t)}
	h := New(deps)
	do := func(handler http.HandlerFunc, host, body string) int {
		t.Helper()
		deps.fired = nil
		r := httptest.NewRequest(http.MethodPut, "/", strings.NewReader(body))
		r.SetPathValue("host", host)
		w := httptest.NewRecorder()
		handler(w, r)
		return w.Code
	}
	expect := func(what string, want ...firedEvent) {
		t.Helper()
		t.Logf("%s: EXPECTED: %v ACTUAL: %v", what, want, deps.fired)
		if len(deps.fired) != len(want) || (len(want) == 1 && deps.fired[0] != want[0]) {
			t.Errorf("%s: fired %v, want %v", what, deps.fired, want)
		}
	}

	// Control: the neighbouring event works.
	if code := do(h.Add, "", `{"host":"a.example","type":"static","ssl":{"mode":"off"}}`); code != http.StatusCreated {
		t.Fatalf("add: %d", code)
	}
	if len(deps.fired) != 1 || deps.fired[0] != (firedEvent{webhook.EventDomainAdd, "a.example"}) {
		t.Fatalf("control: add fired %v", deps.fired)
	}
	t.Log("CONTROL OK")

	if code := do(h.Update, "a.example", `{"cache":{"enabled":false}}`); code != http.StatusOK {
		t.Fatalf("update: %d", code)
	}
	expect("edit", firedEvent{webhook.EventDomainUpdate, "a.example"})

	if code := do(h.Update, "a.example", `{"host":"b.example"}`); code != http.StatusOK {
		t.Fatalf("rename: %d", code)
	}
	expect("rename", firedEvent{webhook.EventDomainUpdate, "b.example"})

	raw := `{"content":"host: b.example\ntype: static\nroot: ` + filepath.Join(deps.web, "a.example", "public_html") + `\nssl:\n  mode: \"off\"\n"}`
	if code := do(h.RawPut, "b.example", raw); code != http.StatusOK {
		t.Fatalf("raw save: %d", code)
	}
	expect("raw save", firedEvent{webhook.EventDomainUpdate, "b.example"})

	// A refused change is not an update.
	if code := do(h.Update, "nope.example", `{"cache":{"enabled":true}}`); code != http.StatusNotFound {
		t.Fatalf("unknown domain: %d", code)
	}
	expect("unknown domain")
	if code := do(h.Update, "b.example", `{"root":"/etc"}`); code != http.StatusBadRequest {
		t.Fatalf("root outside web root: %d", code)
	}
	expect("refused change")
}
