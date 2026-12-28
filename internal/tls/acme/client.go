package acme

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/uwaserver/uwas/internal/logger"
)

// Testable hooks for crypto operations.
var (
	generateKey = func() (*ecdsa.PrivateKey, error) {
		return ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	}
	createCSR = func(key *ecdsa.PrivateKey, domains []string) ([]byte, error) {
		return x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
			DNSNames: domains,
		}, key)
	}
	thumbprintFunc = jwkThumbprint
)

// DNSProvider interface for DNS-01 challenge solving.
type DNSProvider interface {
	// PresentDNSChallenge creates a TXT record for the given domain with the given value.
	PresentDNSChallenge(domain, token, keyAuth string) error
	// CleanupDNSChallenge removes the TXT record after challenge validation.
	CleanupDNSChallenge(domain, token, keyAuth string) error
}

// Client implements the ACME protocol (RFC 8555) for automated certificate issuance.
type Client struct {
	directoryURL string
	accountKey   *ecdsa.PrivateKey
	accountURL   string
	directory    *Directory
	nonces       *noncePool
	httpClient   *http.Client
	storageDir   string
	logger       *logger.Logger
	dnsProvider  DNSProvider
	// contactEmail is the account contact (RFC 8555 §7.3); the CA sends
	// expiry and revocation notices to it.
	contactEmail string

	// initMu guards directory and account initialization (directory,
	// accountKey, accountURL) against concurrent ObtainCertificate calls
	// for different hosts (the manager's singleflight is per-host).
	initMu sync.Mutex

	// HTTP-01 challenge tokens: token → keyAuthorization
	httpTokens sync.Map
	// tokenRefs counts the solveChallenge calls serving each token: a CA may
	// hand overlapping orders the same pending authorization, so one order
	// ending must not withdraw the token another is still validated on
	// (F66100).
	tokenMu   sync.Mutex
	tokenRefs map[string]int
	dnsRefs   map[string]int // F66101: same, per DNS-01 TXT record value
}

func (c *Client) publishHTTPToken(token, keyAuth string) {
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	if c.tokenRefs == nil {
		c.tokenRefs = make(map[string]int)
	}
	c.tokenRefs[token]++
	c.httpTokens.Store(token, keyAuth)
}

func (c *Client) releaseHTTPToken(token string) {
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	if c.tokenRefs[token] > 1 {
		c.tokenRefs[token]--
		return
	}
	delete(c.tokenRefs, token)
	c.httpTokens.Delete(token)
}

// acquireDNSRecord and releaseDNSRecord count the DNS-01 solves relying on
// one TXT value; it is removed only when the last of them ends (F66101).
func (c *Client) acquireDNSRecord(name, keyAuth string) {
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	if c.dnsRefs == nil {
		c.dnsRefs = make(map[string]int)
	}
	c.dnsRefs[name+"\x00"+keyAuth]++
}

func (c *Client) releaseDNSRecord(name, keyAuth string) (last bool) {
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	key := name + "\x00" + keyAuth
	if c.dnsRefs[key] > 1 {
		c.dnsRefs[key]--
		return false
	}
	delete(c.dnsRefs, key)
	return true
}

func (c *Client) cleanupDNSRecord(name, token, keyAuth string) error {
	if !c.releaseDNSRecord(name, keyAuth) {
		return nil
	}
	return c.dnsProvider.CleanupDNSChallenge(name, token, keyAuth)
}

// Directory contains ACME server endpoint URLs.
type Directory struct {
	NewNonce   string `json:"newNonce"`
	NewAccount string `json:"newAccount"`
	NewOrder   string `json:"newOrder"`
	RevokeCert string `json:"revokeCert"`
	KeyChange  string `json:"keyChange"`
}

