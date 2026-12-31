import { useState, useEffect, useCallback, useRef } from 'react';
import { Shield, ShieldAlert, Bot, Link2Off, Gauge, RefreshCw, ChevronDown, ChevronUp, Save, Plus, Trash2, Globe } from 'lucide-react';
import {
  fetchSecurityStats, fetchSecurityBlocked, fetchDomains, fetchDomainDetail, updateDomain,
  fetchFeatures,
  type SecurityStats, type BlockedRequest, type DomainData, type DomainDetail, type FeatureStatus,
} from '@/lib/api';
import { normalizeWindowValue, WINDOW_DEFAULT, WINDOW_OPTIONS } from '@/lib/duration';
import FeatureBanner from '@/components/FeatureBanner';
import { usePolling } from '@/hooks/usePolling';

function timeAgo(iso: string): string {
  const diff = Date.now() - new Date(iso).getTime();
  const secs = Math.floor(diff / 1000);
  if (secs < 60) return `${secs}s ago`;
  const mins = Math.floor(secs / 60);
  if (mins < 60) return `${mins}m ago`;
  const hrs = Math.floor(mins / 60);
  if (hrs < 24) return `${hrs}h ago`;
  return `${Math.floor(hrs / 24)}d ago`;
}

const reasonLabels: Record<string, string> = { waf: 'WAF', bot: 'Bot', rate: 'Rate Limit', hotlink: 'Hotlink' };

type Tab = 'monitor' | 'domains';

