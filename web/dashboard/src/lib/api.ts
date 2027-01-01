import { addDebugLog, formatDebugDetail } from '@/lib/debugLog';

export const BASE = import.meta.env.DEV ? 'http://127.0.0.1:9443' : '';

// sessionStorage can be blocked entirely (hardened browsers, private modes).
// The module-level reads below run at import time: a throw there would crash
// the whole dashboard bundle before any UI renders. Same guards as
// debugLog.ts's storage access.
function safeSessionGet(key: string): string | null {
  try {
    return sessionStorage.getItem(key);
  } catch {
    return null;
  }
}
function safeSessionSet(key: string, value: string): void {
  try {
    sessionStorage.setItem(key, value);
  } catch {
    // Storage blocked — keep working session-only (in-memory state above).
  }
}
function safeSessionRemove(key: string): void {
  try {
    sessionStorage.removeItem(key);
  } catch {
    // ignore
  }
}

let token = safeSessionGet('uwas_token') || '';
let authMode = safeSessionGet('uwas_auth_mode') || 'api_key';
let totpCode = '';

export function setToken(t: string, mode: 'api_key' | 'session' = 'api_key') {
  token = t;
  authMode = mode;
  if (!t) {
    clearToken();
    return;
  }
  safeSessionSet('uwas_token', t);
  safeSessionSet('uwas_auth_mode', mode);
}

export function getToken() {
  return token;
}

export function getAuthMode() {
  return authMode;
}

// The server's 2FA gate asks every admin request for the code kept from login
// (X-TOTP-Code), so it travels with the token: the hand-rolled fetches (database
// import, config export, live deploy, logout, the pages' file/DB downloads)
// would otherwise always be answered 403 "2fa_required".
export function getAuthHeaders(): Record<string, string> {
  if (!token) return {};
  const headers: Record<string, string> =
    authMode === 'session' ? { 'X-Session-Token': token } : { Authorization: `Bearer ${token}` };
  if (totpCode) headers['X-TOTP-Code'] = totpCode;
  return headers;
}

export function clearToken() {
  token = '';
  authMode = 'api_key';
  totpCode = '';
  safeSessionRemove('uwas_token');
  safeSessionRemove('uwas_auth_mode');
  safeSessionRemove('uwas_totp_verified');
}

// logout revokes the session server-side (best-effort) before clearing the
// local token, so a leaked/cached session token can't keep being used.
export async function logout() {
  try {
    if (token) {
      await fetch(`${BASE}/api/v1/auth/logout`, {
        method: 'POST',
        headers: getAuthHeaders(),
      });
    }
  } catch {
    // best-effort — the local token is cleared regardless below
  } finally {
    clearToken();
  }
}

// The server answers 403 "2fa_required" when no code was sent and 403
// "invalid 2FA code" once the code kept from login has expired (about 90 s)
// or is wrong. Both mean the stored code is no longer usable: drop it so the
// pollers stop presenting it (each rejection counts as a failed authentication
// and ten a minute lock the address out), and send the operator back to the
// 2FA prompt. On the login page itself a wrong code is reported in place.
function handleTotpChallenge(error: unknown): boolean {
  if (error !== '2fa_required' && error !== 'invalid 2FA code') return false;
  sessionStorage.removeItem('uwas_totp_verified');
  totpCode = '';
  if (error === '2fa_required' || !window.location.pathname.includes('/login')) {
    window.location.href = '/_uwas/dashboard/login?2fa=required';
  }
  return true;
}

// Recovery shared by the hand-rolled fetches that cannot go through api() (the
// config export, the live deploy stream and the pages' file/database downloads):
// an expired session (401) clears the token and returns to login, a rejected
// 2FA code (403 "2fa_required"/"invalid 2FA code") is dropped and the operator
// is sent to the 2FA prompt. Anything else is left for the caller to report;
// the body is read from a clone so the caller's own error handling still works.
export async function checkAuthFailure(res: Response): Promise<void> {
  if (res.status === 401) {
    clearToken();
    if (!window.location.pathname.includes('/login')) {
      window.location.href = '/_uwas/dashboard/login';
    }
    throw new Error('Unauthorized');
  }
  if (res.status === 403) {
    const body = await res.clone().json().catch(() => ({ error: '' }));
    if (handleTotpChallenge(body.error)) {
      throw new Error(body.error === '2fa_required' ? '2FA required' : body.error);
    }
  }
}

export function setTOTPCode(code: string) {
  totpCode = code;
  safeSessionSet('uwas_totp_verified', 'true');
}

// Pin code for destructive operations
let pinCode = '';
export function setPinCode(pin: string) { pinCode = pin; }
export function clearPinCode() { pinCode = ''; }

// Global pin prompt callback — set by App.tsx, called when API returns pin_required
let pinPromptCallback: ((resolve: (pin: string) => void, reject: () => void) => void) | null = null;
export function onPinRequired(cb: typeof pinPromptCallback) { pinPromptCallback = cb; }

// DEFAULT_REQUEST_TIMEOUT bounds how long a single API request can take before
// being automatically aborted. 30s is generous for most admin operations; SSE
// and terminal WebSocket paths use their own long-lived connections.
const DEFAULT_REQUEST_TIMEOUT = 30_000;

// LONG_REQUEST_TIMEOUT is for requests the server answers only once the work is
// done (restore, clone, updates, container and app starts). It matches the admin
// server's own limit (WriteTimeout): giving up earlier does not stop the work,
// it only reported a running operation as failed (#171, F73049).
const LONG_REQUEST_TIMEOUT = 5 * 60_000;

/**
 * Creates an AbortController that fires after `timeoutMs` and also aborts when
 * the caller's `externalSignal` (if any) fires. Returns the controller and a
 * cleanup function that clears the timeout (call in a finally block).
 */
function abortWithTimeout(
  timeoutMs: number = DEFAULT_REQUEST_TIMEOUT,
  externalSignal?: AbortSignal | null,
): { signal: AbortSignal; cleanup: () => void } {
  const controller = new AbortController();
  const id = setTimeout(() => controller.abort(), timeoutMs);
  const forwardAbort = () => controller.abort();

  if (externalSignal) {
    if (externalSignal.aborted) {
      controller.abort();
    } else {
      externalSignal.addEventListener('abort', forwardAbort, { once: true });
    }
  }

  return {
    signal: controller.signal,
    cleanup: () => {
      clearTimeout(id);
      externalSignal?.removeEventListener('abort', forwardAbort);
    },
  };
}

// The list endpoints are paginated server side (default page 50, hard cap 500,
// oldest first). A single un-parameterised request therefore returned only the
// FIRST 50 entries: a server with more than 50 domains/backups/apps listed 50,
// and the audit log never showed the newest entries. Walk the pages until
// `total` is reached; a server that ignores limit/offset (or omits total) ends
// the walk after the first page.
const LIST_PAGE_LIMIT = 500;
const LIST_MAX_PAGES = 200;

async function fetchAllPages<T>(path: string, onErrors?: (errors: Record<string, string>) => void): Promise<T[]> {
  const out: T[] = [];
  const sep = path.includes('?') ? '&' : '?';
  for (let page = 0; page < LIST_MAX_PAGES; page++) {
    const r = await api<{ items?: T[] | null; total?: number; errors?: Record<string, string> }>(
      `${path}${sep}limit=${LIST_PAGE_LIMIT}&offset=${out.length}`,
    );
    if (page === 0) onErrors?.(r?.errors ?? {});
    const items = r?.items ?? [];
    out.push(...items);
    if (items.length === 0 || out.length >= (r?.total ?? 0)) break;
  }
  return out;
}

/** Returns true if the error is an AbortError (timeout or caller-cancelled). */
function isAbortError(e: unknown): boolean {
  return e instanceof DOMException && e.name === 'AbortError';
}

async function api<T>(path: string, options?: RequestInit & { timeoutMs?: number }): Promise<T> {
  const started = performance.now();
  const method = options?.method || 'GET';
  const timeoutMs = options?.timeoutMs ?? DEFAULT_REQUEST_TIMEOUT;
  addDebugLog({
    level: 'info',
    scope: 'api',
    message: `${method} ${path}`,
    detail: formatDebugDetail(options?.body),
  });

  const headers: Record<string, string> = {
    'Content-Type': 'application/json',
    'X-Requested-With': 'XMLHttpRequest',
  };
  Object.assign(headers, getAuthHeaders());
  if (pinCode) {
    headers['X-Pin-Code'] = pinCode;
  }
  if (totpCode) {
    headers['X-TOTP-Code'] = totpCode;
  }

  let res: Response;
  const { timeoutMs: _timeoutOpt, ...fetchOptions } = options ?? {};
  const { signal, cleanup } = abortWithTimeout(timeoutMs, fetchOptions.signal);
  try {
    res = await fetch(`${BASE}${path}`, { ...fetchOptions, headers, signal });
  } catch (e) {
    addDebugLog({
      level: 'error',
      scope: 'api',
      message: `${method} ${path} ${isAbortError(e) ? 'timeout' : 'network error'}`,
      detail: isAbortError(e) ? `Request timed out after ${timeoutMs / 1000}s` : (e instanceof Error ? e.message : String(e)),
      duration_ms: Math.round(performance.now() - started),
    });
    throw isAbortError(e) ? new Error(`Request timed out after ${timeoutMs / 1000}s`) : e;
  } finally {
    cleanup();
  }

  const logResponse = (level: 'success' | 'warn' | 'error', message: string, detail?: unknown) => {
    addDebugLog({
      level,
      scope: 'api',
      message,
      detail: formatDebugDetail(detail),
      duration_ms: Math.round(performance.now() - started),
    });
  };

  if (res.status === 401) {
    // A wrong current password (or its lockout) on these two routes is also a
    // 401, but the session is fine: keep it and surface the reason (F57601).
    if (method === 'POST' && /^\/api\/v1\/auth\/users\/[^/]+\/(password|apikey)$/.test(path)) {
      const body = await res.clone().json().catch(() => ({ error: '' }));
      if (typeof body.error === 'string' && /current password|too many failed attempts/i.test(body.error)) {
        logResponse('warn', `${method} ${path} -> 401 ${body.error}`);
        throw new Error(body.error);
      }
    }
    // Likewise a mistyped 2FA or recovery code (F73229).
    if (method === 'POST' && /^\/api\/v1\/auth\/2fa\/(verify|disable|recover)$/.test(path)) {
      const body = await res.clone().json().catch(() => ({ error: '' }));
      if (body.error === 'invalid code' || body.error === 'invalid recovery code') {
        logResponse('warn', `${method} ${path} -> 401 ${body.error}`);
        throw new Error(body.error);
      }
    }
    logResponse('error', `${method} ${path} -> 401 Unauthorized`);
    clearToken();
    // Avoid redirect loop if already on login page
    const currentPath = window.location.pathname;
    if (!currentPath.includes('/login')) {
      window.location.href = '/_uwas/dashboard/login';
    }
    throw new Error('Unauthorized');
  }

  // 2FA required — redirect to login with 2FA prompt
  if (res.status === 403) {
    const body = await res.json().catch(() => ({ error: '' }));
    logResponse('warn', `${method} ${path} -> 403 ${body.error || 'Forbidden'}`, body);
    if (handleTotpChallenge(body.error)) {
      throw new Error(body.error === '2fa_required' ? '2FA required' : body.error);
    }
    if ((body.error === 'pin_required' || body.error === 'invalid_pin') && pinPromptCallback) {
      // Show global pin modal, wait for user input, retry the request
      let doCleanup: (() => void) | undefined;
      try {
        const pin = await new Promise<string>((resolve, reject) => {
          pinPromptCallback!(resolve, reject);
        });
        pinCode = pin;
        addDebugLog({ level: 'info', scope: 'api', message: `${method} ${path} retrying with PIN` });
        // Retry the same request with pin
        const retryHeaders: Record<string, string> = { ...headers, 'X-Pin-Code': pin };
        const { signal: retrySignal, cleanup } = abortWithTimeout(timeoutMs, fetchOptions.signal);
        doCleanup = cleanup;
        let retryRes: Response;
        try {
          retryRes = await fetch(`${BASE}${path}`, { ...fetchOptions, headers: retryHeaders, signal: retrySignal });
        } catch (e) {
          throw isAbortError(e) ? new Error(`Request timed out after ${timeoutMs / 1000}s`) : e;
        } finally {
          cleanup();
        }
        pinCode = '';
        if (!retryRes.ok) {
          const retryBody = await retryRes.json().catch(() => ({ error: retryRes.statusText }));
          logResponse('error', `${method} ${path} retry -> ${retryRes.status}`, retryBody);
          throw new Error(retryBody.error || retryRes.statusText);
        }
        const retryBody = await retryRes.json();
        logResponse('success', `${method} ${path} retry -> ${retryRes.status}`, retryBody);
        return retryBody;
      } finally {
        // Always clean up the abort timer — even if the user cancelled the pin prompt.
        if (doCleanup) doCleanup();
        pinCode = '';
      }
    }
    if (body.error === 'pin_required' || body.error === 'invalid_pin') {
      throw new Error(body.error);
    }
    throw new Error(body.error || 'Forbidden');
  }

  if (!res.ok) {
    const body = await res.json().catch(() => ({ error: res.statusText }));
    logResponse('error', `${method} ${path} -> ${res.status}`, body);
    throw new Error(body.error || res.statusText);
  }

  const body = await res.json();
  logResponse('success', `${method} ${path} -> ${res.status}`, body);
  return body;
}

