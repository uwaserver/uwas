import { useState, useEffect, useCallback } from 'react';
import {
  Eye, Users, HardDrive, ChevronDown, ChevronRight, RefreshCw,
} from 'lucide-react';
import { Tooltip, ResponsiveContainer, BarChart, Bar, XAxis, YAxis } from 'recharts';
import { fetchAnalytics, fetchBandwidth, resetBandwidth, fetchFeatures, type DomainAnalytics, type BandwidthStatus, type FeatureStatus } from '@/lib/api';
import Card from '@/components/Card';
import FeatureBanner from '@/components/FeatureBanner';
import { usePolling } from '@/hooks/usePolling';
import { useConfirm } from '@/components/useConfirm';

function formatBytes(b: number): string {
  if (b >= 1 << 30) return `${(b / (1 << 30)).toFixed(1)} GB`;
  if (b >= 1 << 20) return `${(b / (1 << 20)).toFixed(1)} MB`;
  if (b >= 1 << 10) return `${(b / (1 << 10)).toFixed(1)} KB`;
  return `${b} B`;
}

const tooltipStyle = { backgroundColor: 'var(--color-card)', border: '1px solid var(--color-border)', borderRadius: 8 };

/** Names with their counts, longest bar first; every bar carries its number. */
function CountList({ title, rows, empty, barClass }: {
  title: string;
  rows: { name: string; count: number }[];
  empty: string;
  barClass?: (name: string) => string;
}) {
  const max = Math.max(1, ...rows.map(r => r.count));
  return (
    <div className="min-w-0">
      <h3 className="mb-3 text-sm font-semibold text-foreground">{title}</h3>
      <ul className="space-y-2">
        {rows.map(r => (
          <li key={r.name} className="text-xs">
            <div className="flex items-center justify-between gap-3">
              <span className="min-w-0 truncate font-mono text-card-foreground" title={r.name}>{r.name}</span>
              <span className="shrink-0 tabular-nums text-muted-foreground">{r.count.toLocaleString()}</span>
            </div>
            <div className="mt-1 h-1 overflow-hidden rounded-full bg-accent">
              <div className={`h-full rounded-full ${barClass?.(r.name) ?? 'bg-blue-500'}`} style={{ width: `${(r.count / max) * 100}%`, minWidth: 4 }} />
            </div>
          </li>
        ))}
        {rows.length === 0 && <li className="text-xs text-muted-foreground">{empty}</li>}
      </ul>
    </div>
  );
}

const statusBar = (code: string) =>
  code.startsWith('5') ? 'bg-red-500' : code.startsWith('4') ? 'bg-amber-500' : 'bg-blue-500';

const byCount = (counts: Record<string, number> | undefined, limit: number) =>
  Object.entries(counts || {})
    .map(([name, count]) => ({ name, count }))
    .sort((a, b) => b.count - a.count)
    .slice(0, limit);

function DomainRow({ d }: { d: DomainAnalytics }) {
  const [open, setOpen] = useState(false);

  const hourlyData = (d.hourly_views || []).map((v, i) => ({ hour: `${i}h`, views: v }));

  return (
    <>
      <tr className="cursor-pointer border-b border-border/50 tabular-nums text-card-foreground hover:bg-accent/30" onClick={() => setOpen(!open)}>
        <td className="px-5 py-3">
          <button type="button" aria-expanded={open} onClick={e => { e.stopPropagation(); setOpen(!open); }}
            className="flex items-center gap-2 text-left font-medium text-foreground">
            <span className="text-muted-foreground">{open ? <ChevronDown size={14} /> : <ChevronRight size={14} />}</span>
            {d.host}
          </button>
        </td>
        <td className="px-5 py-3 text-right">{(d.page_views ?? 0).toLocaleString()}</td>
        <td className="hidden px-5 py-3 text-right sm:table-cell">{(d.unique_ips ?? 0).toLocaleString()}</td>
        <td className="px-5 py-3 text-right">{formatBytes(d.bytes_sent ?? 0)}</td>
        <td className="hidden px-5 py-3 text-right sm:table-cell">{(d.views_last_hour ?? 0).toLocaleString()}</td>
      </tr>
      {open && (
        <tr className="border-b border-border/50 bg-background/40">
          <td colSpan={5} className="px-5 py-4">
            {/* The two columns a phone has no room for */}
            <p className="mb-4 text-xs text-muted-foreground sm:hidden">
              {(d.unique_ips ?? 0).toLocaleString()} unique IPs, {(d.views_last_hour ?? 0).toLocaleString()} views in the last hour
            </p>
            <div className="mb-6">
              <h3 className="mb-3 text-sm font-semibold text-foreground">Hourly Traffic (24h)</h3>
              <ResponsiveContainer width="100%" height={160}>
                <BarChart data={hourlyData}>
                  <XAxis dataKey="hour" tick={{ fill: 'var(--color-muted-foreground)', fontSize: 12 }} tickLine={false} axisLine={false} interval={3} />
                  <YAxis tick={{ fill: 'var(--color-muted-foreground)', fontSize: 12 }} tickLine={false} axisLine={false} width={40} allowDecimals={false} />
                  <Tooltip contentStyle={tooltipStyle} cursor={{ fill: 'var(--color-accent)' }} />
                  <Bar dataKey="views" fill="#3b82f6" radius={[4, 4, 0, 0]} maxBarSize={24} isAnimationActive={false} />
                </BarChart>
              </ResponsiveContainer>
            </div>
            <div className="grid grid-cols-1 gap-6 sm:grid-cols-2 xl:grid-cols-4">
              <CountList title="Top Paths" rows={byCount(d.top_paths, 10)} empty="No data" />
              <CountList title="Status Codes" rows={byCount(d.status_codes, 10)} empty="No data" barClass={statusBar} />
              <CountList title="Top Referrers" rows={byCount(d.top_referrers, 10)} empty="No referrer data" />
              <CountList title="Browsers / User Agents" rows={byCount(d.user_agents, 10)} empty="No user agent data" />
            </div>
          </td>
        </tr>
      )}
    </>
  );
}

