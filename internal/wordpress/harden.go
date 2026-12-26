// Security hardening for WordPress installations: WP_DEBUG / file
// edit / XML-RPC / SSL / auto-update / directory-listing / cron
// settings, applied via wp-config.php edits and helper files. Split
// out of installer.go per refactor.md A13.
package wordpress

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// --- Security Hardening ---

// SecurityStatus reports the current security state of a WordPress installation.
type SecurityStatus struct {
	XMLRPCDisabled     bool   `json:"xmlrpc_disabled"`
	FileEditDisabled   bool   `json:"file_edit_disabled"`
	DebugEnabled       bool   `json:"debug_enabled"`
	SSLForced          bool   `json:"ssl_forced"`
	AutoUpdatesCore    string `json:"auto_updates_core"` // "true", "false", "minor"
	AutoUpdatesPlugins bool   `json:"auto_updates_plugins"`
	AutoUpdatesThemes  bool   `json:"auto_updates_themes"`
	TablePrefix        string `json:"table_prefix"`
	PHPVersion         string `json:"php_version"`
	WPVersion          string `json:"wp_version"`
	DirectoryListing   bool   `json:"directory_listing_blocked"`
	WPCronDisabled     bool   `json:"wp_cron_disabled"`
}

// GetSecurityStatus checks the security configuration of a WordPress site.
func GetSecurityStatus(webRoot string) SecurityStatus {
	st := SecurityStatus{
		WPVersion: detectWPVersion(webRoot),
	}

	configPath := filepath.Join(webRoot, "wp-config.php")
	data, err := osReadFileFn(configPath)
	if err != nil {
		return st
	}
	content := string(data)

	st.FileEditDisabled = containsDefineTrue(content, "DISALLOW_FILE_EDIT")
	st.DebugEnabled = containsDefineTrue(content, "WP_DEBUG")
	st.SSLForced = containsDefineTrue(content, "FORCE_SSL_ADMIN")
	st.WPCronDisabled = containsDefineTrue(content, "DISABLE_WP_CRON")

	// Auto-updates
	if containsDefineTrue(content, "WP_AUTO_UPDATE_CORE") {
		st.AutoUpdatesCore = "true"
	} else if strings.Contains(content, "'WP_AUTO_UPDATE_CORE'") && strings.Contains(content, "'minor'") {
		st.AutoUpdatesCore = "minor"
	} else {
		st.AutoUpdatesCore = "default"
	}
	st.AutoUpdatesPlugins = strings.Contains(content, "auto_update_plugin") && strings.Contains(content, "__return_true")
	st.AutoUpdatesThemes = strings.Contains(content, "auto_update_theme") && strings.Contains(content, "__return_true")

	// Table prefix
	if re := regexp.MustCompile(`\$table_prefix\s*=\s*'([^']+)'`); re.MatchString(content) {
		st.TablePrefix = re.FindStringSubmatch(content)[1]
	}

	// PHP version via wp-cli (extract just the version number, skip warnings)
	if phpOut, err := wpCLI(webRoot, "eval", "echo PHP_VERSION;"); err == nil {
		phpOut = strings.TrimSpace(phpOut)
		// Output may contain "Deprecated: ..." lines before the version
		// and plugin log lines after it, even on the same line: echo adds no
		// newline, so "8.4.27PHP: [notice] ..." was shown whole (#129).
		if v := strings.TrimSpace(phpVersionRE.FindString(phpOut)); v != "" {
			st.PHPVersion = v
		}
	}

	// XML-RPC — check if blocked via mu-plugin or wp-config
	st.XMLRPCDisabled = checkXMLRPCDisabled(webRoot, content)

	// Directory listing — check .htaccess for Options -Indexes
	if htData, err := osReadFileFn(filepath.Join(webRoot, ".htaccess")); err == nil {
		st.DirectoryListing = noIndexesRe.Match(htData)
	}

	return st
}

// noIndexesRe matches an active "Options ... -Indexes" line in .htaccess.
var noIndexesRe = regexp.MustCompile(`(?mi)^[ \t]*Options[ \t](?:.*[ \t])?-Indexes\b`)

// phpStringOrCommentRe matches PHP string literals as well as comments, so that
// a "/*" or "//" inside a string (the salts often have one) starts no comment.
var phpStringOrCommentRe = regexp.MustCompile(`(?s)'(?:\\.|[^'\\])*'|"(?:\\.|[^"\\])*"|/\*.*?\*/|(?://|#)[^\n]*`)

