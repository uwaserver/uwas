// Package doctor diagnoses and auto-fixes common UWAS issues.
package doctor

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/database"
	"github.com/uwaserver/uwas/internal/siteuser"
)

// Testable hooks — override in tests to avoid real system calls.
var (
	runtimeGOOS      = runtime.GOOS
	runtimeGOARCH    = runtime.GOARCH
	execCommandFn    = exec.Command
	execLookPathFn   = exec.LookPath
	netListenFn      = net.Listen
	netDialTimeoutFn = net.DialTimeout
	netLookupHostFn  = net.LookupHost
	osStatFn         = os.Stat
	osReadDirFn      = os.ReadDir
	osReadFileFn     = os.ReadFile
	osMkdirAllFn     = os.MkdirAll
	configLoadFn     = config.Load
	timeSleepFn      = time.Sleep
)

// Status represents the result of a single check.
type Status string

const (
	StatusOK    Status = "ok"
	StatusWarn  Status = "warn"
	StatusFail  Status = "fail"
	StatusFixed Status = "fixed"
)

// Check is a single diagnostic result.
type Check struct {
	Name    string `json:"name"`
	Status  Status `json:"status"`
	Message string `json:"message"`
	Fix     string `json:"fix,omitempty"`    // what was auto-fixed
	HowTo   string `json:"how_to,omitempty"` // manual fix instructions
}

// Report is the full doctor report.
type Report struct {
	Checks  []Check `json:"checks"`
	Summary string  `json:"summary"`
}

// Options configures the doctor run.
type Options struct {
	ConfigPath string
	WebRoot    string
	AutoFix    bool // attempt to fix issues automatically
}

// Run performs all diagnostic checks and optionally fixes issues.
func Run(opts Options) *Report {
	r := &Report{}

	// System checks
	r.add(checkOS())
	r.add(checkConflictingServices(opts.AutoFix))
	r.add(checkPorts())
	r.add(checkPHPFPM(opts.AutoFix))
	r.add(checkPHPModules())
	r.add(checkMySQL(opts.AutoFix))
	r.add(checkWebRoot(opts.WebRoot, opts.AutoFix))
	r.add(checkConfigFile(opts.ConfigPath))
	r.add(checkDomainsDir(opts.ConfigPath))
	r.add(checkSSLCerts(opts.ConfigPath))
	r.add(checkFirewall())
	r.add(checkDiskSpace())
	r.add(checkMemory())
	r.add(checkOpenFiles())
	r.add(checkTimeSync())
	r.add(checkDNS())

	// Summary
	ok, warn, fail, fixed := 0, 0, 0, 0
	for _, c := range r.Checks {
		switch c.Status {
		case StatusOK:
			ok++
		case StatusWarn:
			warn++
		case StatusFail:
			fail++
		case StatusFixed:
			fixed++
		}
	}
	r.Summary = fmt.Sprintf("%d ok, %d warnings, %d failures, %d auto-fixed", ok, warn, fail, fixed)
	return r
}

func (r *Report) add(c Check) {
	r.Checks = append(r.Checks, c)
}

// ── Individual checks ──────────────────────────────────────

func checkOS() Check {
	if runtimeGOOS != "linux" {
		return Check{Name: "Operating System", Status: StatusWarn, Message: fmt.Sprintf("%s/%s — production should be Linux", runtimeGOOS, runtimeGOARCH)}
	}
	return Check{Name: "Operating System", Status: StatusOK, Message: fmt.Sprintf("Linux %s", runtimeGOARCH)}
}

func checkPorts() Check {
	issues := []string{}
	denied := []string{}
	for _, port := range []string{":80", ":443"} {
		ln, err := netListenFn("tcp", port)
		if err != nil {
			// A permission error (non-root binding a privileged port) says
			// nothing about whether the port is taken.
			if errors.Is(err, os.ErrPermission) {
				denied = append(denied, fmt.Sprintf("port %s: cannot probe (permission denied)", port))
				continue
			}
			// Port in use — check if it's UWAS
			if strings.Contains(err.Error(), "address already in use") || strings.Contains(err.Error(), "bind") {
				issues = append(issues, fmt.Sprintf("port %s in use", port))
			} else {
				denied = append(denied, fmt.Sprintf("port %s: cannot probe (%v)", port, err))
			}
		} else {
			ln.Close()
		}
	}
	if len(issues) > 0 {
		return Check{Name: "Ports 80/443", Status: StatusWarn, Message: strings.Join(append(issues, denied...), "; "), HowTo: "UWAS or another server is already listening (this is normal if UWAS is running)"}
	}
	if len(denied) > 0 {
		return Check{Name: "Ports 80/443", Status: StatusWarn, Message: strings.Join(denied, "; "), HowTo: "Resolve the reported listen errors and run the probe again (privileged ports may require root)"}
	}
	return Check{Name: "Ports 80/443", Status: StatusOK, Message: "Available"}
}

