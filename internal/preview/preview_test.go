package preview

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const ph = "p-abc.203-0-113-7.sslip.io"

func testRewriter() *Rewriter {
	return NewRewriter([]string{"www.example.com", "example.com"}, "www.example.com", true, ph)
}

func TestToPreviewRewritesURLFormsOnly(t *testing.T) {
	rw := testRewriter()
	cases := map[string]string{
		`<a href="https://www.example.com/wp-admin/">`:          `<a href="http://` + ph + `/wp-admin/">`,
		`https://Example.COM/A`:                                 `http://` + ph + `/A`,
		`src="http://example.com/a.png"`:                        `src="http://` + ph + `/a.png"`,
		`src="//www.example.com/a.js"`:                          `src="//` + ph + `/a.js"`,
		`{"url":"https:\/\/www.example.com\/x"}`:                `{"url":"http:\/\/` + ph + `\/x"}`,
		`?redirect_to=https%3A%2F%2Fwww.example.com%2Fwp-admin`: `?redirect_to=http%3A%2F%2F` + ph + `%2Fwp-admin`,
		`?r=https%3a%2f%2fexample.com`:                          `?r=http%3A%2F%2F` + ph,
		`Visit https://example.com.`:                            `Visit http://` + ph + `.`,
		// Not this site: longer names that start the same, and bare names.
		`https://example.com.au/ https://example.company/`: `https://example.com.au/ https://example.company/`,
		`https://sub.example.com/`:                         `https://sub.example.com/`,
		`mail admin@example.com`:                           `mail admin@example.com`,
	}
	for in, want := range cases {
		if got := string(rw.ToPreview([]byte(in))); got != want {
			t.Errorf("ToPreview(%q)\n got %q\nwant %q", in, got, want)
		}
	}
}

func TestToRealMapsPreviewBackWithRealScheme(t *testing.T) {
	rw := NewRewriter([]string{"example.com"}, "example.com", true, ph+":8080")
	cases := map[string]string{
		"http://" + ph + ":8080/wp-admin/":                            "https://example.com/wp-admin/",
		"siteurl=http%3A%2F%2F" + ph + "%3A8080%2Fx":                  "siteurl=https%3A%2F%2Fexample.com%2Fx",
		"r=http%3a%2f%2f" + ph + "%3a8080":                            "r=https%3A%2F%2Fexample.com",
		`{"content":"<img src=\"http:\/\/` + ph + `:8080\/a.png\">"}`: `{"content":"<img src=\"https:\/\/example.com\/a.png\">"}`,
		"host " + ph: "host example.com",
	}
	for in, want := range cases {
		if got := rw.ToRealString(in); got != want {
			t.Errorf("ToReal(%q)\n got %q\nwant %q", in, got, want)
		}
	}
}

func TestFixSetCookie(t *testing.T) {
	got := fixSetCookie("wordpress_logged_in=abc; path=/; Domain=.example.com; secure; HttpOnly; SameSite=None")
	if got != "wordpress_logged_in=abc; path=/; HttpOnly" {
		t.Errorf("got %q", got)
	}
	if got := fixSetCookie("a=b; SameSite=Lax"); got != "a=b; SameSite=Lax" {
		t.Errorf("Lax dropped: %q", got)
	}
}

