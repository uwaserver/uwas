package cloudflare

import (
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

type f73378RT func(*http.Request) (int, string)

func (f f73378RT) RoundTrip(r *http.Request) (*http.Response, error) {
	code, body := f(r)
	return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

// F73378: one zone that refuses the purge (not active yet, or outside the
// token's scope) ended "purge everything" before the other zones, and the reason
// Cloudflare gives was dropped, here and for the account and DNS record calls.
func TestCloudflareFailuresGiveReasonAndPurgeGoesOn(t *testing.T) {
	const denied = `{"success":false,"errors":[{"code":10000,"message":"Authentication error"}]}`
	refuse := ""
	var purged []string
	client := &http.Client{Transport: f73378RT(func(r *http.Request) (int, string) {
		p := r.URL.Path
		if refuse != "" && strings.Contains(p, refuse) {
			return 403, denied
		}
		if strings.HasSuffix(p, "/purge_cache") {
			purged = append(purged, strings.Split(p, "/")[4])
		}
		if strings.HasSuffix(p, "/zones") {
			return 200, `{"success":true,"result":[{"id":"z1","name":"a.test"},{"id":"z2","name":"b.test"},{"id":"z3","name":"c.test"}]}`
		}
		return 200, `{"success":true,"result":{"name":"acc"}}`
	})}
	if err := PurgeCacheWithClient(client, "t", "", true); err != nil || len(purged) != 3 {
		t.Fatalf("control: %v %v", err, purged)
	}
	if _, err := ValidateTokenWithClient(client, "t", "acc1"); err != nil {
		t.Fatalf("control: %v", err)
	}
	t.Log("CONTROL OK")

	refuse, purged = "/zones/z1/purge_cache", nil
	err := PurgeCacheWithClient(client, "t", "", true)
	if err == nil || !strings.Contains(err.Error(), "Authentication error") || !strings.Contains(err.Error(), "a.test") {
		t.Errorf("PROBLEM CONFIRMED: EXPECTED zone name and reason ACTUAL %v", err)
	}
	if !slices.Equal(purged, []string{"z2", "z3"}) {
		t.Errorf("PROBLEM CONFIRMED: EXPECTED z2 and z3 purged ACTUAL %v", purged)
	}
	refuse = "/accounts/"
	if _, err := ValidateTokenWithClient(client, "t", "acc1"); err == nil || !strings.Contains(err.Error(), "Authentication error") {
		t.Errorf("PROBLEM CONFIRMED: account: EXPECTED the reason ACTUAL %v", err)
	}
	refuse = "/dns_records"
	if _, err := FetchDNSRecordsWithClient(client, "t", "z1"); err == nil || !strings.Contains(err.Error(), "Authentication error") {
		t.Errorf("PROBLEM CONFIRMED: records: EXPECTED the reason ACTUAL %v", err)
	}
}
