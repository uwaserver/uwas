package server

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/uwaserver/uwas/internal/apps"
	"github.com/uwaserver/uwas/internal/config"
	proxyhandler "github.com/uwaserver/uwas/internal/handler/proxy"
)

// resolveAppsUpstream translates an `apps://<name>` upstream address
// into the live 127.0.0.1:port the standalone apps supervisor has
// assigned to that app. For any other scheme (http://, https://,
// h2c://, grpc://, ...) the address is returned unchanged — the
// proxy pool consumes it directly.
//
// When the name doesn't resolve (no such app, or the app is currently
// stopped and ListenAddr returns ""), we fall back to a deterministic
// placeholder `http://127.0.0.1:0`. The connect attempt will fail
// fast with ECONNREFUSED and the existing proxy-error classifier
// renders a "no app running for <name>" diagnostic — much more
// informative than letting the operator's literal `apps://...` string
// hit url.Parse and 500 the request.
//
// Re-resolution: this runs at pool-build time (server boot + config
// reload). If a standalone app is started AFTER its proxy pool was
// built, the operator triggers re-resolution by saving the config
// (any reload will rebuild pools). A future improvement would be to
// register an apps.Manager hook that triggers proxy pool rebuild
// when a standalone app changes state, but config-reload covers the
// common cases.
func (s *Server) resolveAppsUpstream(addr string) string {
	// The validator accepts the scheme in any case (F73572).
	scheme, target, ok := strings.Cut(strings.TrimSpace(addr), "://")
	if !ok || !strings.EqualFold(scheme, "apps") {
		return addr
	}
	// Strip any trailing path/query — `apps://name/foo?bar=1` is a
	// future hook for path-specific routing, but today we only honor
	// the name part and the proxy preserves the incoming request URI.
	if i := strings.IndexAny(target, "/?#"); i >= 0 {
		target = target[:i]
	}
	name, requestedPort := splitAppsTarget(target)
	if name == "" || s.appsMgr == nil {
		return "http://127.0.0.1:0"
	}
	listen := s.appsMgr.ListenAddrForPort(name, requestedPort)
	if listen == "" {
		if s.logger != nil {
			s.logger.Warn("proxy upstream apps:// unresolved (app stopped or unregistered)",
				"name", name, "address", addr)
		}
		return "http://127.0.0.1:0"
	}
	return "http://" + listen
}

// locationUpstream is the base URL a location's proxy_pass forwards to, without
// a trailing slash. `apps://<name>[:port][/base]` is looked up on every request:
// a location has no pool to rebuild, so an app that restarts on another port is
// followed at once. It reports false when that app is not running (F73524).
func (s *Server) locationUpstream(proxyPass string) (string, bool) {
	scheme, target, ok := strings.Cut(strings.TrimSpace(proxyPass), "://")
	if !ok || !strings.EqualFold(scheme, "apps") {
		return proxyhandler.LocationTarget(proxyPass), true
	}
	base := ""
	if i := strings.IndexAny(target, "/?#"); i >= 0 {
		target, base = target[:i], target[i:]
	}
	name, port := splitAppsTarget(target)
	if name == "" || s.appsMgr == nil {
		return "", false
	}
	listen := s.appsMgr.ListenAddrForPort(name, port)
	if listen == "" {
		return "", false
	}
	return proxyhandler.LocationTarget("http://" + listen + base), true
}

func splitAppsTarget(target string) (string, int) {
	target = strings.TrimSpace(target)
	if target == "" {
		return "", 0
	}
	name := target
	port := 0
	if i := strings.LastIndex(target, ":"); i > 0 {
		candidate := strings.TrimSpace(target[i+1:])
		if parsed, err := strconv.Atoi(candidate); err == nil && parsed > 0 && parsed <= 65535 {
			name = target[:i]
			port = parsed
		}
	}
	return strings.TrimSpace(name), port
}

