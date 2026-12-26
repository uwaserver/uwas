package server

import (
	"net"
	"net/http"
	"net/http/fcgi"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

func htaccessTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func htaccessGet(s *Server, path string, https bool) *httptest.ResponseRecorder {
	scheme := "http"
	if https {
		scheme = "https"
	}
	req := httptest.NewRequest("GET", scheme+"://h.test"+path, nil)
	req.Header.Set("User-Agent", "uwas-test")
	rec := httptest.NewRecorder()
	s.handleRequest(rec, req)
	return rec
}

func htaccessImportServer(t *testing.T, files map[string]string) *Server {
	t.Helper()
	return newDispatchTestServer(t, []config.Domain{{Host: "h.test", Type: "static", Root: htaccessTree(t, files),
		SSL: config.SSLConfig{Mode: "off"}, Htaccess: config.HtaccessConfig{Mode: "import"}}})
}

// F72799: SetHandler with any handler that is not PHP takes scripts away from
// PHP (Drupal's upload protection, "SetHandler text/plain"), also inside
// <Files>/<FilesMatch>. Only "none" and "default-handler" outside a section
// were recognised, so the uploaded script ran.
func TestHtaccessNonPHPHandlerStopsExecution(t *testing.T) {
	const script = "<?php echo 1;"
	cases := []struct {
		dir, htaccess string
		run           bool
	}{
		{"control", "# nothing\n", true},
		{"drupal", "SetHandler Drupal_Security_Do_Not_Remove_See_SA_2006_006\n<Files *>\n  SetHandler Drupal_Security_Do_Not_Remove_See_SA_2013_003\n</Files>\n", false},
		{"plain", "SetHandler text/plain\n", false},
		{"filesmatch", "<FilesMatch \"\\.(php|phtml)$\">\nSetHandler None\n</FilesMatch>\n", false},
		{"filesglob", "<Files *.php>\nSetHandler default-handler\n</Files>\n", false},
		{"filesremove", "<Files *.php>\nRemoveHandler .php\n</Files>\n", false},
		{"filesengine", "<IfModule mod_mime.c>\n<Files *.php>\nphp_flag engine off\n</Files>\n</IfModule>\n", false},
		// Not about this script, or a handler that runs PHP.
		{"otherfile", "<Files other.php>\nSetHandler none\n</Files>\n", true},
		{"phphandler", "<FilesMatch \"\\.php$\">\nSetHandler application/x-httpd-php83\n</FilesMatch>\n", true},
		{"fpmproxy", "<FilesMatch \"\\.php$\">\nSetHandler \"proxy:unix:/run/site.sock|fcgi://localhost\"\n</FilesMatch>\n", true},
		{"fcgid", "SetHandler fcgid-script\n", true},
	}
	files := map[string]string{}
	for _, c := range cases {
		files[c.dir+"/.htaccess"] = c.htaccess
		files[c.dir+"/x.php"] = script
		files[c.dir+"/sub/x.php"] = script
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	ran := make(chan struct{}, 64)
	go fcgi.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		ran <- struct{}{}
		w.Write([]byte("EXECUTED"))
	}))
	s := newDispatchTestServer(t, []config.Domain{{Host: "h.test", Type: "php", Root: htaccessTree(t, files),
		SSL: config.SSLConfig{Mode: "off"}, PHP: config.PHPConfig{FPMAddress: ln.Addr().String()}}})
	for _, c := range cases {
		for _, p := range []string{"/" + c.dir + "/x.php", "/" + c.dir + "/sub/x.php"} {
			code := htaccessGet(s, p, false).Code
			executed := false
			select {
			case <-ran:
				executed = true
			default:
			}
			if executed != c.run {
				t.Errorf("%s: executed=%v (status %d), want %v", p, executed, code, c.run)
			}
			if !c.run && code != http.StatusForbidden {
				t.Errorf("%s: status %d, want 403", p, code)
			}
		}
	}
}

// F72800: a Header rule's "expr=..." condition was dropped and the header went
// to every response. HTTPS comparisons are decided; any other expression skips
// the rule, like an undecidable env= condition.
func TestHtaccessHeaderExprCondition(t *testing.T) {
	s := htaccessImportServer(t, map[string]string{"a.txt": "a", ".htaccess": "" +
		"Header set X-Plain 1\n" +
		"Header set X-Keep 1\n" +
		"Header set Access-Control-Allow-Origin \"*\" \"expr=%{HTTP_HOST} == 'other.test'\"\n" +
		"Header unset X-Keep \"expr=%{REQUEST_STATUS} == 500\"\n" +
		"Header always set Strict-Transport-Security \"max-age=60\" \"expr=%{HTTPS} == 'on'\"\n" +
		"<Files a.txt>\nHeader set X-Insecure 1 \"expr=%{HTTPS} != 'on'\"\n</Files>\n"})
	for _, https := range []bool{false, true} {
		h := htaccessGet(s, "/a.txt", https).Header()
		want := map[string]string{"X-Plain": "1", "X-Keep": "1", "Access-Control-Allow-Origin": "",
			"Strict-Transport-Security": "", "X-Insecure": "1"}
		if https {
			want["Strict-Transport-Security"], want["X-Insecure"] = "max-age=60", ""
		}
		for name, v := range want {
			if got := h.Get(name); got != v {
				t.Errorf("https=%v: %s = %q, want %q", https, name, got, v)
			}
		}
	}
}

// F72801: RewriteBase inside <IfModule mod_rewrite.c> was lost, so a relative
// substitution resolved against the wrong directory.
func TestHtaccessRewriteBaseInsideIfModule(t *testing.T) {
	const rules = "RewriteEngine On\nRewriteBase /app\nRewriteRule ^go$ target.txt [L]\n"
	for name, ht := range map[string]string{
		"plain":   rules,
		"wrapped": "<IfModule mod_rewrite.c>\n" + rules + "</IfModule>\n",
		"split":   "RewriteBase /app\n<IfModule mod_rewrite.c>\nRewriteEngine On\nRewriteRule ^go$ target.txt [L]\n</IfModule>\n",
		"skipped": rules + "<IfModule !mod_rewrite.c>\nRewriteBase /other\n</IfModule>\n",
	} {
		s := htaccessImportServer(t, map[string]string{"app/target.txt": "TARGET", ".htaccess": ht})
		if r := htaccessGet(s, "/go", false); r.Code != 200 || r.Body.String() != "TARGET" {
			t.Errorf("%s: %d %q, want 200 TARGET", name, r.Code, r.Body.String())
		}
	}
}

// F72802: a Redirect/RedirectMatch error status was always answered as 410.
func TestHtaccessRedirectErrorStatusIsHonoured(t *testing.T) {
	s := htaccessImportServer(t, map[string]string{"x": "x", ".htaccess": "" +
		"RedirectMatch 404 ^/hidden\nRedirect 403 /private\nRedirect 503 /down\nRedirect gone /old\nRedirect 301 /moved /x\n" +
		"ErrorDocument 404 \"nothing here\"\n"})
	for p, want := range map[string]int{"/hidden/a": 404, "/private/a": 403, "/down": 503, "/old": 410, "/moved": 301, "/x": 200} {
		r := htaccessGet(s, p, false)
		if r.Code != want {
			t.Errorf("%s: status %d, want %d", p, r.Code, want)
		}
		if p == "/hidden/a" && r.Body.String() != "nothing here" {
			t.Errorf("%s: body %q, want the 404 ErrorDocument", p, r.Body.String())
		}
	}
}
