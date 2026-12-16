// Package deploy handles git-based and Docker-based application deployment.
// Supports: git clone → build → restart, Dockerfile build → container run → proxy.
package deploy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/uwaserver/uwas/internal/childenv"
	"github.com/uwaserver/uwas/internal/logger"
)

// containerOwnerLabel records which domain a deploy container belongs to.
const containerOwnerLabel = "uwas.domain"

// Testable hooks — can be overridden in tests to mock command execution.
var (
	runCmdFn     = runCmdImpl
	runShellFn   = runShellImpl
	waitForAppFn = waitForAppImpl
)

// DeployRequest describes a deployment action.
type DeployRequest struct {
	Domain        string            `json:"domain"`
	GitURL        string            `json:"git_url,omitempty"`        // e.g. https://github.com/user/repo.git
	GitBranch     string            `json:"git_branch,omitempty"`     // default: main
	BuildCmd      string            `json:"build_cmd,omitempty"`      // e.g. "npm install && npm run build"; "skip"/"none" to disable
	SSHKeyPath    string            `json:"ssh_key_path,omitempty"`   // path to SSH private key for private repos
	GitToken      string            `json:"git_token,omitempty"`      // GitHub/GitLab personal access token
	DockerFile    string            `json:"dockerfile,omitempty"`     // path to Dockerfile (enables Docker mode)
	DockerPort    int               `json:"docker_port,omitempty"`    // container internal port (e.g. 3000)
	DockerNetwork string            `json:"docker_network,omitempty"` // docker network mode: "bridge", "host", or custom network name
	AppPort       int               `json:"app_port,omitempty"`       // app listen port for health check (auto-detected if 0)
	Env           map[string]string `json:"env,omitempty"`            // environment variables for build/run
}

// DeployStatus tracks a deployment.
type DeployStatus struct {
	Domain    string    `json:"domain"`
	Status    string    `json:"status"` // "deploying", "building", "running", "failed"
	GitURL    string    `json:"git_url,omitempty"`
	GitBranch string    `json:"git_branch,omitempty"`
	CommitSHA string    `json:"commit_sha,omitempty"`
	Mode      string    `json:"mode"` // "git", "docker"
	Log       string    `json:"log"`
	AppPort   int       `json:"app_port,omitempty"` // port the app listens on (for health check)
	StartedAt time.Time `json:"started_at"`
	Duration  string    `json:"duration,omitempty"`
	Error     string    `json:"error,omitempty"`
}

// Manager handles deployments.
type Manager struct {
	mu       sync.RWMutex
	deploys  map[string]*DeployStatus // domain → status
	cancelCh map[string]chan struct{} // domain → cancellation channel
	logger   *logger.Logger
}

// New creates a deploy manager.
func New(log *logger.Logger) *Manager {
	return &Manager{
		deploys:  make(map[string]*DeployStatus),
		cancelCh: make(map[string]chan struct{}),
		logger:   log,
	}
}

// Deploy performs a git clone/pull → build → signals the app manager to restart.
// Returns immediately; deployment runs in background. Poll Status() for progress.
// safeGitURL rejects dangerous git transport protocols (ext::, file://) and
// ensures URLs are HTTPS, SSH, or git@ URIs only.
func safeGitURL(u string) error {
	if u == "" {
		return nil
	}
	lower := strings.ToLower(u)
	// Reject dangerous protocols
	if strings.HasPrefix(lower, "ext::") {
		return fmt.Errorf("ext:: protocol not allowed in git URLs")
	}
	if strings.HasPrefix(lower, "file://") {
		return fmt.Errorf("file:// protocol not allowed in git URLs")
	}
	// Reject command-line option injection in URLs
	if strings.Contains(lower, "--upload-pack") || strings.Contains(lower, "--receive-pack") {
		return fmt.Errorf("git option injection not allowed")
	}
	// Whitelist allowed schemes: https://, ssh://, git@
	if !strings.HasPrefix(lower, "https://") && !strings.HasPrefix(lower, "ssh://") && !strings.HasPrefix(lower, "git@") {
		return fmt.Errorf("only https://, ssh://, and git@ URIs are allowed")
	}
	return nil
}

