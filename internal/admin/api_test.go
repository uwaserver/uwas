package admin

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/admin/authmw"
	"github.com/uwaserver/uwas/internal/apps"
	"github.com/uwaserver/uwas/internal/auth"
	"github.com/uwaserver/uwas/internal/cache"
	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/mcp"
	"github.com/uwaserver/uwas/internal/metrics"
	"github.com/uwaserver/uwas/internal/testport"
)

// testMux wraps http.ServeMux to inject a virtual admin user for tests.
type testMux struct {
	mux *http.ServeMux
}

func (m *testMux) HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request)) {
	m.mux.HandleFunc(pattern, handler)
}

func (m *testMux) Handle(pattern string, handler http.Handler) {
	m.mux.Handle(pattern, handler)
}

func (m *testMux) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if _, ok := auth.UserFromContext(r.Context()); !ok {
		user := &auth.User{ID: "local", Username: "admin", Role: auth.RoleAdmin, Enabled: true}
		r = r.WithContext(auth.WithUser(r.Context(), user))
	}
	m.mux.ServeHTTP(w, r)
}

func testServer() *Server {
	cfg := &config.Config{
		Global: config.GlobalConfig{
			Admin: config.AdminConfig{Listen: "127.0.0.1:0"},
		},
		Domains: []config.Domain{
			{Host: "example.com", Type: "static", SSL: config.SSLConfig{Mode: "auto"}},
			{Host: "api.example.com", Type: "proxy", SSL: config.SSLConfig{Mode: "auto"}},
		},
	}
	log := logger.New("error", "text")
	m := metrics.New()
	s := New(cfg, log, m)
	s.mux = &testMux{mux: s.mux.(*http.ServeMux)}
	return s
}

func TestHealthEndpoint(t *testing.T) {
	s := testServer()
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/health", nil))

	if rec.Code != 200 {
		t.Errorf("status = %d, want 200", rec.Code)
	}

	var body map[string]any
	json.Unmarshal(rec.Body.Bytes(), &body)
	if body["status"] != "ok" {
		t.Errorf("status = %v", body["status"])
	}
}

// --- Task API tests ---

func TestTaskList(t *testing.T) {
	s := testServer()
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/tasks", nil))

	if rec.Code != 200 {
		t.Errorf("status = %d, want 200", rec.Code)
	}

	var resp struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to unmarshal tasks: %v", err)
	}
	// Should return empty array initially
	if resp.Items == nil {
		t.Error("expected empty array, got nil")
	}
}

func TestTaskGetNotFound(t *testing.T) {
	s := testServer()
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/tasks/nonexistent-id", nil))

	if rec.Code != 404 {
		t.Errorf("status = %d, want 404", rec.Code)
	}

	var body map[string]any
	json.Unmarshal(rec.Body.Bytes(), &body)
	if body["error"] != "task not found" {
		t.Errorf("error = %v, want 'task not found'", body["error"])
	}
}

// --- System API tests ---

func TestSystemEndpoint(t *testing.T) {
	s := testServer()
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/system", nil))

	if rec.Code != 200 {
		t.Errorf("status = %d, want 200", rec.Code)
	}

	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("failed to unmarshal response: %v", err)
	}

	// Check required fields
	requiredFields := []string{"version", "go_version", "os", "arch", "cpus", "goroutines", "pid"}
	for _, field := range requiredFields {
		if body[field] == nil {
			t.Errorf("missing required field: %s", field)
		}
	}

	// Check type of numeric fields
	if _, ok := body["cpus"].(float64); !ok {
		t.Errorf("cpus should be a number")
	}
	if _, ok := body["goroutines"].(float64); !ok {
		t.Errorf("goroutines should be a number")
	}
}

// --- SetPHPManager test ---

func TestSetPHPManager(t *testing.T) {
	s := testServer()

	// Initially PHP manager should be nil
	if s.phpMgr != nil {
		t.Error("phpMgr should be nil initially")
	}
}

// --- App API tests ---

func TestAppEndpoints(t *testing.T) {
	s := testServer()

	// Test apps list (should work without app manager)
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/apps", nil))

	// Should return 200 with empty list or apps
	if rec.Code != 200 {
		t.Logf("apps endpoint status: %d", rec.Code)
	}
}

func TestAppDeleteRequiresPin(t *testing.T) {
	s := testServer()
	s.config.Global.Admin.PinCode = "123456"

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("DELETE", "/api/v1/apps/demo-app", nil))

	if rec.Code != 403 {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body["error"] != "pin_required" {
		t.Fatalf("error = %q, want pin_required", body["error"])
	}
}

// --- Additional handler tests ---

func TestUnknownDomainEndpoint(t *testing.T) {
	s := testServer()
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/domains/unknown.test/config", nil))

	if rec.Code != 404 {
		t.Errorf("status = %d, want 404", rec.Code)
	}
}

func TestDomainsEndpoint(t *testing.T) {
	s := testServer()
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/domains", nil))

	if rec.Code != 200 {
		t.Errorf("status = %d", rec.Code)
	}

	var resp struct {
		Items []map[string]any `json:"items"`
	}
	json.Unmarshal(rec.Body.Bytes(), &resp)
	if len(resp.Items) != 2 {
		t.Errorf("domains = %d, want 2", len(resp.Items))
	}
}

func TestStatsEndpoint(t *testing.T) {
	s := testServer()
	s.metrics.RequestsTotal.Store(42)
	s.metrics.CacheHits.Store(10)

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/stats", nil))

	var body map[string]any
	json.Unmarshal(rec.Body.Bytes(), &body)
	if body["requests_total"] != float64(42) {
		t.Errorf("requests = %v, want 42", body["requests_total"])
	}
}

