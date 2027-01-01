package apps

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Library software named "app-cache" has a container "uwas-app-cache-redis-1".
// The sweep at start took it for an app's leftover and removed it.
func TestCleanupOrphanContainersKeepsOthersWithSamePrefix(t *testing.T) {
	dir := t.TempDir()
	removed := filepath.Join(dir, "removed")
	// Prints, per container, the name and then the labels the format asks for.
	script := `#!/bin/sh
case "$1" in
ps)
	p=; d=
	case "$*" in *com.docker.compose.project*) p=uwas-app-cache;; esac
	case "$*" in *uwas.domain*) d=app.example.com;; esac
	echo "uwas-app-cache-redis-1|$p"
	echo "uwas-app-example-com|$d"
	echo "uwas-app-gone|" ;;
rm) for a; do :; done; echo "$a" >> "` + removed + `" ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	testManager(t, NewStore(t.TempDir()), quietLog()).cleanupOrphanContainers()
	got, _ := os.ReadFile(removed)
	if strings.TrimSpace(string(got)) != "uwas-app-gone" {
		t.Errorf("removed %q, want only uwas-app-gone", got)
	}
}
