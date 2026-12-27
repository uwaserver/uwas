package auth

import (
	"testing"
	"time"
)

// F73187: session_ttl set back to 0 (the 24h default) in the settings kept the
// former value until a restart.
func TestSessionTTLBackToDefault(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	if _, err := m.CreateUser("bob", "", "correct horse battery", RoleUser, nil); err != nil {
		t.Fatal(err)
	}
	hours := func(ttl int) int {
		m.SetSessionTTL(ttl)
		s, err := m.Authenticate("bob", "correct horse battery")
		if err != nil {
			t.Fatal(err)
		}
		return int(time.Until(s.ExpiresAt).Round(time.Hour).Hours())
	}
	if h := hours(720); h != 720 {
		t.Fatalf("control: %d hours", h)
	}
	t.Log("CONTROL OK")
	if h := hours(0); h != 24 {
		t.Errorf("EXPECTED: 24 hours\nACTUAL: %d hours\nPROBLEM CONFIRMED", h)
	}
}
