package admin

import (
	"errors"
	"net/http"
	"testing"

	"github.com/uwaserver/uwas/internal/analytics"
	"github.com/uwaserver/uwas/internal/config"
)

// F73841: renaming a site, in the form or in the raw editor, dropped its
// visitor statistics.
func TestDomainRenameKeepsAnalytics(t *testing.T) {
	setup := func(reloadErr error) (*Server, *analytics.Collector, func()) {
		s, cfgPath := domainFileTestServer(t, "old.example.com", "keep.example.com")
		if err := s.persistConfig(); err != nil {
			t.Fatal(err)
		}
		c := analytics.New()
		s.SetAnalytics(c)
		// As internal/server wires them.
		apply := func() {
			var hosts []string
			for _, d := range s.config.Domains {
				hosts = append(hosts, d.Host)
			}
			c.RetainHosts(hosts)
		}
		apply()
		s.SetOnDomainChange(apply)
		s.SetReloadFunc(func() error {
			if reloadErr != nil {
				return reloadErr
			}
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}
			s.config.Domains = cfg.Domains
			apply()
			return nil
		})
		for range 3 {
			c.RecordFull("old.example.com", "/a", "192.0.2.1:1", "", "", 200, 10)
		}
		c.RecordFull("keep.example.com", "/k", "192.0.2.1:1", "", "", 200, 10)
		return s, c, apply
	}
	views := func(c *analytics.Collector, host string) int64 {
		if st := c.GetHost(host); st != nil {
			return st.PageViews
		}
		return 0
	}
	raw := func(s *Server) string {
		return `{"content":"host: new.example.com\ntype: static\nroot: ` + s.config.Domains[0].Root + `\nssl: {mode: \"off\"}\n"}`
	}

	for name, rename := range map[string]func(*Server) int{
		"form": func(s *Server) int {
			return domainFileTestDo(s, http.MethodPut, "/api/v1/domains/old.example.com", `{"host":"new.example.com"}`)
		},
		"raw editor": func(s *Server) int {
			return domainFileTestDo(s, http.MethodPut, "/api/v1/config/domains/old.example.com/raw", raw(s))
		},
	} {
		s, c, _ := setup(nil)
		if views(c, "old.example.com") != 3 {
			t.Fatal("control: views not recorded")
		}
		if code := rename(s); code != http.StatusOK {
			t.Fatalf("%s: rename status %d", name, code)
		}
		if n := views(c, "new.example.com"); n != 3 {
			t.Errorf("%s: %d views after the rename, want 3", name, n)
		}
		if views(c, "old.example.com") != 0 || views(c, "keep.example.com") != 1 {
			t.Errorf("%s: old name %d, other site %d", name, views(c, "old.example.com"), views(c, "keep.example.com"))
		}
	}

	// A refused rename must not hand the statistics to a later site of that name.
	s, c, apply := setup(errors.New("refused"))
	if code := domainFileTestDo(s, http.MethodPut, "/api/v1/config/domains/old.example.com/raw", raw(s)); code != http.StatusInternalServerError {
		t.Fatalf("refused reload: status %d", code)
	}
	s.config.Domains = []config.Domain{{Host: "new.example.com"}}
	apply()
	if n := views(c, "new.example.com"); n != 0 {
		t.Errorf("a new site shows %d views of another one", n)
	}
}
