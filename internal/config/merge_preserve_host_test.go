package config

import (
	"encoding/json"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// The panel's switch has to reach the saved file both ways.
func TestPreserveHostSwitchesOnAndOff(t *testing.T) {
	cur := Domain{Host: "a.test", Type: "proxy"}
	cur.Proxy.Upstreams = []Upstream{{Address: "http://10.0.0.1:80", Weight: 1}}
	for _, on := range []bool{true, false} {
		raw := `{"upstreams":[{"address":"http://10.0.0.1:80","weight":1}],"preserve_host":false}`
		if on {
			raw = strings.Replace(raw, "false", "true", 1)
		}
		block, err := OverlayBlock(cur.Proxy, json.RawMessage(raw))
		if err != nil {
			t.Fatal(err)
		}
		cur = MergeDomain(cur, Domain{Proxy: block}, DomainPatchFields{HasProxy: true}, false)
		out, err := yaml.Marshal(cur)
		if err != nil || cur.Proxy.PreserveHost != on || strings.Contains(string(out), "preserve_host: true") != on {
			t.Errorf("want %v: %v\n%s", on, err, out)
		}
	}
}
