// Package database manages MySQL/MariaDB databases for hosted domains.
package database

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

// Testable hooks — replaced in tests for full coverage.
var (
	runtimeGOOS    = runtime.GOOS
	execCommandFn  = exec.Command
	execLookPathFn = exec.LookPath
	runMySQLFn     = runMySQL
	osStatFn       = os.Stat
	osReadFileFn   = os.ReadFile
	osWriteFileFn  = os.WriteFile
	osMkdirAllFn   = os.MkdirAll
	osRemoveAllFn  = os.RemoveAll
)

// DBInfo represents a database.
type DBInfo struct {
	Name     string `json:"name"`
	User     string `json:"user"`
	Password string `json:"password,omitempty"`
	Host     string `json:"host"`
	Size     string `json:"size,omitempty"`
	Tables   int    `json:"tables,omitempty"`
}

// Status checks if MySQL/MariaDB is installed and running.
type Status struct {
	Installed bool   `json:"installed"`
	Running   bool   `json:"running"`
	Version   string `json:"version"`
	Backend   string `json:"backend"` // "mysql", "mariadb", "none"
}

// GetStatus checks MySQL/MariaDB availability.
func GetStatus() Status {
	if runtimeGOOS == "windows" {
		return Status{Backend: "none"}
	}

	st := Status{}

	// Check mariadb first, then mysql
	for _, bin := range []string{"mariadb", "mysql"} {
		if path, err := execLookPathFn(bin); err == nil {
			st.Installed = true
			if bin == "mariadb" {
				st.Backend = "mariadb"
			} else {
				st.Backend = "mysql"
			}
			// Get version
			out, err := execCommandFn(path, "--version").Output()
			if err == nil {
				st.Version = strings.TrimSpace(string(out))
			}
			break
		}
	}

	if !st.Installed {
		st.Backend = "none"
		return st
	}

	// Check if running — try multiple methods
	for _, method := range [][]string{
		{"mysqladmin", "ping", "--silent"},
		{"mariadb-admin", "ping", "--silent"},
		{"mysql", "-u", "root", "-e", "SELECT 1"},
		{"mariadb", "-u", "root", "-e", "SELECT 1"},
	} {
		bin, err := execLookPathFn(method[0])
		if err != nil {
			continue
		}
		cmd := execCommandFn(bin, method[1:]...)
		_, err = cmd.CombinedOutput()
		if err == nil {
			st.Running = true
			break
		}
	}

	// The client alone (used for Docker or remote databases) is no server: it
	// cannot be started, but one can be installed (F73317).
	if !st.Running && !ServerInstalled(execLookPathFn, osStatFn) {
		return Status{Backend: "none"}
	}
	return st
}

// ServerInstalled reports whether this host has a MySQL or MariaDB server, as
// opposed to only its client: its program, some of which are outside PATH, or
// its unit.
func ServerInstalled(lookPath func(string) (string, error), stat func(string) (os.FileInfo, error)) bool {
	for _, bin := range []string{"mariadbd", "mysqld", "mysqld_safe", "mariadbd-safe"} {
		if _, err := lookPath(bin); err == nil {
			return true
		}
		for _, dir := range []string{"/usr/sbin/", "/usr/libexec/"} {
			if _, err := stat(dir + bin); err == nil {
				return true
			}
		}
	}
	for _, unit := range []string{"mariadb", "mysql", "mysqld"} {
		for _, dir := range []string{"/etc/systemd/system/", "/usr/lib/systemd/system/", "/lib/systemd/system/"} {
			if _, err := stat(dir + unit + ".service"); err == nil {
				return true
			}
		}
	}
	return false
}

// killNativeServers kills the host's own database servers. The names alone also
// match the servers inside containers, UWAS's own among them, which were killed
// with it, so only this PID namespace counts (F73044).
func killNativeServers() {
	for _, name := range []string{"mysqld", "mariadbd"} {
		execCommandFn("pkill", "-9", "--ns", strconv.Itoa(os.Getpid()), "--nslist", "pid", name).Run()
	}
}

// StartService starts MySQL/MariaDB service.
func StartService() error {
	if runtimeGOOS == "windows" {
		return fmt.Errorf("not supported on Windows")
	}

	// Ensure socket directory exists (common issue after reboot).
	for _, dir := range []string{"/run/mysqld", "/var/run/mysqld"} {
		osMkdirAllFn(dir, 0755)
		execCommandFn("chown", "mysql:mysql", dir).Run()
	}

	// Try mariadb first, then mysql
	var lastErr string
	for _, svc := range []string{"mariadb", "mysql", "mysqld"} {
		out, err := execCommandFn("systemctl", "start", svc).CombinedOutput()
		if err == nil {
			execCommandFn("systemctl", "enable", svc).Run()
			return nil
		}
		lastErr = strings.TrimSpace(string(out))
	}
	// Collect journal for diagnosis
	diag := collectDBDiagnostics()
	return fmt.Errorf("could not start MySQL/MariaDB: %s\n%s", lastErr, diag)
}

// StopService stops MySQL/MariaDB service.
func StopService() error {
	if runtimeGOOS == "windows" {
		return fmt.Errorf("not supported on Windows")
	}
	var lastErr string
	for _, svc := range []string{"mariadb", "mysql", "mysqld"} {
		out, err := execCommandFn("systemctl", "stop", svc).CombinedOutput()
		if err == nil {
			return nil
		}
		lastErr = strings.TrimSpace(string(out))
	}
	// Force kill as fallback
	killNativeServers()
	return fmt.Errorf("could not stop MySQL/MariaDB (force killed): %s", lastErr)
}

// RestartService restarts MySQL/MariaDB service.
func RestartService() error {
	if runtimeGOOS == "windows" {
		return fmt.Errorf("not supported on Windows")
	}
	var lastErr string
	for _, svc := range []string{"mariadb", "mysql", "mysqld"} {
		out, err := execCommandFn("systemctl", "restart", svc).CombinedOutput()
		if err == nil {
			return nil
		}
		lastErr = strings.TrimSpace(string(out))
	}
	diag := collectDBDiagnostics()
	return fmt.Errorf("could not restart MySQL/MariaDB: %s\n%s", lastErr, diag)
}

