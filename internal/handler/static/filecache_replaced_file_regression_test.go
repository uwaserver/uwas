package static

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/router"
)

// F72873: a file replaced by another of the same size and modification time (a
// deploy that preserves or pins mtimes) was served from memory with the old
// bytes for as long as it stayed cached.
func TestFileCacheNoticesReplacedFile(t *testing.T) {
	root := t.TempDir()
	stamp := time.Unix(1700000000, 0)
	replace := func(body string) {
		tmp := filepath.Join(root, "a.txt.new")
		if err := os.WriteFile(tmp, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(tmp, stamp, stamp); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, filepath.Join(root, "a.txt")); err != nil {
			t.Fatal(err)
		}
	}
	h := New()
	get := func() string {
		rec := httptest.NewRecorder()
		ctx := &router.RequestContext{Request: httptest.NewRequest("GET", "/a.txt", nil), Response: router.NewResponseWriter(rec)}
		if !ResolveRequest(ctx, &config.Domain{Root: root, Type: "static"}) {
			t.Fatal("not resolved")
		}
		h.Serve(ctx)
		return rec.Body.String()
	}
	replace("version 1")
	get()
	if get(); h.files.Len() != 1 {
		t.Fatal("control: the file is not cached")
	}
	replace("version 2")
	if got := get(); got != "version 2" {
		t.Fatalf("body = %q, want the replaced file", got)
	}
	if h.files.revalidate = 0; h.files.get(filepath.Join(root, "a.txt"), nil) == nil {
		t.Fatal("unchanged file dropped on revalidation")
	}
	replace("version 3")
	if h.files.get(filepath.Join(root, "a.txt"), nil) != nil {
		t.Fatal("replaced file survived a stat revalidation")
	}
}
