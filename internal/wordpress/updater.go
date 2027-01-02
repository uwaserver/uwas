// Updater, plugin/theme actions, and user management for WordPress
// sites. Split out of installer.go per refactor.md A13 so this file
// owns "things you do to an existing install" (update core, manage
// plugins/themes, change user passwords) while installer.go retains
// the "create a new install" path.
package wordpress

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// wpPluginSlugRe matches valid plugin slugs (directory name, optionally
// directory/file.php form). Anchored and must not start with "-" so a value
// can never be parsed by wp-cli as a flag.
var wpPluginSlugRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*(/[a-zA-Z0-9][a-zA-Z0-9._-]*)?$`)

// validPluginSlug guards user-supplied plugin identifiers against wp-cli
// argument injection (e.g. "foo --activate" or a leading-dash flag). wp-cli
// runs without a shell, so the only vector is flag injection via a value.
func validPluginSlug(plugin string) error {
	if plugin == "" {
		return fmt.Errorf("plugin is required")
	}
	if !wpPluginSlugRe.MatchString(plugin) {
		return fmt.Errorf("invalid plugin name")
	}
	return nil
}

// validWPUsername guards user-supplied wp-cli positional values (usernames)
// against flag injection. WordPress logins may contain spaces and a range of
// characters, so we only reject the dangerous shapes: empty, leading dash, and
// embedded control/quote characters.
func validWPUsername(username string) error {
	if username == "" {
		return fmt.Errorf("username is required")
	}
	if strings.HasPrefix(username, "-") {
		return fmt.Errorf("invalid username")
	}
	for _, r := range username {
		if r < 0x20 || r == '"' || r == '\'' || r == '`' {
			return fmt.Errorf("invalid username")
		}
	}
	return nil
}

// wpConfigFile is the wp-config.php the WordPress in webRoot loads: like
// wp-load.php it looks one directory up when webRoot has none, unless that is a
// WordPress of its own (F73559).
func wpConfigFile(webRoot string) string {
	inRoot := filepath.Join(webRoot, "wp-config.php")
	if _, err := osStatFn(inRoot); err == nil {
		return inRoot
	}
	parent := filepath.Dir(filepath.Clean(webRoot))
	above := filepath.Join(parent, "wp-config.php")
	if _, err := osStatFn(above); err != nil {
		return inRoot
	}
	if _, err := osStatFn(filepath.Join(parent, "wp-settings.php")); err == nil {
		return inRoot
	}
	return above
}

// siteConfigFile returns the wp-config.php of the WordPress in webRoot, and
// whether there is one. A file above the web root counts only when WordPress
// itself is in the web root (F73762).
func siteConfigFile(webRoot string) (string, bool) {
	path := wpConfigFile(webRoot)
	if _, err := osStatFn(path); err != nil {
		return path, false
	}
	if filepath.Dir(path) == filepath.Clean(webRoot) {
		return path, true
	}
	_, err := osStatFn(filepath.Join(webRoot, "wp-load.php"))
	return path, err == nil
}

// --- WP-CLI Actions ---

