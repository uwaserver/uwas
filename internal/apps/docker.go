package apps

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// dockerProbeTimeout caps best-effort docker CLI probes so a wedged
// daemon (Docker Desktop paused / starting) can't hang LoadAll forever.
// The orphan sweep and liveness check are fine with "couldn't reach
// docker in 3s, skip" — that's the same outcome as docker not being
// installed at all.
const dockerProbeTimeout = 3 * time.Second

// dockerRemoveTimeout bounds removing a container, so deleting an app does not
// hang on a wedged daemon.
const dockerRemoveTimeout = 30 * time.Second

// containerName is the deterministic name we give docker so an operator
// can `docker logs uwas-app-<name>` without consulting our records. The
// prefix matters: it lets the operator distinguish UWAS-managed
// containers from anything else on the host.
func containerName(appName string) string {
	return "uwas-app-" + appName
}

// startDocker is the docker-runtime equivalent of startNative. Optional
// build step (when DockerBuild.Context is set), then `docker run -d`,
// then a `docker wait` watcher goroutine for auto-restart parity with
// the native path.
//
// Caller does NOT hold m.mu — startDocker is reached from Start() after
// the read-lock has been released, which is safe because the process
// struct fields it mutates (dockerID, startedAt) are only inspected by
// methods that themselves acquire the lock.
func (m *Manager) startDocker(p *process, expectedStopCh <-chan struct{}) error {
	if p.app == nil {
		return fmt.Errorf("apps: %s: docker process has no app definition", p.name)
	}
	// A superseded (re)start must not touch the container: the prior-cleanup
	// `docker rm -f` below would otherwise force-remove the container a newer
	// Start() just launched under the same name. Same identity check as after
	// `docker run`, done up front (F645).
	m.mu.Lock()
	superseded := p.stopped || p.stopCh != expectedStopCh
	m.mu.Unlock()
	if superseded {
		return nil
	}

	// Build first if a build context is configured. We tag with the
	// configured Image name, falling back to "uwas-app-<name>:latest"
	// if the operator didn't set one — keeps things working without
	// requiring a registry choice up front.
	image := p.app.Docker.Image
	if image == "" {
		image = containerName(p.name) + ":latest"
	}
	if p.app.Docker.Build.Context != "" {
		if err := m.buildImage(p, image); err != nil {
			return err
		}
		// The build can run for minutes, and a newer Start() may have launched
		// its container meanwhile: re-check before the `docker rm -f` below
		// force-removes it (F21500).
		m.mu.Lock()
		superseded = p.stopped || p.stopCh != expectedStopCh
		m.mu.Unlock()
		if superseded {
			return nil
		}
	}

	// A run that was superseded while it pulled the image removes its container
	// only when `docker run` returns; until then the name is taken (F73573).
	p.containerMu.Lock()
	defer p.containerMu.Unlock()
	m.mu.Lock()
	superseded = p.stopped || p.stopCh != expectedStopCh
	m.mu.Unlock()
	if superseded {
		return nil
	}

	cname := containerName(p.name)
	// Best-effort prior cleanup. A container that exited on its own is kept
	// for its log until now, and an abrupt daemon kill (OOM, panic, sigkill)
	// can leave a running one; either would make this `docker run` fail with
	// "container name already in use". Harmless when nothing's there.
	removeContainer(cname)

	containerPort := p.app.Docker.ContainerPort
	if containerPort == 0 {
		// Validate() blocks save without ContainerPort but a hand-
		// edited file could slip through; bail with a clear message
		// rather than silently mapping 0.
		return fmt.Errorf("apps: %s: docker.container_port is required", p.name)
	}

	// Fail fast if a container with this name already exists.  Without this
	// check, Docker responds with its own generic error that includes the
	// container name, leaking our internal "uwas-<name>" convention.
	inspectCmd := execCommandFn("docker", "inspect", "--type=container", "-q", cname)
	inspectOut, inspectErr := inspectCmd.Output()
	if inspectErr == nil && len(strings.TrimSpace(string(inspectOut))) > 0 {
		return fmt.Errorf("apps: %s: container named %q already exists (stop or remove it first)", p.name, cname)
	}

	args, extraPorts := dockerRunArgs(p, cname, image, containerPort)

	cmd := execCommandFn("docker", args...)
	if _, cliEnv := dockerEnvArgs(p.env); len(cliEnv) > 0 {
		cmd.Env = append(os.Environ(), cliEnv...)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("apps: %s: docker run failed: %w (stderr: %s)",
			p.name, err, strings.TrimSpace(stderr.String()))
	}

	// `docker run -d` prints the container ID on stdout.
	dockerID := strings.TrimSpace(stdout.String())

	m.mu.Lock()
	// If Stop() landed while this (re)start was in flight, abort: tear down
	// the container we just created and don't register a watcher. Otherwise a
	// backoff-triggered restart racing with Stop() would leak a container that
	// keeps restarting, ignoring the operator's stop. A stopCh mismatch means
	// Start() superseded this run while an auto-restart backoff was pending —
	// same abort, for the same reason (see startNative).
	// Also keeps the p.dockerID
	// / p.startedAt writes under the lock that every reader holds.
	if p.stopped || p.stopCh != expectedStopCh {
		m.mu.Unlock()
		_ = exec.Command("docker", "stop", dockerID).Run()
		removeContainer(dockerID)
		return nil
	}
	p.dockerID = dockerID
	p.startedAt = time.Now()
	stopCh := p.stopCh
	m.mu.Unlock()

	if m.logger != nil {
		m.logger.Info("apps: docker container started",
			"app", p.name, "container", cname, "image", image, "host_port", p.port, "container_port", containerPort, "extra_ports", extraPorts)
	}

	// Spawn watcher that triggers auto-restart on container exit.
	if m.logger != nil {
		m.logger.SafeGo("apps.docker."+p.name, func() {
			m.watchDocker(p, dockerID, stopCh)
		})
	} else {
		go m.watchDocker(p, dockerID, stopCh)
	}

	// Post-launch liveness probe (same contract as startNative). A
	// container can fail very fast — bad entrypoint, missing image
	// layer, OOM at boot, port already mapped — and `docker run -d`
	// will still report success because the container WAS created
	// even if it exited immediately. Probe via `docker inspect` so
	// the create call surfaces the real outcome along with the last
	// 4KB of container logs.
	time.Sleep(500 * time.Millisecond)
	if !dockerContainerRunning(cname) {
		// Pull whatever was logged before the container died. `docker
		// logs` is the canonical source here — our own log file only
		// captures runtime output for native apps, not docker.
		logsCmd := exec.Command("docker", "logs", "--tail", "50", cname)
		var logsOut bytes.Buffer
		logsCmd.Stdout = &logsOut
		logsCmd.Stderr = &logsOut
		logsErr := logsCmd.Run()
		tail := strings.TrimSpace(logsOut.String())
		if tail == "" || logsErr != nil {
			tail = "(no container output — check build log)"
		}
		m.mu.Lock()
		if p.dockerID == dockerID {
			p.dockerID = ""
		}
		m.mu.Unlock()
		return &exitedEarlyError{fmt.Sprintf("apps: %s: docker container exited within 500ms of start. Last log:\n%s",
			p.name, tail)}
	}
	return nil
}

