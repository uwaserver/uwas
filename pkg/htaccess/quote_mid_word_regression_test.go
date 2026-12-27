package htaccess

import (
	"reflect"
	"strings"
	"testing"
)

// F73029: as in Apache (ap_getword_conf), a quote character opens a quoted
// argument only as its first character. The usual injection filters carry bare
// quotes inside a pattern; the first one swallowed the rest of the line, flags
// included, so the [OR] was lost and the block never applied.
func TestQuoteInsideArgumentIsLiteral(t *testing.T) {
	cases := []struct {
		line string
		want []string
	}{
		{`RewriteCond %{QUERY_STRING} (<|>|'|") [NC,OR]`, []string{"RewriteCond", "%{QUERY_STRING}", `(<|>|'|")`, "[NC,OR]"}},
		{`ErrorDocument 404 Don't here`, []string{"ErrorDocument", "404", "Don't", "here"}},
		{`Header set X "a 'b' c" env=Y`, []string{"Header", "set", "X", "a 'b' c", "env=Y"}},
		{`Header set X ''`, []string{"Header", "set", "X", ""}},
		{`RewriteCond %{HTTP_REFERER} "a b" [NC]`, []string{"RewriteCond", "%{HTTP_REFERER}", "a b", "[NC]"}},
	}
	for _, c := range cases {
		if got := splitArgs(c.line); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s\n got %q\nwant %q", c.line, got, c.want)
		}
	}
}

// F73030: "AddHandler cgi-script .php" with ExecCGI off is a common way to keep
// scripts from running in an upload directory; it was ignored.
func TestAddHandlerTakesPHPAway(t *testing.T) {
	cases := []struct {
		conf string
		off  bool
	}{
		{"AddHandler cgi-script .php .phtml .pl .py\nOptions -ExecCGI\n", true},
		{"Options -ExecCGI\nAddHandler cgi-script php\n", true},
		{"AddHandler cgi-script .pl .php\n", true},
		{"AddHandler default-handler .php\n", true},
		{"<IfModule mod_mime.c>\nAddHandler cgi-script .php\n</IfModule>\n", true},
		{"AddHandler cgi-script .php\nphp_flag engine on\n", false},
		{"AddHandler cgi-script .php\nOptions +ExecCGI\n", false},
		{"AddHandler cgi-script .pl .cgi .phtml\nOptions -ExecCGI\n", false},
		{"AddHandler application/x-httpd-ea-php82 .php .php8 .phtml\n", false},
		{"AddHandler application/x-httpd-php82___lsphp .php\n", false},
		{"AddHandler fcgid-script .php\n", false},
		{"AddHandler cgi-script\n", false},
	}
	for _, c := range cases {
		ds, err := Parse(strings.NewReader(c.conf))
		if err != nil {
			t.Fatal(err)
		}
		if got := PHPDisabledForFile([]*RuleSet{Convert(ds)}, "x.php"); got != c.off {
			t.Errorf("%q: PHP disabled = %v, want %v", c.conf, got, c.off)
		}
	}
}