export interface HealthData {
  status: string;
  uptime: string;
}

// Feature flags returned by GET /api/v1/features. Keys map to optional
// subsystems; if `enabled` is false, `reason` explains why so the dashboard
// can show a banner instead of a deceptive empty list.
export interface FeatureStatus {
  enabled: boolean;
  reason?: string;
}
export type FeaturesMap = Record<string, FeatureStatus>;
export const fetchFeatures = () => api<FeaturesMap>('/api/v1/features');

export interface StatsData {
  requests_total: number;
  cache_hits: number;
  cache_misses: number;
  active_conns: number;
  bytes_sent: number;
  uptime: string;
  slow_requests: number;
  latency_p50_ms: number;
  latency_p95_ms: number;
  latency_p99_ms: number;
  latency_max_ms: number;
}

export interface DomainData {
  host: string;
  main_host?: string;
  canonical_host?: 'apex' | 'www';
  ip?: string;
  aliases: string[] | null;
  type: string;
  ssl: string;
  force_ssl?: boolean;
  cloudflare_only?: boolean;
  root: string;
}

export interface LogEntry {
  time: string;
  method: string;
  host: string;
  path: string;
  status: number;
  bytes: number;
  duration_ms: number;
  remote: string;
  user_agent: string;
}

export interface SystemInfo {
  version: string;
  commit: string;
  go_version: string;
  os: string;
  arch: string;
  hostname: string;
  cpus: number;
  goroutines: number;
  memory_alloc: number;
  memory_sys: number;
  gc_cycles: number;
  pid: number;
  uptime: string;
  uptime_secs: number;
  os_name?: string;
  kernel?: string;
  ram_total_bytes?: number;
  ram_total_human?: string;
  ram_available_bytes?: number;
  ram_available_human?: string;
  load_1m?: string;
  load_5m?: string;
  load_15m?: string;
  disk_total_bytes?: number;
  disk_total_human?: string;
  disk_free_bytes?: number;
  disk_free_human?: string;
  disk_root_used_bytes?: number;
  timezone?: string;
  package_updates?: string;
  web_root: string;
  domain_count: number;
  disk_used_bytes?: number;
  disk_used_human?: string;
  container?: string;
  non_root?: boolean;
}

export const fetchHealth = () => api<HealthData>('/api/v1/health');
export const fetchSystem = () => api<SystemInfo>('/api/v1/system');
export const fetchStats = () => api<StatsData>('/api/v1/stats');
export const fetchDomains = () =>
  fetchAllPages<DomainData>('/api/v1/domains');
export const fetchMetrics = async () => {
  const headers: Record<string, string> = { 'X-Requested-With': 'XMLHttpRequest', ...getAuthHeaders() };
  if (totpCode) headers['X-TOTP-Code'] = totpCode;
  if (pinCode) headers['X-Pin-Code'] = pinCode;
  // Bounded like every other normal api() request: Metrics.tsx polls this
  // every 5s, so a hung endpoint would otherwise stack unbounded
  // never-settling fetches (starving the browser's per-origin connection
  // pool) without ever surfacing an error.
  const { signal, cleanup } = abortWithTimeout();
  try {
    const res = await fetch(`${BASE}/api/v1/metrics`, { headers, signal });
    if (res.status === 401) {
      clearToken();
      if (!window.location.pathname.includes('/login')) window.location.href = '/_uwas/dashboard/login';
      throw new Error('Unauthorized');
    }
    if (res.status === 403) {
      const err = await res.json().catch(() => ({ error: 'Forbidden' }));
      handleTotpChallenge(err.error);
      throw new Error(err.error || 'Forbidden');
    }
    if (!res.ok) throw new Error(res.statusText);
    return await res.text();
  } catch (e) {
    throw isAbortError(e) ? new Error(`Request timed out after ${DEFAULT_REQUEST_TIMEOUT / 1000}s`) : e;
  } finally {
    cleanup();
  }
};

export const triggerReload = () => api<{ status: string }>('/api/v1/reload', { method: 'POST' });
export interface CachePurgeResult {
  status: string;
  tag?: string;
  host?: string;
  /** Entries actually removed. Zero is a real answer, not an error — surface it. */
  count: number;
}
export const triggerPurge = (tag?: string) => api<CachePurgeResult>('/api/v1/cache/purge', {
  method: 'POST',
  body: JSON.stringify(tag ? { tag } : {}),
});
/**
 * Purge every cached entry belonging to one domain.
 *
 * Send the host and let the server derive the tag. Clients used to synthesize
 * `site:<host>` here, which meant the dashboard had to know how the server
 * tags and normalizes hosts — it knew neither, so the purge matched nothing
 * and still reported success.
 */
export const purgeCacheForHost = (host: string) =>
  api<CachePurgeResult>('/api/v1/cache/purge', {
    method: 'POST',
    body: JSON.stringify({ host }),
  });
export interface CacheStatsData {
  enabled: boolean;
  hits: number;
  misses: number;
  stales: number;
  entries: number;
  used_bytes: number;
  hit_rate: string;
  domains: {
    host: string;
    enabled: boolean;
    ttl: number;
    tags: string[] | null;
    rules?: { match: string; ttl: number; bypass: boolean }[];
  }[];
  /** Only when the global cache is off: domains whose own cache setting is on (and inert). */
  domains_with_cache?: string[];
}
export const fetchCacheStats = () => api<CacheStatsData>('/api/v1/cache/stats');

export const fetchLogs = () => api<LogEntry[]>('/api/v1/logs').then(r => r ?? []);
export const addDomain = (domain: Record<string, unknown>) => api<DomainData>('/api/v1/domains', { method: 'POST', body: JSON.stringify(domain) });
export const updateDomain = (host: string, domain: Record<string, unknown>) => api<DomainData>(`/api/v1/domains/${encodeURIComponent(host)}`, { method: 'PUT', body: JSON.stringify(domain) });
/** A website preview link (#124): the domain's site on a temporary hostname. */
export interface PreviewLink {
  token: string;
  domain: string;
  url: string;
  created_by?: string;
  created: string;
  expires: string;
}
export const fetchPreviewLinks = (domain: string) =>
  api<PreviewLink[]>(`/api/v1/domains/${encodeURIComponent(domain)}/previews`).then(r => r ?? []);
export const createPreviewLink = (domain: string, hours: number, baseDomain = '') =>
  api<PreviewLink>(`/api/v1/domains/${encodeURIComponent(domain)}/preview`, {
    method: 'POST',
    body: JSON.stringify(baseDomain ? { hours, base_domain: baseDomain } : { hours }),
  });
export const revokePreviewLink = (domain: string, token: string) =>
  api<{ status: string }>(`/api/v1/domains/${encodeURIComponent(domain)}/previews/${encodeURIComponent(token)}`, { method: 'DELETE' });

export const deleteDomain = (host: string, cleanup = false) => {
  const params = new URLSearchParams();
  params.set('confirm', 'true');
  if (cleanup) params.set('cleanup', 'true');
  // removed/kept list the site directories the cleanup deleted or left alone.
  return api<{ status: string; removed?: string[]; kept?: string[] }>(`/api/v1/domains/${encodeURIComponent(host)}?${params.toString()}`, { method: 'DELETE', timeoutMs: LONG_REQUEST_TIMEOUT });
};

export interface BasicAuthRule {
  enabled?: boolean;
  users?: Record<string, string>;
  realm?: string;
}

export interface DomainLocationRule {
  match: string;
  proxy_pass?: string;
  root?: string;
  redirect?: string;
  redirect_code?: number;
  strip_prefix?: boolean;
  preserve_host?: boolean;
  cache_control?: string;
  basic_auth?: BasicAuthRule;
  // Not edited in the dashboard, but part of the stored location: the server
  // replaces the whole locations list on save, so they have to round-trip.
  headers?: Record<string, string>;
  request_timeout?: string | number;
  rate_limit?: { requests: number; window: string | number; by?: string };
}

export interface DomainDetail {
  host: string;
  main_host?: string;
  canonical_host?: 'apex' | 'www';
  ip?: string;
  aliases: string[] | null;
  type: string;
  ssl: { mode: string; force_ssl?: boolean; cert: string; key: string; min_version: string };
  root: string;
  // The server leaves ttl out when it is unset, i.e. when global.cache.default_ttl applies.
  cache?: { enabled: boolean; ttl?: number; rules?: { match: string; ttl?: number; bypass?: boolean; cache_control?: string }[] };
  browser_cache?: {
    enabled?: boolean;
    html?: string;
    assets?: string;
    immutable?: string;
    immutable_paths?: string[];
  };
  security?: { blocked_paths: string[] | null; waf: { enabled: boolean; bypass_paths?: string[] | null; rules?: string[] | null }; cloudflare_only?: boolean; rate_limit?: { requests: number; window: string | number; by?: string }; ip_whitelist?: string[] | null; ip_blacklist?: string[] | null; hotlink_protection?: { enabled: boolean; allowed_referers: string[] | null; extensions: string[] | null }; geo_block_countries?: string[] | null; geo_allow_countries?: string[] | null };
  resources?: { cpu_percent?: number; memory_mb?: number; pid_max?: number };
  basic_auth?: BasicAuthRule;
  locations?: DomainLocationRule[];
  bandwidth?: { enabled: boolean; monthly_limit: string; daily_limit: string; action: string };
  // timeout is a config.Duration (a Go duration string such as "30s", or 0) and
  // max_upload a config.ByteSize (a byte count); both are omitted when unset.
  php?: { fpm_address: string; index_files: string[] | null; timeout?: string | number; max_upload?: number };
  proxy?: { upstreams: { address: string; weight: number }[] | null; algorithm: string; websocket?: boolean; preserve_host?: boolean; health_check?: { path: string; interval: string } };
  redirect?: { target: string; status: number; preserve_path: boolean };
  app?: { runtime: string; command: string; port: number; auto_restart: boolean };
  htaccess?: { mode: string };
  // enabled is optional on purpose: absent means "on", matching the server,
  // where CompressionConfig.Enabled is a pointer.
  compression?: { enabled?: boolean; min_size?: number; algorithms?: string[]; types?: string[] };
}

export interface CertInfo {
  host: string;
  domain?: string;
  main_host?: string;
  canonical_host?: 'apex' | 'www';
  alias?: boolean;
  ssl_mode: string;
  status: string;
  issuer: string;
  expiry?: string;
  days_left?: number;
}

export const renewCert = (host: string) =>
  api<{ status: string }>(`/api/v1/certs/${encodeURIComponent(host)}/renew`, { method: 'POST', timeoutMs: LONG_REQUEST_TIMEOUT });

export interface DomainAnalytics {
  host: string;
  page_views: number;
  unique_ips: number;
  bytes_sent: number;
  status_codes: Record<string, number>;
  top_paths: Record<string, number>;
  hourly_views: number[];
  views_last_hour: number;
  views_last_24h: number;
  views_last_7d: number;
  top_referrers: Record<string, number>;
  user_agents: Record<string, number>;
}

export interface AuditEntry {
  time: string;
  action: string;
  detail: string;
  ip: string;
  user?: string;
  success: boolean;
}

export const fetchAuditLog = () =>
  fetchAllPages<AuditEntry>('/api/v1/audit');

export const fetchDomainDetail = (host: string) => api<DomainDetail>(`/api/v1/domains/${encodeURIComponent(host)}`);
export const fetchCerts = () => api<CertInfo[]>('/api/v1/certs').then(r => r ?? []);
export const fetchAnalytics = () => api<DomainAnalytics[]>('/api/v1/analytics').then(r => r ?? []);
export const fetchDomainAnalytics = (host: string) => api<DomainAnalytics>(`/api/v1/analytics/${encodeURIComponent(host)}`);
export const fetchConfigRaw = () => api<{ content: string }>('/api/v1/config/raw');
export const saveConfigRaw = (content: string) => api<{ status: string }>('/api/v1/config/raw', { method: 'PUT', body: JSON.stringify({ content }) });
export const fetchDomainConfigRaw = (host: string) => api<{ content: string }>(`/api/v1/config/domains/${encodeURIComponent(host)}/raw`);
export const saveDomainConfigRaw = (host: string, content: string) => api<{ status: string }>(`/api/v1/config/domains/${encodeURIComponent(host)}/raw`, { method: 'PUT', body: JSON.stringify({ content }) });

export interface PHPInstall {
  version: string;
  binary: string;
  config_file: string;
  extensions: string[];
  sapi: string;
  running: boolean;
  listen_addr: string;
  socket_path?: string;
  system_managed?: boolean;
  disabled?: boolean;
  eol?: boolean;
  advisory?: string;
  domain_count: number;
  domains?: string[];
}