// ErrStoppedDuringBuild is what Prebuild returns for an app that somebody
// stopped, or started anew, meanwhile.
var ErrStoppedDuringBuild = errors.New("stopped or changed while its image was built")

// Prebuild builds the image of a running app whose image is built here, so that
// it keeps serving until the new one is there: stopped first, it was down for
// the whole build, and for good when the build failed. The start that follows
// takes the image from the build cache. It does nothing for any other app.
func (m *Manager) Prebuild(name string) error {
	m.mu.Lock()
	p, ok := m.procs[name]
	if !ok || p.runtimeKind != RuntimeDocker || p.app == nil || p.app.Docker.Build.Context == "" || !m.isRunning(p) {
		m.mu.Unlock()
		return nil
	}
	run := p.stopCh
	build := &process{name: p.name, app: p.app, workDir: p.workDir}
	m.mu.Unlock()

	image := build.app.Docker.Image
	if image == "" {
		image = containerName(name) + ":latest"
	}
	if err := m.buildImage(build, image); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.procs[name] != p || p.stopped || p.stopCh != run {
		return fmt.Errorf("apps: %s: %w", name, ErrStoppedDuringBuild)
	}
	return nil
}

// ContainerLog returns the last lines an app's container printed (stdout and
// stderr), at most max bytes of them. ok is false when docker has no such
// container or cannot be asked.
func ContainerLog(appName string, lines, max int) (log string, ok bool) {
	ctx, cancel := context.WithTimeout(context.Background(), dockerProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", "logs", "--tail", strconv.Itoa(lines), containerName(appName))
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", false
	}
	if len(out) > max {
		out = out[len(out)-max:]
	}
	return string(out), true
}

