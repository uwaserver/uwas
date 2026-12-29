package database

import (
	"context"
	"net"
	"strconv"
	"strings"
	"time"
)

// LocateSiteDatabase tells where a site whose configuration names dbHost (a
// WordPress DB_HOST) keeps its database: in the UWAS container returned, found
// by its published port as the WordPress installer does, or, when native is
// true, on this machine's own server. Neither means a server UWAS cannot reach.
// A database of the same name on the own server belongs to someone else (F73550).
func LocateSiteDatabase(dbHost string) (container DockerDBContainer, native bool) {
	host, port := splitDBHost(dbHost)
	if !isThisMachine(host) {
		return DockerDBContainer{}, false
	}
	n, err := strconv.Atoi(port)
	if err != nil { // no port, or a socket path
		return DockerDBContainer{}, true
	}
	containers, _ := ListDockerDBs()
	for _, c := range containers {
		if c.Port == n && c.Engine != EnginePostgreSQL {
			return c, false
		}
	}
	return DockerDBContainer{}, n == 3306 || n == ownServerPort()
}

// splitDBHost splits a DB_HOST as WordPress does: "host", "host:port",
// "host:/socket", and IPv6 addresses with or without brackets.
func splitDBHost(s string) (host, port string) {
	s = strings.TrimSpace(s)
	if net.ParseIP(s) != nil {
		return s, ""
	}
	if rest, ok := strings.CutPrefix(s, "["); ok {
		host, port, _ = strings.Cut(rest, "]")
		return host, strings.TrimPrefix(port, ":")
	}
	host, port, _ = strings.Cut(s, ":")
	return host, port
}

// isThisMachine reports whether host names this machine: a site may use any of
// its addresses, or a name for one of them (F73561).
func isThisMachine(host string) bool {
	if host == "" || strings.EqualFold(host, "localhost") {
		return true
	}
	addrs := []string{host}
	if net.ParseIP(host) == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		addrs, _ = net.DefaultResolver.LookupHost(ctx, host)
	}
	own, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		ip := net.ParseIP(a)
		if ip == nil {
			continue
		}
		if ip.IsLoopback() {
			return true
		}
		for _, o := range own {
			if n, ok := o.(*net.IPNet); ok && n.IP.Equal(ip) {
				return true
			}
		}
	}
	return false
}

// ownServerPort is the port of this machine's own database server, 0 when it
// does not answer (F73561).
func ownServerPort() int {
	out, err := runMySQLFn("SELECT @@port")
	if err != nil {
		return 0
	}
	for _, field := range strings.Fields(out) { // the column's name may come first
		if n, err := strconv.Atoi(field); err == nil {
			return n
		}
	}
	return 0
}
