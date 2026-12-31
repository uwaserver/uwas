import { useState, useCallback, useEffect } from 'react';
import { Link as RouterLink } from 'react-router';
import {
  Database, Trash2, Tag, CheckCircle, XCircle, RefreshCw,
  HardDrive, Zap, Clock, Globe, Shield,
} from 'lucide-react';
import {
  AreaChart, Area, XAxis, YAxis, Tooltip, ResponsiveContainer,
  PieChart, Pie, Cell,
} from 'recharts';
import { useStats } from '@/hooks/useStats';
import { usePolling } from '@/hooks/usePolling';
import { triggerPurge, purgeCacheForHost, fetchCacheStats as fetchCacheStatsAPI, type CacheStatsData } from '@/lib/api';
import Card from '@/components/Card';

function formatBytes(b: number): string {
  if (b >= 1 << 30) return `${(b / (1 << 30)).toFixed(1)} GB`;
  if (b >= 1 << 20) return `${(b / (1 << 20)).toFixed(1)} MB`;
  if (b >= 1 << 10) return `${(b / (1 << 10)).toFixed(1)} KB`;
  return `${b} B`;
}

const COLORS = ['#10b981', 'var(--color-muted-foreground)', '#f59e0b'];

export default function Cache() {
  const { history } = useStats(3000);
  const [cacheStats, setCacheStats] = useState<CacheStatsData | null>(null);
  const [tag, setTag] = useState('');
  const [purgeHost, setPurgeHost] = useState('');
  const [confirmAll, setConfirmAll] = useState(false);
  const [status, setStatus] = useState<{ ok: boolean; message: string } | null>(null);
  const [purging, setPurging] = useState(false);
  // Last stats request failure; cleared by the next success. Without it a
  // broken admin API looked like a server with the cache switched off.
  const [loadError, setLoadError] = useState('');
  const [purgeLog, setPurgeLog] = useState<{ time: string; action: string; ok: boolean }[]>([]);

  const fetchCacheStats = useCallback(async () => {
    try {
      const data = await fetchCacheStatsAPI();
      setCacheStats(data);
      setLoadError('');
    } catch (e) { setLoadError((e as Error).message || 'request failed'); }
  }, []);

  usePolling(fetchCacheStats, 5000);

  // Auto-dismiss success toast after 4s. Errors stick until next action.
  useEffect(() => {
    if (status?.ok) {
      const id = window.setTimeout(() => setStatus(s => s === status ? null : s), 4000);
      return () => window.clearTimeout(id);
    }
  }, [status]);

  const total = (cacheStats?.hits ?? 0) + (cacheStats?.misses ?? 0);
  const hitRate = total > 0 ? ((cacheStats!.hits / total) * 100).toFixed(1) : '0.0';

  const addPurgeLog = (action: string, ok: boolean) => {
    setPurgeLog(prev => [{ time: new Date().toLocaleTimeString(), action, ok }, ...prev].slice(0, 20));
  };

  const entryCount = (n: number) => `${n} ${n === 1 ? 'entry' : 'entries'}`;

  const handlePurgeTag = async () => {
    if (!tag.trim()) return;
    setPurging(true); setStatus(null);
    try {
      const res = await triggerPurge(tag.trim());
      setStatus({ ok: true, message: `Purged ${entryCount(res.count)} for tag "${tag.trim()}"` });
      addPurgeLog(`Purge tag: ${tag.trim()} (${entryCount(res.count)})`, true);
      setTag(''); fetchCacheStats();
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
      addPurgeLog(`Purge tag: ${tag.trim()} — FAILED`, false);
    } finally { setPurging(false); }
  };

  const handlePurgeDomain = async () => {
    if (!purgeHost) return;
    setPurging(true); setStatus(null);
    try {
      const res = await purgeCacheForHost(purgeHost);
      setStatus({
        ok: true,
        message: res.count > 0
          ? `Purged ${entryCount(res.count)} for ${purgeHost}`
          : `Nothing cached for ${purgeHost}`,
      });
      addPurgeLog(`Purge domain: ${purgeHost} (${entryCount(res.count)})`, true);
      setPurgeHost(''); fetchCacheStats();
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
      addPurgeLog(`Purge domain: ${purgeHost} — FAILED`, false);
    } finally { setPurging(false); }
  };

  const handlePurgeAll = async () => {
    setPurging(true); setStatus(null);
    try {
      await triggerPurge();
      setStatus({ ok: true, message: 'All cache entries purged' });
      addPurgeLog('Purge ALL', true); fetchCacheStats();
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
      addPurgeLog('Purge ALL — FAILED', false);
    } finally { setPurging(false); setConfirmAll(false); }
  };

  const pieData = [
    { name: 'Hits', value: cacheStats?.hits ?? 0 },
    { name: 'Misses', value: cacheStats?.misses ?? 0 },
    { name: 'Stale', value: cacheStats?.stales ?? 0 },
  ].filter(d => d.value > 0);

  const chartData = history.map(h => ({ time: h.time, hits: h.cacheHits }));

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-foreground">Cache</h1>
          <p className="text-sm text-muted-foreground">
            {cacheStats?.enabled
              ? `${cacheStats.entries} entries, ${formatBytes(cacheStats.used_bytes)} used`
              : cacheStats || !loadError ? 'Cache not enabled' : 'Cache stats unavailable'}
          </p>
        </div>
        <button onClick={fetchCacheStats} className="flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent">
          <RefreshCw size={14} /> Refresh
        </button>
      </div>

      {cacheStats && !cacheStats.enabled && (cacheStats.domains_with_cache?.length ?? 0) > 0 && (
        <div className="rounded-md border border-amber-500/30 bg-amber-500/10 px-4 py-3 text-sm text-amber-400">
          The global cache is off, so the cache setting of {cacheStats.domains_with_cache!.length === 1 ? 'this domain' : `these ${cacheStats.domains_with_cache!.length} domains`} has
          no effect: <span className="font-mono">{cacheStats.domains_with_cache!.join(', ')}</span>.
          Turn on Settings → Cache → Enabled and restart UWAS to start caching.
        </div>
      )}

      {loadError && (
        <div className="flex items-center justify-between gap-3 rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">
          <span>Could not load cache stats: {loadError}</span>
          <button onClick={fetchCacheStats} className="rounded-md border border-border bg-card px-3 py-1.5 text-sm text-card-foreground hover:bg-accent">Retry</button>
        </div>
      )}

      {/* Stats */}
      <div className="grid grid-cols-2 gap-4 lg:grid-cols-5">
        <Card icon={<Zap size={20} />} label="Hit Rate" value={`${hitRate}%`} />
        <Card icon={<CheckCircle size={20} />} label="Hits" value={(cacheStats?.hits ?? 0).toLocaleString()} />
        <Card icon={<XCircle size={20} />} label="Misses" value={(cacheStats?.misses ?? 0).toLocaleString()} />
        <Card icon={<Database size={20} />} label="Entries" value={(cacheStats?.entries ?? 0).toLocaleString()} />
        <Card icon={<HardDrive size={20} />} label="Memory" value={formatBytes(cacheStats?.used_bytes ?? 0)} />
      </div>

      {/* Charts */}
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <div className="rounded-lg border border-border bg-card p-5">
          <h2 className="mb-3 text-base font-semibold text-foreground">Cache hits over time</h2>
          <ResponsiveContainer width="100%" height={200}>
            <AreaChart data={chartData}>
              <XAxis dataKey="time" tick={{ fill: 'var(--color-muted-foreground)', fontSize: 12 }} />
              <YAxis tick={{ fill: 'var(--color-muted-foreground)', fontSize: 12 }} />
              <Tooltip contentStyle={{ backgroundColor: 'var(--color-card)', border: '1px solid var(--color-border)', borderRadius: 8 }} labelStyle={{ color: 'var(--color-muted-foreground)' }} />
              <Area type="monotone" dataKey="hits" stroke="#10b981" fill="#10b981" fillOpacity={0.15} />
            </AreaChart>
          </ResponsiveContainer>
        </div>
        <div className="rounded-lg border border-border bg-card p-5">
          <h2 className="mb-3 text-base font-semibold text-foreground">Distribution</h2>
          {pieData.length > 0 ? (
            <ResponsiveContainer width="100%" height={200}>
              <PieChart><Pie data={pieData} cx="50%" cy="50%" innerRadius={50} outerRadius={80} paddingAngle={3} dataKey="value" stroke="var(--color-card)">
                {pieData.map((_, i) => <Cell key={i} fill={COLORS[i % COLORS.length]} />)}
              </Pie><Tooltip contentStyle={{ backgroundColor: 'var(--color-card)', border: '1px solid var(--color-border)', borderRadius: 8 }} /></PieChart>
            </ResponsiveContainer>
          ) : (
            <div className="flex h-[200px] items-center justify-center text-sm text-muted-foreground">No cache data yet</div>
          )}
          <div className="mt-2 flex justify-center gap-4 text-xs">
            <span className="flex items-center gap-1"><span className="inline-block h-2.5 w-2.5 rounded-full bg-emerald-500" /> Hits</span>
            <span className="flex items-center gap-1"><span className="inline-block h-2.5 w-2.5 rounded-full bg-muted-foreground" /> Misses</span>
            <span className="flex items-center gap-1"><span className="inline-block h-2.5 w-2.5 rounded-full bg-amber-500" /> Stale</span>
          </div>
        </div>
      </div>

      {/* Per-domain */}
      {cacheStats?.domains && cacheStats.domains.length > 0 && (
        <div className="rounded-lg border border-border bg-card p-5">
          <h2 className="mb-3 flex items-center gap-2 text-base font-semibold text-foreground"><Globe size={14} /> Per-domain cache</h2>
          <div className="overflow-x-auto">
            <table className="w-full text-left text-sm">
              <thead><tr className="border-b border-border text-xs text-muted-foreground">
                <th className="pb-2 pr-4 font-medium">Domain</th><th className="pb-2 pr-4 font-medium">Status</th><th className="hidden pb-2 pr-4 font-medium md:table-cell">TTL</th><th className="hidden pb-2 pr-4 font-medium md:table-cell">Tags</th><th className="hidden pb-2 pr-4 font-medium md:table-cell">Rules</th><th className="pb-2 text-right font-medium">Actions</th>
              </tr></thead>
              <tbody>{(cacheStats.domains ?? []).map(d => (
                <tr key={d.host} className="border-b border-border/50 hover:bg-background/30">
                  <td className="py-2.5 pr-4 font-medium text-foreground">
                    <span className="break-all">{d.host}</span>
                    <p className="mt-1 wrap-anywhere font-sans text-xs text-muted-foreground md:hidden">{`TTL ${d.ttl > 0 ? `${d.ttl}s` : '—'}${d.tags?.length ? ` · ${d.tags.join(', ')}` : ''}${d.rules ? ` · ${d.rules.length} rules` : ''}`}</p>
                  </td>
                  <td className="py-2.5 pr-4">
                    <span className={`inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-xs ${d.enabled ? 'bg-emerald-500/15 text-emerald-400' : 'bg-muted text-muted-foreground'}`}>
                      {d.enabled ? <CheckCircle size={14} /> : <XCircle size={14} />}{d.enabled ? 'On' : 'Off'}
                    </span>
                  </td>
                  <td className="hidden py-2.5 pr-4 text-muted-foreground md:table-cell">{d.ttl > 0 ? `${d.ttl}s` : '—'}</td>
                  <td className="hidden py-2.5 pr-4 md:table-cell">{d.tags?.map(t => <span key={t} className="mr-1 rounded bg-blue-500/15 px-1.5 py-0.5 text-xs text-blue-400">{t}</span>) || <span className="text-muted-foreground">—</span>}</td>
                  <td className="hidden py-2.5 pr-4 text-muted-foreground md:table-cell">{d.rules ? (
                    <span title={d.rules.map(r => `${r.match} ${r.bypass ? '(bypass)' : `TTL:${r.ttl}s`}`).join('\n')}>{d.rules.length} rules</span>
                  ) : '—'}</td>
                  {/* Purge by host, not by the domain's first tag: every entry
                      now carries an implicit site: tag, so this works for
                      cache-enabled domains that were never tagged by hand. */}
                  <td className="py-2.5 text-right">{d.enabled && (
                    <button
                      onClick={async () => {
                        if (purging) return;
                        setPurging(true); setStatus(null);
                        try {
                          const res = await purgeCacheForHost(d.host);
                          setStatus({
                            ok: true,
                            message: res.count > 0
                              ? `Purged ${entryCount(res.count)} for ${d.host}`
                              : `Nothing cached for ${d.host}`,
                          });
                          addPurgeLog(`Purge domain: ${d.host} (${entryCount(res.count)})`, true);
                          fetchCacheStats();
                        } catch (e) {
                          setStatus({ ok: false, message: (e as Error).message });
                          addPurgeLog(`Purge domain: ${d.host} — FAILED`, false);
                        } finally { setPurging(false); }
                      }}
                      disabled={purging}
                      className="rounded-md px-2.5 py-1.5 text-xs font-medium text-red-400 hover:bg-red-500/10 disabled:opacity-50"
                    >
                      Purge
                    </button>
                  )}</td>
                </tr>
              ))}</tbody>
            </table>
          </div>
        </div>
      )}

      {/* Purge controls */}
      <div className="rounded-lg border border-border bg-card p-5">
        <h2 className="mb-4 flex items-center gap-2 text-base font-semibold text-foreground"><Shield size={16} className="text-muted-foreground" /> Purge controls</h2>
        {status && (
          <div className={`mb-4 flex items-center gap-2 rounded-md px-3 py-2 text-sm ${status.ok ? 'bg-emerald-500/10 text-emerald-400' : 'bg-red-500/10 text-red-400'}`}>
            {status.ok ? <CheckCircle size={14} /> : <XCircle size={14} />}{status.message}
          </div>
        )}
        <div className="mb-4">
          <label htmlFor="cache-purge-by-tag" className="mb-1.5 block text-xs font-medium text-muted-foreground">Purge by Cache Tag</label>
          <div className="flex gap-3">
            <div className="relative flex-1">
              <Tag size={14} className="absolute top-1/2 left-3 -translate-y-1/2 text-muted-foreground" />
              <input id="cache-purge-by-tag" type="text" value={tag} onChange={e => setTag(e.target.value)} placeholder='e.g., site:blog'
                className="w-full rounded-md border border-border bg-background py-2 pr-3 pl-9 text-sm text-foreground placeholder:text-muted-foreground outline-none focus:border-brand focus:ring-1 focus:ring-brand"
                onKeyDown={e => e.key === 'Enter' && handlePurgeTag()} />
            </div>
            <button onClick={handlePurgeTag} disabled={purging || !tag.trim()} className="rounded-md bg-primary px-3 py-2 text-sm font-medium text-primary-foreground hover:bg-primary-hover disabled:cursor-not-allowed disabled:opacity-50">Purge Tag</button>
          </div>
        </div>
        <div className="mb-4">
          <label htmlFor="cache-purge-by-domain" className="mb-1.5 block text-xs font-medium text-muted-foreground">Purge by Domain</label>
          <div className="flex gap-3">
            <select id="cache-purge-by-domain" value={purgeHost} onChange={e => setPurgeHost(e.target.value)} className="flex-1 rounded-md border border-border bg-background px-3 py-2 text-sm text-foreground outline-none focus:border-brand">
              <option value="">Select domain...</option>
              {cacheStats?.domains?.filter(d => d.enabled).map(d => <option key={d.host} value={d.host}>{d.host}</option>)}
            </select>
            <button onClick={handlePurgeDomain} disabled={purging || !purgeHost} className="rounded-md bg-primary px-3 py-2 text-sm font-medium text-primary-foreground hover:bg-primary-hover disabled:cursor-not-allowed disabled:opacity-50">Purge Domain</button>
          </div>
        </div>
        <div className="border-t border-border pt-4">
          {!confirmAll ? (
            <button onClick={() => setConfirmAll(true)} className="flex items-center gap-2 rounded-md px-3 py-2 text-sm font-medium text-red-400 hover:bg-red-500/10">
              <Trash2 size={14} /> Purge All Cache
            </button>
          ) : (
            <div className="flex flex-wrap items-center gap-3">
                            <span className="text-sm text-muted-foreground">Clear all {cacheStats?.entries ?? 0} entries?</span>
              <button onClick={handlePurgeAll} disabled={purging} className="rounded-md bg-red-600 px-4 py-2 text-sm font-medium text-white hover:bg-red-700 disabled:opacity-50">{purging ? 'Purging...' : 'Yes, Purge All'}</button>
              <button onClick={() => setConfirmAll(false)} className="rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent">Cancel</button>
            </div>
          )}
        </div>
      </div>

      {/* Purge history */}
      {purgeLog.length > 0 && (
        <div className="rounded-lg border border-border bg-card p-5">
          <h2 className="mb-3 flex items-center gap-2 text-base font-semibold text-foreground"><Clock size={14} /> Purge history</h2>
          <div className="space-y-1.5">
            {purgeLog.map((entry, i) => (
              <div key={i} className="flex items-center gap-3 text-xs">
                <span className="font-mono text-muted-foreground">{entry.time}</span>
                {entry.ok ? <CheckCircle size={14} className="text-emerald-400" /> : <XCircle size={14} className="text-red-400" />}
                <span className={entry.ok ? 'text-card-foreground' : 'text-red-400'}>{entry.action}</span>
              </div>
            ))}
          </div>
        </div>
      )}

      {/* Redis L3 Cache — backend support exists but is config-file-only.
          The previous form here was a stub: defaultValue inputs with no
          state, no onChange, no API calls, and "Test Connection" / "Save"
          buttons that did nothing. That was worse than no UI at all
          because users assumed they had configured Redis when nothing
          had happened. Show the truth instead. */}
      <div className="rounded-lg border border-border bg-card p-5">
        <h3 className="mb-2 flex items-center gap-2 text-base font-semibold text-card-foreground">
          <Database className="h-4 w-4 text-muted-foreground" />
          Redis L3 Cache
        </h3>
        <p className="text-sm text-muted-foreground mb-3">
          Optional third tier (after L1 memory and L2 disk) that lets multiple UWAS instances share a cache.
          This is currently configured via the YAML config file under <code className="rounded bg-background px-1.5 py-0.5 text-xs font-mono">global.cache.redis</code> — there is no dashboard form yet.
        </p>
        <pre className="rounded bg-background p-3 text-xs font-mono text-muted-foreground overflow-auto">{`global:
  cache:
    redis:
      enabled: true
      addr: localhost:6379
      password: ""        # optional
      db: 0
      prefix: uwas`}</pre>
        <p className="mt-3 text-xs text-muted-foreground">
          Edit the config file directly via the{' '}
          <RouterLink to="/config-editor" className="text-brand hover:underline">Config Editor</RouterLink>
          {' '}page, then restart UWAS to apply.
        </p>
      </div>
    </div>
  );
}