// safeBranch validates a git branch name (no shell metacharacters).
func safeBranch(b string) bool {
	for _, c := range b {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '/') {
			return false
		}
	}
	return true
}

func (m *Manager) Deploy(req DeployRequest, appRoot string, onComplete func(err error)) {
	// Validate git URL — reject dangerous protocols
	if err := safeGitURL(req.GitURL); err != nil {
		if onComplete != nil {
			onComplete(err)
		}
		return
	}

	branch := req.GitBranch
	if branch == "" {
		branch = "main"
	}
	if !safeBranch(branch) {
		if onComplete != nil {
			onComplete(fmt.Errorf("invalid branch name"))
		}
		return
	}

	mode := "git"
	if req.DockerFile != "" {
		mode = "docker"
	}

	status := &DeployStatus{
		Domain:    req.Domain,
		Status:    "deploying",
		GitURL:    req.GitURL,
		GitBranch: branch,
		Mode:      mode,
		// Carry the caller-supplied port so the git-mode health check below
		// actually runs; without this it stayed 0 and the check was skipped,
		// reporting a crashed app as "running". Auto-detection may still
		// overwrite it later for docker mode.
		AppPort:   req.AppPort,
		StartedAt: time.Now(),
	}

	// Concurrent deploy guard: reject if domain already deploying/building
	m.mu.Lock()
	if existing, ok := m.deploys[req.Domain]; ok {
		if existing.Status == "deploying" || existing.Status == "building" {
			m.mu.Unlock()
			if onComplete != nil {
				onComplete(fmt.Errorf("deployment already in progress for domain %s", req.Domain))
			}
			return
		}
	}
	m.deploys[req.Domain] = status
	// Create cancellation channel for this deploy. Capture it in a local so the
	// deploy goroutine selects on the channel directly and never reads the
	// shared cancelCh map without the lock — a concurrent map read (here) vs.
	// the delete() in CancelDeploy/defer is a fatal, unrecoverable panic.
	cancelCh := make(chan struct{})
	m.cancelCh[req.Domain] = cancelCh
	m.mu.Unlock()

	go func() {
		var log strings.Builder
		var err error

		defer func() {
			m.mu.Lock()
			delete(m.cancelCh, req.Domain)
			status.Duration = time.Since(status.StartedAt).Truncate(time.Millisecond).String()
			status.Log = log.String()
			if err != nil {
				status.Status = "failed"
				status.Error = err.Error()
			} else {
				status.Status = "running"
			}
			m.mu.Unlock()
			if m.logger != nil {
				if err != nil {
					m.logger.Error("deploy failed", "domain", req.Domain, "error", err)
				} else {
					m.logger.Info("deploy complete", "domain", req.Domain, "duration", status.Duration)
				}
			}
			if onComplete != nil {
				onComplete(err)
			}
		}()

		if mode == "docker" {
			err = m.deployDockerCancellable(req, appRoot, cancelCh, status, &log)
		} else {
			err = m.deployGit(req, appRoot, branch, cancelCh, status, &log)
		}
	}()
}

