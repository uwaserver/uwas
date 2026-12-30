package cli

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/database"
	"gopkg.in/yaml.v3"
)

// Hooks for testing install.go functions.
var (
	installExecCommand  = exec.Command
	installRuntimeGOOS  = runtime.GOOS
	installOsGetuid     = os.Getuid
	installOsExecutable = os.Executable
	installOsWriteFile  = os.WriteFile
	installOsReadFile   = os.ReadFile
	installOsRename     = os.Rename
	installOsRemove     = os.Remove
	installOsRemoveAll  = os.RemoveAll
	installOsSymlink    = os.Symlink
	installOsStat       = os.Stat
	installOsMkdirAll   = os.MkdirAll
	// installPIDIsUWAS reports whether pid is a running uwas process, judged
	// by /proc/<pid>/comm (the kernel truncates it to 15 bytes, so a renamed
	// binary like "uwas-linux-amd64" still starts with "uwas").
	installPIDIsUWAS = procCommIsUWAS
	// installStdin is the source for the interactive [Y/n] prompt; replaceable in tests.
	installStdin = func() *os.File { return os.Stdin }
	// installIsTTY reports whether the install prompt should be shown. Wrapped
	// in a var so tests can force non-interactive behavior regardless of how
	// the test runner attaches stdin (Windows cmd terminals report stdin as a
	// character device even when go test pipes /dev/null in).
	installIsTTY = func() bool {
		fi, err := installStdin().Stat()
		if err != nil {
			return false
		}
		return fi.Mode()&os.ModeCharDevice != 0
	}
)

// InstallCmd installs UWAS as a system service.
type InstallCmd struct{}

func (c *InstallCmd) Name() string        { return "install" }
func (c *InstallCmd) Description() string { return "Install UWAS as system service" }
func (c *InstallCmd) Run(args []string) error {
	return installUWAS(args)
}

// DoctorCmd runs system diagnostics.
type DoctorCmd struct{}

func (c *DoctorCmd) Name() string        { return "doctor" }
func (c *DoctorCmd) Description() string { return "Diagnose and fix system issues" }
func (c *DoctorCmd) Run(args []string) error {
	return DoctorCommand(args)
}