// phpFPMVersions lists the PHP branches probed by checkPHPFPM, newest first.
// 8.1 is end-of-life but a running 8.1 pool is still reported as running.
var phpFPMVersions = []string{"8.6", "8.5", "8.4", "8.3", "8.2", "8.1"}

// phpFPM is one way a distribution packages PHP-FPM.
type phpFPM struct{ sock, bin, unit, cgi string }

// phpFPMs lists the packagings checkPHPFPM knows: Debian's and Ubuntu's, then
// those of Red Hat, Fedora and Remi (F73318).
func phpFPMs() []phpFPM {
	var list []phpFPM
	for _, v := range phpFPMVersions {
		list = append(list, phpFPM{"/run/php/php" + v + "-fpm.sock", "php-fpm" + v, "php" + v + "-fpm", "php-cgi" + v})
	}
	list = append(list,
		phpFPM{sock: "/run/php/php-fpm.sock", unit: "php8.3-fpm"},
		phpFPM{"/run/php-fpm/www.sock", "php-fpm", "php-fpm", "php-cgi"})
	for _, v := range phpFPMVersions {
		v = "php" + strings.ReplaceAll(v, ".", "")
		list = append(list, phpFPM{"/var/opt/remi/" + v + "/run/php-fpm/www.sock", "/opt/remi/" + v + "/root/usr/sbin/php-fpm", v + "-php-fpm", v + "-cgi"})
	}
	return list
}

// installed reports whether bin is in PATH or, given as a path, exists.
func installed(bin string) bool {
	if bin == "" {
		return false
	}
	if filepath.IsAbs(bin) {
		_, err := osStatFn(bin)
		return err == nil
	}
	_, err := execLookPathFn(bin)
	return err == nil
}

func checkPHPFPM(autoFix bool) Check {
	fpms := phpFPMs()
	listening := func(sock string) bool {
		conn, err := netDialTimeoutFn("unix", sock, 2*time.Second)
		if err != nil {
			return false
		}
		conn.Close()
		return true
	}
	// A killed or removed php-fpm leaves its socket file behind; that must not
	// hide a running one of another version (F73076).
	var dead *phpFPM
	for i, f := range fpms {
		if _, err := osStatFn(f.sock); err != nil {
			continue
		}
		if listening(f.sock) {
			return Check{Name: "PHP-FPM", Status: StatusOK, Message: "Running at " + f.sock}
		}
		if dead == nil {
			dead = &fpms[i]
		}
	}
	if dead != nil {
		// Socket exists but not listening
		if autoFix && dead.bin != "" {
			execCommandFn("systemctl", "start", dead.unit).Run()
			// Re-check
			if listening(dead.sock) {
				return Check{Name: "PHP-FPM", Status: StatusFixed, Message: "Started " + dead.unit, Fix: "systemctl start " + dead.unit}
			}
		}
		return Check{Name: "PHP-FPM", Status: StatusFail, Message: fmt.Sprintf("Socket %s exists but not listening", dead.sock), HowTo: "sudo systemctl start " + dead.unit}
	}

	// No socket — check if php-fpm is installed (newest branch first)
	for _, f := range fpms {
		if !installed(f.bin) {
			continue
		}
		if autoFix {
			execCommandFn("systemctl", "start", f.unit).Run()
			timeSleepFn(time.Second)
			for _, o := range fpms {
				if listening(o.sock) {
					return Check{Name: "PHP-FPM", Status: StatusFixed, Message: "Started " + f.unit, Fix: "systemctl start " + f.unit}
				}
			}
		}
		return Check{Name: "PHP-FPM", Status: StatusFail, Message: "php-fpm installed but not running", HowTo: fmt.Sprintf("sudo systemctl start %s && sudo systemctl enable %s", f.unit, f.unit)}
	}

	// Check php-cgi as fallback
	pm := "apt"
	if !installed("apt") && installed("dnf") {
		pm = "dnf"
	}
	for _, f := range fpms {
		if installed(f.cgi) {
			return Check{Name: "PHP-FPM", Status: StatusWarn, Message: "Only php-cgi found (slow, single-threaded)", HowTo: fmt.Sprintf("sudo %s install %s for production performance", pm, f.unit)}
		}
	}

	howTo := "sudo apt install php8.3-fpm php8.3-mysql php8.3-curl php8.3-gd php8.3-mbstring php8.3-xml php8.3-zip"
	if pm == "dnf" {
		howTo = "sudo dnf install php-fpm php-mysqlnd php-gd php-mbstring php-xml php-pecl-zip"
	}
	return Check{Name: "PHP-FPM", Status: StatusFail, Message: "No PHP-FPM or PHP-CGI found", HowTo: howTo}
}

