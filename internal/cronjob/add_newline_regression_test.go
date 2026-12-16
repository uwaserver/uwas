package cronjob

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// F72751: Add must insert a newline before the new entry if the existing
// crontab does not end with a newline.
func TestAddInsertsNewlineWhenExistingLacksTrailingNewline(t *testing.T) {
	origCmd := execCommandFn
	origGOOS := runtimeGOOS
	t.Cleanup(func() {
		execCommandFn = origCmd
		runtimeGOOS = origGOOS
	})
	runtimeGOOS = "linux"

	crontabContent := "0 0 * * * /usr/bin/backup" // no trailing newline
	var written string
	execCommandFn = func(name string, args ...string) *exec.Cmd {
		if len(args) > 0 && args[0] == "-l" {
			return exec.Command("printf", "%s", crontabContent)
		}
		if len(args) > 0 {
			if b, err := os.ReadFile(args[0]); err == nil {
				written = string(b)
			}
		}
		return exec.Command("true")
	}

	if err := Add(Job{
		Schedule: "* * * * *",
		Command:  "/bin/true",
		Domain:   "example.com",
	}); err != nil {
		t.Fatalf("Add failed: %v", err)
	}

	if !strings.Contains(written, "/usr/bin/backup\n"+uwasMarker) {
		t.Fatalf("existing line corrupted / missing newline before marker:\n%s", written)
	}
}