// installUWAS is the system-service installer.
//
// Layout it produces:
//
//	/usr/local/bin/uwas             — binary (copy of the running executable)
//	/usr/bin/uwas                   — convenience symlink → /usr/local/bin/uwas
//	/etc/uwas/uwas.yaml             — seeded if missing; never overwritten
//	/etc/uwas/.env                  — UWAS_ADMIN_KEY for CLI; never overwritten
//	/etc/uwas/domains.d/            — empty per-domain include dir
//	/etc/systemd/system/uwas.service
//
// Flags:
//
//	--no-start    install + enable, but don't start the service
//	--no-config   skip /etc/uwas/uwas.yaml seeding (operators with custom configs)
//	--yes -y      non-interactive — assume "yes" on every prompt
func installUWAS(args []string) error {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	noStart := fs.Bool("no-start", false, "install but do not start the service")
	noConfig := fs.Bool("no-config", false, "do not seed /etc/uwas/uwas.yaml")
	yes := fs.Bool("yes", false, "non-interactive — assume yes on every prompt")
	fs.BoolVar(yes, "y", false, "alias for --yes")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if installRuntimeGOOS != "linux" {
		return fmt.Errorf("install command is only supported on Linux")
	}
	if installOsGetuid() != 0 {
		return fmt.Errorf("install requires root — run with sudo")
	}

	binPath := "/usr/local/bin/uwas"
	servicePath := "/etc/systemd/system/uwas.service"
	configDir := "/etc/uwas"

	fmt.Println("Installing UWAS...")

	// 1. Copy current binary to /usr/local/bin/uwas
	self, err := installOsExecutable()
	if err != nil {
		return fmt.Errorf("cannot determine executable path: %w", err)
	}
	self, _ = filepath.EvalSymlinks(self)

	if self != binPath {
		data, err := installOsReadFile(self)
		if err != nil {
			return fmt.Errorf("read binary: %w", err)
		}
		// Write to a temp file and rename over the target: writing binPath
		// directly fails with ETXTBSY while the old binary is still running
		// as a service (the service is only stopped later, before restart).
		tmpPath := binPath + ".tmp"
		if err := installOsWriteFile(tmpPath, data, 0755); err != nil {
			return fmt.Errorf("write %s: %w", tmpPath, err)
		}
		if err := installOsRename(tmpPath, binPath); err != nil {
			installOsRemove(tmpPath)
			return fmt.Errorf("install %s: %w", binPath, err)
		}
		fmt.Printf("  ✓ Binary installed: %s\n", binPath)
	} else {
		fmt.Printf("  ✓ Binary already at %s\n", binPath)
	}

	// 2. Create config + per-domain include directories.
	if err := installOsMkdirAll(configDir, 0755); err != nil {
		return fmt.Errorf("create %s: %w", configDir, err)
	}
	domainsDir := filepath.Join(configDir, "domains.d")
	if err := installOsMkdirAll(domainsDir, 0755); err != nil {
		return fmt.Errorf("create %s: %w", domainsDir, err)
	}
	fmt.Printf("  ✓ Config directory: %s\n", configDir)

	// 2.5. Seed /etc/uwas/uwas.yaml + .env if missing (skipped with --no-config).
	cfgPath := filepath.Join(configDir, "uwas.yaml")
	envPath := filepath.Join(configDir, ".env")
	if !*noConfig {
		if _, statErr := installOsStat(cfgPath); os.IsNotExist(statErr) {
			// System install defaults: bind admin to loopback only, /var/www web root,
			// /var/lib/uwas for cert/cache/backup storage. Operators who want public
			// admin access can flip global.admin.listen by hand or via dashboard.
			apiKey, err := generateAPIKey()
			if err != nil {
				return fmt.Errorf("install: %w", err)
			}
			pinCode, err := generatePinCode()
			if err != nil {
				return fmt.Errorf("install: %w", err)
			}
			content := generateDefaultConfig(
				"80", "9443", "127.0.0.1",
				apiKey, pinCode,
				"/var/lib/uwas",
				"/var/www",
				"",
			)
			if err := installOsWriteFile(cfgPath, []byte(content), 0600); err != nil {
				return fmt.Errorf("write %s: %w", cfgPath, err)
			}
			purgeKey, err := generateAPIKey()
			if err != nil {
				return fmt.Errorf("install: %w", err)
			}
			envContent := fmt.Sprintf("UWAS_ADMIN_KEY=%s\nUWAS_ADMIN_PIN=%s\nUWAS_PURGE_KEY=%s\n", apiKey, pinCode, purgeKey)
			if err := installOsWriteFile(envPath, []byte(envContent), 0600); err != nil {
				// Without the credential file a later install sees the config and
				// skips this whole seed block, so remove the partial config and let
				// the operator retry after fixing the destination.
				_ = installOsRemove(cfgPath)
				return fmt.Errorf("write %s: %w", envPath, err)
			}
			fmt.Printf("  ✓ Baseline config: %s\n", cfgPath)
		} else {
			fmt.Printf("  ✓ Config already exists: %s (untouched)\n", cfgPath)
		}
	}

	// 2.6. Migrate legacy install locations. Pre-v0.5.x installs (and a few
	// older docs) put config under /root/.uwas/, /opt/uwas/, ~/.config/uwas/,
	// or /etc/uwas-legacy/. The new systemd unit only reads
	// /etc/uwas/uwas.yaml + /etc/uwas/domains.d/, so without this step the
	// upgrade orphans every existing domain. We never overwrite files in the
	// destination — only fill in what's missing — and we ALWAYS leave the
	// original in place (renamed to *.migrated) so the operator can undo by
	// hand if anything looks wrong.
	migrateLegacyConfigs(domainsDir, cfgPath)

	// 3. Create runtime-storage dirs the systemd service expects.
	for _, d := range []string{"/var/lib/uwas", "/var/cache/uwas", "/var/log/uwas", "/var/www"} {
		if err := installOsMkdirAll(d, 0755); err != nil {
			return fmt.Errorf("create %s: %w", d, err)
		}
	}

	// 4. Create systemd service. Reads /etc/uwas/uwas.yaml so the seeded baseline
	// above is what the service serves on first boot.
	service := `[Unit]
Description=UWAS — Unified Web Application Server
Documentation=https://github.com/uwaserver/uwas
After=network.target php8.3-fpm.service mariadb.service
Wants=php8.3-fpm.service

[Service]
Type=simple
ExecStart=/usr/local/bin/uwas serve -c /etc/uwas/uwas.yaml
ExecStop=/usr/local/bin/uwas stop
ExecReload=/bin/kill -HUP $MAINPID
Restart=on-failure
RestartSec=5
User=root
WorkingDirectory=/etc/uwas
LimitNOFILE=65536

[Install]
WantedBy=multi-user.target
`
	if err := installOsWriteFile(servicePath, []byte(service), 0644); err != nil {
		return fmt.Errorf("write service file: %w", err)
	}
	fmt.Printf("  ✓ Systemd service: %s\n", servicePath)

	// 5. Reload systemd, enable on-boot.
	if err := installExecCommand("systemctl", "daemon-reload").Run(); err != nil {
		return fmt.Errorf("systemctl daemon-reload: %w", err)
	}
	if err := installExecCommand("systemctl", "enable", "uwas").Run(); err != nil {
		return fmt.Errorf("systemctl enable uwas: %w", err)
	}
	fmt.Println("  ✓ Service enabled (starts on boot)")

	// 5b. Start now? Default yes; interactive prompt only when stdin is a TTY
	// AND --yes wasn't passed. Non-interactive runs (curl|sh, CI) auto-start.
	doStart := !*noStart
	state, _ := installExecCommand("systemctl", "is-active", "uwas").Output()
	running := strings.TrimSpace(string(state)) == "active"
	if doStart && !*yes && installIsTTY() {
		fmt.Println()
		if running {
			fmt.Print("UWAS is running. Restart it now with the installed binary? [Y/n] ")
		} else {
			fmt.Print("Start UWAS now? [Y/n] ")
		}
		reader := bufio.NewReader(installStdin())
		line, _ := reader.ReadString('\n')
		resp := strings.ToLower(strings.TrimSpace(line))
		if resp != "" && resp != "y" && resp != "yes" {
			doStart = false
		}
	}

	// 5c. Stop any old running instance before we (re)start. Critical on
	// upgrades: install.sh replaced the binary on disk while the old uwas
	// was still running. If we just `systemctl start` now, the new binary's
	// already-instance check would fire, ExecStart would error, and the
	// running old uwas would still be there serving stale code.
	//
	// We wait briefly for systemctl to confirm the unit reached "inactive"
	// before moving on. If stop fails OR the unit refuses to go inactive,
	// we forcibly kill any lingering uwas process by PID file so the
	// subsequent start has a clean slate. Best-effort throughout — a system
	// without prior uwas just no-ops these.
	//
	// Only then: --no-start took a running server down and left it down (F73691).
	if doStart {
		_ = installExecCommand("systemctl", "stop", "uwas").Run()
		for i := 0; i < 10; i++ {
			out, _ := installExecCommand("systemctl", "is-active", "uwas").CombinedOutput()
			if strings.TrimSpace(string(out)) != "active" {
				break
			}
			time.Sleep(300 * time.Millisecond)
		}
		// Force-kill any lingering uwas process that survived systemctl stop
		// (orphaned daemon, stuck on its own PID file, etc.) so the upcoming
		// start doesn't trip on the already-running guard.
		// Only signal a PID that still belongs to a uwas process: a stale PID
		// file (crash/OOM-kill skipped its removal) may name a recycled PID owned
		// by an unrelated process, which we must not SIGKILL as root.
		if pidData, err := installOsReadFile("/var/run/uwas.pid"); err == nil {
			if pid, perr := strconv.Atoi(strings.TrimSpace(string(pidData))); perr == nil && pid > 1 && pid != os.Getpid() && installPIDIsUWAS(pid) {
				_ = installExecCommand("kill", "-TERM", strconv.Itoa(pid)).Run()
				time.Sleep(500 * time.Millisecond)
				_ = installExecCommand("kill", "-KILL", strconv.Itoa(pid)).Run()
			}
		}
	}

	// 6. Convenience symlink at /usr/bin/uwas.
	if _, err := installOsStat("/usr/bin/uwas"); err == nil {
		// Already exists.
	} else if os.IsNotExist(err) {
		if err := installOsSymlink(binPath, "/usr/bin/uwas"); err != nil {
			return fmt.Errorf("create symlink /usr/bin/uwas: %w", err)
		}
	} else {
		return fmt.Errorf("stat /usr/bin/uwas: %w", err)
	}

	// 7. Start.
	if doStart {
		// systemctl start can return success even if the service immediately
		// crashes (Type=simple). We verify post-start that the unit is
		// actually active. If it isn't, dump the last journal lines so the
		// operator sees the real cause and return a non-nil error so
		// install.sh / curl|sh exits non-zero — silent "Service started"
		// while the daemon is dead is exactly the kind of footgun the user
		// has been hitting repeatedly.
		if err := installExecCommand("systemctl", "start", "uwas").Run(); err != nil {
			dumpUnitDiagnostics()
			return fmt.Errorf("systemctl start uwas: %w (see journalctl output above)", err)
		}
		// Settle period — systemd reports "activating" briefly before
		// transitioning to "active" or "failed". Poll for up to ~5s.
		active := false
		for i := 0; i < 15; i++ {
			out, _ := installExecCommand("systemctl", "is-active", "uwas").CombinedOutput()
			state := strings.TrimSpace(string(out))
			if state == "active" {
				active = true
				break
			}
			if state == "failed" {
				dumpUnitDiagnostics()
				return fmt.Errorf("systemctl start uwas: unit entered failed state (see journalctl output above)")
			}
			time.Sleep(350 * time.Millisecond)
		}
		if !active {
			dumpUnitDiagnostics()
			return fmt.Errorf("systemctl start uwas: unit never reached active state within 5s (see journalctl output above)")
		}
		fmt.Println("  ✓ Service started (verified active)")
	}

	// 8. Final summary — pull the live api_key / pin_code / admin listen from the
	// actual config so this output is correct whether we just seeded a fresh
	// /etc/uwas/uwas.yaml or left an operator's existing one untouched.
	fmt.Println()
	fmt.Println("Installation complete.")
	fmt.Println()
	fmt.Println("━━━ UWAS is ready ━━━")
	fmt.Println()
	creds := extractCredsFromConfig(cfgPath)
	dashHost := creds.adminHost
	if dashHost == "0.0.0.0" || dashHost == "" {
		dashHost = "127.0.0.1"
	}
	dashPort := creds.adminPort
	if dashPort == "" {
		dashPort = "9443"
	}
	fmt.Printf("  Config:    %s\n", cfgPath)
	fmt.Printf("             sudo nano %s   # edit\n", cfgPath)
	fmt.Printf("             sudo systemctl reload uwas    # apply changes (no downtime)\n")
	fmt.Println()
	fmt.Printf("  Dashboard: %s://%s:%s/_uwas/dashboard/\n", creds.scheme, dashHost, dashPort)
	if creds.apiKey != "" {
		fmt.Printf("  API Key:   %s\n", creds.apiKey)
	}
	if creds.pinCode != "" {
		fmt.Printf("  Pin Code:  %s\n", creds.pinCode)
	}
	fmt.Println()
	fmt.Println("  Service:")
	if !doStart && running {
		fmt.Println("    sudo systemctl restart uwas    # still running the previous binary")
	} else if !doStart {
		fmt.Println("    sudo systemctl start uwas      # start now (autostarts on boot)")
	}
	fmt.Println("    sudo systemctl status uwas")
	fmt.Println("    sudo journalctl -u uwas -f     # tail logs")
	fmt.Println()
	fmt.Println("  Diagnose:  uwas doctor")
	fmt.Println()

	return nil
}

