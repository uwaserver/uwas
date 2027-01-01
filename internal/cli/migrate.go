package cli

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/uwaserver/uwas/internal/config"
	nginxmigrate "github.com/uwaserver/uwas/internal/migrate"
)

// MigrateCommand converts Nginx/Apache configs to UWAS YAML.
type MigrateCommand struct{}

func (m *MigrateCommand) Name() string        { return "migrate" }
func (m *MigrateCommand) Description() string { return "Convert Nginx/Apache config to UWAS YAML" }

func (m *MigrateCommand) Help() string {
	return `Subcommands:
  nginx <file>    Convert an Nginx config file to UWAS YAML
  apache <file>   Convert an Apache config file to UWAS YAML

Examples:
  uwas migrate nginx /etc/nginx/sites-enabled/example.conf
  uwas migrate apache /etc/apache2/sites-enabled/example.conf`
}

func (m *MigrateCommand) Run(args []string) error {
	if len(args) < 2 {
		fmt.Println(m.Help())
		return nil
	}

	format := args[0]
	file := args[1]

	switch format {
	case "nginx":
		return migrateNginx(file)
	case "apache":
		return migrateApache(file)
	default:
		return fmt.Errorf("unknown format %q (use: nginx, apache)", format)
	}
}

// --- Nginx migration ---

func migrateNginx(file string) error {
	f, err := os.Open(file)
	if err != nil {
		return fmt.Errorf("open %s: %w", file, err)
	}
	defer f.Close()

	yaml, err := nginxmigrate.NginxToYAML(f)
	if err != nil {
		return fmt.Errorf("migrate %s: %w", file, err)
	}

	fmt.Print(yaml)
	// The YAML begins with "# WARNING" lines for access rules that were not
	// migrated; repeat the count on stderr, where redirecting stdout to a
	// file does not hide it (F8900).
	notes := strings.Count(yaml, nginxmigrate.NginxNotePrefix)
	if notes > 0 {
		fmt.Fprintf(os.Stderr, "uwas: %d directive(s) were NOT migrated, the site behaves differently; see the # WARNING lines at the top of the output\n", notes)
	}
	if n := strings.Count(yaml, "# WARNING:") - notes; n > 0 {
		fmt.Fprintf(os.Stderr, "uwas: %d access-control directive(s) were NOT migrated; see the # WARNING lines at the top of the output\n", n)
	}
	return nil
}

// --- Apache migration ---

type apacheVHost struct {
	serverName   string
	documentRoot string
	sslEngine    bool
	sslCertFile  string
	sslKeyFile   string
	proxyPass    []apacheProxy
	locations    []apacheProxy // path-scoped ProxyPass entries
	aliases      []string
	listen       string
	warnings     []string      // access rules that are not migrated (F8901)
	notes        []string      // other directives with no translation (F41003)
	php          bool          // a PHP handler is configured (F41000)
	phpFPM       string        // FPM address from SetHandler "proxy:...fcgi" (F41000)
	excluded     []apacheProxy // "ProxyPass /path !"; target holds the line (F72812)
	preserveHost bool          // ProxyPreserveHost On
	redirect     apacheRedirect
	fileAliases  []apacheProxy // "Alias /path/ /dir/"; target is the directory
	tryFiles     string        // FallbackResource
	websocket    bool          // the whole-site proxy passes WebSockets on (F73637)
	loopback     bool          // only this machine could reach it (F73676)
	dirs         []apacheDirSetting
	htaccess     bool     // AllowOverride lets .htaccess files work (F73682)
	indexFiles   []string // DirectoryIndex (F73683)
}

// apacheDirSetting is one AllowOverride or DirectoryIndex and the <Directory> it
// stands in ("" outside of one).
type apacheDirSetting struct {
	dir        string
	override   string
	indexFiles []string
	php        bool // a PHP handler outside the vhosts (F73720)
	phpFPM     string
	fallback   string // FallbackResource
}

// apacheRedirect is a Redirect of the whole site; to is its target.
type apacheRedirect struct {
	to   string
	code int
	line string
}

// parseApacheSiteRedirect reads "Redirect [status] / URL". The common port 80
// vhost became a site without content. Redirects of a path have no exact
// translation and are reported.
func parseApacheSiteRedirect(line string) (r apacheRedirect, ok bool) {
	args := splitApacheArgs(line)
	r = apacheRedirect{code: 302, line: line}
	switch name := strings.ToLower(args[0]); {
	case name == "redirectpermanent":
		r.code = 301
	case name == "redirecttemp":
	case name == "redirect" && len(args) == 4:
		switch strings.ToLower(args[1]) {
		case "permanent", "301":
			r.code = 301
		case "temp", "302":
		case "307", "308":
			r.code, _ = strconv.Atoi(args[1])
		default:
			return r, false
		}
		args = args[1:]
	case name != "redirect":
		return r, false
	}
	if len(args) != 3 || args[1] != "/" || !strings.Contains(args[2], "://") || strings.ContainsAny(args[2], "?#") || strings.Contains(args[2], "${") {
		return r, false
	}
	// Apache puts the rest of the path right behind the URL.
	to, slash := strings.CutSuffix(args[2], "/")
	r.to = to
	return r, slash
}

// toOwnHTTPS reports a redirect to the site's own HTTPS address, which a domain
// with TLS does by itself.
func (r apacheRedirect) toOwnHTTPS(vh apacheVHost) bool {
	host, ok := strings.CutPrefix(strings.ToLower(r.to), "https://")
	return ok && slices.ContainsFunc(append([]string{vh.serverName}, vh.aliases...), func(n string) bool {
		return config.CanonicalHost(n) == config.CanonicalHost(host)
	})
}

// hasContent reports a vhost that serves or proxies something.
func (vh apacheVHost) hasContent() bool {
	return vh.documentRoot != "" || len(vh.proxyPass) > 0 || len(vh.locations) > 0
}