// UpdateCore updates WordPress core. Uses WP-CLI if available, otherwise
// downloads latest WordPress and overwrites core files (preserves wp-content).
func UpdateCore(webRoot string) (string, error) {
	if hasWPCLI() {
		out, err := wpCLI(webRoot, "core", "update")
		if err != nil {
			return out, err
		}
		// "core update" replaces the files only; the database keeps its old
		// version until this runs or someone opens wp-admin (F73356).
		dbArgs := []string{"core", "update-db"}
		// Without --network only the main site of a multisite is upgraded;
		// wp-cli refuses the flag on a single site (F73430).
		if cfg, err := osReadFileFn(wpConfigFile(webRoot)); err == nil && containsDefineTrue(string(cfg), "MULTISITE") {
			dbArgs = append(dbArgs, "--network")
		}
		dbOut, err := wpCLI(webRoot, dbArgs...)
		if err != nil {
			return out + dbOut, fmt.Errorf("the core files were updated, but the database was not: %w", err)
		}
		return out + dbOut, nil
	}

	// Fallback: download latest WP and overwrite core files
	var log strings.Builder
	log.WriteString("WP-CLI not found — using direct download method\n")

	// Download latest WordPress
	tarURL := "https://wordpress.org/latest.tar.gz"

	resp, err := httpGetFn(tarURL)
	if err != nil {
		return log.String(), fmt.Errorf("download failed: %w", err)
	}
	defer resp.Body.Close()
	// Without this, a 404/500 error page is written into the tarball and only
	// surfaces later as a misleading "extract failed".
	if resp.StatusCode != http.StatusOK {
		return log.String(), fmt.Errorf("download WordPress: HTTP %d", resp.StatusCode)
	}

	f, err := os.CreateTemp("", "wordpress-update-*.tar.gz")
	if err != nil {
		return log.String(), err
	}
	tarPath := f.Name()
	defer os.Remove(tarPath)
	// Same 100MB cap as the installer (F5000); one extra byte detects overflow.
	const maxWPDownload = 100 << 20
	written, copyErr := io.Copy(f, io.LimitReader(resp.Body, maxWPDownload+1))
	f.Close()
	if copyErr != nil {
		return log.String(), fmt.Errorf("download WordPress: %w", copyErr)
	}
	if written > maxWPDownload {
		return log.String(), fmt.Errorf("download WordPress: archive exceeds %d bytes", maxWPDownload)
	}
	log.WriteString("Downloaded latest WordPress\n")

	// Verify SHA1 checksum (wordpress.org publishes .sha1 and .md5; not .sha256)
	if expected := fetchWPChecksum(tarURL + ".sha1"); expected != "" {
		if actual := hashFileSHA1(tarPath); actual != "" {
			if expected != actual {
				return log.String(), fmt.Errorf("WordPress checksum mismatch: expected %s, got %s", expected, actual)
			}
			log.WriteString("  Checksum verified OK\n")
		}
	}
	// If checksum file unavailable, continue (best-effort)

	// Extract to temp dir
	tmpDir, _ := os.MkdirTemp("", "wp-update-*")
	defer osRemoveAllFn(tmpDir)

	cmd := execCommandFn("tar", "xzf", tarPath, "-C", tmpDir)
	if out, err := cmd.CombinedOutput(); err != nil {
		return log.String(), fmt.Errorf("extract failed: %s — %w", string(out), err)
	}

	wpDir := filepath.Join(tmpDir, "wordpress")

	// Copy core files (NOT wp-content, NOT wp-config.php, NOT .htaccess)
	skipDirs := map[string]bool{"wp-content": true}
	skipFiles := map[string]bool{"wp-config.php": true, ".htaccess": true, "wp-config-sample.php": true}

	// Every write goes through an os.Root on the docroot: the symlink check
	// below only sees the directory as it is now, and the tenant's own code can
	// replace a directory with a link before root writes into it (F58302). A
	// root-relative path that leaves the docroot is refused by the kernel-side
	// resolution instead.
	dstRoot, err := os.OpenRoot(webRoot)
	if err != nil {
		return log.String(), fmt.Errorf("open web root: %w", err)
	}
	defer dstRoot.Close()

	err = filepathWalkFn(wpDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(wpDir, path)
		if rel == "." {
			return nil
		}
		// Skip wp-content directory
		topDir := strings.SplitN(rel, string(filepath.Separator), 2)[0]
		if skipDirs[topDir] {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		// Skip protected files in root
		if !strings.Contains(rel, string(filepath.Separator)) && skipFiles[rel] {
			return nil
		}

		dst := filepath.Join(webRoot, rel)
		// Guard: verify the resolved path stays inside webRoot. Go's filepath.Join
		// does not cancel ".." components that span multiple path segments, so a
		// malicious tarball entry like "wordpress/../../etc/passwd" would otherwise
		// write outside webRoot.
		if safe, _ := filepath.Rel(webRoot, dst); safe == ".." || filepath.IsAbs(safe) {
			return fmt.Errorf("path traversal attempt detected: %s", dst)
		}
		// MkdirAll accepts an existing symlink-to-dir, and everything below it
		// would then be written through it (writeFileNoFollow only guards the
		// final component). The walk is top-down, so checking each directory
		// here covers every parent of every file.
		if fi, lerr := os.Lstat(dst); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to write through symlink: %s", dst)
		}
		if info.IsDir() {
			return dstRoot.MkdirAll(rel, 0755)
		}
		data, readErr := osReadFileFn(path)
		if readErr != nil {
			return readErr
		}
		return writeFileInRoot(dstRoot, rel, data, info.Mode().Perm())
	})

	if err != nil {
		return log.String(), fmt.Errorf("copy failed: %w", err)
	}

	// Fix ownership. The result used to be dropped, so a host where chown fails
	// (UWAS unprivileged, or no www-data account) reported a clean update while
	// the new core files kept the extracting user's ownership.
	if out, err := execCommandFn("chown", "-R", webOwner(), webRoot).CombinedOutput(); err != nil {
		log.WriteString(fmt.Sprintf("warning: chown -R %s failed: %v %s\n", webOwner(), err, strings.TrimSpace(string(out))))
		log.WriteString("WordPress core updated (wp-content preserved), but file ownership was not changed — fix it manually or run Fix Permissions as a privileged user\n")
		return log.String(), nil
	}
	_ = returnToSiteUser(webRoot, &log) // the log says so
	log.WriteString("WordPress core updated (wp-content preserved)\n")

	return log.String(), nil
}

