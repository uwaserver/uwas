// Package rlimit manages per-domain resource limits using Linux cgroups v2.
// On non-Linux platforms, all operations are no-ops.
package rlimit

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const cgroupBase = "/sys/fs/cgroup/uwas"

// Testable hooks can be overridden in tests.
var (
	osMkdirAllFn  = os.MkdirAll
	osWriteFileFn = os.WriteFile
	osReadFileFn  = os.ReadFile
	osRemoveFn    = os.Remove
	osStatFn      = os.Stat
	runtimeGOOS   = func() string { return runtime.GOOS }
)

// Limits defines resource constraints for a domain.
type Limits struct {
	// CPUPercent is the max CPU usage as a percentage (e.g. 50 = 50% of one core).
	// 0 means unlimited.
	CPUPercent int `yaml:"cpu_percent,omitempty" json:"cpu_percent,omitempty"`
	// MemoryMB is the max memory in megabytes. 0 means unlimited.
	MemoryMB int `yaml:"memory_mb,omitempty" json:"memory_mb,omitempty"`
	// PIDMax is the max number of processes. 0 means unlimited.
	PIDMax int `yaml:"pid_max,omitempty" json:"pid_max,omitempty"`
}

// Apply creates/updates a cgroup for the given domain with the specified limits.
// Returns the cgroup path so a process can be assigned to it. No-op on non-Linux.
func Apply(domain string, limits Limits) (cgroupPath string, err error) {
	if runtimeGOOS() != "linux" {
		return "", nil
	}

	// Reject unrepresentable kernel values before changing any cgroup files.
	const maxInt64 = int64(1<<63 - 1)
	if int64(limits.MemoryMB) > maxInt64/(1024*1024) {
		return "", fmt.Errorf("memory limit is too large")
	}

	if int64(limits.CPUPercent) > maxInt64/1000 {
		return "", fmt.Errorf("CPU limit is too large")
	}

	anyLimit := limits.CPUPercent > 0 || limits.MemoryMB > 0 || limits.PIDMax > 0
	path, err := domainCgroupPath(domain)
	if err != nil {
		return "", err
	}

	if !anyLimit {
		// Nothing is limited. A cgroup that was never created must not be
		// created now (worker starts call Apply on every boot); one that a
		// previous Apply created may still carry caps from limits that were
		// since lowered to 0 — "0 means unlimited" — so fall through and
		// lift them.
		if _, err := osStatFn(path); err != nil {
			if os.IsNotExist(err) {
				return "", nil
			}
			return "", fmt.Errorf("stat cgroup %s: %w", path, err)
		}
	} else {
		if err := osMkdirAllFn(cgroupBase, 0755); err != nil {
			return "", fmt.Errorf("create cgroup %s: %w", cgroupBase, err)
		}
		// A child cgroup only gets cpu.max / memory.max / pids.max if the parent
		// enables those controllers for its children. Without this the child is
		// created with nothing but cgroup.* and *.pressure files, and every write
		// below fails with EACCES — the limits silently do not exist.
		if err := enableControllers(cgroupBase, limits); err != nil {
			return "", err
		}

		if err := osMkdirAllFn(path, 0755); err != nil {
			return "", fmt.Errorf("create cgroup %s: %w", path, err)
		}
	}

	if limits.CPUPercent > 0 {
		quota := int64(limits.CPUPercent) * 1000
		val := fmt.Sprintf("%d 100000", quota)
		if err := osWriteFileFn(filepath.Join(path, "cpu.max"), []byte(val), 0644); err != nil {
			return path, fmt.Errorf("set cpu.max: %w", err)
		}
	} else if err := liftLimit(filepath.Join(path, "cpu.max"), "max 100000"); err != nil {
		return path, fmt.Errorf("set cpu.max: %w", err)
	}

	if limits.MemoryMB > 0 {
		val := strconv.FormatInt(int64(limits.MemoryMB)*1024*1024, 10)
		if err := osWriteFileFn(filepath.Join(path, "memory.max"), []byte(val), 0644); err != nil {
			return path, fmt.Errorf("set memory.max: %w", err)
		}
	} else if err := liftLimit(filepath.Join(path, "memory.max"), "max"); err != nil {
		return path, fmt.Errorf("set memory.max: %w", err)
	}

	if limits.PIDMax > 0 {
		val := strconv.Itoa(limits.PIDMax)
		if err := osWriteFileFn(filepath.Join(path, "pids.max"), []byte(val), 0644); err != nil {
			return path, fmt.Errorf("set pids.max: %w", err)
		}
	} else if err := liftLimit(filepath.Join(path, "pids.max"), "max"); err != nil {
		return path, fmt.Errorf("set pids.max: %w", err)
	}

	return path, nil
}

