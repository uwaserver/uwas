package middleware

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/logger"
)

func ordinaryWAF(t *testing.T, method, target, ct, body string) bool {
	t.Helper()
	guard := DomainWAFGuard(logger.New("error", "text"), nil, nil, nil)
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	return guard(httptest.NewRecorder(), req)
}

// F73658: a listed scanner name was also found in the name of the ordinary
// Python client library.
func TestBotGuardAllowsPythonHTTPX(t *testing.T) {
	h := BotGuard(logger.New("error", "text"), nil, nil)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	for ua, want := range map[string]int{
		"python-requests/2.32.3": 200,
		"python-httpx/0.27.0":    200,
		"httpx - Open-source project (github.com/projectdiscovery/httpx)": 403,
		"python-httpx/0.27.0 sqlmap":                                      403,
	} {
		req := httptest.NewRequest("GET", "/api", nil)
		req.RemoteAddr = "203.0.113.5:1"
		req.Header.Set("User-Agent", ua)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("%s: %d, want %d", ua, rec.Code, want)
		}
	}
}

// F73659: command names were matched as the start of any word, so filters
// separated by "|" and links with a doubly escaped "&amp;" were refused.
func TestWAFShellNamesAreWholeWords(t *testing.T) {
	for _, q := range []string{"brand=nike|puma|shoes", "tags=dogs|cats", "f=a|category", "p=1&amp;category=5",
		"p=1&amp;cat=5", "s=a|lsd", "x=1;page=2", "t=red|phpbook"} {
		if !ordinaryWAF(t, "GET", "/shop?"+strings.ReplaceAll(q, "|", "%7C"), "", "") {
			t.Errorf("%s refused", q)
		}
	}
	for _, q := range []string{";cat /etc/passwd", "|ls", "|ls -la", "`wget http://x`", "$(curl x)", ";python3 -c x", ";php8.3 -r x",
		";cat${IFS}x", "; bash -i", "|nc 1.2.3.4 4", "${ls}", ";sh", ";perl5.36 -e", ";cat</etc/x", "|sh&", ";rm\t-rf"} {
		if ordinaryWAF(t, "GET", "/?q="+url.QueryEscape(q), "", "") {
			t.Errorf("%s passed", q)
		}
	}
}

// F73660: "system (" in a search phrase was taken for a PHP call.
func TestWAFFunctionCallNeedsArgument(t *testing.T) {
	for _, q := range []string{"operating system (linux)", "solar system (planets) poster", "ceo exec (chief)"} {
		if !ordinaryWAF(t, "GET", "/search?q="+url.QueryEscape(q), "", "") {
			t.Errorf("%s refused", q)
		}
	}
	for _, q := range []string{"system(id)", "system('id')", "system ('id')", "system  ($_GET[0])", "exec (\"id\")",
		"eval (base64_decode('x'))", "shell_exec(`id`)", "passthru ( $x )", "system(", "assert (@$_POST[1])",
		"system (/*x*/'id')", "system (PHP_OS.'x')", "exec ((string)$x)"} {
		if ordinaryWAF(t, "GET", "/?q="+url.QueryEscape(q), "", "") {
			t.Errorf("%s passed", q)
		}
	}
}

// F73661: a post, comment or title with "JavaScript: The ..." was refused.
func TestWAFBodyAllowsJavaScriptAsAWord(t *testing.T) {
	const form = "application/x-www-form-urlencoded"
	send := func(ct, s string) bool {
		if ct == form {
			s = "title=" + url.QueryEscape(s)
		} else {
			s = `{"title":"` + strings.ReplaceAll(s, `"`, `\"`) + `"}`
		}
		return ordinaryWAF(t, "POST", "/post", ct, s)
	}
	for _, ct := range []string{form, "application/json"} {
		for _, s := range []string{"JavaScript: The Good Parts", "Learn JavaScript : a beginner's guide (2026)", "VBScript: history"} {
			if !send(ct, s) {
				t.Errorf("%s: %s refused", ct, s)
			}
		}
		for _, s := range []string{"javascript:alert(1)", "javascript: alert(1)", "javascript : alert(1)", "<a href='JavaScript: eval(x)'>",
			"javascript: document.location='//x'", "javascript:void 0", "vbscript: msgbox(1)", "javascript: a;alert`1`",
			"javascript: location = '//x'", "javascript: x ;alert(1)", "javascript: window['al'+'ert'](1)"} {
			if send(ct, s) {
				t.Errorf("%s: %s passed", ct, s)
			}
		}
	}
}

