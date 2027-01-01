package firewall

import (
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strings"
)

// normalizeFrom returns "" for "any"/"anywhere"/empty; otherwise a trimmed address.
func normalizeFrom(from string) string {
	from = strings.TrimSpace(from)
	if from == "" {
		return ""
	}
	switch strings.ToLower(from) {
	case "any", "anywhere", "*":
		return ""
	}
	return from
}

// validateFrom accepts empty (anywhere), an IP, or a CIDR prefix.
func validateFrom(from string) error {
	from = normalizeFrom(from)
	if from == "" {
		return nil
	}
	if _, err := netip.ParseAddr(from); err == nil {
		return nil
	}
	if _, err := netip.ParsePrefix(from); err == nil {
		return nil
	}
	return invalidRulef("invalid source address %q — use an IP or CIDR (e.g. 203.0.113.10 or 10.0.0.0/8)", from)
}

// normalizePort returns "" for empty/"any"/"all"/"*" (meaning any port).
func normalizePort(port string) string {
	p := strings.TrimSpace(strings.ToLower(port))
	if p == "" || p == "any" || p == "all" || p == "*" {
		return ""
	}
	return strings.TrimSpace(port)
}

// buildPortRuleArgs builds `ufw <action> …` args (without the binary name).
// When insertAt > 0 the command is `insert <n> <action> …`.
// Empty / "any" port means all ports (`from …` or `from any to any`).
func buildPortRuleArgs(action, port, proto, from string, insertAt int) ([]string, error) {
	action = strings.ToLower(strings.TrimSpace(action))
	if action != "allow" && action != "deny" && action != "reject" {
		return nil, invalidRulef("invalid action %q", action)
	}
	port = normalizePort(port)
	if port != "" {
		if err := validatePort(port); err != nil {
			return nil, err
		}
	}
	if err := validateProto(proto); err != nil {
		return nil, err
	}
	from = normalizeFrom(from)
	if err := validateFrom(from); err != nil {
		return nil, err
	}

	var args []string
	if insertAt > 0 {
		args = append(args, "insert", fmt.Sprintf("%d", insertAt))
	}
	args = append(args, action)

	if port == "" {
		// Any port: source-scoped or blanket.
		if from != "" {
			args = append(args, "from", from)
			return args, nil
		}
		args = append(args, "from", "any", "to", "any")
		return args, nil
	}

	if from != "" {
		args = append(args, "from", from, "to", "any", "port", port)
		if proto != "" {
			args = append(args, "proto", strings.ToLower(proto))
		}
		return args, nil
	}

	target := port
	if proto != "" {
		target = port + "/" + strings.ToLower(proto)
	}
	args = append(args, target)
	return args, nil
}

// position is the number `ufw insert` takes to put a rule above r.
func (r Rule) position() int {
	if r.Number > 0 {
		return r.Number
	}
	return r.pos
}

// isV6Source reports a source only IPv6 traffic can have. ufw keeps such a rule
// among its IPv6 rules and refuses it at the number of an IPv4 one.
func isV6Source(from string) bool { return strings.Contains(from, ":") }

// sourceCovers reports whether every address of from is in outer.
func sourceCovers(outer, from string) bool {
	if normalizeFrom(outer) == "" {
		return true
	}
	o, ok1 := sourcePrefix(outer)
	f, ok2 := sourcePrefix(from)
	return ok1 && ok2 && o.Bits() <= f.Bits() && o.Contains(f.Addr())
}

func sourcePrefix(from string) (netip.Prefix, bool) {
	from = normalizeFrom(from)
	if a, err := netip.ParseAddr(from); err == nil {
		return netip.PrefixFrom(a, a.BitLen()), true
	}
	p, err := netip.ParsePrefix(from)
	return p, err == nil
}

