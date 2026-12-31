import { useState, useCallback, useEffect } from 'react';
import { RefreshCw, Play, Square, RotateCw, CheckCircle, XCircle } from 'lucide-react';
import { usePolling } from '@/hooks/usePolling';
import { useConfirm } from '@/components/useConfirm';
import {
  fetchServices,
  startService,
  stopService,
  restartService,
  type SystemService,
} from '@/lib/api';

export default function Services() {
  const { confirmAction } = useConfirm();
  const [services, setServices] = useState<SystemService[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [actionLoading, setActionLoading] = useState<Record<string, string>>({});
  const [status, setStatus] = useState<{ ok: boolean; message: string } | null>(null);

  const load = useCallback(async () => {
    try {
      const data = await fetchServices();
      setServices(data ?? []);
      setError('');
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setLoading(false);
    }
  }, []);

  usePolling(load, 10_000);

  // Auto-dismiss success toast after 4s. Without this, the green banner
  // for a long-finished action sat on top of the page across many 10s
  // poll refreshes. Errors stay until the next user action so they are
  // not missed.
  useEffect(() => {
    if (status?.ok) {
      const id = window.setTimeout(() => setStatus(s => s === status ? null : s), 4000);
      return () => window.clearTimeout(id);
    }
  }, [status]);

  const handleAction = async (name: string, action: 'start' | 'stop' | 'restart') => {
    setActionLoading((prev) => ({ ...prev, [name]: action }));
    setStatus(null);
    try {
      if (action === 'start') await startService(name);
      else if (action === 'stop') await stopService(name);
      else await restartService(name);
      setStatus({ ok: true, message: `Service "${name}" ${action} succeeded` });
      await load();
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
    } finally {
      setActionLoading((prev) => {
        const next = { ...prev };
        delete next[name];
        return next;
      });
    }
  };

  const requestServiceAction = async (name: string, action: 'stop' | 'restart') => {
    const ok = await confirmAction({
      title: `${action === 'stop' ? 'Stop' : 'Restart'} Service`,
      message: (
        <>
          {action === 'stop' ? 'Stopping' : 'Restarting'} <strong>{name}</strong> may cause downtime for sites depending on it.
        </>
      ),
      confirmLabel: action === 'stop' ? 'Stop' : 'Restart',
      variant: action === 'stop' ? 'danger' : 'warning',
    });
    if (ok) await handleAction(name, action);
  };

  if (loading) {
    return (
      <div className="flex h-96 items-center justify-center text-muted-foreground">
        Loading services...
      </div>
    );
  }

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-foreground">Services</h1>
          <p className="text-sm text-muted-foreground">System services management</p>
        </div>
        <button
          onClick={load}
          className="flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent"
        >
          <RefreshCw size={16} /> Refresh
        </button>
      </div>

      {/* Status messages */}
      {status && (
        <div
          className={`flex items-center gap-2 rounded-md px-4 py-3 text-sm ${
            status.ok ? 'bg-emerald-500/10 text-emerald-400' : 'bg-red-500/10 text-red-400'
          }`}
        >
          {status.ok ? <CheckCircle size={16} className="shrink-0" /> : <XCircle size={16} className="shrink-0" />}
          {status.message}
        </div>
      )}

      {error && (
        <div className="rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">{error}</div>
      )}

      {/* Services Table */}
      <div className="rounded-lg border border-border bg-card">
        <div className="border-b border-border px-5 py-4">
          <h2 className="text-base font-semibold text-foreground">
            Services ({services.length})
          </h2>
        </div>
        <div className="overflow-x-auto">
          <table className="w-full text-left text-sm">
            <thead>
              <tr className="border-b border-border text-xs text-muted-foreground">
                <th className="px-5 py-3 font-medium">Service</th>
                <th className="px-5 py-3 font-medium">Status</th>
                <th className="hidden px-5 py-3 font-medium md:table-cell">Starts at boot</th>
                <th className="px-5 py-3 font-medium text-right">Actions</th>
              </tr>
            </thead>
            <tbody>
              {services.map((svc) => (
                <tr
                  key={svc.name}
                  className="border-b border-border/50 text-card-foreground transition hover:bg-accent/30"
                >
                  <td className="px-5 py-3">
                    <span className="font-medium text-foreground">{svc.display || svc.name}</span>
                  </td>
                  <td className="px-5 py-3">
                    <span className="flex items-center gap-2">
                      <span
                        className={`inline-block h-2 w-2 rounded-full ${
                          svc.running ? 'bg-emerald-400' : 'bg-muted-foreground/50'
                        }`}
                      />
                      <span className={svc.running ? 'text-emerald-400' : 'text-muted-foreground'}>
                        {svc.running ? 'Running' : 'Stopped'}
                      </span>
                    </span>
                  </td>
                  <td className="hidden px-5 py-3 text-muted-foreground md:table-cell">{svc.enabled ? 'Yes' : 'No'}</td>
                  <td className="px-5 py-3">
                    <div className="flex items-center justify-end gap-2">
                      {svc.running ? (
                        <>
                          <button
                            onClick={() => requestServiceAction(svc.name, 'restart')}
                            disabled={!!actionLoading[svc.name]}
                            className="flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent disabled:opacity-50"
                            title="Restart service"
                          >
                            {actionLoading[svc.name] === 'restart' ? <RefreshCw size={16} className="animate-spin" /> : <RotateCw size={16} />}
                            <span className="sr-only sm:not-sr-only">Restart</span>
                          </button>
                          <button
                            onClick={() => requestServiceAction(svc.name, 'stop')}
                            disabled={!!actionLoading[svc.name]}
                            className="flex items-center gap-2 rounded-md px-3 py-2 text-sm text-red-400 hover:bg-red-500/10 disabled:opacity-50"
                            title="Stop service"
                          >
                            {actionLoading[svc.name] === 'stop' ? <RefreshCw size={16} className="animate-spin" /> : <Square size={16} />}
                            <span className="sr-only sm:not-sr-only">Stop</span>
                          </button>
                        </>
                      ) : (
                        <button
                          onClick={() => handleAction(svc.name, 'start')}
                          disabled={!!actionLoading[svc.name]}
                          className="flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent disabled:opacity-50"
                          title="Start service"
                        >
                          {actionLoading[svc.name] === 'start' ? <RefreshCw size={16} className="animate-spin" /> : <Play size={16} />}
                          <span className="sr-only sm:not-sr-only">Start</span>
                        </button>
                      )}
                    </div>
                  </td>
                </tr>
              ))}
              {services.length === 0 && !error && (
                <tr>
                  <td colSpan={4} className="px-5 py-12 text-center text-muted-foreground">
                    No services found.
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
