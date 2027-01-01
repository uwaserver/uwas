// Package migrate converts third-party web server configs to UWAS domain YAML.
package migrate

import (
	"bufio"
	"fmt"
	"io"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/domainutil"
)

// NginxConfig holds parsed data from a single Nginx server block.
type NginxConfig struct {
	ServerNames []string // from server_name directive
	Root        string
	ListenPorts []string // raw listen values: "80", "443 ssl", etc.
	SSLCert     string
	SSLKey      string
	IndexFiles  []string
	Locations   []NginxLocation
	ProxyPass   string // server-level proxy_pass
	WebSocket   bool   // the Upgrade header is passed on to the backend (F73400)
	hostHeader  nginxHostHeader
	notes       []string // directives without a translation that protect nothing
	Return      string   // server-level return directive (e.g. "301 https://example.com$request_uri")
	TryFiles    []string
	// Warnings lists access-control directives the converter cannot express;
	// they are dropped from the output, so the operator must be told (F8900).
	Warnings []string

	// upstreams holds the "upstream NAME { … }" groups defined in the file, so
	// a "proxy_pass http://NAME" resolves to the group's servers (F40601).
	upstreams map[string]nginxUpstreamGroup
	vars      nginxVars // from "set" (F73679)
}

// nginxHostHeader is what the proxy_set_header directives of a block say about
// the Host header. Any of them in a block switches off those of the block around.
type nginxHostHeader struct {
	any      bool
	preserve bool // Host is the one the visitor asked for
}

func (h *nginxHostHeader) read(line string) (note string) {
	f := nginxFields(extractDirective(line, "proxy_set_header"))
	if len(f) != 2 {
		return ""
	}
	h.any = true
	switch strings.ToLower(f[0]) {
	case "host":
		h.preserve = f[1] == "$host" || f[1] == "$http_host" || strings.HasPrefix(f[1], "$host:") || f[1] == "$server_name"
		if h.preserve || f[1] == "$proxy_host" {
			return ""
		}
	case "upgrade", "connection", "x-real-ip", "x-forwarded-for", "x-forwarded-proto", "x-forwarded-host":
		return "" // UWAS sends them itself
	}
	return "proxy_set_header " + f[0] + " " + f[1]
}

// nginxNote names a directive that changes what visitors get and has no
// translation. It was dropped without a word.
func nginxNote(line string) string {
	for _, d := range []string{"add_header", "expires", "error_page", "sub_filter", "client_max_body_size"} {
		if val := extractDirective(line, d); val != "" && val != "off" {
			return d + " " + val
		}
	}
	return ""
}

// nginxVars holds the variables a block sets. One set to two values is "".
type nginxVars map[string]string

func (v *nginxVars) set(line string) {
	f := nginxFields(extractDirective(line, "set"))
	if len(f) != 2 || !strings.HasPrefix(f[0], "$") {
		return
	}
	if *v == nil {
		*v = nginxVars{}
	}
	if old, found := (*v)[f[0]]; found && old != f[1] {
		f[1] = ""
	}
	(*v)[f[0]] = f[1]
}

var nginxVarRe = regexp.MustCompile(`\$(?:\{\w+\}|\w+)`)
var nginxRedirectQueryRe = regexp.MustCompile(`\$is_args\$(?:args|query_string)\b`)

// expand replaces the variables in s that have one known value.
func (v nginxVars) expand(s string) string {
	return nginxVarRe.ReplaceAllStringFunc(s, func(name string) string {
		if val := v["$"+strings.Trim(name, "${}")]; val != "" {
			return val
		}
		return name
	})
}

// resolveNginxVars puts the values of "set" variables into the backend
// addresses: written as they are, "http://$app" was the address the converted
// site connected to (F73679). "$request_uri" after the backend is what a
// proxy_pass without a path sends.
func resolveNginxVars(cfg *NginxConfig) {
	expand := func(s string, vars ...nginxVars) string {
		for range 3 { // a value may name another variable
			for _, v := range vars {
				s = v.expand(s)
			}
		}
		for _, suffix := range []string{"$request_uri", "${request_uri}"} {
			if base, ok := strings.CutSuffix(s, suffix); ok && !proxyPassHasURI(base) {
				return base
			}
		}
		return s
	}
	cfg.ProxyPass = expand(cfg.ProxyPass, cfg.vars)
	for i := range cfg.Locations {
		loc := &cfg.Locations[i]
		loc.ProxyPass = expand(loc.ProxyPass, loc.vars, cfg.vars)
		loc.FastCGI = expand(loc.FastCGI, loc.vars, cfg.vars)
	}
}

// nginxUpstreamGroup is one parsed "upstream" block: the servers that take
// traffic (down and backup servers are left out) and its balancing method.
type nginxUpstreamGroup struct {
	Servers   []nginxUpstreamServer
	Algorithm string
	// FastCGI is the address a fastcgi_pass naming the group resolves to: its
	// first usable server, unix sockets included (F72831).
	FastCGI string
}

type nginxUpstreamServer struct {
	Address string
	Weight  int
}

// NginxLocation holds parsed data from a location block.
type NginxLocation struct {
	Path      string
	Modifier  string // ~, ~*, =, or empty
	ProxyPass string
	WebSocket bool // the Upgrade header is passed on to the backend (F73400)
	host      nginxHostHeader
	notes     []string
	FastCGI   string // fastcgi_pass value
	TryFiles  []string
	Return    string
	DenyAll   bool   // "deny all;" - the path must not be served
	Root      string // root inside the location (F42004)
	Alias     string // alias inside the location (F42004)
	Index     []string
	Warnings  []string

	vars nginxVars
}

