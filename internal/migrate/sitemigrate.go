// Package migrate provides site migration from remote servers via SSH.
package migrate

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// migrateHostRe matches an optional "user@" prefix followed by a hostname or IP.
// It deliberately excludes whitespace and leading dashes so a value can never be
// parsed by ssh/rsync as a flag.
// The user part may not start with "-": the whole value is one ssh argument and
// the start of rsync's "user@host:path" source, where "-J…@host" is a flag (F51301).
var migrateHostRe = regexp.MustCompile(`^([a-zA-Z0-9._][a-zA-Z0-9._-]*@)?[a-zA-Z0-9][a-zA-Z0-9._-]*$`)

// validateSSHInput rejects migration parameters that could inject additional
// ssh/rsync options. The classic vector is a value like source_port="22
// -oProxyCommand=touch${IFS}/tmp/pwn" which, once interpolated into the rsync
// "-e ssh ..." string, is split on whitespace and reaches ssh as a flag,
// yielding local command execution.
func validateSSHInput(req MigrateRequest) error {
	if p, err := strconv.Atoi(req.SourcePort); err != nil || p < 1 || p > 65535 {
		return fmt.Errorf("invalid source_port")
	}
	if !migrateHostRe.MatchString(req.SourceHost) {
		return fmt.Errorf("invalid source_host")
	}
	if req.SSHKey != "" {
		if !filepath.IsAbs(req.SSHKey) ||
			strings.ContainsAny(req.SSHKey, " \t\r\n") ||
			strings.HasPrefix(filepath.Base(req.SSHKey), "-") {
			return fmt.Errorf("invalid ssh_key")
		}
	}
	// An empty path would make rsync pull "host:/" — the remote filesystem root —
	// into LocalRoot with --delete; the caller must name the remote web root.
	if req.SourcePath == "" || strings.HasPrefix(req.SourcePath, "-") ||
		strings.ContainsAny(req.SourcePath, "\r\n\x00") {
		return fmt.Errorf("invalid source_path")
	}
	return nil
}

// MigrateRequest contains migration parameters.
type MigrateRequest struct {
	SourceHost string `json:"source_host"` // SSH host (user@ip or user@hostname)
	SourcePort string `json:"source_port"` // SSH port (default 22)
	SourcePath string `json:"source_path"` // remote web root (e.g. /var/www/example.com)
	SSHKey     string `json:"ssh_key"`     // path to SSH private key
	SSHPass    string `json:"ssh_pass"`    // SSH password (if no key)
	Domain     string `json:"domain"`      // target domain on this server
	LocalRoot  string `json:"local_root"`  // local web root
	// Database migration
	DBHost string `json:"db_host"` // remote DB host (default: localhost on remote)
	DBName string `json:"db_name"` // remote database name
	DBUser string `json:"db_user"` // remote DB user
	DBPass string `json:"db_pass"` // remote DB password
}

// MigrateResult contains migration status.
type MigrateResult struct {
	Status     string    `json:"status"` // running, done, error
	Domain     string    `json:"domain"`
	FilesSync  string    `json:"files_sync"`
	DBImport   string    `json:"db_import"`
	Output     string    `json:"output"`
	Error      string    `json:"error,omitempty"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at,omitempty"`
	Duration   string    `json:"duration,omitempty"`
}

// Hooks for testing — override in tests to avoid real exec calls.
var (
	runSyncFiles = syncFilesReal
	runMigrateDB = migrateDBReal
	runChown     = func(root string) error { return chownToWebAccount(root) }
	// execCommandFn allows tests to intercept exec.Command calls.
	execCommandFn = exec.Command
	// execLookPathFn allows tests to intercept exec.LookPath calls.
	execLookPathFn = exec.LookPath
	// tempDirFn allows tests to override the temp directory.
	tempDirFn = os.TempDir
)