func (m *Manager) deployGit(req DeployRequest, appRoot, branch string, cancelCh <-chan struct{}, status *DeployStatus, log *strings.Builder) error {
	// Step 1: Git clone or pull
	m.mu.Lock()
	status.Status = "deploying"
	m.mu.Unlock()
	gitDir := filepath.Join(appRoot, ".git")

	// Build git environment for private repo access
	gitEnv := make(map[string]string)
	for k, v := range req.Env {
		gitEnv[k] = v
	}
	// Restrict git protocols to prevent command execution via ext::
	gitEnv["GIT_ALLOW_PROTOCOL"] = "https:ssh:git"
	// An incomplete .git must not make git discover and mutate a parent repo.
	absAppRoot, err := filepath.Abs(appRoot)
	if err != nil {
		return fmt.Errorf("resolve app root: %w", err)
	}
	gitEnv["GIT_CEILING_DIRECTORIES"] = filepath.Dir(absAppRoot)

	// SSH key auth: GIT_SSH_COMMAND with -i flag
	if req.SSHKeyPath != "" {
		// Sanitize: must be absolute, no traversal, must exist
		cleanKey := filepath.Clean(req.SSHKeyPath)
		if !filepath.IsAbs(cleanKey) || strings.Contains(cleanKey, "..") {
			return fmt.Errorf("invalid SSH key path: must be absolute")
		}
		if _, err := os.Stat(cleanKey); err != nil {
			return fmt.Errorf("SSH key not found: %s", cleanKey)
		}
		quotedKey := "'" + strings.ReplaceAll(cleanKey, "'", "'\\''") + "'"
		gitEnv["GIT_SSH_COMMAND"] = fmt.Sprintf("ssh -i %s -o StrictHostKeyChecking=accept-new -o UserKnownHostsFile=/dev/null", quotedKey)
		log.WriteString("Using SSH key: " + cleanKey + "\n")
	}

	// Token auth: rewrite HTTPS URL to include token
	gitURL := req.GitURL
	hasToken := req.GitToken != "" && gitURL != ""
	if hasToken {
		// Keep the token off the git argv and out of .git/config: git rewrites
		// the plain URL to the authenticated one from the environment
		// (GIT_CONFIG_COUNT needs git >= 2.31).
		if authURL := injectTokenInURL(gitURL, req.GitToken); authURL != gitURL {
			gitEnv["GIT_CONFIG_COUNT"] = "1"
			gitEnv["GIT_CONFIG_KEY_0"] = "url." + authURL + ".insteadOf"
			gitEnv["GIT_CONFIG_VALUE_0"] = gitURL
		}
		log.WriteString("Using access token for authentication\n")
	}

	// redactURL strips embedded tokens from URLs for safe logging
	redactURL := func(s string) string {
		if !hasToken || req.GitToken == "" {
			return s
		}
		return strings.ReplaceAll(s, req.GitToken, "***")
	}

	if _, err := os.Stat(gitDir); err == nil {
		// Existing repo — fetch + reset
		// Repoint origin at the configured URL: fetch uses the stored remote,
		// and the token rewrite below only applies when it equals gitURL.
		if gitURL != "" {
			runCmd(appRoot, gitEnv, "git", "remote", "set-url", "origin", gitURL)
		}
		if n := clearStaleGitLocks(gitDir, 30*time.Second); n > 0 {
			log.WriteString(fmt.Sprintf("cleared %d stale git lock file(s)\n", n))
		}
		log.WriteString("$ git fetch origin\n")
		if out, err := runCmd(appRoot, gitEnv, "git", "fetch", "origin"); err != nil {
			if isGitLockErr(err, out) {
				_ = clearStaleGitLocks(gitDir, 0)
				log.WriteString("retrying fetch after clearing git lock files\n")
				out, err = runCmd(appRoot, gitEnv, "git", "fetch", "origin")
			}
			if err != nil {
				return fmt.Errorf("git fetch: %w\n%s", err, redactURL(out))
			}
		}
		log.WriteString("$ git reset --hard origin/" + branch + "\n")
		// No "--" here: git would treat the ref as a pathspec and refuse
		// ("Cannot do hard reset with paths"). branch is validated by safeBranch.
		if out, err := runCmd(appRoot, gitEnv, "git", "reset", "--hard", "origin/"+branch); err != nil {
			return fmt.Errorf("git reset: %w\n%s", err, redactURL(out))
		}
	} else if gitURL != "" {
		// Fresh clone
		log.WriteString("$ git clone -b " + branch + " <repo>\n")
		if out, err := runCmd(filepath.Dir(appRoot), gitEnv, "git", "clone", "-b", branch, "--", gitURL, appRoot); err != nil {
			return fmt.Errorf("git clone: %w\n%s", err, redactURL(out))
		}
	} else {
		return fmt.Errorf("no git URL provided and no existing repo at %s", appRoot)
	}

	// Get commit SHA
	if sha, err := runCmd(appRoot, nil, "git", "rev-parse", "--short", "HEAD"); err == nil {
		m.mu.Lock()
		status.CommitSHA = strings.TrimSpace(sha)
		m.mu.Unlock()
		log.WriteString("Commit: " + status.CommitSHA + "\n")
	}

	// Step 2: Build
	// Check if cancelled before build
	select {
	case <-cancelCh:
		return fmt.Errorf("deployment cancelled")
	default:
	}
	var buildCmds []string
	if req.BuildCmd != "" {
		// Allow explicit skip via "skip" or "none".
		if req.BuildCmd != "skip" && req.BuildCmd != "none" {
			// Operators write chained commands like the documented example
			// "npm install && npm run build"; validateShellCommand rejects
			// chaining metacharacters, so split on "&&" into sequential steps
			// (the same shape detectBuildCmds returns for auto-detected builds).
			for _, part := range strings.Split(req.BuildCmd, "&&") {
				if step := strings.TrimSpace(part); step != "" {
					buildCmds = append(buildCmds, step)
				}
			}
		}
	} else {
		// Auto-detected commands are returned as separate steps so we never need
		// "&&", which validateShellCommand rejects (that previously made every
		// auto-detected Node build fail on "npm install && npm run build").
		buildCmds = detectBuildCmds(appRoot)
	}
	if len(buildCmds) > 0 {
		// Clean common build artifacts only once the checkout succeeded and a
		// rebuild will recreate them; a failed fetch or a skipped build must
		// leave the running app's artifacts in place.
		for _, dir := range []string{"node_modules", "dist", "build", "__pycache__", ".next", ".nuxt"} {
			os.RemoveAll(filepath.Join(appRoot, dir)) // best-effort
		}
		m.mu.Lock()
		status.Status = "building"
		m.mu.Unlock()
		for _, bc := range buildCmds {
			// Honour a cancel between steps, not only before the first one.
			select {
			case <-cancelCh:
				return fmt.Errorf("deployment cancelled")
			default:
			}
			log.WriteString("$ " + bc + "\n")
			if out, err := runShell(appRoot, req.Env, bc); err != nil {
				return fmt.Errorf("build failed: %w\n%s", err, out)
			}
		}
		log.WriteString("Build complete\n")
	}
	select {
	case <-cancelCh:
		return fmt.Errorf("deployment cancelled")
	default:
	}

	// Health check: wait for app to respond on its port (if port is known)
	if status.AppPort > 0 {
		log.WriteString("Checking app health...\n")
		if err := m.waitForApp(fmt.Sprintf("127.0.0.1:%d", status.AppPort), 10*time.Second); err != nil {
			return fmt.Errorf("app health check failed: %w", err)
		}
		log.WriteString("App is healthy\n")
	}

	return nil
}