func checkPHPModules() Check {
	out, err := execCommandFn("php", "-m").Output()
	if err != nil {
		return Check{Name: "PHP Modules", Status: StatusWarn, Message: "Could not check PHP modules"}
	}
	// Match whole module lines: a substring test lets the always-built-in
	// "libxml" (or SimpleXML, xmlreader) satisfy "xml" when it is missing.
	mods := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		mods[strings.ToLower(strings.TrimSpace(line))] = true
	}
	required := []string{"mysqli", "curl", "gd", "mbstring", "xml", "zip"}
	missing := []string{}
	for _, mod := range required {
		if !mods[strings.ToLower(mod)] {
			missing = append(missing, mod)
		}
	}
	if len(missing) > 0 {
		return Check{Name: "PHP Modules", Status: StatusWarn, Message: fmt.Sprintf("Missing: %s", strings.Join(missing, ", ")), HowTo: fmt.Sprintf("sudo apt install %s", modulesToPackages(missing))}
	}
	return Check{Name: "PHP Modules", Status: StatusOK, Message: fmt.Sprintf("%d required modules present", len(required))}
}

func checkMySQL(autoFix bool) Check {
	// Check if MySQL/MariaDB is running; mysqld is MySQL's unit on RHEL (F73318).
	units := []string{"mariadb", "mysql", "mysqld"}
	for _, svc := range units {
		out, _ := execCommandFn("systemctl", "is-active", svc).Output()
		switch state := strings.TrimSpace(string(out)); state {
		case "active":
			return Check{Name: "MySQL/MariaDB", Status: StatusOK, Message: fmt.Sprintf("Running (%s)", svc)}
		case "activating", "reloading", "deactivating", "refreshing":
			// A unit in transition (startup, InnoDB crash recovery) is not a
			// dead server: the repair sequence below starts with pkill -9.
			return Check{Name: "MySQL/MariaDB", Status: StatusWarn, Message: fmt.Sprintf("%s is %s; not repairing a service in transition", svc, state), HowTo: "Wait for it to finish, then re-run Doctor; check journalctl -u " + svc}
		}
	}

	// Check if installed
	if !database.ServerInstalled(execLookPathFn, osStatFn) {
		// The client is there on purpose, for Docker or remote databases;
		// repairing or installing a server is not a fix for that (F73317).
		if installed("mariadb") || installed("mysql") {
			return Check{Name: "MySQL/MariaDB", Status: StatusWarn, Message: "Only the client is installed, no server (fine with Docker or remote databases)", HowTo: "Install MariaDB on the Database page if sites need a local server"}
		}
		if autoFix {
			// Install MariaDB
			if _, err := execLookPathFn("apt"); err == nil {
				execCommandFn("apt", "install", "-y", "mariadb-server", "mariadb-client").Run()
				execCommandFn("systemctl", "start", "mariadb").Run()
				execCommandFn("systemctl", "enable", "mariadb").Run()
				out, _ := execCommandFn("systemctl", "is-active", "mariadb").Output()
				if strings.TrimSpace(string(out)) == "active" {
					return Check{Name: "MySQL/MariaDB", Status: StatusFixed, Message: "Installed and started MariaDB", Fix: "apt install mariadb-server && systemctl start mariadb"}
				}
			}
		}
		return Check{Name: "MySQL/MariaDB", Status: StatusWarn, Message: "Not installed (needed for WordPress)", HowTo: "sudo apt install mariadb-server"}
	}

	// Installed but not running — diagnose why
	issues := []string{}

	// Check data directory
	dataDirMissing := false
	if _, err := osStatFn("/var/lib/mysql"); os.IsNotExist(err) {
		issues = append(issues, "data directory /var/lib/mysql missing")
		dataDirMissing = true
	}

	// Check socket directories
	for _, dir := range []string{"/run/mysqld", "/var/run/mysqld"} {
		if _, err := osStatFn(dir); os.IsNotExist(err) {
			issues = append(issues, fmt.Sprintf("socket directory %s missing", dir))
		}
	}

	// Check dpkg state
	if _, err := execLookPathFn("dpkg"); err == nil {
		out, _ := execCommandFn("dpkg", "--audit").Output()
		if len(strings.TrimSpace(string(out))) > 0 {
			issues = append(issues, "dpkg has broken packages")
		}
	}

	if !autoFix {
		msg := "Installed but not running"
		if len(issues) > 0 {
			msg += ": " + strings.Join(issues, ", ")
		}
		return Check{Name: "MySQL/MariaDB", Status: StatusFail, Message: msg, HowTo: "Run Doctor with auto-fix, or call POST /api/v1/database/repair"}
	}

	// AUTO-FIX: full repair sequence
	var fixLog []string

	// 1. Kill stuck processes of the units being repaired. `pkill -9 mysqld`
	// matched every mysqld/mariadbd on the host, e.g. UWAS docker DB
	// containers or a server running outside these units.
	for _, svc := range units {
		execCommandFn("systemctl", "kill", "--signal=SIGKILL", svc).Run()
	}

	// 2. Fix dpkg/apt state
	if _, err := execLookPathFn("dpkg"); err == nil {
		execCommandFn("dpkg", "--configure", "-a").Run()
		execCommandFn("apt", "--fix-broken", "install", "-y").Run()
		fixLog = append(fixLog, "dpkg/apt fixed")
	}

	// 3. Create directories
	for _, dir := range []string{"/var/lib/mysql", "/run/mysqld", "/var/run/mysqld", "/var/log/mysql"} {
		osMkdirAllFn(dir, 0755)
		execCommandFn("chown", "mysql:mysql", dir).Run()
	}
	fixLog = append(fixLog, "created data/socket/log dirs")

	// 4. Init database ONLY if the data dir was actually missing (a fresh
	// install). Running install-db against a populated datadir is at best a
	// no-op and at worst a data-loss risk — previously this ran on every
	// auto-fix despite the "if data dir was missing" comment.
	if dataDirMissing {
		for _, bin := range []string{"mariadb-install-db", "mysql_install_db"} {
			if path, err := execLookPathFn(bin); err == nil {
				execCommandFn(path, "--user=mysql", "--datadir=/var/lib/mysql").Run()
				fixLog = append(fixLog, "initialized database")
				break
			}
		}
	}

	// 5. Start service
	for _, svc := range units {
		if err := execCommandFn("systemctl", "start", svc).Run(); err == nil {
			execCommandFn("systemctl", "enable", svc).Run()
			fixLog = append(fixLog, "started "+svc)
			return Check{Name: "MySQL/MariaDB", Status: StatusFixed, Message: "Fully repaired and started", Fix: strings.Join(fixLog, " → ")}
		}
	}

	return Check{Name: "MySQL/MariaDB", Status: StatusFail, Message: "Repair attempted but service still won't start: " + strings.Join(fixLog, ", "), HowTo: "Check journalctl -u mariadb, or use POST /api/v1/database/force-uninstall then POST /api/v1/database/install"}
}

