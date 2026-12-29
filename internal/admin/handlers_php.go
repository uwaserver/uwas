package admin

import (
	"net/http"
	"sync"

	phpadmin "github.com/uwaserver/uwas/internal/admin/php"
	"github.com/uwaserver/uwas/internal/auth"
	"github.com/uwaserver/uwas/internal/phpmanager"
)

// phpDeps adapts admin.Server to the php.Deps interface.
type phpDeps struct {
	s *Server
}

func (d *phpDeps) RequireAdmin(w http.ResponseWriter, r *http.Request) bool {
	return d.s.requireAdmin(w, r)
}

func (d *phpDeps) RequireDomainAccess(w http.ResponseWriter, r *http.Request, domain, action string) bool {
	return d.s.requireDomainAccess(w, r, domain, action)
}

func (d *phpDeps) CanManageDomain(r *http.Request, domain string) bool {
	if mgr := d.s.getAuthMgr(); mgr != nil {
		if user, ok := auth.UserFromContext(r.Context()); ok && user.Role != auth.RoleAdmin {
			return mgr.CanManageDomain(user, domain)
		}
	}
	return true
}

func (d *phpDeps) LogInfo(msg string, args ...any)  { d.s.logger.Info(msg, args...) }
func (d *phpDeps) LogWarn(msg string, args ...any)  { d.s.logger.Warn(msg, args...) }
func (d *phpDeps) LogError(msg string, args ...any) { d.s.logger.Error(msg, args...) }

func (d *phpDeps) RecordAudit(r *http.Request, action, detail string, success bool) {
	d.s.recordAuditR(r, action, detail, success)
}

func (d *phpDeps) ParsePagination(r *http.Request) (limit, offset int) {
	return parsePagination(r)
}

func (d *phpDeps) TaskActive() *phpadmin.TaskInfo {
	if active := d.s.taskMgr.Active(); active != nil {
		return &phpadmin.TaskInfo{ID: active.ID, Name: active.Name, Type: active.Type}
	}
	return nil
}

// InstallLock takes setupInstallMu so the PHP install's Active() check and
// Submit() are atomic with package installs and the setup wizard.
func (d *phpDeps) InstallLock() (unlock func()) {
	setupInstallMu.Lock()
	return setupInstallMu.Unlock
}

func (d *phpDeps) TaskSubmit(category, name, action string, fn func(appendOutput func(string)) error) *phpadmin.TaskInfo {
	task := d.s.taskMgr.Submit(category, name, action, fn)
	return &phpadmin.TaskInfo{ID: task.ID, Name: task.Name, Type: task.Type}
}

func (d *phpDeps) TaskActiveByType(typ string) *phpadmin.TaskInfo {
	if t := d.s.taskMgr.ActiveByType(typ); t != nil {
		return &phpadmin.TaskInfo{ID: t.ID, Name: t.Name, Type: t.Type, Action: t.Action, Status: string(t.Status), Output: t.Output, Error: t.Error}
	}
	return nil
}

func (d *phpDeps) TaskLatestByType(typ string) *phpadmin.TaskInfo {
	if t := d.s.taskMgr.LatestByType(typ); t != nil {
		return &phpadmin.TaskInfo{ID: t.ID, Name: t.Name, Type: t.Type, Action: t.Action, Status: string(t.Status), Output: t.Output, Error: t.Error}
	}
	return nil
}

func (d *phpDeps) DomainRoot(domain string) string {
	d.s.configMu.RLock()
	defer d.s.configMu.RUnlock()
	for _, dom := range d.s.config.Domains {
		if sameConfiguredHost(dom.Host, domain) {
			return dom.Root
		}
	}
	return ""
}

func (d *phpDeps) SetDomainFPMAddress(domain, addr string) {
	d.s.configMu.Lock()
	for i, dom := range d.s.config.Domains {
		if sameConfiguredHost(dom.Host, domain) {
			d.s.config.Domains[i].PHP.FPMAddress = addr
			break
		}
	}
	d.s.configMu.Unlock()
}

// SetDomainPHPVersion stores php.version for domain and returns the previous
// value; ok is false (and nothing changes) when domain is not configured
// (F72101).
func (d *phpDeps) SetDomainPHPVersion(domain, version string) (old string, ok bool) {
	d.s.configMu.Lock()
	defer d.s.configMu.Unlock()
	for i, dom := range d.s.config.Domains {
		if sameConfiguredHost(dom.Host, domain) {
			old = dom.PHP.Version
			d.s.config.Domains[i].PHP.Version = version
			return old, true
		}
	}
	return "", false
}

