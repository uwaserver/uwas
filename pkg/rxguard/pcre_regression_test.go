package rxguard

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// F73630: patterns Apache's PCRE takes and Go's regexp refuses.
func TestCompilePCREMatchesWhatRE2Cannot(t *testing.T) {
	long := strings.Repeat("a", 2000)
	for _, c := range []struct {
		pattern, in string
		want        []string // nil: no match
	}{
		{`(^|/)\.(?!well-known)`, "sites/.git/config", []string{"/.", "/"}},
		{`(^|/)\.(?!well-known)`, ".well-known/x", nil},
		{`(^|/)\.(?!well-known)`, ".well-known/.env", []string{"/.", "/"}},
		{`^(?:\.(?!well-known)|autotest|occ|db_).*`, ".htaccess", []string{".htaccess"}},
		{`^(?:\.(?!well-known)|autotest|occ|db_).*`, "occ", []string{"occ"}},
		{`^(?:\.(?!well-known)|autotest|occ|db_).*`, "index.php", nil},
		{`(?i)^a(?!b|C)(.)`, "Ad", []string{"Ad", "d"}},
		{`(?i)^a(?!b|C)(.)`, "Ac", nil},
		{`^(?!a(?!b))c`, "c", []string{"c"}},
		{`([a-z0-9]{2000,})`, "x=" + long, []string{long, long}},
		{`([a-z0-9]{2000,})`, "x=" + long[1:] + "-a", nil},
		{`^(/.+)/(.*)::\2$`, "/app/foo/bar::foo/bar", []string{"/app/foo/bar::foo/bar", "/app", "foo/bar"}},
		{`^(/.+)/(.*)::\2$`, "/foo::foo", nil},
		{`^((?:ab)+?)(ab)*(?!x)$`, "ababab", []string{"ababab", "ab", "ab"}},
		{`(?!z)[[:digit:]\-a-c]{2,3}\b`, "--7-", []string{"--7"}},
	} {
		m, err := CompilePCRE(c.pattern)
		if err != nil {
			t.Errorf("%s: %v", c.pattern, err)
			continue
		}
		if got := m.FindStringSubmatch(c.in); !slices.Equal(got, c.want) || m.MatchString(c.in) != (c.want != nil) {
			t.Errorf("%s on %.40q: %.80q, want %.80q", c.pattern, c.in, got, c.want)
		}
	}
	for _, p := range []string{`(`, `^(?!a`, `(?<!x)bot`, `^(?=x)`, `a{3`, `(?!x)*a`, `[z-a](?!x)`, `(a)\2`, strings.Repeat(`(?!x)(ab){900}`, 5)} {
		if p == `a{3` {
			continue // a literal brace
		}
		if _, err := CompilePCRE(p); err == nil {
			t.Errorf("%s compiled", p)
		}
	}
}

// The matcher agrees with Go's regexp on what both can do.
func TestPCREAgreesWithRegexp(t *testing.T) {
	inputs := []string{"", "a", "ab", "abc", "aabbcc", "/a/b.php", "foo.PHP", "a-b_c 9", "xx\n", "((", "0123456789"}
	for _, p := range []string{``, `a|b|`, `^(.*)$`, `^(.*?)(b*)$`, `(a|ab)(c|bcd)?`, `\.(php|phtml)$`, `(?i)\.php$`, `(?i:FOO)\.`,
		`[^a-c]+`, `(a*)*`, `(a*)+b`, `(?:a?){3}b`, `\w+\s\d`, `^/?$`, `\bb`, `a{1,2}b{2}`, `[]a]+`, `[\w.-]+`, `(x+x+)+y`, `^(a)?(b)?c`} {
		want := regexp.MustCompile(p)
		got, err := parsePCRE(p)
		if err != nil {
			t.Errorf("%s: %v", p, err)
			continue
		}
		for _, in := range inputs {
			if in == "xx\n" && strings.Contains(p, "$") {
				continue // "$" is also before a final newline in PCRE
			}
			if g, w := got.FindStringSubmatch(in), want.FindStringSubmatch(in); !slices.Equal(g, w) {
				t.Errorf("%s on %q: %q, regexp says %q", p, in, g, w)
			}
		}
	}
}

func TestPCREWorkIsBounded(t *testing.T) {
	for _, p := range []string{`(x+x+)+y(?!z)`, `^(?:x|-)*(?!.)y`, `^((?:x|-)(?!y))*\1z`, `(?!z)([a-z0-9]{2000,})`, `^(x*)*\1y`, `(x|xx)*(?!.)y`} {
		m, err := CompilePCRE(p)
		if err != nil {
			t.Fatal(err)
		}
		begin := time.Now()
		m.MatchString(strings.Repeat(strings.Repeat("x", 1999)+"-", 500))
		if d := time.Since(begin); d > 30*time.Second { // well under 1s; the race detector is slow
			t.Errorf("%s took %s", p, d)
		}
	}
}