// writeFileInRoot writes data to rel inside root, refusing a final-component
// symlink and anything that is not a regular file; the open never blocks on a
// FIFO planted at that name.
func writeFileInRoot(root *os.Root, rel string, data []byte, perm os.FileMode) error {
	f, err := root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|noFollowFlag|nonBlockFlag, perm)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s: not a regular file", rel)
	}
	if err := f.Truncate(0); err != nil {
		return err
	}
	_, err = f.Write(data)
	return err
}

// ReinstallWordPress re-downloads WordPress core files without touching
// wp-content, wp-config.php, or the database. Useful for fixing corrupted installs.
func ReinstallWordPress(webRoot string) (string, error) {
	if !hasWPCLI() {
		return UpdateCore(webRoot) // downloads and overwrites the core files
	}
	// Not `core update`: that does nothing on an up-to-date site, damaged or not
	// (F73138). Keep the installed version and language when they are readable.
	args := []string{"core", "download", "--force", "--skip-content"}
	if v := detectWPVersion(webRoot); wpReleaseRe.MatchString(v) {
		args = append(args, "--version="+v)
	}
	if data, err := osReadFileFn(filepath.Join(webRoot, "wp-includes", "version.php")); err == nil {
		if m := wpLocaleRe.FindSubmatch(data); m != nil {
			args = append(args, "--locale="+string(m[1]))
		}
	}
	return wpCLI(webRoot, args...)
}

var (
	wpReleaseRe = regexp.MustCompile(`^\d+\.\d+(\.\d+)?$`)
	wpLocaleRe  = regexp.MustCompile(`\$wp_local_package\s*=\s*'([A-Za-z0-9_]+)'`)
)

// UpdatePlugin updates a specific plugin.
func UpdatePlugin(webRoot, plugin string) (string, error) {
	if err := validPluginSlug(plugin); err != nil {
		return "", err
	}
	return wpCLI(webRoot, "plugin", "update", plugin)
}

// UpdateAllPlugins updates all plugins.
func UpdateAllPlugins(webRoot string) (string, error) {
	return wpCLI(webRoot, "plugin", "update", "--all")
}

// ActivatePlugin activates a plugin.
func ActivatePlugin(webRoot, plugin string) (string, error) {
	if err := validPluginSlug(plugin); err != nil {
		return "", err
	}
	return wpCLI(webRoot, "plugin", "activate", plugin)
}

// DeactivatePlugin deactivates a plugin.
func DeactivatePlugin(webRoot, plugin string) (string, error) {
	if err := validPluginSlug(plugin); err != nil {
		return "", err
	}
	return wpCLI(webRoot, "plugin", "deactivate", plugin)
}