export const fetchPHP = () =>
  fetchAllPages<PHPInstall>('/api/v1/php');
export const enablePHP = (version: string) => api<{ status: string }>(`/api/v1/php/${version}/enable`, { method: 'POST' });
export const fetchPHPConfigRaw = (version: string) => api<{ content: string; path?: string; sapi?: string }>(`/api/v1/php/${version}/config/raw`);
export const savePHPConfigRaw = (version: string, content: string) => api<{ status: string }>(`/api/v1/php/${version}/config/raw`, { method: 'PUT', body: JSON.stringify({ content }) });
export const fetchPHPConfig = (version: string) => api<Record<string, string>>(`/api/v1/php/${version}/config`);
export const updatePHPConfigKey = (version: string, key: string, value: string) => api<{ status: string }>(`/api/v1/php/${version}/config`, { method: 'PUT', body: JSON.stringify({ key, value }) });
export const disablePHP = (version: string) => api<{ status: string }>(`/api/v1/php/${version}/disable`, { method: 'POST' });
export const startPHP = (version: string, listenAddr?: string) => api<{ status: string }>(`/api/v1/php/${version}/start`, { method: 'POST', body: JSON.stringify({ listen_addr: listenAddr }) });
export const stopPHP = (version: string) => api<{ status: string }>(`/api/v1/php/${version}/stop`, { method: 'POST' });
export const restartPHP = (version: string) => api<{ status: string }>(`/api/v1/php/${version}/restart`, { method: 'POST' });

export interface PHPInstallInfo {
  distro: string;
  version: string;
  commands: string[];
  packages: string[];
  notes: string;
}
export const fetchPHPInstallInfo = (version?: string) =>
  api<PHPInstallInfo>(`/api/v1/php/install-info${version ? `?version=${version}` : ''}`);

export interface PHPInstallStatus {
  version?: string;
  action?: string; // "install", "update", "uninstall"
  status: string; // "idle", "running", "done", "error"
  output?: string;
  error?: string;
  distro?: string;
}

export const installPHP = (version: string) =>
  api<{ status: string; version: string }>('/api/v1/php/install', { method: 'POST', body: JSON.stringify({ version }) });

export const updatePHP = (version: string) =>
  api<{ status: string; versions: string[] }>('/api/v1/php/update', { method: 'POST', body: JSON.stringify({ version }) });

export const uninstallPHP = (version: string, purge = false) =>
  api<{ status: string; version: string }>('/api/v1/php/uninstall', { method: 'POST', body: JSON.stringify({ version, purge }) });

export const fetchPHPInstallStatus = () => api<PHPInstallStatus>('/api/v1/php/install/status');

export interface DomainPHP {
  domain: string;
  version: string;
  listen_addr: string;
  running: boolean;
  pid: number;
  config_overrides: Record<string, string>;
  /** The domain has a PHP worker of its own; on a shared system php-fpm socket its overrides do not apply (#127). */
  dedicated?: boolean;
  /** php.pool: dedicated is set for the domain. */
  dedicated_requested?: boolean;
}

export const fetchDomainPHPInstances = () => api<DomainPHP[]>('/api/v1/php/domains').then(r => r ?? []);
export const assignDomainPHP = (domain: string, version: string) =>
  api<DomainPHP>('/api/v1/php/domains', { method: 'POST', body: JSON.stringify({domain, version}) });
/** Move an assigned domain to another PHP version in one step (#134). */
export const changeDomainPHPVersion = (domain: string, version: string) =>
  api<DomainPHP>(`/api/v1/php/domains/${encodeURIComponent(domain)}/version`, { method: 'POST', body: JSON.stringify({ version }) });
/** Give a domain a PHP worker of its own, or move it back to the shared system pool (#127). */
export const changeDomainPHPPool = (domain: string, pool: 'dedicated' | 'shared') =>
  api<DomainPHP>(`/api/v1/php/domains/${encodeURIComponent(domain)}/pool`, { method: 'POST', body: JSON.stringify({ pool }) });
export const unassignDomainPHP = (domain: string) =>
  api<{status:string}>(`/api/v1/php/domains/${encodeURIComponent(domain)}`, { method: 'DELETE' });
export const startDomainPHP = (domain: string) =>
  api<{status:string}>(`/api/v1/php/domains/${encodeURIComponent(domain)}/start`, { method: 'POST' });
export const stopDomainPHP = (domain: string) =>
  api<{status:string}>(`/api/v1/php/domains/${encodeURIComponent(domain)}/stop`, { method: 'POST' });
export const fetchDomainPHPConfig = (domain: string) =>
  api<Record<string,string>>(`/api/v1/php/domains/${encodeURIComponent(domain)}/config`);
export const updateDomainPHPConfig = (domain: string, key: string, value: string) =>
  api<{status:string}>(`/api/v1/php/domains/${encodeURIComponent(domain)}/config`,
    { method: 'PUT', body: JSON.stringify({key, value}) });

export interface BackupInfo {
  name: string;
  size: number;
  created: string;
  provider: string;
  /** What a backup just created should hold but does not. */
  warnings?: string[];
}

export interface BackupSchedule {
  enabled: boolean;
  interval: string;
  keep: number;
  last_backup: string;
  next_backup: string;
  /** Five-field cron expression when the schedule is cron-based; interval is "" then. */
  cron?: string;
}

/** onErrors gets, per destination, why its backups are not in the list. */
export const fetchBackups = (onErrors?: (errors: Record<string, string>) => void) =>
  fetchAllPages<BackupInfo>('/api/v1/backups', onErrors);
// A full backup can take minutes; the admin server allows 5 (WriteTimeout).
// With the 30s default the page gave up and never showed the result (#171).
export const createBackup = (provider?: string) =>
  api<BackupInfo>('/api/v1/backups', { method: 'POST', body: JSON.stringify({ provider: provider || 'local' }), timeoutMs: LONG_REQUEST_TIMEOUT });
export const restoreBackup = (name: string, provider: string) =>
  api<{ status: string; skipped?: string[]; reload_error?: string }>('/api/v1/backups/restore', { method: 'POST', body: JSON.stringify({ name, provider }), timeoutMs: LONG_REQUEST_TIMEOUT });
// Puts a site backup's files and database back into its domain.
export const restoreSiteBackup = (name: string, provider: string, backupFirst: boolean) =>
  api<{ status: string; domain: string; root: string; database?: string; kept_wp_config?: boolean; saved_as?: string; skipped?: string[] }>('/api/v1/backups/domain/restore', { method: 'POST', body: JSON.stringify({ name, provider, backup_first: backupFirst }), timeoutMs: LONG_REQUEST_TIMEOUT });
export const deleteBackup = (name: string, provider?: string) =>
  api<{ status: string }>(`/api/v1/backups/${encodeURIComponent(name)}?provider=${provider || 'local'}`, { method: 'DELETE' });
// One site's web root, domain config and (for WordPress) database (#125).
export const backupDomain = (domain: string, provider?: string) =>
  api<BackupInfo>('/api/v1/backups/domain', { method: 'POST', body: JSON.stringify({ domain, provider: provider || 'local' }), timeoutMs: LONG_REQUEST_TIMEOUT });
// downloadBackup fetches an archive (the server asks for the PIN: archives hold
// API keys, TLS private keys and databases) and returns it as a Blob.
export async function downloadBackup(name: string, provider?: string): Promise<Blob> {
  const url = `${BASE}/api/v1/backups/${encodeURIComponent(name)}/download?provider=${encodeURIComponent(provider || 'local')}`;
  const headers: Record<string, string> = { 'X-Requested-With': 'XMLHttpRequest', ...getAuthHeaders() };
  if (pinCode) headers['X-Pin-Code'] = pinCode;
  let res = await fetch(url, { headers });
  await checkAuthFailure(res);
  if (res.status === 403 && pinPromptCallback) {
    const err = await res.clone().json().catch(() => ({ error: '' }));
    if (err.error === 'pin_required' || err.error === 'invalid_pin') {
      const pin = await new Promise<string>((resolve, reject) => { pinPromptCallback!(resolve, reject); });
      headers['X-Pin-Code'] = pin;
      res = await fetch(url, { headers });
      await checkAuthFailure(res);
    }
  }
  if (!res.ok) {
    const b = await res.json().catch(() => ({ error: res.statusText }));
    throw new Error(b.error || res.statusText);
  }
  return res.blob();
}
export const fetchBackupSchedule = () => api<BackupSchedule>('/api/v1/backups/schedule');
export const updateBackupSchedule = (schedule: Partial<BackupSchedule>) =>
  api<{ status: string }>('/api/v1/backups/schedule', { method: 'PUT', body: JSON.stringify(schedule) });

export interface UnknownDomainEntry {
  host: string;
  hits: number;
  first_seen?: string; // absent for a blocked host that sent no request since the server started
  last_seen?: string;
  blocked: boolean;
}

export const fetchUnknownDomains = () => api<UnknownDomainEntry[]>('/api/v1/unknown-domains').then(r => r ?? []);
export const blockUnknownDomain = (host: string) =>
  api<{ status: string }>(`/api/v1/unknown-domains/${encodeURIComponent(host)}/block`, { method: 'POST' });
export const unblockUnknownDomain = (host: string) =>
  api<{ status: string }>(`/api/v1/unknown-domains/${encodeURIComponent(host)}/unblock`, { method: 'POST' });
export const dismissUnknownDomain = (host: string) =>
  api<{ status: string }>(`/api/v1/unknown-domains/${encodeURIComponent(host)}`, { method: 'DELETE' });
export const redirectUnknownDomain = (
  host: string,
  domain: string,
  options?: { redirect_code?: number; preserve_path?: boolean },
) =>
  api<{ status: string; host: string; domain: string; redirect_code?: number }>(`/api/v1/unknown-domains/${encodeURIComponent(host)}/redirect`, {
    method: 'POST',
    body: JSON.stringify({ domain, mode: 'redirect', ...(options ?? {}) }),
  });

export interface SiteUser {
  username: string;
  domain: string;
  home_dir: string;
  web_dir: string;
}

export interface SiteUserCreated extends SiteUser {
  password: string;
  server_ip: string;
  port: string;
}

export const fetchUsers = () =>
  fetchAllPages<SiteUser>('/api/v1/users');
export const createUser = (domain: string) =>
  api<SiteUserCreated>('/api/v1/users', { method: 'POST', body: JSON.stringify({ domain }) });
export const deleteUser = (domain: string) =>
  api<{ status: string }>(`/api/v1/users/${encodeURIComponent(domain)}`, { method: 'DELETE' });

// WordPress
export interface WPInstallStatus {
  status: string;
  domain?: string;
  admin_url?: string;
  db_name?: string;
  db_user?: string;
  db_pass?: string;
  output?: string;
  error?: string;
}
export const installWordPress = (domain: string, dbHost?: string) =>
  api<{ status: string }>('/api/v1/wordpress/install', { method: 'POST', body: JSON.stringify({ domain, db_host: dbHost || 'localhost' }) });
export const fetchWPInstallStatus = () => api<WPInstallStatus>('/api/v1/wordpress/install/status');

// File manager
export interface FileEntry { name: string; path: string; is_dir: boolean; size: number; mod_time: string; mode: string; }
export interface FileWorkspace {
  id: string;
  label: string;
  kind: 'domain' | 'application';
  root?: string;
  host?: string;
  app_name?: string;
  runtime?: string;
  domains?: string[] | null;
}
export const fetchFileWorkspaces = () =>
  fetchAllPages<FileWorkspace>('/api/v1/files/workspaces');
export interface FileListPage {
  items: FileEntry[];
  total: number;
  limit: number;
  offset: number;
}

