package cli

import (
	"strings"
	"testing"
)

func TestApacheConversionF73895(t *testing.T) {

	control, _ := apacheSite(t, "", "*:80", "DirectoryIndex start.html")
	if strings.Join(control.IndexFiles, ",") != "start.html" {
		t.Fatal("control", control.IndexFiles)
	}

	d, _ := apacheSite(t, "", "*:80", "DirectoryIndex start.html\nDirectoryIndex fallback.html")
	got := strings.Join(d.IndexFiles, ",")
	want := "start.html,fallback.html"
	ok := got == want
	if !ok {
		t.Fatal("converted Apache value differs")
	}
}
func TestApacheConversionF73896(t *testing.T) {

	control, _ := apacheSite(t, "", "*:80", "DirectoryIndex start.html")
	if strings.Join(control.IndexFiles, ",") != "start.html" {
		t.Fatal("control", control.IndexFiles)
	}

	d, _ := apacheSite(t, "", "*:80", "<Proxy balancer://c>\nBalancerMember http://127.0.0.1:8001 status=+D-D\n</Proxy>\nProxyPass / balancer://c/")
	got := len(d.Proxy.Upstreams)
	ok := got == 1
	if !ok {
		t.Fatal("converted Apache value differs")
	}
}
func TestApacheConversionF73897(t *testing.T) {

	control, _ := apacheSite(t, "", "*:80", "DirectoryIndex start.html")
	if strings.Join(control.IndexFiles, ",") != "start.html" {
		t.Fatal("control", control.IndexFiles)
	}

	d, _ := apacheSite(t, "<Directory /srv>\nSetHandler proxy:fcgi://127.0.0.1:9001\n</Directory>\n<Directory /srv/a>\nSetHandler proxy:fcgi://127.0.0.1:9002\n</Directory>\n", "*:80", "")
	got := d.PHP.FPMAddress
	want := "127.0.0.1:9002"
	ok := got == want
	if !ok {
		t.Fatal("converted Apache value differs")
	}
}
