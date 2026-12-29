package admin

import (
	"errors"
	"net/http"
	"testing"

	"github.com/uwaserver/uwas/internal/bandwidth"
	"github.com/uwaserver/uwas/internal/config"
)

// F73804: renaming a site in the panel, in the form or in the raw editor, set
// its bandwidth counters to zero and opened a blocked one again.
func TestDomainRenameKeepsBandwidthUsage(t *testing.T) {
	setup := func(reloadErr *error) (*Server, *bandwidth.Manager) {
		s, cfgPath := domainFileTestServer(t, "old.example.com", "keep.example.com")
		for i := range s.config.Domains {
			s.config.Domains[i].Bandwidth = config.BandwidthConfig{Enabled: true, MonthlyLimit: 1000, Action: "block"}
		}
		if err := s.persistConfig(); err != nil {
			t.Fatal(err)
		}
		bw := bandwidth.NewManager(s.config.Domains)
		s.SetBandwidthManager(bw)
		// As internal/server wires them.
		s.SetOnDomainChange(func() { bw.UpdateDomains(s.config.Domains) })
		s.SetReloadFunc(func() error {
			if *reloadErr != nil {
				return *reloadErr
			}
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}
			s.config.Domains = cfg.Domains
			bw.UpdateDomains(cfg.Domains)
			return nil
		})
		bw.Record("old.example.com", 1500)
		bw.Record("keep.example.com", 10)
		return s, bw
	}
	used := func(bw *bandwidth.Manager, host string) int64 {
		if st := bw.GetStatus(host); st != nil {
			return st.MonthlyBytes
		}
		return -1
	}
	raw := func(s *Server) string {
		d := s.config.Domains[0]
		return `{"content":"host: new.example.com\ntype: static\nroot: ` + d.Root + `\nssl: {mode: \"off\"}\nbandwidth: {enabled: true, monthly_limit: 1000B, action: block}\n"}`
	}

	for name, rename := range map[string]func(*Server) int{
		"form": func(s *Server) int {
			return domainFileTestDo(s, http.MethodPut, "/api/v1/domains/old.example.com", `{"host":"new.example.com"}`)
		},
		"raw editor": func(s *Server) int {
			return domainFileTestDo(s, http.MethodPut, "/api/v1/config/domains/old.example.com/raw", raw(s))
		},
	} {
		var none error
		s, bw := setup(&none)
		if used(bw, "old.example.com") != 1500 || !bw.IsBlocked("old.example.com") {
			t.Fatal("control: usage not recorded")
		}
		if code := rename(s); code != http.StatusOK {
			t.Fatalf("%s: rename status %d", name, code)
		}
		if used(bw, "new.example.com") != 1500 || !bw.IsBlocked("new.example.com") {
			t.Errorf("%s: after the rename %d bytes, blocked %v", name, used(bw, "new.example.com"), bw.IsBlocked("new.example.com"))
		}
		if used(bw, "old.example.com") != -1 || used(bw, "keep.example.com") != 10 {
			t.Errorf("%s: old name %d, other site %d", name, used(bw, "old.example.com"), used(bw, "keep.example.com"))
		}
	}

	refused := errors.New("refused")
	s, bw := setup(&refused)
	if code := domainFileTestDo(s, http.MethodPut, "/api/v1/config/domains/old.example.com/raw", raw(s)); code != http.StatusInternalServerError {
		t.Fatalf("refused reload: status %d", code)
	}
	s.config.Domains = append(s.config.Domains, config.Domain{Host: "new.example.com", Bandwidth: s.config.Domains[0].Bandwidth})
	bw.UpdateDomains(s.config.Domains)
	if used(bw, "old.example.com") != 1500 || used(bw, "new.example.com") != 0 {
		t.Errorf("after a refused rename: old %d, a new site of that name %d", used(bw, "old.example.com"), used(bw, "new.example.com"))
	}
}