// configCreds is the small slice of /etc/uwas/uwas.yaml that the installer
// surfaces back to the operator. Empty fields are treated as "not present
// in the config" — the summary suppresses the line rather than printing
// blanks.
type configCreds struct {
	apiKey    string
	pinCode   string
	adminHost string // listen host (e.g. 127.0.0.1)
	adminPort string // listen port (e.g. 9443)
	scheme    string // https when the panel has its own certificate
}

// extractCredsFromConfig reads the dashboard URL, api_key and pin_code for the
// post-install summary. It decodes just these keys, not the full config, so
// that installs against a future config shape don't break; what is missing or
// cannot be read stays empty and the summary degrades gracefully. A line scan
// did this before and printed comments and ${VAR} as part of the key (F73695).
func extractCredsFromConfig(path string) configCreds {
	c := configCreds{scheme: "http"}
	data, err := installOsReadFile(path)
	if err != nil {
		return c
	}
	var doc struct {
		Global struct {
			Admin struct {
				Listen  string `yaml:"listen"`
				APIKey  string `yaml:"api_key"`
				PinCode string `yaml:"pin_code"`
				TLSCert string `yaml:"tls_cert"`
				TLSKey  string `yaml:"tls_key"`
			} `yaml:"admin"`
		} `yaml:"global"`
	}
	if err := yaml.Unmarshal([]byte(expandConfigEnv(string(data))), &doc); err != nil {
		return c
	}
	a := doc.Global.Admin
	c.apiKey, c.pinCode = a.APIKey, a.PinCode
	// "host:port" or ":port"
	if idx := strings.LastIndex(a.Listen, ":"); idx != -1 {
		c.adminHost, c.adminPort = a.Listen[:idx], a.Listen[idx+1:]
	}
	if a.TLSCert != "" && a.TLSKey != "" {
		c.scheme = "https"
	}
	return c
}

