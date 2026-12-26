package notify

import (
	"bufio"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// F73019: a 301/302/303 answer turned the notification's POST into a GET
// without a body, and the 200 of the page it led to counted as a delivery. A
// 307/308 keeps the message and is still followed.
func TestRedirectThatDropsTheMessageIsAFailedDelivery(t *testing.T) {
	for _, code := range []int{307, 308, 301, 302, 303} {
		got := make(chan string, 1)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hook" {
				http.Redirect(w, r, "/final", code)
				return
			}
			b, _ := io.ReadAll(r.Body)
			got <- r.Method + " " + string(b)
		}))
		for _, ch := range []Channel{
			{Type: "webhook", Enabled: true, Config: map[string]string{"url": srv.URL + "/hook"}},
			{Type: "slack", Enabled: true, Config: map[string]string{"webhook_url": srv.URL + "/hook"}},
		} {
			err := Send(ch, Message{Level: "critical", Title: "T", Body: "alert-text", Source: "s"})
			delivered := false
			select {
			case m := <-got:
				delivered = strings.HasPrefix(m, "POST ") && strings.Contains(m, "alert-text")
			default:
			}
			t.Logf("%s %d: EXPECTED: err==nil only if delivered  ACTUAL: delivered=%v err=%v", ch.Type, code, delivered, err)
			if delivered != (err == nil) {
				t.Errorf("%s after %d: PROBLEM CONFIRMED: delivered=%v but err=%v", ch.Type, code, delivered, err)
			}
			if code >= 307 && !delivered {
				t.Fatalf("control: a %d redirect was not followed: %v", code, err)
			}
		}
		srv.Close()
		if code == 308 {
			t.Log("CONTROL OK")
		}
	}
}

// F73020: recipients written "Name <addr>", a form From already accepts, went
// into RCPT TO whole and the server refused the mail.
func TestRecipientsWithDisplayNames(t *testing.T) {
	for _, tc := range []struct{ to, rcpts string }{
		{"a@x.test, b@y.test", "<a@x.test> <b@y.test>"},
		{"Ops <ops@x.test>", "<ops@x.test>"},
		{`"Ops, Team" <ops@x.test>, b@y.test,`, "<ops@x.test> <b@y.test>"},
	} {
		addr, rcpts := strictSMTP(t)
		host, port, _ := net.SplitHostPort(addr)
		err := Send(Channel{Type: "email", Enabled: true, Config: map[string]string{
			"smtp_host": host, "smtp_port": port, "from": "UWAS <u@x.test>", "to": tc.to}},
			Message{Level: "info", Title: "T", Body: "B"})
		got := strings.Join(rcpts(), " ")
		t.Logf("%q: EXPECTED: %s  ACTUAL: %s (err=%v)", tc.to, tc.rcpts, got, err)
		if err != nil || got != tc.rcpts {
			t.Errorf("%q: PROBLEM CONFIRMED: accepted recipients %q, err %v", tc.to, got, err)
		}
	}
	if err := Send(Channel{Type: "email", Enabled: true, Config: map[string]string{
		"smtp_host": "127.0.0.1", "to": " , "}}, Message{}); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("empty list: err = %v, want ErrInvalidConfig", err)
	}
}

// strictSMTP accepts one message and, as real servers do, only recipients that
// are a bare address.
func strictSMTP(t *testing.T) (addr string, accepted func() []string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var rcpts []string
	done := make(chan struct{})
	go func() {
		defer close(done)
		c, err := ln.Accept()
		ln.Close()
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		tp := newTextConn(c)
		tp.reply("220 fake")
		for {
			line, err := tp.line()
			if err != nil {
				return
			}
			switch {
			case strings.HasPrefix(line, "RCPT TO:"):
				a := strings.TrimPrefix(line, "RCPT TO:")
				if strings.Count(a, "<") != 1 || strings.ContainsAny(a, " \",") {
					tp.reply("501 bad address")
					continue
				}
				rcpts = append(rcpts, a)
				tp.reply("250 ok")
			case line == "DATA":
				tp.reply("354 go")
				for line != "." {
					if line, err = tp.line(); err != nil {
						return
					}
				}
				tp.reply("250 ok")
			case line == "QUIT":
				tp.reply("221 bye")
				return
			default:
				tp.reply("250 ok")
			}
		}
	}()
	return ln.Addr().String(), func() []string { <-done; return rcpts }
}

type textConn struct {
	c net.Conn
	r *bufio.Reader
}

func newTextConn(c net.Conn) *textConn { return &textConn{c, bufio.NewReader(c)} }

func (t *textConn) reply(s string) { _, _ = io.WriteString(t.c, s+"\r\n") }

func (t *textConn) line() (string, error) {
	s, err := t.r.ReadString('\n')
	return strings.TrimRight(s, "\r\n"), err
}
