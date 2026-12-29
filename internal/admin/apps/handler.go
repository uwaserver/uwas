// Package apps provides admin API handlers for standalone application
// management: CRUD, lifecycle (start/stop/restart), stats, logs,
// git deploy, webhook-triggered deploy, deploy keys, and deploy history.
//
// Extracted from the admin package following the Deps-interface pattern
// documented in docs/admin-subpackaging.md.
package apps

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/uwaserver/uwas/internal/apps"
)

// jsonEncode writes v as JSON to w, logging on write failure so truncated
// responses never silently corrupt client state.
func jsonEncode(w http.ResponseWriter, v any) {
	if err := json.NewEncoder(w).Encode(v); err != nil {
		fmt.Fprintf(os.Stderr, "[WARN] admin/apps: JSON write failed (client disconnect?): %v\n", err)
	}
}

// ── Deps interface ──

// Deps is the interface the sub-package needs from the admin Server.
type Deps interface {
	// Auth
	RequireAdmin(w http.ResponseWriter, r *http.Request) bool
	RequirePin(w http.ResponseWriter, r *http.Request) bool
	// Logging
	LogInfo(msg string, args ...any)
	LogWarn(msg string, args ...any)
	LogError(msg string, args ...any)
	// Audit
	RecordAudit(r *http.Request, action, detail string, success bool)
	// Pagination
	ParsePagination(r *http.Request) (limit, offset int)
	// Apps manager (read at call time)
	AppsManager() *apps.Manager
	// Reload
	Reload() error
	// Config path (for deploy history persistence root)
	ConfigPath() string
	// Deploy config validation (delegates to admin's git validation helpers)
	ValidateDeployConfig(def *apps.App) error
}

// Handler holds apps admin API handlers.
type Handler struct {
	deps Deps
}

// New creates an apps Handler.
func New(deps Deps) *Handler {
	return &Handler{deps: deps}
}

// ── Constants ──

const listeningProbeTimeout = 15 * time.Second

// ── Helpers ──

func jsonResponse(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	jsonEncode(w, data)
}

func jsonError(w http.ResponseWriter, msg string, code int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	jsonEncode(w, map[string]string{"error": msg})
}

// blockedEnvVars are system-critical environment variables apps must not override.
var blockedEnvVars = map[string]bool{
	"PATH": true, "LD_PRELOAD": true, "LD_LIBRARY_PATH": true, "LD_AUDIT": true,
	"LD_PROFILE": true, "SHELL": true, "IFS": true, "ENV": true, "BASH_ENV": true,
	"PS4": true, "PROMPT_COMMAND": true, "HOME": true, "USER": true, "LOGNAME": true,
	// PHP_ADMIN_VALUE sets PHP_INI_SYSTEM / PHP_INI_PERDIR directives that
	// override the server-enforced open_basedir restriction. Blocking it here
	// mirrors the same block already applied to HTTP request headers in the
	// FastCGI handler (handler/fastcgi/env.go:66). Without this, a domain
	// admin could bypass UWAS's per-domain path isolation.
	"PHP_ADMIN_VALUE": true,
}