// UninstallCmd removes UWAS service and binary.
type UninstallCmd struct{}

func (c *UninstallCmd) Name() string { return "uninstall" }
func (c *UninstallCmd) Description() string {
	return "Remove UWAS service and binary (keeps config and data)"
}
func (c *UninstallCmd) Run(args []string) error {
	if installRuntimeGOOS != "linux" {
		return fmt.Errorf("uninstall is only supported on Linux")
	}
	if installOsGetuid() != 0 {
		return fmt.Errorf("uninstall requires root — run with sudo")
	}

	fmt.Println("UWAS Uninstaller")
	fmt.Println()
	fmt.Println("This will remove:")
	fmt.Println("  - /usr/local/bin/uwas (binary)")
	fmt.Println("  - /usr/bin/uwas (symlink)")
	fmt.Println("  - /etc/systemd/system/uwas.service (and its uwas.service.d drop-ins)")
	fmt.Println()
	fmt.Println("Config (/etc/uwas/) and data (/var/www/) will be preserved.")
	fmt.Println()
	fmt.Print("Continue? [y/N] ")

	var reply string
	fmt.Scanln(&reply)
	if !strings.EqualFold(reply, "y") && !strings.EqualFold(reply, "yes") { // F73696
		fmt.Println("Cancelled.")
		return nil
	}

	// Stop and disable service
	stopErr := installExecCommand("systemctl", "stop", "uwas").Run()
	// The exit code alone does not tell: it is also non-zero when there is no
	// such unit. Removing the unit and the binary of a server that still runs
	// left it serving with nothing to stop it by (F73070).
	out, _ := installExecCommand("systemctl", "is-active", "uwas").Output()
	switch state := strings.TrimSpace(string(out)); state {
	case "active", "activating", "reloading", "deactivating":
		return fmt.Errorf("the uwas service could not be stopped (it is %s, systemctl stop: %v); nothing was removed — see journalctl -u uwas", state, stopErr)
	}
	installExecCommand("systemctl", "disable", "uwas").Run()
	fmt.Println("  - Service stopped and disabled")

	// Remove files. A file that is already gone is fine; any other failure is
	// reported and fails the command rather than printing "Removed".
	var failed []string
	removeFile := func(path, label string) {
		switch err := installOsRemove(path); {
		case err == nil:
			fmt.Printf("  - Removed %s\n", label)
		case errors.Is(err, os.ErrNotExist):
			fmt.Printf("  - %s was not present\n", label)
		default:
			failed = append(failed, fmt.Sprintf("%s: %v", path, err))
			fmt.Printf("  ! Could not remove %s: %v\n", label, err)
		}
	}
	removeFile("/etc/systemd/system/uwas.service", "systemd service")
	// The resilience drop-in written by scripts/install.sh would otherwise be
	// left behind and silently re-apply (WatchdogSec, Restart=always) to the
	// next unit that is installed under this name.
	if err := installOsRemoveAll("/etc/systemd/system/uwas.service.d"); err != nil {
		failed = append(failed, fmt.Sprintf("/etc/systemd/system/uwas.service.d: %v", err))
		fmt.Printf("  ! Could not remove the systemd drop-in directory: %v\n", err)
	}
	removeFile("/usr/bin/uwas", "/usr/bin/uwas symlink")
	// Unlinking a running executable is fine on Linux: the process keeps the
	// inode until it exits. (This branch used to promise a removal "on next
	// reboot" that nothing scheduled, so the binary stayed forever.)
	removeFile("/usr/local/bin/uwas", "/usr/local/bin/uwas")

	installExecCommand("systemctl", "daemon-reload").Run()

	if len(failed) > 0 {
		fmt.Println()
		return fmt.Errorf("uninstall incomplete, could not remove: %s", strings.Join(failed, "; "))
	}

	fmt.Println()
	fmt.Println("UWAS uninstalled. Config preserved at /etc/uwas/")
	fmt.Println("To remove everything: rm -rf /etc/uwas /var/www")
	return nil
}

