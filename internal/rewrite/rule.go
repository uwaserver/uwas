package rewrite

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/uwaserver/uwas/pkg/rxguard"
)

// ErrPatternTooLong is returned when a rewrite rule pattern exceeds the maximum allowed length.
var ErrPatternTooLong = errors.New("rewrite pattern exceeds maximum length of 8192 characters")

// maxPatternLength is as long as Apache's config lines. The cost of a pattern is
// bounded by rxguard; at 1024 the bad-bot lists of the usual firewall rules were
// refused, and with them, being [F] rules, the whole site (F73631).
const maxPatternLength = 8192

// Rule represents a URL rewrite rule (analogous to Apache's RewriteRule).
type Rule struct {
	Pattern    rxguard.Matcher
	Target     string
	Flags      Flags
	Conditions []Condition
	RawPattern string // original pattern string
	Negated    bool   // "!" prefix: the rule applies when Pattern does NOT match
	// Without, when set, vetoes a match: the rule applies only if Without does
	// not match the URI. It carries a leading PCRE negative lookahead
	// "^(?!X)REST" that RE2 cannot compile (F6100).
	Without *regexp.Regexp
	Alt     *regexp.Regexp // top-level alternation branch after "^(?!X)A|B" (unanchored, not vetoed)
}

// Flags represents parsed RewriteRule flags like [L,R=301,QSA,NC].
type Flags struct {
	Last           bool     // [L] — stop processing after match
	Redirect       int      // [R=301] — redirect with status code (0 = no redirect)
	QSAppend       bool     // [QSA] — append query string
	QSDiscard      bool     // [QSD] — discard the incoming query string
	NoCase         bool     // [NC] — case-insensitive match
	Forbidden      bool     // [F] — return 403
	Gone           bool     // [G] — return 410
	Chain          bool     // [C] — chain with next rule
	Skip           int      // [S=N] — skip N rules
	PassThrough    bool     // [PT] — pass through to next handler
	NoEscape       bool     // [NE] — don't escape special chars
	EnvironmentVar string   // [E=VAR:VAL]
	EnvVars        []string // every [E=...] of the rule
	Status         int      // [R=404] — error status that ends the request (0 = none)
}

// ParseRule parses a rewrite rule from pattern, target, and optional flags string.
func ParseRule(pattern, target, flagStr string) (*Rule, error) {
	// Limit pattern length to prevent ReDoS (catastrophic backtracking)
	if len(pattern) > maxPatternLength {
		return nil, ErrPatternTooLong
	}

	flags := ParseFlags(flagStr)

	// Apache: a pattern prefixed with "!" is negated (no $N backreferences).
	expr, negated := strings.CutPrefix(pattern, "!")

	opts := ""
	if flags.NoCase {
		opts = "(?i)"
	}

	var re rxguard.Matcher
	var without, alt *regexp.Regexp
	if plain, err := rxguard.Compile(opts + expr); err == nil {
		re = plain
	} else if rest, w, a, ok := splitLeadingNegLookahead(opts, expr); ok {
		// A leading negative lookahead is the common PCRE idiom RE2 lacks
		// ("^(?!index\\.php$).*\\.php$"). A rule that cannot be compiled is
		// dropped, and a dropped [F] guard serves what it was blocking.
		re, without, alt = rest, w, a
	} else if re, err = rxguard.CompilePCRE(opts + expr); err != nil {
		return nil, err
	}

	return &Rule{
		Pattern:    re,
		Target:     target,
		Flags:      flags,
		RawPattern: pattern,
		Negated:    negated,
		Without:    without,
		Alt:        alt,
	}, nil
}

// splitLeadingNegLookahead compiles "^(?!A)REST" as REST anchored at the start
// plus a veto pattern A. Only a lookahead that has no capture groups is taken,
// so $N numbering is unchanged; anything else is reported as unsupported.
func splitLeadingNegLookahead(opts, expr string) (rest, without, alt *regexp.Regexp, ok bool) {
	const head = "^(?!"
	if !strings.HasPrefix(expr, head) {
		return nil, nil, nil, false
	}
	depth, inClass, classStart := 1, false, -1
	end := -1
	for i := len(head); i < len(expr) && end < 0; i++ {
		switch c := expr[i]; {
		case c == '\\':
			i++
		case inClass:
			if c == ']' && i > classStart+1 && !(i == classStart+2 && expr[classStart+1] == '^') {
				inClass = false
			}
		case c == '[':
			inClass = true
			classStart = i
		case c == '(':
			if i+1 >= len(expr) || expr[i+1] != '?' {
				return nil, nil, nil, false // capture group inside the lookahead
			}
			depth++
		case c == ')':
			if depth--; depth == 0 {
				end = i
			}
		}
	}
	if end < 0 {
		return nil, nil, nil, false
	}
	w, err := rxguard.Compile(opts + "^(?:" + expr[len(head):end] + ")")
	if err != nil {
		return nil, nil, nil, false
	}
	tail := expr[end+1:]
	if pipe := firstTopLevelPipe(tail); pipe >= 0 {
		r, err := rxguard.Compile(opts + "^(?:" + tail[:pipe] + ")")
		if err != nil {
			return nil, nil, nil, false
		}
		a, err := rxguard.Compile(opts + tail[pipe+1:])
		if err != nil {
			return nil, nil, nil, false
		}
		return r, w, a, true
	}
	r, err := rxguard.Compile(opts + "^" + tail)
	if err != nil {
		return nil, nil, nil, false
	}
	return r, w, nil, true
}

