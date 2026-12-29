// Per-domain PHP assignment and process lifecycle. Split out of
// manager.go per refactor.md A14: owns assigning PHP versions to domains
// (AssignDomain, RegisterExistingDomain), starting/stopping/restarting
// per-domain php-cgi subprocesses (StartDomain, StopDomain, RestartDomain)
// with crash-backoff auto-restart, per-domain php.ini overrides
// (SetDomainConfig, GetDomainConfig, buildDomainINI), and the domain
// lookup helpers used by the request hot path (RunningAddrForDomain).
package phpmanager

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/uwaserver/uwas/internal/rlimit"
)

// AssignDomain assigns a PHP version to a domain.
// AssignDomainWithRoot assigns PHP to a domain with a known web root for open_basedir.
func (m *Manager) AssignDomainWithRoot(domain, version, webRoot string) (*DomainPHP, error) {
	dp, err := m.AssignDomain(domain, version)
	if err != nil {
		return dp, err
	}
	m.domainMu.Lock()
	if inst, ok := m.domainMap[domain]; ok {
		inst.webRoot = webRoot
	}
	m.domainMu.Unlock()
	if webRoot != "" && (strings.HasPrefix(dp.ListenAddr, "unix:") || strings.HasPrefix(dp.ListenAddr, "/")) {
		m.ensureFPMDomainTmp(domain, webRoot)
	}
	return dp, nil
}

// ensureFPMDomainTmp creates <webRoot>/.tmp for a domain served by the system
// php-fpm, owned by the pool's account. The FastCGI handler points
// upload_tmp_dir there (the only temp directory open_basedir allows); without
// it every upload failed with "Missing a temporary folder" (#132).
// UWAS-managed workers create it themselves when they start.
func (m *Manager) ensureFPMDomainTmp(domain, webRoot string) {
	dir := filepath.Join(webRoot, ".tmp")
	if err := requirePlainDir(dir); err != nil {
		m.logger.Warn("domain temp directory not usable; PHP uploads may fail", "domain", domain, "error", err)
		return
	}
	if _, err := os.Lstat(dir); err == nil {
		return
	}
	if err := os.MkdirAll(dir, 0o770); err != nil {
		m.logger.Warn("could not create the domain temp directory; PHP uploads may fail", "domain", domain, "dir", dir, "error", err)
		return
	}
	if id, err := workerIdentityFor(); err == nil && id != nil {
		if err := osChownHook(dir, id.uid, id.gid); err != nil {
			m.logger.Warn("could not give the domain temp directory to the php-fpm account", "domain", domain, "dir", dir, "error", err)
		}
	}
}

// RegisterExistingDomain registers a domain that already has a working PHP
// address (from config file). This ensures it appears in GetDomainInstances().
// If overrides is non-nil, they are loaded as the initial per-domain config.
func (m *Manager) RegisterExistingDomain(domain, version, listenAddr, webRoot string, overrides map[string]string) {
	m.domainMu.Lock()
	if _, exists := m.domainMap[domain]; exists {
		m.domainMu.Unlock()
		return // already registered
	}
	co := make(map[string]string, len(overrides))
	for k, v := range overrides {
		co[k] = v
	}
	inst := &domainInstance{
		domain:          domain,
		version:         version,
		listenAddr:      listenAddr,
		webRoot:         webRoot,
		configOverrides: co,
	}
	// For system php-fpm sockets, set sentinel proc so Running reports true.
	systemSocket := strings.HasPrefix(listenAddr, "unix:") || strings.HasPrefix(listenAddr, "/")
	if systemSocket {
		inst.proc = &processInfo{listenAddr: listenAddr}
	}
	m.domainMap[domain] = inst
	m.domainMu.Unlock()
	// A domain on the system php-fpm socket needs its .tmp like one assigned
	// through the panel: the FastCGI handler sends upload_tmp_dir on every
	// request and, without a usable .tmp, points it at a directory that cannot
	// exist. Domains kept in the config file come back through here at boot,
	// so one never assigned through the panel had no .tmp and no uploads.
	// A TCP address may be another container, whose PHP account UWAS does
	// not know, so it is left alone there.
	if systemSocket && webRoot != "" {
		m.ensureFPMDomainTmp(domain, webRoot)
	}
}

// AssignDomain assigns a PHP version to a domain.
// Priority: 1) system php-fpm socket 2) running shared php-fpm 3) per-domain port
func (m *Manager) AssignDomain(domain, version string) (*DomainPHP, error) {
	if domain == "" {
		return nil, fmt.Errorf("domain is required")
	}
	if version == "" {
		return nil, fmt.Errorf("version is required")
	}

	// Verify the version is installed. A version the operator disabled stays
	// listed, and DisableVersion only refuses while domains are attached, so
	// without this check a later assignment lands on it anyway (F23700).
	phpInst, ok := m.findInstall(version)
	if !ok {
		return nil, fmt.Errorf("PHP %s not found", version)
	}
	if phpInst.Disabled {
		return nil, fmt.Errorf("PHP %s is disabled", version)
	}

	m.domainMu.Lock()
	defer m.domainMu.Unlock()

	if _, exists := m.domainMap[domain]; exists {
		return nil, fmt.Errorf("domain %s already has a PHP assignment", domain)
	}

	// Try system php-fpm socket first (best performance, shared workers),
	// unless the domain asked for a worker of its own: per-domain ini
	// settings only reach PHP there (#127).
	addr := ""
	if !m.dedicated[domain] {
		addr = m.detectSystemFPMSocket(version)
	}
	if addr == "" {
		// Fallback to per-domain TCP port (for php-cgi), never one already held
		// by another domain, a shared pool or any other process on the machine.
		var perr error
		if addr, perr = m.pickFreeTCPAddrLocked(); perr != nil {
			return nil, perr
		}
	}

	inst := &domainInstance{
		domain:          domain,
		version:         version,
		listenAddr:      addr,
		configOverrides: make(map[string]string),
		ownWorker:       !strings.HasPrefix(addr, "unix:"),
	}
	m.domainMap[domain] = inst

	m.logger.Info("assigned PHP to domain", "domain", domain, "version", version, "listen", addr)

	return m.domainPHPFromInstance(inst), nil
}

// domainPortFreeFn reports whether nothing listens on the loopback address
// right now. Replaceable in tests.
var domainPortFreeFn = loopbackPortFree

