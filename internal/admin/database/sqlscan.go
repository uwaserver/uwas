package database

import (
	"errors"
	"strings"
)

// The explorer hands SQL to the mysql/mariadb command-line client over stdin.
// That client is not a plain SQL pipe: outside string literals it acts on its
// own backslash commands ("\! cmd" runs a shell command, "\T file" tees output
// to a file, "\. file" sources one), and inside /*! ... */ and /*+ ... */
// comments too. sqlScan tokenizes a statement the way the client splits it, so
// the explorer can refuse those before they reach the client.

var (
	errClientCommand  = errors.New("mysql client commands (a backslash outside a string literal) are not allowed")
	errUnterminated   = errors.New("unterminated string, identifier or comment")
	errMultiStatement = errors.New("multi-statement queries not allowed")
)

type sqlTokKind int

const (
	tokWord   sqlTokKind = iota // keyword, bare identifier or number
	tokIdent                    // `quoted identifier` (text is unquoted)
	tokString                   // 'string' or "string" (text is raw, quotes included)
	tokPunct                    // any other single character
)

type sqlTok struct {
	kind sqlTokKind
	text string
}

type sqlScan struct {
	toks       []sqlTok
	hasComment bool
	// execComment is set by /*! ... */ and MariaDB's /*M! ... */: the server runs
	// their content, which is not in toks.
	execComment bool
	// hiddenSemi is set by a ";" in a comment or in a string that also holds a
	// backslash: whether the client splits the statement there depends on its
	// version and on NO_BACKSLASH_ESCAPES.
	hiddenSemi bool
	// oneLine is the statement with every line break outside a string literal
	// turned into a space and a trailing ";" dropped, so it reaches the client
	// as a single line: the client's long-form commands (system, source, tee)
	// are only recognized at the start of a line.
	oneLine string
}

func isWordByte(c byte) bool {
	return c == '_' || c == '$' || c >= 0x80 ||
		(c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// isExecComment reports whether s starts with a comment whose content the server
// executes.
func isExecComment(s string) bool {
	return strings.HasPrefix(s, "/*!") || strings.HasPrefix(s, "/*M!")
}

// scanSQL tokenizes one statement. It fails on any backslash outside a quoted
// string (errClientCommand), on an unterminated literal or comment, and on a
// ";" that is followed by anything but whitespace (errMultiStatement).
func scanSQL(s string) (*sqlScan, error) {
	sc := &sqlScan{}
	var out strings.Builder
	ended := false // a ";" has been seen; only whitespace may follow
	for i := 0; i < len(s); {
		c := s[i]
		if ended && c != ' ' && c != '\t' && c != '\r' && c != '\n' {
			return nil, errMultiStatement
		}
		switch {
		case c == '\\':
			return nil, errClientCommand
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			out.WriteByte(' ')
			i++
		case c == ';':
			ended = true
			i++
		case c == '\'' || c == '"':
			j := i + 1
			for ; j < len(s); j++ {
				if s[j] == '\\' {
					j++ // the client and server both treat it as an escape
					continue
				}
				if s[j] == c {
					if j+1 < len(s) && s[j+1] == c { // doubled quote
						j++
						continue
					}
					break
				}
			}
			if j >= len(s) {
				return nil, errUnterminated
			}
			sc.toks = append(sc.toks, sqlTok{tokString, s[i : j+1]})
			if strings.Contains(s[i:j], ";") && strings.Contains(s[i:j], "\\") {
				sc.hiddenSemi = true
			}
			out.WriteString(s[i : j+1])
			i = j + 1
		case c == '`':
			var name strings.Builder
			j := i + 1
			for ; j < len(s); j++ {
				if s[j] == '\\' {
					// Identifiers never need one, and whether the client
					// treats it as an escape here is not worth betting on.
					return nil, errClientCommand
				}
				if s[j] == '`' {
					if j+1 < len(s) && s[j+1] == '`' {
						name.WriteByte('`')
						j++
						continue
					}
					break
				}
				name.WriteByte(s[j])
			}
			if j >= len(s) {
				return nil, errUnterminated
			}
			sc.toks = append(sc.toks, sqlTok{tokIdent, name.String()})
			out.WriteString(s[i : j+1])
			i = j + 1
		case c == '#' || (c == '-' && strings.HasPrefix(s[i:], "--") &&
			(i+2 == len(s) || strings.ContainsRune(" \t\r\n", rune(s[i+2])))):
			sc.hasComment = true
			nl := strings.IndexByte(s[i:], '\n')
			if nl < 0 {
				nl = len(s) - i
			}
			// Whether the client still acts on a backslash command inside a
			// comment depends on the comment form and client version; refuse.
			if strings.IndexByte(s[i:i+nl], '\\') >= 0 {
				return nil, errClientCommand
			}
			if strings.Contains(s[i:i+nl], ";") {
				sc.hiddenSemi = true
			}
			i += nl
		case c == '/' && strings.HasPrefix(s[i:], "/*"):
			sc.hasComment = true
			end := strings.Index(s[i+2:], "*/")
			if end < 0 {
				return nil, errUnterminated
			}
			if strings.IndexByte(s[i:i+2+end], '\\') >= 0 {
				return nil, errClientCommand
			}
			if strings.Contains(s[i:i+2+end], ";") {
				sc.hiddenSemi = true
			}
			if isExecComment(s[i:]) {
				sc.execComment = true
			}
			out.WriteString(s[i : i+2+end+2])
			i += 2 + end + 2
		case isWordByte(c):
			j := i
			for j < len(s) && isWordByte(s[j]) {
				j++
			}
			sc.toks = append(sc.toks, sqlTok{tokWord, s[i:j]})
			out.WriteString(s[i:j])
			i = j
		default:
			sc.toks = append(sc.toks, sqlTok{tokPunct, string(c)})
			out.WriteByte(c)
			i++
		}
	}
	sc.oneLine = strings.TrimSpace(out.String())
	return sc, nil
}

// hasTopLevelLimit reports whether the statement itself has a LIMIT clause: not
// one of a subquery, nor the word in a string, comment or name.
func (sc *sqlScan) hasTopLevelLimit() bool {
	depth := 0
	for i, t := range sc.toks {
		switch {
		case t.kind == tokPunct && t.text == "(":
			depth++
		case t.kind == tokPunct && t.text == ")":
			depth--
		case t.kind == tokWord && depth == 0 && strings.EqualFold(t.text, "LIMIT"):
			// t.limit is a column and @limit a variable.
			if i == 0 || sc.toks[i-1].kind != tokPunct || (sc.toks[i-1].text != "." && sc.toks[i-1].text != "@") {
				return true
			}
		}
	}
	return false
}

// upperWords returns the upper-cased word tokens (keywords and bare names).
func (sc *sqlScan) upperWords() []string {
	var w []string
	for _, t := range sc.toks {
		if t.kind == tokWord {
			w = append(w, strings.ToUpper(t.text))
		}
	}
	return w
}
