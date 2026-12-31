import { useState, useCallback, useEffect, useRef } from 'react';
import { useParams, Link } from 'react-router';
import BrowserCacheCard from '@/components/BrowserCacheCard';
import {
  ExternalLink, RefreshCw, Shield, HardDrive, BarChart3, ArrowRight,
  FileText, Settings, Lock, Plug, Save, Plus, Trash2, ArrowLeft, Eye, Server,
} from 'lucide-react';
import {
  fetchDomainDetail, updateDomain, fetchDomainStats, fetchDiskUsage,
  fetchDomainAnalytics, fetchWPSites,
  wpSecurityStatus, wpHarden, wpListUsers, wpChangePassword,
  wpUpdateCore, wpUpdatePlugins, wpFixPermissions, wpToggleDebug,
  wpErrorLog, wpOptimizeDB, wpPluginAction,
  type DomainDetail as DDType, type DomainAnalytics, type WPSite, type DomainLocationRule,
  type WPSecurityStatus, type WPUserInfo, type WPPlugin,
} from '@/lib/api';
import { normalizeWindowValue, WINDOW_DEFAULT, WINDOW_OPTIONS } from '@/lib/duration';
import { useLoadEffect } from '@/hooks/useLoadEffect';

type HotlinkProtection = NonNullable<NonNullable<DDType['security']>['hotlink_protection']>;
type Tab = 'overview' | 'settings' | 'security' | 'routes' | 'wordpress' | 'analytics' | 'files';

interface SecuritySnapshotValues {
  waf: boolean; cloudflareOnly: boolean; hotlink: boolean;
  rateLimitReqs: number; rateLimitWindow: string; rateLimitBy: string;
  blockedPaths: string[]; ipBlacklist: string[]; geoBlock: string; geoAllow: string;
  cpuPercent: number; memoryMB: number; pidMax: number;
  basicAuthEnabled: boolean; basicAuthRealm: string; basicAuthUsers: Array<{ username: string; password: string }>;
}

function securitySnapshot(v: SecuritySnapshotValues): string {
  return JSON.stringify(v);
}

function Badge({ ok, label }: { ok: boolean; label: string }) {
  return (
    <span className={`inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-[10px] font-medium ${ok ? 'bg-emerald-500/15 text-emerald-400' : 'bg-red-500/15 text-red-400'}`}>
      <span className={`h-1.5 w-1.5 rounded-full ${ok ? 'bg-emerald-400' : 'bg-red-400'}`} />{label}
    </span>
  );
}

function Stat({ label, value, sub }: { label: string; value: string | number; sub?: string }) {
  return (
    <div className="rounded-lg bg-background px-4 py-3">
      <p className="text-[10px] text-muted-foreground">{label}</p>
      <p className="text-lg font-bold text-foreground">{value}</p>
      {sub && <p className="text-[10px] text-muted-foreground">{sub}</p>}
    </div>
  );
}

