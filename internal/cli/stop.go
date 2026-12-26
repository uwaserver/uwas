package cli

import (
	"flag"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/uwaserver/uwas/internal/config"
)

// Hooks for testing.
var (
	osReadFileFn    = os.ReadFile
	osFindProcessFn = os.FindProcess
	findConfigFn    = findConfig
)

// StopCommand stops the running UWAS server by sending SIGTERM.
type StopCommand struct{}

func (s *StopCommand) Name() string        { return "stop" }
func (s *StopCommand) Description() string { return "Stop the running UWAS server" }

func (s *StopCommand) Help() string {
	return `Flags:
  --pid-file string   Path to PID file (auto-detected from config)

Sends SIGTERM to the running UWAS process and waits for it to exit. If the
process is the uwas systemd service, runs 'systemctl stop uwas' instead.`
}

func (s *StopCommand) Run(args []string) error {
	fs := flag.NewFlagSet("stop", flag.ContinueOnError)
	pidFileFlag := fs.String("pid-file", "", "path to PID file")
	if err := fs.Parse(args); err != nil {
		return err
	}

	// Resolve PID file: flag → config → default
	pidFile := *pidFileFlag
	if pidFile == "" {
		pidFile = pidFileFromConfig()
	}
	if pidFile == "" {
		pidFile = "/var/run/uwas.pid"
	}

	pidData, err := osReadFileFn(pidFile)
	if err != nil {
		return fmt.Errorf("cannot read PID file %s: %w\nIs the server running?", pidFile, err)
	}

	pid, err := strconv.Atoi(strings.TrimSpace(string(pidData)))
	if err != nil {
		return fmt.Errorf("invalid PID in %s: %w", pidFile, err)
	}
	// kill(2) treats pid <= 0 as a process group (or every process), so a
	// corrupt PID file must never reach Signal.
	if pid <= 0 {
		return fmt.Errorf("invalid PID %d in %s", pid, pidFile)
	}
	if err := checkUWASPIDFn(pid); err != nil {
		return fmt.Errorf("refusing to signal PID %d from %s: %w", pid, pidFile, err)
	}

	// A unit with Restart=always (init/uwas.service) starts the server again after
	// a plain SIGTERM, so systemd has to stop its own unit (F72809). Not while it
	// is already stopping: this command is the unit's ExecStop, and a stop job
	// requested from there would wait for itself.
	if systemdMainPID("uwas") == pid && systemdActive("uwas") {
		fmt.Printf("Stopping the uwas systemd service (PID %d)...\n", pid)
		if out, err := installExecCommand("systemctl", "stop", "uwas").CombinedOutput(); err != nil {
			return fmt.Errorf("systemctl stop uwas: %w: %s", err, strings.TrimSpace(string(out)))
		}
		fmt.Println("UWAS stopped.")
		return nil
	}

	process, err := osFindProcessFn(pid)
	if err != nil {
		return fmt.Errorf("cannot find process %d: %w", pid, err)
	}

	fmt.Printf("Stopping UWAS (PID %d)...\n", pid)
	if err := process.Signal(syscall.SIGTERM); err != nil {
		return fmt.Errorf("failed to send SIGTERM to process %d: %w", pid, err)
	}

	// Wait for exit: the server drains for its shutdown grace, so the wait
	// has to outlast it before SIGKILL cuts the shutdown short (F56304).
	wait := stopWaitFromConfig()
	for i := 0; i < int(wait/(500*time.Millisecond)); i++ {
		time.Sleep(500 * time.Millisecond)
		if !isProcessAliveFn(process) {
			fmt.Println("UWAS stopped.")
			return nil
		}
	}

	fmt.Printf("Process still running after %s — sending SIGKILL.\n", wait.Round(time.Second))
	process.Kill()
	fmt.Println("UWAS killed.")
	return nil
}

// pidFileFromConfig reads the UWAS config and returns the pid_file setting.
func pidFileFromConfig() string {
	return quickConfigValue("pid_file")
}

// systemdActive reports whether a systemd unit is up, as opposed to starting,
// stopping or stopped.
func systemdActive(unit string) bool {
	out, err := installExecCommand("systemctl", "show", "--property", "ActiveState", "--value", unit).Output()
	state := strings.TrimSpace(string(out))
	return err == nil && (state == "active" || state == "reloading")
}