// removeContainer force-removes a container, by name or ID, with its anonymous
// volumes. Best-effort: there may be none.
func removeContainer(ref string) {
	ctx, cancel := context.WithTimeout(context.Background(), dockerRemoveTimeout)
	defer cancel()
	_ = exec.CommandContext(ctx, "docker", "rm", "-f", "-v", ref).Run()
}

// dockerRunArgs deliberately has no --rm: docker then deletes the container, and
// its log with it, the moment it exits, so a failed start could only report "No
// such container" (F72863). startDocker, Stop and Unregister remove it.
func dockerRunArgs(p *process, cname, image string, containerPort int) ([]string, []int) {
	args := []string{
		"run", "-d",
		"--name", cname,
		"-p", fmt.Sprintf("127.0.0.1:%d:%d", p.port, containerPort),
		"-e", fmt.Sprintf("PORT=%d", containerPort),
	}
	extraPorts := make([]int, 0, len(p.app.Ports))
	seenPorts := map[int]struct{}{p.port: {}}
	for _, port := range p.app.Ports {
		if port <= 0 {
			continue
		}
		if _, seen := seenPorts[port]; seen {
			continue
		}
		seenPorts[port] = struct{}{}
		extraPorts = append(extraPorts, port)
		args = append(args, "-p", fmt.Sprintf("127.0.0.1:%d:%d", port, port))
	}
	envArgs, _ := dockerEnvArgs(p.env)
	args = append(args, envArgs...)
	for _, v := range p.app.Docker.Volumes {
		args = append(args, "-v", v)
	}
	if p.app.Docker.ExtraArgs != nil {
		args = append(args, p.app.Docker.ExtraArgs...)
	}
	args = append(args, image)
	return args, extraPorts
}

// dockerEnvArgs builds the -e flags for the app env. Values must not sit on
// the docker CLI's argv — /proc/<pid>/cmdline is world-readable for as long
// as `docker run` lasts, image pull included — so each key is passed by name
// only (`-e KEY`) and its value goes in the CLI's own environment (cliEnv),
// which docker resolves bare -e names from (F646). Keys the docker CLI or
// Go runtime would itself react to keep the inline `-e KEY=VALUE` form so an
// app env can't redirect or reconfigure the CLI.
func dockerEnvArgs(env map[string]string) (args, cliEnv []string) {
	for k, v := range env {
		if dockerCLIEnvKey(k) {
			args = append(args, "-e", k+"="+v)
			continue
		}
		args = append(args, "-e", k)
		cliEnv = append(cliEnv, k+"="+v)
	}
	return args, cliEnv
}

// dockerBuildArgFlags is dockerEnvArgs for `docker buildx build --build-arg`:
// a bare `--build-arg KEY` makes the CLI read the value from its own
// environment, so the value stays off argv. Keys the CLI would itself react to
// keep the inline form (F48300).
func dockerBuildArgFlags(args map[string]string) (flags, cliEnv []string) {
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := args[k]
		if dockerCLIEnvKey(k) {
			flags = append(flags, "--build-arg", k+"="+v)
			continue
		}
		flags = append(flags, "--build-arg", k)
		cliEnv = append(cliEnv, k+"="+v)
	}
	return flags, cliEnv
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

// dockerContainerRunning reports whether the named container is still
// alive on the host. Best-effort: a docker CLI failure (daemon down,
// docker not installed) returns false, which is the safe answer for
// the liveness probe — better to surface a "container died" error
// pointing the operator at the docker daemon than to pretend the
// container is up.
func dockerContainerRunning(name string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), dockerProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", "inspect", "-f", "{{.State.Running}}", name)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return false
	}
	return strings.TrimSpace(out.String()) == "true"
}