// ParseNginx reads Nginx config from a reader and returns parsed server blocks.
// This is a pragmatic line-by-line parser that handles common patterns, not a
// full Nginx config parser.
func ParseNginx(reader io.Reader) ([]NginxConfig, error) {
	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("reading nginx config: %w", err)
	}
	text := joinNginxStatements(string(data))
	groups := parseNginxUpstreams(text)
	scanner := bufio.NewScanner(strings.NewReader(text))
	var configs []NginxConfig
	var current *NginxConfig
	var currentLoc *NginxLocation
	var outerLocs []*NginxLocation // locations currentLoc is nested in, outermost first
	skipDepth := 0                 // >0 while inside another block of a location

	// closeLocation completes currentLoc and returns to the one around it.
	closeLocation := func() {
		var outer *NginxLocation
		if n := len(outerLocs); n > 0 {
			outer, outerLocs = outerLocs[n-1], outerLocs[:n-1]
			scopeNestedLocation(currentLoc, outer)
		}
		current.Locations = append(current.Locations, *currentLoc)
		current.Warnings = append(current.Warnings, locationWarnings(*currentLoc)...)
		current.notes = append(current.notes, locationNotes(*currentLoc)...)
		currentLoc = outer
	}

	inServer := false
	inLocation := false
	braceDepth := 0
	ifDepth := 0 // >0 while inside an `if (...) { … }` block

	var defaults NginxConfig
	var httpWarnings []string // access rules that hold for every server (F73675)
	otherDepth := 0           // >0 while inside a block like map or events

	for scanner.Scan() {
		line := strings.TrimSpace(stripNginxComment(scanner.Text()))

		// Skip comments and empty lines
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		openBraces, closeBraces := nginxBraceCounts(line)

		// Detect server block start
		if !inServer && strings.HasPrefix(line, "server") && strings.Contains(line, "{") {
			inServer = true
			braceDepth = 1
			cfg := defaults
			cfg.ListenPorts = nil
			cfg.ServerNames = nil
			cfg.Warnings = nil
			current = &cfg
			// A one-line block ("server { listen 80; return 301 …; }") closes
			// itself on this line. Parse the directives before the closing
			// brace and complete the block here, or the block never closed:
			// every following line merged into it, later servers were
			// absorbed, and the incomplete config was dropped at EOF (the
			// same-line shape F8602 fixed for location blocks).
			if closeBraces > 0 {
				if start, end := strings.Index(line, "{"), strings.LastIndex(line, "}"); end > start {
					for _, part := range strings.Split(line[start+1:end], ";") {
						parseNginxServerDirective(current, part)
					}
				}
				configs = append(configs, *current)
				inServer = false
				current = nil
			}
			continue
		}

		if !inServer {
			// Outside any server block: only what restricts access matters.
			if otherDepth > 0 || (openBraces > closeBraces && !strings.HasPrefix(line, "http")) {
				otherDepth = max(otherDepth+openBraces-closeBraces, 0)
			} else if w := untranslatedAccessDirective(line); w != "" {
				httpWarnings = append(httpWarnings, "http "+w)
			} else if nginxUnquote(extractDirective(line, "deny")) == "all" {
				httpWarnings = append(httpWarnings, "http deny all")
			}
			if otherDepth == 0 && openBraces == 0 && closeBraces == 0 {
				switch {
				case extractDirective(line, "root") != "", extractDirective(line, "index") != "", extractDirective(line, "ssl_certificate") != "", extractDirective(line, "ssl_certificate_key") != "", extractDirective(line, "try_files") != "":
					parseNginxServerDirective(&defaults, line)
				}
			}
			continue
		}

		// Update brace depth
		braceDepth += openBraces - closeBraces

		// End of server block
		if braceDepth <= 0 {
			// A location still open here means the line closed BOTH blocks
			// at once ("…; } }").
			serverLevel := !inLocation
			inServer = false
			skipDepth = 0
			inLocation = false
			if current != nil {
				if serverLevel {
					// The server's last directive may share the closing-brace
					// line ("try_files $uri /index.html; }") — parse what
					// precedes the brace before closing, or it was silently
					// dropped (the same-line shapes F8602 and the location-end
					// fix covered for location blocks).
					if end := strings.Index(line, "}"); end > 0 {
						for _, part := range strings.Split(line[:end], ";") {
							parseNginxServerDirective(current, part)
						}
					}
				} else if currentLoc != nil {
					// The pending location's directives precede its own
					// closing brace on this line — parse and flush it, or
					// the whole location was silently lost.
					if end := strings.Index(line, "}"); end > 0 {
						for _, part := range strings.Split(line[:end], ";") {
							parseNginxLocationDirective(currentLoc, part)
						}
					}
					for currentLoc != nil {
						closeLocation()
					}
				}
				configs = append(configs, *current)
				current = nil
			}
			continue
		}

		// An `if (...) { … }` block is conditional: its directives (typically
		// `return 301 …`) must not be read as the server's own, which turned
		// the whole site into a redirect to itself (F54602). Skip the block
		// and say so.
		if ifDepth > 0 {
			ifDepth += openBraces - closeBraces
			continue
		}
		if nginxIfLine(line) && openBraces > 0 {
			if current != nil {
				current.Warnings = append(current.Warnings, "if block \""+line+"\" is conditional and was not converted")
			}
			if openBraces > closeBraces {
				ifDepth = openBraces - closeBraces
			}
			continue
		}

		// Detect location block
		if !inLocation && strings.HasPrefix(line, "location") && strings.Contains(line, "{") {
			mod, path := extractLocationModifierAndPath(line)
			loc := NginxLocation{Path: path, Modifier: mod}
			if closeBraces > 0 && openBraces <= closeBraces {
				// A one-line block ("location = /f { access_log off; }") is
				// complete here; staying "inside" it swallowed every
				// following server directive and location (F8602). Requiring
				// openBraces <= closeBraces prevents regex quantifiers such as
				// "{4}" from closing a multi-line location header (F72721).
				if end := strings.LastIndex(line, "}"); end > 0 {
					if open := strings.LastIndex(line[:end], "{"); open >= 0 {
						for _, part := range strings.Split(line[open+1:end], ";") {
							parseNginxLocationDirective(&loc, part)
						}
					}
				}
				if current != nil {
					current.Locations = append(current.Locations, loc)
					current.Warnings = append(current.Warnings, locationWarnings(loc)...)
					current.notes = append(current.notes, locationNotes(loc)...)
				}
				continue
			}
			inLocation = true
			currentLoc = &loc
			continue
		}

		// Inside location block
		if inLocation {
			// Another block of the location (limit_except, types, ...): its
			// directives are not the location's own (F72890).
			if skipDepth > 0 {
				skipDepth += openBraces - closeBraces
				continue
			}
			if openBraces > 0 && (strings.HasSuffix(line, "{") || strings.HasSuffix(line, "}")) {
				// A nested location is a location of its own. Read as part of
				// the outer one, its "deny all" blocked the whole outer path,
				// its closing brace ended the outer location and the rest of
				// that became server directives (F72890).
				if strings.HasPrefix(line, "location") {
					mod, path := extractLocationModifierAndPath(line)
					outerLocs = append(outerLocs, currentLoc)
					currentLoc = &NginxLocation{Path: path, Modifier: mod}
					if openBraces <= closeBraces {
						end := strings.LastIndex(line, "}")
						if open := strings.LastIndex(line[:end], "{"); open >= 0 {
							for _, part := range strings.Split(line[open+1:end], ";") {
								parseNginxLocationDirective(currentLoc, part)
							}
						}
						closeLocation()
					}
					continue
				}
				if strings.HasPrefix(line, "limit_except") {
					currentLoc.Warnings = append(currentLoc.Warnings, "limit_except block")
				}
				skipDepth = max(openBraces-closeBraces, 0)
				continue
			}
			if closeBraces > 0 && openBraces == 0 {
				// The block's last directive may share the closing-brace line
				// ("proxy_pass http://backend; }", "deny all; }") — parse what
				// precedes the brace before closing, or that directive was
				// silently dropped (the same-line shape F8602 fixed for the
				// block's start).
				if end := strings.Index(line, "}"); end > 0 && currentLoc != nil {
					for _, part := range strings.Split(line[:end], ";") {
						parseNginxLocationDirective(currentLoc, part)
					}
				}
				// End of location block, and of the ones around it when their
				// braces share the line
				for ; closeBraces > 0 && currentLoc != nil; closeBraces-- {
					closeLocation()
				}
				inLocation = currentLoc != nil
				continue
			}

			if currentLoc != nil {
				parseNginxLocationDirective(currentLoc, line)
			}
			continue
		}

		// Server-level directives
		parseNginxServerDirective(current, line)
	}

	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("reading nginx config: %w", err)
	}

	if inServer || currentLoc != nil {
		return nil, fmt.Errorf("reading nginx config: unfinished server or location block")
	}
	for i := range configs {
		// A certificate of the http block means nothing to a server without TLS.
		if c := &configs[i]; defaults.SSLCert != "" && c.SSLCert == defaults.SSLCert && !hasSSLListen(c.ListenPorts) {
			c.SSLCert, c.SSLKey = "", ""
		}
		if len(groups) > 0 {
			configs[i].upstreams = groups
		}
		configs[i].Warnings = append(configs[i].Warnings, httpWarnings...)
		resolveNginxVars(&configs[i])
	}
	return configs, nil
}

// nginxBraceCounts counts block delimiters, excluding argument literals,
// variable braces and regex repetitions.
func nginxBraceCounts(line string) (open, close int) {
	var quote byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		if c == '\\' {
			i++
			continue
		}
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		if (c == '"' || c == '\'') && (i == 0 || strings.ContainsAny(line[i-1:i], " \t(")) {
			quote = c // inside a word it is data, as for splitNginxStatements
			continue
		}
		if c == '{' {
			if i > 0 && line[i-1] == '$' {
				if n := strings.IndexByte(line[i:], '}'); n >= 0 {
					i += n
					continue
				}
			}
			if m := nginxRepeatRe.FindString(line[i:]); m != "" {
				i += len(m) - 1
				continue
			}
			open++
		} else if c == '}' {
			close++
		}
	}
	return
}

// joinNginxStatements returns text without comments and with every statement on
// a line of its own, those that span lines joined into one: nginx ends a directive at ";" and a block
// header at "{", not at the line end. Read line by line, the names on the
// second line of a server_name were lost, and a location whose "{" stands on
// the next line had its directives applied to the whole server (F72891).
func joinNginxStatements(text string) string {
	var b strings.Builder
	pending := ""
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(stripNginxComment(line))
		if line == "" {
			continue
		}
		if pending != "" {
			line = pending + " " + line
		}
		if pending = line; strings.ContainsAny(line[len(line)-1:], ";{}") {
			splitNginxStatements(&b, line)
			pending = ""
		}
	}
	splitNginxStatements(&b, pending)
	return b.String()
}

// nginxRepeatRe is a regex repetition such as "{4}" or "{2,}", whose braces are
// no block's.
var nginxRepeatRe = regexp.MustCompile(`^\{\d+(,\d*)?\}`)

// splitNginxStatements writes the statements of one line to b, a line each: of
// "listen 80; server_name a.test; root /srv;" only the first was read, and the
// site lost its name (F73330). An if block that closes on the line stays whole,
// for the warning about it to show what it did.
func splitNginxStatements(b *strings.Builder, line string) {
	start := 0
	emit := func(end int) {
		if s := strings.TrimSpace(line[start:end]); s != "" {
			b.WriteString(s)
			b.WriteByte('\n')
		}
		start = end
	}
	for i := 0; i < len(line); i++ {
		switch c := line[i]; c {
		case '\\':
			i++
		case '"', '\'':
			if i > start && !strings.ContainsAny(line[i-1:i], " \t(") {
				continue // nginx: a quote inside a word is data
			}
			for i++; i < len(line) && line[i] != c; i++ {
				if line[i] == '\\' {
					i++
				}
			}
		case ';':
			emit(i + 1)
		case '}':
			emit(i)
			emit(i + 1)
		case '{':
			if i > 0 && line[i-1] == '$' { // ${name}
				if n := strings.IndexByte(line[i:], '}'); n > 0 {
					i += n
				}
				continue
			}
			if m := nginxRepeatRe.FindString(line[i:]); m != "" {
				i += len(m) - 1
				continue
			}
			if nginxIfLine(strings.TrimSpace(line[start:i])) {
				depth := 0
				for j := i; j < len(line); j++ {
					if line[j] == '{' {
						depth++
					} else if line[j] == '}' {
						if depth--; depth == 0 {
							i = j
							break
						}
					}
				}
			}
			emit(i + 1)
		}
	}
	emit(len(line))
}

// scopeNestedLocation limits a regex location to what holds outside the
// location around it. nginx tries it only for paths of the outer location; as a
// location of its own it would apply to the whole site, so what it does is
// reported instead of carried over. fastcgi_pass stays: it names the PHP address.
func scopeNestedLocation(loc, outer *NginxLocation) {
	if (loc.Modifier != "~" && loc.Modifier != "~*") || (outer.Path == "/" && (outer.Modifier == "" || outer.Modifier == "^~")) {
		return
	}
	drop := func(directive string) {
		loc.Warnings = append(loc.Warnings, directive+" (inside location "+outer.Path+")")
	}
	for _, d := range []struct {
		name string
		val  *string
	}{{"proxy_pass", &loc.ProxyPass}, {"return", &loc.Return}, {"root", &loc.Root}, {"alias", &loc.Alias}} {
		if *d.val != "" {
			drop(d.name + " " + *d.val)
			*d.val = ""
		}
	}
	if loc.DenyAll {
		drop("deny all")
		loc.DenyAll = false
	}
}

