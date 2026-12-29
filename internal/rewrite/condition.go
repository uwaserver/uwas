package rewrite

import (
	"cmp"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/uwaserver/uwas/pkg/rxguard"
)

// Condition represents a RewriteCond (evaluated before a RewriteRule).
type Condition struct {
	Variable   string          // e.g., "%{REQUEST_URI}", "%{HTTP_HOST}"
	Pattern    rxguard.Matcher // regex pattern (nil for special tests)
	Negated    bool            // "!" prefix
	OrNext     bool            // [OR] flag — OR with next condition
	TestType   string          // "", file test ("-f", "-d", "-l", "-s", "-x"), string ("=", "<", "<=", ">", ">=") or integer ("-eq", "-lt", "-le", "-gt", "-ge") comparison
	RawPattern string
	NoCase     bool   // [NC] flag — case-insensitive pattern / comparison
	Literal    string // right-hand side of a comparison
}

// condFlagNames are RewriteCond's long flag spellings.
var condFlagNames = map[string]string{"ornext": "OR", "nocase": "NC", "novary": "NV"}

// ParseCondition parses a RewriteCond from variable, pattern, and flags.
func ParseCondition(variable, pattern, flags string) (*Condition, error) {
	// Limit pattern length to prevent ReDoS (catastrophic backtracking)
	if len(pattern) > maxPatternLength {
		return nil, ErrPatternTooLong
	}

	c := &Condition{
		Variable:   variable,
		RawPattern: pattern,
	}

	// Check for [OR] flag
	flags = strings.TrimSpace(flags)
	flags = strings.Trim(flags, "[]")
	for _, f := range strings.Split(flags, ",") {
		switch f = canonicalFlag(strings.TrimSpace(f), condFlagNames); {
		case strings.EqualFold(f, "OR"):
			c.OrNext = true
		case strings.EqualFold(f, "NC"):
			c.NoCase = true
		}
	}

	// Check for negation
	if strings.HasPrefix(pattern, "!") {
		c.Negated = true
		pattern = pattern[1:]
	}

	// Check for special file tests
	switch pattern {
	case "-f":
		c.TestType = "-f"
		return c, nil
	case "-d":
		c.TestType = "-d"
		return c, nil
	case "-l", "-h", "-L": // one test, as in Apache
		c.TestType = "-l"
		return c, nil
	case "-s", "-x":
		c.TestType = pattern
		return c, nil
	}

	// Comparisons, which used to compile as regular expressions that match
	// next to nothing, so the rule they guard never fired (F73021).
	if len(pattern) > 3 {
		switch op := pattern[:3]; op {
		case "-ne": // "-ne" is "!-eq"
			c.Negated = !c.Negated
			c.TestType, c.Literal = "-eq", pattern[3:]
			return c, nil
		case "-eq", "-lt", "-le", "-gt", "-ge":
			c.TestType, c.Literal = op, pattern[3:]
			return c, nil
		}
	}
	for _, op := range []string{"<=", ">=", "<", ">"} {
		if lit, ok := strings.CutPrefix(pattern, op); ok {
			c.TestType, c.Literal = op, lit
			return c, nil
		}
	}

	// "=string" is Apache's lexical equality test, not a regex; `=""`
	// compares against the empty string.
	if lit, ok := strings.CutPrefix(pattern, "="); ok {
		if lit == `""` {
			lit = ""
		}
		c.TestType = "="
		c.Literal = lit
		return c, nil
	}

	if c.NoCase {
		pattern = "(?i)" + pattern
	}
	re, err := rxguard.CompilePCRE(pattern)
	if err != nil {
		return nil, err
	}
	c.Pattern = re

	return c, nil
}

// Evaluate tests the condition against the given variables.
// Returns (matched, backreferences).
func (c *Condition) Evaluate(vars *Variables) (bool, []string) {
	matched, captures, _ := c.evaluate(vars, nil, nil, 0)
	return matched, captures
}

