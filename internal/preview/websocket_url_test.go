package preview

import "testing"

// F73144: a preview is served over plain HTTP only, but a page's wss:// URL
// kept its scheme when the host was rewritten, so its WebSocket went to a TLS
// port that has no certificate for the preview name.
func TestToPreviewWebSocketScheme(t *testing.T) {
	rw := testRewriter()
	if got := string(rw.ToPreview([]byte(`https://example.com/x`))); got != `http://`+ph+`/x` {
		t.Fatalf("control: https URL = %q", got)
	}
	t.Log("CONTROL OK: https:// becomes http:// on the preview")
	for in, want := range map[string]string{
		`new WebSocket("wss://www.example.com/ws")`: `new WebSocket("ws://` + ph + `/ws")`,
		`"wss://example.com:443/ws"`:                `"ws://` + ph + `/ws"`,
		`{"u":"wss:\/\/example.com\/ws"}`:           `{"u":"ws:\/\/` + ph + `\/ws"}`,
		`?s=wss%3A%2F%2Fexample.com%2Fws`:           `?s=ws%3A%2F%2F` + ph + `%2Fws`,
		`?s=wss%3a%2f%2fexample.com%2fws`:           `?s=ws%3A%2F%2F` + ph + `%2fws`,
		`"ws://example.com/ws"`:                     `"ws://` + ph + `/ws"`,
		// Another service or another site is left alone.
		`"wss://example.com:6001/app"`: `"wss://example.com:6001/app"`,
		`"wss://example.com.au/ws"`:    `"wss://example.com.au/ws"`,
	} {
		got := string(rw.ToPreview([]byte(in)))
		t.Logf("EXPECTED: %s", want)
		t.Logf("ACTUAL:   %s", got)
		if got != want {
			t.Errorf("PROBLEM CONFIRMED: ToPreview(%s) = %s", in, got)
		}
	}
}

// What a form saves through the preview must keep the site's own scheme.
func TestToRealWebSocketScheme(t *testing.T) {
	const src = `{"a":"wss://example.com/ws","b":"wss:\/\/example.com\/ws","c":"wss%3A%2F%2Fexample.com%2Fws"}`
	for _, host := range []string{ph, ph + ":8080"} {
		rw := NewRewriter([]string{"example.com"}, "example.com", true, host)
		if got := string(rw.ToReal(rw.ToPreview([]byte(src)))); got != src {
			t.Errorf("round trip on %s = %s", host, got)
		}
	}
	plain := NewRewriter([]string{"example.com"}, "example.com", false, ph)
	if got := plain.ToRealString("ws://" + ph + "/ws"); got != "ws://example.com/ws" {
		t.Errorf("HTTP site = %s", got)
	}
}