// waitForAppImpl is the real health-check implementation.
func waitForAppImpl(addr string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", addr, min(2*time.Second, time.Until(deadline)))
		if err == nil {
			conn.Close()
			return nil
		}
		time.Sleep(min(500*time.Millisecond, time.Until(deadline)))
	}
	return fmt.Errorf("app not responding at %s after %s", addr, timeout)
}

// waitForApp delegates to the testable hook.
func (m *Manager) waitForApp(addr string, timeout time.Duration) error {
	return waitForAppFn(addr, timeout)
}

func (m *Manager) deployDocker(req DeployRequest, appRoot string, status *DeployStatus, log *strings.Builder) error {
	return m.deployDockerCancellable(req, appRoot, nil, status, log)
}

// deployDockerCancellable honours CancelDeploy at step boundaries; a nil
// cancelCh never fires.
func (m *Manager) deployDockerCancellable(req DeployRequest, appRoot string, cancelCh <-chan struct{}, status *DeployStatus, log *strings.Builder) error {
	containerName := "uwas-" + sanitizeName(req.Domain)
	dockerfile := req.DockerFile
	if dockerfile == "" {
		dockerfile = "Dockerfile"
	}
	// Sanitize dockerfile path: no traversal, no absolute
	dockerfile = filepath.Clean(dockerfile)
	if filepath.IsAbs(dockerfile) || strings.HasPrefix(dockerfile, "..") {
		return fmt.Errorf("invalid Dockerfile path: must be relative within app root")
	}
	port := req.DockerPort
	if port == 0 {
		port = 3000
	}
	// Propagate resolved port to status for health check
	m.mu.Lock()
	status.AppPort = port
	m.mu.Unlock()

	// sanitizeName is not injective ("a.b.com" and "a-b.com" share a name), so
	// refuse to touch a container another domain owns. Containers created
	// before the owner label existed carry none and are treated as ours.
	if owner, err := runCmd(appRoot, nil, "docker", "inspect", "--format", `{{ index .Config.Labels "`+containerOwnerLabel+`" }}`, containerName); err == nil {
		if o := strings.TrimSpace(owner); o != "" && o != req.Domain {
			return fmt.Errorf("container %s belongs to domain %s: container names collide after sanitizing; refusing to replace it", containerName, o)
		}
	}

	// Build the new image first: the running container is only replaced once
	// the build succeeded, so a failing build leaves the live site up.
	select {
	case <-cancelCh:
		return fmt.Errorf("deployment cancelled")
	default:
	}
	m.mu.Lock()
	status.Status = "building"
	m.mu.Unlock()
	imageName := containerName + ":latest"
	log.WriteString("$ docker build -t " + imageName + " -f " + dockerfile + " .\n")
	_, buildEnv := dockerRunEnvArgs(req.Env)
	if out, err := runCmd(appRoot, buildEnv, "docker", "build", "-t", imageName, "-f", dockerfile, "."); err != nil {
		return fmt.Errorf("docker build: %w\n%s", err, out)
	}

	// Cancelled after the build but before the swap: keep the old container.
	// Past this point the swap must finish: once the old container is stopped
	// and removed (its image tag already points at the new build), a cancel
	// would leave the domain with no container at all (F69100). Withdraw the
	// cancel channel under the lock so a later CancelDeploy reports false
	// instead of being accepted.
	m.mu.Lock()
	select {
	case <-cancelCh:
		m.mu.Unlock()
		return fmt.Errorf("deployment cancelled")
	default:
	}
	if cancelCh != nil && m.cancelCh[req.Domain] == cancelCh {
		delete(m.cancelCh, req.Domain)
	}
	m.mu.Unlock()

	// Stop existing container
	log.WriteString("$ docker stop " + containerName + "\n")
	runCmd(appRoot, nil, "docker", "stop", containerName)
	runCmd(appRoot, nil, "docker", "rm", containerName)

	// Run container
	args := []string{"run", "-d", "--name", containerName, "--restart=unless-stopped",
		"--label", containerOwnerLabel + "=" + req.Domain,
		"-p", fmt.Sprintf("127.0.0.1:%d:%d", port, port)} // host port → container port
	// Apply network mode if specified
	if req.DockerNetwork != "" {
		args = append(args, "--network", req.DockerNetwork)
	}
	envArgs, cliEnv := dockerRunEnvArgs(req.Env)
	args = append(args, envArgs...)
	args = append(args, imageName)

	log.WriteString("$ docker run " + containerName + "\n")
	out, err := runCmd(appRoot, cliEnv, "docker", args...)
	if err != nil {
		return fmt.Errorf("docker run: %w\n%s", err, out)
	}
	containerID := strings.TrimSpace(out)
	if len(containerID) > 12 {
		containerID = containerID[:12]
	}
	log.WriteString("Container: " + containerID + "\n")

	// Get assigned host port
	if portOut, err := runCmd(appRoot, nil, "docker", "port", containerName, fmt.Sprintf("%d", port)); err == nil {
		log.WriteString("Listening: " + strings.TrimSpace(portOut) + "\n")
	}

	// Health check: wait for app to respond on the mapped port
	log.WriteString("Checking app health...\n")
	if err := m.waitForApp(fmt.Sprintf("127.0.0.1:%d", port), 10*time.Second); err != nil {
		return fmt.Errorf("app health check failed: %w", err)
	}
	log.WriteString("App is healthy\n")

	return nil
}