// DoctorCommand runs diagnostics on the system.
func DoctorCommand(args []string) error {
	fmt.Println("UWAS Doctor — System Diagnostics")
	fmt.Println("=================================")
	fmt.Println()

	// Diagnose the config "uwas serve" starts with. Doctor searched
	// /etc/uwas first and never looked in ./.uwas, so it could name a different
	// file than the server uses (F14303).
	configPath := ""
	if p, found := findConfigFn(""); found {
		configPath = p
	}

	autoFix := false
	for _, arg := range args {
		if arg == "--fix" || arg == "-f" {
			autoFix = true
		}
	}

	// Import doctor package inline to avoid circular deps
	// We'll call it via the admin package or directly
	fmt.Printf("Config: %s\n", configPath)
	if autoFix {
		fmt.Println("Mode: AUTO-FIX enabled")
	} else {
		fmt.Println("Mode: Diagnose only (use --fix to auto-repair)")
	}
	fmt.Println()

	// Run checks directly using exec to call our own binary's API
	// Or implement checks here
	checks := runDoctorChecks(configPath, autoFix)

	ok, warn, fail, fixed := 0, 0, 0, 0
	for _, c := range checks {
		icon := "✓"
		switch c.status {
		case "ok":
			icon = "✓"
			ok++
		case "warn":
			icon = "⚠"
			warn++
		case "fail":
			icon = "✗"
			fail++
		case "fixed":
			icon = "★"
			fixed++
		}
		fmt.Printf("  %s %-20s %s\n", icon, c.name, c.message)
		if c.howTo != "" {
			fmt.Printf("    → %s\n", c.howTo)
		}
		if c.fix != "" {
			fmt.Printf("    ★ Auto-fixed: %s\n", c.fix)
		}
	}

	fmt.Println()
	fmt.Printf("Summary: %d ok, %d warnings, %d failures, %d fixed\n", ok, warn, fail, fixed)
	return nil
}

type cliCheck struct {
	name, status, message, howTo, fix string
}

func runDoctorChecks(configPath string, autoFix bool) []cliCheck {
	var checks []cliCheck

	// OS
	checks = append(checks, cliCheck{name: "OS", status: "ok", message: fmt.Sprintf("%s/%s", runtime.GOOS, runtime.GOARCH)})

	// PHP-FPM
	checks = append(checks, checkCLI_PHPFPM(autoFix))
	checks = append(checks, checkCLI_PHPModules())
	checks = append(checks, checkCLI_MySQL(autoFix))
	checks = append(checks, checkCLI_WebRoot(autoFix))
	checks = append(checks, checkCLI_Config(configPath))
	checks = append(checks, checkCLI_Disk())
	checks = append(checks, checkCLI_DNS())

	return checks
}

// Hooks for doctor check testing.
var (
	doctorExecCommand  = exec.Command
	doctorExecLookPath = exec.LookPath
	doctorOsStat       = os.Stat
)

// doctorDial connects to a php-fpm socket.
var doctorDial = func(path string) (net.Conn, error) { return net.DialTimeout("unix", path, 2*time.Second) }

// cliPHPFPM is one packaging of php-fpm: its default socket, its program (a
// name in PATH or a full path) and its unit.
type cliPHPFPM struct{ sock, bin, svc string }

// cliPHPFPMs lists Debian's and Ubuntu's packagings, then those of Red Hat and
// Remi (F73399), as the panel's Doctor does.
func cliPHPFPMs() []cliPHPFPM {
	versions := []string{"8.6", "8.5", "8.4", "8.3", "8.2", "8.1"}
	var list []cliPHPFPM
	for _, v := range versions {
		list = append(list, cliPHPFPM{"/run/php/php" + v + "-fpm.sock", "php-fpm" + v, "php" + v + "-fpm"})
	}
	list = append(list, cliPHPFPM{"/run/php-fpm/www.sock", "php-fpm", "php-fpm"})
	for _, v := range versions {
		v = "php" + strings.ReplaceAll(v, ".", "")
		list = append(list, cliPHPFPM{"/var/opt/remi/" + v + "/run/php-fpm/www.sock", "/opt/remi/" + v + "/root/usr/sbin/php-fpm", v + "-php-fpm"})
	}
	return list
}

