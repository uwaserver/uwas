import { useState, useEffect, useCallback } from 'react';
import {
  Archive,
  Plus,
  RefreshCw,
  Trash2,
  RotateCcw,
  CheckCircle,
  XCircle,
  Clock,
  HardDrive,
  Calendar,
  Shield,
  AlertTriangle,
  X,
  Download,
  Globe,
} from 'lucide-react';
import {
  fetchBackups,
  createBackup,
  restoreBackup,
  restoreSiteBackup,
  deleteBackup,
  fetchBackupSchedule,
  updateBackupSchedule,
  fetchFeatures,
  fetchDomains,
  backupDomain,
  downloadBackup,
  type BackupInfo,
  type BackupSchedule,
  type FeatureStatus,
} from '@/lib/api';
import { addDebugLog } from '@/lib/debugLog';
import Card from '@/components/Card';
import FeatureBanner from '@/components/FeatureBanner';
import { useLoadEffect } from '@/hooks/useLoadEffect';

type Provider = 'local' | 's3' | 'sftp';

const PROVIDERS: { value: Provider; label: string }[] = [
  { value: 'local', label: 'Local' },
  { value: 's3', label: 'S3' },
  { value: 'sftp', label: 'SFTP' },
];

const INTERVAL_OPTIONS = [
  { value: '1h', label: 'Every hour' },
  { value: '6h', label: 'Every 6 hours' },
  { value: '12h', label: 'Every 12 hours' },
  { value: '24h', label: 'Every 24 hours' },
  { value: '168h', label: 'Every 7 days' },
  { value: '720h', label: 'Every 30 days' },
  { value: '__custom__', label: 'Custom...' },
];

// Preset option values; anything else the server stores is a custom interval.
const PRESET_INTERVALS = new Set(
  INTERVAL_OPTIONS.filter((o) => o.value !== '__custom__').map((o) => o.value),
);

// Custom interval label shown when the user selects "Custom...". The backend
// parses interval as a Go time.Duration string, so valid formats are like
// "3h", "90m", "48h", "240h". We also accept "Xd" for day-based shorthand.
const CUSTOM_INTERVAL_PLACEHOLDER = 'e.g. 3h, 90m, 2d, 240h';

function isValidCustomInterval(val: string): boolean {
  if (!val) return false;
  // Go time.Duration, including the multi-unit form the server reports for a
  // stored schedule (90m comes back as "1h30m0s"); rejecting it made the
  // prefilled form unsavable, even to change only "keep" (F70000). Plus our
  // "Xd" shorthand.
  return /^(?:\d+(?:\.\d+)?(?:h|m|s|ms|us|µs|ns))+$/.test(val) || /^\d+d$/.test(val);
}

function providerBadge(provider: string) {
  switch (provider) {
    case 'local':
      return (
        <span className="rounded-full bg-muted px-2 py-0.5 text-xs font-medium text-muted-foreground">
          Local
        </span>
      );
    case 's3':
      return (
        <span className="rounded-full bg-muted px-2 py-0.5 text-xs font-medium text-muted-foreground">
          S3
        </span>
      );
    case 'sftp':
      return (
        <span className="rounded-full bg-muted px-2 py-0.5 text-xs font-medium text-muted-foreground">
          SFTP
        </span>
      );
    default:
      return (
        <span className="rounded-full bg-muted px-2 py-0.5 text-xs font-medium text-muted-foreground">
          {provider}
        </span>
      );
  }
}

function formatSize(bytes: number): string {
  if (bytes === 0) return '0 B';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  const i = Math.floor(Math.log(bytes) / Math.log(1024));
  return `${(bytes / Math.pow(1024, i)).toFixed(1)} ${units[i]}`;
}

function formatRelativeTime(dateStr: string): string {
  if (!dateStr) return '--';
  try {
    const date = new Date(dateStr);
    const now = new Date();
    const diffMs = now.getTime() - date.getTime();
    const diffSec = Math.floor(diffMs / 1000);
    const diffMin = Math.floor(diffSec / 60);
    const diffHour = Math.floor(diffMin / 60);
    const diffDay = Math.floor(diffHour / 24);

    if (diffSec < 60) return 'just now';
    if (diffMin < 60) return `${diffMin}m ago`;
    if (diffHour < 24) return `${diffHour}h ago`;
    if (diffDay < 30) return `${diffDay}d ago`;
    return date.toLocaleDateString('en-US', { month: 'short', day: 'numeric', year: 'numeric' });
  } catch {
    return dateStr;
  }
}