// Status returns the current deploy status for a domain.
func (m *Manager) Status(domain string) *DeployStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.deploys[domain]
	if !ok {
		return nil
	}
	// Return a snapshot: the deploy goroutine keeps mutating the live record.
	cp := *s
	return &cp
}

// AllStatuses returns all deploy statuses.
func (m *Manager) AllStatuses() []DeployStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]DeployStatus, 0, len(m.deploys))
	for _, s := range m.deploys {
		result = append(result, *s)
	}
	return result
}

// CancelDeploy cancels an in-progress deployment for a domain.
func (m *Manager) CancelDeploy(domain string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	ch, ok := m.cancelCh[domain]
	if !ok {
		return false
	}
	select {
	case <-ch:
		return false // already cancelled
	default:
		close(ch)
		delete(m.cancelCh, domain)
		return true
	}
}

// packageJSONMaxBytes bounds how much of a checkout's package.json is read.
const packageJSONMaxBytes = 1 << 20

// readPackageJSON reads <checkout>/package.json. The checkout is
// tenant-controlled and this runs as the server: a package.json that is a
// symlink to /dev/zero or a FIFO would exhaust memory or hang the deploy in
// os.ReadFile (F5600), so only a regular file is read, without blocking on
// open, and at most packageJSONMaxBytes of it.
func readPackageJSON(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", filepath.Base(path))
	}
	return io.ReadAll(io.LimitReader(f, packageJSONMaxBytes))
}

