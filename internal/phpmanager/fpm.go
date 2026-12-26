// PHP-FPM process lifecycle. Split out of manager.go per refactor.md
// A14. Owns starting a php-cgi daemon for a given version
// (StartFPM, startFPMDaemon), stopping / restarting it, listing live
// processes via Status, and the per-process probes (isProcessRunning,
// fileExists) the rest of the package leans on.
package phpmanager

import (
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

// phpWorkerEnvKeys are the only UWAS environment variables passed to php-cgi
// workers. Tenant PHP code can read the worker's environment with getenv(), so
// inheriting os.Environ() handed every site UWAS's own secrets (the admin API
// key, DNS/Cloudflare tokens, DB passwords supplied via ${VAR} in the config).
// Per-domain variables reach PHP through FastCGI params (php.env), not here.
var phpWorkerEnvKeys = map[string]bool{
	"PATH": true, "HOME": true, "USER": true, "LOGNAME": true,
	"LANG": true, "LANGUAGE": true, "TZ": true,
	"TMPDIR": true, "TEMP": true, "TMP": true,
	"PHPRC": true, "PHP_INI_SCAN_DIR": true,
	"SYSTEMROOT": true, "WINDIR": true, "COMSPEC": true, "PATHEXT": true,
}

// phpWorkerEnv returns the allowlisted part of the UWAS environment plus extra.
func phpWorkerEnv(extra ...string) []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		uk := strings.ToUpper(k)
		if phpWorkerEnvKeys[uk] || strings.HasPrefix(uk, "LC_") {
			env = append(env, kv)
		}
	}
	return append(env, extra...)
}

// fpmPoolUser reports the unprivileged account the php-fpm [www] pool should run
// as, and whether user/group directives should be emitted at all. php-fpm
// launched as root REFUSES to start a pool that has no user/group and exits
// immediately — which previously made startFPMDaemon (and thus StartFPM) report
// false success. When we are not root, php-fpm ignores the directive (it cannot
// setuid), so we omit it. The account is picked from the conventional web users
// present on the host, falling back to the universally-present "nobody".
// Overridable in tests.
var fpmPoolUser = func() (string, bool) {
	if os.Geteuid() != 0 {
		return "", false
	}
	for _, u := range []string{"www-data", "nginx", "apache", "http"} {
		if _, err := user.Lookup(u); err == nil {
			return u, true
		}
	}
	return "nobody", true
}