func loopbackPortFree(addr string) bool {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

// pickFreeTCPAddrLocked returns the next 127.0.0.1:port that no other domain
// or shared pool uses and that nothing on the machine listens on. UWAS sends
// every request for a domain (headers, cookies, bodies) to this port, so a
// port another process already holds - another tenant's script, an app, a
// database container - must never be chosen (F43301). Caller holds domainMu.
func (m *Manager) pickFreeTCPAddrLocked() (string, error) {
	inUse := make(map[string]bool, len(m.domainMap))
	for _, other := range m.domainMap {
		inUse[other.listenAddr] = true
	}
	m.processes.Range(func(_, v any) bool {
		if p, ok := v.(*processInfo); ok {
			inUse[p.listenAddr] = true
		}
		return true
	})
	const maxAttempts = 1000
	for i := 0; i < maxAttempts && m.nextPort <= 65535; i++ {
		addr := fmt.Sprintf("127.0.0.1:%d", m.nextPort)
		m.nextPort++
		if !inUse[addr] && domainPortFreeFn(addr) {
			return addr, nil
		}
	}
	return "", fmt.Errorf("no free local port for a PHP pool")
}

// fpmRunDir is where Debian's php-fpm services put their sockets.
var fpmRunDir = "/run/php"

// detectSystemFPMSocket checks if system php-fpm is running and returns its socket path.
func (m *Manager) detectSystemFPMSocket(version string) string {
	// Extract major.minor from version (e.g., "8.3.6" → "8.3")
	parts := strings.SplitN(version, ".", 3)
	shortVer := version
	if len(parts) >= 2 {
		shortVer = parts[0] + "." + parts[1]
	}

	// Check common php-fpm socket paths
	socketPaths := []string{
		fmt.Sprintf("%s/php%s-fpm.sock", fpmRunDir, shortVer),
		fmt.Sprintf("/var/run/php/php%s-fpm.sock", shortVer),
		fpmRunDir + "/php-fpm.sock",
		"/var/run/php-fpm.sock",
		fmt.Sprintf("/tmp/php%s-fpm.sock", shortVer),
	}

	for _, sock := range socketPaths {
		if _, err := osStat(sock); err == nil {
			if m.SocketOfOtherVersion(sock, shortVer) {
				continue
			}
			// Socket exists — verify it's actually listening
			conn, err := netDialTimeout("unix", sock, 2*time.Second)
			if err == nil {
				conn.Close()
				m.logger.Info("detected system php-fpm socket", "version", shortVer, "socket", sock)
				return "unix:" + sock
			}
		}
	}

	return ""
}

// SocketOfOtherVersion reports whether addr is the php-fpm socket of an
// installed PHP branch other than version's. Debian's php-fpm.sock is a link to
// one branch's socket, and was used for every version (F72943).
func (m *Manager) SocketOfOtherVersion(addr, version string) bool {
	addr = strings.TrimPrefix(addr, "unix:")
	if !strings.HasPrefix(addr, "/") {
		return false
	}
	fi, err := osStat(addr)
	if err != nil {
		return false
	}
	branch := shortVersion(version)
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, inst := range m.installations {
		other := shortVersion(inst.Version)
		if other == branch {
			continue
		}
		if ofi, err := osStat(fmt.Sprintf("%s/php%s-fpm.sock", fpmRunDir, other)); err == nil && os.SameFile(fi, ofi) {
			return true
		}
	}
	return false
}

// UnassignDomain removes a PHP assignment for a domain. Stops the process
// if it is running.
func (m *Manager) UnassignDomain(domain string) {
	m.domainMu.Lock()
	inst, exists := m.domainMap[domain]
	if !exists {
		m.domainMu.Unlock()
		return
	}
	delete(m.domainMap, domain)
	// A worker that is already dead (crash backoff, or the monitor gave up)
	// leaves nobody to remove its cgroup: the monitor passed its
	// still-assigned check before this delete and returns without touching it.
	// A live worker is handled by the monitor once it has exited (F23701).
	// The cgroup is keyed by domain name, so it is removed before the lock is
	// released, like the monitor does: afterwards a re-assigned and restarted
	// domain would own the same directory and lose it (F24000).
	if inst.proc == nil && inst.cgroupPath != "" {
		if err := rlimitRemove(domain); err != nil {
			m.logger.Debug("cgroup not removed", "domain", domain, "error", err)
		}
	}
	m.domainMu.Unlock()

	// Stop the process if running.
	if inst.proc != nil && inst.proc.cmd != nil && inst.proc.cmd.Process != nil {
		_ = killProcessGroup(inst.proc.cmd)
	}
	// Clean up temp ini and pool files.
	removeWorkerFiles(inst.tmpINI, inst.tmpPoolConf)

	m.logger.Info("unassigned PHP from domain", "domain", domain)
}

// StartDomain starts the PHP process for the given domain.
// If using a system php-fpm socket, no process is started (already running).
func (m *Manager) StartDomain(domain string) error {
	m.domainMu.Lock()
	inst, exists := m.domainMap[domain]
	if !exists {
		m.domainMu.Unlock()
		return fmt.Errorf("domain %s has no PHP assignment", domain)
	}
	if inst.proc != nil {
		m.domainMu.Unlock()
		return fmt.Errorf("PHP for domain %s is already running", domain)
	}

	// If using system php-fpm socket, no process to start — mark as running
	if strings.HasPrefix(inst.listenAddr, "unix:") || strings.HasPrefix(inst.listenAddr, "/") {
		inst.proc = &processInfo{listenAddr: inst.listenAddr} // no cmd — system managed
		limits := inst.limits
		m.domainMu.Unlock()
		m.logger.Info("using system php-fpm", "domain", domain, "socket", inst.listenAddr)
		logSharedPoolLimits(m, domain, limits)
		return nil
	}

	phpInst, ok := m.findInstall(inst.version)
	if !ok {
		m.domainMu.Unlock()
		return fmt.Errorf("PHP %s not found", inst.version)
	}
	if phpInst.SAPI != "cgi-fcgi" && phpInst.SAPI != "fpm-fcgi" {
		m.domainMu.Unlock()
		return fmt.Errorf("PHP %s binary %s is %s, not cgi-fcgi — install php-cgi or php-fpm", inst.version, phpInst.Binary, phpInst.SAPI)
	}

	// Resolve the account the worker runs as before anything is written for it.
	ident, identErr := workerIdentityFor()
	if identErr != nil {
		m.domainMu.Unlock()
		return identErr
	}

	// The address may have been persisted long ago. If something else listens
	// there now, php-cgi would fail to bind while UWAS kept routing the
	// domain's requests to that other process; move to a free port instead and
	// let the change callback below publish it (F43301).
	if _, _, splitErr := net.SplitHostPort(inst.listenAddr); splitErr == nil && !domainPortFreeFn(inst.listenAddr) {
		moved, perr := m.pickFreeTCPAddrLocked()
		if perr != nil {
			m.domainMu.Unlock()
			return fmt.Errorf("PHP pool address %s for domain %s is held by another process: %w", inst.listenAddr, domain, perr)
		}
		m.logger.Warn("PHP pool address is held by another process; using another port",
			"domain", domain, "was", inst.listenAddr, "now", moved)
		inst.listenAddr = moved
	}

	// php-fpm has no -b: an install whose binary is php-fpm (no php-cgi
	// beside it) gets a master of its own with a generated one-pool config.
	// It used to be started as "php-fpm -b addr", which php-fpm rejects, so
	// such a domain never served PHP.
	fpmMaster := phpInst.SAPI == "fpm-fcgi"

	// Build command args.
	var args []string
	if !fpmMaster {
		args = []string{"-b", inst.listenAddr}
	}

	// Create per-domain temp ini if there are overrides or a base config.
	tmpINI, err := m.buildDomainINIFor(domain, phpInst, inst.configOverrides, !fpmMaster)
	if err != nil {
		m.domainMu.Unlock()
		return fmt.Errorf("build domain ini: %w", err)
	}
	if tmpINI != "" {
		args = append([]string{"-c", tmpINI}, args...)
		inst.tmpINI = tmpINI
	}
	if fpmMaster {
		poolConf, perr := writeDomainFPMPool(domain, inst.listenAddr)
		if perr != nil {
			inst.tmpINI = ""
			m.domainMu.Unlock()
			removeWorkerFiles(tmpINI)
			return fmt.Errorf("php-fpm pool for domain %s: %w", domain, perr)
		}
		inst.tmpPoolConf = poolConf
		args = append(args, "--fpm-config", poolConf, "--nodaemonize")
	}

	cmd := m.execCommand(phpInst.Binary, args...)
	// Tenant PHP must not run as UWAS's own (root) identity (F42700). A
	// php-fpm master drops its workers to the pool's user itself (and must
	// stay root to do it), the way the shared daemon does.
	if !fpmMaster {
		applyWorkerIdentity(cmd, ident)
	}
	// Spawn worker children for parallel request handling
	cmd.Env = phpWorkerEnv(
		"PHP_FCGI_CHILDREN=8",
		"PHP_FCGI_MAX_REQUESTS=500",
	)
	cmd.Stdout = m.logger.Writer(4) // slog.LevelInfo
	cmd.Stderr = m.logger.Writer(8) // slog.LevelError
	// The workers share the master's output pipes: do not let Wait block on
	// them once the master is gone, and kill them with the master (F15101).
	setProcessGroup(cmd)
	cmd.WaitDelay = workerPipeWaitDelay

	if err := cmd.Start(); err != nil {
		poolConf := inst.tmpPoolConf
		inst.tmpINI, inst.tmpPoolConf = "", ""
		m.domainMu.Unlock()
		removeWorkerFiles(tmpINI, poolConf)
		return fmt.Errorf("start php-cgi for domain %s: %w", domain, err)
	}

	inst.proc = &processInfo{
		cmd:        cmd,
		listenAddr: inst.listenAddr,
	}
	// Also for a domain registered on an external address: a reload moved it
	// back there, away from this worker (F72995).
	inst.ownWorker = true

	// Place the worker in the domain's cgroup. domain.resources was dead
	// configuration: internal/rlimit implemented it in full and nothing
	// imported the package, so cpu_percent / memory_mb / pid_max were
	// defaulted, merged, echoed back by the API and never enforced.
	//
	// A failure here does not stop the domain: a host without cgroup v2, or
	// UWAS running unprivileged, must still serve PHP. It is logged at error
	// level because the operator asked for a limit and is not getting it.
	inst.cgroupPath = ""
	if cgPath, cgErr := rlimitApply(domain, inst.limits); cgErr != nil {
		m.logger.Error("resource limits could not be applied; PHP runs unlimited",
			"domain", domain, "error", cgErr)
	} else if cgPath != "" {
		if cgErr := rlimitAssignPID(cgPath, cmd.Process.Pid); cgErr != nil {
			m.logger.Error("PHP worker could not be moved into its cgroup; it runs unlimited",
				"domain", domain, "pid", cmd.Process.Pid, "error", cgErr)
		} else {
			inst.cgroupPath = cgPath
			m.logger.Info("resource limits applied", "domain", domain, "cgroup", cgPath,
				"cpu_percent", inst.limits.CPUPercent, "memory_mb", inst.limits.MemoryMB,
				"pid_max", inst.limits.PIDMax)
		}
	}

	// Capture callback before releasing lock.
	changeFn := m.onDomainChange
	listenAddr := inst.listenAddr
	workerCgroup, removeCgroup := inst.cgroupPath, rlimitRemove
	m.domainMu.Unlock()

	m.logger.Info("started PHP-CGI for domain", "domain", domain, "version", inst.version,
		"listen", listenAddr, "pid", cmd.Process.Pid)

	// Notify domain change so the running config is updated. The callback runs
	// without domainMu and may wait (the server's takes configMu), so a later
	// restart that moved the domain to another port can publish first; this
	// stale address then landed last and the config routed the domain to a
	// port its worker had left. Republish until the published address is the
	// current one (F70200). No lock is held across the callback: it can
	// re-enter StartDomain through the server's domain-change hook.
	for changeFn != nil {
		changeFn(domain, listenAddr)
		m.domainMu.RLock()
		cur, ok := m.domainMap[domain]
		curAddr := ""
		if ok {
			curAddr = cur.listenAddr
		}
		m.domainMu.RUnlock()
		if !ok || curAddr == listenAddr {
			break
		}
		listenAddr = curAddr
	}

	// Reap the process in the background and auto-restart on crash.
	m.logger.SafeGo("php.monitor."+domain, func() {
		waitErr := cmd.Wait()
		// The master is gone; its workers are of no use without it and would
		// keep the listen address busy for the restart (F15101).
		_ = killProcessGroup(cmd)
		const (
			maxRapidRestarts = 5
			restartWindow    = 60 * time.Second
			baseBackoff      = 500 * time.Millisecond
			maxBackoff       = 30 * time.Second
		)
		m.domainMu.Lock()
		di, stillAssigned := m.domainMap[domain]
		// nil di is possible if the domain was removed from the map while this
		// goroutine was blocked on cmd.Wait() (e.g. UnassignDomain racing).
		shouldRestart := stillAssigned && di != nil && di.proc != nil && di.proc.cmd == cmd
		var backoff time.Duration
		var restartGen int
		// Capture the crash callback under the lock, the same way StartDomain
		// captures onDomainChange before releasing it. Reading m.onCrash after
		// Unlock — as this monitor used to — races with SetOnCrash, which writes
		// that field under domainMu.
		crashFn := m.onCrash
		giveUp := false
		// StopDomain and UnassignDomain kill the worker without touching its
		// cgroup: the worker has exited here, which is the first moment rmdir
		// can succeed (F11800). The cgroup is keyed by domain name, so it is
		// removed under domainMu and only while no newer worker lives in it
		// (F72940). A crashed worker's cgroup is kept for the restart.
		if workerCgroup != "" && !shouldRestart && (di == nil || di.proc == nil) {
			if err := removeCgroup(domain); err != nil {
				m.logger.Debug("cgroup not removed", "domain", domain, "error", err)
			}
		}
		if shouldRestart {
			restartGen = di.stopGen
			di.proc = nil
			removeWorkerFiles(di.tmpINI, di.tmpPoolConf)
			di.tmpINI, di.tmpPoolConf = "", ""
			// Reset the counter if the last restart was long enough ago, so a
			// stable process that crashes once weeks later isn't penalized.
			now := time.Now()
			if now.Sub(di.lastRestart) > restartWindow {
				di.restartCount = 0
			}
			di.restartCount++
			di.lastRestart = now
			if di.restartCount > maxRapidRestarts {
				giveUp = true
			} else {
				// Exponential backoff: 0.5s, 1s, 2s, 4s, 8s (capped).
				backoff = baseBackoff << (di.restartCount - 1)
				if backoff > maxBackoff {
					backoff = maxBackoff
				}
			}
		}
		m.domainMu.Unlock()

		if waitErr != nil {
			m.logger.Warn("PHP-CGI for domain exited", "domain", domain, "error", waitErr)
		} else {
			m.logger.Info("PHP-CGI for domain exited normally", "domain", domain)
		}

		// Auto-restart only when this goroutine still owns the active process
		// (prevents restart after intentional StopDomain/StopAll).
		if shouldRestart {
			if waitErr != nil && crashFn != nil {
				crashFn(domain)
			}
			if giveUp {
				m.logger.Error("PHP-CGI crash-looping, giving up auto-restart",
					"domain", domain, "restarts", maxRapidRestarts)
				return
			}
			// A restart that cannot start the worker (a fork failure, a binary
			// being replaced by a package upgrade) counts as another crash and
			// is retried with the same backoff and limit; it used to end
			// supervision and left the site without PHP (F72991).
			for {
				time.Sleep(backoff)
				// A StopDomain/StopAll during the backoff sleep bumps stopGen (or
				// removes the assignment). Re-check before restarting so an
				// operator's stop isn't undone by the pending auto-restart. A
				// worker somebody started meanwhile has its own monitor.
				m.domainMu.Lock()
				cur, ok := m.domainMap[domain]
				canceled := !ok || cur != di || cur.stopGen != restartGen || cur.proc != nil
				m.domainMu.Unlock()
				if canceled {
					m.logger.Info("PHP-CGI auto-restart canceled by stop or start", "domain", domain)
					return
				}
				err := m.StartDomain(domain)
				if err == nil {
					m.logger.Info("PHP-CGI auto-restarted", "domain", domain)
					return
				}
				m.logger.Error("PHP-CGI auto-restart failed", "domain", domain, "error", err)
				m.domainMu.Lock()
				di.restartCount++
				di.lastRestart = time.Now()
				giveUp = di.restartCount > maxRapidRestarts
				backoff = min(baseBackoff<<(di.restartCount-1), maxBackoff)
				m.domainMu.Unlock()
				if giveUp {
					m.logger.Error("PHP-CGI cannot be started, giving up auto-restart",
						"domain", domain, "restarts", maxRapidRestarts)
					return
				}
			}
		}
	})

	return nil
}

// StopDomain stops the PHP-CGI process for the given domain.
func (m *Manager) StopDomain(domain string) error {
	m.domainMu.Lock()
	inst, exists := m.domainMap[domain]
	if !exists {
		m.domainMu.Unlock()
		return fmt.Errorf("domain %s has no PHP assignment", domain)
	}
	// Record the stop intent before the proc==nil early return: during a crash
	// backoff inst.proc is already nil, but the monitor is sleeping and about
	// to restart — bumping stopGen cancels that pending restart.
	inst.stopGen++
	if inst.proc == nil {
		m.domainMu.Unlock()
		return fmt.Errorf("PHP for domain %s is not running", domain)
	}

	proc := inst.proc
	inst.proc = nil
	tmpINI, poolConf := inst.tmpINI, inst.tmpPoolConf
	inst.tmpINI, inst.tmpPoolConf = "", ""
	inst.cgroupPath = "" // the monitor removes the cgroup once the worker is gone (F72940)
	m.domainMu.Unlock()

	// System FPM socket: no process to kill (managed by systemd)
	if proc.cmd == nil || proc.cmd.Process == nil {
		m.logger.Info("detached from system php-fpm", "domain", domain)
		return nil
	}
	if err := killProcessGroup(proc.cmd); err != nil {
		return fmt.Errorf("kill php-cgi for domain %s: %w", domain, err)
	}

	removeWorkerFiles(tmpINI, poolConf)

	m.logger.Info("stopped PHP-CGI for domain", "domain", domain)
	return nil
}

// RestartDomain gracefully restarts the per-domain PHP process so that
// updated config overrides take effect.
func (m *Manager) RestartDomain(domain string) error {
	m.domainMu.RLock()
	inst, exists := m.domainMap[domain]
	if !exists {
		m.domainMu.RUnlock()
		return fmt.Errorf("domain %s has no PHP assignment", domain)
	}
	if inst.proc == nil {
		m.domainMu.RUnlock()
		return fmt.Errorf("PHP for domain %s is not running", domain)
	}
	m.domainMu.RUnlock()

	if err := m.StopDomain(domain); err != nil {
		return fmt.Errorf("restart domain: stop failed: %w", err)
	}
	if err := m.StartDomain(domain); err != nil {
		return fmt.Errorf("restart domain: start failed: %w", err)
	}
	m.logger.Info("restarted PHP for domain", "domain", domain)
	return nil
}

// openBasedirDir returns dir with a trailing separator so the open_basedir
// entry names that directory and not every path that merely starts with it.
func openBasedirDir(dir string) string {
	if strings.HasSuffix(dir, "/") || strings.HasSuffix(dir, string(os.PathSeparator)) {
		return dir
	}
	return dir + string(os.PathSeparator)
}

// baseSessionGCDisabled reports whether the base php.ini (last assignment
// wins) sets session.gc_probability to 0.
func baseSessionGCDisabled(base []byte) bool {
	disabled := false
	for _, line := range strings.Split(string(base), "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(k) != "session.gc_probability" {
			continue
		}
		v = strings.TrimSpace(v)
		if i := strings.IndexAny(v, ";#"); i >= 0 {
			v = strings.TrimSpace(v[:i])
		}
		v = strings.Trim(v, `"'`)
		n, err := strconv.Atoi(v)
		disabled = err == nil && n == 0
	}
	return disabled
}