// ConvertToUWAS converts parsed NginxConfig blocks to UWAS Domain configs.
func ConvertToUWAS(configs []NginxConfig) []config.Domain {
	domains, _ := convertNginx(configs)
	return domains
}

// convertNginx is ConvertToUWAS plus what was left out because another server
// has the same name.
func convertNginx(configs []NginxConfig) ([]config.Domain, []string) {
	domains := make([]config.Domain, 0, len(configs))
	placeholders := nginxPlaceholderNames(configs)

	for i, nc := range configs {
		nc = liftRootLocation(nc)
		d := config.Domain{}

		// Host and aliases. A catch-all or nameless server gets a placeholder
		// host; each one needs its own, or config validation rejects the file
		// for the duplicate (F41102).
		if len(nc.ServerNames) > 0 && nc.ServerNames[0] != "_" {
			d.Host = nc.ServerNames[0]
			if len(nc.ServerNames) > 1 {
				d.Aliases = nc.ServerNames[1:]
			}
		} else {
			d.Host = placeholders[i]
			if len(nc.ServerNames) > 1 {
				d.Aliases = nc.ServerNames[1:]
			}
		}

		// Root
		d.Root = nc.Root

		// Index files
		if len(nc.IndexFiles) > 0 {
			d.IndexFiles = nc.IndexFiles
		}

		// SSL
		if nc.SSLCert != "" {
			d.SSL = config.SSLConfig{
				Mode: "manual",
				Cert: nc.SSLCert,
				Key:  nc.SSLKey,
			}
		} else if hasSSLListen(nc.ListenPorts) {
			d.SSL = config.SSLConfig{
				Mode: "auto",
			}
		}

		// Determine type based on directives. A site that keeps its own content
		// and proxies only some paths stays static/php with path-scoped
		// proxies (F40602).
		domainType, proxied, _ := splitProxies(nc)
		d.Type = domainType
		if domainType != "redirect" {
			for _, i := range nginxLocationOrder(nc.Locations) {
				loc := nc.Locations[i]
				if lc, ok := proxied[i]; ok {
					d.Locations = append(d.Locations, lc)
				} else if lc, ok, _ := locationRedirectConfig(loc); ok {
					d.Locations = append(d.Locations, lc)
				} else if lc, ok, _ := locationRootConfig(loc); ok {
					d.Locations = append(d.Locations, lc)
				} else if domainType == "proxy" && nc.Root != "" && servesOwnFiles(loc) {
					// nginx answers "location /static/ { expires 30d; }" from the
					// server's root; the proxy would get it instead (F73290).
					loc.Root = nc.Root
					if lc, ok, _ := locationRootConfig(loc); ok {
						d.Locations = append(d.Locations, lc)
					}
				}
			}
		}

		switch domainType {
		case "php":
			d.PHP = buildPHPConfig(nc)
		case "proxy":
			d.Proxy = buildProxyConfig(mainProxyOnly(nc))
		case "redirect":
			d.Redirect = buildRedirectConfig(nc)
			// A return of the server answers before any location is looked at;
			// one in "location /" leaves the other locations theirs (F73854).
			if code, _ := parseReturnDirective(nc.Return); !isRedirectCode(code) {
				for _, i := range nginxLocationOrder(nc.Locations) {
					if lc, ok := proxied[i]; ok {
						d.Locations = append(d.Locations, lc)
					} else if lc, ok, _ := locationRedirectConfig(nc.Locations[i]); ok {
						d.Locations = append(d.Locations, lc)
					} else if lc, ok, _ := locationRootConfig(nc.Locations[i]); ok {
						d.Locations = append(d.Locations, lc)
					}
				}
			}
		}

		// try_files / SPA mode
		tryFiles := collectTryFiles(nc)
		if len(tryFiles) > 0 {
			// Detect SPA mode: try_files ending with /index.html. A /index.php
			// front controller is not SPA mode: spa_mode makes the static
			// handler fall back to /index.html and ignore try_files (F3800).
			last := tryFiles[len(tryFiles)-1]
			baseLast := strings.SplitN(last, "?", 2)[0]
			if baseLast == "/index.html" {
				d.SPAMode = true
			}
			d.TryFiles = tryFiles
		}

		// "location /private/ { deny all; }": nothing under the path may be
		// served. blocked_paths is a substring match, so a prefix, exact or ^~
		// path carries over; a regex location has no equivalent and is not
		// translated.
		for _, loc := range nc.Locations {
			if loc.DenyAll && loc.Modifier != "~" && loc.Modifier != "~*" && loc.Path != "" && loc.Path != "/" {
				d.Security.BlockedPaths = append(d.Security.BlockedPaths, loc.Path)
			}
		}

		domains = append(domains, d)
	}

	return dropShadowedHTTPSRedirects(domains)
}

// liftRootLocation gives the server the root and index files that stand inside
// its "location /", as in nginx's own default config (F73183).
func liftRootLocation(nc NginxConfig) NginxConfig {
	for _, loc := range nc.Locations {
		if loc.Path != "/" || (loc.Modifier != "" && loc.Modifier != "^~") {
			continue
		}
		if nc.Root == "" && loc.ProxyPass == "" && loc.FastCGI == "" {
			if nc.Root = loc.Root; nc.Root == "" {
				nc.Root = loc.Alias
			}
		}
		if len(nc.IndexFiles) == 0 {
			nc.IndexFiles = loc.Index
		}
	}
	return nc
}

// splitProxies returns the domain type and the proxied locations, by index, that
// are carried over as path-scoped proxies. A server with its own content whose
// proxied locations are all plain paths stays static or php (F40602). Otherwise
// the site is one proxy, and a location with a backend of its own keeps it:
// put into one pool, every request went to any of the backends (F73290).
// dropped names the locations that could not be carried over.
func splitProxies(nc NginxConfig) (domainType string, proxied map[int]config.LocationConfig, dropped []string) {
	// A server return runs before location selection; its proxies are unreachable.
	if code, _ := parseReturnDirective(nc.Return); isRedirectCode(code) {
		return "redirect", nil, nil
	}
	if locs, rest, ok := pathScopedProxies(nc); ok {
		if t := determineDomainType(rest); t == "static" || t == "php" || t == "redirect" {
			return t, locs, nil
		}
	}
	domainType = determineDomainType(nc)
	if domainType != "proxy" {
		return domainType, nil, nil
	}
	main := mainProxyLocation(nc)
	target := nc.ProxyPass
	if main >= 0 {
		target = nc.Locations[main].ProxyPass
	}
	proxied = map[int]config.LocationConfig{}
	for i, loc := range nc.Locations {
		if loc.ProxyPass == "" || i == main || (loc.ProxyPass == target && !proxyPassHasURI(target)) {
			continue
		}
		if lc, ok := proxyLocationConfig(nc, loc); ok {
			proxied[i] = lc
			continue
		}
		dropped = append(dropped, strings.TrimSpace("location "+loc.Modifier)+" "+loc.Path+": proxy_pass "+loc.ProxyPass+" not migrated")
	}
	return domainType, proxied, dropped
}

// mainProxyLocation is the index of the location that answers for the whole
// site: "/", else a named one ("try_files $uri @app"), else the first. It is -1
// when the server itself has the proxy_pass.
func mainProxyLocation(nc NginxConfig) int {
	if nc.ProxyPass != "" {
		return -1
	}
	named, first := -1, -1
	for i, loc := range nc.Locations {
		switch {
		case loc.ProxyPass == "":
		case loc.Path == "/" && (loc.Modifier == "" || loc.Modifier == "^~"):
			return i
		case named < 0 && strings.HasPrefix(loc.Path, "@"):
			named = i
		case first < 0:
			first = i
		}
	}
	if named >= 0 {
		return named
	}
	return first
}

// mainProxyOnly is nc with the proxy_pass of the whole site as its only one.
func mainProxyOnly(nc NginxConfig) NginxConfig {
	if i := mainProxyLocation(nc); i >= 0 {
		nc.ProxyPass = nc.Locations[i].ProxyPass
		nc.hostHeader.preserve = nc.preservesHost(nc.Locations[i])
	}
	// Locations with the same target are served by it too.
	for _, loc := range nc.Locations {
		nc.WebSocket = nc.WebSocket || loc.WebSocket && loc.ProxyPass == nc.ProxyPass
	}
	nc.Locations = nil
	return nc
}

// preservesHost reports whether loc passes the visitor's Host on.
func (nc NginxConfig) preservesHost(loc NginxLocation) bool {
	if loc.host.any {
		return loc.host.preserve
	}
	return nc.hostHeader.preserve
}

func proxyPassHasURI(raw string) bool {
	_, rest, ok := strings.Cut(raw, "://")
	return ok && strings.Contains(rest, "/")
}

// servesOwnFiles reports a location that only tunes how files are served
// (expires, access_log, ...) and names no other source for them.
func servesOwnFiles(loc NginxLocation) bool {
	return loc.ProxyPass == "" && loc.FastCGI == "" && loc.Return == "" && loc.Root == "" && loc.Alias == "" &&
		len(loc.TryFiles) == 0 && !loc.DenyAll && len(loc.Warnings) == 0
}

// nginxLocationOrder returns the indexes of locs in the order UWAS has to try
// them: it takes the first match, while nginx prefers an exact location, then a
// "^~" prefix, then the regexes in file order, then the longest prefix. In file
// order "/app/" hid "/app/static/" (F73291).
func nginxLocationOrder(locs []NginxLocation) []int {
	var classes [4][]int
	for i, loc := range locs {
		class := 3
		switch loc.Modifier {
		case "=":
			class = 0
		case "^~":
			class = 1
		case "~", "~*":
			classes[2] = append(classes[2], i)
			continue
		}
		// Before the first shorter prefix that covers it; the rest stays as written.
		at := slices.IndexFunc(classes[class], func(j int) bool { return strings.HasPrefix(loc.Path, locs[j].Path) })
		if at < 0 {
			at = len(classes[class])
		}
		classes[class] = slices.Insert(classes[class], at, i)
	}
	return slices.Concat(classes[:]...)
}