// stripPHPComments removes the comments from PHP code. A define inside one is
// not code: counting it reported settings PHP never applies (F72994).
func stripPHPComments(content string) string {
	return phpStringOrCommentRe.ReplaceAllStringFunc(content, func(s string) string {
		if s[0] == '/' || s[0] == '#' {
			return ""
		}
		return s
	})
}

// containsDefineTrue reports whether constant is on for the site: wp-config.php
// defines it as true or 1 in live code, and no earlier define of it, which is
// the one PHP keeps, says otherwise.
func containsDefineTrue(content, constant string) bool {
	re := regexp.MustCompile(`(?i:\bdefine)\s*\(\s*['"]` + constant + `['"]\s*,\s*([^\s,)]*)`)
	m := re.FindStringSubmatch(stripPHPComments(content))
	return m != nil && (strings.EqualFold(m[1], "true") || strings.Trim(m[1], `'"`) == "1")
}

func checkXMLRPCDisabled(webRoot, wpConfig string) bool {
	// Check mu-plugin
	muPath := filepath.Join(webRoot, "wp-content", "mu-plugins", "uwas-security.php")
	if data, err := osReadFileFn(muPath); err == nil {
		if strings.Contains(string(data), "xmlrpc_enabled") {
			return true
		}
	}
	// Check wp-config for xmlrpc filter
	return strings.Contains(wpConfig, "xmlrpc_enabled")
}

// HardenOptions specifies which security features to enable/disable.
type HardenOptions struct {
	DisableXMLRPC   *bool `json:"disable_xmlrpc,omitempty"`
	DisableFileEdit *bool `json:"disable_file_edit,omitempty"`
	ForceSSLAdmin   *bool `json:"force_ssl_admin,omitempty"`
	DisableWPCron   *bool `json:"disable_wp_cron,omitempty"`
	BlockDirListing *bool `json:"block_dir_listing,omitempty"`
}

// Harden applies security hardening options to a WordPress installation.
func Harden(webRoot string, opts HardenOptions) (string, error) {
	var log strings.Builder

	// wp-config.php modifications
	configPath := filepath.Join(webRoot, "wp-config.php")
	data, err := osReadFileFn(configPath)
	if err != nil {
		return "", fmt.Errorf("read wp-config.php: %w", err)
	}
	content := string(data)
	changed := false

	if opts.DisableFileEdit != nil {
		var ok bool
		if content, ok = setWPConfigDefine(content, "DISALLOW_FILE_EDIT", *opts.DisableFileEdit); !ok {
			return log.String(), errNoWPSettingsRequire
		}
		if *opts.DisableFileEdit {
			log.WriteString("File editing disabled (DISALLOW_FILE_EDIT)\n")
		} else {
			log.WriteString("File editing enabled\n")
		}
		changed = true
	}

	if opts.ForceSSLAdmin != nil {
		var ok bool
		if content, ok = setWPConfigDefine(content, "FORCE_SSL_ADMIN", *opts.ForceSSLAdmin); !ok {
			return log.String(), errNoWPSettingsRequire
		}
		if *opts.ForceSSLAdmin {
			log.WriteString("SSL forced for admin (FORCE_SSL_ADMIN)\n")
		} else {
			log.WriteString("SSL admin enforcement removed\n")
		}
		changed = true
	}

	if opts.DisableWPCron != nil {
		var ok bool
		if content, ok = setWPConfigDefine(content, "DISABLE_WP_CRON", *opts.DisableWPCron); !ok {
			return log.String(), errNoWPSettingsRequire
		}
		if *opts.DisableWPCron {
			log.WriteString("WP-Cron disabled (use system cron instead)\n")
		} else {
			log.WriteString("WP-Cron enabled\n")
		}
		changed = true
	}

	if changed {
		if err := osWriteFileFn(configPath, []byte(content), 0600); err != nil {
			return log.String(), fmt.Errorf("write wp-config.php: %w", err)
		}
	}

	// XML-RPC via mu-plugin (cleaner than wp-config, survives updates)
	if opts.DisableXMLRPC != nil {
		muDir := filepath.Join(webRoot, "wp-content", "mu-plugins")
		// Root creates and removes files here, and MkdirAll and the final
		// open only guard the last component: a wp-content or mu-plugins
		// symlink the domain user planted would redirect them anywhere (F9200).
		if pathHasSymlink(webRoot, filepath.Join("wp-content", "mu-plugins")) {
			return log.String(), fmt.Errorf("wp-content/mu-plugins is under a symlink; refusing to write the XML-RPC mu-plugin")
		}
		osMkdirAllFn(muDir, 0755)
		// Checked again after the mkdir, the last point before the write or
		// remove: a link swapped in meanwhile would redirect root (F63600).
		if pathHasSymlink(webRoot, filepath.Join("wp-content", "mu-plugins")) {
			return log.String(), fmt.Errorf("wp-content/mu-plugins is under a symlink; refusing to touch the XML-RPC mu-plugin")
		}
		muPath := filepath.Join(muDir, "uwas-security.php")

		if *opts.DisableXMLRPC {
			muContent := `<?php
// UWAS Security: Disable XML-RPC (prevents brute-force and DDoS attacks)
add_filter('xmlrpc_enabled', '__return_false');
add_filter('xmlrpc_methods', '__return_empty_array');
// Remove XML-RPC discovery link from head
remove_action('wp_head', 'rsd_link');
`
			if err := osWriteFileFn(muPath, []byte(muContent), 0644); err != nil {
				return log.String(), fmt.Errorf("write mu-plugin: %w", err)
			}
			log.WriteString("XML-RPC disabled via mu-plugin\n")
		} else {
			os.Remove(muPath)
			log.WriteString("XML-RPC enabled (mu-plugin removed)\n")
		}
	}

	// Directory listing in .htaccess
	if opts.BlockDirListing != nil {
		htPath := filepath.Join(webRoot, ".htaccess")
		// Only a missing file starts empty. Any other read failure (symlink,
		// oversized, not regular) must not turn into rewriting the file from "".
		htData, err := osReadFileFn(htPath)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return log.String(), fmt.Errorf("read .htaccess: %w", err)
		}
		htContent := string(htData)

		if *opts.BlockDirListing {
			if !noIndexesRe.MatchString(htContent) {
				htContent = "Options -Indexes\n\n" + htContent
				if err := osWriteFileFn(htPath, []byte(htContent), 0644); err != nil {
					return log.String(), fmt.Errorf("write .htaccess: %w", err)
				}
				log.WriteString("Directory listing blocked (Options -Indexes)\n")
			}
		} else {
			htContent = strings.Replace(htContent, "Options -Indexes\n\n", "", 1)
			htContent = strings.Replace(htContent, "Options -Indexes\n", "", 1)
			if err := osWriteFileFn(htPath, []byte(htContent), 0644); err != nil {
				return log.String(), fmt.Errorf("write .htaccess: %w", err)
			}
			log.WriteString("Directory listing allowed\n")
		}
	}

	return log.String(), nil
}