// Migrate performs a full site migration from a remote server.
func Migrate(req MigrateRequest) *MigrateResult {
	result := &MigrateResult{
		Status:    "running",
		Domain:    req.Domain,
		StartedAt: time.Now(),
	}
	var log strings.Builder

	if req.SourceHost == "" {
		result.Status = "error"
		result.Error = "source_host is required"
		return result
	}
	if req.LocalRoot == "" {
		result.Status = "error"
		result.Error = "local_root is required"
		return result
	}
	if req.SourcePort == "" {
		req.SourcePort = "22"
	}
	if err := validateSSHInput(req); err != nil {
		result.Status = "error"
		result.Error = err.Error()
		return result
	}

	// Ensure local directory exists
	if err := os.MkdirAll(req.LocalRoot, 0755); err != nil {
		return &MigrateResult{Status: "error", Error: fmt.Sprintf("create local directory %s: %v", req.LocalRoot, err)}
	}

	// Step 1: Sync files via rsync over SSH
	log.WriteString("=== Syncing files ===\n")
	filesResult := runSyncFiles(req, &log)
	result.FilesSync = filesResult
	// A failed sync is a failed migration: importing the database, rewriting
	// wp-config.php and reporting "done" over a partial tree would hide it (F62000).
	if filesResult != "ok" {
		result.Status = "error"
		result.Error = "file sync failed: " + strings.TrimPrefix(filesResult, "error: ")
		result.Output = log.String()
		result.FinishedAt = time.Now()
		result.Duration = result.FinishedAt.Sub(result.StartedAt).Round(time.Second).String()
		return result
	}

	// Step 2: Dump and import database (if configured)
	result.DBImport = "skipped"
	if req.DBName == "" {
		if err := databaseFromWPConfig(&req); err != nil {
			result.Error = "database not migrated: " + err.Error()
			log.WriteString("\n" + result.Error + "\n")
		} else if req.DBName != "" {
			log.WriteString("\nDatabase settings read from wp-config.php\n")
		}
	}
	if req.DBName != "" {
		log.WriteString("\n=== Migrating database ===\n")
		dbResult := runMigrateDB(req, &log)
		result.DBImport = dbResult
		if dbResult != "ok" {
			// The files are migrated, so the run stays "done", but the failure
			// reaches API callers that only read error (F62000).
			result.Error = "database import failed: " + strings.TrimPrefix(dbResult, "error: ")
		}
	}

	// Step 3: Fix permissions
	log.WriteString("\n=== Fixing permissions ===\n")
	if err := runChown(req.LocalRoot); err != nil {
		log.WriteString(fmt.Sprintf("WARNING: failed to fix permissions: %v\n", err))
	} else {
		log.WriteString("Ownership set to the web server account\n")
	}

	// Step 4: Update wp-config.php if WordPress
	wpConfig := filepath.Join(req.LocalRoot, "wp-config.php")
	if _, err := os.Stat(wpConfig); err == nil && req.DBName != "" {
		log.WriteString("\n=== Updating wp-config.php ===\n")
		if configErr := updateWPConfigDB(wpConfig, req.DBName, req.DBUser, req.DBPass, &log); configErr != nil {
			message := "wp-config update failed: " + configErr.Error()
			if result.Error == "" {
				result.Error = message
			} else {
				result.Error += "; " + message
			}
		}
	}

	result.Status = "done"
	result.Output = log.String()
	result.FinishedAt = time.Now()
	result.Duration = result.FinishedAt.Sub(result.StartedAt).Round(time.Second).String()
	return result
}

// databaseFromWPConfig fills the database fields left empty from the copied
// wp-config.php, as the migration page promises (F73297). A site without that
// file needs nothing. Settings PHP computes cannot be read: that is an error,
// because the site would arrive without its database.
func databaseFromWPConfig(req *MigrateRequest) error {
	path := filepath.Join(req.LocalRoot, "wp-config.php")
	if _, err := os.Lstat(path); err != nil {
		return nil
	}
	data, err := readWPConfigNoFollow(path)
	if err != nil {
		return fmt.Errorf("read wp-config.php: %w", err)
	}
	val := map[string]string{}
	for _, key := range []string{"DB_NAME", "DB_USER", "DB_PASSWORD", "DB_HOST"} {
		v, ok := phpDefineLiteral(string(data), key)
		if !ok {
			return fmt.Errorf("%s in wp-config.php is not a plain value; enter the database details", key)
		}
		val[key] = v
	}
	if val["DB_NAME"] == "" || val["DB_USER"] == "" {
		return errors.New("wp-config.php names no database; enter the database details")
	}
	// mysqldump takes the port apart from the host; only the default is known
	// to be right without it. A socket path means the same machine.
	host, port, _ := strings.Cut(val["DB_HOST"], ":")
	if port != "" && port != "3306" && !strings.HasPrefix(port, "/") {
		return fmt.Errorf("wp-config.php uses database port %s, which is not supported", port)
	}
	req.DBName, req.DBUser, req.DBPass, req.DBHost = val["DB_NAME"], val["DB_USER"], val["DB_PASSWORD"], host
	return nil
}