// pathScopedProxies handles "root …; location /api/ { proxy_pass … }": a
// server with its own content whose proxied locations are all plain prefix
// paths. It returns the path-scoped proxies by location index and the server
// with those proxy targets removed, so the domain type follows what is left
// (static, php, or a redirect in location /). A root redirect supplies its
// own fallback without a filesystem root. ok is false for a proxied "/",
// an unsupported location target, or a server-level proxy_pass.
func pathScopedProxies(nc NginxConfig) (locs map[int]config.LocationConfig, rest NginxConfig, ok bool) {
	if nc.ProxyPass != "" {
		return nil, nc, false
	}
	if nc.Root == "" && !slices.ContainsFunc(nc.Locations, func(loc NginxLocation) bool {
		if loc.Path != "/" || (loc.Modifier != "" && loc.Modifier != "^~") {
			return false
		}
		code, _ := parseReturnDirective(loc.Return)
		return isRedirectCode(code)
	}) {
		return nil, nc, false
	}
	rest = nc
	rest.Locations = make([]NginxLocation, len(nc.Locations))
	copy(rest.Locations, nc.Locations)
	locs = map[int]config.LocationConfig{}
	for i, loc := range nc.Locations {
		if loc.ProxyPass == "" {
			continue
		}
		lc, found := proxyLocationConfig(nc, loc)
		if !found {
			return nil, nc, false
		}
		locs[i] = lc
		rest.Locations[i].ProxyPass = ""
	}
	return locs, rest, len(locs) > 0
}

// nginxLocationMatch turns a location's modifier and path into a UWAS location
// match: a prefix path as is, an exact "= /x" as the anchored regex ~^/x$, and a
// regex ("~" / "~*") with the same marker UWAS uses. isPrefix reports a plain
// prefix path; ok is false for a catch-all "/" (it names the whole site) and
// for anything that is not a path.
func nginxLocationMatch(loc NginxLocation) (match string, isPrefix, ok bool) {
	switch loc.Modifier {
	case "", "^~":
		if !strings.HasPrefix(loc.Path, "/") || loc.Path == "/" {
			return "", false, false
		}
		return loc.Path, true, true
	case "=":
		if !strings.HasPrefix(loc.Path, "/") {
			return "", false, false
		}
		return "~^" + regexp.QuoteMeta(loc.Path) + "$", false, true
	case "~", "~*":
		if loc.Path == "" {
			return "", false, false
		}
		return loc.Modifier + loc.Path, false, true
	}
	return "", false, false
}

// proxyLocationConfig builds the path-scoped proxy of one location. A regex or
// exact location cannot carry a proxy_pass URI (nginx forbids it for regex and
// UWAS strips only prefixes), so those must name a bare backend.
func proxyLocationConfig(nc NginxConfig, loc NginxLocation) (config.LocationConfig, bool) {
	match, isPrefix, ok := nginxLocationMatch(loc)
	if !ok {
		return config.LocationConfig{}, false
	}
	target, strip := locationProxyTarget(nc, loc.ProxyPass)
	if loc.Modifier == "=" && strip {
		// "location = /ping { proxy_pass http://h/ping; }" keeps the path.
		if base, same := strings.CutSuffix(target, strings.TrimRight(loc.Path, "/")); same && !strings.HasSuffix(loc.Path, "/") {
			target, strip = base, false
		}
	}
	if !isPrefix && strip {
		return config.LocationConfig{}, false
	}
	return config.LocationConfig{Match: match, ProxyPass: target, StripPrefix: strip, PreserveHost: nc.preservesHost(loc)}, true
}

// locationRootConfig turns "location /static/ { root /var/www/app; }" or an
// alias location into a path-scoped static root. UWAS strips the matched
// prefix of a prefix location before joining it to the location root, which is
// nginx's alias semantics; nginx's root appends the whole URI, so the prefix is
// added to the root. A regex or exact location keeps the full path in UWAS, so
// a root maps directly. An alias on a regex or exact location needs the
// capture group and cannot be carried; the third result says so (F42004).
func locationRootConfig(loc NginxLocation) (lc config.LocationConfig, ok bool, unsupported string) {
	if loc.ProxyPass != "" || loc.Return != "" || loc.FastCGI != "" || (loc.Root == "" && loc.Alias == "") {
		return lc, false, ""
	}
	match, isPrefix, matchOK := nginxLocationMatch(loc)
	if !matchOK {
		return lc, false, ""
	}
	switch {
	case loc.Alias != "" && !isPrefix:
		return lc, false, "location " + loc.Modifier + " " + loc.Path + " uses alias, which cannot be carried for a regex or exact location; not migrated"
	case loc.Alias != "":
		return config.LocationConfig{Match: match, Root: strings.TrimRight(loc.Alias, "/")}, true, ""
	case isPrefix:
		return config.LocationConfig{Match: match, Root: strings.TrimRight(loc.Root, "/") + strings.TrimSuffix(loc.Path, "/")}, true, ""
	}
	return config.LocationConfig{Match: match, Root: loc.Root}, true, ""
}

// locationRedirectConfig turns "location /old/ { return 301 /new/; }" into a
// path-scoped redirect. Only a location that is not the catch-all can be one
// (the catch-all makes the whole site a redirect). The target must be fixed:
// one that uses a request variable cannot be carried, and the third result
// says so, so the caller can report it (F41100).
func locationRedirectConfig(loc NginxLocation) (lc config.LocationConfig, ok bool, unsupported string) {
	if loc.Return == "" {
		return lc, false, ""
	}
	code, target := parseReturnDirective(loc.Return)
	switch code {
	case 301, 302, 307, 308:
	default:
		return lc, false, ""
	}
	match, _, found := nginxLocationMatch(loc)
	if !found {
		return lc, false, "" // the catch-all: the site itself is the redirect
	}
	if strings.Contains(target, "$") {
		return lc, false, "location " + loc.Path + ": return " + strings.TrimSpace(loc.Return)
	}
	return config.LocationConfig{Match: match, Redirect: target, RedirectCode: code}, true, ""
}

// locationProxyTarget converts a location's proxy_pass to the UWAS form: the
// base URL the request path is appended to, and whether the location prefix is
// stripped first. nginx replaces the matched prefix by the URI part of
// proxy_pass ("http://h/" or "http://h/app/") and passes the request path
// unchanged when there is none. A name that is an upstream group resolves to
// its first server (a location proxy has a single backend).
func locationProxyTarget(nc NginxConfig, raw string) (target string, strip bool) {
	scheme, rest, ok := strings.Cut(raw, "://")
	if !ok {
		return raw, false
	}
	host, uri := rest, ""
	if i := strings.Index(rest, "/"); i >= 0 {
		host, uri = rest[:i], rest[i:]
	}
	if g, found := nc.upstreams[host]; found && len(g.Servers) > 0 {
		host = g.Servers[0].Address
	}
	if uri == "" {
		return scheme + "://" + host, false
	}
	return scheme + "://" + host + strings.TrimRight(uri, "/"), true
}

// dropShadowedHTTPSRedirects takes from the redirect servers the names another
// migrated server answers for, and removes a server that has none left: two
// domains with one name fail config validation. It does so for redirects to
// HTTPS, which a domain with TLS does by itself (F8604), and for those between
// a name and its www form, which are one domain with canonical_host (F73182).
// A server without any content goes the same way: certbot rewrites the port 80
// server into redirects inside if blocks and a final "return 404" (F73293).
//
// Two servers with content and one name, the usual port 80 and 443 pair, are one
// domain, the one with TLS (F73678). warnings names a server lost that way whose
// settings differ.
func dropShadowedHTTPSRedirects(domains []config.Domain) (_ []config.Domain, warnings []string) {
	empty := func(d config.Domain) bool {
		return d.Type == "static" && d.Root == "" && len(d.Locations) == 0
	}
	// A site goes before a redirect, one with TLS before a plain one, and an
	// earlier one before a later one.
	rank := func(d config.Domain) int {
		switch {
		case empty(d):
			return -1
		case d.Type != "redirect" && d.SSL.Mode != "":
			return 3
		case d.Type != "redirect":
			return 2
		case d.SSL.Mode != "":
			return 1
		}
		return 0
	}
	names := func(d config.Domain) []string { return append([]string{d.Host}, d.Aliases...) }
	owner := map[string]int{}
	for i, d := range domains {
		for _, n := range names(d) {
			key := nginxNameKey(n)
			if j, taken := owner[key]; !taken || rank(d) > rank(domains[j]) {
				owner[key] = i
			}
		}
	}
	drop := make([]bool, len(domains))
	for i, d := range domains {
		if empty(d) {
			// All its names, or none: it says nothing about the others.
			drop[i] = !slices.ContainsFunc(names(d), func(n string) bool { return owner[nginxNameKey(n)] == i })
			continue
		}
		if d.Type != "redirect" {
			var left []string
			for _, n := range names(d) {
				j := owner[nginxNameKey(n)]
				if j == i {
					left = append(left, n)
				} else if w := n + ": another server of this name has other settings; only one was migrated"; !sameNginxSite(d, domains[j]) && !slices.Contains(warnings, w) {
					warnings = append(warnings, w)
				}
			}
			if len(left) == 0 {
				drop[i] = true
			} else {
				domains[i].Host, domains[i].Aliases = left[0], left[1:]
			}
			continue
		}
		scheme, target, _ := strings.Cut(strings.ToLower(d.Redirect.Target), "://")
		target, _, _ = strings.Cut(target, "/")
		var left []string
		for _, n := range names(d) {
			key := nginxNameKey(n)
			toSelf := nginxNameKey(target) == key
			j := owner[key]
			if j == i || (scheme != "https" && !toSelf) {
				left = append(left, n)
				continue
			}
			switch served := names(domains[j]); {
			case !toSelf:
			case strings.HasPrefix(target, "www."):
				domains[j].CanonicalHost = "www"
			case !strings.EqualFold(n, target) && !slices.ContainsFunc(served, func(s string) bool { return strings.EqualFold(s, n) }):
				// The www name only redirected; unset, it would serve the site.
				domains[j].CanonicalHost = "apex"
			}
		}
		if len(left) == 0 {
			drop[i] = true
			continue
		}
		domains[i].Host, domains[i].Aliases = left[0], left[1:]
	}
	out := domains[:0:0]
	for i, d := range domains {
		if !drop[i] {
			out = append(out, d)
		}
	}
	return out, warnings
}

