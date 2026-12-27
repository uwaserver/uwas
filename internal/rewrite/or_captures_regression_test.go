package rewrite

import "testing"

// F73195: Apache stops at the first condition of an [OR] group that matches, so
// %1 is what that one captured. All alternatives were tested, and a later one
// that matched as well replaced the captures: with the usual "www or plain
// http" pair the redirect lost its host name.
func TestORGroupKeepsFirstMatchCaptures(t *testing.T) {
	run := func(host, https string) string {
		rule, err := ParseRule("^(.*)$", "https://%1$1", "R=301,L")
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range [][3]string{{"%{HTTP_HOST}", `^www\.(.+)$`, "[OR]"}, {"%{HTTPS}", "off", ""}} {
			cond, err := ParseCondition(c[0], c[1], c[2])
			if err != nil {
				t.Fatal(err)
			}
			rule.Conditions = append(rule.Conditions, *cond)
		}
		return NewEngine([]*Rule{rule}).Process("/a", "", &Variables{RequestURI: "/a", HTTPHost: host, HTTPS: https}).URI
	}
	if got := run("www.shop.test", "on"); got != "https://shop.test/a" {
		t.Fatalf("control: %s", got)
	}
	t.Log("CONTROL OK")
	got := run("www.shop.test", "off")
	t.Logf("EXPECTED: https://shop.test/a\nACTUAL: %s", got)
	if got != "https://shop.test/a" {
		t.Fatal("F73195: PROBLEM CONFIRMED")
	}
	t.Log("F73195: PROBLEM NOT REPRODUCED")
}
