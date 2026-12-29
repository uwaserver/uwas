package admin

import (
	"encoding/json"
	"net"
	"net/http"
	"slices"
	"strings"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/dnschecker"
	"github.com/uwaserver/uwas/internal/dnsmanager"
	"github.com/uwaserver/uwas/internal/serverip"
)

// ============ DNS Checker ============

func (s *Server) handleDNSCheck(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("domain")
	if domain == "" {
		jsonError(w, "domain required", http.StatusBadRequest)
		return
	}
	result := dnschecker.Check(domain)
	jsonResponse(w, result)
}

// ============ DNS Records Management ============

// dnsNameOf returns the name DNS knows a configured domain by: ASCII (punycode)
// and without a port (F73165).
func dnsNameOf(domain string) string {
	name := config.CanonicalHost(domain)
	if host, _, err := net.SplitHostPort(name); err == nil {
		return host
	}
	return name
}

// requireDNSAccess checks access to a domain and returns its DNS name. DNS has
// no ports: "example.com:8443" is managed under example.com, so its user also
// needs access to every other configured site that answers to that name.
func (s *Server) requireDNSAccess(w http.ResponseWriter, r *http.Request, domain, action string) (string, bool) {
	if !s.requireDomainAccess(w, r, domain, action) {
		return "", false
	}
	name := dnsNameOf(domain)
	if name == config.CanonicalHost(domain) {
		return name, true
	}
	s.configMu.RLock()
	var owners []string
	for _, d := range s.config.Domains {
		for _, h := range domainHostnames(d) {
			if dnsNameOf(h) == name {
				owners = append(owners, d.Host)
				break
			}
		}
	}
	s.configMu.RUnlock()
	for _, owner := range owners {
		if !s.requireDomainAccess(w, r, owner, action) {
			return "", false
		}
	}
	return name, true
}

// testDNSProviderHook, when non-nil, is used by getDNSProvider instead of
// constructing a real provider. Set in tests to avoid real API calls.
var testDNSProviderHook func() dnsmanager.Provider

func (s *Server) getDNSProvider() dnsmanager.Provider {
	if testDNSProviderHook != nil {
		return testDNSProviderHook()
	}
	s.configMu.RLock()
	provider := s.config.Global.ACME.DNSProvider
	creds := s.config.Global.ACME.DNSCredentials
	s.configMu.RUnlock()

	if creds == nil {
		return nil
	}

	token := creds["api_token"]
	if token == "" {
		token = creds["token"]
	}

	switch provider {
	case "cloudflare":
		if token == "" {
			return nil
		}
		return dnsmanager.NewCloudflare(token)
	case "hetzner":
		if token == "" {
			return nil
		}
		return dnsmanager.NewHetzner(token)
	case "digitalocean":
		if token == "" {
			return nil
		}
		return dnsmanager.NewDigitalOcean(token)
	case "route53":
		accessKey := creds["access_key"]
		secretKey := creds["secret_key"]
		region := creds["region"]
		if accessKey == "" || secretKey == "" {
			return nil
		}
		if region == "" {
			region = "us-east-1"
		}
		return dnsmanager.NewRoute53(accessKey, secretKey, region)
	default:
		return nil
	}
}

func (s *Server) handleDNSRecords(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("domain")
	// Per-domain authorization: the write siblings already require this; without
	// it any authenticated user could enumerate any zone's records (A/MX/TXT,
	// incl. SPF/DKIM/ACME tokens) via the shared DNS provider token.
	domain, ok := s.requireDNSAccess(w, r, domain, "dns.read")
	if !ok {
		return
	}
	cf := s.getDNSProvider()
	if cf == nil {
		jsonError(w, "DNS provider not configured — set dns_provider and credentials in Settings → ACME", http.StatusNotImplemented)
		return
	}
	zone, err := cf.FindZoneByDomain(domain)
	if err != nil {
		jsonError(w, "zone not found: "+err.Error(), http.StatusNotFound)
		return
	}
	records, err := cf.ListRecords(zone.ID)
	if err != nil {
		s.recordAuditR(r, "dns.records.read", domain, false)
		jsonError(w, "failed to list DNS records: "+err.Error(), http.StatusInternalServerError)
		return
	}
	// A subdomain resolves to its parent zone; a non-admin who may manage only
	// that subdomain must not read the rest of the (possibly shared) zone.
	if !s.isAdmin(r) {
		records = filterDNSRecordsToDomain(records, zone.Name, domain)
	}
	jsonResponse(w, map[string]any{"zone_id": zone.ID, "zone": zone.Name, "records": records})
}