// insertPosition returns the position a new rule must take to have an effect,
// 0 to append it. ufw stops at the first match:
//   - an allow goes above the first port deny and the default deny, but an allow
//     for everyone not above a deny for one source, which it would undo;
//   - a deny for one source goes above the first allow that covers it (F73212);
//     a deny for everyone is appended, so it cannot cut off what is allowed.
func insertPosition(rules []Rule, action, from string) int {
	everyone := normalizeFrom(from) == "" || coversAllSources(from)
	for _, r := range rules {
		if (r.V6 || isV6Source(r.From)) != isV6Source(from) {
			continue
		}
		denies := strings.EqualFold(r.Action, "DENY") || strings.EqualFold(r.Action, "REJECT")
		if !strings.EqualFold(action, "allow") {
			if !everyone && !denies && sourceCovers(r.From, from) {
				return r.position()
			}
			continue
		}
		if !denies {
			continue
		}
		// A deny of a source alone (To=Anywhere, no port) stays above the allows.
		if r.Port != "" && (!everyone || normalizeFrom(r.From) == "" || coversAllSources(r.From)) {
			return r.position()
		}
		// ... except above an allow for a part of that source.
		if isDefaultDeny(r) || !everyone && !sourceCovers(from, r.From) && sourceCovers(r.From, from) {
			return r.position()
		}
	}
	return 0
}

// ufwError reports a refused ufw command with ufw's own reason.
func ufwError(out []byte) error {
	reason, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	if reason == "" {
		return fmt.Errorf("firewall rule failed")
	}
	return fmt.Errorf("firewall rule failed: %s", reason)
}

// ruleExists reports whether an equivalent rule is already present.
func ruleExists(rules []Rule, action, port, proto, from string) bool {
	action = strings.ToUpper(action)
	from = normalizeFrom(from)
	port = normalizePort(port)
	proto = strings.ToLower(proto)
	for _, r := range rules {
		if strings.ToUpper(r.Action) != action || r.scope != "" {
			continue
		}
		if normalizePort(r.Port) != port {
			continue
		}
		rp := strings.ToLower(r.Proto)
		// A rule without a protocol covers every protocol; a protocol-specific
		// rule covers a request for all protocols (proto "") only in part.
		if rp != "" && rp != proto {
			continue
		}
		if normalizeFrom(r.From) != from {
			continue
		}
		return true
	}
	return false
}

// isDefaultDeny reports a blanket DENY any→any (the numbered default-deny row).
func isDefaultDeny(r Rule) bool {
	return strings.ToUpper(r.Action) == "DENY" && normalizePort(r.Port) == "" && r.Proto == "" && normalizeFrom(r.From) == "" && r.scope == ""
}

// hasDefaultDeny reports whether a blanket IPv4 deny any/any is present.
// IPv6-only twins do not count: after a bad move the v4 row can vanish while
// the v6 DENY remains, and treating that as "present" blocked re-adding IPv4.
func hasDefaultDeny(rules []Rule) bool {
	for _, r := range rules {
		if !r.V6 && isDefaultDeny(r) {
			return true
		}
	}
	return false
}

// EnsureDefaultDenyAtBottom appends a numbered `deny from any to any` when the
// IPv4 default deny is missing.
func EnsureDefaultDenyAtBottom() error {
	lockRules()
	defer rulesMu.Unlock()
	return ensureDefaultDenyAtBottom()
}

// HealDefaultDeny puts the IPv4 default deny back when an older move left only
// its IPv6 twin on an active firewall. It changes nothing else: the Firewall page
// calls it, and added the rule to any firewall. On one that was off, a rule
// allowing SSH and "ufw enable" typed later came below it and locked everybody
// out; on one that allows by default it closed every port without a rule.
func HealDefaultDeny() error {
	lockRules()
	defer rulesMu.Unlock()
	if _, err := execLookPathFn("ufw"); err != nil {
		return nil
	}
	st := getUFWStatus()
	if !st.Active || !slices.ContainsFunc(st.Rules, func(r Rule) bool { return r.V6 && isDefaultDeny(r) }) {
		return nil
	}
	return ensureDefaultDenyAtBottom()
}

