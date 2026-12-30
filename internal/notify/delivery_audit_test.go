package notify

import (
	"io"
	"mime"
	"net/http"
	"net/mail"
	"strings"
	"testing"
)

var _ = http.MethodGet
var _ = io.Discard
var _ = mime.WordDecoder{}
var _ = mail.Address{}

func TestAuditLongSubject(t *testing.T) {
	_, normal := captureEmail(t, "a@example.com", "short")
	if normal.Header.Get("Subject") != "[UWAS] CRITICAL: short" {
		t.Fatal("control")
	}
	t.Log("CONTROL OK")
	title := strings.Repeat("x", 1100)
	_, m := captureEmail(t, "a@example.com", title)
	subject := m.Header.Get("Subject")
	got := len(subject)
	t.Log("EXPECTED: folded or encoded subject ACTUAL header bytes:", got)
	if got > 998 && !strings.Contains(subject, "=?") {
		t.Fatal("PROBLEM CONFIRMED")
	}
	decoded, err := new(mime.WordDecoder).DecodeHeader(subject)
	if err != nil || decoded != "[UWAS] CRITICAL: "+title {
		t.Fatal(decoded, err)
	}
	t.Log("PROBLEM NOT REPRODUCED")
}

func TestAuditRecipientGroup(t *testing.T) {
	if len(splitRecipients("a@example.com,b@example.com")) != 2 {
		t.Fatal("control")
	}
	t.Log("CONTROL OK")
	got := splitRecipients("Ops: a@example.com, b@example.com;")
	actual := strings.Join(got, "|")
	t.Log("EXPECTED: two bare addresses ACTUAL:", actual)
	if actual != "a@example.com|b@example.com" {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}

type auditNotifyTransport func(*http.Request) (*http.Response, error)

func (f auditNotifyTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestAuditMultipleChoices(t *testing.T) {
	old, check := notifyHTTPClient, notifyURLSafetyCheck
	defer func() { notifyHTTPClient, notifyURLSafetyCheck = old, check }()
	notifyURLSafetyCheck = func(string) error { return nil }
	code := 200
	notifyHTTPClient = &http.Client{Transport: auditNotifyTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("choose endpoint"))}, nil
	})}
	run := func() error { return sendWebhook("https://example.test/notify", Message{}) }
	if err := run(); err != nil {
		t.Fatal("control", err)
	}
	t.Log("CONTROL OK")
	code = 300
	err := run()
	t.Log("EXPECTED: delivery error ACTUAL:", err)
	if err == nil {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