// RepairService attempts to fix a broken MariaDB/MySQL installation:
// 1. Fix dpkg/apt broken state
// 2. Recreate data directory with proper ownership
// 3. Run mariadb-install-db / mysql_install_db
// 4. Start the service
func RepairService() (string, error) {
	if runtimeGOOS == "windows" {
		return "", fmt.Errorf("not supported on Windows")
	}

	var log strings.Builder

	// Step 1: Fix broken dpkg/apt state
	if _, err := execLookPathFn("dpkg"); err == nil {
		out, _ := execCommandFn("dpkg", "--configure", "-a").CombinedOutput()
		log.WriteString("dpkg --configure -a:\n" + string(out) + "\n")

		out, _ = execCommandFn("apt", "--fix-broken", "install", "-y").CombinedOutput()
		log.WriteString("apt --fix-broken install:\n" + string(out) + "\n")
	}

	// Step 2: Stop any stuck processes
	for _, svc := range []string{"mariadb", "mysql", "mysqld"} {
		execCommandFn("systemctl", "stop", svc).Run()
	}
	killNativeServers()
	log.WriteString("Killed any running DB processes\n")

	// Step 3: Recreate data directory
	for _, dir := range []string{"/var/lib/mysql", "/run/mysqld", "/var/run/mysqld", "/var/log/mysql"} {
		osMkdirAllFn(dir, 0755)
		execCommandFn("chown", "mysql:mysql", dir).Run()
	}
	log.WriteString("Created /var/lib/mysql + socket dirs with mysql:mysql ownership\n")

	// Step 4: Initialize database (mariadb-install-db or mysql_install_db)
	for _, bin := range []string{"mariadb-install-db", "mysql_install_db"} {
		path, err := execLookPathFn(bin)
		if err != nil {
			continue
		}
		out, err := execCommandFn(path, "--user=mysql", "--datadir=/var/lib/mysql").CombinedOutput()
		log.WriteString(bin + ":\n" + string(out) + "\n")
		if err == nil {
			log.WriteString("Database initialized successfully\n")
			break
		}
	}

	// Step 5: Start service
	for _, svc := range []string{"mariadb", "mysql", "mysqld"} { // F73465
		out, err := execCommandFn("systemctl", "start", svc).CombinedOutput()
		if err == nil {
			execCommandFn("systemctl", "enable", svc).Run()
			log.WriteString("Service " + svc + " started\n")

			// Step 6: Secure installation
			runMySQLFn("DELETE FROM mysql.user WHERE User='';")
			runMySQLFn("FLUSH PRIVILEGES;")
			log.WriteString("Basic security applied\n")
			return log.String(), nil
		}
		log.WriteString("start " + svc + ": " + string(out) + "\n")
	}

	return log.String(), fmt.Errorf("repair completed but service could not start — check output for details")
}

// ForceUninstall does a more aggressive uninstall when normal uninstall fails:
// kills processes, removes packages with dpkg --force, cleans all data.
func ForceUninstall() (string, error) {
	if runtimeGOOS == "windows" {
		return "", fmt.Errorf("not supported on Windows")
	}

	var log strings.Builder

	// Kill everything
	execCommandFn("systemctl", "stop", "mariadb").Run()
	execCommandFn("systemctl", "stop", "mysql").Run()
	killNativeServers()
	log.WriteString("Killed all DB processes\n")

	// Force remove with dpkg
	if _, err := execLookPathFn("dpkg"); err == nil {
		// Find all mariadb/mysql packages
		out, _ := execCommandFn("dpkg", "-l").Output()
		for _, line := range strings.Split(string(out), "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 2 && isDBServerPackage(fields[1]) {
				pkg := fields[1]
				o, _ := execCommandFn("dpkg", "--force-all", "--purge", pkg).CombinedOutput()
				log.WriteString("purge " + pkg + ": " + strings.TrimSpace(string(o)) + "\n")
			}
		}
	}

	// Clean up everything
	for _, path := range []string{
		"/var/lib/mysql",
		"/var/log/mysql",
		"/run/mysqld",
		"/var/run/mysqld",
		"/etc/mysql",
		"/etc/my.cnf",
		"/etc/my.cnf.d",
	} {
		if _, err := osStatFn(path); err == nil {
			osRemoveAllFn(path)
			log.WriteString("Removed " + path + "\n")
		}
	}

	// Remove user
	execCommandFn("userdel", "-f", "mysql").Run()
	execCommandFn("groupdel", "mysql").Run()
	log.WriteString("Removed mysql user/group\n")

	// The client libraries that stay need mariadb-common and mysql-common, which
	// were purged above: apt refuses every later install until they are back
	// (F73100).
	var fixErr error
	if _, err := execLookPathFn("apt"); err == nil {
		if out, err := execCommandFn("apt", "--fix-broken", "install", "-y").CombinedOutput(); err != nil {
			log.WriteString("apt --fix-broken install: " + strings.TrimSpace(string(out)) + "\n")
			fixErr = fmt.Errorf("packages removed, but apt could not repair the dependencies of the remaining ones; run 'apt --fix-broken install': %w", err)
		}
	}

	// Clean apt cache
	execCommandFn("apt", "autoremove", "-y").Run()
	execCommandFn("apt", "clean").Run()
	execCommandFn("systemctl", "daemon-reload").Run()
	log.WriteString("Cleaned apt cache + daemon-reload\n")

	return log.String(), fixErr
}

// isDBServerPackage reports whether pkg is one of MariaDB's or MySQL's own
// packages. php8.3-mysql or postfix-mysql belong to other programs, and the
// lib* client libraries are what those link against; purging them with
// --force-all broke every PHP site for good (F73100).
func isDBServerPackage(pkg string) bool {
	return strings.HasPrefix(pkg, "mariadb-") || strings.HasPrefix(pkg, "mysql-") || strings.HasPrefix(pkg, "default-mysql-")
}

// presentPackages returns those of names dpkg has on the system, or all of them
// when it reports none. apt removes nothing at all when its lists lack one of
// the names it is given.
func presentPackages(names ...string) []string {
	// The exit code only says that some of the names are unknown.
	out, _ := execCommandFn("dpkg-query", append([]string{"-W", "-f", "${db:Status-Status} ${Package}\n"}, names...)...).Output()
	var present []string
	for _, line := range strings.Split(string(out), "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[0] != "not-installed" && slices.Contains(names, f[1]) {
			present = append(present, f[1])
		}
	}
	if len(present) == 0 {
		return names
	}
	return present
}

// UninstallService completely removes MySQL/MariaDB packages and data.
func UninstallService() (string, error) {
	if runtimeGOOS == "windows" {
		return "", fmt.Errorf("not supported on Windows")
	}

	var log strings.Builder

	// Stop first
	StopService()
	log.WriteString("Service stopped\n")

	// Purge packages. When they stay installed the data stays too, and the
	// caller hears about it (F73043).
	var purgeErr error
	if _, err := execLookPathFn("apt"); err == nil {
		pkgs := presentPackages("mariadb-server", "mariadb-client", "mariadb-common",
			"mysql-server", "mysql-client", "mysql-common")
		out, err := execCommandFn("apt", append([]string{"purge", "-y"}, pkgs...)...).CombinedOutput()
		log.WriteString(string(out))
		if err != nil {
			purgeErr = fmt.Errorf("apt purge: %w: %s", err, strings.TrimSpace(string(out)))
		} else {
			execCommandFn("apt", "autoremove", "-y").CombinedOutput()
		}
	} else if _, err := execLookPathFn("dnf"); err == nil {
		out, err := execCommandFn("dnf", "remove", "-y",
			"mariadb-server", "mariadb", "mysql-server", "mysql",
		).CombinedOutput()
		log.WriteString(string(out))
		if err != nil {
			purgeErr = fmt.Errorf("dnf remove: %w: %s", err, strings.TrimSpace(string(out)))
		}
	}
	if purgeErr != nil {
		return log.String(), fmt.Errorf("packages not removed, data kept, service stopped (Force Uninstall removes both): %w", purgeErr)
	}

	// Clean up leftover data and sockets
	for _, path := range []string{
		"/var/lib/mysql",
		"/var/log/mysql",
		"/run/mysqld",
		"/var/run/mysqld",
		"/etc/mysql",
	} {
		if _, err := osStatFn(path); err == nil {
			osRemoveAllFn(path)
			log.WriteString("Removed " + path + "\n")
		}
	}

	// Remove system user
	execCommandFn("userdel", "mysql").Run()
	execCommandFn("groupdel", "mysql").Run()
	log.WriteString("Removed mysql user/group\n")

	execCommandFn("systemctl", "daemon-reload").Run()
	log.WriteString("systemctl daemon-reload done\n")

	return log.String(), nil
}