func checkCLI_PHPFPM(autoFix bool) cliCheck {
	svc := ""
	for _, f := range cliPHPFPMs() {
		if _, err := doctorOsStat(f.sock); err != nil {
			continue
		}
		// A killed php-fpm leaves its socket file behind; only a refused
		// connection shows that (a user without access gets another error).
		conn, err := doctorDial(f.sock)
		if errors.Is(err, syscall.ECONNREFUSED) {
			if svc == "" {
				svc = f.svc
			}
			continue
		}
		if err == nil && conn != nil {
			conn.Close()
		}
		return cliCheck{name: "PHP-FPM", status: "ok", message: "Running at " + f.sock}
	}
	for _, f := range cliPHPFPMs() {
		if svc != "" {
			break
		}
		var err error
		if filepath.IsAbs(f.bin) {
			_, err = doctorOsStat(f.bin)
		} else {
			_, err = doctorExecLookPath(f.bin)
		}
		if err == nil {
			svc = f.svc
		}
	}
	if svc != "" {
		if autoFix {
			os.MkdirAll("/run/php", 0755)
			// A repair that failed is not a fix (F72791).
			if err := doctorExecCommand("systemctl", "start", svc).Run(); err != nil {
				return cliCheck{name: "PHP-FPM", status: "fail", message: "Could not start " + svc + ": " + err.Error(), howTo: "sudo systemctl start " + svc}
			}
			return cliCheck{name: "PHP-FPM", status: "fixed", message: "Started " + svc, fix: "systemctl start " + svc}
		}
		return cliCheck{name: "PHP-FPM", status: "fail", message: "Installed but not running", howTo: "sudo systemctl start " + svc}
	}
	return cliCheck{name: "PHP-FPM", status: "fail", message: "Not installed", howTo: "sudo apt install php8.3-fpm php8.3-mysql php8.3-curl php8.3-gd php8.3-mbstring php8.3-xml"}
}

func checkCLI_PHPModules() cliCheck {
	out, err := doctorExecCommand("php", "-m").Output()
	if err != nil {
		return cliCheck{name: "PHP Modules", status: "warn", message: "Cannot check"}
	}
	// Whole names: the built-in "libxml" is not the xml module.
	mods := strings.Fields(strings.ToLower(string(out)))
	missing := []string{}
	for _, m := range []string{"mysqli", "curl", "gd", "mbstring", "xml"} {
		if !slices.Contains(mods, m) {
			missing = append(missing, m)
		}
	}
	if len(missing) > 0 {
		return cliCheck{name: "PHP Modules", status: "warn", message: "Missing: " + joinStr(missing), howTo: "sudo apt install " + phpPkgs(missing)}
	}
	return cliCheck{name: "PHP Modules", status: "ok", message: "All required modules present"}
}

func checkCLI_MySQL(autoFix bool) cliCheck {
	// mysqld is MySQL's unit on Red Hat (F73398).
	servers := []struct{ svc, name string }{{"mariadb", "MariaDB"}, {"mysql", "MySQL"}, {"mysqld", "MySQL"}}
	for _, s := range servers {
		out, _ := doctorExecCommand("systemctl", "is-active", s.svc).Output()
		// Exact match: a substring test would also match "inactive".
		if strings.TrimSpace(string(out)) == "active" {
			return cliCheck{name: s.name, status: "ok", message: "Running"}
		}
	}
	// The mariadb or mysql client alone is no server that could be started (F73398).
	if !database.ServerInstalled(doctorExecLookPath, doctorOsStat) {
		return cliCheck{name: "MariaDB", status: "warn", message: "Not installed", howTo: "sudo apt install mariadb-server"}
	}
	s := servers[0]
	if _, err := doctorExecLookPath("mysqld"); err == nil {
		if _, err := doctorExecLookPath("mariadbd"); err != nil {
			s = servers[1]
		}
	}
	// An installed unit says it exactly.
unit:
	for _, known := range servers {
		for _, dir := range []string{"/etc/systemd/system/", "/usr/lib/systemd/system/", "/lib/systemd/system/"} {
			if _, err := doctorOsStat(dir + known.svc + ".service"); err == nil {
				s = known
				break unit
			}
		}
	}
	if autoFix {
		os.MkdirAll("/run/mysqld", 0755)
		doctorExecCommand("chown", "mysql:mysql", "/run/mysqld").Run()
		if err := doctorExecCommand("systemctl", "start", s.svc).Run(); err != nil {
			return cliCheck{name: s.name, status: "fail", message: "Could not start " + s.svc + ": " + err.Error(), howTo: "sudo systemctl start " + s.svc}
		}
		return cliCheck{name: s.name, status: "fixed", message: "Started", fix: "systemctl start " + s.svc}
	}
	return cliCheck{name: s.name, status: "fail", message: "Not running", howTo: "sudo systemctl start " + s.svc}
}

func checkCLI_WebRoot(autoFix bool) cliCheck {
	if _, err := doctorOsStat("/var/www"); err == nil {
		return cliCheck{name: "Web Root", status: "ok", message: "/var/www"}
	}
	if autoFix {
		if err := installOsMkdirAll("/var/www", 0755); err != nil {
			return cliCheck{name: "Web Root", status: "fail", message: "Could not create /var/www: " + err.Error(), howTo: "sudo mkdir -p /var/www && sudo chown www-data:www-data /var/www"}
		}
		doctorExecCommand("chown", "www-data:www-data", "/var/www").Run()
		return cliCheck{name: "Web Root", status: "fixed", message: "Created /var/www", fix: "mkdir /var/www"}
	}
	return cliCheck{name: "Web Root", status: "fail", message: "/var/www missing", howTo: "sudo mkdir -p /var/www && sudo chown www-data:www-data /var/www"}
}

