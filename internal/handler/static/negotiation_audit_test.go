package static

import (
	"github.com/uwaserver/uwas/internal/config"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var _ = strings.Join

func TestAuditWildcard(t *testing.T) {
	if !acceptsEncoding("gzip", "gzip") {
		t.Fatal("control")
	}
	t.Log("CONTROL OK")
	got := acceptsEncoding("*", "gzip")
	t.Log("EXPECTED: true ACTUAL:", got)
	if !got {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}

func TestAuditQuality(t *testing.T) {
	p := staticNegotiationVaryFixture(t)
	if err := os.WriteFile(p+".br", []byte("br"), 0600); err != nil {
		t.Fatal(err)
	}
	// Both artifacts newer than source. Their payload is deliberately opaque.
	h := New()
	get := func(a string) string {
		return staticNegotiationVaryServe(h, p, "GET", a, "", "").Header().Get("Content-Encoding")
	}
	if get("br,gzip") != "br" {
		t.Fatal("control")
	}
	t.Log("CONTROL OK")
	got := get("br;q=0.1,gzip;q=1")
	t.Log("EXPECTED: gzip ACTUAL:", got)
	if got != "gzip" {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}

func TestAuditIndexDirectory(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "real.html"), []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "first.html"), 0700); err != nil {
		t.Fatal(err)
	}
	run := func(index []string) string {
		c := makeCtx(t, "GET", "/")
		d := &config.Domain{Type: "static", Root: root, IndexFiles: index}
		if !ResolveRequest(c, d) {
			t.Fatal("not resolved")
		}
		return filepath.Base(c.ResolvedPath)
	}
	if run([]string{"real.html"}) != "real.html" {
		t.Fatal("control")
	}
	t.Log("CONTROL OK")
	got := run([]string{"first.html", "real.html"})
	t.Log("EXPECTED: real.html ACTUAL:", got)
	if got != "real.html" {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