func checkWebRoot(webRoot string, autoFix bool) Check {
	if webRoot == "" {
		webRoot = "/var/www"
	}
	fi, err := osStatFn(webRoot)
	if err == nil && !fi.IsDir() {
		return Check{Name: "Web Root", Status: StatusFail, Message: fmt.Sprintf("%s exists but is not a directory", webRoot), HowTo: fmt.Sprintf("Point web_root at a directory, or remove %s and create the directory", webRoot)}
	}
	if os.IsNotExist(err) {
		if autoFix {
			if err := osMkdirAllFn(webRoot, 0755); err != nil {
				return Check{Name: "Web Root", Status: StatusFail, Message: fmt.Sprintf("%s does not exist and could not be created: %v", webRoot, err), HowTo: fmt.Sprintf("sudo mkdir -p %s && sudo chown www-data:www-data %s", webRoot, webRoot)}
			}
			execCommandFn("chown", "www-data:www-data", webRoot).Run()
			return Check{Name: "Web Root", Status: StatusFixed, Message: fmt.Sprintf("Created %s", webRoot), Fix: fmt.Sprintf("mkdir -p %s && chown www-data:www-data %s", webRoot, webRoot)}
		}
		return Check{Name: "Web Root", Status: StatusFail, Message: fmt.Sprintf("%s does not exist", webRoot), HowTo: fmt.Sprintf("sudo mkdir -p %s && sudo chown www-data:www-data %s", webRoot, webRoot)}
	}
	return Check{Name: "Web Root", Status: StatusOK, Message: webRoot}
}

