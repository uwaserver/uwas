package rewrite

import (
	"net/http/httptest"
	"testing"
	"time"
)

func processOne(t *testing.T, url, pattern, target, flags string, conds ...[2]string) *Result {
	t.Helper()
	rule, err := ParseRule(pattern, target, flags)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range conds {
		cond, err := ParseCondition(c[0], c[1], "")
		if err != nil {
			t.Fatal(err)
		}
		rule.Conditions = append(rule.Conditions, *cond)
	}
	r := httptest.NewRequest("GET", url, nil)
	return NewEngine([]*Rule{rule}).Process(r.URL.Path, r.URL.RawQuery, BuildVariables(r, "/srv", "", false))
}

// F72899: a redirect target is built from the decoded path; "#", "%" and "?"
// must be encoded again, as in Apache without [NE].
func TestRedirectEscapesCapturedPath(t *testing.T) {
	theRequest := [2]string{"%{THE_REQUEST}", `^GET\s/(.*)\sHTTP`}
	for _, c := range []struct {
		name, url, pattern, target, flags, want string
		conds                                   [][2]string
	}{
		{"plain", "http://a.test/old/x?k=1", "^/old/(.*)$", "/new/$1", "R=301", "/new/x?k=1", nil},
		{"hash", "http://a.test/old/a%23b", "^/old/(.*)$", "/new/$1", "R=301", "/new/a%23b", nil},
		{"percent", "http://a.test/old/100%25", "^/old/(.*)$", "/new/$1", "R=301", "/new/100%25", nil},
		{"question mark", "http://a.test/old/a%3Fb?k=1", "^/old/(.*)$", "/new/$1", "R=301", "/new/a%3Fb?k=1", nil},
		{"space", "http://a.test/old/a%20b", "^/old/(.*)$", "/new/$1", "R=301", "/new/a%20b", nil},
		{"empty capture", "http://a.test/old/", "^/old/(.*)$", "/new/$1", "R=301", "/new/", nil},
		{"variables", "http://a.test:8080/p%23q", "^", "https://%{HTTP_HOST}%{REQUEST_URI}", "", "https://a.test:8080/p%23q", nil},
		{"NE", "http://a.test/old/a%23b", "^/old/(.*)$", "/new/$1", "R=301,NE", "/new/a#b", nil},
		{"template fragment", "http://a.test/old/x", "^/old/(.*)$", "/new#$1", "R=301", "/new#x", nil},
		{"capture in the target's query", "http://a.test/old/a%23b", "^/old/(.*)$", "/new?p=$1", "R=301", "/new?p=a#b", nil},
		{"encoded text from THE_REQUEST", "http://a.test/a%20b?k=1", "^", "/x/%1", "R=301", "/x/a%20b?k=1", [][2]string{theRequest}},
	} {
		if got := processOne(t, c.url, c.pattern, c.target, c.flags, c.conds...); got.URI != c.want || !got.Redirect {
			t.Errorf("%s: Location %q (redirect %v), want %q", c.name, got.URI, got.Redirect, c.want)
		}
	}
}

// F72900: a "%3F" in the request is path data; it must not cut the substitution
// short and turn the rest of it into a query.
func TestEncodedQuestionMarkStaysInRewrittenPath(t *testing.T) {
	for _, c := range []struct{ url, target, flags, uri, query string }{
		{"http://a.test/doc/x?k=1", "/files/$1.html", "L", "/files/x.html", "k=1"},
		{"http://a.test/doc/secret.key%3Fz?k=1", "/files/$1.html", "L", "/files/secret.key?z.html", "k=1"},
		{"http://a.test/doc/a%3Fb?k=1", "/index.php?p=$1", "L,QSA", "/index.php", "p=a?b&k=1"},
		{"http://a.test/doc/a%3Fb?k=1", "/f/$1?", "L", "/f/a?b", ""},
		{"http://a.test/doc/%3F", "/f/$1", "L", "/f/?", ""},
	} {
		if got := processOne(t, c.url, "^/doc/(.*)$", c.target, c.flags); got.URI != c.uri || got.Query != c.query {
			t.Errorf("%s -> %s: path %q query %q, want %q %q", c.url, c.target, got.URI, got.Query, c.uri, c.query)
		}
	}
}

// F72901: [R=4xx/5xx] ends the request with that status; it was a 302 to the
// same URL.
func TestErrorStatusRedirectFlagRefuses(t *testing.T) {
	for _, c := range []struct {
		flags           string
		status          int
		forbidden, gone bool
	}{
		{"R=404,L", 404, true, false},
		{"redirect=403", 403, true, false},
		{"R=410", 410, false, true},
		{"R=503", 503, true, false},
	} {
		got := processOne(t, "http://a.test/private/x", "^/private/", "-", c.flags)
		if got.Redirect || got.Forbidden != c.forbidden || got.Gone != c.gone || got.StatusCode != c.status {
			t.Errorf("[%s]: %+v", c.flags, *got)
		}
	}
	if got := processOne(t, "http://a.test/public/x", "^/private/", "-", "R=404"); got.Forbidden || got.StatusCode != 0 {
		t.Errorf("other path refused: %+v", *got)
	}
	if f := ParseFlags("R=399"); f.Redirect != 302 || f.Forbidden {
		t.Errorf("R=399: %+v", f)
	}
}

// F72903: %{HTTP:Host} and the documented TIME variables were always empty.
func TestHostHeaderAndTimeVariables(t *testing.T) {
	v := BuildVariables(httptest.NewRequest("GET", "http://a.test:81/", nil), "", "", false)
	for _, name := range []string{"HTTP:Host", "HTTP:HOST", "http:host"} {
		if got := v.lookup(name); got != "a.test:81" {
			t.Errorf("%s = %q", name, got)
		}
	}
	before := time.Now().Truncate(time.Second)
	joined := v.Expand("%{TIME_YEAR}%{TIME_MON}%{TIME_DAY}")
	stamp, err := time.ParseInLocation("20060102150405", v.lookup("TIME"), time.Local)
	after := time.Now()
	if err != nil || stamp.Before(before) || stamp.After(after) {
		t.Errorf("TIME = %v (%v), want between %v and %v", stamp, err, before, after)
	}
	if joined != before.Format("20060102") && joined != after.Format("20060102") {
		t.Errorf("date = %q", joined)
	}
	for _, name := range []string{"TIME_HOUR", "TIME_MIN", "TIME_SEC"} {
		if got := v.lookup(name); len(got) != 2 {
			t.Errorf("%s = %q, want two digits", name, got)
		}
	}
	if got := v.lookup("TIME_WDAY"); len(got) != 1 || got[0] < '0' || got[0] > '6' {
		t.Errorf("TIME_WDAY = %q", got)
	}
}
