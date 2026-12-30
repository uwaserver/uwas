package notify

import (
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"
	"testing"
	"time"
)

// F73842: Telegram's answer repeats the message. Only its first 4 KB were read,
// so once a reply that is no JSON counts as a failure, a long alert that had
// been delivered was reported as failed and sent again.
func TestTelegramLongMessageIsDelivered(t *testing.T) {
	old, check := notifyHTTPClient, notifyURLSafetyCheck
	defer func() { notifyHTTPClient, notifyURLSafetyCheck = old, check }()
	notifyURLSafetyCheck = func(string) error { return nil }
	notifyHTTPClient = &http.Client{Transport: auditNotifyTransport(func(r *http.Request) (*http.Response, error) {
		var sent struct{ Text string }
		if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
			t.Error(err)
		}
		var reply strings.Builder
		reply.WriteString(`{"ok":true,"result":{"message_id":1,"text":"`)
		for _, c := range sent.Text { // Telegram escapes what is not ASCII
			if c < 0x80 && c != '\n' && c != '"' {
				reply.WriteRune(c)
			} else {
				reply.WriteString(`\u0131`)
			}
		}
		reply.WriteString(`"}}`)
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(reply.String()))}, nil
	})}
	for _, body := range []string{"short", strings.Repeat("ı", 3900)} {
		if err := sendTelegram("test", "1", Message{Title: "t", Body: body}); err != nil {
			t.Errorf("delivered message of %d bytes reported as failed: %v", len(body), err)
		}
	}
}

// F73843: a long title with a run of bytes that are not UTF-8 never got past
// that run: the loop added empty words until the memory was used up.
func TestMailSubjectInvalidUTF8(t *testing.T) {
	for _, bad := range []string{"\x80", "a" + strings.Repeat("\x80", 60)} {
		title := strings.Repeat("x", 42*30) + bad + "end"
		done := make(chan string, 1)
		go func() { done <- mailSubject(title) }()
		select {
		case got := <-done:
			text, err := new(mime.WordDecoder).DecodeHeader(strings.ReplaceAll(got, "\r\n ", " "))
			if err != nil || !strings.HasPrefix(text, "xxx") || !strings.HasSuffix(text, "end") {
				t.Errorf("subject %q: %v", text, err)
			}
		case <-time.After(5 * time.Second):
			panic("mailSubject does not end") // stops the loop with it
		}
	}
}