func checkConfigFile(configPath string) Check {
	if configPath == "" {
		// Try common paths
		for _, p := range []string{"/etc/uwas/uwas.yaml", "/opt/uwas/uwas.yaml", "./uwas.yaml"} {
			if fi, err := osStatFn(p); err == nil && !fi.IsDir() {
				return checkConfigLoads(p)
			}
		}
		return Check{Name: "Config File", Status: StatusWarn, Message: "No config file found — run uwas serve to create one"}
	}
	fi, err := osStatFn(configPath)
	if err != nil {
		return Check{Name: "Config File", Status: StatusFail, Message: fmt.Sprintf("%s not found", configPath)}
	}
	if fi.IsDir() {
		return Check{Name: "Config File", Status: StatusFail, Message: fmt.Sprintf("%s is a directory, not a config file", configPath)}
	}
	return checkConfigLoads(configPath)
}

// checkConfigLoads reports what the loader says about path, as `uwas doctor`
// does: a config the server cannot start with was OK here (F73076).
func checkConfigLoads(path string) Check {
	cfg, err := configLoadFn(path)
	if err != nil {
		return Check{Name: "Config File", Status: StatusFail, Message: path + ": " + err.Error(), HowTo: "Fix the error above; 'uwas config validate' shows it"}
	}
	if len(cfg.Warnings) > 0 {
		return Check{Name: "Config File", Status: StatusWarn, Message: path + ": " + cfg.Warnings[0], HowTo: fmt.Sprintf("%d setting(s) ignored; 'uwas config validate' lists them", len(cfg.Warnings))}
	}
	return Check{Name: "Config File", Status: StatusOK, Message: path}
}

func checkDomainsDir(configPath string) Check {
	dir := "domains.d"
	if configPath != "" {
		dir = filepath.Join(filepath.Dir(configPath), "domains.d")
		if cfg, err := configLoadFn(configPath); err == nil && cfg.DomainsDir != "" {
			dir = cfg.DomainsDir
			if !filepath.IsAbs(dir) {
				dir = filepath.Join(filepath.Dir(configPath), dir)
			}
		}
	}
	entries, err := osReadDirFn(dir)
	if err != nil {
		return Check{Name: "Domains Directory", Status: StatusWarn, Message: fmt.Sprintf("%s not found or empty", dir)}
	}
	// Count what the loader reads: *.yaml and *.yml files, not directories or
	// dot-files such as editor locks (F69302).
	count := 0
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || strings.HasPrefix(name, ".") {
			continue
		}
		if strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml") {
			count++
		}
	}
	return Check{Name: "Domains Directory", Status: StatusOK, Message: fmt.Sprintf("%d domain(s) in %s", count, dir)}
}

