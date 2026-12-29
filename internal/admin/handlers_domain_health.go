package admin

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/uwaserver/uwas/internal/auth"
	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/serverip"
)

// ============ Domain Debug ============

// debugRootFilesMax bounds the web-root listing the debug endpoint returns.
const debugRootFilesMax = 200

func (s *Server) handleDomainDebug(w http.ResponseWriter, r *http.Request) {
	host := r.PathValue("host")

	// Per-domain authorization: this endpoint discloses the domain's absolute
	// root path, PHP-FPM address/PID, and a web-root directory listing — same
	// scoping as the sibling health/raw endpoints, else a low-priv user could
	// map other tenants' filesystems for traversal/LFI follow-ups.
	if !s.requireDomainAccess(w, r, host, "domain.debug") {
		return
	}

	result := map[string]any{"host": host}

	// Config lookup
	s.configMu.RLock()
	var domainCfg *config.Domain
	for i := range s.config.Domains {
		if s.config.Domains[i].Host == host {
			// Copy under the lock: Delete splices s.config.Domains in place,
			// so a pointer into it can shift to the next domain's entry.
			d := s.config.Domains[i]
			domainCfg = &d
			break
		}
	}
	webRoot := s.config.Global.WebRoot
	s.configMu.RUnlock()

	if domainCfg == nil {
		result["error"] = "domain not found in config"
		result["configured"] = false
		jsonResponse(w, result)
		return
	}

	result["configured"] = true
	result["type"] = domainCfg.Type
	result["root"] = domainCfg.Root
	result["ssl_mode"] = domainCfg.SSL.Mode
	result["php_fpm_address"] = domainCfg.PHP.FPMAddress
	result["web_root_global"] = webRoot

	// Check if root directory exists
	if domainCfg.Root != "" {
		if info, err := os.Stat(domainCfg.Root); err != nil {
			result["root_exists"] = false
			result["root_error"] = err.Error()
		} else {
			result["root_exists"] = true
			result["root_is_dir"] = info.IsDir()
			// List files in root. The directory is tenant-controlled, so only
			// the first debugRootFilesMax names are read and returned (F14600).
			var files []string
			if f, oerr := os.Open(domainCfg.Root); oerr == nil {
				files, _ = f.Readdirnames(debugRootFilesMax + 1)
				f.Close()
			}
			sort.Strings(files)
			if len(files) > debugRootFilesMax {
				files = files[:debugRootFilesMax]
				result["root_files_truncated"] = true
			}
			result["root_files"] = files
		}
	} else {
		result["root_exists"] = false
		result["root_error"] = "root is empty"
	}

	// Config match check
	result["in_config"] = true

	// PHP status
	if domainCfg.Type == "php" && s.phpMgr != nil {
		instances := s.phpMgr.GetDomainInstances()
		for _, inst := range instances {
			if inst.Domain == host {
				result["php_assigned"] = true
				result["php_version"] = inst.Version
				result["php_listen"] = inst.ListenAddr
				result["php_running"] = inst.Running
				result["php_pid"] = inst.PID
				break
			}
		}
		if result["php_assigned"] == nil {
			result["php_assigned"] = false
		}
	}

	// SSL/cert status
	if s.tlsMgr != nil {
		if certInfo := s.tlsMgr.CertStatus(host); certInfo != nil {
			result["cert_active"] = true
			result["cert_issuer"] = certInfo.Issuer
			result["cert_days_left"] = certInfo.DaysLeft
		} else {
			result["cert_active"] = false
		}
	} else {
		result["cert_active"] = false
	}

	jsonResponse(w, result)
}

// ============ Domain Health ============

