package config

import (
	"bytes"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// PreserveEnvReferences re-inserts the ${VAR} references the operator wrote.
//
// Load expands ${VAR} and ${VAR:-fallback} in the YAML text before parsing, so
// the live configuration holds the values. Saving that configuration back to
// the file replaced every reference with the value it had expanded to: a
// secret that was only meant to live in the environment (an API key, an S3
// secret, a webhook secret) was written to disk, and changing the environment
// variable afterwards no longer had any effect.
//
// previous is the file as it is on disk now and written is the YAML about to
// replace it. A scalar of previous that contains a reference is put back at
// the same key path of written when written still holds what the reference
// expands to; a value the operator changed keeps its new value. Entries of a
// list are followed when others are added or removed around them. Anything that
// cannot be parsed or matched leaves written as it is.
func PreserveEnvReferences(previous, written []byte) []byte {
	previous = stripBOM(previous)
	if !bytes.Contains(previous, []byte("${")) {
		return written
	}
	var oldDoc, newDoc yaml.Node
	if yaml.Unmarshal(previous, &oldDoc) != nil || yaml.Unmarshal(written, &newDoc) != nil {
		return written
	}
	if !restoreEnvRefs(&oldDoc, &newDoc) {
		return written
	}
	out, err := yaml.Marshal(&newDoc)
	if err != nil {
		return written
	}
	return out
}

// restoreEnvRefs walks both trees by key path and reports whether it restored
// at least one reference.
func restoreEnvRefs(old, cur *yaml.Node) bool {
	if old == nil || cur == nil {
		return false
	}
	if old.Kind == yaml.DocumentNode && len(old.Content) > 0 {
		old = old.Content[0]
	}
	if cur.Kind == yaml.DocumentNode && len(cur.Content) > 0 {
		cur = cur.Content[0]
	}
	if old.Kind != cur.Kind {
		return false
	}
	restored := false
	switch cur.Kind {
	case yaml.ScalarNode:
		if strings.Contains(old.Value, "${") && sameSetting(expandEnvVars(old.Value), cur.Value) {
			cur.Value, cur.Style, cur.Tag = old.Value, old.Style, old.Tag
			restored = true
		}
	case yaml.MappingNode:
		oldVals := make(map[string]*yaml.Node, len(old.Content)/2)
		for i := 0; i+1 < len(old.Content); i += 2 {
			oldVals[old.Content[i].Value] = old.Content[i+1]
		}
		for i := 0; i+1 < len(cur.Content); i += 2 {
			if ov, ok := oldVals[cur.Content[i].Value]; ok && restoreEnvRefs(ov, cur.Content[i+1]) {
				restored = true
			}
		}
	case yaml.SequenceNode:
		restored = restoreEnvRefsInList(old.Content, cur.Content)
	}
	return restored
}

// sameSetting reports whether two scalars are the same value. A duration or a
// size is written back in its normal form ("5m" as "5m0s", "1024MB" as "1GB"),
// which lost the reference it came from (F73725).
func sameSetting(a, b string) bool {
	if a == b {
		return true
	}
	seconds := func(s string) (time.Duration, bool) {
		if d, err := time.ParseDuration(s); err == nil {
			return d, true
		}
		n, err := strconv.ParseFloat(s, 64)
		return time.Duration(n * float64(time.Second)), err == nil
	}
	if da, ok := seconds(a); ok {
		if db, err := time.ParseDuration(b); err == nil {
			return da == db
		}
	}
	sa, errA := parseByteSize(a)
	sb, errB := parseByteSize(b)
	return errA == nil && errB == nil && sa == sb
}

// restoreEnvRefsInList pairs the entries of a list by what they name, trying
// the same position first, and the remaining ones by position. By position
// alone, removing one webhook wrote the secrets of all later ones to disk
// (F72962).
func restoreEnvRefsInList(old, cur []*yaml.Node) bool {
	restored := false
	used := make([]bool, len(old))
	paired := make([]bool, len(cur))
	try := func(i, j int) {
		if j < len(old) && !paired[i] && !used[j] && sameListEntry(old[j], cur[i]) && restoreEnvRefs(old[j], cur[i]) {
			used[j], paired[i], restored = true, true, true
		}
	}
	for i := range cur {
		try(i, i)
	}
	for i := range cur {
		for j := range old {
			try(i, j)
		}
	}
	for i := range cur {
		if i < len(old) && !paired[i] && !used[i] && restoreEnvRefs(old[i], cur[i]) {
			restored = true
		}
	}
	return restored
}

// listEntryKeys are the fields that name an entry in the lists of the
// configuration: domains, webhooks, upstreams, and locations or rules.
var listEntryKeys = []string{"host", "url", "address", "match"}

// sameListEntry reports whether cur is the entry old was, by value for a scalar
// and by its naming field for a mapping.
func sameListEntry(old, cur *yaml.Node) bool {
	if old.Kind != cur.Kind {
		return false
	}
	switch cur.Kind {
	case yaml.ScalarNode:
		return expandEnvVars(old.Value) == cur.Value
	case yaml.MappingNode:
		for _, key := range listEntryKeys {
			if c := mappingScalar(cur, key); c != "" {
				return expandEnvVars(mappingScalar(old, key)) == c
			}
		}
	}
	return false
}

// mappingScalar returns the scalar stored under key in a mapping, or "".
func mappingScalar(m *yaml.Node, key string) string {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key && m.Content[i+1].Kind == yaml.ScalarNode {
			return m.Content[i+1].Value
		}
	}
	return ""
}