// zeroWhenEmpty lists directives PHP reads as 0 when their value is empty.
// Clearing one takes the domain's override away instead (F73753).
var zeroWhenEmpty = map[string]bool{
	"memory_limit":        true,
	"max_execution_time":  true,
	"max_input_time":      true,
	"max_input_vars":      true,
	"max_file_uploads":    true,
	"upload_max_filesize": true,
	"post_max_size":       true,
	"display_errors":      true,
	"opcache.enable":      true,
}

// Blocked PHP directives — these cannot be overridden per-domain for security.
var blockedPHPDirectives = map[string]bool{
	"open_basedir":                    true, // managed by UWAS (chroot)
	"disable_functions":               true, // security critical
	"disable_classes":                 true,
	"allow_url_include":               true, // RCE risk
	"allow_url_fopen":                 true, // SSRF risk when changed carelessly
	"safe_mode":                       true, // deprecated but dangerous
	"enable_dl":                       true, // load arbitrary extensions
	"suhosin.executor.func.blacklist": true,
	"auto_prepend_file":               true, // code injection
	"auto_append_file":                true,
	"sendmail_path":                   true, // command injection
	"mail.force_extra_parameters":     true,
	"extension_dir":                   true,
	"extension":                       true,
	"zend_extension":                  true,
	"doc_root":                        true, // path override
	"user_dir":                        true,
	"cgi.force_redirect":              true,
	"cgi.redirect_status_env":         true,
	// Isolation paths UWAS enforces per domain: an override emitted after the
	// enforced block would win and point them at another domain's directory.
	"upload_tmp_dir":    true,
	"session.save_path": true,
	"sys_temp_dir":      true,
	// Paths PHP opens at startup without an open_basedir check, so they would
	// let one domain write (or run) files inside another domain's web root.
	"error_log":             true,
	"mail.log":              true,
	"opcache.preload":       true,
	"opcache.preload_user":  true,
	"opcache.file_cache":    true,
	"opcache.error_log":     true,
	"opcache.lockfile_path": true,
	// FFI calls C functions directly, outside disable_functions and
	// open_basedir — the same capability enable_dl/extension grant.
	"ffi.enable": true,
	// Same native-code reach from the same PHP_INI_SYSTEM scope: with the
	// default ffi.enable=preload a preloaded header gives scripts FFI, and
	// SQLite3::loadExtension() loads shared objects from this directory.
	"ffi.preload":           true,
	"sqlite3.extension_dir": true,
}