// sameNginxSite reports whether two domains differ in name and TLS only.
func sameNginxSite(a, b config.Domain) bool {
	for _, d := range []*config.Domain{&a, &b} {
		d.Host, d.Aliases, d.CanonicalHost, d.SSL = "", nil, "", config.SSLConfig{}
	}
	return reflect.DeepEqual(a, b)
}

// nginxNameKey follows the loader's www and IDN equivalence for comparisons.
func nginxNameKey(name string) string {
	for i := 0; i < len(name); i++ {
		if name[i] >= 0x80 {
			return domainutil.CanonicalDomainHostname(config.CanonicalHost(name))
		}
	}
	return domainutil.CanonicalDomainHostname(name)
}

// nginxPlaceholderNames allocates names against every configured host/alias,
// before conversion can fold domains or drop names. Warnings use the same plan.
func nginxPlaceholderNames(configs []NginxConfig) []string {
	needed := false
	for i := range configs {
		if len(configs[i].ServerNames) == 0 || configs[i].ServerNames[0] == "_" {
			needed = true
			break
		}
	}
	if !needed {
		return nil
	}
	names := make([]string, len(configs))
	occupied := map[string]bool{}
	for _, nc := range configs {
		for _, name := range nc.ServerNames {
			if name != "_" {
				occupied[nginxNameKey(name)] = true
			}
		}
	}
	next := 1
	for i, nc := range configs {
		if len(nc.ServerNames) > 0 && nc.ServerNames[0] != "_" {
			continue
		}
		for {
			candidate := nginxPlaceholderHost(next)
			next++
			key := nginxNameKey(candidate)
			if !occupied[key] {
				names[i] = candidate
				occupied[key] = true
				break
			}
		}
	}
	return names
}

// nginxPlaceholderHost is the host given to the n-th server that has no usable
// server_name.
func nginxPlaceholderHost(n int) string {
	if n <= 1 {
		return "example.com"
	}
	return fmt.Sprintf("example-%d.com", n)
}

// NginxNotePrefix begins the lines about dropped directives that protect nothing.
const NginxNotePrefix = "# WARNING: not migrated, behaviour differs after migration: "

// NginxToYAML is a convenience function that parses Nginx config, converts to
// UWAS domains, and marshals to minimal, clean YAML (no zero-value fields).
func NginxToYAML(reader io.Reader) (string, error) {
	yaml, warnings, notes, err := nginxToYAML(reader)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, w := range warnings {
		b.WriteString("# WARNING: not migrated, the site is NOT protected by it: " + w + "\n")
	}
	for _, n := range notes {
		b.WriteString(NginxNotePrefix + n + "\n")
	}
	return b.String() + yaml, nil
}

// NginxToYAMLWithWarnings is NginxToYAML plus the access-control directives
// that could not be translated and were dropped (F8900). Such a site is more
// open after migration than before, so callers must show the list.
func NginxToYAMLWithWarnings(reader io.Reader) (string, []string, error) {
	yaml, warnings, _, err := nginxToYAML(reader)
	return yaml, warnings, err
}

// nginxToYAML also returns notes: dropped directives that protect nothing.
func nginxToYAML(reader io.Reader) (yaml string, warnings, notes []string, err error) {
	configs, err := ParseNginx(reader)
	if err != nil {
		return "", nil, nil, err
	}
	if len(configs) == 0 {
		return "", nil, nil, fmt.Errorf("no server blocks found")
	}

	placeholders := nginxPlaceholderNames(configs)
	for i, nc := range configs {
		name := "_"
		if len(nc.ServerNames) > 0 {
			name = nc.ServerNames[0]
		}
		for _, w := range nc.Warnings {
			warnings = append(warnings, name+": "+w)
		}
		for _, n := range nc.notes {
			notes = append(notes, name+": "+n)
		}
		domainType, _, dropped := splitProxies(nc)
		for _, w := range dropped {
			warnings = append(warnings, name+": "+w)
		}
		if proxiesToUnixSocket(nc, nc.ProxyPass) {
			warnings = append(warnings, name+": proxy_pass "+nc.ProxyPass+" "+unixSocketNote)
		}
		if nginxVarRe.MatchString(nc.ProxyPass) {
			warnings = append(warnings, name+": proxy_pass "+nc.ProxyPass+" "+proxyVariableNote)
		}
		if w := loopbackListen(nc.ListenPorts); w != "" {
			warnings = append(warnings, name+": "+w)
		}
		for _, loc := range nc.Locations {
			for _, target := range []string{loc.ProxyPass, loc.FastCGI} {
				if nginxVarRe.MatchString(target) {
					warnings = append(warnings, name+": location "+loc.Path+": "+target+" "+proxyVariableNote)
				}
			}
			if proxiesToUnixSocket(nc, loc.ProxyPass) {
				warnings = append(warnings, name+": location "+loc.Path+": proxy_pass "+loc.ProxyPass+" "+unixSocketNote)
			}
			if _, _, unsupported := locationRedirectConfig(loc); unsupported != "" {
				warnings = append(warnings, name+": "+unsupported)
			}
			if _, _, unsupported := locationRootConfig(loc); unsupported != "" {
				warnings = append(warnings, name+": "+unsupported)
			}
		}
		if domainType == "redirect" {
			if r := buildRedirectConfig(nc); strings.Contains(r.Target, "$") {
				warnings = append(warnings, fmt.Sprintf("%s: return %d %s uses a variable that cannot be carried over; edit redirect.target", name, r.Status, r.Target))
			}
		}
		for _, loc := range nc.Locations {
			if loc.Path == "/" && loc.Root != "" && nc.Root != "" && loc.Root != nc.Root {
				warnings = append(warnings, name+": location / has its own root "+loc.Root+"; the site uses "+nc.Root)
			}
		}
		if name == "_" {
			warnings = append(warnings, name+": no usable server_name; the host was set to the placeholder "+placeholders[i]+", edit it")
		}
	}
	domains, lost := convertNginx(configs)
	return domainsToYAML(domains), append(warnings, lost...), notes, nil
}

const proxyVariableNote = "uses a variable, which cannot be carried over; edit the address"

// loopbackListen reports a server only this machine could reach, for example
// behind another proxy. UWAS serves every domain on its public ports (F73676).
func loopbackListen(listens []string) string {
	for _, l := range listens {
		addr := nginxUnquote(append(strings.Fields(l), "")[0])
		if !LoopbackAddress(addr) {
			return ""
		}
	}
	if len(listens) == 0 {
		return ""
	}
	return "listen " + strings.Join(listens, ", listen ") + ": only this machine could reach the site"
}

// LoopbackAddress reports a listen address other machines cannot reach.
func LoopbackAddress(addr string) bool {
	return strings.HasPrefix(addr, "127.") || strings.HasPrefix(addr, "[::1]") || strings.HasPrefix(addr, "unix:") ||
		addr == "localhost" || strings.HasPrefix(addr, "localhost:")
}

const unixSocketNote = "goes to a unix socket, which UWAS cannot connect to; let the application listen on a TCP port and edit the address"

// proxiesToUnixSocket reports a proxy_pass whose only backends are unix sockets.
// The converted site answered 502 and nothing said why (F73340).
func proxiesToUnixSocket(nc NginxConfig, target string) bool {
	_, rest, _ := strings.Cut(target, "://")
	if strings.HasPrefix(rest, "unix:") {
		return true
	}
	host, _, _ := strings.Cut(rest, "/")
	g, found := nc.upstreams[host]
	return found && len(g.Servers) == 0 && strings.HasPrefix(g.FastCGI, "unix:")
}

