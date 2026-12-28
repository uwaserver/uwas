package server

import (
	"strings"
	"testing"
)

// F73337: a certificate UWAS does not renew was reported as "renewal failed".
func TestF73337CertExpiryMessage(t *testing.T) {
	for _, days := range []int{-1, 0, 1, 4} {
		if m := certExpiryMessage(days, true); !strings.HasSuffix(m, ", renewal failed") {
			t.Errorf("renewed, %d days: %q", days, m)
		}
		if m := certExpiryMessage(days, false); strings.Contains(m, "failed") || !strings.Contains(m, "install a new one") {
			t.Errorf("not renewed, %d days: %q", days, m)
		}
	}
}