type Order struct {
	URL            string
	Status         string       `json:"status"`
	Identifiers    []Identifier `json:"identifiers"`
	Authorizations []string     `json:"authorizations"`
	Finalize       string       `json:"finalize"`
	Certificate    string       `json:"certificate"`
	// Error is the problem document an invalid challenge or order carries.
	Error json.RawMessage `json:"error,omitempty"`
}

type Identifier struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

type Authorization struct {
	Status     string      `json:"status"`
	Identifier Identifier  `json:"identifier"`
	Challenges []Challenge `json:"challenges"`
}

type Challenge struct {
	Type   string `json:"type"`
	URL    string `json:"url"`
	Token  string `json:"token"`
	Status string `json:"status"`
}

func NewClient(directoryURL, storageDir string, log *logger.Logger) *Client {
	return &Client{
		directoryURL: directoryURL,
		storageDir:   storageDir,
		nonces:       &noncePool{},
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
		logger: log,
	}
}

// SetDNSProvider sets the DNS provider for DNS-01 challenges.
func (c *Client) SetDNSProvider(provider DNSProvider) {
	c.dnsProvider = provider
}

// SetContactEmail sets the account contact address registered with the CA.
// It applies to accounts registered after the call.
func (c *Client) SetContactEmail(email string) {
	c.initMu.Lock()
	c.contactEmail = strings.TrimSpace(email)
	c.initMu.Unlock()
}

// ObtainCertificate performs the full ACME flow for the given domains.
// Returns: tls.Certificate, certPEM, keyPEM, error.
func (c *Client) ObtainCertificate(ctx context.Context, domains []string) (*tls.Certificate, []byte, []byte, error) {
	// 1. Ensure directory
	if err := c.ensureDirectory(ctx); err != nil {
		return nil, nil, nil, fmt.Errorf("directory: %w", err)
	}

	// 2. Ensure account
	if err := c.ensureAccount(ctx); err != nil {
		return nil, nil, nil, fmt.Errorf("account: %w", err)
	}

	// 3. Create order
	order, err := c.newOrder(ctx, domains)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("new order: %w", err)
	}

	// 4. Solve authorizations
	for _, authzURL := range order.Authorizations {
		authz, err := c.getAuthorization(ctx, authzURL)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("get authorization: %w", err)
		}
		if authz.Status == "valid" {
			continue
		}
		if err := c.solveChallenge(ctx, authz); err != nil {
			return nil, nil, nil, fmt.Errorf("challenge %s: %w", authz.Identifier.Value, err)
		}
	}

	// 5. Wait for order ready
	order, err = c.waitForStatus(ctx, order.URL, "ready", 30)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("order ready: %w", err)
	}

	// 6. Generate cert key + CSR
	certKey, err := generateKey()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("generate key: %w", err)
	}
	csr, err := createCSR(certKey, domains)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("create CSR: %w", err)
	}

	// 7. Finalize order
	orderURL := order.URL
	order, err = c.finalizeOrder(ctx, order.Finalize, csr)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("finalize: %w", err)
	}

	// 8. Wait for certificate
	if order.Status != "valid" {
		order, err = c.waitForStatus(ctx, orderURL, "valid", 30)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("order valid: %w", err)
		}
	}

	// 9. Download certificate
	certPEM, err := c.downloadCert(ctx, order.Certificate)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("download cert: %w", err)
	}

	// 10. Build tls.Certificate
	keyPEM := encodeECKey(certKey)
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("keypair: %w", err)
	}
	if len(cert.Certificate) > 0 {
		cert.Leaf, _ = x509.ParseCertificate(cert.Certificate[0])
	}

	return &cert, certPEM, keyPEM, nil
}

// HandleHTTPChallenge responds to ACME HTTP-01 challenge requests for a token
// this client issued. It returns false for any other request, including an
// unknown token under the challenge prefix: that request belongs to the site,
// whose own ACME client (certbot webroot, a manual-cert domain) may have
// placed the token file in its docroot (F7601).
func (c *Client) HandleHTTPChallenge(w http.ResponseWriter, r *http.Request) bool {
	const prefix = "/.well-known/acme-challenge/"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		return false
	}

	token := r.URL.Path[len(prefix):]
	if keyAuth, ok := c.httpTokens.Load(token); ok {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Write([]byte(keyAuth.(string)))
		return true
	}

	return false
}