// evaluate is Evaluate with a bound on the length of the value a regular
// expression is matched against (0 means none). The last result is false when
// the value is longer than the bound: a match against it would cost
// O(program x length), so the caller treats the request as over budget rather
// than guessing the answer (F14502). ruleMatches are the captures of the
// RewriteRule the condition belongs to and condMatches those of the last
// matched condition before it, which the TestString may reference as $N and
// %N, as in Apache (F68000, F68001).
func (c *Condition) evaluate(vars *Variables, ruleMatches, condMatches []string, maxValue int) (bool, []string, bool) {
	testValue := vars.expandTestString(c.Variable, ruleMatches, condMatches)

	var matched bool
	var captures []string

	switch c.TestType {
	case "-f":
		info, err := os.Stat(testValue)
		matched = err == nil && info.Mode().IsRegular()
	case "-d":
		info, err := os.Stat(testValue)
		matched = err == nil && info.IsDir()
	case "-l":
		info, err := os.Lstat(testValue)
		matched = err == nil && info.Mode()&os.ModeSymlink != 0
	case "-s":
		info, err := os.Stat(testValue)
		matched = err == nil && info.Mode().IsRegular() && info.Size() > 0
	case "-x":
		info, err := os.Stat(testValue)
		matched = err == nil && info.Mode().Perm()&0o111 != 0
	case "<", "<=", ">", ">=":
		matched = compares(c.TestType, compareStrings(testValue, c.Literal, c.NoCase))
	case "-eq", "-lt", "-le", "-gt", "-ge":
		matched = compares(c.TestType, cmp.Compare(atoi(testValue), atoi(c.Literal)))
	case "=":
		if c.NoCase {
			matched = strings.EqualFold(testValue, c.Literal)
		} else {
			matched = testValue == c.Literal
		}
	default:
		if c.Pattern != nil {
			if maxValue > 0 && len(testValue) > maxValue {
				return false, nil, false
			}
			matches, decided := rxguard.Find(c.Pattern, testValue)
			if !decided {
				return false, nil, false
			}
			if matches != nil {
				matched = true
				captures = matches
			}
		}
	}

	if c.Negated {
		matched = !matched
	}

	return matched, captures, true
}

// compares reports whether an ordering (negative, 0, positive) satisfies op.
func compares(op string, order int) bool {
	switch op {
	case "<", "-lt":
		return order < 0
	case "<=", "-le":
		return order <= 0
	case ">", "-gt":
		return order > 0
	case ">=", "-ge":
		return order >= 0
	default: // "-eq"
		return order == 0
	}
}

// compareStrings orders strings as mod_rewrite does: without NC a longer
// string is the greater one, whatever it contains ("1000" > "900").
func compareStrings(a, b string, noCase bool) int {
	if noCase {
		return strings.Compare(strings.ToLower(a), strings.ToLower(b))
	}
	if len(a) != len(b) {
		return cmp.Compare(len(a), len(b))
	}
	return strings.Compare(a, b)
}

// atoi is C's atoi: leading blanks, a sign and digits; anything else ends the
// number, and no digits at all is 0. An overlong number stays at the limit.
func atoi(s string) int64 {
	s = strings.TrimLeft(s, " \t\r\n\v\f")
	end := 0
	if end < len(s) && (s[end] == '-' || s[end] == '+') {
		end++
	}
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}
	n, _ := strconv.ParseInt(s[:end], 10, 64)
	return n
}

// Variables holds server variables for rewrite condition evaluation.
type Variables struct {
	RequestURI      string
	RequestFilename string
	QueryString     string
	HTTPHost        string
	HTTPReferer     string
	HTTPUserAgent   string
	RemoteAddr      string
	RequestMethod   string
	ServerPort      string
	HTTPS           string
	DocumentRoot    string
	ServerName      string
	TheRequest      string // "GET /path HTTP/1.1"
	Proto           string // "HTTP/1.1"
	Header          http.Header
	Env             map[string]string // set by [E=VAR:VAL], read as %{ENV:VAR}
}

// setEnv applies one [E=...] flag, already expanded: "VAR:VAL", "VAR" or "!VAR"
// (F73634).
func (v *Variables) setEnv(s string) {
	if name, ok := strings.CutPrefix(s, "!"); ok {
		delete(v.Env, name)
		return
	}
	name, val, _ := strings.Cut(s, ":")
	if v.Env == nil {
		v.Env = map[string]string{}
	}
	v.Env[name] = val
}

