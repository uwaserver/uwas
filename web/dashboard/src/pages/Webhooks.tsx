import { useState, useEffect, useCallback } from 'react';
import { Webhook, Plus, Trash2, RefreshCw, Send, Check } from 'lucide-react';
import { fetchWebhooks, createWebhook, deleteWebhook, testWebhook, fetchFeatures, type WebhookEntry, type FeatureStatus } from '@/lib/api';
import FeatureBanner from '@/components/FeatureBanner';
import { useLoadEffect } from '@/hooks/useLoadEffect';

const EVENT_TYPES = [
  'domain.add', 'domain.delete', 'domain.update',
  'cert.renewed', 'cert.expiry',
  'backup.completed', 'backup.failed',
  'php.crashed', 'cron.failed',
  'login.success', 'login.failed',
];

export default function Webhooks() {
  const [webhooks, setWebhooks] = useState<WebhookEntry[]>([]);
  const [loading, setLoading] = useState(true);
  // The list never loaded: an empty one must not read "none configured" (F73735).
  const [loadFailed, setLoadFailed] = useState(false);
  const [error, setError] = useState('');
  const [status, setStatus] = useState('');
  const [showForm, setShowForm] = useState(false);
  const [url, setUrl] = useState('');
  const [secret, setSecret] = useState('');
  const [events, setEvents] = useState<string[]>([]);
  const [adding, setAdding] = useState(false);
  const [testing, setTesting] = useState<number | null>(null);
  const [confirmDelete, setConfirmDelete] = useState<number | null>(null);
  const [featureStatus, setFeatureStatus] = useState<FeatureStatus | null>(null);

  useEffect(() => {
    fetchFeatures().then(f => setFeatureStatus(f.webhooks ?? null)).catch(() => {});
  }, []);

  const load = useCallback(async () => {
    try {
      const data = await fetchWebhooks();
      setWebhooks(data ?? []);
      setLoadFailed(false);
      setError('');
    } catch (e) { setLoadFailed(true); setError((e as Error).message); }
    finally { setLoading(false); }
  }, []);

  useLoadEffect(load);

  // Auto-dismiss success toast — page is static (no polling) so without this
  // the message lingers until the next action overwrites it.
  const showStatus = useCallback((msg: string) => {
    setStatus(msg);
    setTimeout(() => setStatus(s => (s === msg ? '' : s)), 5000);
  }, []);

  const handleCreate = async () => {
    if (!url) return;
    setAdding(true);
    try {
      await createWebhook({ url, secret: secret || undefined, events: events.length > 0 ? events : undefined, enabled: true });
      setUrl(''); setSecret(''); setEvents([]); setShowForm(false);
      showStatus('Webhook created');
      await load();
    } catch (e) { setError((e as Error).message); }
    finally { setAdding(false); }
  };

  const handleDelete = async (idx: number) => {
    const target = webhooks[idx];
    if (!target) return;
    try {
      // The server deletes by list POSITION (webhook_handlers.go parses the
      // {id} path segment with strconv.Atoi and removes Global.Webhooks[idx]),
      // and this page loads the list once and never polls — a stale render
      // index (second tab, another admin, API scripts; the PIN prompt
      // widens the window) would remove whatever webhook now sits at that
      // position. Re-resolve the target's current position right before
      // deleting, and treat a vanished target as a no-op.
      const fresh = await fetchWebhooks();
      // Every field counts: webhooks may share a URL and differ in the rest (F73054).
      const freshIdx = fresh.findIndex(w => JSON.stringify(w) === JSON.stringify(target));
      if (freshIdx === -1) {
        setConfirmDelete(null);
        showStatus('Webhook was already removed — list refreshed');
        await load();
        return;
      }
      await deleteWebhook(freshIdx);
      setConfirmDelete(null);
      showStatus('Webhook deleted');
      await load();
    } catch (e) { setError((e as Error).message); }
  };

  const handleTest = async (idx: number, whUrl: string) => {
    setTesting(idx);
    try {
      const res = await testWebhook(whUrl);
      showStatus(res.message || 'Test event fired');
    } catch (e) { setError((e as Error).message); }
    finally { setTesting(null); }
  };

  const toggleEvent = (ev: string) => {
    setEvents(prev => prev.includes(ev) ? prev.filter(e => e !== ev) : [...prev, ev]);
  };

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-foreground">Webhooks</h1>
          <p className="mt-1 text-sm text-muted-foreground">Receive notifications when events occur (domain changes, backups, cert renewals, etc.)</p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {!showForm && (
            <button onClick={() => setShowForm(true)} className="flex items-center gap-2 rounded-md bg-primary px-3 py-2 text-sm font-medium text-primary-foreground hover:bg-primary-hover">
              <Plus size={16} /> Add Webhook
            </button>
          )}
          <button onClick={load} className="flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent">
            <RefreshCw size={16} /> Refresh
          </button>
        </div>
      </div>

      <FeatureBanner feature="webhooks" status={featureStatus} label="Webhook delivery" />

      {error && <div className="rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">{error}</div>}
      {status && <div className="rounded-md bg-emerald-500/10 px-4 py-3 text-sm text-emerald-400 flex items-center gap-2"><Check size={14} />{status}</div>}

      {/* Add form */}
      {showForm && (
        <div className="rounded-lg border border-border bg-card p-5">
          <h2 className="mb-4 text-base font-semibold text-foreground">New webhook</h2>
          <div className="space-y-4">
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
              <div>
                <label htmlFor="webhook-url" className="mb-1.5 block text-xs font-medium text-muted-foreground">URL</label>
                <input id="webhook-url" type="url" value={url} onChange={e => setUrl(e.target.value)} placeholder="https://example.com/webhook"
                  className="w-full rounded-md border border-border bg-background px-3 py-2.5 text-sm text-foreground outline-none placeholder:text-muted-foreground focus:border-brand" />
              </div>
              <div>
                <label htmlFor="webhook-secret" className="mb-1.5 block text-xs font-medium text-muted-foreground">Secret (HMAC-SHA256)</label>
                <input id="webhook-secret" type="text" value={secret} onChange={e => setSecret(e.target.value)} placeholder="Optional signing secret"
                  className="w-full rounded-md border border-border bg-background px-3 py-2.5 text-sm text-foreground outline-none placeholder:text-muted-foreground focus:border-brand" />
              </div>
            </div>
            <div>
              <p id="webhook-events" className="mb-1.5 text-xs font-medium text-muted-foreground">Events (none selected = all)</p>
              <div role="group" aria-labelledby="webhook-events" className="flex flex-wrap gap-2">
                {EVENT_TYPES.map(ev => (
                  <button key={ev} onClick={() => toggleEvent(ev)} aria-pressed={events.includes(ev)}
                    className={`rounded-full px-3 py-1 text-xs font-medium transition ${events.includes(ev) ? 'bg-brand/20 text-brand border border-brand/30' : 'bg-muted text-muted-foreground border border-border hover:text-foreground'}`}>
                    {ev}
                  </button>
                ))}
              </div>
            </div>
            <div className="flex gap-2">
              <button onClick={handleCreate} disabled={adding || !url}
                className="flex items-center gap-1.5 rounded-md bg-primary px-4 py-2 text-sm font-medium text-primary-foreground hover:bg-primary-hover disabled:opacity-50">
                {adding ? <RefreshCw size={14} className="animate-spin" /> : <Plus size={14} />} Create
              </button>
              <button onClick={() => { setShowForm(false); setUrl(''); setSecret(''); setEvents([]); }}
                className="rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent">Cancel</button>
            </div>
          </div>
        </div>
      )}

      {/* Webhook list */}
      {loading ? (
        <div className="text-center text-sm text-muted-foreground py-12">Loading...</div>
      ) : webhooks.length === 0 ? !loadFailed && (
        <div className="rounded-lg border border-border bg-card px-6 py-12 text-center">
          <Webhook size={40} className="mx-auto mb-3 text-muted-foreground" />
          <p className="text-card-foreground font-medium">No webhooks configured</p>
          <p className="text-sm text-muted-foreground mt-1">Add a webhook to receive event notifications.</p>
        </div>
      ) : (
        <ul className="divide-y divide-border rounded-lg border border-border bg-card">
          {webhooks.map((wh, idx) => (
            <li key={idx} className="flex flex-wrap items-center justify-between gap-3 px-5 py-4">
              <div className="min-w-0 flex-1 basis-64">
                <div className="flex items-center gap-2">
                  <p className="truncate font-mono text-sm text-foreground" title={wh.url}>{wh.url}</p>
                  {!wh.enabled && <span className="shrink-0 rounded-full bg-muted px-2 py-0.5 text-xs font-medium text-muted-foreground">Disabled</span>}
                </div>
                <p className="mt-1 text-xs text-muted-foreground">
                  {/* Never render the raw HMAC secret: anyone who sees the
                      screen could then sign events with it. */}
                  {wh.secret ? 'Signed with a secret' : 'Not signed'} · {wh.retry || 3} retries · {wh.events?.length ? wh.events.join(', ') : 'all events'}
                </p>
              </div>
              <div className="flex items-center gap-2">
                <button onClick={() => handleTest(idx, wh.url)} disabled={testing === idx}
                  className="flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent disabled:opacity-50">
                  {testing === idx ? <RefreshCw size={16} className="animate-spin" /> : <Send size={16} />} Test
                </button>
                {confirmDelete === idx ? (
                  <span className="flex items-center gap-2">
                    <span className="text-xs text-red-400">Delete?</span>
                    <button onClick={() => handleDelete(idx)} className="rounded-md bg-red-600 px-3 py-2 text-sm font-medium text-white hover:bg-red-700">Yes</button>
                    <button onClick={() => setConfirmDelete(null)} className="rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent">No</button>
                  </span>
                ) : (
                  <button onClick={() => setConfirmDelete(idx)} className="flex items-center gap-2 rounded-md px-3 py-2 text-sm text-red-400 hover:bg-red-500/10">
                    <Trash2 size={16} /> Delete
                  </button>
                )}
              </div>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