// apacheAliasOfFile reports an Alias target that is a single file, which a
// location cannot be. The name decides when the file is not on this machine.
func apacheAliasOfFile(target string) bool {
	if strings.HasSuffix(target, "/") {
		return false
	}
	if fi, err := os.Stat(target); err == nil {
		return !fi.IsDir()
	}
	return filepath.Ext(target) != ""
}

// resolveApacheAliases turns "Alias /path/ /dir/" into a folder of its own where
// that gives the same answers. A PHP site may run scripts there, and a proxy for
// the path comes before the alias unless the path is excluded from it.
func resolveApacheAliases(vhosts []apacheVHost) {
	for i := range vhosts {
		vh := &vhosts[i]
		kept := vh.fileAliases[:0:0]
		for _, a := range vh.fileAliases {
			line := "Alias " + a.path + " " + a.target
			excluded := slices.IndexFunc(vh.excluded, func(e apacheProxy) bool {
				return strings.HasPrefix(a.path, strings.TrimSuffix(e.path, "/")+"/")
			})
			proxied := slices.ContainsFunc(append(slices.Clip(vh.proxyPass), vh.locations...), func(p apacheProxy) bool {
				return strings.HasPrefix(a.path, p.path)
			})
			if vh.php || proxied && excluded < 0 {
				vh.notes = append(vh.notes, line)
				continue
			}
			kept = append(kept, a)
			if excluded >= 0 && strings.Trim(vh.excluded[excluded].path, "/") == strings.Trim(a.path, "/") {
				vh.notes = slices.DeleteFunc(vh.notes, func(n string) bool { return n == vh.excluded[excluded].target })
			}
		}
		vh.fileAliases = kept
	}
}

// applyApacheDirSettings takes for every vhost the settings that hold for its
// document root: the ones of the closest directory above it. Of files that are
// not in the document root itself nothing is known here.
func applyApacheDirSettings(vhosts []apacheVHost, global []apacheDirSetting) {
	for i := range vhosts {
		vh := &vhosts[i]
		if vh.documentRoot == "" {
			continue
		}
		root := filepath.Clean(vh.documentRoot)
		overrideAt, indexAt, phpAt, fallbackAt := -1, -1, -1, -1
		for _, s := range append(slices.Clip(global), vh.dirs...) {
			depth := 0
			if s.dir != "" {
				dir := filepath.Clean(s.dir)
				if dir != root && !strings.HasPrefix(root, strings.TrimSuffix(dir, "/")+"/") {
					continue
				}
				depth = len(dir)
			}
			if s.php {
				vh.php = true
				// A handler without an address leaves the one there is (F73855).
				if s.phpFPM != "" && depth >= phpAt {
					phpAt, vh.phpFPM = depth, s.phpFPM
				}
			}
			if s.fallback != "" && depth >= fallbackAt {
				fallbackAt, vh.tryFiles = depth, s.fallback
			}
			if s.override != "" && depth >= overrideAt {
				overrideAt, vh.htaccess = depth, !strings.EqualFold(s.override, "none")
			}
			if s.indexFiles != nil && depth >= indexAt {
				indexAt, vh.indexFiles = depth, s.indexFiles
			}
		}
		// As in the nginx conversion, a PHP index file makes it a PHP site.
		vh.php = vh.php || slices.ContainsFunc(vh.indexFiles, func(f string) bool { return strings.HasSuffix(f, ".php") })
	}
}

// parseApacheDirSetting reads an AllowOverride or DirectoryIndex line.
func parseApacheDirSetting(line, dir string) (s apacheDirSetting, ok bool) {
	args := splitApacheArgs(line)
	if len(args) < 2 {
		return s, false
	}
	s.dir = dir
	switch strings.ToLower(args[0]) {
	case "fallbackresource":
		s.fallback = args[1]
		if !strings.HasPrefix(s.fallback, "/") && !strings.EqualFold(s.fallback, "disabled") {
			return s, false
		}
	case "allowoverride":
		s.override = args[1]
	case "directoryindex":
		s.indexFiles = []string{}
		for _, f := range args[1:] {
			// "disabled" and a fallback URL ("/index.php") name no index file.
			if !strings.EqualFold(f, "disabled") && !strings.HasPrefix(f, "/") {
				s.indexFiles = append(s.indexFiles, f)
			}
		}
	default:
		return s, false
	}
	return s, true
}

// dropUnusableApacheProxies moves proxies to a backend UWAS cannot connect to
// into the notes. Written to the file, one for the whole site made it unloadable
// and one for a path answered 502, without a word about it (F73681).
func dropUnusableApacheProxies(vhosts []apacheVHost) {
	usable := func(vh *apacheVHost, list []apacheProxy) []apacheProxy {
		return slices.DeleteFunc(list, func(p apacheProxy) bool {
			scheme, _, _ := strings.Cut(strings.ToLower(p.target), "://")
			switch scheme {
			case "http", "https", "ws", "wss":
				if !strings.Contains(p.target, "${") {
					return false
				}
			}
			vh.notes = append(vh.notes, "ProxyPass "+p.path+" "+p.target+" (UWAS connects to http and https backends on a TCP port only)")
			return true
		})
	}
	for i := range vhosts {
		vh := &vhosts[i]
		vh.proxyPass = usable(vh, vh.proxyPass)
		vh.locations = usable(vh, vh.locations)
	}
}

// apacheMemberIdle reports a BalancerMember status that gets no traffic while
// the others work: disabled, stopped, draining, hot standby or spare (F73685).
func apacheMemberIdle(status string) bool {
	on := true
	flags := map[rune]bool{}
	for _, c := range strings.ToLower(status) {
		switch c {
		case '+', '-':
			on = c == '+'
		case 'd', 's', 'n', 'h', 'r':
			flags[c] = on
		}
	}
	for _, idle := range flags {
		if idle {
			return true
		}
	}
	return false
}

type apacheProxy struct {
	path   string
	target string
	weight int // BalancerMember loadfactor (F42005); 0 = default
}

// apacheBalancerBlock matches `<Proxy balancer://name>`; other <Proxy ...>
// sections are access-control containers.
var apacheBalancerBlock = regexp.MustCompile(`(?i)^<proxy\s+"?balancer://([^\s/>"]+)[^\s>"]*"?\s*>$`)

