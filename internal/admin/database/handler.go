// Package database provides admin API handlers for MySQL/MariaDB
// database management and Docker database containers.
//
// This is the proof-of-concept sub-package extraction (refactor.md A17).
// The pattern: Handler holds a Deps interface (implemented by the admin
// Server) plus testable function hooks. The admin package constructs the
// Handler, wires the Deps closures to Server methods, and registers
// routes. Thin Server-side wrappers preserve test compatibility for the
// 20+ existing test files that call s.handleDB* directly.
package database

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	dbpkg "github.com/uwaserver/uwas/internal/database"
	"github.com/uwaserver/uwas/internal/migrate"
	"github.com/uwaserver/uwas/internal/respond"
)

// Deps is the interface the sub-package needs from the admin Server.
// Each method maps to a Server helper that was previously called inline.
type Deps interface {
	// Auth
	RequireAdmin(w http.ResponseWriter, r *http.Request) bool
	RequirePin(w http.ResponseWriter, r *http.Request) bool
	// Logging
	LogInfo(msg string, args ...any)
	LogDebug(msg string, args ...any)
	LogError(msg string, args ...any)
	// Audit
	RecordAudit(r *http.Request, action, detail string, success bool)
	// Pagination
	ParsePagination(r *http.Request) (limit, offset int)
	// Task queue for installs
	TaskActive() *TaskInfo
	TaskSubmit(category, name, action string, fn func(appendOutput func(string)) error) *TaskInfo
	// Service hooks (test seams — read at call time, not construction time)
	StartService() error
	StopService() error
	RestartService() error
	RepairService() (string, error)
	Uninstall() (string, error)
	ForceUninstall() (string, error)
	CreateDB(name, user, password, host string) (*dbpkg.CreateResult, error)
	DropDB(name, user, host string) error
}

// TaskInfo is a minimal description of a background task.
type TaskInfo struct {
	ID   string
	Name string
	Type string
}

// Handler holds database admin API handlers.
type Handler struct {
	deps Deps
}

// New creates a database Handler with the given deps.
func New(deps Deps) *Handler {
	return &Handler{deps: deps}
}

// ── Helpers ──

