//go:build unix

package database

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The Databases page's Import feeds an uploaded dump to the client as root.
// Without --binary-mode a dump line "\! cmd" or "system cmd" ran cmd as the
// UWAS process (proved against MariaDB 11.8 and MySQL 8.4 clients).
func TestImportDatabaseDisablesClientCommands(t *testing.T) {
	dir := t.TempDir()
	argv := filepath.Join(dir, "argv")
	bin := filepath.Join(dir, "mariadb")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" >"+argv+"\ncat >/dev/null\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	oldLook, oldCmd := execLookPathFn, execCommandFn
	execLookPathFn = func(string) (string, error) { return bin, nil }
	execCommandFn = exec.Command
	t.Cleanup(func() { execLookPathFn, execCommandFn = oldLook, oldCmd })

	if err := ImportDatabase("shop", []byte("CREATE TABLE t (i int);\n")); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(argv)
	if !strings.Contains(string(got), "--binary-mode\n") {
		t.Errorf("import client args %q lack --binary-mode", got)
	}
}

// Same for a Docker-hosted database: the client runs inside the container.
func TestDockerDBImportDisablesClientCommands(t *testing.T) {
	old := dockerExecCommandFn
	t.Cleanup(func() { dockerExecCommandFn = old })
	var script string
	dockerExecCommandFn = func(_ string, args ...string) *exec.Cmd {
		script = args[len(args)-1]
		return exec.Command("sh", "-c", "cat >/dev/null")
	}
	if err := DockerDBImport("db1", "shop", []byte("CREATE TABLE t (i int);\n")); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(script, "--binary-mode"); n != 2 {
		t.Errorf("docker import script %q: --binary-mode on %d of 2 client branches", script, n)
	}
}