type apacheMember struct {
	address string
	weight  int
	warning string
}

// expandApacheBalancers replaces ProxyPass targets that name a
// <Proxy balancer://name> cluster with the cluster's members. A cluster used
// as a path-scoped target can only name one backend, so its first member is
// used and the vhost is annotated. Config validation rejects a literal
// balancer:// upstream, which used to make the whole converted file unloadable
// (F42005).
func expandApacheBalancers(vhosts []apacheVHost, balancers map[string][]apacheMember) {
	name := func(target string) (string, bool) {
		if !hasPrefixFold(target, "balancer://") {
			return "", false
		}
		n := target[len("balancer://"):]
		if i := strings.Index(n, "/"); i >= 0 {
			n = n[:i]
		}
		return n, true
	}
	for i := range vhosts {
		vh := &vhosts[i]
		var expanded []apacheProxy
		for _, p := range vh.proxyPass {
			n, ok := name(p.target)
			if !ok {
				expanded = append(expanded, p)
				continue
			}
			members := balancers[strings.ToLower(n)]
			if len(members) == 0 {
				vh.notes = append(vh.notes, "ProxyPass "+p.path+" "+p.target+" (no <Proxy balancer://"+n+"> block with BalancerMember found; not migrated)")
				continue
			}
			for _, m := range members {
				if m.warning != "" {
					vh.notes = append(vh.notes, m.warning)
				}
				expanded = append(expanded, apacheProxy{path: p.path, target: m.address, weight: m.weight})
			}
		}
		vh.proxyPass = expanded
		var locs []apacheProxy
		for _, l := range vh.locations {
			n, ok := name(l.target)
			if !ok {
				locs = append(locs, l)
				continue
			}
			members := balancers[strings.ToLower(n)]
			if len(members) == 0 {
				vh.notes = append(vh.notes, "ProxyPass "+l.path+" "+l.target+" (no <Proxy balancer://"+n+"> block with BalancerMember found; not migrated)")
				continue
			}
			if len(members) > 1 {
				vh.notes = append(vh.notes, "ProxyPass "+l.path+" "+l.target+" (a path-scoped proxy takes one backend; only "+members[0].address+" was kept)")
			}
			if members[0].warning != "" {
				vh.notes = append(vh.notes, members[0].warning)
			}
			locs = append(locs, apacheProxy{path: l.path, target: members[0].address})
		}
		vh.locations = locs
	}
}

func migrateApache(file string) error {
	f, err := os.Open(file)
	if err != nil {
		return fmt.Errorf("open %s: %w", file, err)
	}
	defer f.Close()

	vhosts, err := parseApacheConfigChecked(f)
	if err != nil {
		return fmt.Errorf("parse %s: %w", file, err)
	}
	if len(vhosts) == 0 {
		return fmt.Errorf("no VirtualHost blocks found in %s", file)
	}

	yaml := convertApacheToYAML(vhosts)
	fmt.Print(yaml)
	if n := strings.Count(yaml, "# WARNING:"); n > 0 {
		fmt.Fprintf(os.Stderr, "uwas: %d directive(s) were NOT migrated or need review; see the # WARNING lines at the top of the output\n", n)
	}
	return nil
}

func parseApacheConfig(f *os.File) []apacheVHost {
	vhosts, _ := parseApacheConfigChecked(f)
	return vhosts
}