// startRegisteredApps launches every enabled app and then rebuilds the
// proxy pools that point at them.
//
// The rebuild is not optional. New() builds the pools while every app is
// still stopped, so ListenAddrForPort returns "" for each `apps://<name>`
// upstream and resolveAppsUpstream substitutes the http://127.0.0.1:0
// placeholder. StartAll() then launches the apps and assigns them real
// ports, but the pools already hold :0 and nothing re-resolves them —
// so every request to such a domain fails with ECONNREFUSED and the
// operator sees "502 Bad Gateway — upstream refused connection" for the
// entire process lifetime. The only escape was an unrelated config
// reload, which happens to call rebuildProxyPools.
//
// Start calls this before it opens the listeners, so that a site normally
// finds its app up. It waits no longer than appsStartWait: a docker app whose
// daemon hangs, or whose image has to be built or pulled, kept every site down
// for as long as that took (F73501). The start then goes on in the background
// and the pools follow when it is done; the returned channel is closed then.
func (s *Server) startRegisteredApps() <-chan struct{} {
	if s.appsMgr == nil {
		return nil
	}
	s.appsMgr.SetOnPortChange(s.resolveAppPools)
	if !s.appsToStart() {
		s.resolveAppPools()
		return nil
	}
	return s.startAppsBounded()
}

// startAppsBounded starts the apps in the background and waits for them, but no
// longer than appsStartWait. The returned channel is closed when all are done.
func (s *Server) startAppsBounded() <-chan struct{} {
	done := make(chan struct{})
	s.appStartsMu.Lock()
	s.appStarts = append(slices.DeleteFunc(s.appStarts, func(d <-chan struct{}) bool { return !inFlight(d) }), done)
	s.appStartsMu.Unlock()
	s.logger.SafeGo("apps.start", func() {
		defer close(done)
		s.appsMgr.StartAll()
		s.resolveAppPools()
	})
	wait := time.NewTimer(appsStartWait)
	defer wait.Stop()
	select {
	case <-done:
	case <-wait.C:
		s.logger.Warn("apps are still starting; serving the other sites meanwhile", "waited", appsStartWait)
		s.resolveAppPools() // the apps that are up are served now (F73523)
	}
	return done
}

// appsStartWait bounds how long the listeners wait for the apps; a variable so
// that tests can shorten it.
var appsStartWait = 15 * time.Second

// stopApps stops every app, including those a boot or a reload is still
// starting: an app whose start ends after the first StopAll would outlive the
// server and keep its port, as in F57000.
func (s *Server) stopApps() {
	s.appsMgr.StopAll()
	s.appStartsMu.Lock()
	starts := slices.Clone(s.appStarts)
	s.appStartsMu.Unlock()
	if !slices.ContainsFunc(starts, inFlight) {
		return
	}
	wait := time.NewTimer(appsStopWait)
	defer wait.Stop()
	for _, done := range starts {
		select {
		case <-done:
			continue
		case <-wait.C:
			s.logger.Warn("an app start did not end before the shutdown", "waited", appsStopWait)
		}
		break
	}
	s.appsMgr.StopAll()
}

// inFlight reports whether done is still open.
func inFlight(done <-chan struct{}) bool {
	select {
	case <-done:
		return false
	default:
		return true
	}
}

// appsStopWait bounds how long a shutdown waits for app starts in flight.
const appsStopWait = 10 * time.Second

// startAppsAndResolve starts every enabled app that is not running, if there is
// one, and rebuilds the proxy pools, which route to it only from then on. A
// reload calls it: one that an image build held up answered the panel's save
// only minutes later, or not at all (F73577).
func (s *Server) startAppsAndResolve() {
	if !s.appsToStart() {
		return
	}
	s.startAppsBounded()
}

func (s *Server) appsToStart() bool {
	return slices.ContainsFunc(s.appsMgr.Instances(), func(i apps.Instance) bool { return !i.Running && !i.Starting && !i.Disabled })
}

// resolveAppPools rebuilds the proxy pools from the live configuration.
func (s *Server) resolveAppPools() {
	s.domainApplyMu.Lock()
	defer s.domainApplyMu.Unlock()
	s.cfgMu().RLock()
	domains := append([]config.Domain(nil), s.config.Domains...)
	s.cfgMu().RUnlock()
	s.rebuildProxyPools(domains)
}