func checkSSLCerts(configPath string) Check {
	dir := "/etc/uwas/certs"
	if configPath != "" {
		dir = filepath.Join(filepath.Dir(configPath), "certs")
		// The server keeps certificates in global.acme.storage, which is not
		// next to the config file on a system install.
		if cfg, err := configLoadFn(configPath); err == nil && cfg.Global.ACME.Storage != "" {
			dir = cfg.Global.ACME.Storage
		}
	}
	if _, err := osStatFn(dir); os.IsNotExist(err) {
		return Check{Name: "SSL Certificates", Status: StatusWarn, Message: "No certs directory — SSL will be requested on first domain add"}
	}
	// The store keeps one <domain>/ directory holding cert.pem and key.pem per
	// certificate, next to account.key; halving the entry count reported half
	// the certificates (F69301).
	entries, _ := osReadDirFn(dir)
	count := 0
	for _, e := range entries {
		if fi, err := osStatFn(filepath.Join(dir, e.Name(), "cert.pem")); err == nil && !fi.IsDir() {
			count++
		}
	}
	return Check{Name: "SSL Certificates", Status: StatusOK, Message: fmt.Sprintf("%d certificate(s)", count)}
}

// sshdConfigFile is where the SSH ports are read from. Overridden in tests.
var sshdConfigFile = "/etc/ssh/sshd_config"

var sshSocketPorts = siteuser.SSHSocketPorts

// allowSSHPorts returns the ufw commands, ending in " && ", that keep SSH
// reachable: ufw denies everything else once enabled, and following the advice
// over SSH locked the operator out (F73268).
func allowSSHPorts() string {
	// Where systemd listens on sshd's behalf counts as well (F73527).
	ports := append(siteuser.SSHPorts(sshdConfigFile), sshSocketPorts()...)
	slices.Sort(ports)
	ports = slices.Compact(ports)
	if len(ports) == 0 {
		ports = []int{22}
	}
	var b strings.Builder
	for _, p := range ports {
		fmt.Fprintf(&b, "sudo ufw allow %d/tcp && ", p)
	}
	return b.String()
}

func checkFirewall() Check {
	cmd := execCommandFn("ufw", "status")
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}
	// ufw translates its output, which is read below (F73527).
	cmd.Env = append(cmd.Env, "LC_ALL=C.UTF-8", "LANGUAGE=")
	out, err := cmd.Output()
	if err != nil {
		if !errors.Is(err, exec.ErrNotFound) {
			return Check{Name: "Firewall", Status: StatusWarn, Message: "ufw is installed, but its status could not be read"}
		}
		return Check{Name: "Firewall", Status: StatusWarn, Message: "ufw is not installed"}
	}
	status := string(out)
	if strings.Contains(status, "inactive") {
		return Check{Name: "Firewall", Status: StatusWarn, Message: "ufw is inactive", HowTo: allowSSHPorts() + "sudo ufw allow 80,443/tcp && sudo ufw enable"}
	}
	if !ufwAllowsPort(status, 80) || !ufwAllowsPort(status, 443) {
		return Check{Name: "Firewall", Status: StatusWarn, Message: "Port 80/443 may not be allowed in firewall", HowTo: "sudo ufw allow 80,443/tcp"}
	}
	return Check{Name: "Firewall", Status: StatusOK, Message: "Active, ports 80/443 allowed"}
}

// ufwAllowsPort reports whether a `ufw status` table has an ALLOW/LIMIT row
// whose To column names port (single, comma list, or a:b range). A substring
// test would accept 8080, 4430 or a DENY row for the same port.
func ufwAllowsPort(status string, port int) bool {
	for _, line := range strings.Split(status, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		allowed := false
		for _, f := range fields[1:] {
			if f == "ALLOW" || f == "LIMIT" {
				allowed = true
				break
			}
		}
		if !allowed {
			continue
		}
		spec := fields[0]
		if i := strings.IndexByte(spec, '/'); i >= 0 {
			spec = spec[:i]
		}
		for _, p := range strings.Split(spec, ",") {
			lo, hi, isRange := strings.Cut(p, ":")
			if !isRange {
				hi = lo
			}
			l, err1 := strconv.Atoi(lo)
			h, err2 := strconv.Atoi(hi)
			if err1 == nil && err2 == nil && l <= port && port <= h {
				return true
			}
		}
	}
	return false
}

