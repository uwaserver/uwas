import { useState, useEffect, useCallback, useRef } from 'react';
import { phpVersionOptions } from '@/lib/phpVersions';
import {
  Cpu,
  Play,
  Square,
  RefreshCw,
  CheckCircle,
  XCircle,
  Settings,
  Trash2,
  Zap,
  Plus,
  X,
  RotateCcw,
  Power,
  ShieldAlert,
} from 'lucide-react';
import {
  fetchPHP,
  fetchPHPInstallInfo,
  installPHP,
  updatePHP,
  uninstallPHP,
  fetchPHPInstallStatus,
  fetchDomains,
  fetchDomainPHPInstances,
  assignDomainPHP,
  unassignDomainPHP,
  changeDomainPHPVersion,
  changeDomainPHPPool,
  startDomainPHP,
  stopDomainPHP,
  fetchDomainPHPConfig,
  updateDomainPHPConfig,
  enablePHP,
  disablePHP,
  type PHPInstall,
  type PHPInstallInfo,
  type PHPInstallStatus,
  type DomainPHP,
  type DomainData,
} from '@/lib/api';
import { useConfirm } from '@/components/useConfirm';
import { useLoadEffect } from '@/hooks/useLoadEffect';

/* ------------------------------------------------------------------ */
/*  Constants                                                          */
/* ------------------------------------------------------------------ */

const CONFIG_KEYS = [
  'memory_limit',
  'max_execution_time',
  'upload_max_filesize',
  'post_max_size',
  'display_errors',
  'opcache.enable',
] as const;

const CONFIG_LABELS: Record<string, string> = {
  memory_limit: 'Memory Limit',
  max_execution_time: 'Max Execution Time',
  upload_max_filesize: 'Upload Max Filesize',
  post_max_size: 'Post Max Size',
  display_errors: 'Display Errors',
  'opcache.enable': 'OPcache Enable',
};

const WP_OPTIMAL: Record<string, string> = {
  memory_limit: '256M',
  max_execution_time: '300',
  upload_max_filesize: '64M',
  post_max_size: '64M',
  display_errors: 'Off', // a public site must not print paths and queries (F73175)
  'opcache.enable': '1',
};

const DEFAULT_CONFIG: Record<string, string> = {
  memory_limit: '128M',
  max_execution_time: '30',
  upload_max_filesize: '2M',
  post_max_size: '8M',
  display_errors: 'Off',
  'opcache.enable': '0',
};

/* ------------------------------------------------------------------ */
/*  Per-row state                                                      */
/* ------------------------------------------------------------------ */

interface RowState {
  starting: boolean;
  stopping: boolean;
  removing: boolean;
  configExpanded: boolean;
  configLoading: boolean;
  configSaving: boolean;
  configData: Record<string, string>;
  configEdits: Record<string, string>;
  configDirty: boolean;
}

const defaultRow: RowState = {
  starting: false,
  stopping: false,
  removing: false,
  configExpanded: false,
  configLoading: false,
  configSaving: false,
  configData: {},
  configEdits: {},
  configDirty: false,
};

// Consecutive failed status polls before a task panel gives up.
const maxPollFailures = 5;

/* ------------------------------------------------------------------ */
/*  Component                                                          */
/* ------------------------------------------------------------------ */

// Why the domain's PHP is not running after an assignment that was stored, or
// '' (F73752).
const startError = (res: unknown) => (res as { start_error?: string } | undefined)?.start_error ?? '';

