import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import {
  backupAllSoftware,
  backupSoftware,
  checkSoftwarePort,
  fetchSoftwareInstances,
  fetchSoftwareTemplates,
  fetchSoftwareLogs,
  fetchSoftwareMonitor,
  fetchSoftwareMonitorSummary,
  fetchSoftwareProcesses,
  fetchSoftwareBackups,
  connectSoftwareDomain,
  deleteSoftware,
  deleteSoftwareBackup,
  disconnectSoftwareDomain,
  installSoftware,
  restoreSoftwareBackup,
  restartSoftware,
  startSoftware,
  stopSoftware,
  updateAllSoftware,
  updateSoftware,
  type SoftwarePortCheck,
  type SoftwareMonitor,
  type SoftwareMonitorSummary,
  type SoftwareProcessInfo,
  type SoftwareBackupInfo,
  type SoftwareInstance,
  type SoftwareTemplate,
} from '@/lib/api';
import { Activity, Box, CheckCircle, DatabaseBackup, Download, FileText, Gauge, Globe, HardDrive, Link, Play, RefreshCw, Square, Trash2, Unlink, X } from 'lucide-react';
import { useLoadEffect } from '@/hooks/useLoadEffect';

const secretKeys: Record<string, string[]> = {
  'adminer-postgres': ['POSTGRES_DB', 'POSTGRES_USER', 'POSTGRES_PASSWORD'],
  postgres: ['POSTGRES_DB', 'POSTGRES_USER', 'POSTGRES_PASSWORD'],
  mysql: ['MYSQL_DATABASE', 'MYSQL_USER', 'MYSQL_PASSWORD', 'MYSQL_ROOT_PASSWORD'],
  mariadb: ['MARIADB_DATABASE', 'MARIADB_USER', 'MARIADB_PASSWORD', 'MARIADB_ROOT_PASSWORD'],
  minio: ['MINIO_ROOT_USER', 'MINIO_ROOT_PASSWORD'],
};

function formatBytes(n: number): string {
  if (!n) return '0 B';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let value = n;
  let i = 0;
  while (value >= 1024 && i < units.length - 1) {
    value /= 1024;
    i++;
  }
  return `${value >= 10 || i === 0 ? value.toFixed(0) : value.toFixed(1)} ${units[i]}`;
}

function statusBadgeClass(status?: string): string {
  if (status === 'running') return 'bg-emerald-500/15 text-emerald-400';
  if (status === 'needs-compose' || status === 'restarting') return 'bg-amber-500/15 text-amber-300';
  if (status === 'unknown') return 'bg-red-500/10 text-red-300';
  return 'bg-slate-500/15 text-muted-foreground';
}

function statusLabel(status?: string): string {
  if (status === 'needs-compose') return 'needs Docker Compose';
  return status || 'unknown';
}

