package rxguard

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
)

// Matcher is a compiled pattern: a *regexp.Regexp, or a pcre where Go's regexp
// cannot express the pattern.
type Matcher interface {
	MatchString(s string) bool
	FindStringSubmatch(s string) []string
}

// CompilePCRE is Compile for the patterns Apache hands to PCRE. What RE2 refuses
// but the .htaccess files of common software use is matched by a small
// backtracking matcher: negative lookaheads ("\.(?!well-known)" of Drupal and
// Nextcloud), repeats over 1000 ("[a-z0-9]{2000,}" of the 6G/7G firewalls) and
// back-references. A pattern neither can handle is an error as before (F73630).
func CompilePCRE(pattern string) (Matcher, error) {
	re, err := Compile(pattern)
	if err == nil {
		return re, nil
	}
	if errors.Is(err, ErrTooComplex) {
		return nil, err
	}
	mu.Lock()
	p, ok := pcreCache[pattern]
	mu.Unlock()
	if !ok {
		p, _ = parsePCRE(pattern)
		mu.Lock()
		if len(pcreCache) >= maxCached {
			pcreCache = map[string]*pcre{}
		}
		pcreCache[pattern] = p
		mu.Unlock()
	}
	if p == nil {
		return nil, err // regexp's own words
	}
	return p, nil
}

// pcreCache is cache for parsePCRE, nil entries included; mu guards it.
var pcreCache = map[string]*pcre{}

var _ Matcher = (*regexp.Regexp)(nil)

type pcreOp uint8

const (
	opMatch pcreOp = iota
	opSet          // one byte of set
	opRep          // min to max bytes of set
	opSplit        // try x, then y
	opJmp          // go to x
	opSave         // capture slot n
	opBegin
	opEnd
	opWord    // \b, or \B when not
	opNotHere // negative lookahead: the program at pc+1 must not match; go on at x
	opRef     // the text of group n again
)

type pcreInst struct {
	op       pcreOp
	set      *[256]bool
	x, y, n  int
	min, max int // max -1: unbounded
	lazy     bool
	not      bool // opWord: \B; opRef: ignore case
}

// pcre is a pattern compiled for backtracking. It works on bytes, as Apache's
// PCRE does.
type pcre struct {
	prog   []pcreInst
	groups int
	refs   bool
}

const (
	maxPCREInst  = 4000
	maxPCRESteps = 4 << 20 // per match; past it the match is given up, as with PCRE's match limit
	maxPCREDepth = 100     // of groups in a pattern
	maxPCRENest  = 1 << 15 // of match calls, which take stack
	maxPCRESeen  = 1 << 17 // states kept in a map, 100 bytes each
	maxPCREBits  = 1 << 26 // states kept as bits
)

var errPCRE = errors.New("unsupported regular expression")

// --- matching ---

type pcreState struct {
	pc, pos int
	caps    [20]int32 // zero without back-references
}

type pcreRun struct {
	p     *pcre
	s     string
	caps  []int
	steps *int
	nest  int
	// seen holds the states that led nowhere, so that each is tried once.
	bits []uint64
	seen map[pcreState]struct{}
}

// Find is m.FindStringSubmatch that also reports whether m came to an answer.
// It is false when the text took more work than one match may cost: a rule that
// refuses requests must then refuse, or padding a request got it past the rule
// (F73526).
func Find(m Matcher, s string) (sub []string, decided bool) {
	if p, ok := m.(*pcre); ok {
		return p.submatch(s)
	}
	return m.FindStringSubmatch(s), true
}

func (p *pcre) MatchString(s string) bool {
	caps, _ := p.find(s)
	return caps != nil
}

func (p *pcre) FindStringSubmatch(s string) []string {
	sub, _ := p.submatch(s)
	return sub
}

func (p *pcre) submatch(s string) (sub []string, decided bool) {
	caps, decided := p.find(s)
	if caps == nil {
		return nil, decided
	}
	out := make([]string, p.groups+1)
	for i := range out {
		if caps[2*i] >= 0 && caps[2*i+1] >= caps[2*i] {
			out[i] = s[caps[2*i]:caps[2*i+1]]
		}
	}
	return out, true
}

