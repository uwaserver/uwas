package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// F73335: "uwas cache stats" printed its lines in another order on every run
// and large numbers as 1.234567891e+10.
func TestF73335CacheStatsOutput(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"g":1,"cache_misses":7,"bytes_sent":12345678910,"cache_hits":12,"a":2,"b":3,"c":4,"d":5}`)
	}))
	defer srv.Close()
	run := func() string {
		return captureStdout(t, func() {
			if err := (&CacheCommand{}).Run([]string{"stats", "--api-url", srv.URL, "--api-key", "k"}); err != nil {
				t.Fatal(err)
			}
		})
	}
	first := run()
	if !strings.Contains(first, "cache_hits") || !strings.Contains(first, "12") {
		t.Fatalf("control: %s", first)
	}
	t.Log("CONTROL OK")
	if !strings.Contains(first, "12345678910") {
		t.Errorf("PROBLEM CONFIRMED EXPECTED: 12345678910 ACTUAL:\n%s", first)
	}
	for i := 0; i < 10; i++ {
		if again := run(); again != first {
			t.Errorf("PROBLEM CONFIRMED EXPECTED the same order ACTUAL:\n%s\nthen\n%s", first, again)
			break
		}
	}
}
