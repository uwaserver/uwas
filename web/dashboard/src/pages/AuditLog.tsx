import { useState, useCallback, useMemo } from 'react';
import { Shield, RefreshCw, Search, X } from 'lucide-react';
import { fetchAuditLog, type AuditEntry } from '@/lib/api';
import { usePolling } from '@/hooks/usePolling';

function formatTime(iso: string): string {
  const d = new Date(iso);
  return d.toLocaleString();
}

export default function AuditLog() {
  const [entries, setEntries] = useState<AuditEntry[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  // Action chip = exact-match filter on entry.action.
  // Search = substring across action/detail/ip/user.
  // Previously a single `filter` field served both purposes via .includes(),
  // which meant clicking the "user.login" chip also matched
  // "user.login.fail" — chips looked like exact filters but weren't.
  const [actionFilter, setActionFilter] = useState('');
  const [search, setSearch] = useState('');

  const load = useCallback(async () => {
    try {
      const result = await fetchAuditLog();
      setEntries((result || []).reverse()); // newest first
      setError('');
    } catch (e) { setError((e as Error).message); }
    finally { setLoading(false); }
  }, []);

  // 30s instead of 10s — audit entries arrive in bursts after admin actions,
  // not steadily. Hook also pauses when the tab is in the background.
  usePolling(load, 30_000);

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return entries.filter(e => {
      if (actionFilter && e.action !== actionFilter) return false;
      if (!q) return true;
      return (
        e.action.toLowerCase().includes(q) ||
        e.detail.toLowerCase().includes(q) ||
        e.ip.toLowerCase().includes(q) ||
        (e.user || '').toLowerCase().includes(q)
      );
    });
  }, [entries, actionFilter, search]);

  const showUserColumn = entries.some(e => !!e.user);

  const actionTypes = useMemo(
    () => [...new Set(entries.map(e => e.action))].sort(),
    [entries],
  );

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-foreground">Audit Log</h1>
          <p className="text-sm text-muted-foreground">Admin action history ({entries.length} entries)</p>
        </div>
        <button onClick={load} className="flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent">
          <RefreshCw size={16} /> Refresh
        </button>
      </div>

      {error && <div className="rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">{error}</div>}

      {entries.length > 0 && entries.every(e => !e.ip) && (
        <div className="rounded-md bg-muted px-4 py-3 text-sm text-muted-foreground">
          IP addresses are not being recorded. Turn on <span className="font-medium">Settings → Logging → Record IP in Audit Log</span>{' '}
          (<span className="font-mono">global.audit.record_ip</span>) to store the client IP of new entries.
        </div>
      )}

      {loading && entries.length === 0 && (
        <div className="text-center py-12 text-sm text-muted-foreground">Loading audit log...</div>
      )}

      {/* Filters: the action matches exactly, the search anywhere in the entry. */}
      <div className="flex flex-wrap items-center gap-3">
        <div className="relative min-w-0 flex-1 basis-64">
          <Search size={16} className="absolute left-3 top-1/2 -translate-y-1/2 text-muted-foreground" />
          <input
            type="text"
            value={search}
            onChange={e => setSearch(e.target.value)}
            aria-label="Search the audit log"
            placeholder="Search action, detail, IP, or user…"
            className="w-full rounded-md border border-border bg-background py-2 pl-9 pr-9 text-sm text-foreground outline-none focus:border-blue-500"
          />
          {search && (
            <button
              onClick={() => setSearch('')}
              className="absolute right-3 top-1/2 -translate-y-1/2 text-muted-foreground hover:text-foreground"
              title="Clear search"
              aria-label="Clear search"
            >
              <X size={16} />
            </button>
          )}
        </div>
        <select value={actionFilter} onChange={e => setActionFilter(e.target.value)} aria-label="Action"
          className="rounded-md border border-border bg-background px-3 py-2 text-sm text-foreground outline-none focus:border-blue-500">
          <option value="">All actions</option>
          {actionTypes.map(action => <option key={action} value={action}>{action}</option>)}
        </select>
      </div>

      {/* Table */}
      <div className="rounded-lg border border-border bg-card">
        <div className="overflow-x-auto">
          <table className="w-full text-left text-sm">
            <thead>
              <tr className="border-b border-border text-xs text-muted-foreground">
                <th className="px-5 py-3 font-medium">Time</th>
                <th className="px-5 py-3 font-medium">Action</th>
                <th className="hidden px-5 py-3 font-medium md:table-cell">Detail</th>
                {showUserColumn && <th className="hidden px-5 py-3 font-medium sm:table-cell">User</th>}
                <th className="hidden px-5 py-3 font-medium lg:table-cell">IP</th>
              </tr>
            </thead>
            <tbody>
              {filtered.map((entry, i) => (
                <tr key={i} className="border-b border-border/50 align-top text-card-foreground last:border-b-0">
                  <td className="px-5 py-3 text-xs text-muted-foreground sm:whitespace-nowrap">{formatTime(entry.time)}</td>
                  <td className="px-5 py-3">
                    <span className="break-all font-mono text-xs text-foreground">{entry.action}</span>
                    {/* A refused or failed action keeps its action name, so say
                        next to it that it did not happen (#175). */}
                    {!entry.success && (
                      <span className="ml-2 inline-block rounded-full bg-red-500/15 px-2 py-0.5 text-xs font-medium text-red-400">failed</span>
                    )}
                    {entry.detail && <p className="mt-1 break-all text-xs text-muted-foreground md:hidden">{entry.detail}</p>}
                  </td>
                  <td
                    className={`hidden max-w-md truncate px-5 py-3 font-mono text-xs md:table-cell ${entry.success ? 'text-muted-foreground' : 'text-red-400'}`}
                    title={entry.detail || undefined}
                  >
                    {entry.detail || '-'}
                  </td>
                  {showUserColumn && (
                    <td className="hidden px-5 py-3 text-xs text-foreground sm:table-cell">{entry.user || '-'}</td>
                  )}
                  <td className="hidden px-5 py-3 font-mono text-xs text-muted-foreground lg:table-cell">{entry.ip || '-'}</td>
                </tr>
              ))}
              {filtered.length === 0 && !loading && !(error && entries.length === 0) && (
                <tr>
                  <td colSpan={showUserColumn ? 5 : 4} className="px-5 py-8 text-center text-muted-foreground">
                    <Shield size={24} className="mx-auto mb-2 opacity-50" />
                    {entries.length > 0 ? 'No audit entries match the filter' : 'No audit entries yet'}
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
      </div>
    </div>
  );
}
