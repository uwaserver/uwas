package server

import (
	"bufio"
	"encoding/base64"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/notify"
)

// loginSMTP accepts one message, and only from a client that signed in.
func loginSMTP(t *testing.T, user, pass string) (addr string, delivered <-chan bool) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	got := make(chan bool, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		fmt.Fprint(c, "220 test\r\n")
		in, signedIn, inBody := bufio.NewScanner(c), false, false
		want := "AUTH PLAIN " + base64.StdEncoding.EncodeToString([]byte("\x00"+user+"\x00"+pass))
		for in.Scan() {
			switch l := in.Text(); {
			case inBody:
				if l == "." {
					inBody = false
					fmt.Fprint(c, "250 ok\r\n")
					got <- true
				}
			case strings.HasPrefix(l, "EHLO"):
				fmt.Fprint(c, "250-test\r\n250 AUTH PLAIN\r\n")
			case l == want:
				signedIn = true
				fmt.Fprint(c, "235 ok\r\n")
			case strings.HasPrefix(l, "AUTH"):
				fmt.Fprint(c, "535 wrong login\r\n")
			case l == "QUIT":
				fmt.Fprint(c, "221 bye\r\n")
				return
			case !signedIn:
				fmt.Fprint(c, "530 authentication required\r\n")
			case l == "DATA":
				inBody = true
				fmt.Fprint(c, "354 go on\r\n")
			default:
				fmt.Fprint(c, "250 ok\r\n")
			}
		}
	}()
	return ln.Addr().String(), got
}

// F73802: there was no way to give the login most mail providers ask for, so
// their servers refused every alert.
func TestAlertEmailSignsIn(t *testing.T) {
	send := func(user, pass string) (error, bool) {
		addr, delivered := loginSMTP(t, "alerts@example.com", "p4ss word")
		ch := alertChannels(config.AlertingConfig{EmailSMTP: addr, EmailTo: "admin@example.com", EmailFrom: "alerts@example.com", EmailUser: user, EmailPassword: pass})
		if len(ch) != 1 {
			t.Fatalf("channels: %+v", ch)
		}
		err := notify.Send(ch[0], notify.Message{Title: "test", Body: "b"})
		select {
		case <-delivered:
			return err, true
		default:
			return err, false
		}
	}
	if err, ok := send("", ""); err == nil || ok || !strings.Contains(err.Error(), "530") {
		t.Fatalf("control: without a login: %v, delivered %v", err, ok)
	}
	if err, ok := send("alerts@example.com", "wrong"); err == nil || ok {
		t.Errorf("wrong password: %v, delivered %v", err, ok)
	}
	if err, ok := send("alerts@example.com", "p4ss word"); err != nil || !ok {
		t.Errorf("right login: %v, delivered %v", err, ok)
	}
}