// DiagnoseService returns diagnostic info about the database service.
func DiagnoseService() map[string]any {
	diag := map[string]any{}

	// Service status. systemctl prints "inactive" for a unit that does not
	// exist, so that answer counts only when no other unit has a better one
	// (F73465).
	for _, svc := range []string{"mariadb", "mysql", "mysqld"} {
		out, err := execCommandFn("systemctl", "is-active", svc).Output()
		status := strings.TrimSpace(string(out))
		found := err == nil || (status != "" && status != "inactive" && status != "unknown")
		if found || (status != "" && diag["service_name"] == nil) {
			diag["service_name"] = svc
			diag["service_status"] = status
		}
		if found {
			break
		}
	}

	// Journal errors (last 20 lines)
	for _, svc := range []string{"mariadb", "mysql", "mysqld"} {
		out, err := execCommandFn("journalctl", "-u", svc, "-n", "20", "--no-pager", "-q").Output()
		if err == nil && len(out) > 0 {
			diag["journal"] = strings.TrimSpace(string(out))
			break
		}
	}

	// Socket check
	for _, sock := range []string{"/run/mysqld/mysqld.sock", "/var/run/mysqld/mysqld.sock", "/tmp/mysql.sock"} {
		if _, err := osStatFn(sock); err == nil {
			diag["socket"] = sock
			break
		}
	}

	// PID file check
	for _, pid := range []string{"/run/mysqld/mysqld.pid", "/var/run/mysqld/mysqld.pid"} {
		if data, err := osReadFileFn(pid); err == nil {
			diag["pid_file"] = pid
			diag["pid"] = strings.TrimSpace(string(data))
			break
		}
	}

	// Disk space
	out, err := execCommandFn("df", "-h", "/var/lib/mysql").Output()
	if err == nil {
		diag["disk"] = strings.TrimSpace(string(out))
	}

	// Data directory permissions
	if info, err := osStatFn("/var/lib/mysql"); err == nil {
		diag["data_dir_mode"] = info.Mode().String()
	} else {
		diag["data_dir"] = "missing"
	}

	return diag
}

func collectDBDiagnostics() string {
	var sb strings.Builder
	for _, svc := range []string{"mariadb", "mysql", "mysqld"} {
		out, err := execCommandFn("journalctl", "-u", svc, "-n", "10", "--no-pager", "-q").Output()
		if err == nil && len(out) > 10 {
			sb.WriteString("--- journalctl -u " + svc + " ---\n")
			sb.WriteString(strings.TrimSpace(string(out)))
			sb.WriteString("\n")
			break
		}
	}
	return sb.String()
}

// ListDatabases returns all UWAS-managed databases.
func ListDatabases() ([]DBInfo, error) {
	sql := `SELECT
		SCHEMA_NAME,
		ROUND(COALESCE(SUM(DATA_LENGTH + INDEX_LENGTH), 0) / 1024 / 1024, 2) AS size_mb,
		COUNT(TABLE_NAME) AS table_count
	FROM information_schema.SCHEMATA
	LEFT JOIN information_schema.TABLES ON TABLE_SCHEMA = SCHEMA_NAME
	WHERE SCHEMA_NAME NOT IN ('information_schema', 'mysql', 'performance_schema', 'sys')
	GROUP BY SCHEMA_NAME
	ORDER BY SCHEMA_NAME`

	out, err := runMySQLFn(sql)
	if err != nil {
		return nil, fmt.Errorf("list databases: %w", err)
	}

	var dbs []DBInfo
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		fields := strings.Fields(line)
		// SCHEMA_NAME is also a valid database name. Match the header row.
		if len(fields) == 0 || (len(fields) == 3 && fields[0] == "SCHEMA_NAME" &&
			(fields[1] == "size_mb" && fields[2] == "table_count" || fields[1] == "size" && fields[2] == "tables")) {
			continue
		}
		db := DBInfo{Name: fields[0], Host: "localhost"}
		if len(fields) >= 2 {
			db.Size = fields[1] + " MB"
		}
		if len(fields) >= 3 {
			if _, err := fmt.Sscanf(fields[2], "%d", &db.Tables); err != nil {
				db.Tables = 0
			}
		}
		dbs = append(dbs, db)
	}
	// The User column was always empty (#162): say which account holds the
	// grant on each database. Best-effort — the list stands without it.
	if owners, err := databaseOwners(); err == nil {
		for i := range dbs {
			if o := owners[dbs[i].Name]; len(o) > 0 {
				users := make([]string, 0, len(o))
				for _, g := range o {
					users = append(users, g.User)
				}
				dbs[i].User = strings.Join(users, ", ")
				dbs[i].Host = o[0].Host
			}
		}
	}
	return dbs, nil
}

var grantPatternReplacer = strings.NewReplacer(`\\_`, "_", `\\%`, "%", `\_`, "_", `\%`, "%")

// databaseOwners maps each database to the accounts holding a database-level
// grant on it (mysql.db), in user order. The Db column stores a GRANT pattern,
// so the escaped wildcards "\_" and "\%" are unescaped.
func databaseOwners() (map[string][]DBUser, error) {
	out, err := runMySQLFn("SELECT Db, User, Host FROM mysql.db WHERE User <> '' ORDER BY Db, User")
	if err != nil {
		return nil, err
	}
	owners := map[string][]DBUser{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Fields(line)
		if len(f) != 3 || (f[0] == "Db" && f[1] == "User" && f[2] == "Host") {
			continue
		}
		// --batch output escapes the backslash, so the stored "wp\_x" reads
		// "wp\\_x". An unescaped "_" is a wildcard that also matches itself,
		// so the pattern is used as the name; a "%" pattern names no database.
		db := grantPatternReplacer.Replace(f[0])
		owners[db] = append(owners[db], DBUser{User: f[1], Host: f[2]})
	}
	return owners, nil
}

// CreateResult contains the created database credentials.
type CreateResult struct {
	Name     string `json:"name"`
	User     string `json:"user"`
	Password string `json:"password"`
	Host     string `json:"host"`
}

// RemoteAccessResult contains the effective settings applied for remote DB access.
type RemoteAccessResult struct {
	User       string `json:"user"`
	Host       string `json:"host"`
	Database   string `json:"database,omitempty"`
	Password   string `json:"password,omitempty"`
	ConfigPath string `json:"config_path"`
	Restarted  bool   `json:"restarted"`
}

