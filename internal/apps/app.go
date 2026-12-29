// Package apps owns the lifecycle of standalone application processes —
// PM2-style supervision for Node/Python/Ruby/Go binaries, plus Docker
// containers. Apps are first-class objects identified by name, persisted
// under /etc/uwas/apps.d/<name>.yaml, and completely independent of any
// domain config. A domain that wants to expose an app on a public hostname
// does so by reverse-proxying to the app's local port — never by
// declaring the app inline as part of the domain definition.
//
// This package is the v0.6.0 successor to the removed domain-keyed
// appmanager.
package apps

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Runtime identifies how the app process is started and supervised.
type Runtime string

const (
	RuntimeNode   Runtime = "node"
	RuntimePython Runtime = "python"
	RuntimeRuby   Runtime = "ruby"
	RuntimeGo     Runtime = "go"
	RuntimeCustom Runtime = "custom"
	RuntimeDocker Runtime = "docker"
)

// App is the persisted on-disk definition. One file per app under
// /etc/uwas/apps.d/<name>.yaml.
// MaxStartupTimeout bounds App.StartupTimeout, in seconds.
const MaxStartupTimeout = 600

type App struct {
	// Name is the primary key. Must match the file's basename (without
	// extension) and is the value the proxy dropdown picks when an
	// operator links a domain to this app. ASCII alphanumerics, dashes,
	// underscores only — no dots, slashes, spaces. Validated on load.
	Name string `yaml:"name" json:"name"`

	// Description is a short free-text label shown in the dashboard. Not
	// used by anything operational.
	Description string `yaml:"description,omitempty" json:"description,omitempty"`

	// Runtime selects which spawn path the supervisor takes.
	Runtime Runtime `yaml:"runtime" json:"runtime"`

	// Command is the process command line for native runtimes. Ignored
	// for runtime=docker. Empty = auto-detect from workdir contents.
	Command string `yaml:"command,omitempty" json:"command,omitempty"`

	// WorkDir is the cwd for the spawned process and the location of
	// the app's source files. Defaults to /var/lib/uwas/apps/<name>/
	// on first save if blank.
	WorkDir string `yaml:"work_dir,omitempty" json:"work_dir,omitempty"`

	// Port the app listens on locally. The supervisor injects this as
	// the PORT env var so the app can pick it up without hardcoding.
	// Zero on input = auto-assign by the manager; the assigned value is
	// written back to the file.
	Port int `yaml:"port,omitempty" json:"port,omitempty"`

	// Ports are additional local ports this app may expose. Port remains
	// the primary managed port for backward compatibility and is always
	// treated as exposed even when Ports is empty. Operators can route
	// domains to an additional port with apps://<name>:<port>.
	Ports []int `yaml:"ports,omitempty" json:"ports,omitempty"`

	// Env are extra environment variables passed to the process.
	// Ordered: keys keep the operator's textarea / YAML order on round-trip
	// (plain map[string]string would sort alphabetically on marshal).
	Env *EnvMap `yaml:"env,omitempty" json:"env,omitempty"`

	// AutoRestart enables the supervisor to restart the process on
	// crash. Defaults true unless Disabled.
	AutoRestart bool `yaml:"auto_restart" json:"auto_restart"`

	// Disabled means "the operator has explicitly stopped this app; do
	// not auto-start on boot". A Disabled app stays unscheduled until
	// the operator hits Start.
	Disabled bool `yaml:"disabled,omitempty" json:"disabled,omitempty"`

	// StartupTimeout is how many seconds the panel waits for the app to
	// accept connections on its port after a start before reporting it as
	// not listening. 0 = the default (15s on start, 45s after a deploy).
	// Apps that migrate, install or build in their start command need more
	// (#135). At most MaxStartupTimeout.
	StartupTimeout int `yaml:"startup_timeout,omitempty" json:"startup_timeout,omitempty"`

	// Docker is populated only when Runtime == RuntimeDocker.
	Docker DockerSpec `yaml:"docker,omitempty" json:"docker,omitempty"`

	// Deploy carries the git source + webhook auto-deploy config.
	// Populated on first manual /deploy call and reused for
	// subsequent webhook-triggered deploys so the operator doesn't
	// have to re-enter git URL / build command on every push.
	Deploy DeployConfig `yaml:"deploy,omitempty" json:"deploy,omitempty"`

	// CreatedAt / UpdatedAt are bookkeeping timestamps written on
	// create / update respectively. Operator UI can sort by these.
	CreatedAt time.Time `yaml:"created_at,omitempty" json:"created_at,omitempty"`
	UpdatedAt time.Time `yaml:"updated_at,omitempty" json:"updated_at,omitempty"`
}