// liftLimit resets a cgroup limit file to its unlimited form when the file
// already exists from a previous Apply. A fresh cgroup has no limit files for
// controllers its limits never needed — creating one would require delegating
// that controller (enableControllers deliberately delegates only what the
// current limits need), so a missing file simply means there is nothing to
// lift.
func liftLimit(path, unlimited string) error {
	cur, err := osReadFileFn(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if strings.TrimSpace(string(cur)) == unlimited {
		return nil
	}
	return osWriteFileFn(path, []byte(unlimited), 0644)
}

// AssignPID moves a process into the domain's cgroup.
func AssignPID(cgroupPath string, pid int) error {
	if runtimeGOOS() != "linux" || cgroupPath == "" {
		return nil
	}
	procsFile := filepath.Join(cgroupPath, "cgroup.procs")
	return osWriteFileFn(procsFile, []byte(strconv.Itoa(pid)), 0644)
}

// Remove deletes the cgroup for a domain.
func Remove(domain string) error {
	if runtimeGOOS() != "linux" {
		return nil
	}
	path, err := domainCgroupPath(domain)
	if err != nil {
		return err
	}
	return osRemoveFn(path)
}

func domainCgroupPath(domain string) (string, error) {
	s := sanitizeDomain(domain)
	allDots := true
	for i := 0; i < len(s); i++ {
		if s[i] != '.' {
			allDots = false
			break
		}
	}
	if s == "" || allDots {
		return "", fmt.Errorf("invalid domain %q for cgroup", domain)
	}
	return filepath.Join(cgroupBase, s), nil
}

// sanitizeDomain converts a domain name to a safe cgroup directory name.
func sanitizeDomain(domain string) string {
	safe := make([]byte, 0, len(domain))
	for _, c := range []byte(domain) {
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '.' {
			safe = append(safe, c)
		} else if c >= 'A' && c <= 'Z' {
			safe = append(safe, c+32)
		} else {
			safe = append(safe, '_')
		}
	}
	return string(safe)
}

// controllersFor returns the cgroup v2 controllers the given limits need.
func controllersFor(limits Limits) []string {
	var out []string
	if limits.CPUPercent > 0 {
		out = append(out, "cpu")
	}
	if limits.MemoryMB > 0 {
		out = append(out, "memory")
	}
	if limits.PIDMax > 0 {
		out = append(out, "pids")
	}
	return out
}

// enableControllers delegates the controllers a domain needs to the children
// of base, writing only the ones that are not already enabled.
//
// The kernel refuses a controller that the base cgroup itself was not granted
// (its own parent must list it in cgroup.subtree_control). That is reported
// rather than silently producing a cgroup with no limit files in it.
func enableControllers(base string, limits Limits) error {
	need := controllersFor(limits)
	if len(need) == 0 {
		return nil
	}

	enabled := map[string]bool{}
	if data, err := osReadFileFn(filepath.Join(base, "cgroup.subtree_control")); err == nil {
		for _, c := range strings.Fields(string(data)) {
			enabled[c] = true
		}
	}

	var missing []string
	for _, c := range need {
		if !enabled[c] {
			missing = append(missing, "+"+c)
		}
	}
	if len(missing) == 0 {
		return nil
	}

	target := filepath.Join(base, "cgroup.subtree_control")
	if err := osWriteFileFn(target, []byte(strings.Join(missing, " ")), 0644); err != nil {
		return fmt.Errorf("enable cgroup controllers %s in %s: %w (is cgroup v2 mounted, and are these controllers delegated to %s?)",
			strings.Join(missing, " "), target, err, base)
	}
	return nil
}