// CreateDatabase creates a new MySQL database and user. Returns credentials.
func CreateDatabase(name, user, password, host string) (*CreateResult, error) {
	if name == "" {
		return nil, invalidInputf("database name required")
	}
	if !validDBIdentifier(name) {
		return nil, invalidInputf("invalid database name: only letters, digits and underscore allowed (max 64 chars)")
	}
	if user == "" {
		user = name
	}
	if !validDBIdentifier(user) {
		return nil, invalidInputf("invalid username: only letters, digits and underscore allowed (max 64 chars)")
	}
	if host == "" {
		host = "localhost"
	}
	if strings.ContainsRune(password, 0) || strings.ContainsRune(host, 0) {
		return nil, invalidInputf("invalid password or host: null byte not allowed")
	}
	// CREATE DATABASE IF NOT EXISTS silently reuses an existing schema. The
	// GRANT below would then give a newly-created account access to another
	// site's data while reporting a fresh database to the caller.
	if exists, err := DatabaseExists(name); err != nil {
		return nil, fmt.Errorf("look up database %q: %w", name, err)
	} else if exists {
		return nil, fmt.Errorf("create database %q: %w", name, ErrDatabaseExists)
	}
	if password == "" {
		var err error
		password, err = generateDBPassword()
		if err != nil {
			return nil, fmt.Errorf("create database %q: %w", name, err)
		}
	}
	// CREATE USER IF NOT EXISTS leaves an existing account untouched, so the
	// password returned below would never have been set while that account
	// (possibly another site's) was granted on the new database (F11900).
	if exists, err := dbUserExists(user, host); err != nil {
		return nil, fmt.Errorf("create database %q: %w", name, err)
	} else if exists {
		return nil, fmt.Errorf("create database %q: %w: %s@%s", name, ErrUserExists, user, host)
	}

	// The account comes first: the client stops at the first error, so a refused
	// password leaves no schema that makes the retry fail as existing (F72925).
	sql := fmt.Sprintf(`
		CREATE USER '%s'@'%s' IDENTIFIED BY '%s';
		CREATE DATABASE %s CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
		GRANT ALL PRIVILEGES ON %s.* TO '%s'@'%s';
		FLUSH PRIVILEGES;
	`, escapeSQL(user), escapeSQL(host), escapeSQL(password), backtick(name), grantDBIdent(name), escapeSQL(user), escapeSQL(host))

	_, err := runMySQLFn(sql)
	if err != nil {
		return nil, fmt.Errorf("create database %q (user %q@%q): %w", name, user, host, err)
	}
	return &CreateResult{Name: name, User: user, Password: password, Host: host}, nil
}

// ErrInvalidInput marks an error that is the caller's fault (a name, user,
// host or password the validators refuse). Handlers answer it with 400. The
// error text is unchanged; errors.Is matches through the inputError type.
var ErrInvalidInput = errors.New("invalid input")

type inputError string

func (e inputError) Error() string        { return string(e) }
func (e inputError) Is(target error) bool { return target == ErrInvalidInput }

func invalidInputf(format string, args ...any) error {
	return inputError(fmt.Sprintf(format, args...))
}

// ErrContainerExists reports that a Docker database container with the
// requested name already exists (a conflict, not a server fault).
var ErrContainerExists = errors.New("container already exists")

// ErrDatabaseExists reports that CreateDatabase was asked to reuse an
// existing schema, which could expose that schema to the new account.
var ErrDatabaseExists = errors.New("database already exists")

type conflictError string

func (e conflictError) Error() string        { return string(e) }
func (e conflictError) Is(target error) bool { return target == ErrContainerExists }

// ErrUserExists reports that the account CreateDatabase was asked to create is
// already present on the server.
var ErrUserExists = errors.New("database user already exists")

// dbUserExists reports whether user@host is already an account on the server.
func dbUserExists(user, host string) (bool, error) {
	out, err := runMySQLFn(fmt.Sprintf(
		"SELECT COUNT(*) FROM mysql.user WHERE User = '%s' AND Host = '%s'",
		escapeSQL(user), escapeSQL(host)))
	if err != nil {
		return false, fmt.Errorf("look up user %q@%q: %w", user, host, err)
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if n, convErr := strconv.Atoi(strings.TrimSpace(line)); convErr == nil && n > 0 {
			return true, nil
		}
	}
	return false, nil
}

// DropDatabase removes a database and its user.
func DropDatabase(name, user, host string) error {
	if !validDBIdentifier(name) {
		return invalidInputf("invalid database name")
	}
	if user == "" {
		user = name
	}
	// user is used in a SQL string literal via escapeSQL, which does not block
	// SQL metacharacters like single-quote. Without this guard, a username like
	// "admin'#" breaks the string and enables SQL comment injection:
	//   DROP USER IF EXISTS 'admin'#'@'host'  → drops user 'admin'
	if !validDBIdentifier(user) {
		return invalidInputf("invalid database user")
	}
	if host == "" {
		host = "localhost"
	}
	if strings.ContainsRune(host, 0) {
		return invalidInputf("invalid host: null byte not allowed")
	}

	// DROP DATABASE does not revoke the privileges granted on it. Only the
	// account named after the database is dropped below, so an account created
	// with its own name or host (e.g. site_user@%) would keep ALL on this
	// schema name and silently gain access to whatever database is later
	// created under it (F11600).
	sql := schemaRevokeSQL(runMySQLFn, name) + fmt.Sprintf("DROP DATABASE IF EXISTS %s;\n", backtick(name))
	if !usedByOtherSchema(runMySQLFn, name, user, host) {
		sql += fmt.Sprintf("DROP USER IF EXISTS '%s'@'%s';\n", escapeSQL(user), escapeSQL(host))
	}
	sql += "FLUSH PRIVILEGES;\n"

	if _, err := runMySQLFn(sql); err != nil {
		return fmt.Errorf("drop database %q (user %q@%q): %w", name, user, host, err)
	}
	return nil
}

// schemaRevokeSQL returns REVOKE statements for every account holding a
// schema-level grant on name (as granted by CreateDatabase, which escapes the
// wildcards, or by an older unescaped grant). The lookup is best effort: if it
// fails the caller drops the database as before. run executes a query on the
// server.
func schemaRevokeSQL(run func(string) (string, error), name string) string {
	esc := grantEscape(name)
	out, err := run(fmt.Sprintf(
		"SELECT User, Host, IF(Db = '%s', 'esc', 'plain') FROM mysql.db WHERE Db IN ('%s', '%s')",
		escapeSQL(esc), escapeSQL(esc), escapeSQL(name)))
	if err != nil {
		return ""
	}
	var b strings.Builder
	seen := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || f[0] == "User" {
			continue
		}
		u, h, kind := f[0], f[1], f[2]
		if _, ok := protectedMySQLUsers[u]; ok {
			continue
		}
		key := u + "@" + h + "/" + kind
		if seen[key] {
			continue
		}
		seen[key] = true
		ident := grantDBIdent(name)
		if kind == "plain" {
			ident = backtick(name)
		}
		fmt.Fprintf(&b, "REVOKE ALL PRIVILEGES ON %s.* FROM '%s'@'%s';\n", ident, escapeSQL(u), escapeSQL(h))
	}
	return b.String()
}

