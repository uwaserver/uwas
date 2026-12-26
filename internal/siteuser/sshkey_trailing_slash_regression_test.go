package siteuser

import (
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

// F72762: RemoveSSHKeyForWebDir and ListSSHKeysForWebDir must clean trailing
// slashes on webDir before taking filepath.Dir.
func TestSSHKeyWebDirTrailingSlash(t *testing.T) {
	oldExec := execCommandFn
	execCommandFn = func(string, ...string) *exec.Cmd { return exec.Command("true") }
	t.Cleanup(func() { execCommandFn = oldExec })
	dir := t.TempDir()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	pubKeyStr := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub)))

	webDir := filepath.Join(dir, "example.com", "public_html")
	sshDir := filepath.Join(dir, "example.com", ".ssh")
	if err := os.MkdirAll(webDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sshDir, "authorized_keys"), []byte(pubKeyStr+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if keys := ListSSHKeysForWebDir(webDir+"/", "example.com"); len(keys) != 1 {
		t.Fatalf("ListSSHKeysForWebDir with trailing slash = %d, want 1", len(keys))
	}
	if err := RemoveSSHKeyForWebDir(webDir+"/", "example.com", pubKeyStr); err != nil {
		t.Fatalf("RemoveSSHKeyForWebDir with trailing slash failed: %v", err)
	}
	if keys := ListSSHKeysForWebDir(webDir, "example.com"); len(keys) != 0 {
		t.Fatalf("expected 0 remaining keys, got %d", len(keys))
	}
}
