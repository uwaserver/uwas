---
title: UWAS .htaccess Parser Package API
generated: true
---

# UWAS .htaccess Parser Package API

<!-- Auto-generated from `go doc -all`. Do not edit manually. -->

```
package htaccess // import "github.com/uwaserver/uwas/pkg/htaccess"


CONSTANTS

const (
	// MaxDirectives is the maximum number of directives allowed in an .htaccess file.
	// Apache has no such limit, and a file over it refuses the whole site: 200
	// were too few for the firewall and caching rules of an ordinary WordPress,
	// or for a list of blocked addresses (F73631).
	MaxDirectives = 10000
	// MaxRegexDirectives bounds those among them whose pattern is matched on
	// every request.
	MaxRegexDirectives = 400
	// MaxLineLength is the maximum length of a single line in .htaccess.
	MaxLineLength = 16384
	// MaxPatternLength is the maximum length of a regex pattern.
	MaxPatternLength = 8192
)
    Limits for .htaccess parsing — prevent ReDoS and resource exhaustion.


VARIABLES

var ErrTooManyDirectives = errors.New("too many directives, maximum is 10000, 400 of them with a pattern matched on every request")
    ErrTooManyDirectives is returned when .htaccess has more than MaxDirectives.


FUNCTIONS

func AuthUserFileRequiresAuth(rules *RuleSet) bool
    AuthUserFileRequiresAuth reports whether the RuleSet names an htpasswd file,
    i.e. the directory requires HTTP Basic authentication.

    UWAS does not verify the credentials in that file, so a caller serving
    content from such a directory is silently discarding the operator's
    protection. The caller must therefore fail closed rather than treat
    the directive as absent. Only a converter-validated path reaches
    RuleSet.AuthUserFile — absolute and traversal forms are dropped at parse
    time (see the "authuserfile" case), so the path itself is never read.
    The directive is still an authentication requirement, though:
    AuthUserFileRejected remembers it so the common absolute form ("AuthUserFile
    /home/u/.htpasswd") also fails closed (F2800).

func FilesMatchDenies(rules *RuleSet, filename string) bool
    FilesMatchDenies reports whether any <FilesMatch>/<Files> block whose
    pattern matches filename carries a deny directive — Apache 2.4 "Require all
    denied"/"Require ip …" denied forms or 2.2 "Deny from …". Deny wins across
    blocks (fail closed): a grant in one matching block does not unlock another
    matching block's deny. Uncompilable patterns skip that block only (same
    policy as rewrite patterns — operator config to fix).

func FilesMatchDeniesFor(rules *RuleSet, filename string, ip net.IP) bool
    FilesMatchDeniesFor is FilesMatchDenies evaluated for the client ip:
    a matching block denies when its access-control directives deny that client
    (so "Require ip"/"Allow from <ip>" allowlists deny everyone else and a "Deny
    from <ip>" denies only that address). A block without access directives does
    not deny.

func FilesMatchDeniesForMethod(rules *RuleSet, filename string, ip net.IP, method string) bool
    FilesMatchDeniesForMethod is FilesMatchDeniesFor for a request with the
    given HTTP method, so <Limit>/<LimitExcept> sections inside the block apply.

func FilesMatchDeniesForRequest(rules *RuleSet, filename string, ip net.IP, method string, attrs *RequestAttrs) bool
    FilesMatchDeniesForRequest is FilesMatchDeniesForMethod with the request's
    attributes, so "env=" conditions inside the block are decided (F6700).

func FollowSymlinksFor(chain []*RuleSet) (follow bool, level int)
    FollowSymlinksFor reports whether symbolic links may be followed in a
    directory whose .htaccess levels are chain (outermost first), and the index
    of the level that decided it (-1 when none said anything: the default is to
    follow). The deepest level that says anything wins, so "+FollowSymLinks" in
    a subdirectory lifts a parent's refusal. Nil entries are skipped.

func IsModuleLoaded(module string) bool
    IsModuleLoaded returns true if the given module is loaded.

func LimitRequestBodyFor(chain []*RuleSet) int64
    LimitRequestBodyFor returns the request-body cap, in bytes, for a directory
    whose .htaccess levels are chain (outermost first): the deepest level
    that says anything wins, so "LimitRequestBody 0" in a subdirectory lifts a
    parent's cap. 0 means no cap. Nil entries are skipped (F16901).

func MatchRedirect(rule RedirectRule, urlPath string) (location string, status int, ok bool)
    MatchRedirect applies one parsed Redirect/RedirectRule to a request path
    with Apache mod_alias semantics: plain patterns are URL-path prefixes and
    the unmatched suffix is carried onto the target (also for absolute target
    URLs); regex patterns match the whole path and $1..$9 backrefs expand from
    the match. Returns ok=false when the rule does not match. An empty target
    means "gone" — the caller responds 410 without a Location header.

func PHPDisabledFor(chain []*RuleSet) bool
    PHPDisabledFor reports whether PHP execution is switched off for a directory
    whose .htaccess levels are chain (outermost first): the deepest level
    that says anything wins, so "php_flag engine on" in a subdirectory lifts a
    parent's "engine off". Nil entries are skipped.

func PHPDisabledForFile(chain []*RuleSet, filename string) bool
    PHPDisabledForFile is PHPDisabledFor for the script filename in the deepest
    directory of chain: a <Files>/<FilesMatch> section of any level that matches
    it can switch PHP off as well. Such a section only ever restricts.


TYPES

type AccessDecision int
    AccessDecision is what a directory's top-level access-control directives
    decide for every request under it.

const (
	AccessUnset   AccessDecision = iota // no unconditional Require/Allow/Deny
	AccessGranted                       // "Require all granted" / "Allow from all"
	AccessDenied                        // "Require all denied" / "Deny from all"
)
type Directive struct {
	Name    string      // "RewriteRule", "Redirect", "Header", etc.
	Args    []string    // directive arguments
	Block   []Directive // inner directives for block types (<IfModule>, etc.)
	LineNum int
	// Quoted[i] reports whether Args[i] was written inside double quotes. Apache
	// reads a double-quoted ErrorDocument argument as message text, not a path.
	Quoted []bool
}
    Directive represents a parsed .htaccess directive.

func Parse(reader io.Reader) ([]Directive, error)
    Parse reads an Apache .htaccess file and returns parsed directives.

type FilesMatchBlock struct {
	Pattern    string
	IsGlob     bool // <Files> wildcard pattern (path.Match), not a regex
	Directives []Directive
	// Uncertain marks a block kept from a section whose condition could not be
	// decided: its denies stay in force (F5501) but nothing else it carries
	// (Header, ...) is applied.
	Uncertain bool
	// PHPDisabled records that the block switches PHP off for the files it
	// matches, by the directives RuleSet.PHPDisabled lists (F72799).
	PHPDisabled bool
}
    FilesMatchBlock represents a <FilesMatch> block.

type HeaderRule struct {
	Action string // "set", "unset", "append", "add"
	Name   string
	Value  string
	// Env is the "env=VAR" / "env=!VAR" condition the rule carries, as written
	// ("VAR" or "!VAR"); empty for an unconditional rule. See AppliesTo.
	Env string
	// Expr is the expression of an "expr=..." condition, empty when the rule has
	// none. See AppliesTo.
	Expr string
	// Always marks "Header always ...", which covers error responses too; the
	// plain and "onsuccess" forms cover successful ones (F73109).
	Always bool
}
    HeaderRule represents a Header directive.

func (hr HeaderRule) AppliesTo(rs *RuleSet, attrs *RequestAttrs) bool
    AppliesTo reports whether the header rule covers the request, deciding
    its "env=VAR" / "env=!VAR" condition against the variables SetEnvIf,
    BrowserMatch and SetEnv define in rs (and in the files attrs inherited),
    plus the built-in HTTPS variable. A rule without a condition always applies.
    When the condition cannot be decided (nil attrs, a directive that could not
    be evaluated) the rule is skipped rather than applied to everyone (F8830).
    The same holds for an "expr=" condition, of which only a comparison of
    %{HTTPS} is decided (F72800).

type RedirectRule struct {
	Status  int
	Pattern string
	Target  string
	IsRegex bool // RedirectMatch uses regex
}
    RedirectRule is a converted redirect directive.

type RequestAttrs struct {
	RemoteAddr string      // client IP, no port (Remote_Addr / Remote_Host)
	Method     string      // Request_Method
	URI        string      // request path (Request_URI)
	Proto      string      // Request_Protocol
	Host       string      // Host header value
	Header     http.Header // any other attribute names are request headers
	HTTPS      bool        // the request arrived over TLS (the built-in HTTPS variable)

	// Has unexported fields.
}
    RequestAttrs are the request attributes mod_setenvif matches against,
    so "env=" conditions in access rules (Deny/Allow from env=X, Require env X)
    can be decided for one request. A nil *RequestAttrs means they are unknown
    and every env condition fails closed.

func (a *RequestAttrs) Inherit(rs *RuleSet)
    Inherit makes the environment variables rs defines visible to the access
    rules of the .htaccess files evaluated after it. Apache merges every
    directory level's configuration before it decides, so "SetEnvIf ... bad_bot"
    in the document root governs "Deny from env=bad_bot" in a subdirectory
    (F7000). Call it with each file's rules, outermost first, once that file has
    been evaluated.

type RewriteCondition struct {
	Variable string
	Pattern  string
	Flags    string
}
    RewriteCondition is a converted rewrite condition.

type RewriteRule struct {
	Pattern    string
	Target     string
	Flags      string
	Conditions []RewriteCondition
}
    RewriteRule is a converted rewrite rule.

type RuleSet struct {
	RewriteEnabled bool
	// RewriteEngineSet records a RewriteEngine directive, On or Off: in Apache
	// this directory's rules then replace those of the directories above it,
	// unless RewriteInherit (RewriteOptions Inherit...) keeps them (F73034).
	RewriteEngineSet bool
	RewriteInherit   bool
	RewriteBase      string // base path for rewrites (e.g. "/" or "/subdir/")
	Rewrites         []RewriteRule
	Redirects        []RedirectRule
	ErrorDocuments   map[int]string
	DirectoryIndex   []string
	Headers          []HeaderRule
	ExpiresActive    bool
	ExpiresByType    map[string]string
	ExpiresDefault   string
	MimeTypes        map[string]string
	DirectoryListing *bool // nil = not set, true/false = explicit
	FollowSymlinks   *bool
	AuthType         string
	AuthName         string
	AuthUserFile     string
	// AuthUserFileRejected records an AuthUserFile directive whose path the
	// converter refused to keep (absolute or traversal). The directory is
	// still password-protected in Apache, so it must not be served openly.
	AuthUserFileRejected bool
	Require              string
	FilesMatch           []FilesMatchBlock
	PHPValues            map[string]string // php_value directives
	PHPFlags             map[string]string // php_flag directives (on/off → 1/0)
	// PHPDisabled is the directory's decision to stop executing PHP scripts:
	// "php_flag engine off", "RemoveHandler .php" and "SetHandler none" all
	// say it, and "php_flag engine on" says the opposite. nil = not set. A
	// deeper directory overrides a shallower one (see PHPDisabledFor). Without
	// it the usual "no PHP in uploads/" protection did nothing and an uploaded
	// script ran (F12100).
	PHPDisabled *bool
	// Access is the directory-wide decision of the top-level (outside
	// <Files>/<FilesMatch>) Require / Order-Allow-Deny directives for a
	// client that matches no IP condition. Use AccessFor for the decision
	// for a specific client.
	Access AccessDecision

	// ErrorTexts holds the ErrorDocument arguments written as a double-quoted
	// message ('ErrorDocument 404 "Not here"'), which Apache sends as the body
	// instead of reading a file (F9401). ErrorDocuments keeps the same text so
	// code that only knows paths sees what it always saw.
	ErrorTexts map[int]string

	// ExpiresActiveSet records that an ExpiresActive directive was present, so
	// "ExpiresActive Off" in a sub-directory can switch an inherited "On" off
	// (F9402).
	ExpiresActiveSet bool

	// LimitRequestBody caps the request body, in bytes, for the directory and
	// everything below it; 0 lifts a cap set above. nil = not set. A deeper level
	// overrides a shallower one (see LimitRequestBodyFor). It was parsed by
	// nothing, so a tenant who capped uploads in .htaccess had no cap (F16901).
	LimitRequestBody *int64
	// Has unexported fields.
}
    RuleSet represents the converted internal rules from .htaccess directives.

func Convert(directives []Directive) *RuleSet
    Convert transforms parsed .htaccess directives into an internal RuleSet.

func DirSettings(chain []*RuleSet) *RuleSet
    DirSettings combines the settings that follow a directory chain — the
    .htaccess files from the document root down to the requested directory,
    outermost first — into one RuleSet: the deepest file wins for a
    setting it names, ExpiresByType and AddType entries merge per key, and
    "ExpiresActive Off" below switches an inherited "On" off. Rewrite, redirect,
    access and Header rules are not part of it; they have their own per-level
    evaluation. Only the document root's file used to be read for these,
    so an uploads/.htaccess with AddType, ExpiresDefault or DirectoryIndex had
    no effect (F9402). Nil entries are skipped.

func NewRuleSet() *RuleSet
    NewRuleSet creates an empty RuleSet with initialized maps.

func (rs *RuleSet) AccessFor(ip net.IP) AccessDecision
    AccessFor evaluates the directory's top-level (outside <Files>/
    <FilesMatch>) access-control directives for the client ip, descending into
    <IfModule> blocks whose condition holds. ip is the client address the server
    already resolved (RealIP, honouring trusted proxies); nil means unknown and
    matches no IP condition.

func (rs *RuleSet) AccessForMethod(ip net.IP, method string) AccessDecision
    AccessForMethod is AccessFor for a request with the given HTTP method,
    so <Limit> and <LimitExcept> sections apply. An empty method means unknown:
    those sections are skipped.

func (rs *RuleSet) AccessForRequest(ip net.IP, method string, attrs *RequestAttrs) AccessDecision
    AccessForRequest is AccessForMethod with the request's attributes,
    so "env=" conditions (SetEnvIf, BrowserMatch, SetEnv) can be decided:
    a good User-Agent is no longer refused by "Deny from env=bad_bot" (F6700).
    With nil attrs every env condition fails closed.

func (rs *RuleSet) HeadersForFile(filename string) []HeaderRule
    HeadersForFile returns the Header directives of the <Files>/<FilesMatch>
    blocks that match filename, in file order. They used to be dropped,
    so a per-file header (a security header for scripts, a Cache-Control for
    assets) never reached the response (F9100). Callers decide each rule with
    HeaderRule.AppliesTo like the top-level ones.

func (rs *RuleSet) Merge(other *RuleSet)
    Merge combines another RuleSet into this one.

func (rs *RuleSet) MimeTypeFor(filename string) string
    MimeTypeFor returns the content type AddType assigned to filename's
    extension ("" when none), so a type Go's table does not know (or knows
    differently) is served as the operator declared it (F9101).

```