// DeletePlugin deletes a plugin.
func DeletePlugin(webRoot, plugin string) (string, error) {
	if err := validPluginSlug(plugin); err != nil {
		return "", err
	}
	return wpCLI(webRoot, "plugin", "delete", plugin)
}

// pathHasSymlink reports whether any component of rel below root is a
// symlink, or cannot be inspected. chmod/chown/MkdirAll follow symlinks, so
// FixPermissions (running as root) must not touch a path the domain user has
// pointed elsewhere. A component that does not exist yet is safe.
func pathHasSymlink(root, rel string) bool {
	p := root
	for _, part := range strings.Split(filepath.Clean(rel), string(filepath.Separator)) {
		p = filepath.Join(p, part)
		fi, err := os.Lstat(p)
		if os.IsNotExist(err) {
			return false
		}
		if err != nil || fi.Mode()&os.ModeSymlink != 0 {
			return true
		}
	}
	return false
}

// FixPermissions sets correct WordPress file permissions.
func FixPermissions(webRoot string) (string, error) {
	var log strings.Builder
	// Every step used to log its "... set" line whether or not it worked, so a
	// host where chown/chmod fails (UWAS unprivileged, or no www-data account)
	// told the operator the permissions were fixed. Say what actually happened,
	// as setWordPressPermissions does for the installer.
	var failed int
	report := func(label, okMsg string, err error, out string) {
		if err != nil {
			failed++
			log.WriteString(fmt.Sprintf("warning: %s failed: %v %s\n", label, err, strings.TrimSpace(out)))
		} else if okMsg != "" {
			log.WriteString(okMsg + "\n")
		}
	}
	step := func(label, okMsg string, c *exec.Cmd) {
		out, err := c.CombinedOutput()
		report(label, okMsg, err, string(out))
	}
	// Directories: 755, files: 644. Done in Go through an os.Root rather than
	// `find -exec chmod`, which follows a symlink the tenant swaps in (F46001).
	// wp-config.php is left out, as in the installer: it is locked below and
	// must not be world-readable until then (F72952).
	report("chmod dirs 755 and files 644", "Directories set to 755\nFiles set to 644",
		normalizeTreeModes(webRoot, 0o755, 0o644, isWPConfigName), "")
	// wp-content writable
	if pathHasSymlink(webRoot, "wp-content") {
		log.WriteString("wp-content is a symlink — skipped chmod\n")
	} else {
		step("chmod -R 775 wp-content", "wp-content set to 775", execCommandFn("chmod", "-R", "775", filepath.Join(webRoot, "wp-content")))
	}
	// wp-config.php locked
	if pathHasSymlink(webRoot, "wp-config.php") {
		log.WriteString("wp-config.php is a symlink — skipped chmod\n")
	} else if filepath.Dir(wpConfigFile(webRoot)) != filepath.Clean(webRoot) {
		log.WriteString("wp-config.php is above the web root — left as it is\n")
	} else {
		step("chmod 600 wp-config.php", "wp-config.php set to 600", execCommandFn("chmod", "600", filepath.Join(webRoot, "wp-config.php")))
	}
	// Owner
	step("chown -R "+webOwner(), "Owner set to "+webOwner(), execCommandFn("chown", "-R", webOwner(), webRoot))

	// Ensure FS_METHOD is set in wp-config.php (prevents FTP prompt for plugin installs)
	wpConfig := filepath.Join(webRoot, "wp-config.php")
	if data, err := osReadFileFn(wpConfig); err == nil {
		content := string(data)
		// Both presence tests run against the ORIGINAL config. The first
		// replacement inserts FS_METHOD *and* WP_TEMP_DIR, so testing WP_TEMP_DIR
		// against the already-rewritten string saw it as present and skipped —
		// while the rewrite itself had added a second define beside the existing
		// one. A site that shipped WP_TEMP_DIR but not FS_METHOD then emitted
		// "Constant WP_TEMP_DIR already defined" on every request.
		hasFSMethod := strings.Contains(content, "FS_METHOD")
		hasWPTempDir := strings.Contains(content, "WP_TEMP_DIR")
		var snippet, added string
		switch {
		case !hasFSMethod && !hasWPTempDir:
			snippet = "define('FS_METHOD', 'direct');\ndefine('WP_TEMP_DIR', __DIR__ . '/.tmp');\n\n"
			added = "Added FS_METHOD=direct and WP_TEMP_DIR to wp-config.php"
		case !hasFSMethod:
			snippet = "define('FS_METHOD', 'direct');\n\n"
			added = "Added FS_METHOD=direct to wp-config.php"
		case !hasWPTempDir:
			snippet = "define('WP_TEMP_DIR', __DIR__ . '/.tmp');\n\n"
			added = "Added WP_TEMP_DIR to wp-config.php"
		}
		if added != "" {
			if idx := findWPSettingsRequire(content); idx >= 0 {
				content = content[:idx] + snippet + content[idx:]
				if werr := osWriteFileFn(wpConfig, []byte(content), 0600); werr != nil {
					failed++
					log.WriteString(fmt.Sprintf("warning: update wp-config.php failed: %v\n", werr))
				} else {
					log.WriteString(added + "\n")
				}
			}
		}
	}

	// Create directories WordPress needs for plugin/theme installs, uploads, and temp
	for _, sub := range []string{
		filepath.Join("wp-content", "upgrade"),
		filepath.Join("wp-content", "uploads"),
		".tmp",
	} {
		if pathHasSymlink(webRoot, sub) {
			log.WriteString(sub + " is under a symlink — skipped\n")
			continue
		}
		dir := filepath.Join(webRoot, sub)
		if mkErr := osMkdirAllFn(dir, 0775); mkErr != nil {
			failed++
			log.WriteString(fmt.Sprintf("warning: create %s failed: %v\n", sub, mkErr))
			continue
		}
		if c, done, cerr := chownDirToWebAccount(webRoot, sub); cerr != nil {
			failed++
			log.WriteString(fmt.Sprintf("warning: chown %s %s refused: %v\n", webOwner(), sub, cerr))
		} else {
			step("chown "+webOwner()+" "+sub, "", c)
			done()
		}
	}
	if returnToSiteUser(webRoot, &log) != nil {
		failed++
	}
	if failed == 0 {
		log.WriteString("upgrade, uploads, .tmp directories created\n")
	} else {
		log.WriteString(fmt.Sprintf("WARNING: %d permission step(s) failed — WordPress may be unable to install plugins, upload media, or update until ownership is fixed\n", failed))
	}

	return log.String(), nil
}

