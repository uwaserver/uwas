import { useState, useCallback, useRef } from 'react';
import { FileText, Search, Pause, Play, RefreshCw, Filter, Download } from 'lucide-react';
import { usePolling } from '@/hooks/usePolling';
import { fetchLogs, type LogEntry } from '@/lib/api';
import { useLoadEffect } from '@/hooks/useLoadEffect';

const statusColor = (status: number): string => {
  if (status >= 500) return 'text-red-400 bg-red-500/15';
  if (status >= 400) return 'text-amber-400 bg-amber-500/15';
  if (status >= 300) return 'text-blue-400 bg-blue-500/15';
  if (status >= 200) return 'text-emerald-400 bg-emerald-500/15';
  return 'text-muted-foreground bg-accent';
};

type StatusFilter = 'all' | '2xx' | '3xx' | '4xx' | '5xx';
type MethodFilter = 'all' | 'GET' | 'POST' | 'PUT' | 'DELETE';

const statusFilters: { label: string; value: StatusFilter }[] = [
  { label: 'All', value: 'all' },
  { label: '2xx', value: '2xx' },
  { label: '3xx', value: '3xx' },
  { label: '4xx', value: '4xx' },
  { label: '5xx', value: '5xx' },
];

const methodFilters: { label: string; value: MethodFilter }[] = [
  { label: 'All', value: 'all' },
  { label: 'GET', value: 'GET' },
  { label: 'POST', value: 'POST' },
  { label: 'PUT', value: 'PUT' },
  { label: 'DELETE', value: 'DELETE' },
];

function matchesFilter(status: number, filter: StatusFilter): boolean {
  if (filter === 'all') return true;
  const base = parseInt(filter) * 100;
  return status >= base && status < base + 100;
}