// DeployConfig holds per-app git-deploy settings, including the
// webhook auto-deploy hook. None of these are required — an app with
// an empty DeployConfig simply has no automation; operators upload
// source via SFTP and click Start.
type DeployConfig struct {
	// GitURL is the repo to clone/fetch from. https://, ssh://, and
	// git@ schemes are accepted.
	GitURL string `yaml:"git_url,omitempty" json:"git_url,omitempty"`

	// GitBranch is the branch to track. Empty = repo default.
	GitBranch string `yaml:"git_branch,omitempty" json:"git_branch,omitempty"`

	// BuildCmd runs after every clone/pull, inside the workdir.
	// Typical: "npm ci && npm run build". Empty = no build step.
	BuildCmd string `yaml:"build_cmd,omitempty" json:"build_cmd,omitempty"`

	// HealthPath is an optional HTTP path probed after the process is
	// listening. Empty means TCP listen is enough; set "/health" to
	// require a 2xx/3xx response before a deploy is considered good.
	HealthPath string `yaml:"health_path,omitempty" json:"health_path,omitempty"`

	// SSHKeyPath is an absolute path to a private key used for git SSH
	// access to private repositories. The deploy runner validates that
	// the file exists before handing it to git via GIT_SSH_COMMAND.
	SSHKeyPath string `yaml:"ssh_key_path,omitempty" json:"ssh_key_path,omitempty"`

	// GitToken is a personal/deploy token for private HTTPS repos.
	// It is persisted only when the operator supplies it so webhook
	// deploys can reuse the credential. App YAML files are written 0600.
	GitToken string `yaml:"git_token,omitempty" json:"git_token,omitempty"`

	// WebhookSecret is the shared secret used to verify push-event
	// signatures from GitHub (X-Hub-Signature-256) or GitLab
	// (X-Gitlab-Token). Empty = webhooks are disabled for this app.
	// Stored in plain text since the YAML is operator-owned and
	// already 0600; future hardening could encrypt at rest.
	WebhookSecret string `yaml:"webhook_secret,omitempty" json:"webhook_secret,omitempty"`

	// BranchFilter, when set, makes the webhook ONLY trigger a deploy
	// if the push event's ref ends in this branch name. A typo-prone
	// alternative to GitBranch: the latter is "what to check out",
	// the former is "what to deploy on". Most operators only need
	// one — leave both blank and any push triggers a deploy of the
	// default branch.
	BranchFilter string `yaml:"branch_filter,omitempty" json:"branch_filter,omitempty"`
}

// DockerSpec describes how to build and run a docker-based app. Build is
// optional; if Image is set and Build is empty, the supervisor pulls and
// runs the image as-is.
type DockerSpec struct {
	// Image is the container image to run. If Build is configured the
	// supervisor builds and tags this name; otherwise it's the upstream
	// reference to pull.
	Image string `yaml:"image,omitempty" json:"image,omitempty"`

	// Build, when non-empty, drives a BuildKit build of the app's
	// source before run. Output is tagged as Image.
	Build DockerBuild `yaml:"build,omitempty" json:"build,omitempty"`

	// ContainerPort is the port the app listens on INSIDE the
	// container. The supervisor maps it to App.Port on 127.0.0.1.
	ContainerPort int `yaml:"container_port,omitempty" json:"container_port,omitempty"`

	// Volumes are extra bind mounts (host:container[:mode]).
	Volumes []string `yaml:"volumes,omitempty" json:"volumes,omitempty"`

	// ExtraArgs are appended verbatim to the `docker run` command —
	// escape hatch for capabilities the schema doesn't expose. Use
	// sparingly.
	ExtraArgs []string `yaml:"extra_args,omitempty" json:"extra_args,omitempty"`
}

