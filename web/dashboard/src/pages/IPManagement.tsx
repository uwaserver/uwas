import { useState, useEffect, useCallback } from 'react';
import {
  Server,
  RefreshCw,
  Globe,
  CheckCircle,
  XCircle,
} from 'lucide-react';
import {
  fetchServerIPs,
  fetchDomains,
  updateDomain,
  type ServerIPInfo,
  type DomainData,
} from '@/lib/api';
import { useConfirm } from '@/components/useConfirm';
import { useLoadEffect } from '@/hooks/useLoadEffect';

export default function IPManagement() {
  const { confirmAction } = useConfirm();
  const [ips, setIPs] = useState<ServerIPInfo[]>([]);
  const [publicIP, setPublicIP] = useState('');
  const [domains, setDomains] = useState<DomainData[]>([]);
  const [loading, setLoading] = useState(true);
  const [status, setStatus] = useState<{ ok: boolean; message: string } | null>(null);
  const [saving, setSaving] = useState<Record<string, boolean>>({});
  /* last load failure; an empty list must not look like "no IPs / no domains" */
  const [loadError, setLoadError] = useState('');

  const loadAll = useCallback(async () => {
    try {
      const [ipData, domainData] = await Promise.all([
        fetchServerIPs(),
        fetchDomains(),
      ]);
      setIPs(ipData?.ips ?? []);
      setPublicIP(ipData?.public_ip ?? '');
      setDomains(domainData ?? []);
      setLoadError('');
    } catch (e) {
      setLoadError((e as Error)?.message || 'request failed');
    } finally {
      setLoading(false);
    }
  }, []);

  useLoadEffect(loadAll);

  // Auto-dismiss success toast after 4s. Errors stay until next action so
  // they are not missed.
  useEffect(() => {
    if (status?.ok) {
      const id = window.setTimeout(() => setStatus(s => s === status ? null : s), 4000);
      return () => window.clearTimeout(id);
    }
  }, [status]);

  const handleIPChange = async (host: string, newIP: string, currentIP: string) => {
    const fromLabel = currentIP || 'Default';
    const toLabel = newIP || 'Default';
    const ok = await confirmAction({
      title: `Change the IP noted for ${host}?`,
      message: `Change from ${fromLabel} to ${toLabel}. This only updates the note: UWAS keeps serving the domain on every IP it listens on, and DNS is not changed.`,
      confirmLabel: 'Change IP',
      variant: 'warning',
    });
    if (!ok) {
      // Force a re-render so the select snaps back to the previous value.
      // (loadAll() pulls fresh state which the select binds to.)
      void loadAll();
      return;
    }
    setSaving(prev => ({ ...prev, [host]: true }));
    setStatus(null);
    try {
      await updateDomain(host, { ip: newIP });
      setStatus({ ok: true, message: `IP updated for ${host} to ${toLabel}` });
      await loadAll();
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
    } finally {
      setSaving(prev => ({ ...prev, [host]: false }));
    }
  };

  /* Which domains use a given IP */
  const domainsUsingIP = (ip: string): string[] =>
    domains.filter(d => d.ip === ip).map(d => d.host);

  if (loading) {
    return (
      <div className="flex h-96 items-center justify-center text-muted-foreground">
        Loading IP information...
      </div>
    );
  }

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-foreground">IP Management</h1>
          <p className="text-sm text-muted-foreground">
            Server IP addresses, and a note of which one each domain is meant to use
          </p>
        </div>
        <button
          onClick={() => void loadAll()}
          className="flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent"
        >
          <RefreshCw size={14} /> Refresh
        </button>
      </div>

      {loadError && (
        <div className="flex items-center justify-between gap-3 rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">
          <span>Could not load IP information: {loadError}</span>
          <button onClick={() => void loadAll()} className="rounded-md border border-border bg-card px-3 py-1.5 text-sm text-card-foreground hover:bg-accent">Retry</button>
        </div>
      )}

      {/* Status toast */}
      {status && (
        <div
          className={`flex items-center gap-2 rounded-md px-4 py-3 text-sm ${
            status.ok ? 'bg-emerald-500/10 text-emerald-400' : 'bg-red-500/10 text-red-400'
          }`}
        >
          {status.ok ? <CheckCircle size={14} /> : <XCircle size={14} />}
          {status.message}
        </div>
      )}

      {/* Public IP */}
      {publicIP && (
        <div className="rounded-lg border border-border bg-card p-5">
          <div className="flex items-center gap-3">
            <Globe size={20} className="shrink-0 text-muted-foreground" />
            <div>
              <p className="text-sm text-muted-foreground">Public IP Address</p>
              <p className="break-all font-mono text-xl font-semibold text-foreground">{publicIP}</p>
            </div>
          </div>
        </div>
      )}

      {/* Server IPs Table */}
      <div>
        <h2 className="mb-3 text-base font-semibold text-foreground">
          Server IP Addresses
        </h2>
        <div className="rounded-lg border border-border bg-card">
          <div className="overflow-x-auto">
            <table className="w-full text-left text-sm">
              <thead>
                <tr className="border-b border-border text-xs text-muted-foreground">
                  <th className="px-5 py-3 font-medium">IP Address</th>
                  <th className="hidden px-5 py-3 font-medium md:table-cell">Version</th>
                  <th className="hidden px-5 py-3 font-medium md:table-cell">Interface</th>
                  <th className="hidden px-5 py-3 font-medium md:table-cell">Primary</th>
                  <th className="px-5 py-3 font-medium">Used by Domains</th>
                </tr>
              </thead>
              <tbody>
                {ips.length === 0 && (
                  <tr>
                    <td colSpan={5} className="px-5 py-8 text-center text-muted-foreground">
                      No server IPs detected.
                    </td>
                  </tr>
                )}
                {ips.map(ip => {
                  const usedBy = domainsUsingIP(ip.ip);
                  return (
                    <tr key={`${ip.ip}-${ip.interface}`} className="border-b border-border/50 hover:bg-background/30">
                      <td className="px-5 py-3">
                        <span className="break-all font-mono font-semibold text-foreground">{ip.ip}</span>
                        <p className="mt-1 wrap-anywhere font-sans text-xs text-muted-foreground md:hidden">{`IPv${ip.version} · ${ip.interface}${ip.primary ? ' · Primary' : ''}`}</p>
                      </td>
                      <td className="hidden px-5 py-3 md:table-cell">
                        <span className="rounded bg-accent px-2 py-0.5 text-xs text-card-foreground">
                          IPv{ip.version}
                        </span>
                      </td>
                      <td className="hidden px-5 py-3 md:table-cell">
                        <span className="font-mono text-xs text-muted-foreground">{ip.interface}</span>
                      </td>
                      <td className="hidden px-5 py-3 md:table-cell">
                        {ip.primary ? (
                          <span className="rounded bg-accent px-2 py-0.5 text-xs font-medium text-foreground">
                            Primary
                          </span>
                        ) : (
                          <span className="text-xs text-muted-foreground">--</span>
                        )}
                      </td>
                      <td className="px-5 py-3">
                        {usedBy.length > 0 ? (
                          <div className="flex flex-wrap gap-1">
                            {usedBy.map(host => (
                              <span
                                key={host}
                                className="rounded bg-accent px-2 py-0.5 text-xs text-card-foreground"
                              >
                                {host}
                              </span>
                            ))}
                          </div>
                        ) : (
                          <span className="text-xs text-muted-foreground">None</span>
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </div>
      </div>

      {/* Domain IP Assignments */}
      <div>
        <h2 className="mb-3 text-base font-semibold text-foreground">
          Domain IP Assignments
        </h2>
        <div className="rounded-lg border border-border bg-card">
          <div className="overflow-x-auto">
            <table className="w-full text-left text-sm">
              <thead>
                <tr className="border-b border-border text-xs text-muted-foreground">
                  <th className="px-5 py-3 font-medium">Domain</th>
                  <th className="hidden px-5 py-3 font-medium sm:table-cell">Type</th>
                  <th className="hidden px-5 py-3 font-medium sm:table-cell">Current IP</th>
                  <th className="px-5 py-3 font-medium">Assign IP</th>
                </tr>
              </thead>
              <tbody>
                {domains.length === 0 && (
                  <tr>
                    <td colSpan={4} className="px-5 py-8 text-center text-muted-foreground">
                      No domains configured.
                    </td>
                  </tr>
                )}
                {domains.map(d => (
                  <tr key={d.host} className="border-b border-border/50 hover:bg-background/30">
                    <td className="px-5 py-3">
                      <span className="font-semibold text-foreground">{d.host}</span>
                    </td>
                    <td className="hidden px-5 py-3 sm:table-cell">
                      <span className="rounded bg-accent px-2 py-0.5 text-xs text-card-foreground">
                        {d.type}
                      </span>
                    </td>
                    <td className="hidden px-5 py-3 sm:table-cell">
                      <span className="font-mono text-xs text-muted-foreground">
                        {d.ip || 'Default'}
                      </span>
                    </td>
                    <td className="px-5 py-3">
                      <div className="flex items-center gap-2">
                        <select
                          aria-label={`IP for ${d.host}`}
                          value={d.ip || ''}
                          onChange={e => void handleIPChange(d.host, e.target.value, d.ip || '')}
                          disabled={saving[d.host] || ips.length === 0}
                          className="rounded-md border border-border bg-background px-2.5 py-1.5 text-sm text-foreground outline-none focus:border-blue-500 focus:ring-1 focus:ring-blue-500 disabled:opacity-50"
                        >
                          <option value="">Default</option>
                          {d.ip && !ips.some(ip => ip.ip === d.ip) && (
                            <option value={d.ip}>{d.ip} (not on this server)</option>
                          )}
                          {ips.map(ip => (
                            <option key={`${ip.ip}-${ip.interface}`} value={ip.ip}>
                              {ip.ip} (IPv{ip.version} - {ip.interface})
                            </option>
                          ))}
                        </select>
                        {saving[d.host] && (
                          <RefreshCw size={14} className="animate-spin text-muted-foreground" />
                        )}
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </div>

      {/* Info */}
      <div className="rounded-lg border border-border bg-card p-5">
        <div className="mb-3 flex items-center gap-2">
          <Server size={16} className="text-muted-foreground" />
          <h3 className="text-sm font-semibold text-card-foreground">About IP Assignment</h3>
        </div>
        <p className="text-sm text-muted-foreground">
          The IP assigned here is a note for your own records. UWAS answers every domain on all
          IPs it listens on, whichever one is selected, and picks the SSL certificate by domain name, so domains can
          share an IP. To move a domain to another IP, change its DNS record.
        </p>
      </div>
    </div>
  );
}
