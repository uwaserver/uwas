package preview

import (
	"bytes"
	"math/rand"
	"testing"
)

// F73853: the search skips ahead to a byte without case. It must find what
// comparing at every position finds.
func TestIndexFindsTheFirstMatch(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for _, old := range []string{"https://a.b", `ws:\/\/a.b`, "http%3A%2F%2Fa.b", "//a.b", "a-b.b:80", "ab"} {
		const alphabet = "abABhtpsHTPSw:/\\%23fF.-80"
		for range 3000 {
			s := make([]byte, r.Intn(40))
			for i := range s {
				s[i] = alphabet[r.Intn(len(alphabet))]
			}
			for range r.Intn(3) { // whole or cut off, in either case
				m := []byte(old)
				if r.Intn(2) == 0 {
					m = bytes.ToUpper(m)
				}
				at := r.Intn(len(s) + 1)
				s = append(s[:at:at], append(m[r.Intn(2):], s[at:]...)...)
			}
			s = s[:len(s)-r.Intn(min(3, len(s)+1))]
			want := -1
			for i := 0; i+len(old) <= len(s); i++ {
				if bytes.EqualFold(s[i:i+len(old)], []byte(old)) {
					want = i
					break
				}
			}
			if got := (pair{old: []byte(old)}).index(s); got != want {
				t.Fatalf("%q in %q: index %d, want %d", old, s, got, want)
			}
		}
	}
}