// SetDomainPHPPool stores php.pool for domain and returns the previous
// value; ok is false (and nothing changes) unless domain is a PHP domain.
func (d *phpDeps) SetDomainPHPPool(domain, pool string) (old string, ok bool) {
	d.s.configMu.Lock()
	defer d.s.configMu.Unlock()
	for i, dom := range d.s.config.Domains {
		if sameConfiguredHost(dom.Host, domain) {
			if dom.Type != "php" {
				return "", false
			}
			old = dom.PHP.Pool
			d.s.config.Domains[i].PHP.Pool = pool
			return old, true
		}
	}
	return "", false
}

// DomainPHPOverrides returns a copy of the php.ini overrides stored in the
// domain's config.
func (d *phpDeps) DomainPHPOverrides(domain string) map[string]string {
	d.s.configMu.RLock()
	defer d.s.configMu.RUnlock()
	for _, dom := range d.s.config.Domains {
		if sameConfiguredHost(dom.Host, domain) {
			out := make(map[string]string, len(dom.PHP.ConfigOverrides))
			for k, v := range dom.PHP.ConfigOverrides {
				out[k] = v
			}
			return out
		}
	}
	return nil
}

// DomainFPMAddress returns the php.fpm_address stored for the domain.
func (d *phpDeps) DomainFPMAddress(domain string) string {
	d.s.configMu.RLock()
	defer d.s.configMu.RUnlock()
	for _, dom := range d.s.config.Domains {
		if sameConfiguredHost(dom.Host, domain) {
			return dom.PHP.FPMAddress
		}
	}
	return ""
}

func (d *phpDeps) PersistConfig() error { return d.s.persistConfig() }
func (d *phpDeps) NotifyDomainChange()  { d.s.notifyDomainChange() }
func (d *phpDeps) PersistDomainPHPOverrides(domain string) {
	d.s.persistDomainPHPOverrides(domain)
}
func (d *phpDeps) PersistDomainPHPOverridesErr(domain string) error {
	return d.s.persistDomainPHPOverridesErr(domain)
}

func (d *phpDeps) PHPManager() *phpmanager.Manager { return d.s.phpMgr }
func (d *phpDeps) PhpRunInstall(version string) (string, error) {
	return callPHPRunInstall(version)
}
func (d *phpDeps) PhpRunUpdate(version string) (string, error) {
	return phpRunUpdate(version)
}
func (d *phpDeps) PhpRunUninstall(version string, purge bool) (string, error) {
	return phpRunUninstall(version, purge)
}

// SetPHPManager sets the PHP manager and initializes the PHP handler.
func (s *Server) SetPHPManager(m *phpmanager.Manager) {
	s.phpMgr = m
	m.SetDomainChangeFunc(func(domain, fpmAddr string) {
		s.configMu.Lock()
		for i, d := range s.config.Domains {
			if d.Host == domain {
				s.config.Domains[i].PHP.FPMAddress = fpmAddr
				break
			}
		}
		s.configMu.Unlock()
		s.notifyDomainChange()
	})
	s.initPHPHandler()
}

// (phpHandler is now a Server field)

func (s *Server) initPHPHandler() {
	s.phpHandler = phpadmin.New(&phpDeps{s: s})
}

// ── Thin wrappers ──

