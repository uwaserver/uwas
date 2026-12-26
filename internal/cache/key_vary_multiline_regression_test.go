package cache

import (
	"net/http/httptest"
	"testing"
)

// F72872: only the first line of a vary_by_headers header was part of the key,
// so "en" + "fr" on two lines shared the entry of "en" (RFC 9111 section 4.1).
func TestVaryHeaderLinesAllInKey(t *testing.T) {
	vary := []string{"Accept-Encoding", "Accept-Language"}
	keys := func(lines ...string) (page, fragment string) {
		r := httptest.NewRequest("GET", "http://a.test/", nil)
		r.Header["Accept-Language"] = lines
		return GenerateKey(r, vary), esiFragmentKeyFor("a.test", "/f", r, vary)
	}
	page1, frag1 := keys("en")
	page2, frag2 := keys("en", "fr")
	if page1 == page2 {
		t.Error("page key ignores the second header line")
	}
	if frag1 == frag2 {
		t.Error("ESI fragment key ignores the second header line")
	}
	if joined, _ := keys("en, fr"); joined != page2 {
		t.Error("one combined line and two lines are the same field value but get two keys")
	}
}