// find returns the positions of the first match, nil without one; decided is
// false, and there is none, when it was given up.
func (p *pcre) find(s string) (caps []int, decided bool) {
	steps := 0
	r := &pcreRun{p: p, s: s, caps: make([]int, 2*p.groups+2), steps: &steps}
	if size := len(p.prog) * (len(s) + 1); !p.refs && size <= maxPCREBits {
		r.bits = make([]uint64, size/64+1)
	} else {
		r.seen = map[pcreState]struct{}{}
	}
	for start := 0; start <= len(s) && steps < maxPCRESteps; start++ {
		for i := range r.caps {
			r.caps[i] = -1
		}
		r.caps[0] = start
		found := r.match(0, start)
		if steps >= maxPCRESteps {
			break // also when found: a lookahead may have been given up
		}
		if found {
			return r.caps, true
		}
		if p.prog[0].op == opBegin {
			break
		}
	}
	return nil, steps < maxPCRESteps
}

// tried reports whether the state was tried before and marks it.
func (r *pcreRun) tried(pc, pos int) bool {
	if r.bits != nil {
		i := pc*(len(r.s)+1) + pos
		if r.bits[i/64]&(1<<(i%64)) != 0 {
			return true
		}
		r.bits[i/64] |= 1 << (i % 64)
		return false
	}
	st := pcreState{pc: pc, pos: pos}
	if r.p.refs {
		for i := 2; i < len(r.caps) && i < len(st.caps); i++ {
			st.caps[i] = int32(r.caps[i]) // #nosec G115 -- a position in a bounded string
		}
	}
	if _, ok := r.seen[st]; ok {
		return true
	}
	if len(r.seen) >= maxPCRESeen {
		*r.steps = maxPCRESteps // give up
	}
	r.seen[st] = struct{}{}
	return false
}

func (r *pcreRun) match(pc, pos int) bool {
	if r.nest >= maxPCRENest {
		*r.steps = maxPCRESteps // give up
	}
	r.nest++
	ok := r.run(pc, pos)
	r.nest--
	return ok
}

func (r *pcreRun) run(pc, pos int) bool {
	for {
		if *r.steps++; *r.steps > maxPCRESteps {
			return false
		}
		in := &r.p.prog[pc]
		switch in.op {
		case opMatch:
			r.caps[1] = pos
			return true
		case opSet:
			if pos >= len(r.s) || !in.set[r.s[pos]] {
				return false
			}
			pos++
			pc++
		case opRep:
			if r.tried(pc, pos) {
				return false
			}
			n := 0
			for pos+n < len(r.s) && (in.max < 0 || n < in.max) && in.set[r.s[pos+n]] {
				n++
			}
			*r.steps += n / 8
			if in.lazy {
				for i := in.min; i <= n; i++ {
					if r.match(pc+1, pos+i) {
						return true
					}
				}
				return false
			}
			for i := n; i >= in.min; i-- {
				if r.match(pc+1, pos+i) {
					return true
				}
			}
			return false
		case opSplit:
			if r.tried(pc, pos) {
				return false
			}
			if r.match(in.x, pos) {
				return true
			}
			pc = in.y
		case opJmp:
			pc = in.x
		case opSave:
			old := r.caps[in.n]
			r.caps[in.n] = pos
			if r.match(pc+1, pos) {
				return true
			}
			r.caps[in.n] = old
			return false
		case opBegin:
			if pos != 0 {
				return false
			}
			pc++
		case opEnd:
			if pos != len(r.s) && (pos != len(r.s)-1 || r.s[pos] != '\n') {
				return false
			}
			pc++
		case opWord:
			before := pos > 0 && wordSet[r.s[pos-1]]
			after := pos < len(r.s) && wordSet[r.s[pos]]
			if (before != after) == in.not {
				return false
			}
			pc++
		case opNotHere:
			sub := &pcreRun{p: r.p, s: r.s, caps: append([]int(nil), r.caps...), steps: r.steps, nest: r.nest, seen: map[pcreState]struct{}{}}
			if sub.match(pc+1, pos) {
				return false
			}
			pc = in.x
		case opRef:
			from, to := r.caps[2*in.n], r.caps[2*in.n+1]
			if from < 0 || to < from || len(r.s)-pos < to-from {
				return false
			}
			ref, here := r.s[from:to], r.s[pos:pos+to-from]
			if ref != here && !(in.not && strings.EqualFold(ref, here)) {
				return false
			}
			*r.steps += len(ref) / 8
			pos += len(ref)
			pc++
		}
	}
}