func parseApacheConfigChecked(f *os.File) ([]apacheVHost, error) {
	var vhosts []apacheVHost
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024) // 64KB initial, 1MB max
	inVHost := false
	var current apacheVHost
	var global []string // directives outside any vhost that are not migrated
	balancers := map[string][]apacheMember{}
	curBalancer := ""
	curLocation := "" // path of the <Location /path> section being read
	curDir := ""      // path of the <Directory /path> section being read
	var globalDirs []apacheDirSetting
	defines := map[string]string{}
	var access apacheAccess
	// Each Directory/VirtualHost block has its own additive index list.
	serial, baseContext, dirContext := 0, 0, 0
	indexLists := map[int][]string{}

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())

		// A trailing backslash continues the directive on the next line
		// ("ServerAlias a.test \\\n b.test"); without joining, the "\\" became
		// an alias and the continued names were lost (F41001).
		for strings.HasSuffix(line, "\\") && !strings.HasPrefix(line, "#") && scanner.Scan() {
			line = strings.TrimSpace(strings.TrimSuffix(line, "\\")) + " " + strings.TrimSpace(scanner.Text())
		}

		// Skip comments and empty lines
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// Any white space may follow the directive name; the checks below look
		// for one space (F73217).
		if i := strings.IndexAny(line, " \t"); i > 0 {
			line = line[:i] + " " + strings.TrimSpace(line[i:])
		}
		// "Define ROOT /srv/a" holds for every later ${ROOT}, in all of the file (F73721).
		line = apacheVariable.ReplaceAllStringFunc(line, func(ref string) string {
			if v, ok := defines[ref[2:len(ref)-1]]; ok {
				return v
			}
			return ref
		})
		if hasPrefixFold(line, "define ") {
			if args := splitApacheArgs(line); len(args) == 3 {
				defines[args[1]] = args[2]
			}
			continue
		}

		// <Proxy balancer://name> ... BalancerMember ... </Proxy> (F42005); the
		// cluster may sit inside or outside a VirtualHost and be defined after
		// the ProxyPass that names it, so members are collected here and
		// ProxyPass targets are resolved once the file has been read.
		if m := apacheBalancerBlock.FindStringSubmatch(line); m != nil {
			curBalancer = strings.ToLower(m[1])
			continue
		}
		if curBalancer != "" {
			if hasPrefixFold(line, "</proxy") {
				curBalancer = ""
			} else if hasPrefixFold(line, "balancermember") {
				parts := splitApacheArgs(line)
				if len(parts) >= 2 {
					mem := apacheMember{address: parts[1]}
					idle := false
					for _, kv := range parts[2:] {
						if v, ok := strings.CutPrefix(strings.ToLower(kv), "loadfactor="); ok {
							if w, err := strconv.Atoi(v); err == nil && w > 0 {
								mem.weight = w
							} else if fractional, err := strconv.ParseFloat(v, 64); err == nil && fractional > 0 && fractional <= 100 {
								mem.warning = "BalancerMember " + mem.address + " " + kv + " (fractional loadfactor is not migrated; UWAS uses integer weights)"
							}
						}
						if v, ok := strings.CutPrefix(strings.ToLower(kv), "status="); ok {
							idle = apacheMemberIdle(v)
						}
					}
					if idle {
						continue
					}
					balancers[curBalancer] = append(balancers[curBalancer], mem)
				}
			}
			continue
		}

		// Apache directive and section names are case-insensitive (F41002).
		if hasPrefixFold(line, "<virtualhost") {
			inVHost = true
			serial++
			baseContext, dirContext = serial, 0
			curLocation, curDir = "", ""
			current = apacheVHost{}
			access = apacheAccess{}
			// Extract listen address from <VirtualHost *:443>
			if addr := extractApacheVHostAddr(line); addr != "" {
				current.listen = addr
				current.loopback = !slices.ContainsFunc(strings.Fields(addr), func(a string) bool { return !nginxmigrate.LoopbackAddress(a) })
			}
			continue
		}

		if hasPrefixFold(line, "</virtualhost") {
			inVHost, curDir = false, ""
			baseContext, dirContext = 0, 0
			current.warnings = access.finish()
			for _, v := range append([]string{current.serverName, current.documentRoot, current.sslCertFile, current.sslKeyFile}, current.aliases...) {
				if strings.Contains(v, "${") {
					current.notes = append(current.notes, v+": the variable is not defined in this file")
				}
			}
			// An excluded path matters only below a proxied one: without the
			// exclusion it goes to the backend after migration (F72812).
			for _, ex := range current.excluded {
				for _, p := range append(slices.Clip(current.proxyPass), current.locations...) {
					if strings.HasPrefix(ex.path, p.path) {
						current.notes = append(current.notes, ex.target)
						break
					}
				}
			}
			if len(vhosts) == 0 && len(global) > 0 {
				current.notes = append(append([]string(nil), global...), current.notes...)
			}
			vhosts = append(vhosts, current)
			continue
		}

		if hasPrefixFold(line, "<directory") {
			serial++
			dirContext = serial
			curDir = "~" // a pattern: covers no known directory
			if args := splitApacheArgs(strings.TrimSuffix(line, ">")); hasPrefixFold(line, "<directory ") && len(args) == 2 {
				curDir = args[1]
			}
		} else if hasPrefixFold(line, "</directory") {
			curDir = ""
			dirContext = 0
		}
		if s, ok := parseApacheDirSetting(line, curDir); ok && curLocation == "" {
			if s.indexFiles != nil {
				context := baseContext
				if curDir != "" {
					context = dirContext
				}
				if len(s.indexFiles) == 0 {
					indexLists[context] = []string{}
				} else {
					indexLists[context] = append(indexLists[context], s.indexFiles...)
				}
				s.indexFiles = indexLists[context]
			}
			if inVHost {
				current.dirs = append(current.dirs, s)
			} else {
				globalDirs = append(globalDirs, s)
			}
		}

		if !inVHost {
			// PHP switched on for the whole server, or a directory, holds for the
			// vhosts there: as static sites they refused every .php file (F73720).
			if isPHP, fpm := apachePHPHandler(line, strings.ToLower(line)); isPHP && !apachePHPOff.MatchString(line) {
				globalDirs = append(globalDirs, apacheDirSetting{dir: curDir, php: true, phpFPM: fpm})
				continue
			}
			if apacheUnmigratedDirective(strings.ToLower(line)) {
				global = append(global, "[outside any VirtualHost] "+line)
			}
			continue
		}

		// Parse directives inside VirtualHost
		lower := strings.ToLower(line)

		if r, ok := parseApacheSiteRedirect(line); ok && len(access.sections) <= 1 && current.redirect.to == "" {
			current.redirect = r
			continue
		}
		access.add(line, lower, curLocation != "")
		if args := splitApacheArgs(line); len(access.sections) == 1 && len(args) == 3 && strings.EqualFold(args[0], "alias") &&
			strings.HasPrefix(args[1], "/") && len(args[1]) > 1 && filepath.IsAbs(args[2]) &&
			strings.HasSuffix(args[1], "/") == strings.HasSuffix(args[2], "/") && !apacheAliasOfFile(args[2]) {
			current.fileAliases = append(current.fileAliases, apacheProxy{path: strings.TrimSuffix(args[1], "/") + "/", target: strings.TrimSuffix(args[2], "/")})
			continue
		}
		if args := splitApacheArgs(line); len(args) == 2 && strings.EqualFold(args[0], "proxypreservehost") {
			current.preserveHost = strings.EqualFold(args[1], "on")
		}
		isPHP, fpm := apachePHPHandler(line, lower)
		if apachePHPOff.MatchString(line) {
			// Off for a directory means on for the rest of the site (F73724).
			isPHP = curDir != ""
		}
		if apacheUnmigratedDirective(lower) && !isPHP {
			current.notes = append(current.notes, line)
		}
		if isPHP {
			current.php = true
			if current.phpFPM == "" { // unless one is known to hold for the root
				current.phpFPM = fpm
			}
			current.dirs = append(current.dirs, apacheDirSetting{dir: curDir, php: true, phpFPM: fpm})
		}

		if args := splitApacheArgs(strings.TrimSuffix(line, ">")); strings.HasPrefix(lower, "<location ") && len(args) == 2 && strings.HasPrefix(args[1], "/") {
			curLocation = args[1]
		} else if strings.HasPrefix(lower, "<location") || strings.HasPrefix(lower, "</location") {
			curLocation = ""
		}

		if strings.HasPrefix(lower, "servername") {
			current.serverName = stripApachePort(extractApacheValue(line))
		}
		if strings.HasPrefix(lower, "serveralias") {
			for _, a := range splitApacheArgs(line)[1:] {
				if a = stripApachePort(a); a != "" {
					current.aliases = append(current.aliases, a)
				}
			}
		}
		if strings.HasPrefix(lower, "documentroot") {
			current.documentRoot = extractApacheValue(line)
		}
		if strings.HasPrefix(lower, "sslengine") {
			val := strings.ToLower(extractApacheValue(line))
			current.sslEngine = (val == "on")
		}
		if strings.HasPrefix(lower, "sslcertificatefile") {
			current.sslCertFile = extractApacheValue(line)
		}
		if strings.HasPrefix(lower, "sslcertificatekeyfile") {
			current.sslKeyFile = extractApacheValue(line)
		}
		// The other usual form: RewriteCond %{HTTP:Upgrade}, RewriteRule ws://… [P].
		if strings.HasPrefix(lower, "rewriterule ") && (strings.Contains(lower, "ws://") || strings.Contains(lower, "wss://")) {
			current.websocket = true
		}
		if strings.HasPrefix(lower, "proxypass ") && !strings.HasPrefix(lower, "proxypassreverse") {
			parts := splitApacheArgs(line)
			// Inside <Location /path> the path is the section's (F73339).
			if curLocation != "" && len(parts) >= 2 {
				parts = slices.Insert(parts, 1, curLocation)
			}
			// "ProxyPass /static !" excludes a path from proxying; it has no
			// upstream to migrate (F8601), so </VirtualHost> reports it instead (F72812).
			if len(parts) >= 3 && parts[2] == "!" {
				current.excluded = append(current.excluded, apacheProxy{path: parts[1], target: line})
			}
			if len(parts) >= 3 && parts[2] != "!" {
				p := apacheProxy{path: parts[1], target: parts[2]}
				if p.path == "/" {
					// Without it the proxied site's WebSockets were refused (F73637).
					current.websocket = current.websocket || slices.ContainsFunc(parts[3:], func(o string) bool {
						name, val, _ := strings.Cut(strings.ToLower(o), "=")
						return name == "upgrade" && val != "" && val != "none"
					})
					current.proxyPass = append(current.proxyPass, p)
				} else {
					current.locations = append(current.locations, p)
				}
			}
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan Apache config: %w", err)
	}
	expandApacheBalancers(vhosts, balancers)
	dropUnusableApacheProxies(vhosts)
	applyApacheDirSettings(vhosts, globalDirs)
	resolveApacheAliases(vhosts)
	return vhosts, nil
}

