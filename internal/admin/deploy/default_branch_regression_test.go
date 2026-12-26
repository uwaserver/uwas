package deploy

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/apps"
)

// F72822: an empty git_branch means the repository's default branch, but an
// existing checkout looked it up in its own origin/HEAD: missing when it was
// cloned with a branch, stale after git_url moved to another repository. Every
// later deploy without a branch then failed.
func TestDeployWithoutBranchFollowsRemoteDefault(t *testing.T) {
	url, src := newServedRepo(t, "main-v1")
	git(t, src, "push", "-q", "origin", "main:dev")

	url2, src2 := newServedRepo(t, "trunk-v1")
	bare2, err := runOutput(context.Background(), src2, "git", "remote", "get-url", "origin")
	if err != nil {
		t.Fatal(err)
	}
	bare2 = strings.TrimSpace(bare2)
	git(t, bare2, "branch", "-m", "main", "trunk")

	deploy := func(t *testing.T, work, u, branch, want string) {
		t.Helper()
		var log strings.Builder
		if err := runDeployCore(context.Background(), &apps.App{Name: "a", WorkDir: work}, u, branch, "none", "", "", nil, &log); err != nil {
			t.Fatalf("deploy branch %q: %v\n%s", branch, err, log.String())
		}
		if got := readVersion(t, work); got != want {
			t.Fatalf("deploy branch %q = %q, want %q", branch, got, want)
		}
	}

	t.Run("cloned with a branch", func(t *testing.T) {
		work := filepath.Join(t.TempDir(), "app")
		deploy(t, work, url, "dev", "main-v1")
		commitAndPush(t, src, "main-v2")
		deploy(t, work, url, "", "main-v2")
		deploy(t, work, url, "dev", "main-v1")
		deploy(t, work, url, "", "main-v2")
	})
	t.Run("git_url moved", func(t *testing.T) {
		work := filepath.Join(t.TempDir(), "app")
		deploy(t, work, url, "", "main-v2")
		deploy(t, work, url2, "", "trunk-v1")
	})
	t.Run("default branch renamed", func(t *testing.T) {
		work := filepath.Join(t.TempDir(), "app")
		deploy(t, work, url2, "", "trunk-v1")
		git(t, bare2, "branch", "-m", "trunk", "stable")
		deploy(t, work, url2, "", "trunk-v1")
	})
}