// usedByOtherSchema reports whether the account holds a grant on a database
// other than name, i.e. another site connects with it (F73099). An account that
// could not be looked up counts as used: a leftover account can be dropped
// later, another site's password cannot be brought back.
func usedByOtherSchema(run func(string) (string, error), name, user, host string) bool {
	out, err := run(fmt.Sprintf(
		"SELECT COUNT(*) FROM mysql.db WHERE User = '%s' AND Host = '%s' AND Db NOT IN ('%s', '%s')",
		escapeSQL(user), escapeSQL(host), escapeSQL(grantEscape(name)), escapeSQL(name)))
	if err != nil {
		return true
	}
	for _, line := range strings.Split(out, "\n") {
		if n, convErr := strconv.Atoi(strings.TrimSpace(line)); convErr == nil && n > 0 {
			return true
		}
	}
	return false
}

// protectedMySQLUsers must never be dropped via the panel.
var protectedMySQLUsers = map[string]struct{}{
	"root": {}, "mysql": {}, "mariadb.sys": {}, "debian-sys-maint": {},
	"mysql.sys": {}, "mysql.session": {}, "mysql.infoschema": {},
}

// DropUser removes a MySQL/MariaDB account (user@host). Does not drop databases.
func DropUser(user, host string) error {
	user = strings.TrimSpace(user)
	host = strings.TrimSpace(host)
	if user == "" {
		return invalidInputf("user is required")
	}
	if !validDBIdentifier(user) {
		return invalidInputf("invalid username: only letters, digits, and underscore allowed (max 64 chars)")
	}
	if _, ok := protectedMySQLUsers[user]; ok {
		return fmt.Errorf("refusing to drop protected system user %q", user)
	}
	if host == "" {
		host = "localhost"
	}
	if strings.ContainsAny(host, "\x00\n\r'") {
		return invalidInputf("invalid host")
	}

	sql := fmt.Sprintf(`
		DROP USER IF EXISTS '%s'@'%s';
		FLUSH PRIVILEGES;
	`, escapeSQL(user), escapeSQL(host))

	if _, err := runMySQLFn(sql); err != nil {
		return fmt.Errorf("drop user %q@%q: %w", user, host, err)
	}
	return nil
}

// ChangePassword changes the password for a database user.
func ChangePassword(user, host, newPassword string) error {
	// The accounts DropUser refuses are the ones UWAS itself (root over the
	// local socket) and the server depend on; a new password would cut the
	// panel off its own database login (F11901).
	if _, ok := protectedMySQLUsers[user]; ok {
		return fmt.Errorf("refusing to change the password of protected system user %q", user)
	}
	// user is used in a SQL string literal via escapeSQL. Without this guard,
	// a username with SQL metacharacters (e.g., single-quote) can break the
	// string literal and enable comment injection into the ALTER USER statement.
	if !validDBIdentifier(user) {
		return invalidInputf("invalid database user")
	}
	if host == "" {
		host = "localhost"
	}
	if strings.ContainsRune(host, 0) || strings.ContainsRune(newPassword, 0) {
		return invalidInputf("invalid password or host: null byte not allowed")
	}
	sql := fmt.Sprintf("ALTER USER '%s'@'%s' IDENTIFIED BY '%s'; FLUSH PRIVILEGES;", escapeSQL(user), escapeSQL(host), escapeSQL(newPassword))
	if _, err := runMySQLFn(sql); err != nil {
		return fmt.Errorf("change password for user %q@%q: %w", user, host, err)
	}
	return nil
}

// ConfigureRemoteAccess makes the native MySQL/MariaDB service listen on all
// interfaces and creates a remote-capable user. If databaseName is set, the
// user is granted full privileges on that database only.
func ConfigureRemoteAccess(user, host, password, databaseName string) (*RemoteAccessResult, error) {
	if runtimeGOOS == "windows" {
		return nil, fmt.Errorf("not supported on Windows")
	}
	user = strings.TrimSpace(user)
	host = strings.TrimSpace(host)
	databaseName = strings.TrimSpace(databaseName)
	if user == "" {
		return nil, invalidInputf("user is required")
	}
	if !validDBIdentifier(user) {
		return nil, invalidInputf("invalid username: only letters, digits and underscore allowed (max 64 chars)")
	}
	if host == "" {
		host = "%"
	}
	if strings.ContainsAny(host, "\x00\n\r'") {
		return nil, invalidInputf("invalid host")
	}
	if databaseName != "" && !validDBIdentifier(databaseName) {
		return nil, invalidInputf("invalid database name")
	}
	if password == "" {
		var pwErr error
		password, pwErr = generateDBPassword()
		if pwErr != nil {
			return nil, fmt.Errorf("create remote user: %w", pwErr)
		}
	}
	if strings.ContainsRune(password, 0) {
		return nil, invalidInputf("invalid password: null byte not allowed")
	}

	// An existing account keeps its password under CREATE USER IF NOT EXISTS,
	// so the password returned below would be one that was never set (F29400).
	if exists, err := dbUserExists(user, host); err != nil {
		return nil, fmt.Errorf("create remote user %q@%q: %w", user, host, err)
	} else if exists {
		return nil, fmt.Errorf("create remote user %q@%q: %w", user, host, ErrUserExists)
	}

	// A grant on a name no database has yet would open whatever database is
	// created under it later (F73686).
	if databaseName != "" {
		if exists, err := DatabaseExists(databaseName); err != nil {
			return nil, fmt.Errorf("look up database %q: %w", databaseName, err)
		} else if !exists {
			return nil, invalidInputf("database %q does not exist", databaseName)
		}
	}

	sql := fmt.Sprintf("CREATE USER IF NOT EXISTS '%s'@'%s' IDENTIFIED BY '%s';\n", escapeSQL(user), escapeSQL(host), escapeSQL(password))
	if databaseName != "" {
		sql += fmt.Sprintf("GRANT ALL PRIVILEGES ON %s.* TO '%s'@'%s';\n", grantDBIdent(databaseName), escapeSQL(user), escapeSQL(host))
	}
	sql += "FLUSH PRIVILEGES;"
	if _, err := runMySQLFn(sql); err != nil {
		return nil, fmt.Errorf("create remote user %q@%q: %w", user, host, err)
	}
	// Open the listener only once the account exists: a failed statement must
	// not leave bind-address on 0.0.0.0 for the next restart (F29401).
	configPath, err := setBindAddressAllInterfaces()
	if err != nil {
		return nil, fmt.Errorf("remote user created but bind-address update failed: %w", err)
	}
	if err := RestartService(); err != nil {
		return nil, fmt.Errorf("remote user created but database restart failed: %w", err)
	}
	return &RemoteAccessResult{
		User:       user,
		Host:       host,
		Database:   databaseName,
		Password:   password,
		ConfigPath: configPath,
		Restarted:  true,
	}, nil
}

