package migrate

import (
	"regexp"
	"strings"
)

// findPHPDefines returns the [start, end) spans of the define(key, …) calls in
// src that are not inside a comment, up to and including the closing ")".
// Every spelling PHP accepts counts ("define (", upper case, line breaks) and
// the value may be any expression. unterminated reports a call whose end could
// not be found; it is not in the list.
func findPHPDefines(src, key string) (calls [][2]int, unterminated bool) {
	re := regexp.MustCompile(`\b(?i:define)\s*\(\s*['"]` + regexp.QuoteMeta(key) + `['"]\s*,`)
	cursor := 0
	for _, m := range re.FindAllStringIndex(src, -1) {
		// Advance once through lexical spans; matches inside a string/comment
		// are examples or data, rather than active define calls.
		for cursor < m[0] {
			if end := phpIgnoredEnd(src, cursor); end > cursor {
				cursor = end
			} else {
				cursor++
			}
		}
		if cursor > m[0] {
			continue
		}
		if end := phpCallEnd(src, m[1]); end > 0 {
			calls = append(calls, [2]int{m[0], end})
		} else {
			unterminated = true
		}
	}
	return calls, unterminated
}

// phpCallEnd returns the offset just past the ")" that closes the call whose
// arguments continue at pos, skipping string literals and nested parentheses,
// or -1 when the statement ends first.
func phpCallEnd(src string, pos int) int {
	depth := 1
	for i := pos; i < len(src); i++ {
		if end := phpIgnoredEnd(src, i); end > i {
			i = end - 1
			continue
		}
		switch src[i] {
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				return i + 1
			}
		case ';':
			return -1
		}
	}
	return -1
}

// phpIgnoredEnd skips one quoted string or comment beginning at pos.
// The returned exclusive end is pos when the byte begins ordinary code.
func phpIgnoredEnd(src string, pos int) int {
	switch src[pos] {
	case '\'', '"':
		quote := src[pos]
		for i := pos + 1; i < len(src); i++ {
			if src[i] == '\\' {
				i++
				continue
			}
			if src[i] == quote {
				return i + 1
			}
		}
		return len(src)
	case '#':
		if end := strings.IndexByte(src[pos:], '\n'); end >= 0 {
			return pos + end
		}
		return len(src)
	case '/':
		if pos+1 >= len(src) {
			return pos
		}
		if src[pos+1] == '/' {
			if end := strings.IndexByte(src[pos:], '\n'); end >= 0 {
				return pos + end
			}
			return len(src)
		}
		if src[pos+1] == '*' {
			if end := strings.Index(src[pos+2:], "*/"); end >= 0 {
				return pos + 2 + end + 2
			}
			return len(src)
		}
	}
	return pos
}

// replacePHPDefines replaces every active define(key, …) call with call and
// reports how many there were.
func replacePHPDefines(src, key, call string) (out string, n int, unterminated bool) {
	calls, unterminated := findPHPDefines(src, key)
	for i := len(calls) - 1; i >= 0; i-- {
		src = src[:calls[i][0]] + call + src[calls[i][1]:]
	}
	return src, len(calls), unterminated
}

// removePHPDefines takes every active define(key, …) call out of src. A call
// that is a statement on lines of its own goes with those lines; any other one
// (behind an if, inside braces, next to other code) becomes "true", so the code
// around it stays valid (F72829).
func removePHPDefines(src, key string) string {
	calls, _ := findPHPDefines(src, key)
	for i := len(calls) - 1; i >= 0; i-- {
		start, end := calls[i][0], calls[i][1]
		lineStart := strings.LastIndexByte(src[:start], '\n') + 1
		lineEnd := len(src)
		if nl := strings.IndexByte(src[end:], '\n'); nl >= 0 {
			lineEnd = end + nl + 1
		}
		if strings.TrimSpace(src[lineStart:start]) == "" &&
			strings.TrimSpace(src[end:lineEnd]) == ";" && phpStatementStart(src[:lineStart]) {
			src = src[:lineStart] + src[lineEnd:]
			continue
		}
		src = src[:start] + "true" + src[end:]
	}
	return src
}

// phpStatementStart reports whether a new, unconditional statement starts after
// before: the last code line ends a statement or a block, or opens one. It says
// no when unsure.
func phpStatementStart(before string) bool {
	before = strings.TrimRight(before, " \t\r\n")
	for {
		line := before[strings.LastIndexByte(before, '\n')+1:]
		if t := strings.TrimSpace(line); !strings.HasPrefix(t, "//") && !strings.HasPrefix(t, "#") {
			break
		}
		before = strings.TrimRight(before[:len(before)-len(line)], " \t\r\n")
	}
	for _, s := range []string{";", "{", "}", "<?php"} {
		if strings.HasSuffix(before, s) {
			return true
		}
	}
	return false
}