// DockerBuild describes the BuildKit build inputs.
type DockerBuild struct {
	// Context is the build context directory (defaults to App.WorkDir).
	Context string `yaml:"context,omitempty" json:"context,omitempty"`

	// Dockerfile is the dockerfile path within Context (default
	// "Dockerfile").
	Dockerfile string `yaml:"dockerfile,omitempty" json:"dockerfile,omitempty"`

	// Args are --build-arg key=value pairs.
	Args map[string]string `yaml:"args,omitempty" json:"args,omitempty"`

	// Target is the multi-stage build target.
	Target string `yaml:"target,omitempty" json:"target,omitempty"`
}

// Validate checks the schema invariants that must hold before write or
// supervision. Caller should reject anything that fails this.
func (a *App) Validate() error {
	if a.Name == "" {
		return fmt.Errorf("app name is required")
	}
	if !isValidAppName(a.Name) {
		return fmt.Errorf("app name %q invalid: must be alphanumeric + dash/underscore, max 64 chars", a.Name)
	}
	switch a.Runtime {
	case RuntimeNode, RuntimePython, RuntimeRuby, RuntimeGo, RuntimeCustom:
		// native — Command or workdir contents will drive spawn
	case RuntimeDocker:
		if a.Docker.Image == "" && a.Docker.Build.Context == "" {
			return fmt.Errorf("docker app %q: either docker.image or docker.build.context is required", a.Name)
		}
		if a.Docker.ContainerPort == 0 {
			return fmt.Errorf("docker app %q: docker.container_port is required", a.Name)
		}
		if a.Docker.ContainerPort < 0 || a.Docker.ContainerPort > 65535 {
			return fmt.Errorf("docker app %q: container port %d out of range", a.Name, a.Docker.ContainerPort)
		}
		if err := ValidateExtraArgs(a.Docker.ExtraArgs); err != nil {
			return fmt.Errorf("docker app %q: %w", a.Name, err)
		}
		if err := ValidateVolumes(a.Docker.Volumes); err != nil {
			return fmt.Errorf("docker app %q: %w", a.Name, err)
		}
	case "":
		return fmt.Errorf("app %q: runtime is required", a.Name)
	default:
		return fmt.Errorf("app %q: unknown runtime %q", a.Name, a.Runtime)
	}
	if a.Port < 0 || a.Port > 65535 {
		return fmt.Errorf("app %q: port %d out of range", a.Name, a.Port)
	}
	if a.StartupTimeout < 0 || a.StartupTimeout > MaxStartupTimeout {
		return fmt.Errorf("app %q: startup_timeout must be 0 to %d seconds, got %d", a.Name, MaxStartupTimeout, a.StartupTimeout)
	}
	for _, port := range a.Ports {
		if port <= 0 || port > 65535 {
			return fmt.Errorf("app %q: exposed port %d out of range", a.Name, port)
		}
	}
	return nil
}

// ExposedPorts returns the de-duplicated list of ports this app may be
// reverse-proxied to. The primary Port is first for stable UI rendering.
func (a *App) ExposedPorts() []int {
	if a == nil {
		return nil
	}
	seen := map[int]bool{}
	out := make([]int, 0, 1+len(a.Ports))
	if a.Port > 0 {
		out = append(out, a.Port)
		seen[a.Port] = true
	}
	for _, port := range a.Ports {
		if port <= 0 || seen[port] {
			continue
		}
		out = append(out, port)
		seen[port] = true
	}
	return out
}

// allowedDockerFlags is the allowlist of safe --flags that ExtraArgs may contain.
// Host-network, privileged, cap-add, security-opt, and bind-mount flags are
// explicitly excluded because they break the container-isolation contract.
var allowedDockerFlags = map[string]bool{
	"--env":                true,
	"--label":              true,
	"--hostname":           true,
	"--dns":                true,
	"--dns-search":         true,
	"--dns-option":         true,
	"--add-host":           true,
	"--ulimit":             true,
	"--cpu-quota":          true,
	"--cpus":               true,
	"--cpu-period":         true,
	"--cpu-shares":         true,
	"--memory":             true,
	"--memory-swap":        true,
	"--memory-reservation": true,
	"--restart":            true,
	"--user":               true,
	"--workdir":            true,
	"--init":               true,
	"--read-only":          true,
	"--tty":                true,
}

