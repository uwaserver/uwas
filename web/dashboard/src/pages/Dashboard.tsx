import { useState, useEffect, useCallback, type ReactNode } from 'react';
import { HealthStatus } from '@/components/HealthStatus';
import { Link as RouterLink, useNavigate } from 'react-router';
import {
  Activity, Zap, HardDrive, Clock, CheckCircle, AlertTriangle,
  Shield, Globe, Lock, Cpu, ShieldAlert,
  MemoryStick, Server,
} from 'lucide-react';
import {
  LineChart, Line, XAxis, YAxis, CartesianGrid, Tooltip,
  ResponsiveContainer, Legend,
} from 'recharts';
import { useStats } from '@/hooks/useStats';
import {
  fetchDomains, fetchCerts, fetchSecurityStats, fetchPHP,
  fetchSystem, fetchDomainHealth,
  type DomainData, type CertInfo, type SecurityStats, type PHPInstall,
  type DomainHealth, type SystemInfo,
} from '@/lib/api';
import Card from '@/components/Card';
import { usePolling } from '@/hooks/usePolling';

const axisProps = {
  stroke: 'var(--color-border)',
  tick: { fill: 'var(--color-muted-foreground)', fontSize: 11 },
  tickLine: false,
  axisLine: false,
};
const tooltipProps = {
  contentStyle: {
    backgroundColor: 'var(--color-card)', border: '1px solid var(--color-border)',
    borderRadius: '0.375rem', color: 'var(--color-foreground)', fontSize: '0.8125rem',
  },
  itemStyle: { color: 'var(--color-foreground)' },
  labelStyle: { color: 'var(--color-muted-foreground)' },
};

const ms = (v: number | undefined) => (v != null ? `${v.toFixed(1)}ms` : '--');
const gb = (bytes: number) => `${(bytes / 1024 ** 3).toFixed(1)} GB`;

/** A resource with how full it is. The colour changes where the stats bar's does. */
function Meter({ icon, label, value, sub, used, total }: {
  icon: ReactNode; label: string; value: string; sub?: string; used?: number; total?: number;
}) {
  const pct = used != null && total ? Math.round((used / total) * 100) : null;
  return (
    <div className="min-w-0 rounded-lg border border-border bg-card p-4">
      <div className="flex items-center gap-2 text-muted-foreground">
        <p className="flex-1 text-sm">{label}</p>
        {pct !== null && <span className="text-sm font-medium tabular-nums text-foreground">{pct}%</span>}
        <span className="shrink-0">{icon}</span>
      </div>
      <p className="mt-2 text-xl font-semibold tracking-tight text-foreground">{value}</p>
      <div className="mt-3 h-1.5 overflow-hidden rounded-full bg-accent">
        <div
          className={`h-full rounded-full transition-[width] duration-500 ${pct !== null && pct > 80 ? 'bg-red-500' : pct !== null && pct > 60 ? 'bg-amber-500' : 'bg-blue-600'}`}
          style={{ width: `${Math.min(pct ?? 0, 100)}%` }}
        />
      </div>
      {sub && <p className="mt-2 text-xs text-muted-foreground">{sub}</p>}
    </div>
  );
}