export const fetchFiles = (
  domain: string,
  path?: string,
  opts?: { limit?: number; offset?: number; q?: string },
) => {
  const params = new URLSearchParams();
  params.set('path', path || '.');
  if (opts?.limit != null) params.set('limit', String(opts.limit));
  if (opts?.offset) params.set('offset', String(opts.offset));
  const q = opts?.q?.trim();
  if (q) params.set('q', q);
  return api<FileListPage>(`/api/v1/files/${encodeURIComponent(domain)}/list?${params.toString()}`);
};
export const readFile = (domain: string, path: string) => api<{ content: string; read_only?: string }>(`/api/v1/files/${encodeURIComponent(domain)}/read?path=${encodeURIComponent(path)}`);
export const writeFile = (domain: string, path: string, content: string) => api<{ status: string }>(`/api/v1/files/${encodeURIComponent(domain)}/write`, { method: 'PUT', body: JSON.stringify({ path, content }) });
export const deleteFile = (domain: string, path: string) => api<{ status: string }>(`/api/v1/files/${encodeURIComponent(domain)}/delete?path=${encodeURIComponent(path)}`, { method: 'DELETE' });
export const createDir = (domain: string, path: string) => api<{ status: string }>(`/api/v1/files/${encodeURIComponent(domain)}/mkdir`, { method: 'POST', body: JSON.stringify({ path }) });
export const fetchDiskUsage = (domain: string) => api<{ domain: string; bytes: number; human: string; root: string }>(`/api/v1/files/${encodeURIComponent(domain)}/disk-usage`);
export async function uploadFile(domain: string, path: string, file: File): Promise<{ status: string }> {
  const form = new FormData();
  form.append('path', path);
  form.append('file', file);
  const headers: Record<string, string> = { 'X-Requested-With': 'XMLHttpRequest', ...getAuthHeaders() };
  if (totpCode) headers['X-TOTP-Code'] = totpCode;
  if (pinCode) headers['X-Pin-Code'] = pinCode;
  const url = `${BASE}/api/v1/files/${encodeURIComponent(domain)}/upload`;
  const res = await fetch(url, { method: 'POST', headers, body: form });
  if (res.status === 401) {
    clearToken();
    const currentPath = window.location.pathname;
    if (!currentPath.includes('/login')) {
      window.location.href = '/_uwas/dashboard/login';
    }
    throw new Error('Unauthorized');
  }
  if (res.status === 403) {
    const body = await res.json().catch(() => ({ error: '' }));
    if (handleTotpChallenge(body.error)) {
      throw new Error(body.error === '2fa_required' ? '2FA required' : body.error);
    }
    if ((body.error === 'pin_required' || body.error === 'invalid_pin') && pinPromptCallback) {
      const pin = await new Promise<string>((resolve, reject) => { pinPromptCallback!(resolve, reject); });
      pinCode = pin;
      headers['X-Pin-Code'] = pin;
      const retryRes = await fetch(url, { method: 'POST', headers, body: form });
      pinCode = '';
      if (!retryRes.ok) { const e = await retryRes.json().catch(() => ({ error: retryRes.statusText })); throw new Error(e.error || retryRes.statusText); }
      return retryRes.json();
    }
    throw new Error(body.error || 'Forbidden');
  }
  if (!res.ok) { const e = await res.json().catch(() => ({ error: res.statusText })); throw new Error(e.error || res.statusText); }
  return res.json();
}

// Cron
export interface CronJob { schedule: string; command: string; domain: string; comment: string; }
export const fetchCronJobs = () =>
  fetchAllPages<CronJob>('/api/v1/cron');
export const addCronJob = (job: { schedule: string; command: string; domain?: string; comment?: string }) => api<{ status: string }>('/api/v1/cron', { method: 'POST', body: JSON.stringify(job) });
export const deleteCronJob = (schedule: string, command: string) => api<{ status: string }>('/api/v1/cron', { method: 'DELETE', body: JSON.stringify({ schedule, command }) });

// Firewall
export interface FirewallRule { number: number; action: string; from: string; to: string; port: string; proto: string; v6?: boolean; comment?: string; }
export interface FirewallStatus { active: boolean; backend: string; rules: FirewallRule[]; staged?: boolean; rollback_pending?: boolean; rollback_seconds?: number; /** UWAS HTTP/HTTPS ports ("443/tcp") the active firewall does not allow. */ missing_web_ports?: string[]; }
export const fetchFirewall = () => api<FirewallStatus>('/api/v1/firewall');
export const firewallAllow = (port: string, proto?: string, from?: string, comment?: string) =>
  api<{ status: string }>('/api/v1/firewall/allow', { method: 'POST', body: JSON.stringify({ port, proto, from: from || undefined, comment: comment || undefined }) });
export const firewallDeny = (port: string, proto?: string, from?: string, comment?: string) =>
  api<{ status: string }>('/api/v1/firewall/deny', { method: 'POST', body: JSON.stringify({ port, proto, from: from || undefined, comment: comment || undefined }) });
// `expect` is the rule as listed at that number: rule numbers are positions
// that shift on every insert (the autoblocker inserts at 1), so the server
// refuses with 409 when another rule holds the number by the time the request
// arrives (F68500, F68501).
export const firewallDeleteRule = (number: number, expect?: FirewallRule, withIPv6 = false) =>
  api<{ status: string }>(`/api/v1/firewall/${number}`, { method: 'DELETE', ...(expect ? { body: JSON.stringify({ expect, ...(withIPv6 ? { with_ipv6: true } : {}) }) } : {}) });
export const firewallMoveRule = (number: number, direction: 'up' | 'down', expect?: FirewallRule) =>
  api<{ status: string }>(`/api/v1/firewall/${number}/move`, { method: 'POST', body: JSON.stringify({ direction, expect }) });
export const firewallEnable = () => api<{ status: string; rollback_seconds?: number; allowed_ports?: string[] }>('/api/v1/firewall/enable', { method: 'POST' });
export const firewallConfirm = () => api<{ status: string; was_pending: boolean }>('/api/v1/firewall/confirm', { method: 'POST' });
export const firewallDisable = () => api<{ status: string }>('/api/v1/firewall/disable', { method: 'POST' });

// ── Auto-Block (source-IP abuse blocking) ──
// The GET endpoint works whether or not the feature is enabled; when disabled
// it reports { enabled: false } and an empty block list. block/unblock return
// 501 while the feature is off.
export interface AutoBlockEntry {
  ip: string;
  reason: string;
  hits: number;
  level: number;
  blocked_at: string;
  expires_at: string;
  firewall: boolean;
  dry_run?: boolean;
}
export interface AutoBlockStatus {
  enabled: boolean;
  dry_run?: boolean;
  firewall_sync?: boolean;
  active_blocks?: number;
  total_detected?: number;
  by_reason?: Record<string, number>;
  window?: string;
  thresholds?: Record<string, number>;
  blocks?: AutoBlockEntry[];
}
export const fetchAutoBlock = () => api<AutoBlockStatus>('/api/v1/autoblock');
export const autoBlockAdd = (ip: string, reason?: string, duration?: string) =>
  api<{ blocked: string }>('/api/v1/autoblock', { method: 'POST', body: JSON.stringify({ ip, reason, duration }) });
export const autoBlockRemove = (ip: string) =>
  api<{ unblocked: string }>(`/api/v1/autoblock/${encodeURIComponent(ip)}`, { method: 'DELETE' });

// SSH Keys
export const fetchSSHKeys = (domain: string) => api<string[]>(`/api/v1/users/${encodeURIComponent(domain)}/ssh-keys`).then(r => r ?? []);
export const addSSHKey = (domain: string, publicKey: string) => api<{ status: string }>(`/api/v1/users/${encodeURIComponent(domain)}/ssh-keys`, { method: 'POST', body: JSON.stringify({ public_key: publicKey }) });
export const deleteSSHKey = (domain: string, fingerprint: string) => api<{ status: string }>(`/api/v1/users/${encodeURIComponent(domain)}/ssh-keys`, { method: 'DELETE', body: JSON.stringify({ fingerprint }) });

// System Services
export interface SystemService { name: string; display: string; running: boolean; enabled: boolean; active: string; }
export const fetchServices = () =>
  fetchAllPages<SystemService>('/api/v1/services');
export const startService = (name: string) => api<{ status: string }>(`/api/v1/services/${encodeURIComponent(name)}/start`, { method: 'POST', timeoutMs: LONG_REQUEST_TIMEOUT });
export const stopService = (name: string) => api<{ status: string }>(`/api/v1/services/${encodeURIComponent(name)}/stop`, { method: 'POST', timeoutMs: LONG_REQUEST_TIMEOUT });
export const restartService = (name: string) => api<{ status: string }>(`/api/v1/services/${encodeURIComponent(name)}/restart`, { method: 'POST', timeoutMs: LONG_REQUEST_TIMEOUT });

// Database
export interface DBStatus { installed: boolean; running: boolean; version: string; backend: string; }
export const startDB = () => api<{ status: string }>('/api/v1/database/start', { method: 'POST', timeoutMs: LONG_REQUEST_TIMEOUT });
export const stopDB = () => api<{ status: string }>('/api/v1/database/stop', { method: 'POST', timeoutMs: LONG_REQUEST_TIMEOUT });
export const restartDB = () => api<{ status: string }>('/api/v1/database/restart', { method: 'POST', timeoutMs: LONG_REQUEST_TIMEOUT });
export interface DBInfo { name: string; user: string; password?: string; host: string; size?: string; tables?: number; }
export const fetchDBStatus = () => api<DBStatus>('/api/v1/database/status');
export const fetchDatabases = () =>
  fetchAllPages<DBInfo>('/api/v1/database/list');
export interface DBCreateResult { name: string; user: string; password: string; host: string; }
export const createDatabase = (name: string, user?: string, password?: string, host?: string) =>
  api<DBCreateResult>('/api/v1/database/create', { method: 'POST', body: JSON.stringify({ name, user, password, host }) });
export const dropDatabase = (name: string) =>
  api<{ status: string }>(`/api/v1/database/${encodeURIComponent(name)}`, { method: 'DELETE' });
export const installDatabase = () => api<{ status: string; task_id?: string }>('/api/v1/database/install', { method: 'POST' });
export const uninstallDatabase = () => api<{ status: string; output: string }>('/api/v1/database/uninstall', { method: 'POST', timeoutMs: LONG_REQUEST_TIMEOUT });
export const diagnoseDatabase = () => api<Record<string, unknown>>('/api/v1/database/diagnose');
export interface DBUser { user: string; host: string; }
export const fetchDBUsers = () => api<DBUser[]>('/api/v1/database/users').then(r => r ?? []);
export const changeDBPassword = (user: string, host: string, password: string) =>
  api<{ status: string }>('/api/v1/database/users/password', { method: 'POST', body: JSON.stringify({ user, host, password }) });
export const dropDBUser = (user: string, host: string) =>
  api<{ status: string }>('/api/v1/database/users', { method: 'DELETE', body: JSON.stringify({ user, host }) });
export interface DBRemoteAccessResult { user: string; host: string; database?: string; password?: string; config_path: string; restarted: boolean; }
export const configureDBRemoteAccess = (body: { user: string; host?: string; password?: string; database?: string }) =>
  api<DBRemoteAccessResult>('/api/v1/database/remote-access', { method: 'POST', body: JSON.stringify(body) });
export const exportDatabase = (name: string) => `${BASE}/api/v1/database/${encodeURIComponent(name)}/export`;
/** Server cap on a database import upload (importMaxBytes in the admin API). */
export const DB_IMPORT_MAX_BYTES = 256 * 1024 * 1024;
export const importDatabase = async (name: string, file: File) => {
  const headers: Record<string, string> = { 'X-Requested-With': 'XMLHttpRequest', ...getAuthHeaders() };
  if (pinCode) headers['X-Pin-Code'] = pinCode;
  // Byte-faithful transfer: file.text() would decode as UTF-8, replacing every
  // non-UTF-8 byte (latin1-encoded legacy MySQL dumps are common) with U+FFFD
  // before the request is sent. The server stores the raw bytes as received.
  const body = await file.arrayBuffer();
  const url = `${BASE}/api/v1/database/${encodeURIComponent(name)}/import`;
  let res = await fetch(url, { method: 'POST', headers, body });
  // 401 = session expired mid-import: recover like every other request
  // (clear the stale token, return to login) instead of surfacing a raw
  // error and stranding the admin on endless identical retries.
  if (res.status === 401) {
    clearToken();
    const currentPath = window.location.pathname;
    if (!currentPath.includes('/login')) {
      window.location.href = '/_uwas/dashboard/login';
    }
    throw new Error('Unauthorized');
  }
  // The import runs the uploaded SQL as the database administrator, so the
  // server asks for the PIN like it does for dropping a database. Prompt and
  // retry once with the same bytes, as api() does for JSON requests.
  if (res.status === 403) {
    const err = await res.json().catch(() => ({ error: '' }));
    if (handleTotpChallenge(err.error)) {
      throw new Error(err.error === '2fa_required' ? '2FA required' : err.error);
    }
    if ((err.error === 'pin_required' || err.error === 'invalid_pin') && pinPromptCallback) {
      const pin = await new Promise<string>((resolve, reject) => { pinPromptCallback!(resolve, reject); });
      pinCode = pin;
      headers['X-Pin-Code'] = pin;
      try {
        res = await fetch(url, { method: 'POST', headers, body });
      } finally {
        pinCode = '';
      }
    } else {
      throw new Error(err.error || 'Forbidden');
    }
  }
  if (!res.ok) { const b = await res.json().catch(() => ({ error: res.statusText })); throw new Error(b.error || res.statusText); }
  return res.json();
};

// Docker Database Containers
export interface DockerDBContainer { id: string; name: string; engine: string; image: string; port: number; status: string; running: boolean; root_pass?: string; }
export interface DockerDBListResult { docker: boolean; installed?: boolean; version?: string; containers: DockerDBContainer[]; }
export const fetchDockerDBs = () => api<DockerDBListResult>('/api/v1/database/docker');
export const createDockerDB = (engine: string, name: string, port: number, root_pass: string, data_dir?: string) =>
  api<DockerDBContainer>('/api/v1/database/docker', { method: 'POST', body: JSON.stringify({ engine, name, port, root_pass, data_dir }), timeoutMs: LONG_REQUEST_TIMEOUT });