// detectBuildCmds infers the ordered build steps from project files. Each
// element is a single command with no shell chaining, so the caller can run
// them sequentially without "&&" (which validateShellCommand rejects).
func detectBuildCmds(appRoot string) []string {
	// Node.js
	if data, err := readPackageJSON(filepath.Join(appRoot, "package.json")); err == nil {
		var pkg struct {
			Scripts map[string]string `json:"scripts"`
		}
		if json.Unmarshal(data, &pkg) == nil {
			if _, ok := pkg.Scripts["build"]; ok {
				return []string{"npm install", "npm run build"}
			}
			return []string{"npm install"}
		}
	}
	// Python
	if _, err := os.Stat(filepath.Join(appRoot, "requirements.txt")); err == nil {
		return []string{"pip install -r requirements.txt"}
	}
	// Ruby
	if _, err := os.Stat(filepath.Join(appRoot, "Gemfile")); err == nil {
		return []string{"bundle install"}
	}
	// Go
	if _, err := os.Stat(filepath.Join(appRoot, "go.mod")); err == nil {
		return []string{"go build -o app ."}
	}
	return nil
}

// pipeWaitDelay bounds how long a finished command's output pipes may stay
// open. A hook that starts a daemon (setsid -f ...) leaves it holding the
// pipes, and without this Run would block for the daemon's whole lifetime and
// hang the deploy (F1691).
const pipeWaitDelay = time.Second

// runBounded runs cmd like cmd.Run but does not wait on pipes held open by
// leftover descendants once the command itself has exited successfully.
func runBounded(cmd *exec.Cmd) error {
	cmd.WaitDelay = pipeWaitDelay
	err := cmd.Run()
	if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.Success() {
		err = nil
	}
	return err
}

func runCmd(dir string, env map[string]string, name string, args ...string) (string, error) {
	return runCmdFn(dir, env, name, args...)
}

func runCmdImpl(dir string, env map[string]string, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	// Hooks and builds run tenant repo code; keep UWAS's own secrets out (F9210).
	cmd.Env = childenv.Filtered()
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := runBounded(cmd)
	return buf.String(), err
}

func runShell(dir string, env map[string]string, command string) (string, error) {
	return runShellFn(dir, env, command)
}

func runShellImpl(dir string, env map[string]string, command string) (string, error) {
	if strings.ContainsAny(command, "\x00") {
		return "", fmt.Errorf("command contains null byte")
	}
	if err := validateShellCommand(command); err != nil {
		return "", err
	}
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("cmd", "/C", command)
	} else {
		cmd = exec.Command("sh", "-c", command)
	}
	cmd.Dir = dir
	// Hooks and builds run tenant repo code; keep UWAS's own secrets out (F9210).
	cmd.Env = childenv.Filtered()
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := runBounded(cmd)
	return buf.String(), err
}

