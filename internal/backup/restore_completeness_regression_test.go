package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func putFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func fileText(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(b)
}

func noDBDump(t *testing.T) {
	t.Helper()
	orig := dumpAllDatabasesFunc
	dumpAllDatabasesFunc = testDumpAllHook(func() ([]byte, error) { return nil, nil })
	t.Cleanup(func() { dumpAllDatabasesFunc = orig })
}

func archiveFiles(t *testing.T, data []byte) map[string]string {
	t.Helper()
	gr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for tr := tar.NewReader(gr); ; {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(tr)
		out[h.Name] = string(b)
	}
}

// F73104: the full backup held uwas.yaml and the domains_dir directory only. A
// site defined in a domains.d found without domains_dir or in an include file,
// and the .env with the ${VAR} values, were missing without a word.
func TestFullBackupHoldsEveryConfigFile(t *testing.T) {
	noDBDump(t)
	m, _ := testManager(t)
	dir := t.TempDir()
	cfg := filepath.Join(dir, "uwas.yaml")
	const main = "include: ['${F73104_DIR:-sites}/*.yaml']\n"
	putFile(t, cfg, main)
	files := map[string]string{
		filepath.Join(dir, ".env"):                   "UWAS_ADMIN_KEY=k\n",
		filepath.Join(dir, "domains.d", "auto.yaml"): "host: auto.example\n",
		filepath.Join(dir, "sites", "included.yaml"): "host: included.example\n",
	}
	for p, c := range files {
		putFile(t, p, c)
	}
	m.SetPaths(cfg, "")
	m.SetDomainPaths(filepath.Join(dir, "www"), "", nil)
	info, err := m.CreateBackup("mem")
	if err != nil {
		t.Fatal(err)
	}
	for p := range files {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	putFile(t, cfg, "changed")
	if err := m.RestoreBackup(info.Name, "mem"); err != nil {
		t.Fatal(err)
	}
	if got := fileText(cfg); got != main {
		t.Fatalf("control: uwas.yaml = %q", got)
	}
	t.Log("CONTROL OK")
	bad := 0
	for p, want := range files {
		got := fileText(p)
		t.Logf("%s EXPECTED: %q ACTUAL: %q", filepath.Base(p), want, got)
		if got != want {
			bad++
		}
	}
	if bad > 0 {
		t.Fatalf("PROBLEM CONFIRMED: %d config files are not in the backup", bad)
	}
	t.Log("PROBLEM NOT REPRODUCED")
}

// A domains_dir directory is archived once, not again as single files, and a
// file outside the config directory is kept under config/external.
func TestFullBackupConfigFilesNoDuplicates(t *testing.T) {
	noDBDump(t)
	m, mp := testManager(t)
	dir, other := t.TempDir(), t.TempDir()
	cfg := filepath.Join(dir, "uwas.yaml")
	putFile(t, cfg, "domains_dir: domains.d\ninclude: ['"+filepath.ToSlash(other)+"/*.yaml', 'domains.d/*.yaml', 'uwas.yaml']\n")
	putFile(t, filepath.Join(dir, "domains.d", "a.yaml"), "host: a.example\n")
	putFile(t, filepath.Join(other, "b.yaml"), "host: b.example\n")
	m.SetPaths(cfg, "")
	m.SetDomainPaths("", filepath.Join(dir, "domains.d"), nil)
	info, err := m.CreateBackup("mem")
	if err != nil {
		t.Fatal(err)
	}
	var a, b, c int
	for name := range archiveFiles(t, mp.files[info.Name]) {
		switch {
		case strings.HasSuffix(name, "/a.yaml"):
			a++
		case strings.HasPrefix(name, "config/external/") && strings.HasSuffix(name, "/b.yaml"):
			b++
		case strings.HasSuffix(name, "uwas.yaml"):
			c++
		}
	}
	if a != 1 || b != 1 || c != 1 {
		t.Fatalf("a.yaml %d times, external b.yaml %d, uwas.yaml %d; want 1 each", a, b, c)
	}
}

// F73105: with uwas.yaml gone, the case a restore is for, the restore made a
// directory named uwas.yaml, put the file inside and reported success.
func TestRestoreRecreatesMissingConfigFile(t *testing.T) {
	noDBDump(t)
	m, _ := testManager(t)
	cfg := filepath.Join(t.TempDir(), "uwas.yaml")
	putFile(t, cfg, "global: {}\n")
	m.SetPaths(cfg, "")
	info, err := m.CreateBackup("mem")
	if err != nil {
		t.Fatal(err)
	}
	putFile(t, cfg, "broken")
	if err := m.RestoreBackup(info.Name, "mem"); err != nil || fileText(cfg) != "global: {}\n" {
		t.Fatalf("control: err=%v content=%q", err, fileText(cfg))
	}
	t.Log("CONTROL OK")
	if err := os.Remove(cfg); err != nil {
		t.Fatal(err)
	}
	err = m.RestoreBackup(info.Name, "mem")
	fi, serr := os.Stat(cfg)
	isDir := serr == nil && fi.IsDir()
	t.Logf("EXPECTED: file %q\nACTUAL: err=%v directory=%v content=%q", "global: {}\n", err, isDir, fileText(cfg))
	if err != nil || fileText(cfg) != "global: {}\n" {
		t.Fatal("PROBLEM CONFIRMED: uwas.yaml is not restored to its path")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}

// F73106: a site outside web_root was restored below web_root, where nothing
// serves it, and two sites could share one name in the archive, so one got the
// other's files.
func TestFullBackupRestoresRootsOutsideWebRoot(t *testing.T) {
	noDBDump(t)
	m, _ := testManager(t)
	base := t.TempDir()
	web := filepath.Join(base, "www")
	inside := filepath.Join(web, "a.example", "public")
	outside := map[string]string{
		filepath.Join(base, "srv", "a.example", "public"): "SRV",
		filepath.Join(base, "mnt", "a.example", "public"): "MNT",
		filepath.Join(base, "data", "solo"):               "SOLO",
	}
	roots := []string{inside}
	putFile(t, filepath.Join(inside, "index.html"), "WWW")
	for r, c := range outside {
		putFile(t, filepath.Join(r, "index.html"), c)
		roots = append(roots, r)
	}
	cfg := filepath.Join(base, "uwas.yaml")
	putFile(t, cfg, "global: {}\n")
	m.SetPaths(cfg, "")
	m.SetDomainPaths(web, "", roots)
	info, err := m.CreateBackup("mem")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range roots {
		if err := os.RemoveAll(r); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.RestoreBackup(info.Name, "mem"); err != nil {
		t.Fatal(err)
	}
	if fileText(cfg) != "global: {}\n" {
		t.Fatal("control: config not restored")
	}
	t.Log("CONTROL OK")
	bad := 0
	outside[inside] = "WWW"
	for r, want := range outside {
		got := fileText(filepath.Join(r, "index.html"))
		t.Logf("%s EXPECTED: %q ACTUAL: %q", strings.TrimPrefix(r, base), want, got)
		if got != want {
			bad++
		}
	}
	if bad > 0 {
		t.Fatalf("PROBLEM CONFIRMED: %d sites restored elsewhere or with another site's files", bad)
	}
	t.Log("PROBLEM NOT REPRODUCED")
}

// F73107: "Back up a site" archived the site's config only when it was in
// domains_dir under exactly <host>.yaml; otherwise it was left out silently.
func TestDomainBackupFindsTheSiteConfig(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "uwas.yaml")
	domains := filepath.Join(dir, "domains.d")
	putFile(t, cfg, "global:\n  admin: {api_key: SECRET}\ninclude: [list.yaml]\ndomains:\n  - host: main.example\n    root: /main\n")
	putFile(t, filepath.Join(domains, "plain.example.yaml"), "host: plain.example\nroot: /plain\n")
	putFile(t, filepath.Join(domains, "site1.yml"), "host: Named.example\nroot: /named\n")
	putFile(t, filepath.Join(domains, "port.example_8443.yaml"), "host: port.example:8443\nroot: /port\n")
	putFile(t, filepath.Join(dir, "list.yaml"), "domains:\n  - host: x.example\n    root: /other\n  - host: y.example\n    root: /y\n")
	config := func(host string) string {
		m, mp := testManager(t)
		m.SetPaths(cfg, "")
		m.SetDomainPaths(dir, domains, nil)
		info, err := m.CreateDomainBackup(host, "", "", "mem")
		if err != nil {
			t.Fatal(err)
		}
		all := ""
		for name, c := range archiveFiles(t, mp.files[info.Name]) {
			if strings.HasPrefix(name, "config/") {
				all += c
			}
		}
		return all
	}
	if c := config("plain.example"); !strings.Contains(c, "root: /plain") {
		t.Fatalf("control: %q", c)
	}
	if c := config("absent.example"); c != "" {
		t.Fatalf("control: unknown host got %q", c)
	}
	t.Log("CONTROL OK")
	bad := 0
	for host, want := range map[string]string{"named.example": "/named", "port.example:8443": "/port", "y.example": "/y", "main.example": "/main"} {
		got := config(host)
		t.Logf("%s EXPECTED: root %s ACTUAL: %q", host, want, got)
		if !strings.Contains(got, "root: "+want) {
			bad++
		}
		if strings.Contains(got, "SECRET") || strings.Contains(got, "/other") {
			t.Fatalf("%s: the archive holds more than the site's own config: %q", host, got)
		}
	}
	if bad > 0 {
		t.Fatalf("PROBLEM CONFIRMED: %d site backups lack the site's config", bad)
	}
	t.Log("PROBLEM NOT REPRODUCED")
}

// A backup whose domain files could not be listed must not push an older,
// complete one out of the retention (F73104).
func TestUnlistedDomainFilesSkipRetention(t *testing.T) {
	noDBDump(t)
	for _, tc := range []struct {
		name, config string
		want         int
	}{
		{"readable", "global: {}\n", 1},
		{"unparsable", "include: [\n", 2},
	} {
		m, mp := testManager(t)
		m.SetKeepCount(1)
		cfg := filepath.Join(t.TempDir(), "uwas.yaml")
		m.SetPaths(cfg, "")
		for _, c := range []string{"global: {}\n", tc.config} {
			putFile(t, cfg, c)
			if _, err := m.CreateBackup("mem"); err != nil {
				t.Fatal(err)
			}
		}
		if got := len(mp.files); got != tc.want {
			t.Errorf("%s: %d backups kept, want %d", tc.name, got, tc.want)
		}
	}
}
