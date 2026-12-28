package migrate

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/uwaserver/uwas/internal/config"
)

// F73400: an nginx site that passes the Upgrade header on to its backend lost
// its WebSockets in the migration: proxy.websocket stayed off, without a word.
func TestNginxUpgradeHeaderTurnsWebSocketOn(t *testing.T) {
	const up = "proxy_http_version 1.1; proxy_set_header Upgrade $http_upgrade; proxy_set_header Connection \"upgrade\";"
	server := func(body string) string {
		return "server {\n listen 80;\n server_name w.test;\n" + body + "\n}\n"
	}
	for _, c := range []struct {
		name, conf string
		want       bool
	}{
		{"control: no Upgrade header", server("location / { proxy_pass http://127.0.0.1:3000; }"), false},
		{"control: cleared", server("location / { proxy_pass http://127.0.0.1:3000; proxy_set_header Upgrade \"\"; }"), false},
		{"control: another backend's", server("location / { proxy_pass http://127.0.0.1:3000; }\nlocation /ws/ { proxy_pass http://127.0.0.1:4000; " + up + " }"), false},
		{"in location /", server("location / { proxy_pass http://127.0.0.1:3000; " + up + " }"), true},
		{"at server level", server(up + "\nlocation / { proxy_pass http://127.0.0.1:3000; }"), true},
		{"in a path of the same backend", server("location / { proxy_pass http://127.0.0.1:3000; }\nlocation /socket.io/ { proxy_pass http://127.0.0.1:3000; " + up + " }"), true},
	} {
		configs, err := ParseNginx(strings.NewReader(c.conf))
		if err != nil {
			t.Fatal(err)
		}
		domains := ConvertToUWAS(configs)
		var out struct{ Domains []config.Domain }
		if err := yaml.Unmarshal([]byte(domainsToYAML(domains)), &out); err != nil || len(out.Domains) != 1 {
			t.Fatalf("%s: %v %+v", c.name, err, out)
		}
		if d := out.Domains[0]; d.Type != "proxy" || domains[0].Proxy.WebSocket != c.want || d.Proxy.WebSocket != c.want {
			t.Errorf("%s: EXPECTED: proxy, websocket %v\nACTUAL: %s, %v (written: %v)\nPROBLEM CONFIRMED", c.name, c.want, d.Type, domains[0].Proxy.WebSocket, d.Proxy.WebSocket)
		} else if !c.want {
			t.Logf("CONTROL OK %s", c.name)
		}
	}
}
