package admin

import (
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/apps"
)

func rollbackTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeRollbackFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// F73130 (regression): git looks for a repository in the parent directories
// too. For an app whose work dir lies inside another checkout (a monorepo) but
// is no repository itself, a refused deploy "rolled back" that outer repository
// with `git reset --hard`, discarding its uncommitted work; with a broken .git
// the deploy itself repointed the outer repository's origin.
func TestFailedDeployLeavesParentRepoAlone(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	const badURL = "https://127.0.0.1:1/other.git" // nothing listens there

	run := func(name string, inRepo, brokenGit bool) (edit, origin, body string) {
		mono := t.TempDir()
		notes := filepath.Join(mono, "notes.txt")
		writeRollbackFile(t, notes, "committed")
		if inRepo {
			rollbackTestGit(t, mono, "init", "-q", "-b", "main")
			rollbackTestGit(t, mono, "remote", "add", "origin", "https://example.com/mono.git")
			rollbackTestGit(t, mono, "add", "-A")
			rollbackTestGit(t, mono, "commit", "-q", "-m", "c1")
		}
		writeRollbackFile(t, notes, "uncommitted work")
		work := filepath.Join(mono, "apps", "web")
		writeRollbackFile(t, filepath.Join(work, "index.js"), "// app")
		if brokenGit {
			if err := os.MkdirAll(filepath.Join(work, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
		}

		s := appTestServer(t)
		registerApp(t, s, &apps.App{Name: name, Runtime: apps.RuntimeCustom, Command: "sleep 1", WorkDir: work,
			Deploy: apps.DeployConfig{GitURL: badURL, GitBranch: "main", BuildCmd: "none"}})
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/api/v1/apps/"+name+"/deploy", strings.NewReader("{}"))
		req.SetPathValue("name", name)
		s.handleAppDeploy(rec, withAdminContext(req))
		if !strings.Contains(rec.Body.String(), `"ok":false`) {
			t.Fatalf("%s: deploy should fail: %s", name, rec.Body.String())
		}
		data, err := os.ReadFile(notes)
		if err != nil {
			t.Fatal(err)
		}
		if inRepo {
			origin = rollbackTestGit(t, mono, "remote", "get-url", "origin")
		}
		return string(data), origin, rec.Body.String()
	}

	if edit, _, body := run("plain", false, false); edit != "uncommitted work" {
		t.Fatalf("control: file outside any repository changed to %q: %s", edit, body)
	}
	t.Log("CONTROL OK")
	for _, broken := range []bool{false, true} {
		edit, origin, body := run("mono", true, broken)
		t.Logf("broken .git=%v EXPECTED: edit kept, origin mono.git ACTUAL: %q, %s", broken, edit, origin)
		if edit != "uncommitted work" || origin != "https://example.com/mono.git" {
			t.Errorf("PROBLEM CONFIRMED: a failed deploy changed the surrounding repository (edit %q, origin %s): %s", edit, origin, body)
		}
	}
}

// F73131 (regression): README promises that a deploy whose restart or health
// check fails "restarts the previous version". Only the sources were reset, so
// an app that runs its build output (./main, dist/, .next/) was restarted on
// the new version's build.
func TestRollbackRebuildsPreviousVersion(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	s := appTestServer(t)
	t.Cleanup(func() { s.appsMgr.StopAll() })
	work := filepath.Join(t.TempDir(), "wd")
	src, built := filepath.Join(work, "src.txt"), filepath.Join(work, "built.txt")
	writeRollbackFile(t, src, "v1")
	writeRollbackFile(t, filepath.Join(work, ".gitignore"), "built.txt\n")
	rollbackTestGit(t, work, "init", "-q", "-b", "main")
	rollbackTestGit(t, work, "add", "-A")
	rollbackTestGit(t, work, "commit", "-q", "-m", "v1")
	v1 := rollbackTestGit(t, work, "rev-parse", "HEAD")
	writeRollbackFile(t, src, "v2")
	rollbackTestGit(t, work, "commit", "-q", "-a", "-m", "v2")
	writeRollbackFile(t, built, "v2") // what the failed deploy built

	a := &apps.App{Name: "rebuild", Runtime: apps.RuntimeCustom, Command: "sleep 4893", WorkDir: work,
		Deploy: apps.DeployConfig{BuildCmd: "cp src.txt built.txt"}}
	registerApp(t, s, a)

	var log strings.Builder
	ok, _, note := s.rollbackDeployedApp(t.Context(), "rebuild", a, v1, a.Deploy, map[string]string{"X": "1"}, true, &log)
	read := func(p string) string { b, _ := os.ReadFile(p); return string(b) }
	if !ok || read(src) != "v1" || !s.appsMgr.Get("rebuild").Running {
		t.Fatalf("control: ok=%v note=%q src=%q", ok, note, read(src))
	}
	t.Log("CONTROL OK")
	t.Logf("EXPECTED: built.txt v1 ACTUAL: %s", read(built))
	if read(built) != "v1" {
		t.Fatalf("PROBLEM CONFIRMED: the rollback restarted the app on the new version's build output (%s)", read(built))
	}

	// A failing rebuild is reported, not passed off as a rollback, and the app
	// is still brought back up.
	ok, _, note = s.rollbackDeployedApp(t.Context(), "rebuild", a, v1, apps.DeployConfig{BuildCmd: "false"}, nil, true, &log)
	if ok || !strings.Contains(note, "build") || !s.appsMgr.Get("rebuild").Running {
		t.Fatalf("failing rebuild: ok=%v note=%q running=%v, want false, a build note, running", ok, note, s.appsMgr.Get("rebuild").Running)
	}
}
