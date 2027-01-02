// Package wordpress provides one-click WordPress installation and management.
package wordpress

import (
	"errors"
	"bytes"
	"crypto/rand"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/uwaserver/uwas/internal/childenv"
	"github.com/uwaserver/uwas/internal/database"
)

// downloadClient is used for all outbound WordPress.org downloads
// (tarball + checksum). The timeout covers connect + transfer; 5 minutes
// is generous for a ~50 MB tarball on a slow link while preventing an
// indefinite hang if wordpress.org stalls.
var downloadClient = &http.Client{Timeout: 5 * time.Minute}

// Testable hooks — replaced in tests to avoid real exec/HTTP/filesystem calls.
var (
	runtimeGOOS    = runtime.GOOS
	execCommandFn  = exec.Command
	execLookPathFn = exec.LookPath
	httpGetFn      = downloadClient.Get
	osStatFn       = os.Stat
	osReadFileFn   = readFileNoFollow
	osWriteFileFn  = writeFileNoFollow
	osMkdirAllFn   = os.MkdirAll
	osRemoveAllFn  = os.RemoveAll
	osRenameFn     = os.Rename
	osReadDirFn    = os.ReadDir
	filepathWalkFn = filepath.Walk

	dockerDBsFn      = database.ListDockerDBs
	dockerCreateDBFn = database.DockerDBCreateDatabase
)

// writeFileNoFollow is os.WriteFile except that it refuses to open a
// final-component symlink. The installer runs as root and writes into the
// domain user's document root (wp-config.php, .htaccess, ...); a symlink the
// user planted there would otherwise redirect the write to any file on the host.
//
// An existing regular file is replaced through a staged copy that keeps its
// owner and mode. Truncating it first lost wp-config.php, with the database
// credentials and salts, when the write then failed (F72950).
func writeFileNoFollow(name string, data []byte, perm os.FileMode) error {
	if done, err := replaceConfigFile(name, data); done {
		return err
	}
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|noFollowFlag, perm)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err1 := f.Close(); err1 != nil && err == nil {
		err = err1
	}
	return err
}

// replaceConfigFile replaces the existing regular file name with data by way of
// a staged file and a rename. It reports false, with nothing changed, when the
// caller has to write in place: name is missing, is not a regular file, is not
// writable, belongs to someone a non-root UWAS cannot give it back to, or its
// directory takes no new files.
func replaceConfigFile(name string, data []byte) (bool, error) {
	root, err := os.OpenRoot(filepath.Dir(name))
	if err != nil {
		return false, nil
	}
	defer func() { _ = root.Close() }()
	base := filepath.Base(name)
	if li, err := root.Lstat(base); err != nil || !li.Mode().IsRegular() {
		return false, nil
	}
	// Opening for writing keeps a read-only file read-only.
	cur, err := root.OpenFile(base, os.O_WRONLY|noFollowFlag|nonBlockFlag, 0)
	if err != nil {
		return false, nil
	}
	old, err := cur.Stat()
	_ = cur.Close()
	if err != nil || !old.Mode().IsRegular() {
		return false, nil
	}
	uid, gid, known := fileOwner(old)
	isRoot := os.Geteuid() == 0
	if known && !isRoot && (uid != os.Geteuid() || gid != os.Getegid()) {
		return false, nil
	}

	suffix, err := generateSecret(16)
	if err != nil {
		return false, nil
	}
	// Ends in the original name, so a staged .php file is never served as text.
	stagedName := ".uwas-" + suffix + "-" + base
	staged, err := root.OpenFile(stagedName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return false, nil
	}
	_, err = staged.Write(data)
	if err == nil && known && isRoot {
		err = staged.Chown(uid, gid)
	}
	if err == nil {
		err = staged.Chmod(old.Mode() & (os.ModePerm | os.ModeSetuid | os.ModeSetgid | os.ModeSticky))
	}
	if cerr := staged.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = root.Rename(stagedName, base)
	}
	if err != nil {
		_ = root.Remove(stagedName)
	}
	return true, err
}

// maxReadFileSize bounds readFileNoFollow; WordPress config and core files are
// far below it.
const maxReadFileSize = 16 << 20