// --- parsing ---

type pcreParser struct {
	src    string
	i      int
	fold   bool
	groups int
	depth  int
	maxRef int
}

func parsePCRE(src string) (*pcre, error) {
	ps := &pcreParser{src: src}
	code, err := ps.alternation()
	if err != nil {
		return nil, err
	}
	if ps.i != len(src) || ps.maxRef > ps.groups || ps.maxRef > 0 && ps.groups > 9 {
		return nil, errPCRE
	}
	return &pcre{prog: append(code, pcreInst{op: opMatch}), groups: ps.groups, refs: ps.maxRef > 0}, nil
}

// at returns code for use n instructions further on; the targets in a piece of
// code count from its own start.
func at(code []pcreInst, n int) []pcreInst {
	out := make([]pcreInst, len(code))
	for i, in := range code {
		switch in.op {
		case opSplit:
			in.x, in.y = in.x+n, in.y+n
		case opJmp, opNotHere:
			in.x += n
		}
		out[i] = in
	}
	return out
}

func (ps *pcreParser) more() bool { return ps.i < len(ps.src) }

func (ps *pcreParser) alternation() ([]pcreInst, error) {
	if ps.depth++; ps.depth > maxPCREDepth {
		return nil, errPCRE
	}
	defer func() { ps.depth-- }()
	left, err := ps.sequence()
	if err != nil || !ps.more() || ps.src[ps.i] != '|' {
		return left, err
	}
	ps.i++
	right, err := ps.alternation()
	if err != nil {
		return nil, err
	}
	// split L1 L2; L1: left; jmp end; L2: right; end:
	code := []pcreInst{{op: opSplit, x: 1, y: len(left) + 2}}
	code = append(code, at(left, 1)...)
	code = append(code, pcreInst{op: opJmp, x: len(left) + 2 + len(right)})
	return checkSize(append(code, at(right, len(left)+2)...))
}

func checkSize(code []pcreInst) ([]pcreInst, error) {
	if len(code) > maxPCREInst {
		return nil, ErrTooComplex
	}
	return code, nil
}

func (ps *pcreParser) sequence() ([]pcreInst, error) {
	var code []pcreInst
	for ps.more() && ps.src[ps.i] != '|' && ps.src[ps.i] != ')' {
		atom, quantifiable, err := ps.atom()
		if err != nil {
			return nil, err
		}
		if quantifiable {
			if atom, err = ps.quantified(atom); err != nil {
				return nil, err
			}
		}
		if code, err = checkSize(append(code, at(atom, len(code))...)); err != nil {
			return nil, err
		}
	}
	return code, nil
}

func (ps *pcreParser) atom() (code []pcreInst, quantifiable bool, err error) {
	c := ps.src[ps.i]
	ps.i++
	switch c {
	case '^':
		return []pcreInst{{op: opBegin}}, false, nil
	case '$':
		return []pcreInst{{op: opEnd}}, false, nil
	case '.':
		return ps.set(func(b byte) bool { return b != '\n' }), true, nil
	case '*', '+', '?':
		return nil, false, errPCRE
	case '[':
		set, err := ps.class()
		if err != nil {
			return nil, false, err
		}
		return []pcreInst{{op: opSet, set: set}}, true, nil
	case '(':
		return ps.group()
	case '\\':
		return ps.escape()
	}
	return ps.set(func(b byte) bool { return b == c }), true, nil
}

func (ps *pcreParser) escape() ([]pcreInst, bool, error) {
	if !ps.more() {
		return nil, false, errPCRE
	}
	c := ps.src[ps.i]
	switch {
	case c == 'b' || c == 'B':
		ps.i++
		return []pcreInst{{op: opWord, not: c == 'B'}}, false, nil
	case c >= '1' && c <= '9':
		ps.i++
		if ps.more() && ps.src[ps.i] >= '0' && ps.src[ps.i] <= '9' {
			return nil, false, errPCRE
		}
		ps.maxRef = max(ps.maxRef, int(c-'0'))
		return []pcreInst{{op: opRef, n: int(c - '0'), not: ps.fold}}, true, nil
	}
	set, err := ps.escapeSet()
	if err != nil {
		return nil, false, err
	}
	return ps.set(func(b byte) bool { return set[b] }), true, nil
}