// SetDebugMode enables or disables WP_DEBUG, WP_DEBUG_LOG and WP_DEBUG_DISPLAY
// in wp-config.php. When enabled, PHP errors are written to wp-content/debug.log
// so white-page issues can be diagnosed.
func SetDebugMode(webRoot string, enable bool) error {
	configPath := filepath.Join(webRoot, "wp-config.php")
	data, err := osReadFileFn(configPath)
	if err != nil {
		return fmt.Errorf("read wp-config.php: %w", err)
	}

	content := string(data)

	// Remove existing debug defines
	// Name quotes and the boolean's case vary in real configs (FALSE,
	// "WP_DEBUG"); a define this misses survives and, being first, wins in PHP.
	// So do the numeric forms 1, '1', 0 and '0' (F72949). A custom WP_DEBUG_LOG
	// path is not a boolean and is left alone.
	re := regexp.MustCompile(`(?mi)^\s*define\s*\(\s*['"]WP_DEBUG(?:_LOG|_DISPLAY)?['"]\s*,\s*(?:true|false|[01]|'[01]'|"[01]")\s*\)\s*;\s*\n?`)
	content = re.ReplaceAllString(content, "")

	// Where the new defines go: -1 when neither landmark is there.
	insertAt := findWPSettingsRequire(content)
	if insertAt < 0 {
		insertAt = strings.Index(content, "/* That's all")
	}
	before := content
	if insertAt >= 0 {
		before = content[:insertAt]
	}
	settled, err := earlierDefine(before, "WP_DEBUG", enable)
	if err != nil {
		return err
	}

	if enable {
		debugDefine := "define('WP_DEBUG', true);\n"
		if settled {
			debugDefine = ""
		}
		logDefine := "define('WP_DEBUG_LOG', true);\n"
		// A second define next to the custom path has no effect but a PHP
		// "already defined" warning on every request (F73077).
		if customDebugLogRE.MatchString(stripPHPComments(content)) {
			logDefine = ""
		}
		debugBlock := debugDefine + logDefine + "define('WP_DEBUG_DISPLAY', true);\n\n"
		if insertAt >= 0 {
			content = content[:insertAt] + debugBlock + content[insertAt:]
		} else {
			content += "\n" + debugBlock
		}
	} else if insertAt >= 0 && !settled {
		content = content[:insertAt] + "define('WP_DEBUG', false);\n\n" + content[insertAt:]
	}

	return osWriteFileFn(configPath, []byte(content), 0600)
}

