package notify

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestAuditTelegramCompletion(t *testing.T) {
	old, check := notifyHTTPClient, notifyURLSafetyCheck
	oldHost, oldIP := resolveHostname, resolveServerIP
	defer func() {
		notifyHTTPClient, notifyURLSafetyCheck = old, check
		resolveHostname, resolveServerIP = oldHost, oldIP
		resetServerIdentityForTest()
	}()
	resolveHostname = func() (string, error) { return "test", nil }
	resolveServerIP = func() string { return "" }
	resetServerIdentityForTest()
	notifyURLSafetyCheck = func(string) error { return nil }
	reply := `{"ok":true}`
	notifyHTTPClient = &http.Client{Transport: auditNotifyTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(reply))}, nil
	})}
	run := func() error { return sendTelegram("test", "1", Message{}) }
	if err := run(); err != nil {
		t.Fatal("control", err)
	}
	t.Log("CONTROL OK")
	reply = "<html>service unavailable</html>"
	err := run()
	t.Log("EXPECTED: delivery error ACTUAL:", err)
	if err == nil {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