// cleanupOrphanContainers stops + removes any `uwas-app-<name>`
// container on the host whose name doesn't correspond to a currently
// registered standalone app. The failure mode this addresses: uwas is
// killed hard (OOM, sigkill, host reboot) while a docker app is
// running, then on restart the operator deletes that app from
// dashboard. The container survives because nothing called `docker
// stop` for it — it's still bound to the host port and the next
// `docker run --name uwas-app-<name>` fails with "container name
// already in use".
//
// Called by LoadAll after the in-memory app set is populated.
// Best-effort: docker CLI failures are logged and ignored.
func (m *Manager) cleanupOrphanContainers() {
	ctx, cancel := context.WithTimeout(context.Background(), dockerProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", "ps", "-a", "--filter", "name=uwas-app-",
		"--format", `{{.Names}}|{{.Label "com.docker.compose.project"}}{{.Label "uwas.domain"}}`)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		// Docker not installed, daemon down, or probe timed out — fine,
		// nothing to do. Orphan sweep is opportunistic; the next LoadAll
		// will retry.
		return
	}

	known := map[string]struct{}{}
	m.mu.RLock()
	for name := range m.procs {
		known[containerName(name)] = struct{}{}
	}
	m.mu.RUnlock()

	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		// Library software named "app-…" and a domain's own container can carry
		// the same prefix; compose and the deploy label theirs, apps do not.
		cname, owner, _ := strings.Cut(strings.TrimSpace(line), "|")
		if owner != "" {
			continue
		}
		if cname == "" || !strings.HasPrefix(cname, "uwas-app-") {
			continue
		}
		if _, isOurs := known[cname]; isOurs {
			continue
		}
		if m.logger != nil {
			m.logger.Warn("apps: removing orphan docker container",
				"container", cname,
				"reason", "no corresponding app definition in /etc/uwas/apps.d/")
		}
		// -f to force-stop a running orphan; -v to drop its anonymous volumes.
		rmCtx, rmCancel := context.WithTimeout(context.Background(), dockerProbeTimeout)
		rmCmd := exec.CommandContext(rmCtx, "docker", "rm", "-f", "-v", cname)
		if rmErr := rmCmd.Run(); rmErr != nil {
			if m.logger != nil {
				m.logger.Warn("apps: failed to remove orphan container",
					"container", cname,
					"error", rmErr)
			}
		}
		rmCancel()
	}
}

// buildImage runs `docker buildx build` against the configured context,
// tagging the output as `image`. BuildKit is the path going forward —
// `docker build` (the legacy builder) is being phased out upstream and
// docker desktop / engine 23+ defaults to buildx anyway.
//
// Writes stdout/stderr to <workdir>/../logs/<name>-build.log so the
// operator can inspect a failed build instead of staring at a generic
// "build failed" toast in the dashboard.
func (m *Manager) buildImage(p *process, image string) error {
	bld := p.app.Docker.Build
	ctxDir := bld.Context
	// Relative contexts are anchored to the app's workdir so an
	// operator writing `context: .` gets the obvious thing.
	if !filepath.IsAbs(ctxDir) {
		ctxDir = filepath.Join(p.workDir, ctxDir)
	}

	args := []string{"buildx", "build", "--tag", image, "--load"}
	if bld.Dockerfile != "" {
		args = append(args, "--file", filepath.Join(ctxDir, bld.Dockerfile))
	}
	// Build-arg values (registry and package tokens are the usual ones) must
	// not sit on the CLI's argv: a build runs for minutes and
	// /proc/<pid>/cmdline is world-readable. Pass each by name and give the
	// value to the CLI through its environment, as `docker run` does (F48300).
	buildArgFlags, cliEnv := dockerBuildArgFlags(bld.Args)
	args = append(args, buildArgFlags...)
	if bld.Target != "" {
		args = append(args, "--target", bld.Target)
	}
	args = append(args, ctxDir)

	logDir := filepath.Join(filepath.Dir(p.workDir), "logs")
	_ = osMkdirAllFn(logDir, appLogDirMode)
	logPath := filepath.Join(logDir, p.name+"-build.log")
	var logFile io.WriteCloser
	openLogFile := func() {
		f, err := openAppLog(logPath)
		if err != nil {
			if m.logger != nil {
				m.logger.Warn("apps: could not open build log file", "app", p.name, "path", logPath, "err", err)
			}
			return
		}
		logFile = f
	}
	openLogFile()
	if logFile != nil {
		defer logFile.Close()
		fmt.Fprintf(logFile, "\n=== %s buildx build %s ===\n", time.Now().Format(time.RFC3339), image)
	}

	cmd := execCommandFn("docker", args...)
	cmd.Dir = ctxDir
	if len(cliEnv) > 0 {
		cmd.Env = append(os.Environ(), cliEnv...)
	}
	if logFile != nil {
		cmd.Stdout = logFile
		cmd.Stderr = logFile
	}

	if m.logger != nil {
		m.logger.Info("apps: docker build starting",
			"app", p.name, "image", image, "context", ctxDir, "log", logPath)
	}

	if err := cmd.Run(); err != nil {
		return fmt.Errorf("apps: %s: docker build failed (see %s): %w", p.name, logPath, err)
	}

	if m.logger != nil {
		m.logger.Info("apps: docker build complete", "app", p.name, "image", image)
	}
	return nil
}

