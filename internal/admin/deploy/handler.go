// Package deploy provides admin API handlers for application deployment:
// manual deploy, webhook-triggered auto-deploy, deploy history, and
// deploy key generation. Extracted from the admin package following the
// established Deps-interface pattern.
package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/uwaserver/uwas/internal/apps"
)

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
	// Apps manager
	AppsManager() *apps.Manager
	// Config
	ConfigPath() string
	// Validation
	ValidateDeployConfig(def *apps.App) error
	// Reload
	Reload() error
	// App lifecycle (for post-deploy restart)
	// healthPath is probed after start ("" skips it); it is passed rather than
	// set on def because completing a deploy persists def (F66001).
	AppCompleteDeploy(name string, def *apps.App, skipStart bool, healthPath string) error
	AppRollback(ctx context.Context, name string, def *apps.App, rollbackSHA string, deployCfg apps.DeployConfig, env map[string]string, restart bool, logBuf LogSink) (bool, string, string)
}

// ── Types ──

// AppDeployResponse is returned by the deploy handler.
type AppDeployResponse struct {
	OK           bool   `json:"ok"`
	Message      string `json:"message,omitempty"`
	CommitSHA    string `json:"commit_sha,omitempty"`
	Error        string `json:"error,omitempty"`
	Log          string `json:"log,omitempty"` // legacy field for test compat
	LogTail      string `json:"log_tail,omitempty"`
	RolledBack   bool   `json:"rolled_back,omitempty"`
	RollbackSHA  string `json:"rollback_sha,omitempty"`
	RollbackNote string `json:"rollback_note,omitempty"`
}

// AppPreflightCheck is a single preflight check result.
// AppDeployPreflightResponse is the shape the dashboard consumes: a readiness
// flag plus the individual checks. Returning the bare check slice instead makes
// the Apps page read `.checks` off an array and crash on undefined.
type AppDeployPreflightResponse struct {
	OK     bool                `json:"ok"`
	Checks []AppPreflightCheck `json:"checks"`
	App    *apps.App           `json:"app,omitempty"`
}

type AppPreflightCheck struct {
	Name     string `json:"name,omitempty"`
	Label    string `json:"label"`
	OK       bool   `json:"ok"`
	Detail   string `json:"detail,omitempty"`
	Required bool   `json:"required,omitempty"`
}

// AppDeployKeyResponse is returned by the deploy key handler.
type AppDeployKeyResponse struct {
	PrivateKeyPath string `json:"private_key_path"`
	PublicKey      string `json:"public_key"`
}

// WebhookDeployStatus tracks the most recent webhook deploy outcome.
type WebhookDeployStatus struct {
	StartedAt    time.Time `json:"started_at"`
	Finished     time.Time `json:"finished_at,omitempty"`
	OK           bool      `json:"ok"`
	CommitSHA    string    `json:"commit_sha,omitempty"`
	Ref          string    `json:"ref,omitempty"`
	RolledBack   bool      `json:"rolled_back,omitempty"`
	RollbackSHA  string    `json:"rollback_sha,omitempty"`
	RollbackNote string    `json:"rollback_note,omitempty"`
	Error        string    `json:"error,omitempty"`
	LogTail      string    `json:"log_tail,omitempty"`
}

// DeployHistoryEntry is a single deploy history record.
type DeployHistoryEntry struct {
	Source       string    `json:"source"`
	StartedAt    time.Time `json:"started_at"`
	Finished     time.Time `json:"finished_at,omitempty"`
	OK           bool      `json:"ok"`
	Mode         string    `json:"mode,omitempty"`
	CommitSHA    string    `json:"commit_sha,omitempty"`
	Ref          string    `json:"ref,omitempty"`
	RolledBack   bool      `json:"rolled_back,omitempty"`
	RollbackSHA  string    `json:"rollback_sha,omitempty"`
	RollbackNote string    `json:"rollback_note,omitempty"`
	Error        string    `json:"error,omitempty"`
	LogTail      string    `json:"log_tail,omitempty"`
}

