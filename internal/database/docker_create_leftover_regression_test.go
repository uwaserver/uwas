package database

import (
	"os/exec"
	"strings"
	"testing"
)

// F73042: when the port is taken `docker run -d` creates the container, prints
// its ID and then fails to start it. The leftover made every retry, also with a
// free port, fail with "already exists".
func TestCreateDockerDBRemovesContainerThatDidNotStart(t *testing.T) {
	orig := dockerExecCommandFn
	t.Cleanup(func() { dockerExecCommandFn = orig })
	id := strings.Repeat("ab12", 16)
	var names []string // containers on the fake daemon
	var removed []string
	reply := ""
	fail := false
	dockerExecCommandFn = func(_ string, a ...string) *exec.Cmd {
		switch a[0] {
		case "ps":
			return exec.Command("printf", "%s", strings.Join(names, "\n"))
		case "run":
			if fail {
				if strings.Contains(reply, id) {
					names = append(names, "uwas-db-shop")
				}
				return exec.Command("sh", "-c", `printf '%s\n' "$1"; exit 125`, "sh", reply)
			}
			return exec.Command("echo", id)
		case "rm":
			removed = append(removed, strings.Join(a[1:], " "))
			names = nil
		}
		return exec.Command("true")
	}
	if _, err := CreateDockerDB(EngineMariaDB, "shop", 3307, "x", ""); err != nil || removed != nil {
		t.Fatalf("control: %v, removed %v", err, removed)
	}
	t.Log("CONTROL OK")

	fail, reply = true, id+"\ndocker: Error response from daemon: Bind for 127.0.0.1:3306 failed: port is already allocated."
	if _, err := CreateDockerDB(EngineMariaDB, "shop", 3306, "x", ""); err == nil || !strings.Contains(err.Error(), "port is already allocated") {
		t.Fatalf("a failed start must be reported with its reason: %v", err)
	}
	fail = false
	if _, err := CreateDockerDB(EngineMariaDB, "shop", 3307, "x", ""); err != nil {
		t.Errorf("EXPECTED: retry with a free port works\nACTUAL: %v\nPROBLEM CONFIRMED", err)
	}
	if len(removed) != 1 || !strings.HasSuffix(removed[0], id) || strings.Contains(removed[0], "-f") {
		t.Errorf("removed %v, want only the container this call created, never a running one", removed)
	}

	// Another request took the name first: nothing was created here, so
	// nothing may be removed. The message names that other container's ID.
	removed, fail = nil, true
	reply = `docker: Error response from daemon: Conflict. The container name "/uwas-db-shop" is already in use by container "` + id + `".`
	if _, err := CreateDockerDB(EngineMariaDB, "shop", 3306, "x", ""); err == nil || removed != nil {
		t.Errorf("name conflict: err %v, removed %v", err, removed)
	}
}
