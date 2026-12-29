package cli

import "testing"

// F73637: an Apache site proxied with WebSockets came out without them.
func TestApacheMigrationKeepsWebSockets(t *testing.T) {
	for name, c := range map[string]struct {
		body string
		want bool
	}{
		"plain":       {`ProxyPass / http://127.0.0.1:3000/`, false},
		"switchedoff": {`ProxyPass / http://127.0.0.1:3000/ upgrade=NONE`, false},
		"option":      {`ProxyPass "/" "http://127.0.0.1:3000/" retry=0 upgrade=websocket`, true},
		"rewrite": {"RewriteEngine On\nRewriteCond %{HTTP:Upgrade} websocket [NC]\n" +
			"RewriteRule ^/?(.*) \"ws://127.0.0.1:3000/$1\" [P,L]\nProxyPass / http://127.0.0.1:3000/", true},
	} {
		out, cfg, err := apacheConvert(t, "<VirtualHost *:80>\nServerName a.test\n"+c.body+"\n</VirtualHost>\n")
		if err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
		if got := cfg.Domains[0].Proxy.WebSocket; got != c.want {
			t.Errorf("%s: websocket %v, want %v\n%s", name, got, c.want, out)
		}
	}
}