// stripApachePort drops the ":port" of "ServerName host:port" (and of an
// alias): a UWAS host never carries a port (F8600). Nor a scheme, which
// ServerName may have as well (F72811).
func stripApachePort(h string) string {
	if i := strings.Index(h, "://"); i >= 0 {
		h = h[i+len("://"):]
	}
	if i := strings.LastIndex(h, ":"); i > 0 && !strings.Contains(h[i+1:], "]") && strings.Count(h, ":") == 1 {
		return h[:i]
	}
	return h
}

// mergeApacheVHosts folds the vhosts of one ServerName (the usual *:80 and
// *:443 pair) into a single domain; two domains with one host fail config
// validation (F8600). The first non-empty value of each setting wins, except
// that a certificate pair or an https listener is never lost to a plain one.
func mergeApacheVHosts(vhosts []apacheVHost) []apacheVHost {
	var out []apacheVHost
	idx := map[string]int{}
	for _, vh := range vhosts {
		key := config.CanonicalHost(vh.serverName)
		i, ok := idx[key]
		if key == "" || !ok {
			if key != "" {
				idx[key] = len(out)
			}
			out = append(out, vh)
			continue
		}
		m := &out[i]
		if r := vh.redirect; r.to != "" && m.redirect.to == "" && m.hasContent() {
			if !r.toOwnHTTPS(*m) {
				m.warnings = append(m.warnings, r.line)
			}
		} else if m.redirect.to != "" && vh.redirect.to == "" && vh.hasContent() {
			if !m.redirect.toOwnHTTPS(vh) {
				m.warnings = append(m.warnings, m.redirect.line)
			}
			m.redirect, m.documentRoot = apacheRedirect{}, vh.documentRoot
		} else if m.redirect.to == "" {
			m.redirect = vh.redirect
		}
		m.fileAliases = append(m.fileAliases, vh.fileAliases...)
		m.preserveHost = m.preserveHost || vh.preserveHost
		if m.tryFiles == "" {
			m.tryFiles = vh.tryFiles
		}
		// One site per name: what the other vhost served differently is lost (F73722).
		if m.documentRoot == "" {
			m.documentRoot = vh.documentRoot
		} else if vh.documentRoot != "" && filepath.Clean(vh.documentRoot) != filepath.Clean(m.documentRoot) {
			m.notes = append(m.notes, "<VirtualHost "+vh.listen+"> DocumentRoot "+vh.documentRoot+": another VirtualHost of this name serves "+m.documentRoot+", which was kept")
		}
		m.sslEngine = m.sslEngine || vh.sslEngine
		if m.sslCertFile == "" {
			m.sslCertFile, m.sslKeyFile = vh.sslCertFile, vh.sslKeyFile
		}
		if strings.Contains(vh.listen, "443") && !strings.Contains(m.listen, "443") {
			m.listen = vh.listen
		}
		m.proxyPass = addApacheProxies(m, vh.listen, m.proxyPass, vh.proxyPass)
		m.locations = addApacheProxies(m, vh.listen, m.locations, vh.locations)
		m.aliases = append(m.aliases, vh.aliases...)
		m.warnings = append(m.warnings, vh.warnings...)
		m.notes = append(m.notes, vh.notes...)
		m.php = m.php || vh.php
		m.websocket = m.websocket || vh.websocket
		m.loopback = m.loopback && vh.loopback
		m.htaccess = m.htaccess || vh.htaccess
		if len(m.indexFiles) == 0 {
			m.indexFiles = vh.indexFiles
		}
		if m.phpFPM == "" {
			m.phpFPM = vh.phpFPM
		}
	}
	return out
}