func (c *Client) ensureDirectory(ctx context.Context) error {
	c.initMu.Lock()
	defer c.initMu.Unlock()

	if c.directory != nil {
		return nil
	}

	req, err := http.NewRequestWithContext(ctx, "GET", c.directoryURL, nil)
	if err != nil {
		return err
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("directory returned %d", resp.StatusCode)
	}

	// Decode into a local so a failed decode doesn't leave a poisoned
	// non-nil empty directory that would never be re-fetched.
	dir := &Directory{}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxACMEBody)).Decode(dir); err != nil {
		return err
	}
	// "{}" or "null" decode cleanly; caching one would fail every later
	// request against an empty URL and never be re-fetched.
	if dir.NewNonce == "" || dir.NewAccount == "" || dir.NewOrder == "" {
		return fmt.Errorf("directory is missing newNonce, newAccount or newOrder")
	}
	c.directory = dir
	return nil
}

func (c *Client) ensureAccount(ctx context.Context) error {
	c.initMu.Lock()
	defer c.initMu.Unlock()

	if c.accountURL != "" {
		return nil
	}

	// Load or generate account key
	if err := c.loadOrCreateAccountKey(); err != nil {
		return err
	}

	// Register account (or get existing)
	payload := map[string]any{
		"termsOfServiceAgreed": true,
	}
	if c.contactEmail != "" {
		payload["contact"] = []string{"mailto:" + c.contactEmail}
	}

	resp, err := c.signedRequest(ctx, c.directory.NewAccount, payload)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		body := readErrorBody(resp.Body)
		return fmt.Errorf("account creation returned %d: %s", resp.StatusCode, body)
	}

	accountURL := strings.TrimSpace(resp.Header.Get("Location"))
	if accountURL == "" {
		return fmt.Errorf("account creation response is missing Location header")
	}
	c.accountURL = accountURL
	return nil
}

func (c *Client) loadOrCreateAccountKey() error {
	keyPath := filepath.Join(c.storageDir, "account.key")

	// Try to load existing key
	data, err := os.ReadFile(keyPath)
	if err == nil {
		if key := parseAccountKey(data); key != nil {
			c.accountKey = key
			return nil
		}
		// The file exists but is not a usable account key (truncated by a
		// crash, or a format other than P-256 ECDSA). Overwriting it would
		// destroy the only copy of an account the operator may have
		// registered elsewhere, so set it aside and say so (F15402).
		aside := fmt.Sprintf("%s.unusable-%d", keyPath, time.Now().Unix())
		if rerr := os.Rename(keyPath, aside); rerr != nil {
			return fmt.Errorf("account key %s is unusable and could not be set aside: %w", keyPath, rerr)
		}
		if c.logger != nil {
			c.logger.Warn("ACME account key is not usable; registering a new account",
				"path", keyPath, "kept_as", aside)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		// Only a missing key means "register a new account": any other read
		// error (EACCES, EIO, EMFILE) would otherwise rename a fresh key over
		// the only copy of the registered one (F64900).
		return fmt.Errorf("read account key %s: %w", keyPath, err)
	}

	// Generate new key
	key, err := generateKey()
	if err != nil {
		return err
	}

	// Persist: a crash during the write must not leave a truncated key that
	// the next start would discard.
	if err := os.MkdirAll(c.storageDir, 0700); err != nil {
		return err
	}
	if err := writeFileAtomic(keyPath, encodeECKey(key), 0600); err != nil {
		return err
	}
	c.accountKey = key
	return nil
}

// parseAccountKey reads a PEM account key: SEC1 ("EC PRIVATE KEY") as this
// client writes it, or PKCS#8 ("PRIVATE KEY") as openssl and certbot export
// it. Only P-256 is usable because requests are signed with ES256. It returns
// nil for anything else.
func parseAccountKey(data []byte) *ecdsa.PrivateKey {
	block, _ := pem.Decode(data)
	if block == nil {
		return nil
	}
	if key, err := x509.ParseECPrivateKey(block.Bytes); err == nil {
		if key.Curve == elliptic.P256() {
			return key
		}
		return nil
	}
	if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		if key, ok := k.(*ecdsa.PrivateKey); ok && key.Curve == elliptic.P256() {
			return key
		}
	}
	return nil
}