export const startDockerDB = (name: string) => api<{ status: string }>(`/api/v1/database/docker/${encodeURIComponent(name)}/start`, { method: 'POST', timeoutMs: LONG_REQUEST_TIMEOUT });
export const stopDockerDB = (name: string) => api<{ status: string }>(`/api/v1/database/docker/${encodeURIComponent(name)}/stop`, { method: 'POST', timeoutMs: LONG_REQUEST_TIMEOUT });
export const removeDockerDB = (name: string) => api<{ status: string }>(`/api/v1/database/docker/${encodeURIComponent(name)}`, { method: 'DELETE' });
export const fetchDockerDBDatabases = (name: string) => api<DBInfo[]>(`/api/v1/database/docker/${encodeURIComponent(name)}/databases`);
export const createDockerDBDatabase = (containerName: string, dbName: string, user?: string, password?: string) =>
  api<DBCreateResult>(`/api/v1/database/docker/${encodeURIComponent(containerName)}/databases`, { method: 'POST', body: JSON.stringify({ name: dbName, user, password }) });
export const dropDockerDBDatabase = (containerName: string, dbName: string) =>
  api<{ status: string }>(`/api/v1/database/docker/${encodeURIComponent(containerName)}/databases/${encodeURIComponent(dbName)}`, { method: 'DELETE' });

// User Login (multi-user auth)
export interface LoginResult { status: string; token: string; user_id: string; username: string; role: string; domains: string[]; expires_at: string; }
export const loginUser = (username: string, password: string) =>
  api<LoginResult>('/api/v1/auth/login', { method: 'POST', body: JSON.stringify({ username, password }) });
export interface BootstrapResult extends LoginResult { api_key: string; }
export const bootstrapFirstAdmin = (username: string, password: string, email?: string) =>
  api<BootstrapResult>('/api/v1/auth/bootstrap', { method: 'POST', body: JSON.stringify({ username, password, email }) });

// Webhooks
export interface WebhookEntry { url: string; events: string[]; headers: Record<string, string>; secret: string; retry: number; timeout: number; enabled: boolean; }
export const fetchWebhooks = () =>
  fetchAllPages<WebhookEntry>('/api/v1/webhooks');
export const createWebhook = (wh: Partial<WebhookEntry>) => api<{ success: boolean }>('/api/v1/webhooks', { method: 'POST', body: JSON.stringify(wh) });
export const deleteWebhook = (id: number) => api<{ success: boolean }>(`/api/v1/webhooks/${id}`, { method: 'DELETE' });
export const testWebhook = (url: string) => api<{ success: boolean; message: string }>('/api/v1/webhooks/test', { method: 'POST', body: JSON.stringify({ url }) });

// Admin Users (multi-user auth)
export interface AdminUser { username: string; role: string; email: string; domains: string[]; created_at: string; api_key?: string; }
export interface AdminUserCreated extends AdminUser { password: string; api_key: string; }
export const fetchAdminUsers = () => api<AdminUser[]>('/api/v1/auth/users').then(r => r ?? []);
export const createAdminUser = (user: { username: string; password: string; role: string; email?: string; domains?: string[] }) =>
  api<AdminUserCreated>('/api/v1/auth/users', { method: 'POST', body: JSON.stringify(user) });
export const setAdminUserDomains = (username: string, domains: string[]) =>
  api<{ status: string }>(`/api/v1/auth/users/${encodeURIComponent(username)}`, { method: 'PUT', body: JSON.stringify({ domains }) });
export const deleteAdminUser = (username: string) => api<{ status: string }>(`/api/v1/auth/users/${encodeURIComponent(username)}`, { method: 'DELETE' });
export const changeAdminPassword = (username: string, password: string, currentPassword?: string) =>
  api<{ status: string }>(`/api/v1/auth/users/${encodeURIComponent(username)}/password`, { method: 'POST', body: JSON.stringify({ new_password: password, ...(currentPassword ? { current_password: currentPassword } : {}) }) });
// currentPassword is required by the server only when replacing your OWN key.
export const regenAdminApiKey = (username: string, currentPassword?: string) =>
  api<{ api_key: string }>(`/api/v1/auth/users/${encodeURIComponent(username)}/apikey`, {
    method: 'POST',
    ...(currentPassword ? { body: JSON.stringify({ current_password: currentPassword }) } : {}),
  });

// Bandwidth
export interface BandwidthStatus { host: string; monthly_bytes: number; daily_bytes: number; monthly_limit: number; daily_limit: number; monthly_pct: number; daily_pct: number; blocked: boolean; throttled: boolean; }
export const fetchBandwidth = () => api<BandwidthStatus[]>('/api/v1/bandwidth').then(r => r ?? []);
export const resetBandwidth = (host: string) => api<{ status: string }>(`/api/v1/bandwidth/${encodeURIComponent(host)}/reset`, { method: 'POST' });

// Cron Monitoring
export interface CronExecution { id: string; domain: string; command: string; schedule: string; started_at: string; ended_at: string; duration: number; exit_code: number; success: boolean; output: string; error?: string; }
export interface CronJobStatus { domain: string; command: string; schedule: string; last_run?: CronExecution; last_success?: CronExecution; last_failure?: CronExecution; success_count: number; failure_count: number; consecutive_fail: number; history: CronExecution[]; }
export const fetchCronMonitor = () => api<CronJobStatus[]>('/api/v1/cron/monitor').then(r => r ?? []);
export const executeCron = (domain: string, schedule: string, command: string) =>
  api<CronExecution>('/api/v1/cron/execute', { method: 'POST', body: JSON.stringify({ domain, schedule, command }), timeoutMs: LONG_REQUEST_TIMEOUT });

// DNS
export interface DNSResult { domain: string; a: string[]; aaaa: string[]; cname?: string; mx: string[]; ns: string[]; txt: string[]; points_here: boolean; server_ips: string[]; error?: string; }
export const checkDNS = (domain: string) => api<DNSResult>(`/api/v1/dns/${encodeURIComponent(domain)}`);

// DNS record management (Cloudflare)
export interface DNSRecord { id: string; type: string; name: string; content: string; ttl: number; proxied: boolean; priority: number; }
export const fetchDNSRecords = (domain: string) => api<{ zone_id: string; zone: string; records: DNSRecord[] }>(`/api/v1/dns/${encodeURIComponent(domain)}/records`);
export const createDNSRecord = (domain: string, rec: Partial<DNSRecord>) => api<DNSRecord>(`/api/v1/dns/${encodeURIComponent(domain)}/records`, { method: 'POST', body: JSON.stringify(rec) });
export const updateDNSRecord = (domain: string, id: string, rec: Partial<DNSRecord>) => api<DNSRecord>(`/api/v1/dns/${encodeURIComponent(domain)}/records/${encodeURIComponent(id)}`, { method: 'PUT', body: JSON.stringify(rec) });
export const deleteDNSRecord = (domain: string, id: string) => api<{ status: string }>(`/api/v1/dns/${encodeURIComponent(domain)}/records/${encodeURIComponent(id)}`, { method: 'DELETE' });
export const syncDNS = (domain: string) => api<{ status: string; ip: string; type?: string; other_records?: string[] }>(`/api/v1/dns/${encodeURIComponent(domain)}/sync`, { method: 'POST' });

// Security
export interface SecurityStats { waf_blocked: number; bot_blocked: number; rate_blocked: number; hotlink_blocked: number; total_blocked: number; }
export interface BlockedRequest { time: string; ip: string; path: string; reason: string; ua: string; }
export const fetchSecurityStats = () => api<SecurityStats>('/api/v1/security/stats');
export const fetchSecurityBlocked = () => api<BlockedRequest[]>('/api/v1/security/blocked').then(r => r ?? []);

// Domain health
export interface DomainHealth { host: string; parent_host?: string; kind?: 'primary' | 'alias'; status: string; code: number; ms: number; error?: string; note?: string; }
export const fetchDomainHealth = () =>
  api<DomainHealth[] | { items: DomainHealth[]; total: number; limit: number; offset: number }>('/api/v1/domains/health')
    .then(r => Array.isArray(r) ? r : (r.items ?? []));

// Server IPs
export interface ServerIPInfo { ip: string; version: number; interface: string; primary: boolean; }
export const fetchServerIPs = () => api<{ ips: ServerIPInfo[]; public_ip: string }>('/api/v1/system/ips');

// Self-update
export interface UpdateInfo { current_version: string; latest_version: string; update_available: boolean; release_url: string; published_at: string; release_notes: string; download_url: string; }
export const checkUpdate = () => api<UpdateInfo>('/api/v1/system/update-check');
export const performUpdate = () => api<{ status: string; from: string; to: string; message: string }>('/api/v1/system/update', { method: 'POST', timeoutMs: LONG_REQUEST_TIMEOUT });

/** Obtain a short-lived, single-use ticket for SSE/WebSocket auth. */
async function obtainTicket(): Promise<string> {
  try {
    const res = await api<{ ticket: string }>('/api/v1/auth/ticket', { method: 'POST' });
    return res.ticket;
  } catch {
    return '';
  }
}

/** SSE stats endpoint URL (uses short-lived ticket instead of real token). */
export async function sseStatsURL(): Promise<string> {
  const ticket = await obtainTicket();
  const params = ticket ? `?ticket=${encodeURIComponent(ticket)}` : '';
  return `${BASE}/api/v1/sse/stats${params}`;
}

/** Download the current server config as a YAML file. */
export async function fetchConfigExport(): Promise<void> {
  const headers: Record<string, string> = { 'X-Requested-With': 'XMLHttpRequest', ...getAuthHeaders() };

  // Bounded like every other normal api() request: a hung endpoint would
  // otherwise wedge Settings' Export button (exporting=true) forever and
  // stack never-settling fetches per click. A YAML config dump is neither a
  // long-lived stream nor a large transfer, so the 30s default applies.
  const { signal, cleanup } = abortWithTimeout();
  try {
    const res = await fetch(`${BASE}/api/v1/config/export`, { headers, signal });

    await checkAuthFailure(res);

    if (!res.ok) {
      const body = await res.json().catch(() => ({ error: res.statusText }));
      throw new Error(body.error || res.statusText);
    }

    const blob = await res.blob();
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = 'uwas-config.yaml';
    document.body.appendChild(a);
    a.click();
    document.body.removeChild(a);
    URL.revokeObjectURL(url);
  } catch (e) {
    throw isAbortError(e) ? new Error(`Request timed out after ${DEFAULT_REQUEST_TIMEOUT / 1000}s`) : e;
  } finally {
    cleanup();
  }
}

// ── WordPress Site Management ──────────────────────────

export interface WPPlugin { name: string; version: string; status: string; update: string; }
/** Plugins that are neither active nor inactive cannot be switched here. */
export const pluginStatusText = (status: string) =>
  ({ 'must-use': 'Always on', dropin: 'Always on', 'active-network': 'Active on the whole network' } as Record<string, string>)[status]
  ?? 'Status unknown (needs WP-CLI)';
export interface WPTheme { name: string; version: string; status: string; update: string; }
export interface WPSiteHealth { core_update: boolean; plugin_updates: number; theme_updates: number; php_version: string; debug: boolean; ssl: boolean; file_edit: boolean; }
export interface WPPermissions { wp_config: string; wp_content: string; uploads: string; htaccess: string; owner: string; writable: boolean; }
export interface WPSite {
  domain: string; web_root: string; version: string;
  db_name: string; db_user: string; db_host: string;
  site_url: string; admin_url: string;
  plugins: WPPlugin[]; themes: WPTheme[];
  health: WPSiteHealth; permissions: WPPermissions;
  updated_at: string;
}

export const fetchWPSites = () =>
  fetchAllPages<WPSite>('/api/v1/wordpress/sites');
export const fetchWPSiteDetail = (domain: string) => api<WPSite>(`/api/v1/wordpress/sites/${encodeURIComponent(domain)}/detail`);
export const wpUpdateCore = (domain: string) =>
  api<{ status: string; output: string }>(`/api/v1/wordpress/sites/${encodeURIComponent(domain)}/update-core`, { method: 'POST', timeoutMs: LONG_REQUEST_TIMEOUT });
export const wpUpdatePlugins = (domain: string) =>
  api<{ status: string; output: string }>(`/api/v1/wordpress/sites/${encodeURIComponent(domain)}/update-plugins`, { method: 'POST', timeoutMs: LONG_REQUEST_TIMEOUT });
export const wpPluginAction = (domain: string, action: string, plugin: string) =>
  api<{ status: string; output: string }>(`/api/v1/wordpress/sites/${encodeURIComponent(domain)}/plugin/${action}/${encodeURIComponent(plugin)}`, { method: 'POST', timeoutMs: LONG_REQUEST_TIMEOUT });
