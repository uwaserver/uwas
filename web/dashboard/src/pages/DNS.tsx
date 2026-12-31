import { useState, useEffect, useLayoutEffect, useCallback, useRef } from 'react';
import { Link as RouterLink } from 'react-router';
import {
  Waypoints,
  RefreshCw,
  Search,
  CheckCircle,
  XCircle,
  Globe,
  Server,
  AlertTriangle,
  Plus,
  Trash2,
  Cloud,
  Settings,
  Shield,
  Pencil,
  Check,
  X,
} from 'lucide-react';
import {
  fetchDomains,
  checkDNS,
  fetchDNSRecords,
  createDNSRecord,
  updateDNSRecord,
  deleteDNSRecord,
  syncDNS,
  type DomainData,
  type DNSResult,
  type DNSRecord,
} from '@/lib/api';
import { useConfirm } from '@/components/useConfirm';
import { useLoadEffect } from '@/hooks/useLoadEffect';

/* -- Record Row ---------------------------------------------------------- */

function RecordSection({
  label,
  records,
}: {
  label: string;
  records: string[] | undefined;
}) {
  if (!records || records.length === 0) return null;
  return (
    <div>
      <h4 className="mb-1.5 text-xs font-medium text-muted-foreground">{label}</h4>
      <div className="space-y-1">
        {records.map((r, i) => (
          <div
            key={`${label}-${i}`}
            className="rounded-md bg-background px-3 py-2 font-mono text-sm text-card-foreground"
          >
            {r}
          </div>
        ))}
      </div>
    </div>
  );
}

/* -- Main Page ----------------------------------------------------------- */