// ValidateExtraArgs returns an error if any arg in the slice is not in the
// allowlist or is a dangerous flag prefix.
//
// The allowlist deliberately excludes --network, --privileged, --cap-add,
// --security-opt, -v/--volume, --pid, --ipc, and --uts because those grant
// host-level capabilities that the operator has not consented to.
func ValidateExtraArgs(args []string) error {
	seenFlag := false
	for _, arg := range args {
		if seenFlag {
			seenFlag = false
			continue
		}
		if strings.HasPrefix(arg, "--") {
			flag := arg
			if idx := strings.IndexByte(arg, '='); idx != -1 {
				flag = arg[:idx]
			}
			if !allowedDockerFlags[flag] {
				return fmt.Errorf("docker extra-arg %q is not in the allowlist", arg)
			}
			// Inline values and boolean flags do not consume the next argv
			// element; it must still be checked against the allowlist.
			seenFlag = !strings.Contains(arg, "=") &&
				flag != "--init" && flag != "--read-only" && flag != "--tty"
		} else if strings.HasPrefix(arg, "-") {
			// Single-dash forms (-v, -v/:/host, -v=/:/host, -privileged) match
			// neither the long-form allowlist nor the positional check, so they
			// used to fall through unexamined and be handed to the docker CLI
			// verbatim by docker.go — mounting the host root with a one-token
			// "-v/:/host". The allowlist only ever names long spellings, so
			// anything else starting with "-" is not on it.
			return fmt.Errorf("docker extra-arg %q is not in the allowlist; only the long (--flag) spellings are accepted", arg)
		} else if arg != "" {
			return fmt.Errorf("docker extra-arg %q: positional arguments are not allowed", arg)
		}
	}
	if seenFlag {
		return fmt.Errorf("docker extra-arg %q requires a value", args[len(args)-1])
	}
	return nil
}

// ValidateVolumes returns an error if any volume in the slice would mount
// a host path outside the container, enabling container-breakout or host-escape.
//
// Rejected forms:
//   - host path is an absolute path (starts with /) — "/:/host", "/etc:/data"
//   - host path contains ".." path traversal — "../../../etc:/data"
//   - host path contains ":" as a prefix form — "/:/host", "/:/mnt:ro"
//   - host path starts with "." — ".:/host", "./etc:/data" (CLI-relative bind)
//
// Container-only paths (no host side, or named volumes) are allowed:
//   - "data:/data"       (named volume, safe)
//   - "myvolume:/data"   (named volume, safe)
func ValidateVolumes(volumes []string) error {
	for _, vol := range volumes {
		if vol == "" {
			continue
		}
		// A Windows drive path contains the first colon inside the host path, so
		// splitting host:container first would reduce C:\\host to just "C" and
		// misclassify an absolute bind mount as a named volume. UNC paths have
		// the same isolation impact and are absolute even without a drive.
		if isWindowsAbsolutePath(vol) {
			return fmt.Errorf("docker volume %q: host path is absolute; absolute host paths are not permitted", vol)
		}
		// Split on ':' to get the host portion of "host:container[:options]"
		host := vol
		if idx := strings.IndexByte(vol, ':'); idx != -1 {
			host = vol[:idx]
		}
		// Reject absolute host paths — these mount host filesystem locations.
		// Examples: "/:/host", "/etc:/data", "/var/run/docker.sock:/sock"
		if strings.HasPrefix(host, "/") {
			return fmt.Errorf("docker volume %q: host path %q is absolute; absolute host paths are not permitted", vol, host)
		}
		// Reject path traversal — "../" or ".." in the host portion.
		// Example: "../../../etc:/data"
		if strings.Contains(host, "..") {
			return fmt.Errorf("docker volume %q: host path %q contains \"..\"; path traversal is not permitted", vol, host)
		}
		// Reject "."-prefixed host paths — the docker CLI (>= 23) resolves
		// them against its own cwd and bind-mounts the result, so ".:/host"
		// mounts the uwas process's cwd (often "/"). A named volume can never
		// start with "." anyway.
		if strings.HasPrefix(host, ".") {
			return fmt.Errorf("docker volume %q: host path %q is a relative host path; only named volumes are permitted", vol, host)
		}
	}
	return nil
}

