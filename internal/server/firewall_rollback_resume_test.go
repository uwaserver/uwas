package server

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/firewall"
	"github.com/uwaserver/uwas/internal/logger"
)

// The other tests start servers too and must never act on this host's file.
func init() { firewallRollbackFile = "" }

// F73590: a start picks up the unconfirmed firewall enable of the process
// before it, also when it then fails because a port is taken.
func TestStartRollsBackUnconfirmedFirewall(t *testing.T) {
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	if err := os.WriteFile(filepath.Join(dir, "ufw"), []byte("#!/bin/sh\necho \"$*\" >> '"+calls+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	orig := firewallRollbackFile
	firewallRollbackFile = filepath.Join(dir, "firewall-rollback")
	t.Cleanup(func() { firewallRollbackFile = orig; firewall.ResumeRollback("") })
	if err := os.WriteFile(firewallRollbackFile, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	s := New(&config.Config{Global: config.GlobalConfig{
		HTTPListen: ln.Addr().String(), WorkerCount: "1", LogLevel: "error", LogFormat: "text",
	}}, logger.New("error", "text"))
	if err := s.Start(); err == nil {
		t.Fatal("control: Start succeeded on a taken port")
	}
	data, _ := os.ReadFile(calls)
	if !strings.Contains(string(data), "disable") {
		t.Fatalf("PROBLEM CONFIRMED: the firewall stays enabled; ufw calls: %q", data)
	}
	if _, err := os.Stat(firewallRollbackFile); !os.IsNotExist(err) {
		t.Fatalf("state left behind: %v", err)
	}
}
