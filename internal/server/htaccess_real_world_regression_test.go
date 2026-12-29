package server

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
)

func realWorldGet(s *Server, path string, header ...string) (int, string, string) {
	req := httptest.NewRequest("GET", path, nil)
	req.Host = "h.test"
	req.Header.Set("User-Agent", "Mozilla/5.0")
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	rec := httptest.NewRecorder()
	s.handleRequest(rec, req)
	return rec.Code, strings.TrimSpace(rec.Body.String()), rec.Header().Get("Location")
}

type realWorldCase struct {
	path string
	code int
	want string // body for 200, Location for a redirect
}

func checkRealWorld(t *testing.T, files map[string]string, cases []realWorldCase, header ...string) {
	t.Helper()
	s := htaccessImportServer(t, files)
	for _, c := range cases {
		code, body, loc := realWorldGet(s, c.path, header...)
		got := body
		if code >= 300 {
			got = loc
		}
		if code != c.code || c.want != "" && got != c.want {
			t.Errorf("%s: %d %.60q, want %d %q", c.path, code, got, c.code, c.want)
		}
	}
}

// F73630: Drupal's own file has a lookahead inside a <FilesMatch> and inside an
// [F] rule: every page of the site was refused. The rules are those of core.
func TestDrupalHtaccess(t *testing.T) {
	checkRealWorld(t, map[string]string{
		".htaccess": `<FilesMatch "\.(engine|inc|install|make|module|profile|po|sh|.*sql|theme|twig|tpl(\.php)?|xtmpl|yml)(~|\.sw[op]|\.bak|\.orig|\.save)?$|^(\.(?!well-known).*|Entries.*|Repository|Root|Tag|Template|composer\.(json|lock)|web\.config)$|^#.*#$|\.php(~|\.sw[op]|\.bak|\.orig|\.save)$">
  <IfModule mod_authz_core.c>
    Require all denied
  </IfModule>
</FilesMatch>
Options -Indexes
DirectoryIndex index.html
<IfModule mod_rewrite.c>
  RewriteEngine on
  RewriteRule ^ - [E=protossl]
  RewriteCond %{HTTPS} on
  RewriteRule ^ - [E=protossl:s]
  RewriteRule "/\.|^\.(?!well-known/)" - [F]
  RewriteCond %{REQUEST_FILENAME} !-f
  RewriteCond %{REQUEST_FILENAME} !-d
  RewriteCond %{REQUEST_URI} !=/favicon.ico
  RewriteRule ^ index.html [L]
</IfModule>
`,
		"index.html": "FRONT", "core/drupal.js": "JS", "composer.json": "{}", "core/a.module": "SRC",
		".git/config": "GIT", ".well-known/security.txt": "SEC",
	}, []realWorldCase{
		{"/", 200, "FRONT"}, {"/node/1", 200, "FRONT"}, {"/core/drupal.js", 200, "JS"},
		{"/composer.json", 403, ""}, {"/core/a.module", 403, ""}, {"/.git/config", 403, ""}, {"/.env", 403, ""},
		{"/.well-known/security.txt", 200, "SEC"},
	})
}

// F73630: Nextcloud's file, likewise.
func TestNextcloudHtaccess(t *testing.T) {
	checkRealWorld(t, map[string]string{
		".htaccess": `<IfModule mod_rewrite.c>
  RewriteEngine on
  RewriteCond %{HTTP_USER_AGENT} DavClnt
  RewriteRule ^$ /remote.php/webdav/ [L,R=302]
  RewriteRule .* - [env=HTTP_AUTHORIZATION:%{HTTP:Authorization}]
  RewriteRule ^\.well-known/carddav /remote.php/dav/ [R=301,L]
  RewriteRule ^remote/(.*) remote.html [QSA,L]
  RewriteRule ^(?:build|tests|config|lib|3rdparty|templates)/.* - [R=404,L]
  RewriteRule ^\.well-known/(?!acme-challenge|pki-validation) /index.html [QSA,L]
  RewriteRule ^(?:\.(?!well-known)|autotest|occ|issue|indie|db_|console).* - [R=404,L]
</IfModule>
`,
		"index.html": "FRONT", "remote.html": "REMOTE", "config/config.php": "SECRET", "core/a.js": "JS", "occ": "OCC",
	}, []realWorldCase{
		{"/", 200, "FRONT"}, {"/core/a.js", 200, "JS"}, {"/remote/x", 200, "REMOTE"},
		{"/.well-known/carddav", 301, "/remote.php/dav/"}, {"/.well-known/webfinger", 200, "FRONT"},
		{"/config/config.php", 404, ""}, {"/occ", 404, ""}, {"/.htaccess", 404, ""},
	})
}