// F73662: "photo copy.jpg", the name macOS gives a duplicate, was refused as a
// backup copy of a script.
func TestWAFCopyOfDocumentIsServed(t *testing.T) {
	for _, p := range []string{"/uploads/photo%20copy.jpg", "/files/Report%20copy.pdf", "/a%20copy.docx", "/v%20copy.MP4"} {
		if !ordinaryWAF(t, "GET", p, "", "") {
			t.Errorf("%s refused", p)
		}
	}
	for _, p := range []string{"/index%20copy.php", "/wp-config%20copy.txt", "/db%20copy.sql", "/a%2520copy.php", "/site%20copy.zip", "/x%20copy.jpg.php", "/a%20copy.inc"} {
		if ordinaryWAF(t, "GET", p, "", "") {
			t.Errorf("%s passed", p)
		}
	}
}

// F73663: only the bare gRPC type counted as a stream. With the usual "+proto"
// suffix the WAF waited for 64 KB of a call that stays open.
func TestWAFDoesNotHoldGRPCStreams(t *testing.T) {
	guard := DomainWAFGuard(logger.New("error", "text"), nil, nil, nil)
	for _, ct := range []string{"application/grpc", "application/grpc+proto", "application/grpc-web+proto", "application/grpc-web-text"} {
		pr, pw := io.Pipe()
		req := httptest.NewRequest("POST", "/svc/Call", pr)
		req.Header.Set("Content-Type", ct)
		go pw.Write([]byte{0, 0, 0, 0, 2, 8, 1})
		done := make(chan bool, 1)
		go func() { done <- guard(httptest.NewRecorder(), req) }()
		select {
		case ok := <-done:
			if !ok {
				t.Errorf("%s refused", ct)
			}
		case <-time.After(2 * time.Second):
			t.Errorf("%s: the first message is held back while the stream is open", ct)
		}
		pw.Close()
	}
}

// F73664: a returning visitor whose copy is outdated got the new file
// uncompressed.
func TestCompressChangedFileForReturningVisitor(t *testing.T) {
	page := []byte(strings.Repeat("body { color: red }\n", 500))
	mod := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	h := Compress(100)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css")
		w.Header().Set("ETag", `W/"new"`)
		http.ServeContent(w, r, "a.css", mod, bytes.NewReader(page))
	}))
	for _, c := range []struct {
		name, value string
		code        int
	}{{"X-None", "1", 200}, {"If-None-Match", `W/"new"`, 304}, {"If-None-Match", `W/"old"`, 200},
		{"If-Modified-Since", mod.Format(http.TimeFormat), 304}, {"If-Modified-Since", mod.Add(-time.Hour).Format(http.TimeFormat), 200}} {
		req := httptest.NewRequest("GET", "/a.css", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		req.Header.Set(c.name, c.value)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != c.code {
			t.Fatalf("%s %s: %d, want %d", c.name, c.value, rec.Code, c.code)
		}
		if c.code == 304 {
			if rec.Body.Len() != 0 || rec.Header().Get("Content-Encoding") != "" {
				t.Errorf("304 with a body or an encoding: %v", rec.Header())
			}
			continue
		}
		if rec.Header().Get("Content-Encoding") != "gzip" {
			t.Errorf("%s %s: %d bytes sent uncompressed", c.name, c.value, rec.Body.Len())
			continue
		}
		zr, err := gzip.NewReader(rec.Body)
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := io.ReadAll(zr); !bytes.Equal(got, page) {
			t.Error("body differs")
		}
	}
}

// F73665: origins and referers in the spelling an address bar shows, with a
// trailing slash, a default port or letters such as "ü", never matched what the
// browser sends.
func TestCORSAndHotlinkEntriesAsTyped(t *testing.T) {
	cors := CORSGuard(CORSConfig{AllowedOrigins: []string{"https://plain.test", "https://slash.test/", "https://port.test:443", "https://ürün.test", " https://space.test"}})
	for origin, want := range map[string]bool{
		"https://plain.test": true, "https://slash.test": true, "https://port.test": true, "https://xn--rn-wkab.test": true, "https://space.test": true,
		"http://plain.test": false, "https://plain.test.evil.test": false, "http://port.test": false, "https://plain.test:8443": false, "null": false,
	} {
		req := httptest.NewRequest("GET", "/", nil)
		req.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		cors(rec, req)
		if got := rec.Header().Get("Access-Control-Allow-Origin") == origin; got != want {
			t.Errorf("origin %s allowed=%v, want %v", origin, got, want)
		}
	}
	hot := HotlinkGuard(logger.New("error", "text"), []string{"partner.test", "ürün.test", "https://bücher.test/"}, nil)
	for ref, want := range map[string]bool{
		"https://partner.test/a": true, "https://xn--rn-wkab.test/x": true, "https://www.xn--bcher-kva.test/": true, "https://evil.test/": false,
	} {
		req := httptest.NewRequest("GET", "http://h.test/a.jpg", nil)
		req.Header.Set("Referer", ref)
		if got := hot(httptest.NewRecorder(), req); got != want {
			t.Errorf("referer %s allowed=%v, want %v", ref, got, want)
		}
	}
}
