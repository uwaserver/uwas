package wordpress

import "testing"

// #156: only an active define('FORCE_SSL_ADMIN', true) counts.
func TestForceSSLAdminOn(t *testing.T) {
	cases := map[string]bool{
		"define( 'FORCE_SSL_ADMIN', true );":     true,
		"define(\"FORCE_SSL_ADMIN\",TRUE);":      true,
		"define( 'FORCE_SSL_ADMIN', false );":    false,
		"// define( 'FORCE_SSL_ADMIN', true );":  false,
		"# define( 'FORCE_SSL_ADMIN', true );":   false,
		"$x = 'FORCE_SSL_ADMIN';":                false,
		"<?php\n  define('FORCE_SSL_ADMIN', 1);": true,
	}
	for in, want := range cases {
		if got := forceSSLAdminOn(in); got != want {
			t.Errorf("forceSSLAdminOn(%q) = %v, want %v", in, got, want)
		}
	}
}