func TestResponseWriterRewritesTextAndHeaders(t *testing.T) {
	rw := testRewriter()
	rec := httptest.NewRecorder()
	pw := NewResponseWriter(rec, rw, http.MethodGet)
	h := pw.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Length", "999")
	h.Set("Location", "https://www.example.com/wp-login.php?redirect_to=https%3A%2F%2Fwww.example.com%2Fwp-admin%2F")
	h.Add("Set-Cookie", "s=1; Domain=www.example.com; Secure")
	h.Set("Strict-Transport-Security", "max-age=1")
	h.Set("Content-Security-Policy", "default-src 'self' https://www.example.com; upgrade-insecure-requests")
	pw.WriteHeader(http.StatusFound)
	_, _ = pw.Write([]byte(`<a href="https://www.example.com/">home</a>`))
	pw.Finish()

	body := rec.Body.String()
	if body != `<a href="http://`+ph+`/">home</a>` {
		t.Errorf("body %q", body)
	}
	if rec.Code != http.StatusFound || rec.Header().Get("Content-Length") != strconv.Itoa(len(body)) {
		t.Errorf("code %d length %q (body %d)", rec.Code, rec.Header().Get("Content-Length"), len(body))
	}
	if loc := rec.Header().Get("Location"); loc != "http://"+ph+"/wp-login.php?redirect_to=http%3A%2F%2F"+ph+"%2Fwp-admin%2F" {
		t.Errorf("Location %q", loc)
	}
	if c := rec.Header().Get("Set-Cookie"); c != "s=1" {
		t.Errorf("Set-Cookie %q", c)
	}
	if rec.Header().Get("Referrer-Policy") != "same-origin" {
		t.Errorf("Referrer-Policy %q", rec.Header().Get("Referrer-Policy"))
	}
	if rec.Header().Get("Strict-Transport-Security") != "" || rec.Header().Get("X-Robots-Tag") == "" {
		t.Errorf("HSTS %q robots %q", rec.Header().Get("Strict-Transport-Security"), rec.Header().Get("X-Robots-Tag"))
	}
	if csp := rec.Header().Get("Content-Security-Policy"); strings.Contains(csp, "upgrade-insecure") || !strings.Contains(csp, "http://"+ph) {
		t.Errorf("CSP %q", csp)
	}
}

func TestResponseWriterPassesBinaryEncodedAndLargeThrough(t *testing.T) {
	rw := testRewriter()
	real := []byte("https://www.example.com/")

	// Binary: untouched, Content-Length kept.
	rec := httptest.NewRecorder()
	pw := NewResponseWriter(rec, rw, http.MethodGet)
	pw.Header().Set("Content-Type", "image/png")
	pw.Header().Set("Content-Length", "24")
	_, _ = pw.Write(real)
	pw.Finish()
	if !bytes.Equal(rec.Body.Bytes(), real) || rec.Header().Get("Content-Length") != "24" {
		t.Errorf("binary changed: %q len %q", rec.Body.String(), rec.Header().Get("Content-Length"))
	}

	// Encoded text: untouched.
	rec = httptest.NewRecorder()
	pw = NewResponseWriter(rec, rw, http.MethodGet)
	pw.Header().Set("Content-Type", "text/html")
	pw.Header().Set("Content-Encoding", "gzip")
	_, _ = pw.Write(real)
	pw.Finish()
	if !bytes.Equal(rec.Body.Bytes(), real) {
		t.Errorf("encoded body changed: %q", rec.Body.String())
	}

	// Over the limit: streamed unchanged, nothing lost.
	rec = httptest.NewRecorder()
	pw = NewResponseWriter(rec, rw, http.MethodGet)
	pw.Header().Set("Content-Type", "text/html")
	chunk := bytes.Repeat([]byte("x"), 1<<20)
	for i := 0; i < 9; i++ {
		_, _ = pw.Write(chunk)
	}
	_, _ = pw.Write(real)
	pw.Finish()
	if rec.Body.Len() != 9<<20+len(real) || !bytes.HasSuffix(rec.Body.Bytes(), real) {
		t.Errorf("large body: %d bytes", rec.Body.Len())
	}

	// Untyped body is sniffed: HTML is rewritten.
	rec = httptest.NewRecorder()
	pw = NewResponseWriter(rec, rw, http.MethodGet)
	_, _ = pw.Write([]byte(`<html><a href="https://example.com/">x</a>`))
	pw.Finish()
	if !strings.Contains(rec.Body.String(), "http://"+ph+"/") {
		t.Errorf("sniffed html not rewritten: %q", rec.Body.String())
	}
}