// writeFileAtomic writes data to a temp file next to path, fsyncs it and
// renames it into place, so a reader never sees a partial file.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	fail := func(err error) error {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return fail(err)
	}
	if err := tmp.Chmod(perm); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}

func (c *Client) newOrder(ctx context.Context, domains []string) (*Order, error) {
	ids := make([]Identifier, len(domains))
	for i, d := range domains {
		ids[i] = Identifier{Type: "dns", Value: d}
	}

	payload := map[string]any{
		"identifiers": ids,
	}

	resp, err := c.signedRequest(ctx, c.directory.NewOrder, payload)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		body := readErrorBody(resp.Body)
		return nil, fmt.Errorf("new order returned %d: %s", resp.StatusCode, body)
	}

	order := &Order{}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxACMEBody)).Decode(order); err != nil {
		return nil, err
	}
	// The order URL is what gets polled; without it every challenge would be
	// solved before polling "" failed with a transport error (F64901).
	order.URL = strings.TrimSpace(resp.Header.Get("Location"))
	if order.URL == "" {
		return nil, fmt.Errorf("new order response is missing Location header")
	}
	return order, nil
}

func (c *Client) getAuthorization(ctx context.Context, url string) (*Authorization, error) {
	resp, err := c.signedRequest(ctx, url, nil) // POST-as-GET
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	// A non-2xx response is an ACME problem document (RFC 7807). Decoding it
	// into an Authorization yields no challenges, which solveChallenge then
	// misreported as "no supported challenge available" instead of the
	// server's actual cause.
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		body := readErrorBody(resp.Body)
		return nil, acmeError(resp.StatusCode, body)
	}

	authz := &Authorization{}
	return authz, json.NewDecoder(io.LimitReader(resp.Body, maxACMEBody)).Decode(authz)
}

func (c *Client) solveChallenge(ctx context.Context, authz *Authorization) error {
	thumbprint, err := thumbprintFunc(&c.accountKey.PublicKey)
	if err != nil {
		return err
	}

	// Try HTTP-01 first, then DNS-01 if no HTTP-01 available.
	var challenge *Challenge
	for i := range authz.Challenges {
		if authz.Challenges[i].Type == "http-01" {
			challenge = &authz.Challenges[i]
			break
		}
	}

	// If no HTTP-01, try DNS-01 if we have a DNS provider configured.
	if challenge == nil && c.dnsProvider != nil {
		for i := range authz.Challenges {
			if authz.Challenges[i].Type == "dns-01" {
				challenge = &authz.Challenges[i]
				break
			}
		}
	}

	if challenge == nil {
		return fmt.Errorf("no supported challenge available (tried http-01 and dns-01)")
	}

	keyAuth := challenge.Token + "." + thumbprint

	// Handle DNS-01 challenge.
	if challenge.Type == "dns-01" && c.dnsProvider != nil {
		return c.solveDNS01(ctx, authz.Identifier.Value, challenge, keyAuth)
	}

	// Handle HTTP-01 challenge.
	c.publishHTTPToken(challenge.Token, keyAuth)
	defer c.releaseHTTPToken(challenge.Token)

	// Tell ACME server we're ready
	resp, err := c.signedRequest(ctx, challenge.URL, map[string]any{})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	// A rejected ready-POST means the CA never started validation; polling
	// the still-pending challenge would only time out without the cause.
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		body := readErrorBody(resp.Body)
		return acmeError(resp.StatusCode, body)
	}

	// Wait for challenge validation
	_, err = c.waitForStatus(ctx, challenge.URL, "valid", 30)
	return err
}