// domainsToYAML generates clean, minimal YAML output for converted domains.
func domainsToYAML(domains []config.Domain) string {
	var b strings.Builder
	b.WriteString("# Converted from Nginx config by UWAS\n")
	b.WriteString("domains:\n")

	for _, d := range domains {
		fmt.Fprintf(&b, "  - host: %s\n", yamlScalar(d.Host))
		fmt.Fprintf(&b, "    type: %s\n", yamlScalar(d.Type))
		if d.Root != "" {
			fmt.Fprintf(&b, "    root: %s\n", yamlScalar(d.Root))
		}
		if len(d.Aliases) > 0 {
			b.WriteString("    aliases:\n")
			for _, a := range d.Aliases {
				fmt.Fprintf(&b, "      - %s\n", yamlScalar(a))
			}
		}
		if d.CanonicalHost != "" {
			fmt.Fprintf(&b, "    canonical_host: %s\n", yamlScalar(d.CanonicalHost))
		}
		if len(d.IndexFiles) > 0 {
			b.WriteString("    index_files:\n")
			for _, f := range d.IndexFiles {
				fmt.Fprintf(&b, "      - %s\n", yamlScalar(f))
			}
		}
		if d.SSL.Mode != "" {
			b.WriteString("    ssl:\n")
			fmt.Fprintf(&b, "      mode: %s\n", yamlScalar(d.SSL.Mode))
			if d.SSL.Cert != "" {
				fmt.Fprintf(&b, "      cert: %s\n", yamlScalar(d.SSL.Cert))
			}
			if d.SSL.Key != "" {
				fmt.Fprintf(&b, "      key: %s\n", yamlScalar(d.SSL.Key))
			}
		}
		if d.Type == "php" && (d.PHP.FPMAddress != "" || len(d.PHP.IndexFiles) > 0) {
			b.WriteString("    php:\n")
			if d.PHP.FPMAddress != "" {
				fmt.Fprintf(&b, "      fpm_address: %s\n", yamlScalar(d.PHP.FPMAddress))
			}
			if len(d.PHP.IndexFiles) > 0 {
				b.WriteString("      index_files:\n")
				for _, f := range d.PHP.IndexFiles {
					fmt.Fprintf(&b, "        - %s\n", yamlScalar(f))
				}
			}
		}
		if d.Type == "proxy" && len(d.Proxy.Upstreams) > 0 {
			b.WriteString("    proxy:\n")
			if d.Proxy.WebSocket {
				b.WriteString("      websocket: true\n")
			}
			if d.Proxy.PreserveHost {
				b.WriteString("      preserve_host: true\n")
			}
			if d.Proxy.Algorithm != "" {
				fmt.Fprintf(&b, "      algorithm: %s\n", yamlScalar(d.Proxy.Algorithm))
			}
			b.WriteString("      upstreams:\n")
			for _, u := range d.Proxy.Upstreams {
				fmt.Fprintf(&b, "        - address: %s\n", yamlScalar(u.Address))
				if u.Weight > 1 {
					fmt.Fprintf(&b, "          weight: %d\n", u.Weight)
				}
			}
		}
		if d.Type == "redirect" && d.Redirect.Target != "" {
			b.WriteString("    redirect:\n")
			fmt.Fprintf(&b, "      target: %s\n", yamlScalar(d.Redirect.Target))
			if d.Redirect.Status > 0 {
				fmt.Fprintf(&b, "      status: %d\n", d.Redirect.Status)
			}
			if d.Redirect.PreservePath {
				b.WriteString("      preserve_path: true\n")
			}
		}
		if d.SPAMode {
			b.WriteString("    spa_mode: true\n")
		}
		if len(d.TryFiles) > 0 {
			b.WriteString("    try_files:\n")
			for _, f := range d.TryFiles {
				fmt.Fprintf(&b, "      - %s\n", yamlScalar(f))
			}
		}
		if len(d.Locations) > 0 {
			b.WriteString("    locations:\n")
			for _, l := range d.Locations {
				fmt.Fprintf(&b, "      - match: %s\n", yamlScalar(l.Match))
				if l.ProxyPass != "" {
					fmt.Fprintf(&b, "        proxy_pass: %s\n", yamlScalar(l.ProxyPass))
				}
				if l.StripPrefix {
					b.WriteString("        strip_prefix: true\n")
				}
				if l.PreserveHost {
					b.WriteString("        preserve_host: true\n")
				}
				if l.Root != "" {
					fmt.Fprintf(&b, "        root: %s\n", yamlScalar(l.Root))
				}
				if l.Redirect != "" {
					fmt.Fprintf(&b, "        redirect: %s\n", yamlScalar(l.Redirect))
					fmt.Fprintf(&b, "        redirect_code: %d\n", l.RedirectCode)
				}
			}
		}
		if len(d.Security.BlockedPaths) > 0 {
			b.WriteString("    security:\n      blocked_paths:\n")
			for _, p := range d.Security.BlockedPaths {
				fmt.Fprintf(&b, "        - %s\n", yamlScalar(p))
			}
		}
		b.WriteString("\n")
	}

	return b.String()
}

// yamlScalar returns s as a YAML scalar that parses back to exactly s. A
// value is written plain only when it round-trips as the same string; anything
// YAML would read differently (a leading "*" alias marker as in a wildcard
// server_name, a " #" comment, ": ", quotes, true/123/null) is written
// double-quoted, whose escapes are a superset of Go's strconv quoting.
func yamlScalar(s string) string {
	if s != "" && !strings.ContainsAny(s, "\"'\\\t\r\n") {
		var m map[string]any
		if yaml.Unmarshal([]byte("v: "+s), &m) == nil {
			if v, ok := m["v"].(string); ok && v == s {
				return s
			}
		}
	}
	return strconv.Quote(s)
}

// YAMLScalar is yamlScalar for converters outside this package (F8310).
func YAMLScalar(s string) string { return yamlScalar(s) }

// --- internal helpers ---

var nginxUpstreamStart = regexp.MustCompile(`^upstream\s+(\S+)\s*\{(.*)$`)

// parseNginxUpstreams collects the "upstream NAME { server …; }" blocks of a
// config (at any nesting, one-line or multi-line). A server marked down or
// backup is not carried over, and a unix: socket only for fastcgi_pass (the UWAS
// proxy dials TCP).
func parseNginxUpstreams(text string) map[string]nginxUpstreamGroup {
	groups := map[string]nginxUpstreamGroup{}
	cur := ""
	var g nginxUpstreamGroup
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		line := strings.TrimSpace(stripNginxComment(sc.Text()))
		if cur == "" {
			m := nginxUpstreamStart.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			cur = nginxUnquote(m[1])
			g = nginxUpstreamGroup{}
			line = m[2]
		}
		closed := false
		if i := strings.Index(line, "}"); i >= 0 {
			line, closed = line[:i], true
		}
		for _, part := range strings.Split(line, ";") {
			f := strings.Fields(part)
			if len(f) == 0 {
				continue
			}
			switch f[0] {
			case "least_conn":
				g.Algorithm = "least-conn"
			case "ip_hash":
				g.Algorithm = "ip-hash"
			case "server":
				srv, ok := parseNginxUpstreamServer(f[1:])
				if !ok {
					continue
				}
				if g.FastCGI == "" {
					g.FastCGI = srv.Address
				}
				if !strings.HasPrefix(srv.Address, "unix:") {
					g.Servers = append(g.Servers, srv)
				}
			}
		}
		if closed {
			groups[cur] = g
			cur = ""
		}
	}
	return groups
}

func parseNginxUpstreamServer(f []string) (nginxUpstreamServer, bool) {
	if len(f) == 0 {
		return nginxUpstreamServer{}, false
	}
	srv := nginxUpstreamServer{Address: nginxUnquote(f[0]), Weight: 1}
	for _, p := range f[1:] {
		switch {
		case p == "down" || p == "backup":
			return nginxUpstreamServer{}, false
		case strings.HasPrefix(p, "weight="):
			if w, err := strconv.Atoi(strings.TrimPrefix(p, "weight=")); err == nil && w > 0 {
				srv.Weight = w
			}
		}
	}
	return srv, true
}

// nginxUnquote strips one pair of matching quotes from an nginx argument. A
// quote that is not the first and last character of the value is data.
func nginxUnquote(s string) string {
	if len(s) >= 2 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
		q := string(s[0])
		return strings.ReplaceAll(s[1:len(s)-1], "\\"+q, q)
	}
	return s
}

// nginxFields keeps quoted whitespace inside a single argument.
func nginxFields(s string) []string {
	var fields []string
	var word strings.Builder
	var quote byte
	started := false
	flush := func() {
		if started {
			fields = append(fields, word.String())
			word.Reset()
			started = false
		}
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\\' && i+1 < len(s) {
			// nginx drops the backslash only before a quote or another one.
			next := s[i+1]
			if next != '"' && next != '\'' && next != '\\' {
				word.WriteByte(c)
			}
			word.WriteByte(next)
			started = true
			i++
			continue
		}
		if quote != 0 {
			if c == quote {
				quote = 0
			} else {
				word.WriteByte(c)
			}
			started = true
			continue
		}
		if (c == '"' || c == '\'') && !started {
			quote = c
			started = true
			continue
		}
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			flush()
			continue
		}
		word.WriteByte(c)
		started = true
	}
	flush()
	return fields
}

func unquoteAll(fields []string) []string {
	for i, f := range fields {
		fields[i] = nginxUnquote(f)
	}
	return fields
}

// parseNginxServerDirective records the server-level directives that the
// converter understands, plus the access-control directives it must warn
// about. Used by the main loop and by one-line server blocks.
// nginxIfLine reports whether a line opens an `if (...)` block.
func nginxIfLine(line string) bool {
	if !strings.HasPrefix(line, "if") {
		return false
	}
	return strings.HasPrefix(strings.TrimLeft(line[2:], " \t"), "(")
}