// ensureDefaultDenyAtBottom appends a single numbered `deny from any to any`
// when the IPv4 row is missing. UFW's default policy is invisible in the panel;
// operators want an explicit bottom rule so allow-above-deny is visible.
func ensureDefaultDenyAtBottom() error {
	if _, err := execLookPathFn("ufw"); err != nil {
		return fmt.Errorf("ufw not installed")
	}
	st := getUFWStatus()
	if hasDefaultDeny(st.Rules) {
		return nil
	}
	args, err := buildPortRuleArgs("deny", "", "", "", 0)
	if err != nil {
		return err
	}
	if _, err := execCommandFn("ufw", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("firewall rule failed")
	}
	// Adding deny any/any may recreate a v6 twin that already existed alone.
	deduplicateRules()
	return nil
}

// addPortRule adds an allow/deny rule where insertPosition puts it. ufw takes a
// port range only with a protocol, so one for both becomes two rules (F73213).
func addPortRule(action, port, proto, from, comment string) error {
	lockRules()
	defer rulesMu.Unlock()
	if proto == "" && strings.Contains(port, ":") {
		if err := addPortRuleLocked(action, port, "tcp", from, comment); err != nil {
			return err
		}
		proto = "udp"
	}
	return addPortRuleLocked(action, port, proto, from, comment)
}

func addPortRuleLocked(action, port, proto, from, comment string) error {
	if _, err := execLookPathFn("ufw"); err != nil {
		return fmt.Errorf("ufw not installed")
	}
	port = normalizePort(port)
	st := getUFWStatus()
	if ruleExists(st.Rules, action, port, proto, from) {
		// While the firewall is off a rule left for IPv6 alone is listed like one
		// for both, and SSH over IPv4 stayed closed after "Enable". ufw itself
		// skips what it has; without the comment it would drop that.
		if !st.Staged || from != "" {
			return nil
		}
		want := ruleFingerprint(Rule{Action: action, Port: port, Proto: proto})
		i := slices.IndexFunc(st.Rules, func(r Rule) bool { return ruleFingerprint(r) == want })
		if i < 0 {
			return nil
		}
		if comment == "" {
			comment = st.Rules[i].Comment
		}
	}

	insertAt := insertPosition(st.Rules, action, from)
	args, err := buildPortRuleArgs(action, port, proto, from, insertAt)
	if err != nil {
		return err
	}
	if st.Staged && isV6Source(from) && !coversAllSources(from) {
		// `ufw show added` does not tell the positions of the IPv6 rules.
		if args, err = buildPortRuleArgs(action, port, proto, from, 0); err != nil {
			return err
		}
		args = append([]string{"prepend"}, args...)
	}
	if comment != "" {
		args = append(args, "comment", comment)
	}
	if out, err := execCommandFn("ufw", args...).CombinedOutput(); err != nil {
		return ufwError(out)
	}
	return nil
}

// dropStagedDefaultDeny removes the default deny while the firewall is off:
// rules added with ufw itself would come below it. Enabling puts it back.
func dropStagedDefaultDeny() {
	lockRules()
	defer rulesMu.Unlock()
	st := getUFWStatus()
	if st.Staged && hasDefaultDeny(st.Rules) {
		_ = execCommandFn("ufw", "--force", "delete", "deny", "from", "any", "to", "any").Run()
	}
}

// ruleToUFWArgs rebuilds the argv needed to recreate a numbered rule (for move).
func ruleToUFWArgs(r Rule) ([]string, error) {
	action := strings.ToLower(r.Action)
	if action != "allow" && action != "deny" && action != "reject" {
		return nil, fmt.Errorf("unsupported action %q", r.Action)
	}
	// The argv below only carries action/port/proto/from; recreating an
	// app-profile, interface, destination or OUT rule from it would broaden it.
	if r.scope != "" {
		return nil, fmt.Errorf("cannot reorder a rule scoped to an app profile, interface, destination or direction — delete and recreate it")
	}
	from := normalizeFrom(r.From)

	var args []string
	if r.Port == "" {
		if from == "" && r.Proto == "" {
			return nil, fmt.Errorf("cannot reorder a blanket any/any rule — delete and recreate it")
		}
		args = []string{action, "from", from}
		if from == "" {
			args = []string{action, "from", "any", "to", "any"}
		}
		// A portless rule that ufw lists with a protocol ("X/tcp") only matches
		// that protocol; dropping it here would recreate a broader rule.
		if r.Proto != "" {
			args = append(args, "proto", strings.ToLower(r.Proto))
		}
	} else {
		var err error
		if args, err = buildPortRuleArgs(action, r.Port, r.Proto, from, 0); err != nil {
			return nil, err
		}
	}
	// Keep the comment: ListBlockedIPs finds autoblock rules by it.
	if r.Comment != "" {
		args = append(args, "comment", r.Comment)
	}
	return args, nil
}