// addApacheProxies appends the entries of more that list does not have. Both
// vhosts of a proxied site name the same backend, and config validation refuses
// a repeated upstream (F73338). Another backend for a path the list has is a
// different application, not a second server of the same one: it got half of
// the visitors, so it is noted on m instead (F73722).
func addApacheProxies(m *apacheVHost, listen string, list, more []apacheProxy) []apacheProxy {
	own := list
	for _, p := range more {
		switch {
		case slices.ContainsFunc(list, func(q apacheProxy) bool { return q.path == p.path && q.target == p.target }):
		case slices.ContainsFunc(own, func(q apacheProxy) bool { return q.path == p.path }):
			m.notes = append(m.notes, "<VirtualHost "+listen+"> ProxyPass "+p.path+" "+p.target+": another VirtualHost of this name proxies the path elsewhere, which was kept")
		default:
			list = append(list, p)
		}
	}
	return list
}

var apacheVariable = regexp.MustCompile(`\$\{[^}]+\}`)

// apacheAccess collects the access directives of one vhost to report. A section
// that lets everybody in ("Require all granted") protects nothing, so neither
// it nor its header is reported (F73723).
type apacheAccess struct {
	lines    []string
	sections []apacheSection // the open ones; the first is the vhost itself
}

type apacheSection struct {
	held      []string // lines to report only if the section restricts something
	restricts bool
	denies    bool // "Order allow,deny": nobody, unless allowed
	open      bool // "Allow from all"
}

// apachePHPOff matches what keeps PHP from running, the usual protection of an
// upload directory. It was taken for "this is a PHP site" and dropped (F73724).
var apachePHPOff = regexp.MustCompile(`(?i)^(php_(admin_)?flag\s+engine\s+(off|0)\b|remove(handler|type)\s.*\.ph)`)

var apacheSectionTag = regexp.MustCompile(`^</?(directory|location|files|limit|require)`)

func (a *apacheAccess) add(line, lower string, inLocation bool) {
	if len(a.sections) == 0 {
		a.sections = make([]apacheSection, 1)
	}
	top := &a.sections[len(a.sections)-1]
	if apacheSectionTag.MatchString(lower) {
		if !strings.HasPrefix(lower, "</") {
			a.sections = append(a.sections, apacheSection{held: []string{line}})
			if strings.HasPrefix(lower, "<requirenone") {
				a.report()
			}
		} else if len(a.sections) > 1 {
			a.close()
		}
		return
	}
	words := strings.Join(strings.Fields(lower), " ")
	switch {
	case words == "require all granted" || words == "allow from all":
		top.open = top.open || words == "allow from all"
	case strings.HasPrefix(words, "order "):
		top.denies = strings.HasSuffix(strings.ReplaceAll(words, " ", ""), "allow,deny")
		top.held = append(top.held, line)
	case apacheAccessDirective(lower), apachePHPOff.MatchString(lower):
		top.held = append(top.held, line)
		a.report()
	case len(a.sections) > 1 && !apacheHarmless(line, lower) && !(inLocation && strings.HasPrefix(lower, "proxypass")):
		a.report()
	}
	if top.restricts {
		a.report()
	}
}

// report moves the held lines of every open section to the output.
func (a *apacheAccess) report() {
	for i := range a.sections {
		s := &a.sections[i]
		a.lines = append(a.lines, s.held...)
		s.held, s.restricts = nil, true
	}
}

func (a *apacheAccess) close() {
	if s := a.sections[len(a.sections)-1]; s.denies && !s.open {
		a.report()
	}
	a.sections = a.sections[:len(a.sections)-1]
}

func (a *apacheAccess) finish() []string {
	for len(a.sections) > 0 {
		a.close()
	}
	return a.lines
}

// apacheHarmless reports a directive in a section that says nothing about
// access, or that is converted.
func apacheHarmless(line, lower string) bool {
	isPHP, _ := apachePHPHandler(line, lower)
	return isPHP || slices.ContainsFunc([]string{"</", "<if", "allowoverride", "directoryindex", "options ", "fallbackresource /"}, func(p string) bool {
		return strings.HasPrefix(lower, p)
	})
}

// apacheAccessDirective reports a directive that restricts or redirects access
// and has no translation in the migrated config: the site is more open after
// migration than before, so it is reported instead of dropped (F8901). lower is
// the lower-cased, trimmed line.
func apacheAccessDirective(lower string) bool {
	// Client certificates (F73674).
	if val, ok := strings.CutPrefix(lower, "sslverifyclient "); ok {
		return strings.TrimSpace(val) != "none"
	}
	for _, p := range []string{
		"<directory", "<location", "<files", "<limit",
		"require ", "<requireall", "<requireany", "<requirenone",
		"order ", "allow from", "deny from",
		"authtype", "authname", "authuserfile", "authgroupfile",
		"redirect ", "redirectmatch", "redirectpermanent", "redirecttemp", "rewriterule", "rewritecond",
	} {
		if strings.HasPrefix(lower, p) {
			return true
		}
	}
	return false
}

func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

// apacheUnmigratedDirective reports a directive that changes what the site
// serves and has no translation: a path mapped outside the document root, a
// regex ProxyPass, another file's vhosts, or the intermediate certificate chain
// (F41003). lower is the lower-cased, trimmed line.
func apacheUnmigratedDirective(lower string) bool {
	for _, p := range []string{
		"proxypassmatch", "alias ", "aliasmatch", "scriptalias",
		"include ", "includeoptional ", "sslcertificatechainfile",
		// Applications the site runs; its files were served instead (F73684).
		"wsgiscriptalias", "passengerapproot", "jkmount",
		// What visitors get differs: headers, browser caching, error pages.
		"header ", "requestheader ", "expires", "errordocument ",
	} {
		if strings.HasPrefix(lower, p) {
			return true
		}
	}
	return false
}