// StartFPM starts a php-cgi process listening on the given address (e.g. "127.0.0.1:9000").
// It uses `php-cgi -b <addr>` as a lightweight FastCGI server.
func (m *Manager) StartFPM(version, listenAddr string) error {
	// Key the process table by the installation's full version, not the caller's
	// string: callers may pass "8.4" (findInstall prefix-matches) while Status
	// and StopFPM look the process up as "8.4.19" (F23400).
	inst, ok := m.findInstall(version)
	if !ok {
		return fmt.Errorf("PHP %s not found", version)
	}
	version = inst.Version

	// Atomically reserve the version slot up-front. Load-then-Store had a TOCTOU:
	// two concurrent StartFPM calls for the same version both passed the Load
	// check and both spawned, leaking one untracked process. The placeholder is
	// replaced by the real processInfo on success and released on any failure.
	if _, loaded := m.processes.LoadOrStore(version, &processInfo{listenAddr: listenAddr, starting: true}); loaded {
		return fmt.Errorf("PHP %s is already running", version)
	}
	release := func() { m.processes.Delete(version) }

	if inst.SAPI != "cgi-fcgi" && inst.SAPI != "fpm-fcgi" {
		release()
		return fmt.Errorf("PHP %s binary %s is %s, not cgi-fcgi — install php-cgi or php-fpm", version, inst.Binary, inst.SAPI)
	}

	// If php-fpm binary exists, prefer it (proper process manager). On success
	// startFPMDaemon replaces the reservation with the real process entry.
	fpmBinary := strings.Replace(inst.Binary, "php-cgi", "php-fpm", 1)
	if inst.SAPI == "fpm-fcgi" || fileExists(fpmBinary) {
		if err := m.startFPMDaemon(version, fpmBinary, listenAddr); err != nil {
			release()
			return err
		}
		return nil
	}

	ident, err := workerIdentityFor()
	if err != nil {
		release()
		return err
	}
	// Load the php.ini GetConfig/SetConfig edit, as domain workers do; without
	// -c the worker read the binary's compiled default, so a created or
	// guessed config never took effect (F65600).
	args := []string{"-b", listenAddr}
	if inst.ConfigFile != "" {
		args = append([]string{"-c", inst.ConfigFile}, args...)
	}
	cmd := m.execCommand(inst.Binary, args...)
	applyWorkerIdentity(cmd, ident) // not as UWAS's own (root) identity (F42700)
	// PHP_FCGI_CHILDREN: spawn N worker children for parallel requests.
	// Without this, php-cgi handles only 1 request at a time!
	cmd.Env = phpWorkerEnv(
		"PHP_FCGI_CHILDREN=8",
		"PHP_FCGI_MAX_REQUESTS=500",
	)
	cmd.Stdout = m.logger.Writer(4) // slog.LevelInfo
	cmd.Stderr = m.logger.Writer(8) // slog.LevelError
	setProcessGroup(cmd)            // workers die with the master (F15101)
	cmd.WaitDelay = workerPipeWaitDelay

	if err := cmd.Start(); err != nil {
		release()
		return fmt.Errorf("start php-cgi: %w", err)
	}

	info := &processInfo{
		cmd:        cmd,
		listenAddr: listenAddr,
	}
	m.processes.Store(version, info)

	m.logger.Info("started PHP-CGI", "version", version, "listen", listenAddr, "pid", cmd.Process.Pid)

	// Reap the process in the background.
	go func() {
		err := cmd.Wait()
		_ = killProcessGroup(cmd) // leftover workers of a dead master (F15101)
		// Only clear the slot if it still holds OUR entry — after RestartFPM the
		// map may already hold the replacement process, and deleting that would
		// allow duplicate daemons for the same version.
		m.processes.CompareAndDelete(version, info)
		if err != nil {
			m.logger.Warn("PHP-CGI exited", "version", version, "error", err)
		} else {
			m.logger.Info("PHP-CGI exited", "version", version)
		}
	}()

	return nil
}

