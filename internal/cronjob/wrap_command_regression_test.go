package cronjob

import (
	"os/exec"
	"strings"
	"testing"
)

// F72750: WrapCommand must shell-escape single quotes inside the JSON -d argument.
func TestWrapCommandShellEscapesSingleQuotes(t *testing.T) {
	m := NewMonitor("")
	wrapped := m.WrapCommand("example.com", "* * * * *", "php -r 'echo 1;'")
	curlPart := strings.SplitN(wrapped, " 2>&1 || ", 2)[0]
	if out, err := exec.Command("sh", "-n", "-c", curlPart).CombinedOutput(); err != nil {
		t.Fatalf("curl part invalid shell syntax: %v (%s)\n%s", err, out, curlPart)
	}
	if !strings.Contains(curlPart, `'\''`) {
		t.Fatalf("expected single quotes to be escaped in -d payload: %s", curlPart)
	}
}
