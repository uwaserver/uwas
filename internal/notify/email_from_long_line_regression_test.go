package notify

import (
	"io"
	"mime/quotedprintable"
	"net/mail"
	"net/smtp"
	"strings"
	"testing"
)

func rawEmail(t *testing.T, from, body string) string {
	t.Helper()
	orig, origHost := smtpSendMailFn, notifyHostSafetyCheck
	t.Cleanup(func() { smtpSendMailFn, notifyHostSafetyCheck = orig, origHost })
	notifyHostSafetyCheck = func(string) error { return nil }
	var raw []byte
	smtpSendMailFn = func(_ string, _ smtp.Auth, _ string, _ []string, msg []byte) error {
		raw = msg
		return nil
	}
	if err := sendEmail(map[string]string{"smtp_host": "mail.example.com", "from": from, "to": "admin@example.com"},
		Message{Level: "warning", Title: "Cron job failed", Body: body, Source: "a.example"}); err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// F73262: the sender's display name went out as raw 8-bit text. RFC 5322 header
// fields are ASCII; other text needs RFC 2047 encoding, as the subject and the
// recipients already get.
func TestEmailFromNameIsEncoded(t *testing.T) {
	if raw := rawEmail(t, "UWAS Alerts <alerts@example.com>", "x"); !strings.Contains(raw, "From: UWAS Alerts <alerts@example.com>\r\n") {
		t.Fatalf("control: %q", raw)
	}
	t.Log("CONTROL OK")
	raw := rawEmail(t, "Sunucu Uyarıları <alerts@example.com>", "x")
	header, _, _ := strings.Cut(raw, "\r\n\r\n")
	for _, r := range header {
		if r > 127 {
			t.Fatalf("EXPECTED: an ASCII header ACTUAL: %q PROBLEM CONFIRMED", header)
		}
	}
	m, err := mail.ReadMessage(strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	a, err := m.Header.AddressList("From")
	if err != nil || a[0].Name != "Sunucu Uyarıları" || a[0].Address != "alerts@example.com" {
		t.Fatalf("From = %v, %v", a, err)
	}
}

// F73263: a line may have at most 998 bytes (RFC 5322, 2.1.1); mail servers
// refuse longer ones. A failed cron job's alert carries its whole command line.
func TestEmailBodyLinesStayWithinLimit(t *testing.T) {
	longest := func(raw string) (n int) {
		for _, l := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
			n = max(n, len(l))
		}
		return n
	}
	if raw := rawEmail(t, "a@example.com", "short = ü"); longest(raw) > 998 || !strings.Contains(raw, "\r\n\r\nshort = ü\n") {
		t.Fatalf("control: %q", raw)
	}
	t.Log("CONTROL OK")
	body := "cron job failed: curl 'https://a.example/?q=ü&" + strings.Repeat("x=1&", 500) + "' (exit 1)\nsecond line"
	raw := rawEmail(t, "a@example.com", body)
	if n := longest(raw); n > 998 {
		t.Fatalf("EXPECTED: lines of at most 998 bytes ACTUAL: %d PROBLEM CONFIRMED", n)
	}
	m, err := mail.ReadMessage(strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if enc := m.Header.Get("Content-Transfer-Encoding"); enc != "quoted-printable" {
		t.Fatalf("Content-Transfer-Encoding = %q", enc)
	}
	got, err := io.ReadAll(quotedprintable.NewReader(m.Body))
	if err != nil || strings.ReplaceAll(string(got), "\r\n", "\n") != body+"\n\nSource: a.example" {
		t.Fatalf("decoded body = %q, %v", got, err)
	}
}
