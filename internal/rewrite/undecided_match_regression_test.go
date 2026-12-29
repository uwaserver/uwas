package rewrite

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// F73526: a pattern Go's regexp cannot express may cost only so much work; past
// that it counted as "no match", so a padded request got past an [F] rule.
func TestPaddingDoesNotPassAForbidRule(t *testing.T) {
	inRule, err := ParseRule(`[a-z]+9(?!x)`, "-", "F")
	if err != nil {
		t.Fatal(err)
	}
	any, err := ParseRule(`.*`, "-", "F")
	if err != nil {
		t.Fatal(err)
	}
	cond, err := ParseCondition("%{QUERY_STRING}", `[a-z]+9(?!x)`, "")
	if err != nil {
		t.Fatal(err)
	}
	any.Conditions = []Condition{*cond}
	pad := strings.Repeat("a", 7000)
	for name, c := range map[string]struct {
		rule       *Rule
		uri, query string
		want       bool
	}{
		"rule, control":   {inRule, "/a9", "", true},
		"rule, harmless":  {inRule, "/a-b", "", false},
		"rule, padded":    {inRule, "/" + pad + "/a9", "", true},
		"query, control":  {any, "/", "a9", true},
		"query, harmless": {any, "/", "a=b", false},
		"query, padded":   {any, "/", pad + "=a9", true},
	} {
		e := NewEngine([]*Rule{c.rule})
		vars := BuildVariables(httptest.NewRequest("GET", "/?"+c.query, nil), "/srv", "/srv/x", false)
		if got := e.Process(c.uri, c.query, vars).Forbidden; got != c.want {
			t.Errorf("%s: forbidden = %v, want %v", name, got, c.want)
		}
		if c.want && !e.MightMatch(c.uri) {
			t.Errorf("%s: MightMatch rules it out", name)
		}
	}
}