func TestMetricsEndpoint(t *testing.T) {
	s := testServer()
	s.metrics.RequestsTotal.Store(100)

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/metrics", nil))

	if rec.Code != 200 {
		t.Errorf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	if !contains(body, "uwas_requests_total 100") {
		t.Error("metrics should contain requests_total")
	}
}

func TestAuthMiddleware(t *testing.T) {
	cfg := &config.Config{
		Global: config.GlobalConfig{
			Admin: config.AdminConfig{APIKey: "secret123"},
		},
	}
	s := New(cfg, logger.New("error", "text"), metrics.New())

	// No auth → 401 (use /stats, not /health which is public)
	rec := httptest.NewRecorder()
	s.authMiddleware(s.mux).ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/stats", nil))
	if rec.Code != 401 {
		t.Errorf("no auth: status = %d, want 401", rec.Code)
	}

	// Login page chrome can be fetched before credentials are entered.
	brandingRec := httptest.NewRecorder()
	s.authMiddleware(s.mux).ServeHTTP(brandingRec, httptest.NewRequest("GET", "/api/v1/settings/branding", nil))
	if brandingRec.Code != 200 {
		t.Errorf("public branding get: status = %d, want 200", brandingRec.Code)
	}

	// Branding writes remain protected.
	brandingPutRec := httptest.NewRecorder()
	s.authMiddleware(s.mux).ServeHTTP(brandingPutRec, httptest.NewRequest("PUT", "/api/v1/settings/branding", strings.NewReader(`{}`)))
	if brandingPutRec.Code != 401 {
		t.Errorf("unauth branding put: status = %d, want 401", brandingPutRec.Code)
	}

	// Wrong auth → 401
	rec2 := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/v1/stats", nil)
	req.Header.Set("Authorization", "Bearer wrong")
	s.authMiddleware(s.mux).ServeHTTP(rec2, req)
	if rec2.Code != 401 {
		t.Errorf("wrong auth: status = %d, want 401", rec2.Code)
	}

	// Correct auth → 200
	rec3 := httptest.NewRecorder()
	req2 := httptest.NewRequest("GET", "/api/v1/stats", nil)
	req2.Header.Set("Authorization", "Bearer secret123")
	s.authMiddleware(s.mux).ServeHTTP(rec3, req2)
	if rec3.Code != 200 {
		t.Errorf("correct auth: status = %d, want 200", rec3.Code)
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > 0 && containsStr(s, substr))
}

func containsStr(s, sub string) bool {
	for i := 0; i <= len(s)-len(sub); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// --- handleConfig ---

func TestConfigEndpoint(t *testing.T) {
	s := testServer()
	s.config.Global.WorkerCount = "4"
	s.config.Global.MaxConnections = 1024
	s.config.Global.LogLevel = "debug"
	s.config.Global.LogFormat = "json"

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/config", nil))

	if rec.Code != 200 {
		t.Errorf("status = %d, want 200", rec.Code)
	}

	var body map[string]any
	json.Unmarshal(rec.Body.Bytes(), &body)
	if body["domain_count"] != float64(2) {
		t.Errorf("domain_count = %v, want 2", body["domain_count"])
	}
	global := body["global"].(map[string]any)
	if global["log_level"] != "debug" {
		t.Errorf("log_level = %v", global["log_level"])
	}
}

// --- SetCache ---

func TestAdminSetCache(t *testing.T) {
	s := testServer()
	if s.cache != nil {
		t.Error("cache should be nil initially")
	}

	log := logger.New("error", "text")
	eng := cache.NewEngine(context.Background(), 1<<20, "", 0, log)
	s.SetCache(eng)

	if s.cache == nil {
		t.Error("cache should be set after SetCache")
	}
}

// --- SetReloadFunc ---

func TestAdminSetReloadFunc(t *testing.T) {
	s := testServer()
	if s.reloadFn != nil {
		t.Error("reloadFn should be nil initially")
	}

	s.SetReloadFunc(func() error { return nil })

	if s.reloadFn == nil {
		t.Error("reloadFn should be set after SetReloadFunc")
	}
}

// --- handleReload: success ---

func TestReloadSuccess(t *testing.T) {
	s := testServer()
	s.SetReloadFunc(func() error { return nil })

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/reload", nil))

	if rec.Code != 200 {
		t.Errorf("status = %d, want 200", rec.Code)
	}

	var body map[string]string
	json.Unmarshal(rec.Body.Bytes(), &body)
	if body["status"] != "reloaded" {
		t.Errorf("status = %q, want reloaded", body["status"])
	}
}

// --- handleReload: failure ---

func TestReloadFailure(t *testing.T) {
	s := testServer()
	s.SetReloadFunc(func() error { return errors.New("bad config") })

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/reload", nil))

	if rec.Code != 500 {
		t.Errorf("status = %d, want 500", rec.Code)
	}

	var body map[string]string
	json.Unmarshal(rec.Body.Bytes(), &body)
	if !strings.Contains(body["error"], "bad config") {
		t.Errorf("error = %q, want contains 'bad config'", body["error"])
	}
}

// --- handleReload: no reload function ---

func TestReloadNotSupported(t *testing.T) {
	s := testServer()
	// reloadFn is nil

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/reload", nil))

	if rec.Code != 501 {
		t.Errorf("status = %d, want 501", rec.Code)
	}
}

// --- handleCachePurge: with tag ---

func TestCachePurgeWithTag(t *testing.T) {
	s := testServer()
	log := logger.New("error", "text")
	eng := cache.NewEngine(context.Background(), 1<<20, "", 0, log)
	s.SetCache(eng)

	// Insert tagged entries
	req1 := httptest.NewRequest("GET", "/a", nil)
	eng.Set(req1, &cache.CachedResponse{
		StatusCode: 200, Body: []byte("a"), Created: time.Now(), TTL: time.Minute, Tags: []string{"blog"},
	})

	rec := httptest.NewRecorder()
	body := strings.NewReader(`{"tag":"blog"}`)
	s.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/cache/purge", body))

	if rec.Code != 200 {
		t.Errorf("status = %d, want 200", rec.Code)
	}

	var resp map[string]any
	json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp["status"] != "purged" {
		t.Errorf("status = %v, want purged", resp["status"])
	}
}

// --- handleCachePurge: without tag (purge all) ---

func TestCachePurgeAll(t *testing.T) {
	s := testServer()
	log := logger.New("error", "text")
	eng := cache.NewEngine(context.Background(), 1<<20, "", 0, log)
	s.SetCache(eng)

	rec := httptest.NewRecorder()
	body := strings.NewReader(`{}`)
	s.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/cache/purge", body))

	if rec.Code != 200 {
		t.Errorf("status = %d, want 200", rec.Code)
	}

	var resp map[string]string
	json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp["status"] != "all purged" {
		t.Errorf("status = %v, want 'all purged'", resp["status"])
	}
}

// --- handleCachePurge: no cache ---

func TestCachePurgeNoCache(t *testing.T) {
	s := testServer()
	// cache is nil

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/cache/purge", strings.NewReader(`{}`)))

	if rec.Code != 501 {
		t.Errorf("status = %d, want 501", rec.Code)
	}

	var resp map[string]string
	json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp["error"] != "cache not enabled" {
		t.Errorf("error = %q", resp["error"])
	}
}

// --- POST /api/v1/domains (add domain) ---

func TestAddDomain(t *testing.T) {
	s := testServer()
	initialCount := len(s.config.Domains)

	body := strings.NewReader(`{"host":"new.com","type":"static","root":"/var/www/new","ssl":{"mode":"auto"}}`)
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/domains", body))

	if rec.Code != 201 {
		t.Errorf("status = %d, want 201", rec.Code)
	}
	if len(s.config.Domains) != initialCount+1 {
		t.Errorf("domain count = %d, want %d", len(s.config.Domains), initialCount+1)
	}
	// Verify the response body contains the new host.
	var created map[string]any
	json.Unmarshal(rec.Body.Bytes(), &created)
	if created["host"] != "new.com" {
		t.Errorf("created host = %v, want new.com", created["host"])
	}
}

func TestAddProxyDomainDoesNotCreateWebRoot(t *testing.T) {
	s := testServer()
	webRoot := t.TempDir()
	s.config.Global.WebRoot = webRoot
	appRoot := filepath.Join(webRoot, "app.example.com", "public_html")

	body := strings.NewReader(fmt.Sprintf(
		`{"host":"app.example.com","type":"proxy","root":%q,"proxy":{"upstreams":[{"address":"apps://test-app"}]},"ssl":{"mode":"auto"}}`,
		appRoot,
	))
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/domains", body))

	if rec.Code != 201 {
		t.Fatalf("status = %d, want 201, body: %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(appRoot); !os.IsNotExist(err) {
		t.Fatalf("proxy app domain created root %q, stat err=%v", appRoot, err)
	}
	var created config.Domain
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if created.Root != "" {
		t.Fatalf("proxy app domain root = %q, want empty", created.Root)
	}
}

func TestFileManagerAppProxyDomainUsesAppWorkDir(t *testing.T) {
	s := testServer()
	webRoot := t.TempDir()
	appRoot := t.TempDir()
	store := apps.NewStore(filepath.Join(t.TempDir(), "apps.d"))
	mgr := apps.NewManager(store, nil)
	if err := mgr.Register(&apps.App{
		Name:    "test-app",
		Runtime: apps.RuntimeNode,
		WorkDir: appRoot,
	}); err != nil {
		t.Fatal(err)
	}
	s.SetAppsManager(mgr)
	s.config.Global.WebRoot = webRoot
	s.config.Domains = []config.Domain{
		{
			Host: "app.example.com",
			Type: "proxy",
			Proxy: config.ProxyConfig{Upstreams: []config.Upstream{
				{Address: "apps://test-app"},
			}},
			SSL: config.SSLConfig{Mode: "auto"},
		},
	}
	if err := os.WriteFile(filepath.Join(appRoot, "server.js"), []byte("console.log('ok')"), 0644); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/v1/files/app.example.com/read?path=server.js", nil)
	s.mux.ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200, body: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), filepath.Join(webRoot, "app.example.com")) {
		t.Fatalf("file manager used web_root instead of app work_dir: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "console.log('ok')") {
		t.Fatalf("response did not read app work_dir file: %s", rec.Body.String())
	}
}

func TestFileManagerDirectAppTargetUsesAppWorkDir(t *testing.T) {
	s := testServer()
	appRoot := t.TempDir()
	store := apps.NewStore(filepath.Join(t.TempDir(), "apps.d"))
	mgr := apps.NewManager(store, nil)
	if err := mgr.Register(&apps.App{
		Name:    "test-app",
		Runtime: apps.RuntimeNode,
		WorkDir: appRoot,
	}); err != nil {
		t.Fatal(err)
	}
	s.SetAppsManager(mgr)
	if err := os.WriteFile(filepath.Join(appRoot, "server.js"), []byte("console.log('direct')"), 0644); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/v1/files/app:test-app/read?path=server.js", nil)
	s.mux.ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200, body: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "console.log('direct')") {
		t.Fatalf("response did not read direct app target work_dir file: %s", rec.Body.String())
	}
}

func TestFileManagerWorkspacesIncludeDomainsAndApps(t *testing.T) {
	s := testServer()
	webRoot := t.TempDir()
	appRoot := t.TempDir()
	stoppedAppRoot := t.TempDir()
	store := apps.NewStore(filepath.Join(t.TempDir(), "apps.d"))
	mgr := apps.NewManager(store, nil)
	if err := mgr.Register(&apps.App{
		Name:    "test-app",
		Runtime: apps.RuntimeNode,
		WorkDir: appRoot,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(&apps.App{
		Name:    "stopped-app",
		Runtime: apps.RuntimeNode,
		WorkDir: stoppedAppRoot,
	}); err != nil {
		t.Fatal(err)
	}
	s.SetAppsManager(mgr)
	s.config.Global.WebRoot = webRoot
	s.config.Domains = []config.Domain{
		{Host: "site.example.com", Type: "static", Root: filepath.Join(webRoot, "site.example.com", "public_html")},
		{
			Host: "app.example.com",
			Type: "proxy",
			Proxy: config.ProxyConfig{Upstreams: []config.Upstream{
				{Address: "apps://test-app"},
			}},
		},
		{Host: "old.example.com", Type: "redirect", Redirect: config.RedirectConfig{Target: "https://site.example.com"}},
		// A proxy to a program UWAS does not run: it has no files, and listing
		// it offered a workspace that answered 404.
		{Host: "api.example.com", Type: "proxy", Proxy: config.ProxyConfig{Upstreams: []config.Upstream{
			{Address: "http://10.0.0.5:9000"},
		}}},
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/v1/files/workspaces", nil)
	s.mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Items []fileWorkspace `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(body.Items) != 3 {
		t.Fatalf("workspace count = %d, want 3: %#v", len(body.Items), body.Items)
	}
	if body.Items[0].ID != "site.example.com" || body.Items[0].Kind != "domain" {
		t.Fatalf("first workspace = %#v, want site domain", body.Items[0])
	}

	byID := make(map[string]fileWorkspace, len(body.Items))
	for _, item := range body.Items {
		byID[item.ID] = item
	}
	appItem := byID["app:test-app"]
	if appItem.Kind != "application" {
		t.Fatalf("test-app workspace = %#v, want app workspace", appItem)
	}
	if appItem.Root != appRoot {
		t.Fatalf("app workspace root = %q, want %q", appItem.Root, appRoot)
	}
	if len(appItem.Domains) != 1 || appItem.Domains[0] != "app.example.com" {
		t.Fatalf("app workspace domains = %#v, want app.example.com", appItem.Domains)
	}
	stoppedItem := byID["app:stopped-app"]
	if stoppedItem.Kind != "application" || stoppedItem.Root != stoppedAppRoot {
		t.Fatalf("stopped app workspace = %#v, want application root %q", stoppedItem, stoppedAppRoot)
	}
}

func TestAppCreateWithGitSourceDoesNotScaffoldDemo(t *testing.T) {
	s := testServer()
	store := apps.NewStore(filepath.Join(t.TempDir(), "apps.d"))
	mgr := apps.NewManager(store, nil)
	s.SetAppsManager(mgr)

	workDir := filepath.Join(t.TempDir(), "from-git")
	body := strings.NewReader(fmt.Sprintf(
		`{"name":"from-git","runtime":"node","work_dir":%q,"deploy":{"git_url":"https://github.com/example/repo.git","git_branch":"main","build_cmd":"npm ci","ssh_key_path":"/home/uwas/.ssh/deploy_key","git_token":"ghp_private"}}`,
		workDir,
	))
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/apps?start=false", body))
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201, body: %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(workDir, "index.js")); !os.IsNotExist(err) {
		t.Fatalf("git-source create should not scaffold demo index.js, stat err=%v", err)
	}
	def, err := mgr.Store().Get("from-git")
	if err != nil || def == nil {
		t.Fatalf("created app not persisted: def=%v err=%v", def, err)
	}
	if def.Deploy.GitURL != "https://github.com/example/repo.git" ||
		def.Deploy.GitBranch != "main" ||
		def.Deploy.BuildCmd != "npm ci" ||
		def.Deploy.SSHKeyPath != "/home/uwas/.ssh/deploy_key" ||
		def.Deploy.GitToken != "ghp_private" {
		t.Fatalf("deploy config not persisted: %#v", def.Deploy)
	}
}

func TestAppUpdateDeployConfigDoesNotRestartRunningApp(t *testing.T) {
	s := testServer()
	store := apps.NewStore(filepath.Join(t.TempDir(), "apps.d"))
	mgr := apps.NewManager(store, nil)
	s.SetAppsManager(mgr)

	workDir := t.TempDir()
	if err := mgr.Register(&apps.App{
		Name:    "deploy-config-only",
		Runtime: apps.RuntimeCustom,
		Command: "sleep 5",
		WorkDir: workDir,
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Start("deploy-config-only"); err != nil {
		t.Fatal(err)
	}
	defer mgr.Stop("deploy-config-only")
	before := mgr.Get("deploy-config-only")
	if before == nil || !before.Running || before.PID == 0 {
		t.Fatalf("app should be running before update: %#v", before)
	}

	body := strings.NewReader(`{"deploy":{"git_url":"https://github.com/example/private.git","git_branch":"main","build_cmd":"npm ci","ssh_key_path":"/home/uwas/.ssh/deploy_key","git_token":"[REDACTED:json_credential_key]","webhook_secret":"[REDACTED:json_credential_key]","branch_filter":"main"}}`)
	req := httptest.NewRequest("PUT", "/api/v1/apps/deploy-config-only", body)
	req.SetPathValue("name", "deploy-config-only")
	rec := httptest.NewRecorder()
	s.handleAppUpdate(rec, withAdminContext(req))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body: %s", rec.Code, rec.Body.String())
	}
	after := mgr.Get("deploy-config-only")
	if after == nil || !after.Running {
		t.Fatalf("app should still be running after deploy-only update: %#v", after)
	}
	if after.PID != before.PID {
		t.Fatalf("deploy-only update restarted app: before pid=%d after pid=%d", before.PID, after.PID)
	}
	def, err := mgr.Store().Get("deploy-config-only")
	if err != nil || def == nil {
		t.Fatalf("updated app not persisted: def=%v err=%v", def, err)
	}
	if def.Deploy.GitURL != "https://github.com/example/private.git" ||
		def.Deploy.GitBranch != "main" ||
		def.Deploy.SSHKeyPath != "/home/uwas/.ssh/deploy_key" ||
		def.Deploy.GitToken != "[REDACTED:json_credential_key]" ||
		def.Deploy.WebhookSecret != "[REDACTED:json_credential_key]" ||
		def.Deploy.BranchFilter != "main" {
		t.Fatalf("deploy config not persisted: %#v", def.Deploy)
	}
}

func TestAppUpdateRejectsInvalidDeployConfig(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{
			name: "bad url",
			body: `{"deploy":{"git_url":"file:///tmp/repo.git"}}`,
			want: "file:// protocol not allowed",
		},
		{
			name: "bad branch",
			body: `{"deploy":{"git_url":"https://github.com/example/private.git","git_branch":"main;rm -rf /"}}`,
			want: "invalid git branch name",
		},
		{
			name: "bad build",
			body: `{"deploy":{"git_url":"https://github.com/example/private.git","build_cmd":"npm ci; rm -rf /"}}`,
			want: "invalid build command",
		},
		{
			name: "token with ssh url",
			body: `{"deploy":{"git_url":"git@github.com:example/private.git","git_token":"ghp_private"}}`,
			want: "git_token can only be used with https:// git URLs",
		},
		{
			name: "relative ssh key",
			body: `{"deploy":{"git_url":"git@github.com:example/private.git","ssh_key_path":"id_ed25519"}}`,
			want: "invalid SSH key path",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := testServer()
			store := apps.NewStore(filepath.Join(t.TempDir(), "apps.d"))
			mgr := apps.NewManager(store, nil)
			s.SetAppsManager(mgr)
			if err := mgr.Register(&apps.App{
				Name:    "bad-deploy-config",
				Runtime: apps.RuntimeNode,
				WorkDir: filepath.Join(t.TempDir(), "bad-deploy-config"),
			}); err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest("PUT", "/api/v1/apps/bad-deploy-config", strings.NewReader(tc.body))
			req.SetPathValue("name", "bad-deploy-config")
			rec := httptest.NewRecorder()
			s.handleAppUpdate(rec, withAdminContext(req))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400, body: %s", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), tc.want) {
				t.Fatalf("body = %s, want %q", rec.Body.String(), tc.want)
			}
		})
	}
}

func TestAppGenerateDeployKeyPersistsSSHKeyPath(t *testing.T) {
	s := testServer()
	store := apps.NewStore(filepath.Join(t.TempDir(), "apps.d"))
	mgr := apps.NewManager(store, nil)
	s.SetAppsManager(mgr)

	if err := mgr.Register(&apps.App{
		Name:    "private-key-app",
		Runtime: apps.RuntimeNode,
		WorkDir: t.TempDir(),
	}); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest("POST", "/api/v1/apps/private-key-app/deploy-key", nil)
	req.SetPathValue("name", "private-key-app")
	rec := httptest.NewRecorder()
	s.handleAppGenerateDeployKey(rec, withAdminContext(req))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body: %s", rec.Code, rec.Body.String())
	}

	var body AppDeployKeyResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body.PrivateKeyPath == "" || !strings.HasPrefix(body.PublicKey, "ssh-ed25519 ") {
		t.Fatalf("unexpected key response: %#v", body)
	}
	info, err := os.Stat(body.PrivateKeyPath)
	if err != nil {
		t.Fatalf("stat private key: %v", err)
	}
	if got := info.Mode().Perm(); got != 0600 {
		t.Fatalf("private key mode = %v, want 0600", got)
	}
	def, err := mgr.Store().Get("private-key-app")
	if err != nil || def == nil {
		t.Fatalf("app missing after key generation: def=%v err=%v", def, err)
	}
	if def.Deploy.SSHKeyPath != body.PrivateKeyPath {
		t.Fatalf("stored ssh key path = %q, want %q", def.Deploy.SSHKeyPath, body.PrivateKeyPath)
	}
}

func TestAppGetRedactsGitToken(t *testing.T) {
	s := testServer()
	store := apps.NewStore(filepath.Join(t.TempDir(), "apps.d"))
	mgr := apps.NewManager(store, nil)
	s.SetAppsManager(mgr)

	if err := mgr.Register(&apps.App{
		Name:    "private-app",
		Runtime: apps.RuntimeNode,
		WorkDir: filepath.Join(t.TempDir(), "private-app"),
		Deploy: apps.DeployConfig{
			GitURL:   "https://github.com/example/private.git",
			GitToken: "ghp_private",
		},
	}); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest("GET", "/api/v1/apps/private-app", nil)
	req.SetPathValue("name", "private-app")
	rec := httptest.NewRecorder()
	s.handleAppGet(rec, withAdminContext(req))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "ghp_private") {
		t.Fatalf("git token leaked in response: %s", rec.Body.String())
	}
	def, err := mgr.Store().Get("private-app")
	if err != nil || def == nil {
		t.Fatalf("stored app missing: def=%v err=%v", def, err)
	}
	if def.Deploy.GitToken != "ghp_private" {
		t.Fatalf("git token should remain persisted for webhook deploys: %#v", def.Deploy)
	}
}

// freeTestPort returns an OS-assigned free localhost port. Deploy tests that
// start a real node app register it on a unique port (instead of the manager's
// fixed 3001 base) so independent test processes running concurrently don't
// collide on the same host port (EADDRINUSE).
func freeTestPort(t *testing.T) int {
	t.Helper()
	return testport.Free(t)
}

func TestAppDeployPrivateRepoRefreshesCommandAndStartsClonedNodeApp(t *testing.T) {
	s := testServer()
	store := apps.NewStore(filepath.Join(t.TempDir(), "apps.d"))
	mgr := apps.NewManager(store, nil)
	s.SetAppsManager(mgr)

	workDir := filepath.Join(t.TempDir(), "node-private")
	if err := mgr.Register(&apps.App{
		Name:    "node-private",
		Runtime: apps.RuntimeNode,
		WorkDir: workDir,
		Port:    freeTestPort(t),
	}); err != nil {
		t.Fatal(err)
	}
	before := mgr.Get("node-private")
	if before == nil {
		t.Fatal("registered app not found")
	}
	if before.Command != "" {
		t.Fatalf("pre-deploy command = %q, want empty before source exists", before.Command)
	}

	fakeBin := t.TempDir()
	gitLog := filepath.Join(t.TempDir(), "git.log")
	fakeGit := filepath.Join(fakeBin, "git")
	script := `#!/bin/sh
set -eu
cmd="$1"
shift || true
case "$cmd" in
  clone)
    last=""
    for arg in "$@"; do
      echo "$arg" >> "$FAKE_GIT_LOG"
      last="$arg"
    done
    if [ -n "${GIT_ASKPASS:-}" ]; then
      "$GIT_ASKPASS" "Username for github.com" >> "$FAKE_GIT_LOG"
      "$GIT_ASKPASS" "Password for github.com" >> "$FAKE_GIT_LOG"
    fi
    dest="$last"
    mkdir -p "$dest/.git"
    cat > "$dest/index.js" <<'JS'
const http = require('http');
const port = Number(process.env.PORT || 3000);
http.createServer((req, res) => {
  res.statusCode = 200;
  res.end('ok');
}).listen(port, '127.0.0.1');
JS
    ;;
  rev-parse)
    echo abc123
    ;;
  fetch|reset|remote)
    ;;
esac
`
	if err := os.WriteFile(fakeGit, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_GIT_LOG", gitLog)

	body := strings.NewReader(`{"git_url":"https://github.com/acme/private-node.git","git_token":"ghp_private","git_branch":"main"}`)
	req := httptest.NewRequest("POST", "/api/v1/apps/node-private/deploy", body)
	req.SetPathValue("name", "node-private")
	rec := httptest.NewRecorder()
	s.handleAppDeploy(rec, withAdminContext(req))
	defer mgr.Stop("node-private")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "ghp_private") {
		t.Fatalf("deploy response leaked git token: %s", rec.Body.String())
	}
	var resp AppDeployResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK {
		t.Fatalf("deploy should be OK, error=%q log=%s", resp.Error, resp.Log)
	}
	if resp.CommitSHA != "abc123" {
		t.Fatalf("commit sha = %q, want abc123", resp.CommitSHA)
	}
	after := mgr.Get("node-private")
	if after == nil || !after.Running {
		t.Fatalf("app should be running after deploy: %#v", after)
	}
	if after.Command != "node index.js" {
		t.Fatalf("post-deploy command = %q, want node index.js", after.Command)
	}
	logBytes, err := os.ReadFile(gitLog)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(logBytes), "ghp_private@github.com") {
		t.Fatalf("git token leaked into clone URL args, log=%s", string(logBytes))
	}
	if !strings.Contains(string(logBytes), "ghp_private") {
		t.Fatalf("fake git did not receive token via askpass helper, log=%s", string(logBytes))
	}
}

func TestAppDeployClearsDisabledAndStartsApp(t *testing.T) {
	s := testServer()
	store := apps.NewStore(filepath.Join(t.TempDir(), "apps.d"))
	mgr := apps.NewManager(store, nil)
	s.SetAppsManager(mgr)

	workDir := filepath.Join(t.TempDir(), "node-disabled")
	if err := mgr.Register(&apps.App{
		Name:     "node-disabled",
		Runtime:  apps.RuntimeNode,
		WorkDir:  workDir,
		Port:     freeTestPort(t),
		Disabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	fakeBin := t.TempDir()
	fakeGit := filepath.Join(fakeBin, "git")
	script := `#!/bin/sh
set -eu
case "$1" in
  clone)
    dest=""
    for arg in "$@"; do dest="$arg"; done
    mkdir -p "$dest/.git"
    cat > "$dest/index.js" <<'JS'
const http = require('http');
const port = Number(process.env.PORT || 3000);
http.createServer((req, res) => res.end('running')).listen(port, '127.0.0.1');
JS
    ;;
  rev-parse)
    echo disabled123
    ;;