function formatDateTime(dateStr: string): string {
  if (!dateStr) return '--';
  try {
    return new Date(dateStr).toLocaleString('en-US', {
      month: 'short',
      day: 'numeric',
      year: 'numeric',
      hour: '2-digit',
      minute: '2-digit',
    });
  } catch {
    return dateStr;
  }
}

/* ── Confirmation Modal ────────────────────────────────────────────── */

const isSiteBackup = (name: string) => name.startsWith('uwas-domain-');

/** The configured domain a site backup was made of; its name holds the host
 *  with every character but letters, digits, "." and "-" as "_". */
function siteOfBackup(name: string, hosts: string[]): string | null {
  const label = /^uwas-domain-(.+)-\d{8}-\d{6}(?:\.\d+)?\.tar\.gz$/.exec(name)?.[1];
  return hosts.find(h => h.replace(/[^A-Za-z0-9.-]/g, '_') === label) ?? null;
}

interface ConfirmModalProps {
  confirmDisabled?: boolean;
  open: boolean;
  title: string;
  children: React.ReactNode;
  confirmLabel: string;
  confirmClass?: string;
  onConfirm: () => void;
  onCancel: () => void;
  loading?: boolean;
}

function ConfirmModal({
  open,
  title,
  children,
  confirmLabel,
  confirmClass = 'bg-red-600 hover:bg-red-700',
  onConfirm,
  onCancel,
  loading,
  confirmDisabled,
}: ConfirmModalProps) {
  if (!open) return null;
  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4">
      <div role="dialog" aria-modal="true" aria-label={title} className="w-full max-w-md rounded-xl border border-border bg-card p-6 shadow-2xl">
        <div className="mb-4 flex items-center justify-between">
          <h3 className="text-lg font-semibold text-foreground">{title}</h3>
          <button aria-label="Close" onClick={onCancel} className="text-muted-foreground hover:text-foreground">
            <X size={18} />
          </button>
        </div>
        <div className="mb-6 text-sm text-card-foreground">{children}</div>
        <div className="flex justify-end gap-3">
          <button
            onClick={onCancel}
            disabled={loading}
            className="rounded-md border border-border px-4 py-2 text-sm font-medium text-card-foreground transition hover:bg-accent disabled:opacity-50"
          >
            Cancel
          </button>
          <button
            onClick={onConfirm}
            disabled={loading || confirmDisabled}
            className={`flex items-center gap-2 rounded-md px-4 py-2 text-sm font-medium text-white transition disabled:opacity-50 ${confirmClass}`}
          >
            {loading && <RefreshCw size={14} className="animate-spin" />}
            {confirmLabel}
          </button>
        </div>
      </div>
    </div>
  );
}

/* ── Main Page ─────────────────────────────────────────────────────── */