func parseNginxServerDirective(cfg *NginxConfig, line string) {
	if w := untranslatedAccessDirective(line); w != "" {
		cfg.Warnings = append(cfg.Warnings, "server "+w)
	}
	// Closing a whole site has no equivalent either (F72889).
	if nginxUnquote(extractDirective(line, "deny")) == "all" {
		cfg.Warnings = append(cfg.Warnings, "server deny all")
	}
	if val := extractDirective(line, "server_name"); val != "" {
		cfg.ServerNames = cfg.ServerNames[:0]
		for _, n := range nginxFields(val) {
			// A regex name can never match as a literal host or alias (F54603).
			if strings.HasPrefix(n, "~") {
				cfg.Warnings = append(cfg.Warnings, "server_name regex "+n+" is not supported and was skipped")
				continue
			}
			// ".example.com" is short for the domain and its subdomains (F73184).
			if base, ok := strings.CutPrefix(n, "."); ok && base != "" {
				cfg.ServerNames = append(cfg.ServerNames, base, "*."+base)
				continue
			}
			cfg.ServerNames = append(cfg.ServerNames, n)
		}
	}
	if val := extractDirective(line, "include"); val != "" {
		cfg.Warnings = append(cfg.Warnings, "include "+val+" is not followed; directives from it were not converted")
	}
	if val := extractDirective(line, "root"); val != "" {
		cfg.Root = nginxUnquote(val)
	}
	if val := extractDirective(line, "listen"); val != "" {
		cfg.ListenPorts = append(cfg.ListenPorts, val)
	}
	if val := extractDirective(line, "index"); val != "" {
		cfg.IndexFiles = nginxFields(val)
	}
	// ssl_certificate_key must be checked before ssl_certificate to avoid
	// false match (ssl_certificate is a prefix of ssl_certificate_key).
	if val := extractDirective(line, "ssl_certificate_key"); val != "" {
		cfg.SSLKey = nginxUnquote(val)
	} else if val := extractDirective(line, "ssl_certificate"); val != "" {
		cfg.SSLCert = nginxUnquote(val)
	}
	if val := extractDirective(line, "proxy_pass"); val != "" {
		cfg.ProxyPass = nginxUnquote(val)
	}
	cfg.WebSocket = cfg.WebSocket || passesUpgrade(line)
	for _, n := range []string{cfg.hostHeader.read(line), nginxNote(line)} {
		if n != "" {
			cfg.notes = append(cfg.notes, n)
		}
	}
	cfg.vars.set(line)
	if val := extractDirective(line, "return"); val != "" {
		cfg.Return = val
	}
	if val := extractDirective(line, "rewrite"); val != "" {
		if ret := rewriteAsReturn(val); ret != "" && cfg.Return == "" {
			cfg.Return = ret
		} else {
			cfg.Warnings = append(cfg.Warnings, "rewrite "+val)
		}
	}
	if val := extractDirective(line, "try_files"); val != "" {
		cfg.TryFiles = nginxFields(val)
	}
}

// parseNginxLocationDirective records the directives of a location block that
// the converter understands.
func parseNginxLocationDirective(loc *NginxLocation, line string) {
	if w := untranslatedAccessDirective(line); w != "" {
		loc.Warnings = append(loc.Warnings, w)
	}
	if val := extractDirective(line, "proxy_pass"); val != "" {
		loc.ProxyPass = nginxUnquote(val)
	}
	loc.WebSocket = loc.WebSocket || passesUpgrade(line)
	for _, n := range []string{loc.host.read(line), nginxNote(line)} {
		if n != "" {
			loc.notes = append(loc.notes, n)
		}
	}
	if val := nginxUnquote(extractDirective(line, "include")); val != "" {
		switch base := path.Base(val); {
		case base == "proxy_params":
			// Debian's file: Host $http_host and headers UWAS sends itself.
			loc.host = nginxHostHeader{any: true, preserve: true}
		case strings.HasPrefix(base, "fastcgi"), base == "mime.types":
		default:
			loc.notes = append(loc.notes, "include "+val+" is not followed; directives from it were not converted")
		}
	}
	loc.vars.set(line)
	// Without a word, the application's files were served as they are (F73677).
	for _, d := range []string{"uwsgi_pass", "scgi_pass", "grpc_pass", "memcached_pass"} {
		if val := extractDirective(line, d); val != "" {
			loc.Warnings = append(loc.Warnings, d+" "+val+" (UWAS has no such backend; the files in root are served instead)")
		}
	}
	if val := extractDirective(line, "fastcgi_pass"); val != "" {
		loc.FastCGI = nginxUnquote(val)
	}
	if val := extractDirective(line, "try_files"); val != "" {
		loc.TryFiles = nginxFields(val)
	}
	if val := extractDirective(line, "return"); val != "" {
		loc.Return = val
		// An answer of its own ("return 200 ok"), as for health checks.
		if code, err := strconv.Atoi(strings.Fields(val)[0]); err == nil && code < 300 {
			loc.notes = append(loc.notes, "return "+val)
		}
		// "return 403;" closes the path as "deny all" does (F73292). blocked_paths
		// matches anywhere in the path, too much for one exact name: reported.
		if nginxRefusal(val) && !loc.DenyAll {
			if loc.Modifier == "=" {
				loc.Warnings = append(loc.Warnings, "return "+val)
			} else {
				loc.DenyAll = true
			}
		}
	}
	if val := extractDirective(line, "rewrite"); val != "" {
		if ret := rewriteAsReturn(val); ret != "" && loc.Path == "/" && loc.Return == "" {
			loc.Return = ret
		} else {
			loc.Warnings = append(loc.Warnings, "rewrite "+val)
		}
	}
	if val := extractDirective(line, "deny"); nginxUnquote(val) == "all" {
		loc.DenyAll = true
	}
	if val := extractDirective(line, "root"); val != "" {
		loc.Root = nginxUnquote(val)
	}
	if val := extractDirective(line, "alias"); val != "" {
		loc.Alias = nginxUnquote(val)
	}
	if val := extractDirective(line, "index"); val != "" {
		loc.Index = nginxFields(val)
	}
}

// passesUpgrade reports a "proxy_set_header Upgrade $http_upgrade", which nginx
// needs to proxy WebSockets.
func passesUpgrade(line string) bool {
	f := unquoteAll(strings.Fields(extractDirective(line, "proxy_set_header")))
	return len(f) == 2 && strings.EqualFold(f[0], "Upgrade") && f[1] != ""
}

// nginxRefusal reports a "return" that answers with a client error (444 closes
// the connection).
func nginxRefusal(val string) bool {
	code, err := strconv.Atoi(strings.Fields(val)[0])
	return err == nil && code >= 400 && code < 500
}

// nginxWholePath are the rewrite patterns that match every request, with the
// text "$1" stands for in the replacement.
var nginxWholePath = map[string]string{
	"^": "", "^/": "", ".*": "", "^.*$": "", "^/.*$": "",
	"^(.*)": "$request_uri", "^(.*)$": "$request_uri", "(.*)": "$request_uri",
	"^/(.*)": "/$request_uri", "^/(.*)$": "/$request_uri",
}

// rewriteAsReturn turns a rewrite that sends every request to another address,
// the usual redirect of older configs, into its "return" form. "" means it is
// some other rewrite, which has no translation and is reported (F73294).
func rewriteAsReturn(val string) string {
	f := nginxFields(val)
	if len(f) < 2 || (!strings.HasPrefix(f[1], "http://") && !strings.HasPrefix(f[1], "https://") && !strings.HasPrefix(f[1], "$scheme://")) {
		return ""
	}
	path, whole := nginxWholePath[f[0]]
	if !whole {
		return ""
	}
	target := strings.TrimSuffix(f[1], "?")
	if strings.HasPrefix(path, "/") { // the group leaves out the leading slash
		target = strings.ReplaceAll(target, "/$1", path[1:])
	} else if path != "" {
		target = strings.ReplaceAll(target, "$1", path)
	}
	if strings.Contains(target, "$1") {
		return ""
	}
	if len(f) > 2 && f[2] == "permanent" {
		return "301 " + target
	}
	return "302 " + target
}

// untranslatedAccessDirective names an access-control directive that has no
// UWAS equivalent in the migrated config (auth_basic, allow/deny lists,
// auth_request, satisfy, internal). It returns "" for anything else. "deny all"
// is judged separately: a prefix location carries over as blocked_paths.
func untranslatedAccessDirective(line string) string {
	line = strings.TrimSpace(line)
	for _, d := range []string{"auth_basic_user_file", "auth_basic", "auth_request", "satisfy", "allow"} {
		if val := extractDirective(line, d); val != "" {
			if d == "auth_basic" && val == "off" {
				return ""
			}
			return d + " " + val
		}
	}
	if val := extractDirective(line, "deny"); val != "" && val != "all" {
		return "deny " + val
	}
	// Client certificates (F73674).
	if val := extractDirective(line, "ssl_verify_client"); val != "" && val != "off" {
		return "ssl_verify_client " + val
	}
	if strings.TrimSuffix(line, ";") == "internal" {
		return "internal"
	}
	return ""
}

func locationNotes(loc NginxLocation) []string {
	var out []string
	for _, n := range loc.notes {
		out = append(out, fmt.Sprintf("location %s: %s", loc.Path, n))
	}
	return out
}

// locationWarnings reports what a location block asks for that is not carried
// over: its untranslated access directives and a "deny all" the converter
// cannot turn into blocked_paths (a regex location, or the site root).
func locationWarnings(loc NginxLocation) []string {
	var out []string
	for _, w := range loc.Warnings {
		out = append(out, fmt.Sprintf("location %s: %s", loc.Path, w))
	}
	if loc.DenyAll && (loc.Modifier == "~" || loc.Modifier == "~*" || loc.Path == "" || loc.Path == "/") {
		what := "deny all"
		if loc.Return != "" {
			what = "return " + loc.Return
		}
		out = append(out, fmt.Sprintf("location %s %s: %s", loc.Modifier, loc.Path, what))
	}
	return out
}

// stripNginxComment drops a trailing "# comment" from a config line. Nginx
// starts a comment at a "#" that begins a token (line start or after
// whitespace or ";"), outside quotes; "#" inside a value such as a URL
// fragment stays. Without this "listen 80; # http" kept "; # http" in the
// value, and a "}" or "{" inside a comment shifted the block depth.
func stripNginxComment(line string) string {
	var quote byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case quote != 0:
			if c == '\\' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '#' && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t' || line[i-1] == ';'):
			return line[:i]
		}
	}
	return line
}

