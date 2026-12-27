package auth

import (
	"fmt"
	"sort"
	"testing"
)

// F73254: ListUsers returned map order, so the rows of the Admin Users page
// changed places on every refresh, next to buttons that delete a row's user.
func TestListUsersOrderIsStable(t *testing.T) {
	m, err := NewManager("", "")
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	for i := range 12 {
		name := fmt.Sprintf("user%02d", (i*7)%12)
		m.users[name] = &User{ID: name, Username: name}
	}
	for range 5 {
		var got []string
		for _, u := range m.ListUsers() {
			got = append(got, u.Username)
		}
		if len(got) != 12 {
			t.Fatalf("control: %d users", len(got))
		}
		if !sort.StringsAreSorted(got) {
			t.Fatalf("CONTROL OK\nEXPECTED: by name\nACTUAL: %v\nPROBLEM CONFIRMED", got)
		}
	}
}