export default function Backups() {
  const [backups, setBackups] = useState<BackupInfo[]>([]);
  // Destinations that could not be listed: not the same as empty ones (F73314).
  const [listErrors, setListErrors] = useState<Record<string, string>>({});
  const [schedule, setSchedule] = useState<BackupSchedule | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [status, setStatus] = useState<{ ok: boolean; message: string } | null>(null);

  // Create backup state
  const [createProvider, setCreateProvider] = useState<Provider>('local');
  const [creating, setCreating] = useState(false);

  // Site backup (#125): one domain's files, config and database.
  const [siteHosts, setSiteHosts] = useState<string[]>([]);
  const [siteHost, setSiteHost] = useState('');
  const [siteBackingUp, setSiteBackingUp] = useState(false);
  const [downloading, setDownloading] = useState<string | null>(null);

  // Restore modal state
  const [restoreTarget, setRestoreTarget] = useState<BackupInfo | null>(null);
  const [restoring, setRestoring] = useState(false);
  const [backUpFirst, setBackUpFirst] = useState(true);
  const restoreHost = restoreTarget ? siteOfBackup(restoreTarget.name, siteHosts) : null;

  // Delete modal state
  const [deleteTarget, setDeleteTarget] = useState<BackupInfo | null>(null);
  const [deleting, setDeleting] = useState(false);

  // Schedule edit state
  const [scheduleForm, setScheduleForm] = useState<{
    enabled: boolean;
    interval: string;
    keep: number;
    customInterval: string;
  }>({ enabled: false, interval: '24h', keep: 7, customInterval: '' });
  const [intervalError, setIntervalError] = useState('');
  const [savingSchedule, setSavingSchedule] = useState(false);
  const [featureStatus, setFeatureStatus] = useState<FeatureStatus | null>(null);

  useEffect(() => {
    fetchDomains()
      .then(ds => {
        // Only domains with a web root have files to archive.
        const hosts = (ds ?? []).filter(d => d.root).map(d => d.host).sort();
        setSiteHosts(hosts);
        setSiteHost(prev => prev || hosts[0] || '');
      })
      .catch(() => addDebugLog({ level: 'warn', scope: 'backups', message: 'Failed to fetch domains' }));
  }, []);

  useEffect(() => {
    fetchFeatures()
      .then(f => setFeatureStatus(f.backups ?? null))
      .catch(() => addDebugLog({ level: 'warn', scope: 'backups', message: 'Failed to fetch feature flags' }));
  }, []);

  // syncForm=false refreshes the lists but leaves unsaved schedule edits alone
  // (a created/restored/deleted backup says nothing about the schedule form).
  const load = useCallback(async (syncForm = true) => {
    try {
      // Independent: a failing schedule call must not hide the archive list,
      // nor a failing list leave the schedule card at its defaults (#163).
      const [bRes, sRes] = await Promise.allSettled([fetchBackups(setListErrors), fetchBackupSchedule()]);
      if (bRes.status === 'fulfilled') setBackups(bRes.value ?? []);
      if (sRes.status === 'rejected') throw sRes.reason;
      const s = sRes.value;
      setSchedule(s);
      if (bRes.status === 'rejected') throw bRes.reason;
      if (syncForm) {
        // A stored interval that is not one of the presets (e.g. "90m", or
        // "48h" converted from a saved "2d") matches no <select> option, which
        // silently renders the first preset. Represent it as Custom... with
        // the stored value prefilled so the configured schedule stays visible
        // and round-trips on save.
        // A cron schedule has no interval: offer the daily preset, which
        // replaces the cron only if the form is saved.
        const interval = s.cron ? '24h' : s.interval;
        const preset = PRESET_INTERVALS.has(interval);
        setScheduleForm({
          enabled: s.enabled,
          interval: preset ? interval : '__custom__',
          keep: s.keep > 0 ? s.keep : 7,
          customInterval: preset ? '' : interval,
        });
      }
      setError('');
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setLoading(false);
    }
  }, []);

  useLoadEffect(load);

  // Derived data
  const sortedBackups = [...backups].sort(
    (a, b) => new Date(b.created).getTime() - new Date(a.created).getTime(),
  );
  const latestBackup = sortedBackups[0] ?? null;
  const totalSize = backups.reduce((sum, b) => sum + b.size, 0);

  /* ── Actions ──────────────────────────────────────────────────────── */

  // Auto-dismiss success toasts after 5s; failures stick until cleared by
  // the next action so the user actually sees the error.
  const showStatus = useCallback((s: { ok: boolean; message: string }) => {
    setStatus(s);
    if (s.ok) setTimeout(() => setStatus(prev => (prev === s ? null : prev)), 5000);
  }, []);

  const handleCreate = async () => {
    setCreating(true);
    setStatus(null);
    try {
      const backup = await createBackup(createProvider);
      // Kept on screen (setStatus, not the 5s toast) and states the
      // retention, which may just have removed the oldest archive (#171).
      const keep = schedule?.keep && schedule.keep > 0 ? schedule.keep : null;
      const missing = backup.warnings ?? [];
      setStatus({
        ok: missing.length === 0,
        message: `Backup created: ${backup.name} (${formatSize(backup.size)}).` +
          (missing.length ? ` It is incomplete: ${missing.join('; ')}.` : '') +
          (keep ? ` Only the newest ${keep} backups are kept; older ones are removed.` : ''),
      });
      await load(false);
    } catch (e) {
      showStatus({ ok: false, message: (e as Error).message });
    } finally {
      setCreating(false);
    }
  };

  const handleDownload = async (b: BackupInfo) => {
    setDownloading(b.name);
    setStatus(null);
    try {
      const blob = await downloadBackup(b.name, b.provider);
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = b.name;
      document.body.appendChild(a);
      a.click();
      a.remove();
      setTimeout(() => URL.revokeObjectURL(url), 60_000);
    } catch (e) {
      showStatus({ ok: false, message: 'Download failed: ' + (e as Error).message });
    } finally {
      setDownloading(null);
    }
  };

  const handleSiteBackup = async () => {
    if (!siteHost) return;
    setSiteBackingUp(true);
    setStatus(null);
    try {
      const backup = await backupDomain(siteHost, createProvider);
      const missing = backup.warnings ?? [];
      setStatus({
        ok: missing.length === 0,
        message: `Site backup created: ${backup.name} (${formatSize(backup.size)}). Use Download in the list to save it.` +
          (missing.length ? ` Not complete: ${missing.join('; ')}.` : ''),
      });
      await load(false);
    } catch (e) {
      showStatus({ ok: false, message: (e as Error).message });
    } finally {
      setSiteBackingUp(false);
    }
  };

  const handleRestoreSite = async (target: BackupInfo) => {
    setRestoring(true);
    setStatus(null);
    try {
      const res = await restoreSiteBackup(target.name, target.provider, backUpFirst);
      const skipped = res.skipped ?? [];
      setRestoreTarget(null);
      showStatus({
        ok: skipped.length === 0,
        message: `${res.domain} was restored: files${res.database ? ` and the database ${res.database}` : ''}.` +
          (res.kept_wp_config ? ' The current wp-config.php was kept.' : '') +
          (res.saved_as ? ` The site as it was before is in ${res.saved_as}.` : '') +
          (skipped.length ? ` Not restored: ${skipped.join('; ')}.` : ''),
      });
    } catch (e) {
      setRestoreTarget(null);
      showStatus({ ok: false, message: (e as Error).message });
    } finally {
      setRestoring(false);
    }
    await load(false);
  };

  const handleRestore = async () => {
    if (!restoreTarget) return;
    if (isSiteBackup(restoreTarget.name)) {
      if (restoreHost) await handleRestoreSite(restoreTarget);
      return;
    }
    setRestoring(true);
    setStatus(null);
    try {
      const res = await restoreBackup(restoreTarget.name, restoreTarget.provider);
      const skipped = res?.skipped ?? [];
      setRestoreTarget(null);
      showStatus({
        ok: skipped.length === 0 && !res?.reload_error,
        message: `Backup restored: ${restoreTarget.name}.` +
          (res?.reload_error ? ` The restored configuration was not loaded: ${res.reload_error}. Fix it and reload before you change anything here, or the old one is saved over it.` : '') +
          (skipped.length ? ` Not restored: ${skipped.join('; ')}.` : ''),
      });
      await load(false);
    } catch (e) {
      showStatus({ ok: false, message: (e as Error).message });
    } finally {
      setRestoring(false);
    }
  };

  const handleDelete = async () => {
    if (!deleteTarget) return;
    setDeleting(true);
    setStatus(null);
    try {
      await deleteBackup(deleteTarget.name, deleteTarget.provider);
      setDeleteTarget(null);
      showStatus({ ok: true, message: `Backup deleted: ${deleteTarget.name}` });
      await load(false);
    } catch (e) {
      showStatus({ ok: false, message: (e as Error).message });
    } finally {
      setDeleting(false);
    }
  };

  const handleSaveSchedule = async () => {
    setSavingSchedule(true);
    setStatus(null);
    setIntervalError('');
    try {
      // Resolve the effective interval: custom input overrides the preset
      let effectiveInterval = scheduleForm.interval;
      if (scheduleForm.interval === '__custom__') {
        const custom = scheduleForm.customInterval.trim();
        if (!custom) {
          setIntervalError('Custom interval cannot be empty');
          setSavingSchedule(false);
          return;
        }
        if (!isValidCustomInterval(custom)) {
          setIntervalError('Invalid format. Use e.g. 3h, 90m, 2d, 240h');
          setSavingSchedule(false);
          return;
        }
        // Convert "Xd" to Go duration ("Xd" → e.g. "48h") before sending
        const match = custom.match(/^(\d+)d$/);
        effectiveInterval = match ? `${parseInt(match[1]) * 24}h` : custom;
      }
      await updateBackupSchedule({ ...scheduleForm, interval: effectiveInterval });
      showStatus({ ok: true, message: 'Backup schedule updated' });
      await load();
    } catch (e) {
      showStatus({ ok: false, message: (e as Error).message });
    } finally {
      setSavingSchedule(false);
    }
  };

  /* ── Render ───────────────────────────────────────────────────────── */

  if (loading) {
    return (
      <div className="flex h-96 items-center justify-center text-muted-foreground">
        Loading backups...
      </div>
    );
  }

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-foreground">Backups</h1>
          <p className="text-sm text-muted-foreground">Backup and restore management</p>
        </div>
        <button
          onClick={() => load()}
          className="flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent"
        >
          <RefreshCw size={14} /> Refresh
        </button>
      </div>

      <FeatureBanner feature="backups" status={featureStatus} label="Backup manager" />

      {/* Status message */}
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

      {/* Error */}
      {error && (
        <div className="rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">{error}</div>
      )}
      {Object.entries(listErrors).map(([provider, reason]) => (
        <div key={provider} className="rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">
          Backups at {provider} could not be listed: {reason}
        </div>
      ))}

      {/* Section 1: Overview Cards */}
      <div className="grid grid-cols-2 gap-3 xl:grid-cols-4">
        <Card
          icon={<Archive size={20} />}
          label="Total Backups"
          value={backups.length}
        />
        <Card
          icon={<Clock size={20} />}
          label="Latest Backup"
          value={latestBackup ? formatRelativeTime(latestBackup.created) : 'None'}
        />
        <Card
          icon={<HardDrive size={20} />}
          label="Storage Used"
          value={formatSize(totalSize)}
        />
        <Card
          icon={<Calendar size={20} />}
          label="Auto-Backup"
          value={schedule?.enabled ? 'On' : 'Off'}
        />
      </div>

      {/* Section 2: Create Backup */}
      <div className="rounded-lg border border-border bg-card p-5">
        <div className="mb-4 flex items-center gap-2">
          <Plus size={16} className="text-muted-foreground" />
          <h2 className="text-base font-semibold text-foreground">Create Backup</h2>
        </div>
        <div className="flex flex-col gap-4 sm:flex-row sm:items-end">
          {/* Provider selector */}
          <div>
            <label className="mb-2 block text-xs font-medium text-muted-foreground">
              Provider
            </label>
            <div className="flex flex-wrap gap-1 rounded-lg bg-background p-1">
              {PROVIDERS.map((p) => (
                <button
                  key={p.value}
                  onClick={() => setCreateProvider(p.value)}
                  className={`rounded-md px-4 py-2 text-sm font-medium transition ${
                    createProvider === p.value
                      ? 'bg-primary text-primary-foreground shadow'
                      : 'text-muted-foreground hover:text-foreground'
                  }`}
                >
                  {p.label}
                </button>
              ))}
            </div>
          </div>
          {/* Create button */}
          <button
            onClick={handleCreate}
            disabled={creating}
            className="flex items-center justify-center gap-2 rounded-md bg-primary px-4 py-2 text-sm font-medium text-primary-foreground transition hover:bg-primary-hover disabled:opacity-50"
          >
            {creating ? (
              <RefreshCw size={16} className="animate-spin" />
            ) : (
              <Plus size={16} />
            )}
            {creating ? 'Creating Backup...' : 'Create Backup Now'}
          </button>
        </div>
        <p className="mt-3 text-xs text-muted-foreground">
          Retention: the newest {schedule?.keep && schedule.keep > 0 ? schedule.keep : 7} full backups are kept
          (Keep Last N, below). A new backup removes the oldest one past that limit.
        </p>

        <div className="mt-5 border-t border-border pt-4">
          <div className="mb-3 flex items-center gap-2">
            <Globe size={16} className="text-muted-foreground" />
            <h3 className="text-sm font-semibold text-card-foreground">Back up a site</h3>
          </div>
          <div className="flex flex-col gap-3 sm:flex-row sm:items-end">
            <label className="flex-1">
              <span className="mb-2 block text-xs font-medium text-muted-foreground">Domain</span>
              <select
                aria-label="Site to back up"
                value={siteHost}
                onChange={e => setSiteHost(e.target.value)}
                disabled={siteHosts.length === 0}
                className="w-full rounded-md border border-border bg-background px-3 py-2 text-sm"
              >
                {siteHosts.length === 0 && <option value="">No domains with a web root</option>}
                {siteHosts.map(h => <option key={h} value={h}>{h}</option>)}
              </select>
            </label>
            <button
              onClick={handleSiteBackup}
              disabled={siteBackingUp || !siteHost}
              className="flex items-center justify-center gap-2 rounded-md bg-primary px-4 py-2 text-sm font-medium text-primary-foreground transition hover:bg-primary-hover disabled:opacity-50"
            >
              {siteBackingUp ? <RefreshCw size={16} className="animate-spin" /> : <Archive size={16} />}
              {siteBackingUp ? 'Backing Up Site...' : 'Back Up Site'}
            </button>
          </div>
          <p className="mt-3 text-xs text-muted-foreground">
            Archives the site&apos;s web root (under <code>site/</code>), its domain config (<code>config/</code>) and,
            for WordPress, a dump of the database named in <code>wp-config.php</code> (<code>database/</code>),
            to the provider selected above. Use Restore or Download in the list below.
          </p>
        </div>
      </div>

      {/* Section 3: Backup List */}
      <div className="rounded-lg border border-border bg-card">
        <div className="border-b border-border px-5 py-4">
          <h2 className="text-base font-semibold text-foreground">
            Backup List ({backups.length})
          </h2>
        </div>
        <div className="overflow-x-auto">
          <table className="w-full text-left text-sm">
            <thead>
              <tr className="border-b border-border text-xs text-muted-foreground">
                <th className="px-5 py-3 font-medium">Name</th>
                <th className="px-5 py-3 font-medium">Provider</th>
                <th className="hidden px-5 py-3 font-medium sm:table-cell">Size</th>
                <th className="px-5 py-3 font-medium">Created</th>
                <th className="px-5 py-3 font-medium text-right">Actions</th>
              </tr>
            </thead>
            <tbody>
              {sortedBackups.map((b) => (
                <tr
                  key={`${b.provider}-${b.name}`}
                  className="border-b border-border/50 text-card-foreground transition hover:bg-accent/30"
                >
                  <td className="break-all px-5 py-3 font-mono text-xs sm:break-normal">{b.name}</td>
                  <td className="px-5 py-3">{providerBadge(b.provider)}</td>
                  <td className="hidden px-5 py-3 text-muted-foreground sm:table-cell">{formatSize(b.size)}</td>
                  <td className="px-5 py-3 text-muted-foreground" title={formatDateTime(b.created)}>
                    {formatRelativeTime(b.created)}
                    <span className="block text-xs sm:hidden">{formatSize(b.size)}</span>
                  </td>
                  <td className="px-5 py-3">
                    <div className="flex items-center justify-end gap-1 sm:gap-2">
                      <button
                        onClick={() => handleDownload(b)}
                        disabled={downloading !== null}
                        className="flex items-center gap-1 rounded-md bg-accent/50 px-2.5 py-1.5 text-xs font-medium text-card-foreground transition hover:bg-accent disabled:opacity-50"
                        title="Download this backup"
                      >
                        {downloading === b.name ? <RefreshCw size={14} className="animate-spin" /> : <Download size={14} />} <span className="sr-only sm:not-sr-only">Download</span>
                      </button>
                      <button
                        onClick={() => { setBackUpFirst(true); setRestoreTarget(b); }}
                        className="flex items-center gap-1 rounded-md bg-accent/50 px-2.5 py-1.5 text-xs font-medium text-card-foreground transition hover:bg-accent"
                        title="Restore this backup"
                      >
                        <RotateCcw size={14} /> <span className="sr-only sm:not-sr-only">Restore</span>
                      </button>
                      <button
                        onClick={() => setDeleteTarget(b)}
                        className="flex items-center gap-1 rounded-md px-2.5 py-1.5 text-xs font-medium text-red-400 transition hover:bg-red-600/15"
                        title="Delete this backup"
                      >
                        <Trash2 size={14} /> <span className="sr-only sm:not-sr-only">Delete</span>
                      </button>
                    </div>
                  </td>
                </tr>
              ))}
              {sortedBackups.length === 0 && !error && Object.keys(listErrors).length === 0 && (
                <tr>
                  <td colSpan={5} className="px-5 py-12 text-center text-muted-foreground">
                    <Archive size={32} className="mx-auto mb-3 opacity-40" />
                    No backups yet. Create your first backup.
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
      </div>

      {/* Section 4: Auto-Backup Schedule */}
      <div className="rounded-lg border border-border bg-card p-5">
        <div className="mb-4 flex items-center gap-2">
          <Calendar size={16} className="text-muted-foreground" />
          <h2 className="text-base font-semibold text-foreground">Auto-Backup Schedule</h2>
        </div>

        <div className="space-y-5">
          {/* Enabled toggle */}
          <div className="flex items-center gap-3">
            <button
              role="switch"
              aria-checked={scheduleForm.enabled}
              aria-label="Auto-backup"
              onClick={() =>
                setScheduleForm((prev) => ({ ...prev, enabled: !prev.enabled }))
              }
              className={`relative inline-flex h-6 w-11 shrink-0 cursor-pointer rounded-full transition-colors ${
                scheduleForm.enabled ? 'bg-primary' : 'bg-muted-foreground/50'
              }`}
            >
              <span
                className={`inline-block h-5 w-5 translate-y-0.5 rounded-full bg-white shadow transition-transform ${
                  scheduleForm.enabled ? 'translate-x-[22px]' : 'translate-x-0.5'
                }`}
              />
            </button>
            <span className="text-sm text-card-foreground">
              {scheduleForm.enabled ? 'Auto-backup enabled' : 'Auto-backup disabled'}
            </span>
          </div>

          {schedule?.cron && (
            <p className="text-xs text-muted-foreground">
              Runs on the cron schedule <span className="font-mono text-card-foreground">{schedule.cron}</span> from the config file.
              Saving an interval below replaces it.
            </p>
          )}

          {scheduleForm.enabled && (
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
              {/* Interval */}
              <div>
                <label htmlFor="backups-interval" className="mb-1.5 block text-xs font-medium text-muted-foreground">
                  Interval
                </label>
                <select id="backups-interval"
                  value={scheduleForm.interval}
                  onChange={(e) =>
                    setScheduleForm((prev) => ({ ...prev, interval: e.target.value, customInterval: '' }))
                  }
                  className="w-full rounded-md border border-border bg-background px-3 py-2 text-sm text-foreground outline-none focus:border-brand"
                >
                  {INTERVAL_OPTIONS.map((opt) => (
                    <option key={opt.value} value={opt.value}>
                      {opt.label}
                    </option>
                  ))}
                </select>
                {scheduleForm.interval === '__custom__' && (
                  <div className="mt-2">
                    <input aria-label="Custom interval"
                      type="text"
                      placeholder={CUSTOM_INTERVAL_PLACEHOLDER}
                      value={scheduleForm.customInterval}
                      onChange={(e) =>
                        setScheduleForm((prev) => ({ ...prev, customInterval: e.target.value }))
                      }
                      className={`w-full rounded-md border bg-background px-3 py-2 text-sm text-foreground outline-none focus:border-brand ${
                        intervalError ? 'border-red-500' : 'border-border'
                      }`}
                    />
                    {intervalError && (
                      <p className="mt-1 text-xs text-red-400">{intervalError}</p>
                    )}
                    <p className="mt-1 text-xs text-muted-foreground">
                      Use Go duration format: hours (3h, 48h, 240h), minutes (90m), or days (2d).
                    </p>
                  </div>
                )}
              </div>

              {/* Keep last N */}
              <div>
                <label htmlFor="backups-keep-last-n-backups" className="mb-1.5 block text-xs font-medium text-muted-foreground">
                  Keep Last N Backups
                </label>
                <input id="backups-keep-last-n-backups"
                  type="number"
                  min={1}
                  max={100}
                  value={scheduleForm.keep}
                  onChange={(e) =>
                    setScheduleForm((prev) => ({
                      ...prev,
                      keep: parseInt(e.target.value, 10) || 7,
                    }))
                  }
                  className="w-full rounded-md border border-border bg-background px-3 py-2 text-sm text-foreground outline-none focus:border-brand"
                />
              </div>

              {/* Last backup — the server knows only runs since it started, so
                  fall back to the newest archive in the list (#163). */}
              <div>
                <label className="mb-1.5 block text-xs font-medium text-muted-foreground">
                  Last Backup
                </label>
                <p className="py-2 text-sm text-card-foreground">
                  {schedule?.last_backup
                    ? formatDateTime(schedule.last_backup)
                    : latestBackup ? formatDateTime(latestBackup.created) : '--'}
                </p>
              </div>

              {/* Next backup */}
              <div>
                <label className="mb-1.5 block text-xs font-medium text-muted-foreground">
                  Next Backup
                </label>
                <p className="py-2 text-sm text-card-foreground">
                  {schedule?.next_backup ? formatDateTime(schedule.next_backup) : '--'}
                </p>
              </div>
            </div>
          )}

          {/* Save button */}
          <div className="flex justify-end">
            <button
              onClick={handleSaveSchedule}
              disabled={savingSchedule}
              className="flex items-center justify-center gap-2 rounded-md bg-primary px-4 py-2 text-sm font-medium text-primary-foreground transition hover:bg-primary-hover disabled:opacity-50"
            >
              {savingSchedule && <RefreshCw size={14} className="animate-spin" />}
              {savingSchedule ? 'Saving...' : 'Save Schedule'}
            </button>
          </div>
        </div>
      </div>

      {/* ── Restore Confirmation Modal ──────────────────────────────── */}
      <ConfirmModal
        open={restoreTarget !== null}
        title={restoreTarget && isSiteBackup(restoreTarget.name) ? 'Restore Site' : 'Restore Backup'}
        confirmLabel="Restore Now"
        confirmDisabled={!!restoreTarget && isSiteBackup(restoreTarget.name) && !restoreHost}
        confirmClass="bg-amber-600 hover:bg-amber-700"
        onConfirm={handleRestore}
        onCancel={() => setRestoreTarget(null)}
        loading={restoring}
      >
        <div className="space-y-3">
          <div className="flex items-start gap-2 rounded-md bg-amber-500/10 p-3 text-amber-400">
            <AlertTriangle size={18} className="mt-0.5 shrink-0" />
            {!restoreTarget || !isSiteBackup(restoreTarget.name) ? (
              <p>
                Warning: This will replace the current configuration and certificates
                with the contents of this backup.
              </p>
            ) : restoreHost ? (
              <p>
                This replaces the files and, for WordPress, the database of <strong>{restoreHost}</strong> with
                those in this backup. Posts, orders and uploads changed since then are lost.
              </p>
            ) : (
              <p>The domain of this backup is not on this server. Add it on the Domains page first, then restore.</p>
            )}
          </div>
          {restoreHost && (
            <>
              <ul className="list-disc space-y-1 pl-5 text-xs text-muted-foreground">
                <li>Files added after the backup stay. To clean a hacked site, empty its web root first.</li>
                <li>An existing <code>wp-config.php</code> and the domain&apos;s settings stay as they are.</li>
              </ul>
              <label className="flex items-center gap-2 text-sm text-foreground">
                <input type="checkbox" checked={backUpFirst} disabled={restoring} onChange={e => setBackUpFirst(e.target.checked)} />
                Back up the current site first
              </label>
            </>
          )}
          {restoreTarget && (
            <div className="space-y-1 text-muted-foreground">
              <div className="flex items-center gap-2">
                <Shield size={14} />
                <span className="font-mono text-xs text-foreground">{restoreTarget.name}</span>
              </div>
              <p className="text-xs">
                Provider: {restoreTarget.provider} &middot; Size: {formatSize(restoreTarget.size)} &middot; Created: {formatDateTime(restoreTarget.created)}
              </p>
            </div>
          )}
        </div>
      </ConfirmModal>

      {/* ── Delete Confirmation Modal ───────────────────────────────── */}
      <ConfirmModal
        open={deleteTarget !== null}
        title="Delete Backup"
        confirmLabel="Delete"
        confirmClass="bg-red-600 hover:bg-red-700"
        onConfirm={handleDelete}
        onCancel={() => setDeleteTarget(null)}
        loading={deleting}
      >
        <div className="space-y-3">
          <p>Are you sure you want to permanently delete this backup?</p>
          {deleteTarget && (
            <div className="space-y-1 text-muted-foreground">
              <div className="flex items-center gap-2">
                <Archive size={14} />
                <span className="font-mono text-xs text-foreground">{deleteTarget.name}</span>
              </div>
              <p className="text-xs">
                Provider: {deleteTarget.provider} &middot; Size: {formatSize(deleteTarget.size)}
              </p>
            </div>
          )}
        </div>
      </ConfirmModal>
    </div>
  );
}
