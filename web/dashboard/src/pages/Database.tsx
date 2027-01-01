import React, { useState, useEffect, useCallback, useRef } from 'react';
import { Link } from 'react-router';
import {
  HardDrive,
  RefreshCw,
  Plus,
  Trash2,
  CheckCircle,
  XCircle,
  Copy,
  Table2,
  Play,
  Database as DatabaseIcon,
  Download,
  Upload,
  X,
  AlertTriangle,
  Square,
  RotateCw,
  Stethoscope,
  ChevronRight,
  Container,
  Key,
} from 'lucide-react';
import {
  fetchDBStatus,
  fetchDatabases,
  createDatabase,
  dropDatabase,
  installDatabase,
  uninstallDatabase,
  diagnoseDatabase,
  fetchDBUsers,
  changeDBPassword,
  dropDBUser,
  configureDBRemoteAccess,
  exportDatabase,
  importDatabase,
  DB_IMPORT_MAX_BYTES,
  getAuthHeaders,
  checkAuthFailure,
  startDB,
  stopDB,
  restartDB,
  fetchDockerDBs,
  createDockerDB,
  startDockerDB,
  stopDockerDB,
  removeDockerDB,
  fetchDockerDBDatabases,
  createDockerDBDatabase,
  dropDockerDBDatabase,
  fetchFirewall,
  firewallAllow,
  type DBStatus,
  type DBInfo,
  type DBUser,
  type DockerDBContainer,
  type DBCreateResult,
  fetchDBTables,
  fetchDBColumns,
  runDBQuery,
  fetchTask,
} from '@/lib/api';
import { copyText } from '@/lib/clipboard';
import { quoteIdent } from '@/lib/sql';
import { useConfirm } from '@/components/useConfirm';
import { useLoadEffect } from '@/hooks/useLoadEffect';

/* -- Confirmation Modal -------------------------------------------------- */