func TestPrepareRequest(t *testing.T) {
	rw := NewRewriter([]string{"example.com"}, "example.com", true, ph)
	body := "home=http%3A%2F%2F" + ph + "&blogname=x"
	r := httptest.NewRequest(http.MethodPost, "http://"+ph+"/wp-admin/options.php?redirect_to=http%3A%2F%2F"+ph+"%2F", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Accept-Encoding", "gzip, br")
	r.Header.Set("Range", "bytes=0-1")
	r.Header.Set("Origin", "http://"+ph)
	r.Header.Set("Referer", "http://"+ph+"/wp-admin/options-general.php")
	r2 := PrepareRequest(r, rw, "example.com", true)

	if r2.Host != "example.com" || r2.Header.Get("Accept-Encoding") != "" || r2.Header.Get("Range") != "" {
		t.Errorf("host %q ae %q range %q", r2.Host, r2.Header.Get("Accept-Encoding"), r2.Header.Get("Range"))
	}
	if r2.Header.Get("Origin") != "https://example.com" || r2.Header.Get("Referer") != "https://example.com/wp-admin/options-general.php" {
		t.Errorf("origin %q referer %q", r2.Header.Get("Origin"), r2.Header.Get("Referer"))
	}
	if r2.URL.RawQuery != "redirect_to=https%3A%2F%2Fexample.com%2F" || !strings.HasSuffix(r2.RequestURI, "?"+r2.URL.RawQuery) {
		t.Errorf("query %q uri %q", r2.URL.RawQuery, r2.RequestURI)
	}
	got, _ := io.ReadAll(r2.Body)
	if string(got) != "home=https%3A%2F%2Fexample.com&blogname=x" || r2.ContentLength != int64(len(got)) {
		t.Errorf("body %q len %d", got, r2.ContentLength)
	}
	if !InRequest(r2.Context()) || !ForcedHTTPS(r2.Context()) || InRequest(r.Context()) {
		t.Error("context flags")
	}

	// Binary upload: not read into memory, not changed.
	up := httptest.NewRequest(http.MethodPost, "http://"+ph+"/up", strings.NewReader("raw "+ph))
	up.Header.Set("Content-Type", "application/octet-stream")
	got, _ = io.ReadAll(PrepareRequest(up, rw, "example.com", false).Body)
	if string(got) != "raw "+ph {
		t.Errorf("binary body changed: %q", got)
	}
}

func TestStoreLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "previews.json")
	s := NewStore()
	if err := s.SetPath(path); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	if _, err := s.Create("example.com", "x.sslip.io", "80", "admin", 8*24*time.Hour); err == nil {
		t.Error("lifetime over the cap accepted")
	}
	e, err := s.Create("example.com", "203-0-113-7.sslip.io.", "8080", "admin", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if len(e.Token) != 26 || !strings.HasPrefix(e.Host, "p-"+e.Token+".203-0-113-7.sslip.io") || e.URL() != "http://"+e.Host+":8080/" {
		t.Errorf("entry %+v url %s", e, e.URL())
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("store file: %v %v", fi, err)
	}
	if got, st := s.Lookup(strings.ToUpper(e.Host) + ".:8080"); st != Active || got.Token != e.Token {
		t.Errorf("case/trailing-dot lookup: %v %+v", st, got)
	}
	if _, st := s.Lookup(e.Host + ":8080"); st != Active {
		t.Errorf("status %v", st)
	}
	if _, st := s.Lookup("p-other." + "203-0-113-7.sslip.io"); st != NotPreview {
		t.Errorf("unknown token status %v", st)
	}

	// Reload from disk.
	s2 := NewStore()
	if err := s2.SetPath(path); err != nil {
		t.Fatal(err)
	}
	s2.now = s.now
	if _, st := s2.Lookup(e.Host); st != Active {
		t.Errorf("after reload: %v", st)
	}

	now = now.Add(2 * time.Hour)
	if _, st := s.Lookup(e.Host); st != Expired {
		t.Errorf("expired status %v", st)
	}
	if len(s.List()) != 0 {
		t.Error("expired entry listed")
	}

	e2, _ := s.Create("example.com", "b.example.net", "", "admin", time.Hour)
	if ok, _ := s.Revoke(e2.Token); !ok {
		t.Error("revoke failed")
	}
	if _, st := s.Lookup(e2.Host); st != NotPreview {
		t.Errorf("revoked status %v", st)
	}
}