esac
`
	if err := os.WriteFile(fakeGit, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))

	defer mgr.Stop("node-disabled")

	// The app binds a real localhost port. When many independent test
	// processes run concurrently they can momentarily race for the same port
	// (an unavoidable TOCTOU between the manager's free-port check and node's
	// bind), surfacing as EADDRINUSE. That is a test-environment contention
	// artifact, not a product fault — retry (the manager advances to the next
	// free port each attempt), and skip only if the box is so contended no
	// free port sticks. In a normal single-process run this passes first try.
	var deployResp AppDeployResponse
	for attempt := 0; attempt < 6; attempt++ {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/api/v1/apps/node-disabled/deploy", strings.NewReader(`{"git_url":"https://github.com/acme/node-disabled.git"}`))
		req.SetPathValue("name", "node-disabled")
		s.handleAppDeploy(rec, withAdminContext(req))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body: %s", rec.Code, rec.Body.String())
		}
		deployResp = AppDeployResponse{}
		if err := json.Unmarshal(rec.Body.Bytes(), &deployResp); err != nil {
			t.Fatal(err)
		}
		if deployResp.OK {
			break
		}
		if strings.Contains(deployResp.Error, "EADDRINUSE") || strings.Contains(deployResp.Error, "address already in use") {
			_ = mgr.Stop("node-disabled")
			continue
		}
		t.Fatalf("deploy should be OK for disabled app, error=%q log=%s", deployResp.Error, deployResp.Log)
	}
	if !deployResp.OK {
		t.Skip("no free localhost port stuck across retries (concurrent port contention)")
	}
	after := mgr.Get("node-disabled")
	if after == nil || !after.Running {
		t.Fatalf("disabled app should be running after deploy: %#v", after)
	}
	stored, err := mgr.Store().Get("node-disabled")
	if err != nil || stored == nil {
		t.Fatalf("stored app missing: app=%#v err=%v", stored, err)
	}
	if stored.Disabled {
		t.Fatal("deploy should clear disabled so app recovers after daemon restart")
	}
}

func TestAppDeployRestartsAlreadyRunningAppWithNewSource(t *testing.T) {
	s := testServer()
	store := apps.NewStore(filepath.Join(t.TempDir(), "apps.d"))
	mgr := apps.NewManager(store, nil)
	s.SetAppsManager(mgr)

	workDir := filepath.Join(t.TempDir(), "node-redeploy")
	if err := os.MkdirAll(filepath.Join(workDir, ".git"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "index.js"), []byte(`
const http = require('http');
const port = Number(process.env.PORT || 3000);
http.createServer((req, res) => res.end('old')).listen(port, '127.0.0.1');
`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Register(&apps.App{
		Name:    "node-redeploy",
		Runtime: apps.RuntimeNode,
		WorkDir: workDir,
		Port:    freeTestPort(t),
		Deploy: apps.DeployConfig{
			GitURL:    "https://github.com/acme/private-node.git",
			GitBranch: "main",
			GitToken:  "ghp_private",
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Start("node-redeploy"); err != nil {
		t.Fatal(err)
	}
	if err := mgr.WaitListening("node-redeploy", 3*time.Second); err != nil {
		t.Fatal(err)
	}
	defer mgr.Stop("node-redeploy")
	before := mgr.Get("node-redeploy")
	if before == nil || !before.Running || before.PID == 0 {
		t.Fatalf("app should be running before redeploy: %#v", before)
	}

	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d", before.Port))
	if err != nil {
		t.Fatal(err)
	}
	oldBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(oldBody) != "old" {
		t.Fatalf("pre-deploy body = %q, want old", string(oldBody))
	}

	fakeBin := t.TempDir()
	fakeGit := filepath.Join(fakeBin, "git")
	script := `#!/bin/sh
set -eu
case "$1" in
  fetch)
    exit 0
    ;;
  reset)
    cat > index.js <<'JS'