// adminTLSCertFromConfig returns the certificate file the admin API serves TLS
// with, or "" when it speaks plain HTTP. Like the server it needs both settings.
func adminTLSCertFromConfig() string {
	cert := quickConfigValue("tls_cert")
	if cert == "" || quickConfigValue("tls_key") == "" {
		return ""
	}
	return cert
}

// adminURLFromConfig reads the admin listen address from config and returns its
// URL: https when the admin API has a certificate (F72810), http otherwise.
func adminURLFromConfig() string {
	scheme := "http://"
	if adminTLSCertFromConfig() != "" {
		scheme = "https://"
	}
	listen := quickConfigValue("listen")
	if listen == "" {
		return scheme + "127.0.0.1:9443"
	}
	// Replace 0.0.0.0 with 127.0.0.1 for local CLI access.
	listen = strings.Replace(listen, "0.0.0.0", "127.0.0.1", 1)
	return scheme + listen
}

// quickConfigValue reads one scalar setting from the config without loading
// (and validating) the whole file. A real config is parsed as YAML so the
// value comes from the right section: "listen" is global.admin.listen, not
// the first listen: in the file (global.mcp.listen can precede it), and
// inline comments are not part of the value. Files without a global: section
// (bare key: value fixtures) fall back to a line scan.
func quickConfigValue(key string) string {
	cfgFile, found := findConfigFn("")
	if !found {
		return ""
	}
	raw, err := osReadFileFn(cfgFile)
	if err != nil {
		return ""
	}
	// The loader expands ${VAR} and ${VAR:-fallback} before it parses the file
	// (a systemd style pid_file: ${RUNTIME_DIRECTORY}/uwas.pid); reading the
	// raw text looked up the literal ${...} path (F14302).
	data := []byte(expandConfigEnv(string(raw)))
	var doc struct {
		Global *struct {
			PIDFile string `yaml:"pid_file"`
			Admin   struct {
				Listen  string `yaml:"listen"`
				TLSCert string `yaml:"tls_cert"`
				TLSKey  string `yaml:"tls_key"`
			} `yaml:"admin"`
		} `yaml:"global"`
	}
	if err := yaml.Unmarshal(data, &doc); err == nil && doc.Global != nil {
		switch key {
		case "pid_file":
			return doc.Global.PIDFile
		case "listen":
			return doc.Global.Admin.Listen
		case "tls_cert":
			return doc.Global.Admin.TLSCert
		case "tls_key":
			return doc.Global.Admin.TLSKey
		}
	}
	prefix := key + ":"
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, prefix) {
			val := strings.TrimSpace(strings.TrimPrefix(trimmed, prefix))
			val = strings.Trim(val, `"'`)
			if val != "" {
				return val
			}
		}
	}
	return ""
}

// envRefPattern and expandConfigEnv mirror config.expandEnvVars, which is not
// exported: ${NAME} and ${NAME:-fallback}, an unset ${NAME} left as written.
var envRefPattern = regexp.MustCompile(`\$\{([^}]+)\}`)

func expandConfigEnv(s string) string {
	return envRefPattern.ReplaceAllStringFunc(s, func(match string) string {
		name := match[2 : len(match)-1]
		if n, fallback, ok := strings.Cut(name, ":-"); ok {
			// Same as the loader: unset or empty takes the fallback (F56303).
			if v, found := os.LookupEnv(n); found && v != "" {
				return v
			}
			return fallback
		}
		if v, ok := os.LookupEnv(name); ok {
			return v
		}
		return match
	})
}

// stopWaitFromConfig is how long `uwas stop` waits for the server to exit:
// global.timeouts.shutdown_grace (30s when unset or unreadable, the loader's
// default) plus a margin for what runs after the drain.
func stopWaitFromConfig() time.Duration {
	grace := 30 * time.Second
	if cfgFile, found := findConfigFn(""); found {
		if raw, err := osReadFileFn(cfgFile); err == nil {
			var doc struct {
				Global *struct {
					Timeouts struct {
						ShutdownGrace config.Duration `yaml:"shutdown_grace"`
					} `yaml:"timeouts"`
				} `yaml:"global"`
			}
			if yaml.Unmarshal([]byte(expandConfigEnv(string(raw))), &doc) == nil && doc.Global != nil {
				if g := doc.Global.Timeouts.ShutdownGrace.Duration; g > 0 {
					grace = g
				}
			}
		}
	}
	return grace + 10*time.Second
}
