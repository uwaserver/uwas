package cli

import (
	"errors"
	"os"
	"os/exec"
	"testing"
)

// F72791: `uwas doctor --fix` ignored the result of its repair commands and
// printed "Auto-fixed" for a service that did not start (e.g. without root).
func TestDoctorFixReportsFailedRepair(t *testing.T) {
	c, l, s, m := doctorExecCommand, doctorExecLookPath, doctorOsStat, installOsMkdirAll
	t.Cleanup(func() { doctorExecCommand, doctorExecLookPath, doctorOsStat, installOsMkdirAll = c, l, s, m })
	doctorOsStat = func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }
	doctorExecLookPath = func(f string) (string, error) { return "/fake/" + f, nil }

	for _, tc := range []struct {
		cmd      string
		mkdirErr error
		want     string
	}{{"true", nil, "fixed"}, {"false", errors.New("permission denied"), "fail"}} {
		doctorExecCommand = func(string, ...string) *exec.Cmd { return exec.Command(tc.cmd) }
		installOsMkdirAll = func(string, os.FileMode) error { return tc.mkdirErr }
		for _, got := range []cliCheck{checkCLI_PHPFPM(true), checkCLI_MySQL(true), checkCLI_WebRoot(true)} {
			if got.status != tc.want || (tc.want == "fail" && (got.fix != "" || got.howTo == "")) {
				t.Errorf("repair command %q: %+v, want status %s", tc.cmd, got, tc.want)
			}
		}
	}
}