// apachePHPHandler reports whether a directive makes PHP run for the vhost and,
// for SetHandler "proxy:...fcgi://", the FPM address UWAS should use (F41000).
// Source viewers (x-httpd-php-source, .phps) and "SetHandler none" are not PHP.
func apachePHPHandler(line, lower string) (bool, string) {
	switch {
	case strings.HasPrefix(lower, "php_value ") || strings.HasPrefix(lower, "php_admin_value ") ||
		strings.HasPrefix(lower, "php_flag ") || strings.HasPrefix(lower, "php_admin_flag "):
		return true, ""
	case strings.HasPrefix(lower, "proxypassmatch "):
		// "ProxyPassMatch ^/(.*\.php)$ fcgi://…": PHP by another name. As a
		// static site it refused every .php file (F73680).
		if args := splitApacheArgs(line); len(args) >= 3 && strings.Contains(args[1], "php") && strings.Contains(strings.ToLower(args[2]), "fcgi://") {
			return true, apacheFPMAddress(args[2])
		}
	case strings.HasPrefix(lower, "sethandler "):
		val := strings.ToLower(extractApacheValue(line))
		if strings.HasPrefix(val, "proxy:") && strings.Contains(val, "fcgi") {
			return true, apacheFPMAddress(extractApacheValue(line))
		}
		return strings.Contains(val, "php") && !strings.Contains(val, "php-source"), ""
	case strings.HasPrefix(lower, "addhandler ") || strings.HasPrefix(lower, "addtype "):
		return strings.Contains(lower, "php") && !strings.Contains(lower, "php-source") && !strings.Contains(lower, ".phps"), ""
	}
	return false, ""
}

// apacheFPMAddress turns "proxy:unix:/run/php/fpm.sock|fcgi://localhost" into
// "unix:/run/php/fpm.sock" and "proxy:fcgi://127.0.0.1:9000/" into
// "127.0.0.1:9000".
func apacheFPMAddress(v string) string {
	v = strings.TrimPrefix(v, "proxy:")
	if strings.HasPrefix(v, "unix:") {
		if i := strings.Index(v, "|"); i > 0 {
			v = v[:i]
		}
		return v
	}
	v = strings.TrimPrefix(v, "fcgi://")
	if i := strings.Index(v, "/"); i >= 0 {
		v = v[:i]
	}
	return v
}

var apacheVHostAddrRegexp = regexp.MustCompile(`(?i)<VirtualHost\s+([^>]+)>`)

func extractApacheVHostAddr(line string) string {
	m := apacheVHostAddrRegexp.FindStringSubmatch(line)
	if len(m) > 1 {
		return strings.TrimSpace(m[1])
	}
	return ""
}

// splitApacheArgs splits a directive line into whitespace-separated arguments,
// honouring Apache's quoted arguments ("a b", 'a b') and the backslash escape
// of a quote or backslash inside them, so ProxyPass "/" "http://x/" yields
// unquoted arguments (F22000).
func splitApacheArgs(line string) []string {
	var args []string
	var cur strings.Builder
	var quote byte
	inArg := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			} else if c == '\\' && i+1 < len(line) && (line[i+1] == quote || line[i+1] == '\\') {
				i++
				cur.WriteByte(line[i])
			} else {
				cur.WriteByte(c)
			}
		case c == '"' || c == '\'':
			quote = c
			inArg = true
		case c == ' ' || c == '\t':
			if inArg {
				args = append(args, cur.String())
				cur.Reset()
				inArg = false
			}
		default:
			cur.WriteByte(c)
			inArg = true
		}
	}
	if inArg {
		args = append(args, cur.String())
	}
	return args
}

func extractApacheValue(line string) string {
	line = strings.TrimSpace(line)
	parts := strings.Fields(line)
	if len(parts) < 2 {
		return ""
	}
	arg := strings.TrimSpace(line[len(parts[0]):])
	quote := arg[0]
	if quote != '"' && quote != '\'' {
		return parts[1]
	}
	var value strings.Builder
	for i := 1; i < len(arg); i++ {
		if arg[i] == quote {
			break
		}
		if arg[i] == '\\' && i+1 < len(arg) && (arg[i+1] == quote || arg[i+1] == '\\') {
			i++
		}
		value.WriteByte(arg[i])
	}
	return value.String()
}