func validEnvName(name string) bool {
	if name == "" {
		return false
	}
	for i, c := range name {
		if i == 0 {
			if c != '_' && (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') {
				return false
			}
		} else if c != '_' && (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

func validateAppEnvMap(env *apps.EnvMap) error {
	if env == nil {
		return nil
	}
	var err error
	env.Range(func(k, _ string) bool {
		if blockedEnvVars[k] {
			err = fmt.Errorf("env var %s is reserved", k)
			return false
		}
		if !validEnvName(k) {
			err = fmt.Errorf("invalid env name: %s", k)
			return false
		}
		return true
	})
	return err
}

func appDefinitionForResponse(a *apps.App) *apps.App {
	if a == nil {
		return nil
	}
	// Copy every value field explicitly so that zeroing sensitive Deploy fields
	// does NOT mutate the original in the store (a shallow "out := *a" would
	// share the embedded Deploy struct — zeroing GitToken/WebhookSecret/SSHKeyPath
	// would destroy the stored credentials on every GET).
	// Build args and extra docker args can carry secrets (tokens, -e KEY=...),
	// so they are left out like the deploy credentials below.
	return &apps.App{
		Name:           a.Name,
		Description:    a.Description,
		Runtime:        a.Runtime,
		Command:        a.Command,
		WorkDir:        a.WorkDir,
		Port:           a.Port,
		Ports:          append([]int(nil), a.Ports...),
		AutoRestart:    a.AutoRestart,
		Disabled:       a.Disabled,
		StartupTimeout: a.StartupTimeout,
		Docker: apps.DockerSpec{
			Image: a.Docker.Image,
			Build: apps.DockerBuild{
				Context:    a.Docker.Build.Context,
				Dockerfile: a.Docker.Build.Dockerfile,
				Target:     a.Docker.Build.Target,
			},
			ContainerPort: a.Docker.ContainerPort,
			Volumes:       append([]string(nil), a.Docker.Volumes...),
		},
		CreatedAt: a.CreatedAt,
		UpdatedAt: a.UpdatedAt,
		Deploy: apps.DeployConfig{
			GitURL:        a.Deploy.GitURL,
			GitBranch:     a.Deploy.GitBranch,
			BuildCmd:      a.Deploy.BuildCmd,
			HealthPath:    a.Deploy.HealthPath,
			GitToken:      "",
			WebhookSecret: "",
			SSHKeyPath:    "",
			BranchFilter:  a.Deploy.BranchFilter,
		},
		Env: a.Env.Clone(),
	}
}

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

// maybeReload triggers a config reload so proxy pools re-resolve.
func (h *Handler) maybeReload() {
	if err := h.deps.Reload(); err != nil {
		h.deps.LogWarn("post-app-change reload failed", "error", err)
	}
}

// ── CRUD handlers ──

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	mgr := h.deps.AppsManager()
	if mgr == nil {
		jsonResponse(w, []any{})
		return
	}
	instances := mgr.Instances()
	out := make([]any, 0, len(instances))
	for _, inst := range instances {
		out = append(out, inst)
	}
	limit, offset := h.deps.ParsePagination(r)
	items, total := paginateSlice(out, limit, offset)
	jsonResponse(w, map[string]any{
		"items": items, "total": total, "limit": limit, "offset": offset,
	})
}

func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	mgr := h.deps.AppsManager()
	if mgr == nil {
		jsonError(w, "apps manager not enabled", http.StatusNotImplemented)
		return
	}
	name := r.PathValue("name")
	def, err := mgr.Store().Get(name)
	if err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if def == nil {
		jsonError(w, "app not found: "+name, http.StatusNotFound)
		return
	}
	jsonResponse(w, map[string]any{
		"app":      appDefinitionForResponse(def),
		"instance": mgr.Get(name),
	})
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	mgr := h.deps.AppsManager()
	if mgr == nil {
		jsonError(w, "apps manager not enabled", http.StatusNotImplemented)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var a apps.App
	if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
		jsonError(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}

	a.Name = apps.SanitizeName(a.Name)
	if apps.ReservedName(a.Name) {
		jsonError(w, fmt.Sprintf("app name %q is reserved: UWAS keeps the %s files of all apps in that directory", a.Name, a.Name), http.StatusBadRequest)
		return
	}

	if mgr.Store().Exists(a.Name) {
		jsonError(w, "app already exists: "+a.Name, http.StatusConflict)
		return
	}

	if a.WorkDir == "" {
		a.WorkDir = mgr.Store().DefaultWorkDir(a.Name)
	}
	if err := a.Validate(); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := apps.ValidateVolumeShapes(a.Docker.Volumes); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := validateAppEnvMap(a.Env); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	// Checked here, not only by the deploy that follows: by then the app exists
	// and creating it again with corrected settings is refused (F73273).
	if err := h.deps.ValidateDeployConfig(&a); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	scaffolded := false
	if a.Deploy.GitURL == "" {
		var err error
		scaffolded, err = apps.ScaffoldDemo(&a)
		if err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}

	if err := mgr.Register(&a); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}

	h.deps.RecordAudit(r, "app.create", a.Name, true)

	def, _ := mgr.Store().Get(a.Name)

	startMode := r.URL.Query().Get("start")
	wantStart := startMode != "false" && !a.Disabled

	result := map[string]any{
		"app":        appDefinitionForResponse(def),
		"started":    false,
		"scaffolded": scaffolded,
	}

	if wantStart {
		if err := mgr.Start(a.Name); err != nil {
			result["start_error"] = err.Error()
		} else {
			result["started"] = true
			if err := mgr.WaitListening(a.Name, listenTimeoutFor(def)); err != nil {
				result["listening"] = false
				result["listening_warning"] = err.Error()
			} else {
				result["listening"] = true
			}
		}
	}

	// A reload starts every enabled app, this one too, and there is no new
	// address to route to unless it was started (F73279).
	if wantStart {
		h.maybeReload()
	}

	w.WriteHeader(http.StatusCreated)
	jsonResponse(w, result)
}

func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	mgr := h.deps.AppsManager()
	if mgr == nil {
		jsonError(w, "apps manager not enabled", http.StatusNotImplemented)
		return
	}

	name := r.PathValue("name")
	existing, err := mgr.Store().Get(name)
	if err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if existing == nil {
		jsonError(w, "app not found: "+name, http.StatusNotFound)
		return
	}

	bodyBytes, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		jsonError(w, "invalid request body: "+err.Error(), http.StatusBadRequest)
		return
	}
	var patch apps.App
	if err := json.Unmarshal(bodyBytes, &patch); err != nil {
		jsonError(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	var patchBools struct {
		AutoRestart *bool `json:"auto_restart"`
		Disabled    *bool `json:"disabled"`
	}
	_ = json.Unmarshal(bodyBytes, &patchBools)
	// For the optional fields empty is a value ("auto-detect", "default",
	// "none"): sent empty they are cleared, absent they stay (F73171).
	var sent struct {
		Description    *string `json:"description"`
		Command        *string `json:"command"`
		StartupTimeout *int    `json:"startup_timeout"`
		WorkDir        *string `json:"work_dir"`
		Port           *int    `json:"port"`
		Deploy         struct {
			GitURL        *string `json:"git_url"`
			GitBranch     *string `json:"git_branch"`
			BuildCmd      *string `json:"build_cmd"`
			HealthPath    *string `json:"health_path"`
			SSHKeyPath    *string `json:"ssh_key_path"`
			GitToken      *string `json:"git_token"`
			WebhookSecret *string `json:"webhook_secret"`
			BranchFilter  *string `json:"branch_filter"`
		} `json:"deploy"`
		Docker struct {
			Image *string `json:"image"`
			Build struct {
				Context    *string `json:"context"`
				Dockerfile *string `json:"dockerfile"`
			} `json:"build"`
		} `json:"docker"`
	}
	_ = json.Unmarshal(bodyBytes, &sent)
	set := func(dst, v *string) bool {
		if v != nil {
			*dst = *v
		}
		return v != nil
	}
	hasOperationalPatch := sent.Description != nil ||
		patch.Runtime != "" ||
		sent.Command != nil ||
		sent.StartupTimeout != nil ||
		sent.WorkDir != nil ||
		sent.Port != nil ||
		patch.Ports != nil ||
		patch.Env != nil ||
		sent.Docker.Image != nil ||
		patch.Docker.ContainerPort > 0 ||
		patch.Docker.Volumes != nil ||
		patch.Docker.ExtraArgs != nil ||
		sent.Docker.Build.Context != nil

	if patch.Name != "" && patch.Name != name {
		jsonError(w, "renaming via PUT is not supported — delete and recreate", http.StatusBadRequest)
		return
	}
	set(&existing.Description, sent.Description)
	if patch.Runtime != "" {
		existing.Runtime = patch.Runtime
	}
	set(&existing.Command, sent.Command)
	if set(&existing.WorkDir, sent.WorkDir) && existing.WorkDir == "" {
		existing.WorkDir = mgr.Store().DefaultWorkDir(name) // F73380
	}
	if sent.Port != nil && *sent.Port >= 0 {
		existing.Port = *sent.Port // 0 = auto-assign (F73281)
	}
	if patch.Ports != nil {
		existing.Ports = patch.Ports
	}
	if sent.StartupTimeout != nil && *sent.StartupTimeout >= 0 {
		existing.StartupTimeout = *sent.StartupTimeout
	}
	if patch.Env != nil {
		if err := validateAppEnvMap(patch.Env); err != nil {
			jsonError(w, err.Error(), http.StatusBadRequest)
			return
		}
		existing.Env = patch.Env.Clone()
	}
	hasDeployPatch := false
	for _, f := range []struct{ dst, v *string }{
		{&existing.Deploy.GitURL, sent.Deploy.GitURL},
		{&existing.Deploy.GitBranch, sent.Deploy.GitBranch},
		{&existing.Deploy.BuildCmd, sent.Deploy.BuildCmd},
		{&existing.Deploy.HealthPath, sent.Deploy.HealthPath},
		{&existing.Deploy.SSHKeyPath, sent.Deploy.SSHKeyPath},
		{&existing.Deploy.GitToken, sent.Deploy.GitToken},
		{&existing.Deploy.WebhookSecret, sent.Deploy.WebhookSecret},
		{&existing.Deploy.BranchFilter, sent.Deploy.BranchFilter},
	} {
		if set(f.dst, f.v) {
			hasDeployPatch = true
		}
	}
	if hasDeployPatch {
		if err := h.deps.ValidateDeployConfig(existing); err != nil {
			jsonError(w, err.Error(), http.StatusBadRequest)
			return
		}
	}

	// Gate on the app's runtime, not the request's: a PUT that only carries
	// docker.* fields must not be answered 200 and silently dropped (F54300).
	if existing.Runtime == apps.RuntimeDocker {
		set(&existing.Docker.Image, sent.Docker.Image)
		if patch.Docker.ContainerPort > 0 {
			existing.Docker.ContainerPort = patch.Docker.ContainerPort
		}
		if patch.Docker.Volumes != nil {
			if err := apps.ValidateVolumeShapes(patch.Docker.Volumes); err != nil {
				jsonError(w, err.Error(), http.StatusBadRequest)
				return
			}
			existing.Docker.Volumes = patch.Docker.Volumes
		}
		if patch.Docker.ExtraArgs != nil {
			if err := apps.ValidateExtraArgs(patch.Docker.ExtraArgs); err != nil {
				jsonError(w, err.Error(), http.StatusBadRequest)
				return
			}
			existing.Docker.ExtraArgs = patch.Docker.ExtraArgs
		}
		// Without a context there is no build, and the image is used.
		if sent.Docker.Build.Context != nil && *sent.Docker.Build.Context == "" {
			existing.Docker.Build.Context = ""
			existing.Docker.Build.Dockerfile = ""
		}
		// Merge field by field: the edit form only sends context/dockerfile,
		// and replacing the struct would drop stored args and target.
		if patch.Docker.Build.Context != "" {
			existing.Docker.Build.Context = patch.Docker.Build.Context
			set(&existing.Docker.Build.Dockerfile, sent.Docker.Build.Dockerfile) // empty = default (F73280)
			if patch.Docker.Build.Target != "" {
				existing.Docker.Build.Target = patch.Docker.Build.Target
			}
			if patch.Docker.Build.Args != nil {
				existing.Docker.Build.Args = patch.Docker.Build.Args
			}
		}
	}
	if hasDeployPatch && !hasOperationalPatch {
		if err := mgr.Store().Save(existing); err != nil {
			jsonError(w, err.Error(), http.StatusBadRequest)
			return
		}
		h.deps.RecordAudit(r, "app.deploy_config", name, true)
		def, _ := mgr.Store().Get(name)
		running := false
		if inst := mgr.Get(name); inst != nil {
			running = inst.Running
		}
		jsonResponse(w, map[string]any{
			"app":       appDefinitionForResponse(def),
			"started":   running,
			"listening": running,
		})
		return
	}

	if patchBools.AutoRestart != nil {
		existing.AutoRestart = *patchBools.AutoRestart
	}
	if patchBools.Disabled != nil {
		existing.Disabled = *patchBools.Disabled
	}

	// Validate before stopping: Register re-validates, but by then the
	// running app has already been stopped, so a rejected patch would
	// leave it down behind a 400.
	if err := existing.Validate(); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}

	_ = mgr.Stop(name)

	if err := mgr.Register(existing); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}

	result := map[string]any{
		"started": false,
	}
	if !existing.Disabled {
		if err := mgr.Start(name); err != nil {
			result["start_error"] = err.Error()
		} else {
			result["started"] = true
			if err := mgr.WaitListening(name, listenTimeoutFor(storedApp(mgr, name))); err != nil {
				result["listening"] = false
				result["listening_warning"] = err.Error()
			} else {
				result["listening"] = true
			}
		}
	} else {
		result["started"] = false
		result["start_error"] = "app is disabled — clear the disabled flag and click Start to launch"
	}

	h.deps.RecordAudit(r, "app.update", name, true)
	h.maybeReload()
	def, _ := mgr.Store().Get(name)
	result["app"] = appDefinitionForResponse(def)
	jsonResponse(w, result)
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) || !h.deps.RequirePin(w, r) {
		return
	}
	mgr := h.deps.AppsManager()
	if mgr == nil {
		jsonError(w, "apps manager not enabled", http.StatusNotImplemented)
		return
	}
	name := r.PathValue("name")
	if !mgr.Store().Exists(name) {
		jsonError(w, "app not found: "+name, http.StatusNotFound)
		return
	}
	if err := mgr.Unregister(name); err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// Optional hook: lets the deploy package drop the deleted app's history and
	// deploy key so a re-created app of the same name starts clean.
	if f, ok := h.deps.(interface{ ForgetApp(storeDir, name string) }); ok {
		f.ForgetApp(mgr.Store().Dir, name)
	}
	h.deps.RecordAudit(r, "app.delete", name, true)
	h.maybeReload()
	jsonResponse(w, map[string]string{"status": "deleted", "name": name})
}