function formatBytes(bytes: number): string {
  if (bytes == null || isNaN(bytes)) return '—';
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

function formatDuration(ms: number): string {
  if (ms == null || isNaN(ms)) return '—';
  if (ms < 1) return `${(ms * 1000).toFixed(0)} µs`;
  if (ms < 1000) return `${ms.toFixed(1)} ms`;
  return `${(ms / 1000).toFixed(2)} s`;
}

// RFC 4180 CSV cell: wrap in quotes when needed, double any internal quotes.
function csvCell(v: string | number): string {
  const s = String(v ?? '');
  if (/[",\r\n]/.test(s)) return `"${s.replace(/"/g, '""')}"`;
  return s;
}

/** 2027-01-01T01:14:48.755464263+02:00 -> 2027-01-01 01:14:48, local time. */
function formatTime(value: string): string {
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return value;
  const two = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${two(d.getMonth() + 1)}-${two(d.getDate())} ${two(d.getHours())}:${two(d.getMinutes())}:${two(d.getSeconds())}`;
}

export default function Logs() {
  const [logs, setLogs] = useState<LogEntry[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [paused, setPaused] = useState(false);
  const [filter, setFilter] = useState<StatusFilter>('all');
  const [search, setSearch] = useState('');
  const [domainFilter, setDomainFilter] = useState('');
  const [methodFilter, setMethodFilter] = useState<MethodFilter>('all');
  const [showExport, setShowExport] = useState(false);

  // Pause must also freeze a poll that was already in flight when it was
  // clicked; an explicit Refresh of an already-paused view (force) still lands.
  // The ref is set in the click handler, so it is already true when a poll
  // that was in flight at the click resolves.
  const pausedRef = useRef(false);
  const togglePaused = () => {
    pausedRef.current = !paused;
    setPaused(!paused);
  };

  const load = useCallback(async (force?: boolean) => {
    try {
      const data = await fetchLogs();
      if (force !== true && pausedRef.current) return;
      setLogs((data ?? []).slice(-100));
      setError('');
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setLoading(false);
    }
  }, []);

  useLoadEffect(load);

  usePolling(() => load(), paused ? null : 2000);

  const filtered = logs.filter((entry) => {
    if (!matchesFilter(entry.status, filter)) return false;
    if (search) {
      const q = search.toLowerCase();
      const haystack = `${entry.path} ${entry.host} ${entry.remote} ${entry.status} ${entry.method}`.toLowerCase();
      if (!haystack.includes(q)) return false;
    }
    if (domainFilter && !entry.host.toLowerCase().includes(domainFilter.toLowerCase())) return false;
    if (methodFilter !== 'all' && entry.method !== methodFilter) return false;
    return true;
  });

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-foreground">Logs</h1>
          <p className="text-sm text-muted-foreground flex items-center gap-2">
            Real-time request log viewer
            {!paused && <span className="flex items-center gap-1 text-xs text-emerald-400"><span className="inline-block h-1.5 w-1.5 rounded-full bg-emerald-400 animate-pulse" /> Live</span>}
            {paused && <span className="text-xs text-amber-400">Paused</span>}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <button
            onClick={togglePaused}
            className={`flex items-center gap-2 rounded-md border px-3 py-2 text-sm transition ${
              paused
                ? 'border-brand bg-primary font-medium text-primary-foreground hover:bg-primary-hover'
                : 'border-border bg-card text-card-foreground hover:bg-accent'
            }`}
          >
            {paused ? <Play size={14} /> : <Pause size={14} />}
            {paused ? 'Resume' : 'Pause'}
          </button>
          <button
            onClick={() => load(paused)}
            disabled={loading}
            className="flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground transition hover:bg-accent disabled:opacity-50"
          >
            <RefreshCw size={14} className={loading ? 'animate-spin' : ''} />
            Refresh
          </button>
          <div className="relative">
            <button
              onClick={() => setShowExport(v => !v)}
              aria-expanded={showExport}
              className="flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground transition hover:bg-accent"
            >
              <Download size={14} />
              Export
            </button>
            {showExport && (
              <>
                {/* Click-outside backdrop — group-hover broke on touch
                    devices because :hover doesn't fire there. */}
                <div className="fixed inset-0 z-10" onClick={() => setShowExport(false)} />
                <div className="absolute right-0 top-full mt-1 rounded-md border border-border bg-card shadow-lg z-20 min-w-[8rem]">
                  <button
                    onClick={() => {
                      const header = ['Time', 'Host', 'Method', 'Path', 'Status', 'Duration_ms', 'Remote'].map(csvCell).join(',');
                      const body = filtered.map(e => [e.time, e.host, e.method, e.path, e.status, e.duration_ms, e.remote].map(csvCell).join(','));
                      const csv = [header, ...body].join('\r\n');
                      const blob = new Blob([csv], { type: 'text/csv' });
                      const url = URL.createObjectURL(blob);
                      const a = document.createElement('a'); a.href = url; a.download = 'uwas-logs.csv';
                      document.body.appendChild(a); a.click(); document.body.removeChild(a); URL.revokeObjectURL(url);
                      setShowExport(false);
                    }}
                    className="block w-full px-4 py-2 text-left text-sm text-card-foreground hover:bg-accent"
                  >
                    CSV
                  </button>
                  <button
                    onClick={() => {
                      const blob = new Blob([JSON.stringify(filtered, null, 2)], { type: 'application/json' });
                      const url = URL.createObjectURL(blob);
                      const a = document.createElement('a'); a.href = url; a.download = 'uwas-logs.json';
                      document.body.appendChild(a); a.click(); document.body.removeChild(a); URL.revokeObjectURL(url);
                      setShowExport(false);
                    }}
                    className="block w-full px-4 py-2 text-left text-sm text-card-foreground hover:bg-accent"
                  >
                    JSON
                  </button>
                </div>
              </>
            )}
          </div>
        </div>
      </div>

      {error && (
        <div className="rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">
          {error}
        </div>
      )}

      {/* Filters */}
      <div className="rounded-lg border border-border bg-card p-4 space-y-3">
        <div className="mb-1 flex items-center gap-2 text-sm font-semibold text-foreground">
          <Filter size={14} className="text-muted-foreground" /> Filters
          <span className="ml-auto text-xs font-normal text-muted-foreground">
            {filtered.length} of {logs.length} entries
          </span>
        </div>

        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4">
          {/* Domain filter */}
          <div>
            <label className="mb-1 block text-xs font-medium text-muted-foreground">Domain</label>
            <input
              type="text"
              aria-label="Domain"
              value={domainFilter}
              onChange={(e) => setDomainFilter(e.target.value)}
              placeholder="Filter by host..."
              className="w-full rounded-md border border-border bg-background py-2 px-3 text-sm text-foreground placeholder:text-muted-foreground outline-none transition focus:border-brand focus:ring-1 focus:ring-brand"
            />
          </div>

          {/* Path search */}
          <div>
            <label className="mb-1 block text-xs font-medium text-muted-foreground">Path</label>
            <div className="relative">
              <Search
                size={14}
                className="absolute top-1/2 left-3 -translate-y-1/2 text-muted-foreground"
              />
              <input
                type="text"
                aria-label="Path"
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                placeholder="Filter by path..."
                className="w-full rounded-md border border-border bg-background py-2 pr-3 pl-9 text-sm text-foreground placeholder:text-muted-foreground outline-none transition focus:border-brand focus:ring-1 focus:ring-brand"
              />
            </div>
          </div>

          {/* Status filter */}
          <div>
            <label className="mb-1 block text-xs font-medium text-muted-foreground">Status</label>
            <select
              aria-label="Status"
              value={filter}
              onChange={(e) => setFilter(e.target.value as StatusFilter)}
              className="w-full rounded-md border border-border bg-background py-2 px-3 text-sm text-foreground outline-none transition focus:border-brand focus:ring-1 focus:ring-brand"
            >
              {statusFilters.map((f) => (
                <option key={f.value} value={f.value}>{f.label}</option>
              ))}
            </select>
          </div>

          {/* Method filter */}
          <div>
            <label className="mb-1 block text-xs font-medium text-muted-foreground">Method</label>
            <select
              aria-label="Method"
              value={methodFilter}
              onChange={(e) => setMethodFilter(e.target.value as MethodFilter)}
              className="w-full rounded-md border border-border bg-background py-2 px-3 text-sm text-foreground outline-none transition focus:border-brand focus:ring-1 focus:ring-brand"
            >
              {methodFilters.map((f) => (
                <option key={f.value} value={f.value}>{f.label}</option>
              ))}
            </select>
          </div>
        </div>
      </div>

      {/* Log table */}
      <div className="rounded-lg border border-border bg-card">
        <div className="overflow-x-auto">
          <table className="w-full text-left text-sm">
            <thead>
              <tr className="border-b border-border text-xs text-muted-foreground">
                <th className="hidden px-5 py-3 font-medium md:table-cell">Time</th>
                <th className="hidden px-5 py-3 font-medium md:table-cell">Method</th>
                <th className="hidden px-5 py-3 font-medium md:table-cell">Host</th>
                <th className="px-5 py-3 font-medium">Path</th>
                <th className="px-5 py-3 font-medium">Status</th>
                <th className="hidden px-5 py-3 font-medium md:table-cell">Bytes</th>
                <th className="hidden px-5 py-3 font-medium md:table-cell">Duration</th>
                <th className="hidden px-5 py-3 font-medium lg:table-cell">Remote</th>
              </tr>
            </thead>
            <tbody>
              {loading && (
                <tr>
                  <td
                    colSpan={8}
                    className="px-5 py-8 text-center text-muted-foreground"
                  >
                    Loading...
                  </td>
                </tr>
              )}
              {!loading && !error && filtered.length === 0 && (
                <tr>
                  <td
                    colSpan={8}
                    className="px-5 py-8 text-center text-muted-foreground"
                  >
                    <FileText size={20} className="mx-auto mb-2 opacity-50" />
                    No log entries found
                  </td>
                </tr>
              )}
              {/* Newest first: new requests must show without scrolling. */}
              {[...filtered].reverse().map((entry, i) => (
                <tr
                  key={`${entry.time}-${i}`}
                  className="border-b border-border/50 text-card-foreground transition hover:bg-accent/30"
                >
                  <td className="hidden whitespace-nowrap px-5 py-2.5 font-mono text-xs text-muted-foreground md:table-cell" title={entry.time}>
                    {formatTime(entry.time)}
                  </td>
                  <td className="hidden px-5 py-2.5 md:table-cell">
                    <span className="rounded bg-accent px-2 py-0.5 font-mono text-xs font-medium text-card-foreground">
                      {entry.method}
                    </span>
                  </td>
                  <td className="hidden whitespace-nowrap px-5 py-2.5 font-mono text-xs text-muted-foreground md:table-cell">
                    {entry.host}
                  </td>
                  <td className="break-all px-5 py-2.5 font-mono text-xs md:max-w-xs md:truncate" title={entry.path}>
                    {entry.path}
                    <p className="mt-1 wrap-anywhere font-sans text-xs text-muted-foreground md:hidden">{`${entry.method} ${entry.host} · ${formatDuration(entry.duration_ms)} · ${formatTime(entry.time)}`}</p>
                  </td>
                  <td className="px-5 py-2.5">
                    <span
                      className={`rounded-full px-2.5 py-0.5 text-xs font-medium ${statusColor(entry.status)}`}
                    >
                      {entry.status}
                    </span>
                  </td>
                  <td className="hidden whitespace-nowrap px-5 py-2.5 font-mono text-xs text-muted-foreground md:table-cell">
                    {formatBytes(entry.bytes)}
                  </td>
                  <td className="hidden whitespace-nowrap px-5 py-2.5 font-mono text-xs text-muted-foreground md:table-cell">
                    {formatDuration(entry.duration_ms)}
                  </td>
                  <td className="hidden whitespace-nowrap px-5 py-2.5 font-mono text-xs text-muted-foreground lg:table-cell">
                    {entry.remote}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>
    </div>
  );
}
