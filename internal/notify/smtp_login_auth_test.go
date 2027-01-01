package notify

import (
	"errors"
	"net/smtp"
	"testing"
)

func TestMailAuthPicksLoginWithoutPlain(t *testing.T) {
	newAuth := func(host string) *mailAuth {
		return &mailAuth{Auth: smtp.PlainAuth("", "u", "p", host), user: "u", pass: "p", host: host}
	}
	a := newAuth("smtp.office365.com")
	proto, first, err := a.Start(&smtp.ServerInfo{Name: "smtp.office365.com", TLS: true, Auth: []string{"LOGIN", "XOAUTH2"}})
	if err != nil || proto != "LOGIN" || first != nil {
		t.Fatalf("Start = %q %q %v", proto, first, err)
	}
	for _, want := range []string{"u", "p"} {
		if got, err := a.Next([]byte("?"), true); err != nil || string(got) != want {
			t.Errorf("Next = %q %v, want %q", got, err, want)
		}
	}
	if got, err := a.Next(nil, false); got != nil || err != nil {
		t.Errorf("end: %q %v", got, err)
	}
	if _, err := a.Next([]byte("?"), true); err == nil {
		t.Error("a third question was answered")
	}
	// PLAIN stays the choice where it is offered.
	proto, first, err = newAuth("mx.test").Start(&smtp.ServerInfo{Name: "mx.test", TLS: true, Auth: []string{"LOGIN", "PLAIN"}})
	if err != nil || proto != "PLAIN" || string(first) != "\x00u\x00p" {
		t.Errorf("PLAIN: %q %q %v", proto, first, err)
	}
	// No password in the clear.
	for _, mech := range []string{"LOGIN", "PLAIN"} {
		if _, _, err := newAuth("mx.test").Start(&smtp.ServerInfo{Name: "mx.test", Auth: []string{mech}}); err == nil {
			t.Errorf("%s without TLS was not refused", mech)
		}
	}
}

func TestHeloName(t *testing.T) {
	old := resolveHostname
	defer func() { resolveHostname = old }()
	for name, want := range map[string]string{"web1.example.com": "web1.example.com", "web1.example.com.": "web1.example.com", "web1": "localhost", "": "localhost", "a_b.test": "localhost", "x y.test": "localhost"} {
		resolveHostname = func() (string, error) { return name, nil }
		if got := heloName(); got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
	}
	resolveHostname = func() (string, error) { return "a.test", errors.New("x") }
	if got := heloName(); got != "localhost" {
		t.Errorf("error: %q", got)
	}
}
