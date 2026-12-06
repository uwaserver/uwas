package config

import (
	"testing"
	"time"
)

// #128: php.timeout was never merged, and php.max_upload: 0 could not reset a
// stored limit.
func TestMergeDomainPHPTimeoutAndMaxUpload(t *testing.T) {
	existing := Domain{Host: "a.test", PHP: PHPConfig{MaxUpload: 64 * MB}}

	m := MergeDomain(existing, Domain{PHP: PHPConfig{Timeout: Duration{5 * time.Minute}}}, DomainPatchFields{HasPHPTimeout: true}, false)
	if m.PHP.Timeout.Duration != 5*time.Minute {
		t.Fatalf("timeout = %v, want 5m", m.PHP.Timeout.Duration)
	}
	if m.PHP.MaxUpload != 64*MB {
		t.Fatalf("an untouched max_upload changed to %d", m.PHP.MaxUpload)
	}

	m = MergeDomain(m, Domain{}, DomainPatchFields{HasPHPMaxUpload: true, HasPHPTimeout: true}, false)
	if m.PHP.MaxUpload != 0 || m.PHP.Timeout.Duration != 0 {
		t.Fatalf("explicit 0 did not reset: max_upload=%d timeout=%v", m.PHP.MaxUpload, m.PHP.Timeout.Duration)
	}

	m2 := MergeDomain(Domain{PHP: PHPConfig{Timeout: Duration{time.Minute}}}, Domain{}, DomainPatchFields{}, false)
	if m2.PHP.Timeout.Duration != time.Minute {
		t.Fatalf("an omitted timeout must be kept, got %v", m2.PHP.Timeout.Duration)
	}
}