export default function SoftwareLibrary() {
  const [templates, setTemplates] = useState<SoftwareTemplate[]>([]);
  const [instances, setInstances] = useState<SoftwareInstance[]>([]);
  const [selected, setSelected] = useState<SoftwareTemplate | null>(null);
  const [form, setForm] = useState({ name: '', host_port: '', domain: '', env: {} as Record<string, string> });
  const [busy, setBusy] = useState('');
  const [status, setStatus] = useState<{ ok: boolean; message: string } | null>(null);
  // The server's answer, keyed by template and typed port so a result for an
  // earlier value is never shown for the current one.
  const [portCheckFor, setPortCheckFor] = useState<{ key: string; result: SoftwarePortCheck } | null>(null);
  const [summary, setSummary] = useState<SoftwareMonitorSummary | null>(null);
  const [logsFor, setLogsFor] = useState('');
  const [logs, setLogs] = useState('');
  const [monitorFor, setMonitorFor] = useState('');
  const [monitor, setMonitor] = useState<SoftwareMonitor | null>(null);
  const [processes, setProcesses] = useState<SoftwareProcessInfo[]>([]);
  const [processesError, setProcessesError] = useState('');
  const [backups, setBackups] = useState<SoftwareBackupInfo[]>([]);
  // Passwords the server made up for the last install; it tells them once (F73244).
  const [generated, setGenerated] = useState<{ name: string; env: Record<string, string> } | null>(null);
  const [domainFor, setDomainFor] = useState<SoftwareInstance | null>(null);
  const [domainValue, setDomainValue] = useState('');

  const load = useCallback(async () => {
    const [tpls, inst, mon] = await Promise.all([fetchSoftwareTemplates(), fetchSoftwareInstances(), fetchSoftwareMonitorSummary()]);
    setTemplates(tpls ?? []);
    setInstances(inst ?? []);
    setSummary(mon ?? null);
  }, []);

  const initialLoad = useCallback(
    () => load().catch(e => setStatus({ ok: false, message: (e as Error).message })),
    [load],
  );
  useLoadEffect(initialLoad);

  const grouped = useMemo(() => {
    const out: Record<string, SoftwareTemplate[]> = {};
    for (const tpl of templates) {
      if (!out[tpl.category]) out[tpl.category] = [];
      out[tpl.category].push(tpl);
    }
    return out;
  }, [templates]);

  const openInstall = (tpl: SoftwareTemplate) => {
    const env: Record<string, string> = {};
    for (const [k, v] of Object.entries(tpl.env ?? {})) env[k] = v;
    setSelected(tpl);
    setForm({
      name: tpl.id,
      host_port: '',
      domain: '',
      env,
    });
    setStatus(null);
  };

  const rawPort = form.host_port.trim();
  const parsedPort = rawPort ? parseInt(rawPort, 10) : undefined;
  const portInvalid = rawPort !== '' && (!parsedPort || parsedPort < 1 || parsedPort > 65535);
  const portCheckKey = selected?.has_web ? `${selected.id}|${rawPort}` : '';

  useEffect(() => {
    if (!selected?.has_web || portInvalid) return;
    const key = `${selected.id}|${rawPort}`;
    let cancelled = false;
    const timer = window.setTimeout(() => {
      checkSoftwarePort(parsedPort, selected.default_port)
        .then(result => {
          if (!cancelled) setPortCheckFor({ key, result });
        })
        .catch(e => {
          if (!cancelled) setPortCheckFor({ key, result: { port: parsedPort ?? 0, available: false, reason: (e as Error).message } });
        });
    }, 250);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [rawPort, parsedPort, portInvalid, selected]);

  const portCheck: SoftwarePortCheck | null = !selected?.has_web
    ? null
    : portInvalid
      ? { port: 0, available: false, reason: 'Port must be 1-65535' }
      : portCheckFor?.key === portCheckKey ? portCheckFor.result : null;

  const submitInstall = async () => {
    if (!selected) return;
    if (!form.name.trim()) {
      setStatus({ ok: false, message: 'Name is required' });
      return;
    }
    const port = form.host_port ? parseInt(form.host_port, 10) : 0;
    if (selected.has_web && form.host_port && (!port || port < 1 || port > 65535)) {
      setStatus({ ok: false, message: 'Web templates need a host port between 1 and 65535' });
      return;
    }
    setBusy('install');
    try {
      const inst = await installSoftware({
        template_id: selected.id,
        name: form.name.trim(),
        host_port: selected.has_web && port ? port : undefined,
        domain: selected.has_web ? form.domain.trim() || undefined : undefined,
        env: form.env,
      });
      setStatus(inst.warning
        ? { ok: false, message: `${inst.template} ${inst.warning}` }
        : { ok: true, message: `${inst.template} installed` });
      if (inst.generated_env) setGenerated({ name: inst.name, env: inst.generated_env });
      setSelected(null);
      await load();
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
    } finally {
      setBusy('');
    }
  };

  const action = async (inst: SoftwareInstance, kind: 'start' | 'stop' | 'restart') => {
    setBusy(`${inst.name}:${kind}`);
    try {
      if (kind === 'start') await startSoftware(inst.name);
      else if (kind === 'stop') await stopSoftware(inst.name);
      else await restartSoftware(inst.name);
      setStatus({ ok: true, message: `${inst.name}: ${kind} ok` });
      await load();
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
    } finally {
      setBusy('');
    }
  };

  const remove = async (inst: SoftwareInstance, volumes = false) => {
    const prompt = volumes
      ? `Remove ${inst.name} and its Docker volumes? UWAS will create a volume backup first.`
      : `Remove ${inst.name}? Docker volumes are preserved.`;
    if (!window.confirm(prompt)) return;
    setBusy(`${inst.name}:${volumes ? 'delete-volumes' : 'delete'}`);
    try {
      const result = await deleteSoftware(inst.name, volumes);
      const backupText = volumes
        ? result.backup_files?.length
          ? ` Backup created (${result.backup_files.length} volume).`
          : ` Backup ${result.backup_status || 'skipped'}.`
        : '';
      setStatus({ ok: true, message: `${inst.name} removed.${backupText}` });
      await load();
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
    } finally {
      setBusy('');
    }
  };

  // Latest-wins guards for the instance detail drawers: opening pg-b while
  // n8n-a's logs/monitor fetches are still in flight must discard n8n-a's
  // late responses — otherwise n8n-a's logs/metrics/processes/backups render
  // inside the open pg-b drawer, and a stale failure even closes it
  // (setMonitorFor('')) while the user is reading pg-b's data. Separate
  // counters per loader: the logs drawer legitimately stays open under its
  // own header while a monitor fetch for another instance runs.
  const logsSeqRef = useRef(0);
  const monitorSeqRef = useRef(0);

  const openLogs = async (inst: SoftwareInstance) => {
    const seq = ++logsSeqRef.current;
    setLogsFor(inst.name);
    setLogs('Loading...');
    try {
      const logs = (await fetchSoftwareLogs(inst.name)).logs || '(no logs)';
      if (logsSeqRef.current !== seq) return; // superseded — do not commit
      setLogs(logs);
    } catch (e) {
      if (logsSeqRef.current !== seq) return; // superseded — do not surface
      setLogs((e as Error).message);
    }
  };

  // The process list fails on its own for a container that keeps restarting;
  // the figures and the backups are still needed then (F73249).
  const fetchMonitor = (name: string) => Promise.all([
    fetchSoftwareMonitor(name),
    fetchSoftwareProcesses(name).then(
      items => ({ items, error: '' }),
      (e: Error) => ({ items: [] as SoftwareProcessInfo[], error: e.message }),
    ),
    fetchSoftwareBackups(name),
  ]);

  const openMonitor = async (inst: SoftwareInstance) => {
    const seq = ++monitorSeqRef.current;
    setMonitorFor(inst.name);
    setMonitor(null);
    setProcesses([]);
    setProcessesError('');
    setBackups([]);
    try {
      const [mon, processList, backupList] = await fetchMonitor(inst.name);
      if (monitorSeqRef.current !== seq) return; // superseded — do not commit
      setMonitor(mon);
      setProcesses(processList.items);
      setProcessesError(processList.error);
      setBackups(backupList);
    } catch (e) {
      if (monitorSeqRef.current !== seq) return; // superseded — do not surface
      setStatus({ ok: false, message: (e as Error).message });
      setMonitorFor('');
    }
  };

  // The dialog open now; the jobs below can end after another was opened.
  const monitorForRef = useRef('');
  useLayoutEffect(() => {
    monitorForRef.current = monitorFor;
  });

  // Refreshes the open dialog after a job, if it still shows that app (any app
  // when no name is given), and drops the answer once another is open (F73084).
  const refreshMonitor = async (name = monitorForRef.current) => {
    if (!name || monitorForRef.current !== name) return;
    const seq = ++monitorSeqRef.current;
    const [mon, processList, backupList] = await fetchMonitor(name);
    if (monitorSeqRef.current !== seq) return;
    setMonitor(mon);
    setProcesses(processList.items);
    setProcessesError(processList.error);
    setBackups(backupList);
  };

  const backup = async (inst: SoftwareInstance) => {
    setBusy(`${inst.name}:backup`);
    try {
      const result = await backupSoftware(inst.name);
      setStatus({ ok: true, message: result.files.length ? `${inst.name} backup created (${result.files.length} volume)` : `${inst.name} has no persistent volumes` });
      await refreshMonitor(inst.name);
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
    } finally {
      setBusy('');
    }
  };

  const update = async (inst: SoftwareInstance) => {
    setBusy(`${inst.name}:update`);
    try {
      const result = await updateSoftware(inst.name);
      const backupText = result.backup_files.length ? `backup created (${result.backup_files.length} volume)` : `backup ${result.backup_status}`;
      setStatus({ ok: true, message: `${inst.name} updated, ${backupText}` });
      await load();
      await refreshMonitor(inst.name);
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
    } finally {
      setBusy('');
    }
  };

  const backupAll = async () => {
    if (instances.length === 0) return;
    setBusy('backup-all');
    try {
      const result = await backupAllSoftware();
      setStatus({
        ok: result.failed === 0,
        message: `Backup all: ${result.created} created, ${result.skipped} skipped, ${result.failed} failed`,
      });
      await load();
      await refreshMonitor();
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
    } finally {
      setBusy('');
    }
  };

  const updateAll = async () => {
    if (instances.length === 0) return;
    setBusy('update-all');
    try {
      const result = await updateAllSoftware();
      setStatus({
        ok: result.failed === 0,
        message: `Update all: ${result.updated} updated, ${result.failed} failed`,
      });
      await load();
      await refreshMonitor();
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
    } finally {
      setBusy('');
    }
  };

  const restore = async (backup: SoftwareBackupInfo) => {
    if (!monitorFor || !window.confirm(`Restore ${backup.name}? The target volume will be overwritten.`)) return;
    setBusy(`${monitorFor}:restore`);
    try {
      await restoreSoftwareBackup(monitorFor, backup.name);
      await refreshMonitor(monitorFor);
      setStatus({ ok: true, message: `${monitorFor} restored from ${backup.name}` });
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
    } finally {
      setBusy('');
    }
  };

  const removeBackup = async (backup: SoftwareBackupInfo) => {
    if (!monitorFor || !window.confirm(`Delete backup ${backup.name}?`)) return;
    setBusy(`${monitorFor}:backup-delete`);
    try {
      await deleteSoftwareBackup(monitorFor, backup.name);
      await refreshMonitor(monitorFor);
      setStatus({ ok: true, message: `${backup.name} deleted` });
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
    } finally {
      setBusy('');
    }
  };

  const openDomainConnect = (inst: SoftwareInstance) => {
    setDomainFor(inst);
    setDomainValue(inst.domain ?? '');
    setStatus(null);
  };

  const submitDomainConnect = async () => {
    if (!domainFor) return;
    if (!domainValue.trim()) {
      setStatus({ ok: false, message: 'Domain is required' });
      return;
    }
    setBusy(`${domainFor.name}:domain`);
    try {
      const inst = await connectSoftwareDomain(domainFor.name, domainValue.trim());
      setStatus({ ok: true, message: `${inst.name} connected to ${inst.domain}` });
      setDomainFor(null);
      await load();
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
    } finally {
      setBusy('');
    }
  };

  const submitDomainDisconnect = async (inst: SoftwareInstance) => {
    if (!inst.domain || !window.confirm(`Disconnect ${inst.domain} from ${inst.name}?`)) return;
    setBusy(`${inst.name}:domain`);
    try {
      await disconnectSoftwareDomain(inst.name);
      setStatus({ ok: true, message: `${inst.name} domain disconnected` });
      await load();
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
    } finally {
      setBusy('');
    }
  };

  return (
    <div className="space-y-6">
      <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-foreground">Software Library</h1>
          <p className="mt-1 text-sm text-muted-foreground">One-click Docker Compose software with optional web domain binding.</p>
        </div>
        <div className="flex flex-wrap gap-2">
          <button
            onClick={updateAll}
            disabled={!!busy || instances.length === 0}
            className="inline-flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm hover:bg-accent disabled:opacity-50"
          >
            <Download size={14} /> Update All
          </button>
          <button
            onClick={backupAll}
            title="Each software is stopped while its volumes are copied, then started again"
            disabled={!!busy || instances.length === 0}
            className="inline-flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm hover:bg-accent disabled:opacity-50"
          >
            <DatabaseBackup size={14} /> Backup All
          </button>
          <button onClick={initialLoad} className="inline-flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm hover:bg-accent">
            <RefreshCw size={14} /> Refresh
          </button>
        </div>
      </div>

      {status && (
        <div className={`rounded-md px-4 py-3 text-sm ${status.ok ? 'bg-emerald-500/10 text-emerald-400' : 'bg-red-500/10 text-red-400'}`}>
          {status.message}
        </div>
      )}

      {generated && (
        <div className="rounded-md border border-emerald-500/30 bg-emerald-500/10 p-4">
          <div className="flex items-start justify-between gap-3">
            <p className="text-sm text-emerald-400">Generated for {generated.name}. Save this now, it will not be shown again.</p>
            <button onClick={() => setGenerated(null)} className="text-muted-foreground hover:text-foreground" aria-label="Dismiss passwords">
              <X size={16} />
            </button>
          </div>
          {Object.entries(generated.env).map(([key, value]) => (
            <div key={key} className="mt-2 flex flex-wrap items-center gap-x-3 rounded-md bg-background px-3 py-2 text-sm">
              <span className="text-xs text-muted-foreground">{key}</span>
              <span className="select-all break-all font-mono text-foreground">{value}</span>
            </div>
          ))}
        </div>
      )}

      <section className="grid grid-cols-2 gap-3 sm:grid-cols-4">
        <div className="rounded-md border border-border bg-card p-4">
          <div className="text-sm text-muted-foreground">Containers</div>
          <div className="mt-1 text-xl font-semibold">{summary?.container_count ?? 0}</div>
        </div>
        <div className="rounded-md border border-border bg-card p-4">
          <div className="text-sm text-muted-foreground">Total CPU</div>
          <div className="mt-1 text-xl font-semibold">{(summary?.total_cpu_percent ?? 0).toFixed(2)}%</div>
        </div>
        <div className="rounded-md border border-border bg-card p-4">
          <div className="text-sm text-muted-foreground">Total Memory</div>
          <div className="mt-1 text-xl font-semibold">{formatBytes(summary?.total_memory ?? 0)}</div>
        </div>
        <div className="rounded-md border border-border bg-card p-4">
          <div className="text-sm text-muted-foreground">Volumes</div>
          <div className="mt-1 text-xl font-semibold">{summary?.volume_count ?? 0}</div>
        </div>
      </section>

      <section className="space-y-3">
        <h2 className="text-base font-semibold text-foreground">Installed</h2>
        {instances.length === 0 ? (
          <div className="rounded-md border border-dashed border-border p-6 text-sm text-muted-foreground">No compose software installed yet.</div>
        ) : (
          <div className="grid gap-3 lg:grid-cols-2">
            {instances.map(inst => (
              <div key={inst.name} className="flex min-w-0 flex-col rounded-lg border border-border bg-card p-4">
                <div className="flex items-start justify-between gap-3">
                  <div>
                    <div className="flex items-center gap-2">
                      <Box size={16} className="text-blue-400" />
                      <span className="font-medium text-foreground">{inst.name}</span>
                      <span className="rounded-full bg-muted px-2 py-0.5 text-xs text-muted-foreground">{inst.template}</span>
                    </div>
                    <p className="mt-1 text-xs text-muted-foreground">{inst.project}</p>
                    {inst.has_web && (
                      <p className="mt-1 text-xs text-blue-300">
                        Web: 127.0.0.1:{inst.host_port}{inst.domain ? ` -> ${inst.domain}` : ''}
                      </p>
                    )}
                  </div>
                  <span className={`inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-xs ${statusBadgeClass(inst.status)}`}>
                    <Activity size={10} /> {statusLabel(inst.status)}
                  </span>
                </div>
                <div className="mt-auto pt-4">
                <div className="flex flex-wrap gap-2 border-t border-border pt-3">
                  {inst.status !== 'running' && (
                  <button onClick={() => action(inst, 'start')} disabled={!!busy} className="inline-flex items-center gap-1 rounded-md border border-green-500/30 bg-green-500/10 px-2 py-1 text-xs text-green-400 disabled:opacity-50">
                    <Play size={12} /> Start
                  </button>
                  )}
                  {inst.status !== 'stopped' && (
                  <button onClick={() => action(inst, 'stop')} disabled={!!busy} className="inline-flex items-center gap-1 rounded-md border border-border px-2 py-1 text-xs hover:bg-muted disabled:opacity-50">
                    <Square size={12} /> Stop
                  </button>
                  )}
                  <button onClick={() => action(inst, 'restart')} disabled={!!busy} className="inline-flex items-center gap-1 rounded-md border border-border px-2 py-1 text-xs hover:bg-muted disabled:opacity-50">
                    <RefreshCw size={12} /> Restart
                  </button>
                  <button onClick={() => update(inst)} disabled={!!busy} className="inline-flex items-center gap-1 rounded-md border border-border px-2 py-1 text-xs hover:bg-muted disabled:opacity-50">
                    <Download size={12} /> Update
                  </button>
                  <button onClick={() => openLogs(inst)} className="inline-flex items-center gap-1 rounded-md border border-border px-2 py-1 text-xs hover:bg-muted">
                    <FileText size={12} /> Logs
                  </button>
                  <button onClick={() => openMonitor(inst)} className="inline-flex items-center gap-1 rounded-md border border-border px-2 py-1 text-xs hover:bg-muted">
                    <Gauge size={12} /> Monitor
                  </button>
                  <button onClick={() => backup(inst)} title="The software is stopped while its volumes are copied, then started again" disabled={!!busy} className="inline-flex items-center gap-1 rounded-md border border-border px-2 py-1 text-xs hover:bg-muted disabled:opacity-50">
                    <DatabaseBackup size={12} /> Backup
                  </button>
                  {inst.has_web && (
                    <>
                      <button onClick={() => openDomainConnect(inst)} disabled={!!busy} className="inline-flex items-center gap-1 rounded-md border border-blue-500/30 bg-blue-500/10 px-2 py-1 text-xs text-blue-300 hover:bg-blue-500/15 disabled:opacity-50">
                        <Link size={12} /> {inst.domain ? 'Change Domain' : 'Connect Domain'}
                      </button>
                      {inst.domain && (
                        <button onClick={() => submitDomainDisconnect(inst)} disabled={!!busy} className="inline-flex items-center gap-1 rounded-md border border-border px-2 py-1 text-xs hover:bg-muted disabled:opacity-50">
                          <Unlink size={12} /> Unlink
                        </button>
                      )}
                    </>
                  )}
                  <span className="ml-auto flex flex-wrap gap-1">
                    <button onClick={() => remove(inst)} disabled={!!busy} title="Remove the containers and keep the data" className="inline-flex items-center gap-1 rounded-md px-2 py-1 text-xs text-red-400 hover:bg-red-500/15 disabled:opacity-50">
                      <Trash2 size={12} /> Remove
                    </button>
                    <button onClick={() => remove(inst, true)} disabled={!!busy} title="Remove the containers and their data; UWAS makes a volume backup first" className="inline-flex items-center gap-1 rounded-md px-2 py-1 text-xs text-red-400 hover:bg-red-500/15 disabled:opacity-50">
                      <HardDrive size={12} /> Remove Volumes
                    </button>
                  </span>
                </div>
                </div>
              </div>
            ))}
          </div>
        )}
      </section>

      <section className="space-y-4">
        <h2 className="text-base font-semibold text-foreground">Library</h2>
        <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
          {Object.values(grouped).flat().map(tpl => (
            <button key={tpl.id} onClick={() => openInstall(tpl)} className="flex flex-col rounded-lg border border-border bg-card p-4 text-left hover:border-blue-500 hover:bg-accent/50">
              <span className="flex w-full items-center gap-2">
                {tpl.has_web ? <Globe size={16} className="text-blue-400" /> : <Box size={16} className="text-muted-foreground" />}
                <span className="font-medium text-foreground">{tpl.name}</span>
                <span className="ml-auto text-xs text-muted-foreground">{tpl.category}</span>
              </span>
              <span className="mt-2 text-xs text-muted-foreground">{tpl.description}</span>
              {tpl.internal && <span className="mt-2 text-xs text-muted-foreground">Internal only, no web page</span>}
            </button>
          ))}
        </div>
      </section>

      {selected && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-3 sm:p-6">
          <div role="dialog" aria-modal="true" aria-label={`Install ${selected.name}`} className="max-h-full w-full max-w-lg overflow-y-auto rounded-xl border border-border bg-card p-5 shadow-2xl">
            <div className="flex items-start justify-between">
              <div>
                <h2 className="text-lg font-semibold tracking-tight">Install {selected.name}</h2>
                <p className="mt-1 text-xs text-muted-foreground">{selected.description}</p>
              </div>
              <button onClick={() => setSelected(null)} className="rounded-md p-1 text-muted-foreground hover:bg-muted hover:text-foreground" aria-label="Close install dialog">
                <X size={16} />
              </button>
            </div>
            <div className="mt-4 grid gap-3">
              <label className="space-y-1">
                <span className="text-xs text-muted-foreground">Instance name</span>
                <input value={form.name} onChange={e => setForm(f => ({ ...f, name: e.target.value }))} className="w-full rounded-md border border-border bg-background px-3 py-2 text-sm font-mono" />
              </label>
              {selected.has_web && (
                <>
                  <label className="space-y-1">
                    <span className="text-xs text-muted-foreground">Host port</span>
                    <input value={form.host_port} onChange={e => setForm(f => ({ ...f, host_port: e.target.value }))} placeholder={selected.default_port ? `auto from ${selected.default_port}` : 'auto'} className="w-full rounded-md border border-border bg-background px-3 py-2 text-sm font-mono" />
                  </label>
                  {portCheck && (
                    <div className={`rounded-md border px-3 py-2 text-xs ${
                      portCheck.available ? 'border-emerald-500/30 bg-emerald-500/10 text-emerald-300' : 'border-red-500/30 bg-red-500/10 text-red-300'
                    }`}>
                      {portCheck.available
                        ? `Port ${portCheck.suggested_port || portCheck.port} is available`
                        : `Port unavailable${portCheck.reason ? `: ${portCheck.reason}` : ''}`}
                      {!portCheck.available && portCheck.suggested_port ? (
                        <button
                          type="button"
                          onClick={() => setForm(f => ({ ...f, host_port: String(portCheck.suggested_port) }))}
                          className="ml-2 rounded border border-current px-2 py-0.5 text-xs hover:bg-red-500/10"
                        >
                          Use {portCheck.suggested_port}
                        </button>
                      ) : null}
                    </div>
                  )}
                  <label className="space-y-1">
                    <span className="text-xs text-muted-foreground">Domain (optional)</span>
                    <input value={form.domain} onChange={e => setForm(f => ({ ...f, domain: e.target.value }))} placeholder="app.example.com" className="w-full rounded-md border border-border bg-background px-3 py-2 text-sm font-mono" />
                  </label>
                </>
              )}
              {(secretKeys[selected.id] ?? []).map(key => (
                <label key={key} className="space-y-1">
                  <span className="text-xs text-muted-foreground">{key}</span>
                  <input
                    value={form.env[key] ?? ''}
                    onChange={e => setForm(f => ({ ...f, env: { ...f.env, [key]: e.target.value } }))}
                    placeholder={key.includes('PASSWORD') ? 'auto-generated if empty' : ''}
                    className="w-full rounded-md border border-border bg-background px-3 py-2 text-sm font-mono"
                  />
                </label>
              ))}
              {!selected.has_web && (
                <div className="rounded-md border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-xs text-amber-200">
                  This template is internal-only. No domain or public port will be attached.
                </div>
              )}
            </div>
            <div className="mt-5 flex justify-end gap-2">
              <button onClick={() => setSelected(null)} disabled={busy === 'install'} className="rounded-md border border-border px-3 py-2 text-sm hover:bg-muted disabled:opacity-50">Cancel</button>
              <button onClick={submitInstall} disabled={busy === 'install'} className="inline-flex items-center gap-2 rounded-md bg-primary px-3 py-2 text-sm text-primary-foreground hover:bg-primary/90 disabled:opacity-50">
                {busy === 'install' ? <RefreshCw size={14} className="animate-spin" /> : <CheckCircle size={14} />}
                Install
              </button>
            </div>
          </div>
        </div>
      )}

      {domainFor && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-3 sm:p-6">
          <div role="dialog" aria-modal="true" aria-label="Connect Domain" className="w-full max-w-md rounded-xl border border-border bg-card p-5 shadow-2xl">
            <div className="flex items-start justify-between">
              <div>
                <h2 className="text-lg font-semibold tracking-tight">Connect Domain</h2>
                <p className="mt-1 text-xs text-muted-foreground">{domainFor.name}{' -> '}127.0.0.1:{domainFor.host_port}</p>
              </div>
              <button onClick={() => setDomainFor(null)} className="rounded-md p-1 text-muted-foreground hover:bg-muted hover:text-foreground" aria-label="Close domain dialog">
                <X size={16} />
              </button>
            </div>
            <label className="mt-4 block space-y-1">
              <span className="text-xs text-muted-foreground">Domain</span>
              <input
                value={domainValue}
                onChange={e => setDomainValue(e.target.value)}
                placeholder="app.example.com"
                className="w-full rounded-md border border-border bg-background px-3 py-2 text-sm font-mono"
                autoFocus
              />
            </label>
            <div className="mt-5 flex justify-end gap-2">
              <button onClick={() => setDomainFor(null)} disabled={busy.endsWith(':domain')} className="rounded-md border border-border px-3 py-2 text-sm hover:bg-muted disabled:opacity-50">Cancel</button>
              <button onClick={submitDomainConnect} disabled={busy.endsWith(':domain')} className="inline-flex items-center gap-2 rounded-md bg-primary px-3 py-2 text-sm text-primary-foreground hover:bg-primary/90 disabled:opacity-50">
                {busy.endsWith(':domain') ? <RefreshCw size={14} className="animate-spin" /> : <Link size={14} />}
                Connect
              </button>
            </div>
          </div>
        </div>
      )}

      {logsFor && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-3 sm:p-6">
          <div role="dialog" aria-modal="true" aria-label={`${logsFor} logs`} className="flex max-h-[80vh] w-full max-w-4xl flex-col overflow-hidden rounded-xl border border-border bg-card">
            <div className="flex items-center justify-between border-b border-border p-4">
              <h2 className="font-medium">{logsFor} logs</h2>
              <button onClick={() => setLogsFor('')} className="rounded-md p-1 text-muted-foreground hover:bg-muted hover:text-foreground" aria-label="Close logs dialog">
                <X size={16} />
              </button>
            </div>
            <pre className="flex-1 overflow-auto bg-background p-4 text-xs font-mono whitespace-pre-wrap">{logs}</pre>
          </div>
        </div>
      )}

      {monitorFor && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-3 sm:p-6">
          <div role="dialog" aria-modal="true" aria-label={`${monitorFor} monitor`} className="flex max-h-full w-full max-w-5xl flex-col overflow-hidden rounded-xl border border-border bg-card">
            <div className="flex items-center justify-between border-b border-border p-4">
              <h2 className="font-medium">{monitorFor} monitor</h2>
              <button onClick={() => setMonitorFor('')} className="rounded-md p-1 text-muted-foreground hover:bg-muted hover:text-foreground" aria-label="Close monitor dialog">
                <X size={16} />
              </button>
            </div>
            <div className="space-y-4 overflow-auto p-4">
              {!monitor ? (
                <div className="text-sm text-muted-foreground">Loading...</div>
              ) : (
                <>
                  <div className="grid gap-3 sm:grid-cols-4">
                    <div className="rounded-md border border-border p-3">
                      <div className="text-sm text-muted-foreground">CPU</div>
                      <div className="mt-1 text-lg font-semibold">{monitor.total_cpu_percent.toFixed(2)}%</div>
                    </div>
                    <div className="rounded-md border border-border p-3">
                      <div className="text-sm text-muted-foreground">Memory</div>
                      <div className="mt-1 text-lg font-semibold">{formatBytes(monitor.total_memory)}</div>
                    </div>
                    <div className="rounded-md border border-border p-3">
                      <div className="text-sm text-muted-foreground">Network In</div>
                      <div className="mt-1 text-lg font-semibold">{formatBytes(monitor.total_network_input)}</div>
                    </div>
                    <div className="rounded-md border border-border p-3">
                      <div className="text-sm text-muted-foreground">Network Out</div>
                      <div className="mt-1 text-lg font-semibold">{formatBytes(monitor.total_network_output)}</div>
                    </div>
                  </div>
                  <div className="space-y-2">
                    <h3 className="text-sm font-semibold text-card-foreground">Containers</h3>
                    {monitor.containers.length === 0 ? (
                      <div className="rounded-md border border-dashed border-border p-4 text-sm text-muted-foreground">No running containers reported.</div>
                    ) : monitor.containers.map(c => (
                      <div key={`${c.id}-${c.name}`} className="rounded-md border border-border p-3 text-sm">
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <span className="font-medium">{c.service || c.name}</span>
                          <span className="text-xs text-muted-foreground">{c.state || c.name}</span>
                        </div>
                        <div className="mt-2 grid gap-2 text-xs text-muted-foreground sm:grid-cols-4">
                          <span>CPU {c.cpu_percent.toFixed(2)}%</span>
                          <span>MEM {formatBytes(c.memory_usage)} / {formatBytes(c.memory_limit)}</span>
                          <span>NET {formatBytes(c.network_input)} / {formatBytes(c.network_output)}</span>
                          <span>IO {formatBytes(c.block_input)} / {formatBytes(c.block_output)}</span>
                        </div>
                      </div>
                    ))}
                  </div>
                  <div className="space-y-2">
                    <h3 className="text-sm font-semibold text-card-foreground">Processes</h3>
                    {processesError ? (
                      <div className="whitespace-pre-wrap rounded-md border border-red-500/30 bg-red-500/10 p-4 text-sm text-red-300">{processesError}</div>
                    ) : processes.length === 0 ? (
                      <div className="rounded-md border border-dashed border-border p-4 text-sm text-muted-foreground">No container processes reported.</div>
                    ) : (
                      <div className="overflow-x-auto rounded-md border border-border">
                        <table className="min-w-full text-left text-xs">
                          <thead className="bg-muted/60 text-xs uppercase text-muted-foreground">
                            <tr>
                              <th className="px-3 py-2 font-medium">Service</th>
                              <th className="px-3 py-2 font-medium">PID</th>
                              <th className="px-3 py-2 font-medium">User</th>
                              <th className="px-3 py-2 font-medium">CPU</th>
                              <th className="px-3 py-2 font-medium">Time</th>
                              <th className="px-3 py-2 font-medium">Command</th>
                            </tr>
                          </thead>
                          <tbody>
                            {processes.map((p, idx) => (
                              <tr key={`${p.container_id}-${p.pid}-${idx}`} className="border-t border-border">
                                <td className="px-3 py-2 text-foreground">{p.service || p.container_name || p.container_id.slice(0, 12)}</td>
                                <td className="px-3 py-2 font-mono text-muted-foreground">{p.pid}</td>
                                <td className="px-3 py-2 font-mono text-muted-foreground">{p.user || '-'}</td>
                                <td className="px-3 py-2 font-mono text-muted-foreground">{p.cpu || '-'}</td>
                                <td className="px-3 py-2 font-mono text-muted-foreground">{p.time || '-'}</td>
                                <td className="max-w-xl px-3 py-2 font-mono text-muted-foreground">
                                  <span className="block truncate" title={p.command}>{p.command || '-'}</span>
                                </td>
                              </tr>
                            ))}
                          </tbody>
                        </table>
                      </div>
                    )}
                  </div>
                  <div className="space-y-2">
                    <h3 className="text-sm font-semibold text-card-foreground">Persistent Volumes</h3>
                    {monitor.volumes.length === 0 ? (
                      <div className="rounded-md border border-dashed border-border p-4 text-sm text-muted-foreground">No named volumes in this compose template.</div>
                    ) : monitor.volumes.map(v => (
                      <div key={v.name} className="rounded-md border border-border p-3 text-sm">
                        <div className="flex items-center gap-2">
                          <HardDrive size={14} className="text-blue-400" />
                          <span className="font-medium">{v.name}</span>
                          {v.driver && <span className="rounded-full bg-muted px-2 py-0.5 text-xs text-muted-foreground">{v.driver}</span>}
                        </div>
                        {v.mountpoint && <div className="mt-1 break-all text-xs text-muted-foreground">{v.mountpoint}</div>}
                      </div>
                    ))}
                  </div>
                  <div className="space-y-2">
                    <h3 className="text-sm font-semibold text-card-foreground">Backups</h3>
                    {backups.length === 0 ? (
                      <div className="rounded-md border border-dashed border-border p-4 text-sm text-muted-foreground">No volume backups yet.</div>
                    ) : backups.map(b => (
                      <div key={b.path} className="flex flex-wrap items-center justify-between gap-3 rounded-md border border-border p-3 text-sm">
                        <div>
                          <div className="font-medium">{b.name}</div>
                          <div className="mt-1 text-xs text-muted-foreground">{b.volume_key || 'volume'} · {formatBytes(b.size)} · {new Date(b.created_at).toLocaleString()}</div>
                        </div>
                        <button onClick={() => restore(b)} disabled={!!busy} className="inline-flex items-center gap-1 rounded-md border border-amber-500/30 bg-amber-500/10 px-2 py-1 text-xs text-amber-200 hover:bg-amber-500/15 disabled:opacity-50">
                          <DatabaseBackup size={12} /> Restore
                        </button>
                        <button onClick={() => removeBackup(b)} disabled={!!busy} className="inline-flex items-center gap-1 rounded-md border border-red-500/30 bg-red-500/10 px-2 py-1 text-xs text-red-300 hover:bg-red-500/15 disabled:opacity-50">
                          <Trash2 size={12} /> Delete
                        </button>
                      </div>
                    ))}
                  </div>
                </>
              )}
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