// filterDNSRecordsToDomain keeps the records at or below domain. Providers
// return FQDNs (Cloudflare; Route53 with a trailing dot) or zone-relative
// names (Hetzner, DigitalOcean; "@" for the apex).
func filterDNSRecordsToDomain(records []dnsmanager.Record, zone, domain string) []dnsmanager.Record {
	zone = strings.ToLower(strings.TrimSuffix(zone, "."))
	domain = strings.ToLower(strings.TrimSuffix(domain, "."))
	if domain == zone {
		return records
	}
	out := make([]dnsmanager.Record, 0, len(records))
	for _, rec := range records {
		name := strings.ToLower(strings.TrimSuffix(rec.Name, "."))
		switch {
		case name == "@" || name == "":
			name = zone
		case name != zone && !strings.HasSuffix(name, "."+zone):
			name += "." + zone
		}
		if name == domain || strings.HasSuffix(name, "."+domain) {
			out = append(out, rec)
		}
	}
	return out
}

// validateDNSRecord rejects a record the provider could only refuse: a missing
// type, name or content, a type that is not a plain token, or a negative TTL
// or priority. TTL 0 and 1 (provider default / automatic) and priority 0 stay
// valid.
func validateDNSRecord(rec dnsmanager.Record) string {
	if strings.TrimSpace(rec.Type) == "" || strings.TrimSpace(rec.Name) == "" || strings.TrimSpace(rec.Content) == "" {
		return "type, name and content are required"
	}
	for _, c := range rec.Type {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return "invalid record type"
		}
	}
	if rec.TTL < 0 {
		return "ttl must not be negative"
	}
	if rec.Priority < 0 {
		return "priority must not be negative"
	}
	return ""
}

