package dnsmanager

import (
	"strconv"
	"strings"
)

// srvData is an SRV value split into the fields the provider APIs take.
type srvData struct {
	Priority int    `json:"priority"`
	Weight   int    `json:"weight"`
	Port     int    `json:"port"`
	Target   string `json:"target"`
}

// parseSRV reads the value of an SRV record: "weight port target" with the
// priority in rec.Priority, or the full "priority weight port target". ok is
// false for anything else, which callers send unchanged.
func parseSRV(rec Record) (d srvData, ok bool) {
	f := strings.Fields(rec.Content)
	if len(f) == 3 {
		f = append([]string{strconv.Itoa(rec.Priority)}, f...)
	}
	if len(f) != 4 {
		return d, false
	}
	for i, dst := range []*int{&d.Priority, &d.Weight, &d.Port} {
		n, err := strconv.ParseUint(f[i], 10, 16)
		if err != nil {
			return srvData{}, false
		}
		*dst = int(n)
	}
	d.Target = f[3]
	return d, true
}

// caaData is a CAA value split into the fields the provider APIs take.
type caaData struct {
	Flags int    `json:"flags"`
	Tag   string `json:"tag"`
	Value string `json:"value"`
}

// parseCAA reads a CAA value, `flags tag "value"`; the quotes are optional.
func parseCAA(content string) (d caaData, ok bool) {
	flags, rest := cutField(content)
	tag, value := cutField(rest)
	if value == "" {
		return d, false
	}
	if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
		value = value[1 : len(value)-1]
	}
	n, err := strconv.ParseUint(flags, 10, 8)
	if err != nil || tag == "" {
		return d, false
	}
	return caaData{int(n), tag, value}, true
}

// cutField splits off the first whitespace-separated field of s.
func cutField(s string) (field, rest string) {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, " \t"); i >= 0 {
		return s[:i], strings.TrimSpace(s[i:])
	}
	return s, ""
}
