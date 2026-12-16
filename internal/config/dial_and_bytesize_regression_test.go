package config

import (
	"testing"

	"gopkg.in/yaml.v3"
)

// F72744: SafeDialControl and ProxyDialControl must block zoned IPv6 link-local addresses.
func TestDialControlBlocksZonedIPv6LinkLocal(t *testing.T) {
	if err := SafeDialControl("tcp6", "[fe80::1%eth0]:80", nil); err == nil {
		t.Fatalf("%s", "SafeDialControl allowed [fe80::1%eth0]:80")
	}
	if err := ProxyDialControl(true)("tcp6", "[fe80::1%eth0]:80", nil); err == nil {
		t.Fatalf("%s", "ProxyDialControl(true) allowed [fe80::1%eth0]:80")
	}
	if err := SafeDialControl("tcp", "93.184.216.34:443", nil); err != nil {
		t.Fatalf("SafeDialControl blocked public IP: %v", err)
	}
}

// F72745: ByteSize.UnmarshalYAML must accept negative integer scalars like UnmarshalJSON.
func TestByteSizeUnmarshalYAMLNegativeInt(t *testing.T) {
	var b ByteSize
	if err := yaml.Unmarshal([]byte("-1"), &b); err != nil {
		t.Fatalf("Unmarshal(-1) error: %v", err)
	}
	if b != -1 {
		t.Fatalf("Unmarshal(-1) = %d, want -1", b)
	}
}