func firstTopLevelPipe(s string) int {
	depth, inClass, classStart := 0, false, -1
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\':
			i++
		case inClass:
			if c == ']' && i > classStart+1 && !(i == classStart+2 && s[classStart+1] == '^') {
				inClass = false
			}
		case c == '[':
			inClass = true
			classStart = i
		case c == '(':
			depth++
		case c == ')':
			if depth > 0 {
				depth--
			}
		case c == '|' && depth == 0:
			return i
		}
	}
	return -1
}

// ruleFlagNames are mod_rewrite's long flag spellings (flags are
// case-insensitive); "[forbidden]" is as good as "[F]" for Apache.
var ruleFlagNames = map[string]string{
	"chain": "C", "cookie": "CO", "discardpath": "DPI", "env": "E",
	"forbidden": "F", "gone": "G", "handler": "H", "last": "L", "next": "N",
	"nocase": "NC", "noescape": "NE", "nosubreq": "NS", "proxy": "P",
	"passthrough": "PT", "qsappend": "QSA", "qsdiscard": "QSD",
	"qslast": "QSL", "redirect": "R", "skip": "S", "type": "T",
}

// canonicalFlag rewrites a long flag name ("redirect=301") to its short form
// ("R=301"); anything else is returned unchanged. The engine only knew the
// short names, so a long-spelled [forbidden] guard forbade nothing (F7001).
func canonicalFlag(part string, names map[string]string) string {
	name, val, hasVal := strings.Cut(part, "=")
	short, ok := names[strings.ToLower(name)]
	if !ok {
		return part
	}
	if hasVal {
		return short + "=" + val
	}
	return short
}

// ParseFlags parses a flag string like "L,R=301,QSA,NC" into Flags.
func ParseFlags(s string) Flags {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "[]")
	if s == "" {
		return Flags{}
	}

	var f Flags
	for _, part := range strings.Split(s, ",") {
		part = canonicalFlag(strings.TrimSpace(part), ruleFlagNames)
		upper := strings.ToUpper(part)

		switch {
		case upper == "L", upper == "END":
			// [END] also ends the pass and, unlike [L], stops re-processing;
			// Process already returns on Last without a further pass.
			f.Last = true
		case upper == "QSA":
			f.QSAppend = true
		case upper == "QSD":
			f.QSDiscard = true
		case upper == "NC":
			f.NoCase = true
		case upper == "F":
			f.Forbidden = true
		case upper == "G":
			f.Gone = true
		case upper == "C":
			f.Chain = true
		case upper == "PT":
			f.PassThrough = true
		case upper == "NE":
			f.NoEscape = true
		case strings.HasPrefix(upper, "R="):
			code, err := strconv.Atoi(part[2:])
			if err != nil {
				// Apache's symbolic statuses (F6402).
				switch strings.ToLower(part[2:]) {
				case "permanent":
					code = 301
				case "seeother":
					code = 303
				}
			}
			if code >= 400 && code <= 599 {
				// Apache drops the substitution and answers with the status: a
				// guard, not a redirect. As a 302 it sent the client to the same
				// URL again (F72901).
				f.Status = code
				f.Forbidden = code != http.StatusGone
				f.Gone = f.Gone || code == http.StatusGone
				continue
			}
			f.Redirect = redirectStatus(code)
		case upper == "R":
			f.Redirect = 302
		case strings.HasPrefix(upper, "S="):
			var err error
			f.Skip, err = strconv.Atoi(part[2:])
			if err != nil {
				f.Skip = 0
			}
		case strings.HasPrefix(upper, "E="):
			f.EnvironmentVar = part[2:]
			f.EnvVars = append(f.EnvVars, part[2:])
		}
	}
	return f
}

// redirectStatus returns code when it is a redirect status, 302 otherwise.
// http.Redirect writes whatever it is given, so a 200 or 404 became a
// "redirect" without redirecting and a code below 100 panics the handler.
func redirectStatus(code int) int {
	switch code {
	case 301, 302, 303, 307, 308:
		return code
	}
	return 302
}

