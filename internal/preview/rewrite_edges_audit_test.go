package preview

import (
	"net/url"
	"testing"
)

func TestRewriteEdgeF73875(t *testing.T) {

	rw := NewRewriter([]string{"example.test"}, "example.test", true, "p-token.preview.test")
	want := "http://p-token.preview.test/path"
	if rw.ToPreviewString("https://example.test/path") != want {
		t.Fatal("control")
	}

	u, err := url.Parse("HTTPS://EXAMPLE.test/path")
	if err != nil || u.Scheme != "https" {
		t.Fatal("URL control", u, err)
	}
	got := rw.ToPreviewString("HTTPS://EXAMPLE.test/path")
	t.Log("EXPECTED:", want, "ACTUAL:", got)
	if got != want {
		t.Fatalf("rewritten URL = %q, want %q", got, want)
	}

}
func TestRewriteEdgeF73876(t *testing.T) {

	rw := NewRewriter([]string{"example.test"}, "example.test", false, "p-token.preview.test")
	if rw.ToRealString("https://p-token.preview.test/path") != "http://example.test/path" {
		t.Fatal("control")
	}

	want := "home=http%3A%2F%2Fexample.test%2Fpath"
	got := rw.ToRealString("home=https%3A%2F%2Fp-token.preview.test%2Fpath")
	t.Log("EXPECTED:", want, "ACTUAL:", got)
	if got != want {
		t.Fatalf("rewritten URL = %q, want %q", got, want)
	}

}