// ListUsers returns all non-system database users.
func ListUsers() ([]DBUser, error) {
	sql := `SELECT User, Host FROM mysql.user WHERE User NOT IN ('root', 'mysql', 'mariadb.sys', 'debian-sys-maint', '') ORDER BY User`
	out, err := runMySQLFn(sql)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	var users []DBUser
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		parts := strings.Fields(line)
		if len(parts) >= 2 {
			// MySQL has more accounts of its own than the query names (F73687).
			if _, system := protectedMySQLUsers[parts[0]]; !system {
				users = append(users, DBUser{User: parts[0], Host: parts[1]})
			}
		}
	}
	return users, nil
}

func setBindAddressAllInterfaces() (string, error) {
	candidates := []string{
		"/etc/mysql/mariadb.conf.d/50-server.cnf",
		"/etc/mysql/mysql.conf.d/mysqld.cnf",
		"/etc/my.cnf.d/server.cnf",
		"/etc/mysql/my.cnf",
		"/etc/my.cnf",
	}
	path := candidates[0]
	for _, candidate := range candidates {
		if _, err := osStatFn(candidate); err == nil {
			path = candidate
			break
		}
	}

	data, err := osReadFileFn(path)
	if err != nil && !os.IsNotExist(err) {
		return "", fmt.Errorf("read mysql config %s: %w", path, err)
	}
	updated := rewriteBindAddress(string(data))
	if strings.TrimSpace(updated) == "" {
		updated = "[mysqld]\nbind-address = 0.0.0.0\n"
	}
	if err := osMkdirAllFn(filepath.Dir(path), 0755); err != nil {
		return "", fmt.Errorf("create mysql config dir: %w", err)
	}
	if err := osWriteFileFn(path, []byte(updated), 0644); err != nil {
		return "", fmt.Errorf("write mysql config %s: %w", path, err)
	}
	return path, nil
}

func rewriteBindAddress(in string) string {
	lines := strings.Split(in, "\n")
	var out []string
	inMysqld := false
	seenMysqld := false
	wroteBind := false

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			if inMysqld && !wroteBind {
				out = append(out, "bind-address = 0.0.0.0")
				wroteBind = true
			}
			section := strings.ToLower(strings.Trim(trimmed, "[]"))
			inMysqld = section == "mysqld" || section == "server"
			if inMysqld {
				seenMysqld = true
			}
			out = append(out, line)
			continue
		}
		lower := strings.ToLower(trimmed)
		if inMysqld && (strings.HasPrefix(lower, "bind-address") || strings.HasPrefix(lower, "bind_address")) {
			if !wroteBind {
				out = append(out, "bind-address = 0.0.0.0")
				wroteBind = true
			}
			continue
		}
		if inMysqld && (strings.HasPrefix(lower, "skip-networking") || strings.HasPrefix(lower, "skip_networking")) {
			out = append(out, "# "+line)
			continue
		}
		out = append(out, line)
	}
	if seenMysqld {
		if !wroteBind {
			out = append(out, "bind-address = 0.0.0.0")
		}
		return strings.TrimRight(strings.Join(out, "\n"), "\n") + "\n"
	}
	if strings.TrimSpace(in) != "" {
		out = append(out, "", "[mysqld]", "bind-address = 0.0.0.0")
	} else {
		out = []string{"[mysqld]", "bind-address = 0.0.0.0"}
	}
	return strings.TrimRight(strings.Join(out, "\n"), "\n") + "\n"
}

// DBUser represents a MySQL/MariaDB user.
type DBUser struct {
	User string `json:"user"`
	Host string `json:"host"`
}