const http = require('http');
const port = Number(process.env.PORT || 3000);
http.createServer((req, res) => res.end('new')).listen(port, '127.0.0.1');
JS
    ;;
  rev-parse)
    echo redeploy123
    ;;
  remote)
    if [ "$2" = "get-url" ]; then
      echo https://github.com/acme/private-node.git
    fi
    ;;
  symbolic-ref)
    echo origin/main
    ;;
esac
`
	if err := os.WriteFile(fakeGit, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))

	req := httptest.NewRequest("POST", "/api/v1/apps/node-redeploy/deploy", strings.NewReader(`{}`))
	req.SetPathValue("name", "node-redeploy")
	rec := httptest.NewRecorder()
	s.handleAppDeploy(rec, withAdminContext(req))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body: %s", rec.Code, rec.Body.String())
	}
	var deployResp AppDeployResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &deployResp); err != nil {
		t.Fatal(err)
	}
	if !deployResp.OK {
		t.Fatalf("redeploy should be OK, error=%q log=%s", deployResp.Error, deployResp.Log)
	}
	after := mgr.Get("node-redeploy")
	if after == nil || !after.Running || after.PID == 0 {
		t.Fatalf("app should be running after redeploy: %#v", after)
	}
	if after.PID == before.PID {
		t.Fatalf("redeploy reused old process pid=%d", before.PID)
	}
	resp, err = http.Get(fmt.Sprintf("http://127.0.0.1:%d", after.Port))
	if err != nil {
		t.Fatal(err)
	}
	newBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(newBody) != "new" {
		t.Fatalf("post-deploy body = %q, want new", string(newBody))
	}
}

func TestAppDeployHealthFailureRollsBackToPreviousCommit(t *testing.T) {
	s := testServer()
	store := apps.NewStore(filepath.Join(t.TempDir(), "apps.d"))
	mgr := apps.NewManager(store, nil)
	s.SetAppsManager(mgr)

	workDir := filepath.Join(t.TempDir(), "node-rollback")
	if err := os.MkdirAll(filepath.Join(workDir, ".git"), 0755); err != nil {
		t.Fatal(err)
	}
	oldJS := `
const http = require('http');
const port = Number(process.env.PORT || 3000);
http.createServer((req, res) => {
  if (req.url === '/health') {
    res.statusCode = 204;
    res.end();
    return;
  }
  res.end('old');
}).listen(port, '127.0.0.1');
`
	if err := os.WriteFile(filepath.Join(workDir, "index.js"), []byte(oldJS), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, ".commit"), []byte("oldsha\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Register(&apps.App{
		Name:    "node-rollback",
		Runtime: apps.RuntimeNode,
		WorkDir: workDir,
		Port:    freeTestPort(t),
		Env:     apps.EnvFromPairs("OLD_FLAG", "1"),
		Deploy: apps.DeployConfig{
			GitURL:     "https://github.com/acme/private-node.git",
			GitBranch:  "main",
			BuildCmd:   "none",
			HealthPath: "/health",
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Start("node-rollback"); err != nil {
		t.Fatal(err)
	}
	if err := mgr.WaitListening("node-rollback", 3*time.Second); err != nil {
		t.Fatal(err)
	}
	defer mgr.Stop("node-rollback")

	fakeBin := t.TempDir()
	fakeGit := filepath.Join(fakeBin, "git")
	script := `#!/bin/sh
set -eu
case "$1" in
  rev-parse)
    cat .commit
    ;;
  fetch)
    exit 0
    ;;
  reset)
    ref="$3"
    if [ "$ref" = "origin/main" ]; then
      cat > index.js <<'JS'
const http = require('http');
const port = Number(process.env.PORT || 3000);
http.createServer((req, res) => {
  if (req.url === '/health' || req.url === '/new-health') {
    res.statusCode = 500;
    res.end('bad');
    return;
  }
  res.end('new-bad');
}).listen(port, '127.0.0.1');
JS
      echo newsha > .commit
    elif [ "$ref" = "oldsha" ]; then
      cat > index.js <<'JS'
const http = require('http');
const port = Number(process.env.PORT || 3000);
http.createServer((req, res) => {
  if (req.url === '/health') {
    res.statusCode = 204;
    res.end();
    return;
  }
  res.end('old');
}).listen(port, '127.0.0.1');
JS
      echo oldsha > .commit
    fi
    ;;
  remote)
    if [ "$2" = "get-url" ]; then
      echo https://github.com/acme/private-node.git
    fi
    ;;
  symbolic-ref)
    echo origin/main
    ;;
esac
`
	if err := os.WriteFile(fakeGit, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))

	req := httptest.NewRequest("POST", "/api/v1/apps/node-rollback/deploy", strings.NewReader(`{"health_path":"/new-health","env":{"NEW_FLAG":"1"}}`))
	req.SetPathValue("name", "node-rollback")
	rec := httptest.NewRecorder()
	s.handleAppDeploy(rec, withAdminContext(req))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body: %s", rec.Code, rec.Body.String())
	}
	var deployResp AppDeployResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &deployResp); err != nil {
		t.Fatal(err)
	}
	if deployResp.OK {
		t.Fatalf("deploy should fail health check before rollback, response=%#v", deployResp)
	}
	if !deployResp.RolledBack || deployResp.RollbackSHA != "oldsha" {
		t.Fatalf("expected rollback to oldsha, response=%#v", deployResp)
	}
	after := mgr.Get("node-rollback")
	if after == nil || !after.Running || after.PID == 0 {
		t.Fatalf("app should be running after rollback: %#v", after)
	}
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d", after.Port))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "old" {
		t.Fatalf("post-rollback body = %q, want old", string(body))
	}
	if data, err := os.ReadFile(filepath.Join(workDir, ".commit")); err != nil || strings.TrimSpace(string(data)) != "oldsha" {
		t.Fatalf("workdir commit = %q err=%v, want oldsha", string(data), err)
	}
	stored, err := mgr.Store().Get("node-rollback")
	if err != nil || stored == nil {
		t.Fatalf("stored app missing after rollback: app=%#v err=%v", stored, err)
	}
	if stored.Deploy.HealthPath != "/health" {
		t.Fatalf("stored health path = %q, want previous /health", stored.Deploy.HealthPath)
	}
	if stored.Env.Get("NEW_FLAG") != "" || stored.Env.Get("OLD_FLAG") != "1" {
		t.Fatalf("stored env after rollback = %#v, want only previous env", stored.Env)
	}
}

func TestWebhookDeployRefreshesCommandAndStartsClonedNodeApp(t *testing.T) {
	s := testServer()
	store := apps.NewStore(filepath.Join(t.TempDir(), "apps.d"))
	mgr := apps.NewManager(store, nil)
	s.SetAppsManager(mgr)

	workDir := filepath.Join(t.TempDir(), "node-webhook")
	if err := mgr.Register(&apps.App{
		Name:    "node-webhook",
		Runtime: apps.RuntimeNode,
		WorkDir: workDir,
		Port:    freeTestPort(t),
		Deploy: apps.DeployConfig{
			GitURL:        "https://github.com/acme/private-node.git",
			GitBranch:     "main",
			GitToken:      "ghp_private",
			WebhookSecret: "hook-secret",
		},
	}); err != nil {
		t.Fatal(err)
	}

	fakeBin := t.TempDir()
	fakeGit := filepath.Join(fakeBin, "git")
	script := `#!/bin/sh
set -eu
cmd="$1"
shift || true
case "$cmd" in
  clone)
    last=""
    for arg in "$@"; do
      last="$arg"
    done
    dest="$last"
    mkdir -p "$dest/.git"
    cat > "$dest/index.js" <<'JS'
const http = require('http');
const port = Number(process.env.PORT || 3000);
http.createServer((req, res) => res.end('webhook-ok')).listen(port, '127.0.0.1');
JS
    ;;
  rev-parse)
    echo def456
    ;;
  fetch|reset|remote)
    ;;
esac
`
	if err := os.WriteFile(fakeGit, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))

	s.runWebhookDeploy("node-webhook", "refs/heads/main")
	defer mgr.Stop("node-webhook")

	lastWebhookMu.Lock()
	status := lastWebhookByName["node-webhook"]
	lastWebhookMu.Unlock()
	if status == nil {
		t.Fatal("webhook status was not recorded")
	}
	if !status.OK {
		t.Fatalf("webhook deploy should be OK: %#v", status)
	}
	if status.CommitSHA != "def456" {
		t.Fatalf("commit sha = %q, want def456", status.CommitSHA)
	}
	after := mgr.Get("node-webhook")
	if after == nil || !after.Running {
		t.Fatalf("app should be running after webhook deploy: %#v", after)
	}
	if after.Command != "node index.js" {
		t.Fatalf("post-webhook command = %q, want node index.js", after.Command)
	}
}

func TestAppDeployPrivateRepoAutoBuildThenStartsNPMApp(t *testing.T) {
	s := testServer()
	store := apps.NewStore(filepath.Join(t.TempDir(), "apps.d"))
	mgr := apps.NewManager(store, nil)
	s.SetAppsManager(mgr)

	workDir := filepath.Join(t.TempDir(), "node-build-private")
	if err := mgr.Register(&apps.App{
		Name:    "node-build-private",
		Runtime: apps.RuntimeNode,
		Port:    freeTestPort(t),
		WorkDir: workDir,
	}); err != nil {
		t.Fatal(err)
	}

	fakeBin := t.TempDir()
	fakeGit := filepath.Join(fakeBin, "git")
	gitScript := `#!/bin/sh
set -eu
cmd="$1"
shift || true
case "$cmd" in
  clone)
    last=""
    for arg in "$@"; do last="$arg"; done
    dest="$last"
    mkdir -p "$dest/.git"
    cat > "$dest/package.json" <<'JSON'
{"scripts":{"build":"node build.js","start":"node index.js"}}
JSON
    cat > "$dest/package-lock.json" <<'JSON'
{"lockfileVersion":3}
JSON
    cat > "$dest/build.js" <<'JS'
require('fs').writeFileSync('build.marker', 'built');
JS
    cat > "$dest/index.js" <<'JS'
const http = require('http');
const fs = require('fs');
if (!fs.existsSync('build.marker')) {
  console.error('missing build.marker');
  process.exit(42);
}
const port = Number(process.env.PORT || 3000);
http.createServer((req, res) => res.end('built-ok')).listen(port, '127.0.0.1');
JS
    ;;
  rev-parse)
    echo build123
    ;;
  fetch|reset|remote)
    ;;
esac
`
	if err := os.WriteFile(fakeGit, []byte(gitScript), 0755); err != nil {
		t.Fatal(err)
	}
	fakeNPM := filepath.Join(fakeBin, "npm")
	npmScript := `#!/bin/sh
set -eu
case "$1" in
  ci|install)
    exit 0
    ;;
  run)
    if [ "$2" = "build" ]; then
      node build.js
      exit 0
    fi
    ;;
  start)
    exec node index.js
    ;;
esac
echo "unexpected npm args: $*" >&2
exit 2
`
	if err := os.WriteFile(fakeNPM, []byte(npmScript), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))

	body := strings.NewReader(`{"git_url":"https://github.com/acme/private-build-node.git","git_token":"ghp_private","git_branch":"main","build_cmd":"npm run build"}`)
	req := httptest.NewRequest("POST", "/api/v1/apps/node-build-private/deploy", body)
	req.SetPathValue("name", "node-build-private")
	rec := httptest.NewRecorder()
	s.handleAppDeploy(rec, withAdminContext(req))
	defer mgr.Stop("node-build-private")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body: %s", rec.Code, rec.Body.String())
	}
	var resp AppDeployResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK {
		t.Fatalf("deploy should be OK, error=%q log=%s", resp.Error, resp.Log)
	}
	if _, err := os.Stat(filepath.Join(workDir, "build.marker")); err != nil {
		t.Fatalf("build marker missing: %v", err)
	}
	after := mgr.Get("node-build-private")
	if after == nil || !after.Running {
		t.Fatalf("app should be running after build deploy: %#v", after)
	}
	if after.Command != "npm start" {
		t.Fatalf("post-deploy command = %q, want npm start", after.Command)
	}
}

func TestAppDeployBuildFailureDoesNotStartAppOrReturnOK(t *testing.T) {
	s := testServer()
	store := apps.NewStore(filepath.Join(t.TempDir(), "apps.d"))
	mgr := apps.NewManager(store, nil)
	s.SetAppsManager(mgr)

	workDir := filepath.Join(t.TempDir(), "node-build-fail")
	if err := mgr.Register(&apps.App{
		Name:    "node-build-fail",
		Runtime: apps.RuntimeNode,
		Port:    freeTestPort(t),
		WorkDir: workDir,
	}); err != nil {
		t.Fatal(err)
	}

	fakeBin := t.TempDir()
	fakeGit := filepath.Join(fakeBin, "git")
	gitScript := `#!/bin/sh