export default function Security() {
  const [tab, setTab] = useState<Tab>('monitor');
  const [stats, setStats] = useState<SecurityStats | null>(null);
  // Last stats/blocked request failure and last per-domain detail failure.
  // A failed request must not render as "all traffic is clean".
  const [loadError, setLoadError] = useState('');
  const [detailError, setDetailError] = useState('');
  const [blocked, setBlocked] = useState<BlockedRequest[]>([]);
  const [loading, setLoading] = useState(true);
  const [domains, setDomains] = useState<DomainData[]>([]);
  const [expanded, setExpanded] = useState('');
  const expandedRef = useRef('');
  const [detail, setDetail] = useState<DomainDetail | null>(null);
  const [saving, setSaving] = useState(false);
  const [status, setStatus] = useState<{ ok: boolean; msg: string } | null>(null);
  // Editable security state
  const [wafEnabled, setWafEnabled] = useState(false);
  const [rateLimitReqs, setRateLimitReqs] = useState(0);
  const [rateLimitWindow, setRateLimitWindow] = useState(WINDOW_DEFAULT);
  const [rateLimitBy, setRateLimitBy] = useState('ip');
  const [blockedPaths, setBlockedPaths] = useState<string[]>([]);
  const [newBlockedPath, setNewBlockedPath] = useState('');
  const [ipWhitelist, setIpWhitelist] = useState<string[]>([]);
  const [newWhitelistIP, setNewWhitelistIP] = useState('');
  const [ipBlacklist, setIpBlacklist] = useState<string[]>([]);
  const [newBlacklistIP, setNewBlacklistIP] = useState('');
  const [hotlinkEnabled, setHotlinkEnabled] = useState(false);
  const [wafBypassPaths, setWafBypassPaths] = useState<string[]>([]);
  const [newBypassPath, setNewBypassPath] = useState('');
  const [featureStatus, setFeatureStatus] = useState<FeatureStatus | null>(null);

  const load = useCallback(() => {
    Promise.all([fetchSecurityStats(), fetchSecurityBlocked()])
      .then(([s, b]) => { setStats(s); setBlocked(b ?? []); setLoadError(''); })
      .catch((e: Error) => setLoadError(e?.message || 'request failed'))
      .finally(() => setLoading(false));
  }, []);

  useEffect(() => {
    fetchDomains().then(d => setDomains(d ?? [])).catch(() => {});
    fetchFeatures().then(f => setFeatureStatus(f.security_stats ?? null)).catch(() => {});
  }, []);
  usePolling(load, 5000);

  // Auto-dismiss success status after 4s. Errors stay until next action.
  useEffect(() => {
    if (status?.ok) {
      const id = window.setTimeout(() => setStatus(s => s === status ? null : s), 4000);
      return () => window.clearTimeout(id);
    }
  }, [status]);

  const openDomain = async (host: string) => {
    if (expanded === host) { setExpanded(''); expandedRef.current = ''; return; }
    setExpanded(host);
    expandedRef.current = host;
    setStatus(null);
    setDetailError('');
    // Reset every editable field — previously wafBypassPaths and
    // newBypassPath/newBlockedPath/newWhitelistIP/newBlacklistIP were not
    // cleared, so paths/IPs from the previous domain stayed on screen
    // until the new detail fetch resolved (and would be persisted to the
    // wrong domain if the user clicked Save in that window).
    setDetail(null);
    setWafEnabled(false);
    setRateLimitReqs(0);
    setRateLimitWindow('1m');
    setRateLimitBy('ip');
    setBlockedPaths([]);
    setIpWhitelist([]);
    setIpBlacklist([]);
    setHotlinkEnabled(false);
    setWafBypassPaths([]);
    setNewBypassPath('');
    setNewBlockedPath('');
    setNewWhitelistIP('');
    setNewBlacklistIP('');
    try {
      const d = await fetchDomainDetail(host);
      // Guard: only apply if this domain is still the expanded one
      if (host !== expandedRef.current) return;
      setDetail(d);
      setWafEnabled(d.security?.waf?.enabled ?? false);
      setRateLimitReqs(d.security?.rate_limit?.requests ?? 0);
      setRateLimitWindow(normalizeWindowValue(d.security?.rate_limit?.window));
      setRateLimitBy(d.security?.rate_limit?.by?.trim() || 'ip');
      setBlockedPaths(d.security?.blocked_paths ?? []);
      setIpWhitelist(d.security?.ip_whitelist ?? []);
      setIpBlacklist(d.security?.ip_blacklist ?? []);
      setHotlinkEnabled(d.security?.hotlink_protection?.enabled ?? false);
      setWafBypassPaths(d.security?.waf?.bypass_paths ?? []);
    } catch (e) {
      if (host !== expandedRef.current) return;
      setDetail(null);
      setDetailError((e as Error)?.message || 'request failed');
    }
  };

  const saveSecurity = async (host: string) => {
    // Don't save until detail has actually loaded — without this guard,
    // an impatient click during the detail fetch would persist the
    // initial empty defaults (WAF off, no rate limit, no IP lists)
    // and silently wipe the domain's existing security config.
    if (!detail || expanded !== host) {
      setStatus({ ok: false, msg: 'Settings still loading — try again in a moment.' });
      return;
    }
    setSaving(true);
    setStatus(null);
    try {
      const currentSecurity: Partial<NonNullable<DomainDetail['security']>> = detail.security ?? {};
      const security = {
        // This page does not edit the Cloudflare-only origin lock, but the
        // server replaces the whole security block, so the saved value has
        // to be sent back or every save here would turn the lock off.
        cloudflare_only: currentSecurity.cloudflare_only ?? false,
        waf: { ...(currentSecurity.waf ?? {}), enabled: wafEnabled, bypass_paths: wafBypassPaths },
        rate_limit: { ...(currentSecurity.rate_limit ?? {}), requests: rateLimitReqs, window: rateLimitWindow, by: rateLimitBy.trim() || 'ip' },
        blocked_paths: blockedPaths,
        ip_whitelist: ipWhitelist,
        ip_blacklist: ipBlacklist,
        hotlink_protection: { ...(currentSecurity.hotlink_protection ?? {}), enabled: hotlinkEnabled },
        geo_block_countries: currentSecurity.geo_block_countries ?? [],
        geo_allow_countries: currentSecurity.geo_allow_countries ?? [],
      };
      await updateDomain(host, { security });
      // The badges read detail; without this they kept the old state (F73233).
      setDetail(prev => prev && prev.host === host
        ? { ...prev, security: { ...prev.security, ...security } as DomainDetail['security'] }
        : prev);
      setStatus({ ok: true, msg: 'Security settings saved. Reload applied.' });
    } catch (e) {
      setStatus({ ok: false, msg: (e as Error).message });
    } finally { setSaving(false); }
  };

  const Badge = ({ ok, label }: { ok: boolean; label: string }) => (
    <span className={`inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-xs font-medium ${ok ? 'bg-emerald-500/15 text-emerald-400' : 'bg-muted text-muted-foreground'}`}>
      <span className={`h-1.5 w-1.5 rounded-full ${ok ? 'bg-emerald-400' : 'bg-muted-foreground'}`} />{label}
    </span>
  );

  return (
    <div className="space-y-6">
      <FeatureBanner feature="security_stats" status={featureStatus} label="Security stats collector" />
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-foreground">Security</h1>
          <p className="mt-1 text-sm text-muted-foreground">WAF, bot protection, rate limiting, and per-domain security settings.</p>
        </div>
        <button onClick={load} className="flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent">
          <RefreshCw size={14} /> Refresh
        </button>
      </div>

      {/* Tabs */}
      <div className="flex border-b border-border">
        {(['monitor', 'domains'] as Tab[]).map(t => (
          <button key={t} onClick={() => setTab(t)}
            className={`border-b-2 px-4 py-3 text-sm font-medium transition-colors ${tab === t ? 'border-brand text-foreground' : 'border-transparent text-muted-foreground hover:text-foreground'}`}>
            {t === 'monitor' ? 'Threat Monitor' : `Per-Domain Rules (${domains.length})`}
          </button>
        ))}
      </div>

      {/* ═══ Monitor Tab ═══ */}
      {tab === 'monitor' && (<>
        {/* Stats cards */}
        {stats && (
          <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-5">
            {([
              { label: 'Total Blocked', value: stats.total_blocked, icon: Shield },
              { label: 'WAF Blocked', value: stats.waf_blocked, icon: ShieldAlert },
              { label: 'Bots Blocked', value: stats.bot_blocked, icon: Bot },
              { label: 'Rate Limited', value: stats.rate_blocked, icon: Gauge },
              { label: 'Hotlinks Blocked', value: stats.hotlink_blocked, icon: Link2Off },
            ] as const).map(card => (
              <div key={card.label} className="rounded-lg border border-border bg-card p-4">
                <div className="flex items-center gap-2 text-sm text-muted-foreground mb-2"><card.icon size={14} />{card.label}</div>
                <p className="text-xl font-semibold tracking-tight text-foreground">{card.value.toLocaleString()}</p>
              </div>
            ))}
          </div>
        )}

        {/* Global protections */}
        <div className="rounded-lg border border-border bg-card p-5">
          <h2 className="text-sm font-semibold text-card-foreground mb-3">Global Protections (always active)</h2>
          <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-4">
            {[
              { name: 'Bot Guard', detail: 'Blocks 25+ malicious scanners' },
              { name: 'Security Headers', detail: 'X-Frame, HSTS, nosniff, XSS' },
              { name: 'Path Traversal', detail: 'Static + FastCGI + X-Accel' },
              { name: 'Admin Rate Limit', detail: '10 fails/min = 5min IP block' },
            ].map(p => (
              <div key={p.name} className="flex items-start gap-2 rounded-md bg-background px-3 py-2.5">
                <span className="mt-0.5 h-2 w-2 shrink-0 rounded-full bg-emerald-400" />
                <div>
                  <p className="text-xs font-medium text-card-foreground">{p.name}</p>
                  <p className="text-xs text-muted-foreground">{p.detail}</p>
                </div>
              </div>
            ))}
          </div>
        </div>

        {/* Recent blocked requests */}
        <div>
          <h2 className="mb-3 text-base font-semibold text-foreground">Recent Blocked Requests ({blocked.length})</h2>
          {loading ? (
            <div className="text-center text-sm text-muted-foreground py-8">Loading...</div>
          ) : loadError && blocked.length === 0 ? (
            <div className="rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">
              Could not load blocked requests: {loadError}
            </div>
          ) : blocked.length === 0 ? (
            <div className="rounded-lg border border-border bg-card px-6 py-12 text-center">
              <Shield size={40} className="mx-auto mb-3 text-emerald-400" />
              <p className="text-card-foreground font-medium">No blocked requests yet</p>
              <p className="text-sm text-muted-foreground mt-1">All traffic is clean.</p>
            </div>
          ) : (
            <div className="overflow-x-auto rounded-lg border border-border bg-card">
              <table className="w-full text-sm">
                <thead>
                  <tr className="border-b border-border text-left text-xs text-muted-foreground">
                    <th className="hidden px-4 py-3 font-medium md:table-cell">Time</th><th className="hidden px-4 py-3 font-medium md:table-cell">IP</th><th className="px-4 py-3 font-medium">Path</th><th className="px-4 py-3 font-medium">Reason</th><th className="hidden px-4 py-3 font-medium md:table-cell">User Agent</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-border">
                  {blocked.slice(0, 100).map((b, i) => (
                    <tr key={i} className="hover:bg-accent/30">
                      <td className="hidden whitespace-nowrap px-4 py-2.5 text-xs text-muted-foreground md:table-cell">{timeAgo(b.time)}</td>
                      <td className="hidden px-4 py-2.5 font-mono text-xs text-card-foreground md:table-cell">{b.ip}</td>
                      <td className="break-all px-4 py-2.5 font-mono text-xs text-foreground md:max-w-[200px] md:truncate" title={b.path}>
                        {b.path}
                        <p className="mt-1 wrap-anywhere font-sans text-xs text-muted-foreground md:hidden">{`${b.ip} · ${timeAgo(b.time)}`}</p>
                      </td>
                      <td className="px-4 py-2.5">
                        <span className="whitespace-nowrap rounded-full bg-muted px-2.5 py-0.5 text-xs font-medium text-muted-foreground">
                          {reasonLabels[b.reason] || b.reason}
                        </span>
                      </td>
                      <td className="hidden max-w-[250px] truncate px-4 py-2.5 text-xs text-muted-foreground md:table-cell" title={b.ua}>{b.ua || '-'}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
      </>)}

      {/* ═══ Per-Domain Rules Tab ═══ */}
      {tab === 'domains' && (<>
        {domains.length === 0 ? (
          <div className="rounded-lg border border-border bg-card px-6 py-12 text-center">
            <Globe size={40} className="mx-auto mb-3 opacity-30" />
            <p className="text-card-foreground font-medium">No domains configured</p>
          </div>
        ) : (
          <div className="space-y-2">
            {domains.map(d => (
              <div key={d.host} className="rounded-lg border border-border bg-card overflow-hidden">
                {/* Domain header */}
                <button type="button" aria-expanded={expanded === d.host} className="flex w-full items-center justify-between gap-3 px-5 py-3.5 text-left hover:bg-accent/30" onClick={() => openDomain(d.host)}>
                  <div className="flex items-center gap-3">
                    <div className="flex h-8 w-8 items-center justify-center rounded-lg bg-brand/10 text-brand"><Shield size={14} /></div>
                    <div>
                      <p className="text-sm font-medium text-foreground">{d.host}</p>
                      <p className="text-xs text-muted-foreground">{d.type}</p>
                    </div>
                  </div>
                  <div className="flex items-center gap-2">
                    {expanded === d.host && detail && (<>
                      <Badge ok={detail.security?.waf?.enabled ?? false} label={detail.security?.waf?.enabled ? 'WAF' : 'No WAF'} />
                      <Badge ok={(detail.security?.rate_limit?.requests ?? 0) > 0} label={(detail.security?.rate_limit?.requests ?? 0) > 0 ? 'Rate Limit' : 'No limit'} />
                    </>)}
                    {expanded === d.host ? <ChevronUp size={16} className="text-muted-foreground" /> : <ChevronDown size={16} className="text-muted-foreground" />}
                  </div>
                </button>

                {expanded === d.host && !detail && detailError && (
                  <div className="border-t border-border p-5">
                    <div className="rounded-md bg-red-500/10 px-4 py-2.5 text-sm text-red-400">
                      Could not load security settings for {d.host}: {detailError}
                    </div>
                  </div>
                )}

                {/* Expanded domain security config */}
                {expanded === d.host && detail && (
                  <div className="border-t border-border p-5 space-y-5">
                    {status && (
                      <div className={`rounded-md px-4 py-2.5 text-sm ${status.ok ? 'bg-emerald-500/10 text-emerald-400' : 'bg-red-500/10 text-red-400'}`}>{status.msg}</div>
                    )}

                    {/* Toggle switches */}
                    <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                      {/* WAF */}
                      <div className="flex items-center justify-between rounded-lg bg-background px-4 py-3">
                        <div>
                          <p className="text-sm font-medium text-card-foreground">WAF (Web Application Firewall)</p>
                          <p className="text-xs text-muted-foreground">SQL injection, XSS, shell, RCE detection</p>
                        </div>
                        <button role="switch" aria-checked={wafEnabled} aria-label="WAF" onClick={() => setWafEnabled(!wafEnabled)}
                          className={`relative h-6 w-11 shrink-0 rounded-full transition ${wafEnabled ? 'bg-primary' : 'bg-muted-foreground/50'}`}>
                          <span className={`absolute top-0.5 h-5 w-5 rounded-full bg-white shadow transition ${wafEnabled ? 'left-[22px]' : 'left-0.5'}`} />
                        </button>
                      </div>

                      {/* WAF Bypass Paths */}
                      {wafEnabled && (
                        <div className="rounded-lg bg-background px-4 py-3">
                          <div className="flex items-center justify-between mb-2">
                            <div>
                              <p className="text-sm font-medium text-card-foreground">WAF Bypass Paths</p>
                              <p className="text-xs text-muted-foreground">Skip WAF for these path prefixes (API webhooks, etc.)</p>
                            </div>
                          </div>
                          <div className="flex flex-wrap gap-1.5 mb-2">
                            {wafBypassPaths.map((p, i) => (
                              <span key={i} className="inline-flex items-center gap-1 rounded bg-accent px-2 py-0.5 font-mono text-xs text-card-foreground">
                                {p}
                                <button aria-label={`Remove ${p}`} onClick={() => setWafBypassPaths(wafBypassPaths.filter((_, j) => j !== i))} className="text-muted-foreground hover:text-red-400"><Trash2 size={14} /></button>
                              </span>
                            ))}
                          </div>
                          <div className="flex gap-2">
                            <input aria-label="WAF bypass path" value={newBypassPath} onChange={e => setNewBypassPath(e.target.value)}
                              placeholder="/api/webhooks/" className="min-w-0 flex-1 rounded border border-border bg-card px-2 py-1.5 font-mono text-sm text-foreground outline-none" />
                            <button onClick={() => { if (newBypassPath) { setWafBypassPaths([...wafBypassPaths, newBypassPath]); setNewBypassPath(''); } }}
                              className="flex items-center gap-1 rounded-md bg-primary px-2.5 py-1.5 text-xs text-primary-foreground hover:bg-primary-hover"><Plus size={14} /> Add</button>
                          </div>
                        </div>
                      )}

                      {/* Hotlink */}
                      <div className="flex items-center justify-between rounded-lg bg-background px-4 py-3">
                        <div>
                          <p className="text-sm font-medium text-card-foreground">Hotlink Protection</p>
                          <p className="text-xs text-muted-foreground">Block direct linking to images/files</p>
                        </div>
                        <button role="switch" aria-checked={hotlinkEnabled} aria-label="Hotlink Protection" onClick={() => setHotlinkEnabled(!hotlinkEnabled)}
                          className={`relative h-6 w-11 shrink-0 rounded-full transition ${hotlinkEnabled ? 'bg-primary' : 'bg-muted-foreground/50'}`}>
                          <span className={`absolute top-0.5 h-5 w-5 rounded-full bg-white shadow transition ${hotlinkEnabled ? 'left-[22px]' : 'left-0.5'}`} />
                        </button>
                      </div>
                    </div>

                    {/* Rate Limiting */}
                    <div className="rounded-lg bg-background px-4 py-3">
                      <p className="text-sm font-medium text-card-foreground mb-2">Rate Limiting</p>
                      <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                        <div>
                          <label className="text-xs text-muted-foreground">Requests</label>
                          <input aria-label="Requests" type="number" value={rateLimitReqs} onChange={e => setRateLimitReqs(parseInt(e.target.value) || 0)} min={0}
                            className="w-full rounded border border-border bg-card px-2 py-1.5 text-sm text-foreground outline-none" placeholder="0 = disabled" />
                        </div>
                        <div>
                          <label className="text-xs text-muted-foreground">Window</label>
                          <select aria-label="Window" value={rateLimitWindow} onChange={e => setRateLimitWindow(e.target.value)}
                            className="w-full rounded border border-border bg-card px-2 py-1.5 text-sm text-foreground outline-none">
                            {WINDOW_OPTIONS.map(({ value, seconds }) => (
                              <option key={value} value={value}>{seconds < 60 ? `${seconds} seconds` : seconds === 60 ? '1 minute' : `${seconds / 60} minutes`}</option>
                            ))}
                            {!WINDOW_OPTIONS.some(option => option.value === rateLimitWindow) && (
                              <option value={rateLimitWindow}>{rateLimitWindow}</option>
                            )}
                          </select>
                        </div>
                        <div>
                          <label className="text-xs text-muted-foreground">Key by</label>
                          <select aria-label="Key by" value={rateLimitBy} onChange={e => setRateLimitBy(e.target.value)}
                            className="w-full rounded border border-border bg-card px-2 py-1.5 text-sm text-foreground outline-none">
                            <option value="ip">Client IP</option>
                            <option value="header:X-API-Key">Header: X-API-Key</option>
                            <option value="header:Authorization">Header: Authorization</option>
                            {!['ip', 'header:X-API-Key', 'header:Authorization'].includes(rateLimitBy) && (
                              <option value={rateLimitBy}>{rateLimitBy}</option>
                            )}
                          </select>
                        </div>
                      </div>
                      <p className="text-xs text-muted-foreground mt-1">{rateLimitReqs > 0 ? `Max ${rateLimitReqs} requests per ${rateLimitWindow} per ${rateLimitBy === 'ip' ? 'IP' : rateLimitBy}` : 'Disabled (0 = no limit)'}</p>
                    </div>

                    {/* Blocked Paths */}
                    <div className="rounded-lg bg-background px-4 py-3">
                      <p className="text-sm font-medium text-card-foreground mb-2">Blocked Paths</p>
                      <div className="flex flex-wrap gap-1.5 mb-2">
                        {blockedPaths.map((p, i) => (
                          <span key={i} className="inline-flex items-center gap-1 rounded bg-red-500/10 px-2 py-0.5 text-xs text-red-400 font-mono">
                            {p}
                            <button aria-label={`Remove ${p}`} onClick={() => setBlockedPaths(blockedPaths.filter((_, j) => j !== i))} className="hover:text-red-400"><Trash2 size={14} /></button>
                          </span>
                        ))}
                      </div>
                      <div className="flex gap-2">
                        <input aria-label="Path to block" value={newBlockedPath} onChange={e => setNewBlockedPath(e.target.value)} placeholder=".env, .git, wp-config.php"
                          className="min-w-0 flex-1 rounded border border-border bg-card px-2 py-1.5 text-sm text-foreground outline-none font-mono" />
                        <button aria-label="Add path" onClick={() => { if (newBlockedPath.trim()) { setBlockedPaths([...blockedPaths, newBlockedPath.trim()]); setNewBlockedPath(''); } }}
                          className="rounded-md bg-primary px-2 py-1.5 text-xs text-primary-foreground hover:bg-primary-hover"><Plus size={14} /></button>
                      </div>
                    </div>

                    {/* IP Whitelist */}
                    <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                      <div className="rounded-lg bg-background px-4 py-3">
                        <p className="text-sm font-medium text-card-foreground mb-2">IP Whitelist</p>
                        <div className="flex flex-wrap gap-1.5 mb-2">
                          {ipWhitelist.map((ip, i) => (
                            <span key={i} className="inline-flex items-center gap-1 rounded bg-emerald-500/10 px-2 py-0.5 text-xs text-emerald-400 font-mono">
                              {ip}
                              <button aria-label={`Remove ${ip}`} onClick={() => setIpWhitelist(ipWhitelist.filter((_, j) => j !== i))} className="hover:text-emerald-400"><Trash2 size={14} /></button>
                            </span>
                          ))}
                        </div>
                        <div className="flex gap-2">
                          <input aria-label="Address to allow" value={newWhitelistIP} onChange={e => setNewWhitelistIP(e.target.value)} placeholder="192.168.1.0/24"
                            className="min-w-0 flex-1 rounded border border-border bg-card px-2 py-1.5 text-sm text-foreground outline-none font-mono" />
                          <button aria-label="Add whitelist address" onClick={() => { if (newWhitelistIP.trim()) { setIpWhitelist([...ipWhitelist, newWhitelistIP.trim()]); setNewWhitelistIP(''); } }}
                            className="rounded-md bg-primary px-2 py-1.5 text-xs text-primary-foreground hover:bg-primary-hover"><Plus size={14} /></button>
                        </div>
                      </div>

                      {/* IP Blacklist */}
                      <div className="rounded-lg bg-background px-4 py-3">
                        <p className="text-sm font-medium text-card-foreground mb-2">IP Blacklist</p>
                        <div className="flex flex-wrap gap-1.5 mb-2">
                          {ipBlacklist.map((ip, i) => (
                            <span key={i} className="inline-flex items-center gap-1 rounded bg-red-500/10 px-2 py-0.5 text-xs text-red-400 font-mono">
                              {ip}
                              <button aria-label={`Remove ${ip}`} onClick={() => setIpBlacklist(ipBlacklist.filter((_, j) => j !== i))} className="hover:text-red-400"><Trash2 size={14} /></button>
                            </span>
                          ))}
                        </div>
                        <div className="flex gap-2">
                          <input aria-label="Address to block" value={newBlacklistIP} onChange={e => setNewBlacklistIP(e.target.value)} placeholder="10.0.0.0/8"
                            className="min-w-0 flex-1 rounded border border-border bg-card px-2 py-1.5 text-sm text-foreground outline-none font-mono" />
                          <button aria-label="Add blacklist address" onClick={() => { if (newBlacklistIP.trim()) { setIpBlacklist([...ipBlacklist, newBlacklistIP.trim()]); setNewBlacklistIP(''); } }}
                            className="rounded-md bg-primary px-2 py-1.5 text-xs text-primary-foreground hover:bg-primary-hover"><Plus size={14} /></button>
                        </div>
                      </div>
                    </div>

                    {/* Save button */}
                    <button onClick={() => saveSecurity(d.host)} disabled={saving}
                      className="flex items-center gap-2 rounded-md bg-primary px-5 py-2.5 text-sm font-medium text-primary-foreground hover:bg-primary-hover disabled:opacity-50">
                      {saving ? <RefreshCw size={14} className="animate-spin" /> : <Save size={14} />}
                      Save Security Settings
                    </button>
                  </div>
                )}
              </div>
            ))}
          </div>
        )}
      </>)}
    </div>
  );
}
