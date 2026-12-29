package rxguard

import (
	"strings"
	"testing"
)

// F73526: a match that is given up says so.
func TestFindReportsAnUndecidedMatch(t *testing.T) {
	m, err := CompilePCRE(`^(?:(x|xx)*(?!.)y)|evil(?!x)`)
	if err != nil {
		t.Fatal(err)
	}
	if sub, ok := Find(m, "an evil thing"); sub == nil || !ok {
		t.Fatalf("control: %q, %v", sub, ok)
	}
	if sub, ok := Find(m, "nothing"); sub != nil || !ok {
		t.Fatalf("control: %q, %v", sub, ok)
	}
	if sub, ok := Find(m, strings.Repeat("x", 100000)+"evil"); ok {
		t.Errorf("padded text: %.20q, decided", sub)
	}
}
