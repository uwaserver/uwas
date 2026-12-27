//go:build unix

package backup

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func hostSigner(t *testing.T, kind string) ssh.Signer {
	t.Helper()
	var key any
	var err error
	switch kind {
	case "ed25519":
		_, key, err = ed25519.GenerateKey(rand.Reader)
	case "ecdsa":
		key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	default:
		key, err = rsa.GenerateKey(rand.Reader, 2048)
	}
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// F73240: a server offers one host key per type, and known_hosts usually holds
// only the one ssh stored (ed25519). The client did not ask for that type, got
// the ECDSA key and refused the backup as a changed host key.
func TestSFTPUsesTheHostKeyTypeInKnownHosts(t *testing.T) {
	keys := map[string]ssh.Signer{}
	for _, k := range []string{"ed25519", "ecdsa", "rsa"} {
		keys[k] = hostSigner(t, k)
	}
	host, port := startShellSSHServer(t, keys["ed25519"], keys["ecdsa"], keys["rsa"])
	addr := knownhosts.Normalize(net.JoinHostPort(host, strconv.Itoa(port)))
	old := knownHostsPathOverride
	t.Cleanup(func() { knownHostsPathOverride = old })

	for _, tc := range []struct {
		name  string
		known []ssh.Signer
		ok    bool
	}{
		{"control: every key", []ssh.Signer{keys["ed25519"], keys["ecdsa"], keys["rsa"]}, true},
		{"control: only ecdsa", []ssh.Signer{keys["ecdsa"]}, true},
		{"control: changed ed25519 key", []ssh.Signer{hostSigner(t, "ed25519")}, false},
		{"control: unknown host", nil, false},
		{"only ed25519", []ssh.Signer{keys["ed25519"]}, true},
		{"only rsa", []ssh.Signer{keys["rsa"]}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			knownHostsPathOverride = filepath.Join(t.TempDir(), "known_hosts")
			var lines []string
			for _, s := range tc.known {
				lines = append(lines, knownhosts.Line([]string{addr}, s.PublicKey()))
			}
			if err := os.WriteFile(knownHostsPathOverride, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			err := NewSFTPProvider(host, port, "u", "", "p", t.TempDir(), false).
				Upload(context.Background(), "uwas-backup-1.tar.gz", strings.NewReader("data"))
			if (err == nil) != tc.ok {
				t.Fatalf("EXPECTED: accepted=%v\nACTUAL: %v\nPROBLEM CONFIRMED", tc.ok, err)
			}
			t.Log("CONTROL OK")
		})
	}
}

// F73242: a key_file that could not be used was left out without a word, and
// the backup failed with "no SSH auth method configured (set key_file or
// password)" although key_file was set.
func TestSFTPNamesTheKeyFileProblem(t *testing.T) {
	dir := t.TempDir()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "", []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	locked := filepath.Join(dir, "locked")
	if err := os.WriteFile(locked, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	try := func(key, password string) error {
		host, port := startShellSSHServer(t)
		_, err := NewSFTPProvider(host, port, "u", key, password, dir, true).List(context.Background())
		return err
	}
	if err := try("", ""); err == nil || !strings.Contains(err.Error(), "no SSH auth method configured") {
		t.Fatalf("control: nothing configured: %v", err)
	}
	if err := try(locked, "p"); err != nil {
		t.Fatalf("control: the password still works beside a bad key: %v", err)
	}
	t.Log("CONTROL OK")
	for _, tc := range []struct{ key, password, want string }{
		{filepath.Join(dir, "gone"), "", "no such file"},
		{locked, "", "passphrase"},
		{locked, "wrong", "passphrase"},
	} {
		if err := try(tc.key, tc.password); err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), tc.key) {
			t.Errorf("EXPECTED: an error naming %s and %q\nACTUAL: %v\nPROBLEM CONFIRMED", tc.key, tc.want, err)
		}
	}
}