func (s *Server) handleDNSRecordCreate(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	domain := r.PathValue("domain")
	domain, ok := s.requireDNSAccess(w, r, domain, "dns.create")
	if !ok {
		return
	}
	cf := s.getDNSProvider()
	if cf == nil {
		jsonError(w, "DNS provider not configured", http.StatusNotImplemented)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var rec dnsmanager.Record
	if err := json.NewDecoder(r.Body).Decode(&rec); err != nil {
		jsonError(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	if msg := validateDNSRecord(rec); msg != "" {
		jsonError(w, msg, http.StatusBadRequest)
		return
	}
	zone, err := cf.FindZoneByDomain(domain)
	if err != nil {
		jsonError(w, "zone not found: "+err.Error(), http.StatusNotFound)
		return
	}
	created, err := cf.CreateRecord(zone.ID, rec)
	if err != nil {
		s.recordAuditR(r, "dns.create", domain+": "+rec.Type+" "+rec.Name, false)
		jsonError(w, "create record: "+err.Error(), http.StatusInternalServerError)
		return
	}
	s.recordAuditR(r, "dns.create", domain+": "+rec.Type+" "+rec.Name, true)
	s.logger.Info("DNS record created", "domain", domain, "type", rec.Type, "name", rec.Name, "content", rec.Content)
	jsonResponse(w, created)
}

func (s *Server) handleDNSRecordDelete(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	if !s.requirePin(w, r) {
		return
	}
	domain := r.PathValue("domain")
	domain, ok := s.requireDNSAccess(w, r, domain, "dns.delete")
	if !ok {
		return
	}
	recordID := r.PathValue("id")
	cf := s.getDNSProvider()
	if cf == nil {
		jsonError(w, "DNS provider not configured", http.StatusNotImplemented)
		return
	}
	zone, err := cf.FindZoneByDomain(domain)
	if err != nil {
		jsonError(w, "zone not found: "+err.Error(), http.StatusNotFound)
		return
	}
	if err := cf.DeleteRecord(zone.ID, recordID); err != nil {
		s.recordAuditR(r, "dns.delete", domain+": "+recordID, false)
		jsonError(w, "delete record: "+err.Error(), http.StatusInternalServerError)
		return
	}
	s.recordAuditR(r, "dns.delete", domain+": "+recordID, true)
	s.logger.Info("DNS record deleted", "domain", domain, "record_id", recordID)
	jsonResponse(w, map[string]string{"status": "deleted"})
}

func (s *Server) handleDNSRecordUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	domain := r.PathValue("domain")
	domain, ok := s.requireDNSAccess(w, r, domain, "dns.update")
	if !ok {
		return
	}
	recordID := r.PathValue("id")
	prov := s.getDNSProvider()
	if prov == nil {
		jsonError(w, "DNS provider not configured", http.StatusNotImplemented)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var rec dnsmanager.Record
	if err := json.NewDecoder(r.Body).Decode(&rec); err != nil {
		jsonError(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	if msg := validateDNSRecord(rec); msg != "" {
		jsonError(w, msg, http.StatusBadRequest)
		return
	}
	zone, err := prov.FindZoneByDomain(domain)
	if err != nil {
		jsonError(w, "zone not found: "+err.Error(), http.StatusNotFound)
		return
	}
	updated, err := prov.UpdateRecord(zone.ID, recordID, rec)
	if err != nil {
		s.recordAuditR(r, "dns.update", domain+": "+recordID, false)
		jsonError(w, "update record: "+err.Error(), http.StatusInternalServerError)
		return
	}
	s.recordAuditR(r, "dns.update", domain+": "+recordID, true)
	s.logger.Info("DNS record updated", "domain", domain, "record_id", recordID, "type", rec.Type, "content", rec.Content)
	jsonResponse(w, updated)
}

// The server's own addresses, replaceable in tests.
var (
	dnsPublicIP = serverip.PublicIP
	dnsLocalIPs = serverip.DetectAll
)

// dnsSyncAddress is the address a sync points the domain at and the type of its
// record. A lookup service reached over IPv6 answers with the IPv6 address,
// which no A record can hold (F73533): the server's public IPv4 address is used
// if it has one on an interface, else the AAAA record is synced.
func dnsSyncAddress() (ip, recType string) {
	ip = dnsPublicIP()
	if !strings.Contains(ip, ":") {
		return ip, "A"
	}
	for _, l := range dnsLocalIPs() {
		if l.Version == 4 && serverip.IsPublicAddr(net.ParseIP(l.IP)) {
			return l.IP, "A"
		}
	}
	return ip, "AAAA"
}

func (s *Server) handleDNSSync(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	domain := r.PathValue("domain")
	domain, ok := s.requireDNSAccess(w, r, domain, "dns.sync")
	if !ok {
		return
	}
	cf := s.getDNSProvider()
	if cf == nil {
		jsonError(w, "DNS provider not configured", http.StatusNotImplemented)
		return
	}

	// Get server's public IP
	ip, recType := dnsSyncAddress()
	if ip == "" {
		jsonError(w, "could not detect server IP", http.StatusInternalServerError)
		return
	}

	// Find zone and sync the address record
	zone, err := cf.FindZoneByDomain(domain)
	if err != nil {
		jsonError(w, "zone not found: "+err.Error(), http.StatusNotFound)
		return
	}
	records, err := cf.ListRecords(zone.ID)
	if err != nil {
		jsonError(w, "list records: "+err.Error(), http.StatusInternalServerError)
		return
	}
	// The domain's A (or AAAA) records. A name may have several (load balancing), so the
	// ones that point elsewhere are reported, not removed (F73255).
	var current []dnsmanager.Record
	for _, rec := range records {
		// "@" is the zone apex: it stands for the domain only when the domain
		// is the zone itself, never for a subdomain under it.
		apex := rec.Name == "@" && strings.EqualFold(strings.TrimSuffix(domain, "."), strings.TrimSuffix(zone.Name, "."))
		// Providers report names lower-case and dotless; access to {domain} is
		// decided on the canonical spelling, so compare on it too (F22600).
		// Hetzner and DigitalOcean report names relative to the zone ("blog"),
		// so a subdomain record is also matched by its expanded spelling.
		relative := rec.Name != "@" && rec.Name != "" &&
			sameConfiguredHost(rec.Name+"."+strings.TrimSuffix(zone.Name, "."), domain)
		if rec.Type == recType && (sameConfiguredHost(rec.Name, domain) || apex || relative) {
			current = append(current, rec)
		}
	}
	pointsHere := func(rec dnsmanager.Record) bool { return net.ParseIP(rec.Content).Equal(net.ParseIP(ip)) }
	switch {
	case slices.ContainsFunc(current, pointsHere):
		// Rewriting another record to the same address would be a duplicate.
	case len(current) > 0:
		rec := current[0]
		rec.Content = ip
		if _, err := cf.UpdateRecord(zone.ID, rec.ID, rec); err != nil {
			s.recordAuditR(r, "dns.sync", domain, false)
			jsonError(w, "update "+recType+" record: "+err.Error(), http.StatusInternalServerError)
			return
		}
		current = current[1:]
	default:
		if _, err := cf.CreateRecord(zone.ID, dnsmanager.Record{Type: recType, Name: domain, Content: ip, TTL: 1}); err != nil {
			s.recordAuditR(r, "dns.sync", domain, false)
			jsonError(w, "create "+recType+" record: "+err.Error(), http.StatusInternalServerError)
			return
		}
	}
	s.recordAuditR(r, "dns.sync", domain+" → "+ip, true)
	s.logger.Info("DNS synced", "domain", domain, "ip", ip)
	resp := map[string]any{"status": "synced", "domain": domain, "ip": ip, "type": recType}
	var others []string
	for _, rec := range current {
		if !pointsHere(rec) {
			others = append(others, rec.Content)
		}
	}
	if len(others) > 0 {
		resp["other_records"] = others
	}
	jsonResponse(w, resp)
}