// errNoWPSettingsRequire is returned by Harden when wp-config.php has no
// wp-settings.php require to insert a define before.
var errNoWPSettingsRequire = errors.New("wp-config.php: no require_once ABSPATH line to insert the define before")

// wpSettingsRequireRe matches both `require_once ABSPATH ...` and the older
// `require_once(ABSPATH ...)` form still found in long-lived wp-config.php files.
var wpSettingsRequireRe = regexp.MustCompile(`require_once\s*\(?\s*ABSPATH`)

// setWPConfigDefine replaces constant's define with value, inserted before the
// wp-settings.php require. It returns false (and content unchanged) when there
// is no such require to anchor on, so the old define is never stripped without
// a replacement.
func setWPConfigDefine(content, constant string, value bool) (string, bool) {
	loc := wpSettingsRequireRe.FindStringIndex(content)
	if loc == nil {
		return content, false
	}

	// Remove existing define for this constant. PHP accepts either quote style,
	// any case for true/false, and the numeric/string forms of both (1, '0').
	// PHP keeps the FIRST define of a constant, so one left behind above ours
	// would win: turning the option off left the site on, and turning it on over
	// a 0 was reported as done without any effect (F72993).
	re := regexp.MustCompile(`(?mi)^\s*define\s*\(\s*['"]` + constant + `['"]\s*,\s*(?:true|false|[01]|'[01]'|"[01]")\s*\)\s*;\s*\n?`)
	content = re.ReplaceAllString(content, "")

	// Insert new define before require_once ABSPATH
	val := "false"
	if value {
		val = "true"
	}
	define := fmt.Sprintf("define('%s', %s);\n", constant, val)

	loc = wpSettingsRequireRe.FindStringIndex(content)
	idx := loc[0]
	return content[:idx] + define + content[idx:], true
}

// phpVersionRE matches the PHP_VERSION a wp-cli eval echoes, e.g. 8.4.27 or
// 8.5.0RC1, at the start of a line.
var phpVersionRE = regexp.MustCompile(`(?m)^\s*\d+\.\d+\.\d+(?:-?(?:alpha|beta|RC|dev)\d*)?`)