// F73630, F73631: the firewall rules many WordPress sites carry use repeats over
// 1000, agent lists longer than 1024 characters and, with the plugins' own
// blocks, more than 200 directives. Each alone refused the whole site.
func TestFirewallHtaccess(t *testing.T) {
	var agents, blocked, expires []string
	for i := range 260 {
		agents = append(agents, fmt.Sprintf("badbot%d", i))
		blocked = append(blocked, fmt.Sprintf("Deny from 203.0.113.%d", i%250))
		expires = append(expires, fmt.Sprintf("ExpiresByType application/x-t%d \"access plus 1 month\"", i))
	}
	fw := "RewriteEngine On\n" +
		"RewriteCond %{QUERY_STRING} ([a-z0-9]{2000,}) [NC,OR]\n" +
		"RewriteCond %{QUERY_STRING} (/|%2f)(:|%3a)(/|%2f) [NC]\nRewriteRule .* - [F,L]\n"
	bots := "RewriteEngine On\nRewriteCond %{HTTP_USER_AGENT} (" + strings.Join(agents, "|") + ") [NC]\nRewriteRule .* - [F,L]\n"
	for name, ht := range map[string]string{
		"repeat": fw, "agents": bots,
		"many": "Order Allow,Deny\nAllow from all\n" + strings.Join(blocked, "\n") + "\nExpiresActive On\n" + strings.Join(expires, "\n") + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{".htaccess": ht, "a.txt": "A"}
			checkRealWorld(t, files, []realWorldCase{{"/a.txt", 200, "A"}, {"/a.txt?x=1", 200, "A"}})
			if name == "repeat" {
				checkRealWorld(t, files, []realWorldCase{{"/a.txt?x=" + strings.Repeat("a", 2100), 403, ""}, {"/a.txt?x=/:/", 403, ""}})
			}
			if name == "agents" {
				checkRealWorld(t, files, []realWorldCase{{"/a.txt", 403, ""}}, "User-Agent", "BadBot259")
			}
		})
	}
}

// F73632: "\." in a test string or a target is the character itself.
func TestHtaccessEscapedCharacters(t *testing.T) {
	checkRealWorld(t, map[string]string{
		".htaccess":  "RewriteEngine On\nRewriteCond %{REQUEST_FILENAME} !-d\nRewriteCond %{REQUEST_FILENAME}\\.html -f\nRewriteRule ^(.*)$ $1\\.html [NC,L]\n",
		"about.html": "ABOUT",
	}, []realWorldCase{{"/about", 200, "ABOUT"}, {"/about.html", 200, "ABOUT"}, {"/none", 404, ""}})
}

// F73633: the WebP rules of the usual image plugins name the file by its path on
// disk.
func TestHtaccessFileSystemTarget(t *testing.T) {
	files := map[string]string{
		".htaccess": "RewriteEngine On\nRewriteCond %{HTTP_ACCEPT} image/webp\nRewriteCond %{REQUEST_FILENAME} (.*)\\.(jpe?g|png|gif)$\n" +
			"RewriteCond %{REQUEST_FILENAME}.webp -f\nRewriteRule (.+)\\.(jpe?g|png|gif)$ %{REQUEST_FILENAME}.webp [T=image/webp,E=accept:1,L]\n",
		"up/a.jpg": "JPG", "up/a.jpg.webp": "WEBP", "up/b.jpg": "JPGB",
	}
	checkRealWorld(t, files, []realWorldCase{{"/up/a.jpg", 200, "JPG"}})
	checkRealWorld(t, files, []realWorldCase{{"/up/a.jpg", 200, "WEBP"}, {"/up/b.jpg", 200, "JPGB"}}, "Accept", "image/webp")
}

