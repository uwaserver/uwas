package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
)

// F72200: a domain removed from the config file and reloaded loses its
// preview links, as a panel delete does; added again (perhaps for another
// customer) it must not inherit them.
func TestPreviewLinksDroppedOnReload(t *testing.T) {
	dir := t.TempDir()
	oldRoot, newRoot, keepRoot := filepath.Join(dir, "old"), filepath.Join(dir, "new"), filepath.Join(dir, "keep")
	for p, body := range map[string]string{oldRoot: "OLD SITE", newRoot: "NEW SITE", keepRoot: "KEEP SITE"} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, "index.html"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfgPath := filepath.Join(dir, "uwas.yaml")
	write := func(shopRoot string) {
		y := "global:\n  log_level: error\n  log_format: text\n  worker_count: \"1\"\ndomains:\n" +
			"  - host: keep.test\n    type: static\n    root: " + keepRoot + "\n    ssl:\n      mode: \"off\"\n"
		if shopRoot != "" {
			y += "  - host: Shop.Test\n    type: static\n    root: " + shopRoot + "\n    ssl:\n      mode: \"off\"\n"
		}
		if err := os.WriteFile(cfgPath, []byte(y), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(oldRoot)
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	s := New(cfg, logger.New("error", "text"))
	t.Cleanup(func() { s.cancel() })
	s.SetConfigPath(cfgPath)
	s.handler = s.buildMiddlewareChain()

	shop, err := s.previews.Create("Shop.Test", "203-0-113-7.sslip.io", "80", "reseller", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	keep, err := s.previews.Create("keep.test", "203-0-113-7.sslip.io", "80", "admin", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	get := func(host string) (int, string) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Host = host
		req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) Firefox/140.0")
		rec := httptest.NewRecorder()
		s.handleHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}

	// A reload that keeps the domain keeps its link.
	if err := s.reload(); err != nil {
		t.Fatal(err)
	}
	if c, b := get(shop.Host); c != http.StatusOK || b != "OLD SITE" {
		t.Fatalf("link before removal: %d %q", c, b)
	}

	write("")
	if err := s.reload(); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.previews.Get(shop.Token); ok {
		t.Error("link of the domain removed by reload survived")
	}
	write(newRoot)
	if err := s.reload(); err != nil {
		t.Fatal(err)
	}
	// The name is no longer a preview link: it gets the unknown-host answer,
	// not the site now configured under the domain's name.
	if c, b := get(shop.Host); c == http.StatusOK || strings.Contains(b, "NEW SITE") {
		t.Errorf("old link after the domain was added again: %d %.60q", c, b)
	}
	if c, b := get(keep.Host); c != http.StatusOK || b != "KEEP SITE" {
		t.Errorf("link of a domain the reload kept: %d %q", c, b)
	}
}

// F72203: a domain removed from the config while UWAS was stopped loses its
// preview links at startup, so the same name added again later is not served
// on an old link.
func TestPreviewLinksDroppedAtStartup(t *testing.T) {
	dir := t.TempDir()
	keepRoot := filepath.Join(dir, "keep")
	if err := os.MkdirAll(keepRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "uwas.yaml")
	write := func(withShop bool) {
		y := "global:\n  log_level: error\n  log_format: text\n  worker_count: \"1\"\ndomains:\n" +
			"  - host: keep.test\n    type: static\n    root: " + keepRoot + "\n    ssl:\n      mode: \"off\"\n"
		if withShop {
			y += "  - host: Shop.Test\n    type: static\n    root: " + keepRoot + "\n    ssl:\n      mode: \"off\"\n"
		}
		if err := os.WriteFile(cfgPath, []byte(y), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	start := func() *Server {
		cfg, err := config.Load(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		s := New(cfg, logger.New("error", "text"))
		t.Cleanup(func() { s.cancel() })
		s.SetConfigPath(cfgPath)
		return s
	}

	write(true)
	s1 := start()
	shop, err := s1.previews.Create("Shop.Test", "203-0-113-7.sslip.io", "80", "reseller", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	keep, err := s1.previews.Create("keep.test", "203-0-113-7.sslip.io", "80", "admin", time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	write(false)
	s2 := start()
	if _, ok := s2.previews.Get(shop.Token); ok {
		t.Error("link of a domain removed while stopped survived startup")
	}
	if _, ok := s2.previews.Get(keep.Token); !ok {
		t.Error("link of a configured domain was dropped at startup")
	}
}