// escapeSet reads the escape after a backslash that stands for a byte or a class.
func (ps *pcreParser) escapeSet() (*[256]bool, error) {
	c := ps.src[ps.i]
	ps.i++
	var set [256]bool
	fill := func(in *[256]bool, neg bool) (*[256]bool, error) {
		for b := range set {
			set[b] = in[b] != neg
		}
		return &set, nil
	}
	switch c {
	case 'd', 'D':
		return fill(&digitSet, c == 'D')
	case 'w', 'W':
		return fill(&wordSet, c == 'W')
	case 's', 'S':
		return fill(&spaceSet, c == 'S')
	case 'n':
		c = '\n'
	case 't':
		c = '\t'
	case 'r':
		c = '\r'
	case 'f':
		c = '\f'
	case 'x':
		if ps.i+2 > len(ps.src) {
			return nil, errPCRE
		}
		n, err := strconv.ParseUint(ps.src[ps.i:ps.i+2], 16, 8)
		if err != nil {
			return nil, errPCRE
		}
		ps.i += 2
		c = byte(n)
	default:
		if wordSet[c] && c != '_' {
			return nil, errPCRE
		}
	}
	set[c] = true
	return &set, nil
}

// set is the instruction for the bytes in accepts, in either case under (?i).
func (ps *pcreParser) set(in func(byte) bool) []pcreInst {
	var set [256]bool
	for b := 0; b < 256; b++ {
		set[b] = in(byte(b)) || ps.fold && in(otherCase(byte(b)))
	}
	return []pcreInst{{op: opSet, set: &set}}
}

func otherCase(b byte) byte {
	if b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' {
		return b ^ 0x20
	}
	return b
}

// class reads a bracket expression after its "[".
func (ps *pcreParser) class() (*[256]bool, error) {
	var set [256]bool
	neg := ps.more() && ps.src[ps.i] == '^'
	if neg {
		ps.i++
	}
	for first := true; ; first = false {
		if !ps.more() {
			return nil, errPCRE
		}
		c := ps.src[ps.i]
		if c == ']' && !first {
			ps.i++
			break
		}
		if name, _, ok := strings.Cut(strings.TrimPrefix(ps.src[ps.i:], "[:"), ":]"); ok && strings.HasPrefix(ps.src[ps.i:], "[:") {
			re, err := regexp.Compile("[[:" + name + ":]]")
			if err != nil {
				return nil, errPCRE
			}
			for b := 0; b < 128; b++ {
				set[b] = set[b] || re.MatchString(string(rune(b)))
			}
			ps.i += len(name) + 4
			continue
		}
		lo, single, err := ps.classItem(&set)
		if err != nil {
			return nil, err
		}
		if !single || ps.i+1 >= len(ps.src) || ps.src[ps.i] != '-' || ps.src[ps.i+1] == ']' {
			continue
		}
		ps.i++
		hi, single, err := ps.classItem(&set)
		if err != nil || !single || hi < lo {
			return nil, errPCRE
		}
		for b := int(lo); b <= int(hi); b++ {
			set[b] = true
		}
	}
	if ps.fold {
		folded := set
		for b := range set {
			folded[b] = set[b] || set[otherCase(byte(b))]
		}
		set = folded
	}
	if neg {
		for b := range set {
			set[b] = !set[b]
		}
	}
	return &set, nil
}

// classItem adds one member of a class to set; single is false for \d and such.
func (ps *pcreParser) classItem(set *[256]bool) (c byte, single bool, err error) {
	c = ps.src[ps.i]
	ps.i++
	if c != '\\' {
		set[c] = true
		return c, true, nil
	}
	if !ps.more() {
		return 0, false, errPCRE
	}
	esc, err := ps.escapeSet()
	if err != nil {
		return 0, false, err
	}
	n := 0
	for b, in := range esc {
		if in {
			set[b] = true
			c = byte(b)
			n++
		}
	}
	return c, n == 1, nil
}