func convertApacheToYAML(vhosts []apacheVHost) string {
	var b strings.Builder
	merged := mergeApacheVHosts(vhosts)
	// A vhost without ServerName gets a placeholder host; two of them used to
	// share "example.com", which config validation rejects for the whole file
	// (F41004).
	hosts := make([]string, len(merged))
	occupied := map[string]bool{}
	for _, vh := range merged {
		if vh.serverName != "" {
			occupied[config.CanonicalHost(vh.serverName)] = true
		}
		for _, alias := range vh.aliases {
			occupied[config.CanonicalHost(alias)] = true
		}
	}
	placeholders := 0
	for i := range merged {
		// Redirecting the site to itself would never end: the vhost for HTTPS is
		// in another file. A ProxyPass answers before a Redirect does.
		vh := &merged[i]
		if vh.redirect.to != "" && (vh.redirect.toOwnHTTPS(*vh) || len(vh.proxyPass)+len(vh.locations) > 0) {
			vh.warnings = append(vh.warnings, vh.redirect.line)
			vh.redirect = apacheRedirect{}
		}
	}
	for i, vh := range merged {
		hosts[i] = vh.serverName
		if hosts[i] == "" {
			for {
				placeholders++
				candidate := "example.com"
				if placeholders > 1 {
					candidate = fmt.Sprintf("example-%d.com", placeholders)
				}
				if !occupied[config.CanonicalHost(candidate)] {
					hosts[i] = candidate
					occupied[config.CanonicalHost(candidate)] = true
					break
				}
			}
		}
	}
	for i, vh := range merged {
		host := hosts[i]
		if vh.serverName == "" {
			b.WriteString("# WARNING: not migrated, edit the host: " + host + ": the VirtualHost has no ServerName\n")
		}
		if vh.loopback {
			b.WriteString("# WARNING: not migrated, the site is NOT protected by it: " + host + ": <VirtualHost " + vh.listen + ">: only this machine could reach the site\n")
		}
		for _, w := range vh.warnings {
			b.WriteString("# WARNING: not migrated, the site is NOT protected by it: " + host + ": " + w + "\n")
		}
		for _, n := range vh.notes {
			b.WriteString("# WARNING: not migrated, behaviour differs after migration: " + host + ": " + n + "\n")
		}
	}
	// Debian enables mod_php in a file of its own, so its sites say nothing
	// about PHP (F73720).
	for i, vh := range merged {
		if !vh.php && len(vh.proxyPass) == 0 && vh.documentRoot != "" && vh.redirect.to == "" {
			b.WriteString("# NOTE: " + hosts[i] + " becomes a static site, which refuses .php files; if Apache runs PHP for the whole server (mods-enabled/php*), set type: php\n")
		}
	}
	b.WriteString("# Converted from Apache config by UWAS\n")
	b.WriteString("domains:\n")

	for i, vh := range merged {
		host := hosts[i]

		b.WriteString(fmt.Sprintf("  - host: %s\n", nginxmigrate.YAMLScalar(host)))
		if aliases := uniqueApacheAliases(host, vh.aliases); len(aliases) > 0 {
			b.WriteString("    aliases:\n")
			for _, a := range aliases {
				b.WriteString(fmt.Sprintf("      - %s\n", nginxmigrate.YAMLScalar(a)))
			}
		}

		// Determine type
		hasProxy := len(vh.proxyPass) > 0
		if vh.redirect.to != "" {
			// It answers before anything else of the vhost does.
			fmt.Fprintf(&b, "    type: redirect\n    redirect:\n      target: %s\n      status: %d\n      preserve_path: true\n", nginxmigrate.YAMLScalar(vh.redirect.to), vh.redirect.code)
			hasProxy, vh.php, vh.documentRoot, vh.indexFiles, vh.htaccess = false, false, "", nil, false
			vh.locations, vh.fileAliases, vh.tryFiles = nil, nil, ""
		}
		switch {
		case vh.redirect.to != "":
		case hasProxy:
			b.WriteString("    type: proxy\n")
		case vh.php:
			// A static site answers 403 for every .php file (F41000).
			b.WriteString("    type: php\n")
		default:
			b.WriteString("    type: static\n")
		}

		if vh.documentRoot != "" {
			b.WriteString(fmt.Sprintf("    root: %s\n", nginxmigrate.YAMLScalar(vh.documentRoot)))
		}
		if len(vh.indexFiles) > 0 {
			b.WriteString("    index_files:\n")
			for _, f := range vh.indexFiles {
				b.WriteString(fmt.Sprintf("      - %s\n", nginxmigrate.YAMLScalar(f)))
			}
		}
		if strings.HasPrefix(vh.tryFiles, "/") && !hasProxy {
			fmt.Fprintf(&b, "    try_files:\n      - $uri\n      - $uri/\n      - %s\n", nginxmigrate.YAMLScalar(vh.tryFiles))
		}
		if vh.htaccess && !hasProxy {
			b.WriteString("    htaccess:\n      mode: import\n")
		}

		// SSL
		if vh.sslEngine || vh.sslCertFile != "" {
			b.WriteString("    ssl:\n")
			if vh.sslCertFile != "" {
				b.WriteString("      mode: manual\n")
				b.WriteString(fmt.Sprintf("      cert: %s\n", nginxmigrate.YAMLScalar(vh.sslCertFile)))
				if vh.sslKeyFile != "" {
					b.WriteString(fmt.Sprintf("      key: %s\n", nginxmigrate.YAMLScalar(vh.sslKeyFile)))
				}
			} else {
				b.WriteString("      mode: auto\n")
			}
		} else if strings.Contains(vh.listen, "443") {
			b.WriteString("    ssl:\n")
			b.WriteString("      mode: auto\n")
		}

		if !hasProxy && vh.php && vh.phpFPM != "" {
			b.WriteString("    php:\n")
			b.WriteString(fmt.Sprintf("      fpm_address: %s\n", nginxmigrate.YAMLScalar(vh.phpFPM)))
		}

		// Proxy config
		if hasProxy {
			b.WriteString("    proxy:\n")
			if vh.websocket {
				b.WriteString("      websocket: true\n")
			}
			if vh.preserveHost {
				b.WriteString("      preserve_host: true\n")
			}
			b.WriteString("      upstreams:\n")
			for _, p := range vh.proxyPass {
				b.WriteString(fmt.Sprintf("        - address: %s\n", nginxmigrate.YAMLScalar(p.target)))
				if p.weight > 0 {
					b.WriteString(fmt.Sprintf("          weight: %d\n", p.weight))
				}
			}
		}

		// Path-scoped ProxyPass: only that prefix goes to the backend, the
		// rest of the vhost keeps being served from its root (F8601).
		if len(vh.locations)+len(vh.fileAliases) > 0 {
			b.WriteString("    locations:\n")
			for _, a := range vh.fileAliases {
				fmt.Fprintf(&b, "      - match: %s\n        root: %s\n", nginxmigrate.YAMLScalar(a.path), nginxmigrate.YAMLScalar(a.target))
			}
			for _, l := range vh.locations {
				b.WriteString(fmt.Sprintf("      - match: %s\n", nginxmigrate.YAMLScalar(l.path)))
				b.WriteString(fmt.Sprintf("        proxy_pass: %s\n", nginxmigrate.YAMLScalar(strings.TrimRight(l.target, "/"))))
				b.WriteString("        strip_prefix: true\n")
				if vh.preserveHost {
					b.WriteString("        preserve_host: true\n")
				}
			}
		}

		b.WriteString("\n")
	}

	return b.String()
}

// uniqueApacheAliases returns the aliases without repeats and without the
// primary host itself.
func uniqueApacheAliases(host string, aliases []string) []string {
	seen := map[string]bool{strings.ToLower(host): true}
	var out []string
	for _, a := range aliases {
		if k := strings.ToLower(a); !seen[k] {
			seen[k] = true
			out = append(out, a)
		}
	}
	return out
}
