package config

import (
	"strings"
	"testing"
)

func TestValidatePHPPool(t *testing.T) {
	for pool, ok := range map[string]bool{"": true, "shared": true, "dedicated": true, "Dedicated": false, "own": false} {
		cfg := &Config{Domains: []Domain{{Host: "a.example", Type: "php", Root: "/var/www/a", PHP: PHPConfig{Pool: pool}}}}
		err := Validate(cfg)
		bad := err != nil && strings.Contains(err.Error(), "php.pool")
		if bad == ok {
			t.Errorf("pool %q: err=%v", pool, err)
		}
	}
}