func (h *Handler) Start(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	mgr := h.deps.AppsManager()
	if mgr == nil {
		jsonError(w, "apps manager not enabled", http.StatusNotImplemented)
		return
	}
	name := r.PathValue("name")
	existing, err := mgr.Store().Get(name)
	if err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if existing == nil {
		jsonError(w, "app not found: "+name, http.StatusNotFound)
		return
	}
	if existing.Disabled {
		existing.Disabled = false
		if err := mgr.Register(existing); err != nil {
			jsonError(w, err.Error(), http.StatusBadRequest)
			return
		}
	}

	if err := mgr.Start(name); err != nil {
		jsonError(w, err.Error(), http.StatusConflict)
		return
	}
	h.deps.RecordAudit(r, "app.start", name, true)
	h.maybeReload()

	resp := map[string]any{"status": "started", "name": name}
	if err := mgr.WaitListening(name, listenTimeoutFor(storedApp(mgr, name))); err != nil {
		resp["listening"] = false
		resp["listening_warning"] = err.Error()
	} else {
		resp["listening"] = true
	}
	jsonResponse(w, resp)
}

func (h *Handler) Stop(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	mgr := h.deps.AppsManager()
	if mgr == nil {
		jsonError(w, "apps manager not enabled", http.StatusNotImplemented)
		return
	}
	name := r.PathValue("name")
	existing, err := mgr.Store().Get(name)
	if err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if existing == nil {
		jsonError(w, "app not found: "+name, http.StatusNotFound)
		return
	}

	if err := mgr.Stop(name); err != nil {
		if strings.Contains(err.Error(), "not running") ||
			strings.Contains(err.Error(), "not registered") {
			jsonResponse(w, map[string]string{"status": "already stopped", "name": name})
			return
		}
		jsonError(w, err.Error(), http.StatusConflict)
		return
	}

	if !existing.Disabled {
		existing.Disabled = true
		if err := mgr.Store().Save(existing); err != nil {
			jsonError(w, "failed to persist app state: "+err.Error(), http.StatusInternalServerError)
			return
		}
	}

	h.deps.RecordAudit(r, "app.stop", name, true)
	h.maybeReload()
	jsonResponse(w, map[string]string{"status": "stopped", "name": name})
}

