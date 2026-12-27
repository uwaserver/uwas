package admin

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
)

// F73222: the raw editor wrote <host>.yaml next to the place a domain was
// already defined in (uwas.yaml, or a file listing several domains), so the
// reload saw the host twice and every save ended in a 500.
func TestRawPutOfDomainDefinedInSharedFile(t *testing.T) {
	entry := func(host, extra string) string {
		return "host: " + host + "\ntype: static\nssl:\n  mode: \"off\"\n" + extra
	}
	list := func(hosts ...string) string {
		out := "domains:\n"
		for _, h := range hosts {
			out += "  - host: " + h + "\n    type: static\n    ssl: {mode: \"off\"}\n"
		}
		return out
	}
	global := func(dir string) string { return "global:\n  web_root: " + dir + "\n  log_level: error\n" }

	cases := []struct {
		name  string
		files func(dir string) map[string]string
		want  int
	}{
		{"own file", func(d string) map[string]string {
			return map[string]string{"uwas.yaml": global(d), "domains.d/a.example.yaml": entry("a.example", ""), "domains.d/b.example.yaml": entry("b.example", "")}
		}, 200},
		{"main config", func(d string) map[string]string {
			return map[string]string{"uwas.yaml": global(d) + list("a.example", "b.example")}
		}, 200},
		{"list file in domains.d", func(d string) map[string]string {
			return map[string]string{"uwas.yaml": global(d), "domains.d/sites.yaml": list("a.example", "b.example")}
		}, 200},
		// The panel never splits an operator's include file; say where to edit.
		{"included list file", func(d string) map[string]string {
			return map[string]string{"uwas.yaml": global(d) + "include: [sites/all.yaml]\n", "sites/all.yaml": list("a.example", "b.example")}
		}, 409},
	}
	problem := false
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, content := range tc.files(dir) {
				p := filepath.Join(dir, name)
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			cfgPath := filepath.Join(dir, "uwas.yaml")
			cfg, err := config.Load(cfgPath)
			if err != nil {
				t.Fatal(err)
			}
			s := testServerFromConfig(t, cfg)
			s.configPath = cfgPath
			s.reloadFn = func() error { _, err := config.Load(cfgPath); return err }

			body := string(mustJSON(map[string]string{"content": entry("a.example", "aliases: [new.a.example]\n")}))
			rec := serve(s, http.MethodPut, "/api/v1/config/domains/a.example/raw", body)
			t.Logf("EXPECTED: %d\nACTUAL: %d %s", tc.want, rec.Code, strings.TrimSpace(rec.Body.String()))
			if rec.Code != tc.want {
				problem = problem || i > 0
				t.Error("unexpected status")
			}
			loaded, err := config.Load(cfgPath)
			if err != nil {
				t.Fatalf("config no longer loads: %v", err)
			}
			got := map[string]int{}
			for _, d := range loaded.Domains {
				got[d.Host] = len(d.Aliases)
			}
			wantAliases := 0
			if tc.want == 200 {
				wantAliases = 1
			}
			if len(loaded.Domains) != 2 || got["a.example"] != wantAliases || got["b.example"] != 0 {
				t.Errorf("domains after save: %v (want a.example with %d alias, b.example untouched)", got, wantAliases)
			}
			if i == 0 && !t.Failed() {
				t.Log("CONTROL OK")
			}
		})
	}
	if problem {
		t.Fatal("PROBLEM CONFIRMED: a domain of a shared file cannot be saved in the raw editor")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