func (ps *pcreParser) group() ([]pcreInst, bool, error) {
	fold := ps.fold
	rest := ps.src[ps.i:]
	capture, not := 0, false
	switch {
	case strings.HasPrefix(rest, "?i)"):
		ps.i += 3
		ps.fold = true // to the end of the enclosing group, which restores it
		return nil, false, nil
	case strings.HasPrefix(rest, "?i:"):
		ps.i += 3
		ps.fold = true
	case strings.HasPrefix(rest, "?:"):
		ps.i += 2
	case strings.HasPrefix(rest, "?!"):
		ps.i += 2
		not = true
	case strings.HasPrefix(rest, "?"), strings.HasPrefix(rest, "*"):
		return nil, false, errPCRE
	default:
		ps.groups++
		capture = ps.groups
	}
	body, err := ps.alternation()
	if err != nil {
		return nil, false, err
	}
	if !ps.more() || ps.src[ps.i] != ')' {
		return nil, false, errPCRE
	}
	ps.i++
	ps.fold = fold
	switch {
	case not:
		code := append([]pcreInst{{op: opNotHere, x: len(body) + 2}}, at(body, 1)...)
		return append(code, pcreInst{op: opMatch}), false, nil
	case capture > 0:
		code := append([]pcreInst{{op: opSave, n: 2 * capture}}, at(body, 1)...)
		return append(code, pcreInst{op: opSave, n: 2*capture + 1}), true, nil
	}
	return body, true, nil
}

// quantified applies the quantifier that follows atom, if there is one.
func (ps *pcreParser) quantified(atom []pcreInst) ([]pcreInst, error) {
	if !ps.more() {
		return atom, nil
	}
	lo, hi := 0, -1
	switch ps.src[ps.i] {
	case '*':
	case '+':
		lo = 1
	case '?':
		hi = 1
	case '{':
		end := strings.IndexByte(ps.src[ps.i:], '}')
		if end < 0 {
			return atom, nil // a literal brace
		}
		a, b, two := strings.Cut(ps.src[ps.i+1:ps.i+end], ",")
		var err error
		if lo, err = strconv.Atoi(a); err != nil || lo < 0 {
			return atom, nil
		}
		switch {
		case !two:
			hi = lo
		case b != "":
			if hi, err = strconv.Atoi(b); err != nil || hi < lo {
				return nil, errPCRE
			}
		}
		if lo > 65535 || hi > 65535 {
			return nil, errPCRE
		}
		ps.i += end
	default:
		return atom, nil
	}
	ps.i++
	lazy := false
	if ps.more() {
		switch ps.src[ps.i] {
		case '?':
			lazy = true
			ps.i++
		case '+', '*':
			return nil, errPCRE // possessive
		}
	}
	if len(atom) == 1 && atom[0].op == opSet {
		return []pcreInst{{op: opRep, set: atom[0].set, min: lo, max: hi, lazy: lazy}}, nil
	}
	if (max(lo, hi)+1)*(len(atom)+2) > maxPCREInst {
		return nil, ErrTooComplex
	}
	var code []pcreInst
	for range lo {
		code = append(code, at(atom, len(code))...)
	}
	split := func(into, past int) pcreInst {
		if lazy {
			into, past = past, into
		}
		return pcreInst{op: opSplit, x: into, y: past}
	}
	if hi < 0 {
		// loop: split body end; body; jmp loop; end:
		loop := len(code)
		code = append(code, split(loop+1, loop+len(atom)+2))
		code = append(code, at(atom, loop+1)...)
		return append(code, pcreInst{op: opJmp, x: loop}), nil
	}
	end := len(code) + (hi-lo)*(len(atom)+1)
	for range hi - lo {
		code = append(code, split(len(code)+1, end))
		code = append(code, at(atom, len(code))...)
	}
	return code, nil
}

func byteSet(pattern string) (set [256]bool) {
	re := regexp.MustCompile(pattern)
	for b := 0; b < 128; b++ {
		set[b] = re.MatchString(string(rune(b)))
	}
	return set
}

var (
	digitSet = byteSet(`[0-9]`)
	wordSet  = byteSet(`[0-9A-Za-z_]`)
	spaceSet = byteSet(`[ \t\n\r\f\v]`)
)