func checkCLI_Config(path string) cliCheck {
	if path != "" {
		// A config that exists but does not load is the first thing a
		// diagnostic must say; reporting "ok" for any existing path hid it
		// (F14303).
		cfg, err := config.Load(path)
		if err != nil {
			return cliCheck{name: "Config", status: "fail", message: path + ": " + err.Error(), howTo: "Fix the error above; 'uwas config validate' shows it"}
		}
		if len(cfg.Warnings) > 0 {
			return cliCheck{name: "Config", status: "warn", message: path + ": " + cfg.Warnings[0], howTo: fmt.Sprintf("%d setting(s) ignored; 'uwas config validate' lists them", len(cfg.Warnings))}
		}
		return cliCheck{name: "Config", status: "ok", message: path}
	}
	return cliCheck{name: "Config", status: "warn", message: "No config found", howTo: "Run 'uwas serve' to create initial config"}
}

func checkCLI_Disk() cliCheck {
	out, err := doctorExecCommand("df", "-h", "/").Output()
	if err != nil {
		return cliCheck{name: "Disk", status: "ok", message: "OK"}
	}
	// The usage is in the row below the header (F73046).
	if lines := splitLines(string(out)); len(lines) > 1 {
		if fields := splitFields(lines[1]); len(fields) > 4 {
			c := cliCheck{name: "Disk", status: "ok", message: fields[4] + " used"}
			// The same limits as the panel's Doctor.
			if pct, err := strconv.Atoi(strings.TrimSuffix(fields[4], "%")); err == nil && pct >= 90 {
				c.status, c.howTo = "warn", "Free space on / (logs, old backups, caches)"
				if pct >= 95 {
					c.status = "fail"
				}
			}
			return c
		}
	}
	return cliCheck{name: "Disk", status: "ok", message: "OK"}
}

func checkCLI_DNS() cliCheck {
	out, err := doctorExecCommand("dig", "+short", "acme-v02.api.letsencrypt.org").Output()
	// dig exits 9 when no DNS server answered: it is there, DNS is not (F73693).
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return cliCheck{name: "DNS", status: "warn", message: "dig not available"}
	}
	// dig exits 0 for a name it could not resolve and prints nothing.
	if err != nil || strings.TrimSpace(string(out)) == "" {
		return cliCheck{name: "DNS", status: "fail", message: "Cannot resolve Let's Encrypt API — SSL certificates will fail", howTo: "Check /etc/resolv.conf and DNS settings"}
	}
	return cliCheck{name: "DNS", status: "ok", message: "Working"}
}

func toLower(s string) string {
	b := make([]byte, len(s))
	for i := range s {
		if s[i] >= 'A' && s[i] <= 'Z' {
			b[i] = s[i] + 32
		} else {
			b[i] = s[i]
		}
	}
	return string(b)
}

func joinStr(ss []string) string {
	result := ""
	for i, s := range ss {
		if i > 0 {
			result += ", "
		}
		result += s
	}
	return result
}

func phpPkgs(mods []string) string {
	result := ""
	for i, m := range mods {
		if i > 0 {
			result += " "
		}
		m = toLower(m)
		if m == "mysqli" {
			m = "mysql" // the Debian package that holds it (F73714)
		}
		result += "php-" + m
	}
	return result
}

func splitFields(s string) []string {
	lines := make([]string, 0)
	for _, line := range splitLines(s) {
		lines = append(lines, splitWhitespace(line)...)
	}
	return lines
}

func splitLines(s string) []string {
	var lines []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			lines = append(lines, s[start:i])
			start = i + 1
		}
	}
	if start < len(s) {
		lines = append(lines, s[start:])
	}
	return lines
}

func splitWhitespace(s string) []string {
	var fields []string
	start := -1
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' || s[i] == '\t' {
			if start >= 0 {
				fields = append(fields, s[start:i])
				start = -1
			}
		} else {
			if start < 0 {
				start = i
			}
		}
	}
	if start >= 0 {
		fields = append(fields, s[start:])
	}
	return fields
}

