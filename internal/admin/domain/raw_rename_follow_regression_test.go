package domain

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/domainutil"
	"gopkg.in/yaml.v3"
)

// rawFollowDeps stores the edited domain in a file that Reload reads back.
type rawFollowDeps struct {
	*addAliasDeps
	host    string // the domain in the file, as last loaded
	raw     string
	renamed []string
}

func (d *rawFollowDeps) DomainFilePath(string) (string, error) { return d.raw, nil }
func (d *rawFollowDeps) AtomicWriteFile(p string, b []byte, m os.FileMode) error {
	return os.WriteFile(p, b, m)
}
func (d *rawFollowDeps) RenameUserDomain(from, to string) error {
	d.renamed = append(d.renamed, from+">"+to)
	return nil
}
func (d *rawFollowDeps) Reload() error {
	b, err := os.ReadFile(d.raw)
	if err != nil {
		return err
	}
	var next config.Domain
	if err := yaml.Unmarshal(b, &next); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.cfg.Domains[findDomainIndex(d.cfg.Domains, d.host)] = next
	d.host = next.Host
	return nil
}

// F73570: a rename or a change of type in the raw editor left behind what the
// edit form moves along: the PHP worker, the redirect aliases and the users'
// assignment of the site.
func TestRawEditFollowsRenameAndType(t *testing.T) {
	site := staticSite("old.example")
	d := &rawFollowDeps{
		addAliasDeps: newAddAliasDeps(t, site, domainutil.NewCanonicalRedirectAliasDomain("alias.example", "old.example", http.StatusFound, true)),
		host:         "old.example", raw: filepath.Join(t.TempDir(), "old.example.yaml"),
	}
	root := filepath.Join(d.web, "old.example")
	d.cfg.Domains[0].Root = root
	h := New(d)
	put := func(host, next, typ string) {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"content": "host: " + next + "\ntype: " + typ + "\nroot: " + root + "\nssl: {mode: \"off\"}\n"})
		r := httptest.NewRequest(http.MethodPut, "/", strings.NewReader(string(body)))
		r.SetPathValue("host", host)
		w := httptest.NewRecorder()
		h.RawPut(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("raw save as %s %s: %d %s", next, typ, w.Code, w.Body)
		}
	}

	put("old.example", "old.example", "static")
	if len(d.renamed) != 0 || d.assigned("old.example") {
		t.Fatalf("control: an edit that changes neither moved something: %v", d.renamed)
	}
	put("old.example", "old.example", "php")
	if !d.assigned("old.example") || d.cfg.Domains[0].PHP.FPMAddress == "" {
		t.Errorf("made php: worker assigned %v, address %q", d.assigned("old.example"), d.cfg.Domains[0].PHP.FPMAddress)
	}
	put("old.example", "new.example", "php")
	if d.assigned("old.example") || !d.assigned("new.example") {
		t.Errorf("after the rename: worker of the old name %v, of the new one %v", d.assigned("old.example"), d.assigned("new.example"))
	}
	if got := d.cfg.Domains[1].Redirect.Target; got != "https://new.example" {
		t.Errorf("the alias redirects to %s", got)
	}
	if strings.Join(d.renamed, " ") != "old.example>new.example" {
		t.Errorf("user assignments moved: %v", d.renamed)
	}
	put("new.example", "new.example", "static")
	if d.assigned("new.example") {
		t.Error("no longer php: the worker is still assigned")
	}
}