func (s *Server) handlePHPList(w http.ResponseWriter, r *http.Request) {
	if s.phpHandler == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	s.phpHandler.List(w, r)
}
func (s *Server) handlePHPInstallInfo(w http.ResponseWriter, r *http.Request) {
	s.phpHandler.InstallInfo(w, r)
}
func (s *Server) handlePHPInstall(w http.ResponseWriter, r *http.Request) {
	s.phpHandler.Install(w, r)
}
func (s *Server) handlePHPUpdate(w http.ResponseWriter, r *http.Request) {
	if s.phpHandler == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	s.phpHandler.Update(w, r)
}
func (s *Server) handlePHPUninstall(w http.ResponseWriter, r *http.Request) {
	if s.phpHandler == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	s.phpHandler.Uninstall(w, r)
}
func (s *Server) handlePHPInstallStatus(w http.ResponseWriter, r *http.Request) {
	if s.phpHandler == nil {
		jsonResponse(w, map[string]string{"status": "idle"})
		return
	}
	s.phpHandler.InstallStatus(w, r)
}
func (s *Server) handlePHPConfig(w http.ResponseWriter, r *http.Request) {
	if s.phpHandler == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	s.phpHandler.Config(w, r)
}
func (s *Server) handlePHPConfigUpdate(w http.ResponseWriter, r *http.Request) {
	if s.phpHandler == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	s.phpHandler.ConfigUpdate(w, r)
}
func (s *Server) handlePHPExtensions(w http.ResponseWriter, r *http.Request) {
	if s.phpHandler == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	s.phpHandler.Extensions(w, r)
}
func (s *Server) handlePHPStart(w http.ResponseWriter, r *http.Request) {
	if s.phpHandler == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	s.phpHandler.Start(w, r)
}
func (s *Server) handlePHPStop(w http.ResponseWriter, r *http.Request) {
	if s.phpHandler == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	s.phpHandler.Stop(w, r)
}
func (s *Server) handlePHPRestart(w http.ResponseWriter, r *http.Request) {
	if s.phpHandler == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	s.phpHandler.Restart(w, r)
}
func (s *Server) handlePHPConfigRawGet(w http.ResponseWriter, r *http.Request) {
	if s.phpHandler == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	s.phpHandler.ConfigRawGet(w, r)
}
func (s *Server) handlePHPConfigRawPut(w http.ResponseWriter, r *http.Request) {
	if s.phpHandler == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	s.phpHandler.ConfigRawPut(w, r)
}
func (s *Server) handlePHPEnable(w http.ResponseWriter, r *http.Request) {
	if s.phpHandler == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	s.phpHandler.Enable(w, r)
}
func (s *Server) handlePHPDisable(w http.ResponseWriter, r *http.Request) {
	if s.phpHandler == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	s.phpHandler.Disable(w, r)
}
func (s *Server) handlePHPDomainsList(w http.ResponseWriter, r *http.Request) {
	if s.phpHandler == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	s.phpHandler.DomainsList(w, r)
}
func (s *Server) handlePHPDomainAssign(w http.ResponseWriter, r *http.Request) {
	if s.phpHandler == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	s.phpHandler.DomainAssign(w, r)
}
func (s *Server) handlePHPDomainChangeVersion(w http.ResponseWriter, r *http.Request) {
	if s.phpHandler == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	s.phpHandler.DomainChangeVersion(w, r)
}

func (s *Server) handlePHPDomainChangePool(w http.ResponseWriter, r *http.Request) {
	if s.phpHandler == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	s.phpHandler.DomainChangePool(w, r)
}

func (s *Server) handlePHPDomainUnassign(w http.ResponseWriter, r *http.Request) {
	if s.phpHandler == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	s.phpHandler.DomainUnassign(w, r)
}
func (s *Server) handlePHPDomainStart(w http.ResponseWriter, r *http.Request) {
	if s.phpHandler == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	s.phpHandler.DomainStart(w, r)
}
func (s *Server) handlePHPDomainStop(w http.ResponseWriter, r *http.Request) {
	if s.phpHandler == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	s.phpHandler.DomainStop(w, r)
}
func (s *Server) handlePHPDomainConfigGet(w http.ResponseWriter, r *http.Request) {
	if s.phpHandler == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	s.phpHandler.DomainConfigGet(w, r)
}
func (s *Server) handlePHPDomainConfigPut(w http.ResponseWriter, r *http.Request) {
	if s.phpHandler == nil {
		jsonError(w, "PHP manager not enabled", http.StatusNotImplemented)
		return
	}
	s.phpHandler.DomainConfigPut(w, r)
}

// phpRunInstall is a test seam for the PHP install path. TestMain points it
// at a no-op so `go test` never invokes real apt commands.
var phpRunInstall = phpmanager.RunInstall

// phpRunInstallMu orders reads of phpRunInstall by install-queue workers
// against test swaps, so a worker left over from an earlier test does not
// race a later test's write (F1540).
var phpRunInstallMu sync.RWMutex

// phpRunUpdate / phpRunUninstall are test seams like phpRunInstall.
var (
	phpRunUpdate    = phpmanager.RunUpdate
	phpRunUninstall = phpmanager.RunUninstall
)

func callPHPRunInstall(version string) (string, error) {
	phpRunInstallMu.RLock()
	fn := phpRunInstall
	phpRunInstallMu.RUnlock()
	return fn(version)
}

// swapPHPRunInstall replaces the seam and returns the restore function.
func swapPHPRunInstall(fn func(string) (string, error)) (restore func()) {
	phpRunInstallMu.Lock()
	old := phpRunInstall
	phpRunInstall = fn
	phpRunInstallMu.Unlock()
	return func() {
		phpRunInstallMu.Lock()
		phpRunInstall = old
		phpRunInstallMu.Unlock()
	}
}

// validPHPVersion reports whether s is a bare PHP version of the form N.N.
func validPHPVersion(s string) bool {
	dot := false
	before, after := 0, 0
	for _, c := range s {
		switch {
		case c >= '0' && c <= '9':
			if dot {
				after++
			} else {
				before++
			}
		case c == '.' && !dot:
			dot = true
		default:
			return false
		}
	}
	return dot && before > 0 && after > 0
}

var _ phpadmin.Deps = (*phpDeps)(nil)
