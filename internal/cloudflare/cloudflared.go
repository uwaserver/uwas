package cloudflare

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Test hook so unit tests can stub out exec.
var execCommandFn = exec.Command

// Where InstallCloudflared puts the apt key and source; tests move them.
var (
	cloudflaredKeyring = "/usr/share/keyrings/cloudflare-main.gpg"
	cloudflaredAptList = "/etc/apt/sources.list.d/cloudflared.list"
)

// CloudflaredInfo is what the dashboard renders for the "is it installed" badge.
type CloudflaredInfo struct {
	Installed bool   `json:"installed"`
	Path      string `json:"path,omitempty"`
	Version   string `json:"version,omitempty"`
}

// DetectCloudflared returns whether the cloudflared binary is on PATH and,
// if so, its version string (e.g. "2024.10.0").
func DetectCloudflared() CloudflaredInfo {
	path, err := exec.LookPath("cloudflared")
	if err != nil {
		return CloudflaredInfo{Installed: false}
	}
	info := CloudflaredInfo{Installed: true, Path: path}

	out, err := execCommandFn(path, "--version").CombinedOutput()
	if err == nil {
		// Output looks like: "cloudflared version 2024.10.0 (built 2024-10-09-1820 UTC)"
		parts := strings.Fields(strings.TrimSpace(string(out)))
		for i, p := range parts {
			if p == "version" && i+1 < len(parts) {
				info.Version = parts[i+1]
				break
			}
		}
	}
	return info
}

// InstallCloudflared installs the cloudflared binary using the system package
// manager (Linux only). Returns the post-install info.
func InstallCloudflared() (CloudflaredInfo, error) {
	if runtime.GOOS != "linux" {
		return CloudflaredInfo{}, fmt.Errorf("automatic install only supported on Linux (current: %s) — see https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/", runtime.GOOS)
	}

	run := func(step ...string) error {
		out, err := execCommandFn(step[0], step[1:]...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("%s failed: %w; output: %s", strings.Join(step, " "), err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	oldList, listErr := os.ReadFile(cloudflaredAptList)

	// Official Cloudflare apt repo (signed). An apt source whose key is missing
	// makes every apt-get update on the server fail, so the key comes first and
	// not through a pipe, which would hide a failed download (F73161).
	tmpKey := cloudflaredKeyring + ".uwas-new"
	err := run("sh", "-c", `mkdir -p `+filepath.Dir(cloudflaredKeyring)+` && curl -fsSL -o `+tmpKey+` https://pkg.cloudflare.com/cloudflare-main.gpg && mv -f `+tmpKey+` `+cloudflaredKeyring+` || { rm -f `+tmpKey+`; exit 1; }`)
	if err == nil {
		err = run("sh", "-c", `echo "deb [signed-by=`+cloudflaredKeyring+`] https://pkg.cloudflare.com/cloudflared $(lsb_release -cs 2>/dev/null || echo noble) main" | tee `+cloudflaredAptList+` >/dev/null`)
		if err == nil {
			// update also fails for unrelated sources; only the install decides.
			updateErr := run("apt-get", "update", "-y")
			if err = run("apt-get", "install", "-y", "cloudflared"); err != nil {
				err = errors.Join(updateErr, err)
			}
		}
		if err != nil {
			// Put the source back as it was: left behind, a source without a
			// release for this distribution breaks apt for everything else.
			if listErr == nil {
				err = errors.Join(err, os.WriteFile(cloudflaredAptList, oldList, 0o644))
			} else if os.IsNotExist(listErr) {
				if rmErr := os.Remove(cloudflaredAptList); rmErr != nil && !os.IsNotExist(rmErr) {
					err = errors.Join(err, rmErr)
				}
			}
		}
	}

	info := DetectCloudflared()
	if !info.Installed {
		if err != nil {
			return info, err
		}
		return info, errors.New("cloudflared install completed but binary still not on PATH")
	}
	return info, nil
}