// dbErrStatus maps an error from the database layer to a status: input the
// validators refuse is the caller's fault (400), anything else a server fault.
func dbErrStatus(err error) int {
	if errors.Is(err, dbpkg.ErrInvalidInput) {
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}

// jsonEncode writes v as JSON to w, logging on write failure so truncated
// responses never silently corrupt client state.
func jsonEncode(w http.ResponseWriter, v any) {
	if err := json.NewEncoder(w).Encode(v); err != nil {
		fmt.Fprintf(os.Stderr, "[WARN] admin/database: JSON write failed: %v\n", err)
	}
}
func jsonResponse(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	jsonEncode(w, data)
}

func jsonError(w http.ResponseWriter, msg string, code int) {
	respond.Error(w, code, msg)
}

// systemDBTarget reports why name must not be created, dropped or imported
// into through the panel: the MySQL system schemas, and the protected accounts
// DropUser refuses (Drop reuses the database name as the user it drops).
// Compared case-insensitively so a case-insensitive server can't be slipped past.
func systemDBTarget(name string) string {
	switch strings.ToLower(name) {
	case "mysql", "information_schema", "performance_schema", "sys":
		return "refusing to modify system schema " + name
	case "root":
		return "refusing to modify protected system user " + name
	}
	return ""
}

// ── Database Management ──

func (h *Handler) Status(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	jsonResponse(w, dbpkg.GetStatus())
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	limit, offset := h.deps.ParsePagination(r)
	st := dbpkg.GetStatus()
	if !st.Installed || !st.Running {
		jsonResponse(w, PaginatedResponse{
			Items: []dbpkg.DBInfo{}, Total: 0, Limit: limit, Offset: offset,
		})
		return
	}
	dbs, err := dbpkg.ListDatabases()
	if err != nil {
		// Not an empty list: the server runs and may hold databases (F73246).
		h.deps.LogError("database list failed", "error", err)
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if dbs == nil {
		dbs = []dbpkg.DBInfo{}
	}
	dbs, total := paginateSlice(dbs, limit, offset)
	jsonResponse(w, PaginatedResponse{
		Items: dbs, Total: total, Limit: limit, Offset: offset,
	})
}

// PaginatedResponse is the typed list response (mirrors admin.PaginatedResponse).
type PaginatedResponse struct {
	Items  []dbpkg.DBInfo `json:"items"`
	Total  int            `json:"total"`
	Limit  int            `json:"limit"`
	Offset int            `json:"offset"`
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		Name     string `json:"name"`
		User     string `json:"user"`
		Password string `json:"password"`
		Host     string `json:"host"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	if req.Name == "" {
		jsonError(w, "name is required", http.StatusBadRequest)
		return
	}
	for _, n := range []string{req.Name, req.User} {
		if msg := systemDBTarget(n); msg != "" {
			jsonError(w, msg, http.StatusBadRequest)
			return
		}
	}
	result, err := h.deps.CreateDB(req.Name, req.User, req.Password, req.Host)
	if err != nil {
		if errors.Is(err, dbpkg.ErrDatabaseExists) {
			jsonError(w, "database already exists; choose a different database name", http.StatusConflict)
			return
		}
		if errors.Is(err, dbpkg.ErrUserExists) {
			jsonError(w, "database user already exists; choose a different user name", http.StatusConflict)
			return
		}
		if errors.Is(err, dbpkg.ErrInvalidInput) {
			h.deps.RecordAudit(r, "database.create", "db: "+req.Name+": "+err.Error(), false)
			jsonError(w, err.Error(), http.StatusBadRequest)
			return
		}
		h.deps.RecordAudit(r, "database.create", "db: "+req.Name+": "+err.Error(), false)
		h.deps.LogError("database create failed", "name", req.Name, "error", err)
		jsonError(w, "database creation failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	h.deps.LogInfo("database created", "name", result.Name, "user", result.User)
	h.deps.RecordAudit(r, "database.create", "db: "+result.Name+", user: "+result.User, true)
	jsonResponse(w, result)
}

func (h *Handler) Drop(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) || !h.deps.RequirePin(w, r) {
		return
	}
	name := r.PathValue("name")
	if msg := systemDBTarget(name); msg != "" {
		h.deps.RecordAudit(r, "database.drop", "db: "+name+": "+msg, false)
		jsonError(w, msg, http.StatusBadRequest)
		return
	}
	if err := h.deps.DropDB(name, name, "localhost"); err != nil {
		h.deps.RecordAudit(r, "database.drop", "db: "+name+": "+err.Error(), false)
		h.deps.LogError("database drop failed", "name", name, "error", err)
		jsonError(w, "database drop failed: "+err.Error(), dbErrStatus(err)) // F73466
		return
	}
	h.deps.LogInfo("database dropped", "name", name)
	h.deps.RecordAudit(r, "database.drop", "db: "+name, true)
	jsonResponse(w, map[string]string{"status": "dropped", "name": name})
}

func (h *Handler) Install(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	st := dbpkg.GetStatus()
	if st.Installed {
		jsonResponse(w, map[string]string{"status": "already_installed", "version": st.Version})
		return
	}
	// Serialize the Active() check and Submit() with the admin's other
	// install entry points (package installs, setup wizard) when the deps
	// provide the shared install lock.
	if l, ok := h.deps.(interface{ InstallLock() (unlock func()) }); ok {
		defer l.InstallLock()()
	}
	if active := h.deps.TaskActive(); active != nil {
		jsonError(w, fmt.Sprintf("another installation in progress: %s (%s)", active.Name, active.ID), http.StatusConflict)
		return
	}
	task := h.deps.TaskSubmit("database", "MariaDB", "install", func(appendOutput func(string)) error {
		output, err := dbpkg.InstallMySQL()
		appendOutput(output)
		if err != nil {
			h.deps.LogError("database install failed", "error", err)
			return err
		}
		h.deps.LogInfo("database install complete")
		return nil
	})
	h.deps.RecordAudit(r, "database.install", "MariaDB, task "+task.ID, true)
	jsonResponse(w, map[string]string{"status": "installing", "task_id": task.ID})
}

func (h *Handler) Users(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	users, err := dbpkg.ListUsers()
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if users == nil {
		users = []dbpkg.DBUser{}
	}
	jsonResponse(w, users)
}

func (h *Handler) ChangePassword(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		User     string `json:"user"`
		Host     string `json:"host"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	if req.User == "" || req.Password == "" {
		jsonError(w, "user and password required", http.StatusBadRequest)
		return
	}
	if err := dbpkg.ChangePassword(req.User, req.Host, req.Password); err != nil {
		code := http.StatusInternalServerError
		if strings.Contains(err.Error(), "refusing") || errors.Is(err, dbpkg.ErrInvalidInput) {
			code = http.StatusBadRequest
		}
		h.deps.RecordAudit(r, "database.password_change", "user: "+req.User+": "+err.Error(), false)
		jsonError(w, err.Error(), code)
		return
	}
	h.deps.RecordAudit(r, "database.password_change", "user: "+req.User, true)
	jsonResponse(w, map[string]string{"status": "changed"})
}

func (h *Handler) DropUser(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) || !h.deps.RequirePin(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		User string `json:"user"`
		Host string `json:"host"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	if req.User == "" {
		jsonError(w, "user is required", http.StatusBadRequest)
		return
	}
	if err := dbpkg.DropUser(req.User, req.Host); err != nil {
		h.deps.RecordAudit(r, "database.user_drop", "user: "+req.User+"@"+req.Host+": "+err.Error(), false)
		code := http.StatusInternalServerError
		msg := err.Error()
		if strings.Contains(msg, "required") || strings.Contains(msg, "invalid") || strings.Contains(msg, "refusing") {
			code = http.StatusBadRequest
		}
		jsonError(w, msg, code)
		return
	}
	h.deps.RecordAudit(r, "database.user_drop", "user: "+req.User+"@"+req.Host, true)
	jsonResponse(w, map[string]string{"status": "dropped", "user": req.User, "host": req.Host})
}

func (h *Handler) RemoteAccess(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) || !h.deps.RequirePin(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		User     string `json:"user"`
		Host     string `json:"host"`
		Password string `json:"password"`
		Database string `json:"database"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	if req.User == "" {
		jsonError(w, "user is required", http.StatusBadRequest)
		return
	}
	// As in Create: a remote account with every right on the grant tables is a
	// second root (F73686).
	for _, n := range []string{strings.TrimSpace(req.Database), strings.TrimSpace(req.User)} {
		if msg := systemDBTarget(n); msg != "" {
			h.deps.RecordAudit(r, "database.remote_access", "error: "+msg, false)
			jsonError(w, msg, http.StatusBadRequest)
			return
		}
	}
	result, err := dbpkg.ConfigureRemoteAccess(req.User, req.Host, req.Password, req.Database)
	if err != nil {
		h.deps.RecordAudit(r, "database.remote_access", "error: "+err.Error(), false)
		if errors.Is(err, dbpkg.ErrUserExists) {
			jsonError(w, "database user already exists; choose a different user name", http.StatusConflict)
			return
		}
		jsonError(w, err.Error(), dbErrStatus(err))
		return
	}
	h.deps.RecordAudit(r, "database.remote_access", "user: "+result.User+" host: "+result.Host, true)
	jsonResponse(w, result)
}

func (h *Handler) Export(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	name := r.PathValue("name")
	f, done, err := tempDump()
	if err != nil {
		h.deps.LogError("database export failed", "name", name, "error", err)
		jsonError(w, "database export failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	defer done()
	allowSlowExport(w)
	if err := dbpkg.ExportDatabaseTo(name, f); err != nil {
		h.deps.LogError("database export failed", "name", name, "error", err)
		if errors.Is(err, dbpkg.ErrInvalidInput) {
			jsonError(w, err.Error(), http.StatusBadRequest)
			return
		}
		jsonError(w, "database export failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	sendDump(w, name, f)
}

// tempDump creates a file for a dump on its way between the client and the
// database, which may be larger than the free memory (F73670). done removes it.
func tempDump() (f *os.File, done func(), err error) {
	f, err = os.CreateTemp(migrate.LargeTempDir(), "uwas-db-*.sql")
	if err != nil {
		return nil, nil, err
	}
	return f, func() {
		_ = f.Close()
		_ = os.Remove(f.Name())
	}, nil
}

// allowSlowExport lifts the admin server's WriteTimeout, which counts from the
// start of the request, the time of the dump included: the export of a large
// database or over a slow line broke off after five minutes (F73671).
func allowSlowExport(w http.ResponseWriter) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
}

// sendDump answers with the dump in f as a download named after name.
func sendDump(w http.ResponseWriter, name string, f *os.File) {
	size, err := f.Seek(0, io.SeekEnd)
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err != nil {
		jsonError(w, "read dump: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/sql")
	safeName := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			return r
		}
		return '_'
	}, name)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.sql"`, safeName))
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	_, _ = io.Copy(w, f)
}

// Largest SQL dump the import endpoints accept (vars so tests can lower them).
var (
	importMaxBytes       int64 = 256 << 20
	dockerImportMaxBytes int64 = 100 << 20
)

// readImportBody stores the dump from a body already wrapped in MaxBytesReader
// in a temporary file, which done removes.
// A dump over the limit is refused (413) rather than cut at the limit: an
// io.LimitReader of the same size would stop with a clean EOF before
// MaxBytesReader saw the excess, and the truncated SQL would be executed. On
// error the response has been written.
func readImportBody(w http.ResponseWriter, r *http.Request) (f *os.File, done func(), err error) {
	respond.AllowSlowUpload(w, r)
	if f, done, err = tempDump(); err != nil {
		jsonError(w, "store dump: "+err.Error(), http.StatusInternalServerError)
		return nil, nil, err
	}
	if _, err = io.Copy(f, r.Body); err == nil {
		return f, done, nil
	}
	done()
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		jsonError(w, fmt.Sprintf("dump larger than %d bytes", tooBig.Limit), http.StatusRequestEntityTooLarge)
	} else {
		jsonError(w, "read body: "+err.Error(), http.StatusBadRequest)
	}
	return nil, nil, err
}

func (h *Handler) Import(w http.ResponseWriter, r *http.Request) {
	// An import executes the uploaded SQL as the database administrator, so it
	// can DROP DATABASE; its sibling Drop requires the PIN and so does this.
	if !h.deps.RequireAdmin(w, r) || !h.deps.RequirePin(w, r) {
		return
	}
	name := r.PathValue("name")
	if msg := systemDBTarget(name); msg != "" {
		jsonError(w, msg, http.StatusBadRequest)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, importMaxBytes)
	f, done, err := readImportBody(w, r)
	if err != nil {
		return
	}
	defer done()
	if err := dbpkg.ImportDatabaseFrom(name, f); err != nil {
		h.deps.RecordAudit(r, "database.import", "db: "+name+": "+err.Error(), false)
		h.deps.LogError("database import failed", "name", name, "error", err)
		if errors.Is(err, dbpkg.ErrInvalidInput) {
			jsonError(w, err.Error(), http.StatusBadRequest)
			return
		}
		jsonError(w, "database import failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	h.deps.RecordAudit(r, "database.import", "db: "+name, true)
	jsonResponse(w, map[string]string{"status": "imported", "database": name})
}

func (h *Handler) Uninstall(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) || !h.deps.RequirePin(w, r) {
		return
	}
	out, err := h.deps.Uninstall()
	if err != nil {
		h.deps.RecordAudit(r, "database.uninstall", "error: "+err.Error(), false)
		h.deps.LogError("database uninstall failed", "error", err)
		jsonError(w, "database uninstall failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	h.deps.RecordAudit(r, "database.uninstall", "success", true)
	h.deps.LogInfo("MySQL/MariaDB uninstalled")
	jsonResponse(w, map[string]string{"status": "uninstalled", "output": out})
}

func (h *Handler) Repair(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	out, err := h.deps.RepairService()
	if err != nil {
		h.deps.RecordAudit(r, "database.repair", "error: "+err.Error(), false)
		jsonError(w, err.Error()+"\n"+out, http.StatusInternalServerError)
		return
	}
	h.deps.RecordAudit(r, "database.repair", "success", true)
	h.deps.LogInfo("MySQL/MariaDB repaired")
	jsonResponse(w, map[string]string{"status": "repaired", "output": out})
}

func (h *Handler) ForceUninstall(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) || !h.deps.RequirePin(w, r) {
		return
	}
	out, err := h.deps.ForceUninstall()
	if err != nil {
		h.deps.RecordAudit(r, "database.force_uninstall", "error: "+err.Error(), false)
		jsonError(w, err.Error()+"\n"+out, http.StatusInternalServerError)
		return
	}
	h.deps.RecordAudit(r, "database.force_uninstall", "success", true)
	h.deps.LogInfo("MySQL/MariaDB force uninstalled")
	jsonResponse(w, map[string]string{"status": "force_uninstalled", "output": out})
}

func (h *Handler) Diagnose(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	jsonResponse(w, dbpkg.DiagnoseService())
}

// ── Service Control ──

func (h *Handler) Start(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	if err := h.deps.StartService(); err != nil {
		h.deps.RecordAudit(r, "database.start", "error: "+err.Error(), false)
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.deps.LogInfo("MySQL/MariaDB started")
	h.deps.RecordAudit(r, "database.start", "success", true)
	jsonResponse(w, map[string]string{"status": "started"})
}

func (h *Handler) Stop(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	if err := h.deps.StopService(); err != nil {
		h.deps.RecordAudit(r, "database.stop", "error: "+err.Error(), false)
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.deps.LogInfo("MySQL/MariaDB stopped")
	h.deps.RecordAudit(r, "database.stop", "success", true)
	jsonResponse(w, map[string]string{"status": "stopped"})
}

func (h *Handler) Restart(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	if err := h.deps.RestartService(); err != nil {
		h.deps.RecordAudit(r, "database.restart", "error: "+err.Error(), false)
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.deps.LogInfo("MySQL/MariaDB restarted")
	h.deps.RecordAudit(r, "database.restart", "success", true)
	jsonResponse(w, map[string]string{"status": "restarted"})
}

// ── Docker Database Containers ──

func (h *Handler) DockerList(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	if !dbpkg.DockerAvailable() {
		// Installed but not answering is not the same as missing (F73247).
		jsonResponse(w, map[string]any{"docker": false, "installed": dbpkg.DockerInstalled(), "containers": []any{}})
		return
	}
	containers, err := dbpkg.ListDockerDBs()
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if containers == nil {
		containers = []dbpkg.DockerDBContainer{}
	}
	jsonResponse(w, map[string]any{
		"docker":     true,
		"version":    dbpkg.DockerVersion(),
		"containers": containers,
	})
}

func (h *Handler) DockerCreate(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	// Validate the request before probing Docker. A malformed body is a client
	// error whatever the daemon is doing, and answering "Docker is not
	// installed" to `not json` sends the caller after the wrong problem — it
	// also made the outcome depend on whether the host happened to run Docker.
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		Engine   string `json:"engine"`
		Name     string `json:"name"`
		Port     int    `json:"port"`
		RootPass string `json:"root_pass"`
		DataDir  string `json:"data_dir"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	if req.Name == "" || req.Engine == "" || req.Port == 0 || req.RootPass == "" {
		jsonError(w, "name, engine, port, and root_pass are required", http.StatusBadRequest)
		return
	}
	if req.Port < 1 || req.Port > 65535 {
		jsonError(w, "port must be between 1 and 65535", http.StatusBadRequest)
		return
	}
	if !dbpkg.SupportedDockerEngine(dbpkg.DockerDBEngine(req.Engine)) {
		jsonError(w, "unsupported engine: "+req.Engine, http.StatusBadRequest)
		return
	}
	if !dbpkg.DockerAvailable() {
		jsonError(w, "Docker is not installed or not running", http.StatusServiceUnavailable)
		return
	}
	engine := dbpkg.DockerDBEngine(req.Engine)
	container, err := dbpkg.CreateDockerDB(engine, req.Name, req.Port, req.RootPass, req.DataDir)
	if err != nil {
		h.deps.RecordAudit(r, "docker_db.create", "name: "+req.Name+": "+err.Error(), false)
		code := http.StatusInternalServerError
		switch {
		case errors.Is(err, dbpkg.ErrContainerExists):
			code = http.StatusConflict
		case errors.Is(err, dbpkg.ErrInvalidInput):
			code = http.StatusBadRequest
		}
		jsonError(w, err.Error(), code)
		return
	}
	h.deps.RecordAudit(r, "docker_db.create", fmt.Sprintf("engine: %s, name: %s, port: %d", req.Engine, req.Name, req.Port), true)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	jsonEncode(w, container)
}

func (h *Handler) DockerStart(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	name := r.PathValue("name")
	if err := dbpkg.StartDockerDB(name); err != nil {
		h.deps.RecordAudit(r, "docker_db.start", name+": "+err.Error(), false)
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.deps.RecordAudit(r, "docker_db.start", name, true)
	jsonResponse(w, map[string]string{"status": "started"})
}

func (h *Handler) DockerStop(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	name := r.PathValue("name")
	if err := dbpkg.StopDockerDB(name); err != nil {
		h.deps.RecordAudit(r, "docker_db.stop", name+": "+err.Error(), false)
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.deps.RecordAudit(r, "docker_db.stop", name, true)
	jsonResponse(w, map[string]string{"status": "stopped"})
}

func (h *Handler) DockerRemove(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) || !h.deps.RequirePin(w, r) {
		return
	}
	name := r.PathValue("name")
	if err := dbpkg.RemoveDockerDB(name); err != nil {
		h.deps.RecordAudit(r, "docker_db.remove", "name: "+name+": "+err.Error(), false)
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.deps.RecordAudit(r, "docker_db.remove", "name: "+name, true)
	jsonResponse(w, map[string]string{"status": "removed"})
}

func (h *Handler) DockerListDatabases(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	name := r.PathValue("name")
	dbs, err := dbpkg.DockerDBListDatabases(name)
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if dbs == nil {
		dbs = []dbpkg.DBInfo{}
	}
	jsonResponse(w, dbs)
}

func (h *Handler) DockerCreateDatabase(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	name := r.PathValue("name")
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		DBName   string `json:"name"`
		User     string `json:"user"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	if req.DBName == "" {
		jsonError(w, "database name required", http.StatusBadRequest)
		return
	}
	for _, n := range []string{req.DBName, req.User} {
		if msg := systemDBTarget(n); msg != "" {
			jsonError(w, msg, http.StatusBadRequest)
			return
		}
	}
	result, err := dbpkg.DockerDBCreateDatabase(name, req.DBName, req.User, req.Password)
	if err != nil {
		if errors.Is(err, dbpkg.ErrDatabaseExists) {
			jsonError(w, "database already exists; choose a different database name", http.StatusConflict)
			return
		}
		if errors.Is(err, dbpkg.ErrUserExists) {
			jsonError(w, "database user already exists; choose a different user name", http.StatusConflict)
			return
		}
		h.deps.RecordAudit(r, "docker_db.create_database", name+"/"+req.DBName+": "+err.Error(), false)
		jsonError(w, err.Error(), dbErrStatus(err))
		return
	}
	h.deps.RecordAudit(r, "docker_db.create_database", name+"/"+req.DBName, true)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	jsonEncode(w, result)
}

func (h *Handler) DockerDropDatabase(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) || !h.deps.RequirePin(w, r) {
		return
	}
	name := r.PathValue("name")
	db := r.PathValue("db")
	if msg := systemDBTarget(db); msg != "" {
		h.deps.RecordAudit(r, "docker_db.drop_database", name+"/"+db+": "+msg, false)
		jsonError(w, msg, http.StatusBadRequest)
		return
	}
	if err := dbpkg.DockerDBDropDatabase(name, db); err != nil {
		h.deps.RecordAudit(r, "docker_db.drop_database", name+"/"+db+": "+err.Error(), false)
		jsonError(w, err.Error(), dbErrStatus(err))
		return
	}
	h.deps.RecordAudit(r, "docker_db.drop_database", name+"/"+db, true)
	jsonResponse(w, map[string]string{"status": "dropped"})
}

func (h *Handler) DockerExport(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	name := r.PathValue("name")
	db := r.PathValue("db")
	f, done, err := tempDump()
	if err != nil {
		jsonError(w, "database export failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	defer done()
	allowSlowExport(w)
	if err := dbpkg.DockerDBExportTo(name, db, f); err != nil {
		jsonError(w, err.Error(), dbErrStatus(err))
		return
	}
	sendDump(w, name+"_"+db, f)
}

func (h *Handler) DockerImport(w http.ResponseWriter, r *http.Request) {
	// Same as Import: uploaded SQL runs as the container's root user, and
	// DockerDropDatabase requires the PIN.
	if !h.deps.RequireAdmin(w, r) || !h.deps.RequirePin(w, r) {
		return
	}
	name := r.PathValue("name")
	db := r.PathValue("db")
	if msg := systemDBTarget(db); msg != "" {
		jsonError(w, msg, http.StatusBadRequest)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, dockerImportMaxBytes)
	f, done, err := readImportBody(w, r)
	if err != nil {
		return
	}
	defer done()
	if err := dbpkg.DockerDBImportFrom(name, db, f); err != nil {
		h.deps.RecordAudit(r, "docker_db.import", name+"/"+db+": "+err.Error(), false)
		jsonError(w, err.Error(), dbErrStatus(err))
		return
	}
	h.deps.RecordAudit(r, "docker_db.import", name+"/"+db, true)
	jsonResponse(w, map[string]string{"status": "imported"})
}

// ── Database Explorer ──

// clientLines splits the client's batch output into its lines. Only the final
// line break goes: trimming the whole output also cut the tabs in front of the
// last row's empty cells (F73009).
func clientLines(out string) []string {
	return strings.Split(strings.TrimSuffix(out, "\n"), "\n")
}

func (h *Handler) ExploreTables(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	db := r.PathValue("db")
	if db == "" {
		jsonError(w, "database name required", http.StatusBadRequest)
		return
	}
	if !dbpkg.ValidDBIdentifier(db) {
		jsonError(w, "invalid database name", http.StatusBadRequest)
		return
	}
	exists, err := dbpkg.DatabaseExists(db)
	if err != nil {
		jsonError(w, "database lookup failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if !exists {
		jsonError(w, "database "+db+" does not exist", http.StatusNotFound)
		return
	}
	sql := fmt.Sprintf("SELECT TABLE_NAME, TABLE_ROWS, DATA_LENGTH, INDEX_LENGTH, ENGINE, TABLE_COLLATION FROM information_schema.TABLES WHERE TABLE_SCHEMA = '%s' ORDER BY TABLE_NAME", dbpkg.EscapeSQL(db))
	out, err := dbpkg.RunSQL(sql)
	if err != nil {
		jsonError(w, "query failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	tables := []map[string]string{}
	for _, line := range clientLines(out) {
		if line == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) >= 6 {
			tables = append(tables, map[string]string{
				"name": fields[0], "rows": fields[1], "data_size": fields[2],
				"index_size": fields[3], "engine": fields[4], "collation": fields[5],
			})
		}
	}
	jsonResponse(w, tables)
}

func (h *Handler) ExploreColumns(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	db := r.PathValue("db")
	table := r.PathValue("table")
	if !dbpkg.ValidDBIdentifier(db) || !dbpkg.ValidDBIdentifier(table) {
		jsonError(w, "invalid name", http.StatusBadRequest)
		return
	}
	sql := fmt.Sprintf("SELECT COLUMN_NAME, COLUMN_TYPE, IS_NULLABLE, COLUMN_KEY, COLUMN_DEFAULT, EXTRA FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = '%s' AND TABLE_NAME = '%s' ORDER BY ORDINAL_POSITION", dbpkg.EscapeSQL(db), dbpkg.EscapeSQL(table))
	out, err := dbpkg.RunSQL(sql)
	if err != nil {
		jsonError(w, "query failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	columns := []map[string]string{}
	for _, line := range clientLines(out) {
		if line == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) >= 6 {
			columns = append(columns, map[string]string{
				"name": fields[0], "type": fields[1], "nullable": fields[2],
				"key": fields[3], "default": fields[4], "extra": fields[5],
			})
		}
	}
	jsonResponse(w, columns)
}

// runExplorerQuery runs the read console's statement keeping the header line,
// which ExploreQuery reports as the column names (test seam).
var runExplorerQuery = func(sql string) (string, error) { return dbpkg.RunExplorerSQL(sql, true) }

func (h *Handler) ExploreQuery(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	db := r.PathValue("db")
	if !dbpkg.ValidDBIdentifier(db) {
		jsonError(w, "invalid database name", http.StatusBadRequest)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		SQL   string `json:"sql"`
		Limit int    `json:"limit"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	if req.SQL == "" {
		jsonError(w, "sql required", http.StatusBadRequest)
		return
	}
	clean := strings.TrimSpace(req.SQL)
	for strings.HasPrefix(clean, "/*") && !isExecComment(clean) {
		if end := strings.Index(clean, "*/"); end >= 0 {
			clean = strings.TrimSpace(clean[end+2:])
		} else {
			break
		}
	}
	for strings.HasPrefix(clean, "--") || strings.HasPrefix(clean, "#") {
		if nl := strings.IndexByte(clean, '\n'); nl >= 0 {
			clean = strings.TrimSpace(clean[nl+1:])
		} else {
			clean = ""
		}
	}
	upper := strings.ToUpper(clean)
	// The client runs "\! cmd" as a shell command (see sqlscan.go): refuse a
	// backslash anywhere outside a string literal. Keep the scan so the
	// keyword guards below see normalized tokens rather than raw spacing or
	// inline block comments (F72701).
	sc, err := scanSQL(clean)
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, errClientCommand) || errors.Is(err, errMultiStatement) {
			code = http.StatusForbidden
		}
		jsonError(w, err.Error(), code)
		return
	}
	if sc.hiddenSemi {
		jsonError(w, errMultiStatement.Error(), http.StatusForbidden)
		return
	}
	// Any ";" left ends the statement; the LIMIT below goes before it (F73015).
	clean = strings.TrimSpace(strings.TrimSuffix(clean, ";"))
	// The guards below do not see what the server would run inside /*! ... */
	// (F73010).
	if sc.execComment {
		jsonError(w, "executable comments (/*! ... */) are not allowed in explorer", http.StatusForbidden)
		return
	}
	words := sc.upperWords()
	if strings.Contains(clean, "\n") {
		jsonError(w, "newlines in SQL statement not allowed", http.StatusBadRequest)
		return
	}
	if !strings.HasPrefix(upper, "SELECT") && !strings.HasPrefix(upper, "SHOW") &&
		!strings.HasPrefix(upper, "DESCRIBE") && !strings.HasPrefix(upper, "DESC ") &&
		!strings.HasPrefix(upper, "EXPLAIN") {
		jsonError(w, "only SELECT, SHOW, DESCRIBE, EXPLAIN are allowed in explorer", http.StatusForbidden)
		return
	}
	// EXPLAIN ANALYZE (MySQL 8.0.18+) is the one EXPLAIN form that does not
	// merely plan: it *runs* the statement it prefixes — accepting SELECT,
	// INSERT, UPDATE, DELETE and TABLE, then discarding the result set. It
	// therefore slipped through the EXPLAIN allowlist above and performed real
	// writes through a console documented as read-only. Note also that every
	// write-blocking sub-guard below is gated on a SELECT prefix, so none of
	// them applied to it. Reject the form outright; plain EXPLAIN stays allowed.
	// Compare on whitespace-separated fields rather than a literal prefix, since
	// MySQL accepts any run of spaces between the keywords ("EXPLAIN  ANALYZE").
	if len(words) >= 2 && words[0] == "EXPLAIN" && words[1] == "ANALYZE" {
		jsonError(w, "EXPLAIN ANALYZE is not allowed in explorer (it executes the statement)", http.StatusForbidden)
		return
	}
	// Only the statement's own LIMIT clause ends the auto-limit. The word in an
	// identifier, string, comment or subquery bounds nothing, and RunSQL would
	// buffer the whole result in server memory (F73015).
	if strings.HasPrefix(upper, "SELECT") && !sc.hasTopLevelLimit() {
		limit := req.Limit
		if limit <= 0 || limit > 500 {
			limit = 100
		}
		// The LIMIT goes on its own line: appended on the same line it landed
		// inside a trailing "-- comment" and never took effect.
		clean = clean + "\nLIMIT " + strconv.Itoa(limit)
	}
	if strings.HasPrefix(upper, "SELECT") {
		for i := range words {
			if words[i] == "INTO" && i+1 < len(words) && (words[i+1] == "OUTFILE" || words[i+1] == "DUMPFILE") {
				jsonError(w, "INTO OUTFILE/DUMPFILE is not allowed", http.StatusForbidden)
				return
			}
			if (words[i] == "FOR" && i+1 < len(words) && words[i+1] == "UPDATE") ||
				(words[i] == "LOCK" && i+3 < len(words) && words[i+1] == "IN" && words[i+2] == "SHARE" && words[i+3] == "MODE") {
				jsonError(w, "row locking clauses are not allowed", http.StatusForbidden)
				return
			}
			if words[i] == "LOAD_FILE" {
				jsonError(w, "LOAD_FILE() is not allowed", http.StatusForbidden)
				return
			}
		}
		for _, tok := range sc.toks {
			if tok.kind == tokIdent && strings.EqualFold(tok.text, "LOAD_FILE") {
				jsonError(w, "LOAD_FILE() is not allowed", http.StatusForbidden)
				return
			}
		}
	}
	fullSQL := fmt.Sprintf("USE %s;\n%s", dbpkg.BacktickID(db), clean)
	out, err := runExplorerQuery(fullSQL)
	if err != nil {
		h.deps.LogError("db explorer query failed", "db", db, "error", err)
		jsonError(w, clientError(err), http.StatusBadRequest) // F73248
		return
	}
	lines := clientLines(out)
	if len(lines) == 0 {
		jsonResponse(w, map[string]any{"columns": []string{}, "rows": [][]string{}, "affected": out})
		return
	}
	headers := []string{} // a result set without rows prints nothing at all
	if strings.TrimSpace(out) != "" {
		headers = strings.Split(lines[0], "\t")
	}
	rows := [][]string{}
	maxRows := 500
	for _, line := range lines[1:] {
		rows = append(rows, strings.Split(line, "\t"))
		if len(rows) >= maxRows {
			break
		}
	}
	jsonResponse(w, map[string]any{
		"columns": headers,
		"rows":    rows,
		"count":   len(rows),
	})
}

// paginateSlice returns a paginated slice and the total count.
func paginateSlice[T any](items []T, limit, offset int) ([]T, int) {
	total := len(items)
	if offset >= total {
		return []T{}, total
	}
	end := offset + limit
	if end > total {
		end = total
	}
	return items[offset:end], total
}