// matchesURI reports whether the rule's pattern applies to uri, without
// capturing. Match and Engine.MightMatch both decide through it: MightMatch
// once read only Pattern and Negated, so a negated rule whose pattern also
// carries a Without veto was said not to match where Match said it did, and the
// server then skipped Process, [F] guard and all (F16600).
// A match that was given up counts as one, for Process to look at (F73526).
func (r *Rule) matchesURI(uri string) bool {
	matched, _, decided := r.match(uri)
	return matched || !decided
}

// Match tests if the rule matches the given URI and returns backreferences.
func (r *Rule) Match(uri string) (bool, []string) {
	matched, captures, _ := r.match(uri)
	return matched, captures
}

// match is Match that also reports whether the pattern came to an answer; it is
// false when matching uri took more work than allowed (F73526).
func (r *Rule) match(uri string) (matched bool, captures []string, decided bool) {
	matches, decided := rxguard.Find(r.Pattern, uri)
	if !decided {
		return false, nil, false
	}
	hit := matches != nil && (r.Without == nil || !r.Without.MatchString(uri))
	if !hit && r.Alt != nil {
		matches = r.Alt.FindStringSubmatch(uri)
		hit = matches != nil
	}
	if r.Negated {
		return !hit, nil, true
	}
	if !hit {
		return false, nil, true
	}
	return true, matches, true
}

// Apply substitutes backreferences ($1.. for the rule, %1.. for conditions) in
// the target string. It does a single left-to-right pass so that a value
// captured by one group can never be re-interpreted as another backreference
// (e.g. a request path captured into $2 that itself contains the text "$1").
// Backreferences are single-digit, matching Apache mod_rewrite.
func (r *Rule) Apply(target string, ruleMatches, condMatches []string) string {
	return r.apply(target, ruleMatches, condMatches, nil)
}

// apply is Apply plus %{NAME} server-variable expansion when vars is non-nil,
// done in the same single pass so captured text is never re-expanded.
func (r *Rule) apply(target string, ruleMatches, condMatches []string, vars *Variables) string {
	out, _ := r.applyLimited(target, ruleMatches, condMatches, vars, 0)
	return out
}

// applyLimited is apply with a bound on the length of the result (0 means
// none). The second result is false, and the output unusable, once the
// substitution would exceed it: a target such as "$1$1$1..." multiplies the
// URI, and rewriting it again on the next pass multiplies it again (F14500).
// The bound is checked after every piece is written, so no more than one
// variable or capture is held beyond it.
func (r *Rule) applyLimited(target string, ruleMatches, condMatches []string, vars *Variables, limit int) (string, bool) {
	out, _, ok := r.expand(target, ruleMatches, condMatches, vars, limit, nil)
	return out, ok
}

// expand is applyLimited that also reports where the target's own first "?"
// ended up in the result (-1 without one), and passes every inserted capture
// and variable before it through esc when esc is set.
func (r *Rule) expand(target string, ruleMatches, condMatches []string, vars *Variables, limit int, esc func(string) string) (string, int, bool) {
	var b strings.Builder
	b.Grow(len(target))
	query := -1
	insert := func(s string) {
		if esc != nil && query < 0 {
			s = esc(s)
		}
		b.WriteString(s)
	}
	for i := 0; i < len(target); i++ {
		if limit > 0 && b.Len() > limit {
			return "", -1, false
		}
		c := target[i]
		if vars != nil {
			if val, n := vars.varRef(target, i); n > 0 {
				insert(val)
				i += n - 1
				continue
			}
		}
		if (c == '$' || c == '%') && i+1 < len(target) && target[i+1] >= '0' && target[i+1] <= '9' {
			idx := int(target[i+1] - '0')
			matches := ruleMatches
			if c == '%' {
				matches = condMatches
			}
			if idx < len(matches) {
				insert(matches[idx])
			}
			i++ // consume the digit (an out-of-range backref expands to empty)
			continue
		}
		if c == '\\' && i+1 < len(target) {
			i++ // Apache: the next character as it is (F73632)
			c = target[i]
		}
		if c == '?' && query < 0 {
			query = b.Len()
		}
		b.WriteByte(c)
	}
	if limit > 0 && b.Len() > limit {
		return "", -1, false
	}
	return b.String(), query, true
}

// escapeRedirectText percent-encodes the characters that would change the
// meaning of a Location path when they come from the decoded request path. A
// "%XX" is kept: it is text captured in its encoded form (THE_REQUEST, Referer).
// A "?" is encoded only when it is path data.
func escapeRedirectText(s string, question bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= ' ' || c == 0x7f || c == '#' || (c == '?' && question) ||
			(c == '%' && (i+2 >= len(s) || !isHex(s[i+1]) || !isHex(s[i+2]))) {
			const hex = "0123456789ABCDEF"
			b.Write([]byte{'%', hex[c>>4], hex[c&15]})
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

func isHex(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}