export default function Analytics() {
  const { confirmAction } = useConfirm();
  const [domains, setDomains] = useState<DomainAnalytics[]>([]);
  const [bwData, setBwData] = useState<BandwidthStatus[]>([]);
  const [error, setError] = useState('');
  const [status, setStatus] = useState('');
  const [resetting, setResetting] = useState('');
  const [bwFeature, setBwFeature] = useState<FeatureStatus | null>(null);

  // Analytics + bandwidth are independent endpoints; if analytics fails
  // we still want bandwidth to load (and vice versa). Previously
  // fetchBandwidth lived inside fetchAnalytics().then() so an analytics
  // error blanked the bandwidth section as collateral damage.
  const load = useCallback(async () => {
    const [aRes, bRes] = await Promise.allSettled([fetchAnalytics(), fetchBandwidth()]);
    if (aRes.status === 'fulfilled') {
      setDomains(aRes.value || []);
      setError('');
    } else {
      setError((aRes.reason as Error).message);
    }
    if (bRes.status === 'fulfilled') {
      setBwData(bRes.value ?? []);
    }
    // Bandwidth failure is silent — it's an optional feature and the
    // FeatureBanner already explains when it's disabled.
  }, []);

  // Auto-dismiss success status after 3s.
  useEffect(() => {
    if (!status) return;
    const id = window.setTimeout(() => setStatus(s => s === status ? '' : s), 3000);
    return () => window.clearTimeout(id);
  }, [status]);

  useEffect(() => {
    fetchFeatures().then(f => setBwFeature(f.bandwidth ?? null)).catch(() => {});
  }, []);
  usePolling(load, 5000);

  const totalViews = domains.reduce((s, d) => s + (d.page_views ?? 0), 0);
  const totalUniqueIPs = domains.reduce((s, d) => s + (d.unique_ips ?? 0), 0);
  const totalBandwidth = domains.reduce((s, d) => s + (d.bytes_sent ?? 0), 0);
  const totalLastHour = domains.reduce((s, d) => s + (d.views_last_hour ?? 0), 0);

  return (
    <div className="space-y-6">
      <FeatureBanner feature="bandwidth" status={bwFeature} label="Bandwidth manager" />
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-foreground">Analytics</h1>
          <p className="text-sm text-muted-foreground">Real-time traffic analytics ({domains.length} domains)</p>
        </div>
        <button onClick={load} className="flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent">
          <RefreshCw size={14} /> Refresh
        </button>
      </div>

      {error && <div className="rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">{error}</div>}
      {status && <div className="rounded-md bg-emerald-500/10 px-4 py-3 text-sm text-emerald-400">{status}</div>}

      <div className="grid grid-cols-2 gap-4 lg:grid-cols-4">
        <Card icon={<Eye size={20} />} label="Total Page Views" value={totalViews.toLocaleString()} />
        <Card icon={<Users size={20} />} label="Unique Visitors" value={totalUniqueIPs.toLocaleString()} />
        <Card icon={<HardDrive size={20} />} label="Bandwidth" value={formatBytes(totalBandwidth)} />
        <Card icon={<Eye size={20} />} label="Last Hour" value={totalLastHour.toLocaleString()} />
      </div>

      <div className="rounded-lg border border-border bg-card">
        <div className="border-b border-border px-5 py-4">
          <h2 className="text-base font-semibold text-foreground">Per-Domain Statistics ({domains.length})</h2>
        </div>
        <div className="overflow-x-auto">
          <table className="w-full text-left text-sm">
            <thead><tr className="border-b border-border text-xs text-muted-foreground">
              <th className="px-5 py-3 font-medium">Host</th>
              <th className="px-5 py-3 text-right font-medium">Page Views</th>
              <th className="hidden px-5 py-3 text-right font-medium sm:table-cell">Unique IPs</th>
              <th className="px-5 py-3 text-right font-medium">Bandwidth</th>
              <th className="hidden px-5 py-3 text-right font-medium sm:table-cell">Last Hour</th>
            </tr></thead>
            <tbody>
              {domains.map(d => <DomainRow key={d.host} d={d} />)}
              {domains.length === 0 && !error && (
                <tr><td colSpan={5} className="px-5 py-8 text-center text-muted-foreground">No analytics data yet</td></tr>
              )}
            </tbody>
          </table>
        </div>
      </div>

      {/* Bandwidth Limits */}
      {bwData.length > 0 && (
        <div className="rounded-lg border border-border bg-card">
          <div className="border-b border-border px-5 py-4">
            <h2 className="text-base font-semibold text-foreground flex items-center gap-2">
              <HardDrive size={16} className="text-muted-foreground" /> Bandwidth Usage
            </h2>
          </div>
          <div className="overflow-x-auto">
            <table className="w-full text-left text-sm">
              <thead>
                <tr className="border-b border-border text-xs text-muted-foreground">
                  <th className="px-5 py-3 font-medium">Domain</th>
                  <th className="px-5 py-3 font-medium">Monthly</th>
                  <th className="hidden px-5 py-3 font-medium md:table-cell">Daily</th>
                  <th className="px-5 py-3 font-medium">Status</th>
                  <th className="px-5 py-3 text-right font-medium">Actions</th>
                </tr>
              </thead>
              <tbody>
                {bwData.map(bw => (
                  <tr key={bw.host} className="border-b border-border/50 hover:bg-accent/30">
                    <td className="break-all px-5 py-3 font-medium text-foreground">{bw.host}</td>
                    <td className="px-5 py-3">
                      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                                                <div className="h-1.5 w-20 rounded-full bg-accent overflow-hidden">
                          <div className={`h-full rounded-full ${bw.monthly_pct > 90 ? 'bg-red-500' : bw.monthly_pct > 70 ? 'bg-amber-500' : 'bg-blue-500'}`}
                            style={{ width: `${Math.min(bw.monthly_pct, 100)}%` }} />
                        </div>
                        <span className="text-xs text-muted-foreground">
                          {formatBytes(bw.monthly_bytes)}{bw.monthly_limit > 0 ? ` / ${formatBytes(bw.monthly_limit)}` : ''}
                        </span>
                      </div>
                    </td>
                    <td className="hidden px-5 py-3 md:table-cell">
                                            <span className="text-xs text-muted-foreground">
                                              {formatBytes(bw.daily_bytes)}{bw.daily_limit > 0 ? ` / ${formatBytes(bw.daily_limit)}` : ''}
                      </span>
                    </td>
                    <td className="px-5 py-3">
                      {bw.blocked ? (
                        <span className="rounded bg-red-500/10 px-2 py-0.5 text-xs font-medium text-red-400">Blocked</span>
                      ) : bw.throttled ? (
                        <span className="whitespace-nowrap rounded bg-amber-500/10 px-2 py-0.5 text-xs font-medium text-amber-400">Over 80%</span>
                      ) : (
                        <span className="rounded bg-accent px-2 py-0.5 text-xs font-medium text-card-foreground">OK</span>
                      )}
                    </td>
                    <td className="px-5 py-3 text-right">
                      <button disabled={!!resetting} onClick={async () => {
                        const ok = await confirmAction({
                          title: `Reset bandwidth counters for ${bw.host}?`,
                          message: 'This clears the daily and monthly usage totals. Useful for testing limits or after a billing period reset.',
                          confirmLabel: 'Reset counters',
                          variant: 'warning',
                        });
                        if (!ok) {
                          return;
                        }
                        setResetting(bw.host);
                        setError('');
                        try {
                          await resetBandwidth(bw.host);
                          setStatus(`Bandwidth counters reset for ${bw.host}`);
                          load();
                        } catch (e) {
                          setError((e as Error).message);
                        } finally {
                          setResetting('');
                        }
                      }} className="rounded-md bg-accent/50 px-2.5 py-1.5 text-xs font-medium text-card-foreground hover:bg-accent disabled:opacity-50">
                        {resetting === bw.host ? <RefreshCw size={14} className="animate-spin inline" /> : null} Reset
                      </button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      )}
    </div>
  );
}
