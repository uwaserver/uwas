package migrate

import (
	"fmt"
	"strings"
	"testing"
)

var _ = fmt.Sprint

func TestAuditNginxF73808(t *testing.T) {
	run := func(directive string) string {
		c, err := ParseNginx(strings.NewReader("server {server_name a.test; " + directive + "}"))
		if err != nil || len(c) != 1 {
			t.Fatal(err)
		}
		return strings.Join(c[0].IndexFiles, "|")
	}
	if v := run("index index.html;"); v != "index.html" {
		t.Fatal("control", v)
	}
	t.Log("CONTROL OK")
	v := run("index \"home page.html\" index.html;")
	t.Log("EXPECTED:", "home page.html|index.html", "ACTUAL:", v)
	if v != "home page.html|index.html" {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
func TestAuditNginxF73809(t *testing.T) {
	run := func(directive string) string {
		c, err := ParseNginx(strings.NewReader("server {server_name a.test; " + directive + "}"))
		if err != nil || len(c) != 1 {
			t.Fatal(err)
		}
		return func() string {
			d := ConvertToUWAS(c)[0]
			return fmt.Sprintf("%d|%s", d.Redirect.Status, d.Redirect.Target)
		}()
	}
	if v := run("return 302 https://next.test/;"); v != "302|https://next.test/" {
		t.Fatal("control", v)
	}
	t.Log("CONTROL OK")
	v := run("return https://next.test/;")
	t.Log("EXPECTED:", "302|https://next.test/", "ACTUAL:", v)
	if v != "302|https://next.test/" {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
func TestAuditNginxF73810(t *testing.T) {
	run := func(directive string) string {
		c, err := ParseNginx(strings.NewReader("server {server_name a.test; " + directive + "}"))
		if err != nil || len(c) != 1 {
			t.Fatal(err)
		}
		return func() string {
			d := ConvertToUWAS(c)[0]
			return fmt.Sprintf("%v|%s", d.Redirect.PreservePath, d.Redirect.Target)
		}()
	}
	if v := run("return 301 https://next.test$request_uri;"); v != "true|https://next.test" {
		t.Fatal("control", v)
	}
	t.Log("CONTROL OK")
	v := run("return 301 https://next.test${request_uri};")
	t.Log("EXPECTED:", "true|https://next.test", "ACTUAL:", v)
	if v != "true|https://next.test" {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
