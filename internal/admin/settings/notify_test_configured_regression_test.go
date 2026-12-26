package settings

import (
	"errors"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/notify"
)

// F73014: the panel's "Send Test Notification" button posts without a body and
// says it tests every configured channel, but the endpoint only understood one
// submitted channel, so the button always failed with "invalid JSON: EOF".
func TestNotifyTestWithoutBodyTestsConfiguredChannels(t *testing.T) {
	var sent []notify.Channel
	fail := map[string]error{}
	orig := sendNotification
	sendNotification = func(ch notify.Channel, _ notify.Message) error {
		sent = append(sent, ch)
		return fail[ch.Type]
	}
	t.Cleanup(func() { sendNotification = orig })
	d := &stubDeps{}
	post := func(body string) *httptest.ResponseRecorder {
		sent = nil
		rec := httptest.NewRecorder()
		New(d).NotifyTest(rec, httptest.NewRequest("POST", "/api/v1/notify/test", strings.NewReader(body)))
		return rec
	}

	if rec := post(""); rec.Code != 400 || !strings.Contains(rec.Body.String(), "no notification channel") {
		t.Errorf("nothing configured: %d %s", rec.Code, rec.Body)
	}
	d.cfg.Global.Alerting = config.AlertingConfig{
		WebhookURL: "https://hook.example/x", SlackURL: "https://slack.example/y",
		TelegramToken: "tok", TelegramChatID: "42",
		EmailSMTP: "mail.example:2525", EmailFrom: "a@example.com", EmailTo: "b@example.com",
	}
	want := []notify.Channel{
		{Type: "webhook", Enabled: true, Config: map[string]string{"url": "https://hook.example/x"}},
		{Type: "slack", Enabled: true, Config: map[string]string{"webhook_url": "https://slack.example/y"}},
		{Type: "telegram", Enabled: true, Config: map[string]string{"bot_token": "tok", "chat_id": "42"}},
		{Type: "email", Enabled: true, Config: map[string]string{"smtp_host": "mail.example", "smtp_port": "2525", "from": "a@example.com", "to": "b@example.com"}},
	}
	if rec := post(""); rec.Code != 200 || !reflect.DeepEqual(sent, want) {
		t.Errorf("configured: %d %s\nsent %v\nwant %v", rec.Code, rec.Body, sent, want)
	}
	// One failing channel is named and does not keep the others from the test.
	fail["slack"] = errors.New("boom")
	if rec := post(""); rec.Code != 500 || !strings.Contains(rec.Body.String(), "slack: boom") || len(sent) != 4 {
		t.Errorf("one failing: %d %s, %d sent", rec.Code, rec.Body, len(sent))
	}
	// controls: a submitted channel is tested alone, a broken body is refused
	if rec := post(`{"type":"webhook","config":{"url":"https://other.example/"}}`); rec.Code != 200 || len(sent) != 1 || sent[0].Config["url"] != "https://other.example/" {
		t.Errorf("submitted channel: %d, sent %v", rec.Code, sent)
	}
	if rec := post("not json"); rec.Code != 400 || len(sent) != 0 {
		t.Errorf("broken body: %d, sent %v", rec.Code, sent)
	}
}