var phpLiteralRe = regexp.MustCompile(`(?s)^\s*(?:'((?:[^'\\]|\\.)*)'|"([^"\\$]*)")\s*\)$`)

// phpDefineLiteral returns the value of the first active define(key, …), the one
// PHP keeps. ok is false when that value is not a string literal; without a
// define the value is empty.
func phpDefineLiteral(src, key string) (value string, ok bool) {
	calls, unterminated := findPHPDefines(src, key)
	if len(calls) == 0 {
		return "", !unterminated
	}
	call := src[calls[0][0]:calls[0][1]]
	m := phpLiteralRe.FindStringSubmatch(call[strings.Index(call, ",")+1:])
	if m == nil {
		return "", false
	}
	return strings.NewReplacer(`\\`, `\`, `\'`, `'`).Replace(m[1]) + m[2], true
}

// buildSSHOpts builds the SSH command options string for rsync.
func buildSSHOpts(port, sshKey string) string {
	opts := fmt.Sprintf("ssh -p %s -o StrictHostKeyChecking=accept-new -o UserKnownHostsFile=/dev/null", port)
	if sshKey != "" {
		opts += " -i " + sshKey
	}
	return opts
}

// rsyncVanished reports whether rsync failed only because files disappeared
// while it ran (exit code 24), normal for the sessions and caches of a live
// site. Everything else was copied (F73480).
func rsyncVanished(err error) bool {
	var ee *exec.ExitError
	return errors.As(err, &ee) && ee.ExitCode() == 24
}

const vanishedWarning = "\nWARNING: some files disappeared during the copy and are missing\n"

// buildRsyncArgs builds the rsync argument list.
func buildRsyncArgs(sshOpts, src, dst string) []string {
	return []string{
		"-avz", "--progress", "--delete",
		"-e", sshOpts,
		src, dst,
	}
}

// buildSSHArgs builds the SSH argument list for remote commands.
func buildSSHArgs(port, sshKey, sourceHost, remoteCmd string) []string {
	args := []string{
		"-p", port,
		"-o", "StrictHostKeyChecking=accept-new",
		"-o", "UserKnownHostsFile=/dev/null",
	}
	if sshKey != "" {
		args = append(args, "-i", sshKey)
	}
	args = append(args, sourceHost, remoteCmd)
	return args
}

// buildMysqldumpCmd builds the remote mysqldump command string. The password is
// passed via MYSQL_PWD in the remote environment (the login shell evaluates the
// leading VAR=value assignment) instead of -p<pass>, so it does not appear in
// the long-lived mysqldump process's /proc/<pid>/cmdline on the source host.
func buildMysqldumpCmd(dbHost, dbUser, dbPass, dbName string, extra ...string) string {
	return fmt.Sprintf("MYSQL_PWD=%s mysqldump -h %s -u %s --single-transaction --quick %s",
		shellQuote(dbPass), shellQuote(dbHost), shellQuote(dbUser), strings.Join(append(extra, shellQuote(dbName)), " "))
}

// dumpErrorText is a failed dump's error with what the client printed.
func dumpErrorText(err error) string {
	var ee *exec.ExitError
	if errors.As(err, &ee) && len(ee.Stderr) > 0 {
		return fmt.Sprintf("%s — %s", err, strings.TrimSpace(string(ee.Stderr)))
	}
	return err.Error()
}

// syncFilesReal uses rsync to copy files from remote server.
func syncFilesReal(req MigrateRequest, log *strings.Builder) string {
	sshOpts := buildSSHOpts(req.SourcePort, req.SSHKey)

	src := req.SourceHost + ":" + req.SourcePath + "/"
	dst := req.LocalRoot + "/"
	args := buildRsyncArgs(sshOpts, src, dst)

	// If using password, use sshpass
	var cmd *exec.Cmd
	if req.SSHPass != "" && req.SSHKey == "" {
		if _, err := execLookPathFn("sshpass"); err != nil {
			log.WriteString("WARNING: sshpass not installed, password auth may fail\n")
			log.WriteString("Install with: apt install sshpass\n")
		}
		cmd = execCommandFn("sshpass", append([]string{"-e", "rsync"}, args...)...)
		cmd.Env = append(os.Environ(), "SSHPASS="+req.SSHPass)
	} else {
		cmd = execCommandFn("rsync", args...)
	}

	out, err := cmd.CombinedOutput()
	log.Write(out)
	if rsyncVanished(err) {
		log.WriteString(vanishedWarning)
		return "ok"
	}
	if err != nil {
		log.WriteString(fmt.Sprintf("\nrsync error: %s\n", err))
		return "error: " + err.Error()
	}
	return "ok"
}

// migrateDBReal dumps remote database and imports locally.
func migrateDBReal(req MigrateRequest, log *strings.Builder) string {
	if !validMigrateDBIdentifier(req.DBName) {
		log.WriteString("invalid database name\n")
		return "error: invalid database name"
	}
	// An empty DBUser would make CREATE USER/GRANT below target ''@'localhost' —
	// MySQL's anonymous account — granting ALL PRIVILEGES on the migrated DB to
	// a passwordless account any local process can use. Require an explicit user.
	if req.DBUser == "" {
		log.WriteString("database user is required\n")
		return "error: database user is required"
	}
	if !validMigrateDBIdentifier(req.DBUser) {
		log.WriteString("invalid database user\n")
		return "error: invalid database user"
	}

	dbHost := req.DBHost
	if dbHost == "" {
		dbHost = "localhost"
	}

	// Dump via SSH
	remoteDump := func(extra ...string) ([]byte, error) {
		dumpCmd := buildMysqldumpCmd(dbHost, req.DBUser, req.DBPass, req.DBName, extra...)
		sshArgs := buildSSHArgs(req.SourcePort, req.SSHKey, req.SourceHost, dumpCmd)
		if req.SSHPass != "" && req.SSHKey == "" {
			cmd := execCommandFn("sshpass", append([]string{"-e", "ssh"}, sshArgs...)...)
			cmd.Env = append(os.Environ(), "SSHPASS="+req.SSHPass)
			return cmd.Output()
		}
		return execCommandFn("ssh", sshArgs...).Output()
	}

	// Unique temp file via CreateTemp — a name built from only (DBName, unix
	// second) collides when two migrations of the same DB run in the same
	// second (concurrent processes, or rapid retries), and one's deferred
	// os.Remove then deletes the other's dump out from under it.
	// req.DBName is guaranteed alphanumeric by validMigrateDBIdentifier above,
	// but use a defensive sanitized prefix regardless: os.CreateTemp interprets
	// the dir argument strictly, so the prefix cannot escape it — however a
	// directory-separated DBName would create an unintended subdirectory in the
	// temp tree. Stripping to alphanum only keeps the prefix tidy and defends
	// against any future caller that bypasses the identifier check.
	safePrefix := "uwas-migrate-" + safeMigratePrefix(req.DBName)
	dumpF, err := os.CreateTemp(tempDirFn(), safePrefix+"-*.sql")
	if err != nil {
		log.WriteString(fmt.Sprintf("write dump file: %s\n", err))
		return "error: write failed"
	}
	dumpFile := dumpF.Name()
	_ = dumpF.Close()
	defer os.Remove(dumpFile)

	// Routines and events are left out of a dump unless asked for. A site's
	// account often may not read them; then the tables alone are copied (F73041).
	dump, err := remoteDump("--routines", "--events")
	if err != nil {
		fullErr := err
		if dump, err = remoteDump(); err == nil {
			log.WriteString(fmt.Sprintf("WARNING: stored routines and events are not copied: %s\n", dumpErrorText(fullErr)))
		}
	}
	if err != nil {
		log.WriteString(fmt.Sprintf("mysqldump failed: %s\n", dumpErrorText(err)))
		return "error: dump failed"
	}

	if err := os.WriteFile(dumpFile, dump, 0600); err != nil {
		log.WriteString(fmt.Sprintf("write dump: %s\n", err))
		return "error: write failed"
	}
	log.WriteString(fmt.Sprintf("Database dump: %d bytes\n", len(dump)))

	// Create local database
	log.WriteString("Creating local database...\n")
	for _, client := range []string{"mariadb", "mysql"} {
		bin, err := execLookPathFn(client)
		if err != nil {
			continue
		}
		// The local schema and account take the REMOTE names, often stock ones
		// ("wordpress", "wpuser") that another local site already uses. The
		// dump's DROP TABLE IF EXISTS would replace that site's tables (F70500),
		// and CREATE USER IF NOT EXISTS would leave its account and password in
		// place while GRANTing it this schema (F70501). Refuse both, as the
		// cPanel import and database.CreateDatabase do.
		if n, err := migrateRootCount(bin, fmt.Sprintf(
			"SELECT COUNT(*) FROM information_schema.tables WHERE table_schema='%s'", sqlString(req.DBName))); err != nil {
			log.WriteString(fmt.Sprintf("database lookup error: %s\n", err))
			return "error: database lookup failed"
		} else if n != "0" {
			log.WriteString(fmt.Sprintf("local database %s already has tables; it is not overwritten\n", req.DBName))
			return fmt.Sprintf("error: local database %q already has tables and is not overwritten", req.DBName)
		}
		if n, err := migrateRootCount(bin, fmt.Sprintf(
			"SELECT COUNT(*) FROM mysql.user WHERE User='%s' AND Host='localhost'", sqlString(req.DBUser))); err != nil {
			log.WriteString(fmt.Sprintf("database user lookup error: %s\n", err))
			return "error: database user lookup failed"
		} else if n != "0" {
			log.WriteString(fmt.Sprintf("local database user %s already exists; it is not reused\n", req.DBUser))
			return fmt.Sprintf("error: local database user %q already exists", req.DBUser)
		}
		// What this run creates goes again when it fails: the checks above
		// would refuse every retry because of it (F73103).
		undo := newDBRollback(bin, req.DBName)
		defer undo.run(log)
		// Create DB
		if execCommandFn(bin, "-u", "root", "-e",
			fmt.Sprintf("CREATE DATABASE IF NOT EXISTS %s CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci", sqlIdent(req.DBName))).Run() == nil {
			undo.dbCreated()
		}
		safeUser := sqlString(req.DBUser)
		safePass := sqlString(req.DBPass)
		// Feed CREATE USER over stdin, not -e: the SQL embeds the plaintext
		// password and -e would expose it on argv (/proc/<pid>/cmdline).
		//
		// Both provisioning results must be checked. The import below runs as
		// -u root, so it succeeds whether or not the application user exists —
		// discarding these errors made a migration report success with no
		// database user for the destination site to connect as.
		userCmd := execCommandFn(bin, "-u", "root")
		userCmd.Stdin = strings.NewReader(
			fmt.Sprintf("CREATE USER IF NOT EXISTS '%s'@'localhost' IDENTIFIED BY '%s'", safeUser, safePass))
		if out, err := userCmd.CombinedOutput(); err != nil {
			log.WriteString(fmt.Sprintf("create user error: %s — %s\n", err, strings.TrimSpace(string(out))))
			return "error: create user failed"
		}
		undo.user = req.DBUser
		if out, err := execCommandFn(bin, "-u", "root", "-e",
			fmt.Sprintf("GRANT ALL PRIVILEGES ON %s.* TO '%s'@'localhost'; FLUSH PRIVILEGES", grantIdent(req.DBName), safeUser)).CombinedOutput(); err != nil {
			log.WriteString(fmt.Sprintf("grant error: %s — %s\n", err, strings.TrimSpace(string(out))))
			return "error: grant failed"
		}

		// Import
		// --binary-mode: the dump comes from the remote host, and the client
		// would otherwise run "\! cmd" / "system cmd" lines in it as root.
		importCmd := execCommandFn(bin, "--binary-mode", "-u", "root", req.DBName)
		dump, err := os.Open(dumpFile)
		if err != nil {
			log.WriteString(fmt.Sprintf("import error: cannot open dump %s: %s\n", dumpFile, err))
			return "error: import failed"
		}
		defer dump.Close()
		importCmd.Stdin = dump
		if out, err := importCmd.CombinedOutput(); err != nil {
			log.WriteString(fmt.Sprintf("import error: %s — %s\n", err, string(out)))
			return "error: import failed"
		}
		undo.done = true
		log.WriteString("Database imported successfully\n")
		return "ok"
	}

	log.WriteString("Neither mariadb nor mysql client found\n")
	return "error: no mysql client"
}

// dbRollback removes the schema and the account a failed import created. Both
// stay when they were there before.
type dbRollback struct {
	bin, db, user string // user is set once the account was created
	dbNew, dropDB bool
	done          bool // the import succeeded: nothing to remove
}

func newDBRollback(bin, db string) *dbRollback {
	n, err := migrateRootCount(bin, fmt.Sprintf(
		"SELECT COUNT(*) FROM information_schema.SCHEMATA WHERE SCHEMA_NAME='%s'", sqlString(db)))
	return &dbRollback{bin: bin, db: db, dbNew: err == nil && n == "0"}
}

func (r *dbRollback) dbCreated() { r.dropDB = r.dbNew }

func (r *dbRollback) run(log *strings.Builder) {
	if r.done {
		return
	}
	drop := func(sql string) {
		if out, err := execCommandFn(r.bin, "-u", "root", "-e", sql).CombinedOutput(); err != nil {
			fmt.Fprintf(log, "WARNING: cleanup after the failed import: %s: %s\n", err, strings.TrimSpace(string(out)))
		}
	}
	if r.dropDB {
		drop("DROP DATABASE IF EXISTS " + sqlIdent(r.db))
	}
	if r.user != "" {
		drop(fmt.Sprintf("DROP USER IF EXISTS '%s'@'localhost'", sqlString(r.user)))
	}
}

// migrateRootCount runs a COUNT(*) query as root and returns its trimmed value.
func migrateRootCount(bin, query string) (string, error) {
	out, err := execCommandFn(bin, "-u", "root", "-N", "-B", "-e", query).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// updateWPConfigDB updates database credentials in wp-config.php.
func updateWPConfigDB(path, dbName, dbUser, dbPass string, log *strings.Builder) error {
	data, err := readWPConfigNoFollow(path)
	if err != nil {
		if isSymlink(path) {
			message := "wp-config.php is a symlink — local DB credentials not written"
			log.WriteString(message + "\n")
			return fmt.Errorf("wp-config.php is a symlink")
		}
		log.WriteString(fmt.Sprintf("read wp-config: %s\n", err))
		return fmt.Errorf("read wp-config: %w", err)
	}
	content := string(data)

	// Every active define is rewritten, in whatever form it is written: one left
	// behind keeps the site on the source's database (F72830).
	var unset []string
	for _, kv := range [][2]string{
		{"DB_NAME", dbName},
		{"DB_USER", dbUser},
		{"DB_PASSWORD", dbPass},
		{"DB_HOST", "localhost"},
	} {
		escapedVal := strings.ReplaceAll(kv[1], "\\", "\\\\")
		escapedVal = strings.ReplaceAll(escapedVal, "'", "\\'")
		out, n, unterminated := replacePHPDefines(content, kv[0], fmt.Sprintf("define('%s', '%s')", kv[0], escapedVal))
		content = out
		if unterminated || (n == 0 && kv[0] == "DB_NAME") {
			unset = append(unset, kv[0])
		}
	}

	// 0600: wp-config.php holds DB credentials; the installer writes it 0600 and
	// a migration must not relax that to world-readable.
	// No-follow write: a wp-config.php symlink that arrived with the remote tree
	// must not redirect root's write to another tenant's config (F45301).
	if err := writeWPConfigNoFollow(path, []byte(content), 0600); err != nil {
		log.WriteString(fmt.Sprintf("write wp-config: %s\n", err))
		return fmt.Errorf("write wp-config: %w", err)
	}
	log.WriteString("wp-config.php updated with local DB credentials\n")
	if len(unset) > 0 {
		message := "no define to rewrite for " + strings.Join(unset, ", ") + "; the site may still use the source database"
		log.WriteString("WARNING: " + message + "\n")
		return errors.New(message)
	}
	return nil
}

// isInsidePHPComment reports whether byte offset pos in src lies inside a PHP
// line comment (// or #) or block comment (/* ... */), while respecting
// single- and double-quoted PHP string literals (F72722).
func isInsidePHPComment(src string, pos int) bool {
	for i := 0; i < pos && i < len(src); {
		switch src[i] {
		case '\'', '"':
			q := src[i]
			i++
			for i < len(src) {
				if src[i] == '\\' {
					i += 2
					continue
				}
				if src[i] == q {
					i++
					break
				}
				i++
			}
		case '#':
			nl := strings.IndexByte(src[i:], '\n')
			if nl < 0 || i+nl >= pos {
				return true
			}
			i += nl + 1
		case '/':
			if i+1 < len(src) && src[i+1] == '/' {
				nl := strings.IndexByte(src[i:], '\n')
				if nl < 0 || i+nl >= pos {
					return true
				}
				i += nl + 1
			} else if i+1 < len(src) && src[i+1] == '*' {
				end := strings.Index(src[i+2:], "*/")
				if end < 0 || i+2+end+2 > pos {
					return true
				}
				i += 2 + end + 2
			} else {
				i++
			}
		default:
			i++
		}
	}
	return false
}