// Sentinels the admin API maps to 400 and 404 instead of one catch-all status.
var (
	// ErrInvalidDirective: the directive name or value is malformed or blocked.
	ErrInvalidDirective = errors.New("invalid php.ini directive")
	// ErrDomainNotAssigned: the domain has no PHP assignment.
	ErrDomainNotAssigned = errors.New("domain has no PHP assignment")
	// ErrVersionNotFound: the PHP version is not installed.
	ErrVersionNotFound = errors.New("PHP version not found")
)

// validPHPINIDirective reports whether key is a syntactically valid php.ini
// directive name (letters, digits, '.', '_', '-'). Rejecting anything else —
// notably newlines — stops a crafted key from slipping past the exact-match
// blocklist below and injecting an extra ini directive.
func validPHPINIDirective(key string) bool {
	if key == "" {
		return false
	}
	for _, r := range key {
		switch {
		case r == '.' || r == '_' || r == '-':
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		default:
			return false
		}
	}
	return true
}

// INIOverrideAllowed reports whether an ini override passes the checks
// SetDomainConfig applies. Other channels that hand tenant-chosen directives
// to PHP (.htaccess php_value/php_flag) use it, so a directive blocked here
// cannot reach PHP another way.
func INIOverrideAllowed(key, value string) bool {
	return validPHPINIDirective(key) && phpINIValueSafe(value) && !blockedPHPDirectives[strings.ToLower(key)]
}