// Handler holds the deploy admin handlers and per-instance state.
type Handler struct {
	deps Deps

	// Per-app deploy locks for webhook serialization.
	deployLocks sync.Map // app name → *sync.Mutex

	// Last webhook deploy status per app.
	lastWebhookMu     sync.Mutex
	lastWebhookByName map[string]*WebhookDeployStatus

	// Deploy history per app (in-memory cache, persisted to disk).
	deployHistoryMu sync.Mutex
	deployHistory   map[string][]DeployHistoryEntry
}

// ErrAppUntouched is in the error of AppCompleteDeploy when the new version's
// image could not be built: the app still runs the previous version, and the
// rollback has only the sources to put back.
var ErrAppUntouched = errors.New("the new version was not started, the previous one keeps running")

// New creates a deploy Handler.
func New(deps Deps) *Handler {
	return &Handler{
		deps:              deps,
		lastWebhookByName: make(map[string]*WebhookDeployStatus),
		deployHistory:     make(map[string][]DeployHistoryEntry),
	}
}

// ── Helpers ──

func jsonResponse(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(data)
}

// jsonResponseStatus writes data as JSON with an explicit status. Content-Type
// must be set before WriteHeader: headers set afterwards are ignored and the
// body is served as sniffed text/plain.
func jsonResponseStatus(w http.ResponseWriter, code int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(data)
}

// nonPushEvent names the webhook event when the delivery is not a push. GitHub
// and GitLab announce the event type in a header; only a push may deploy, a
// `ping` (sent when the hook is created) or a star/issue/pull-request delivery
// must not restart a production app. Deliveries without either header (other
// providers, hand-made requests) are not classified and keep deploying.
func nonPushEvent(r *http.Request) string {
	if ev := r.Header.Get("X-GitHub-Event"); ev != "" && ev != "push" {
		return ev
	}
	if ev := r.Header.Get("X-Gitlab-Event"); ev != "" && ev != "Push Hook" {
		return ev
	}
	return ""
}