// solveDNS01 performs the DNS-01 challenge flow.
func (c *Client) solveDNS01(ctx context.Context, domain string, challenge *Challenge, keyAuth string) error {
	// Create TXT record for _acme-challenge.<domain>
	dnsName := "_acme-challenge." + domain
	c.acquireDNSRecord(dnsName, keyAuth)
	if err := c.dnsProvider.PresentDNSChallenge(dnsName, challenge.Token, keyAuth); err != nil {
		c.releaseDNSRecord(dnsName, keyAuth)
		return fmt.Errorf("dns-01 present: %w", err)
	}

	// Tell ACME server we're ready
	resp, err := c.signedRequest(ctx, challenge.URL, map[string]any{})
	if err != nil {
		c.cleanupDNSRecord(dnsName, challenge.Token, keyAuth)
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		body := readErrorBody(resp.Body)
		c.cleanupDNSRecord(dnsName, challenge.Token, keyAuth)
		return acmeError(resp.StatusCode, body)
	}

	// Wait for challenge validation
	_, err = c.waitForStatus(ctx, challenge.URL, "valid", 30)
	if err != nil {
		c.cleanupDNSRecord(dnsName, challenge.Token, keyAuth)
		return err
	}

	// Clean up the TXT record after successful validation.
	if err := c.cleanupDNSRecord(dnsName, challenge.Token, keyAuth); err != nil {
		c.logger.Warn("failed to cleanup dns-01 challenge", "domain", domain, "error", err)
	}

	return nil
}

// maxErrorBody bounds how much of a failed response is kept for the error
// text: a proxy or portal page answering for the CA must not end up whole in
// logs, the failure state and the admin API.
const maxErrorBody = 4 << 10

// maxACMEBody bounds every successful ACME response (directory, order,
// authorization, certificate chain) so a misbehaving CA cannot exhaust memory.
const maxACMEBody = 4 << 20

func readErrorBody(r io.Reader) []byte {
	body, _ := io.ReadAll(io.LimitReader(r, maxErrorBody))
	return body
}

