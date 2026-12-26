package siteuser

import (
	"net"
	"path/filepath"
	"slices"
	"strings"
)

// maxSSHDIncludeDepth is OpenSSH's own limit for nested Include files.
const maxSSHDIncludeDepth = 16

// SSHPorts returns the TCP ports that the sshd configuration at configPath
// makes sshd reachable on, its Include files (sshd_config.d) among them, sorted.
// Loopback-only addresses do not count. It returns nil when the file cannot be
// read; without a Port or ListenAddress line the answer is sshd's default, 22.
func SSHPorts(configPath string) []int {
	c := sshdListen{baseDir: filepath.Dir(configPath)}
	if !c.read(configPath, 0) {
		return nil
	}
	if len(c.ports) == 0 {
		c.ports = []int{22}
	}
	if len(c.addrs) == 0 {
		c.addrs = []string{""} // every address
	}
	var out []int
	for _, addr := range c.addrs {
		// host, IPv4:port, [IPv6]:port or a bare IPv6 address.
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			host, port = strings.Trim(addr, "[]"), ""
		}
		if ip := net.ParseIP(host); strings.EqualFold(host, "localhost") || ip != nil && ip.IsLoopback() {
			continue
		}
		if port == "" {
			out = append(out, c.ports...) // it listens on every Port
		} else if n, ok := sshdPort(port); ok {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

type sshdListen struct {
	baseDir string
	ports   []int
	addrs   []string
}

func (c *sshdListen) read(path string, depth int) bool {
	data, err := osReadFileFn(path)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		line, _, _ = strings.Cut(line, "#")
		// "Port 22", "Port=22" and "Port = 22" are all accepted by sshd.
		line = strings.Replace(line, "=", " ", 1)
		args := strings.Fields(strings.ReplaceAll(line, `"`, ""))
		if len(args) == 0 {
			continue
		}
		switch strings.ToLower(args[0]) {
		case "match":
			// Port and ListenAddress are refused from here to the file's end.
			return true
		case "port":
			if len(args) > 1 {
				if n, ok := sshdPort(args[1]); ok {
					c.ports = append(c.ports, n)
				}
			}
		case "listenaddress":
			if len(args) > 1 {
				c.addrs = append(c.addrs, args[1])
			}
		case "include":
			for _, pattern := range args[1:] {
				if !filepath.IsAbs(pattern) {
					pattern = filepath.Join(c.baseDir, pattern)
				}
				files, _ := filepath.Glob(pattern)
				for _, f := range files {
					if depth < maxSSHDIncludeDepth {
						c.read(f, depth+1)
					}
				}
			}
		}
	}
	return true
}

// sshdPort resolves a port number or service name.
func sshdPort(s string) (int, bool) {
	n, err := net.LookupPort("tcp", s)
	return n, err == nil && n > 0
}
