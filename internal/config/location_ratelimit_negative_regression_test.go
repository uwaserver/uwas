package config

import (
	"strings"
	"testing"
	"time"
)

// F73113: a negative location limit or window means "no limit" at run time and
// is refused like the domain's and the global one.
func TestNegativeLocationRateLimitRefused(t *testing.T) {
	dom := func(rl *RateLimitConfig) *Domain {
		return &Domain{Host: "a.test", Type: "static", Root: "/srv", SSL: SSLConfig{Mode: "off"},
			Locations: []LocationConfig{{Match: "/login", RateLimit: rl}}}
	}
	bad := dom(nil)
	bad.Security.RateLimit.Requests = -5
	if ValidateDomain(dom(&RateLimitConfig{Requests: 5})) != nil || ValidateDomain(dom(&RateLimitConfig{})) != nil || ValidateDomain(dom(nil)) != nil || ValidateDomain(bad) == nil {
		t.Fatal("control failed")
	}
	t.Log("CONTROL OK")
	for _, rl := range []*RateLimitConfig{{Requests: -5}, {Requests: 5, Window: Duration{-time.Minute}}} {
		err := ValidateDomain(dom(rl))
		cfg := &Config{Domains: []Domain{*dom(rl)}}
		loadErr := ValidateWithDefaults(cfg)
		t.Logf("%+v EXPECTED: refused ACTUAL: %v / %v", *rl, err, loadErr)
		if err == nil || loadErr == nil || !strings.Contains(err.Error(), "rate_limit") {
			t.Error("PROBLEM CONFIRMED: accepted, and the location has no limit")
		}
	}
}
