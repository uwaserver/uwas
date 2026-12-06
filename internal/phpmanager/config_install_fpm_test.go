package phpmanager

import "testing"

// #133: with domains attached to the system php-fpm, the PHP Config page edits
// the FPM php.ini, not the CGI one findInstall prefers.
func TestConfigInstallPrefersFPMWhenDomainsUseIt(t *testing.T) {
	m := New(testLogger())
	m.installations = []PHPInstall{
		{Version: "8.5.12", Binary: "/usr/bin/php-cgi8.5", SAPI: "cgi-fcgi", ConfigFile: "/etc/php/8.5/cgi/php.ini"},
		{Version: "8.5.12", Binary: "/usr/sbin/php-fpm8.5", SAPI: "fpm-fcgi", ConfigFile: "/etc/php/8.5/fpm/php.ini"},
	}
	// No domain on a socket and (in this test) no php8.5 socket: CGI stays.
	if p, sapi := m.ConfigTarget("8.5"); p != "/etc/php/8.5/cgi/php.ini" || sapi != "cgi-fcgi" {
		t.Fatalf("without FPM domains: %s %s", p, sapi)
	}
	m.domainMap["a.test"] = &domainInstance{domain: "a.test", version: "8.5.12", listenAddr: "unix:/run/php/php8.5-fpm.sock", configOverrides: map[string]string{}}
	if p, sapi := m.ConfigTarget("8.5"); p != "/etc/php/8.5/fpm/php.ini" || sapi != "fpm-fcgi" {
		t.Fatalf("with an FPM domain: %s %s, want the fpm php.ini", p, sapi)
	}
}