func (s *Server) handleDomainHealth(w http.ResponseWriter, r *http.Request) {
	type healthTarget struct {
		Host       string
		ParentHost string
		Kind       string
		Domain     config.Domain
	}

	authMgr := s.getAuthMgr()
	mayList := func(string) bool { return true }
	if authMgr != nil {
		if user, ok := auth.UserFromContext(r.Context()); ok && user.Role != auth.RoleAdmin {
			mayList = func(host string) bool { return authMgr.CanManageDomain(user, host) }
		}
	}
	s.configMu.RLock()

	targets := make([]healthTarget, 0, len(s.config.Domains))
	seen := make(map[string]struct{})
	for _, d := range s.config.Domains {
		parentHost := normalizeDomainHostname(d.Host)
		if parentHost == "" {
			continue
		}
		if !mayList(parentHost) {
			continue
		}
		for _, host := range domainHostnames(d) {
			if _, ok := seen[host]; ok {
				continue
			}
			kind := "primary"
			if host != parentHost {
				kind = "alias"
			}
			seen[host] = struct{}{}
			target := d
			target.Host = host
			targets = append(targets, healthTarget{
				Host:       host,
				ParentHost: parentHost,
				Kind:       kind,
				Domain:     target,
			})
		}
	}
	httpListen, httpsListen := s.config.Global.HTTPListen, s.config.Global.HTTPSListen
	s.configMu.RUnlock()

	type healthResult struct {
		Host       string `json:"host"`
		ParentHost string `json:"parent_host,omitempty"`
		Kind       string `json:"kind,omitempty"` // "primary" or "alias"
		Target     string `json:"target,omitempty"`
		Status     string `json:"status"` // "up", "down", "error"
		Code       int    `json:"code"`
		Ms         int64  `json:"ms"`
		Error      string `json:"error,omitempty"`
		// Note says how the result was obtained when it was not by name,
		// e.g. on the local listener because the name resolves to loopback.
		Note string `json:"note,omitempty"`
	}

	results := make([]healthResult, len(targets))
	localClient := localListenerClient(httpListen, httpsListen)
	client := &http.Client{
		Timeout: 5 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
		// SafeDialControl blocks connects to loopback/link-local/private/metadata
		// IPs at dial time — without it this admin endpoint is a semi-blind
		// internal scanner (a domain whose Host is 169.254.169.254 etc.), unlike
		// the background monitor which already guards this.
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: (&net.Dialer{
				Timeout: 5 * time.Second,
				Control: config.SafeDialControl,
			}).DialContext,
		},
	}

	// Domains backed by an apps:// upstream are probed at the loopback
	// address the supervisor assigned them, which the guarded client above
	// is built to refuse. That address is not attacker-influenced: it is
	// always 127.0.0.1 on a port this process allocated or verified the app
	// exposes, so it gets its own client with a plain dialer.
	internalClient := &http.Client{
		Timeout: 5 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: (&net.Dialer{
				Timeout: 5 * time.Second,
			}).DialContext,
		},
	}

	var wg sync.WaitGroup
	for i, target := range targets {
		wg.Add(1)
		go func(idx int, target healthTarget) {
			defer wg.Done()
			dom := target.Domain
			hr := healthResult{
				Host:       target.Host,
				ParentHost: target.ParentHost,
				Kind:       target.Kind,
			}
			url, appErr, internal := s.domainHealthURL(dom)
			hr.Target = url
			if appErr != "" {
				hr.Status = "down"
				hr.Error = appErr
				results[idx] = hr
				return
			}

			probe := client
			if internal {
				// Address came from the apps supervisor, not from the
				// domain's Host field — the SSRF guard below would reject
				// its own loopback target and report every app-backed
				// domain as down.
				probe = internalClient
			} else if err := config.IsWebhookURLSafe(url); err != nil {
				// The guard keeps this probe from dialing internal or
				// metadata addresses by name. A hosted site whose name
				// resolves to this machine (an /etc/hosts entry for a .local
				// site) or not at all was then reported down while it
				// served traffic (#182). It is checked on UWAS's own
				// listener instead: the dial target is our socket, never an
				// address the hostname chose.
				if strings.ContainsAny(dom.Host, "*?") {
					hr.Status = "down"
					hr.Error = "blocked: " + err.Error()
					results[idx] = hr
					return
				}
				probe = localClient
				hr.Note = "checked on the local listener: " + err.Error()
			}

			start := time.Now()
			resp, err := probe.Get(url)
			hr.Ms = time.Since(start).Milliseconds()

			if err != nil {
				hr.Status = "down"
				hr.Error = err.Error()
			} else {
				// Only the status line matters. A tenant page can answer with
				// an endless body; read a bounded prefix and close so the check
				// costs the same whatever the page returns.
				io.Copy(io.Discard, io.LimitReader(resp.Body, healthProbeBodyLimit))
				resp.Body.Close()
				hr.Code = resp.StatusCode
				if resp.StatusCode >= 200 && resp.StatusCode < 400 {
					hr.Status = "up"
				} else {
					hr.Status = "error"
				}
			}
			results[idx] = hr
		}(i, target)
	}
	wg.Wait()

	q := r.URL.Query()
	limit, offset := len(results), 0
	if _, hasLimit := q["limit"]; hasLimit {
		limit, offset = parsePagination(r)
	} else if _, hasOffset := q["offset"]; hasOffset {
		limit, offset = parsePagination(r)
	}
	items, total := paginateSlice(results, limit, offset)
	jsonResponse(w, map[string]any{
		"items":  items,
		"total":  total,
		"limit":  limit,
		"offset": offset,
	})
}