// readFileNoFollow is os.ReadFile for files in a tenant-writable document root
// read by the server process: a final-component symlink is refused (a planted
// wp-config.php -> another tenant's config would otherwise be parsed and its
// DB settings echoed back), the open never blocks on a FIFO, only regular
// files are read, and the size is bounded.
func readFileNoFollow(name string) ([]byte, error) {
	f, err := os.OpenFile(name, os.O_RDONLY|noFollowFlag|nonBlockFlag, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: not a regular file", filepath.Base(name))
	}
	if fi.Size() > maxReadFileSize {
		return nil, fmt.Errorf("%s: file too large", filepath.Base(name))
	}
	data, err := io.ReadAll(io.LimitReader(f, maxReadFileSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxReadFileSize {
		return nil, fmt.Errorf("%s: file too large", filepath.Base(name))
	}
	return data, nil
}

// escSQL escapes a string for use inside SQL single-quoted literals.
// Every backslash is doubled and every quote is backslash-escaped. A
// backslash must never be left bare in front of a quote: the input `\'` would
// become `\\'`, an escaped backslash followed by a quote that ends the literal.
// Rejects null bytes — MySQL's text protocol uses \x00 as a string terminator,
// and embedding it inside a single-quoted literal silently truncates the string
// at the null byte, allowing arbitrary SQL to follow.
func escSQL(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] == 0 {
			panic("escSQL: null byte not allowed in SQL literal")
		}
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' {
			b.WriteString("\\\\")
		} else if s[i] == '\'' {
			b.WriteString("\\'")
		} else {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// InstallRequest contains WordPress installation parameters.
type InstallRequest struct {
	Domain    string `json:"domain"`
	WebRoot   string `json:"web_root"`
	DBName    string `json:"db_name"`
	DBUser    string `json:"db_user"`
	DBPass    string `json:"db_pass"`
	DBHost    string `json:"db_host"`
	SiteTitle string `json:"site_title"`
	PlainHTTP bool   `json:"-"` // SSL is off for the domain: links use http
}

// InstallResult contains the result of a WordPress installation.
type InstallResult struct {
	Status   string `json:"status"`
	Domain   string `json:"domain"`
	WebRoot  string `json:"web_root"`
	DBName   string `json:"db_name"`
	DBUser   string `json:"db_user"`
	DBPass   string `json:"db_pass"`
	AdminURL string `json:"admin_url"`
	Output   string `json:"output,omitempty"`
	Error    string `json:"error,omitempty"`
}

const wpDownloadURL = "https://wordpress.org/latest.tar.gz"

// Install performs a complete WordPress installation:
// 1. Creates MySQL database and user (if MySQL is available)
// 2. Downloads and extracts WordPress
// 3. Generates wp-config.php with proper credentials
func Install(req InstallRequest) InstallResult {
	result := InstallResult{
		Domain:  req.Domain,
		WebRoot: req.WebRoot,
		DBName:  req.DBName,
		DBUser:  req.DBUser,
		DBPass:  req.DBPass,
	}

	// Defaults
	if req.DBHost == "" {
		req.DBHost = "localhost"
	}
	if req.DBName == "" {
		req.DBName = deriveDBName(req.Domain, req.WebRoot)
	}
	if req.DBUser == "" {
		req.DBUser = req.DBName
		// MySQL refuses account names over 32 characters, which the schema
		// name of a long host exceeds (F72951).
		if len(req.DBUser) > maxMySQLUserLen {
			req.DBUser = database.DisambiguatedName(req.DBName, req.Domain, maxMySQLUserLen)
		}
	}
	// db_pass and db_host come from the request body and end up in SQL string
	// literals, where a NUL byte cannot be represented (escSQL panics on it).
	// Refuse it here as bad input instead of ending the process (F51300).
	if strings.ContainsRune(req.DBPass, 0) || strings.ContainsRune(req.DBHost, 0) {
		result.Status = "error"
		result.Error = "db_pass and db_host must not contain a NUL byte"
		result.DBPass = ""
		return result
	}
	generatedPass := req.DBPass == ""
	if req.DBPass == "" {
		var genErr error
		req.DBPass, genErr = generateSecret(16)
		if genErr != nil {
			result.Error = genErr.Error()
			return result
		}
	}
	// createMySQLDB uses CREATE USER IF NOT EXISTS, which keeps an existing
	// account's password, while wp-config.php would get the one generated just
	// now. A retry after a failed download (the account is created before it)
	// or a reinstall would then report "done" for a site that cannot connect.
	// A password the caller supplied is theirs to vouch for; only a generated
	// one is certainly wrong for an account that already exists.
	nativeHost, native := nativeDBHost(req.DBHost)
	if generatedPass && native && mysqlAccountExists(req.DBUser, nativeHost) {
		result.Status = "error"
		result.Error = fmt.Sprintf("database user %q@%q already exists and its password is not known to UWAS; supply db_pass or choose another db_user (or drop the old account)", req.DBUser, req.DBHost)
		return result
	}
	if req.SiteTitle == "" {
		req.SiteTitle = req.Domain
	}

	result.DBName = req.DBName
	result.DBUser = req.DBUser
	result.DBPass = req.DBPass

	var log strings.Builder

	// Step 0: Ensure PHP MySQL extension is installed
	log.WriteString("=== Checking PHP extensions ===\n")
	ensurePHPExtensions(&log)

	// Step 1: Create MySQL database and user
	log.WriteString("=== Creating database ===\n")
	dbErr := createSiteDB(req, &log)
	if dbErr != nil {
		log.WriteString(fmt.Sprintf("MySQL setup failed: %s\n", dbErr))
		log.WriteString("You can create the database manually and WordPress will use it.\n")
	}

	// Step 1.5: Remove placeholder index.html (UWAS auto-generated)
	placeholderIndex := filepath.Join(req.WebRoot, "index.html")
	if data, err := osReadFileFn(placeholderIndex); err == nil {
		if strings.Contains(string(data), "Site is ready") || strings.Contains(string(data), "UWAS") {
			os.Remove(placeholderIndex)
			log.WriteString("Removed placeholder index.html\n")
		}
	}

	// Step 2: Download WordPress
	log.WriteString("\n=== Downloading WordPress ===\n")
	if err := downloadAndExtract(req.WebRoot, &log); err != nil {
		result.Status = "error"
		result.Error = fmt.Sprintf("download failed: %s", err)
		result.Output = log.String()
		return result
	}

	// Step 3: Generate wp-config.php
	log.WriteString("\n=== Generating wp-config.php ===\n")
	if err := generateWPConfig(req.WebRoot, req.DBName, req.DBUser, req.DBPass, req.DBHost); err != nil {
		result.Status = "error"
		result.Error = fmt.Sprintf("wp-config generation failed: %s", err)
		result.Output = log.String()
		return result
	}
	log.WriteString("wp-config.php created\n")

	// Step 4: Create .htaccess for WordPress pretty permalinks
	log.WriteString("\n=== Creating .htaccess ===\n")
	htaccess := `# BEGIN WordPress
<IfModule mod_rewrite.c>
RewriteEngine On
RewriteBase /
RewriteRule ^index\.php$ - [L]
RewriteCond %{REQUEST_FILENAME} !-f
RewriteCond %{REQUEST_FILENAME} !-d
RewriteRule . /index.php [L]
</IfModule>
# END WordPress
`
	htaccessPath := filepath.Join(req.WebRoot, ".htaccess")
	if err := osWriteFileFn(htaccessPath, []byte(htaccess), 0644); err != nil {
		log.WriteString(fmt.Sprintf("Warning: failed to create .htaccess: %s\n", err))
	} else {
		log.WriteString(".htaccess created (pretty permalinks ready)\n")
	}

	// Step 5: Create mu-plugin to tell WordPress that mod_rewrite is available.
	// WordPress checks apache_get_modules() which only works under Apache SAPI.
	// Under PHP-CGI/FPM, got_mod_rewrite() returns false → WordPress uses
	// ugly /index.php/hello-world/ PATHINFO permalinks. This mu-plugin fixes it.
	muDir := filepath.Join(req.WebRoot, "wp-content", "mu-plugins")
	// Root writes here, and MkdirAll and the final open only guard the last
	// component: the site's own code can swap wp-content or mu-plugins for a
	// link while the earlier steps run (F54301, as in Harden's F9200). Checked
	// again after the mkdir, which is the last point before the write.
	muSafe := !pathHasSymlink(req.WebRoot, filepath.Join("wp-content", "mu-plugins"))
	if muSafe {
		osMkdirAllFn(muDir, 0755)
		muSafe = !pathHasSymlink(req.WebRoot, filepath.Join("wp-content", "mu-plugins"))
	}
	muPlugin := `<?php
// UWAS: Tell WordPress that URL rewriting is available.
// UWAS handles rewrite rules via .htaccess parsing + built-in try_files.
add_filter('got_url_rewrite', '__return_true');
add_filter('got_rewrite', '__return_true');
`
	muPath := filepath.Join(muDir, "uwas-rewrite.php")
	if !muSafe {
		log.WriteString("Warning: wp-content/mu-plugins is under a symlink; skipped the mod_rewrite mu-plugin\n")
	} else if err := osWriteFileFn(muPath, []byte(muPlugin), 0644); err != nil {
		log.WriteString(fmt.Sprintf("Warning: failed to create mu-plugin: %s\n", err))
	} else {
		log.WriteString("mu-plugin created (mod_rewrite compatibility)\n")
	}

	// Step 6: Set permissions. Last, because the installer runs as root: a file
	// written after the chown stays root:root, and WordPress could not update
	// the .htaccess it was given (#144).
	log.WriteString("\n=== Setting permissions ===\n")
	setWordPressPermissions(req.WebRoot, &log)

	result.Status = "done"
	if dbErr != nil {
		// The site cannot start without it; the log alone was not shown (F73298).
		result.Error = fmt.Sprintf("the database was not created: %s. Create database %s and user %s with this password on %s, then open the site.", dbErr, req.DBName, req.DBUser, req.DBHost)
	}
	result.AdminURL = siteScheme(req.PlainHTTP) + req.Domain + "/wp-admin/install.php"
	result.Output = log.String()
	return result
}

// nativeDBHost reports whether dbHost is the MySQL/MariaDB server of this
// machine, and the host part of its accounts: "127.0.0.1:3306" is an address,
// not an account host.
func nativeDBHost(dbHost string) (accountHost string, native bool) {
	host, port, _ := strings.Cut(dbHost, ":")
	return host, (host == "localhost" || host == "127.0.0.1") && (port == "" || port == "3306" || strings.HasPrefix(port, "/"))
}

// createSiteDB creates the site's database and account on the server
// wp-config.php will name: a UWAS Docker database, found by its published port,
// or the server of this machine. It used to be the latter every time (F73298).
func createSiteDB(req InstallRequest, log *strings.Builder) error {
	host, port, _ := strings.Cut(req.DBHost, ":")
	if n, err := strconv.Atoi(port); err == nil && (host == "127.0.0.1" || host == "localhost") {
		containers, _ := dockerDBsFn()
		for _, c := range containers {
			if c.Port == n && c.Running && c.Engine != database.EnginePostgreSQL {
				if _, err := dockerCreateDBFn(c.Name, req.DBName, req.DBUser, req.DBPass); err != nil {
					return err
				}
				log.WriteString("Database created in Docker container " + c.Name + "\n")
				return nil
			}
		}
	}
	accountHost, native := nativeDBHost(req.DBHost)
	if !native {
		return fmt.Errorf("UWAS has no access to the database server %s", req.DBHost)
	}
	return createMySQLDB(req.DBName, req.DBUser, req.DBPass, accountHost, log)
}

// mysqlClient names the database client: MariaDB's own packages call it
// "mariadb" and need not have a "mysql" (F73298).
func mysqlClient() (string, error) {
	for _, bin := range []string{"mysql", "mariadb"} {
		if _, err := execLookPathFn(bin); err == nil {
			return bin, nil
		}
	}
	return "", fmt.Errorf("mysql client not found")
}

// mysqlAccountExists reports whether user@host is already a MySQL account. Any
// failure to ask (no client, no access) answers false: createMySQLDB then runs
// as before and reports its own error.
func mysqlAccountExists(user, host string) bool {
	if !database.ValidDBIdentifier(user) || strings.ContainsRune(host, 0) {
		return false
	}
	client, err := mysqlClient()
	if err != nil {
		return false
	}
	sql := fmt.Sprintf("SELECT COUNT(*) FROM mysql.user WHERE User = '%s' AND Host = '%s';", escSQL(user), escSQL(host))
	run := func(args ...string) (string, error) {
		cmd := execCommandFn(client, args...)
		cmd.Stdin = strings.NewReader(sql)
		out, err := cmd.Output()
		return string(out), err
	}
	out, err := run("-u", "root", "-N", "-B")
	if err != nil {
		out, err = run("-N", "-B")
	}
	if err != nil {
		return false
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if n, convErr := strconv.Atoi(strings.TrimSpace(line)); convErr == nil && n > 0 {
			return true
		}
	}
	return false
}

func createMySQLDB(dbName, dbUser, dbPass, dbHost string, log *strings.Builder) error {
	if !database.ValidDBIdentifier(dbName) {
		return fmt.Errorf("invalid database name")
	}
	if !database.ValidDBIdentifier(dbUser) {
		return fmt.Errorf("invalid database user")
	}
	if strings.ContainsRune(dbPass, 0) || strings.ContainsRune(dbHost, 0) {
		return fmt.Errorf("invalid password or host: NUL byte not allowed")
	}

	// Try mysql client
	client, err := mysqlClient()
	if err != nil {
		return err
	}

	dbIdent := database.BacktickID(dbName)
	cmds := []string{
		fmt.Sprintf("CREATE DATABASE IF NOT EXISTS %s CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;", dbIdent),
		fmt.Sprintf("CREATE USER IF NOT EXISTS '%s'@'%s' IDENTIFIED BY '%s';", escSQL(dbUser), escSQL(dbHost), escSQL(dbPass)),
		fmt.Sprintf("GRANT ALL PRIVILEGES ON %s.* TO '%s'@'%s';", grantDBIdent(dbName), escSQL(dbUser), escSQL(dbHost)),
		"FLUSH PRIVILEGES;",
	}

	sql := strings.Join(cmds, "\n")
	// Feed the SQL over stdin, not -e: CREATE USER embeds the plaintext
	// password and -e would expose it on argv (/proc/<pid>/cmdline).
	cmd := execCommandFn(client, "-u", "root")
	cmd.Stdin = strings.NewReader(sql)
	out, err := cmd.CombinedOutput()
	log.Write(out)
	if err != nil {
		// Try without -u root (let socket auth auto-detect user)
		cmd = execCommandFn(client)
		cmd.Stdin = strings.NewReader(sql)
		out, err = cmd.CombinedOutput()
		log.Write(out)
	}
	return err
}

// fetchWPChecksum returns the lowercased SHA1 hex from a wordpress.org
// checksum file (e.g. https://wordpress.org/latest.tar.gz.sha1), or "" if the
// response is missing, non-200, or not a 40-char hex string. Returning ""
// instead of an error keeps checksum verification best-effort: callers skip
// the check rather than block the install when the upstream file is broken.
func fetchWPChecksum(url string) string {
	resp, err := httpGetFn(url)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
	fields := strings.Fields(string(body))
	if len(fields) == 0 {
		return ""
	}
	sum := strings.ToLower(strings.TrimSpace(fields[0]))
	if len(sum) != 40 {
		return ""
	}
	if _, err := hex.DecodeString(sum); err != nil {
		return ""
	}
	return sum
}

// hashFileSHA1 returns the lowercase SHA1 hex of the file at path, or "" on error.
func hashFileSHA1(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha1.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

func downloadAndExtract(webRoot string, log *strings.Builder) error {
	osMkdirAllFn(webRoot, 0755)

	log.WriteString(fmt.Sprintf("Downloading %s\n", wpDownloadURL))

	resp, err := httpGetFn(wpDownloadURL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	// Without this, a 404/500 error page is written into the tarball and only
	// surfaces later as a misleading "extract failed".
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download WordPress: HTTP %d", resp.StatusCode)
	}

	f, err := os.CreateTemp("", "wordpress-latest-*.tar.gz")
	if err != nil {
		return err
	}
	tarPath := f.Name()
	defer func() {
		if rmErr := os.Remove(tarPath); rmErr != nil {
			fmt.Fprintf(os.Stderr, "wordpress: temp file removal failed: %v\n", rmErr)
		}
	}()
	const maxWPDownload = 100 << 20 // 100MB safety cap
	// Read one sentinel byte beyond the cap so an oversized response cannot be
	// mistaken for an exactly 100 MiB archive after LimitReader reports EOF.
	written, copyErr := io.Copy(f, io.LimitReader(resp.Body, maxWPDownload+1))
	f.Close()
	if copyErr != nil {
		return fmt.Errorf("download WordPress: %w", copyErr)
	}
	if written > maxWPDownload {
		return fmt.Errorf("download WordPress: archive exceeds %d bytes", maxWPDownload)
	}
	log.WriteString(fmt.Sprintf("Downloaded %.1f MB\n", float64(written)/1024/1024))

	// Verify SHA1 checksum (wordpress.org publishes .sha1 and .md5; not .sha256)
	if expected := fetchWPChecksum(wpDownloadURL + ".sha1"); expected != "" {
		actual := hashFileSHA1(tarPath)
		if actual == "" {
			// File read failed; cannot verify. Log and continue (best-effort).
			log.WriteString("  warning: could not read downloaded file for checksum verification\n")
		} else if expected != actual {
			return fmt.Errorf("WordPress checksum mismatch: expected %s, got %s", expected, actual)
		} else {
			log.WriteString("  Checksum verified OK\n")
		}
	}
	// If checksum file unavailable, continue (best-effort)

	// Extract into a private directory beside webRoot (same filesystem, so the
	// moves below are renames), then move wordpress/* into webRoot. The tarball
	// used to be unpacked straight into <parent>/wordpress: for a document root
	// named "wordpress" that directory IS the web root, and removing it
	// afterwards deleted the whole install; a sibling site's "wordpress" folder
	// was overwritten, drained into this site and removed.
	parentDir := filepath.Dir(webRoot)
	tmpDir, err := os.MkdirTemp(parentDir, ".uwas-wp-extract-*")
	if err != nil {
		return fmt.Errorf("create extract dir: %w", err)
	}
	defer osRemoveAllFn(tmpDir)
	cmd := execCommandFn("tar", "xzf", tarPath, "-C", tmpDir)
	out, err := cmd.CombinedOutput()
	log.Write(out)
	if err != nil {
		return fmt.Errorf("extract failed: %w", err)
	}

	// Move wordpress/* to webRoot
	extractedDir := filepath.Join(tmpDir, "wordpress")
	if _, err := osStatFn(extractedDir); err != nil {
		return fmt.Errorf("extract WordPress: archive is missing wordpress directory: %w", err)
	}
	entries, err := osReadDirFn(extractedDir)
	if err != nil {
		return fmt.Errorf("extract WordPress: read wordpress directory: %w", err)
	}
	// Refuse before moving anything. rename(2) replaces a file but fails on a
	// non-empty directory (or a file/directory mismatch), and the entries moved
	// before that failure stayed: the web root's index.php was replaced and
	// wp-admin moved in when the install reported failure, and every retry then
	// failed on wp-admin (F68601).
	for _, entry := range entries {
		if err := moveConflict(webRoot, entry); err != nil {
			return err
		}
	}
	for _, entry := range entries {
		src := filepath.Join(extractedDir, entry.Name())
		dst := filepath.Join(webRoot, entry.Name())
		// Surface move failures (e.g. ENOTEMPTY when reinstalling over an
		// existing install) instead of silently reporting success.
		if err := osRenameFn(src, dst); err != nil {
			return fmt.Errorf("move %s into %s: %w", entry.Name(), webRoot, err)
		}
	}
	log.WriteString(fmt.Sprintf("Extracted to %s\n", webRoot))

	return nil
}

// moveConflict reports why entry cannot be renamed into webRoot, or nil when
// the rename will succeed: nothing is there, or a file replaces a file (or a
// symlink, which rename replaces rather than follows). os.Rename refuses any
// existing directory as the destination, empty or not.
func moveConflict(webRoot string, entry os.DirEntry) error {
	dst := filepath.Join(webRoot, entry.Name())
	fi, err := os.Lstat(dst)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("extract WordPress: inspect %s: %w", dst, err)
	}
	if !entry.IsDir() && !fi.IsDir() {
		return nil
	}
	return fmt.Errorf("extract WordPress: %s already exists in %s; move it aside and retry (nothing was changed)", entry.Name(), webRoot)
}

func generateWPConfig(webRoot, dbName, dbUser, dbPass, dbHost string) error {
	// Escape the DB credentials before interpolating them into PHP single-
	// quoted strings. A value containing ' or \ (e.g. a user-supplied password)
	// would otherwise corrupt wp-config.php and not match the credentials
	// createMySQLDB stored (which are escaped). escSQL's \-and-' escaping is
	// exactly PHP single-quote escaping.
	dbName = escSQL(dbName)
	dbUser = escSQL(dbUser)
	dbPass = escSQL(dbPass)
	dbHost = escSQL(dbHost)

	salts := make([]string, 8)
	saltKeys := []string{
		"AUTH_KEY", "SECURE_AUTH_KEY", "LOGGED_IN_KEY", "NONCE_KEY",
		"AUTH_SALT", "SECURE_AUTH_SALT", "LOGGED_IN_SALT", "NONCE_SALT",
	}
	for i := range salts {
		secret, err := generateSecret(32)
		if err != nil {
			return err
		}
		salts[i] = fmt.Sprintf("define('%s', '%s');", saltKeys[i], secret)
	}

	config := fmt.Sprintf(`<?php
define('DB_NAME', '%s');
define('DB_USER', '%s');
define('DB_PASSWORD', '%s');
define('DB_HOST', '%s');
define('DB_CHARSET', 'utf8mb4');
define('DB_COLLATE', '');

%s

$table_prefix = 'wp_';
define('WP_DEBUG', false);
define('DISALLOW_FILE_EDIT', true);
define('FS_METHOD', 'direct');
define('WP_TEMP_DIR', __DIR__ . '/.tmp');

/** UWAS: SSL handling — prevent redirect loops.
 * UWAS terminates SSL and forwards as HTTP internally.
 * Tell WordPress the connection is HTTPS via the forwarded proto header. */
if (isset($_SERVER['HTTP_X_FORWARDED_PROTO']) && $_SERVER['HTTP_X_FORWARDED_PROTO'] === 'https') {
    $_SERVER['HTTPS'] = 'on';
}
if (isset($_SERVER['HTTPS']) && $_SERVER['HTTPS'] === 'on') {
    define('FORCE_SSL_ADMIN', true);
}

/** UWAS: Set home/siteurl dynamically to avoid DB mismatch redirect loops. */
if (!defined('WP_HOME')) {
    $scheme = (!empty($_SERVER['HTTPS']) && $_SERVER['HTTPS'] !== 'off') ? 'https' : 'http';
    define('WP_HOME', $scheme . '://' . $_SERVER['HTTP_HOST']);
    define('WP_SITEURL', $scheme . '://' . $_SERVER['HTTP_HOST']);
}

if ( ! defined('ABSPATH') ) {
    define('ABSPATH', __DIR__ . '/');
}
require_once ABSPATH . 'wp-settings.php';
`, dbName, dbUser, dbPass, dbHost, strings.Join(salts, "\n"))

	return osWriteFileFn(filepath.Join(webRoot, "wp-config.php"), []byte(config), 0600)
}

func setWordPressPermissions(webRoot string, log *strings.Builder) {
	if runtimeGOOS == "windows" {
		return
	}
	// This function returns nothing, so the log is the installer's only feedback
	// about ownership. Every result used to be discarded and a "Permissions set"
	// line was written unconditionally, so a host where chown/chmod fails (UWAS
	// running unprivileged, or a filesystem that refuses the mode) reported
	// success while the web root stayed owned by the installing user — and
	// www-data, which runs the site, could not write. Count the failures instead
	// and say what actually happened.
	var failed int
	run := func(label string, c *exec.Cmd) {
		if c.Run() != nil {
			failed++
			log.WriteString(fmt.Sprintf("  warning: %s failed — run as a user permitted to chown/chmod this web root, or set the ownership manually\n", label))
		}
	}

	run("chown -R "+webOwner(), execCommandFn("chown", "-R", webOwner(), webRoot))
	// wp-config.php keeps the 0600 generateWPConfig gave it: it holds the DB
	// password and salts, and 644 would make it readable by every local user.
	// Done in Go through an os.Root rather than `find -exec chmod`, which
	// follows a symlink the tenant swaps in while root runs it (F46001).
	if err := normalizeTreeModes(webRoot, 0o755, 0o644, isWPConfigName); err != nil {
		failed++
		log.WriteString(fmt.Sprintf("  warning: chmod 755/644 failed (%v) — run as a user permitted to chmod this web root, or set the modes manually\n", err))
	}
	// wp-content needs to be writable. chmod/chown/MkdirAll follow symlinks
	// and this runs as root, so skip any path the domain user has pointed
	// elsewhere (.tmp is not in the archive, so a planted one survives).
	if pathHasSymlink(webRoot, "wp-content") {
		log.WriteString("  wp-content is a symlink — skipped chmod\n")
	} else {
		run("chmod -R 775 wp-content", execCommandFn("chmod", "-R", "775", filepath.Join(webRoot, "wp-content")))
	}

	// Create directories WordPress needs for plugin/theme installs and uploads
	for _, sub := range []string{"upgrade", "uploads", "upgrade/skins", ".tmp"} {
		rel := filepath.Join("wp-content", sub)
		if sub == ".tmp" {
			rel = ".tmp"
		}
		if pathHasSymlink(webRoot, rel) {
			log.WriteString("  " + rel + " is under a symlink — skipped\n")
			continue
		}
		dir := filepath.Join(webRoot, rel)
		osMkdirAllFn(dir, 0775)
		if c, done, cerr := chownDirToWebAccount(webRoot, rel); cerr != nil {
			failed++
			log.WriteString(fmt.Sprintf("  warning: chown %s %s refused: %v\n", webOwner(), sub, cerr))
		} else {
			run("chown "+webOwner()+" "+sub, c)
			done()
		}
	}
	if returnToSiteUser(webRoot, log) != nil {
		failed++
	}
	if failed == 0 {
		log.WriteString("Permissions set (" + webOwner() + ", 755/644, wp-content 775, upgrade/uploads created)\n")
	} else {
		log.WriteString(fmt.Sprintf("WARNING: %d permission step(s) failed — WordPress may be unable to install plugins, upload media, or update until ownership is fixed\n", failed))
	}
}

// grantDBIdent quotes a database name for the ON clause of GRANT, where MySQL
// reads `_` and `%` as LIKE wildcards even inside backticks; escaping them
// keeps the grant on this one schema (same rule as database.grantDBIdent).
func grantDBIdent(name string) string {
	return database.BacktickID(strings.NewReplacer(`\`, `\\`, "_", `\_`, "%", `\%`).Replace(name))
}

// databaseExistsFn reports whether a schema exists; a failing lookup (no
// client, no access) counts as "no" so the plain derived name stays in use.
var databaseExistsFn = func(name string) bool {
	ok, err := database.DatabaseExists(name)
	return err == nil && ok
}

// deriveDBName is sanitizeDBName made collision-proof. The mapping is lossy
// ("a.b.com" and "a-b.com" both give "wp_a_b_com"), and the schema name is also
// the default MySQL user, so a taken name would hand one host the other's
// schema and an account whose password it does not know (F11301). A name that
// already exists is reused only when this web root's own wp-config.php points
// at it (a reinstall of the same site); otherwise the host hash keeps the two
// apart. Unambiguous names are unchanged.
func deriveDBName(domain, webRoot string) string {
	name := sanitizeDBName(domain)
	if !databaseExistsFn(name) {
		return name
	}
	if own, _, _ := parseWPConfig(filepath.Join(webRoot, "wp-config.php")); own == name {
		return name
	}
	return database.DisambiguatedName(name, domain, 32)
}

// maxMySQLUserLen is MySQL's limit on the user part of an account name.
const maxMySQLUserLen = 32

func sanitizeDBName(domain string) string {
	name := strings.ReplaceAll(domain, ".", "_")
	name = strings.ReplaceAll(name, "-", "_")
	if len(name) > 32 {
		name = name[:32]
	}
	return "wp_" + name
}

func generateSecret(length int) (string, error) {
	b := make([]byte, length)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate secret: %w", err)
	}
	return hex.EncodeToString(b)[:length], nil
}

// ensurePHPExtensions installs MySQL and other WordPress-required PHP extensions.
func ensurePHPExtensions(log *strings.Builder) {
	if runtimeGOOS == "windows" {
		return
	}

	// Detect PHP version
	out, err := execCommandFn("php", "-r", "echo PHP_MAJOR_VERSION.'.'.PHP_MINOR_VERSION;").Output()
	if err != nil {
		log.WriteString("Could not detect PHP version\n")
		return
	}
	ver := strings.TrimSpace(string(out))

	// Check if mysqli is already loaded
	check, _ := execCommandFn("php", "-m").Output()
	if strings.Contains(strings.ToLower(string(check)), "mysqli") {
		log.WriteString("mysqli extension: OK\n")
		return
	}

	log.WriteString("mysqli extension missing — installing...\n")

	// Install required extensions
	pkgs := []string{
		fmt.Sprintf("php%s-mysql", ver),
		fmt.Sprintf("php%s-curl", ver),
		fmt.Sprintf("php%s-gd", ver),
		fmt.Sprintf("php%s-mbstring", ver),
		fmt.Sprintf("php%s-xml", ver),
		fmt.Sprintf("php%s-zip", ver),
		fmt.Sprintf("php%s-intl", ver),
	}

	// Try apt
	if _, err := execLookPathFn("apt"); err == nil {
		cmd := execCommandFn("apt", append([]string{"install", "-y"}, pkgs...)...)
		cmd.Env = append(os.Environ(),
			"DEBIAN_FRONTEND=noninteractive",
			"NEEDRESTART_MODE=a",
			"APT_LISTCHANGES_FRONTEND=none",
			"DEBIAN_PRIORITY=critical",
		)
		out, err := cmd.CombinedOutput()
		log.Write(out)
		if err != nil {
			log.WriteString(fmt.Sprintf("apt install failed: %s\n", err))
		} else {
			log.WriteString("PHP extensions installed\n")
		}
		return
	}

	// Try dnf
	if _, err := execLookPathFn("dnf"); err == nil {
		cmd := execCommandFn("dnf", append([]string{"install", "-y"}, pkgs...)...)
		out, err := cmd.CombinedOutput()
		log.Write(out)
		if err != nil {
			log.WriteString(fmt.Sprintf("dnf install failed: %s\n", err))
		}
	}
}

// --- WordPress Site Detection & Management ---

// SiteInfo describes a detected WordPress installation.
type SiteInfo struct {
	Domain      string            `json:"domain"`
	WebRoot     string            `json:"web_root"`
	Version     string            `json:"version"`
	DBName      string            `json:"db_name"`
	DBUser      string            `json:"db_user"`
	DBHost      string            `json:"db_host"`
	SiteURL     string            `json:"site_url"`
	AdminURL    string            `json:"admin_url"`
	Plugins     []PluginInfo      `json:"plugins"`
	Themes      []ThemeInfo       `json:"themes"`
	Health      SiteHealth        `json:"health"`
	Permissions PermissionsReport `json:"permissions"`
	UpdatedAt   time.Time         `json:"updated_at"`
}

// PluginInfo describes a WordPress plugin.
type PluginInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Status  string `json:"status"` // active, inactive, must-use
	Update  string `json:"update"` // available update version, "" if none
}

// ThemeInfo describes a WordPress theme.
type ThemeInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Status  string `json:"status"` // active, inactive
	Update  string `json:"update"`
}

// SiteHealth summarizes WordPress site health.
type SiteHealth struct {
	CoreUpdate    bool   `json:"core_update"`    // WP core update available
	PluginUpdates int    `json:"plugin_updates"` // number of plugin updates
	ThemeUpdates  int    `json:"theme_updates"`
	PHPVersion    string `json:"php_version"`
	Debug         bool   `json:"debug"`     // WP_DEBUG enabled
	SSL           bool   `json:"ssl"`       // FORCE_SSL_ADMIN is defined true (admin HTTPS forced), not certificate state
	FileEdit      bool   `json:"file_edit"` // DISALLOW_FILE_EDIT
}

// PermissionsReport shows file/directory permission status.
type PermissionsReport struct {
	WPConfig  string `json:"wp_config"` // e.g. "0644 www-data:www-data"
	WPContent string `json:"wp_content"`
	Uploads   string `json:"uploads"`
	Htaccess  string `json:"htaccess"`
	Owner     string `json:"owner"`    // detected owner user
	Writable  bool   `json:"writable"` // wp-content writable by PHP
}

// DetectSites scans domain web roots for WordPress installations.
// DetectSites quickly detects WordPress installations using only filesystem checks.
// Does NOT call wp-cli — returns instantly. Use EnrichSite for plugin/theme details.
func DetectSites(domains []DomainInfo) []SiteInfo {
	var sites []SiteInfo
	for _, d := range domains {
		if d.WebRoot == "" {
			continue
		}
		wpConfig, ok := siteConfigFile(d.WebRoot)
		if !ok {
			continue
		}
		site := SiteInfo{
			Domain:    d.Host,
			WebRoot:   d.WebRoot,
			AdminURL:  siteScheme(d.PlainHTTP) + d.Host + "/wp-admin/",
			SiteURL:   siteScheme(d.PlainHTTP) + d.Host,
			UpdatedAt: time.Now(),
		}

		// Fast: parse wp-config.php for DB info (file read only)
		site.DBName, site.DBUser, site.DBHost = parseWPConfig(wpConfig)

		// Fast: detect WP version from version.php (file read only)
		site.Version = detectWPVersion(d.WebRoot)

		// Fast: check health from wp-config (file read only)
		site.Health = checkWPHealth(wpConfig, d.WebRoot)

		// Fast: check permissions (stat only)
		site.Permissions = checkPermissions(d.WebRoot)

		// Fast: scan plugin dirs without wp-cli
		site.Plugins = scanPluginDirs(d.WebRoot)

		sites = append(sites, site)
	}
	return sites
}

// EnrichSite uses wp-cli to add detailed plugin/theme info for a single site.
// This is slow (~2-3s per site) so should be called on-demand, not during list.
func EnrichSite(site *SiteInfo) {
	if !hasWPCLI() {
		return
	}
	site.Plugins = listPlugins(site.WebRoot)
	site.Themes = listThemes(site.WebRoot)
	site.Health.PluginUpdates = countUpdates(site.Plugins)
	site.Health.ThemeUpdates = countUpdates2(site.Themes)
	site.UpdatedAt = time.Now()
}

// DomainInfo is a minimal domain descriptor for WordPress detection.
type DomainInfo struct {
	Host      string
	WebRoot   string
	PlainHTTP bool // SSL is off for the domain
}

func siteScheme(plainHTTP bool) string {
	if plainHTTP {
		return "http://"
	}
	return "https://"
}

// IsWordPress checks if the given web root contains a WordPress installation.
func IsWordPress(webRoot string) bool {
	_, ok := siteConfigFile(webRoot)
	return ok
}

// parseWPConfig extracts DB_NAME, DB_USER, DB_HOST from wp-config.php.
func parseWPConfig(path string) (dbName, dbUser, dbHost string) {
	data, err := osReadFileFn(path)
	if err != nil {
		return
	}
	content := stripPHPComments(string(data))
	// PHP accepts either quote on the constant name and on the value.
	re := regexp.MustCompile(`define\s*\(\s*(?:'(DB_NAME|DB_USER|DB_HOST)'|"(DB_NAME|DB_USER|DB_HOST)")\s*,\s*(?:'([^']*)'|"([^"]*)")\s*\)`)
	values := make(map[string]string, 3)
	for _, m := range re.FindAllStringSubmatch(content, -1) {
		// Exactly one group of each pair participates in a match.
		key, val := m[1]+m[2], m[3]+m[4]
		if _, seen := values[key]; !seen { // PHP keeps the first define
			values[key] = val
		}
	}
	return values["DB_NAME"], values["DB_USER"], values["DB_HOST"]
}

// detectWPVersion reads $wp_version from wp-includes/version.php.
func detectWPVersion(webRoot string) string {
	data, err := osReadFileFn(filepath.Join(webRoot, "wp-includes", "version.php"))
	if err != nil {
		return "unknown"
	}
	re := regexp.MustCompile(`\$wp_version\s*=\s*'([^']+)'`)
	m := re.FindStringSubmatch(string(data))
	if len(m) >= 2 {
		return m[1]
	}
	return "unknown"
}

// forceSSLAdminOn reports whether wp-config.php forces HTTPS for wp-admin.
func forceSSLAdminOn(wpConfig string) bool { return containsDefineTrue(wpConfig, "FORCE_SSL_ADMIN") }

// checkWPHealth reads wp-config.php for health indicators.
func checkWPHealth(wpConfigPath, webRoot string) SiteHealth {
	data, _ := osReadFileFn(wpConfigPath)
	content := string(data)
	h := SiteHealth{}
	h.Debug = containsDefineTrue(content, "WP_DEBUG")
	// A substring match was true for define('FORCE_SSL_ADMIN', false) and for
	// a commented-out line, and the badge read as "this site has SSL" (#156).
	h.SSL = forceSSLAdminOn(content)
	h.FileEdit = containsDefineTrue(content, "DISALLOW_FILE_EDIT")
	return h
}

// checkPermissions reports file ownership and permission status.
func checkPermissions(webRoot string) PermissionsReport {
	r := PermissionsReport{}
	r.WPConfig = permString(wpConfigFile(webRoot))
	r.WPContent = permString(filepath.Join(webRoot, "wp-content"))
	r.Uploads = permString(filepath.Join(webRoot, "wp-content", "uploads"))
	r.Htaccess = permString(filepath.Join(webRoot, ".htaccess"))

	// Check owner (Linux only)
	if runtimeGOOS != "windows" {
		out, err := execCommandFn("stat", "-c", "%U:%G", webRoot).Output()
		if err == nil {
			r.Owner = strings.TrimSpace(string(out))
		}
	}

	r.Writable = phpCanWrite(filepath.Join(webRoot, "wp-content"))
	return r
}

// phpIdentityFn is the account PHP workers run as: the web account for a root
// UWAS (phpmanager's fpmPoolUser rule), UWAS's own (nil) otherwise.
// Overridable in tests.
var phpIdentityFn = func() (*runIdentity, error) {
	if os.Geteuid() != 0 {
		return nil, nil
	}
	return webAccountIdentity()
}

// phpCanWrite reports whether PHP can create files in dir. A test write by UWAS
// answers that only when PHP runs as UWAS: a root UWAS writes anywhere, so a
// wp-content the web account cannot write was reported writable and the
// dashboard's hint pointed away from the cause of failing uploads and plugin
// installs (F68600). For a root UWAS the web account's access is read from the
// directory's owner and mode instead, and nothing is written.
func phpCanWrite(dir string) bool {
	id, err := phpIdentityFn()
	if err != nil {
		return false
	}
	if id == nil {
		testFile := filepath.Join(dir, ".uwas-write-test")
		if err := osWriteFileFn(testFile, []byte("test"), 0644); err != nil {
			return false
		}
		os.Remove(testFile)
		return true
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	uid, gid, ok := pathOwner(dir)
	if !ok {
		return false
	}
	need := os.FileMode(0o003) // write + search for others
	switch {
	case id.uid == uid:
		need = 0o300
	case id.gid == gid:
		need = 0o030
	}
	return info.Mode().Perm()&need == need
}

func permString(path string) string {
	info, err := osStatFn(path)
	if err != nil {
		return "missing"
	}
	mode := info.Mode().Perm()
	// Get owner on Linux
	if runtimeGOOS != "windows" {
		out, err := execCommandFn("stat", "-c", "%U:%G", path).Output()
		if err == nil {
			return fmt.Sprintf("%04o %s", mode, strings.TrimSpace(string(out)))
		}
	}
	return fmt.Sprintf("%04o", mode)
}

// --- WP-CLI Integration ---

var wpCLIBinaryCandidates = []string{
	"wp",
	"/usr/local/bin/wp",
	"/usr/bin/wp",
	"/bin/wp",
	"/snap/bin/wp",
	"wp-cli",
	"/usr/local/bin/wp-cli",
	"/usr/bin/wp-cli",
	"/bin/wp-cli",
}

// ErrWPCLIMissing reports that wp-cli is not installed. The dashboard shows the
// text as is, so it says how to fix that.
var ErrWPCLIMissing = errors.New("WP-CLI is not installed; install it from the Packages page")

func resolveWPCLIBinary() (string, error) {
	for _, candidate := range wpCLIBinaryCandidates {
		if bin, err := execLookPathFn(candidate); err == nil && bin != "" {
			return bin, nil
		}
	}
	return "", fmt.Errorf("wp-cli not found (tried PATH and common install paths)")
}

func bestEffortWPCLIBinary() string {
	if bin, err := resolveWPCLIBinary(); err == nil && bin != "" {
		return bin
	}
	// Preserve legacy behavior: let exec report the concrete failure.
	return "wp"
}

// hasWPCLI checks if wp-cli is installed.
func hasWPCLI() bool {
	_, err := resolveWPCLIBinary()
	return err == nil
}

var errWPCLIMissing = errors.New("WP-CLI is not installed; install it on the Packages page")

// wpCLI runs a WP-CLI command in the given web root.
// It auto-detects the site URL from wp-config.php to avoid HTTP_HOST warnings.
func wpCLI(webRoot string, args ...string) (string, error) {
	return wpCLIStdin(webRoot, nil, args...)
}

// wpCLIStdin is wpCLI with stdin attached, for values (passwords) that must
// not appear on argv, where /proc/<pid>/cmdline exposes them to local users.
func wpCLIStdin(webRoot string, stdin io.Reader, args ...string) (string, error) {
	wpBin := bestEffortWPCLIBinary()
	allArgs := append([]string{"--path=" + webRoot, "--allow-root", "--no-color"}, args...)

	// Detect site URL to pass --url (avoids "Undefined array key HTTP_HOST" warning)
	if url := detectSiteURL(webRoot); url != "" {
		allArgs = append([]string{"--url=" + url}, allArgs...)
	}

	cmd := execCommandFn(wpBin, allArgs...)
	cmd.Dir = webRoot
	// wp-cli loads the site's plugins and themes in-process: no UWAS secrets (F9210).
	cmd.Env = childenv.Filtered()
	// ...and no root either: those are tenant-controlled PHP files (F43000).
	id, idErr := wpRunIdentityFn(webRoot)
	if idErr != nil {
		return "", idErr
	}
	if id != nil {
		applyRunIdentity(cmd, id)
		// Root's HOME is unreadable to the site account; give wp-cli a private
		// scratch cache it can write instead.
		if cacheDir, err := os.MkdirTemp("", "uwas-wpcli-*"); err == nil {
			defer os.RemoveAll(cacheDir)
			_ = os.Lchown(cacheDir, id.uid, id.gid)
			cmd.Env = append(cmd.Env, "HOME="+cacheDir, "WP_CLI_CACHE_DIR="+cacheDir)
		}
	}
	cmd.Stdin = stdin
	// Separate stdout from stderr — PHP deprecation warnings go to stderr
	// and corrupt JSON output if mixed via CombinedOutput.
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if errors.Is(err, exec.ErrNotFound) {
		return "", ErrWPCLIMissing
	}
	out := stdout.String()
	if errors.Is(err, exec.ErrNotFound) {
		return out, errWPCLIMissing
	}
	if err != nil {
		// Include stderr in error for better diagnostics
		errMsg := stderr.String()
		if errMsg != "" {
			// Filter out PHP deprecation noise, keep actual errors
			var realErrors []string
			for _, line := range strings.Split(errMsg, "\n") {
				line = strings.TrimSpace(line)
				if line == "" {
					continue
				}
				// Skip PHP deprecation/notice lines
				if strings.HasPrefix(line, "Deprecated:") || strings.HasPrefix(line, "Notice:") ||
					strings.HasPrefix(line, "Warning:") && strings.Contains(line, "PHP") {
					continue
				}
				realErrors = append(realErrors, line)
			}
			if len(realErrors) > 0 {
				err = fmt.Errorf("%w: %s", err, strings.Join(realErrors, "; "))
			}
		}
	}
	// If stdout is empty but stderr has content, return stderr for context
	if out == "" && stderr.Len() > 0 {
		out = stderr.String()
	}
	return out, err
}

// detectSiteURL finds the WordPress site URL for --url flag.
// Priority: 1) wp-config.php WP_HOME/WP_SITEURL 2) directory convention 3) empty
func detectSiteURL(webRoot string) string {
	// 1. Try reading site URL from wp-config.php
	configPath := wpConfigFile(webRoot)
	if data, err := osReadFileFn(configPath); err == nil {
		content := stripPHPComments(string(data))
		// Check for WP_HOME or WP_SITEURL define
		for _, constant := range []string{"WP_HOME", "WP_SITEURL"} {
			re := regexp.MustCompile(`define\s*\(\s*['"]` + constant + `['"]\s*,\s*(?:'([^']+)'|"([^"]+)")`)
			if m := re.FindStringSubmatch(content); len(m) > 2 {
				if m[1] != "" {
					return m[1]
				}
				return m[2]
			}
		}
	}

	// 2. Try parent directory name as domain (UWAS convention: /var/www/{domain}/public_html)
	parent := filepath.Base(filepath.Dir(webRoot))
	if parent != "" && parent != "." && parent != "/" && strings.Contains(parent, ".") {
		return "https://" + parent
	}
	// Fallback: directory name itself
	base := filepath.Base(webRoot)
	if strings.Contains(base, ".") {
		return "https://" + base
	}
	return ""
}

// extractJSON finds the first JSON array or object in a string that may
// contain PHP warnings/deprecation notices before the actual JSON, and drops
// anything printed after it: plugins such as Elementor write their own log
// lines to stdout under WP-CLI once the command's output is done, which made
// every parse fail with "invalid character after top-level value" (#129).
func extractJSON(s string) string {
	for i, c := range s {
		if c != '[' && c != '{' {
			continue
		}
		var v json.RawMessage
		if err := json.NewDecoder(strings.NewReader(s[i:])).Decode(&v); err == nil {
			return string(v)
		}
	}
	// No complete JSON value: return from the first bracket, so the caller's
	// parse error still describes what came back.
	for i, c := range s {
		if c == '[' || c == '{' {
			return s[i:]
		}
	}
	return s
}

// wpCLIUpdate is the update state in `wp plugin list` and `wp theme list`.
// "update" is not always a string: it is false for a must-use plugin, which
// every site UWAS installs has, and decoding that as a string failed the whole
// list. It also has words that are not an update ("version higher than
// expected"), which were counted and shown as one.
type wpCLIUpdate struct {
	Update        json.RawMessage `json:"update"`
	UpdateVersion string          `json:"update_version"`
}

// available returns the version to update to, "available" when WP-CLI does not
// name it, or "" when there is no update.
func (u wpCLIUpdate) available() string {
	if state, err := parseWPCLIStringField(u.Update); err != nil || state != "available" {
		return ""
	}
	if u.UpdateVersion != "" {
		return u.UpdateVersion
	}
	return "available"
}

// listPlugins uses WP-CLI to get plugin info.
func listPlugins(webRoot string) []PluginInfo {
	out, err := wpCLI(webRoot, "plugin", "list", "--format=json")
	if err != nil {
		return scanPluginDirs(webRoot) // fallback
	}
	out = extractJSON(out) // strip any PHP warnings before JSON
	var raw []struct {
		Name    string `json:"name"`
		Status  string `json:"status"`
		Version string `json:"version"`
		wpCLIUpdate
	}
	if json.Unmarshal([]byte(out), &raw) != nil {
		return scanPluginDirs(webRoot)
	}
	plugins := make([]PluginInfo, len(raw))
	for i, p := range raw {
		plugins[i] = PluginInfo{Name: p.Name, Version: p.Version, Status: p.Status, Update: p.available()}
	}
	return plugins
}

// listThemes uses WP-CLI to get theme info.
func listThemes(webRoot string) []ThemeInfo {
	out, err := wpCLI(webRoot, "theme", "list", "--format=json")
	if err != nil {
		return nil
	}
	out = extractJSON(out)
	var raw []struct {
		Name    string `json:"name"`
		Status  string `json:"status"`
		Version string `json:"version"`
		wpCLIUpdate
	}
	if json.Unmarshal([]byte(out), &raw) != nil {
		return nil
	}
	themes := make([]ThemeInfo, len(raw))
	for i, t := range raw {
		themes[i] = ThemeInfo{Name: t.Name, Version: t.Version, Status: t.Status, Update: t.available()}
	}
	return themes
}

// scanPluginDirs is a fallback when WP-CLI is not available.
func scanPluginDirs(webRoot string) []PluginInfo {
	pluginDir := filepath.Join(webRoot, "wp-content", "plugins")
	entries, err := osReadDirFn(pluginDir)
	if err != nil {
		return nil
	}
	var plugins []PluginInfo
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if name == "." || name == ".." {
			continue
		}
		p := PluginInfo{Name: name, Status: "unknown"}
		// Try to read version from plugin header
		mainFile := filepath.Join(pluginDir, name, name+".php")
		if data, err := osReadFileFn(mainFile); err == nil {
			p.Version = parsePluginVersion(string(data))
		}
		plugins = append(plugins, p)
	}
	return plugins
}

// pluginVersionRe is the pattern WordPress reads the Version header with
// (get_file_data): any comment style, not only "* Version:" (F73186).
var pluginVersionRe = regexp.MustCompile(`(?im)^(?:[ \t]*<\?php)?[ \t/*#@]*Version:(.*)$`)

func parsePluginVersion(content string) string {
	m := pluginVersionRe.FindStringSubmatch(content)
	if m == nil {
		return ""
	}
	v, _, _ := strings.Cut(m[1], "*/")
	return strings.TrimSpace(v)
}

func countUpdates(plugins []PluginInfo) int {
	n := 0
	for _, p := range plugins {
		if p.Update != "" && p.Update != "none" {
			n++
		}
	}
	return n
}

func countUpdates2(themes []ThemeInfo) int {
	n := 0
	for _, t := range themes {
		if t.Update != "" && t.Update != "none" {
			n++
		}
	}
	return n
}
