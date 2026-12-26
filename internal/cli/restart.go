package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// RestartCommand performs a graceful restart of the running UWAS server.
// It sends SIGTERM to the running process (which drains connections), waits
// for it to exit, then the process manager (systemd, etc.) restarts it.
type RestartCommand struct{}

func (r *RestartCommand) Name() string        { return "restart" }
func (r *RestartCommand) Description() string { return "Graceful restart of the running server" }

func (r *RestartCommand) Help() string {
	return `Flags:
  --pid-file string   Path to PID file (default "/var/run/uwas.pid")
  --api-url string    Admin API URL for graceful drain (default "http://127.0.0.1:9443")
  --api-key string    Admin API key (default from UWAS_ADMIN_KEY env)

Process:
  1. Optionally notifies the admin API to start draining
  2. If the process is the uwas systemd service, runs 'systemctl restart uwas'
  3. Otherwise sends SIGTERM to it (reads PID from file); the process drains
     all active connections before exiting and its process manager restarts it

Examples:
  uwas restart
  uwas restart --pid-file /var/run/uwas.pid`
}

func (r *RestartCommand) Run(args []string) error {
	fs := flag.NewFlagSet("restart", flag.ContinueOnError)
	pidFile := fs.String("pid-file", "", "path to PID file")
	apiURL := fs.String("api-url", "", "admin API URL")
	apiKey := fs.String("api-key", os.Getenv("UWAS_ADMIN_KEY"), "admin API key")

	if err := fs.Parse(args); err != nil {
		return err
	}

	if *pidFile == "" {
		*pidFile = pidFileFromConfig()
	}
	if *pidFile == "" {
		*pidFile = "/var/run/uwas.pid"
	}
	if *apiURL == "" {
		*apiURL = adminURLFromConfig()
	}

	// Try to check health via admin API first
	healthData, err := apiRequest("GET", *apiURL+"/api/v1/health", *apiKey, nil)
	if err == nil {
		var health map[string]any
		if json.Unmarshal(healthData, &health) == nil {
			status, _ := health["status"].(string)
			uptime, _ := health["uptime"].(string)
			fmt.Printf("Current server status: %s (uptime: %s)\n", status, uptime)
		}
	}

	// Read PID from file
	pidData, err := os.ReadFile(*pidFile)
	if err != nil {
		return fmt.Errorf("cannot read PID file %s: %w\nIs the server running?", *pidFile, err)
	}

	pid, err := strconv.Atoi(strings.TrimSpace(string(pidData)))
	if err != nil {
		return fmt.Errorf("invalid PID in %s: %w", *pidFile, err)
	}
	// kill(2) treats pid <= 0 as a process group (or every process), so a
	// corrupt PID file must never reach Signal.
	if pid <= 0 {
		return fmt.Errorf("invalid PID %d in %s", pid, *pidFile)
	}
	if err := checkUWASPIDFn(pid); err != nil {
		return fmt.Errorf("refusing to signal PID %d from %s: %w", pid, *pidFile, err)
	}

	// Under systemd a SIGTERM shutdown is a clean exit, which the unit written
	// by `uwas install` (Restart=on-failure) does not restart: the server
	// stayed down. Let systemd restart its own unit; ExecStop drains it (F72789).
	if systemdMainPID("uwas") == pid {
		fmt.Printf("Restarting the uwas systemd service (PID %d)...\n", pid)
		if out, err := installExecCommand("systemctl", "restart", "uwas").CombinedOutput(); err != nil {
			return fmt.Errorf("systemctl restart uwas: %w: %s", err, strings.TrimSpace(string(out)))
		}
		fmt.Println("UWAS restarted.")
		return nil
	}

	// Find the process
	process, err := os.FindProcess(pid)
	if err != nil {
		return fmt.Errorf("cannot find process %d: %w", pid, err)
	}

	// Send SIGTERM for graceful shutdown (which drains connections)
	fmt.Printf("Sending SIGTERM to process %d...\n", pid)
	if err := process.Signal(syscall.SIGTERM); err != nil {
		return fmt.Errorf("failed to send SIGTERM to process %d: %w", pid, err)
	}

	fmt.Println("SIGTERM sent. The server will drain active connections and exit.")
	fmt.Println("Your process manager (systemd) will restart the service automatically.")
	fmt.Println("To manually restart: uwas serve -c /path/to/uwas.yaml")

	return nil
}

// systemdMainPID returns the main PID of a running systemd unit, or 0 when
// there is none (or no systemd).
func systemdMainPID(unit string) int {
	out, err := installExecCommand("systemctl", "show", "--property", "MainPID", "--value", unit).Output()
	if err != nil {
		return 0
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	return pid
}