// Expand resolves a variable reference like %{REQUEST_URI} to its value.
// A composite TestString such as "%{DOCUMENT_ROOT}%{REQUEST_URI}" has every
// %{NAME} reference substituted, as in Apache.
func (v *Variables) Expand(s string) string {
	if !strings.Contains(s, "%{") {
		return v.lookup(s) // bare variable name
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if n := v.writeVarRef(&b, s, i); n > 0 {
			i += n - 1
			continue
		}
		if s[i] == '\\' && i+1 < len(s) {
			i++ // an escaped character stands for itself (F73632)
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// expandTestString is Expand plus the backreferences a RewriteCond TestString
// may carry: $0-$9 from the RewriteRule ("%{DOCUMENT_ROOT}/$1.webp") and
// %0-%9 from the last matched condition ("%{DOCUMENT_ROOT}/sites/%2"); without
// them the reference was tested literally and such a rule never fired
// (F68000, F68001). One left-to-right pass, so a captured or variable value is
// never re-expanded.
func (v *Variables) expandTestString(s string, ruleMatches, condMatches []string) string {
	if !hasBackref(s) {
		return v.Expand(s)
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if n := v.writeVarRef(&b, s, i); n > 0 {
			i += n - 1
			continue
		}
		if (s[i] == '$' || s[i] == '%') && i+1 < len(s) && s[i+1] >= '0' && s[i+1] <= '9' {
			matches := ruleMatches
			if s[i] == '%' {
				matches = condMatches
			}
			if idx := int(s[i+1] - '0'); idx < len(matches) {
				b.WriteString(matches[idx])
			}
			i++ // an out-of-range backreference expands to empty
			continue
		}
		if s[i] == '\\' && i+1 < len(s) {
			i++ // "%{REQUEST_FILENAME}\.php": the dot itself (F73632)
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// hasBackref reports whether s contains a $N or %N backreference.
func hasBackref(s string) bool {
	for i := 0; i+1 < len(s); i++ {
		if (s[i] == '$' || s[i] == '%') && s[i+1] >= '0' && s[i+1] <= '9' {
			return true
		}
	}
	return false
}

// writeVarRef writes the value of a %{NAME} reference starting at s[i] and
// returns the number of bytes consumed, or 0 if s[i:] is not a reference.
func (v *Variables) writeVarRef(b *strings.Builder, s string, i int) int {
	val, n := v.varRef(s, i)
	b.WriteString(val)
	return n
}

// varRef returns the value of a %{NAME} reference starting at s[i] and its
// length, 0 if s[i:] is not a reference.
func (v *Variables) varRef(s string, i int) (string, int) {
	if !strings.HasPrefix(s[i:], "%{") {
		return "", 0
	}
	end := strings.IndexByte(s[i+2:], '}')
	if end < 0 {
		return "", 0
	}
	return v.lookup(s[i+2 : i+2+end]), end + 3
}

// lookup returns the value of a bare server variable name.
func (v *Variables) lookup(name string) string {
	switch strings.ToUpper(name) {
	case "REQUEST_URI":
		return v.RequestURI
	case "REQUEST_FILENAME", "SCRIPT_FILENAME": // Apache: the same value
		return v.RequestFilename
	case "QUERY_STRING":
		return v.QueryString
	case "HTTP_HOST":
		return v.HTTPHost
	case "HTTP_REFERER":
		return v.HTTPReferer
	case "HTTP_USER_AGENT":
		return v.HTTPUserAgent
	case "REMOTE_ADDR", "REMOTE_HOST": // no reverse lookup, as with HostnameLookups Off
		return v.RemoteAddr
	case "REQUEST_METHOD":
		return v.RequestMethod
	case "SERVER_PORT":
		return v.ServerPort
	case "HTTPS":
		return v.HTTPS
	case "DOCUMENT_ROOT":
		return v.DocumentRoot
	case "SERVER_NAME":
		return v.ServerName
	case "THE_REQUEST":
		return v.TheRequest
	case "SERVER_PROTOCOL":
		return v.Proto
	case "REQUEST_SCHEME":
		if v.HTTPS == "on" {
			return "https"
		}
		return "http"
	case "HTTP_COOKIE":
		return v.header("Cookie")
	case "HTTP_ACCEPT":
		return v.header("Accept")
	case "HTTP_FORWARDED":
		return v.header("Forwarded")
	case "HTTP_CONNECTION":
		return v.header("Connection")
	case "HTTP_PROXY_CONNECTION":
		return v.header("Proxy-Connection")
	// The server's local time, as in Apache; documented, but always empty (F72903).
	case "TIME":
		return time.Now().Format("20060102150405")
	case "TIME_YEAR":
		return time.Now().Format("2006")
	case "TIME_MON":
		return time.Now().Format("01")
	case "TIME_DAY":
		return time.Now().Format("02")
	case "TIME_HOUR":
		return time.Now().Format("15")
	case "TIME_MIN":
		return time.Now().Format("04")
	case "TIME_SEC":
		return time.Now().Format("05")
	case "TIME_WDAY":
		return strconv.Itoa(int(time.Now().Weekday()))
	default:
		// %{HTTP:Header-Name} reads any request header, as in Apache; an
		// unsupported variable used to be silently empty, so a deny rule
		// keyed on it never matched (F2891).
		if name, ok := strings.CutPrefix(strings.ToUpper(name), "HTTP:"); ok && name != "" {
			return v.header(name)
		}
		if len(name) > 4 && strings.EqualFold(name[:4], "ENV:") {
			val, ok := v.Env[name[4:]]
			if !ok && name[4:] == "HTTPS" && v.HTTPS == "on" {
				return "on" // mod_ssl's variable, absent over plain HTTP
			}
			return val
		}
		return ""
	}
}

// header returns the request header's values joined as Apache does.
func (v *Variables) header(name string) string {
	if strings.EqualFold(name, "Host") {
		return v.HTTPHost // net/http keeps Host out of the header map (F72903)
	}
	return strings.Join(v.Header.Values(name), ", ")
}