// validListenAddr reports whether addr is safe to interpolate into the
// php-fpm INI config. A legitimate listen target is "host:port",
// "unix:/path" or a bare socket path — none of which contain control
// characters. Rejecting them here stops a newline in an admin-supplied
// listen_addr from appending further pool directives: php-fpm INI is
// last-wins, so an injected "user = root" overrides the unprivileged
// pool identity below and a second "listen" can bind the unauthenticated
// FastCGI port to a public interface.
func validListenAddr(addr string) bool {
	if addr == "" {
		return false
	}
	for _, r := range addr {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// startFPMDaemon starts php-fpm as a proper daemon with worker pool.
func (m *Manager) startFPMDaemon(version, binary, listenAddr string) error {
	if !validListenAddr(listenAddr) {
		return fmt.Errorf("invalid listen address: must not contain control characters")
	}
	// Generate a minimal php-fpm config for this listen address
	confDir := filepath.Join(os.TempDir(), "uwas-fpm")
	osMkdirAllHook(confDir, 0700)
	confPath := filepath.Join(confDir, fmt.Sprintf("php%s-fpm.conf", strings.ReplaceAll(version, ".", "")))
	// The directory sits at a predictable path in the shared temp dir and the
	// daemon is started as root: a directory or symlink planted there by
	// another user would redirect the config write onto any file, or let the
	// config be swapped after it is written (F8210).
	if err := secureConfDir(confDir); err != nil {
		return err
	}
	if fi, err := os.Lstat(confPath); err == nil && !fi.Mode().IsRegular() {
		if err := os.Remove(confPath); err != nil {
			return fmt.Errorf("remove stale fpm config %s: %w", confPath, err)
		}
	}

	// When running as root, php-fpm requires an unprivileged user/group on the
	// pool or it refuses to start; emit them so the daemon actually comes up.
	poolIdentity := ""
	if u, ok := fpmPoolUser(); ok {
		poolIdentity = fmt.Sprintf("user = %s\ngroup = %s\n", u, u)
	}

	conf := fmt.Sprintf(`[global]
pid = %s/php%s-fpm.pid
error_log = /dev/stderr
daemonize = no

[www]
%slisten = %s
pm = dynamic
pm.max_children = 10
pm.start_servers = 4
pm.min_spare_servers = 2
pm.max_spare_servers = 6
pm.max_requests = 500
`, confDir, strings.ReplaceAll(version, ".", ""), poolIdentity, listenAddr)

	if err := osWriteFileHook(confPath, []byte(conf), 0644); err != nil {
		return fmt.Errorf("write fpm config: %w", err)
	}

	args := []string{"--fpm-config", confPath, "--nodaemonize"}
	if inst, ok := m.findInstall(version); ok && inst.ConfigFile != "" {
		args = append([]string{"-c", inst.ConfigFile}, args...) // F65600
	}
	cmd := m.execCommand(binary, args...)
	cmd.Env = phpWorkerEnv() // not UWAS's own secrets (F72941)
	cmd.Stdout = m.logger.Writer(4)
	cmd.Stderr = m.logger.Writer(8)
	setProcessGroup(cmd) // pool children die with the master (F15101)
	cmd.WaitDelay = workerPipeWaitDelay

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start php-fpm: %w", err)
	}

	info := &processInfo{
		cmd:        cmd,
		listenAddr: listenAddr,
	}
	m.processes.Store(version, info)

	m.logger.Info("started PHP-FPM", "version", version, "listen", listenAddr, "pid", cmd.Process.Pid, "workers", 10)

	go func() {
		err := cmd.Wait()
		_ = killProcessGroup(cmd) // leftover pool children of a dead master (F15101)
		// Ownership guard — see startFPM: never delete a replacement entry.
		m.processes.CompareAndDelete(version, info)
		if err != nil {
			m.logger.Warn("PHP-FPM exited", "version", version, "error", err)
		}
	}()

	return nil
}

func fileExists(path string) bool {
	_, err := osStat(path)
	return err == nil
}

// processKey maps a caller-supplied version ("8.4" or "8.4.19") to the key
// StartFPM stored the process under. An exact entry wins; otherwise the
// version is resolved through findInstall.
func (m *Manager) processKey(version string) string {
	if _, ok := m.processes.Load(version); ok {
		return version
	}
	if inst, ok := m.findInstall(version); ok {
		return inst.Version
	}
	return version
}

// StopFPM stops the PHP-CGI process for the given version.
func (m *Manager) StopFPM(version string) error {
	version = m.processKey(version)
	val, ok := m.processes.Load(version)
	if !ok {
		return fmt.Errorf("PHP %s is not running", version)
	}

	info, ok := val.(*processInfo)
	if ok && info != nil && info.starting {
		// StartFPM's reservation, not a stale entry: deleting it reported a
		// stop while the worker came up anyway and let a second start spawn
		// an untracked duplicate (F65601).
		return fmt.Errorf("PHP %s is still starting", version)
	}
	if !ok || info == nil || info.cmd == nil || info.cmd.Process == nil {
		m.processes.Delete(version)
		m.logger.Warn("stale PHP-CGI process entry removed", "version", version)
		return nil
	}
	if err := killProcessGroup(info.cmd); err != nil {
		return fmt.Errorf("kill php-cgi: %w", err)
	}

	m.processes.Delete(version)
	m.logger.Info("stopped PHP-CGI", "version", version)
	return nil
}

// RestartFPM gracefully restarts the PHP process for the given version.
// It stops the running process and starts a new one with the same listen address,
// ensuring that updated php.ini settings take effect.
func (m *Manager) RestartFPM(version string) error {
	version = m.processKey(version)
	val, ok := m.processes.Load(version)
	if !ok {
		return fmt.Errorf("PHP %s is not running", version)
	}
	info, ok := val.(*processInfo)
	if !ok || info == nil {
		m.processes.Delete(version)
		return fmt.Errorf("PHP %s has stale process entry", version)
	}
	listenAddr := info.listenAddr

	if err := m.StopFPM(version); err != nil {
		return fmt.Errorf("restart: stop failed: %w", err)
	}
	if err := m.StartFPM(version, listenAddr); err != nil {
		return fmt.Errorf("restart: start failed: %w", err)
	}
	m.logger.Info("restarted PHP", "version", version, "listen", listenAddr)
	return nil
}

// PHPStatus represents the status of a single PHP installation.
type PHPStatus struct {
	PHPInstall
	Running       bool     `json:"running"`
	ListenAddr    string   `json:"listen_addr,omitempty"`
	SocketPath    string   `json:"socket_path,omitempty"`
	PID           int      `json:"pid,omitempty"`
	SystemManaged bool     `json:"system_managed,omitempty"`
	DomainCount   int      `json:"domain_count"`      // number of domains using this version
	Domains       []string `json:"domains,omitempty"` // domain names using this version
}

// Status returns the status of all detected PHP installations, including
// whether each one has a running subprocess or system php-fpm socket.
func (m *Manager) Status() []PHPStatus {
	m.mu.RLock()
	installs := make([]PHPInstall, len(m.installations))
	copy(installs, m.installations)
	m.mu.RUnlock()

	var statuses []PHPStatus
	for _, inst := range installs {
		// Skip CLI binaries — they can't serve FastCGI.
		if inst.SAPI == "cli" {
			continue
		}
		st := PHPStatus{PHPInstall: inst}

		// Check for UWAS-managed process
		if val, ok := m.processes.Load(inst.Version); ok {
			info := val.(*processInfo)
			// Verify the process is actually running
			switch {
			case info.starting:
				// StartFPM's reservation, not a dead process: deleting it let a
				// second start spawn an untracked duplicate worker (F65800).
			case info.cmd != nil && info.cmd.Process != nil && m.isProcessRunning(info.cmd.Process.Pid):
				st.Running = true
				st.ListenAddr = info.listenAddr
				st.PID = info.cmd.Process.Pid
			default:
				// Process is dead, clean up
				m.processes.Delete(inst.Version)
			}
		}

		// Check for system php-fpm socket (only for FPM SAPI)
		if strings.Contains(inst.SAPI, "fpm") {
			sock := m.detectSystemFPMSocket(inst.Version)
			if sock != "" {
				st.SocketPath = sock
				st.Running = true
				st.SystemManaged = true
				if st.ListenAddr == "" {
					st.ListenAddr = sock
				}
			}
		}

		// Count domains using this PHP version (match by short version e.g. "8.3")
		short := inst.Version
		if parts := strings.SplitN(inst.Version, ".", 3); len(parts) >= 2 {
			short = parts[0] + "." + parts[1]
		}
		m.domainMu.RLock()
		for domain, di := range m.domainMap {
			diShort := di.version
			if parts := strings.SplitN(di.version, ".", 3); len(parts) >= 2 {
				diShort = parts[0] + "." + parts[1]
			}
			if diShort == short {
				st.DomainCount++
				st.Domains = append(st.Domains, domain)
			}
		}
		m.domainMu.RUnlock()

		statuses = append(statuses, st)
	}
	return statuses
}

// isProcessRunning checks if a process with the given PID is actually running.
func (m *Manager) isProcessRunning(pid int) bool {
	if pid <= 0 {
		return false
	}
	// Try to find the process - this works on both Unix and Windows
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	// On Unix, signal 0 checks if process exists without sending a real signal
	// On Windows, this may not work, so we just rely on FindProcess success
	if runtime.GOOS != "windows" {
		return p.Signal(syscall.Signal(0)) == nil
	}
	// On Windows, FindProcess succeeding is enough indication the process exists
	return true
}