func checkDiskSpace() Check {
	// Simple check using df
	out, err := execCommandFn("df", "-h", "/").Output()
	if err != nil {
		return Check{Name: "Disk Space", Status: StatusWarn, Message: "Could not check disk space"}
	}
	lines := strings.Split(string(out), "\n")
	if len(lines) >= 2 {
		fields := strings.Fields(lines[1])
		if len(fields) >= 5 {
			usage := fields[4] // e.g., "42%"
			msg := fmt.Sprintf("%s used (%s available)", usage, fields[3])
			if pct, err := strconv.Atoi(strings.TrimSuffix(usage, "%")); err == nil {
				switch {
				case pct >= 95:
					return Check{Name: "Disk Space", Status: StatusFail, Message: msg, HowTo: "Free space on / (logs, old backups, caches)"}
				case pct >= 90:
					return Check{Name: "Disk Space", Status: StatusWarn, Message: msg, HowTo: "Free space on / (logs, old backups, caches)"}
				}
			}
			return Check{Name: "Disk Space", Status: StatusOK, Message: msg}
		}
	}
	return Check{Name: "Disk Space", Status: StatusOK, Message: "OK"}
}

func checkDNS() Check {
	// Check if we can resolve external domains
	_, err := netLookupHostFn("acme-v02.api.letsencrypt.org")
	if err != nil {
		return Check{Name: "DNS Resolution", Status: StatusFail, Message: "Cannot resolve Let's Encrypt API — SSL certificates will fail", HowTo: "Check /etc/resolv.conf and DNS settings"}
	}
	return Check{Name: "DNS Resolution", Status: StatusOK, Message: "Working"}
}

// ── Helpers ──────────────────────────────────────────

func checkMemory() Check {
	out, err := execCommandFn("free", "-m").Output()
	if err != nil {
		return Check{Name: "Memory", Status: StatusWarn, Message: "Could not check memory"}
	}
	lines := strings.Split(string(out), "\n")
	if len(lines) >= 2 {
		fields := strings.Fields(lines[1])
		if len(fields) >= 4 {
			return Check{Name: "Memory", Status: StatusOK, Message: fmt.Sprintf("Total: %sMB, Used: %sMB, Available: %sMB", fields[1], fields[2], fields[len(fields)-1])}
		}
	}
	return Check{Name: "Memory", Status: StatusOK, Message: "OK"}
}

func checkOpenFiles() Check {
	out, err := execCommandFn("ulimit", "-n").Output()
	if err != nil {
		// ulimit is a shell builtin, try reading from proc
		data, err2 := osReadFileFn("/proc/sys/fs/file-max")
		if err2 != nil {
			return Check{Name: "Open Files Limit", Status: StatusWarn, Message: "Could not check"}
		}
		max := strings.TrimSpace(string(data))
		if max == "9223372036854775807" { // the kernel's default on 64-bit
			max = "no limit"
		}
		return Check{Name: "Open Files Limit", Status: StatusOK, Message: fmt.Sprintf("System max: %s", max)}
	}
	limit := strings.TrimSpace(string(out))
	return Check{Name: "Open Files Limit", Status: StatusOK, Message: fmt.Sprintf("ulimit -n: %s", limit)}
}

func checkTimeSync() Check {
	out, err := execCommandFn("timedatectl", "show", "--property=NTPSynchronized", "--value").Output()
	if err != nil {
		return Check{Name: "Time Sync", Status: StatusWarn, Message: "Could not check NTP status"}
	}
	synced := strings.TrimSpace(string(out))
	if synced == "yes" {
		return Check{Name: "Time Sync", Status: StatusOK, Message: "NTP synchronized"}
	}
	return Check{Name: "Time Sync", Status: StatusWarn, Message: "NTP not synchronized — SSL certificates may fail", HowTo: "sudo timedatectl set-ntp true"}
}

func modulesToPackages(modules []string) string {
	pkgs := make([]string, len(modules))
	for i, m := range modules {
		pkgs[i] = "php-" + strings.ToLower(m)
	}
	return strings.Join(pkgs, " ")
}