export const wpFixPermissions = (domain: string) =>
  api<{ status: string; output: string }>(`/api/v1/wordpress/sites/${encodeURIComponent(domain)}/fix-permissions`, { method: 'POST', timeoutMs: LONG_REQUEST_TIMEOUT });
export const wpToggleDebug = (domain: string, enable: boolean) =>
  api<{ status: string; debug: boolean }>(`/api/v1/wordpress/sites/${encodeURIComponent(domain)}/debug`, { method: 'POST', body: JSON.stringify({ enable }) });
export const wpErrorLog = (domain: string) =>
  api<{ log: string; size?: number; message?: string }>(`/api/v1/wordpress/sites/${encodeURIComponent(domain)}/error-log`);

// WordPress Users
export interface WPUserInfo { id: string; login: string; email: string; role: string; registered?: string; }
export const wpListUsers = (domain: string) =>
  api<WPUserInfo[]>(`/api/v1/wordpress/sites/${encodeURIComponent(domain)}/users`).then(r => r ?? []);
export const wpChangePassword = (domain: string, username: string, password: string) =>
  api<{ status: string }>(`/api/v1/wordpress/sites/${encodeURIComponent(domain)}/change-password`, { method: 'POST', body: JSON.stringify({ username, password }) });

// WordPress Security
export interface WPSecurityStatus {
  xmlrpc_disabled: boolean; file_edit_disabled: boolean; debug_enabled: boolean;
  ssl_forced: boolean; auto_updates_core: string; auto_updates_plugins: boolean;
  auto_updates_themes: boolean; table_prefix: string; php_version: string;
  wp_version: string; directory_listing_blocked: boolean; wp_cron_disabled: boolean;
}
export const wpSecurityStatus = (domain: string) =>
  api<WPSecurityStatus>(`/api/v1/wordpress/sites/${encodeURIComponent(domain)}/security`);
export const wpHarden = (domain: string, opts: { disable_xmlrpc?: boolean; disable_file_edit?: boolean; force_ssl_admin?: boolean; disable_wp_cron?: boolean; block_dir_listing?: boolean }) =>
  api<{ status: string; output: string }>(`/api/v1/wordpress/sites/${encodeURIComponent(domain)}/harden`, { method: 'POST', body: JSON.stringify(opts) });

/** What "Harden All" sends. HTTPS for wp-admin is left out on a site without
 *  SSL: the login would redirect to an address that does not open. */
export const wpHardenAllOptions = (site?: Pick<WPSite, 'site_url'> | null) => ({
  disable_xmlrpc: true, disable_file_edit: true, block_dir_listing: true,
  ...(site?.site_url?.startsWith('http://') ? {} : { force_ssl_admin: true }),
});

// WordPress DB Optimization
export const wpOptimizeDB = (domain: string) =>
  api<{ output: string; revisions_deleted: number; spam_deleted: number; trash_deleted: number; transients_cleaned: number; tables_optimized: number }>(`/api/v1/wordpress/sites/${encodeURIComponent(domain)}/optimize-db`, { method: 'POST', timeoutMs: LONG_REQUEST_TIMEOUT });

// ── Per-domain Stats ──────────────────────────────────

export type DomainStatsMap = Record<string, { requests: number; bytes_out: number; status_2xx: number; status_3xx: number; status_4xx: number; status_5xx: number }>;
export const fetchDomainStats = () => api<DomainStatsMap>('/api/v1/stats/domains');

// ── 2FA / TOTP ────────────────────────────────────────

// Admin PIN (#142): whether one is set and where it lives, never the PIN.
export interface AdminPinStatus { configured: boolean; source: string; config_path?: string }
export const fetchAdminPinStatus = () => api<AdminPinStatus>('/api/v1/auth/pin');
/** Changing a set PIN asks for the current one through the PIN prompt. */
export const changeAdminPin = (newPin: string) =>
  api<{ status: string }>('/api/v1/auth/pin', { method: 'POST', body: JSON.stringify({ new_pin: newPin }) });

export function fetch2FAStatus(): Promise<{ enabled: boolean }> {
  return api('/api/v1/auth/2fa/status');
}

export function setup2FA(): Promise<{ secret: string; uri: string }> {
  return api('/api/v1/auth/2fa/setup', { method: 'POST' });
}

export function verify2FA(code: string): Promise<{ status: string }> {
  return api('/api/v1/auth/2fa/verify', { method: 'POST', body: JSON.stringify({ code }) });
}

export function disable2FA(code: string): Promise<{ status: string }> {
  return api('/api/v1/auth/2fa/disable', { method: 'POST', body: JSON.stringify({ code }) });
}

// ── Settings (structured key-value) ──────────────────

export function fetchSettings(): Promise<Record<string, unknown>> {
  return api('/api/v1/settings');
}

export function saveSettings(updates: Record<string, unknown>): Promise<{ status: string; updated: number }> {
  return api('/api/v1/settings', { method: 'PUT', body: JSON.stringify(updates) });
}

// ── Package Installer ─────────────────────────────────

export interface PackageInfo {
  id: string;
  name: string;
  description: string;
  installed: boolean;
  version?: string;
  category: string;
  required: boolean;
  used_by?: string;
  warning?: string;
  can_remove: boolean;
}

export const fetchPackages = () =>
  fetchAllPages<PackageInfo>('/api/v1/packages');
export const installPackage = (id: string) =>
  api<{ status: string; package: string; task_id?: string }>('/api/v1/packages/install', { method: 'POST', body: JSON.stringify({ id }) });
export const removePackage = (id: string) =>
  api<{ status: string; package: string; task_id?: string }>('/api/v1/packages/install', { method: 'POST', body: JSON.stringify({ id, action: 'remove' }) });

// ── Setup wizard ────────────────────────────────────
export interface SetupInstallItem {
  type: 'package' | 'php';
  id: string;
}
export interface SetupInstallResult {
  type: string;
  id: string;
  name: string;
  task_id?: string;
  skipped?: boolean;
  reason?: string;
}
// startSetupInstall queues a batch of PHP versions + packages; the server skips
// already-installed items and serializes the rest on the install queue. Watch
// progress via fetchTasks().
export const startSetupInstall = (items: SetupInstallItem[]) =>
  api<{ items: SetupInstallResult[]; queued: number }>('/api/v1/setup/install', {
    method: 'POST',
    body: JSON.stringify({ items }),
  });

// ── Clone / Staging ─────────────────────────────────

export interface CloneRequest {
  source_domain: string;
  target_domain: string;
  source_root?: string;
  target_root?: string;
  source_db?: string;
  target_db?: string;
  db_user?: string;
  db_pass?: string;
}

export interface CloneResult {
  status: string;
  source_domain: string;
  target_domain: string;
  target_root: string;
  target_db?: string;
  output: string;
  error?: string;
  duration?: string;
}

export const cloneSite = (req: CloneRequest) =>
  api<CloneResult>('/api/v1/clone', { method: 'POST', body: JSON.stringify(req), timeoutMs: LONG_REQUEST_TIMEOUT });

// ── Site Migration (remote → local) ─────────────────

export interface MigrateRequest {
  source_host: string;
  source_port?: string;
  source_path: string;
  ssh_key?: string;
  ssh_pass?: string;
  domain: string;
  create_domain?: boolean; // add domain as a new site
  local_root?: string;
  db_host?: string;
  db_name?: string;
  db_user?: string;
  db_pass?: string;
}

export interface MigrateResult {
  status: string;
  domain: string;
  files_sync: string;
  db_import: string;
  output: string;
  error?: string;
  started_at: string;
  finished_at?: string;
  duration?: string;
}

export const migrateSite = (req: MigrateRequest) =>
  api<MigrateResult>('/api/v1/migrate', { method: 'POST', body: JSON.stringify(req), timeoutMs: LONG_REQUEST_TIMEOUT });

export interface CPanelImportResult {
  status: string;
  user: string;
  domains: { domain: string; doc_root: string; type: string; ssl: boolean }[];
  databases: { name: string; user: string; size_mb: number; imported: boolean }[];
  ssl_certs: number;
  files_count: number;
  domains_added: string[];
  errors: string[];
}

export async function migrateCPanel(file: File, importDB: boolean): Promise<CPanelImportResult> {
  const form = new FormData();
  form.append('backup', file);
  if (importDB) form.append('import_db', 'true');
  const headers: Record<string, string> = { 'X-Requested-With': 'XMLHttpRequest', ...getAuthHeaders() };
  if (totpCode) headers['X-TOTP-Code'] = totpCode;
  if (pinCode) headers['X-Pin-Code'] = pinCode;
  const url = `${BASE}/api/v1/migrate/cpanel`;
  const res = await fetch(url, { method: 'POST', headers, body: form });
  if (res.status === 401) {
    clearToken();
    const currentPath = window.location.pathname;
    if (!currentPath.includes('/login')) {
      window.location.href = '/_uwas/dashboard/login';
    }
    throw new Error('Unauthorized');
  }
  if (res.status === 403) {
    const body = await res.json().catch(() => ({ error: '' }));
    if (handleTotpChallenge(body.error)) {
      throw new Error(body.error === '2fa_required' ? '2FA required' : body.error);
    }
    if ((body.error === 'pin_required' || body.error === 'invalid_pin') && pinPromptCallback) {
      const pin = await new Promise<string>((resolve, reject) => { pinPromptCallback!(resolve, reject); });
      pinCode = pin;
      headers['X-Pin-Code'] = pin;
      const retryRes = await fetch(url, { method: 'POST', headers, body: form });
      pinCode = '';
      if (!retryRes.ok) { const e = await retryRes.json().catch(() => ({ error: retryRes.statusText })); throw new Error(e.error || retryRes.statusText); }
      return retryRes.json();
    }
    throw new Error(body.error || 'Forbidden');
  }
  if (!res.ok) { const e = await res.json().catch(() => ({ error: res.statusText })); throw new Error(e.error || res.statusText); }
  return res.json();
}

// ── Installation Tasks ──────────────────────────────

export interface InstallTask {
  id: string;
  type: string;
  name: string;
  action: string;
  status: 'queued' | 'running' | 'done' | 'error';
  output: string;
  error?: string;
  started_at?: string;
  ended_at?: string;
  created_at: string;
}

export const fetchTasks = () =>
  fetchAllPages<InstallTask>('/api/v1/tasks');
export const fetchTask = (id: string) => api<InstallTask>(`/api/v1/tasks/${encodeURIComponent(id)}`);

// ── App Process Manager (Node.js, Python, Ruby, Go) ──

// ── Applications (v0.6.0) ──
//
// Apps are first-class objects keyed by name (not by domain) and stored
// under /etc/uwas/apps.d/<name>.yaml. Domains link to them via reverse
// proxy with `apps://<name>` upstreams. See internal/apps for the Go side.

export type AppRuntime = 'node' | 'python' | 'ruby' | 'go' | 'custom' | 'docker';

export interface DockerBuild {
  context?: string;
  dockerfile?: string;
  args?: Record<string, string>;
  target?: string;
}

export interface DockerSpec {
  image?: string;
  build?: DockerBuild;
  container_port?: number;
  volumes?: string[];
  extra_args?: string[];
}

export interface AppDeployConfig {
  git_url?: string;
  git_branch?: string;
  build_cmd?: string;
  health_path?: string;
  ssh_key_path?: string;
  git_token?: string;
  webhook_secret?: string;
  branch_filter?: string;
}

export interface App {
  name: string;
  description?: string;
  runtime: AppRuntime;
  command?: string;
  work_dir?: string;
  port?: number;
  /** Seconds to wait for the app's port after a start; 0/absent = default. */
  startup_timeout?: number;
  ports?: number[];
  env?: Record<string, string>;
  auto_restart?: boolean;
  disabled?: boolean;
  docker?: DockerSpec;
  deploy?: AppDeployConfig;
  created_at?: string;
  updated_at?: string;
}

export interface AppInstance {
  name: string;
  runtime: AppRuntime;
  command?: string;
  port: number;
  ports?: number[];
  work_dir?: string;
  pid?: number;
  running: boolean;
  disabled?: boolean;
  uptime?: string;
  started_at?: string;
  env?: Record<string, string>;
  docker_image?: string;
  // Set true when the supervisor stopped attempting auto-restart
  // after a crashloop. Renders differently from a user-initiated stop.
  crashloop_gave_up?: boolean;
  // Non-zero when the app has been crash-looping recently. Even at
  // 0 (recovered), the dashboard can surface "was unstable".
  restart_count?: number;
}

export const fetchApps = () =>
  fetchAllPages<AppInstance>('/api/v1/apps');

export const fetchApp = (name: string) =>
  api<{ app: App; instance: AppInstance | null }>(
    `/api/v1/apps/${encodeURIComponent(name)}`);

export interface CreateAppResult {
  app: App;
  // The supervisor attempts to start the app immediately after
  // persistence (unless ?start=false is passed). `started` is the
  // outcome of that attempt; if false and a start was attempted,
  // `start_error` carries the supervisor's full diagnostic
  // (typically the last 4KB of the runtime log).
  started: boolean;
  start_error?: string;
  // When the start succeeded, the supervisor also probes the app's
  // port for TCP reachability within a few seconds. `listening`
  // reports the probe outcome; `listening_warning` carries the
  // diagnostic when listening=false. This catches the failure mode
  // where the process is alive but isn't yet bound to its port —
  // the proxy would 502 for clients hitting the domain even though
  // the app technically "started ok".
  listening?: boolean;
  listening_warning?: string;
  scaffolded?: boolean;
}

