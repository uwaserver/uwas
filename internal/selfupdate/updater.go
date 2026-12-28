// Package selfupdate provides UWAS self-update functionality.
package selfupdate

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	repoOwner = "uwaserver"
	repoName  = "uwas"
)

// Testable hooks
var (
	githubAPIBase        = "https://api.github.com"
	isTrustedDownloadURL = func(u string) bool {
		return strings.HasPrefix(u, "https://github.com/") ||
			strings.HasPrefix(u, "https://objects.githubusercontent.com/")
	}
	httpClientFn       = func(timeout time.Duration) *http.Client { return &http.Client{Timeout: timeout} }
	osExecutableFn     = os.Executable
	osRenameFn         = os.Rename
	osRemoveFn         = os.Remove
	osChmodFn          = os.Chmod
	evalSymlinksFn     = filepath.EvalSymlinks
	osCreateTempFn     = os.CreateTemp
	runtimeGOOS        = runtime.GOOS
	runtimeGOARCH      = runtime.GOARCH
	systemctlRestartFn = func() ([]byte, error) {
		return exec.Command("systemctl", "--no-block", "restart", "uwas").CombinedOutput()
	}
	syscallExecFn = syscall.Exec

	// CheckUpdateFn is the function used to check for updates.
	// Override in tests to avoid real GitHub API calls.
	CheckUpdateFn = CheckUpdate

	// UpdateFn is the function used to perform the update.
	// Override in tests to avoid real downloads.
	UpdateFn = Update
)

// ReleaseInfo contains version information.
type ReleaseInfo struct {
	CurrentVersion string `json:"current_version"`
	LatestVersion  string `json:"latest_version"`
	UpdateAvail    bool   `json:"update_available"`
	ReleaseURL     string `json:"release_url,omitempty"`
	PublishedAt    string `json:"published_at,omitempty"`
	ReleaseNotes   string `json:"release_notes,omitempty"`
	DownloadURL    string `json:"download_url,omitempty"`
}