export default function DomainDetail() {
  const { host } = useParams<{ host: string }>();
  const [detail, setDetail] = useState<DDType | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState('');
  const [tab, setTab] = useState<Tab>('overview');
  const [saving, setSaving] = useState(false);
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [actionLoading, setActionLoading] = useState('');

  // Overview
  const [stats, setStats] = useState<{ requests: number; bytes_out: number; status_2xx: number; status_4xx: number; status_5xx: number } | null>(null);
  const [diskUsage, setDiskUsage] = useState<{ bytes: number; human: string } | null>(null);
  const [analytics, setAnalytics] = useState<DomainAnalytics | null>(null);

  // Security
  const [wafEnabled, setWafEnabled] = useState(false);
  const [cloudflareOnly, setCloudflareOnly] = useState(false);
  const [hotlinkEnabled, setHotlinkEnabled] = useState(false);
  const [rateLimitReqs, setRateLimitReqs] = useState(0);
  const [rateLimitWindow, setRateLimitWindow] = useState(WINDOW_DEFAULT);
  const [rateLimitBy, setRateLimitBy] = useState('ip');
  const [blockedPaths, setBlockedPaths] = useState<string[]>([]);
  const [newBlockedPath, setNewBlockedPath] = useState('');
  const [ipBlacklist, setIpBlacklist] = useState<string[]>([]);
  const [geoBlock, setGeoBlock] = useState('');
  const [geoAllow, setGeoAllow] = useState('');
  const [cpuPercent, setCpuPercent] = useState(0);
  const [memoryMB, setMemoryMB] = useState(0);
  const [pidMax, setPidMax] = useState(0);
  const [newBlacklistIP, setNewBlacklistIP] = useState('');
  const [basicAuthEnabled, setBasicAuthEnabled] = useState(false);
  const [basicAuthRealm, setBasicAuthRealm] = useState('');
  const [basicAuthUsers, setBasicAuthUsers] = useState<Array<{ username: string; password: string }>>([]);
  const [newBasicAuthUser, setNewBasicAuthUser] = useState('');
  const [newBasicAuthPass, setNewBasicAuthPass] = useState('');
  // Snapshot of the Security tab as last loaded or saved. The tab's controls
  // only change local state until Save; comparing against this shows that a
  // toggled switch is not stored yet (#170).
  const [securityBaseline, setSecurityBaseline] = useState('');

  // WordPress
  const [wpSite, setWpSite] = useState<WPSite | null>(null);
  const [wpSecurity, setWpSecurity] = useState<WPSecurityStatus | null>(null);
  const [wpUsers, setWpUsers] = useState<WPUserInfo[]>([]);
  const [wpUsersError, setWpUsersError] = useState('');
  const [pwUser, setPwUser] = useState('');
  const [newPw, setNewPw] = useState('');
  const [wpResult, setWpResult] = useState('');

  // Monotonic sequence for load(): only the newest load may apply its
  // responses (guards inside load).
  const loadSeqRef = useRef(0);
  // The host whose Security tab has unsaved edits, '' when there are none.
  const unsavedSecurityHostRef = useRef('');

  const load = useCallback(async () => {
    if (!host) return;
    const seq = ++loadSeqRef.current;
    setLoading(true);
    setLoadError('');
    try {
      const [d, statsMap, an] = await Promise.all([
        fetchDomainDetail(host),
        fetchDomainStats().catch(() => ({})),
        fetchDomainAnalytics(host).catch(() => null),
      ]);
      // A superseded load (host changed mid-flight, or a newer refresh) must
      // not apply its responses: an out-of-order response would populate the
      // page with another domain's data, which saveSecurity would then write
      // onto the current host.
      if (seq !== loadSeqRef.current) return;
      setDetail(d);
      if (d.type === 'redirect') {
        setTab(prev => (prev === 'overview' || prev === 'settings' || prev === 'analytics') ? prev : 'overview');
      }
      setStats((statsMap as Record<string, typeof stats>)[host] ?? null);
      setAnalytics(an);

      // Security state. Edits not saved yet stay in the form when an action on
      // another tab reloads the domain (F73265).
      if (unsavedSecurityHostRef.current !== host) {
        setWafEnabled(d.security?.waf?.enabled ?? false);
        setCloudflareOnly(d.security?.cloudflare_only ?? false);
        setHotlinkEnabled(d.security?.hotlink_protection?.enabled ?? false);
        setRateLimitReqs(d.security?.rate_limit?.requests ?? 0);
        setRateLimitWindow(normalizeWindowValue(d.security?.rate_limit?.window));
        setRateLimitBy(d.security?.rate_limit?.by?.trim() || 'ip');
        setBlockedPaths(d.security?.blocked_paths ?? []);
        setIpBlacklist(d.security?.ip_blacklist ?? []);
        setGeoBlock((d.security?.geo_block_countries ?? []).join(', '));
        setGeoAllow((d.security?.geo_allow_countries ?? []).join(', '));
        setCpuPercent(d.resources?.cpu_percent ?? 0);
        setMemoryMB(d.resources?.memory_mb ?? 0);
        setPidMax(d.resources?.pid_max ?? 0);
        setBasicAuthEnabled(d.basic_auth?.enabled ?? false);
        setBasicAuthRealm(d.basic_auth?.realm ?? '');
        setBasicAuthUsers(Object.entries(d.basic_auth?.users || {}).map(([username, password]) => ({ username, password })));
        setNewBasicAuthUser('');
        setNewBasicAuthPass('');
        setNewBlockedPath('');
        setNewBlacklistIP('');
      }
      setSecurityBaseline(securitySnapshot({
        waf: d.security?.waf?.enabled ?? false,
        cloudflareOnly: d.security?.cloudflare_only ?? false,
        hotlink: d.security?.hotlink_protection?.enabled ?? false,
        rateLimitReqs: d.security?.rate_limit?.requests ?? 0,
        rateLimitWindow: normalizeWindowValue(d.security?.rate_limit?.window),
        rateLimitBy: d.security?.rate_limit?.by?.trim() || 'ip',
        blockedPaths: d.security?.blocked_paths ?? [],
        ipBlacklist: d.security?.ip_blacklist ?? [],
        geoBlock: (d.security?.geo_block_countries ?? []).join(', '),
        geoAllow: (d.security?.geo_allow_countries ?? []).join(', '),
        cpuPercent: d.resources?.cpu_percent ?? 0,
        memoryMB: d.resources?.memory_mb ?? 0,
        pidMax: d.resources?.pid_max ?? 0,
        basicAuthEnabled: d.basic_auth?.enabled ?? false,
        basicAuthRealm: d.basic_auth?.realm ?? '',
        basicAuthUsers: Object.entries(d.basic_auth?.users || {}).map(([username, password]) => ({ username, password })),
      }));

      if (d.type === 'redirect') {
        setDiskUsage(null);
        setWpSite(null);
        setWpSecurity(null);
        setWpUsers([]);
        setWpUsersError('');
        return;
      }

      // Disk usage
      fetchDiskUsage(host).then((usage) => {
        if (seq === loadSeqRef.current) setDiskUsage(usage);
      }).catch(() => {});

      // WordPress
      fetchWPSites().then(sites => {
        if (seq !== loadSeqRef.current) return;
        const wp = sites?.find(s => s.domain === host);
        setWpSite(wp ?? null);
        if (wp) {
          wpSecurityStatus(host).then((status) => {
            if (seq === loadSeqRef.current) setWpSecurity(status);
          }).catch(() => setWpSecurity(null));
          setWpUsers([]);
          setWpUsersError('');
          wpListUsers(host)
            .then(users => {
              if (seq !== loadSeqRef.current) return;
              setWpUsers(users);
              setWpUsersError('');
            })
            .catch((e) => {
              if (seq !== loadSeqRef.current) return;
              setWpUsers([]);
              setWpUsersError((e as Error).message || 'Failed to load WordPress users');
            });
        } else {
          setWpUsers([]);
          setWpUsersError('');
        }
      }).catch(() => {});
    } catch (e) {
      if (seq !== loadSeqRef.current) return;
      setLoadError((e as Error).message || 'Failed to load domain');
    }
    finally { if (seq === loadSeqRef.current) setLoading(false); }
  }, [host]);

  useLoadEffect(load);

  const doAction = async (label: string, fn: () => Promise<unknown>) => {
    setActionLoading(label);
    setMsg(null);
    try {
      await fn();
      await load();
      setMsg({ ok: true, text: label + ' completed' });
    } catch (e) { setMsg({ ok: false, text: (e as Error).message }); }
    finally { setActionLoading(''); }
  };

  const currentSecurityForm = {
    waf: wafEnabled, cloudflareOnly, hotlink: hotlinkEnabled, rateLimitReqs, rateLimitWindow, rateLimitBy,
    blockedPaths, ipBlacklist, geoBlock, geoAllow, cpuPercent, memoryMB, pidMax,
    basicAuthEnabled, basicAuthRealm, basicAuthUsers,
  };
  const currentSecuritySnapshot = securitySnapshot(currentSecurityForm);
  // Typed into an "add" field but not added yet: Save stores it too. It was
  // dropped, and the page said "saved" (F73690).
  const typedSecurity = Boolean(newBlockedPath.trim() || newBlacklistIP.trim()
    || (basicAuthEnabled && (newBasicAuthUser.trim() || newBasicAuthPass)));
  const securityDirty = securityBaseline !== '' && (typedSecurity || currentSecuritySnapshot !== securityBaseline);
  useEffect(() => {
    unsavedSecurityHostRef.current = securityDirty ? detail?.host ?? '' : '';
  }, [securityDirty, detail?.host]);

  const saveSecurity = async () => {
    if (!host) return;
    setSaving(true);
    setMsg(null);
    try {
      const withTyped = (list: string[], typed: string) => (typed.trim() && !list.includes(typed.trim()) ? [...list, typed.trim()] : list);
      const savedPaths = withTyped(blockedPaths, newBlockedPath);
      const savedBlacklist = withTyped(ipBlacklist, newBlacklistIP);
      const addsUser = basicAuthEnabled && Boolean(newBasicAuthUser.trim() || newBasicAuthPass);
      const allBasicAuthUsers = (addsUser ? [...basicAuthUsers, { username: newBasicAuthUser, password: newBasicAuthPass }] : basicAuthUsers)
        .map(u => ({ username: u.username.trim(), password: u.password }));
      // Half an account was left out, which removed an existing one (F73690).
      const half = basicAuthEnabled ? allBasicAuthUsers.find(u => Boolean(u.username) !== Boolean(u.password)) : undefined;
      if (half) {
        setMsg({ ok: false, text: half.username ? `Basic Auth user ${half.username} needs a password.` : 'A Basic Auth password has no username.' });
        setSaving(false);
        return;
      }
      const cleanedBasicAuthUsers = allBasicAuthUsers.filter(u => u.username && u.password);
      const seenBasicAuthUsers = new Set<string>();
      for (const u of cleanedBasicAuthUsers) {
        if (seenBasicAuthUsers.has(u.username)) {
          setMsg({ ok: false, text: `Basic Auth username is duplicated: ${u.username}` });
          setSaving(false);
          return;
        }
        seenBasicAuthUsers.add(u.username);
      }
      if (basicAuthEnabled && cleanedBasicAuthUsers.length === 0) {
        setMsg({ ok: false, text: 'At least one user is required when Basic Auth is enabled.' });
        setSaving(false);
        return;
      }

      const basicAuthMap = Object.fromEntries(cleanedBasicAuthUsers.map(u => [u.username, u.password]));
      const geoBlockList = geoBlock.split(',').map(s => s.trim().toUpperCase()).filter(Boolean);
      const geoAllowList = geoAllow.split(',').map(s => s.trim().toUpperCase()).filter(Boolean);
      const currentSecurity: Partial<NonNullable<DDType['security']>> = detail?.security ?? {};
      const security: NonNullable<DDType['security']> = {
        waf: { ...(currentSecurity.waf ?? {}), enabled: wafEnabled },
        cloudflare_only: cloudflareOnly,
        rate_limit: { ...(currentSecurity.rate_limit ?? {}), requests: rateLimitReqs, window: rateLimitWindow, by: rateLimitBy.trim() || 'ip' },
        blocked_paths: savedPaths,
        ip_whitelist: currentSecurity.ip_whitelist ?? [],
        ip_blacklist: savedBlacklist,
        hotlink_protection: { ...(currentSecurity.hotlink_protection as HotlinkProtection), enabled: hotlinkEnabled },
        geo_block_countries: geoBlockList,
        geo_allow_countries: geoAllowList,
      };
      await updateDomain(host, {
        // The server replaces the whole basic_auth block, so a disabled block
        // keeps the realm and users it already has (the config validator accepts
        // a disabled block that lists users); otherwise saving any other
        // setting on this page deleted them.
        basic_auth: basicAuthEnabled
          ? { enabled: true, realm: basicAuthRealm.trim() || undefined, users: basicAuthMap }
          : {
              enabled: false,
              ...(basicAuthRealm.trim() ? { realm: basicAuthRealm.trim() } : {}),
              ...(cleanedBasicAuthUsers.length > 0 ? { users: basicAuthMap } : {}),
            },
        security,
        resources: {
          cpu_percent: cpuPercent,
          memory_mb: memoryMB,
          pid_max: pidMax,
        },
      });
      // The Cloudflare Only switch rebuilds the security block from detail; the
      // copy from before this save would undo it (F73051).
      setDetail(prev => (prev && prev.host === detail?.host ? { ...prev, security } : prev));
      // Only what was typed moves into the lists: the form may have been edited
      // while the request was running.
      const savedUser = { username: newBasicAuthUser.trim(), password: newBasicAuthPass };
      setBlockedPaths(cur => withTyped(cur, newBlockedPath));
      setNewBlockedPath(cur => (cur === newBlockedPath ? '' : cur));
      setIpBlacklist(cur => withTyped(cur, newBlacklistIP));
      setNewBlacklistIP(cur => (cur === newBlacklistIP ? '' : cur));
      if (addsUser) {
        setBasicAuthUsers(cur => [...cur, savedUser]);
        setNewBasicAuthUser(cur => (cur === newBasicAuthUser ? '' : cur));
        setNewBasicAuthPass(cur => (cur === newBasicAuthPass ? '' : cur));
      }
      setSecurityBaseline(securitySnapshot({
        ...currentSecurityForm, blockedPaths: savedPaths, ipBlacklist: savedBlacklist,
        basicAuthUsers: addsUser ? [...basicAuthUsers, savedUser] : basicAuthUsers,
      }));
      setMsg({ ok: true, text: 'Security & resource settings saved' });
    } catch (e) { setMsg({ ok: false, text: (e as Error).message }); }
    finally { setSaving(false); }
  };

  const setForceSSL = async (force: boolean) => {
    if (!host || !detail) return;
    if ((detail.ssl?.mode ?? 'off') === 'off') {
      setMsg({ ok: false, text: 'Force SSL needs SSL mode auto or manual.' });
      return;
    }
    setSaving(true);
    setMsg(null);
    try {
      await updateDomain(host, {
        ssl: {
          mode: detail.ssl?.mode ?? 'auto',
          force_ssl: force,
        },
      });
      setDetail({ ...detail, ssl: { ...detail.ssl, force_ssl: force } });
      setMsg({ ok: true, text: force ? 'Force SSL enabled' : 'Force SSL disabled' });
      load();
    } catch (e) {
      setMsg({ ok: false, text: (e as Error).message });
    } finally {
      setSaving(false);
    }
  };

  const setCloudflareOriginOnly = async (enabled: boolean) => {
    if (!host || !detail) return;
    setSaving(true);
    setMsg(null);
    try {
      await updateDomain(host, {
        security: {
          ...(detail.security ?? {}),
          waf: detail.security?.waf ?? { enabled: wafEnabled },
          blocked_paths: detail.security?.blocked_paths ?? blockedPaths,
          cloudflare_only: enabled,
        },
      });
      setCloudflareOnly(enabled);
      setDetail({
        ...detail,
        security: {
          ...(detail.security ?? {}),
          waf: detail.security?.waf ?? { enabled: wafEnabled },
          blocked_paths: detail.security?.blocked_paths ?? blockedPaths,
          cloudflare_only: enabled,
        },
      });
      setMsg({ ok: true, text: enabled ? 'Cloudflare Only enabled' : 'Cloudflare Only disabled' });
      load();
    } catch (e) {
      setMsg({ ok: false, text: (e as Error).message });
    } finally {
      setSaving(false);
    }
  };

  const setCanonicalHost = async (canonical: 'apex' | 'www') => {
    if (!host || !detail || detail.type === 'redirect') return;
    setSaving(true);
    setMsg(null);
    try {
      await updateDomain(host, { canonical_host: canonical });
      setDetail({ ...detail, canonical_host: canonical });
      setMsg({ ok: true, text: canonical === 'www' ? 'Main host set to www' : 'Main host set to apex' });
      load();
    } catch (e) {
      setMsg({ ok: false, text: (e as Error).message });
    } finally {
      setSaving(false);
    }
  };

  if (loading) return <div className="text-center py-20 text-muted-foreground">Loading domain...</div>;
  if (!host) return <div className="text-center py-20 text-muted-foreground">No domain specified.</div>;
  if (loadError) return (
    <div className="space-y-4 py-12">
      <div className="mx-auto max-w-md rounded-lg border border-red-500/30 bg-red-500/5 p-6 text-center">
        <p className="text-sm font-medium text-red-400">Failed to load {host}</p>
        <p className="mt-1 text-xs text-muted-foreground">{loadError}</p>
        <button onClick={load} className="mt-4 rounded-md bg-blue-600 px-4 py-2 text-xs font-medium text-white hover:bg-blue-700">Retry</button>
      </div>
    </div>
  );
  if (!detail) return (
    <div className="space-y-4 py-12 text-center text-muted-foreground">
      <p className="text-sm">Domain "{host}" not found.</p>
      <Link to="/domains" className="inline-block rounded-md bg-accent px-4 py-2 text-xs text-card-foreground hover:bg-accent-hover">Back to Domains</Link>
    </div>
  );

  const isRedirectDomain = detail.type === 'redirect';
  const mainHost = !isRedirectDomain && detail.canonical_host === 'www' ? `www.${detail.host}` : detail.host;
  // Nothing answers https for a domain whose SSL mode is off (F73235).
  const sslOff = detail.ssl?.mode === 'off';
  const siteUrl = `${sslOff ? 'http' : 'https'}://${mainHost}`;
  const rateWindow = normalizeWindowValue(detail.security?.rate_limit?.window);
  const cacheTTL = detail.cache?.ttl ? `${detail.cache.ttl}s` : 'server default';
  const tabs: { id: Tab; label: string; icon: React.ReactNode }[] = [
    { id: 'overview', label: 'Overview', icon: <Eye size={13} /> },
    { id: 'settings', label: 'Settings', icon: <Settings size={13} /> },
    ...(!isRedirectDomain ? [
      { id: 'security' as Tab, label: 'Security', icon: <Shield size={13} /> },
      { id: 'routes' as Tab, label: 'Routes', icon: <ArrowRight size={13} /> },
    ] : []),
    ...(!isRedirectDomain && wpSite ? [{ id: 'wordpress' as Tab, label: 'WordPress', icon: <Plug size={13} /> }] : []),
    { id: 'analytics', label: 'Analytics', icon: <BarChart3 size={13} /> },
    ...(!isRedirectDomain ? [{ id: 'files' as Tab, label: 'Files', icon: <FileText size={13} /> }] : []),
  ];

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex min-w-0 items-center gap-4">
          <Link to="/domains" className="rounded-md p-2 text-muted-foreground hover:bg-accent hover:text-foreground"><ArrowLeft size={18} /></Link>
          <div className="min-w-0 break-words">
            <div className="flex flex-wrap items-center gap-3">
              <h1 className="min-w-0 text-2xl font-semibold tracking-tight text-foreground">{host}</h1>
              <a href={siteUrl} target="_blank" rel="noopener noreferrer" className="flex items-center gap-1 rounded-md bg-blue-600 px-2.5 py-1 text-xs font-medium text-white hover:bg-blue-700">
                Visit <ExternalLink size={10} />
              </a>
            </div>
            <div className="mt-1 flex flex-wrap items-center gap-2 text-sm text-muted-foreground">
              <span className="rounded bg-accent px-1.5 py-0.5 text-[10px] font-medium">{detail.type}</span>
              <span>{detail.ssl?.mode === 'auto' ? 'Auto SSL' : detail.ssl?.mode}</span>
              {detail.ssl?.force_ssl && detail.ssl?.mode !== 'off' && (
                <span className="rounded bg-emerald-500/15 px-1.5 py-0.5 text-[10px] font-medium text-emerald-400">Force SSL</span>
              )}
              {!isRedirectDomain && detail.root && <span className="font-mono text-[10px]">{detail.root}</span>}
            </div>
          </div>
        </div>
        <button onClick={load} className="flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent">
          <RefreshCw size={14} /> Refresh
        </button>
      </div>

      {/* Site link bar */}
      <div className="rounded-lg border border-border bg-card overflow-hidden">
        <div className="flex items-center gap-2 px-4 py-2.5 bg-background">
          <div className="flex gap-1.5">
            <span className="h-2.5 w-2.5 rounded-full bg-red-500/60" />
            <span className="h-2.5 w-2.5 rounded-full bg-amber-500/60" />
            <span className="h-2.5 w-2.5 rounded-full bg-emerald-500/60" />
          </div>
          <div className="min-w-0 flex-1 flex items-center gap-2 truncate rounded-md bg-card px-3 py-1.5 text-xs text-muted-foreground font-mono">
            {!sslOff && <Lock size={10} className="text-emerald-400" />}{siteUrl}
          </div>
          <a href={siteUrl} target="_blank" rel="noopener noreferrer" className="flex items-center gap-1.5 rounded-md bg-blue-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-blue-700">
            <ExternalLink size={11} /> Visit Site
          </a>
          {wpSite && (
            <a href={wpSite.admin_url} target="_blank" rel="noopener noreferrer" className="flex items-center gap-1.5 rounded-md border border-border px-3 py-1.5 text-xs text-card-foreground hover:bg-accent">
              WP Admin
            </a>
          )}
        </div>
      </div>

      {/* Quick stats */}
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-4 lg:grid-cols-6">
        <Stat label="Requests" value={stats?.requests?.toLocaleString() ?? '0'} sub="total" />
        <Stat label="Bandwidth" value={formatBytes(stats?.bytes_out ?? 0)} sub="total sent" />
        <Stat label="Success" value={stats?.status_2xx?.toLocaleString() ?? '0'} sub="2xx responses" />
        <Stat label="Errors" value={((stats?.status_4xx ?? 0) + (stats?.status_5xx ?? 0)).toLocaleString()} sub="4xx + 5xx" />
        {!isRedirectDomain && <Stat label="Disk Usage" value={diskUsage?.human ?? '—'} sub={detail.root} />}
        {isRedirectDomain && <Stat label="Redirect" value={String(detail.redirect?.status ?? '301')} sub={detail.redirect?.target ?? 'not configured'} />}
        {!isRedirectDomain && wpSite && <Stat label="WordPress" value={wpSite.version} sub={`${wpSite.plugins?.length ?? 0} plugins`} />}
      </div>

      {msg && <div className={`rounded-md px-4 py-2.5 text-sm ${msg.ok ? 'bg-emerald-500/10 text-emerald-400' : 'bg-red-500/10 text-red-400'}`}>{msg.text}</div>}

      {/* Tabs */}
      <div className="flex gap-1 overflow-x-auto border-b border-border *:shrink-0">
        {tabs.map(t => (
          <button key={t.id} onClick={() => setTab(t.id)}
            className={`flex items-center gap-1.5 px-4 py-2.5 text-xs font-medium transition border-b-2 ${tab === t.id
              ? 'border-blue-500 text-blue-400' : 'border-transparent text-muted-foreground hover:text-foreground'}`}>
            {t.icon} {t.label}
          </button>
        ))}
      </div>

      {/* ═══ Overview ═══ */}
      {tab === 'overview' && (
        <div className="space-y-5">
          <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-4">
            <div className="rounded-lg bg-card border border-border px-4 py-3">
              <p className="text-[10px] text-muted-foreground">Type</p>
              <p className="text-sm font-medium text-foreground">{detail.type}</p>
            </div>
            <div className="rounded-lg bg-card border border-border px-4 py-3">
              <p className="text-[10px] text-muted-foreground">SSL</p>
              <p className="text-sm font-medium text-foreground">
                {detail.ssl?.mode}{detail.ssl?.force_ssl && detail.ssl?.mode !== 'off' ? ' + force' : ''}
              </p>
            </div>
            {!isRedirectDomain && (
              <div className="rounded-lg bg-card border border-border px-4 py-3">
                <p className="text-[10px] text-muted-foreground">Main Host</p>
                <p className="text-xs font-mono text-foreground truncate">{mainHost}</p>
              </div>
            )}
            {!isRedirectDomain && (
            <div className="rounded-lg bg-card border border-border px-4 py-3">
              <p className="text-[10px] text-muted-foreground">Root</p>
              <p className="text-xs font-mono text-foreground truncate">{detail.root}</p>
            </div>
            )}
            {isRedirectDomain && detail.redirect && (
              <div className="rounded-lg bg-card border border-border px-4 py-3 sm:col-span-2">
                <p className="text-[10px] text-muted-foreground">Redirect Target</p>
                <p className="text-xs font-mono text-foreground truncate">{detail.redirect.target}</p>
              </div>
            )}
            {detail.php && (
              <div className="rounded-lg bg-card border border-border px-4 py-3">
                <p className="text-[10px] text-muted-foreground">PHP FPM</p>
                <p className="text-xs font-mono text-foreground truncate">{detail.php.fpm_address}</p>
              </div>
            )}
            {detail.cache?.enabled && (
              <div className="rounded-lg bg-card border border-border px-4 py-3">
                <p className="text-[10px] text-muted-foreground">Cache TTL</p>
                <p className="text-sm font-medium text-foreground">{cacheTTL}</p>
              </div>
            )}
            {detail.proxy && (
              <div className="rounded-lg bg-card border border-border px-4 py-3">
                <p className="text-[10px] text-muted-foreground">Proxy</p>
                <p className="text-xs font-mono text-foreground truncate">{detail.proxy.algorithm} &middot; {detail.proxy.upstreams?.length ?? 0} upstreams</p>
              </div>
            )}
          </div>

          {/* Status badges */}
          {!isRedirectDomain && (
          <div className="flex flex-wrap gap-2">
            <Badge ok={detail.security?.waf?.enabled ?? false} label={detail.security?.waf?.enabled ? 'WAF Active' : 'No WAF'} />
            <Badge ok={(detail.security?.rate_limit?.requests ?? 0) > 0} label={(detail.security?.rate_limit?.requests ?? 0) > 0 ? `Rate: ${detail.security!.rate_limit!.requests}/${rateWindow === WINDOW_DEFAULT ? 'min' : rateWindow.replace(/m0s$/, 'm')}` : 'No Rate Limit'} />
            <Badge ok={detail.cache?.enabled ?? false} label={detail.cache?.enabled ? 'Cache On' : 'No Cache'} />
            {wpSite && <Badge ok={true} label={`WP ${wpSite.version}`} />}
          </div>
          )}

          {/* Browser cache. Settings on the left say what to send; the probe
              on the right says what will actually be sent, because four
              settings decide Cache-Control and they do not win in the order
              they appear in the config. */}
          {!isRedirectDomain && <BrowserCacheCard host={detail.host} detail={detail} onSaved={load} />}

          {/* Traffic chart placeholder */}
          {analytics && analytics.hourly_views && (
            <div className="rounded-lg border border-border bg-card p-5">
              <h3 className="text-sm font-semibold text-card-foreground mb-3">24h Traffic</h3>
              {/* hourly_views[i] is the clock hour i, not "i hours ago" (F73234) */}
              <div className="flex items-end gap-[2px] h-16">
                {analytics.hourly_views.map((v, i) => {
                  const max = Math.max(...analytics.hourly_views, 1);
                  return <div key={i} className="flex-1 bg-blue-500/60 rounded-t" style={{ height: `${(v / max) * 100}%`, minHeight: v > 0 ? 2 : 0 }} title={`${String(i).padStart(2, '0')}:00 — ${v} views`} />;
                })}
              </div>
              <div className="flex justify-between mt-1 text-[9px] text-muted-foreground">
                <span>00:00</span><span>server time</span><span>23:00</span>
              </div>
            </div>
          )}
        </div>
      )}

      {/* ═══ Settings ═══ */}
      {tab === 'settings' && (
        <div className="rounded-lg border border-border bg-card p-5">
          <p className="text-sm text-muted-foreground mb-3">
            Edit domain settings in the <Link to="/domains" className="text-blue-400 hover:underline">Domains</Link> page or use the <Link to="/config-editor" className="text-blue-400 hover:underline">Config Editor</Link>.
          </p>
          <div className={`mb-3 flex items-center justify-between rounded bg-background px-4 py-3 ${(detail.ssl?.mode ?? 'off') === 'off' ? 'opacity-70' : ''}`}>
            <div>
              <p className="text-sm font-medium text-foreground">Force SSL</p>
              <p className="text-[10px] text-muted-foreground">Redirect HTTP traffic to HTTPS with 301 for this domain.</p>
            </div>
            <button
              onClick={() => setForceSSL(!(detail.ssl?.force_ssl ?? false))}
              disabled={saving || (detail.ssl?.mode ?? 'off') === 'off'}
              className={`relative h-6 w-11 rounded-full transition disabled:cursor-not-allowed disabled:opacity-60 ${detail.ssl?.force_ssl && detail.ssl?.mode !== 'off' ? 'bg-emerald-500' : 'bg-muted-foreground/50'}`}
              aria-pressed={detail.ssl?.force_ssl && detail.ssl?.mode !== 'off'}
              title={(detail.ssl?.mode ?? 'off') === 'off' ? 'Enable SSL mode first' : 'Force HTTP to HTTPS'}
            >
              <span className={`absolute top-0.5 h-5 w-5 rounded-full bg-white shadow transition ${detail.ssl?.force_ssl && detail.ssl?.mode !== 'off' ? 'left-[22px]' : 'left-0.5'}`} />
            </button>
          </div>
          {!isRedirectDomain && (
            <div className="mb-3 flex items-center justify-between rounded bg-background px-4 py-3">
              <div>
                <p className="text-sm font-medium text-foreground">Cloudflare Only</p>
                <p className="text-[10px] text-muted-foreground">Return 421 for direct origin requests whose peer IP is not in the Cloudflare IP list.</p>
              </div>
              <button
                onClick={() => setCloudflareOriginOnly(!cloudflareOnly)}
                disabled={saving}
                className={`relative h-6 w-11 rounded-full transition disabled:cursor-not-allowed disabled:opacity-60 ${cloudflareOnly ? 'bg-orange-500' : 'bg-muted-foreground/50'}`}
                aria-pressed={cloudflareOnly}
                title="Require Cloudflare origin IPs"
              >
                <span className={`absolute top-0.5 h-5 w-5 rounded-full bg-white shadow transition ${cloudflareOnly ? 'left-[22px]' : 'left-0.5'}`} />
              </button>
            </div>
          )}
          {!isRedirectDomain && (
            <div className="mb-3 rounded bg-background px-4 py-3">
              <div className="mb-2">
                <p className="text-sm font-medium text-foreground">Main Host</p>
                <p className="text-[10px] text-muted-foreground">Both apex and www are served by this domain; this selects the primary URL stored in config.</p>
              </div>
              <div className="grid gap-2 sm:grid-cols-2">
                {[
                  { value: 'apex' as const, label: detail.host },
                  { value: 'www' as const, label: `www.${detail.host}` },
                ].map(item => (
                  <button
                    key={item.value}
                    onClick={() => setCanonicalHost(item.value)}
                    disabled={saving}
                    className={`rounded-md border px-3 py-2 text-left text-xs transition disabled:opacity-60 ${
                      (detail.canonical_host ?? 'apex') === item.value ? 'border-blue-500/50 bg-blue-500/10 text-blue-400 ring-1 ring-blue-500/30' : 'border-border bg-card text-card-foreground hover:border-foreground/20'
                    }`}
                  >
                    <span className="font-mono">{item.label}</span>
                  </button>
                ))}
              </div>
            </div>
          )}
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            {Object.entries(isRedirectDomain ? {
              'Type': detail.type,
              'Target': detail.redirect?.target || 'not configured',
              'Status Code': detail.redirect?.status || 301,
              'SSL Mode': detail.ssl?.mode,
              'Force SSL': detail.ssl?.force_ssl && detail.ssl?.mode !== 'off' ? '301 to HTTPS' : 'disabled',
              'SSL Min Version': detail.ssl?.min_version || 'default',
            } : {
              'Type': detail.type,
              'Main Host': mainHost,
              'Root': detail.root,
              'SSL Mode': detail.ssl?.mode,
              'Force SSL': detail.ssl?.force_ssl && detail.ssl?.mode !== 'off' ? '301 to HTTPS' : 'disabled',
              'SSL Min Version': detail.ssl?.min_version || 'default',
              'Cache': detail.cache?.enabled ? `Enabled (TTL: ${cacheTTL})` : 'Disabled',
              'PHP FPM': detail.php?.fpm_address || '—',
              '.htaccess': detail.htaccess?.mode || 'disabled',
            }).map(([k, v]) => (
              <div key={k} className="rounded bg-background px-4 py-3">
                <p className="text-[10px] text-muted-foreground">{k}</p>
                <p className="text-sm font-mono text-foreground">{v}</p>
              </div>
            ))}
          </div>
        </div>
      )}

      {/* ═══ Security ═══ */}
      {tab === 'security' && (
        <div className="space-y-4">
          {securityDirty && (
            <div className="flex items-center justify-between gap-3 rounded-md border border-amber-500/30 bg-amber-500/10 px-4 py-2.5 text-xs text-amber-300">
              <span>Changes on this tab are not stored until you press Save Security Settings.</span>
              <button onClick={saveSecurity} disabled={saving}
                className="shrink-0 rounded bg-amber-600 px-3 py-1 font-medium text-white hover:bg-amber-700 disabled:opacity-50">
                Save now
              </button>
            </div>
          )}
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            {/* WAF */}
            <div className="flex items-center justify-between rounded-lg bg-card border border-border px-4 py-3">
              <div>
                <p className="text-sm font-medium text-card-foreground">WAF</p>
                <p className="text-[10px] text-muted-foreground">SQL injection, XSS, shell, RCE detection</p>
              </div>
              <button onClick={() => setWafEnabled(!wafEnabled)}
                className={`relative h-6 w-11 rounded-full transition ${wafEnabled ? 'bg-emerald-500' : 'bg-muted-foreground/50'}`}>
                <span className={`absolute top-0.5 h-5 w-5 rounded-full bg-white shadow transition ${wafEnabled ? 'left-[22px]' : 'left-0.5'}`} />
              </button>
            </div>
            {/* Hotlink */}
            <div className="flex items-center justify-between rounded-lg bg-card border border-border px-4 py-3">
              <div>
                <p className="text-sm font-medium text-card-foreground">Hotlink Protection</p>
                <p className="text-[10px] text-muted-foreground">Block direct linking to images/files</p>
              </div>
              <button onClick={() => setHotlinkEnabled(!hotlinkEnabled)}
                className={`relative h-6 w-11 rounded-full transition ${hotlinkEnabled ? 'bg-emerald-500' : 'bg-muted-foreground/50'}`}>
                <span className={`absolute top-0.5 h-5 w-5 rounded-full bg-white shadow transition ${hotlinkEnabled ? 'left-[22px]' : 'left-0.5'}`} />
              </button>
            </div>
          </div>

          {/* Root Basic Auth */}
          <div className="rounded-lg bg-card border border-border px-4 py-3">
            <div className="flex items-center justify-between">
              <div>
                <p className="text-sm font-medium text-card-foreground">Basic Auth (Root)</p>
                <p className="text-[10px] text-muted-foreground">Site-wide username/password protection with multiple users.</p>
              </div>
              <button
                onClick={() => setBasicAuthEnabled(!basicAuthEnabled)}
                className={`relative h-6 w-11 rounded-full transition ${basicAuthEnabled ? 'bg-emerald-500' : 'bg-muted-foreground/50'}`}
              >
                <span className={`absolute top-0.5 h-5 w-5 rounded-full bg-white shadow transition ${basicAuthEnabled ? 'left-[22px]' : 'left-0.5'}`} />
              </button>
            </div>

            {basicAuthEnabled && (
              <div className="mt-3 space-y-3">
                <div>
                  <label className="text-[10px] text-muted-foreground">Realm (optional)</label>
                  <input
                    value={basicAuthRealm}
                    onChange={e => setBasicAuthRealm(e.target.value)}
                    placeholder={host}
                    className="w-full rounded border border-border bg-background px-2 py-1.5 text-sm text-foreground outline-none"
                  />
                </div>

                <div className="space-y-2">
                  {basicAuthUsers.map((u, i) => (
                    <div key={i} className="grid grid-cols-2 gap-2">
                      <input
                        value={u.username}
                        onChange={e => setBasicAuthUsers(basicAuthUsers.map((x, j) => j === i ? { ...x, username: e.target.value } : x))}
                        placeholder="username"
                        className="rounded border border-border bg-background px-2 py-1.5 text-sm text-foreground outline-none font-mono"
                      />
                      <div className="flex gap-2">
                        <input
                          value={u.password}
                          onChange={e => setBasicAuthUsers(basicAuthUsers.map((x, j) => j === i ? { ...x, password: e.target.value } : x))}
                          type="password"
                          placeholder="password"
                          className="flex-1 rounded border border-border bg-background px-2 py-1.5 text-sm text-foreground outline-none font-mono"
                        />
                        <button
                          onClick={() => setBasicAuthUsers(basicAuthUsers.filter((_, j) => j !== i))}
                          className="rounded bg-red-600 px-2 py-1.5 text-xs text-white hover:bg-red-700"
                        >
                          <Trash2 size={12} />
                        </button>
                      </div>
                    </div>
                  ))}
                </div>

                <div className="grid grid-cols-2 gap-2">
                  <input
                    value={newBasicAuthUser}
                    onChange={e => setNewBasicAuthUser(e.target.value)}
                    placeholder="new username"
                    className="rounded border border-border bg-background px-2 py-1.5 text-sm text-foreground outline-none font-mono"
                  />
                  <div className="flex gap-2">
                    <input
                      value={newBasicAuthPass}
                      onChange={e => setNewBasicAuthPass(e.target.value)}
                      type="password"
                      placeholder="new password"
                      className="flex-1 rounded border border-border bg-background px-2 py-1.5 text-sm text-foreground outline-none font-mono"
                      onKeyDown={e => {
                        if (e.key === 'Enter' && newBasicAuthUser.trim() && newBasicAuthPass) {
                          setBasicAuthUsers([...basicAuthUsers, { username: newBasicAuthUser.trim(), password: newBasicAuthPass }]);
                          setNewBasicAuthUser('');
                          setNewBasicAuthPass('');
                        }
                      }}
                    />
                    <button
                      onClick={() => {
                        if (!newBasicAuthUser.trim() || !newBasicAuthPass) return;
                        setBasicAuthUsers([...basicAuthUsers, { username: newBasicAuthUser.trim(), password: newBasicAuthPass }]);
                        setNewBasicAuthUser('');
                        setNewBasicAuthPass('');
                      }}
                      className="rounded bg-blue-600 px-2 py-1.5 text-xs text-white hover:bg-blue-700"
                    >
                      <Plus size={12} />
                    </button>
                  </div>
                </div>
              </div>
            )}
          </div>

          {/* Rate Limit */}
          <div className="rounded-lg bg-card border border-border px-4 py-3">
            <p className="text-sm font-medium text-card-foreground mb-2">Rate Limiting</p>
            <div className="flex gap-3">
              <div className="flex-1">
                <label className="text-[10px] text-muted-foreground">Requests</label>
                <input type="number" value={rateLimitReqs} onChange={e => setRateLimitReqs(parseInt(e.target.value) || 0)} min={0}
                  className="w-full rounded border border-border bg-background px-2 py-1.5 text-sm text-foreground outline-none" placeholder="0 = off" />
              </div>
              <div className="flex-1">
                <label className="text-[10px] text-muted-foreground">Window</label>
                <select value={rateLimitWindow} onChange={e => setRateLimitWindow(e.target.value)}
                  className="w-full rounded border border-border bg-background px-2 py-1.5 text-sm text-foreground outline-none">
                  {WINDOW_OPTIONS.map(({ value }) => (
                    <option key={value} value={value}>{value.replace(/m0s$/, 'm')}</option>
                  ))}
                  {!WINDOW_OPTIONS.some(option => option.value === rateLimitWindow) && (
                    <option value={rateLimitWindow}>{rateLimitWindow}</option>
                  )}
                </select>
              </div>
              <div className="flex-1">
                <label className="text-[10px] text-muted-foreground">Key by</label>
                <select value={rateLimitBy} onChange={e => setRateLimitBy(e.target.value)}
                  className="w-full rounded border border-border bg-background px-2 py-1.5 text-sm text-foreground outline-none">
                  <option value="ip">Client IP</option>
                  <option value="header:X-API-Key">Header: X-API-Key</option>
                  <option value="header:Authorization">Header: Authorization</option>
                  {!['ip', 'header:X-API-Key', 'header:Authorization'].includes(rateLimitBy) && (
                    <option value={rateLimitBy}>{rateLimitBy}</option>
                  )}
                </select>
              </div>
            </div>
          </div>

          {/* Blocked Paths */}
          <div className="rounded-lg bg-card border border-border px-4 py-3">
            <p className="text-sm font-medium text-card-foreground mb-2">Blocked Paths</p>
            <div className="flex flex-wrap gap-1.5 mb-2">
              {blockedPaths.map((p, i) => (
                <span key={i} className="inline-flex items-center gap-1 rounded bg-red-500/10 px-2 py-0.5 text-xs text-red-400 font-mono">
                  {p} <button onClick={() => setBlockedPaths(blockedPaths.filter((_, j) => j !== i))}><Trash2 size={10} /></button>
                </span>
              ))}
            </div>
            <div className="flex gap-2">
              <input value={newBlockedPath} onChange={e => setNewBlockedPath(e.target.value)} placeholder=".env" onKeyDown={e => { if (e.key === 'Enter' && newBlockedPath.trim()) { setBlockedPaths([...blockedPaths, newBlockedPath.trim()]); setNewBlockedPath(''); } }}
                className="flex-1 rounded border border-border bg-background px-2 py-1.5 text-sm text-foreground outline-none font-mono" />
              <button onClick={() => { if (newBlockedPath.trim()) { setBlockedPaths([...blockedPaths, newBlockedPath.trim()]); setNewBlockedPath(''); } }}
                className="rounded bg-red-600 px-2 py-1.5 text-xs text-white hover:bg-red-700"><Plus size={12} /></button>
            </div>
          </div>

          {/* IP Blacklist */}
          <div className="rounded-lg bg-card border border-border px-4 py-3">
            <p className="text-sm font-medium text-card-foreground mb-2">IP Blacklist</p>
            <div className="flex flex-wrap gap-1.5 mb-2">
              {ipBlacklist.map((ip, i) => (
                <span key={i} className="inline-flex items-center gap-1 rounded bg-red-500/10 px-2 py-0.5 text-xs text-red-400 font-mono">
                  {ip} <button onClick={() => setIpBlacklist(ipBlacklist.filter((_, j) => j !== i))}><Trash2 size={10} /></button>
                </span>
              ))}
            </div>
            <div className="flex gap-2">
              <input value={newBlacklistIP} onChange={e => setNewBlacklistIP(e.target.value)} placeholder="10.0.0.0/8" onKeyDown={e => { if (e.key === 'Enter' && newBlacklistIP.trim()) { setIpBlacklist([...ipBlacklist, newBlacklistIP.trim()]); setNewBlacklistIP(''); } }}
                className="flex-1 rounded border border-border bg-background px-2 py-1.5 text-sm text-foreground outline-none font-mono" />
              <button onClick={() => { if (newBlacklistIP.trim()) { setIpBlacklist([...ipBlacklist, newBlacklistIP.trim()]); setNewBlacklistIP(''); } }}
                className="rounded bg-red-600 px-2 py-1.5 text-xs text-white hover:bg-red-700"><Plus size={12} /></button>
            </div>
          </div>

          {/* GeoIP */}
          <div>
            <p className="text-sm font-medium text-card-foreground mb-2">GeoIP Blocking</p>
            <div className="grid gap-2 sm:grid-cols-2">
              <div>
                <label className="text-[10px] text-muted-foreground">Block Countries (comma-separated ISO codes)</label>
                <input value={geoBlock} onChange={e => setGeoBlock(e.target.value)} placeholder="CN, RU, KP"
                  className="w-full rounded border border-border bg-background px-2 py-1.5 text-sm text-foreground outline-none font-mono" />
              </div>
              <div>
                <label className="text-[10px] text-muted-foreground">Allow Only (whitelist mode, leave empty for all)</label>
                <input value={geoAllow} onChange={e => setGeoAllow(e.target.value)} placeholder="US, TR, DE"
                  className="w-full rounded border border-border bg-background px-2 py-1.5 text-sm text-foreground outline-none font-mono" />
              </div>
            </div>
          </div>

          {/* Resource Limits */}
          <div>
            <p className="text-sm font-medium text-card-foreground mb-2">Resource Limits (Linux cgroups)</p>
            <div className="grid gap-2 sm:grid-cols-3">
              <div>
                <label className="text-[10px] text-muted-foreground">CPU % (0 = unlimited)</label>
                <input type="number" min={0} max={400} value={cpuPercent} onChange={e => setCpuPercent(Number(e.target.value))}
                  className="w-full rounded border border-border bg-background px-2 py-1.5 text-sm text-foreground outline-none" />
              </div>
              <div>
                <label className="text-[10px] text-muted-foreground">Memory MB (0 = unlimited)</label>
                <input type="number" min={0} value={memoryMB} onChange={e => setMemoryMB(Number(e.target.value))}
                  className="w-full rounded border border-border bg-background px-2 py-1.5 text-sm text-foreground outline-none" />
              </div>
              <div>
                <label className="text-[10px] text-muted-foreground">Max PIDs (0 = unlimited)</label>
                <input type="number" min={0} value={pidMax} onChange={e => setPidMax(Number(e.target.value))}
                  className="w-full rounded border border-border bg-background px-2 py-1.5 text-sm text-foreground outline-none" />
              </div>
            </div>
          </div>

          <div className="flex items-center gap-3">
            <button onClick={saveSecurity} disabled={saving}
              className="flex items-center gap-2 rounded-md bg-blue-600 px-5 py-2.5 text-sm font-medium text-white hover:bg-blue-700 disabled:opacity-50">
              {saving ? <RefreshCw size={14} className="animate-spin" /> : <Save size={14} />} Save Security Settings
            </button>
            {securityDirty && <span className="text-xs font-medium text-amber-400">Unsaved changes</span>}
          </div>
        </div>
      )}

      {/* ═══ WordPress ═══ */}
      {tab === 'wordpress' && wpSite && (
        <div className="space-y-5">
          {/* Info grid */}
          <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
            <Stat label="WP Version" value={wpSite.version} />
            <Stat label="PHP" value={wpSecurity?.php_version || '—'} />
            <Stat label="Plugins" value={wpSite.plugins?.length ?? 0} sub={`${wpSite.health.plugin_updates} updates`} />
            <Stat label="Themes" value={wpSite.themes?.length ?? 0} />
          </div>

          {/* WP quick actions */}
          <div className="flex flex-wrap gap-2">
            <a href={wpSite.admin_url} target="_blank" rel="noopener noreferrer" className="flex items-center gap-1.5 rounded-md bg-blue-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-blue-700">WP Admin <ExternalLink size={11} /></a>
            <button onClick={() => doAction('Update Core', () => wpUpdateCore(host))} disabled={!!actionLoading} className="flex items-center gap-1.5 rounded-md border border-border px-3 py-1.5 text-xs text-card-foreground hover:bg-accent disabled:opacity-50">
              {actionLoading === 'Update Core' ? <RefreshCw size={11} className="animate-spin" /> : null} Update Core
            </button>
            <button onClick={() => doAction('Update Plugins', () => wpUpdatePlugins(host))} disabled={!!actionLoading} className="flex items-center gap-1.5 rounded-md border border-border px-3 py-1.5 text-xs text-card-foreground hover:bg-accent disabled:opacity-50">
              {actionLoading === 'Update Plugins' ? <RefreshCw size={11} className="animate-spin" /> : null} Update Plugins
            </button>
            <button onClick={() => doAction('Fix Permissions', () => wpFixPermissions(host))} disabled={!!actionLoading} className="flex items-center gap-1.5 rounded-md border border-border px-3 py-1.5 text-xs text-card-foreground hover:bg-accent disabled:opacity-50">Fix Permissions</button>
            <button onClick={() => doAction('Toggle Debug', () => wpToggleDebug(host, !wpSite.health.debug))} disabled={!!actionLoading}
              className={`flex items-center gap-1.5 rounded-md border px-3 py-1.5 text-xs disabled:opacity-50 ${wpSite.health.debug ? 'border-amber-500/30 bg-amber-500/10 text-amber-400' : 'border-border text-card-foreground hover:bg-accent'}`}>
              Debug {wpSite.health.debug ? 'ON' : 'OFF'}
            </button>
            <button onClick={() => doAction('Optimize DB', async () => { const r = await wpOptimizeDB(host); setWpResult(r.output); })} disabled={!!actionLoading} className="flex items-center gap-1.5 rounded-md border border-border px-3 py-1.5 text-xs text-card-foreground hover:bg-accent disabled:opacity-50">Optimize DB</button>
            <button onClick={() => doAction('Error Log', async () => { const r = await wpErrorLog(host); setWpResult(r.log || r.message || 'No log'); })} disabled={!!actionLoading} className="flex items-center gap-1.5 rounded-md border border-border px-3 py-1.5 text-xs text-card-foreground hover:bg-accent disabled:opacity-50">Error Log</button>
          </div>

          {wpResult && (
            <div>
              <div className="flex justify-between mb-1"><span className="text-xs text-muted-foreground">Output</span><button onClick={() => setWpResult('')} className="text-[10px] text-muted-foreground hover:text-foreground">Close</button></div>
              <pre className="max-h-40 overflow-auto rounded bg-background p-3 font-mono text-[11px] text-muted-foreground whitespace-pre-wrap">{wpResult}</pre>
            </div>
          )}

          {/* WP Security toggles */}
          {wpSecurity && (
            <div>
              <h3 className="text-sm font-semibold text-card-foreground mb-2">WordPress Security</h3>
              <div className="flex flex-wrap gap-2 mb-3">
                <Badge ok={wpSecurity.xmlrpc_disabled} label={wpSecurity.xmlrpc_disabled ? 'XML-RPC off' : 'XML-RPC on'} />
                <Badge ok={wpSecurity.file_edit_disabled} label={wpSecurity.file_edit_disabled ? 'Editor off' : 'Editor on'} />
                <Badge ok={wpSecurity.ssl_forced} label={wpSecurity.ssl_forced ? 'SSL forced' : 'SSL not forced'} />
                <Badge ok={!wpSecurity.debug_enabled} label={wpSecurity.debug_enabled ? 'DEBUG' : 'No debug'} />
                <Badge ok={wpSecurity.table_prefix !== 'wp_'} label={`Prefix: ${wpSecurity.table_prefix}`} />
              </div>
              <button onClick={() => doAction('Harden WP', async () => {
                  await wpHarden(host, { disable_xmlrpc: true, disable_file_edit: true, force_ssl_admin: true, block_dir_listing: true });
                  setWpSecurity(await wpSecurityStatus(host));
                })} disabled={!!actionLoading}
                className="flex items-center gap-2 rounded-md bg-emerald-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-emerald-700 disabled:opacity-50">
                <Lock size={11} /> Harden All
              </button>
            </div>
          )}

          {/* Plugins */}
          {(wpSite.plugins ?? []).length > 0 && (
            <div>
              <h3 className="text-sm font-semibold text-card-foreground mb-2">Plugins ({wpSite.plugins.length})</h3>
              <div className="space-y-1">
                {wpSite.plugins.map((p: WPPlugin) => (
                  <div key={p.name} className="flex items-center justify-between rounded bg-background px-3 py-2">
                    <div className="flex items-center gap-2">
                      <span className={`h-1.5 w-1.5 rounded-full ${p.status === 'active' ? 'bg-emerald-400' : 'bg-slate-500'}`} />
                      <span className="text-xs text-card-foreground">{p.name}</span>
                      <span className="text-[10px] text-muted-foreground">v{p.version}</span>
                      {p.update && p.update !== 'none' && <span className="rounded bg-amber-500/15 px-1.5 py-0.5 text-[9px] text-amber-400">{p.update}</span>}
                    </div>
                    <div className="flex gap-1">
                      {p.update && p.update !== 'none' && <button onClick={() => doAction(`Update ${p.name}`, () => wpPluginAction(host, 'update', p.name))} disabled={!!actionLoading} className="rounded px-2 py-0.5 text-[10px] text-blue-400 hover:bg-blue-500/10 disabled:opacity-50">Update</button>}
                      {p.status === 'active'
                        ? <button onClick={() => doAction(`Deactivate ${p.name}`, () => wpPluginAction(host, 'deactivate', p.name))} disabled={!!actionLoading} className="rounded px-2 py-0.5 text-[10px] text-amber-400 hover:bg-amber-500/10 disabled:opacity-50">Deactivate</button>
                        : <button onClick={() => doAction(`Activate ${p.name}`, () => wpPluginAction(host, 'activate', p.name))} disabled={!!actionLoading} className="rounded px-2 py-0.5 text-[10px] text-emerald-400 hover:bg-emerald-500/10 disabled:opacity-50">Activate</button>
                      }
                    </div>
                  </div>
                ))}
              </div>
            </div>
          )}

          {/* Users + password change */}
          <div>
            <h3 className="text-sm font-semibold text-card-foreground mb-2">Users ({wpUsers.length})</h3>
            {wpUsersError ? (
              <div className="rounded-md border border-red-500/30 bg-red-500/10 px-3 py-2 text-xs text-red-300">
                Failed to load users: {wpUsersError}
              </div>
            ) : wpUsers.length === 0 ? (
              <p className="text-xs text-muted-foreground">No users found (requires wp-cli)</p>
            ) : (
              <div className="space-y-1">
                {wpUsers.map(u => (
                  <div key={u.id} className="rounded bg-background px-3 py-2">
                    <div className="flex items-center justify-between">
                      <div className="flex items-center gap-2">
                        <span className="text-xs font-medium text-card-foreground">{u.login}</span>
                        <span className="text-[10px] text-muted-foreground">{u.email}</span>
                        <span className={`rounded-full px-1.5 py-0.5 text-[9px] font-medium ${u.role === 'administrator' ? 'bg-red-500/15 text-red-400' : 'bg-blue-500/15 text-blue-400'}`}>{u.role}</span>
                      </div>
                      <button onClick={() => { setPwUser(pwUser === u.login ? '' : u.login); setNewPw(''); }} className="text-[10px] text-muted-foreground hover:text-foreground">Change Password</button>
                    </div>
                    {pwUser === u.login && (
                      <div className="flex gap-2 mt-2">
                        <input type="password" value={newPw} onChange={e => setNewPw(e.target.value)} placeholder="New password (min 8)"
                          className="flex-1 rounded border border-border bg-card px-2 py-1.5 text-sm text-foreground outline-none" />
                        <button onClick={() => doAction('Change password', async () => { await wpChangePassword(host, u.login, newPw); setPwUser(''); setNewPw(''); })}
                          disabled={!!actionLoading || newPw.length < 8} className="rounded bg-blue-600 px-3 py-1.5 text-xs text-white disabled:opacity-50">Save</button>
                      </div>
                    )}
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>
      )}

      {/* ═══ Analytics ═══ */}
      {tab === 'analytics' && (
        <div className="space-y-4">
          {analytics ? (
            <>
              <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
                <Stat label="Page Views (24h)" value={analytics.views_last_24h?.toLocaleString() ?? 0} />
                <Stat label="Page Views (7d)" value={analytics.views_last_7d?.toLocaleString() ?? 0} />
                <Stat label="Unique IPs" value={analytics.unique_ips?.toLocaleString() ?? 0} />
                <Stat label="Bandwidth" value={formatBytes(analytics.bytes_sent ?? 0)} />
              </div>
              {/* Top paths */}
              {analytics.top_paths && Object.keys(analytics.top_paths).length > 0 && (
                <div className="rounded-lg border border-border bg-card p-4">
                  <h3 className="text-sm font-semibold text-card-foreground mb-2">Top Pages</h3>
                  <div className="space-y-1">
                    {Object.entries(analytics.top_paths).sort(([,a],[,b]) => b - a).slice(0, 10).map(([path, count]) => (
                      <div key={path} className="flex justify-between rounded bg-background px-3 py-1.5">
                        <span className="text-xs font-mono text-card-foreground truncate max-w-[70%]">{path}</span>
                        <span className="text-xs text-muted-foreground">{count.toLocaleString()}</span>
                      </div>
                    ))}
                  </div>
                </div>
              )}
              {/* Top referrers */}
              {analytics.top_referrers && Object.keys(analytics.top_referrers).length > 0 && (
                <div className="rounded-lg border border-border bg-card p-4">
                  <h3 className="text-sm font-semibold text-card-foreground mb-2">Top Referrers</h3>
                  <div className="space-y-1">
                    {Object.entries(analytics.top_referrers).sort(([,a],[,b]) => b - a).slice(0, 10).map(([ref, count]) => (
                      <div key={ref} className="flex justify-between rounded bg-background px-3 py-1.5">
                        <span className="text-xs text-card-foreground truncate max-w-[70%]">{ref}</span>
                        <span className="text-xs text-muted-foreground">{count.toLocaleString()}</span>
                      </div>
                    ))}
                  </div>
                </div>
              )}
            </>
          ) : (
            <div className="text-center py-12 text-muted-foreground">
              <BarChart3 size={32} className="mx-auto mb-3 opacity-30" />
              <p className="text-sm">No analytics data yet</p>
            </div>
          )}
        </div>
      )}

      {/* Routes */}
      {tab === 'routes' && (
        <RoutesEditor
          key={JSON.stringify(detail.locations || [])}
          detail={detail}
          onSave={async (locs) => {
          setSaving(true);
          try {
            await updateDomain(host, {
              locations: locs,
            });
            setMsg({ ok: true, text: 'Routes saved. Reload applied.' });
            load();
          } catch (e) { setMsg({ ok: false, text: (e as Error).message }); }
          finally { setSaving(false); }
          }}
          saving={saving}
        />
      )}

      {/* ═══ Files ═══ */}
      {tab === 'files' && (
        <div className="rounded-lg border border-border bg-card p-5 text-center">
          <HardDrive size={32} className="mx-auto mb-3 text-muted-foreground opacity-30" />
          <p className="text-sm text-card-foreground mb-1">File Manager</p>
          <p className="text-xs text-muted-foreground mb-3">Disk: {diskUsage?.human ?? '—'} &middot; Root: {detail.root}</p>
          <Link to="/file-manager" className="inline-flex items-center gap-2 rounded-md bg-blue-600 px-4 py-2 text-sm font-medium text-white hover:bg-blue-700">
            <FileText size={14} /> Open File Manager
          </Link>
        </div>
      )}
    </div>
  );
}

function formatBytes(bytes: number): string {
  if (bytes === 0) return '0 B';
  const k = 1024;
  const sizes = ['B', 'KB', 'MB', 'GB', 'TB'];
  const i = Math.floor(Math.log(bytes) / Math.log(k));
  return parseFloat((bytes / Math.pow(k, i)).toFixed(1)) + ' ' + sizes[i];
}

/* Routes Editor */

interface RouteRow {
  match: string;
  type: 'proxy' | 'static' | 'redirect' | 'headers';
  target: string; // proxy_pass URL, root path, redirect URL, or cache_control
  stripPrefix: boolean;
  redirectCode: number;
  basicAuthEnabled: boolean;
  basicAuthRealm: string;
  basicAuthUsers: string;
  // Saved fields the form does not edit (response headers, per-path timeout
  // and rate limit, and the Cache-Control of a non-"headers" route). The server
  // replaces the whole locations list, so they are sent back on save. A disabled
  // basic_auth counts too: it exempts the path from the site's password.
  extra?: Pick<DomainLocationRule, 'headers' | 'request_timeout' | 'rate_limit' | 'cache_control' | 'basic_auth'>;
}

function RoutesEditor({ detail, onSave, saving }: {
  detail: DDType;
  onSave: (locations: DomainLocationRule[]) => Promise<void>;
  saving: boolean;
}) {
  const [routes, setRoutes] = useState<RouteRow[]>(() => {
    const locs = detail.locations || [];
    return locs.map((l) => {
      const type: RouteRow['type'] = l.proxy_pass ? 'proxy' : l.root ? 'static' : l.redirect ? 'redirect' : 'headers';
      const extra: NonNullable<RouteRow['extra']> = {};
      if (l.headers) extra.headers = l.headers;
      if (l.request_timeout) extra.request_timeout = l.request_timeout;
      if (l.rate_limit) extra.rate_limit = l.rate_limit;
      if (type !== 'headers' && l.cache_control) extra.cache_control = l.cache_control;
      if (l.basic_auth && !l.basic_auth.enabled) extra.basic_auth = l.basic_auth;
      return {
      match: l.match || '',
      type,
      target: l.proxy_pass || l.root || l.redirect || l.cache_control || '',
      stripPrefix: l.strip_prefix || false,
      redirectCode: l.redirect_code || 301,
      basicAuthEnabled: !!l.basic_auth?.enabled,
      basicAuthRealm: l.basic_auth?.realm || '',
      basicAuthUsers: Object.entries(l.basic_auth?.users || {}).map(([u, p]) => `${u}:${String(p)}`).join('\n'),
      extra,
      };
    });
  });
  const addRoute = () => setRoutes([...routes, {
    match: '/',
    type: 'proxy',
    target: '',
    stripPrefix: false,
    redirectCode: 301,
    basicAuthEnabled: false,
    basicAuthRealm: '',
    basicAuthUsers: '',
  }]);
  const removeRoute = (i: number) => setRoutes(routes.filter((_, j) => j !== i));
  const updateRoute = (i: number, patch: Partial<RouteRow>) => {
    setRoutes(routes.map((r, j) => j === i ? { ...r, ...patch } : r));
  };

  const handleSave = () => {
    // A location without a target can still protect or limit its path; only rows
    // that carry nothing are left out (F73052).
    const carriesSettings = (r: RouteRow) =>
      r.type === 'headers' && (r.basicAuthEnabled || Object.keys(r.extra ?? {}).length > 0);
    const locs = routes.filter(r => r.match && (r.target || carriesSettings(r))).map(r => {
      const loc: DomainLocationRule = { ...r.extra, match: r.match };
      if (r.type === 'proxy') { loc.proxy_pass = r.target; loc.strip_prefix = r.stripPrefix; }
      else if (r.type === 'static') { loc.root = r.target; }
      else if (r.type === 'redirect') { loc.redirect = r.target; loc.redirect_code = r.redirectCode; }
      else if (r.target) { loc.cache_control = r.target; }
      if (r.basicAuthEnabled) {
        const users = Object.fromEntries(
          r.basicAuthUsers
            .split('\n')
            .map(line => line.trim())
            .filter(Boolean)
            .map(line => {
              const idx = line.indexOf(':');
              if (idx <= 0) return ['', ''];
              const user = line.slice(0, idx).trim();
              const pass = line.slice(idx + 1).trim();
              return [user, pass];
            })
            .filter(([u, p]) => u && p),
        );
        loc.basic_auth = {
          enabled: true,
          realm: r.basicAuthRealm || undefined,
          users,
        };
      }
      return loc;
    });
    onSave(locs);
  };

  const typeColors: Record<string, string> = {
    proxy: 'text-orange-400 bg-orange-500/10 border-orange-500/30',
    static: 'text-green-400 bg-green-500/10 border-green-500/30',
    redirect: 'text-purple-400 bg-purple-500/10 border-purple-500/30',
    headers: 'text-blue-400 bg-blue-500/10 border-blue-500/30',
  };

  return (
    <div className="space-y-5">
      {/* Routes */}
      <div className="rounded-lg border border-border bg-card p-5">
        <div className="flex items-center justify-between mb-3">
          <div>
            <h3 className="text-sm font-semibold text-card-foreground">Sub-Path Routes</h3>
            <p className="text-xs text-muted-foreground mt-0.5">First match wins. Unmatched paths go to default handler.</p>
          </div>
          <button onClick={addRoute} className="flex items-center gap-1 rounded-md bg-blue-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-blue-700">
            <Plus size={12} /> Add Route
          </button>
        </div>

        {routes.length === 0 ? (
          <div className="rounded-lg border border-dashed border-border bg-background/50 p-6 text-center">
            <Server size={24} className="mx-auto mb-2 text-muted-foreground opacity-30" />
            <p className="text-xs text-muted-foreground">No routes. All paths use the domain's default handler.</p>
          </div>
        ) : (
          <div className="space-y-3">
            {routes.map((r, i) => (
              <div key={i} className={`rounded-lg border p-3 space-y-2 ${typeColors[r.type]}`}>
                <div className="flex items-center gap-2">
                  <span className="text-[10px] font-bold uppercase">{r.type}</span>
                  <div className="flex-1" />
                  <button onClick={() => removeRoute(i)} className="text-muted-foreground hover:text-red-400"><Trash2 size={12} /></button>
                </div>
                <div className="grid grid-cols-[1fr_100px_1fr] gap-2 items-center">
                  <input value={r.match} onChange={e => updateRoute(i, { match: e.target.value })} placeholder="/path/"
                    className="rounded-md border border-border bg-background px-2 py-1.5 text-xs font-mono text-foreground outline-none" />
                  <select value={r.type} onChange={e => updateRoute(i, { type: e.target.value as RouteRow['type'] })}
                    className="rounded-md border border-border bg-background px-2 py-1.5 text-xs text-foreground outline-none">
                    <option value="proxy">Proxy</option>
                    <option value="static">Static</option>
                    <option value="redirect">Redirect</option>
                    <option value="headers">Cache</option>
                  </select>
                  <input value={r.target} onChange={e => updateRoute(i, { target: e.target.value })}
                    placeholder={r.type === 'proxy' ? 'http://127.0.0.1:4000 or apps://my-app' : r.type === 'static' ? '/var/www/docs' : r.type === 'redirect' ? 'https://example.com/new' : 'public, max-age=3600'}
                    className="rounded-md border border-border bg-background px-2 py-1.5 text-xs font-mono text-foreground outline-none" />
                </div>
                {r.type === 'proxy' && (
                  <label className="flex items-center gap-1.5 text-[10px]">
                    <input type="checkbox" checked={r.stripPrefix} onChange={e => updateRoute(i, { stripPrefix: e.target.checked })} />
                    Strip prefix ({r.match}users → /users)
                  </label>
                )}
                {r.type === 'redirect' && (
                  <div className="flex items-center gap-2 text-[10px]">
                    Status:
                    {[301, 302, 307, 308].map(c => (
                      <button key={c} type="button" onClick={() => updateRoute(i, { redirectCode: c })}
                        className={`rounded px-1.5 py-0.5 ${r.redirectCode === c ? 'bg-purple-500/30 text-purple-300' : 'text-muted-foreground hover:text-foreground'}`}>
                        {c}
                      </button>
                    ))}
                  </div>
                )}

                <div className="rounded-md border border-border/60 bg-background/60 p-2 space-y-2">
                  <label className="flex items-center justify-between text-[10px] text-muted-foreground">
                    <span>Basic Auth (This Route)</span>
                    <input
                      type="checkbox"
                      checked={r.basicAuthEnabled}
                      onChange={e => updateRoute(i, { basicAuthEnabled: e.target.checked })}
                    />
                  </label>

                  {r.basicAuthEnabled && (
                    <div className="space-y-2">
                      <input
                        value={r.basicAuthRealm}
                        onChange={e => updateRoute(i, { basicAuthRealm: e.target.value })}
                        placeholder="Realm (optional)"
                        className="w-full rounded border border-border bg-background px-2 py-1.5 text-xs text-foreground outline-none"
                      />
                      <textarea
                        value={r.basicAuthUsers}
                        onChange={e => updateRoute(i, { basicAuthUsers: e.target.value })}
                        placeholder={'username1:password1\\nusername2:password2'}
                        rows={3}
                        className="w-full rounded border border-border bg-background px-2 py-1.5 text-xs font-mono text-foreground outline-none"
                      />
                      <p className="text-[10px] text-muted-foreground">Format: one `username:password` pair per line</p>
                    </div>
                  )}
                </div>
              </div>
            ))}
          </div>
        )}
      </div>

      {/* Save */}
      <div className="flex justify-end">
        <button onClick={handleSave} disabled={saving}
          className="flex items-center gap-1.5 rounded-md bg-blue-600 px-4 py-2 text-sm font-medium text-white hover:bg-blue-700 disabled:opacity-50">
          {saving ? <RefreshCw size={14} className="animate-spin" /> : <Save size={14} />}
          Save Routes
        </button>
      </div>
    </div>
  );
}