var customDebugLogRE = regexp.MustCompile(`(?mi)^\s*define\s*\(\s*['"]WP_DEBUG_LOG['"]`)

var wpSettingsRequireRE = regexp.MustCompile(`require_once\s*\(?\s*ABSPATH`)

// findWPSettingsRequire returns the byte index of `require_once ABSPATH` or
// legacy `require_once(ABSPATH` in wp-config.php, or -1 if absent (F72717).
func findWPSettingsRequire(content string) int {
	loc := wpSettingsRequireRE.FindStringIndex(content)
	if loc == nil {
		return -1
	}
	return loc[0]
}

// --- WordPress User Management ---

// WPUser represents a WordPress user.
type WPUser struct {
	ID         string `json:"id"`
	Login      string `json:"login"`
	Email      string `json:"email"`
	Role       string `json:"role"`
	Registered string `json:"registered,omitempty"`
}

func parseWPCLIStringField(raw json.RawMessage) (string, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return "", nil
	}

	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s, nil
	}

	var n json.Number
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&n); err == nil {
		return n.String(), nil
	}

	return "", fmt.Errorf("unsupported value: %s", string(raw))
}

func parseWPCLIRolesField(raw json.RawMessage) (string, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return "", nil
	}

	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s, nil
	}

	var arr []string
	if err := json.Unmarshal(raw, &arr); err == nil {
		return strings.Join(arr, ","), nil
	}

	return parseWPCLIStringField(raw)
}

// ListUsers returns all WordPress users via wp-cli.
func ListUsers(webRoot string) ([]WPUser, error) {
	out, err := wpCLI(webRoot, "user", "list", "--fields=ID,user_login,user_email,roles,user_registered", "--format=json")
	if errors.Is(err, ErrWPCLIMissing) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("wp user list: %w", err)
	}
	out = extractJSON(out)
	var raw []struct {
		ID             json.RawMessage `json:"ID"`
		UserLogin      string          `json:"user_login"`
		UserEmail      string          `json:"user_email"`
		Roles          json.RawMessage `json:"roles"`
		UserRegistered string          `json:"user_registered"`
	}
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		return nil, fmt.Errorf("parse user list: %w", err)
	}
	users := make([]WPUser, len(raw))
	for i, u := range raw {
		id, err := parseWPCLIStringField(u.ID)
		if err != nil {
			return nil, fmt.Errorf("parse user list: invalid ID: %w", err)
		}
		role, err := parseWPCLIRolesField(u.Roles)
		if err != nil {
			return nil, fmt.Errorf("parse user list: invalid roles: %w", err)
		}
		users[i] = WPUser{
			ID:         id,
			Login:      u.UserLogin,
			Email:      u.UserEmail,
			Role:       role,
			Registered: u.UserRegistered,
		}
	}
	return users, nil
}

// ChangeUserPassword changes a WordPress user's password.
func ChangeUserPassword(webRoot, username, newPassword string) error {
	if err := validWPUsername(username); err != nil {
		return err
	}
	// wp-cli reads --prompt values one line per field from stdin, so the
	// password stays off argv. A line break would end it early.
	if strings.ContainsAny(newPassword, "\r\n") {
		return fmt.Errorf("password must not contain line breaks")
	}
	_, err := wpCLIStdin(webRoot, strings.NewReader(newPassword+"\n"), "user", "update", username, "--prompt=user_pass")
	return err
}
