package rewrite

import "testing"

// F72763: splitLeadingNegLookahead must handle top-level alternation in the
// remainder and literal ']' at the start of a character class.
func TestLeadingNegLookaheadAlternationAndBracketClass(t *testing.T) {
	r, err := ParseRule("^(?!a)b|c", "/x", "")
	if err != nil {
		t.Fatalf("ParseRule: %v", err)
	}
	if ok, _ := r.Match("ac"); !ok {
		t.Fatal("^(?!a)b|c should match 'ac' via |c branch")
	}
	if ok, _ := r.Match("ab"); ok {
		t.Fatal("^(?!a)b|c must not match 'ab'")
	}

	r2, err := ParseRule("^(?![^]]).", "/x", "")
	if err != nil {
		t.Fatalf("ParseRule('^(?![^]]).'): %v", err)
	}
	if ok, _ := r2.Match("]"); !ok {
		t.Fatal("^(?![^]]). should match ']'")
	}
	if ok, _ := r2.Match("b"); ok {
		t.Fatal("^(?![^]]). must not match 'b'")
	}
}