export default function DNS() {
  const { confirmAction } = useConfirm();
  const [domains, setDomains] = useState<DomainData[]>([]);
  const [selectedDomain, setSelectedDomain] = useState('');
  const [result, setResult] = useState<DNSResult | null>(null);
  const [loading, setLoading] = useState(false);
  const [domainsLoading, setDomainsLoading] = useState(true);
  const [error, setError] = useState('');

  /* -- DNS Record Management State ---------------------------------------- */
  const [cfRecords, setCfRecords] = useState<DNSRecord[]>([]);
  const [cfLoading, setCfLoading] = useState(false);
  const [cfLoadedFor, setCfLoadedFor] = useState<string | null>(null);
  const [cfError, setCfError] = useState('');
  const [cfNotConfigured, setCfNotConfigured] = useState(false);
  const [syncLoading, setSyncLoading] = useState(false);
  const [syncMsg, setSyncMsg] = useState('');
  // Shown with syncMsg: A records of the domain that point elsewhere (F73255).
  const [syncOthers, setSyncOthers] = useState<string[]>([]);
  const [deleteLoading, setDeleteLoading] = useState<string | null>(null);
  const [showAddForm, setShowAddForm] = useState(false);
  const [newRec, setNewRec] = useState({ type: 'A', name: '', content: '', ttl: '1', proxied: false, priority: 10 });
  const [addLoading, setAddLoading] = useState(false);
  const [editId, setEditId] = useState<string | null>(null);
  const [editRec, setEditRec] = useState({ content: '', ttl: '1', proxied: false });
  const [editLoading, setEditLoading] = useState(false);

  // The domain selected now. Every answer below is dropped once another domain
  // is selected: shown there, its records would be edited and deleted as that
  // domain's (F73083).
  const selectedRef = useRef('');
  useLayoutEffect(() => {
    selectedRef.current = selectedDomain;
  });

  const loadDomains = useCallback(async () => {
    try {
      const data = await fetchDomains();
      setDomains(data ?? []);
      const urlDomain = new URLSearchParams(window.location.search).get('domain');
      if (urlDomain) {
        setSelectedDomain(urlDomain);
      } else if (data && data.length > 0) {
        setSelectedDomain(prev => prev || data[0].host);
      }
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setDomainsLoading(false);
    }
  }, []);

  useLoadEffect(loadDomains);

  // Reset per-domain state whenever the user picks a different domain so stale
  // records / messages from the previous selection don't bleed through.
  const changeDomain = (host: string) => {
    if (host === selectedDomain) return;
    setSelectedDomain(host);
    setLoading(false);
    setCfLoading(false);
    setSyncLoading(false);
    setAddLoading(false);
    setEditLoading(false);
    setResult(null);
    setError('');
    setCfRecords([]);
    setCfError('');
    setCfNotConfigured(false);
    setCfLoadedFor(null);
    setSyncMsg('');
    setShowAddForm(false);
    setEditId(null);
  };

  const handleCheck = async () => {
    if (!selectedDomain) return;
    setLoading(true);
    setError('');
    setResult(null);
    try {
      const data = await checkDNS(selectedDomain);
      if (selectedRef.current === selectedDomain) setResult(data);
    } catch (e) {
      if (selectedRef.current === selectedDomain) setError((e as Error).message);
    } finally {
      if (selectedRef.current === selectedDomain) setLoading(false);
    }
  };

  /* -- DNS Record Management Handlers ------------------------------------- */

  const handleLoadRecords = useCallback(async () => {
    if (!selectedDomain) return;
    setCfLoading(true);
    setCfError('');
    setCfNotConfigured(false);
    setCfRecords([]);
    setSyncMsg('');
    try {
      const data = await fetchDNSRecords(selectedDomain);
      if (selectedRef.current !== selectedDomain) return;
      setCfRecords(data.records ?? []);
      setCfLoadedFor(selectedDomain);
    } catch (e) {
      if (selectedRef.current !== selectedDomain) return;
      const msg = (e as Error).message;
      if (msg.includes('501') || msg.toLowerCase().includes('not configured') || msg.toLowerCase().includes('no dns provider')) {
        setCfNotConfigured(true);
      } else {
        setCfError(msg);
      }
    } finally {
      if (selectedRef.current === selectedDomain) setCfLoading(false);
    }
  }, [selectedDomain]);

  // One auto-attempt per selection: a failed auto-load must not re-arm this
  // effect (cfLoading toggles true→false around every attempt), or a deep
  // link like /dns?domain=… with a failing provider hammers the API in an
  // endless retry loop that also wipes the error/not-configured guidance on
  // every cycle. The latch is keyed by domain so switching selections re-arms
  // for the new domain, and the Load Records button still calls
  // handleLoadRecords directly, so manual retries are unaffected.
  const autoLoadAttemptedFor = useRef<string | null>(null);

  // Auto-load zone records when ?domain= URL param matches the selected domain.
  useEffect(() => {
    if (!selectedDomain || cfLoadedFor === selectedDomain || cfLoading) return;
    const urlDomain = new URLSearchParams(window.location.search).get('domain');
    if (urlDomain && urlDomain === selectedDomain) {
      if (autoLoadAttemptedFor.current === selectedDomain) return;
      autoLoadAttemptedFor.current = selectedDomain;
      handleLoadRecords();
    }
  }, [selectedDomain, cfLoadedFor, cfLoading, handleLoadRecords]);

  const handleSyncDNS = async () => {
    if (!selectedDomain) return;
    setSyncLoading(true);
    setSyncMsg('');
    setCfError('');
    try {
      const data = await syncDNS(selectedDomain);
      if (selectedRef.current !== selectedDomain) return;
      await handleLoadRecords(); // clears the message, so it is set after
      if (selectedRef.current !== selectedDomain) return;
      setSyncMsg(`${data.type ?? 'A'} record synced to ${data.ip}`);
      setSyncOthers(data.other_records ?? []);
    } catch (e) {
      if (selectedRef.current !== selectedDomain) return;
      const msg = (e as Error).message;
      if (msg.includes('501') || msg.toLowerCase().includes('not configured') || msg.toLowerCase().includes('no dns provider')) {
        setCfNotConfigured(true);
      } else {
        setCfError(msg);
      }
    } finally {
      if (selectedRef.current === selectedDomain) setSyncLoading(false);
    }
  };

  const handleDeleteRecord = async (rec: DNSRecord) => {
    if (!selectedDomain) return;
    const id = rec.id;
    // The record is removed at the DNS provider (live mail/web traffic) and
    // cannot be restored from here, so every other destructive action in the
    // dashboard asks first.
    const ok = await confirmAction({
      title: `Delete ${rec.type} record?`,
      message: `${rec.type} ${rec.name} → ${rec.content} will be removed from the DNS provider for ${selectedDomain}.`,
      confirmLabel: 'Delete',
      variant: 'danger',
    });
    if (!ok) return;
    setDeleteLoading(id);
    setCfError('');
    try {
      await deleteDNSRecord(selectedDomain, id);
      setCfRecords((prev) => prev.filter((r) => r.id !== id));
    } catch (e) {
      if (selectedRef.current === selectedDomain) setCfError((e as Error).message);
    } finally {
      setDeleteLoading(null);
    }
  };

  const startEdit = (rec: DNSRecord) => {
    setEditId(rec.id);
    setEditRec({ content: rec.content, ttl: rec.ttl === 1 ? '1' : String(rec.ttl), proxied: rec.proxied });
  };

  const handleUpdateRecord = async ({ id, type, name, priority }: DNSRecord) => {
    if (!selectedDomain) return;
    setEditLoading(true);
    setCfError('');
    try {
      const updated = await updateDNSRecord(selectedDomain, id, {
        type, name,
        content: editRec.content,
        ttl: Number(editRec.ttl) || 1,
        proxied: editRec.proxied,
        priority, // left out, the API stores 0 (F72989)
      });
      if (selectedRef.current !== selectedDomain) return;
      setCfRecords(prev => prev.map(r => r.id === id ? updated : r));
      setEditId(null);
    } catch (e) {
      if (selectedRef.current === selectedDomain) setCfError((e as Error).message);
    } finally {
      if (selectedRef.current === selectedDomain) setEditLoading(false);
    }
  };

  const handleCreateRecord = async () => {
    if (!selectedDomain || !newRec.name || !newRec.content) return;
    setAddLoading(true);
    setCfError('');
    try {
      const rec = await createDNSRecord(selectedDomain, {
        type: newRec.type,
        name: newRec.name,
        content: newRec.content,
        ttl: Number(newRec.ttl) || 1,
        proxied: newRec.proxied,
        priority: newRec.type === 'MX' || newRec.type === 'SRV' ? newRec.priority : 0,
      });
      if (selectedRef.current !== selectedDomain) return;
      setCfRecords((prev) => [...prev, rec]);
      setNewRec({ type: 'A', name: '', content: '', ttl: '1', proxied: false, priority: 10 });
      setShowAddForm(false);
    } catch (e) {
      if (selectedRef.current === selectedDomain) setCfError((e as Error).message);
    } finally {
      if (selectedRef.current === selectedDomain) setAddLoading(false);
    }
  };

  /* -- Render ------------------------------------------------------------ */

  return (
    <div className="space-y-6">
      {/* Header */}
      <div>
        <h1 className="text-2xl font-semibold tracking-tight text-foreground">DNS</h1>
        <p className="text-sm text-muted-foreground">
          Check whether a domain points to this server, and edit zone records when a DNS provider is configured.
        </p>
      </div>

      {/* Domain Selector */}
      <div className="rounded-lg border border-border bg-card p-5">
        <div className="mb-4 flex items-center gap-2">
          <Search size={16} className="text-muted-foreground" />
          <h2 className="text-base font-semibold text-foreground">Check Domain DNS</h2>
        </div>
        <div className="flex flex-col gap-4 sm:flex-row sm:items-end">
          <div className="flex-1">
            <label htmlFor="dns-domain" className="mb-1.5 block text-xs font-medium text-muted-foreground">
              Domain
            </label>
            {domainsLoading ? (
              <div className="flex h-10 items-center text-sm text-muted-foreground">
                Loading domains...
              </div>
            ) : (
              <select id="dns-domain"
                value={selectedDomain}
                onChange={(e) => changeDomain(e.target.value)}
                className="w-full rounded-md border border-border bg-background px-3 py-2 text-sm text-foreground outline-none focus:border-brand"
              >
                {domains.length === 0 && (
                  <option value="">No domains configured</option>
                )}
                {domains.map((d) => (
                  <option key={d.host} value={d.host}>
                    {d.host}
                  </option>
                ))}
              </select>
            )}
          </div>
          <button
            onClick={handleCheck}
            disabled={loading || !selectedDomain}
            className="flex items-center justify-center gap-2 rounded-md bg-primary px-4 py-2 text-sm font-medium text-primary-foreground transition hover:bg-primary-hover disabled:opacity-50"
          >
            {loading ? (
              <RefreshCw size={16} className="animate-spin" />
            ) : (
              <Waypoints size={16} />
            )}
            {loading ? 'Checking...' : 'Check DNS'}
          </button>
        </div>
      </div>

      {/* Error */}
      {error && (
        <div className="rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">{error}</div>
      )}

      {/* Results */}
      {result && (
        <>
          {/* Points Here Badge */}
          <div
            className={`flex items-center gap-3 rounded-lg border p-5 ${
              result.points_here
                ? 'border-emerald-500/30 bg-emerald-500/10'
                : 'border-red-500/30 bg-red-500/10'
            }`}
          >
            {result.points_here ? (
              <CheckCircle size={24} className="shrink-0 text-emerald-400" />
            ) : (
              <XCircle size={24} className="shrink-0 text-red-400" />
            )}
            <div>
              <h3
                className={`text-base font-semibold ${
                  result.points_here ? 'text-emerald-400' : 'text-red-400'
                }`}
              >
                {result.points_here
                  ? 'Points to this server'
                  : 'Does NOT point to this server'}
              </h3>
              <p className="text-sm text-muted-foreground">
                {result.points_here
                  ? `DNS records for ${result.domain} are correctly configured.`
                  : `DNS records for ${result.domain} do not resolve to this server's IP addresses.`}
              </p>
            </div>
          </div>

          {/* DNS error from lookup */}
          {result.error && (
            <div className="flex items-start gap-2 rounded-md bg-amber-500/10 px-4 py-3 text-sm text-amber-400">
              <AlertTriangle size={16} className="mt-0.5 shrink-0" />
              {result.error}
            </div>
          )}

          {/* Server IPs */}
          <div className="rounded-lg border border-border bg-card p-5">
            <div className="mb-3 flex items-center gap-2">
              <Server size={16} className="text-muted-foreground" />
              <h3 className="text-sm font-semibold text-card-foreground">Server IP Addresses</h3>
            </div>
            <div className="flex flex-wrap gap-2">
              {(result.server_ips ?? []).length > 0 ? (
                (result.server_ips ?? []).map((ip) => (
                  <span
                    key={ip}
                    className="rounded-md bg-background px-3 py-1.5 font-mono text-sm text-card-foreground"
                  >
                    {ip}
                  </span>
                ))
              ) : (
                <span className="text-sm text-muted-foreground">No server IPs detected</span>
              )}
            </div>
          </div>

          {/* DNS Records */}
          <div className="rounded-lg border border-border bg-card p-5">
            <div className="mb-4 flex items-center gap-2">
              <Globe size={16} className="text-muted-foreground" />
              <h3 className="text-sm font-semibold text-card-foreground">
                DNS Records for {result.domain}
              </h3>
            </div>
            <div className="grid grid-cols-1 gap-5 lg:grid-cols-2">
              <RecordSection label="A Records" records={result.a} />
              <RecordSection label="AAAA Records" records={result.aaaa} />
              {result.cname && (
                <div>
                  <h4 className="mb-1.5 text-xs font-medium text-muted-foreground">CNAME</h4>
                  <div className="rounded-md bg-background px-3 py-2 font-mono text-sm text-card-foreground">
                    {result.cname}
                  </div>
                </div>
              )}
              <RecordSection label="MX Records" records={result.mx} />
              <RecordSection label="NS Records" records={result.ns} />
              <RecordSection label="TXT Records" records={result.txt} />
            </div>

            {/* No records at all */}
            {!result.a?.length &&
              !result.aaaa?.length &&
              !result.cname &&
              !result.mx?.length &&
              !result.ns?.length &&
              !result.txt?.length && (
                <div className="py-8 text-center text-sm text-muted-foreground">
                  <Waypoints size={32} className="mx-auto mb-3 opacity-40" />
                  No DNS records found for this domain
                </div>
              )}
          </div>

          {/* Guidance if not pointing here */}
          {!result.points_here && (
            <div className="rounded-lg border border-border bg-card p-5">
              <div className="mb-3 flex items-center gap-2">
                <AlertTriangle size={16} className="text-amber-400" />
                <h3 className="text-sm font-semibold text-card-foreground">How to Fix</h3>
              </div>
              <div className="space-y-2 text-sm text-muted-foreground">
                <p>
                  To point <span className="font-mono text-foreground">{result.domain}</span> to
                  this server, update the DNS records at your domain registrar:
                </p>
                <ol className="ml-4 list-decimal space-y-1">
                  <li>
                    Log in to your domain registrar or DNS provider.
                  </li>
                  <li>
                    Create or update an <strong className="text-card-foreground">A record</strong>{' '}
                    pointing to{' '}
                    {(result.server_ips ?? []).length > 0 ? (
                      <span className="font-mono text-foreground">
                        {result.server_ips[0]}
                      </span>
                    ) : (
                      "this server's IP"
                    )}
                    .
                  </li>
                  {(result.server_ips ?? []).some((ip) => ip.includes(':')) && (
                    <li>
                      Optionally add an <strong className="text-card-foreground">AAAA record</strong>{' '}
                      for IPv6 support.
                    </li>
                  )}
                  <li>
                    Wait for DNS propagation (usually 5 minutes to 48 hours).
                  </li>
                  <li>
                    Come back here and run the check again.
                  </li>
                </ol>
              </div>
            </div>
          )}
        </>
      )}

      {/* ================================================================== */}
      {/* DNS Records (Cloudflare)                                           */}
      {/* ================================================================== */}
      {selectedDomain && (
        <div className="rounded-lg border border-border bg-card p-5">
          <div className="mb-4 flex flex-wrap items-center justify-between gap-3">
            <div className="flex items-center gap-2">
              <Cloud size={16} className="text-muted-foreground" />
              <h2 className="text-base font-semibold text-foreground">
                DNS Zone Editor
              </h2>
            </div>
            <div className="flex items-center gap-2">
              <button
                onClick={handleSyncDNS}
                disabled={syncLoading || cfNotConfigured}
                className="flex items-center gap-1.5 rounded-md border border-border bg-card px-3 py-2 text-sm font-medium text-card-foreground transition hover:bg-accent disabled:opacity-50"
              >
                {syncLoading ? (
                  <RefreshCw size={14} className="animate-spin" />
                ) : (
                  <Shield size={14} />
                )}
                Sync A Record
              </button>
              <button
                onClick={handleLoadRecords}
                disabled={cfLoading}
                className="flex items-center gap-1.5 rounded-md bg-primary px-3 py-2 text-sm font-medium text-primary-foreground transition hover:bg-primary-hover disabled:opacity-50"
              >
                {cfLoading ? (
                  <RefreshCw size={14} className="animate-spin" />
                ) : (
                  <RefreshCw size={14} />
                )}
                Load Records
              </button>
            </div>
          </div>

          {/* Sync success message */}
          {syncMsg && (
            <div className="mb-4 flex items-center gap-2 rounded-md bg-emerald-500/10 px-4 py-2.5 text-sm text-emerald-400">
              <CheckCircle size={16} className="shrink-0" />
              {syncMsg}
            </div>
          )}
          {syncMsg && syncOthers.length > 0 && (
            <div className="mb-4 rounded-md bg-amber-500/10 px-4 py-2.5 text-sm text-amber-400">
              {`This name also has ${syncMsg.split(' ')[0]} records for ${syncOthers.join(', ')}. Part of its visitors go there: delete them below unless that is intended.`}
            </div>
          )}

          {/* Not configured message */}
          {cfNotConfigured && (
            <div className="flex items-start gap-3 rounded-md bg-amber-500/10 px-4 py-3 text-sm text-amber-400">
              <Settings size={16} className="mt-0.5 shrink-0" />
              <div>
                <p className="font-medium">DNS provider not configured</p>
                <p className="mt-1 text-muted-foreground">
                  Configure your DNS provider (Cloudflare, Hetzner, DigitalOcean, or Route53) in{' '}
                  <RouterLink
                    to="/settings"
                    className="font-medium text-brand underline"
                  >
                    Settings &rarr; ACME
                  </RouterLink>{' '}
                  to manage DNS records from here.
                </p>
              </div>
            </div>
          )}

          {/* CF error */}
          {cfError && (
            <div className="mb-4 rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">
              {cfError}
            </div>
          )}

          {/* Records table */}
          {cfRecords.length > 0 && (
            <div className="mb-4 overflow-x-auto">
              <table className="w-full text-left text-sm">
                <thead>
                  <tr className="border-b border-border text-xs text-muted-foreground">
                    <th className="pb-2 pr-4 font-medium">Type</th>
                    <th className="pb-2 pr-4 font-medium">Name</th>
                    <th className={`${editId ? '' : 'hidden'} pb-2 pr-4 font-medium md:table-cell`}>Content</th>
                    <th className={`${editId ? '' : 'hidden'} pb-2 pr-4 font-medium md:table-cell`}>TTL</th>
                    <th className={`${editId ? '' : 'hidden'} pb-2 pr-4 font-medium md:table-cell`}>Proxied</th>
                    <th className="pb-2 font-medium">Actions</th>
                  </tr>
                </thead>
                <tbody>
                  {cfRecords.map((rec) => (
                    <tr key={rec.id} className="border-b border-border/50">
                      <td className="py-2.5 pr-4">
                        <span className="rounded bg-accent px-1.5 py-0.5 font-mono text-xs text-card-foreground">
                          {rec.type}
                        </span>
                      </td>
                      <td className="py-2.5 pr-4 font-mono text-card-foreground">
                        <span className="break-all">{rec.name}</span>
                        {!editId && <p className="mt-1 wrap-anywhere font-sans text-xs text-muted-foreground md:hidden">{`${rec.content} · ${rec.ttl === 1 ? 'Auto' : `${rec.ttl}s`}${rec.proxied ? ' · proxied' : ''}`}</p>}
                      </td>
                      <td className={`${editId ? '' : 'hidden'} max-w-[200px] py-2.5 pr-4 md:table-cell`}>
                        {editId === rec.id ? (
                          <input aria-label={`Content of ${rec.name}`}
                            type="text" value={editRec.content}
                            onChange={e => setEditRec({ ...editRec, content: e.target.value })}
                            className="w-full rounded border border-brand bg-background px-2 py-1 font-mono text-sm text-foreground outline-none"
                            autoFocus
                          />
                        ) : (
                          <button type="button" className="block max-w-full truncate text-left font-mono text-card-foreground hover:text-brand" title={rec.content} onClick={() => startEdit(rec)}>
                            {rec.content}
                          </button>
                        )}
                      </td>
                      <td className={`${editId ? '' : 'hidden'} py-2.5 pr-4 md:table-cell`}>
                        {editId === rec.id ? (
                          <input aria-label={`TTL of ${rec.name}`}
                            type="text" value={editRec.ttl}
                            onChange={e => setEditRec({ ...editRec, ttl: e.target.value })}
                            className="w-16 rounded border border-border bg-background px-2 py-1 text-sm text-foreground outline-none"
                          />
                        ) : (
                          <span className="text-muted-foreground">{rec.ttl === 1 ? 'Auto' : `${rec.ttl}s`}</span>
                        )}
                      </td>
                      <td className={`${editId ? '' : 'hidden'} py-2.5 pr-4 md:table-cell`}>
                        {editId === rec.id ? (
                          <input aria-label={`Proxy ${rec.name} through Cloudflare`} type="checkbox" checked={editRec.proxied} onChange={e => setEditRec({ ...editRec, proxied: e.target.checked })} />
                        ) : rec.proxied ? (
                          <span className="text-foreground">Yes</span>
                        ) : (
                          <span className="text-muted-foreground">No</span>
                        )}
                      </td>
                      <td className="py-2.5">
                        {editId === rec.id ? (
                          <div className="flex items-center gap-1">
                            <button
                              onClick={() => handleUpdateRecord(rec)}
                              disabled={editLoading}
                              className="flex items-center gap-1 rounded-md px-2.5 py-1.5 text-xs text-emerald-400 transition hover:bg-emerald-500/10 disabled:opacity-50"
                            >
                              {editLoading ? <RefreshCw size={14} className="animate-spin" /> : <Check size={14} />}
                              Save
                            </button>
                            <button onClick={() => setEditId(null)} aria-label="Cancel editing" className="rounded-md px-2.5 py-1.5 text-xs text-muted-foreground hover:text-foreground">
                              <X size={14} />
                            </button>
                          </div>
                        ) : (
                          <div className="flex items-center gap-1">
                            <button
                              onClick={() => startEdit(rec)}
                              className="flex items-center gap-1 rounded-md px-2.5 py-1.5 text-xs text-brand transition hover:bg-brand/10"
                            >
                              <Pencil size={14} /> <span className="sr-only sm:not-sr-only">Edit</span>
                            </button>
                            <button
                              onClick={() => handleDeleteRecord(rec)}
                              disabled={deleteLoading === rec.id}
                              className="flex items-center gap-1 rounded-md px-2.5 py-1.5 text-xs text-red-400 transition hover:bg-red-500/10 disabled:opacity-50"
                            >
                              {deleteLoading === rec.id ? <RefreshCw size={14} className="animate-spin" /> : <Trash2 size={14} />}
                              <span className="sr-only sm:not-sr-only">Delete</span>
                            </button>
                          </div>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}

          {/* Pre-load prompt vs zero-record empty state */}
          {!cfLoading && !cfNotConfigured && !cfError && cfRecords.length === 0 && (
            cfLoadedFor === selectedDomain ? (
              <div className="py-6 text-center text-sm text-muted-foreground">
                Zone has no DNS records yet. Use &ldquo;Add Record&rdquo; below to create one.
              </div>
            ) : (
              <div className="py-6 text-center text-sm text-muted-foreground">
                Click &ldquo;Load Records&rdquo; to fetch DNS records from your DNS provider
              </div>
            )
          )}

          {/* Add record form */}
          {!cfNotConfigured && (
            <div>
              {!showAddForm ? (
                <button
                  onClick={() => setShowAddForm(true)}
                  className="flex items-center gap-1.5 rounded-md border border-dashed border-border px-3 py-2 text-xs text-muted-foreground transition hover:border-foreground/30 hover:text-card-foreground"
                >
                  <Plus size={14} />
                  Add Record
                </button>
              ) : (
                <div className="rounded-md border border-border bg-background p-4">
                  <h4 className="mb-3 text-xs font-medium text-muted-foreground">
                    New DNS Record
                  </h4>
                  <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-6">
                    {/* Type */}
                    <div>
                      <label htmlFor="dns-type" className="mb-1 block text-xs text-muted-foreground">Type</label>
                      <select id="dns-type"
                        value={newRec.type}
                        onChange={(e) => setNewRec({ ...newRec, type: e.target.value })}
                        className="w-full rounded-md border border-border bg-card px-2 py-1.5 text-sm text-foreground outline-none focus:border-brand"
                      >
                        <option value="A">A</option>
                        <option value="AAAA">AAAA</option>
                        <option value="CNAME">CNAME</option>
                        <option value="MX">MX</option>
                        <option value="TXT">TXT</option>
                        <option value="NS">NS</option>
                        <option value="SRV">SRV</option>
                        <option value="CAA">CAA</option>
                      </select>
                    </div>

                    {/* Name */}
                    <div className="lg:col-span-2">
                      <label htmlFor="dns-name" className="mb-1 block text-xs text-muted-foreground">Name</label>
                      <input id="dns-name"
                        type="text"
                        value={newRec.name}
                        onChange={(e) => setNewRec({ ...newRec, name: e.target.value })}
                        placeholder="@ or subdomain"
                        className="w-full rounded-md border border-border bg-card px-2 py-1.5 text-sm text-foreground outline-none focus:border-brand"
                      />
                    </div>

                    {/* Content */}
                    <div className="lg:col-span-2">
                      <label htmlFor="dns-content" className="mb-1 block text-xs text-muted-foreground">Content</label>
                      <input id="dns-content"
                        type="text"
                        value={newRec.content}
                        onChange={(e) => setNewRec({ ...newRec, content: e.target.value })}
                        placeholder="IP address or value"
                        className="w-full rounded-md border border-border bg-card px-2 py-1.5 text-sm text-foreground outline-none focus:border-brand"
                      />
                    </div>

                    {/* TTL */}
                    <div>
                      <label htmlFor="dns-ttl" className="mb-1 block text-xs text-muted-foreground">TTL</label>
                      <input id="dns-ttl"
                        type="text"
                        value={newRec.ttl}
                        onChange={(e) => setNewRec({ ...newRec, ttl: e.target.value })}
                        placeholder="1 = Auto"
                        className="w-full rounded-md border border-border bg-card px-2 py-1.5 text-sm text-foreground outline-none focus:border-brand"
                      />
                    </div>
                  </div>

                  {(newRec.type === 'MX' || newRec.type === 'SRV') && (
                    <div className="mt-3 w-28">
                      <label htmlFor="dns-new-priority" className="mb-1 block text-xs text-muted-foreground">Priority</label>
                      <input
                        id="dns-new-priority"
                        type="number"
                        min={0}
                        max={65535}
                        value={newRec.priority}
                        onChange={(e) => setNewRec({ ...newRec, priority: Math.max(0, Number(e.target.value) || 0) })}
                        className="w-full rounded-md border border-border bg-card px-2 py-1.5 text-sm text-foreground outline-none focus:border-brand"
                      />
                    </div>
                  )}

                  {/* Proxied toggle + action buttons */}
                  <div className="mt-3 flex flex-wrap items-center justify-between gap-3">
                    <label className="flex items-center gap-2 text-sm text-muted-foreground">
                      <input
                        type="checkbox"
                        checked={newRec.proxied}
                        onChange={(e) => setNewRec({ ...newRec, proxied: e.target.checked })}
                        className="rounded border-border bg-card"
                      />
                      Proxied (orange cloud)
                    </label>
                    <div className="flex gap-2">
                      <button
                        onClick={() => {
                          setShowAddForm(false);
                          setNewRec({ type: 'A', name: '', content: '', ttl: '1', proxied: false, priority: 10 });
                        }}
                        className="rounded-md px-3 py-1.5 text-xs text-muted-foreground transition hover:text-foreground"
                      >
                        Cancel
                      </button>
                      <button
                        onClick={handleCreateRecord}
                        disabled={addLoading || !newRec.name || !newRec.content}
                        className="flex items-center gap-1.5 rounded-md bg-primary px-4 py-1.5 text-xs font-medium text-primary-foreground transition hover:bg-primary-hover disabled:opacity-50"
                      >
                        {addLoading ? (
                          <RefreshCw size={14} className="animate-spin" />
                        ) : (
                          <Plus size={14} />
                        )}
                        Create Record
                      </button>
                    </div>
                  </div>
                </div>
              )}
            </div>
          )}
        </div>
      )}
    </div>
  );
}
