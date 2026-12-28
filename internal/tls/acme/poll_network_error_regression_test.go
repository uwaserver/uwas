package acme

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
)

// flakyPollTransport fails the order polls named in fail (1-based) before they
// reach the CA.
type flakyPollTransport struct {
	n    int
	fail func(n int) bool
}

func (f *flakyPollTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path == "/order/1" {
		if f.n++; f.fail(f.n) {
			return nil, errors.New("connection reset by peer")
		}
	}
	return http.DefaultTransport.RoundTrip(r)
}

// F73483: one dropped connection while polling ended the whole order, although
// the CA was still working on it and 29 polls were left.
func TestPollSurvivesOneNetworkError(t *testing.T) {
	stub := newACMEStub(t, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"status": "valid"})
	})
	if o, err := stub.client.waitForStatus(context.Background(), stub.orderURL, "valid", 3); err != nil || o.Status != "valid" {
		t.Fatalf("control: %v", err)
	}
	t.Log("CONTROL OK: polling without an error")
	stub.client.httpClient = &http.Client{Transport: &flakyPollTransport{fail: func(n int) bool { return n == 1 }}}
	if o, err := stub.client.waitForStatus(context.Background(), stub.orderURL, "valid", 3); err != nil || o.Status != "valid" {
		t.Fatalf("EXPECTED: valid on the next poll ACTUAL: %v\nPROBLEM CONFIRMED", err)
	}
}

// A CA that stays unreachable is given up on soon, with the cause.
func TestPollGivesUpOnUnreachableCA(t *testing.T) {
	stub := newACMEStub(t, func(http.ResponseWriter, *http.Request) {})
	tr := &flakyPollTransport{fail: func(int) bool { return true }}
	stub.client.httpClient = &http.Client{Transport: tr}
	_, err := stub.client.waitForStatus(context.Background(), stub.orderURL, "valid", 30)
	if err == nil || !strings.Contains(err.Error(), "connection reset") || tr.n != 3 {
		t.Errorf("err %v after %d polls, want the network error after 3", err, tr.n)
	}
	// The last allowed poll reports its error, not a timeout.
	tr.n = 0
	if _, err := stub.client.waitForStatus(context.Background(), stub.orderURL, "valid", 1); err == nil || !strings.Contains(err.Error(), "connection reset") {
		t.Errorf("last poll: %v", err)
	}
}
