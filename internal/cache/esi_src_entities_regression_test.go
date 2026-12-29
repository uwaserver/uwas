package cache

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

type esiPathFetcher struct{ paths []string }

func (f *esiPathFetcher) FetchFragment(_, path string, _ *http.Request) ([]byte, int, http.Header, error) {
	f.paths = append(f.paths, path)
	return []byte("F"), 200, http.Header{"Cache-Control": {"no-store"}}, nil
}

// F73535: an ESI tag is XML, so "&" in its src is written "&amp;"; the fragment
// was asked for with that text and lost every query parameter but the first.
func TestESISrcEntities(t *testing.T) {
	for src, want := range map[string]string{
		"/f?a=1":                  "/f?a=1",        // control
		"/f?a=1&b=2":              "/f?a=1&b=2",    // control: unescaped, as before
		"/f?a=1&copy=2":           "/f?a=1&copy=2", // an HTML entity name is not an XML one
		"/f?a=1&amp;b=2":          "/f?a=1&b=2",
		"/f?q=&quot;x&quot;&amp;": `/f?q="x"&`,
		"/f?a=&amp;lt;":           "/f?a=&lt;", // decoded once
	} {
		f := &esiPathFetcher{}
		p := NewESIProcessor(NewEngine(t.Context(), 1<<20, "", 0, nil), f, nil, 0)
		out, err := p.Process([]byte(`<!--esi <esi:include src="`+src+`"/> -->`), "a.test", httptest.NewRequest("GET", "/", nil), nil, 0)
		if err != nil || string(out) != "F" || len(f.paths) != 1 || f.paths[0] != want {
			t.Errorf("src %q: fetched %q (%q, %v), want %q", src, f.paths, out, err, want)
		}
	}
}
