package database

import (
	"errors"
	"net"
	"testing"
)

// F73561: a site that reaches this machine's own server by another address or
// port was taken for one whose database is out of reach.
func TestLocateSiteDatabaseKnowsThisMachine(t *testing.T) {
	old := runMySQLFn
	defer func() { runMySQLFn = old }()
	runMySQLFn = func(string) (string, error) { return "@@port\n3307\n", nil }

	own := ""
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && !n.IP.IsLoopback() && n.IP.To4() != nil {
			own = n.IP.String()
			break
		}
	}
	cases := map[string]bool{
		"": true, "localhost": true, "localhost:3306": true, "127.0.0.1": true,
		"localhost:/run/mysqld/mysqld.sock": true,
		"LOCALHOST":                         true,
		"::1":                               true, "[::1]:3306": true, "127.0.0.1:3307": true,
		"127.0.0.1:3399":     false, // a container that is gone
		"203.0.113.9":        false,
		"[2001:db8::1]:3306": false,
	}
	if own != "" {
		cases[own], cases[own+":3306"] = true, true
	}
	for host, want := range cases {
		if c, native := LocateSiteDatabase(host); native != want || c.Name != "" {
			t.Errorf("LocateSiteDatabase(%q) = %q, native %v; want native %v", host, c.Name, native, want)
		}
	}
	runMySQLFn = func(string) (string, error) { return "", errors.New("down") }
	if _, native := LocateSiteDatabase("127.0.0.1:3307"); native {
		t.Error("an unknown port was taken for the own server, which does not answer")
	}
}