interface ConfirmModalProps {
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
}: ConfirmModalProps) {
  if (!open) return null;
  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4">
      <div role="dialog" aria-modal="true" aria-label={title} className="w-full max-w-md rounded-xl border border-border bg-card p-6 shadow-2xl">
        <div className="mb-4 flex items-center justify-between">
          <h3 className="text-lg font-semibold text-foreground">{title}</h3>
          <button onClick={onCancel} aria-label="Close" className="text-muted-foreground hover:text-foreground">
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
            disabled={loading}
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

// Consecutive failed status polls before the install progress gives up.
const maxPollFailures = 5;

/* -- Credentials Panel --------------------------------------------------- */

export function CredentialsPanel({
  name,
  user,
  host,
  password,
  onDismiss,
}: {
  name: string;
  user: string;
  host?: string;
  password: string;
  onDismiss: () => void;
}) {
  const [copied, setCopied] = useState('');
  const [copyError, setCopyError] = useState(false);
  const copiedTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  useEffect(() => () => { if (copiedTimer.current) clearTimeout(copiedTimer.current); }, []);

  const copyToClipboard = async (label: string, text: string) => {
    const ok = await copyText(text);
    setCopyError(!ok);
    setCopied(ok ? label : '');
    if (copiedTimer.current) clearTimeout(copiedTimer.current);
    if (ok) copiedTimer.current = setTimeout(() => setCopied(''), 2000);
  };

  return (
    <div className="rounded-lg border border-emerald-500/30 bg-emerald-500/10 p-5">
      <div className="mb-3 flex items-center justify-between">
        <h3 className="flex items-center gap-2 text-sm font-semibold text-emerald-400">
          <CheckCircle size={16} /> Database Created Successfully
        </h3>
        <button aria-label="Dismiss" onClick={onDismiss} className="text-muted-foreground hover:text-foreground">
          <X size={16} />
        </button>
      </div>
      <p className="mb-4 text-xs text-muted-foreground">
        Save these credentials now. The password will not be shown again.
      </p>
      <div className="space-y-2">
        {[
          { label: 'Database', value: name },
          { label: 'User', value: user },
          ...(host ? [{ label: 'Host', value: host }] : []),
          { label: 'Password', value: password },
        ].map((item) => (
          <div
            key={item.label}
            className="flex items-center justify-between rounded-md bg-background px-4 py-2.5"
          >
            <div>
              <span className="text-xs text-muted-foreground">{item.label}</span>
              <p className="font-mono text-sm text-foreground">{item.value}</p>
            </div>
            <button
              onClick={() => void copyToClipboard(item.label, item.value)}
              className="rounded-md p-1.5 text-muted-foreground transition hover:bg-accent hover:text-foreground"
              title={copied === item.label ? 'Copied' : `Copy ${item.label.toLowerCase()}`}
            >
              {copied === item.label ? <CheckCircle size={14} className="text-emerald-400" /> : <Copy size={14} />}
            </button>
          </div>
        ))}
      </div>
      {copyError && (
        <p role="alert" className="mt-3 text-xs text-red-400">
          Copy failed. Select the visible value and copy it manually.
        </p>
      )}
    </div>
  );
}

/* -- Main Page ----------------------------------------------------------- */

/** "mariadb Ver 15.1 Distrib 10.11.14-MariaDB, for debian..." -> "10.11.14". */
function shortVersion(version: string): string {
  return (/Distrib\s+(\d[\d.]*)/.exec(version) ?? /Ver\s+(\d[\d.]*)/.exec(version))?.[1] ?? version;
}

export default function Database() {
  const { confirmAction: askConfirm } = useConfirm();
  const [pageTab, setPageTab] = useState<'manage' | 'explorer'>('manage');
  const [dbStatus, setDbStatus] = useState<DBStatus | null>(null);
  const [databases, setDatabases] = useState<DBInfo[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [status, setStatus] = useState<{ ok: boolean; message: string } | null>(null);

  // Create form
  const [newDbName, setNewDbName] = useState('');
  const [newDbHost, setNewDbHost] = useState('localhost');
  const [creating, setCreating] = useState(false);

  // Created credentials
  const [credentials, setCredentials] = useState<{
    name: string;
    user: string;
    host?: string;
    password: string;
  } | null>(null);

  // Drop modal
  const [dropTarget, setDropTarget] = useState<DBInfo | null>(null);
  const [dropping, setDropping] = useState(false);

  // Install
  const [installing, setInstalling] = useState(false);

  // DB service action
  const [dbAction, setDbAction] = useState('');

  // Users
  const [dbUsers, setDbUsers] = useState<DBUser[]>([]);
  const [pwUser, setPwUser] = useState<DBUser | null>(null);
  const [newPassword, setNewPassword] = useState('');
  const [changingPw, setChangingPw] = useState(false);
  const [dropUserTarget, setDropUserTarget] = useState<DBUser | null>(null);
  const [droppingUser, setDroppingUser] = useState(false);
  const [remoteForm, setRemoteForm] = useState({ database: '', user: '', host: '%', password: '' });
  const [configuringRemote, setConfiguringRemote] = useState(false);

  // Docker
  const [dockerAvailable, setDockerAvailable] = useState(false);
  const [dockerContainers, setDockerContainers] = useState<DockerDBContainer[]>([]);
  const [dockerVersion, setDockerVersion] = useState('');
  // Why there is no container list although Docker may be there (F73247).
  const [dockerProblem, setDockerProblem] = useState('');
  const [listFailed, setListFailed] = useState(false);
  const [showDockerForm, setShowDockerForm] = useState(false);
  const [dockerForm, setDockerForm] = useState({ engine: 'mariadb', name: '', port: '3307', root_pass: '' });
  const [dockerAction, setDockerAction] = useState('');
  const [expandedContainer, setExpandedContainer] = useState('');
  const [containerDBs, setContainerDBs] = useState<DBInfo[] | null>(null); // null: loading
  const [containerDBsError, setContainerDBsError] = useState('');
  // The list belongs to the open container, and so does its Drop button: an
  // answer for another container, or an older one, is dropped (F73204).
  const openContainerRef = useRef('');
  const containerDBsSeqRef = useRef(0);
  const loadContainerDBs = async (name: string) => {
    if (openContainerRef.current !== name) return;
    const seq = ++containerDBsSeqRef.current;
    const current = () => openContainerRef.current === name && containerDBsSeqRef.current === seq;
    setContainerDBsError('');
    try {
      const dbs = await fetchDockerDBDatabases(name) ?? [];
      if (current()) setContainerDBs(dbs);
    } catch (e) {
      if (!current()) return;
      setContainerDBs([]);
      setContainerDBsError((e as Error).message);
    }
  };
  const [newDockerDBName, setNewDockerDBName] = useState('');
  // With its container: the password belongs under that one only (F73697).
  const [dockerDBResult, setDockerDBResult] = useState<(DBCreateResult & { container: string }) | null>(null);

  // Generic confirm modal (for docker container remove, docker db drop, uninstall)
  const [confirmAction, setConfirmAction] = useState<{
    title: string;
    message: string;
    label: string;
    action: () => Promise<void>;
  } | null>(null);
  const [confirmLoading, setConfirmLoading] = useState(false);

  // Diagnose
  const [diagData, setDiagData] = useState<Record<string, unknown> | null>(null);

  // Import
  const [importing, setImporting] = useState(false);

  // Install task poll handle — kept in a ref so the unmount cleanup can
  // clear it. Without this, navigating away mid-install leaks an interval
  // that fires every 3s forever and calls setState on an unmounted page.
  const installPollRef = useRef<ReturnType<typeof setInterval> | null>(null);
  // The install POST can resolve after the unmount cleanup below has already
  // run; without this flag the continuation re-arms the 3s fetchTask poll
  // interval the cleanup can never clear, and the page keeps polling the
  // server after it is gone.
  const aliveRef = useRef(true);
  useEffect(() => {
    aliveRef.current = true;
    return () => {
      aliveRef.current = false;
      if (installPollRef.current) {
        clearInterval(installPollRef.current);
        installPollRef.current = null;
      }
    };
  }, []);

  // Authenticated download for the Database "Export" button. The /export
  // endpoint requires a Bearer token, so a plain <a href> navigation would
  // land on 401 — fetch with auth, build a blob, and trigger a download.
  const [exportingDB, setExportingDB] = useState<string | null>(null);
  const downloadExport = async (dbName: string) => {
    setExportingDB(dbName);
    setStatus(null);
    try {
      const res = await fetch(exportDatabase(dbName), {
        headers: { 'X-Requested-With': 'XMLHttpRequest', ...getAuthHeaders() },
      });
      await checkAuthFailure(res);
      if (!res.ok) {
        const body = await res.json().catch(() => ({ error: res.statusText }));
        throw new Error(body.error || res.statusText);
      }
      const blob = await res.blob();
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = `${dbName}.sql`;
      document.body.appendChild(a);
      a.click();
      a.remove();
      setTimeout(() => URL.revokeObjectURL(url), 60_000);
    } catch (e) {
      setStatus({ ok: false, message: 'Export failed: ' + (e as Error).message });
    } finally {
      setExportingDB(null);
    }
  };

  const load = useCallback(async () => {
    try {
      // Status first and on its own: a failing list must not leave the
      // Installed/Running cards empty, which read as "not installed" (#177).
      const s = await fetchDBStatus();
      setDbStatus(s);
      // A list that failed is not an empty one, and the rest does not depend
      // on it (F73246).
      try {
        const dbs = await fetchDatabases();
        setDatabases(dbs ?? []);
        setListFailed(false);
        setError('');
      } catch (e) {
        setListFailed(true);
        setError((e as Error).message);
      }
      // Load users (may fail if DB not running)
      fetchDBUsers().then(u => setDbUsers(u ?? [])).catch(() => {});
      // Load Docker containers
      fetchDockerDBs().then(d => {
        setDockerAvailable(d.docker);
        setDockerVersion(d.version || '');
        setDockerContainers(d.containers ?? []);
        setDockerProblem(!d.docker && d.installed ? 'Docker is installed but not answering. Start its service to see and manage the containers.' : '');
      }).catch(e => setDockerProblem(`The containers could not be listed: ${(e as Error).message}`));
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setLoading(false);
    }
  }, []);

  useLoadEffect(load);

  /* -- Actions ----------------------------------------------------------- */

  const handleInstall = async () => {
    setInstalling(true);
    setStatus(null);
    // Clear any prior poll before starting a new install.
    if (installPollRef.current) {
      clearInterval(installPollRef.current);
      installPollRef.current = null;
    }
    try {
      const res = await installDatabase();
      if (!aliveRef.current) return; // unmounted mid-install: cleanup already ran
      setStatus({ ok: true, message: 'MariaDB installation started. This may take a few minutes...' });
      if (res.task_id) {
        let failures = 0;
        installPollRef.current = setInterval(async () => {
          try {
            const task = await fetchTask(res.task_id!);
            failures = 0;
            if (task.status === 'done') {
              if (installPollRef.current) { clearInterval(installPollRef.current); installPollRef.current = null; }
              setStatus({ ok: true, message: 'MariaDB installed successfully.' });
              setInstalling(false);
              await load();
            } else if (task.status === 'error') {
              if (installPollRef.current) { clearInterval(installPollRef.current); installPollRef.current = null; }
              setStatus({ ok: false, message: 'Installation failed: ' + (task.error || 'unknown error') });
              setInstalling(false);
            }
          } catch (e) {
            // One failed request says nothing about the installation (F73205).
            if (++failures < maxPollFailures) return;
            if (installPollRef.current) { clearInterval(installPollRef.current); installPollRef.current = null; }
            setStatus({ ok: false, message: `Lost contact with the server: ${(e as Error).message}. The installation may still be running.` });
            setInstalling(false);
          }
        }, 3000);
      } else {
        await load();
        setInstalling(false);
      }
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
      setInstalling(false);
    }
  };

  const handleDBAction = async (action: 'start' | 'stop' | 'restart') => {
    setDbAction(action);
    setStatus(null);
    try {
      if (action === 'start') await startDB();
      else if (action === 'stop') await stopDB();
      else await restartDB();
      setStatus({ ok: true, message: `MariaDB ${action} succeeded` });
      await load();
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
    } finally {
      setDbAction('');
    }
  };

  const handleCreate = async () => {
    if (!newDbName.trim() || creating) return; // Enter passes the disabled button (F73698)
    setCreating(true);
    setStatus(null);
    setCredentials(null);
    try {
      const result = await createDatabase(newDbName.trim(), undefined, undefined, newDbHost.trim() || undefined);
      setCredentials({
        name: result.name,
        user: result.user,
        host: result.host,
        password: result.password,
      });
      setNewDbName('');
      setNewDbHost('localhost');
      setStatus({ ok: true, message: `Database "${result.name}" created successfully` });
      await load();
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
    } finally {
      setCreating(false);
    }
  };

  const handleConfigureRemote = async () => {
    if (!remoteForm.user.trim()) return;
    setConfiguringRemote(true);
    setStatus(null);
    setCredentials(null);
    try {
      const result = await configureDBRemoteAccess({
        database: remoteForm.database || undefined,
        user: remoteForm.user.trim(),
        host: remoteForm.host.trim() || '%',
        password: remoteForm.password || undefined,
      });
      setCredentials({
        name: result.database || '(no database grant)',
        user: result.user,
        host: result.host,
        password: result.password || remoteForm.password,
      });
      setRemoteForm({ database: '', user: '', host: '%', password: '' });
      setStatus({ ok: true, message: `Remote MySQL enabled via ${result.config_path}; service restarted` });
      await load();

      // If the host firewall is active, MySQL will still be unreachable from
      // outside until 3306/tcp is allowed — ask before opening it.
      try {
        const fw = await fetchFirewall();
        if (fw.active) {
          const srcHost = result.host && result.host !== '%' ? result.host : '';
          const fromLabel = srcHost || 'anywhere';
          const ok = await askConfirm({
            title: 'Firewall is active',
            message: `Remote MySQL is listening on all interfaces, but the firewall is on. Allow TCP 3306 from ${fromLabel}? Without this rule, external clients cannot connect.`,
            confirmLabel: srcHost ? `Allow 3306 from ${srcHost}` : 'Allow 3306 from anywhere',
          });
          if (ok) {
            try {
              await firewallAllow('3306', 'tcp', srcHost || undefined);
              setStatus({ ok: true, message: `Remote MySQL enabled; firewall allow 3306/tcp from ${fromLabel} added` });
            } catch (e) {
              // The operator asked for this rule: without it clients cannot connect (F73214).
              setStatus({ ok: false, message: `Remote MySQL enabled, but the firewall rule for 3306/tcp from ${fromLabel} was not added: ${(e as Error).message}` });
            }
          }
        }
      } catch {
        // The firewall status is best-effort; remote access already succeeded.
      }
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
    } finally {
      setConfiguringRemote(false);
    }
  };

  const handleDrop = async () => {
    if (!dropTarget) return;
    setDropping(true);
    setStatus(null);
    try {
      await dropDatabase(dropTarget.name);
      setDropTarget(null);
      setStatus({ ok: true, message: `Database "${dropTarget.name}" dropped` });
      await load();
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
    } finally {
      setDropping(false);
    }
  };

  const handleDropUser = async () => {
    if (!dropUserTarget) return;
    setDroppingUser(true);
    setStatus(null);
    try {
      await dropDBUser(dropUserTarget.user, dropUserTarget.host);
      setStatus({ ok: true, message: `Dropped user ${dropUserTarget.user}@${dropUserTarget.host}` });
      setDropUserTarget(null);
      if (pwUser?.user === dropUserTarget.user && pwUser?.host === dropUserTarget.host) {
        setPwUser(null);
        setNewPassword('');
      }
      await load();
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
    } finally {
      setDroppingUser(false);
    }
  };

  /* -- Render ------------------------------------------------------------ */

  if (loading) {
    return (
      <div className="flex h-96 items-center justify-center text-muted-foreground">
        Loading database status...
      </div>
    );
  }

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-foreground">Database</h1>
          <p className="text-sm text-muted-foreground">MySQL / MariaDB management</p>
        </div>
        <button
          onClick={load}
          className="flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent"
        >
          <RefreshCw size={14} /> Refresh
        </button>
      </div>

      {/* Tab selector */}
      <div className="flex border-b border-border">
        <button onClick={() => setPageTab('manage')}
          className={`flex items-center gap-1.5 px-4 py-3 text-sm font-medium border-b-2 transition-colors ${
            pageTab === 'manage' ? 'border-brand text-foreground' : 'border-transparent text-muted-foreground hover:text-foreground'
          }`}>
          <HardDrive size={14} /> Management
        </button>
        <button onClick={() => setPageTab('explorer')}
          className={`flex items-center gap-1.5 px-4 py-3 text-sm font-medium border-b-2 transition-colors ${
            pageTab === 'explorer' ? 'border-brand text-foreground' : 'border-transparent text-muted-foreground hover:text-foreground'
          }`}>
          <Table2 size={14} /> SQL Explorer
        </button>
      </div>

      {/* SQL Explorer tab */}
      {pageTab === 'explorer' && <SQLExplorer databases={databases} />}

      {/* Management tab */}
      {pageTab === 'manage' && <>

      {/* Status messages */}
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

      {error && (
        <div className="rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">{error}</div>
      )}

      {/* The server: its state and its controls in one row */}
      <div className="flex flex-wrap items-center gap-x-4 gap-y-3 rounded-lg border border-border bg-card px-5 py-4">
        <span className="flex h-10 w-10 shrink-0 items-center justify-center rounded-lg bg-accent text-muted-foreground">
          <HardDrive size={20} />
        </span>
        <div className="min-w-[60%] flex-1 sm:min-w-0">
          <p className="truncate text-sm font-semibold text-foreground">
            {dbStatus && !dbStatus.installed ? 'MySQL / MariaDB' : dbStatus?.backend || 'Unknown'}
            {dbStatus?.version && <span className="ml-2 font-mono text-xs font-normal text-muted-foreground" title={dbStatus.version}>{shortVersion(dbStatus.version)}</span>}
          </p>
          <p className={`mt-0.5 flex items-center gap-1.5 text-xs ${dbStatus?.running ? 'text-emerald-400' : 'text-muted-foreground'}`}>
            <span className={`h-1.5 w-1.5 rounded-full ${dbStatus?.running ? 'bg-emerald-400' : 'bg-muted-foreground'}`} />
            {!dbStatus ? 'Status unknown' : !dbStatus.installed ? 'Not installed' : dbStatus.running ? 'Running' : 'Stopped'}
          </p>
        </div>
        {dbStatus?.installed && (
        <div className="flex items-center gap-2">
          {!dbStatus.running ? (
            <button
              onClick={() => handleDBAction('start')}
              disabled={!!dbAction}
              className="flex items-center gap-1.5 rounded-md bg-primary px-4 py-2 text-sm font-medium text-primary-foreground transition hover:bg-primary-hover disabled:opacity-50"
            >
              {dbAction === 'start' ? (
                <RefreshCw size={14} className="animate-spin" />
              ) : (
                <Play size={14} />
              )}
              Start MariaDB
            </button>
          ) : (
            <>
              <button
                onClick={() => handleDBAction('stop')}
                disabled={!!dbAction}
                className="flex items-center gap-1.5 rounded-md border border-border px-3 py-2 text-sm font-medium text-card-foreground transition hover:bg-accent disabled:opacity-50"
              >
                {dbAction === 'stop' ? (
                  <RefreshCw size={14} className="animate-spin" />
                ) : (
                  <Square size={14} />
                )}
                Stop
              </button>
              <button
                onClick={() => handleDBAction('restart')}
                disabled={!!dbAction}
                className="flex items-center gap-1.5 rounded-md border border-border px-3 py-2 text-sm font-medium text-card-foreground transition hover:bg-accent disabled:opacity-50"
              >
                {dbAction === 'restart' ? (
                  <RefreshCw size={14} className="animate-spin" />
                ) : (
                  <RotateCw size={14} />
                )}
                Restart
              </button>
            </>
          )}
        </div>
        )}
      </div>

      {/* Install MariaDB (if not installed) */}
      {dbStatus && !dbStatus.installed && (
        <div className="rounded-lg border border-amber-500/30 bg-amber-500/10 p-5">
          <div className="flex items-start gap-3">
            <AlertTriangle size={20} className="mt-0.5 shrink-0 text-amber-400" />
            <div className="flex-1">
              <h3 className="text-sm font-semibold text-amber-400">
                MariaDB Not Installed
              </h3>
              <p className="mt-1 text-sm text-muted-foreground">
                MariaDB is required for database management. Click below to install it automatically.
              </p>
              <button
                onClick={handleInstall}
                disabled={installing}
                className="mt-3 flex items-center gap-2 rounded-md bg-amber-600 px-4 py-2 text-sm font-medium text-white transition hover:bg-amber-700 disabled:opacity-50"
              >
                {installing ? (
                  <RefreshCw size={14} className="animate-spin" />
                ) : (
                  <Download size={14} />
                )}
                {installing ? 'Installing...' : 'Install MariaDB'}
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Created credentials */}
      {credentials && (
        <CredentialsPanel
          name={credentials.name}
          user={credentials.user}
          host={credentials.host}
          password={credentials.password}
          onDismiss={() => setCredentials(null)}
        />
      )}

      {/* Database List */}
      <div className="rounded-lg border border-border bg-card">
        <div className="border-b border-border px-5 py-4">
          <h2 className="text-sm font-semibold text-card-foreground">
            Databases ({dbStatus?.installed && !dbStatus.running ? 'stopped' : listFailed ? 'unknown' : databases.length})
          </h2>
        </div>
        {dbStatus?.installed && (
        <div className="border-b border-border px-5 py-4">
          <div className="grid gap-4 sm:grid-cols-[minmax(0,1fr)_180px_auto] sm:items-start">
            <div className="flex-1">
              <label htmlFor="database-database-name" className="mb-1.5 block text-xs font-medium text-muted-foreground">
                Database Name
              </label>
              <input id="database-database-name"
                type="text"
                value={newDbName}
                onChange={(e) => setNewDbName(e.target.value)}
                placeholder="my_database"
                className="w-full rounded-md border border-border bg-background px-3 py-2 text-sm text-foreground outline-none focus:border-brand"
                onKeyDown={(e) => {
                  if (e.key === 'Enter') handleCreate();
                }}
              />
              <p className="mt-1 text-xs text-muted-foreground">
                A user with the same name will be created automatically.
              </p>
            </div>
            <div>
              <label htmlFor="database-user-host" className="mb-1.5 block text-xs font-medium text-muted-foreground">
                User Host
              </label>
              <select id="database-user-host"
                value={newDbHost}
                onChange={(e) => setNewDbHost(e.target.value)}
                className="w-full rounded-md border border-border bg-background px-3 py-2 text-sm text-foreground outline-none focus:border-brand"
              >
                <option value="localhost">localhost</option>
                <option value="%">remote (%)</option>
              </select>
              <p className="mt-1 text-xs text-muted-foreground">
                For remote, first enable remote access below.
              </p>
            </div>
            <button
              onClick={handleCreate}
              disabled={creating || !newDbName.trim()}
              className="flex items-center justify-center gap-2 rounded-md bg-primary px-4 py-2 sm:mt-[22px] text-sm font-medium text-primary-foreground transition hover:bg-primary-hover disabled:opacity-50"
            >
              {creating ? (
                <RefreshCw size={16} className="animate-spin" />
              ) : (
                <Plus size={16} />
              )}
              {creating ? 'Creating...' : 'Create Database'}
            </button>
          </div>
        </div>
        )}
        <div className="overflow-x-auto">
          <table className="w-full text-left text-sm">
            <thead>
              <tr className="border-b border-border text-xs text-muted-foreground">
                <th className="px-5 py-3 font-medium">Name</th>
                <th className="hidden px-5 py-3 font-medium md:table-cell">User</th>
                <th className="hidden px-5 py-3 font-medium md:table-cell">Host</th>
                <th className="hidden px-5 py-3 font-medium md:table-cell">Size</th>
                <th className="hidden px-5 py-3 font-medium md:table-cell">Tables</th>
                <th className="px-5 py-3 font-medium text-right">Actions</th>
              </tr>
            </thead>
            <tbody>
              {databases.map((db) => (
                <tr
                  key={db.name}
                  className="border-b border-border/50 text-card-foreground transition hover:bg-accent/30"
                >
                  <td className="break-all px-5 py-3 font-mono text-xs">
                    {db.name}
                    <p className="mt-1 wrap-anywhere font-sans text-xs text-muted-foreground md:hidden">{`${db.user}@${db.host} · ${db.size || '--'} · ${db.tables ?? '--'} tables`}</p>
                  </td>
                  <td className="hidden px-5 py-3 font-mono text-xs text-muted-foreground md:table-cell">{db.user}</td>
                  <td className="hidden px-5 py-3 text-muted-foreground md:table-cell">{db.host}</td>
                  <td className="hidden px-5 py-3 text-muted-foreground md:table-cell">{db.size || '--'}</td>
                  <td className="hidden px-5 py-3 text-muted-foreground md:table-cell">
                    {db.tables !== undefined ? db.tables : '--'}
                  </td>
                  <td className="px-5 py-3">
                    <div className="flex items-center justify-end gap-2">
                      <button
                        onClick={() => downloadExport(db.name)}
                        disabled={exportingDB === db.name}
                        className="flex items-center gap-1 rounded-md bg-accent/50 px-2.5 py-1.5 text-xs font-medium text-card-foreground transition hover:bg-accent disabled:opacity-50"
                        title="Export SQL dump"
                      >
                        {exportingDB === db.name ? (
                          <RefreshCw size={14} className="animate-spin" />
                        ) : (
                          <Download size={14} />
                        )}
                        <span className="sr-only sm:not-sr-only">Export</span>
                      </button>
                      <label
                        className={`flex cursor-pointer items-center gap-1 rounded-md bg-accent/50 px-2.5 py-1.5 text-xs font-medium text-card-foreground transition hover:bg-accent ${importing ? 'opacity-50 pointer-events-none' : ''}`}
                        title={`Import a .sql file into ${db.name} (up to ${DB_IMPORT_MAX_BYTES / 1024 / 1024} MB). A dump that creates or switches to another database (CREATE DATABASE / USE) is refused.`}
                      >
                        {importing ? <RefreshCw size={14} className="animate-spin" /> : <Upload size={14} />} <span className="sr-only sm:not-sr-only">Import</span>
                        <input type="file" accept=".sql" className="hidden" onChange={async (e) => {
                          const file = e.target.files?.[0];
                          if (!file) return;
                          if (file.size > DB_IMPORT_MAX_BYTES) {
                            setStatus({ ok: false, message: `${file.name} is ${(file.size / 1024 / 1024).toFixed(0)} MB; the panel imports up to ${DB_IMPORT_MAX_BYTES / 1024 / 1024} MB. Import larger dumps over SSH with the mariadb client.` });
                            e.target.value = '';
                            return;
                          }
                          setImporting(true);
                          try {
                            await importDatabase(db.name, file);
                            setStatus({ ok: true, message: `Imported ${file.name} into ${db.name}` });
                            await load();
                          } catch (err) {
                            setStatus({ ok: false, message: (err as Error).message });
                          } finally {
                            setImporting(false);
                            e.target.value = '';
                          }
                        }} />
                      </label>
                      <button
                        onClick={() => setDropTarget(db)}
                        className="flex items-center gap-1 rounded-md px-2.5 py-1.5 text-xs font-medium text-red-400 transition hover:bg-red-600/15"
                        title="Drop this database"
                      >
                        <Trash2 size={14} /> <span className="sr-only sm:not-sr-only">Drop</span>
                      </button>
                    </div>
                  </td>
                </tr>
              ))}
              {databases.length === 0 && (
                <tr>
                  <td colSpan={6} className="px-5 py-12 text-center text-muted-foreground">
                    <HardDrive size={32} className="mx-auto mb-3 opacity-40" />
                    {dbStatus?.installed && !dbStatus.running
                      ? 'MariaDB is stopped, so its databases cannot be listed. They are still on disk; start MariaDB to see them.'
                      : listFailed ? 'The databases could not be listed; the reason is above.'
                      : <>No databases found.{' '}
                        {dbStatus?.installed
                          ? 'Create your first database above.'
                          : 'Install MariaDB to get started.'}</>}
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
      </div>

      {/* Drop Confirmation Modal */}
      <ConfirmModal
        open={dropTarget !== null}
        title="Drop Database"
        confirmLabel="Drop Database"
        confirmClass="bg-red-600 hover:bg-red-700"
        onConfirm={handleDrop}
        onCancel={() => setDropTarget(null)}
        loading={dropping}
      >
        <div className="space-y-3">
          <div className="flex items-start gap-2 rounded-md bg-red-500/10 p-3 text-red-400">
            <AlertTriangle size={18} className="mt-0.5 shrink-0" />
            <p>
              This will permanently delete the database and all its data. This action cannot be
              undone.
            </p>
          </div>
          {dropTarget && (
            <div className="space-y-1 text-muted-foreground">
              <div className="flex items-center gap-2">
                <HardDrive size={14} />
                <span className="font-mono text-xs text-foreground">{dropTarget.name}</span>
              </div>
              <p className="text-xs">
                User: {dropTarget.user} &middot; Host: {dropTarget.host}
                {dropTarget.size ? ` \u00b7 Size: ${dropTarget.size}` : ''}
              </p>
            </div>
          )}
        </div>
      </ConfirmModal>

      {/* Drop Database User Confirmation */}
      <ConfirmModal
        open={dropUserTarget !== null}
        title="Drop Database User"
        confirmLabel="Drop User"
        confirmClass="bg-red-600 hover:bg-red-700"
        onConfirm={handleDropUser}
        onCancel={() => setDropUserTarget(null)}
        loading={droppingUser}
      >
        <div className="space-y-3">
          <div className="flex items-start gap-2 rounded-md bg-red-500/10 p-3 text-red-400">
            <AlertTriangle size={18} className="mt-0.5 shrink-0" />
            <p>
              This removes the MySQL/MariaDB account only. Databases they own are not dropped.
              Apps still using this login will fail to connect.
            </p>
          </div>
          {dropUserTarget && (
            <p className="font-mono text-xs text-foreground">
              {dropUserTarget.user}@{dropUserTarget.host}
            </p>
          )}
        </div>
      </ConfirmModal>

      {/* Generic Confirm Modal (docker container remove, docker db drop, uninstall) */}
      <ConfirmModal
        open={confirmAction !== null}
        title={confirmAction?.title ?? ''}
        confirmLabel={confirmAction?.label ?? 'Confirm'}
        confirmClass="bg-red-600 hover:bg-red-700"
        onConfirm={async () => {
          if (!confirmAction) return;
          setConfirmLoading(true);
          try {
            await confirmAction.action();
          } catch (e) { setStatus({ ok: false, message: (e as Error).message }); }
          finally {
            setConfirmLoading(false);
            setConfirmAction(null);
          }
        }}
        onCancel={() => setConfirmAction(null)}
        loading={confirmLoading}
      >
        <div className="flex items-start gap-2 rounded-md bg-red-500/10 p-3 text-red-400">
          <AlertTriangle size={18} className="mt-0.5 shrink-0" />
          <p>{confirmAction?.message}</p>
        </div>
      </ConfirmModal>

      {/* Database Users */}
      {dbUsers.length > 0 && (
        <div className="rounded-lg border border-border bg-card">
          <div className="border-b border-border px-5 py-4">
            <h2 className="flex items-center gap-2 text-sm font-semibold text-card-foreground">
              <Key size={14} /> Database Users ({dbUsers.length})
            </h2>
          </div>
          <div className="overflow-x-auto">
            <table className="w-full text-left text-sm">
              <thead>
                <tr className="border-b border-border text-xs text-muted-foreground">
                  <th className="px-5 py-3 font-medium">User</th>
                  <th className="hidden px-5 py-3 font-medium md:table-cell">Host</th>
                  <th className="px-5 py-3 font-medium text-right">Actions</th>
                </tr>
              </thead>
              <tbody>
                {dbUsers.map(u => (
                  <tr key={u.user + u.host} className="border-b border-border/50 text-card-foreground hover:bg-accent/30">
                    <td className="break-all px-5 py-3 font-mono text-xs">
                      {u.user}
                      <p className="mt-1 wrap-anywhere font-sans text-xs text-muted-foreground md:hidden">{`Host: ${u.host}`}</p>
                    </td>
                    <td className="hidden px-5 py-3 text-muted-foreground md:table-cell">{u.host}</td>
                    <td className="px-5 py-3 text-right">
                      {pwUser?.user === u.user && pwUser?.host === u.host ? (
                        <div className="flex flex-wrap items-center justify-end gap-2">
                          <input type="password" aria-label={`New password for ${u.user}`} value={newPassword} onChange={e => setNewPassword(e.target.value)}
                            placeholder="New password" className="w-40 rounded border border-border bg-background px-2 py-1 text-xs text-foreground outline-none" />
                          <button disabled={changingPw || !newPassword} onClick={async () => {
                            setChangingPw(true);
                            try {
                              await changeDBPassword(u.user, u.host, newPassword);
                              setStatus({ ok: true, message: `Password changed for ${u.user}` });
                              setPwUser(null); setNewPassword('');
                            } catch (e) { setStatus({ ok: false, message: (e as Error).message }); }
                            finally { setChangingPw(false); }
                          }} className="rounded bg-primary px-2 py-1 text-xs text-primary-foreground disabled:opacity-50">
                            {changingPw ? '...' : 'Save'}
                          </button>
                          <button onClick={() => { setPwUser(null); setNewPassword(''); }} className="text-xs text-muted-foreground">Cancel</button>
                        </div>
                      ) : (
                        <div className="flex items-center justify-end gap-2">
                          <button onClick={() => { setPwUser(u); setNewPassword(''); }} className="flex items-center gap-1 rounded-md bg-accent/50 px-2.5 py-1.5 text-xs text-card-foreground hover:bg-accent">
                            <Key size={14} /> <span className="sr-only sm:not-sr-only">Change Password</span>
                          </button>
                          <button
                            onClick={() => setDropUserTarget(u)}
                            className="flex items-center gap-1 rounded-md px-2.5 py-1.5 text-xs font-medium text-red-400 transition hover:bg-red-600/15"
                            title={`Drop ${u.user}@${u.host}`}
                          >
                            <Trash2 size={14} /> <span className="sr-only sm:not-sr-only">Drop</span>
                          </button>
                        </div>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      )}

      {/* Remote Access */}
      {dbStatus?.installed && (
        <details className="group rounded-lg border border-border bg-card">
          <summary className="flex cursor-pointer list-none items-center gap-2 px-5 py-4">
            <ChevronRight size={14} className="text-muted-foreground transition-transform group-open:rotate-90" />
            <h2 className="text-sm font-semibold text-card-foreground">Remote MySQL Access</h2>
            <span className="text-xs text-muted-foreground">Let another machine connect to this server</span>
          </summary>
          <div className="border-t border-border p-5">
          <div className="grid gap-3 md:grid-cols-4">
            <div>
              <label htmlFor="database-database-grant" className="mb-1 block text-xs text-muted-foreground">Database grant</label>
              <select id="database-database-grant"
                value={remoteForm.database}
                onChange={e => setRemoteForm(f => ({ ...f, database: e.target.value, user: f.user || e.target.value }))}
                className="w-full rounded border border-border bg-background px-2 py-2 text-sm text-foreground outline-none"
              >
                <option value="">No database grant</option>
                {databases.map(db => <option key={db.name} value={db.name}>{db.name}</option>)}
              </select>
            </div>
            <div>
              <label htmlFor="database-user" className="mb-1 block text-xs text-muted-foreground">User</label>
              <input id="database-user"
                value={remoteForm.user}
                onChange={e => setRemoteForm(f => ({ ...f, user: e.target.value }))}
                placeholder="remote_user"
                className="w-full rounded border border-border bg-background px-2 py-2 text-sm text-foreground outline-none"
              />
            </div>
            <div>
              <label htmlFor="database-host" className="mb-1 block text-xs text-muted-foreground">Host</label>
              <input id="database-host"
                value={remoteForm.host}
                onChange={e => setRemoteForm(f => ({ ...f, host: e.target.value }))}
                placeholder="%"
                className="w-full rounded border border-border bg-background px-2 py-2 text-sm text-foreground outline-none"
              />
            </div>
            <div>
              <label htmlFor="database-password" className="mb-1 block text-xs text-muted-foreground">Password</label>
              <input id="database-password"
                type="password"
                value={remoteForm.password}
                onChange={e => setRemoteForm(f => ({ ...f, password: e.target.value }))}
                placeholder="auto-generate"
                className="w-full rounded border border-border bg-background px-2 py-2 text-sm text-foreground outline-none"
              />
            </div>
          </div>
          <div className="mt-3 flex flex-wrap items-center justify-between gap-3">
            <p className="text-xs text-muted-foreground">
              Sets MySQL/MariaDB <code className="font-mono">bind-address = 0.0.0.0</code>, creates <code className="font-mono">user@host</code>, grants the selected database, then restarts the service.
            </p>
            <button
              onClick={handleConfigureRemote}
              disabled={configuringRemote || !remoteForm.user.trim()}
              className="flex items-center gap-2 rounded-md bg-primary px-4 py-2 text-sm font-medium text-primary-foreground transition hover:bg-primary-hover disabled:opacity-50"
            >
              {configuringRemote ? <RefreshCw size={14} className="animate-spin" /> : <Key size={14} />}
              Enable Remote Access
            </button>
          </div>
          </div>
        </details>
      )}

      {/* Docker Database Containers */}
      {dockerProblem && (
        <div className="rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">{dockerProblem}</div>
      )}
      {!dockerAvailable && !dockerProblem && (
        <div className="rounded-lg border border-border bg-card p-5">
          <h2 className="flex items-center gap-2 text-sm font-semibold text-card-foreground mb-2">
            Docker Containers
          </h2>
          <p className="text-xs text-muted-foreground mb-3">
            Docker is not installed. Install it from the <Link to="/packages" className="text-brand hover:underline">Packages</Link> page to create containerized MariaDB, MySQL, or PostgreSQL databases.
          </p>
        </div>
      )}
      {dockerAvailable && (
        <div className="rounded-lg border border-border bg-card">
          <div className="border-b border-border px-5 py-4 flex flex-wrap items-center justify-between gap-2">
            <h2 className="flex items-center gap-2 text-sm font-semibold text-card-foreground">
              <Container size={14} /> Docker Containers
              {dockerVersion && <span className="text-xs font-normal text-muted-foreground">v{dockerVersion}</span>}
            </h2>
            <button onClick={() => setShowDockerForm(!showDockerForm)}
              className="flex items-center gap-1 rounded-md bg-primary px-3 py-1.5 text-xs text-primary-foreground hover:bg-primary-hover">
              <Plus size={14} /> New Container
            </button>
          </div>

          {showDockerForm && (
            <div className="border-b border-border p-5">
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4">
                <div>
                  <label htmlFor="database-engine" className="mb-1 block text-xs text-muted-foreground">Engine</label>
                  <select id="database-engine" value={dockerForm.engine} onChange={e => setDockerForm({ ...dockerForm, engine: e.target.value })}
                    className="w-full rounded border border-border bg-background px-2 py-1.5 text-sm text-foreground outline-none">
                    <option value="mariadb">MariaDB</option>
                    <option value="mysql">MySQL</option>
                    <option value="postgresql">PostgreSQL</option>
                  </select>
                </div>
                <div>
                  <label htmlFor="database-name" className="mb-1 block text-xs text-muted-foreground">Name</label>
                  <input id="database-name" type="text" value={dockerForm.name} onChange={e => setDockerForm({ ...dockerForm, name: e.target.value })}
                    placeholder="mydb" className="w-full rounded border border-border bg-background px-2 py-1.5 text-sm text-foreground outline-none" />
                </div>
                <div>
                  <label htmlFor="database-port" className="mb-1 block text-xs text-muted-foreground">Port</label>
                  <input id="database-port" type="text" value={dockerForm.port} onChange={e => setDockerForm({ ...dockerForm, port: e.target.value })}
                    placeholder="3307" className="w-full rounded border border-border bg-background px-2 py-1.5 text-sm text-foreground outline-none" />
                </div>
                <div>
                  <label htmlFor="database-root-password" className="mb-1 block text-xs text-muted-foreground">Root Password</label>
                  <input id="database-root-password" type="password" value={dockerForm.root_pass} onChange={e => setDockerForm({ ...dockerForm, root_pass: e.target.value })}
                    placeholder="password" className="w-full rounded border border-border bg-background px-2 py-1.5 text-sm text-foreground outline-none" />
                </div>
              </div>
              <div className="mt-3 flex gap-2">
                <button disabled={dockerAction === 'create' || !dockerForm.name || !dockerForm.root_pass}
                  onClick={async () => {
                    setDockerAction('create');
                    try {
                      await createDockerDB(dockerForm.engine, dockerForm.name, Number(dockerForm.port) || 3307, dockerForm.root_pass);
                      setStatus({ ok: true, message: `Docker ${dockerForm.engine} container created` });
                      setShowDockerForm(false);
                      setDockerForm({ engine: 'mariadb', name: '', port: '3307', root_pass: '' });
                      await load();
                    } catch (e) { setStatus({ ok: false, message: (e as Error).message }); }
                    finally { setDockerAction(''); }
                  }}
                  className="flex items-center gap-1 rounded-md bg-primary px-3 py-1.5 text-xs text-primary-foreground hover:bg-primary-hover disabled:opacity-50">
                  {dockerAction === 'create' ? <RefreshCw size={14} className="animate-spin" /> : <Plus size={14} />}
                  Create
                </button>
                <button onClick={() => setShowDockerForm(false)} className="text-xs text-muted-foreground hover:text-foreground">Cancel</button>
              </div>
            </div>
          )}

          {dockerContainers.length > 0 ? (
            <div className="overflow-x-auto">
              <table className="w-full text-left text-sm">
                <thead>
                  <tr className="border-b border-border text-xs text-muted-foreground">
                    <th className="px-5 py-3 font-medium">Name</th>
                    <th className="hidden px-5 py-3 font-medium md:table-cell">Engine</th>
                    <th className="hidden px-5 py-3 font-medium md:table-cell">Image</th>
                    <th className="px-5 py-3 font-medium">Status</th>
                    <th className="px-5 py-3 font-medium text-right">Actions</th>
                  </tr>
                </thead>
                <tbody>
                  {dockerContainers.map(c => {
                    const shortName = c.name.replace('uwas-db-', '');
                    const isExpanded = expandedContainer === shortName;
                    return (
                      <React.Fragment key={c.id}>
                      <tr className="border-b border-border/50 text-card-foreground hover:bg-accent/30">
                        <td className="break-all px-5 py-3 font-mono text-xs">
                          {c.name}
                          <p className="mt-1 wrap-anywhere font-sans text-xs text-muted-foreground md:hidden">{`${c.engine} · ${c.image}`}</p>
                        </td>
                        <td className="hidden px-5 py-3 text-muted-foreground md:table-cell">{c.engine}</td>
                        <td className="hidden px-5 py-3 font-mono text-xs text-muted-foreground md:table-cell">{c.image}</td>
                        <td className="px-5 py-3">
                          <span className={`inline-flex items-center gap-1 text-xs ${c.running ? 'text-emerald-400' : 'text-muted-foreground'}`}>
                            <span className={`h-1.5 w-1.5 rounded-full ${c.running ? 'bg-emerald-400' : 'bg-muted-foreground'}`} />
                            {c.running ? 'Running' : 'Stopped'}
                          </span>
                        </td>
                        <td className="px-5 py-3 text-right">
                          <div className="flex items-center justify-end gap-2">
                            {c.running && (
                              <button onClick={async () => {
                                openContainerRef.current = isExpanded ? '' : shortName;
                                setExpandedContainer(openContainerRef.current);
                                setContainerDBs(null);
                                await loadContainerDBs(shortName);
                              }} className="flex items-center gap-1 rounded-md bg-accent/50 px-2.5 py-1.5 text-xs font-medium text-card-foreground hover:bg-accent">
                                <HardDrive size={14} /> <span className="sr-only sm:not-sr-only">Databases</span>
                              </button>
                            )}
                            {c.running ? (
                              <button disabled={!!dockerAction} onClick={async () => {
                                setDockerAction('stop-' + shortName);
                                try { await stopDockerDB(shortName); await load(); } catch (e) { setStatus({ ok: false, message: (e as Error).message }); }
                                finally { setDockerAction(''); }
                              }} className="flex items-center gap-1 rounded-md bg-accent/50 px-2.5 py-1.5 text-xs font-medium text-card-foreground hover:bg-accent disabled:opacity-50">
                                <Square size={14} /> <span className="sr-only sm:not-sr-only">Stop</span>
                              </button>
                            ) : (
                              <button disabled={!!dockerAction} onClick={async () => {
                                setDockerAction('start-' + shortName);
                                try { await startDockerDB(shortName); await load(); } catch (e) { setStatus({ ok: false, message: (e as Error).message }); }
                                finally { setDockerAction(''); }
                              }} className="flex items-center gap-1 rounded-md bg-accent/50 px-2.5 py-1.5 text-xs font-medium text-card-foreground hover:bg-accent disabled:opacity-50">
                                <Play size={14} /> <span className="sr-only sm:not-sr-only">Start</span>
                              </button>
                            )}
                            <button disabled={!!dockerAction} onClick={() => {
                              setConfirmAction({
                                title: 'Remove Container',
                                message: `Remove container "${c.name}"? This will stop and delete the container and its data.`,
                                label: 'Remove',
                                action: async () => {
                                  setDockerAction('rm-' + shortName);
                                  try {
                                    await removeDockerDB(shortName);
                                    setDockerDBResult(r => (r?.container === shortName ? null : r));
                                    await load();
                                  } catch (e) { setStatus({ ok: false, message: (e as Error).message }); }
                                  finally { setDockerAction(''); }
                                },
                              });
                            }} aria-label={`Remove ${c.name}`} className="flex items-center gap-1 rounded-md px-2.5 py-1.5 text-xs font-medium text-red-400 hover:bg-red-600/15 disabled:opacity-50">
                              <Trash2 size={14} /> <span className="sr-only sm:not-sr-only">Remove</span>
                            </button>
                          </div>
                        </td>
                      </tr>
                      {/* Expanded: DB management */}
                      {isExpanded && (
                        <tr>
                          <td colSpan={5} className="bg-background px-5 py-4">
                            <div className="space-y-3">
                              <div className="flex items-center justify-between">
                                <h3 className="text-xs font-semibold text-muted-foreground">Databases in {c.name}</h3>
                                <div className="flex items-center gap-2">
                                  <input aria-label="New database name" value={newDockerDBName} onChange={e => setNewDockerDBName(e.target.value)} placeholder="new_database"
                                    className="rounded border border-border bg-card px-2 py-1 text-xs text-foreground outline-none font-mono w-40" />
                                  <button aria-label="Create database" disabled={!newDockerDBName.trim()} onClick={async () => {
                                    try {
                                      const r = await createDockerDBDatabase(shortName, newDockerDBName.trim());
                                      setDockerDBResult({ ...r, container: shortName });
                                      setNewDockerDBName('');
                                      await loadContainerDBs(shortName);
                                    } catch (e) { setStatus({ ok: false, message: (e as Error).message }); }
                                  }} className="rounded-md bg-primary px-2.5 py-1.5 text-xs text-primary-foreground hover:bg-primary-hover disabled:opacity-50">
                                    <Plus size={14} />
                                  </button>
                                </div>
                              </div>
                              {dockerDBResult?.container === shortName && (
                                <div className="rounded bg-emerald-500/10 px-3 py-2 text-xs text-emerald-400">
                                  Created: {dockerDBResult.name} — User: {dockerDBResult.user} — Pass: <span className="font-mono">{dockerDBResult.password}</span>
                                  <button onClick={() => setDockerDBResult(null)} className="ml-2 text-muted-foreground hover:text-foreground">x</button>
                                </div>
                              )}
                              {containerDBsError ? (
                                <p className="text-xs text-red-400">Could not list the databases: {containerDBsError}</p>
                              ) : containerDBs === null ? (
                                <p className="text-xs text-muted-foreground">Loading...</p>
                              ) : containerDBs.length > 0 ? (
                                <div className="space-y-1">
                                  {containerDBs.map(db => (
                                    <div key={db.name} className="flex items-center justify-between rounded bg-card px-3 py-2">
                                      <span className="font-mono text-xs text-card-foreground">{db.name}</span>
                                      <button aria-label={`Drop ${db.name}`} onClick={() => {
                                        setConfirmAction({
                                          title: 'Drop Database',
                                          message: `Drop database "${db.name}" from container? This cannot be undone.`,
                                          label: 'Drop',
                                          action: async () => {
                                            await dropDockerDBDatabase(shortName, db.name);
                                            await loadContainerDBs(shortName);
                                          },
                                        });
                                      }} className="text-red-400 hover:opacity-80">
                                        <Trash2 size={14} />
                                      </button>
                                    </div>
                                  ))}
                                </div>
                              ) : (
                                <p className="text-xs text-muted-foreground">No databases yet.</p>
                              )}
                            </div>
                          </td>
                        </tr>
                      )}
                      </React.Fragment>
                    );
                  })}
                </tbody>
              </table>
            </div>
          ) : !showDockerForm && (
            <div className="px-5 py-8 text-center text-sm text-muted-foreground">
              No Docker database containers. Click "New Container" to create one.
            </div>
          )}
        </div>
      )}

      {/* Diagnostics */}
      {dbStatus?.installed && (
        <div className="rounded-lg border border-border bg-card p-5">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h2 className="flex items-center gap-2 text-sm font-semibold text-card-foreground">
              <Stethoscope size={14} /> Diagnostics
            </h2>
            <div className="flex gap-2">
              <button onClick={async () => {
                try { const d = await diagnoseDatabase(); setDiagData(d); } catch (e) { setStatus({ ok: false, message: (e as Error).message }); }
              }} className="flex items-center gap-1 rounded-md bg-accent/50 px-3 py-1.5 text-xs text-card-foreground hover:bg-accent">
                <Stethoscope size={14} /> Run Diagnostics
              </button>
              <button onClick={() => {
                setConfirmAction({
                  title: 'Uninstall Database',
                  message: 'This will completely remove MariaDB/MySQL including all databases and data. This action cannot be undone.',
                  label: 'Uninstall',
                  action: async () => {
                    const res = await uninstallDatabase();
                    setStatus({ ok: true, message: 'Database uninstalled: ' + res.output?.slice(0, 100) });
                    await load();
                  },
                });
              }} className="flex items-center gap-1 rounded-md bg-red-600/15 px-3 py-1.5 text-xs text-red-400 hover:bg-red-600/25">
                <Trash2 size={14} /> Uninstall
              </button>
            </div>
          </div>
          {diagData && (
            <pre className="mt-3 max-h-48 overflow-auto rounded bg-background p-4 font-mono text-xs text-muted-foreground whitespace-pre-wrap">
              {JSON.stringify(diagData, null, 2)}
            </pre>
          )}
        </div>
      )}
      </>}
    </div>
  );
}

/* ── SQL Explorer Component ──────────────────────────────────────── */

function SQLExplorer({ databases }: { databases: { name: string }[] }) {
  const [selectedDB, setSelectedDB] = useState('');
  const [tables, setTables] = useState<{ name: string; rows: string; data_size: string; engine: string }[]>([]);
  const [selectedTable, setSelectedTable] = useState('');
  const [columns, setColumns] = useState<{ name: string; type: string; nullable: string; key: string; default: string; extra: string }[]>([]);
  const [sql, setSQL] = useState('');
  const [result, setResult] = useState<{ columns: string[]; rows: string[][]; count: number } | null>(null);
  const [queryError, setQueryError] = useState('');
  const [running, setRunning] = useState(false);

  const [tablesError, setTablesError] = useState('');
  // Latest-wins guards, as in DBExplorer: a late answer for the database or
  // table selected before must not appear under the new one (F73203).
  const tablesSeqRef = useRef(0);
  const columnsSeqRef = useRef(0);
  const querySeqRef = useRef(0);

  const loadTables = async (db: string) => {
    const seq = ++tablesSeqRef.current;
    columnsSeqRef.current++;
    querySeqRef.current++;
    setSelectedDB(db);
    setTables([]);
    setTablesError('');
    setSelectedTable('');
    setColumns([]);
    setResult(null);
    setQueryError('');
    setRunning(false);
    if (!db) return;
    try {
      const t = await fetchDBTables(db);
      if (tablesSeqRef.current === seq) setTables(t ?? []);
    } catch (e) {
      if (tablesSeqRef.current === seq) setTablesError((e as Error).message);
    }
  };

  const loadColumns = async (table: string) => {
    const seq = ++columnsSeqRef.current;
    setSelectedTable(table);
    setColumns([]);
    // Auto-fill SQL
    setSQL(`SELECT * FROM ${quoteIdent(table)}`);
    try {
      const c = await fetchDBColumns(selectedDB, table);
      if (columnsSeqRef.current === seq) setColumns(c ?? []);
    } catch { /* the column badges are only a hint */ }
  };

  const executeQuery = async () => {
    if (!selectedDB || !sql.trim()) return;
    const seq = ++querySeqRef.current;
    setRunning(true);
    setQueryError('');
    setResult(null);
    try {
      const r = await runDBQuery(selectedDB, sql.trim());
      if (querySeqRef.current === seq) setResult(r);
    } catch (e) {
      if (querySeqRef.current === seq) setQueryError((e as Error).message);
    } finally {
      if (querySeqRef.current === seq) setRunning(false);
    }
  };

  return (
    <div className="space-y-4">
      {/* Database selector */}
      <div className="flex items-center gap-3">
        <DatabaseIcon size={14} className="text-muted-foreground" />
        <select aria-label="Database" value={selectedDB} onChange={e => loadTables(e.target.value)}
          className="rounded-md border border-border bg-background px-3 py-1.5 text-sm text-foreground outline-none">
          <option value="">Select database...</option>
          {databases.map(db => <option key={db.name} value={db.name}>{db.name}</option>)}
        </select>
        {selectedDB && <span className="text-xs text-muted-foreground">{tables.length} tables</span>}
      </div>

      {selectedDB && (
        <div className="grid grid-cols-1 gap-4 md:grid-cols-[220px_minmax(0,1fr)]">
          {/* Left sidebar — tables */}
          <div className="rounded-lg border border-border bg-card">
            <div className="border-b border-border px-3 py-2 text-xs font-medium text-muted-foreground">Tables</div>
            <div className="max-h-[50vh] overflow-auto">
              {tables.map(t => (
                <button key={t.name} onClick={() => loadColumns(t.name)}
                  className={`w-full text-left px-3 py-2 text-xs hover:bg-accent/50 transition flex items-center justify-between ${
                    selectedTable === t.name ? 'bg-brand/10 text-brand' : 'text-card-foreground'
                  }`}>
                  <span className="font-mono truncate">{t.name}</span>
                  <span className="text-xs text-muted-foreground shrink-0 ml-2">{t.rows}r</span>
                </button>
              ))}
              {tablesError && <p className="px-3 py-4 text-xs text-red-400">Could not list the tables: {tablesError}</p>}
              {tables.length === 0 && !tablesError && <p className="px-3 py-4 text-xs text-muted-foreground text-center">No tables</p>}
            </div>
          </div>

          {/* Right — SQL editor + results */}
          <div className="space-y-3">
            {/* Column info */}
            {columns.length > 0 && (
              <div className="flex flex-wrap gap-1.5">
                {columns.map(c => (
                  <span key={c.name} className={`rounded px-2 py-0.5 text-xs font-mono ${
                    c.key === 'PRI' ? 'bg-amber-500/15 text-amber-400' :
                    c.key === 'UNI' ? 'bg-blue-500/15 text-blue-400' :
                    'bg-accent text-muted-foreground'
                  }`} title={`${c.type} ${c.nullable === 'YES' ? 'NULL' : 'NOT NULL'} ${c.extra}`}>
                    {c.name} <span className="opacity-60">{c.type.split('(')[0]}</span>
                  </span>
                ))}
              </div>
            )}

            {/* SQL editor */}
            <div className="rounded-lg border border-border dark-surface bg-[#0d1117] overflow-hidden">
              <textarea aria-label="SQL query" value={sql} onChange={e => setSQL(e.target.value)}
                onKeyDown={e => { if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') { e.preventDefault(); executeQuery(); } }}
                rows={4} placeholder="SELECT * FROM users WHERE id > 10"
                className="w-full bg-transparent px-4 py-3 text-xs font-mono text-foreground outline-none resize-none placeholder:text-muted-foreground" />
              <div className="flex items-center justify-between border-t border-border/30 px-3 py-1.5 bg-[#161b22]">
                <span className="text-xs text-muted-foreground">Ctrl+Enter to run</span>
                <button onClick={executeQuery} disabled={running || !sql.trim()}
                  className="flex items-center gap-1 rounded-md bg-primary px-3 py-1 text-xs font-medium text-primary-foreground hover:bg-primary-hover disabled:opacity-50">
                  {running ? <RefreshCw size={14} className="animate-spin" /> : <Play size={14} />} Run
                </button>
              </div>
            </div>

            {/* Error */}
            {queryError && (
              <div className="rounded-md bg-red-500/10 px-3 py-2 text-xs text-red-400">{queryError}</div>
            )}

            {/* Results table */}
            {result && (
              <div className="rounded-lg border border-border bg-card overflow-hidden">
                <div className="border-b border-border px-3 py-2 flex items-center justify-between">
                  <span className="text-xs font-medium text-muted-foreground">{result.count} rows</span>
                </div>
                <div className="overflow-auto max-h-[40vh]">
                  <table className="w-full text-xs">
                    <thead>
                      <tr className="bg-accent/30 text-left">
                        {result.columns.map(col => (
                          <th key={col} className="px-3 py-2 font-medium text-muted-foreground whitespace-nowrap">{col}</th>
                        ))}
                      </tr>
                    </thead>
                    <tbody className="divide-y divide-border/50">
                      {result.rows.map((row, i) => (
                        <tr key={i} className="hover:bg-accent/20">
                          {row.map((cell, j) => (
                            <td key={j} className="px-3 py-1.5 font-mono text-card-foreground whitespace-nowrap max-w-[300px] truncate" title={cell}>
                              {cell === 'NULL' ? <span className="text-muted-foreground italic">NULL</span> : cell}
                            </td>
                          ))}
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              </div>
            )}
          </div>
        </div>
      )}

      {!selectedDB && (
        <div className="rounded-lg border border-dashed border-border bg-card p-8 text-center">
          <Table2 size={32} className="mx-auto mb-3 text-muted-foreground opacity-30" />
          <p className="text-sm text-muted-foreground">Select a database above to browse tables and run queries</p>
        </div>
      )}
    </div>
  );
}