func jsonError(w http.ResponseWriter, msg string, code int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func (h *Handler) getDeployLock(name string) *sync.Mutex {
	if m, ok := h.deployLocks.Load(name); ok {
		return m.(*sync.Mutex)
	}
	m := &sync.Mutex{}
	actual, _ := h.deployLocks.LoadOrStore(name, m)
	return actual.(*sync.Mutex)
}

// ── Deploy handler ──

func (h *Handler) Deploy(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	appsMgr := h.deps.AppsManager()
	if appsMgr == nil {
		jsonError(w, "apps manager not enabled", http.StatusNotImplemented)
		return
	}
	name := r.PathValue("name")
	def, err := appsMgr.Store().Get(name)
	if err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if def == nil {
		jsonError(w, "app not found: "+name, http.StatusNotFound)
		return
	}

	var req struct {
		GitURL    string            `json:"git_url"`
		GitBranch *string           `json:"git_branch"`
		Branch    string            `json:"branch"`
		BuildCmd  *string           `json:"build_cmd"`
		Env       map[string]string `json:"env"`
		SSHKey    string            `json:"ssh_key_path"`
		GitToken  string            `json:"git_token"`
		Health    *string           `json:"health_path"`
		SkipStart bool              `json:"skip_start"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err != io.EOF {
		jsonError(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}

	// merge applies the request to the app's stored settings and validates.
	merge := func(def *apps.App) (apps.App, error) {
		validationDef := *def
		if req.GitURL != "" {
			validationDef.Deploy.GitURL = req.GitURL
		}
		// The dashboard and the app's stored deploy config name the field
		// "git_branch"; reading only the older "branch" deployed the stored or
		// default branch instead of the one requested (F64700).
		//
		// Branch, build command and health path are optional: sent empty they mean
		// "none, use the default", as the deploy form says; only a field left out
		// keeps the stored value (F73207).
		if req.Branch != "" && (req.GitBranch == nil || *req.GitBranch == "") {
			req.GitBranch = &req.Branch
		}
		if req.GitBranch != nil {
			validationDef.Deploy.GitBranch = *req.GitBranch
		}
		if req.BuildCmd != nil {
			validationDef.Deploy.BuildCmd = *req.BuildCmd
		}
		if req.SSHKey != "" {
			validationDef.Deploy.SSHKeyPath = req.SSHKey
		}
		if req.GitToken != "" {
			validationDef.Deploy.GitToken = req.GitToken
		}
		// The deploy modal sends health_path with the other one-off overrides; it
		// was dropped and the stored path (or none) gated the deploy (F66001).
		if req.Health != nil {
			validationDef.Deploy.HealthPath = *req.Health
		}
		if req.Env != nil {
			validationDef.Env = apps.EnvFromMap(req.Env)
		}
		if err := h.deps.ValidateDeployConfig(&validationDef); err != nil {
			return validationDef, err
		}
		return validationDef, validateDockerGitDeploy(&validationDef)
	}
	if _, err := merge(def); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Acquire per-app lock.
	lock := h.getDeployLock(name)
	lock.Lock()
	defer lock.Unlock()

	// The deploy below runs detached from the request (F7120), so a request that
	// queued behind another deploy and whose client gave up meanwhile must not
	// start one: repeated clicks would each run a full fetch, build and restart.
	if r.Context().Err() != nil {
		jsonError(w, "deploy not started: client disconnected while waiting", http.StatusServiceUnavailable)
		return
	}

	// The app as stored now, like the webhook path: while this request waited
	// for another deploy it may have been edited, or deleted, in which case the
	// repository was fetched and built once more for nothing (F73701).
	if def, err = appsMgr.Store().Get(name); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if def == nil {
		jsonError(w, "app not found: "+name, http.StatusNotFound)
		return
	}
	validationDef, err := merge(def)
	if err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}

	startedAt := time.Now() // once the lock is held, like the webhook path (F72821)

	stream := wantsDeployStream(r)
	var flusher http.Flusher
	if stream {
		var ok bool
		flusher, ok = w.(http.Flusher)
		if !ok {
			stream = false
		}
	}

	logBuf := &LiveLog{}
	if stream {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
		flusher.Flush()
		logBuf.Emit = func(chunk string) {
			writeDeploySSE(w, flusher, map[string]any{"type": "log", "text": chunk})
		}
	}

	respond := func(resp *AppDeployResponse) {
		if stream {
			writeDeploySSE(w, flusher, map[string]any{"type": "done", "result": resp})
			return
		}
		jsonResponse(w, resp)
	}

	// Not r.Context(): a client that disconnects (closed tab, proxy timeout)
	// would cancel the git/build commands halfway and the rollback that undoes
	// a failed deploy, leaving the app on a half-built revision (F7120). The
	// per-app lock is held until the deploy ends either way.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Minute)
	defer cancel()
	rollbackSHA := currentGitSHA(ctx, def.WorkDir)

	// Merge env.
	env := def.Env
	if req.Env != nil {
		env = apps.EnvFromMap(req.Env)
	}
	envMap := env.Map()

	// runDeployCore falls back to the app's own settings for an empty value, so
	// it gets the merged ones (F73207).
	runDef := *def
	runDef.Deploy = validationDef.Deploy
	if err := runDeployCore(ctx, &runDef, validationDef.Deploy.GitURL, validationDef.Deploy.GitBranch, validationDef.Deploy.BuildCmd, validationDef.Deploy.SSHKeyPath, validationDef.Deploy.GitToken, envMap, logBuf); err != nil {
		resp := &AppDeployResponse{OK: false, Error: err.Error(), Log: logBuf.String(), LogTail: tailString(logBuf.String(), 4096)}
		if rollbackSHA != "" {
			// The pull/build failed before the app was touched: the rollback
			// only restores the old commit and leaves the running app serving,
			// as the webhook path does. Restarting bounced it onto what the
			// failed build left behind (F65200).
			rb, rbSHA, rbNote := h.deps.AppRollback(ctx, name, def, rollbackSHA, validationDef.Deploy, cloneStringMap(envMap), false, logBuf)
			resp.RolledBack = rb
			resp.RollbackSHA = rbSHA
			resp.RollbackNote = rbNote
			resp.Error += " (rollback: " + rbSHA + " " + rbNote + ")"
		}
		h.deps.RecordAudit(r, "app.deploy", name+" error: "+err.Error(), false)
		h.recordHistory(name, DeployHistoryEntry{
			Source: "manual", StartedAt: startedAt, Finished: time.Now(),
			OK: false, Error: resp.Error, LogTail: tailString(logBuf.String(), 2048),
			RolledBack: resp.RolledBack, RollbackSHA: resp.RollbackSHA, RollbackNote: resp.RollbackNote,
		})
		respond(resp)
		return
	}

	commitSHA := ""
	if sha, err := runOutput(ctx, def.WorkDir, "git", "rev-parse", "HEAD"); err == nil {
		commitSHA = strings.TrimSpace(sha)
	}

	if err := h.deps.AppCompleteDeploy(name, def, req.SkipStart, validationDef.Deploy.HealthPath); err != nil {
		resp := &AppDeployResponse{OK: false, CommitSHA: commitSHA, Error: err.Error(), Log: logBuf.String(), LogTail: tailString(logBuf.String(), 4096), RollbackSHA: rollbackSHA}
		if rollbackSHA != "" {
			// skip_start asked for the app to stay stopped; the rollback must
			// not start it either (F65201).
			rb, rbSHA, rbNote := h.deps.AppRollback(ctx, name, def, rollbackSHA, validationDef.Deploy, cloneStringMap(envMap), !req.SkipStart && !errors.Is(err, ErrAppUntouched), logBuf)
			resp.RolledBack = rb
			resp.Error += " (rollback: " + rbSHA + " " + rbNote + ")"
			resp.RollbackSHA = rbSHA
			resp.RollbackNote = rbNote
		}
		h.deps.RecordAudit(r, "app.deploy", name+" post-deploy error: "+err.Error(), false)
		h.recordHistory(name, DeployHistoryEntry{
			Source: "manual", StartedAt: startedAt, Finished: time.Now(),
			OK: false, CommitSHA: commitSHA, Error: resp.Error, LogTail: tailString(logBuf.String(), 2048),
			RolledBack: resp.RolledBack, RollbackSHA: resp.RollbackSHA, RollbackNote: resp.RollbackNote,
		})
		respond(resp)
		return
	}

	used := validationDef.Deploy
	if err := h.storeFirstGitSource(name, apps.DeployConfig{
		GitURL: req.GitURL, GitBranch: used.GitBranch, BuildCmd: used.BuildCmd,
		HealthPath: used.HealthPath, SSHKeyPath: req.SSHKey, GitToken: req.GitToken,
	}); err != nil {
		h.deps.LogError("saving the git source after deploy failed", "app", name, "error", err)
	}

	h.deps.RecordAudit(r, "app.deploy", name+" @ "+commitSHA, true)
	h.recordHistory(name, DeployHistoryEntry{
		Source: "manual", StartedAt: startedAt, Finished: time.Now(),
		OK: true, CommitSHA: commitSHA, LogTail: tailString(logBuf.String(), 2048),
	})
	if err := h.deps.Reload(); err != nil {
		h.deps.LogError("reload after deploy failed", "error", err)
	}
	respond(&AppDeployResponse{
		OK: true, CommitSHA: commitSHA, Message: "deployed successfully",
		Log: logBuf.String(), LogTail: tailString(logBuf.String(), 2048),
	})
}

// storeFirstGitSource keeps the git settings of the first successful manual
// deploy for the webhook, which otherwise answers "run /deploy first" forever
// (F73135). An app that already has a source is left alone: there the request's
// values are one-off overrides (F66001).
func (h *Handler) storeFirstGitSource(name string, used apps.DeployConfig) error {
	if used.GitURL == "" {
		return nil
	}
	store := h.deps.AppsManager().Store()
	cur, err := store.Get(name) // as stored now, not the pre-deploy snapshot
	if err != nil {
		return err
	}
	if cur == nil || cur.Deploy.GitURL != "" {
		return nil
	}
	for _, f := range []struct {
		dst *string
		val string
	}{
		{&cur.Deploy.GitURL, used.GitURL},
		{&cur.Deploy.GitBranch, used.GitBranch},
		{&cur.Deploy.BuildCmd, used.BuildCmd},
		{&cur.Deploy.HealthPath, used.HealthPath},
		{&cur.Deploy.SSHKeyPath, used.SSHKeyPath},
		{&cur.Deploy.GitToken, used.GitToken},
	} {
		if f.val != "" {
			*f.dst = f.val
		}
	}
	if err := h.deps.ValidateDeployConfig(cur); err != nil {
		return err
	}
	return store.Save(cur)
}

func wantsDeployStream(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), "text/event-stream")
}

func writeDeploySSE(w http.ResponseWriter, flusher http.Flusher, payload map[string]any) {
	b, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
	if flusher != nil {
		flusher.Flush()
	}
}

func (h *Handler) DeployPreflight(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	appsMgr := h.deps.AppsManager()
	if appsMgr == nil {
		jsonError(w, "apps manager not enabled", http.StatusNotImplemented)
		return
	}
	name := r.PathValue("name")
	def, err := appsMgr.Store().Get(name)
	if err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if def == nil {
		jsonError(w, "app not found: "+name, http.StatusNotFound)
		return
	}
	checks := appDeployPreflight(def)
	// Ready only when every REQUIRED check passes; optional ones are advisory
	// and must not block a deploy.
	ok := true
	for _, check := range checks {
		if check.Required && !check.OK {
			ok = false
			break
		}
	}
	jsonResponse(w, AppDeployPreflightResponse{
		OK:     ok,
		Checks: checks,
		App:    appForPreflightResponse(def),
	})
}

// appForPreflightResponse copies the definition with credentials cleared.
// The preflight payload goes to the browser, and stored credentials must not
// leave the server.  Deep-copy the Deploy struct so zeroing fields does not
// mutate the original in the store (shallow copy out := *a shares the Deploy
// pointer).
func appForPreflightResponse(a *apps.App) *apps.App {
	if a == nil {
		return nil
	}
	// Copy every value field explicitly so that zeroing sensitive Deploy fields
	// does NOT mutate the original in the store (a shallow "out := *a" would
	// share the embedded Deploy struct — zeroing GitToken/WebhookSecret/SSHKeyPath
	// would destroy the stored credentials on every GET).
	return &apps.App{
		Name:        a.Name,
		WorkDir:     a.WorkDir,
		AutoRestart: a.AutoRestart,
		// Without build args and extra args, as the app endpoints answer: they
		// can carry secrets (F73139).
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
		Port: a.Port,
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
		Env: a.Env,
	}
}

// ── Webhook handler ──

func (h *Handler) Webhook(w http.ResponseWriter, r *http.Request) {
	appsMgr := h.deps.AppsManager()
	if appsMgr == nil {
		jsonError(w, "apps manager not enabled", http.StatusNotImplemented)
		return
	}
	name := r.PathValue("name")
	def, err := appsMgr.Store().Get(name)
	if err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if def == nil {
		jsonError(w, "not found", http.StatusNotFound)
		return
	}
	if def.Deploy.WebhookSecret == "" {
		jsonError(w, "webhooks are not enabled for this app", http.StatusForbidden)
		return
	}
	if def.Deploy.GitURL == "" {
		jsonError(w, "no git source configured; run /deploy first", http.StatusConflict)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 5<<20))
	if err != nil {
		jsonError(w, "read body: "+err.Error(), http.StatusBadRequest)
		return
	}
	if !verifyWebhookSignature(r, body, def.Deploy.WebhookSecret) {
		jsonError(w, "signature mismatch", http.StatusUnauthorized)
		return
	}
	if ev := nonPushEvent(r); ev != "" {
		h.deps.RecordAudit(r, "app.webhook.skip", fmt.Sprintf("%s event=%s", name, ev), true)
		jsonResponseStatus(w, http.StatusAccepted, map[string]any{
			"status": "skipped",
			"reason": fmt.Sprintf("%q events do not deploy; only pushes do", ev),
		})
		return
	}
	ref := extractPushRef(webhookPayloadJSON(r, body))
	// Only a branch push names a branch, and the whole remainder of the ref
	// is its name: "refs/heads/release/1.x" is branch "release/1.x". Taking
	// the last path segment instead made slash branches unmatchable and let
	// "refs/heads/feature/main" or the tag "refs/tags/main" pass as "main".
	branch := strings.TrimPrefix(ref, "refs/heads/")
	if branch == ref {
		branch = ""
	}
	wantBranch := def.Deploy.BranchFilter
	if wantBranch == "" {
		wantBranch = def.Deploy.GitBranch
	}
	// branch_filter / git_branch must fail CLOSED. The previous guard also
	// required `branch != ""`, so any event whose ref could not be read —
	// a GitHub `ping`, a payload shape the parser does not recognise, or
	// any non-push event that reached this endpoint — left branch empty,
	// made the whole condition false, and ran a full deploy. An event the
	// filter cannot vouch for must never satisfy it.
	if wantBranch != "" && branch != wantBranch {
		h.deps.RecordAudit(r, "app.webhook.skip",
			fmt.Sprintf("%s ref=%s want=%s", name, ref, wantBranch), true)
		jsonResponseStatus(w, http.StatusAccepted, map[string]any{
			"status": "skipped",
			"reason": fmt.Sprintf("push was on %q, app tracks %q", branch, wantBranch),
		})
		return
	}
	h.deps.RecordAudit(r, "app.webhook.accept",
		fmt.Sprintf("%s ref=%s", name, ref), true)
	go h.runWebhookDeploy(name, ref)
	jsonResponseStatus(w, http.StatusAccepted, map[string]any{
		"status": "accepted",
		"name":   name,
		"ref":    ref,
	})
}

func (h *Handler) WebhookStatus(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	name := r.PathValue("name")
	h.lastWebhookMu.Lock()
	st := h.lastWebhookByName[name]
	h.lastWebhookMu.Unlock()
	if st == nil {
		jsonResponse(w, map[string]any{"name": name, "status": "no webhook deploys yet"})
		return
	}
	jsonResponse(w, st)
}

func (h *Handler) DeployHistory(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) {
		return
	}
	name := r.PathValue("name")
	appsMgr := h.deps.AppsManager()
	// Read and cached under one lock: an entry recorded between the two was
	// replaced by the older list, and lost on disk at the next deploy (F72820).
	h.deployHistoryMu.Lock()
	history := append([]DeployHistoryEntry{}, h.deployHistory[name]...)
	if len(history) == 0 && appsMgr != nil {
		if loaded := loadDeployHistory(appsMgr.Store().Dir, name); len(loaded) > 0 {
			history = loaded
			h.deployHistory[name] = append([]DeployHistoryEntry(nil), history...)
		}
	}
	h.deployHistoryMu.Unlock()
	jsonResponse(w, map[string]any{
		"name":  name,
		"items": history,
	})
}

// ForgetApp drops everything deploy keeps for a deleted app: the in-memory
// history and last webhook status, the persisted history file and the
// generated deploy key directory. Without it an app re-created under the same
// name inherits the old history and the old private key stays on disk.
func (h *Handler) ForgetApp(storeDir, name string) {
	validPath := storeDir != "" && name != "" && name == filepath.Base(name)
	// The cached history and its file go under one lock: a history view between
	// the two cached the deleted app's entries again (F72840).
	h.deployHistoryMu.Lock()
	delete(h.deployHistory, name)
	if validPath {
		if p := deployHistoryPath(storeDir, name); p != "" {
			if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
				log.Printf("deploy history remove failed: name=%s error=%v", name, err)
			}
		}
	}
	h.deployHistoryMu.Unlock()
	h.lastWebhookMu.Lock()
	delete(h.lastWebhookByName, name)
	h.lastWebhookMu.Unlock()
	if !validPath {
		return
	}
	if err := os.RemoveAll(filepath.Join(storeDir, "deploy-keys", name)); err != nil {
		log.Printf("deploy key remove failed: name=%s error=%v", name, err)
	}
}

// RunWebhookDeploy is exported for the admin adapter.
func (h *Handler) RunWebhookDeploy(name, ref string) { h.runWebhookDeploy(name, ref) }

// appDeleted reports whether the app store positively no longer holds name. A
// deploy already running when its app is deleted would otherwise record its
// result after ForgetApp cleared it, and an app re-created under that name
// would inherit the entry (F1751). A store error is not "deleted".
func (h *Handler) appDeleted(name string) bool {
	appsMgr := h.deps.AppsManager()
	if appsMgr == nil {
		return false
	}
	def, err := appsMgr.Store().Get(name)
	return err == nil && def == nil
}

func (h *Handler) recordHistory(name string, entry DeployHistoryEntry) {
	appsMgr := h.deps.AppsManager()
	// Checked, cached and written under the lock ForgetApp takes, so an entry
	// is either refused or cleared with the rest (F72840).
	h.deployHistoryMu.Lock()
	defer h.deployHistoryMu.Unlock()
	if h.appDeleted(name) {
		return
	}
	prev := h.deployHistory[name]
	if len(prev) == 0 && appsMgr != nil {
		// First deploy since the server started: continue the persisted history
		// instead of overwriting it with this one entry (F72771).
		prev = loadDeployHistory(appsMgr.Store().Dir, name)
	}
	items := append([]DeployHistoryEntry{entry}, prev...)
	if len(items) > 20 {
		items = items[:20]
	}
	h.deployHistory[name] = items
	if appsMgr != nil {
		if err := persistDeployHistory(appsMgr.Store().Dir, name, items); err != nil {
			log.Printf("deploy history persist failed: name=%s error=%v", name, err)
		}
	}
}

func (h *Handler) recordLastWebhook(name string, status *WebhookDeployStatus) {
	h.lastWebhookMu.Lock()
	defer h.lastWebhookMu.Unlock()
	if h.appDeleted(name) {
		return
	}
	h.lastWebhookByName[name] = status
}

func (h *Handler) runWebhookDeploy(name, ref string) {
	defer func() {
		if rec := recover(); rec != nil {
			h.deps.LogError("webhook deploy panic", "app", name, "panic", rec)
		}
	}()

	lock := h.getDeployLock(name)
	lock.Lock()
	defer lock.Unlock()

	status := &WebhookDeployStatus{
		StartedAt: time.Now(),
		Ref:       ref,
	}

	appsMgr := h.deps.AppsManager()
	def, err := appsMgr.Store().Get(name)
	if err != nil || def == nil {
		status.OK = false
		status.Error = "app disappeared between webhook and deploy"
		status.Finished = time.Now()
		h.recordLastWebhook(name, status)
		h.recordHistory(name, DeployHistoryEntry{
			Source: "webhook", StartedAt: status.StartedAt, Finished: status.Finished,
			OK: false, Ref: ref, Error: status.Error,
		})
		return
	}

	if def.WorkDir == "" {
		status.OK = false
		status.Error = "app has no work_dir resolved"
		status.Finished = time.Now()
		h.recordLastWebhook(name, status)
		h.recordHistory(name, DeployHistoryEntry{
			Source: "webhook", StartedAt: status.StartedAt, Finished: status.Finished,
			OK: false, Ref: ref, Error: status.Error,
		})
		return
	}
	if err := validateDockerGitDeploy(def); err != nil {
		status.OK = false
		status.Error = err.Error()
		status.Finished = time.Now()
		h.recordLastWebhook(name, status)
		h.recordHistory(name, DeployHistoryEntry{
			Source: "webhook", StartedAt: status.StartedAt, Finished: status.Finished,
			OK: false, Ref: ref, Error: status.Error,
		})
		return
	}

	logBuf := &strings.Builder{}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	rollbackSHA := currentGitSHA(ctx, def.WorkDir)

	if err := runDeployCore(ctx, def, def.Deploy.GitURL, def.Deploy.GitBranch, def.Deploy.BuildCmd, def.Deploy.SSHKeyPath, def.Deploy.GitToken, def.Env.Map(), logBuf); err != nil {
		status.OK = false
		status.Error = err.Error()
		if rollbackSHA != "" {
			status.RolledBack, status.RollbackSHA, status.RollbackNote = h.deps.AppRollback(ctx, name, def, rollbackSHA, def.Deploy, cloneStringMap(def.Env.Map()), false, logBuf)
		}
		status.LogTail = tailString(logBuf.String(), 4096)
		status.Finished = time.Now()
		h.recordLastWebhook(name, status)
		h.recordHistory(name, DeployHistoryEntry{
			Source: "webhook", StartedAt: status.StartedAt, Finished: status.Finished,
			OK: false, Ref: ref, Error: status.Error,
			RolledBack: status.RolledBack, RollbackSHA: status.RollbackSHA, RollbackNote: status.RollbackNote,
			LogTail: status.LogTail,
		})
		return
	}

	if sha, err := runOutput(ctx, def.WorkDir, "git", "rev-parse", "HEAD"); err == nil {
		status.CommitSHA = strings.TrimSpace(sha)
	}

	// An app the operator stopped stays stopped until the operator starts it:
	// the push deploys its code but must not clear Disabled and start it
	// (F66501).
	keepStopped := def.Disabled
	if err := h.deps.AppCompleteDeploy(name, def, keepStopped, def.Deploy.HealthPath); err != nil {
		status.OK = false
		status.Error = err.Error()
		if rollbackSHA != "" {
			status.RolledBack, status.RollbackSHA, status.RollbackNote = h.deps.AppRollback(ctx, name, def, rollbackSHA, def.Deploy, cloneStringMap(def.Env.Map()), !keepStopped && !errors.Is(err, ErrAppUntouched), logBuf)
		}
		status.LogTail = tailString(logBuf.String(), 4096)
		status.Finished = time.Now()
		h.recordLastWebhook(name, status)
		h.recordHistory(name, DeployHistoryEntry{
			Source: "webhook", StartedAt: status.StartedAt, Finished: status.Finished,
			OK: false, CommitSHA: status.CommitSHA, Ref: ref, Error: status.Error,
			RolledBack: status.RolledBack, RollbackSHA: status.RollbackSHA, RollbackNote: status.RollbackNote,
			LogTail: status.LogTail,
		})
		return
	}

	status.OK = true
	status.LogTail = tailString(logBuf.String(), 2048)
	status.Finished = time.Now()
	h.recordLastWebhook(name, status)
	h.recordHistory(name, DeployHistoryEntry{
		Source: "webhook", StartedAt: status.StartedAt, Finished: status.Finished,
		OK: true, CommitSHA: status.CommitSHA, Ref: ref, LogTail: status.LogTail,
	})
	if err := h.deps.Reload(); err != nil {
		h.deps.LogError("webhook deploy ok but reload failed", "app", name, "error", err)
	}
	h.deps.LogInfo("webhook deploy ok",
		"app", name, "commit", status.CommitSHA, "duration", status.Finished.Sub(status.StartedAt))
}

func (h *Handler) GenerateDeployKey(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) || !h.deps.RequirePin(w, r) {
		return
	}
	appsMgr := h.deps.AppsManager()
	if appsMgr == nil {
		jsonError(w, "apps manager not enabled", http.StatusNotImplemented)
		return
	}
	name := r.PathValue("name")
	def, err := appsMgr.Store().Get(name)
	if err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if def == nil {
		jsonError(w, "app not found: "+name, http.StatusNotFound)
		return
	}
	// Validate the config the new key path will produce BEFORE generating:
	// generating replaces the existing id_ed25519, so a request rejected
	// afterwards had already destroyed the deploy key registered with the
	// git host without returning the new public key (F4700).
	if storeDir := appsMgr.Store().Dir; storeDir != "" {
		probe := *def
		probe.Deploy.SSHKeyPath = filepath.Join(deployKeyDir(storeDir, name), "id_ed25519")
		if err := h.deps.ValidateDeployConfig(&probe); err != nil {
			h.deps.RecordAudit(r, "app.deploy_key", "error: "+err.Error(), false)
			jsonError(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	privatePath, tmpPath, publicKey, err := generateAppDeployKey(appsMgr.Store().Dir, name)
	if err != nil {
		h.deps.RecordAudit(r, "app.deploy_key", "error: "+err.Error(), false)
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// The staged key replaces the live one only after the config is saved
	// (F5001); every earlier exit discards it.
	def.Deploy.SSHKeyPath = privatePath
	if err := h.deps.ValidateDeployConfig(def); err != nil {
		_ = os.Remove(tmpPath)
		h.deps.RecordAudit(r, "app.deploy_key", "error: "+err.Error(), false)
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := appsMgr.Store().Save(def); err != nil {
		_ = os.Remove(tmpPath)
		h.deps.RecordAudit(r, "app.deploy_key", "error: "+err.Error(), false)
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := os.Rename(tmpPath, privatePath); err != nil {
		_ = os.Remove(tmpPath)
		h.deps.RecordAudit(r, "app.deploy_key", "error: install deploy private key: "+err.Error(), false)
		jsonError(w, "install deploy private key: "+err.Error(), http.StatusInternalServerError)
		return
	}
	h.deps.RecordAudit(r, "app.deploy_key", name, true)
	jsonResponse(w, AppDeployKeyResponse{
		PrivateKeyPath: privatePath,
		PublicKey:      publicKey,
	})
}