// migrateLegacyConfigs scans well-known pre-/etc/uwas/ install paths and
// copies their domain YAML files (and optional inline domain blocks from
// their main config) into /etc/uwas/domains.d/ so a fresh install
// preserves operator data instead of orphaning it. Destination files are
// never overwritten — if a domain already exists at the new path, the old
// one is left untouched on disk so the operator can compare. Migrated
// source files are renamed to *.migrated so subsequent installs don't
// re-import the same data over the operator's edits.
//
// This is the v0.5.7 answer to "I ran install and my domains disappeared":
// they didn't disappear, they were just at /root/.uwas/ while the new
// systemd unit serves /etc/uwas/. We bridge that gap automatically.
func migrateLegacyConfigs(destDomainsDir, destCfgPath string) {
	legacyPaths := []string{
		"/root/.uwas",
		"/root/uwas",
		"/opt/uwas",
		"/etc/uwas-legacy",
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" && home != "/root" {
		legacyPaths = append(legacyPaths, filepath.Join(home, ".uwas"))
		legacyPaths = append(legacyPaths, filepath.Join(home, ".config", "uwas"))
	}

	// The loader refuses a host defined twice and a file it cannot parse, and
	// the server then does not start: neither may be brought in (F73692).
	known := configuredHosts(destDomainsDir, destCfgPath)

	migrated := 0
	for _, legacyDir := range legacyPaths {
		info, err := installOsStat(legacyDir)
		if err != nil || !info.IsDir() {
			continue
		}
		// Skip the destination itself if a legacy path happens to alias it.
		if absLegacy, _ := filepath.Abs(legacyDir); absLegacy == filepath.Dir(destDomainsDir) {
			continue
		}

		// (a) Per-domain files in <legacy>/domains.d/ — straight copy.
		legacyDomainsDir := filepath.Join(legacyDir, "domains.d")
		if entries, derr := os.ReadDir(legacyDomainsDir); derr == nil {
			for _, e := range entries {
				if e.IsDir() {
					continue
				}
				name := e.Name()
				if !strings.HasSuffix(name, ".yaml") && !strings.HasSuffix(name, ".yml") {
					continue
				}
				src := filepath.Join(legacyDomainsDir, name)
				dst := filepath.Join(destDomainsDir, name)
				if _, err := installOsStat(dst); err == nil {
					continue // already exists at destination — don't clobber
				}
				domains, perr := config.LoadDomainFile(src)
				if perr != nil {
					fmt.Printf("  ! Not migrated: %s (%v)\n", src, perr)
					continue
				}
				if i := slices.IndexFunc(domains, func(d config.Domain) bool { return known[config.CanonicalHost(d.Host)] }); i >= 0 {
					fmt.Printf("  ! Not migrated: %s (%s is already configured)\n", src, domains[i].Host)
					continue
				}
				data, rerr := installOsReadFile(src)
				if rerr != nil {
					continue
				}
				if werr := installOsWriteFile(dst, data, 0600); werr == nil {
					_ = os.Rename(src, src+".migrated")
					migrated++
					for _, d := range domains {
						known[config.CanonicalHost(d.Host)] = true
					}
				}
			}
		}

		// (b) Inline domain blocks in <legacy>/uwas.yaml — extract the
		// "domains:" array and split into per-host files. Done with a
		// simple YAML parse rather than string surgery so anchors and
		// comments inside the inline form are handled correctly.
		legacyCfg := filepath.Join(legacyDir, "uwas.yaml")
		if data, rerr := installOsReadFile(legacyCfg); rerr == nil {
			if n := migrateInlineDomains(data, destDomainsDir, known); n > 0 {
				migrated += n
				_ = os.Rename(legacyCfg, legacyCfg+".migrated")
			}
		}
	}

	if migrated > 0 {
		fmt.Printf("  ✓ Migrated %d domain config(s) from legacy install paths\n", migrated)
	}
}

// configuredHosts returns the hosts the installed configuration defines, in the
// main file or in any domain file it loads.
func configuredHosts(domainsDir, cfgPath string) map[string]bool {
	files, _ := domainConfigFiles(cfgPath)
	files = append(files, cfgPath)
	for _, pattern := range []string{"*.yaml", "*.yml"} {
		found, _ := filepath.Glob(filepath.Join(domainsDir, pattern))
		files = append(files, found...)
	}
	hosts := map[string]bool{}
	for _, f := range files {
		domains, _ := config.LoadDomainFile(f)
		for _, d := range domains {
			hosts[config.CanonicalHost(d.Host)] = true
		}
	}
	return hosts
}

// migrateInlineDomains parses the "domains:" array out of a legacy uwas.yaml
// blob and writes each entry to destDomainsDir/<host>.yaml. Returns the
// number of files actually written (skipping any host in known, which it adds
// to, and any whose target file already exists). The parse uses a loose schema — we only need the host
// field to name the file; the rest is round-tripped opaquely.
func migrateInlineDomains(data []byte, destDomainsDir string, known map[string]bool) int {
	type loose struct {
		Domains []map[string]any `yaml:"domains"`
	}
	var doc loose
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return 0
	}
	written := 0
	for _, d := range doc.Domains {
		hostAny, ok := d["host"]
		if !ok {
			continue
		}
		host, _ := hostAny.(string)
		if host == "" {
			continue
		}
		if known[config.CanonicalHost(host)] {
			fmt.Printf("  ! Not migrated: %s is already configured\n", host)
			continue
		}
		clean := strings.ReplaceAll(host, ":", "_")
		clean = filepath.Base(clean)
		dst := filepath.Join(destDomainsDir, clean+".yaml")
		if _, err := installOsStat(dst); err == nil {
			continue
		}
		body, merr := yaml.Marshal(d)
		if merr != nil {
			continue
		}
		if werr := installOsWriteFile(dst, body, 0600); werr == nil {
			written++
			known[config.CanonicalHost(host)] = true
		}
	}
	return written
}

// dumpUnitDiagnostics prints `systemctl status` and the tail of the journal
// for the uwas unit so a failed install surfaces the actual root cause
// inline. Best-effort: if systemctl or journalctl isn't available, we just
// skip — the install error message itself still flows up to the operator.
func dumpUnitDiagnostics() {
	fmt.Fprintln(os.Stderr)
	fmt.Fprintln(os.Stderr, "  ─── systemctl status uwas ───")
	if out, _ := installExecCommand("systemctl", "status", "uwas", "--no-pager", "-n", "0").CombinedOutput(); len(out) > 0 {
		for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
			fmt.Fprintln(os.Stderr, "  "+line)
		}
	}
	fmt.Fprintln(os.Stderr)
	fmt.Fprintln(os.Stderr, "  ─── journalctl -u uwas (last 20 lines) ───")
	if out, _ := installExecCommand("journalctl", "-u", "uwas", "--no-pager", "-n", "20").CombinedOutput(); len(out) > 0 {
		for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
			fmt.Fprintln(os.Stderr, "  "+line)
		}
	}
	fmt.Fprintln(os.Stderr)
}
