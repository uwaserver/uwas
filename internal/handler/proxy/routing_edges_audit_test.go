package proxy

import (
	"hash/fnv"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRoutingEdgesF73863(t *testing.T) {
	bs := makeBackends(17)
	h := &URIHash{}
	expected := func(req *http.Request) *Backend {
		sum := fnv.New32a()
		sum.Write([]byte(req.URL.RequestURI()))
		return bs[int(sum.Sum32())%len(bs)]
	}
	control := httptest.NewRequest("GET", "/plain", nil)
	if h.Select(bs, control) != expected(control) {
		t.Fatal("control hash")
	}
	t.Log("CONTROL OK")
	r := httptest.NewRequest("GET", "/plain?page=2", nil)
	got, want := h.Select(bs, r), expected(r)
	t.Log("EXPECTED:", want.URL.String(), "ACTUAL:", got.URL.String())
	if got != want {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
