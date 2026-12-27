package admin

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// F73126: the audit log is documented to hold all admin actions, but adding and
// removing SSH keys, deleting an SFTP account and creating one were recorded
// only when refused or failed.
func TestSFTPAccessChangesAreAudited(t *testing.T) {
	fakeChownOnPath(t)
	s, _ := sshKeyServer(t)
	do := func(method, path, body string) {
		t.Helper()
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		if rec.Code != 200 {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body)
		}
	}
	audited := func(action string) (n int) {
		for _, e := range s.auditBuf.Snapshot() {
			if e.Action == action && e.Success {
				n++
			}
		}
		return n
	}
	s.recordAuditR(nil, "control", "x", true)
	if audited("control") != 1 {
		t.Fatal("control: audit entries are not readable")
	}
	t.Log("CONTROL OK")
	const key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
	do("POST", "/api/v1/users/keys.example/ssh-keys", `{"public_key":"`+key+`"}`)
	do("DELETE", "/api/v1/users/keys.example/ssh-keys", `{"fingerprint":"`+key+`"}`)
	do("DELETE", "/api/v1/users/keys.example", "")
	for _, action := range []string{"ssh.keys.add", "ssh.keys.delete", "sftp.delete"} {
		if n := audited(action); n != 1 {
			t.Errorf("EXPECTED: one successful %s entry\nACTUAL: %d\nPROBLEM CONFIRMED", action, n)
		}
	}
	if !t.Failed() {
		t.Log("PROBLEM NOT REPRODUCED")
	}
}