export const createApp = (
  app: Partial<App>,
  opts?: { start?: boolean },
) => {
  const qs = opts?.start === false ? '?start=false' : '';
  return api<CreateAppResult>(`/api/v1/apps${qs}`, {
    method: 'POST',
    body: JSON.stringify(app),
    timeoutMs: LONG_REQUEST_TIMEOUT,
  });
};

export interface AppDeployRequest {
  git_url?: string;
  git_branch?: string;
  build_cmd?: string;
  health_path?: string;
  ssh_key_path?: string;
  git_token?: string;
  env?: Record<string, string>;
  skip_restart?: boolean;
}

export interface AppDeployResult {
  ok: boolean;
  mode?: 'clone' | 'pull'; // not sent by the server today
  commit_sha?: string;
  rolled_back?: boolean;
  rollback_sha?: string;
  rollback_note?: string;
  log: string;
  error?: string;
}

export const deployApp = (name: string, body: AppDeployRequest) =>
  api<AppDeployResult>(`/api/v1/apps/${encodeURIComponent(name)}/deploy`, {
    method: 'POST',
    body: JSON.stringify(body),
    // Git clone/fetch/build often exceeds the default 30s UI abort.
    timeoutMs: LONG_REQUEST_TIMEOUT,
  });

/** Live deploy: streams SSE log chunks, then resolves with the final result. */
export async function deployAppLive(
  name: string,
  body: AppDeployRequest,
  onLog: (chunk: string) => void,
  externalSignal?: AbortSignal | null,
): Promise<AppDeployResult> {
  const { signal, cleanup } = abortWithTimeout(5 * 60_000, externalSignal);
  try {
    const res = await fetch(`${BASE}/api/v1/apps/${encodeURIComponent(name)}/deploy`, {
      method: 'POST',
      headers: {
        ...getAuthHeaders(),
        'Content-Type': 'application/json',
        Accept: 'text/event-stream',
        'X-Requested-With': 'XMLHttpRequest',
      },
      body: JSON.stringify(body),
      signal,
    });
    await checkAuthFailure(res);
    if (!res.ok) {
      const text = await res.text();
      let msg = text;
      try {
        const j = JSON.parse(text) as { error?: string };
        if (j.error) msg = j.error;
      } catch { /* keep text */ }
      throw new Error(msg || `Deploy failed (${res.status})`);
    }
    const ct = res.headers.get('Content-Type') || '';
    if (!ct.includes('text/event-stream') || !res.body) {
      // Server fell back to JSON (no flusher) — treat as one-shot.
      const result = (await res.json()) as AppDeployResult;
      if (result.log) onLog(result.log);
      return result;
    }
    const reader = res.body.getReader();
    const decoder = new TextDecoder();
    let buffer = '';
    let finalResult: AppDeployResult | null = null;
    while (true) {
      const { done, value } = await reader.read();
      if (done) break;
      buffer += decoder.decode(value, { stream: true });
      const parts = buffer.split('\n\n');
      buffer = parts.pop() || '';
      for (const part of parts) {
        const line = part.split('\n').find(l => l.startsWith('data: '));
        if (!line) continue;
        try {
          const ev = JSON.parse(line.slice(6)) as {
            type?: string;
            text?: string;
            result?: AppDeployResult;
          };
          if (ev.type === 'log' && ev.text) onLog(ev.text);
          if (ev.type === 'done' && ev.result) finalResult = ev.result;
        } catch {
          // ignore malformed chunk
        }
      }
    }
    if (!finalResult) {
      throw new Error('Deploy stream ended without a result');
    }
    return finalResult;
  } finally {
    cleanup();
  }
}

// Shape of internal/admin/deploy AppPreflightCheck. `message` is the older
// name for `detail` and is still accepted when present.
export interface AppPreflightCheck {
  name?: string;
  label?: string;
  ok: boolean;
  required?: boolean;
  detail?: string;
  message?: string;
}

export interface AppDeployPreflight {
  ok: boolean;
  checks: AppPreflightCheck[];
  app?: App;
}

export interface AppDeployHistoryEntry {
  source: string;
  started_at: string;
  finished_at?: string;
  ok: boolean;
  mode?: 'clone' | 'pull';
  commit_sha?: string;
  ref?: string;
  rolled_back?: boolean;
  rollback_sha?: string;
  rollback_note?: string;
  error?: string;
  log_tail?: string;
}

export const fetchAppDeployPreflight = (name: string) =>
  api<AppDeployPreflight>(`/api/v1/apps/${encodeURIComponent(name)}/deploy-preflight`);

export const fetchAppDeployHistory = (name: string) =>
  api<{ name: string; items: AppDeployHistoryEntry[] }>(
    `/api/v1/apps/${encodeURIComponent(name)}/deploy-history`);

export interface AppDeployKeyResult {
  private_key_path: string;
  public_key: string;
}

export const generateAppDeployKey = (name: string) =>
  api<AppDeployKeyResult>(`/api/v1/apps/${encodeURIComponent(name)}/deploy-key`, { method: 'POST' });

export interface SoftwareTemplate {
  id: string;
  name: string;
  description: string;
  category: string;
  has_web: boolean;
  web_service?: string;
  web_port?: number;
  default_port?: number;
  internal?: boolean;
  env?: Record<string, string>;
}

export interface SoftwareInstance {
  name: string;
  template_id: string;
  template: string;
  category: string;
  dir: string;
  compose_file: string;
  project: string;
  has_web: boolean;
  web_service?: string;
  web_port?: number;
  host_port?: number;
  domain?: string;
  status?: string;
}

export interface SoftwareInstallRequest {
  template_id: string;
  name: string;
  host_port?: number;
  domain?: string;
  env?: Record<string, string>;
}

export interface SoftwarePortCheck {
  port: number;
  available: boolean;
  reason?: string;
  suggested_port?: number;
}

export interface SoftwareContainerStat {
  id: string;
  name: string;
  service?: string;
  state?: string;
  cpu_percent: number;
  memory_usage: number;
  memory_limit: number;
  memory_percent: number;
  network_input: number;
  network_output: number;
  block_input: number;
  block_output: number;
  pids: number;
}

export interface SoftwareProcessInfo {
  container_id: string;
  container_name?: string;
  service?: string;
  user?: string;
  pid: string;
  ppid?: string;
  cpu?: string;
  stime?: string;
  tty?: string;
  time?: string;
  command: string;
}

export interface SoftwareVolumeInfo {
  name: string;
  key?: string;
  driver?: string;
  mountpoint?: string;
  scope?: string;
  backup_hint?: string;
}

export interface SoftwareBackupInfo {
  name: string;
  path: string;
  volume_key?: string;
  size: number;
  created_at: string;
}

export interface SoftwareMonitor {
  instance: SoftwareInstance;
  containers: SoftwareContainerStat[];
  volumes: SoftwareVolumeInfo[];
  total_cpu_percent: number;
  total_memory: number;
  total_memory_limit: number;
  total_network_input: number;
  total_network_output: number;
}

export interface SoftwareMonitorSummary {
  items: SoftwareMonitor[];
  total_cpu_percent: number;
  total_memory: number;
  total_memory_limit: number;
  total_network_input: number;
  total_network_output: number;
  container_count: number;
  volume_count: number;
}

export const fetchSoftwareTemplates = () =>
  fetchAllPages<SoftwareTemplate>('/api/v1/software/templates');
export const fetchSoftwareInstances = () =>
  fetchAllPages<SoftwareInstance>('/api/v1/software/instances');
export const checkSoftwarePort = (port?: number, defaultPort?: number) => {
  const params = new URLSearchParams();
  if (port) params.set('port', String(port));
  if (defaultPort) params.set('default_port', String(defaultPort));
  return api<SoftwarePortCheck>(`/api/v1/software/ports/check?${params.toString()}`);
};
export const installSoftware = (body: SoftwareInstallRequest) =>
  api<SoftwareInstance & { generated_env?: Record<string, string>; warning?: string }>('/api/v1/software/install', { method: 'POST', body: JSON.stringify(body), timeoutMs: LONG_REQUEST_TIMEOUT });
export const connectSoftwareDomain = (name: string, domain: string) =>
  api<SoftwareInstance>(`/api/v1/software/${encodeURIComponent(name)}/domain`, {
    method: 'POST',
    body: JSON.stringify({ domain }),
    timeoutMs: LONG_REQUEST_TIMEOUT,
  });
export const disconnectSoftwareDomain = (name: string) =>
  api<SoftwareInstance>(`/api/v1/software/${encodeURIComponent(name)}/domain`, { method: 'DELETE', timeoutMs: LONG_REQUEST_TIMEOUT });
export const deleteSoftware = (name: string, volumes = false) =>
  api<{ status: string; name: string; output?: string; backup_status?: string; backup_files?: string[] }>(
    `/api/v1/software/${encodeURIComponent(name)}${volumes ? '?volumes=true' : ''}`,
    { method: 'DELETE', timeoutMs: LONG_REQUEST_TIMEOUT },
  );
export const startSoftware = (name: string) =>
  api<{ status: string; output?: string }>(`/api/v1/software/${encodeURIComponent(name)}/start`, { method: 'POST', timeoutMs: LONG_REQUEST_TIMEOUT });
export const stopSoftware = (name: string) =>
  api<{ status: string; output?: string }>(`/api/v1/software/${encodeURIComponent(name)}/stop`, { method: 'POST', timeoutMs: LONG_REQUEST_TIMEOUT });
export const restartSoftware = (name: string) =>
  api<{ status: string; output?: string }>(`/api/v1/software/${encodeURIComponent(name)}/restart`, { method: 'POST', timeoutMs: LONG_REQUEST_TIMEOUT });
export const updateSoftware = (name: string) =>
  api<{ status: string; name: string; backup_status: string; backup_files: string[]; output?: string }>(
    `/api/v1/software/${encodeURIComponent(name)}/update`,
    { method: 'POST', timeoutMs: LONG_REQUEST_TIMEOUT },
  );
export const updateAllSoftware = () =>
  api<{
    status: string;
    items: { status: string; name: string; backup_status: string; backup_files: string[]; output?: string }[];
    total: number;
    updated: number;
    skipped: number;
    failed: number;
  }>('/api/v1/software/updates', { method: 'POST', timeoutMs: LONG_REQUEST_TIMEOUT });
export const fetchSoftwareLogs = (name: string) =>
  api<{ logs: string }>(`/api/v1/software/${encodeURIComponent(name)}/logs`);
export const fetchSoftwareMonitor = (name: string) =>
  api<SoftwareMonitor>(`/api/v1/software/${encodeURIComponent(name)}/monitor`);
export const fetchSoftwareProcesses = (name: string) =>
  api<{ items: SoftwareProcessInfo[]; total: number }>(`/api/v1/software/${encodeURIComponent(name)}/processes`)
    .then(r => r.items ?? []);
export const fetchSoftwareMonitorSummary = () =>
  api<SoftwareMonitorSummary>('/api/v1/software/monitor');
export const backupSoftware = (name: string) =>
  api<{ status: string; name: string; files: string[]; output?: string }>(
    `/api/v1/software/${encodeURIComponent(name)}/backup`,
    { method: 'POST', timeoutMs: LONG_REQUEST_TIMEOUT },
  );
export const backupAllSoftware = () =>
  api<{
    status: string;
    items: { status: string; name: string; files: string[]; output?: string }[];
    files: string[];
    total: number;
    created: number;
    skipped: number;
    failed: number;
  }>('/api/v1/software/backups', { method: 'POST', timeoutMs: LONG_REQUEST_TIMEOUT });
export const fetchSoftwareBackups = (name: string) =>
  api<{ items: SoftwareBackupInfo[]; total: number }>(`/api/v1/software/${encodeURIComponent(name)}/backups`)
    .then(r => r.items ?? []);
export const deleteSoftwareBackup = (name: string, backup: string) =>
  api<{ status: string; name: string; backup: string }>(
    `/api/v1/software/${encodeURIComponent(name)}/backups/${encodeURIComponent(backup)}`,
    { method: 'DELETE' },
  );
export const restoreSoftwareBackup = (name: string, backup: string) =>
  api<{ status: string; name: string; volume: string; output?: string }>(
    `/api/v1/software/${encodeURIComponent(name)}/restore`,
    { method: 'POST', body: JSON.stringify({ backup }), timeoutMs: LONG_REQUEST_TIMEOUT },
  );

export interface UpdateAppResult {
  app: App;
  started: boolean;
  start_error?: string;
  listening?: boolean;
  listening_warning?: string;
}