// ExportDatabase exports a database to SQL using mysqldump.
func ExportDatabase(name string) ([]byte, error) {
	var out []byte
	err := exportDatabase(name, func(cmd *exec.Cmd) (err error) {
		out, err = cmd.Output()
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ExportDatabaseTo writes the dump ExportDatabase returns into f, for databases
// that may not fit into memory (F73670), and rewinds it. After an error, f may
// hold a part of it.
func ExportDatabaseTo(name string, f *os.File) error {
	err := exportDatabase(name, func(cmd *exec.Cmd) error {
		// The attempt before this one may have written something.
		if err := f.Truncate(0); err != nil {
			return err
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
		var stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = f, &stderr
		err := cmd.Run()
		if ee, ok := errors.AsType[*exec.ExitError](err); ok {
			ee.Stderr = stderr.Bytes()
		}
		return err
	})
	if err != nil {
		return err
	}
	_, err = f.Seek(0, io.SeekStart)
	return err
}

// exportDatabase lets run execute the dump commands until one succeeds.
func exportDatabase(name string, run func(*exec.Cmd) error) error {
	if !validDBIdentifier(name) {
		return invalidInputf("invalid database name: %s", name)
	}
	reason := ""
	// Try mariadb-dump first, then mysqldump
	for _, bin := range []string{"mariadb-dump", "mysqldump"} {
		path, err := execLookPathFn(bin)
		if err != nil {
			continue
		}
		if run(execCommandFn(path, "-u", "root", "--single-transaction", "--routines", "--events", "--triggers", name)) == nil {
			return nil
		}
		// Try without -u root (let socket auth auto-detect user)
		err = run(execCommandFn(path, "--single-transaction", "--routines", "--events", "--triggers", name))
		if err == nil {
			return nil
		}
		reason = ": " + err.Error()
		if ee, ok := errors.AsType[*exec.ExitError](err); ok && len(ee.Stderr) > 0 {
			reason += " — " + strings.TrimSpace(string(ee.Stderr))
		}
	}
	return fmt.Errorf("mysqldump/mariadb-dump not found or failed%s", reason)
}

// ImportDatabase imports SQL data into a database.
func ImportDatabase(name string, sqlData []byte) error {
	return ImportDatabaseFrom(name, bytes.NewReader(sqlData)) // no string(sqlData) copy (F2410)
}

// ImportDatabaseFrom is ImportDatabase for a dump that is not in memory, such as
// an open file (F73670).
func ImportDatabaseFrom(name string, dump io.ReadSeeker) error {
	if !validDBIdentifier(name) {
		return invalidInputf("invalid database name: %s", name)
	}
	if err := checkDump(name, dump, dumpTargetError); err != nil {
		return err
	}
	reason := ""
	for _, client := range []string{"mariadb", "mysql"} {
		bin, err := execLookPathFn(client)
		if err != nil {
			continue
		}
		// --binary-mode: the dump is uploaded data, and the client would
		// otherwise run its own commands in it ("\! cmd", "system cmd") as
		// root. DELIMITER still works, so dumps with routines import as before.
		cmd := execCommandFn(bin, "--binary-mode", "-u", "root", name)
		if _, err := dump.Seek(0, io.SeekStart); err != nil {
			return fmt.Errorf("read dump: %w", err)
		}
		cmd.Stdin = dump
		out, err := cmd.CombinedOutput()
		if err == nil {
			return nil
		}
		// A statement error means the client connected and may already have
		// applied part of the payload; re-feeding it to another invocation
		// would replay that prefix. Only connect/auth failures fall through.
		if importStatementErrRe.Match(out) {
			return fmt.Errorf("%s import failed: %w — %s", client, err, strings.TrimSpace(string(out)))
		}
		// Try without -u root (let socket auth auto-detect user)
		cmd = execCommandFn(bin, "--binary-mode", name)
		if _, err := dump.Seek(0, io.SeekStart); err != nil {
			return fmt.Errorf("read dump: %w", err)
		}
		cmd.Stdin = dump
		out, err = cmd.CombinedOutput()
		if err == nil {
			return nil
		}
		if importStatementErrRe.Match(out) {
			return fmt.Errorf("%s import failed: %w — %s", client, err, strings.TrimSpace(string(out)))
		}
		reason = fmt.Sprintf(": %v — %s", err, strings.TrimSpace(string(out)))
	}
	return fmt.Errorf("mysql/mariadb client not found or import failed%s", reason)
}

// dumpTargetRE matches a top-level statement that picks the database a dump
// writes to: CREATE DATABASE/SCHEMA (with mysqldump's /*!32312 IF NOT EXISTS*/
// form) or USE, each alone on its line as dump tools write them. A quoted
// name is taken whole (MySQL allows any character but NUL in backticks, so
// `şirket` or `shop copy` must not be skipped or cut to a prefix) (F72301).
var dumpTargetRE = regexp.MustCompile("(?im)^[ \t]*(?:CREATE[ \t]+(?:DATABASE|SCHEMA)[ \t]+(?:/\\*![0-9]+[ \t]*)?(?:IF[ \t]+NOT[ \t]+EXISTS[ \t]*)?(?:\\*/[ \t]*)?|USE[ \t]+)(?:`((?:[^`\n]|``)+)`|([A-Za-z0-9_$-]+))")

// CheckDumpTarget refuses a dump that creates or switches to a database other
// than name. The client runs the dump as root, so phpMyAdmin's default
// "CREATE DATABASE old; USE old;" header sent every table to old (created as
// a side effect) while the panel reported an import into name, which stayed
// empty (#153).
func CheckDumpTarget(name string, sqlData []byte) error {
	return checkDump(name, bytes.NewReader(sqlData), dumpTargetError)
}

// CheckDumpFile is CheckDumpTarget for a dump in a file, which it rewinds.
func CheckDumpFile(name string, dump io.ReadSeeker) error {
	return checkDump(name, dump, dumpTargetError)
}

// checkDump calls check with every line of dump, from its start, until check
// returns an error, and rewinds dump. Of a line longer than the buffer (the data of a table) it sees
// the start; the statements looked for stand there.
func checkDump(name string, dump io.ReadSeeker, check func(name string, line []byte) error) error {
	if _, err := dump.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("read dump: %w", err)
	}
	br := bufio.NewReaderSize(dump, 64<<10)
	for {
		line, err := br.ReadSlice('\n')
		// Only CREATE, USE and \connect are looked for; a dump has millions of
		// other lines.
		if start := bytes.TrimLeft(line, " \t"); len(start) > 0 && strings.IndexByte(`cCuU\`, start[0]) >= 0 {
			if cerr := check(name, line); cerr != nil {
				return cerr
			}
		}
		for errors.Is(err, bufio.ErrBufferFull) {
			_, err = br.ReadSlice('\n')
		}
		if errors.Is(err, io.EOF) {
			_, err = dump.Seek(0, io.SeekStart)
			if err == nil {
				return nil
			}
		}
		if err != nil {
			return fmt.Errorf("read dump: %w", err)
		}
	}
}

func dumpTargetError(name string, line []byte) error {
	if m := dumpTargetRE.FindSubmatch(line); m != nil {
		other := string(m[2])
		if m[1] != nil {
			other = strings.ReplaceAll(string(m[1]), "``", "`")
		}
		// Exact match: with lower_case_table_names=0 (the Linux and Docker
		// default) New_DB and new_db are two databases (F72300).
		if other != name {
			return invalidInputf("this dump targets database %q (it contains CREATE DATABASE or USE %s); remove those lines, or import into %q", other, other, other)
		}
	}
	return nil
}

// importStatementErrRe matches the mysql/mariadb batch-mode error for a failed
// statement ("ERROR 1062 (23000) at line 2: ..."). Connect and auth failures
// ("ERROR 1698 (28000): Access denied ...") carry no "at line" and still fall back.
var importStatementErrRe = regexp.MustCompile(`ERROR \d+ \([0-9A-Z]{5}\) at line \d+`)

// InstallMySQL attempts to install MySQL/MariaDB.
func InstallMySQL() (string, error) {
	if runtimeGOOS == "windows" {
		return "", fmt.Errorf("not supported on Windows")
	}

	// Try apt (Debian/Ubuntu)
	if _, err := execLookPathFn("apt"); err == nil {
		// A new server has no package lists yet (F73467). One broken source
		// fails the update although the others were read, so go on.
		execCommandFn("apt-get", "update").Run()
		cmd := execCommandFn("apt", "install", "-y", "mariadb-server", "mariadb-client")
		out, err := cmd.CombinedOutput()
		if err == nil {
			// Start and enable
			execCommandFn("systemctl", "start", "mariadb").Run()
			execCommandFn("systemctl", "enable", "mariadb").Run()
			// Secure installation basics
			runMySQLFn("DELETE FROM mysql.user WHERE User='';")
			runMySQLFn("DELETE FROM mysql.user WHERE User='root' AND Host NOT IN ('localhost', '127.0.0.1', '::1');")
			runMySQLFn("FLUSH PRIVILEGES;")
		}
		return string(out), err
	}

	// Try dnf (RHEL/Fedora)
	if _, err := execLookPathFn("dnf"); err == nil {
		cmd := execCommandFn("dnf", "install", "-y", "mariadb-server", "mariadb")
		out, err := cmd.CombinedOutput()
		if err == nil {
			execCommandFn("systemctl", "start", "mariadb").Run()
			execCommandFn("systemctl", "enable", "mariadb").Run()
		}
		return string(out), err
	}

	return "", fmt.Errorf("no supported package manager found (apt/dnf)")
}

func runMySQL(sql string) (string, error) {
	return runMySQLOnHost(sql, "", 0, "")
}

func runMySQLOnHost(sql, host string, port int, password string) (string, error) {
	return runMySQLClient(sql, host, port, password, clientOpts{})
}

// clientOpts adjusts the mysql/mariadb client invocation.
type clientOpts struct {
	// columnNames keeps the header line of each result set; every other
	// caller parses bare rows.
	columnNames bool
	// binaryMode (--binary-mode) turns off the client's own commands in
	// non-interactive mode: "\! cmd" (shell), "\T file" (tee), "\. file"
	// (source). For SQL typed by an operator, where those would otherwise run
	// as the UWAS process, e.g. a backslash the server's NO_BACKSLASH_ESCAPES
	// mode reads as a literal ends the string early and leaves "\!" outside.
	binaryMode bool
}

// runMySQLClient runs sql through the mysql/mariadb client.
func runMySQLClient(sql, host string, port int, password string, o clientOpts) (string, error) {
	output := []string{"--batch"}
	if !o.columnNames {
		output = append(output, "--skip-column-names")
	}
	if o.binaryMode {
		output = append(output, "--binary-mode")
	}
	// Ensure socket directory exists for native installs
	if host == "" {
		for _, dir := range []string{"/run/mysqld", "/var/run/mysqld"} {
			osMkdirAllFn(dir, 0755)
			execCommandFn("chown", "mysql:mysql", dir).Run()
		}
	}

	// mysqlClient builds a client invocation that feeds the SQL over stdin rather
	// than via -e: the SQL for CREATE/ALTER USER embeds plaintext passwords, and
	// -e would expose them on the process command line (/proc/<pid>/cmdline). The
	// root password (pw) is passed through MYSQL_PWD in the environment for the
	// same reason, instead of -p<password> on argv.
	mysqlClient := func(bin, pw string, args ...string) *exec.Cmd {
		cmd := execCommandFn(bin, args...)
		cmd.Stdin = strings.NewReader(sql)
		if pw != "" {
			env := cmd.Env
			if env == nil {
				env = os.Environ()
			}
			cmd.Env = append(env, "MYSQL_PWD="+pw)
		}
		return cmd
	}

	for _, client := range []string{"mariadb", "mysql"} {
		bin, err := execLookPathFn(client)
		if err != nil {
			continue
		}

		// Docker/remote: connect via TCP with password
		if host != "" && password != "" {
			args := append([]string{"-u", "root", "-h", "127.0.0.1"}, output...)
			if port > 0 {
				args = append(args, "-P", fmt.Sprintf("%d", port))
			}
			cmd := mysqlClient(bin, password, args...)
			out, err := cmd.CombinedOutput()
			if err == nil {
				return string(out), nil
			}
			return string(out), fmt.Errorf("%s TCP error: %w — %s", client, err, string(out))
		}

		// Native: direct as root (unix_socket auth)
		cmd := mysqlClient(bin, "", append([]string{"-u", "root"}, output...)...)
		out, err := cmd.CombinedOutput()
		if err == nil {
			return string(out), nil
		}
		// A SQL statement error means the client connected and executed SQL;
		// retrying other auth/socket fallbacks would replay the statement and
		// mask the original error (F72703).
		if importStatementErrRe.Match(out) {
			return string(out), fmt.Errorf("%s error: %w — output: %s", client, err, string(out))
		}

		// Native: without -u root (let socket auth auto-detect user)
		cmd = mysqlClient(bin, "", output...)
		out, err = cmd.CombinedOutput()
		if err == nil {
			return string(out), nil
		}
		if importStatementErrRe.Match(out) {
			return string(out), fmt.Errorf("%s error: %w — output: %s", client, err, string(out))
		}

		// Native: via socket explicitly
		for _, sock := range []string{"/run/mysqld/mysqld.sock", "/var/run/mysqld/mysqld.sock", "/tmp/mysql.sock"} {
			if _, statErr := osStatFn(sock); statErr != nil {
				continue
			}
			cmd = mysqlClient(bin, "", append([]string{"-u", "root", "--socket=" + sock}, output...)...)
			out, err = cmd.CombinedOutput()
			if err == nil {
				return string(out), nil
			}
			if importStatementErrRe.Match(out) {
				return string(out), fmt.Errorf("%s error: %w — output: %s", client, err, string(out))
			}
		}

		return string(out), fmt.Errorf("%s error: %w — output: %s", client, err, string(out))
	}

	return "", fmt.Errorf("neither mariadb nor mysql client found")
}

func generateDBPassword() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate db password: %w", err)
	}
	return hex.EncodeToString(b), nil
}

func backtick(name string) string {
	return "`" + strings.ReplaceAll(name, "`", "``") + "`"
}

// grantDBIdent quotes a database name for "GRANT ... ON <db>.*". At that
// level MySQL/MariaDB treat '_' and '%' as wildcards even inside backticks,
// so `a_b`.* would also grant on aXb; escape them to match only this name.
func grantDBIdent(name string) string {
	return backtick(grantEscape(name))
}

// grantEscape escapes the grant-level wildcards of a database name.
func grantEscape(name string) string {
	return strings.NewReplacer(`\`, `\\`, "_", `\_`, "%", `\%`).Replace(name)
}

// ValidDBIdentifier checks that a database/user name contains only safe characters.
func ValidDBIdentifier(s string) bool {
	return validDBIdentifier(s)
}

// EscapeSQL escapes a string for safe use in SQL statements.
func EscapeSQL(s string) string { return escapeSQL(s) }

// BacktickID wraps a name in backticks for use as a SQL identifier.
func BacktickID(s string) string { return backtick(s) }

// RunSQL executes a SQL statement and returns the output.
func RunSQL(sql string) (string, error) { return runMySQLFn(sql) }

// RunExplorerSQL runs SQL typed into the DB Explorer: like RunSQL, but with
// the client's own commands disabled (--binary-mode) and, when columnNames is
// set, the header line kept for consoles that show arbitrary result sets
// (RunSQL's output has none, so the explorer took the first row for it).
func RunExplorerSQL(sql string, columnNames bool) (string, error) {
	return runMySQLExplorerFn(sql, columnNames)
}

var runMySQLExplorerFn = func(sql string, columnNames bool) (string, error) {
	return runMySQLClient(sql, "", 0, "", clientOpts{columnNames: columnNames, binaryMode: true})
}

// DatabaseExists reports whether the given schema name exists. Returns
// (false, nil) for a clean negative result, (false, err) only if the underlying
// MySQL command itself failed (mysql client missing, auth error, etc.).
func DatabaseExists(name string) (bool, error) {
	if !validDBIdentifier(name) {
		return false, nil
	}
	sql := fmt.Sprintf("SELECT SCHEMA_NAME FROM information_schema.SCHEMATA WHERE SCHEMA_NAME = '%s'", EscapeSQL(name))
	out, err := runMySQLFn(sql)
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		line = strings.TrimSpace(line)
		// The client uses --skip-column-names, so even SCHEMA_NAME is data.
		if strings.EqualFold(line, name) {
			return true, nil
		}
	}
	return false, nil
}

func validDBIdentifier(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	if strings.HasPrefix(s, "-") {
		return false
	}
	for _, c := range s {
		// Excluded '-' because it is a SQL operator that could be used
		// for comment injection (e.g., "db-; DROP--") in string-formatted queries.
		// Database names should use underscore '_' as separator instead.
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}

func escapeSQL(s string) string {
	// Reject null bytes: MySQL's text protocol uses \x00 as a string
	// terminator. A null byte inside a single-quoted SQL literal silently
	// truncates the string at that byte, allowing arbitrary SQL injection
	// after the truncated literal. This mirrors the fix in wordpress/installer.go.
	for i := 0; i < len(s); i++ {
		if s[i] == 0 {
			panic("escapeSQL: null byte not allowed in SQL literal")
		}
	}
	// Single-pass scan to avoid the interaction between sequential ReplaceAll
	// passes that both modify the same characters.
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' {
			b.WriteString("\\\\")
		} else if s[i] == '\'' {
			b.WriteString("\\'")
		} else if s[i] == '"' {
			b.WriteString("\\\"")
		} else if s[i] == '\x00' {
			// skip
		} else {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}