// checkConflictingServices detects Apache/Nginx running on ports 80/443.
func checkConflictingServices(autoFix bool) Check {
	if runtimeGOOS == "windows" {
		return Check{Name: "Conflicting services", Status: StatusOK, Message: "Skipped on Windows"}
	}

	conflicts := []struct {
		service string
		display string
		pkg     string
		proc    string // process name as ss reports it
	}{
		{"apache2", "Apache", "apache2", "apache2"},
		{"httpd", "Apache (httpd)", "httpd", "httpd"},
		{"nginx", "Nginx", "nginx", "nginx"},
	}

	// Handle every active conflict: returning after the first one reported
	// "fixed" while e.g. nginx kept holding 80/443 next to a stopped apache2.
	var running, remaining, stopped, elsewhere []string
	var holders map[string]bool
	holdersKnown, probed := false, false
	for _, c := range conflicts {
		// Check if running
		out, err := execCommandFn("systemctl", "is-active", c.service).Output()
		if err != nil || strings.TrimSpace(string(out)) != "active" {
			continue
		}
		// A running server that is not on 80/443 (e.g. nginx fronting another
		// app on 8080 while UWAS serves 80/443) is no conflict: auto-fix
		// stopped and disabled it anyway (F69300). Without a positive listing
		// the service is still treated as a conflict.
		if !probed {
			holders, holdersKnown = webPortHolders()
			probed = true
		}
		if holdersKnown && !holders[c.proc] {
			elsewhere = append(elsewhere, c.display)
			continue
		}
		running = append(running, c.display+" is running")

		if autoFix {
			// Stop and disable; a failed stop leaves the conflict in place.
			if err := execCommandFn("systemctl", "stop", c.service).Run(); err != nil {
				remaining = append(remaining, c.service)
				continue
			}
			execCommandFn("systemctl", "disable", c.service).Run()
			stopped = append(stopped, c.service)
			continue
		}
		remaining = append(remaining, c.service)
	}

	if len(running) == 0 {
		if len(elsewhere) > 0 {
			return Check{Name: "Conflicting services", Status: StatusOK, Message: strings.Join(elsewhere, ", ") + " running, not on ports 80/443"}
		}
		return Check{Name: "Conflicting services", Status: StatusOK, Message: "No Apache/Nginx detected"}
	}

	msg := strings.Join(running, ", ") + " — conflicts with UWAS on ports 80/443"
	var fix string
	if len(stopped) > 0 {
		fix = "Stopped and disabled " + strings.Join(stopped, ", ")
	}
	if len(remaining) == 0 {
		return Check{Name: "Conflicting services", Status: StatusFixed, Message: msg, Fix: fix}
	}
	svcs := strings.Join(remaining, " ")
	return Check{
		Name:    "Conflicting services",
		Status:  StatusFail,
		Message: msg,
		Fix:     fix,
		HowTo:   fmt.Sprintf("sudo systemctl stop %s && sudo systemctl disable %s", svcs, svcs),
	}
}

// webPortHolders lists the processes listening on TCP 80 or 443, from
// `ss -Hltnp`. known is false unless that is established: ss failing, a listing
// with no listener rows at all, or a listener on 80/443 shown without its
// process (ss run without the privilege to see it).
func webPortHolders() (holders map[string]bool, known bool) {
	out, err := execCommandFn("ss", "-Hltnp").Output()
	if err != nil {
		return nil, false
	}
	holders = map[string]bool{}
	rows := 0
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 5 || f[0] != "LISTEN" {
			continue
		}
		rows++
		local := f[3]
		i := strings.LastIndexByte(local, ':')
		if i < 0 {
			continue
		}
		if port := local[i+1:]; port != "80" && port != "443" {
			continue
		}
		names := ssProcessNames(line)
		if len(names) == 0 {
			return nil, false
		}
		for _, n := range names {
			holders[n] = true
		}
	}
	if rows == 0 {
		return nil, false
	}
	return holders, true
}

// ssProcessNames extracts the names from an ss `users:(("nginx",pid=1,fd=6),...)` column.
func ssProcessNames(line string) []string {
	_, users, ok := strings.Cut(line, "users:(")
	if !ok {
		return nil
	}
	var names []string
	for {
		i := strings.Index(users, "(\"")
		if i < 0 {
			return names
		}
		rest := users[i+2:]
		j := strings.IndexByte(rest, '"')
		if j < 0 {
			return names
		}
		names = append(names, rest[:j])
		users = rest[j+1:]
	}
}