// extractDirective extracts the value of a simple Nginx directive.
// E.g., extractDirective("server_name example.com;", "server_name") => "example.com"
func extractDirective(line, directive string) string {
	line = strings.TrimSpace(line)
	val, ok := strings.CutPrefix(line, directive)
	if !ok || len(val) == 0 || (val[0] != ' ' && val[0] != '\t') {
		return ""
	}
	val = strings.TrimSuffix(val, ";")
	return strings.TrimSpace(val)
}

var locationRegexp = regexp.MustCompile(`^location\s+(?:(~\*?|=|\^~)\s+)?("(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|\S+)\s*\{`)

func extractLocationModifierAndPath(line string) (modifier, path string) {
	m := locationRegexp.FindStringSubmatch(line)
	if len(m) >= 3 {
		// nginx takes the path in quotes (F73673), and the modifier without a
		// space: "location ~/\.ht" was read as a path, and what it closed was
		// open without a warning (F73672).
		modifier, path = m[1], nginxUnquote(m[2])
		if modifier == "" {
			for _, mod := range []string{"~*", "~", "=", "^~"} {
				if rest, ok := strings.CutPrefix(path, mod); ok {
					return mod, rest
				}
			}
		}
		return modifier, path
	}
	return "", "/"
}

// determineDomainType inspects the parsed Nginx config and returns the UWAS
// domain type: "php", "proxy", "redirect", or "static".
func determineDomainType(nc NginxConfig) string {
	// Check for redirect (return 301/302)
	if nc.Return != "" {
		code, _ := parseReturnDirective(nc.Return)
		if isRedirectCode(code) {
			return "redirect"
		}
	}

	// Check for proxy_pass at server level
	if nc.ProxyPass != "" {
		return "proxy"
	}

	// Check locations for PHP / proxy / redirect indicators
	hasPHP := false
	hasProxy := false
	hasRedirectLoc := false

	for _, loc := range nc.Locations {
		if loc.FastCGI != "" {
			hasPHP = true
		}
		if loc.Modifier == "~" && strings.Contains(loc.Path, `\.php`) {
			hasPHP = true
		}
		if loc.ProxyPass != "" {
			hasProxy = true
		}
		if loc.Return != "" && (loc.Modifier == "" || loc.Modifier == "^~") && loc.Path == "/" {
			code, _ := parseReturnDirective(loc.Return)
			if isRedirectCode(code) {
				hasRedirectLoc = true
			}
		}
	}

	// Also check index files for PHP hint
	for _, idx := range nc.IndexFiles {
		if strings.HasSuffix(idx, ".php") {
			hasPHP = true
			break
		}
	}

	if hasPHP {
		return "php"
	}
	if hasProxy {
		return "proxy"
	}
	if hasRedirectLoc && !hasPHP && !hasProxy {
		// Only mark as redirect if there is nothing else going on
		return "redirect"
	}
	return "static"
}

// isRedirectCode reports the "return" codes redirect.status accepts (F73181).
func isRedirectCode(code int) bool {
	return code == 301 || code == 302 || code == 307 || code == 308
}

// parseReturnDirective parses "301 https://..." into status code and target.
func parseReturnDirective(val string) (int, string) {
	parts := nginxFields(val)
	if len(parts) == 1 && (strings.HasPrefix(parts[0], "http://") || strings.HasPrefix(parts[0], "https://") || strings.HasPrefix(parts[0], "$scheme://") || strings.HasPrefix(parts[0], "${scheme}://")) {
		return 302, parts[0]
	}
	if len(parts) < 2 {
		return 0, ""
	}
	var code int
	if _, err := fmt.Sscanf(parts[0], "%d", &code); err != nil {
		return 0, ""
	}
	return code, nginxUnquote(parts[1])
}

func buildPHPConfig(nc NginxConfig) config.PHPConfig {
	php := config.PHPConfig{}

	// Find FPM address from fastcgi_pass in locations
	for _, loc := range nc.Locations {
		if loc.FastCGI != "" {
			php.FPMAddress = loc.FastCGI
			// UWAS talks to one FPM address, so a group gives its first server.
			if g, found := nc.upstreams[loc.FastCGI]; found && g.FastCGI != "" {
				php.FPMAddress = g.FastCGI
			}
			break
		}
	}

	// Gather PHP index files
	var phpIdx []string
	for _, idx := range nc.IndexFiles {
		if strings.HasSuffix(idx, ".php") {
			phpIdx = append(phpIdx, idx)
		}
	}
	if len(phpIdx) > 0 {
		php.IndexFiles = phpIdx
	}

	return php
}

func buildProxyConfig(nc NginxConfig) config.ProxyConfig {
	proxy := config.ProxyConfig{WebSocket: nc.WebSocket, PreserveHost: nc.hostHeader.preserve}

	// Collect all proxy_pass targets
	seen := make(map[string]bool)
	addUpstream := func(addr string, weight int) {
		if addr != "" && !seen[addr] {
			seen[addr] = true
			proxy.Upstreams = append(proxy.Upstreams, config.Upstream{
				Address: addr,
				Weight:  weight,
			})
		}
	}
	// A proxy_pass naming an "upstream" block expands to the block's servers
	// (F40601); anything else is a direct address and stays as written.
	add := func(target string) {
		scheme, rest, ok := strings.Cut(target, "://")
		if ok {
			host, suffix := rest, ""
			if i := strings.Index(rest, "/"); i >= 0 {
				host, suffix = rest[:i], rest[i:]
			}
			if g, found := nc.upstreams[host]; found && len(g.Servers) > 0 {
				for _, srv := range g.Servers {
					addUpstream(scheme+"://"+srv.Address+suffix, srv.Weight)
				}
				if proxy.Algorithm == "" {
					proxy.Algorithm = g.Algorithm
				}
				return
			}
		}
		addUpstream(target, 1)
	}

	if nc.ProxyPass != "" {
		add(nc.ProxyPass)
	}
	for _, loc := range nc.Locations {
		if loc.ProxyPass != "" {
			add(loc.ProxyPass)
		}
	}

	return proxy
}

func normalizeNginxVarBraces(s string) string {
	return nginxVarRe.ReplaceAllStringFunc(s, func(v string) string { return "$" + strings.Trim(v, "${}") })
}

func buildRedirectConfig(nc NginxConfig) config.RedirectConfig {
	// The server-level return goes first
	returns := []string{nc.Return}
	for _, loc := range nc.Locations {
		// Only the catch-all prefix supplies the whole-site redirect.
		// An unset path is the zero-value root used by helper callers.
		if (loc.Path != "" && loc.Path != "/") || (loc.Modifier != "" && loc.Modifier != "^~") {
			continue
		}
		returns = append(returns, loc.Return)
	}
	for _, ret := range returns {
		if code, target := parseReturnDirective(ret); isRedirectCode(code) {
			target = normalizeNginxVarBraces(target)
			preservePath := false
			for _, name := range nginxVarRe.FindAllString(target, -1) {
				preservePath = preservePath || name == "$request_uri" || name == "$uri"
			}
			redirect := config.RedirectConfig{
				Status:       code,
				PreservePath: preservePath,
			}
			redirect.Target = resolveRedirectVariables(nc, target)
			return redirect
		}
	}
	return config.RedirectConfig{}
}

func hasSSLListen(listens []string) bool {
	for _, listen := range listens {
		fields := strings.Fields(listen)
		if len(fields) == 0 {
			continue
		}
		addr := fields[0]
		if slices.Contains(fields[1:], "ssl") || addr == "443" ||
			(!strings.HasPrefix(addr, "unix:") && strings.HasSuffix(addr, ":443")) {
			return true
		}
	}
	return false
}

// resolveRedirectVariables replaces the nginx variables of a redirect target.
// UWAS sends the target as written, so a "$scheme" left in it reached the
// visitor (F73180). The path and query are appended by preserve_path; what has
// no fixed value for this server stays, and the caller reports it.
func resolveRedirectVariables(nc NginxConfig, target string) string {
	target = normalizeNginxVarBraces(target)
	target = nginxRedirectQueryRe.ReplaceAllString(target, "")
	scheme := "http"
	if hasSSLListen(nc.ListenPorts) {
		scheme = "https"
	}
	vars := []string{"$request_uri", "", "$uri", "", "$scheme", scheme}
	if len(nc.ServerNames) > 0 && nc.ServerNames[0] != "_" {
		name := nc.ServerNames[0]
		oneSite := !strings.Contains(name, "*")
		for _, n := range nc.ServerNames[1:] {
			oneSite = oneSite && domainutil.SameHostname(n, name)
		}
		if oneSite { // "$host" is the requested name, so it has to be the only one
			vars = append(vars, "$hostname", "$hostname", "$host", name, "$http_host", name)
		}
		vars = append(vars, "$server_name", name)
	}
	values := make(map[string]string, len(vars)/2)
	for i := 0; i+1 < len(vars); i += 2 {
		values[vars[i]] = vars[i+1]
	}
	return nginxVarRe.ReplaceAllStringFunc(target, func(name string) string {
		if value, ok := values[name]; ok {
			return value
		}
		return name
	})
}

// collectTryFiles gathers try_files from server level and location blocks.
func collectTryFiles(nc NginxConfig) []string {
	// Prefer server-level try_files
	if len(nc.TryFiles) > 0 {
		return nc.TryFiles
	}
	// Fall back to the root location's try_files
	for _, loc := range nc.Locations {
		if loc.Path == "/" && len(loc.TryFiles) > 0 {
			return loc.TryFiles
		}
	}
	return nil
}