export const updateApp = (name: string, patch: Partial<App>) =>
  api<UpdateAppResult>(`/api/v1/apps/${encodeURIComponent(name)}`, {
    method: 'PUT',
    body: JSON.stringify(patch),
    timeoutMs: LONG_REQUEST_TIMEOUT,
  });

export const deleteApp = (name: string) =>
  api<{ status: string; name: string }>(
    `/api/v1/apps/${encodeURIComponent(name)}`,
    { method: 'DELETE' });

export interface AppActionResult {
  status: string;
  name: string;
  listening?: boolean;
  listening_warning?: string;
}

export const startApp = (name: string) =>
  api<AppActionResult>(
    `/api/v1/apps/${encodeURIComponent(name)}/start`,
    { method: 'POST', timeoutMs: LONG_REQUEST_TIMEOUT });

export const stopApp = (name: string) =>
  api<AppActionResult>(
    `/api/v1/apps/${encodeURIComponent(name)}/stop`,
    { method: 'POST' });

export const restartApp = (name: string) =>
  api<AppActionResult>(
    `/api/v1/apps/${encodeURIComponent(name)}/restart`,
    { method: 'POST', timeoutMs: LONG_REQUEST_TIMEOUT });

export const fetchAppLogs = (name: string) =>
  api<{ log: string; kind: 'runtime' | 'build' }>(
    `/api/v1/apps/${encodeURIComponent(name)}/logs`);

export interface AppStats {
  name: string;
  pid?: number;
  running: boolean;
  cpu_percent: number;
  memory_rss: number;
  memory_vms: number;
  uptime?: string;
}

export const fetchAppStats = (name: string) =>
  api<AppStats>(
    `/api/v1/apps/${encodeURIComponent(name)}/stats`);

export interface AppWebhookStatus {
  started_at?: string;
  finished_at?: string;
  ok?: boolean;
  commit_sha?: string;
  ref?: string;
  error?: string;
  log_tail?: string;
  name?: string;
  status?: string;
}

export const fetchAppWebhookStatus = (name: string) =>
  api<AppWebhookStatus>(
    `/api/v1/apps/${encodeURIComponent(name)}/webhook-status`);

// ── Database Explorer ──

export const fetchDBTables = (db: string) =>
  api<{ name: string; rows: string; data_size: string; engine: string }[]>(`/api/v1/database/explore/${encodeURIComponent(db)}/tables`).then(r => r ?? []);
export const fetchDBColumns = (db: string, table: string) =>
  api<{ name: string; type: string; nullable: string; key: string; default: string; extra: string }[]>(`/api/v1/database/explore/${encodeURIComponent(db)}/tables/${encodeURIComponent(table)}`).then(r => r ?? []);
export const runDBQuery = (db: string, sql: string, limit?: number) =>
  api<{ columns: string[]; rows: string[][]; count: number }>(`/api/v1/database/explore/${encodeURIComponent(db)}/query`, { method: 'POST', body: JSON.stringify({ sql, limit }) });
/** Result of one write statement (#183). affected is -1 when the statement reports no row count (OPTIMIZE, DDL). */
export interface DBWriteResult { statement: string; affected: number; rows: string[][]; }
// One INSERT/UPDATE/DELETE/REPLACE, TRUNCATE or table/index statement; the
// server asks for the PIN (api() prompts for it and retries).
export const runDBWrite = (db: string, sql: string) =>
  api<DBWriteResult>(`/api/v1/database/explore/${encodeURIComponent(db)}/execute`, { method: 'POST', body: JSON.stringify({ sql }) });

// ── SSL Certificate Upload ──

export const uploadCert = (host: string, cert: string, key: string, chain?: string) =>
  api<{ status: string }>(`/api/v1/certs/${encodeURIComponent(host)}/upload`, { method: 'POST', body: JSON.stringify({ cert, key, chain }) });

// ── Bulk Domain Import ──

export const bulkImportDomains = (domains: { host: string; type?: string; root?: string; ssl?: string }[]) =>
  api<{ added: string[] | null; skipped: string[] | null }>('/api/v1/domains/import', { method: 'POST', body: JSON.stringify({ domains }) });

// ── 2FA Recovery Codes ──

export const generateRecoveryCodes = () =>
  api<{ codes: string[]; count: number }>('/api/v1/auth/2fa/recovery-codes', { method: 'POST' });
export const useRecoveryCode = (code: string) =>
  api<{ status: string }>('/api/v1/auth/2fa/recover', { method: 'POST', body: JSON.stringify({ code }) });

// ── Notification Preferences ──

export const fetchNotifyPrefs = () => api<Record<string, unknown>>('/api/v1/settings/notifications');
export const saveNotifyPrefs = (prefs: Record<string, unknown>) =>
  api<{ status: string }>('/api/v1/settings/notifications', { method: 'PUT', body: JSON.stringify(prefs) });

// ── White-Label Branding ──

export interface BrandingConfig {
  name?: string;
  logo_url?: string;
  favicon_url?: string;
  primary_color?: string;
  footer_text?: string;
}
export const fetchBranding = () => api<BrandingConfig>('/api/v1/settings/branding');
export const saveBranding = (b: BrandingConfig) =>
  api<{ status: string }>('/api/v1/settings/branding', { method: 'PUT', body: JSON.stringify(b) });

// ── Web Terminal ──

export async function terminalWSURL(pin?: string): Promise<string> {
  const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
  const host = import.meta.env.DEV ? '127.0.0.1:9443' : window.location.host;
  const params = new URLSearchParams();
  // Set the PIN globally first so the ticket-mint request (a normal HTTP call)
  // carries it via the X-Pin-Code header — the server then binds PIN
  // verification into the ticket, so the PIN never appears in this URL.
  if (pin) setPinCode(pin);
  try {
    // With a PIN the mint's own error (invalid_pin, too many attempts) is the
    // answer to show: swallowed, the socket failed later with an opaque 1006
    // close (#154).
    const ticket = pin
      ? (await api<{ ticket: string }>('/api/v1/auth/ticket', { method: 'POST' })).ticket
      : await obtainTicket();
    if (ticket) {
      params.set('ticket', ticket);
      // PIN is bound into the ticket — do NOT put it in the URL.
    } else if (pin) {
      throw new Error('Could not create a terminal access ticket; refusing to put the PIN in the WebSocket URL.');
    }
    const qs = params.toString();
    return `${proto}//${host}/api/v1/terminal${qs ? '?' + qs : ''}`;
  } finally {
    // Like every other PIN flow in this module (403 retry, uploads, cPanel
    // migration), drop the global as soon as the mint is done so the
    // credential does not ride along on unrelated later requests.
    if (pin) clearPinCode();
  }
}

// requestPin returns a promise that resolves with the user's pin code.
// Uses the global PinModal from App.tsx.
// Doctor
export interface DoctorCheck { name: string; status: 'ok' | 'warn' | 'fail' | 'fixed'; message: string; fix?: string; how_to?: string }
export interface DoctorReport { checks: DoctorCheck[]; summary: string }
export const fetchDoctorReport = () => api<DoctorReport>('/api/v1/doctor');
export const fetchDoctorFix = () => api<DoctorReport>('/api/v1/doctor/fix', { method: 'POST', timeoutMs: LONG_REQUEST_TIMEOUT });

// Notification test
export const sendNotifyTest = () => api<{ status: string }>('/api/v1/notify/test', { method: 'POST' });

export function requestPin(): Promise<string> {
  return new Promise((resolve, reject) => {
    if (pinCode) { resolve(pinCode); return; }
    if (pinPromptCallback) {
      pinPromptCallback(resolve, reject);
    } else {
      reject(new Error('No pin prompt configured'));
    }
  });
}

// ── Cloudflare Integration ──

export interface CloudflareStatus {
  connected: boolean;
  email?: string;
  account_id?: string;
  token_mask?: string;
  updated_at?: string;
  tunnel_count?: number;
  cloudflared_installed?: boolean;
  cloudflared_version?: string;
}

export interface CloudflareZoneImportResult {
  added: string[];
  skipped: string[];
  total: number;
}

export interface CloudflareTunnel {
  id: string;
  name: string;
  hostname: string;
  local_target: string;
  created_at?: string;
  running: boolean;
  pid?: number;
  uptime?: string;
  auto_start: boolean; // starts with UWAS, unless stopped by hand
}

export interface CloudflaredInfo {
  installed: boolean;
  path?: string;
  version?: string;
}

export interface CloudflareZone {
  id: string;
  name: string;
  status: string;
  plan?: string;
}

export interface CloudflareIPs {
  ip_ranges: string[];
  last_synced?: string;
  count: number;
}

export const fetchCloudflareStatus = () => api<CloudflareStatus>('/api/v1/cloudflare/status');

export const connectCloudflare = (token: string, accountId: string) =>
  api<{ status: string }>('/api/v1/cloudflare/connect', { method: 'POST', body: JSON.stringify({ token, account_id: accountId }) });

export const disconnectCloudflare = () =>
  api<{ status: string }>('/api/v1/cloudflare/disconnect', { method: 'POST' });

export const fetchCloudflareTunnels = () => api<CloudflareTunnel[]>('/api/v1/cloudflare/tunnels').then(r => r ?? []);

export const createCloudflareTunnel = (name: string, hostname: string, localTarget: string) =>
  api<CloudflareTunnel>('/api/v1/cloudflare/tunnels', {
    method: 'POST',
    body: JSON.stringify({ name, hostname, local_target: localTarget }),
  });

export const deleteCloudflareTunnel = (id: string) =>
  api<{ status: string }>(`/api/v1/cloudflare/tunnels/${encodeURIComponent(id)}`, { method: 'DELETE' });

export const setCloudflareTunnelAutoStart = (id: string, autoStart: boolean) =>
  api<CloudflareTunnel>(`/api/v1/cloudflare/tunnels/${encodeURIComponent(id)}`, {
    method: 'PUT',
    body: JSON.stringify({ auto_start: autoStart }),
  });

export const startCloudflareTunnel = (id: string) =>
  api<{ status: string }>(`/api/v1/cloudflare/tunnels/${encodeURIComponent(id)}/start`, { method: 'POST' });

export const stopCloudflareTunnel = (id: string) =>
  api<{ status: string }>(`/api/v1/cloudflare/tunnels/${encodeURIComponent(id)}/stop`, { method: 'POST' });

export const fetchCloudflareTunnelLogs = (id: string) =>
  api<{ logs: string }>(`/api/v1/cloudflare/tunnels/${encodeURIComponent(id)}/logs`);

export const installCloudflared = () =>
  api<CloudflaredInfo>('/api/v1/cloudflare/cloudflared/install', { method: 'POST', timeoutMs: LONG_REQUEST_TIMEOUT });

export const purgeCloudflareCache = (url?: string, everything = false) =>
  api<{ status: string }>('/api/v1/cloudflare/cache/purge', { method: 'POST', body: JSON.stringify({ url, everything }) });

export const fetchCloudflareIPs = () => api<CloudflareIPs>('/api/v1/cloudflare/ips');
export const updateCloudflareIPs = (ipRanges: string[]) =>
  api<CloudflareIPs & { status: string }>('/api/v1/cloudflare/ips', { method: 'PUT', body: JSON.stringify({ ip_ranges: ipRanges }) });
export const syncCloudflareIPs = () =>
  api<CloudflareIPs & { status: string }>('/api/v1/cloudflare/ips/sync', { method: 'POST' });

export const fetchCloudflareZones = () => api<CloudflareZone[]>('/api/v1/cloudflare/zones').then(r => r ?? []);

export const importCloudflareZone = (
  zoneId: string,
  defaultType: 'static' | 'php',
  defaultRoot: string,
  opts?: { dryRun?: boolean; hostnames?: string[] },
) =>
  api<CloudflareZoneImportResult & { dry_run?: boolean }>(
    `/api/v1/cloudflare/zones/${encodeURIComponent(zoneId)}/import`,
    {
      method: 'POST',
      body: JSON.stringify({
        default_type: defaultType,
        default_root: defaultRoot,
        dry_run: opts?.dryRun ?? false,
        hostnames: opts?.hostnames,
      }),
    },
  );

// ── Browser cache ──

export interface BrowserCacheSettings {
  enabled?: boolean;
  html?: string;
  assets?: string;
  immutable_paths?: string[];
}

export interface CacheControlPreview {
  host: string;
  path: string;
  /** The header that will be sent. Empty means none is sent. */
  value: string;
  /** Which setting won: location | headers | cache_rule | browser_cache | none. */
  source: string;
  /** The specific pattern or field that matched. */
  detail?: string;
}

/**
 * previewCacheControl asks the server what Cache-Control a path will get.
 *
 * Four settings can decide it and they do not win in config-file order — a
 * cache rule overrides a location, and a page under an immutable_paths prefix
 * still revalidates. Resolving that in the browser would be a second
 * implementation free to drift, so the server answers.
 */
export const previewCacheControl = (host: string, path: string) =>
  api<CacheControlPreview>(
    `/api/v1/domains/${encodeURIComponent(host)}/cache-control?path=${encodeURIComponent(path)}`);
