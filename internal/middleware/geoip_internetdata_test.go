package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func withInternetDataLookup(t *testing.T, apiKey string, handler http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	saved := internetDataURL
	internetDataURL = srv.URL + "/"
	SetGeoIPLookup("internetdata", apiKey)
	t.Cleanup(func() {
		internetDataURL = saved
		SetGeoIPLookup("", "")
	})
}

func TestLookupExternalInternetDataWithoutKey(t *testing.T) {
	withInternetDataLookup(t, "", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/3.80.0.1" || r.Header.Get("Authorization") != "" {
			t.Errorf("request %q, Authorization %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		w.Write([]byte(`{"ip":"3.80.0.1","location":{"country":"US","country_name":"United States"}}`))
	})
	if got := lookupExternal("3.80.0.1"); got != "US" {
		t.Errorf("lookupExternal = %q, want US", got)
	}
}

func TestLookupExternalInternetDataWithKey(t *testing.T) {
	withInternetDataLookup(t, " test-key ", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("Authorization %q", r.Header.Get("Authorization"))
		}
		w.Write([]byte(`{"ip":"2001:db8::1","location":{"country":"DE"}}`))
	})
	if got := lookupExternal("2001:db8::1"); got != "DE" {
		t.Errorf("lookupExternal = %q, want DE", got)
	}
}

func TestLookupExternalInternetDataFailures(t *testing.T) {
	for name, handler := range map[string]http.HandlerFunc{
		"status": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"error":"invalid API key"}`))
		},
		"json": func(w http.ResponseWriter, r *http.Request) {
			w.Write([]byte(`not json`))
		},
	} {
		t.Run(name, func(t *testing.T) {
			withInternetDataLookup(t, "bad", handler)
			if got := lookupExternal("3.80.0.1"); got != "" {
				t.Errorf("lookupExternal = %q, want empty", got)
			}
		})
	}
}

func TestLookupInternetDataUnreachable(t *testing.T) {
	saved := internetDataURL
	t.Cleanup(func() { internetDataURL = saved })
	internetDataURL = "http://127.0.0.1:1/"
	if got := lookupInternetData("3.80.0.1", ""); got != "" {
		t.Errorf("lookupInternetData = %q, want empty", got)
	}
	internetDataURL = "http://[::1"
	if got := lookupInternetData("3.80.0.1", ""); got != "" {
		t.Errorf("lookupInternetData with a bad URL = %q, want empty", got)
	}
}