// ruleFingerprint identifies equivalent rules across v4/v6 twins.
func ruleFingerprint(r Rule) string {
	return strings.ToUpper(r.Action) + "|" + normalizePort(r.Port) + "|" + strings.ToLower(r.Proto) + "|" + normalizeFrom(r.From) + "|" + r.scope
}

// matchingRuleNumbers returns all numbered rules (v4+v6) matching r's content.
func matchingRuleNumbers(rules []Rule, r Rule) []int {
	fp := ruleFingerprint(r)
	var nums []int
	for _, x := range rules {
		if x.Number > 0 && ruleFingerprint(x) == fp {
			nums = append(nums, x.Number)
		}
	}
	return nums
}

// logicalIPv4Rules returns non-v6 rules in status order (matches the panel list).
func logicalIPv4Rules(rules []Rule) []Rule {
	out := make([]Rule, 0, len(rules))
	for _, r := range rules {
		if !r.V6 {
			out = append(out, r)
		}
	}
	return out
}

// MoveRule moves a numbered rule up or down by one logical (IPv4) position.
//
// Important: UFW skips inserting a rule that already exists ("Skipping adding
// existing rule") with exit 0. The old insert-then-delete approach then deleted
// the next rule — often the default DENY. We delete-first, then insert.
func MoveRule(number int, direction string) error {
	lockRules()
	defer rulesMu.Unlock()
	return moveRule(number, direction, nil)
}

// MoveRuleExpecting is MoveRule that refuses with ErrRuleChanged unless rule
// number is still want, checked against the same status read the move uses
// (see DeleteRuleExpecting; F68501).
func MoveRuleExpecting(number int, direction string, want Rule) error {
	lockRules()
	defer rulesMu.Unlock()
	return moveRule(number, direction, &want)
}