func TestSSLIPBase(t *testing.T) {
	for in, want := range map[string]string{
		"203.0.113.7": "203-0-113-7.sslip.io",
		"2001:db8::1": "2001-db8--1.sslip.io",
		"":            "",
	} {
		if got := SSLIPBase(in); got != want {
			t.Errorf("SSLIPBase(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStoreRemoveDomain(t *testing.T) {
	s := NewStore()
	a, _ := s.Create("shop.example.com", "x.sslip.io", "", "", time.Hour)
	b, _ := s.Create("other.example.com", "x.sslip.io", "", "", time.Hour)
	if n, err := s.RemoveDomain("SHOP.example.com."); err != nil || n != 1 {
		t.Fatalf("removed %d, %v", n, err)
	}
	if _, ok := s.Get(a.Token); ok {
		t.Error("link kept")
	}
	if _, ok := s.Get(b.Token); !ok {
		t.Error("other domain's link removed")
	}
}

// F72600: an explicit port on a real-origin URL is part of the origin. The
// scheme defaults and the preview's own port (a published :18080) map to the
// preview without the port being repeated; another port is another service
// on that host and is left alone.
func TestToPreviewRealOriginPorts(t *testing.T) {
	rw := NewRewriter([]string{"www.example.com", "example.com"}, "www.example.com", false, ph+":18080")
	cases := map[string]string{
		`href="http://www.example.com:18080/wp-login.php"`:   `href="http://` + ph + `:18080/wp-login.php"`,
		`href="https://example.com:443/"`:                    `href="http://` + ph + `:18080/"`,
		`src="//www.example.com:80/a.js"`:                    `src="//` + ph + `:18080/a.js"`,
		`{"u":"http:\/\/www.example.com:18080\/x"}`:          `{"u":"http:\/\/` + ph + `:18080\/x"}`,
		`?r=http%3A%2F%2Fwww.example.com%3A18080%2Fwp-admin`: `?r=http%3A%2F%2F` + ph + `:18080%2Fwp-admin`,
		`href="http://www.example.com:8025/mail"`:            `href="http://www.example.com:8025/mail"`,
		`Visit http://www.example.com: it works`:             `Visit http://` + ph + `:18080: it works`,
	}
	for in, want := range cases {
		if got := string(rw.ToPreview([]byte(in))); got != want {
			t.Errorf("ToPreview(%q)\n got %q\nwant %q", in, got, want)
		}
	}
}

// F72601: every Content-Security-Policy header survives (UWAS's
// security_headers one plus one the application adds); only the directives
// that push to HTTPS go.
func TestResponseWriterKeepsEveryCSP(t *testing.T) {
	rec := httptest.NewRecorder()
	pw := NewResponseWriter(rec, testRewriter(), http.MethodGet)
	pw.Header().Add("Content-Security-Policy", "default-src 'self'; upgrade-insecure-requests")
	pw.Header().Add("Content-Security-Policy", "frame-ancestors 'none'")
	pw.Header().Add("Content-Security-Policy-Report-Only", "img-src https://www.example.com")
	pw.Header().Add("Content-Security-Policy-Report-Only", "script-src 'self'; block-all-mixed-content")
	pw.Header().Set("Content-Type", "text/html")
	pw.WriteHeader(http.StatusOK)
	_, _ = pw.Write([]byte("<p>hi</p>"))
	pw.Finish()
	h := rec.Result().Header
	if got := h.Values("Content-Security-Policy"); len(got) != 2 || got[0] != "default-src 'self'" || got[1] != "frame-ancestors 'none'" {
		t.Errorf("CSP %q", got)
	}
	if got := h.Values("Content-Security-Policy-Report-Only"); len(got) != 2 || got[0] != "img-src http://"+ph || got[1] != "script-src 'self'" {
		t.Errorf("CSP-Report-Only %q", got)
	}
}