// phpINIValueSafe rejects values containing newlines or other control
// characters. Without this, an override value such as
// "128M\ndisable_functions =\nopen_basedir = /" injects fresh ini lines that
// (by PHP's last-value-wins semantics) clear the UWAS sandbox → RCE.
func phpINIValueSafe(value string) bool {
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// Indirection over internal/rlimit so the wiring can be tested without a
// cgroup v2 host. internal/rlimit has its own kernel-level tests.
var (
	rlimitApply     = rlimit.Apply
	rlimitAssignPID = rlimit.AssignPID
	rlimitRemove    = rlimit.Remove
)

// SetDomainLimits records the resource limits for a domain. They take effect
// the next time the domain's PHP worker starts, because a cgroup has to exist
// before a process can be moved into it.
//
// Returns false if the domain has no PHP assignment.
func (m *Manager) SetDomainLimits(domain string, limits rlimit.Limits) bool {
	m.domainMu.Lock()
	defer m.domainMu.Unlock()

	inst, ok := m.domainMap[domain]
	if !ok {
		return false
	}
	inst.limits = limits
	return true
}

// UpdateDomainLimits records new limits for a domain and, when its worker is
// already running, applies them to that worker now. SetDomainLimits only
// records them for the next start, which is right when a domain is assigned
// but wrong for a change made while it runs: lowering memory_mb to contain a
// tenant did nothing until the worker happened to restart (F16301).
//
// changed reports whether the limits differ from the recorded ones.
// restartNeeded is true when they cannot reach the running worker: it runs
// outside any cgroup (none existed, so a process cannot be moved in after the
// workers it already forked), or the cgroup could not be rewritten. The caller
// decides whether to restart the domain. A domain on the shared system php-fpm
// pool never needs one: no restart puts that pool in a per-domain cgroup, so
// the limits are reported as not enforced instead (F69900).
func (m *Manager) UpdateDomainLimits(domain string, limits rlimit.Limits) (changed, restartNeeded bool) {
	m.domainMu.Lock()
	defer m.domainMu.Unlock()

	inst, ok := m.domainMap[domain]
	if !ok || inst.limits == limits {
		return false, false
	}
	inst.limits = limits

	if inst.proc == nil {
		return true, false // takes effect when the worker starts
	}
	if inst.proc.cmd == nil {
		// The shared system php-fpm pool serves this domain; a restart
		// cannot put it in a per-domain cgroup (F69900).
		logSharedPoolLimits(m, domain, limits)
		return true, false
	}
	if inst.cgroupPath == "" {
		return true, limits.CPUPercent > 0 || limits.MemoryMB > 0 || limits.PIDMax > 0
	}
	// Apply rewrites the cgroup's caps in place, and lifts the ones a zero
	// value means "unlimited" for, so it is safe on a live cgroup.
	if _, err := rlimitApply(domain, limits); err != nil {
		m.logger.Error("resource limits could not be updated on the running worker; the old caps stay until it restarts",
			"domain", domain, "error", err)
		return true, true
	}
	m.logger.Info("resource limits updated on the running worker", "domain", domain,
		"cpu_percent", limits.CPUPercent, "memory_mb", limits.MemoryMB, "pid_max", limits.PIDMax)
	return true, false
}

// logSharedPoolLimits reports limits that cannot be enforced because the
// domain is served by the shared system php-fpm pool, which UWAS does not
// start and which serves other domains too. Like a cgroup failure it is an
// error: the operator asked for a limit and is not getting it — these were
// recorded, echoed back and silently never applied (F69900).
func logSharedPoolLimits(m *Manager, domain string, limits rlimit.Limits) {
	if limits.CPUPercent <= 0 && limits.MemoryMB <= 0 && limits.PIDMax <= 0 {
		return
	}
	m.logger.Error("resource limits cannot be applied to the shared system php-fpm pool; PHP runs unlimited",
		"domain", domain, "cpu_percent", limits.CPUPercent, "memory_mb", limits.MemoryMB, "pid_max", limits.PIDMax)
}

// DomainLimits reports the limits recorded for a domain.
func (m *Manager) DomainLimits(domain string) (rlimit.Limits, bool) {
	m.domainMu.RLock()
	defer m.domainMu.RUnlock()

	inst, ok := m.domainMap[domain]
	if !ok {
		return rlimit.Limits{}, false
	}
	return inst.limits, true
}

// SetDomainConfig sets a per-domain php.ini override with security validation.
func (m *Manager) SetDomainConfig(domain, key, value string) error {
	if key == "" {
		return fmt.Errorf("%w: key is required", ErrInvalidDirective)
	}
	if !validPHPINIDirective(key) {
		return fmt.Errorf("%w: invalid directive name %q — only letters, digits, '.', '_' and '-' are allowed", ErrInvalidDirective, key)
	}
	if !phpINIValueSafe(value) {
		return fmt.Errorf("%w: invalid value for %q — newlines and control characters are not allowed", ErrInvalidDirective, key)
	}

	// Security: block dangerous directives
	if blockedPHPDirectives[key] {
		return fmt.Errorf("%w: directive %q is blocked for security — can only be set in global php.ini", ErrInvalidDirective, key)
	}

	m.domainMu.Lock()
	defer m.domainMu.Unlock()

	inst, exists := m.domainMap[domain]
	if !exists {
		return fmt.Errorf("%w: domain %s has no PHP assignment", ErrDomainNotAssigned, domain)
	}

	if value == "" && zeroWhenEmpty[key] {
		delete(inst.configOverrides, key)
		m.logger.Info("removed domain PHP config", "domain", domain, "key", key)
		return nil
	}
	inst.configOverrides[key] = value
	m.logger.Info("set domain PHP config", "domain", domain, "key", key, "value", value)
	return nil
}

// GetDomainConfig returns the per-domain php.ini overrides.
func (m *Manager) GetDomainConfig(domain string) map[string]string {
	m.domainMu.RLock()
	defer m.domainMu.RUnlock()

	inst, exists := m.domainMap[domain]
	if !exists {
		return nil
	}

	out := make(map[string]string, len(inst.configOverrides))
	for k, v := range inst.configOverrides {
		out[k] = v
	}
	return out
}

// RunningAddrForDomain returns the listen address of the running PHP-FPM
// instance assigned to the given domain, or "" when no such instance is
// running. Single map probe, used by the request hot path instead of
// scanning all instances on every PHP request (was P6).
func (m *Manager) RunningAddrForDomain(domain string) string {
	m.domainMu.RLock()
	defer m.domainMu.RUnlock()
	inst, ok := m.domainMap[domain]
	if !ok {
		return ""
	}
	// Same liveness rules as domainPHPFromInstance.
	if inst.proc != nil {
		if inst.proc.cmd != nil && inst.proc.cmd.Process != nil {
			return inst.listenAddr
		}
		if strings.HasPrefix(inst.listenAddr, "unix:") || strings.HasPrefix(inst.listenAddr, "/") {
			return inst.listenAddr
		}
		return ""
	}
	// System-managed (no proc) on a unix socket / abs path: still serving.
	if strings.HasPrefix(inst.listenAddr, "unix:") || strings.HasPrefix(inst.listenAddr, "/") {
		return inst.listenAddr
	}
	return ""
}

// GetDomainInstances returns all per-domain PHP assignments.
func (m *Manager) GetDomainInstances() []DomainPHP {
	m.domainMu.RLock()
	defer m.domainMu.RUnlock()

	result := make([]DomainPHP, 0, len(m.domainMap))
	for _, inst := range m.domainMap {
		result = append(result, *m.domainPHPFromInstance(inst))
	}

	// Sort by domain for deterministic output.
	sort.Slice(result, func(i, j int) bool {
		return result[i].Domain < result[j].Domain
	})

	return result
}

// AutoStartAll starts PHP-CGI processes for all assigned domains.
// It is intended to be called on server startup.
func (m *Manager) AutoStartAll() error {
	m.domainMu.RLock()
	domains := make([]string, 0, len(m.domainMap))
	for domain := range m.domainMap {
		domains = append(domains, domain)
	}
	m.domainMu.RUnlock()

	var errs []string
	for _, domain := range domains {
		if err := m.StartDomain(domain); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", domain, err))
			m.logger.Warn("failed to auto-start PHP for domain", "domain", domain, "error", err)
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("auto-start errors: %s", strings.Join(errs, "; "))
	}
	return nil
}

// buildDomainINI creates a temporary php.ini that includes the base config
// and adds per-domain overrides. Returns the path to the temp file, or ""
// if no customization is needed.
func (m *Manager) buildDomainINI(domain string, inst PHPInstall, overrides map[string]string) (string, error) {
	return m.buildDomainINIFor(domain, inst, overrides, true)
}

// buildDomainINIFor is buildDomainINI; workerReads says the file is read by
// a process running as the web account (php-cgi), which then gets it. A
// php-fpm master reads it as root: there the file stays UWAS's, or PHP run
// by any site as the web account could write extension= into a file root
// loads at the next start.
func (m *Manager) buildDomainINIFor(domain string, inst PHPInstall, overrides map[string]string, workerReads bool) (string, error) {
	// Caller holds m.domainMu; tracked domains must always receive the sandbox INI (F72707).
	if inst.ConfigFile == "" && len(overrides) == 0 && m.domainMap[domain] == nil {
		return "", nil
	}

	ident, err := workerIdentityFor()
	if err != nil {
		return "", err
	}

	tmpFile, err := osCreateTempHook("", fmt.Sprintf("uwas-php-%s-*.ini", domain))
	if err != nil {
		return "", err
	}
	if ident != nil && workerReads {
		// The worker reads this file after dropping to the web account. A file
		// it cannot read is skipped with a warning and PHP starts with its
		// defaults, without the sandbox directives, so failing here is the
		// only safe outcome (F42700).
		if err := osChownHook(tmpFile.Name(), ident.uid, ident.gid); err != nil {
			tmpFile.Close()
			os.Remove(tmpFile.Name())
			return "", fmt.Errorf("give the PHP worker account its ini file: %w", err)
		}
	}

	var lines []string
	var baseData []byte

	// Include base php.ini if available.
	if inst.ConfigFile != "" {
		// On Windows, use forward slashes or escape backslashes in the include path.
		cfgpath := strings.ReplaceAll(inst.ConfigFile, `\`, `/`)
		lines = append(lines, fmt.Sprintf("; Per-domain PHP config for %s", domain))
		lines = append(lines, fmt.Sprintf("; Base config: %s", cfgpath))
		lines = append(lines, "")

		// Read base config and include its contents directly, because
		// PHP's include directive is not available in all builds.
		var readErr error
		baseData, readErr = os.ReadFile(inst.ConfigFile)
		if readErr == nil {
			// A base file may end in a [HOST=]/[PATH=] section, which would
			// scope the sandbox below to that host/path; an ordinary header
			// ends it (F72939).
			lines = append(lines, string(baseData), "", "[PHP]")
		}
	}

	// Security: enforce open_basedir per domain (chroot PHP to web root + tmp).
	// NOTE: Caller must hold domainMu (or not depend on lock) since buildDomainINI
	// is invoked from StartDomain which already holds domainMu.Lock().
	domainInst := m.domainMap[domain]
	if domainInst != nil {
		// Security: UWAS enforced — domain isolation
		lines = append(lines, "; Security: UWAS enforced — domain isolation")
		// Note: curl_multi_exec is needed by WordPress HTTP API.
		// proc_open is needed by WordPress/Composer for updates.
		// parse_ini_file is needed by some plugins for reading configs.
		lines = append(lines, "disable_functions = exec,passthru,shell_exec,system,popen,pcntl_exec")
		lines = append(lines, "allow_url_include = Off")
		lines = append(lines, "expose_php = Off")
		// Security: never render PHP errors to visitors (path/info disclosure);
		// errors still go to the log via log_errors.
		lines = append(lines, "display_errors = Off")
		lines = append(lines, "error_reporting = E_ALL")
		lines = append(lines, "log_errors = On")
		// UWAS handles compression — disable PHP's to prevent double-compress
		lines = append(lines, "zlib.output_compression = Off")
		lines = append(lines, "output_handler = ")

		// open_basedir: restrict PHP to domain's web root + tmp
		if domainInst.webRoot != "" {
			// Per-domain tmp directory for session/upload isolation
			domainTmp := filepath.Join(domainInst.webRoot, ".tmp")
			// Sessions move here from wherever the base php.ini kept them
			// (PHP's default is the shared system temp directory). Everyone
			// logged in to this site is signed out once, on the restart that
			// first applies it — say so rather than leaving the operator to
			// discover it from support tickets.
			if _, err := os.Stat(domainTmp); os.IsNotExist(err) {
				m.logger.Info("isolating PHP sessions and uploads for this domain; existing sessions elsewhere will not be visible and users will be signed out once",
					"domain", domain, "dir", domainTmp)
			}
			mkErr := requirePlainDir(domainTmp)
			if mkErr == nil {
				mkErr = os.MkdirAll(domainTmp, 0770)
			}
			if mkErr == nil && ident != nil {
				// Created by UWAS (root); the worker has to be able to write
				// sessions and uploads here after it drops privileges.
				if err := osChownHook(domainTmp, ident.uid, ident.gid); err != nil {
					m.logger.Error("per-domain session directory could not be given to the PHP worker account; PHP sessions and uploads will fail for this domain",
						"domain", domain, "dir", domainTmp, "error", err)
				}
			}
			if err := mkErr; err != nil {
				// Without a writable directory PHP cannot write sessions at
				// all, which is worse than sharing one — the ini below points
				// session.save_path at it regardless, so this must be loud.
				m.logger.Error("per-domain session directory could not be created; PHP sessions will fail for this domain",
					"domain", domain, "dir", domainTmp, "error", err)
			}
			// open_basedir paths:
			// - domain web root (site files)
			// - domain .tmp (sessions, uploads, temp)
			// - /usr/share/php, /usr/share/pear (PHP libraries)
			// - /etc/ssl/certs, /usr/share/ca-certificates (HTTPS/curl)
			// - /usr/share/zoneinfo (timezone data)
			// - /dev/urandom (random for sessions/tokens)
			// Every directory entry ends with a separator: open_basedir
			// entries are string prefixes, so "/var/www/example.com" would
			// also admit the sibling tenant "/var/www/example.com.au" (F11500).
			// /dev/urandom is a file and stays as is.
			lines = append(lines, fmt.Sprintf("open_basedir = %s",
				strings.Join([]string{
					openBasedirDir(domainInst.webRoot), openBasedirDir(domainTmp),
					"/usr/share/php/", "/usr/share/pear/", "/etc/php/", "/etc/ssl/certs/",
					"/usr/share/ca-certificates/", "/usr/share/zoneinfo/", "/usr/lib/php/",
					"/dev/urandom", "/tmp/",
				}, ":")))
			lines = append(lines, fmt.Sprintf("upload_tmp_dir = %s", domainTmp))
			lines = append(lines, fmt.Sprintf("session.save_path = %s", domainTmp))
			lines = append(lines, fmt.Sprintf("sys_temp_dir = %s", domainTmp))
			// Sessions now live in domainTmp, which nothing else cleans. A
			// base php.ini that turns PHP's own session GC off (Debian and
			// Ubuntu ship session.gc_probability = 0 and rely on a cron job
			// that only sweeps the system directory) would let them pile up
			// forever (F11501). Re-enable it for that case only, so an
			// operator's own gc tuning is left alone.
			if baseSessionGCDisabled(baseData) {
				lines = append(lines, "session.gc_probability = 1")
				lines = append(lines, "session.gc_divisor = 1000")
			}
		}
		lines = append(lines, "")

		// Performance: sane defaults (overridable via per-domain config)
		lines = append(lines, "; Performance: UWAS defaults")
		lines = append(lines, "realpath_cache_size = 4096K")
		lines = append(lines, "realpath_cache_ttl = 600")
		lines = append(lines, "opcache.enable = 1")
		lines = append(lines, "opcache.memory_consumption = 128")
		lines = append(lines, "opcache.max_accelerated_files = 10000")
		lines = append(lines, "opcache.revalidate_freq = 2")
		lines = append(lines, "opcache.validate_timestamps = 1")
		lines = append(lines, "")
	}

	// Add overrides.
	if len(overrides) > 0 {
		lines = append(lines, "; Per-domain overrides")
		// Sort keys for deterministic output.
		keys := make([]string, 0, len(overrides))
		for k := range overrides {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := overrides[k]
			// Defense-in-depth: never emit an override that could inject extra
			// ini directives, even if it reached the map by another path
			// (legacy persisted YAML, direct map mutation, etc.).
			//
			// The security blocklist must be re-checked here, not only at the
			// API boundary (SetDomainConfig). RegisterExistingDomain seeds
			// configOverrides straight from d.PHP.ConfigOverrides in uwas.yaml
			// without that check, and these lines are emitted AFTER the
			// enforced sandbox below. PHP ini is last-value-wins, so an
			// emitted "open_basedir = /" or "disable_functions =" silently
			// defeats the chroot and the function blocklist.
			if blockedPHPDirectives[k] {
				m.logger.Warn("skipping blocked per-domain PHP override", "domain", domain, "key", k)
				continue
			}
			if !validPHPINIDirective(k) || !phpINIValueSafe(v) {
				m.logger.Warn("skipping unsafe per-domain PHP override", "domain", domain, "key", k)
				continue
			}
			lines = append(lines, fmt.Sprintf("%s = %s", k, v))
		}
	}

	content := strings.Join(lines, "\n") + "\n"
	if _, err := tmpFile.WriteString(content); err != nil {
		tmpFile.Close()
		os.Remove(tmpFile.Name())
		return "", err
	}
	if err := tmpFile.Close(); err != nil {
		os.Remove(tmpFile.Name())
		return "", err
	}

	return tmpFile.Name(), nil
}

// domainPHPFromInstance converts internal state to the public DomainPHP type.
func (m *Manager) domainPHPFromInstance(inst *domainInstance) *DomainPHP {
	dp := &DomainPHP{
		Domain:          inst.domain,
		Version:         inst.version,
		ListenAddr:      inst.listenAddr,
		ConfigOverrides: make(map[string]string, len(inst.configOverrides)),
	}
	for k, v := range inst.configOverrides {
		dp.ConfigOverrides[k] = v
	}
	dp.Dedicated = inst.ownWorker
	dp.DedicatedRequested = m.dedicated[inst.domain]
	if inst.proc != nil {
		if inst.proc.cmd != nil && inst.proc.cmd.Process != nil {
			dp.Running = true
			dp.PID = inst.proc.cmd.Process.Pid
		} else if strings.HasPrefix(inst.listenAddr, "unix:") || strings.HasPrefix(inst.listenAddr, "/") {
			dp.Running = true
			dp.PID = -1 // system-managed
		}
	} else if strings.HasPrefix(inst.listenAddr, "unix:") || strings.HasPrefix(inst.listenAddr, "/") {
		// System php-fpm registered without proc — still running via system service
		dp.Running = true
		dp.PID = -1
	}
	return dp
}

// writeDomainFPMPool writes the php-fpm config of a domain's own master: one
// pool listening on addr, spawning workers on demand so an idle site costs
// only its master. When UWAS is root the workers run as the web account
// (fpmPoolUser), as in the shared daemon.
func writeDomainFPMPool(domain, addr string) (string, error) {
	if !validListenAddr(addr) {
		return "", fmt.Errorf("invalid listen address %q", addr)
	}
	identity := ""
	if u, ok := fpmPoolUser(); ok {
		identity = fmt.Sprintf("user = %s\ngroup = %s\n", u, u)
	}
	// stderr is logged at error level: keep php-fpm's start-up notices out.
	conf := fmt.Sprintf(`[global]
error_log = /dev/stderr
log_level = warning
daemonize = no

[uwas]
%slisten = %s
pm = ondemand
pm.max_children = 8
pm.process_idle_timeout = 30s
pm.max_requests = 500
catch_workers_output = yes
`, identity, addr)
	f, err := osCreateTempHook("", fmt.Sprintf("uwas-fpm-%s-*.conf", domain))
	if err != nil {
		return "", err
	}
	name := f.Name()
	if _, err := f.WriteString(conf); err != nil {
		f.Close()
		os.Remove(name)
		return "", err
	}
	if err := f.Close(); err != nil {
		os.Remove(name)
		return "", err
	}
	return name, nil
}