export default function PHP() {
  const { confirmAction } = useConfirm();
  /* Data */
  const [installs, setInstalls] = useState<PHPInstall[]>([]);
  const [instances, setInstances] = useState<DomainPHP[]>([]);
  const [domains, setDomains] = useState<DomainData[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState('');
  const [status, setStatus] = useState<{ ok: boolean; message: string } | null>(null);

  /* Per-row state keyed by domain */
  const [rowState, setRowState] = useState<Record<string, RowState>>({});

  /* Modal */
  const [showAssignModal, setShowAssignModal] = useState(false);
  const [assignDomain, setAssignDomain] = useState('');
  const [assignVersion, setAssignVersion] = useState('');
  const [assigning, setAssigning] = useState(false);

  /* Bulk actions */
  const [startingAll, setStartingAll] = useState(false);
  const [stoppingAll, setStoppingAll] = useState(false);
  const [wpSetup, setWpSetup] = useState(false);

  /* Install */
  const [installInfo, setInstallInfo] = useState<PHPInstallInfo | null>(null);
  const [showInstall, setShowInstall] = useState(false);
  const [installVer, setInstallVer] = useState('8.4');
  const [installJob, setInstallJob] = useState<PHPInstallStatus | null>(null);
  const [jobAction, setJobAction] = useState<'install' | 'update' | 'uninstall'>('install');
  const installPollRef = useRef<ReturnType<typeof setInterval> | null>(null);

  // Clear the install poll on unmount so it can't keep firing setState on an
  // unmounted component or poll the server forever. aliveRef also guards the
  // install button's async continuation: if the POST resolves after this
  // cleanup has already run (navigating away mid-install), it must not arm
  // the interval — the already-run cleanup could never clear it.
  const aliveRef = useRef(true);
  useEffect(() => {
    aliveRef.current = true;
    return () => {
      aliveRef.current = false;
      if (installPollRef.current) clearInterval(installPollRef.current);
    };
  }, []);

  /* -------- helpers -------- */

  const getRow = (domain: string): RowState => rowState[domain] ?? { ...defaultRow };

  const patchRow = (domain: string, patch: Partial<RowState>) => {
    // Merge from prev, not the render-time rowState: patches after an await must not undo earlier ones.
    setRowState(prev => ({ ...prev, [domain]: { ...(prev[domain] ?? defaultRow), ...patch } }));
  };

  /* -------- data loading -------- */

  const loadAll = useCallback(async () => {
    try {
      const [phpData, instanceData, domainData] = await Promise.all([
        fetchPHP(),
        fetchDomainPHPInstances(),
        fetchDomains(),
      ]);
      setInstalls(phpData ?? []);
      setInstances(instanceData ?? []);
      setDomains(domainData ?? []);
      setLoadError('');
    } catch (e) {
      // A failed load must not read as "no PHP installed" (F54600).
      setLoadError((e as Error)?.message || 'Failed to load PHP installations');
    } finally {
      setLoading(false);
    }
  }, []);

  useLoadEffect(loadAll);

  // Follows the server-side install/update/uninstall task. One failed poll
  // (network blip) must not freeze the panel at "running" while the task keeps
  // going, and "queued" is not an end: give up only after repeated failures.
  const pollTask = useCallback((label: string) => {
    if (installPollRef.current) clearInterval(installPollRef.current);
    let failures = 0;
    // A slow answer must not arrive after a newer one and put a finished task
    // back to "running" (F73755).
    let inFlight = false;
    installPollRef.current = setInterval(async () => {
      if (inFlight) return;
      inFlight = true;
      try {
        const st = await fetchPHPInstallStatus();
        failures = 0;
        setInstallJob(st);
        if (st.status !== 'running' && st.status !== 'queued') {
          if (installPollRef.current) clearInterval(installPollRef.current);
          void loadAll();
        }
      } catch (e) {
        failures++;
        if (failures >= maxPollFailures) {
          if (installPollRef.current) clearInterval(installPollRef.current);
          setInstallJob({ status: 'error', version: label, error: `Lost contact with the server: ${(e as Error).message}` });
        }
      } finally {
        inFlight = false;
      }
    }, 2000);
  }, [loadAll]);

  useEffect(() => {
    // Resume install monitoring if an install is running; the unmount cleanup
    // above clears the interval.
    let cancelled = false;
    fetchPHPInstallStatus().then(st => {
      if (cancelled) return;
      if (st && (st.status === 'running' || st.status === 'queued')) {
        setInstallJob(st);
        // A task that outlived a page reload keeps its own panel: updates and
        // uninstalls are not shown as installs.
        if (st.action === 'update' || st.action === 'uninstall') {
          setJobAction(st.action);
        } else {
          setShowInstall(true);
        }
        pollTask(st.version ?? '');
      }
    }).catch(() => {});
    return () => { cancelled = true; };
  }, [pollTask]);

  /* -------- actions -------- */

  const handleStartDomain = async (domain: string) => {
    patchRow(domain, { starting: true });
    setStatus(null);
    try {
      await startDomainPHP(domain);
      setStatus({ ok: true, message: `PHP started for ${domain}` });
      await loadAll();
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
    } finally {
      patchRow(domain, { starting: false });
    }
  };

  const handleStopDomain = async (domain: string) => {
    patchRow(domain, { stopping: true });
    setStatus(null);
    try {
      await stopDomainPHP(domain);
      setStatus({ ok: true, message: `PHP stopped for ${domain}` });
      await loadAll();
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
    } finally {
      patchRow(domain, { stopping: false });
    }
  };

  // runPHPTask starts a server-side update/uninstall task and polls it the same
  // way the installer does, so the page shows live progress for all three.
  const runPHPTask = async (action: 'update' | 'uninstall', label: string, start: () => Promise<unknown>) => {
    setStatus(null);
    setJobAction(action);
    try {
      await start();
      if (!aliveRef.current) return; // unmounted mid-request — cleanup already ran
      setInstallJob({ status: 'running', version: label });
      pollTask(label);
    } catch (e) {
      setInstallJob({ status: 'error', version: label, error: (e as Error).message });
    }
  };

  const handleUpdate = async (version: string) => {
    const ok = await confirmAction({
      title: `Update PHP ${version}?`,
      message: 'Installs the newest patch release from your OS package repository and restarts php-fpm. PHP requests may fail for a few seconds.',
      confirmLabel: 'Update',
      variant: 'warning',
    });
    if (!ok) return;
    await runPHPTask('update', version, () => updatePHP(version));
  };

  const handleUpdateAll = async () => {
    const ok = await confirmAction({
      title: 'Update all PHP versions?',
      message: 'Upgrades every supported PHP version to its newest patch release and restarts php-fpm. PHP requests may fail for a few seconds.',
      confirmLabel: 'Update all',
      variant: 'warning',
    });
    if (!ok) return;
    await runPHPTask('update', 'all', () => updatePHP('all'));
  };

  const handleUninstall = async (version: string) => {
    const ok = await confirmAction({
      title: `Uninstall PHP ${version}?`,
      message: 'Removes the PHP packages from this server. This cannot be undone from here.',
      confirmLabel: 'Uninstall',
      variant: 'danger',
    });
    if (!ok) return;
    const purge = await confirmAction({
      title: 'Also delete its configuration?',
      message: `Deletes php.ini and pool files for PHP ${version}. Choose Keep to leave them in place for a later reinstall.`,
      confirmLabel: 'Delete config',
      cancelLabel: 'Keep config',
      variant: 'warning',
    });
    await runPHPTask('uninstall', version, () => uninstallPHP(version, purge));
  };

  const handleRemoveDomain = async (domain: string) => {
    const ok = await confirmAction({
      title: `Unassign PHP from ${domain}?`,
      message: 'The site will stop serving PHP immediately. Static files keep working, but any .php request will return an error until you re-assign a PHP version.',
      confirmLabel: 'Unassign PHP',
      variant: 'warning',
    });
    if (!ok) {
      return;
    }
    patchRow(domain, { removing: true });
    setStatus(null);
    try {
      await unassignDomainPHP(domain);
      setStatus({ ok: true, message: `PHP unassigned from ${domain}` });
      await loadAll();
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
    } finally {
      patchRow(domain, { removing: false });
    }
  };

  const handleChangeVersion = async (domain: string, version: string) => {
    setStatus(null);
    try {
      const res = await changeDomainPHPVersion(domain, version);
      const failed = startError(res);
      setStatus(failed
        ? { ok: false, message: `${domain} is set to PHP ${res.version}, but its PHP did not start: ${failed}` }
        : { ok: true, message: `${domain} now runs PHP ${res.version}` });
      await loadAll();
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
    }
  };

  const handleChangePool = async (domain: string, pool: 'dedicated' | 'shared') => {
    setStatus(null);
    try {
      await changeDomainPHPPool(domain, pool);
      setStatus({ ok: true, message: pool === 'dedicated' ? `${domain} now has its own PHP worker` : `${domain} now uses the shared PHP pool` });
      await loadAll();
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
    }
  };

  const handleToggleConfig = async (domain: string) => {
    const row = getRow(domain);
    if (row.configExpanded) {
      patchRow(domain, { configExpanded: false });
      return;
    }
    if (row.configDirty) { // typed before it was closed, not saved yet (F73754)
      patchRow(domain, { configExpanded: true });
      return;
    }
    patchRow(domain, { configExpanded: true, configLoading: true });
    try {
      const data = await fetchDomainPHPConfig(domain);
      patchRow(domain, { configData: data, configEdits: { ...data }, configDirty: false, configLoading: false });
    } catch (e) {
      // Not an editor of blanks: they read as "nothing is set" (F73359).
      patchRow(domain, { configExpanded: false, configLoading: false });
      setStatus({ ok: false, message: `Could not load the PHP settings of ${domain}: ${(e as Error).message}` });
    }
  };

  const handleConfigEdit = (domain: string, key: string, value: string) => {
    const row = getRow(domain);
    const edits = { ...row.configEdits, [key]: value };
    patchRow(domain, { configEdits: edits, configDirty: true });
  };

  const handleSaveConfig = async (domain: string) => {
    const row = getRow(domain);
    patchRow(domain, { configSaving: true });
    setStatus(null);
    try {
      let restarted = false;
      for (const [key, value] of Object.entries(row.configEdits)) {
        if (row.configData[key] !== value) {
          const res = await updateDomainPHPConfig(domain, key, value) as { status: string; restarted?: boolean };
          if (res?.restarted) restarted = true;
        }
      }
      setStatus({ ok: true, message: `Config saved for ${domain}${restarted ? ' — PHP restarted' : ''}` });
      const fresh = await fetchDomainPHPConfig(domain);
      setRowState(prev => {
        // What was typed meanwhile is not saved yet: keep it (F73510).
        const cur = prev[domain] ?? defaultRow;
        const typed = Object.fromEntries(Object.entries(cur.configEdits).filter(([k, v]) => v !== row.configEdits[k]));
        return { ...prev, [domain]: { ...cur, configData: fresh, configEdits: { ...fresh, ...typed }, configDirty: Object.keys(typed).length > 0, configSaving: false } };
      });
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
      patchRow(domain, { configSaving: false });
    }
  };

  const handleResetConfig = (domain: string) => {
    patchRow(domain, { configEdits: { ...DEFAULT_CONFIG }, configDirty: true });
  };

  const handleWPConfig = (domain: string) => {
    patchRow(domain, { configEdits: { ...WP_OPTIMAL }, configDirty: true });
  };

  /* -------- enable/disable toggle -------- */

  const [toggling, setToggling] = useState<Record<string, boolean>>({});

  const handleTogglePHP = async (version: string, currentlyDisabled: boolean) => {
    setToggling(prev => ({ ...prev, [version]: true }));
    setStatus(null);
    try {
      if (currentlyDisabled) {
        await enablePHP(version);
        setStatus({ ok: true, message: `PHP ${version} enabled` });
      } else {
        await disablePHP(version);
        setStatus({ ok: true, message: `PHP ${version} disabled` });
      }
      await loadAll();
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
    } finally {
      setToggling(prev => ({ ...prev, [version]: false }));
    }
  };

  /* -------- assign modal -------- */

  const phpDomains = domains.filter(d => d.type === 'php');
  const assignedDomainSet = new Set(instances.map(i => i.domain));
  const availableDomains = phpDomains.filter(d => !assignedDomainSet.has(d.host));

  const openAssignModal = () => {
    setAssignDomain(availableDomains[0]?.host ?? '');
    setAssignVersion(phpVersionOptions(installs)[0]?.version ?? '');
    setShowAssignModal(true);
  };

  const handleAssign = async () => {
    if (!assignDomain || !assignVersion) return;
    setAssigning(true);
    setStatus(null);
    try {
      const failed = startError(await assignDomainPHP(assignDomain, assignVersion));
      setStatus(failed
        ? { ok: false, message: `PHP ${assignVersion} is assigned to ${assignDomain}, but it did not start: ${failed}` }
        : { ok: true, message: `PHP ${assignVersion} assigned to ${assignDomain}` });
      setShowAssignModal(false);
      await loadAll();
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
    } finally {
      setAssigning(false);
    }
  };

  /* -------- bulk actions -------- */

  // One failure does not end the run, and the list is read again whatever
  // happened (F73509).
  const runForAll = async (targets: DomainPHP[], act: (domain: string) => Promise<unknown>, done: string) => {
    setStatus(null);
    const failed: string[] = [];
    for (const inst of targets) {
      try {
        await act(inst.domain);
      } catch (e) {
        failed.push(`${inst.domain}: ${(e as Error).message}`);
      }
    }
    const summary = `${done} ${targets.length - failed.length} PHP instance(s)`;
    setStatus(failed.length === 0
      ? { ok: true, message: summary }
      : { ok: false, message: `${summary}, ${failed.length} failed (${failed.join('; ')})` });
    await loadAll();
  };

  const handleStartAll = async () => {
    setStartingAll(true);
    await runForAll(instances.filter(i => !i.running), startDomainPHP, 'Started');
    setStartingAll(false);
  };

  const handleStopAll = async () => {
    setStoppingAll(true);
    await runForAll(instances.filter(i => i.running), stopDomainPHP, 'Stopped');
    setStoppingAll(false);
  };

  const handleWPSetup = async () => {
    if (availableDomains.length === 0 || installs.length === 0) return;
    setWpSetup(true);
    setStatus(null);
    try {
      const targetDomain = availableDomains[0].host;
      const patched = installs.filter(i => !i.eol && !i.advisory);
      const bestVersion = patched.find(i => i.version.startsWith('8.4'))?.version
        ?? patched.find(i => i.version.startsWith('8.'))?.version
        ?? installs.find(i => !i.eol)?.version
        ?? installs[0].version;

      const failed = startError(await assignDomainPHP(targetDomain, bestVersion));
      for (const [key, value] of Object.entries(WP_OPTIMAL)) {
        await updateDomainPHPConfig(targetDomain, key, value);
      }
      // Assigning starts it, and a running one cannot be started (F73768).
      if (failed) await startDomainPHP(targetDomain);
      setStatus({ ok: true, message: `WordPress PHP setup complete for ${targetDomain} (PHP ${bestVersion})` });
      await loadAll();
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
    } finally {
      setWpSetup(false);
    }
  };

  /* -------- computed -------- */

  // A task waiting behind another one is under way too (F73512).
  const taskActive = installJob?.status === 'running' || installJob?.status === 'queued';
  const runningCount = instances.filter(i => i.running).length;

  /* ---------------------------------------------------------------- */
  /*  Render                                                           */
  /* ---------------------------------------------------------------- */

  if (loading) {
    return (
      <div className="flex h-96 items-center justify-center text-muted-foreground">
        Loading PHP installations...
      </div>
    );
  }

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-foreground">PHP Manager</h1>
          <p className="text-sm text-muted-foreground">
            {installs.filter(i => i.sapi !== 'cli').length} PHP engine{installs.filter(i => i.sapi !== 'cli').length !== 1 ? 's' : ''} detected
            {instances.length > 0 && <> &middot; {instances.length} assigned &middot; {runningCount} running</>}
          </p>
        </div>
        <button
          onClick={() => void loadAll()}
          className="flex items-center gap-1.5 rounded-md bg-accent px-3 py-1.5 text-xs text-card-foreground hover:bg-accent-hover"
        >
          <RefreshCw size={12} /> Refresh
        </button>
      </div>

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

      {/* ============ Security banner ============ */}
      {installs.some(i => i.advisory && !i.eol) && (
        <div role="alert" className="flex items-center justify-between gap-3 rounded-lg border border-red-500/30 bg-red-500/10 px-4 py-3">
          <div className="flex items-center gap-2 text-sm text-red-400">
            <ShieldAlert size={16} />
            <span>One or more PHP versions have known security vulnerabilities. Update them now.</span>
          </div>
          <button
            onClick={() => void handleUpdateAll()}
            disabled={taskActive}
            className="flex items-center gap-1.5 rounded-md bg-red-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-red-700 disabled:opacity-50"
          >
            <RefreshCw size={12} /> Update all
          </button>
        </div>
      )}

      {/* ============ Update / uninstall progress ============ */}
      {installJob && jobAction !== 'install' && !showInstall && (
        <div className="rounded-lg border border-border bg-card p-4 text-xs">
          {taskActive && (
            <>
              <p className="mb-1 text-blue-400">{jobAction === 'update' ? 'Updating' : 'Uninstalling'} PHP {installJob.version}... This may take a minute.</p>
              <div className="h-1 w-full overflow-hidden rounded-full bg-accent">
                <div className="h-full animate-pulse rounded-full bg-blue-500" style={{ width: '60%' }} />
              </div>
            </>
          )}
          {installJob.status === 'done' && (
            <p className="text-emerald-400">PHP {installJob.version} {jobAction === 'update' ? 'updated' : 'uninstalled'}. The list has been refreshed.</p>
          )}
          {installJob.status === 'error' && (
            <>
              <p className="mb-1 text-red-400">{jobAction === 'update' ? 'Update' : 'Uninstall'} failed: {installJob.error}</p>
              {installJob.output && (
                <pre className="mt-2 max-h-40 overflow-auto whitespace-pre-wrap text-[10px] text-muted-foreground">{installJob.output}</pre>
              )}
            </>
          )}
        </div>
      )}

      {/* ============ Section 1: Detected PHP Versions ============ */}
      <div>
        <h2 className="mb-3 text-sm font-semibold uppercase tracking-wider text-muted-foreground">Detected PHP Versions</h2>
        {loadError && (
          <div className="mb-3 rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">
            Failed to load PHP installations: {loadError}
          </div>
        )}
        {installs.length === 0 && loadError ? null : installs.length === 0 ? (
          <div className="rounded-lg border border-border bg-card p-8 text-center">
            <Cpu size={40} className="mx-auto mb-3 text-muted-foreground" />
            <p className="text-sm text-muted-foreground">No PHP (FastCGI/FPM) detected.</p>
            <p className="mt-1 text-xs text-muted-foreground">Install PHP directly from here — pick a version below.</p>
            <button
              onClick={() => { setShowInstall(true); fetchPHPInstallInfo('8.4').then(setInstallInfo).catch(() => {}); }}
              className="mt-4 rounded-md bg-emerald-600 px-4 py-2 text-sm font-medium text-white hover:bg-emerald-700"
            >
              Install PHP
            </button>
          </div>
        ) : (
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
            {/* Group by short version (8.2, 8.3, 8.4, 8.5, 8.6) */}
            {Object.entries(
              installs.filter(i => i.sapi !== 'cli').reduce((acc, inst) => {
                const short = inst.version.split('.').slice(0, 2).join('.');
                if (!acc[short]) acc[short] = [];
                acc[short].push(inst);
                return acc;
              }, {} as Record<string, typeof installs>)
            ).sort(([a], [b]) => b.localeCompare(a)).map(([shortVer, variants]) => {
              const isDisabled = variants.every(v => v.disabled);
              const anyRunning = variants.some(v => v.running);
              const domainCount = Math.max(...variants.map(v => v.domain_count || 0));
              const domains = [...new Set(variants.flatMap(v => v.domains ?? []))];
              const fpmVariant = variants.find(v => v.sapi === 'fpm-fcgi');
              const cgiVariant = variants.find(v => v.sapi === 'cgi-fcgi');
              const bestVariant = fpmVariant || cgiVariant || variants[0];
              const fullVer = variants[0].version;
              const isEol = variants.some(v => v.eol);
              const advisory = variants.find(v => v.advisory)?.advisory;

              return (
                <div key={shortVer}
                  className={`rounded-lg border border-border bg-card p-5 shadow-md transition-opacity ${isDisabled ? 'opacity-50' : ''}`}>
                  <div className="flex items-start justify-between mb-3">
                    <div>
                      <span className={`text-3xl font-bold ${isDisabled ? 'text-muted-foreground' : 'text-foreground'}`}>{shortVer}</span>
                      <span className="ml-2 text-xs text-muted-foreground">{fullVer}</span>
                      {isDisabled && <span className="ml-2 rounded bg-red-500/15 px-2 py-0.5 text-xs font-medium text-red-400">Disabled</span>}
                    </div>
                    <span className="flex items-center gap-1.5">
                      <span className={`h-2.5 w-2.5 rounded-full ${isDisabled ? 'bg-slate-600' : anyRunning ? 'bg-emerald-400' : 'bg-slate-500'}`} />
                      <span className={`text-xs ${isDisabled ? 'text-muted-foreground' : anyRunning ? 'text-emerald-400' : 'text-muted-foreground'}`}>
                        {isDisabled ? 'Disabled' : anyRunning ? 'Running' : 'Stopped'}
                      </span>
                    </span>
                  </div>

                  {advisory && (
                    <div role="alert" className="mb-3 rounded bg-red-500/10 px-3 py-2">
                      <p className="text-xs font-medium text-red-400">{isEol ? 'End-of-life' : 'Security update required'}</p>
                      <p className="text-[10px] text-red-300">{advisory}</p>
                      {!isEol && (
                        <button
                          onClick={() => void handleUpdate(shortVer)}
                          disabled={taskActive}
                          className="mt-2 flex items-center gap-1 rounded bg-red-600 px-2 py-1 text-[11px] font-medium text-white hover:bg-red-700 disabled:opacity-50"
                        >
                          <RefreshCw size={11} /> Update now
                        </button>
                      )}
                    </div>
                  )}

                  {/* Binaries */}
                  <div className="space-y-1 mb-3">
                    {variants.map(v => (
                      <div key={v.binary} className="flex items-center gap-2 text-xs">
                        <span className={`rounded px-1.5 py-0.5 font-medium ${v.sapi === 'fpm-fcgi' ? 'bg-purple-500/15 text-purple-400' : 'bg-blue-500/15 text-blue-400'}`}>
                          {v.sapi === 'fpm-fcgi' ? 'FPM' : 'CGI'}
                        </span>
                        <span className="text-muted-foreground truncate" title={v.binary}>{v.binary.split('/').pop()}</span>
                        {v.running && v.listen_addr && (
                          <span className="text-emerald-400 truncate text-[10px]" title={v.listen_addr}>
                            {v.listen_addr.length > 30 ? '...' + v.listen_addr.slice(-25) : v.listen_addr}
                          </span>
                        )}
                      </div>
                    ))}
                  </div>

                  {/* Domain count */}
                  {domainCount > 0 && (
                    <div className="mb-3 rounded bg-blue-500/10 px-3 py-2">
                      <p className="text-xs text-blue-400 font-medium">{domainCount} domain{domainCount > 1 ? 's' : ''} attached</p>
                      <p className="text-[10px] text-blue-300 truncate">{domains.join(', ')}</p>
                    </div>
                  )}

                  {/* Disable/Enable */}
                  <button
                    onClick={() => void handleTogglePHP(bestVariant.version, isDisabled)}
                    disabled={toggling[bestVariant.version] || (!isDisabled && domainCount > 0)}
                    title={!isDisabled && domainCount > 0 ? `Cannot disable — ${domainCount} domain(s) attached` : ''}
                    className={`flex w-full items-center justify-center gap-1.5 rounded-md px-3 py-2 text-xs font-medium transition disabled:opacity-50 disabled:cursor-not-allowed ${
                      isDisabled
                        ? 'bg-emerald-600 text-white hover:bg-emerald-700'
                        : 'bg-red-500/10 text-red-400 hover:bg-red-500/20'
                    }`}
                  >
                    <Power size={12} />
                    {toggling[bestVariant.version]
                      ? (isDisabled ? 'Enabling...' : 'Disabling...')
                      : (isDisabled ? 'Enable' : (domainCount > 0 ? `${domainCount} domains — can't disable` : 'Disable'))}
                  </button>

                  {/* Update / Uninstall */}
                  <div className="mt-2 flex gap-2">
                    {!isEol && (
                      <button
                        onClick={() => void handleUpdate(shortVer)}
                        disabled={taskActive}
                        className="flex flex-1 items-center justify-center gap-1.5 rounded-md bg-blue-500/10 px-3 py-2 text-xs font-medium text-blue-400 transition hover:bg-blue-500/20 disabled:cursor-not-allowed disabled:opacity-50"
                      >
                        <RefreshCw size={12} /> Update
                      </button>
                    )}
                    <button
                      onClick={() => void handleUninstall(shortVer)}
                      disabled={domainCount > 0 || taskActive}
                      title={domainCount > 0 ? `Cannot uninstall — ${domainCount} domain(s) attached` : ''}
                      className="flex flex-1 items-center justify-center gap-1.5 rounded-md bg-red-500/10 px-3 py-2 text-xs font-medium text-red-400 transition hover:bg-red-500/20 disabled:cursor-not-allowed disabled:opacity-50"
                    >
                      <Trash2 size={12} /> Uninstall
                    </button>
                  </div>
                </div>
              );
            })}
          </div>
        )}

        {/* Install button */}
        <button
          onClick={() => setShowInstall(!showInstall)}
          className="mt-3 text-xs text-blue-400 hover:text-blue-300"
        >
          + Install {installs.filter(i => i.sapi !== 'cli').length > 0 ? 'another' : ''} PHP version
        </button>
      </div>

      {/* ============ Install Panel ============ */}
      {showInstall && (
        <div className="rounded-lg border border-blue-500/30 bg-blue-500/5 p-5">
          <div className="flex items-start justify-between mb-4">
            <h2 className="text-sm font-semibold text-blue-400">Install PHP</h2>
            <button onClick={() => setShowInstall(false)} className="text-muted-foreground hover:text-card-foreground">
              <X size={16} />
            </button>
          </div>

          {/* Version picker + install button */}
          <div className="flex items-center gap-3 mb-4">
            <div className="flex items-center gap-1.5">
              {['8.2', '8.3', '8.4', '8.5', '8.6'].map(v => (
                <button
                  key={v}
                  onClick={() => { setInstallVer(v); fetchPHPInstallInfo(v).then(setInstallInfo).catch(() => {}); }}
                  className={`rounded-md px-3 py-1.5 text-sm font-medium transition ${
                    installVer === v
                      ? 'bg-blue-600 text-white'
                      : 'bg-accent text-muted-foreground hover:text-foreground'
                  }`}
                >
                  {v}
                  {v === '8.6' && <span className="ml-1 text-[10px] opacity-70">new</span>}
                </button>
              ))}
            </div>
            <button
              onClick={async () => {
                try {
                  await installPHP(installVer);
                  if (!aliveRef.current) return; // unmounted mid-install — cleanup already ran
                  setInstallJob({ status: 'running', version: installVer });
                  pollTask(installVer);
                } catch (e) {
                  setInstallJob({ status: 'error', error: (e as Error).message });
                }
              }}
              disabled={taskActive}
              className="flex items-center gap-1.5 rounded-md bg-emerald-600 px-4 py-1.5 text-sm font-medium text-white hover:bg-emerald-700 disabled:opacity-50"
            >
              {taskActive ? (
                <><RefreshCw size={13} className="animate-spin" /> Installing...</>
              ) : (
                <><Plus size={13} /> Install PHP {installVer}</>
              )}
            </button>
          </div>

          {/* Progress / result */}
          {installJob && taskActive && (
            <div className="rounded-md bg-background p-3 text-xs">
              <p className="text-blue-400 mb-1">Installing PHP {installJob.version}... This may take a minute.</p>
              <div className="h-1 w-full bg-accent rounded-full overflow-hidden">
                <div className="h-full bg-blue-500 rounded-full animate-pulse" style={{ width: '60%' }} />
              </div>
            </div>
          )}

          {installJob && installJob.status === 'done' && (
            <div className="rounded-md bg-emerald-500/10 p-3 text-xs text-emerald-400">
              PHP {installJob.version} installed successfully. PHP list has been refreshed.
            </div>
          )}

          {installJob && installJob.status === 'error' && (
            <div className="rounded-md bg-red-500/10 p-3 text-xs">
              <p className="text-red-400 mb-1">Installation failed: {installJob.error}</p>
              {installJob.output && (
                <pre className="mt-2 max-h-40 overflow-auto text-[10px] text-muted-foreground whitespace-pre-wrap">{installJob.output}</pre>
              )}
            </div>
          )}

          {/* Show commands for reference */}
          {installInfo && !installJob && (
            <div className="text-xs text-muted-foreground">
              <p className="mb-1">Will run on {installInfo.distro}:</p>
              {installInfo.commands.map((cmd, i) => (
                <code key={i} className="block rounded bg-background px-2 py-1 mb-1 font-mono text-muted-foreground">{cmd}</code>
              ))}
            </div>
          )}
        </div>
      )}

      {/* ============ Section 2: Per-Domain PHP Assignments ============ */}
      {installs.length > 0 && (
        <div>
          <div className="mb-3 flex items-center justify-between">
            <h2 className="text-sm font-semibold uppercase tracking-wider text-muted-foreground">Per-Domain PHP Assignments</h2>
            <button
              onClick={openAssignModal}
              disabled={availableDomains.length === 0 || installs.length === 0}
              className="flex items-center gap-1.5 rounded-md bg-blue-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-blue-700 disabled:opacity-40 disabled:cursor-not-allowed"
            >
              <Plus size={12} /> Assign PHP to Domain
            </button>
          </div>

          <div className="rounded-lg border border-border bg-card shadow-md">
            <div className="overflow-x-auto">
              <table className="w-full text-left text-sm">
                <thead>
                  <tr className="border-b border-border text-muted-foreground">
                    <th className="px-5 py-3 font-medium">Domain</th>
                    <th className="px-5 py-3 font-medium">PHP Version</th>
                    <th className="px-5 py-3 font-medium">Port</th>
                    <th className="px-5 py-3 font-medium">Status</th>
                    <th className="px-5 py-3 font-medium">Config</th>
                    <th className="px-5 py-3 font-medium">Actions</th>
                  </tr>
                </thead>
                <tbody>
                  {instances.length === 0 && (
                    <tr>
                      <td colSpan={6} className="px-5 py-8 text-center text-muted-foreground">
                        No PHP assignments yet. Click "Assign PHP to Domain" to get started.
                      </td>
                    </tr>
                  )}
                  {instances.map(inst => {
                    const row = getRow(inst.domain);
                    return (
                      <InstanceRow
                        key={inst.domain}
                        inst={inst}
                        row={row}
                        installs={installs}
                        onStart={() => void handleStartDomain(inst.domain)}
                        onStop={() => void handleStopDomain(inst.domain)}
                        onRemove={() => void handleRemoveDomain(inst.domain)}
                        onChangeVersion={v => void handleChangeVersion(inst.domain, v)}
                        onChangePool={pool => void handleChangePool(inst.domain, pool)}
                        onToggleConfig={() => void handleToggleConfig(inst.domain)}
                        onConfigEdit={(key, val) => handleConfigEdit(inst.domain, key, val)}
                        onSaveConfig={() => void handleSaveConfig(inst.domain)}
                        onResetConfig={() => handleResetConfig(inst.domain)}
                        onWPConfig={() => handleWPConfig(inst.domain)}
                      />
                    );
                  })}
                </tbody>
              </table>
            </div>
          </div>
        </div>
      )}

      {/* ============ Section 3: Quick Actions ============ */}
      {installs.length > 0 && (
        <div>
          <h2 className="mb-3 text-sm font-semibold uppercase tracking-wider text-muted-foreground">Quick Actions</h2>
          <div className="grid grid-cols-1 gap-4 md:grid-cols-3">
            {/* Start All */}
            <div className="rounded-lg border border-border bg-card p-5 shadow-md">
              <div className="mb-3 flex items-center gap-2">
                <Play size={18} className="text-emerald-400" />
                <h3 className="text-sm font-semibold text-card-foreground">Start All PHP</h3>
              </div>
              <p className="mb-4 text-xs text-muted-foreground">
                Start all stopped PHP instances at once.
              </p>
              <button
                onClick={() => void handleStartAll()}
                disabled={startingAll || instances.filter(i => !i.running).length === 0}
                className="flex w-full items-center justify-center gap-1.5 rounded-md bg-emerald-600 px-4 py-2 text-sm font-medium text-white hover:bg-emerald-700 disabled:opacity-40 disabled:cursor-not-allowed"
              >
                <Play size={14} />
                {startingAll ? 'Starting...' : 'Start All'}
              </button>
            </div>

            {/* Stop All */}
            <div className="rounded-lg border border-border bg-card p-5 shadow-md">
              <div className="mb-3 flex items-center gap-2">
                <Square size={18} className="text-red-400" />
                <h3 className="text-sm font-semibold text-card-foreground">Stop All PHP</h3>
              </div>
              <p className="mb-4 text-xs text-muted-foreground">
                Stop all running PHP instances at once.
              </p>
              <button
                onClick={() => void handleStopAll()}
                disabled={stoppingAll || instances.filter(i => i.running).length === 0}
                className="flex w-full items-center justify-center gap-1.5 rounded-md bg-red-600 px-4 py-2 text-sm font-medium text-white hover:bg-red-700 disabled:opacity-40 disabled:cursor-not-allowed"
              >
                <Square size={14} />
                {stoppingAll ? 'Stopping...' : 'Stop All'}
              </button>
            </div>

            {/* WordPress Setup */}
            <div className="rounded-lg border border-amber-500/20 bg-card p-5 shadow-md">
              <div className="mb-3 flex items-center gap-2">
                <Zap size={18} className="text-amber-400" />
                <h3 className="text-sm font-semibold text-card-foreground">WordPress Setup</h3>
              </div>
              <p className="mb-4 text-xs text-muted-foreground">
                One-click: picks a PHP domain, assigns PHP 8.4, sets optimal config (256M, 300s, 64M), and starts.
              </p>
              <button
                onClick={() => void handleWPSetup()}
                disabled={wpSetup || availableDomains.length === 0 || installs.length === 0}
                className="flex w-full items-center justify-center gap-1.5 rounded-md bg-amber-600 px-4 py-2 text-sm font-medium text-white hover:bg-amber-700 disabled:opacity-40 disabled:cursor-not-allowed"
              >
                <Zap size={14} />
                {wpSetup ? 'Setting up...' : 'Quick WordPress Setup'}
              </button>
            </div>
          </div>
        </div>
      )}

      {/* ============ Assign Modal ============ */}
      {showAssignModal && (
        <div className="fixed inset-0 z-50 flex items-start justify-center overflow-y-auto py-10">
          <div className="absolute inset-0 bg-black/60" onClick={() => setShowAssignModal(false)} />
          <div className="relative z-10 w-full max-w-md rounded-xl border border-border bg-background p-6 shadow-2xl">
            {/* Modal header */}
            <div className="mb-5 flex items-center justify-between">
              <h2 className="text-lg font-semibold text-foreground">Assign PHP to Domain</h2>
              <button
                onClick={() => setShowAssignModal(false)}
                className="rounded-md p-1 text-muted-foreground hover:bg-card hover:text-card-foreground"
              >
                <X size={18} />
              </button>
            </div>

            <div className="space-y-4">
              {/* Domain select */}
              <div>
                <label htmlFor="assign-domain" className="mb-1.5 block text-sm font-medium text-card-foreground">
                  Domain
                </label>
                <select
                  id="assign-domain"
                  value={assignDomain}
                  onChange={e => setAssignDomain(e.target.value)}
                  className="w-full rounded-md border border-border bg-card px-3 py-2.5 text-sm text-foreground outline-none focus:border-blue-500 focus:ring-1 focus:ring-blue-500"
                >
                  {availableDomains.length === 0 && (
                    <option value="">No PHP domains available</option>
                  )}
                  {availableDomains.map(d => (
                    <option key={d.host} value={d.host}>{d.host}</option>
                  ))}
                </select>
                <p className="mt-1 text-xs text-muted-foreground">Only domains with type "php" are shown.</p>
              </div>

              {/* Version select */}
              <div>
                <label htmlFor="assign-version" className="mb-1.5 block text-sm font-medium text-card-foreground">
                  PHP Version
                </label>
                <select
                  id="assign-version"
                  value={assignVersion}
                  onChange={e => setAssignVersion(e.target.value)}
                  className="w-full rounded-md border border-border bg-card px-3 py-2.5 text-sm text-foreground outline-none focus:border-blue-500 focus:ring-1 focus:ring-blue-500"
                >
                  {phpVersionOptions(installs).map(o => (
                    <option key={o.version} value={o.version}>{o.label}</option>
                  ))}
                  {installs.every(i => i.sapi === 'cli') && (
                    <option value="" disabled>No FastCGI/FPM binaries found — install php-cgi or php-fpm</option>
                  )}
                </select>
              </div>

              {/* Actions */}
              <div className="flex items-center justify-end gap-3 pt-2">
                <button
                  onClick={() => setShowAssignModal(false)}
                  className="rounded-md px-4 py-2 text-sm text-muted-foreground hover:text-foreground"
                >
                  Cancel
                </button>
                <button
                  onClick={() => void handleAssign()}
                  disabled={assigning || !assignDomain || !assignVersion}
                  className="flex items-center gap-1.5 rounded-md bg-blue-600 px-4 py-2 text-sm font-medium text-white hover:bg-blue-700 disabled:opacity-50"
                >
                  {assigning ? 'Assigning...' : 'Assign'}
                </button>
              </div>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}

/* ------------------------------------------------------------------ */
/*  Instance Row Sub-Component                                         */
/* ------------------------------------------------------------------ */

interface InstanceRowProps {
  inst: DomainPHP;
  row: RowState;
  installs: PHPInstall[];
  onStart: () => void;
  onStop: () => void;
  onRemove: () => void;
  onChangeVersion: (version: string) => void;
  onChangePool: (pool: 'dedicated' | 'shared') => void;
  onToggleConfig: () => void;
  onConfigEdit: (key: string, value: string) => void;
  onSaveConfig: () => void;
  onResetConfig: () => void;
  onWPConfig: () => void;
}

function InstanceRow({
  inst,
  row,
  installs,
  onStart,
  onStop,
  onRemove,
  onChangeVersion,
  onChangePool,
  onToggleConfig,
  onConfigEdit,
  onSaveConfig,
  onResetConfig,
  onWPConfig,
}: InstanceRowProps) {
  const port = inst.listen_addr
    ? inst.listen_addr.includes(':')
      ? inst.listen_addr.split(':').pop()
      : inst.listen_addr
    : '--';

  return (
    <>
      <tr className="border-b border-border/50 hover:bg-background/30">
        {/* Domain */}
        <td className="px-5 py-3">
          <span className="font-semibold text-foreground">{inst.domain}</span>
        </td>

        {/* PHP Version */}
        <td className="px-5 py-3">
          {(() => {
            const opts = phpVersionOptions(installs);
            const branch = (v: string) => v.split('.').slice(0, 2).join('.');
            if (opts.length < 2) {
              return (
                <span className="rounded bg-purple-500/15 px-2 py-0.5 text-xs font-medium text-purple-400">
                  PHP {inst.version}
                </span>
              );
            }
            const current = opts.find(o => branch(o.version) === branch(inst.version))?.version ?? inst.version;
            return (
              <select
                aria-label={`PHP version for ${inst.domain}`}
                value={current}
                onChange={e => { if (e.target.value !== current) onChangeVersion(e.target.value); }}
                title="Switch this domain to another PHP version in one step (its php.ini overrides are kept)"
                className="rounded border border-purple-500/30 bg-purple-500/10 px-2 py-0.5 text-xs font-medium text-purple-300 outline-none"
              >
                {!opts.some(o => o.version === current) && <option value={current}>PHP {current}</option>}
                {opts.map(o => <option key={o.version} value={o.version}>PHP {o.version}</option>)}
              </select>
            );
          })()}
        </td>

        {/* Port */}
        <td className="px-5 py-3">
          <span className="font-mono text-xs text-muted-foreground">
            :{port}
          </span>
        </td>

        {/* Status */}
        <td className="px-5 py-3">
          <span className="flex items-center gap-1.5">
            <span className={`inline-block h-2 w-2 rounded-full ${inst.running ? 'bg-emerald-400' : 'bg-slate-500'}`} />
            <span className={`text-xs ${inst.running ? 'text-emerald-400' : 'text-muted-foreground'}`}>
              {inst.running ? 'Running' : 'Stopped'}
            </span>
          </span>
        </td>

        {/* Config toggle */}
        <td className="px-5 py-3">
          <button
            onClick={onToggleConfig}
            className={`flex items-center gap-1 rounded-md px-2 py-1 text-xs transition ${
              row.configExpanded
                ? 'bg-blue-500/15 text-blue-400'
                : 'bg-accent text-muted-foreground hover:bg-accent-hover'
            }`}
          >
            <Settings size={12} />
            Config
          </button>
        </td>

        {/* Actions */}
        <td className="px-5 py-3">
          <div className="flex items-center gap-2">
            {inst.running ? (
              <button
                onClick={onStop}
                disabled={row.stopping}
                className="flex items-center gap-1 rounded-md bg-red-500/10 px-2.5 py-1 text-xs text-red-400 hover:bg-red-500/20 disabled:opacity-50"
                title="Stop"
              >
                <Square size={12} />
                {row.stopping ? 'Stopping...' : 'Stop'}
              </button>
            ) : (
              <button
                onClick={onStart}
                disabled={row.starting}
                className="flex items-center gap-1 rounded-md bg-emerald-500/10 px-2.5 py-1 text-xs text-emerald-400 hover:bg-emerald-500/20 disabled:opacity-50"
                title="Start"
              >
                <Play size={12} />
                {row.starting ? 'Starting...' : 'Start'}
              </button>
            )}
            <button
              onClick={onRemove}
              disabled={row.removing}
              className="flex items-center gap-1 rounded-md bg-slate-500/10 px-2.5 py-1 text-xs text-muted-foreground hover:bg-red-500/10 hover:text-red-400 disabled:opacity-50"
              title="Remove"
            >
              <Trash2 size={12} />
            </button>
          </div>
        </td>
      </tr>

      {/* Expanded config editor */}
      {row.configExpanded && (
        <tr>
          <td colSpan={6} className="border-b border-border/50 bg-background/50 px-5 py-4">
            {row.configLoading ? (
              <p className="text-xs text-muted-foreground">Loading configuration...</p>
            ) : (
              <div className="space-y-4">
                {/* Pool: overrides only reach a worker of the domain's own (#127) */}
                {inst.dedicated ? (
                  <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
                    <span>This domain has its own PHP worker; these settings apply to it alone.</span>
                    {inst.dedicated_requested && (
                      <button
                        onClick={() => onChangePool('shared')}
                        className="rounded-md bg-accent px-2 py-1 text-xs text-muted-foreground hover:bg-accent-hover"
                      >
                        Use the shared pool
                      </button>
                    )}
                  </div>
                ) : (
                  <div className="flex flex-wrap items-center gap-2 rounded-md border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-xs text-amber-300">
                    <span>
                      This domain runs on the shared system php-fpm pool, so these settings do not take effect.
                      Give it its own PHP worker to apply them.
                    </span>
                    <button
                      onClick={() => onChangePool('dedicated')}
                      className="rounded-md bg-amber-500/20 px-2 py-1 font-medium text-amber-200 hover:bg-amber-500/30"
                    >
                      Use a dedicated pool
                    </button>
                  </div>
                )}
                {/* Config grid */}
                <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-6">
                  {CONFIG_KEYS.map(key => (
                    <div key={key}>
                      <label className="mb-1 block text-xs text-muted-foreground">{CONFIG_LABELS[key]}</label>
                      <input
                        type="text"
                        value={row.configEdits[key] ?? ''}
                        onChange={e => onConfigEdit(key, e.target.value)}
                        className="w-full rounded-md border border-border bg-background px-2.5 py-1.5 text-sm text-foreground outline-none focus:border-blue-500 focus:ring-1 focus:ring-blue-500"
                      />
                    </div>
                  ))}
                </div>

                {/* Config actions */}
                <div className="flex flex-wrap items-center gap-2">
                  <button
                    onClick={onSaveConfig}
                    disabled={!row.configDirty || row.configSaving}
                    className="flex items-center gap-1.5 rounded-md bg-blue-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-blue-700 disabled:opacity-40 disabled:cursor-not-allowed"
                  >
                    {row.configSaving ? 'Saving...' : 'Save'}
                  </button>
                  <button
                    onClick={onResetConfig}
                    className="flex items-center gap-1.5 rounded-md bg-accent px-3 py-1.5 text-xs text-card-foreground hover:bg-accent-hover"
                  >
                    <RotateCcw size={12} />
                    Reset to defaults
                  </button>
                  <button
                    onClick={onWPConfig}
                    className="flex items-center gap-1.5 rounded-md border border-amber-500/30 bg-amber-500/10 px-3 py-1.5 text-xs font-medium text-amber-400 hover:bg-amber-500/20"
                  >
                    <Zap size={12} />
                    WordPress Optimized
                  </button>
                </div>
              </div>
            )}
          </td>
        </tr>
      )}
    </>
  );
}
