package migrate

import (
	"strings"
	"testing"
)

func TestNginxHostHeaderAndNotes(t *testing.T) {
	out, err := NginxToYAML(strings.NewReader(`server { server_name a.test; proxy_set_header Host $host;
  location / { proxy_pass http://127.0.0.1:9000; }
  location /own/ { proxy_pass http://127.0.0.1:9001; proxy_set_header X-Real-IP $remote_addr; }
  location /deb/ { include proxy_params; proxy_pass http://127.0.0.1:9003; }
  location /b/ { proxy_pass http://127.0.0.1:9002; proxy_set_header Host $http_host; }
}
server { server_name b.test; root /srv/b; add_header X-A "1"; client_max_body_size 64m; error_page 404 /404.html;
  location = /health { return 200 "ok"; }
  location /css/ { expires 30d; }
  location /x/ { proxy_pass http://127.0.0.1:9000; proxy_set_header Host other.test; }
}`))
	if err != nil {
		t.Fatal(err)
	}
	a, b, _ := strings.Cut(out, "host: b.test")
	// "/", which inherits, "/deb/" and "/b/"; "/own/" has its own list without Host.
	if n := strings.Count(a, "preserve_host: true"); n != 3 || strings.Contains(b, "preserve_host") {
		t.Errorf("preserve_host: %d times in a.test\n%s", n, out)
	}
	for _, want := range []string{"add_header X-A", "error_page 404", "client_max_body_size 64m", "location /health: return 200", "location /css/: expires 30d", "location /x/: proxy_set_header Host other.test"} {
		if !strings.Contains(a, NginxNotePrefix+"b.test: "+want) {
			t.Errorf("no note for %q", want)
		}
	}
	if t.Failed() {
		t.Log(out)
	}
}