// watchDocker blocks on `docker wait <id>` and triggers auto-restart
// when the container exits, unless stopCh has been signaled. Mirrors
// the native monitor goroutine's contract.
func (m *Manager) watchDocker(p *process, id string, stopCh <-chan struct{}) {
	defer func() {
		if r := recover(); r != nil && m.logger != nil {
			m.logger.Error("apps: docker watcher panic", "app", p.name, "panic", r)
		}
	}()

	if id == "" {
		return
	}

	waitCmd := exec.Command("docker", "wait", id)
	var stderr bytes.Buffer
	waitCmd.Stderr = &stderr
	waitErr := waitCmd.Run()

	// `docker wait` returns immediately after the container exits, or
	// errors out if the container is unknown (e.g. our own stop path
	// removed it). Treat both as "container is no longer
	// running" and let stopCh / autoRestart decide next steps.

	// All p.* state below is shared with readers (Stats, Instances, isRunning,
	// stopLocked) that hold m.mu — so every access here takes the lock too,
	// mirroring monitorNative. Reading these fields unlocked is a data race.
	select {
	case <-stopCh:
		// Graceful stop — don't restart.
		m.mu.Lock()
		if p.dockerID == id {
			p.dockerID = ""
		}
		m.mu.Unlock()
		return
	default:
	}

	m.mu.Lock()
	if p.dockerID == id {
		p.dockerID = ""
	}
	autoRestart := p.autoRestart
	crashloopGave := p.crashloopGave

	if waitErr != nil && m.logger != nil {
		m.logger.Warn("apps: docker container exited",
			"app", p.name, "error", waitErr, "stderr", strings.TrimSpace(stderr.String()))
	} else if m.logger != nil {
		m.logger.Info("apps: docker container exited", "app", p.name)
	}

	if !autoRestart || crashloopGave {
		m.mu.Unlock()
		return
	}

	// Same crashloop logic as monitorNative. Docker containers that
	// exit immediately (bad image, missing volume) would otherwise
	// `docker run` 30 times a minute and trash the daemon.
	now := time.Now()
	uptime := now.Sub(p.startedAt)
	if uptime < crashloopHealthyWindow {
		p.restartCount++
		p.lastCrashAt = now
	} else {
		p.restartCount = 0
	}

	if p.restartCount >= crashloopMaxRestarts {
		p.crashloopGave = true
		restartCount := p.restartCount
		m.mu.Unlock()
		if m.logger != nil {
			m.logger.Error("apps: giving up docker auto-restart after crashloop",
				"app", p.name, "consecutive_crashes", restartCount,
				"hint", "check the build log and the image's entrypoint, then click Start")
		}
		return
	}

	delay := computeBackoff(p.restartCount)
	restartCount := p.restartCount
	m.mu.Unlock()
	if m.logger != nil && restartCount > 1 {
		m.logger.Warn("apps: backing off docker auto-restart",
			"app", p.name, "consecutive_crashes", restartCount, "delay", delay)
	}

	m.autoRestart(p, stopCh, delay, m.startDocker)
}

// stopDockerLocked tears down the container. Caller MUST hold
// m.mu.Lock(). Best-effort: if stop fails (e.g. container already
// gone) we still clear dockerID so subsequent state checks report
// stopped.
func (m *Manager) stopDockerLocked(p *process) error {
	if p.dockerID == "" {
		return nil
	}
	id := p.dockerID
	p.dockerID = ""
	m.stopDockerContainer(p.name, id)
	return nil
}

// stopDockerContainer runs `docker stop` without requiring m.mu (F72730).
func (m *Manager) stopDockerContainer(name, id string) {
	if id == "" {
		return
	}
	cname := containerName(name)

	// Use the name (stable) rather than the id (could already be
	// gone from a daemon-side gc) — both work but the name is what
	// the operator sees in `docker ps`.
	cmd := exec.Command("docker", "stop", cname)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if m.logger != nil {
			m.logger.Warn("apps: docker stop failed",
				"app", name, "id", id, "error", err, "stderr", strings.TrimSpace(stderr.String()))
		}
		// Don't return the error — the container may have already
		// exited and we want Stop() to be idempotent.
	} else if m.logger != nil {
		m.logger.Info("apps: docker container stopped", "app", name, "container", cname)
	}
	// By ID: a newer Start may already own the name.
	removeContainer(id)
}
