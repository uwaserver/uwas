package wordpress

import (
	"os/exec"
	"strings"
	"testing"
)

// F73356: `wp core update` replaces the files only; without `core update-db`
// the site keeps the old database version until someone opens wp-admin.
func TestF73356UpdateCoreUpdatesDatabase(t *testing.T) {
	for _, c := range []struct {
		name, fail string
		want       []string
		wantErr    string
	}{
		{"both steps", "", []string{"core update", "core update-db"}, ""},
		{"control: failed files update stops", "core update", []string{"core update"}, "core update broke"},
		{"failed database update is reported", "core update-db", []string{"core update", "core update-db"}, "database"},
	} {
		t.Run(c.name, func(t *testing.T) {
			snap := saveHooks()
			defer restoreHooks(snap)
			execLookPathFn = fakeLookPathOK
			var ran []string
			execCommandFn = func(_ string, args ...string) *exec.Cmd {
				var words []string
				for _, a := range args {
					if !strings.HasPrefix(a, "--") {
						words = append(words, a)
					}
				}
				line := strings.Join(words, " ")
				ran = append(ran, line)
				if line == c.fail {
					return exec.Command("sh", "-c", "echo '"+line+" broke' >&2; exit 1")
				}
				return exec.Command("echo", "Success: "+line)
			}
			out, err := UpdateCore(t.TempDir())
			if strings.Join(ran, ",") != strings.Join(c.want, ",") {
				t.Errorf("ran %q, want %q", ran, c.want)
			}
			if c.wantErr == "" && (err != nil || !strings.Contains(out, "core update-db")) {
				t.Errorf("out = %q, err = %v", out, err)
			}
			if c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)) {
				t.Errorf("err = %v, want %q", err, c.wantErr)
			}
		})
	}
}