export default function Dashboard() {
  const navigate = useNavigate();
  const { stats, health, history } = useStats(3000);
  const [domains, setDomains] = useState<DomainData[]>([]);
  const [certs, setCerts] = useState<CertInfo[]>([]);
  const [security, setSecurity] = useState<SecurityStats | null>(null);
  const [php, setPhp] = useState<PHPInstall[]>([]);
  const [sysInfo, setSysInfo] = useState<SystemInfo | null>(null);
  const [domainHealth, setDomainHealth] = useState<DomainHealth[]>([]);
  // Tracks whether the initial fetchDomains() has resolved. Without this, the
  // first-run wizard flashes on mount because `domains.length === 0` is true
  // before the API responds — and worse, the wizard would also appear if the
  // API fails entirely, hiding the real error from the user.
  const [domainsLoaded, setDomainsLoaded] = useState(false);
  // A failed domain list request is not "no domains": keep the wizard hidden
  // and say what went wrong.
  const [domainsError, setDomainsError] = useState('');
  const loadDomains = useCallback(() => {
    fetchDomains()
      .then(d => { setDomains(d ?? []); setDomainsError(''); })
      .catch(e => setDomainsError((e as Error).message || 'request failed'))
      .finally(() => setDomainsLoaded(true));
  }, []);
  useEffect(() => {
    loadDomains();
    fetchCerts().then(c => setCerts(c ?? [])).catch(() => {});
    fetchSecurityStats().then(setSecurity).catch(() => {});
    fetchPHP().then(p => setPhp(p ?? [])).catch(() => {});
  }, [loadDomains]);

  usePolling(() => {
    fetchSystem().then(setSysInfo).catch(() => {});
  }, 10_000);

  // Domain health polled every 30s; refreshes the status dot in the table.
  usePolling(() => {
    fetchDomainHealth().then(h => setDomainHealth(h ?? [])).catch(() => {});
  }, 30_000);

  const hitRate =
    stats && stats.cache_hits + stats.cache_misses > 0
      ? ((stats.cache_hits / (stats.cache_hits + stats.cache_misses)) * 100).toFixed(1)
      : '0';

  const activeCerts = certs.filter(c => c.status === 'active').length;
  const pendingCerts = certs.filter(c => c.status === 'pending').length;
  const phpRunning = php.filter(p => p.running).length;

  const load = sysInfo?.load_1m ? parseFloat(sysInfo.load_1m) : undefined;
  const ramUsed = sysInfo?.ram_total_bytes && sysInfo.ram_available_bytes != null
    ? sysInfo.ram_total_bytes - sysInfo.ram_available_bytes : undefined;
  const diskUsed = sysInfo?.disk_total_bytes && sysInfo.disk_free_bytes != null // 0 is a full disk
    ? sysInfo.disk_total_bytes - sysInfo.disk_free_bytes : undefined;

  // The counters only ever grow, so their own curve says nothing about the
  // traffic. A restart sets them back to 0: count from there.
  const traffic = history.slice(1).map((h, i) => ({
    time: h.time,
    requests: h.requests >= history[i].requests ? h.requests - history[i].requests : h.requests,
    cacheHits: h.cacheHits >= history[i].cacheHits ? h.cacheHits - history[i].cacheHits : h.cacheHits,
  }));

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-foreground">Dashboard</h1>
          <p className="text-sm text-muted-foreground">UWAS server overview</p>
        </div>
        {health && (
          <div className={`flex items-center gap-2 rounded-full px-3 py-1.5 text-sm font-medium ${
            health.status === 'ok' ? 'bg-emerald-500/15 text-emerald-400' : 'bg-amber-500/15 text-amber-400'
          }`}>
            {health.status === 'ok' ? <CheckCircle size={16} /> : <AlertTriangle size={16} />}
            {health.status === 'ok' ? 'Healthy' : health.status}
            {health.uptime && <span className="text-xs font-normal">({health.uptime})</span>}
          </div>
        )}
      </div>

      {/* Quick stats row */}
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 xl:grid-cols-6">
        <Card icon={<Globe size={18} />} label="Domains" value={domainsError && domains.length === 0 ? '--' : String(domains.length)} />
        <Card icon={<Activity size={18} />} label="Requests" value={stats?.requests_total.toLocaleString() ?? '--'} />
        <Card icon={<Zap size={18} />} label="Cache Hit" value={`${hitRate}%`} />
        <Card icon={<HardDrive size={18} />} label="Connections" value={stats?.active_conns.toLocaleString() ?? '--'} />
        <Card icon={<Shield size={18} />} label="Blocked" value={security?.total_blocked.toLocaleString() ?? '0'} />
        <Card icon={<Clock size={18} />} label="Uptime" value={stats?.uptime ?? '--'} />
      </div>

      {/* First-run setup wizard — shown only after we confirm the server has
          no domains. domainsLoaded gates this so the wizard does NOT flash
          during initial load and does NOT appear if the API call fails. */}
      {domainsError && (
        <div className="flex items-center justify-between gap-3 rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">
          <span>Could not load domains: {domainsError}</span>
          <button onClick={loadDomains} className="rounded-md border border-border bg-card px-3 py-1.5 text-sm text-card-foreground hover:bg-accent">Retry</button>
        </div>
      )}

      {domainsLoaded && !domainsError && domains.length === 0 && (
        <div className="rounded-lg border border-border bg-card p-5">
          <h2 className="text-base font-semibold text-foreground">Welcome to UWAS</h2>
          <p className="mt-1 text-sm text-muted-foreground">Three steps to your first site.</p>
          <div className="mt-4 grid grid-cols-1 gap-3 sm:grid-cols-3">
            {([
              ['/domains', <Globe size={16} key="i" />, '1. Add a domain', "Point the domain's DNS A record to this server, then add it here."],
              ['/certificates', <Lock size={16} key="i" />, '2. SSL certificate', "Issued by Let's Encrypt on its own for domains with SSL set to auto."],
              ['/php', <Server size={16} key="i" />, '3. Install PHP', 'Needed for WordPress, Laravel and other PHP apps.'],
            ] as const).map(([to, icon, title, text]) => (
              <RouterLink key={to} to={to} className="rounded-lg border border-border bg-background p-4 transition hover:border-blue-500/50">
                <span className="flex items-center gap-2 text-sm font-medium text-foreground"><span className="text-muted-foreground">{icon}</span>{title}</span>
                <span className="mt-1 block text-xs text-muted-foreground">{text}</span>
              </RouterLink>
            ))}
          </div>
          <div className="mt-4">
            <RouterLink to="/migrate" className="text-sm text-blue-400 hover:underline">
              Moving from cPanel? Use the cPanel import
            </RouterLink>
          </div>
        </div>
      )}

      {/* Traffic: two measures with different units, so two plots (one y axis each) */}
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-3">
        <section className="min-w-0 rounded-lg border border-border bg-card p-5 lg:col-span-2">
          <h2 className="text-sm font-semibold text-card-foreground">Requests Over Time</h2>
          <p className="mb-4 text-xs text-muted-foreground">New since the previous update</p>
          <div className="h-56">
            <ResponsiveContainer width="100%" height="100%">
              <LineChart data={traffic} margin={{ top: 4, right: 8, bottom: 0, left: -16 }}>
                <CartesianGrid vertical={false} stroke="var(--color-border)" />
                <XAxis dataKey="time" {...axisProps} minTickGap={48} />
                <YAxis {...axisProps} allowDecimals={false} />
                <Tooltip {...tooltipProps} />
                <Legend iconType="plainline" formatter={v => <span className="text-xs text-muted-foreground">{v}</span>} />
                <Line type="linear" dataKey="requests" name="Requests" stroke="var(--color-chart-1)" strokeWidth={2} dot={false} isAnimationActive={false} />
                <Line type="linear" dataKey="cacheHits" name="Cache Hits" stroke="var(--color-chart-2)" strokeWidth={2} dot={false} isAnimationActive={false} />
              </LineChart>
            </ResponsiveContainer>
          </div>
        </section>

        <section className="flex min-w-0 flex-col rounded-lg border border-border bg-card p-5">
          <h2 className="text-sm font-semibold text-card-foreground">Response Time</h2>
          <p className="mb-4 text-xs text-muted-foreground">p95 in milliseconds</p>
          <div className="h-24">
            <ResponsiveContainer width="100%" height="100%">
              <LineChart data={history} margin={{ top: 4, right: 8, bottom: 8, left: -16 }}>
                <CartesianGrid vertical={false} stroke="var(--color-border)" />
                <XAxis dataKey="time" hide />
                <YAxis {...axisProps} tickCount={3} />
                <Tooltip {...tooltipProps} />
                <Line type="linear" dataKey="p95" name="p95 (ms)" stroke="var(--color-chart-1)" strokeWidth={2} dot={false} isAnimationActive={false} />
              </LineChart>
            </ResponsiveContainer>
          </div>
          <dl className="mt-auto space-y-1.5 pt-4 text-sm">
            {([
              ['p50', ms(stats?.latency_p50_ms)],
              ['p95', ms(stats?.latency_p95_ms)],
              ['p99', ms(stats?.latency_p99_ms)],
              ['Max', ms(stats?.latency_max_ms)],
              ['Slow', stats?.slow_requests?.toLocaleString() ?? '--'],
            ] as const).map(([name, value]) => (
              <div key={name} className="flex justify-between gap-3">
                <dt className="text-muted-foreground" title={name === 'Slow' ? 'Slow requests' : undefined}>{name}</dt>
                <dd className="font-medium tabular-nums text-card-foreground">{value}</dd>
              </div>
            ))}
          </dl>
        </section>
      </div>

      {/* Server resources */}
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-4">
        <Meter icon={<Cpu size={16} />} label="CPU Load" used={load} total={sysInfo?.cpus}
          value={sysInfo?.load_1m ?? '--'}
          sub={sysInfo ? `${sysInfo.cpus} cores${sysInfo.load_1m ? ` · ${sysInfo.load_5m} / ${sysInfo.load_15m} (5m / 15m)` : ''}` : undefined} />
        <Meter icon={<MemoryStick size={16} />} label="RAM" used={ramUsed} total={sysInfo?.ram_total_bytes}
          value={ramUsed != null ? `${gb(ramUsed)} used` : sysInfo?.ram_total_human || '--'}
          sub={sysInfo?.ram_available_human ? `${sysInfo.ram_available_human} available of ${sysInfo.ram_total_human}` : undefined} />
        <Meter icon={<HardDrive size={16} />} label="Disk" used={diskUsed} total={sysInfo?.disk_total_bytes}
          value={diskUsed != null ? `${gb(diskUsed)} used` : sysInfo?.disk_total_human || '--'}
          sub={sysInfo?.disk_free_human ? `${sysInfo.disk_free_human} free of ${sysInfo.disk_total_human}` : undefined} />
        <Card icon={<Server size={16} />} label="UWAS" value={sysInfo?.version || '--'}
          sub={sysInfo ? [
            sysInfo.os_name,
            sysInfo.container && sysInfo.container !== 'none' ? sysInfo.container : '',
            sysInfo.container && sysInfo.container !== 'none' && sysInfo.non_root ? 'non-root' : '',
          ].filter(Boolean).join(' · ') : undefined} />
      </div>

      {/* Status panels */}
      <div className="grid grid-cols-1 gap-4 md:grid-cols-3">
        {/* SSL Status */}
        <div className="rounded-lg border border-border bg-card p-5">
          <div className="mb-3 flex items-center gap-2 text-sm font-semibold text-foreground">
            <Lock size={16} className="text-muted-foreground" /> SSL certificates
          </div>
          <div className="space-y-2">
            <div className="flex justify-between text-sm">
              <span className="text-muted-foreground">Active</span>
              <span className="font-medium text-foreground">{activeCerts}</span>
            </div>
            <div className="flex justify-between text-sm">
              <span className="text-muted-foreground">Pending</span>
              <span className="font-medium text-foreground">{pendingCerts}</span>
            </div>
            <div className="flex justify-between text-sm">
              <span className="text-muted-foreground">Total hostnames</span>
              <span className="font-medium text-foreground">{certs.length}</span>
            </div>
          </div>
        </div>

        {/* PHP Status */}
        <div className="rounded-lg border border-border bg-card p-5">
          <div className="mb-3 flex items-center gap-2 text-sm font-semibold text-foreground">
            <Cpu size={16} className="text-muted-foreground" /> PHP engines
          </div>
          <div className="space-y-2">
            <div className="flex justify-between text-sm">
              <span className="text-muted-foreground">Detected</span>
              <span className="font-medium text-foreground">{php.length}</span>
            </div>
            <div className="flex justify-between text-sm">
              <span className="text-muted-foreground">Running</span>
              <span className="font-medium text-foreground">{phpRunning}</span>
            </div>
            {php.length > 0 && (
              <p className="text-xs text-muted-foreground mt-1">
                {php.map(p => `${p.version} (${p.sapi === 'cgi-fcgi' ? 'CGI' : 'FPM'})`).join(', ')}
              </p>
            )}
            {php.length === 0 && (
              <p className="mt-1 text-xs text-amber-400">No PHP found. Install it on the PHP page.</p>
            )}
          </div>
        </div>

        {/* Security */}
        <div className="rounded-lg border border-border bg-card p-5">
          <div className="mb-3 flex items-center gap-2 text-sm font-semibold text-foreground">
            <ShieldAlert size={16} className="text-muted-foreground" /> Security
          </div>
          {security ? (
            <div className="space-y-2">
              <div className="flex justify-between text-sm">
                <span className="text-muted-foreground">WAF blocks</span>
                <span className="font-medium text-foreground">{security.waf_blocked}</span>
              </div>
              <div className="flex justify-between text-sm">
                <span className="text-muted-foreground">Bot blocks</span>
                <span className="font-medium text-foreground">{security.bot_blocked}</span>
              </div>
              <div className="flex justify-between text-sm">
                <span className="text-muted-foreground">Rate limited</span>
                <span className="font-medium text-foreground">{security.rate_blocked}</span>
              </div>
            </div>
          ) : (
            <p className="text-xs text-muted-foreground">Loading...</p>
          )}
        </div>
      </div>

      {/* Domains table */}
      <div className="rounded-lg border border-border bg-card">
        <div className="border-b border-border px-5 py-4">
          <h2 className="text-base font-semibold text-foreground">Domains ({domains.length})</h2>
        </div>
        <div className="overflow-x-auto">
          <table className="w-full text-left text-sm">
            <thead>
              <tr className="border-b border-border text-xs text-muted-foreground">
                <th className="px-5 py-3 font-medium">Host</th>
                <th className="hidden px-5 py-3 font-medium sm:table-cell">Type</th>
                <th className="hidden px-5 py-3 font-medium sm:table-cell">SSL</th>
                <th className="px-5 py-3 font-medium">Status</th>
                <th className="hidden px-5 py-3 font-medium lg:table-cell">IP</th>
              </tr>
            </thead>
            <tbody>
              {domains.map(d => (
                <tr
                  key={d.host}
                  onClick={() => navigate(`/domains/${encodeURIComponent(d.host)}`)}
                  className="cursor-pointer border-b border-border/50 text-card-foreground transition hover:bg-accent/30"
                  title={`Open ${d.host}`}
                >
                  <td className="px-5 py-3">
                    <RouterLink to={`/domains/${encodeURIComponent(d.host)}`} onClick={e => e.stopPropagation()} className="break-all font-medium text-blue-400 hover:underline">{d.host}</RouterLink>
                  </td>
                  <td className="hidden px-5 py-3 sm:table-cell"><span className="rounded-full bg-muted px-2.5 py-0.5 text-xs font-medium text-muted-foreground">{d.type}</span></td>
                  <td className="hidden px-5 py-3 sm:table-cell"><span className="rounded-full bg-muted px-2.5 py-0.5 text-xs font-medium text-muted-foreground">{d.ssl}</span></td>
                  <td className="px-5 py-3">
                    {(() => {
                      const h = domainHealth.find(dh => dh.host === d.host);
                      if (!h) return <span className="text-xs text-muted-foreground">--</span>;
                      return <HealthStatus health={h} />;
                    })()}
                  </td>
                  <td className="hidden px-5 py-3 font-mono text-xs text-muted-foreground lg:table-cell">{d.ip || 'shared'}</td>
                </tr>
              ))}
              {domains.length === 0 && (
                <tr><td colSpan={5} className="px-5 py-8 text-center text-muted-foreground">No domains configured</td></tr>
              )}
            </tbody>
          </table>
        </div>
      </div>
    </div>
  );
}