// validateShellCommand rejects commands with dangerous shell metacharacters
// that could lead to command injection (chaining, pipes, redirections, command substitution).
func validateShellCommand(command string) error {
	if strings.ContainsAny(command, "\x00\n\r") {
		return fmt.Errorf("command contains forbidden control characters")
	}
	// "&" (lone background-exec) is forbidden too, aligning with
	// validateBuildCommand; "&&" is listed first so it yields the clearer error.
	forbidden := []string{"$(", "`", "|", ">", "<", ";", "&&", "||", "&"}
	for _, f := range forbidden {
		if strings.Contains(command, f) {
			return fmt.Errorf("command contains forbidden shell metacharacter: %q", f)
		}
	}
	return nil
}

// injectTokenInURL rewrites https://github.com/user/repo.git
// to https://{token}@github.com/user/repo.git for private repo access.
func injectTokenInURL(gitURL, token string) string {
	lower := strings.ToLower(gitURL)
	if strings.HasPrefix(lower, "https://") {
		return "https://" + token + "@" + gitURL[len("https://"):]
	}
	if strings.HasPrefix(lower, "http://") {
		return "http://" + token + "@" + gitURL[len("http://"):]
	}
	return gitURL // SSH URLs don't need token injection
}

func sanitizeName(s string) string {
	var b strings.Builder
	for _, c := range s {
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' {
			b.WriteRune(c)
		} else if c >= 'A' && c <= 'Z' {
			b.WriteRune(c + 32)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

// dockerRunEnvArgs keeps container env values off the `docker run` argv
// (readable by any local user via /proc/<pid>/cmdline): it passes "-e KEY"
// and hands the value to the docker CLI's environment, which docker then
// forwards. Keys that would also reconfigure the docker CLI itself stay in the
// "-e KEY=VALUE" form so the app env cannot redirect the CLI. Mirrors
// internal/apps dockerEnvArgs.
func dockerRunEnvArgs(env map[string]string) (args []string, cliEnv map[string]string) {
	for k, v := range env {
		if dockerCLIEnvKey(k) {
			args = append(args, "-e", k+"="+v)
			continue
		}
		args = append(args, "-e", k)
		if cliEnv == nil {
			cliEnv = make(map[string]string)
		}
		cliEnv[k] = v
	}
	return args, cliEnv
}

func dockerCLIEnvKey(k string) bool {
	if _, inherited := os.LookupEnv(k); inherited {
		return true
	}
	u := strings.ToUpper(k)
	for _, prefix := range []string{"DOCKER_", "BUILDKIT_", "BUILDX_", "LD_", "SSL_", "XDG_"} {
		if strings.HasPrefix(u, prefix) {
			return true
		}
	}
	switch u {
	case "GODEBUG", "GOMAXPROCS", "GOGC", "GOMEMLIMIT", "GOTRACEBACK":
		return true
	}
	return strings.HasSuffix(u, "_PROXY")
}

// clearStaleGitLocks removes leftover .git/**/*.lock files (e.g. shallow.lock).
// olderThan==0 removes matching locks regardless of mtime.
func clearStaleGitLocks(gitDir string, olderThan time.Duration) int {
	if gitDir == "" {
		return 0
	}
	info, err := os.Stat(gitDir)
	if err != nil || !info.IsDir() {
		return 0
	}
	var cutoff time.Time
	if olderThan > 0 {
		cutoff = time.Now().Add(-olderThan)
	}
	removed := 0
	_ = filepath.WalkDir(gitDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".lock") {
			return nil
		}
		if olderThan > 0 {
			fi, err := d.Info()
			if err != nil || fi.ModTime().After(cutoff) {
				return nil
			}
		}
		if err := os.Remove(path); err == nil {
			removed++
		}
		return nil
	})
	return removed
}

func isGitLockErr(err error, out string) bool {
	if err == nil {
		return false
	}
	blob := strings.ToLower(err.Error() + "\n" + out)
	if !strings.Contains(blob, ".lock") {
		return false
	}
	return strings.Contains(blob, "file exists") ||
		strings.Contains(blob, "another git process") ||
		strings.Contains(blob, "unable to create")
}