// acmeError renders an ACME problem document (RFC 7807) into an error that
// names the server's actual cause. Reporting only "timeout waiting for
// status" — or a bare HTTP status — leaves the operator unable to tell a
// rate limit from an authorization failure, which are the two errors that
// actually need operator action.
func acmeError(statusCode int, body []byte) error {
	var problem struct {
		Type   string `json:"type"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(body, &problem); err == nil {
		switch {
		case problem.Type != "" && problem.Detail != "":
			return fmt.Errorf("acme error %d %s: %s", statusCode, problem.Type, problem.Detail)
		case problem.Detail != "":
			return fmt.Errorf("acme error %d: %s", statusCode, problem.Detail)
		case problem.Type != "":
			return fmt.Errorf("acme error %d %s", statusCode, problem.Type)
		}
	}
	if detail := strings.TrimSpace(string(body)); detail != "" {
		return fmt.Errorf("acme error %d: %s", statusCode, detail)
	}
	return fmt.Errorf("acme error %d", statusCode)
}

// maxPollNetErrors is how many polls in a row may fail without an answer from
// the CA before an order is given up. One dropped connection used to end it,
// although the CA goes on with the validation (F73483).
const maxPollNetErrors = 3

func (c *Client) waitForStatus(ctx context.Context, url, target string, maxAttempts int) (*Order, error) {
	netErrors := 0
	for i := 0; i < maxAttempts; i++ {
		wait := time.NewTimer(time.Duration(i+1) * time.Second)
		select {
		case <-ctx.Done():
			wait.Stop()
			return nil, ctx.Err()
		case <-wait.C:
		}

		resp, err := c.signedRequest(ctx, url, nil) // POST-as-GET
		if err != nil {
			if netErrors++; ctx.Err() != nil || netErrors == maxPollNetErrors || i == maxAttempts-1 {
				return nil, err
			}
			continue
		}
		netErrors = 0

		// A non-2xx response is an ACME problem document (RFC 7807), not an
		// order. Decoding it into Order yields Status == "", which the loop
		// below reads as "still pending" — so a hard failure such as
		// rateLimited or unauthorized was retried for the entire attempt
		// budget and then reported as a timeout. Fail fast and surface the
		// server's own diagnostic, as ensureDirectory, ensureAccount and
		// newOrder already do for their own responses.
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			body := readErrorBody(resp.Body)
			resp.Body.Close()
			return nil, acmeError(resp.StatusCode, body)
		}

		var obj Order
		if err := json.NewDecoder(io.LimitReader(resp.Body, maxACMEBody)).Decode(&obj); err != nil {
			resp.Body.Close()
			return nil, fmt.Errorf("ACME response decode error: %w", err)
		}
		resp.Body.Close()
		obj.URL = url

		if obj.Status == target {
			return &obj, nil
		}
		if obj.Status == "invalid" {
			// The CA states why validation failed in the object's own error
			// document; without it the operator cannot tell a 404 on the token
			// path from a DNS or firewall problem.
			var problem struct {
				Type   string `json:"type"`
				Detail string `json:"detail"`
			}
			if json.Unmarshal(obj.Error, &problem) == nil && (problem.Type != "" || problem.Detail != "") {
				return nil, fmt.Errorf("status became invalid: %s", strings.TrimSpace(problem.Type+" "+problem.Detail))
			}
			return nil, fmt.Errorf("status became invalid")
		}
	}
	return nil, fmt.Errorf("timeout waiting for status %q", target)
}

func (c *Client) finalizeOrder(ctx context.Context, url string, csr []byte) (*Order, error) {
	payload := map[string]any{
		"csr": base64url(csr),
	}

	resp, err := c.signedRequest(ctx, url, payload)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	// A non-2xx response is an ACME problem document (RFC 7807). Decoding it
	// into an Order yields Status == "" with no error, so ObtainCertificate
	// treated a hard finalize rejection (badCSR, rateLimited, ...) as a
	// pending order and polled for "valid" for its whole 30-attempt budget
	// before reporting a vague timeout instead of the server's cause.
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		body := readErrorBody(resp.Body)
		return nil, acmeError(resp.StatusCode, body)
	}

	order := &Order{}
	return order, json.NewDecoder(io.LimitReader(resp.Body, maxACMEBody)).Decode(order)
}

func (c *Client) downloadCert(ctx context.Context, url string) ([]byte, error) {
	resp, err := c.signedRequest(ctx, url, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	// A non-2xx response is an ACME problem document (RFC 7807), not a
	// certificate chain; returning it as certPEM only produced a misleading
	// keypair parse error later.
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		body := readErrorBody(resp.Body)
		return nil, acmeError(resp.StatusCode, body)
	}

	pem, err := io.ReadAll(io.LimitReader(resp.Body, maxACMEBody+1))
	if err != nil {
		return nil, err
	}
	if len(pem) > maxACMEBody {
		return nil, fmt.Errorf("certificate chain exceeds %d bytes", maxACMEBody)
	}
	return pem, nil
}

func encodeECKey(key *ecdsa.PrivateKey) []byte {
	der, _ := x509.MarshalECPrivateKey(key)
	return pem.EncodeToMemory(&pem.Block{
		Type:  "EC PRIVATE KEY",
		Bytes: der,
	})
}