func (h *Handler) Restart(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	mgr := h.deps.AppsManager()
	if mgr == nil {
		jsonError(w, "apps manager not enabled", http.StatusNotImplemented)
		return
	}
	name := r.PathValue("name")
	existing, err := mgr.Store().Get(name)
	if err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if existing == nil {
		jsonError(w, "app not found: "+name, http.StatusNotFound)
		return
	}
	if existing.Disabled {
		existing.Disabled = false
		// Register, as Start does: saving alone left the manager's own copy
		// disabled, and it refused the start (F73132).
		if err := mgr.Register(existing); err != nil {
			jsonError(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	if err := mgr.Restart(name); err != nil {
		jsonError(w, err.Error(), http.StatusConflict)
		return
	}
	h.deps.RecordAudit(r, "app.restart", name, true)
	h.maybeReload()

	resp := map[string]any{"status": "restarted", "name": name}
	if err := mgr.WaitListening(name, listenTimeoutFor(storedApp(mgr, name))); err != nil {
		resp["listening"] = false
		resp["listening_warning"] = err.Error()
	} else {
		resp["listening"] = true
	}
	jsonResponse(w, resp)
}

func (h *Handler) Stats(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	mgr := h.deps.AppsManager()
	if mgr == nil {
		jsonError(w, "apps manager not enabled", http.StatusNotImplemented)
		return
	}
	name := r.PathValue("name")
	stats := mgr.Stats(name)
	if stats == nil {
		jsonError(w, "app not found: "+name, http.StatusNotFound)
		return
	}
	jsonResponse(w, stats)
}

func (h *Handler) Logs(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	mgr := h.deps.AppsManager()
	if mgr == nil {
		jsonError(w, "apps manager not enabled", http.StatusNotImplemented)
		return
	}
	name := r.PathValue("name")
	def, err := mgr.Store().Get(name)
	if err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if def == nil {
		jsonError(w, "app not found: "+name, http.StatusNotFound)
		return
	}

	logsDir := filepath.Join(filepath.Dir(def.WorkDir), "logs")
	logPath := filepath.Clean(filepath.Join(logsDir, name+".log"))
	buildLogPath := filepath.Clean(filepath.Join(logsDir, name+"-build.log"))
	if !strings.HasPrefix(logPath, logsDir+string(filepath.Separator)) {
		jsonError(w, "invalid log path", http.StatusForbidden)
		return
	}
	if !strings.HasPrefix(buildLogPath, logsDir+string(filepath.Separator)) {
		jsonError(w, "invalid build log path", http.StatusForbidden)
		return
	}

	if def.Runtime == apps.RuntimeDocker {
		// Docker keeps a container's output, there is no log file (F73271).
		if out, ok := apps.ContainerLog(name, 1000, logTailBytes); ok {
			if inst := mgr.Get(name); inst == nil || !inst.Running {
				// Down: the container may be from before a build that failed.
				if build, err := readLogTail(buildLogPath, logTailBytes); err == nil {
					out = "=== container ===\n" + out + "\n=== last image build ===\n" + string(build)
				}
			}
			jsonResponse(w, map[string]string{"log": out, "kind": "runtime"})
			return
		}
	}

	data, err := readLogTail(logPath, logTailBytes)
	if err == nil {
		jsonResponse(w, map[string]string{"log": string(data), "kind": "runtime"})
		return
	}

	buildData, berr := readLogTail(buildLogPath, logTailBytes)
	if berr == nil {
		jsonResponse(w, map[string]string{"log": string(buildData), "kind": "build"})
		return
	}

	jsonResponse(w, map[string]string{"log": "", "kind": "runtime"})
}

// logTailBytes is how much of an app log the Logs endpoint returns.
const logTailBytes = 100 * 1024

// readLogTail returns the last max bytes of path. App logs are append-only
// and never rotated, so reading the whole file just to slice off its tail
// would allocate as much memory as the log has grown.
func readLogTail(path string, max int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if size := fi.Size(); size > max {
		if _, err := f.Seek(size-max, io.SeekStart); err != nil {
			return nil, err
		}
	}
	return io.ReadAll(io.LimitReader(f, max))
}

// listenTimeout returns the probe timeout as a duration.
func listenTimeout() time.Duration {
	return time.Duration(listeningProbeTimeout)
}

// storedApp returns the stored definition of name, nil when unknown.
func storedApp(mgr *apps.Manager, name string) *apps.App {
	def, err := mgr.Store().Get(name)
	if err != nil {
		return nil
	}
	return def
}

// listenTimeoutFor is the probe window for one app: its startup_timeout when
// set, else the default (#135).
func listenTimeoutFor(def *apps.App) time.Duration {
	if def != nil && def.StartupTimeout > 0 {
		return time.Duration(def.StartupTimeout) * time.Second
	}
	return listenTimeout()
}
