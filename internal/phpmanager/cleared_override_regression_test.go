package phpmanager

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/uwaserver/uwas/internal/logger"
)

// F73753: emptying a limit on the PHP page stored it as an empty override. PHP
// reads "memory_limit =" as 0, and there was no way back to the server's value.
func TestClearedNumericOverrideIsRemoved(t *testing.T) {
	m := New(logger.New("error", "text"))
	m.RegisterExistingDomain("s.example", "8.4", "unix:/run/php/x.sock", t.TempDir(), nil)
	set := func(k, v string) {
		t.Helper()
		if err := m.SetDomainConfig("s.example", k, v); err != nil {
			t.Fatal(err)
		}
	}
	set("memory_limit", "256M")
	if got := m.GetDomainConfig("s.example")["memory_limit"]; got != "256M" {
		t.Fatalf("control: memory_limit = %q", got)
	}
	// An empty text setting means something in PHP and is kept.
	set("session.cookie_domain", "")
	if _, ok := m.GetDomainConfig("s.example")["session.cookie_domain"]; !ok {
		t.Fatal("control: an empty text setting was dropped")
	}
	t.Log("CONTROL OK")

	set("memory_limit", "")
	v, ok := m.GetDomainConfig("s.example")["memory_limit"]
	t.Logf("EXPECTED: no memory_limit override\nACTUAL: present=%v value=%q", ok, v)
	if ok {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}

// F73765: PHP takes neither quotes nor a trailing comment for part of a value,
// the PHP Config page did, and marked such a limit as invalid.
func TestINIConfigValueWithoutQuotesAndComment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "php.ini")
	if err := os.WriteFile(path, []byte("[PHP]\nmax_execution_time = 30\nerror_reporting = E_ALL & ~E_DEPRECATED\n"+
		"memory_limit = 256M ; raised for the shop\npost_max_size=\"64M\"\ndate.timezone = 'Europe/Istanbul' ; local\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := parseINIConfig(path)
	if err != nil || cfg.MaxExecutionTime != "30" || cfg.ErrorReporting != "E_ALL & ~E_DEPRECATED" {
		t.Fatalf("control: %+v, %v", cfg, err)
	}
	t.Log("CONTROL OK")
	t.Logf("EXPECTED: 256M, 64M, Europe/Istanbul\nACTUAL: %s, %s, %s", cfg.MemoryLimit, cfg.PostMaxSize, cfg.Timezone)
	if cfg.MemoryLimit != "256M" || cfg.PostMaxSize != "64M" || cfg.Timezone != "Europe/Istanbul" {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
