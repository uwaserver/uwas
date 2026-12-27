//go:build unix

package database

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeBin(t *testing.T, scripts map[string]string) {
	t.Helper()
	dir := t.TempDir()
	for name, body := range scripts {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
}

func get(h http.HandlerFunc) (int, string) {
	w := httptest.NewRecorder()
	h(w, httptest.NewRequest(http.MethodGet, "/", nil))
	return w.Code, w.Body.String()
}

// F73246: a running server that refuses UWAS's login (`mysqladmin ping` still
// answers) was listed as one with no databases, and the reason was only in the
// debug log.
func TestListReportsAFailedDatabaseList(t *testing.T) {
	h := New(readonlyTestDeps{})
	fakeBin(t, map[string]string{"mysqladmin": "exit 0\n", "mariadb": "echo 'shop\t1.00\t2'\n"})
	if code, body := get(h.List); code != 200 || !strings.Contains(body, `"shop"`) {
		t.Fatalf("control: %d %s", code, body)
	}
	fakeBin(t, nil)
	if code, body := get(h.List); code != 200 || !strings.Contains(body, `"items":[]`) {
		t.Fatalf("control: not installed: %d %s", code, body)
	}
	t.Log("CONTROL OK")
	fakeBin(t, map[string]string{"mysqladmin": "exit 0\n", "mariadb": "echo 'ERROR 1698 (28000): Access denied for user' >&2\nexit 1\n"})
	if code, body := get(h.List); code != 500 || !strings.Contains(body, "Access denied") {
		t.Errorf("EXPECTED: 500 with the server's reason\nACTUAL: %d %s\nPROBLEM CONFIRMED", code, body)
	}
}

// F73247: with Docker installed but its daemon not answering, the answer was
// the one for a host without Docker, and the page said to install it.
func TestDockerListTellsStoppedFromMissing(t *testing.T) {
	h := New(readonlyTestDeps{})
	fakeBin(t, nil)
	if code, body := get(h.DockerList); code != 200 || !strings.Contains(body, `"docker":false`) || strings.Contains(body, `"installed":true`) {
		t.Fatalf("control: no docker: %d %s", code, body)
	}
	t.Log("CONTROL OK")
	fakeBin(t, map[string]string{"docker": "echo 'Cannot connect to the Docker daemon' >&2\nexit 1\n"})
	if code, body := get(h.DockerList); code != 200 || !strings.Contains(body, `"docker":false`) || !strings.Contains(body, `"installed":true`) {
		t.Errorf("EXPECTED: docker:false, installed:true\nACTUAL: %d %s\nPROBLEM CONFIRMED", code, body)
	}
}

// F73248: the query console answered every failed query with "query execution
// failed"; the write console next to it gives the server's message.
func TestExploreQueryGivesTheServersMessage(t *testing.T) {
	orig := runExplorerQuery
	t.Cleanup(func() { runExplorerQuery = orig })
	query := func(out string, err error) (int, string) {
		runExplorerQuery = func(string) (string, error) { return out, err }
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"sql":"SELECT nme FROM t"}`))
		r.SetPathValue("db", "shopdb")
		w := httptest.NewRecorder()
		New(readonlyTestDeps{}).ExploreQuery(w, r)
		return w.Code, w.Body.String()
	}
	if code, body := query("nme\nx\n", nil); code != 200 {
		t.Fatalf("control: %d %s", code, body)
	}
	t.Log("CONTROL OK")
	code, body := query("", errors.New("mariadb error: exit status 1 — output: ERROR 1054 (42S22) at line 2: Unknown column 'nme' in 'field list'\n"))
	if code != 400 || !strings.Contains(body, "Unknown column") || strings.Contains(body, "exit status") {
		t.Errorf("EXPECTED: 400 with the server's message\nACTUAL: %d %s\nPROBLEM CONFIRMED", code, body)
	}
	// Anything that is not the server's message stays in the log.
	if code, body := query("", errors.New("fork/exec /usr/bin/mariadb: no such file")); code != 400 || strings.Contains(body, "/usr/bin") {
		t.Errorf("client failure: %d %s", code, body)
	}
}