// F73634: [E=VAR:VAL] and %{ENV:VAR}; Symfony's file finds the directory it is
// installed in this way.
func TestSymfonyHtaccessInSubdirectory(t *testing.T) {
	checkRealWorld(t, map[string]string{
		"index.html": "OUTER",
		"app/.htaccess": `RewriteEngine On
RewriteCond %{REQUEST_URI}::$0 ^(/.+)/(.*)::\2$
RewriteRule .* - [E=BASE:%1]
RewriteCond %{HTTP:Authorization} .+
RewriteRule ^ - [E=HTTP_AUTHORIZATION:%0]
RewriteCond %{ENV:REDIRECT_STATUS} =""
RewriteRule ^index\.html(?:/(.*)|$) %{ENV:BASE}/$1 [R=301,L]
RewriteCond %{REQUEST_FILENAME} !-f
RewriteRule ^ %{ENV:BASE}/index.html [L]
`,
		"app/index.html": "APP", "app/a.css": "CSS",
	}, []realWorldCase{
		{"/", 200, "OUTER"}, {"/app/product/3", 200, "APP"}, {"/app/a.css", 200, "CSS"}, {"/app/index.html", 301, "/app/"},
	})
}

// F73635: a rule without [L] hands its result to the rules after it.
func TestHtaccessRulesContinueWithoutLast(t *testing.T) {
	ht := "RewriteEngine On\nRewriteRule ^shop/(.*)$ store/$1\nRewriteRule ^store/(.*)\\.htm$ store/$1.txt\nRewriteRule ^store/old\\.txt$ - [F]\n"
	files := map[string]string{"store/a.txt": "A", "store/old.txt": "OLD", "sub/store/a.txt": "SUB",
		".htaccess": ht, "sub/.htaccess": ht}
	cases := []realWorldCase{{"/shop/a.htm", 200, "A"}, {"/store/a.htm", 200, "A"}, {"/shop/old.htm", 403, ""}, {"/sub/shop/a.htm", 200, "SUB"}}
	checkRealWorld(t, files, cases)
	files[".htaccess"] = "RewriteBase /\n" + ht
	checkRealWorld(t, files, cases)
}

// F73636: THE_REQUEST is what the browser asked for. The usual rules that serve
// a site from public/ and take "public" out of addresses redirected for ever.
func TestHtaccessTheRequestIsTheOriginal(t *testing.T) {
	checkRealWorld(t, map[string]string{
		".htaccess":        "RewriteEngine On\nRewriteCond %{REQUEST_URI} !^/public/\nRewriteRule ^(.*)$ public/$1 [L]\n",
		"public/.htaccess": "RewriteEngine On\nRewriteCond %{THE_REQUEST} \\s/public/([^\\s?]*) [NC]\nRewriteRule ^ /%1 [L,NE,R=302]\n",
		"public/a.txt":     "A",
	}, []realWorldCase{{"/a.txt", 200, "A"}, {"/public/a.txt", 302, "/a.txt"}})
}

// A redirect ends the pass with or without [L]: the front controller below it
// must not turn it into a page (guards F73635).
func TestHtaccessRedirectWithoutLastStaysARedirect(t *testing.T) {
	wordpress := `
RewriteBase /
RewriteRule ^index\.html$ - [L]
RewriteCond %{REQUEST_FILENAME} !-f
RewriteCond %{REQUEST_FILENAME} !-d
RewriteRule . /index.html [L]
`
	for name, rule := range map[string]string{
		"R=301":     "RewriteCond %{HTTPS} off\nRewriteRule ^ https://%{HTTP_HOST}%{REQUEST_URI} [R=301]",
		"R":         "RewriteCond %{HTTPS} !=on\nRewriteRule ^(.*)$ https://h.test/$1 [R]",
		"no flag":   "RewriteCond %{HTTPS} off\nRewriteRule ^(.*)$ https://h.test/$1",
		"R=301,NE,": "RewriteCond %{HTTPS} off\nRewriteRule (.*) https://%{HTTP_HOST}%{REQUEST_URI} [R=301,NE]",
	} {
		t.Run(name, func(t *testing.T) {
			code := 302
			if strings.HasPrefix(name, "R=301") {
				code = 301
			}
			checkRealWorld(t, map[string]string{".htaccess": "RewriteEngine On\n" + rule + wordpress, "index.html": "FRONT"},
				[]realWorldCase{{"/hello/world", code, "https://h.test/hello/world"}, {"/", code, "https://h.test/"}})
		})
	}
}