// CheckUpdate checks GitHub for a newer release.
// Tries /releases/latest first, falls back to /releases (for pre-releases).
func CheckUpdate(currentVersion string) (*ReleaseInfo, error) {
	client := httpClientFn(10 * time.Second)

	type ghRelease struct {
		TagName     string `json:"tag_name"`
		HTMLURL     string `json:"html_url"`
		Body        string `json:"body"`
		PublishedAt string `json:"published_at"`
		Assets      []struct {
			Name               string `json:"name"`
			BrowserDownloadURL string `json:"browser_download_url"`
		} `json:"assets"`
	}

	var release ghRelease

	// Try /releases/latest first (non-prerelease)
	url := fmt.Sprintf("%s/repos/%s/%s/releases/latest", githubAPIBase, repoOwner, repoName)
	resp, err := client.Get(url)
	if err != nil {
		return nil, fmt.Errorf("check update: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == 200 {
		if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&release); err != nil {
			return nil, fmt.Errorf("parse release: %w", err)
		}
	} else if resp.StatusCode != http.StatusNotFound {
		// Only a 404 means "no full release yet". Falling back on a rate limit or
		// an outage offered a pre-release as the update (F73370).
		var ghErr struct {
			Message string `json:"message"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&ghErr)
		if ghErr.Message != "" {
			return nil, fmt.Errorf("GitHub API returned %d: %s", resp.StatusCode, ghErr.Message)
		}
		return nil, fmt.Errorf("GitHub API returned %d", resp.StatusCode)
	} else {
		// Fallback: get first release from /releases (includes pre-releases)
		url = fmt.Sprintf("%s/repos/%s/%s/releases?per_page=1", githubAPIBase, repoOwner, repoName)
		resp2, err := client.Get(url)
		if err != nil {
			return nil, fmt.Errorf("check update (fallback): %w", err)
		}
		defer resp2.Body.Close()

		if resp2.StatusCode != 200 {
			return nil, fmt.Errorf("GitHub API returned %d", resp2.StatusCode)
		}

		var releases []ghRelease
		if err := json.NewDecoder(io.LimitReader(resp2.Body, 8<<20)).Decode(&releases); err != nil {
			return nil, fmt.Errorf("parse releases: %w", err)
		}
		if len(releases) == 0 {
			return nil, fmt.Errorf("no releases found")
		}
		release = releases[0]
	}

	latest := strings.TrimPrefix(release.TagName, "v")
	current := strings.TrimPrefix(currentVersion, "v")

	info := &ReleaseInfo{
		CurrentVersion: current,
		LatestVersion:  latest,
		UpdateAvail:    current != "dev" && versionNewer(latest, current),
		ReleaseURL:     release.HTMLURL,
		PublishedAt:    release.PublishedAt,
		ReleaseNotes:   release.Body,
	}

	// Find matching asset for this platform. The name must match exactly: a
	// substring match gave linux/arm the published uwas-linux-arm64, which
	// Update installed in place of a runnable binary (F67300).
	wantName := fmt.Sprintf("uwas-%s-%s", runtimeGOOS, runtimeGOARCH)
	for _, asset := range release.Assets {
		if asset.Name == wantName || asset.Name == wantName+".exe" {
			info.DownloadURL = asset.BrowserDownloadURL
			break
		}
	}

	return info, nil
}

// versionNewer reports whether release latest is newer than the running
// current (both without the "v" prefix), by semver precedence. A plain
// inequality offered a host running a newer build (a pre-release, an
// unreleased patch, a `git describe` build such as 0.11.41-7-gabc) an
// "update" that downgraded it (F67301). Versions that do not parse keep the
// old any-difference rule.
func versionNewer(latest, current string) bool {
	lCore, lPre, lok := parseVersion(latest)
	cCore, cPre, cok := parseVersion(current)
	if !lok || !cok {
		return latest != current
	}
	for i := range lCore {
		if lCore[i] != cCore[i] {
			return lCore[i] > cCore[i]
		}
	}
	// `git describe` stamps N commits after a tag as <tag>-N-g<hash>: newer
	// than that tag, older than anything after it.
	if base, ok := strings.CutSuffix(cPre, describeSuffix(cPre)); ok && base != cPre {
		if lPre == base {
			return false
		}
		cPre = base
	}
	switch {
	case lPre == cPre:
		return false
	case lPre == "":
		return true // final release of the running pre-release
	case cPre == "":
		return false
	}
	return comparePrerelease(lPre, cPre) > 0
}

// parseVersion splits "1.2.3-rc.1+meta" into its numeric core and
// pre-release; ok is false when the core is not 1-3 dot-separated numbers.
func parseVersion(v string) (core [3]int, pre string, ok bool) {
	v, _, _ = strings.Cut(v, "+")
	v, pre, _ = strings.Cut(v, "-")
	parts := strings.Split(v, ".")
	if len(parts) > 3 {
		return core, "", false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || p == "" {
			return core, "", false
		}
		core[i] = n
	}
	return core, pre, true
}

// describeSuffix returns the "-N-g<hex>" (or bare "N-g<hex>") tail `git
// describe` appends to a pre-release field, or "".
func describeSuffix(pre string) string {
	fields := strings.Split(pre, "-")
	if len(fields) < 2 {
		return ""
	}
	n, hash := fields[len(fields)-2], fields[len(fields)-1]
	if _, err := strconv.Atoi(n); err != nil || len(hash) < 2 || hash[0] != 'g' {
		return ""
	}
	if _, err := strconv.ParseUint(hash[1:], 16, 64); err != nil {
		return ""
	}
	if len(fields) == 2 {
		return pre
	}
	return "-" + n + "-" + hash
}

// comparePrerelease orders two non-empty pre-release fields by semver rules.
func comparePrerelease(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) && i < len(bs); i++ {
		an, aErr := strconv.Atoi(as[i])
		bn, bErr := strconv.Atoi(bs[i])
		switch {
		case aErr == nil && bErr == nil:
			if an != bn {
				if an > bn {
					return 1
				}
				return -1
			}
		case aErr == nil:
			return -1
		case bErr == nil:
			return 1
		default:
			if c := strings.Compare(as[i], bs[i]); c != 0 {
				return c
			}
		}
	}
	return len(as) - len(bs)
}

// Update downloads and replaces the current binary.
func Update(downloadURL string) error {
	if downloadURL == "" {
		return fmt.Errorf("no download URL for %s/%s", runtimeGOOS, runtimeGOARCH)
	}
	// Only allow downloads from trusted GitHub domains.
	if !isTrustedDownloadURL(downloadURL) {
		return fmt.Errorf("untrusted download URL: %s", downloadURL)
	}

	// Resolve the target binary up front so the temp file can live in the SAME
	// directory — otherwise the final rename crosses filesystems (e.g. /tmp →
	// /usr/local/bin) and fails with EXDEV, breaking every update.
	exe, err := runningExecutable()
	if err != nil {
		return fmt.Errorf("find executable: %w", err)
	}
	exe, err = evalSymlinksFn(exe)
	if err != nil {
		return fmt.Errorf("resolve executable: %w", err)
	}

	// Download to temp file
	client := httpClientFn(5 * time.Minute)
	resp, err := client.Get(downloadURL)
	if err != nil {
		return fmt.Errorf("download: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		// Without this, a 404/500 HTML/JSON error page would be written over the
		// running binary (the optional checksum is the only other guard).
		return fmt.Errorf("download returned HTTP %d", resp.StatusCode)
	}

	tmp, err := osCreateTempFn(filepath.Dir(exe), "uwas-update-*")
	if err != nil {
		return fmt.Errorf("create temp: %w", err)
	}
	defer osRemoveFn(tmp.Name())

	if _, err := io.Copy(tmp, resp.Body); err != nil {
		tmp.Close()
		return fmt.Errorf("write: %w", err)
	}
	tmp.Close()

	// Verify against the release SHA256SUMS file. The release pipeline publishes
	// a single `SHA256SUMS` (coreutils `sha256sum` output: "<hex>  <name>" per
	// line), not a per-asset `<name>.sha256` — fetching the latter always 404'd,
	// so verification was silently skipped and every self-update went unchecked.
	// Older releases without SHA256SUMS are still allowed (backward compatible),
	// but when it is present we fail closed on any error or mismatch.
	if idx := strings.LastIndex(downloadURL, "/"); idx >= 0 {
		sumsURL := downloadURL[:idx+1] + "SHA256SUMS"
		assetName := downloadURL[idx+1:]
		if isTrustedDownloadURL(sumsURL) {
			shaResp, err := httpClientFn(30 * time.Second).Get(sumsURL)
			if err != nil {
				return fmt.Errorf("fetch checksums: %w", err)
			}
			defer shaResp.Body.Close()
			switch {
			case shaResp.StatusCode == 200:
				sumsData, readErr := io.ReadAll(io.LimitReader(shaResp.Body, 1<<16))
				if readErr != nil {
					return fmt.Errorf("read checksums: %w", readErr)
				}
				expected := checksumForAsset(string(sumsData), assetName)
				if expected == "" {
					return fmt.Errorf("no checksum for %s in SHA256SUMS", assetName)
				}

				f, err := os.Open(tmp.Name())
				if err != nil {
					return fmt.Errorf("open downloaded binary for checksum: %w", err)
				}
				h := sha256.New()
				if _, err := io.Copy(h, f); err != nil {
					f.Close()
					return fmt.Errorf("hash downloaded binary: %w", err)
				}
				f.Close()
				actual := hex.EncodeToString(h.Sum(nil))
				if !strings.EqualFold(expected, actual) {
					return fmt.Errorf("checksum mismatch: expected %s, got %s", expected, actual)
				}
			case shaResp.StatusCode == 404:
				// Older releases don't publish SHA256SUMS — allowed for
				// backward compatibility; verification is skipped.
			default:
				return fmt.Errorf("fetch checksums: unexpected status %d", shaResp.StatusCode)
			}
		}
	}

	// Make executable
	if err := osChmodFn(tmp.Name(), 0755); err != nil {
		return fmt.Errorf("chmod: %w", err)
	}

	// Replace current binary (exe was resolved above so the temp file shares its
	// directory and the rename below is a same-filesystem atomic swap).
	backup := exe + ".bak"
	osRemoveFn(backup)
	if err := osRenameFn(exe, backup); err != nil {
		return fmt.Errorf("backup current binary: %w", err)
	}

	if err := osRenameFn(tmp.Name(), exe); err != nil {
		// Restore backup. If that fails too, <exe> is gone: say so and where
		// the old binary is, not just the install error (F70701).
		if rerr := osRenameFn(backup, exe); rerr != nil {
			return fmt.Errorf("replace binary: %w; restoring %s from %s also failed: %v", err, exe, backup, rerr)
		}
		return fmt.Errorf("replace binary: %w", err)
	}

	osRemoveFn(backup)
	return nil
}

// checksumForAsset returns the hex SHA-256 for asset from coreutils sha256sum
// output ("<hex>  <name>" per line), or "" if the asset is not listed. It
// tolerates the "*" binary-mode marker and any path prefix on the name.
func checksumForAsset(sums, asset string) string {
	for _, line := range strings.Split(sums, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		if i := strings.LastIndex(name, "/"); i >= 0 {
			name = name[i+1:]
		}
		if name == asset {
			return fields[0]
		}
	}
	return ""
}

// runningExecutable returns the path of the running binary. Update moves it
// to <exe>.bak and removes that, so on Linux /proc/self/exe (and so
// os.Executable) then names the deleted backup: the restart re-exec got ""
// and a second Update failed to resolve it. Map it back to <exe>, where the
// new binary is installed (F70700).
func runningExecutable() (string, error) {
	exe, err := osExecutableFn()
	if err != nil {
		return "", err
	}
	if orig, ok := strings.CutSuffix(exe, ".bak"); ok {
		if _, err := os.Lstat(exe); errors.Is(err, os.ErrNotExist) {
			return orig, nil
		}
	}
	return exe, nil
}

// RestartSelf replaces the current process with a fresh exec of the same binary.
// On systemd it asks the manager to restart asynchronously. On bare metal it re-execs.
//
// beforeExec, when not nil, runs right before that re-exec, which ends this
// process without any shutdown: child processes in their own process groups
// would go on running, unknown to the new image (F73137). The function it
// returns undoes it if the exec fails.
func RestartSelf(beforeExec func() (undo func())) error {
	exe, err := runningExecutable()
	if err != nil {
		return fmt.Errorf("find executable: %w", err)
	}
	exe, _ = evalSymlinksFn(exe)

	var systemctlErr error
	if runtimeGOOS == "linux" {
		if out, err := systemctlRestartFn(); err == nil {
			_ = out
			return nil
		} else {
			systemctlErr = fmt.Errorf("systemctl --no-block restart uwas: %w: %s", err, strings.TrimSpace(string(out)))
		}
	}

	// Fallback: re-exec self with same args
	undo := func() {}
	if beforeExec != nil {
		undo = beforeExec()
	}
	if err := syscallExecFn(exe, os.Args, os.Environ()); err != nil {
		undo()
		if systemctlErr != nil {
			return fmt.Errorf("%v; fallback exec: %w", systemctlErr, err)
		}
		return err
	}
	return nil
}