// domainHealthURL returns the URL to probe, an error string when an
// apps:// upstream is configured but not listening, and whether the URL
// is an internally-resolved loopback address rather than the domain's
// public hostname. Callers must not run the SSRF guard on internal URLs.
// healthProbeBodyLimit bounds how much of a domain's page the health check reads.
const healthProbeBodyLimit = 64 << 10

func (s *Server) domainHealthURL(dom config.Domain) (string, string, bool) {
	if appURL, appErr := s.appDomainHealthURL(dom); appURL != "" || appErr != "" {
		return appURL, appErr, appURL != ""
	}
	scheme := "http"
	if dom.SSL.Mode == "auto" || dom.SSL.Mode == "manual" {
		scheme = "https"
	}
	return fmt.Sprintf("%s://%s/", scheme, dom.Host), "", false
}

func (s *Server) appDomainHealthURL(dom config.Domain) (string, string) {
	// A site that is no longer a proxy keeps its upstreams in the file (F73575).
	if s.appsMgr == nil || config.DomainType(dom.Type) != config.DomainTypeProxy || len(dom.Proxy.Upstreams) == 0 {
		return "", ""
	}
	// The proxy serves the site from any upstream that is up, so one app that is
	// not listening does not make it down (F73613).
	var down []string
	otherUpstream := false
	for _, upstream := range dom.Proxy.Upstreams {
		addr := strings.TrimSpace(upstream.Address)
		if addr == "" {
			continue
		}
		if !strings.HasPrefix(strings.ToLower(addr), "apps://") {
			otherUpstream = true
			continue
		}
		ref := addr[len("apps://"):]
		if idx := strings.IndexAny(ref, "/?#"); idx >= 0 {
			ref = ref[:idx]
		}
		if ref == "" {
			continue
		}
		name, port := ref, 0
		if colon := strings.LastIndex(ref, ":"); colon > 0 {
			if p, err := strconv.Atoi(ref[colon+1:]); err == nil {
				name, port = ref[:colon], p
			}
		}
		listen := ""
		if port > 0 {
			listen = s.appsMgr.ListenAddrForPort(name, port)
		} else {
			listen = s.appsMgr.ListenAddr(name)
		}
		if listen != "" {
			return "http://" + listen + "/", ""
		}
		down = append(down, ref)
	}
	if len(down) == 0 || otherUpstream {
		return "", "" // probed through the site itself
	}
	return "", fmt.Sprintf("app upstream %q is not listening", strings.Join(down, ", "))
}

func (s *Server) handleServerIPs(w http.ResponseWriter, r *http.Request) {
	ips := serverip.DetectAll()
	pub := serverip.PublicIP()
	jsonResponse(w, map[string]any{
		"ips":       ips,
		"public_ip": pub,
	})
}

// localListenerClient returns a client that sends every request to this
// server's own HTTP or HTTPS listener on loopback, whatever host the URL
// names. The URL keeps the domain as Host header and TLS server name, so the
// request is routed to that site. Certificates are not verified: the peer is
// this process, and a local site's certificate rarely matches a public CA.
func localListenerClient(httpListen, httpsListen string) *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	return &http.Client{
		Timeout: 5 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
		Transport: &http.Transport{
			DisableKeepAlives: true,
			// #nosec G402 -- the only peer is our own listener on loopback.
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				listen := httpListen
				if _, port, err := net.SplitHostPort(addr); err == nil && port == "443" {
					listen = httpsListen
				}
				target := loopbackListenAddr(listen)
				if target == "" {
					return nil, fmt.Errorf("no local listener address to check %s on", addr)
				}
				return dialer.DialContext(ctx, network, target)
			},
		},
	}
}

// loopbackListenAddr turns a listen address (":80", "0.0.0.0:443",
// "[::]:8080", "192.0.2.10:80") into an address to dial it on: a wildcard
// host becomes 127.0.0.1, a specific bind address is kept.
func loopbackListenAddr(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return ""
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}
