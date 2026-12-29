package siteuser

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// systemdUnitDirs are systemd's unit directories, the ones that win first.
var systemdUnitDirs = []string{
	"/etc/systemd/system",
	"/run/systemd/system",
	"/run/systemd/generator",
	"/usr/local/lib/systemd/system",
	"/usr/lib/systemd/system",
	"/lib/systemd/system",
}

// SSHSocketPorts returns the TCP ports systemd listens on for sshd when its
// socket unit is enabled, sorted; nil when it is not. A socket-activated sshd
// (the default of Ubuntu since 22.10) does not open the ports sshd_config
// names, the unit's ListenStream lines count (F73593). Loopback-only addresses
// are left out.
func SSHSocketPorts() []int {
	var out []int
	for _, unit := range []string{"ssh.socket", "sshd.socket"} {
		if _, err := os.Lstat(filepath.Join(systemdUnitDirs[0], "sockets.target.wants", unit)); err != nil {
			continue
		}
		for _, addr := range socketListenStreams(unit) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				host, port = "", addr
			}
			if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
				continue
			}
			// A path or vsock address is no number.
			if n, ok := sshdPort(port); ok {
				out = append(out, n)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// socketListenStreams reads the unit file and its drop-ins the way systemd
// does: one file per name, drop-ins in the order of their names, and an empty
// value drops what was listed before it.
func socketListenStreams(unit string) []string {
	var files []string
	dropIns := map[string]string{}
	for _, dir := range systemdUnitDirs {
		if f := filepath.Join(dir, unit); len(files) == 0 {
			if _, err := os.Stat(f); err == nil {
				files = append(files, f)
			}
		}
		confs, _ := filepath.Glob(filepath.Join(dir, unit+".d", "*.conf"))
		for _, f := range confs {
			if name := filepath.Base(f); dropIns[name] == "" {
				dropIns[name] = f
			}
		}
	}
	names := make([]string, 0, len(dropIns))
	for name := range dropIns {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		files = append(files, dropIns[name])
	}

	var streams []string
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
			if !ok || strings.TrimSpace(key) != "ListenStream" {
				continue
			}
			if value = strings.TrimSpace(value); value == "" {
				streams = nil
			} else {
				streams = append(streams, value)
			}
		}
	}
	return streams
}
