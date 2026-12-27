package cloudflare

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeAptHost gives InstallCloudflared a PATH of fakes and its own key and
// source files. curl and aptGet are shell script bodies; $BIN is the PATH
// directory, where a successful install puts cloudflared.
func fakeAptHost(t *testing.T, curl, aptGet string) (keyring, list, bin string) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the automatic install is Linux only")
	}
	dir := t.TempDir()
	bin = filepath.Join(dir, "bin")
	if err := os.MkdirAll(filepath.Join(dir, "sources"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"sh", "tee", "mkdir", "mv", "rm", "cat", "chmod"} {
		p, err := exec.LookPath(tool)
		if err != nil {
			t.Skip(tool + " not available")
		}
		if err := os.Symlink(p, filepath.Join(bin, tool)); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{"curl": curl, "apt-get": aptGet, "lsb_release": "echo testcode"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\nBIN='"+bin+"'\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	origKey, origList := cloudflaredKeyring, cloudflaredAptList
	cloudflaredKeyring = filepath.Join(dir, "keyrings", "cloudflare-main.gpg")
	cloudflaredAptList = filepath.Join(dir, "sources", "cloudflared.list")
	t.Cleanup(func() { cloudflaredKeyring, cloudflaredAptList = origKey, origList })
	return cloudflaredKeyring, cloudflaredAptList, bin
}

const (
	// curl prints the key, also into a file named with -o.
	curlOK   = `out=; while [ $# -gt 0 ]; do [ "$1" = -o ] && { shift; out=$1; }; shift; done; if [ -n "$out" ]; then echo KEY > "$out"; else echo KEY; fi`
	curlFail = `echo 'curl: (6) Could not resolve host: pkg.cloudflare.com' >&2; exit 6`
	aptOK    = `[ "$1" = install ] && { printf '#!/bin/sh\necho cloudflared version 9.9.9\n' > "$BIN/cloudflared"; chmod 755 "$BIN/cloudflared"; }; exit 0`
	aptFail  = `[ "$1" = install ] && { echo 'E: Unable to locate package cloudflared' >&2; exit 100; }; echo "E: The repository 'testcode Release' does not have a Release file." >&2; exit 100`
)

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// F73161: "curl | tee" hid a failed key download, and a failed install left its
// apt source behind. Without a key or a release for the distribution, every
// later apt-get update on the server fails because of it.
func TestFailedCloudflaredInstallLeavesAptAlone(t *testing.T) {
	t.Run("control", func(t *testing.T) {
		keyring, list, _ := fakeAptHost(t, curlOK, aptOK)
		info, err := InstallCloudflared()
		if err != nil || !info.Installed || info.Version != "9.9.9" || !exists(keyring) || !exists(list) {
			t.Fatalf("control: a working install: info=%+v err=%v key=%v list=%v", info, err, exists(keyring), exists(list))
		}
		t.Log("CONTROL OK")
	})
	t.Run("key download fails", func(t *testing.T) {
		keyring, list, _ := fakeAptHost(t, curlFail, aptFail)
		_, err := InstallCloudflared()
		t.Logf("EXPECTED: curl's error, no apt source, no empty key\nACTUAL: err=%v source=%v key=%v", err, exists(list), exists(keyring))
		if err == nil || !strings.Contains(err.Error(), "Could not resolve host") || exists(list) || exists(keyring) {
			t.Fatal("PROBLEM CONFIRMED")
		}
		t.Log("PROBLEM NOT REPRODUCED")
	})
	t.Run("no release for the distribution", func(t *testing.T) {
		_, list, _ := fakeAptHost(t, curlOK, aptFail)
		_, err := InstallCloudflared()
		t.Logf("EXPECTED: apt's reason and no apt source left\nACTUAL: err=%v source=%v", err, exists(list))
		if err == nil || !strings.Contains(err.Error(), "does not have a Release file") || exists(list) {
			t.Fatal("PROBLEM CONFIRMED")
		}
		t.Log("PROBLEM NOT REPRODUCED")
	})
	t.Run("the owner's source and key stay", func(t *testing.T) {
		keyring, list, _ := fakeAptHost(t, curlFail, aptFail)
		if err := os.MkdirAll(filepath.Dir(keyring), 0o755); err != nil {
			t.Fatal(err)
		}
		for p, c := range map[string]string{keyring: "OWNKEY", list: "deb own"} {
			if err := os.WriteFile(p, []byte(c), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := InstallCloudflared(); err == nil {
			t.Fatal("control: the install must fail")
		}
		k, _ := os.ReadFile(keyring)
		l, _ := os.ReadFile(list)
		t.Logf("EXPECTED: OWNKEY, deb own\nACTUAL: %s, %s", k, l)
		if string(k) != "OWNKEY" || string(l) != "deb own" {
			t.Fatal("PROBLEM CONFIRMED")
		}
	})
}
