package admin

import (
	"net/http"
	"testing"
)

// F73225: a recovery code copied with a space, or typed in capitals from paper,
// was refused, and each refusal counts towards the address lockout.
func TestRecoveryCodeSpelling(t *testing.T) {
	const code = "0a1b2c3d4e5f6789"
	try := func(sent string) int {
		s := testServer()
		s.config.Global.Admin.TOTPSecret = "JBSWY3DPEHPK3PXP"
		s.config.Global.Admin.RecoveryCodes = []string{hashRecoveryCode(code)}
		rec := serve(s, http.MethodPost, "/api/v1/auth/2fa/recover", string(mustJSON(map[string]string{"code": sent})))
		if (rec.Code == 200) != (s.config.Global.Admin.TOTPSecret == "") {
			t.Errorf("%q: status %d but TOTP secret %q", sent, rec.Code, s.config.Global.Admin.TOTPSecret)
		}
		return rec.Code
	}
	if try(code) != 200 || try("0a1b2c3d4e5f6788") != 401 || try("") != 401 || try(" ") != 401 {
		t.Fatal("control failed")
	}
	t.Log("CONTROL OK")
	bad := false
	for _, sent := range []string{" " + code + "\n", "0A1B2C3D4E5F6789", "0a1b 2c3d 4e5f 6789", "0A1B-2C3D-4E5F-6789"} {
		got := try(sent)
		t.Logf("EXPECTED: %q = 200\nACTUAL: %d", sent, got)
		bad = bad || got != 200
	}
	if bad {
		t.Fatal("PROBLEM CONFIRMED: the right code is refused for its spelling")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}

// F73226: deleting a job that is no longer in the crontab answered "removed"
// and was audited as a success.
func TestCronDeleteOfMissingJob(t *testing.T) {
	const tab = "# UWAS managed [a.example] job\n*/5 * * * * /bin/true\n"
	crontabWith(t, tab)
	s := testServer()
	del := func(schedule string) int {
		return serve(s, "DELETE", "/api/v1/cron", string(mustJSON(map[string]string{"schedule": schedule, "command": "/bin/true"}))).Code
	}
	missing := del("0 3 * * *")
	if got := del("*/5 * * * *"); got != 200 {
		t.Fatalf("control: existing job = %d", got)
	}
	t.Log("CONTROL OK")
	again := del("*/5 * * * *")
	t.Logf("EXPECTED: missing job = 404, second delete = 404\nACTUAL: %d, %d", missing, again)
	if missing != 404 || again != 404 {
		t.Fatal("PROBLEM CONFIRMED: deleting nothing is reported as a deletion")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
