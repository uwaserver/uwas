import { useState, useEffect, useCallback } from 'react';
import { ArrowRight, ShieldAlert, ShieldOff, ShieldCheck, X, RefreshCw } from 'lucide-react';
import {
  fetchUnknownDomains, blockUnknownDomain, unblockUnknownDomain, dismissUnknownDomain,
  fetchFeatures, fetchDomains, redirectUnknownDomain,
  type UnknownDomainEntry, type FeatureStatus, type DomainData,
} from '@/lib/api';
import FeatureBanner from '@/components/FeatureBanner';
import { usePolling } from '@/hooks/usePolling';

function timeAgo(iso = ''): string {
  const t = new Date(iso).getTime();
  // Date constructed from "" / "invalid" / undefined yields NaN, which
  // would otherwise cascade into "NaNm ago" in the table.
  if (!Number.isFinite(t)) return '—';
  const diff = Date.now() - t;
  const mins = Math.floor(diff / 60000);
  if (mins < 1) return 'just now';
  if (mins < 60) return `${mins}m ago`;
  const hrs = Math.floor(mins / 60);
  if (hrs < 24) return `${hrs}h ago`;
  return `${Math.floor(hrs / 24)}d ago`;
}

export default function UnknownDomains() {
  const [entries, setEntries] = useState<UnknownDomainEntry[]>([]);
  const [loading, setLoading] = useState(true);
  const [acting, setActing] = useState<string | null>(null);
  const [error, setError] = useState('');
  const [loadError, setLoadError] = useState('');
  const [featureStatus, setFeatureStatus] = useState<FeatureStatus | null>(null);
  const [domains, setDomains] = useState<DomainData[]>([]);
  const [redirectHost, setRedirectHost] = useState('');
  const [redirectTarget, setRedirectTarget] = useState('');
  const [redirectCode, setRedirectCode] = useState<'301' | '302'>('301');

  const load = useCallback(() => {
    fetchUnknownDomains()
      .then(d => { setEntries(d ?? []); setLoadError(''); })
      .catch(e => setLoadError(`Could not load unknown domains: ${(e as Error).message}`))
      .finally(() => setLoading(false));
  }, []);

  useEffect(() => {
    fetchFeatures().then(f => setFeatureStatus(f.unknown_domains ?? null)).catch(() => {});
    fetchDomains().then(d => {
      setDomains(d ?? []);
      if ((d ?? []).length > 0) setRedirectTarget((d ?? [])[0].host);
    }).catch(() => {});
  }, []);
  usePolling(load, 10_000);

  const act = async (host: string, fn: (h: string) => Promise<unknown>) => {
    setActing(host);
    setError('');
    try {
      await fn(host);
      load();
    } catch (e) {
      // Previously this catch was empty — every Block/Unblock/Dismiss
      // failure (server error, permission revoked, network) silently
      // disappeared and the button just stopped spinning, leaving the
      // user thinking the action worked when it didn't.
      setError(`${host}: ${(e as Error).message}`);
    } finally {
      setActing(null);
    }
  };

  const blocked = entries.filter(e => e.blocked);
  const unblocked = entries.filter(e => !e.blocked);
  const createRedirect = async () => {
    if (!redirectHost || !redirectTarget) return;
    setActing(redirectHost);
    setError('');
    try {
      await redirectUnknownDomain(redirectHost, redirectTarget, { redirect_code: parseInt(redirectCode, 10), preserve_path: true });
      setRedirectHost('');
      load();
      fetchDomains().then(d => setDomains(d ?? [])).catch(() => {});
    } catch (e) {
      setError(`${redirectHost}: ${(e as Error).message}`);
    } finally {
      setActing(null);
    }
  };

  return (
    <div className="space-y-6">
      <FeatureBanner feature="unknown_domains" status={featureStatus} label="Unknown-host tracker" />

      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-foreground">Unknown Domains</h1>
          <p className="mt-1 text-sm text-muted-foreground">
            Hostnames that reach this server but are not configured. Refreshed every 10 seconds.
          </p>
        </div>
        <button
          onClick={load}
          className="flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent"
        >
          <RefreshCw size={16} />
          Refresh
        </button>
      </div>

      {error && (
        <div className="rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">
          {error}
        </div>
      )}
      {loadError && (
        <div className="rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">
          {loadError}
        </div>
      )}

      {redirectHost && (
        <div className="rounded-lg border border-border bg-card p-5">
          <div className="flex flex-col gap-3 sm:flex-row sm:items-center">
            <div className="min-w-0 flex-1">
              <p className="text-sm font-medium text-foreground">
                Redirect <span className="font-mono">{redirectHost}</span>
              </p>
              <p className="mt-0.5 text-xs text-muted-foreground">
                Creates an auto-SSL redirect domain to the selected main domain.
              </p>
            </div>
            <select
              value={redirectTarget}
              aria-label="Target domain"
              onChange={e => setRedirectTarget(e.target.value)}
              className="rounded-md border border-border bg-background px-3 py-2 text-sm text-foreground outline-none"
            >
              {domains.map(d => <option key={d.host} value={d.host}>{d.host}</option>)}
            </select>
            <select
              value={redirectCode}
              aria-label="Status code"
              onChange={e => setRedirectCode(e.target.value as '301' | '302')}
              className="rounded-md border border-border bg-background px-3 py-2 text-sm text-foreground outline-none"
            >
              <option value="301">301 Redirect</option>
              <option value="302">302 Redirect</option>
            </select>
            <div className="flex gap-2">
              <button
                type="button"
                onClick={createRedirect}
                disabled={!redirectTarget || acting === redirectHost}
                className="rounded-md bg-primary px-3 py-2 text-sm font-medium text-primary-foreground hover:bg-primary-hover disabled:opacity-50"
              >
                Redirect
              </button>
              <button type="button" onClick={() => setRedirectHost('')} className="rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent">
                Cancel
              </button>
            </div>
          </div>
        </div>
      )}

      {loading && (
        <div className="text-center text-muted-foreground py-12">Loading...</div>
      )}

      {!loading && !loadError && entries.length === 0 && (
        <div className="rounded-lg border border-border bg-card px-6 py-12 text-center">
          <ShieldCheck size={40} className="mx-auto mb-3 text-muted-foreground" />
          <p className="text-card-foreground font-medium">No unknown domains detected</p>
          <p className="text-sm text-muted-foreground mt-1">All incoming requests match a configured domain.</p>
        </div>
      )}

      {/* Unblocked — candidate domains */}
      {unblocked.length > 0 && (
        <div>
          <h2 className="mb-3 text-base font-semibold text-foreground">
            Unconfigured hosts ({unblocked.length})
          </h2>
          <div className="overflow-x-auto rounded-lg border border-border bg-card">
            <table className="w-full text-sm">
              <thead>
                <tr className="border-b border-border text-left text-xs text-muted-foreground">
                  <th className="px-4 py-3 font-medium">Hostname</th>
                  <th className="px-4 py-3 text-right font-medium">Hits</th>
                  <th className="hidden px-4 py-3 font-medium lg:table-cell">First seen</th>
                  <th className="hidden px-4 py-3 font-medium md:table-cell">Last seen</th>
                  <th className="px-4 py-3 text-right font-medium">Actions</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-border">
                {unblocked.map(e => (
                  <tr key={e.host} className="hover:bg-accent/40">
                    <td className="px-4 py-3 break-all font-mono text-foreground">{e.host}</td>
                    <td className="px-4 py-3 text-right">
                      <span className="tabular-nums text-foreground">{e.hits.toLocaleString()}</span>
                    </td>
                    <td className="hidden px-4 py-3 text-muted-foreground lg:table-cell">{timeAgo(e.first_seen)}</td>
                    <td className="hidden px-4 py-3 text-muted-foreground md:table-cell">{timeAgo(e.last_seen)}</td>
                    <td className="px-4 py-3 text-right">
                      <div className="flex items-center justify-end gap-2">
                        <button
                          onClick={() => {
                            setRedirectHost(e.host);
                            if (!redirectTarget && domains.length > 0) setRedirectTarget(domains[0].host);
                          }}
                          disabled={acting === e.host || domains.length === 0}
                          className="flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent disabled:opacity-50"
                          title="Redirect to an existing domain"
                        >
                          <ArrowRight size={16} />
                          <span className="sr-only sm:not-sr-only">Redirect</span>
                        </button>
                        <button
                          onClick={() => act(e.host, blockUnknownDomain)}
                          disabled={acting === e.host}
                          className="flex items-center gap-2 rounded-md px-3 py-2 text-sm text-red-400 hover:bg-red-500/10 disabled:opacity-50"
                          title="Block this domain (403)"
                        >
                          <ShieldAlert size={16} />
                          <span className="sr-only sm:not-sr-only">Block</span>
                        </button>
                        <button
                          onClick={() => act(e.host, dismissUnknownDomain)}
                          disabled={acting === e.host}
                          className="rounded-md p-2 text-muted-foreground hover:bg-accent hover:text-foreground disabled:opacity-50"
                          title="Dismiss from list"
                          aria-label={`Dismiss ${e.host}`}
                        >
                          <X size={16} />
                        </button>
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      )}

      {/* Blocked domains */}
      {blocked.length > 0 && (
        <div>
          <h2 className="mb-3 text-base font-semibold text-foreground">
            Blocked ({blocked.length})
          </h2>
          <div className="overflow-x-auto rounded-lg border border-border bg-card">
            <table className="w-full text-sm">
              <thead>
                <tr className="border-b border-border text-left text-xs text-muted-foreground">
                  <th className="px-4 py-3 font-medium">Hostname</th>
                  <th className="px-4 py-3 text-right font-medium">Hits</th>
                  <th className="hidden px-4 py-3 font-medium md:table-cell">Last seen</th>
                  <th className="px-4 py-3 text-right font-medium">Actions</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-border">
                {blocked.map(e => (
                  <tr key={e.host} className="hover:bg-accent/40">
                    <td className="px-4 py-3 break-all font-mono text-muted-foreground">{e.host}</td>
                    <td className="px-4 py-3 text-right">
                      <span className="tabular-nums text-foreground">{e.hits.toLocaleString()}</span>
                    </td>
                    <td className="hidden px-4 py-3 text-muted-foreground md:table-cell">{timeAgo(e.last_seen)}</td>
                    <td className="px-4 py-3 text-right">
                      <div className="flex items-center justify-end gap-2">
                        <button
                          onClick={() => {
                            setRedirectHost(e.host);
                            if (!redirectTarget && domains.length > 0) setRedirectTarget(domains[0].host);
                          }}
                          disabled={acting === e.host || domains.length === 0}
                          className="flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent disabled:opacity-50"
                          title="Redirect to an existing domain"
                        >
                          <ArrowRight size={16} />
                          <span className="sr-only sm:not-sr-only">Redirect</span>
                        </button>
                        <button
                          onClick={() => act(e.host, unblockUnknownDomain)}
                          disabled={acting === e.host}
                          className="flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent disabled:opacity-50"
                          title="Unblock"
                        >
                          <ShieldOff size={16} />
                          <span className="sr-only sm:not-sr-only">Unblock</span>
                        </button>
                        <button
                          onClick={() => act(e.host, dismissUnknownDomain)}
                          disabled={acting === e.host}
                          className="rounded-md p-2 text-muted-foreground hover:bg-accent hover:text-foreground disabled:opacity-50"
                          title="Remove from list"
                          aria-label={`Remove ${e.host} from the list`}
                        >
                          <X size={16} />
                        </button>
                      </div>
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