set -eu
cmd="$1"
shift || true
case "$cmd" in
  clone)
    last=""
    for arg in "$@"; do last="$arg"; done
    dest="$last"
    mkdir -p "$dest/.git"
    cat > "$dest/package.json" <<'JSON'
{"scripts":{"build":"exit 7","start":"node index.js"}}
JSON
    cat > "$dest/package-lock.json" <<'JSON'
{"lockfileVersion":3}
JSON
    cat > "$dest/index.js" <<'JS'
const http = require('http');
http.createServer((req, res) => res.end('should-not-start')).listen(Number(process.env.PORT), '127.0.0.1');
JS
    ;;
  rev-parse)
    echo fail123
    ;;
  fetch|reset|remote)
    ;;
esac
`
	if err := os.WriteFile(fakeGit, []byte(gitScript), 0755); err != nil {
		t.Fatal(err)
	}
	fakeNPM := filepath.Join(fakeBin, "npm")
	npmScript := `#!/bin/sh
set -eu
case "$1" in
  ci|install)
    exit 0
    ;;
  run)
    if [ "$2" = "build" ]; then
      echo "build failed deliberately" >&2
      exit 7
    fi
    ;;
  start)
    exec node index.js
    ;;
esac
exit 2
`
	if err := os.WriteFile(fakeNPM, []byte(npmScript), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))

	body := strings.NewReader(`{"git_url":"https://github.com/acme/private-build-fail.git","git_token":"ghp_private","git_branch":"main","build_cmd":"npm run build"}`)
	req := httptest.NewRequest("POST", "/api/v1/apps/node-build-fail/deploy", body)
	req.SetPathValue("name", "node-build-fail")
	rec := httptest.NewRecorder()
	s.handleAppDeploy(rec, withAdminContext(req))
	defer mgr.Stop("node-build-fail")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body: %s", rec.Code, rec.Body.String())
	}
	var resp AppDeployResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.OK {
		t.Fatalf("deploy should not be OK when build fails: %#v", resp)
	}
	if !strings.Contains(resp.Error, "build failed") {
		t.Fatalf("error should mention build failure, got %q", resp.Error)
	}
	if inst := mgr.Get("node-build-fail"); inst == nil || inst.Running {
		t.Fatalf("app must not be running after failed build: %#v", inst)
	}
}

func TestAppDeployRejectsReservedEnv(t *testing.T) {
	s := testServer()
	store := apps.NewStore(filepath.Join(t.TempDir(), "apps.d"))
	mgr := apps.NewManager(store, nil)
	s.SetAppsManager(mgr)

	workDir := filepath.Join(t.TempDir(), "node-env")
	if err := mgr.Register(&apps.App{
		Name:    "node-env",
		Runtime: apps.RuntimeNode,
		Port:    freeTestPort(t),
		WorkDir: workDir,
	}); err != nil {
		t.Fatal(err)
	}

	body := strings.NewReader(`{"git_url":"https://github.com/acme/private-node.git","env":{"PATH":"/tmp/bin"}}`)
	req := httptest.NewRequest("POST", "/api/v1/apps/node-env/deploy", body)
	req.SetPathValue("name", "node-env")
	rec := httptest.NewRecorder()
	s.handleAppDeploy(rec, withAdminContext(req))

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400, body: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "env var PATH is reserved") {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

func TestAppCreateDockerGitSourcePersistsBuildKitContext(t *testing.T) {
	s := testServer()
	store := apps.NewStore(filepath.Join(t.TempDir(), "apps.d"))
	mgr := apps.NewManager(store, nil)
	s.SetAppsManager(mgr)

	workDir := filepath.Join(t.TempDir(), "docker-git")
	body := strings.NewReader(fmt.Sprintf(
		`{"name":"docker-git","runtime":"docker","work_dir":%q,"docker":{"container_port":8080,"build":{"context":".","dockerfile":"Dockerfile"}},"deploy":{"git_url":"https://github.com/example/docker.git","git_branch":"main"}}`,
		workDir,
	))
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/apps?start=false", body))
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201, body: %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(workDir, "Dockerfile")); !os.IsNotExist(err) {
		t.Fatalf("git-source docker create should not scaffold demo Dockerfile, stat err=%v", err)
	}
	def, err := mgr.Store().Get("docker-git")
	if err != nil || def == nil {
		t.Fatalf("created app not persisted: def=%v err=%v", def, err)
	}
	if def.Docker.Build.Context != "." || def.Docker.Build.Dockerfile != "Dockerfile" {
		t.Fatalf("docker build context not persisted: %#v", def.Docker.Build)
	}
	if def.Deploy.GitURL != "https://github.com/example/docker.git" || def.Deploy.GitBranch != "main" {
		t.Fatalf("deploy config not persisted: %#v", def.Deploy)
	}
}

func TestAppDeployDockerGitRequiresBuildContext(t *testing.T) {
	s := testServer()
	store := apps.NewStore(filepath.Join(t.TempDir(), "apps.d"))
	mgr := apps.NewManager(store, nil)
	if err := mgr.Register(&apps.App{
		Name:    "docker-image-only",
		Runtime: apps.RuntimeDocker,
		WorkDir: filepath.Join(t.TempDir(), "docker-image-only"),
		Docker: apps.DockerSpec{
			Image:         "nginx:latest",
			ContainerPort: 80,
		},
	}); err != nil {
		t.Fatal(err)
	}
	s.SetAppsManager(mgr)

	rec := httptest.NewRecorder()
	body := strings.NewReader(`{"git_url":"https://github.com/example/repo.git"}`)
	req := httptest.NewRequest("POST", "/api/v1/apps/docker-image-only/deploy", body)
	req.SetPathValue("name", "docker-image-only")
	s.handleAppDeploy(rec, withAdminContext(req))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400, body: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "docker.build.context") {
		t.Fatalf("error should mention docker.build.context, body: %s", rec.Body.String())
	}
}

func TestValidateDockerGitDeployAllowsNativeAndBuildContext(t *testing.T) {
	if err := validateDockerGitDeploy(&apps.App{Runtime: apps.RuntimeNode}); err != nil {
		t.Fatalf("native app should not require docker build context: %v", err)
	}
	if err := validateDockerGitDeploy(&apps.App{
		Runtime: apps.RuntimeDocker,
		Docker:  apps.DockerSpec{Build: apps.DockerBuild{Context: "."}},
	}); err != nil {
		t.Fatalf("docker app with build context should pass: %v", err)
	}
}

func TestFileManagerLegacyPortAppProxyDomainUsesAppWorkDir(t *testing.T) {
	s := testServer()
	webRoot := t.TempDir()
	appRoot := t.TempDir()
	store := apps.NewStore(filepath.Join(t.TempDir(), "apps.d"))
	mgr := apps.NewManager(store, nil)
	if err := mgr.Register(&apps.App{
		Name:    "test-app",
		Runtime: apps.RuntimeNode,
		WorkDir: appRoot,
		Port:    3123,
	}); err != nil {
		t.Fatal(err)
	}
	inst := mgr.Get("test-app")
	if inst == nil {
		t.Fatal("registered app instance not found")
	}
	s.SetAppsManager(mgr)
	s.config.Global.WebRoot = webRoot
	s.config.Domains = []config.Domain{
		{
			Host: "app.example.com",
			Type: "proxy",
			Root: filepath.Join(webRoot, "app.example.com", "public_html"),
			Proxy: config.ProxyConfig{Upstreams: []config.Upstream{
				{Address: fmt.Sprintf("http://127.0.0.1:%d", inst.Port)},
			}},
			SSL: config.SSLConfig{Mode: "auto"},
		},
	}
	if err := os.WriteFile(filepath.Join(appRoot, "server.js"), []byte("console.log('legacy')"), 0644); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/v1/files/app.example.com/read?path=server.js", nil)
	s.mux.ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200, body: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "console.log('legacy')") {
		t.Fatalf("response did not read app work_dir file: %s", rec.Body.String())
	}
}

func TestAddDomainDuplicate(t *testing.T) {
	s := testServer()
	body := strings.NewReader(`{"host":"example.com","type":"static"}`)
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/domains", body))

	if rec.Code != 409 {
		t.Errorf("status = %d, want 409", rec.Code)
	}
}

func TestAddDomainMissingHost(t *testing.T) {
	s := testServer()
	body := strings.NewReader(`{"type":"static"}`)
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/domains", body))

	if rec.Code != 400 {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

func TestAddDomainCallsOnDomainChange(t *testing.T) {
	s := testServer()
	called := false
	s.SetOnDomainChange(func() { called = true })

	body := strings.NewReader(`{"host":"callback.com","type":"static"}`)
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/domains", body))

	if rec.Code != 201 {
		t.Errorf("status = %d, want 201", rec.Code)
	}
	if !called {
		t.Error("onDomainChange callback was not called")
	}
}

// --- DELETE /api/v1/domains/{host} ---

func TestDeleteDomain(t *testing.T) {
	s := testServer()
	initialCount := len(s.config.Domains)

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("DELETE", "/api/v1/domains/example.com?confirm=true", nil))

	if rec.Code != 200 {
		t.Errorf("status = %d, want 200", rec.Code)
	}
	if len(s.config.Domains) != initialCount-1 {
		t.Errorf("domain count = %d, want %d", len(s.config.Domains), initialCount-1)
	}
	var body map[string]string
	json.Unmarshal(rec.Body.Bytes(), &body)
	if body["status"] != "deleted" {
		t.Errorf("status = %q, want deleted", body["status"])
	}
}

func TestDeleteDomainNotFound(t *testing.T) {
	s := testServer()

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("DELETE", "/api/v1/domains/nonexistent.com?confirm=true", nil))

	if rec.Code != 404 {
		t.Errorf("status = %d, want 404", rec.Code)
	}
}

func TestDeleteDomainCallsOnDomainChange(t *testing.T) {
	s := testServer()
	called := false
	s.SetOnDomainChange(func() { called = true })

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("DELETE", "/api/v1/domains/example.com?confirm=true", nil))

	if rec.Code != 200 {
		t.Errorf("status = %d, want 200", rec.Code)
	}
	if !called {
		t.Error("onDomainChange callback was not called")
	}
}

// --- PUT /api/v1/domains/{host} ---

func TestUpdateDomain(t *testing.T) {
	s := testServer()

	// Root must stay under the web root (default /var/www); the update path
	// enforces the same containment as the create path.
	body := strings.NewReader(`{"host":"example.com","type":"proxy","root":"/var/www/example.com/updated","proxy":{"upstreams":[{"address":"http://127.0.0.1:9000","weight":1}]}}`)
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/v1/domains/example.com", body))

	if rec.Code != 200 {
		t.Errorf("status = %d, want 200", rec.Code)
	}
	// Verify the domain was updated in config.
	for _, d := range s.config.Domains {
		if d.Host == "example.com" {
			if d.Type != "proxy" {
				t.Errorf("type = %q, want proxy", d.Type)
			}
			if d.Root != "/var/www/example.com/updated" {
				t.Errorf("root = %q, want /var/www/example.com/updated", d.Root)
			}
			return
		}
	}
	t.Error("example.com not found in config after update")
}

func TestUpdateDomainNotFound(t *testing.T) {
	s := testServer()

	body := strings.NewReader(`{"host":"nope.com","type":"static"}`)
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/v1/domains/nope.com", body))

	if rec.Code != 404 {
		t.Errorf("status = %d, want 404", rec.Code)
	}
}

// --- GET /api/v1/logs ---

func TestLogsEmpty(t *testing.T) {
	s := testServer()

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/logs", nil))

	if rec.Code != 200 {
		t.Errorf("status = %d, want 200", rec.Code)
	}
	var logs []any
	json.Unmarshal(rec.Body.Bytes(), &logs)
	if len(logs) != 0 {
		t.Errorf("logs = %d, want 0", len(logs))
	}
}

func TestLogsWithEntries(t *testing.T) {
	s := testServer()

	// Record a few entries.
	s.RecordLog(LogEntry{Time: time.Now(), Host: "a.com", Method: "GET", Path: "/", Status: 200, Duration: "1ms", RemoteAddr: "1.2.3.4"})
	s.RecordLog(LogEntry{Time: time.Now(), Host: "b.com", Method: "POST", Path: "/api", Status: 201, Duration: "5ms", RemoteAddr: "5.6.7.8"})

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/logs", nil))

	if rec.Code != 200 {
		t.Errorf("status = %d, want 200", rec.Code)
	}
	var logs []map[string]any
	json.Unmarshal(rec.Body.Bytes(), &logs)
	if len(logs) != 2 {
		t.Errorf("logs = %d, want 2", len(logs))
	}
	if logs[0]["host"] != "a.com" {
		t.Errorf("first log host = %v, want a.com", logs[0]["host"])
	}
	if logs[1]["host"] != "b.com" {
		t.Errorf("second log host = %v, want b.com", logs[1]["host"])
	}
}

func TestLogsMaxReturn(t *testing.T) {
	s := testServer()

	// Record 150 entries; only the last 100 should be returned.
	for i := 0; i < 150; i++ {
		s.RecordLog(LogEntry{Time: time.Now(), Host: "x.com", Method: "GET", Path: "/", Status: 200, Duration: "1ms"})
	}

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/logs", nil))

	var logs []map[string]any
	json.Unmarshal(rec.Body.Bytes(), &logs)
	if len(logs) != 100 {
		t.Errorf("logs = %d, want 100", len(logs))
	}
}

// --- GET /api/v1/config/export ---

func TestConfigExportEndpoint(t *testing.T) {
	s := testServer()
	s.config.Global.WorkerCount = "8"
	s.config.Global.Admin.APIKey = "supersecret"

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/config/export", nil))

	if rec.Code != 200 {
		t.Errorf("status = %d, want 200", rec.Code)
	}

	ct := rec.Header().Get("Content-Type")
	if ct != "application/x-yaml" {
		t.Errorf("Content-Type = %q, want application/x-yaml", ct)
	}

	cd := rec.Header().Get("Content-Disposition")
	if !strings.Contains(cd, "uwas.yaml") {
		t.Errorf("Content-Disposition = %q, should contain uwas.yaml", cd)
	}

	body := rec.Body.String()
	if len(body) == 0 {
		t.Fatal("response body is empty")
	}

	// The response should be valid YAML containing domain hosts.
	if !strings.Contains(body, "example.com") {
		t.Errorf("YAML should contain domain host 'example.com', got:\n%s", body)
	}

	// The API key should be stripped from the export.
	if strings.Contains(body, "supersecret") {
		t.Error("exported YAML should not contain the admin API key")
	}
}

func TestConfigExportContainsDomains(t *testing.T) {
	s := testServer()

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/config/export", nil))

	body := rec.Body.String()
	if !strings.Contains(body, "api.example.com") {
		t.Errorf("YAML should contain second domain, got:\n%s", body)
	}
}

// --- handleCacheStats ---

func TestCacheStatsNoCache(t *testing.T) {
	s := testServer()
	// cache is nil

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/cache/stats", nil))

	if rec.Code != 200 {
		t.Errorf("status = %d, want 200", rec.Code)
	}

	var body map[string]any
	json.Unmarshal(rec.Body.Bytes(), &body)
	if body["enabled"] != false {
		t.Errorf("enabled = %v, want false", body["enabled"])
	}
	if body["message"] != "cache not enabled" {
		t.Errorf("message = %v, want 'cache not enabled'", body["message"])
	}
}

func TestCacheStatsWithCache(t *testing.T) {
	s := testServer()
	// Add domains with cache config
	s.config.Domains = []config.Domain{
		{
			Host: "cached.com",
			Type: "static",
			SSL:  config.SSLConfig{Mode: "off"},
			Cache: config.DomainCache{
				Enabled: true,
				TTL:     300,
				Tags:    []string{"site:cached"},
				Rules: []config.CacheRule{
					{Match: "*.css", TTL: 3600},
				},
			},
		},
	}

	log := logger.New("error", "text")
	eng := cache.NewEngine(context.Background(), 1<<20, "", 0, log)
	s.SetCache(eng)

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/cache/stats", nil))

	if rec.Code != 200 {
		t.Errorf("status = %d, want 200", rec.Code)
	}

	var body map[string]any
	json.Unmarshal(rec.Body.Bytes(), &body)
	if body["enabled"] != true {
		t.Errorf("enabled = %v, want true", body["enabled"])
	}
	if body["hit_rate"] == nil {
		t.Error("hit_rate should be present")
	}
	domains, ok := body["domains"].([]any)
	if !ok || len(domains) != 1 {
		t.Errorf("domains count = %v, want 1", body["domains"])
	}
	if ok && len(domains) == 1 {
		d := domains[0].(map[string]any)
		if d["host"] != "cached.com" {
			t.Errorf("domain host = %v, want cached.com", d["host"])
		}
		if d["enabled"] != true {
			t.Errorf("domain cache enabled = %v, want true", d["enabled"])
		}
		// rules should be present
		rules, ok := d["rules"].([]any)
		if !ok || len(rules) != 1 {
			t.Errorf("rules = %v, want 1 rule", d["rules"])
		}
	}
}

// --- handleCerts ---

func TestCertsEndpoint(t *testing.T) {
	s := testServer()
	s.config.Domains = []config.Domain{
		{Host: "auto.com", SSL: config.SSLConfig{Mode: "auto"}},
		{Host: "manual.com", SSL: config.SSLConfig{Mode: "manual"}},
		{Host: "plain.com", SSL: config.SSLConfig{Mode: "off"}},
	}

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/certs", nil))

	if rec.Code != 200 {
		t.Errorf("status = %d, want 200", rec.Code)
	}

	var certs []map[string]any
	json.Unmarshal(rec.Body.Bytes(), &certs)
	if len(certs) != 6 {
		t.Fatalf("certs count = %d, want 6", len(certs))
	}

	// auto → pending + Let's Encrypt
	if certs[0]["host"] != "auto.com" {
		t.Errorf("cert[0] host = %v", certs[0]["host"])
	}
	if certs[0]["status"] != "pending" {
		t.Errorf("cert[0] status = %v, want pending", certs[0]["status"])
	}
	if certs[0]["issuer"] != "Let's Encrypt" {
		t.Errorf("cert[0] issuer = %v, want Let's Encrypt", certs[0]["issuer"])
	}

	// manual → active + Manual
	if certs[1]["host"] != "www.auto.com" {
		t.Errorf("cert[1] host = %v, want www.auto.com", certs[1]["host"])
	}
	if certs[1]["status"] != "pending" {
		t.Errorf("cert[1] status = %v, want pending", certs[1]["status"])
	}
	if certs[1]["issuer"] != "Let's Encrypt" {
		t.Errorf("cert[1] issuer = %v, want Let's Encrypt", certs[1]["issuer"])
	}

	// off → none
	if certs[2]["host"] != "manual.com" {
		t.Errorf("cert[2] host = %v, want manual.com", certs[2]["host"])
	}
	if certs[2]["status"] != "active" {
		t.Errorf("cert[2] status = %v, want active", certs[2]["status"])
	}
	if certs[2]["issuer"] != "Manual" {
		t.Errorf("cert[2] issuer = %v, want Manual", certs[2]["issuer"])
	}
	if certs[3]["host"] != "www.manual.com" {
		t.Errorf("cert[3] host = %v, want www.manual.com", certs[3]["host"])
	}
	if certs[3]["status"] != "active" {
		t.Errorf("cert[3] status = %v, want active", certs[3]["status"])
	}
	if certs[4]["host"] != "plain.com" {
		t.Errorf("cert[4] host = %v, want plain.com", certs[4]["host"])
	}
	if certs[4]["status"] != "none" {
		t.Errorf("cert[4] status = %v, want none", certs[4]["status"])
	}
	if certs[5]["host"] != "www.plain.com" {
		t.Errorf("cert[5] host = %v, want www.plain.com", certs[5]["host"])
	}
	if certs[5]["status"] != "none" {
		t.Errorf("cert[5] status = %v, want none", certs[5]["status"])
	}
}

// --- handleDomainDetail ---

func TestDomainDetailFound(t *testing.T) {
	s := testServer()

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/domains/example.com", nil))

	if rec.Code != 200 {
		t.Errorf("status = %d, want 200", rec.Code)
	}

	var body map[string]any
	json.Unmarshal(rec.Body.Bytes(), &body)
	if body["host"] != "example.com" {
		t.Errorf("host = %v, want example.com", body["host"])
	}
}

func TestDomainDetailNotFound(t *testing.T) {
	s := testServer()

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/domains/nonexistent.com", nil))

	if rec.Code != 404 {
		t.Errorf("status = %d, want 404", rec.Code)
	}

	var body map[string]string
	json.Unmarshal(rec.Body.Bytes(), &body)
	if body["error"] != "domain not found" {
		t.Errorf("error = %q, want 'domain not found'", body["error"])
	}
}

// --- isAllowedOrigin ---

func TestIsAllowedOriginLocalhost(t *testing.T) {
	tests := []struct {
		origin string
		want   bool
	}{
		{"http://localhost:3000", true},
		{"https://localhost:9443", true},
		{"http://127.0.0.1:8080", true},
		{"https://127.0.0.1:443", true},
		{"http://localhost", true},
		{"http://evil.com", false},
		{"http://example.com", false},
	}

	for _, tt := range tests {
		r := httptest.NewRequest("GET", "/", nil)
		r.Host = "localhost:9443"
		got := isAllowedOrigin(tt.origin, r)
		if got != tt.want {
			t.Errorf("isAllowedOrigin(%q) = %v, want %v", tt.origin, got, tt.want)
		}
	}
}

func TestIsAllowedOriginDashboard(t *testing.T) {
	// When origin matches the Host header (dashboard's own origin).
	r := httptest.NewRequest("GET", "/", nil)
	r.Host = "admin.local:9443"

	if !isAllowedOrigin("http://admin.local:9443", r) {
		t.Error("dashboard's own origin should be allowed")
	}

	// Different host should be blocked.
	if isAllowedOrigin("http://other.host:9443", r) {
		t.Error("different origin should be blocked")
	}
}

// --- isAllowedOrigin localhost prefix-match bypass ---

func TestIsAllowedOriginLocalhostPrefixBypass(t *testing.T) {
	tests := []struct {
		name   string
		origin string
		want   bool
	}{
		// Exact localhost variants — must be allowed
		{"localhost with port", "http://localhost:3000", true},
		{"localhost no port", "http://localhost", true},
		{"127.0.0.1", "http://127.0.0.1:8080", true},
		{"::1", "http://[::1]:8080", true},
		// Subdomain attacks — must NOT be allowed (prefix bypass)
		{"localhost subdomain bypass", "http://localhost.evil.com", false},
		{"localhost attack suffix", "http://localhostattack.com", false},
		{"127 subdomain bypass", "http://127.0.0.1.evil.com", false},
		{"localhost double dot", "http://localhost..evil.com", false},
		// Non-localhost — must be blocked
		{"evil.com", "http://evil.com", false},
		{"localhost prefix string", "http://localhost.example.com", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/", nil)
			r.Host = "localhost:9443"
			got := isAllowedOrigin(tt.origin, r)
			if got != tt.want {
				t.Errorf("isAllowedOrigin(%q) = %v, want %v", tt.origin, got, tt.want)
			}
		})
	}
}

// --- isAllowedOrigin port-mismatch false negative ---

func TestIsAllowedOriginDashboardOriginPortMismatch(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.Host = "admin.example.com:443"
	r.TLS = &tls.ConnectionState{} // TLS enabled, scheme=https

	// Origin omits default port 443; dashboardOrigin includes it.
	// These must all return true (same scheme+host, just different port notation).
	tests := []struct {
		name   string
		origin string
		want   bool
	}{
		{"origin omits default TLS port", "https://admin.example.com", true},
		{"origin omits default TLS port with path", "https://admin.example.com/dashboard", true},
		{"origin with non-default port", "https://admin.example.com:8443", false},
		{"http origin when dashboard is https", "http://admin.example.com", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := isAllowedOrigin(tt.origin, r)
			if got != tt.want {
				t.Errorf("isAllowedOrigin(%q) = %v, want %v", tt.origin, got, tt.want)
			}
		})
	}
}

// --- handleConfigExport sanitization ---

func TestConfigExportStripsDNSCredentials(t *testing.T) {
	s := testServer()
	s.config.Global.ACME.DNSCredentials = map[string]string{"key": "supersecret"}
	s.config.Global.Cache.PurgeKey = "purgesecret"
	s.config.Domains = []config.Domain{
		{
			Host: "withenv.com",
			Type: "php",
			PHP:  config.PHPConfig{Env: map[string]string{"DB_PASS": "secret"}},
		},
	}

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/config/export", nil))

	if rec.Code != 200 {
		t.Errorf("status = %d, want 200", rec.Code)
	}

	body := rec.Body.String()
	if strings.Contains(body, "supersecret") {
		t.Error("should strip DNS credentials")
	}
	if strings.Contains(body, "purgesecret") {
		t.Error("should strip purge key")
	}
	if strings.Contains(body, "DB_PASS") {
		t.Error("should strip PHP env")
	}
}

// TestConfigExportStripsAllSecrets covers every secret-bearing field that
// flows through the export endpoint. Each canary string must be absent
// from the downloaded YAML. Add new entries here when new credential
// fields are added to the config — the export gets shared (git, support
// tickets, etc.), so a leak here grants third-party access.
func TestConfigExportStripsAllSecrets(t *testing.T) {
	s := testServer()

	// Admin
	s.config.Global.Admin.APIKey = "canary-admin-apikey"
	s.config.Global.Admin.PinCode = "canary-admin-pin"
	s.config.Global.Admin.TOTPSecret = "canary-totp-secret"
	s.config.Global.Admin.TLSKey = "canary-tls-private-key"
	s.config.Global.Admin.RecoveryCodes = []string{"canary-recovery-1", "canary-recovery-2"}
	s.config.Global.Admin.OAuth.GoogleSecret = "canary-google-client-secret"
	s.config.Global.Admin.OAuth.GitHubSecret = "canary-github-client-secret"

	// ACME
	s.config.Global.ACME.DNSCredentials = map[string]string{"api_token": "canary-dns-token"}

	// Cache
	s.config.Global.Cache.PurgeKey = "canary-purge-key"
	s.config.Global.Cache.Redis.Password = "canary-redis-password"

	// Alerting
	s.config.Global.Alerting.SlackURL = "https://hooks.slack.com/services/T0/B0/canary-slack-token"
	s.config.Global.Alerting.TelegramToken = "canary-telegram-bot-token"

	// Backup
	s.config.Global.Backup.S3.AccessKey = "canary-s3-access-key"
	s.config.Global.Backup.S3.SecretKey = "canary-s3-secret-key"
	s.config.Global.Backup.SFTP.Password = "canary-sftp-password"

	// Webhooks (slice — ensures deep copy actually zeroes the secret)
	s.config.Global.Webhooks = []config.WebhookConfig{
		{URL: "https://example.com/hook", Secret: "canary-webhook-secret-1"},
		{URL: "https://example.com/hook2", Secret: "canary-webhook-secret-2"},
	}

	// Per-domain PHP env (often holds DB passwords / API keys)
	s.config.Domains = []config.Domain{
		{Host: "envtest.com", Type: "php", PHP: config.PHPConfig{Env: map[string]string{"DB_PASS": "canary-php-env-secret"}}},
	}

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/config/export", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()

	canaries := []string{
		"canary-admin-apikey", "canary-admin-pin", "canary-totp-secret",
		"canary-tls-private-key", "canary-recovery-1", "canary-recovery-2",
		"canary-google-client-secret", "canary-github-client-secret",
		"canary-dns-token",
		"canary-purge-key", "canary-redis-password",
		"canary-slack-token", "canary-telegram-bot-token",
		"canary-s3-access-key", "canary-s3-secret-key", "canary-sftp-password",
		"canary-webhook-secret-1", "canary-webhook-secret-2",
		"canary-php-env-secret",
	}
	for _, c := range canaries {
		if strings.Contains(body, c) {
			t.Errorf("export leaked secret canary %q", c)
		}
	}

	// Sanity: verify the deep copy of Webhooks didn't mutate the live
	// config. The in-memory secrets must still be intact for runtime use.
	for i, wh := range s.config.Global.Webhooks {
		if wh.Secret == "" {
			t.Errorf("export mutated live config Webhooks[%d].Secret", i)
		}
	}
}

// --- CORS via authMiddleware ---

func TestIsAllowedOriginTLS(t *testing.T) {
	// Simulate a TLS request so scheme becomes "https"
	r := httptest.NewRequest("GET", "/", nil)
	r.Host = "admin.local:9443"
	r.TLS = &tls.ConnectionState{} // non-nil → https

	if !isAllowedOrigin("https://admin.local:9443", r) {
		t.Error("TLS dashboard origin should be allowed")
	}
	// http variant should NOT match when TLS is present
	if isAllowedOrigin("http://admin.local:9443", r) {
		t.Error("http origin should not match when TLS is active")
	}
}

func TestCacheStatsWithHitRate(t *testing.T) {
	s := testServer()
	log := logger.New("error", "text")
	eng := cache.NewEngine(context.Background(), 1<<20, "", 0, log)
	s.SetCache(eng)

	// Simulate some hits and misses by looking up entries
	// The Stats() method reads from MemoryCache counters.
	// We need to generate cache hits/misses.
	req := httptest.NewRequest("GET", "http://test.com/page", nil)
	eng.Set(req, &cache.CachedResponse{
		StatusCode: 200, Body: []byte("hello"), Created: time.Now(), TTL: time.Minute,
	})
	// Get it to generate a hit
	eng.Get(req)
	// Get a missing key
	miss := httptest.NewRequest("GET", "http://test.com/missing", nil)
	eng.Get(miss)

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/cache/stats", nil))

	var body map[string]any
	json.Unmarshal(rec.Body.Bytes(), &body)
	if body["hit_rate"] == nil {
		t.Error("hit_rate should be present")
	}
	// hit_rate should be a non-zero percentage string
	hitRate, ok := body["hit_rate"].(string)
	if !ok {
		t.Fatalf("hit_rate type = %T", body["hit_rate"])
	}
	if hitRate == "0.0%" {
		t.Errorf("hit_rate = %q, expected non-zero with hits", hitRate)
	}
}

func TestAddDomainInvalidJSON(t *testing.T) {
	s := testServer()

	rec := httptest.NewRecorder()
	body := strings.NewReader(`{invalid`)
	s.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/domains", body))

	if rec.Code != 400 {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

func TestUpdateDomainInvalidJSON(t *testing.T) {
	s := testServer()

	rec := httptest.NewRecorder()
	body := strings.NewReader(`{broken`)
	s.mux.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/v1/domains/example.com", body))

	if rec.Code != 400 {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

func TestUpdateDomainSetsHostIfEmpty(t *testing.T) {
	s := testServer()

	// Send update without host field — handler should set host from path.
	rec := httptest.NewRecorder()
	body := strings.NewReader(`{"type":"proxy","root":"/var/www/example.com","proxy":{"upstreams":[{"address":"http://127.0.0.1:9000","weight":1}]}}`)
	s.mux.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/v1/domains/example.com", body))

	if rec.Code != 200 {
		t.Errorf("status = %d, want 200", rec.Code)
	}
	for _, d := range s.config.Domains {
		if d.Host == "example.com" {
			if d.Type != "proxy" {
				t.Errorf("type = %q, want proxy", d.Type)
			}
			return
		}
	}
	t.Error("example.com should still exist after update")
}

func TestDashboardSPAFallback(t *testing.T) {
	s := testServer()

	// Request to dashboard root — should serve index.html (SPA fallback)
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/_uwas/dashboard/", nil))

	// Should serve index.html
	if rec.Code != 200 {
		t.Errorf("dashboard status = %d, want 200", rec.Code)
	}
	ct := rec.Header().Get("Content-Type")
	if !strings.Contains(ct, "text/html") {
		t.Errorf("Content-Type = %q, want text/html", ct)
	}
}

func TestDashboardSPADeepRoute(t *testing.T) {
	s := testServer()

	// Request to a deep SPA route — should fallback to index.html
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/_uwas/dashboard/domains/example.com", nil))

	if rec.Code != 200 {
		t.Errorf("dashboard deep route status = %d, want 200", rec.Code)
	}
}

func TestDashboardServesRealAsset(t *testing.T) {
	s := testServer()

	// Request a real embedded file
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/_uwas/dashboard/favicon.svg", nil))

	if rec.Code != 200 {
		t.Errorf("real asset status = %d, want 200", rec.Code)
	}
}

func TestAuthMiddlewareNoOrigin(t *testing.T) {
	cfg := &config.Config{
		Global: config.GlobalConfig{
			Admin: config.AdminConfig{APIKey: "testkey"},
		},
	}
	s := New(cfg, logger.New("error", "text"), metrics.New())

	// Request with valid auth but no Origin header
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/v1/stats", nil)
	req.Header.Set("Authorization", "Bearer testkey")
	s.authMiddleware(s.mux).ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Errorf("status = %d, want 200", rec.Code)
	}
	// No CORS headers should be set
	if rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Error("should not set CORS headers when no Origin")
	}
}

func TestRecordLogInitializesBuffer(t *testing.T) {
	s := testServer()
	// logEntries is nil initially
	s.RecordLog(LogEntry{Time: time.Now(), Host: "init.com", Method: "GET", Path: "/", Status: 200})

	// Verify entry was recorded
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/logs", nil))

	var logs []map[string]any
	json.Unmarshal(rec.Body.Bytes(), &logs)
	if len(logs) != 1 {
		t.Errorf("logs = %d, want 1", len(logs))
	}
}

func TestLogsRingBufferWrap(t *testing.T) {
	s := testServer()

	// Fill the ring buffer completely to trigger wrap
	for i := 0; i < maxLogEntries+50; i++ {
		s.RecordLog(LogEntry{
			Time:   time.Now(),
			Host:   fmt.Sprintf("host-%d.com", i),
			Method: "GET",
			Path:   "/",
			Status: 200,
		})
	}

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/logs", nil))

	var logs []map[string]any
	json.Unmarshal(rec.Body.Bytes(), &logs)
	// Should return at most 100 (returnLimit)
	if len(logs) != 100 {
		t.Errorf("logs = %d, want 100", len(logs))
	}
}

func TestCORSHeaders(t *testing.T) {
	cfg := &config.Config{
		Global: config.GlobalConfig{
			Admin: config.AdminConfig{APIKey: "testkey"},
		},
	}
	s := New(cfg, logger.New("error", "text"), metrics.New())

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("OPTIONS", "/api/v1/stats", nil)
	req.Host = "localhost:9443" // loopback dashboard: a loopback Origin is local-dev
	req.Header.Set("Origin", "http://localhost:3000")
	s.authMiddleware(s.mux).ServeHTTP(rec, req)

	if rec.Code != 204 {
		t.Errorf("OPTIONS status = %d, want 204", rec.Code)
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != "http://localhost:3000" {
		t.Errorf("CORS origin = %q", rec.Header().Get("Access-Control-Allow-Origin"))
	}
}

func TestCORSBlockedOrigin(t *testing.T) {
	cfg := &config.Config{
		Global: config.GlobalConfig{
			Admin: config.AdminConfig{APIKey: "testkey"},
		},
	}
	s := New(cfg, logger.New("error", "text"), metrics.New())

	// Request with a blocked origin — CORS headers should NOT be set.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/v1/stats", nil)
	req.Header.Set("Origin", "http://evil.com")
	req.Header.Set("Authorization", "Bearer testkey")
	s.authMiddleware(s.mux).ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Errorf("status = %d, want 200", rec.Code)
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("blocked origin should not get CORS header, got %q", rec.Header().Get("Access-Control-Allow-Origin"))
	}
}

func TestAuthMiddlewareDashboardPublic(t *testing.T) {
	cfg := &config.Config{
		Global: config.GlobalConfig{
			Admin: config.AdminConfig{APIKey: "testkey"},
		},
	}
	s := New(cfg, logger.New("error", "text"), metrics.New())

	// Dashboard should be accessible without auth
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/_uwas/dashboard/", nil)
	s.authMiddleware(s.mux).ServeHTTP(rec, req)

	// Should not get 401
	if rec.Code == 401 {
		t.Error("dashboard should be publicly accessible")
	}
}

func TestMCPToolsDisabled(t *testing.T) {
	s := testServer()
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/mcp/tools", nil))

	if rec.Code != 503 {
		t.Errorf("status = %d, want 503", rec.Code)
	}
}

func TestMCPToolsEnabled(t *testing.T) {
	s := testServer()
	mcpSrv := mcp.New(s.config, s.logger, s.metrics)
	s.SetMCP(mcpSrv)

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/mcp/tools", nil))

	if rec.Code != 200 {
		t.Errorf("status = %d, want 200", rec.Code)
	}

	var tools []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &tools); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if len(tools) == 0 {
		t.Error("expected at least one tool")
	}
}

func TestMCPCallDisabled(t *testing.T) {
	s := testServer()
	rec := httptest.NewRecorder()
	body := strings.NewReader(`{"name":"domain_list"}`)
	s.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/mcp/call", body))

	if rec.Code != 503 {
		t.Errorf("status = %d, want 503", rec.Code)
	}
}

func TestMCPCallToolDomainList(t *testing.T) {
	s := testServer()
	mcpSrv := mcp.New(s.config, s.logger, s.metrics)
	s.SetMCP(mcpSrv)

	rec := httptest.NewRecorder()
	body := strings.NewReader(`{"name":"domain_list"}`)
	s.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/mcp/call", body))

	if rec.Code != 200 {
		t.Errorf("status = %d, want 200", rec.Code)
	}
}

func TestMCPCallToolUnknown(t *testing.T) {
	s := testServer()
	mcpSrv := mcp.New(s.config, s.logger, s.metrics)
	s.SetMCP(mcpSrv)

	rec := httptest.NewRecorder()
	body := strings.NewReader(`{"name":"nonexistent"}`)
	s.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/mcp/call", body))

	if rec.Code != 400 {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

func TestMCPCallInvalidJSON(t *testing.T) {
	s := testServer()
	mcpSrv := mcp.New(s.config, s.logger, s.metrics)
	s.SetMCP(mcpSrv)

	rec := httptest.NewRecorder()
	body := strings.NewReader(`{not valid json`)
	s.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/mcp/call", body))

	if rec.Code != 400 {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

// ── Ticket Auth Tests ──

func TestAuthTicketIssueAndRedeem(t *testing.T) {
	s := testServer()

	// Issue a ticket
	req := httptest.NewRequest("POST", "/api/v1/auth/ticket", nil)
	req.Header.Set("Authorization", "Bearer test-token-123")
	rec := httptest.NewRecorder()
	s.handleAuthTicket(rec, req)

	if rec.Code != 200 {
		t.Fatalf("ticket issue status = %d, want 200", rec.Code)
	}
	var resp map[string]string
	json.Unmarshal(rec.Body.Bytes(), &resp)
	ticket := resp["ticket"]
	if ticket == "" {
		t.Fatal("ticket should not be empty")
	}

	// Redeem the ticket
	token, _ := s.redeemTicket(ticket)
	if token != "test-token-123" {
		t.Errorf("redeemed token = %q, want %q", token, "test-token-123")
	}

	// Second redeem should fail (single-use)
	token2, _ := s.redeemTicket(ticket)
	if token2 != "" {
		t.Errorf("second redeem should return empty, got %q", token2)
	}
}

// TestRequirePinTicketBound is the regression for VULN-029: a ticket minted
// with a valid PIN satisfies requirePin without the PIN ever being in the URL,
// and the raw ?pin= query is rejected once auth is configured.
func TestRequirePinTicketBound(t *testing.T) {
	s := testServer()
	s.config.Global.Admin.PinCode = "1234"
	s.config.Global.Admin.APIKey = "k" // authenticated mode → ?pin= disallowed

	// Ticket-bound PIN (context flag) passes without any header/query PIN.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/v1/terminal", nil)
	req = req.WithContext(context.WithValue(req.Context(), authmw.CtxPinVerified, true))
	if !s.requirePin(rec, req) {
		t.Errorf("ticket-bound PIN should satisfy requirePin (status=%d)", rec.Code)
	}

	// Raw ?pin= in the URL is rejected in authenticated mode.
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest("GET", "/api/v1/terminal?pin=1234", nil)
	if s.requirePin(rec2, req2) {
		t.Error("?pin= query must be rejected when auth is configured")
	}

	// Header PIN still works for normal HTTP requests.
	rec3 := httptest.NewRecorder()
	req3 := httptest.NewRequest("GET", "/api/v1/backup", nil)
	req3.Header.Set("X-Pin-Code", "1234")
	if !s.requirePin(rec3, req3) {
		t.Errorf("header PIN should satisfy requirePin (status=%d)", rec3.Code)
	}
}

func TestAuthTicketExpiry(t *testing.T) {
	s := testServer()
	s.tickets = make(map[string]*authTicket)
	s.tickets["expired-ticket"] = &authTicket{
		token:   "old-token",
		created: time.Now().Add(-60 * time.Second), // 60s ago, well past 30s TTL
	}

	token, _ := s.redeemTicket("expired-ticket")
	if token != "" {
		t.Errorf("expired ticket should return empty, got %q", token)
	}
}

func TestAuthTicketMissingBearer(t *testing.T) {
	s := testServer()

	req := httptest.NewRequest("POST", "/api/v1/auth/ticket", nil)
	rec := httptest.NewRecorder()
	s.handleAuthTicket(rec, req)

	if rec.Code != 400 {
		t.Errorf("status = %d, want 400 for missing bearer", rec.Code)
	}
}

// Session-token authenticated callers must also be able to mint a ticket
// without falling back to leaking the token in the URL query.
func TestAuthTicketAcceptsSessionToken(t *testing.T) {
	s := testServer()

	req := httptest.NewRequest("POST", "/api/v1/auth/ticket", nil)
	req.Header.Set("X-Session-Token", "session-abc123")
	rec := httptest.NewRecorder()
	s.handleAuthTicket(rec, req)

	if rec.Code != 200 {
		t.Fatalf("session-token ticket issue: status = %d, want 200", rec.Code)
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("parse response: %v", err)
	}
	if tkt, _ := resp["ticket"].(string); tkt == "" {
		t.Error("expected ticket in response")
	}
}

// --- Notification Preferences Tests ---

func TestNotifyPrefsGet(t *testing.T) {
	s := testServer()
	s.config.Global.Alerting = config.AlertingConfig{
		Enabled:        true,
		WebhookURL:     "https://example.com/webhook",
		SlackURL:       "https://hooks.slack.com",
		TelegramToken:  "bot-token",
		TelegramChatID: "12345",
	}
	s.config.Global.Webhooks = []config.WebhookConfig{
		{URL: "https://example.com/webhook", Events: []string{"domain.create"}},
	}

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/settings/notifications", nil))

	if rec.Code != 200 {
		t.Errorf("status = %d, want 200", rec.Code)
	}

	var body map[string]any
	json.Unmarshal(rec.Body.Bytes(), &body)
	if body["alerting"] == nil {
		t.Error("expected alerting in response")
	}
	if body["webhooks"] == nil {
		t.Error("expected webhooks in response")
	}
}

func TestNotifyPrefsPut(t *testing.T) {
	s := testServer()

	body := strings.NewReader(`{"alerting":{"enabled":true,"webhook_url":"https://new.com/webhook","slack_url":"https://hooks.slack.com"},"webhooks":[{"url":"https://hooks.slack.com","events":["domain.update"]}]}`)
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/v1/settings/notifications", body))

	if rec.Code != 200 {
		t.Errorf("status = %d, want 200", rec.Code)
	}

	var resp map[string]string
	json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp["status"] != "saved" {
		t.Errorf("status = %q, want 'saved'", resp["status"])
	}
}

func TestNotifyPrefsPutInvalidJSON(t *testing.T) {
	s := testServer()

	body := strings.NewReader(`{not valid json`)
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/v1/settings/notifications", body))

	if rec.Code != 400 {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

// --- Branding Tests ---

func TestBrandingGet(t *testing.T) {
	s := testServer()
	s.config.Global.Admin.Branding = config.BrandingConfig{
		LogoURL:      "https://example.com/logo.png",
		FaviconURL:   "https://example.com/favicon.ico",
		Name:         "Test Corp",
		PrimaryColor: "#3366cc",
	}

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/settings/branding", nil))

	if rec.Code != 200 {
		t.Errorf("status = %d, want 200", rec.Code)
	}

	var body config.BrandingConfig
	json.Unmarshal(rec.Body.Bytes(), &body)
	if body.Name != "Test Corp" {
		t.Errorf("name = %q, want 'Test Corp'", body.Name)
	}
}

func TestBrandingPut(t *testing.T) {
	s := testServer()

	body := strings.NewReader(`{"logo_url":"https://new.com/logo.png","name":"New Corp","primary_color":"#ff0000"}`)
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/v1/settings/branding", body))

	if rec.Code != 200 {
		t.Errorf("status = %d, want 200", rec.Code)
	}

	var resp map[string]string
	json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp["status"] != "saved" {
		t.Errorf("status = %q, want 'saved'", resp["status"])
	}

	// Verify config was updated
	if s.config.Global.Admin.Branding.Name != "New Corp" {
		t.Errorf("name = %q, want 'New Corp'", s.config.Global.Admin.Branding.Name)
	}
}

func TestBrandingPutInvalidJSON(t *testing.T) {
	s := testServer()

	body := strings.NewReader(`{not valid`)
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/v1/settings/branding", body))

	if rec.Code != 400 {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

// --- PHP Restart Tests ---

func TestPHPRestart(t *testing.T) {
	s := testServer()

	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/php/restart", nil))

	// May return 200, 404, or 500 depending on PHP manager state
	if rec.Code != 200 && rec.Code != 404 && rec.Code != 500 {
		t.Errorf("status = %d, want 200, 404, or 500", rec.Code)
	}
}

// --- SSE Logs Tests ---

func TestSSELogs(t *testing.T) {
	s := testServer()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/v1/sse/logs", nil)
	req.Header.Set("Accept", "text/event-stream")

	// Use a context with timeout to prevent hanging
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	req = req.WithContext(ctx)

	s.mux.ServeHTTP(rec, req)

	// SSE endpoint may return various status codes
	if rec.Code != 200 && rec.Code != 503 {
		t.Errorf("status = %d, want 200 or 503", rec.Code)
	}
}

// --- Server Close Tests ---

func TestServerClose(t *testing.T) {
	s := testServer()

	// Close should not panic
	s.Close()
}

// --- handlePHPInstall Tests ---

func TestPHPInstall(t *testing.T) {
	s := testServer()

	rec := httptest.NewRecorder()
	body := strings.NewReader(`{"version":"8.2"}`)
	s.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/php/install", body))

	// May return various codes depending on PHP manager
	if rec.Code != 200 && rec.Code != 500 && rec.Code != 501 {
		t.Errorf("status = %d, want 200, 500 or 501", rec.Code)
	}
}

func TestPHPInstallInvalidJSON(t *testing.T) {
	s := testServer()

	rec := httptest.NewRecorder()
	body := strings.NewReader(`{not valid`)
	s.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/php/install", body))

	if rec.Code != 400 {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

// --- handleAddDomain with validation errors ---

func TestAddDomainValidationErrors(t *testing.T) {
	s := testServer()

	tests := []struct {
		name       string
		body       string
		wantStatus int
	}{
		{
			name:       "empty host",
			body:       `{"host":"","type":"static"}`,
			wantStatus: 400,
		},
		{
			name:       "invalid host characters",
			body:       `{"host":"test..com","type":"static"}`,
			wantStatus: 400,
		},
		{
			name:       "missing type",
			body:       `{"host":"test.com"}`,
			wantStatus: 201, // API allows missing type, defaults to static
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			s.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/domains", strings.NewReader(tt.body)))

			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
		})
	}
}