// ValidateVolumeShapes checks volumes typed into the dashboard or API (#137).
// It runs when an app is created or its volumes are changed, not from
// Validate: Store.Load skips apps that fail Validate, and an app saved
// before this check (e.g. with a ":cached" option) must not vanish.
func ValidateVolumeShapes(volumes []string) error {
	for _, vol := range volumes {
		if vol == "" {
			continue
		}
		if err := validateNamedVolumeShape(vol); err != nil {
			return err
		}
	}
	return nil
}

// dockerVolumeName is the character set docker itself accepts for a named
// volume ([a-zA-Z0-9][a-zA-Z0-9_.-]*).
var dockerVolumeName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

// Mount options docker accepts on a named volume ("cached", "delegated" and
// "consistent" are macOS hints that Linux ignores but accepts).
var dockerVolumeOptions = map[string]bool{
	"ro": true, "rw": true, "z": true, "Z": true, "nocopy": true,
	"cached": true, "delegated": true, "consistent": true,
}

// validateNamedVolumeShape checks the "name:/container/path[:opts]" form the
// dashboard asks for (#137). Without it a typo such as "data" (no container
// path) is saved and only fails inside `docker run`, or silently becomes an
// anonymous volume that is deleted with the container.
func validateNamedVolumeShape(vol string) error {
	parts := strings.Split(vol, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return fmt.Errorf("docker volume %q: use volume-name:/path/in/container[:ro]", vol)
	}
	if !dockerVolumeName.MatchString(parts[0]) {
		return fmt.Errorf("docker volume %q: volume name %q may only contain letters, digits, '_', '.' and '-', and must start with a letter or digit", vol, parts[0])
	}
	if !strings.HasPrefix(parts[1], "/") || strings.Contains(parts[1], "..") {
		return fmt.Errorf("docker volume %q: container path %q must be absolute", vol, parts[1])
	}
	if len(parts) == 3 {
		for _, opt := range strings.Split(parts[2], ",") {
			if !dockerVolumeOptions[opt] {
				return fmt.Errorf("docker volume %q: unknown mount option %q (allowed: ro, rw, z, Z, nocopy, cached, delegated, consistent)", vol, opt)
			}
		}
	}
	return nil
}

func isWindowsAbsolutePath(path string) bool {
	if strings.HasPrefix(path, `\\`) {
		return true
	}
	return len(path) >= 3 &&
		((path[0] >= 'a' && path[0] <= 'z') || (path[0] >= 'A' && path[0] <= 'Z')) &&
		path[1] == ':' && (path[2] == '\\' || path[2] == '/')
}

// isValidAppName enforces the filename-safe / shell-safe / URL-safe
// character set. Same set used by domain hostname validation, minus
// dots (apps are not DNS names).
func isValidAppName(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

// ReservedName reports whether name is a directory UWAS keeps next to the app
// directories, for the logs and the port files of all apps. Only creating an app
// is refused (F73805): one that has the name already must stay manageable, so
// this is not part of Validate.
func ReservedName(name string) bool { return name == "logs" || name == "run" }

// SanitizeName lowercases and replaces unsafe chars in a user-supplied
// label so the result passes isValidAppName. Used by import flows that
// take an arbitrary string (e.g., a legacy hostname being migrated to
// an app name).
func SanitizeName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	b := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
			b = append(b, c)
		case c == '.', c == ':', c == '/', c == ' ':
			b = append(b, '-')
		case c == '-', c == '_':
			b = append(b, c)
		default:
			// drop
		}
	}
	out := strings.Trim(string(b), "-_")
	if len(out) > 64 {
		out = out[:64]
	}
	if out == "" {
		out = "app"
	}
	return out
}
