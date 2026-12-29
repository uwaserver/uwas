package htaccess

import (
	"errors"
	"strings"
	"testing"
)

// F73631: a long list of plain directives is fine, one of patterns matched on
// every request is still bounded, however the names are spelled.
func TestParseBoundsPatternsMatchedPerRequest(t *testing.T) {
	if _, err := Parse(strings.NewReader(strings.Repeat("Deny from 203.0.113.7\n", 3000))); err != nil {
		t.Errorf("3000 addresses: %v", err)
	}
	line := "redirectmatch\t^/a$ /b\n"
	if _, err := Parse(strings.NewReader(strings.Repeat(line, MaxRegexDirectives))); err != nil {
		t.Errorf("at the limit: %v", err)
	}
	if _, err := Parse(strings.NewReader(strings.Repeat(line, MaxRegexDirectives+1))); !errors.Is(err, ErrTooManyDirectives) {
		t.Errorf("over the limit: %v, want ErrTooManyDirectives", err)
	}
}
