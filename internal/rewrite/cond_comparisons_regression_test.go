package rewrite

import (
	"os"
	"path/filepath"
	"testing"
)

// F73021: RewriteCond's comparisons ("<", ">=", "-ge", ...) and the -h, -L and
// -x tests were compiled as regular expressions, so a guard such as
// `RewriteCond %{TIME_HOUR} >20` never fired.
func TestCondComparisons(t *testing.T) {
	dir := t.TempDir()
	script, plain, link := filepath.Join(dir, "run"), filepath.Join(dir, "plain"), filepath.Join(dir, "link")
	for p, mode := range map[string]os.FileMode{script: 0o755, plain: 0o644} {
		if err := os.WriteFile(p, []byte("x"), mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(plain, link); err != nil {
		t.Skip(err)
	}
	for _, tc := range []struct {
		value, pattern, flags string
		want                  bool
	}{
		// Unchanged: regular expressions, equality, file tests.
		{"abc", "^a", "", true}, {"abc", "=abc", "", true}, {"a-eq 1", "a-eq", "", true},
		{plain, "-f", "", true}, {"x>5", "x>5", "", true},
		// Strings. Apache ranks strings of different length by length, unless NC is set.
		{"0830", ">0700", "", true}, {"0630", ">0700", "", false}, {"0700", ">0700", "", false},
		{"0700", ">=0700", "", true}, {"0700", "<=0700", "", true}, {"0701", "<=0700", "", false},
		{"0630", "<0700", "", true}, {"0630", "!<0700", "", false}, {"900", ">1000", "", false},
		{"ABC", ">abb", "NC", true}, {"ABC", ">abb", "", false}, {"900", ">1000", "NC", true}, {"", ">", "", false}, {"a", ">", "", true},
		// Integers; anything that is not a number counts as 0.
		{"12", "-gt 9", "", true}, {"12", "-gt9", "", true}, {"12", "-lt 9", "", false},
		{"9", "-eq 9", "", true}, {"09", "-eq 9", "", true}, {"9", "!-eq 9", "", false},
		{"9", "-ne 9", "", false}, {"9", "-ge 9", "", true}, {"10", "-le 9", "", false},
		{"", "-eq 0", "", true}, {"-3", "-lt 0", "", true}, {"12abc", "-eq 12", "", true}, {"1", "-gt x", "", true},
		{"99999999999999999999", "-gt 5", "", true}, {"-gt", "-gt", "", true},
		// File tests.
		{link, "-h", "", true}, {link, "-L", "", true}, {plain, "-h", "", false},
		{script, "-x", "", true}, {plain, "-x", "", false}, {dir + "/none", "!-x", "", true},
	} {
		c, err := ParseCondition(tc.value+"%{HTTP:X-None}", tc.pattern, tc.flags)
		if err != nil {
			t.Errorf("%q: %v", tc.pattern, err)
			continue
		}
		if got, _ := c.Evaluate(&Variables{}); got != tc.want {
			t.Errorf("PROBLEM CONFIRMED: %q %q [%s]: EXPECTED: %v ACTUAL: %v", tc.value, tc.pattern, tc.flags, tc.want, got)
		}
	}
}