func moveRule(number int, direction string, want *Rule) error {
	if _, err := execLookPathFn("ufw"); err != nil {
		return fmt.Errorf("ufw not installed")
	}
	dir := strings.ToLower(strings.TrimSpace(direction))
	if dir != "up" && dir != "down" {
		return invalidRulef("direction must be up or down")
	}
	if number <= 0 {
		return invalidRulef("invalid rule number")
	}

	st := getUFWStatus()
	if want != nil {
		if err := ruleAt(st.Rules, number, *want); err != nil {
			return err
		}
	}
	logical := logicalIPv4Rules(st.Rules)

	idx := -1
	for i, r := range logical {
		if r.Number == number {
			idx = i
			break
		}
	}
	// Map a v6 click to its IPv4 sibling when present.
	if idx < 0 {
		var clicked Rule
		found := false
		for _, r := range st.Rules {
			if r.Number == number {
				clicked = r
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("rule #%d not found", number)
		}
		fp := ruleFingerprint(clicked)
		for i, r := range logical {
			if ruleFingerprint(r) == fp {
				idx = i
				number = r.Number
				break
			}
		}
	}
	if idx < 0 {
		return fmt.Errorf("rule #%d not found", number)
	}

	r := logical[idx]
	if isDefaultDeny(r) {
		return fmt.Errorf("cannot move the default deny rule")
	}

	swapIdx := idx - 1
	if dir == "down" {
		swapIdx = idx + 1
	}
	if swapIdx < 0 || swapIdx >= len(logical) {
		return nil
	}
	if isDefaultDeny(logical[swapIdx]) {
		return fmt.Errorf("cannot move a rule past the default deny")
	}

	args, err := ruleToUFWArgs(r)
	if err != nil {
		return err
	}

	neighbor := logical[swapIdx]
	toDelete := matchingRuleNumbers(st.Rules, r)
	sort.Ints(toDelete)
	for i := len(toDelete) - 1; i >= 0; i-- {
		if _, err := execCommandFn("ufw", "--force", "delete", fmt.Sprintf("%d", toDelete[i])).CombinedOutput(); err != nil {
			return fmt.Errorf("firewall rule failed")
		}
	}

	// Re-read and place relative to the surviving neighbor (and its v6 twin).
	st2 := getUFWStatus()
	fp := ruleFingerprint(neighbor)
	insertAt := 0
	if dir == "up" {
		for _, x := range st2.Rules {
			if ruleFingerprint(x) == fp {
				insertAt = x.Number
				break
			}
		}
	} else {
		for _, x := range st2.Rules {
			if ruleFingerprint(x) == fp {
				insertAt = x.Number + 1
			}
		}
	}
	if insertAt == 0 {
		return restoreMovedRule(number, args, fmt.Errorf("neighbor rule disappeared during move"))
	}

	ins := append([]string{"insert", fmt.Sprintf("%d", insertAt)}, args...)
	if _, err := execCommandFn("ufw", ins...).CombinedOutput(); err != nil {
		return restoreMovedRule(number, args, fmt.Errorf("firewall rule failed"))
	}
	_ = ensureDefaultDenyAtBottom()
	return nil
}

// restoreMovedRule re-adds a rule MoveRule already deleted, at its original
// position (or appended when that position no longer exists), so a failed
// move never drops the rule. It always returns an error: cause, or cause plus
// the restore failure.
func restoreMovedRule(pos int, args []string, cause error) error {
	last := 0
	for _, x := range getUFWStatus().Rules {
		if x.Number > last {
			last = x.Number
		}
	}
	cmd := args
	if pos >= 1 && pos <= last {
		cmd = append([]string{"insert", fmt.Sprintf("%d", pos)}, args...)
	}
	if _, err := execCommandFn("ufw", cmd...).CombinedOutput(); err != nil {
		return fmt.Errorf("%w; restoring the original rule also failed", cause)
	}
	return cause
}

// DeduplicateRules removes duplicate rules for the same action/port/proto/from/v6
// (keeps the lowest number). Used around enable so re-enabling cannot stack copies.
func DeduplicateRules() {
	lockRules()
	defer rulesMu.Unlock()
	deduplicateRules()
}

func deduplicateRules() {
	st := getUFWStatus()
	seen := map[string]int{}
	var toDelete []int
	for _, r := range st.Rules {
		if r.Number <= 0 {
			// Staged rules (ufw inactive) have no numbers — delete after enable.
			continue
		}
		key := strings.ToUpper(r.Action) + "|" + normalizePort(r.Port) + "/" + strings.ToLower(r.Proto) + "|" + normalizeFrom(r.From) + "|" + fmt.Sprint(r.V6) + "|" + r.scope
		if _, ok := seen[key]; ok {
			toDelete = append(toDelete, r.Number)
			continue
		}
		seen[key] = r.Number
	}
	for i := len(toDelete) - 1; i >= 0; i-- {
		_ = deleteRule(toDelete[i])
	}
}

// DeduplicatePortAllows is kept for callers; it now dedupes all rule kinds.
func DeduplicatePortAllows() { DeduplicateRules() }

// AllowsPort reports whether rules hold an IPv4 ALLOW from any source that
// covers port for proto ("tcp"/"udp"): a single port, a comma list or a
// lo:hi range, with or without a protocol. Rules with a scope (app profiles,
// interfaces, destinations) cannot be evaluated here and do not count.
func AllowsPort(rules []Rule, port int, proto string) bool {
	proto = strings.ToLower(proto)
	for _, r := range rules {
		if r.V6 || strings.ToUpper(r.Action) != "ALLOW" || r.scope != "" {
			continue
		}
		if normalizeFrom(r.From) != "" && !coversAllSources(r.From) {
			continue
		}
		if rp := strings.ToLower(r.Proto); rp != "" && rp != proto {
			continue
		}
		spec := normalizePort(r.Port)
		if spec == "" {
			return true // allow from anywhere to any port
		}
		for _, part := range strings.Split(spec, ",") {
			lo, hi, err := parsePortSpec(strings.TrimSpace(part))
			if err == nil && port >= lo && port <= hi {
				return true
			}
		}
	}
	return false
}
