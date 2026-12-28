package cache

import (
	"net/http/httptest"
	"testing"
)

// F73332: an include with any attribute besides src, or with single quotes, was
// sent to the browser as an unknown tag instead of the fragment.
func TestF73332ESIIncludeOtherAttributes(t *testing.T) {
	p := newTestESIProcessor(map[string][]byte{"/nav": []byte("NAV")})
	req := httptest.NewRequest("GET", "/", nil)
	for i, tag := range []string{
		`<esi:include src="/nav" />`,
		`<esi:include src="/nav" onerror="continue"/>`,
		`<esi:include alt="/other" src="/nav"/>`,
		`<esi:include src='/nav' />`,
		`<esi:include data-src="/no" src="/nav"></esi:include>`,
	} {
		out, err := p.Process([]byte("<b><!--esi "+tag+" --></b>"), "a.test", req, nil, 0)
		if string(out) != "<b>NAV</b>" || err != nil {
			t.Errorf("%s: PROBLEM CONFIRMED EXPECTED: <b>NAV</b> ACTUAL: %s (%v)", tag, out, err)
		} else if i == 0 {
			t.Log("CONTROL OK")
		}
	}
}
