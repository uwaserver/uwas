package server

import (
	"testing"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/phpmanager"
)

// #127: at startup a php.pool: dedicated domain gets a worker of its own even
// when its stored fpm_address answers. Nothing UWAS starts is running yet, so
// an address that answers is a shared pool's; registering it kept the domain
// on the pool where its php.ini settings do not apply.
func TestAutoAssignPHPDedicatedSkipsReachableAddress(t *testing.T) {
	sock := listenUnix(t, "php8.4-fpm.sock")
	cfg := &config.Config{
		Global: config.GlobalConfig{LogLevel: "error", LogFormat: "text"},
		Domains: []config.Domain{
			{Host: "own.local", Type: "php", Root: t.TempDir(), PHP: config.PHPConfig{FPMAddress: "unix:" + sock, Pool: config.PHPPoolDedicated}},
			{Host: "shared.local", Type: "php", Root: t.TempDir(), PHP: config.PHPConfig{FPMAddress: "unix:" + sock}},
		},
	}
	s := newMinimalServer(cfg)
	s.phpMgr = phpmanager.New(s.logger)
	t.Cleanup(s.phpMgr.StopAll)
	s.phpMgr.SetInstallationsForTesting([]phpmanager.PHPInstall{{Version: "8.4.19", Binary: "/nonexistent/php-cgi8.4", SAPI: "cgi-fcgi"}})
	s.autoAssignPHP(s.phpMgr, cfg)

	got := map[string]phpmanager.DomainPHP{}
	for _, d := range s.phpMgr.GetDomainInstances() {
		got[d.Domain] = d
	}
	if own := got["own.local"]; own.ListenAddr == "unix:"+sock || !own.Dedicated || !own.DedicatedRequested {
		t.Errorf("dedicated domain: %+v, want a worker of its own", own)
	}
	if sh := got["shared.local"]; sh.ListenAddr != "unix:"+sock || sh.Dedicated {
		t.Errorf("control: shared domain %+v, want the existing socket", sh)
	}
}
