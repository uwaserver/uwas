import { useState, useRef, useCallback } from 'react';
import { Link as RouterLink } from 'react-router';
import { usePolling } from '@/hooks/usePolling';
import { useLoadEffect } from '@/hooks/useLoadEffect';
import {
  Cloud,
  Link,
  RefreshCw,
  CheckCircle,
  XCircle,
  Globe,
  Server,
  Key,
  ExternalLink,
  AlertTriangle,
  Download,
  Shield,
  Settings as SettingsIcon,
  Info,
  Plus,
  Play,
  Square,
  Trash2,
  Terminal as TerminalIcon,
  PackageCheck,
} from 'lucide-react';
import {
  fetchCloudflareStatus,
  connectCloudflare,
  disconnectCloudflare,
  purgeCloudflareCache,
  fetchCloudflareZones,
  importCloudflareZone,
  fetchCloudflareTunnels,
  createCloudflareTunnel,
  deleteCloudflareTunnel,
  setCloudflareTunnelAutoStart,
  startCloudflareTunnel,
  stopCloudflareTunnel,
  fetchCloudflareTunnelLogs,
  installCloudflared,
  fetchCloudflareIPs,
  updateCloudflareIPs,
  syncCloudflareIPs,
  type CloudflareStatus,
  type CloudflareZone,
  type CloudflareTunnel,
  type CloudflareIPs,
} from '@/lib/api';
import { useConfirm } from '@/components/useConfirm';
import { useWebRoot } from '@/hooks/useWebRoot';

function errorMessage(err: unknown, fallback: string): string {
  return err instanceof Error && err.message ? err.message : fallback;
}

export default function Cloudflare() {
  const { confirmAction } = useConfirm();
  const [status, setStatus] = useState<CloudflareStatus | null>(null);
  const [zones, setZones] = useState<CloudflareZone[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [success, setSuccess] = useState('');
  const [showHelp, setShowHelp] = useState(false);
  const [ipList, setIpList] = useState<CloudflareIPs | null>(null);
  const [ipListText, setIpListText] = useState('');
  const [ipBusy, setIpBusy] = useState(false);

  // Connect form
  const [apiToken, setApiToken] = useState('');
  const [accountId, setAccountId] = useState('');

  // Purge form
  const [purgeUrl, setPurgeUrl] = useState('');
  const [purgeEverything, setPurgeEverything] = useState(false);

  // Zones search (client-side filter)
  const [zoneSearch, setZoneSearch] = useState('');

  // Per-zone import form
  const [importZoneId, setImportZoneId] = useState<string | null>(null);
  const [importType, setImportType] = useState<'static' | 'php'>('static');
  const webRoot = useWebRoot();
  // Empty: the server uses its own web root.
  const [importRoot, setImportRoot] = useState('');
  const [importLoading, setImportLoading] = useState(false);
  // Preview state: list of hostnames discovered in the zone, with which already exist
  // and which the user wants to skip. Loaded by dry-run before the actual import.
  const [importPreview, setImportPreview] = useState<{
    zoneId: string;
    addable: string[];   // not yet in UWAS
    existing: string[];  // already in UWAS (auto-skipped)
    selected: Set<string>; // user's chosen subset of addable
  } | null>(null);

  // Tunnel state
  const [tunnels, setTunnels] = useState<CloudflareTunnel[]>([]);
  const [showTunnelForm, setShowTunnelForm] = useState(false);
  const [newTunnel, setNewTunnel] = useState({ name: '', hostname: '', local_target: 'http://localhost:8080' });
  const [tunnelBusy, setTunnelBusy] = useState<string>(''); // tunnel id currently busy
  const [installBusy, setInstallBusy] = useState(false);
  const [tunnelLogs, setTunnelLogs] = useState<{ id: string; text: string } | null>(null);

  // Refresh tunnel status while page is visible — cheap, only updates running flag.
  usePolling(async () => {
    try {
      const s = await fetchCloudflareStatus();
      setStatus(s);
      if (s?.connected) {
        const t = await fetchCloudflareTunnels();
        setTunnels(t);
      }
    } catch { /* swallow background errors */ }
  }, 5000);

  // loadData also runs after every tunnel action; an edited list is kept
  // until it is saved or synced (F73508).
  const shownIPsRef = useRef('');
  const showIPs = useCallback((ips: CloudflareIPs | null, keepEdits: boolean) => {
    const text = (ips?.ip_ranges ?? []).join('\n');
    const shown = shownIPsRef.current;
    shownIPsRef.current = text;
    setIpList(ips);
    setIpListText(prev => (keepEdits && prev !== shown ? prev : text));
  }, []);

  const loadData = useCallback(async () => {
    try {
      setLoading(true);
      const s = await fetchCloudflareStatus();
      setStatus(s);
      // The IP list is this server's own: a token Cloudflare refuses must not
      // leave it empty on the page, one Save away from being wiped (F73734).
      const ips = fetchCloudflareIPs().then(list => showIPs(list, true));
      if (s?.connected) {
        await Promise.all([
          fetchCloudflareZones().then(setZones),
          fetchCloudflareTunnels().then(setTunnels),
          ips,
        ]);
      } else {
        setZones([]);
        setTunnels([]);
        await ips;
      }
      setError('');
    } catch (err: unknown) {
      setError(errorMessage(err, 'Failed to load Cloudflare data'));
    } finally {
      setLoading(false);
    }
  }, [showIPs]);

  useLoadEffect(loadData);

  const handleInstallCloudflared = async () => {
    setInstallBusy(true);
    setError('');
    setSuccess('');
    try {
      const info = await installCloudflared();
      if (info.installed) {
        setSuccess(`cloudflared installed${info.version ? ` (${info.version})` : ''}`);
      } else {
        setError('install completed but binary not detected');
      }
      await loadData();
    } catch (err: unknown) {
      setError(errorMessage(err, 'install failed'));
    } finally {
      setInstallBusy(false);
    }
  };

  const handleCreateTunnel = async () => {
    if (!newTunnel.name || !newTunnel.hostname || !newTunnel.local_target) {
      setError('name, hostname and local target are required');
      return;
    }
    setTunnelBusy('__create__');
    setError('');
    setSuccess('');
    try {
      await createCloudflareTunnel(newTunnel.name, newTunnel.hostname, newTunnel.local_target);
      setSuccess(`Tunnel "${newTunnel.name}" created. Click Start to bring it up.`);
      setShowTunnelForm(false);
      setNewTunnel({ name: '', hostname: '', local_target: 'http://localhost:8080' });
      await loadData();
    } catch (err: unknown) {
      setError(errorMessage(err, 'create failed'));
    } finally {
      setTunnelBusy('');
    }
  };

  const handleStartTunnel = async (id: string) => {
    setTunnelBusy(id);
    setError('');
    setSuccess('');
    try {
      await startCloudflareTunnel(id);
      setSuccess('Tunnel starting…');
      await loadData();
    } catch (err: unknown) {
      setError(errorMessage(err, 'start failed'));
    } finally {
      setTunnelBusy('');
    }
  };

  const handleAutoStart = async (id: string, autoStart: boolean) => {
    setTunnelBusy(id);
    setError('');
    setSuccess('');
    try {
      const saved = await setCloudflareTunnelAutoStart(id, autoStart);
      setTunnels(prev => prev.map(t => (t.id === id ? saved : t)));
    } catch (err: unknown) {
      setError(errorMessage(err, 'could not save the auto-start setting'));
    } finally {
      setTunnelBusy('');
    }
  };

  const handleStopTunnel = async (id: string) => {
    setTunnelBusy(id);
    setError('');
    setSuccess('');
    try {
      await stopCloudflareTunnel(id);
      setSuccess('Tunnel stopped');
      await loadData();
    } catch (err: unknown) {
      setError(errorMessage(err, 'stop failed'));
    } finally {
      setTunnelBusy('');
    }
  };

  const handleDeleteTunnel = async (id: string, name: string) => {
    const ok = await confirmAction({
      title: `Delete tunnel "${name}"?`,
      message: 'This removes it from Cloudflare and deletes the DNS record.',
      confirmLabel: 'Delete tunnel',
      variant: 'danger',
    });
    if (!ok) return;
    setTunnelBusy(id);
    setError('');
    setSuccess('');
    try {
      await deleteCloudflareTunnel(id);
      setSuccess(`Tunnel "${name}" deleted`);
      await loadData();
    } catch (err: unknown) {
      setError(errorMessage(err, 'delete failed'));
    } finally {
      setTunnelBusy('');
    }
  };

  const handleViewLogs = async (id: string) => {
    try {
      const r = await fetchCloudflareTunnelLogs(id);
      setTunnelLogs({ id, text: r.logs || '(no log output yet)' });
    } catch (err: unknown) {
      setError(errorMessage(err, 'log fetch failed'));
    }
  };

  // Latest-wins guard for the import drawer: opening zone B while zone A's
  // dry-run is still in flight must discard A's late response — otherwise it
  // overwrites importPreview with A's data and the open B drawer (which
  // requires importPreview.zoneId === zone.id) renders nothing: no preview,
  // no spinner, no error. Commits always read importPreview.zoneId, so stale
  // data could never be written to the wrong zone — this guard protects the
  // drawer UI state.
  const importSeqRef = useRef(0);

  // Step 1: open the import drawer for a zone and load the dry-run preview.
  const handleOpenImport = async (zoneId: string) => {
    const seq = ++importSeqRef.current;
    setImportZoneId(zoneId);
    setImportPreview(null);
    setError('');
    setSuccess('');
    setImportLoading(true);
    try {
      // dry_run=true → server returns added/skipped lists without persisting
      const preview = await importCloudflareZone(zoneId, importType, importRoot, { dryRun: true });
      if (importSeqRef.current !== seq) return; // superseded — do not commit
      const addable = preview.added ?? [];
      setImportPreview({
        zoneId,
        addable,
        existing: preview.skipped ?? [],
        selected: new Set(addable), // pre-select everything addable
      });
    } catch (err: unknown) {
      if (importSeqRef.current !== seq) return; // superseded — do not surface
      setError(errorMessage(err, 'Failed to preview zone hostnames'));
    } finally {
      if (importSeqRef.current === seq) setImportLoading(false);
    }
  };

  // Step 2: commit the import with the user's chosen subset of hostnames.
  const handleCommitImport = async () => {
    if (!importPreview) return;
    const chosen = Array.from(importPreview.selected);
    if (chosen.length === 0) {
      setError('Select at least one hostname to import');
      return;
    }
    setImportLoading(true);
    setError('');
    setSuccess('');
    try {
      const result = await importCloudflareZone(
        importPreview.zoneId,
        importType,
        importRoot,
        { hostnames: chosen },
      );
      const parts: string[] = [];
      if (result.added.length) parts.push(`${result.added.length} domain${result.added.length === 1 ? '' : 's'} added`);
      if (result.skipped.length) parts.push(`${result.skipped.length} already existed`);
      setSuccess(parts.join(', ') || 'Nothing to import');
      setImportZoneId(null);
      setImportPreview(null);
    } catch (err: unknown) {
      setError(errorMessage(err, 'Import failed'));
    } finally {
      setImportLoading(false);
    }
  };

  const togglePreviewHost = (host: string) => {
    if (!importPreview) return;
    const next = new Set(importPreview.selected);
    if (next.has(host)) next.delete(host);
    else next.add(host);
    setImportPreview({ ...importPreview, selected: next });
  };

  const togglePreviewAll = () => {
    if (!importPreview) return;
    const next = importPreview.selected.size === importPreview.addable.length
      ? new Set<string>()
      : new Set(importPreview.addable);
    setImportPreview({ ...importPreview, selected: next });
  };

  const handleConnect = async () => {
    if (!apiToken || !accountId) {
      setError('API Token and Account ID are required');
      return;
    }
    setError(''); // the last action's message (F73507)
    setSuccess('');
    try {
      setLoading(true);
      await connectCloudflare(apiToken, accountId);
      setSuccess('Connected to Cloudflare successfully');
      setApiToken('');
      setAccountId('');
      await loadData();
    } catch (err: unknown) {
      setError(errorMessage(err, 'Failed to connect'));
    } finally {
      setLoading(false);
    }
  };

  const handleDisconnect = async () => {
    const ok = await confirmAction({
      title: 'Disconnect from Cloudflare?',
      message: 'This wipes the stored API token, stops all running tunnels and removes them from this list. Sites reached through a tunnel go offline. You will need to paste the token again to manage zones, run tunnels, or purge cache.',
      confirmLabel: 'Disconnect',
      variant: 'warning',
    });
    if (!ok) {
      return;
    }
    setError(''); // the last action's message (F73507)
    setSuccess('');
    try {
      setLoading(true);
      await disconnectCloudflare();
      setSuccess('Disconnected from Cloudflare');
      await loadData();
    } catch (err: unknown) {
      setError(errorMessage(err, 'Failed to disconnect'));
    } finally {
      setLoading(false);
    }
  };

  const handlePurgeCache = async () => {
    setError(''); // the last action's message (F73507)
    setSuccess('');
    try {
      setLoading(true);
      await purgeCloudflareCache(purgeUrl, purgeEverything);
      setSuccess(purgeEverything ? 'Entire cache purged' : `Cache purged for ${purgeUrl}`);
      setPurgeUrl('');
      setPurgeEverything(false);
    } catch (err: unknown) {
      setError(errorMessage(err, 'Failed to purge cache'));
    } finally {
      setLoading(false);
    }
  };

  const handleSaveIPs = async () => {
    setIpBusy(true);
    setError('');
    setSuccess('');
    try {
      const ranges = ipListText.split(/\r?\n|,|;/).map(s => s.trim()).filter(Boolean);
      const next = await updateCloudflareIPs(ranges);
      showIPs(next, false);
      setSuccess(`Cloudflare IP list saved (${next.count} ranges)`);
    } catch (err: unknown) {
      setError(errorMessage(err, 'Failed to save Cloudflare IP list'));
    } finally {
      setIpBusy(false);
    }
  };

  const handleSyncIPs = async () => {
    setIpBusy(true);
    setError('');
    setSuccess('');
    try {
      const next = await syncCloudflareIPs();
      showIPs(next, false);
      setSuccess(`Cloudflare IP list synced (${next.count} ranges)`);
    } catch (err: unknown) {
      setError(errorMessage(err, 'Failed to sync Cloudflare IP list'));
    } finally {
      setIpBusy(false);
    }
  };

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-foreground">Cloudflare</h1>
          <p className="mt-1 text-sm text-muted-foreground">
            Connect Cloudflare to import zones, purge CDN cache, and run tunnels via cloudflared.
          </p>
        </div>
        <div className="flex items-center gap-2">
          <button
            onClick={() => setShowHelp((v) => !v)}
            className="inline-flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm font-medium text-card-foreground transition hover:bg-accent"
          >
            <Info className="h-4 w-4" />
            {showHelp ? 'Hide help' : 'What is this?'}
          </button>
          <button
            onClick={loadData}
            disabled={loading}
            className="inline-flex items-center gap-2 rounded-md border border-border bg-card px-4 py-2 text-sm font-medium text-card-foreground transition hover:bg-accent disabled:opacity-50"
          >
            <RefreshCw className={`h-4 w-4 ${loading ? 'animate-spin' : ''}`} />
            Refresh
          </button>
        </div>
      </div>

      {showHelp && (
        <div className="rounded-lg border border-border bg-card p-4 text-sm text-card-foreground space-y-2">
          <p><strong>Connection</strong> — stores your Cloudflare API token and Account ID on the server (mode 0600). The token is masked everywhere in the UI; only the last 4 chars are shown.</p>
          <p><strong>CDN Cache Purge</strong> — clears Cloudflare's edge cache for a specific URL or the entire account. Useful after deploys.</p>
          <p><strong>Zones</strong> — domains in your Cloudflare account. Use <em>Import to UWAS</em> to add a zone's hostnames as UWAS sites in one click, or <em>Manage DNS</em> to jump to the DNS editor.</p>
          <p><strong>Tunnels</strong> — exposes a local service (e.g. <code>http://localhost:8080</code>) to the public internet via Cloudflare's edge, without opening any inbound port on this server. UWAS creates the tunnel via the Cloudflare API, sets up the proxied DNS CNAME, fetches the connector token, and runs <code>cloudflared</code> with auto-restart on crash.</p>
        </div>
      )}

      {/* Alerts */}
      {error && (
        <div className="flex items-center gap-2 rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">
          <AlertTriangle className="h-4 w-4" />
          <span>{error}</span>
        </div>
      )}
      {success && (
        <div className="flex items-center gap-2 rounded-md bg-emerald-500/10 px-4 py-3 text-sm text-emerald-400">
          <CheckCircle className="h-4 w-4" />
          <span>{success}</span>
        </div>
      )}

      {/* Connection: its state and Disconnect in one row */}
      <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-border bg-card px-5 py-4">
        <div className="flex min-w-0 items-center gap-4">
          <span className="flex h-10 w-10 shrink-0 items-center justify-center rounded-lg bg-accent text-muted-foreground">
            <Cloud className="h-5 w-5" />
          </span>
          <div className="min-w-0">
            <p className="flex items-center gap-2 text-sm font-semibold text-foreground">
              <span className={`h-2 w-2 rounded-full ${status?.connected ? 'bg-emerald-400' : 'bg-muted-foreground'}`} />
              {status?.connected ? 'Connected' : 'Not Connected'}
            </p>
            {status?.email && <p className="truncate text-xs text-muted-foreground">{status.email}</p>}
          </div>
        </div>
        {status?.connected && (
          <button
            onClick={handleDisconnect}
            disabled={loading}
            className="inline-flex items-center gap-2 rounded-md px-3 py-2 text-sm font-medium text-red-400 transition hover:bg-red-500/15 disabled:opacity-50"
          >
            <XCircle className="h-4 w-4" />
            Disconnect
          </button>
        )}
      </div>

      {!status?.connected ? (
        /* Connect Form */
        <div className="rounded-lg border border-border bg-card p-6">
          <h2 className="text-base font-semibold mb-4 flex items-center gap-2">
            <Key className="h-4 w-4 text-muted-foreground" />
            Connect to Cloudflare
          </h2>
          <div className="space-y-4">
            <div>
              <label htmlFor="cloudflare-api-token" className="block text-sm font-medium text-foreground mb-1">
                API Token
              </label>
              <input id="cloudflare-api-token"
                type="password"
                value={apiToken}
                onChange={(e) => setApiToken(e.target.value)}
                placeholder="Cloudflare API Token"
                className="w-full rounded-md border border-border bg-background px-3 py-2 text-sm text-foreground focus:outline-none focus:ring-2 focus:ring-ring"
              />
              <p className="text-xs text-muted-foreground mt-1">
                Create a token with Zone:Read and Account:Read permissions at{' '}
                <a
                  href="https://dash.cloudflare.com/profile/api-tokens"
                  target="_blank"
                  rel="noopener noreferrer"
                  className="text-brand hover:underline"
                >
                  dash.cloudflare.com
                  <ExternalLink className="h-3 w-3 inline ml-1" />
                </a>
              </p>
            </div>
            <div>
              <label htmlFor="cloudflare-account-id" className="block text-sm font-medium text-foreground mb-1">
                Account ID
              </label>
              <input id="cloudflare-account-id"
                type="text"
                value={accountId}
                onChange={(e) => setAccountId(e.target.value)}
                placeholder="Cloudflare Account ID"
                className="w-full rounded-md border border-border bg-background px-3 py-2 text-sm text-foreground focus:outline-none focus:ring-2 focus:ring-ring"
              />
            </div>
            <button
              onClick={handleConnect}
              disabled={loading || !apiToken || !accountId}
              className="inline-flex items-center gap-2 rounded-md bg-primary px-4 py-2 text-sm font-medium text-primary-foreground transition hover:bg-primary-hover disabled:opacity-50"
            >
              <Link className="h-4 w-4" />
              Connect
            </button>
          </div>
        </div>
      ) : (
        <>
          {/* Tunnels Section */}
          <div className="rounded-lg border border-border bg-card">
            <div className="flex flex-wrap items-center justify-between gap-3 border-b border-border p-4">
              <h2 className="text-base font-semibold flex items-center gap-2">
                <Server className="h-4 w-4 text-muted-foreground" />
                Tunnels
                {status?.cloudflared_installed && status?.cloudflared_version && (
                  <span className="text-xs font-normal text-muted-foreground">
                    cloudflared {status.cloudflared_version}
                  </span>
                )}
              </h2>
              <div className="flex items-center gap-2">
                {!status?.cloudflared_installed && (
                  <button
                    onClick={handleInstallCloudflared}
                    disabled={installBusy}
                    className="inline-flex items-center gap-1.5 rounded-md border border-border bg-card px-3 py-1.5 text-sm font-medium text-card-foreground transition hover:bg-accent disabled:opacity-50"
                  >
                    <PackageCheck className={`h-4 w-4 ${installBusy ? 'animate-pulse' : ''}`} />
                    {installBusy ? 'Installing…' : 'Install cloudflared'}
                  </button>
                )}
                <button
                  onClick={() => setShowTunnelForm(!showTunnelForm)}
                  disabled={!status?.cloudflared_installed}
                  className="inline-flex items-center gap-1.5 rounded-md bg-primary px-3 py-1.5 text-sm font-medium text-primary-foreground transition hover:bg-primary-hover disabled:opacity-50 disabled:cursor-not-allowed"
                  title={!status?.cloudflared_installed ? 'Install cloudflared first' : ''}
                >
                  <Plus className="h-4 w-4" />
                  New Tunnel
                </button>
              </div>
            </div>

            {!status?.cloudflared_installed && (
              <div className="border-b border-border bg-amber-500/10 p-4 text-sm text-amber-400">
                The <code>cloudflared</code> binary is not installed on this server. Install it via the button above (Linux only — apt-based distros).
                Manual install instructions:{' '}
                <a
                  href="https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/"
                  target="_blank"
                  rel="noopener noreferrer"
                  className="underline"
                >
                  cloudflare.com docs
                  <ExternalLink className="h-3 w-3 inline ml-0.5" />
                </a>.
              </div>
            )}

            {showTunnelForm && (
              <div className="p-4 border-b border-border bg-muted/40 space-y-3">
                <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
                  <div>
                    <label htmlFor="cloudflare-tunnel-name" className="block text-xs font-medium text-foreground mb-1">Tunnel name</label>
                    <input id="cloudflare-tunnel-name"
                      type="text"
                      value={newTunnel.name}
                      onChange={(e) => setNewTunnel({ ...newTunnel, name: e.target.value })}
                      placeholder="my-app-tunnel"
                      className="w-full rounded-md border border-border bg-background px-3 py-2 text-sm text-foreground focus:outline-none focus:ring-2 focus:ring-ring"
                    />
                  </div>
                  <div>
                    <label htmlFor="cloudflare-public-hostname" className="block text-xs font-medium text-foreground mb-1">Public hostname</label>
                    <input id="cloudflare-public-hostname"
                      type="text"
                      value={newTunnel.hostname}
                      onChange={(e) => setNewTunnel({ ...newTunnel, hostname: e.target.value.toLowerCase() })}
                      placeholder="app.example.com"
                      className="w-full rounded-md border border-border bg-background px-3 py-2 text-sm text-foreground focus:outline-none focus:ring-2 focus:ring-ring"
                    />
                    <p className="text-xs text-muted-foreground mt-1">Must be in a connected Cloudflare zone.</p>
                  </div>
                  <div>
                    <label htmlFor="cloudflare-local-target" className="block text-xs font-medium text-foreground mb-1">Local target</label>
                    <input id="cloudflare-local-target"
                      type="text"
                      value={newTunnel.local_target}
                      onChange={(e) => setNewTunnel({ ...newTunnel, local_target: e.target.value })}
                      placeholder="http://localhost:8080"
                      className="w-full rounded-md border border-border bg-background px-3 py-2 text-sm font-mono text-foreground focus:outline-none focus:ring-2 focus:ring-ring"
                    />
                    <p className="text-xs text-muted-foreground mt-1">e.g. http://localhost:8080, tcp://localhost:22, ssh://localhost:22</p>
                  </div>
                </div>
                <div className="flex justify-end gap-2">
                  <button
                    onClick={() => setShowTunnelForm(false)}
                    className="rounded-md border border-border bg-card px-3 py-1.5 text-sm font-medium text-card-foreground transition hover:bg-accent"
                  >
                    Cancel
                  </button>
                  <button
                    onClick={handleCreateTunnel}
                    disabled={tunnelBusy === '__create__'}
                    className="inline-flex items-center gap-1.5 rounded-md bg-primary px-3 py-1.5 text-sm font-medium text-primary-foreground transition hover:bg-primary-hover disabled:opacity-50"
                  >
                    <Plus className="h-4 w-4" />
                    {tunnelBusy === '__create__' ? 'Creating…' : 'Create Tunnel'}
                  </button>
                </div>
              </div>
            )}

            <div className="divide-y divide-border">
              {tunnels.length === 0 ? (
                <div className="p-8 text-center text-sm text-muted-foreground">
                  No tunnels configured. Create one to expose a local service via Cloudflare's edge.
                </div>
              ) : (
                tunnels.map((t) => (
                  <div key={t.id} className="p-4">
                    <div className="flex flex-wrap items-center justify-between gap-3">
                      <div className="flex items-center gap-3 min-w-0">
                        <div
                          className={`w-2 h-2 rounded-full shrink-0 ${t.running ? 'bg-emerald-400' : 'bg-muted-foreground'}`}
                          title={t.running ? 'Running' : 'Stopped'}
                        />
                        <div className="min-w-0">
                          <p className="font-medium text-foreground truncate">
                            {t.name}
                            {' '}
                            <span className="text-xs font-normal text-muted-foreground">{t.hostname}</span>
                          </p>
                          <p className="text-xs text-muted-foreground font-mono truncate">
                            → {t.local_target}
                            {t.running && t.uptime && (
                              <span className="ml-2 text-emerald-400">up {t.uptime} (pid {t.pid})</span>
                            )}
                          </p>
                        </div>
                      </div>
                      <div className="flex items-center gap-1 shrink-0">
                        <label
                          className="mr-2 flex items-center gap-1.5 text-xs text-muted-foreground cursor-pointer"
                          title="Start this tunnel whenever UWAS starts. A tunnel you stopped yourself stays stopped until you start it."
                        >
                          <input
                            type="checkbox"
                            checked={t.auto_start}
                            disabled={tunnelBusy === t.id}
                            onChange={(e) => handleAutoStart(t.id, e.target.checked)}
                          />
                          Auto-start
                        </label>
                        {t.running ? (
                          <button
                            onClick={() => handleStopTunnel(t.id)}
                            disabled={tunnelBusy === t.id}
                            className="p-2 rounded-md hover:bg-accent transition disabled:opacity-50"
                            title="Stop"
                          >
                            <Square className="h-4 w-4" />
                          </button>
                        ) : (
                          <button
                            onClick={() => handleStartTunnel(t.id)}
                            disabled={tunnelBusy === t.id || !status?.cloudflared_installed}
                            className="p-2 rounded-md bg-emerald-500/10 text-emerald-400 hover:bg-emerald-500/20 transition disabled:opacity-50"
                            title={!status?.cloudflared_installed ? 'Install cloudflared first' : 'Start'}
                          >
                            <Play className="h-4 w-4" />
                          </button>
                        )}
                        <button
                          onClick={() => handleViewLogs(t.id)}
                          className="p-2 rounded-md hover:bg-accent transition"
                          title="View recent logs"
                        >
                          <TerminalIcon className="h-4 w-4" />
                        </button>
                        <a
                          href={`https://${t.hostname}`}
                          target="_blank"
                          rel="noopener noreferrer"
                          className="p-2 rounded-md hover:bg-accent transition"
                          title="Open public URL"
                        >
                          <ExternalLink className="h-4 w-4" />
                        </a>
                        <button
                          onClick={() => handleDeleteTunnel(t.id, t.name)}
                          disabled={tunnelBusy === t.id}
                          className="p-2 rounded-md text-red-400 hover:bg-red-500/10 transition disabled:opacity-50"
                          title="Delete tunnel"
                        >
                          <Trash2 className="h-4 w-4" />
                        </button>
                      </div>
                    </div>

                    {tunnelLogs?.id === t.id && (
                      <div className="mt-3 rounded-md border border-border dark-surface bg-black/90 p-3">
                        <div className="flex items-center justify-between mb-2">
                          <span className="text-xs text-gray-400">cloudflared logs (last 64 lines)</span>
                          <div className="flex items-center gap-3">
                            <button
                              onClick={() => handleViewLogs(t.id)}
                              className="text-xs text-gray-400 hover:text-white inline-flex items-center gap-1"
                              title="Refresh logs"
                            >
                              <RefreshCw className="h-3 w-3" />
                              refresh
                            </button>
                            <button
                              onClick={() => setTunnelLogs(null)}
                              className="text-xs text-gray-400 hover:text-white"
                            >
                              close
                            </button>
                          </div>
                        </div>
                        <pre className="text-xs font-mono text-gray-200 whitespace-pre-wrap max-h-64 overflow-auto">
                          {tunnelLogs.text}
                        </pre>
                      </div>
                    )}
                  </div>
                ))
              )}
            </div>
          </div>

          {/* Cache Purge Section */}
          <div className="rounded-lg border border-border bg-card p-4">
            <h2 className="text-base font-semibold mb-4 flex items-center gap-2">
              <RefreshCw className="h-4 w-4 text-muted-foreground" />
              CDN Cache Purge
            </h2>
            <div className="space-y-4">
              <div>
                <label className="flex items-center gap-2">
                  <input
                    type="checkbox"
                    checked={purgeEverything}
                    onChange={(e) => setPurgeEverything(e.target.checked)}
                    className="rounded border-border"
                  />
                  <span className="text-sm text-foreground">Purge everything</span>
                </label>
              </div>
              {!purgeEverything && (
                <div>
                  <label htmlFor="cloudflare-url-to-purge" className="block text-sm font-medium text-foreground mb-1">
                    URL to purge
                  </label>
                  <input id="cloudflare-url-to-purge"
                    type="text"
                    value={purgeUrl}
                    onChange={(e) => setPurgeUrl(e.target.value)}
                    placeholder="https://example.com/path"
                    className="w-full rounded-md border border-border bg-background px-3 py-2 text-sm text-foreground focus:outline-none focus:ring-2 focus:ring-ring"
                  />
                </div>
              )}
              <button
                onClick={handlePurgeCache}
                disabled={loading || (!purgeEverything && !purgeUrl)}
                className="inline-flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm font-medium text-card-foreground transition hover:bg-accent disabled:opacity-50"
              >
                <RefreshCw className="h-4 w-4" />
                Purge Cache
              </button>
            </div>
          </div>

          {/* Zones Section */}
          <div className="rounded-lg border border-border bg-card">
            <div className="p-4 border-b border-border">
              <div className="flex flex-wrap items-center justify-between gap-3">
                <h2 className="text-base font-semibold flex items-center gap-2">
                  <Globe className="h-4 w-4 text-muted-foreground" />
                  Zones
                  <span className="text-xs font-normal text-muted-foreground">
                    {zoneSearch
                      ? `${zones.filter(z => z.name.toLowerCase().includes(zoneSearch.toLowerCase())).length} of ${zones.length}`
                      : `${zones.length} total`}
                  </span>
                </h2>
                <div className="relative">
                  <input aria-label="Filter zones"
                    type="text"
                    value={zoneSearch}
                    onChange={(e) => setZoneSearch(e.target.value)}
                    placeholder="Filter zones…"
                    className="w-56 rounded-md border border-border bg-background pl-3 pr-8 py-1.5 text-sm text-foreground focus:outline-none focus:ring-2 focus:ring-ring"
                  />
                  {zoneSearch && (
                    <button
                      onClick={() => setZoneSearch('')}
                      className="absolute right-2 top-1/2 -translate-y-1/2 text-muted-foreground hover:text-foreground"
                      title="Clear filter"
                    >
                      <XCircle className="h-4 w-4" />
                    </button>
                  )}
                </div>
              </div>
              <p className="text-xs text-muted-foreground mt-2">
                <strong>Manage DNS</strong> opens this zone's DNS records in the UWAS DNS page.
                <strong className="ml-3">Import to UWAS</strong> scans A / AAAA / CNAME records and creates
                UWAS sites for the hostnames you select after preview.
              </p>
            </div>
            <div className="divide-y divide-border max-h-[600px] overflow-y-auto">
              {zones.length === 0 ? (
                <div className="p-8 text-center text-muted-foreground">
                  No zones found in this account
                </div>
              ) : (
                zones
                  .filter((z) => !zoneSearch || z.name.toLowerCase().includes(zoneSearch.toLowerCase()))
                  .map((zone) => (
                  <div key={zone.id} className="p-4">
                    <div className="flex flex-wrap items-center justify-between gap-3">
                      <div className="min-w-0">
                        <p className="font-medium text-foreground truncate">{zone.name}</p>
                        <p className="text-xs text-muted-foreground">
                          <span className="capitalize">{zone.status}</span>
                          {zone.plan ? ` · ${zone.plan}` : ''}
                        </p>
                      </div>
                      <div className="flex items-center gap-2 shrink-0">
                        <RouterLink
                          to={`/dns?domain=${encodeURIComponent(zone.name)}`}
                          className="inline-flex items-center gap-1.5 rounded-md border border-border bg-card px-3 py-1.5 text-sm font-medium text-card-foreground transition hover:bg-accent"
                        >
                          <SettingsIcon className="h-4 w-4" />
                          Manage DNS
                        </RouterLink>
                        <button
                          onClick={() => {
                            if (importZoneId === zone.id) {
                              setImportZoneId(null);
                              setImportPreview(null);
                            } else {
                              handleOpenImport(zone.id);
                            }
                          }}
                          disabled={loading}
                          className="inline-flex items-center gap-1.5 rounded-md bg-primary px-3 py-1.5 text-sm font-medium text-primary-foreground transition hover:bg-primary-hover disabled:opacity-50"
                        >
                          <Download className="h-4 w-4" />
                          Import to UWAS
                        </button>
                      </div>
                    </div>

                    {importZoneId === zone.id && (
                      <div className="mt-3 rounded-md border border-border bg-muted/40 p-3 space-y-3">
                        <div className="text-xs text-muted-foreground">
                          <strong>What happens?</strong> UWAS reads all A / AAAA / CNAME hostnames in the
                          <em> {zone.name}</em> zone. For each hostname you select below, UWAS creates a new
                          site, creates the web root, enables automatic HTTPS (ACME), and applies defaults for
                          the selected type (Static/PHP/Proxy/Redirect). Cloudflare DNS is not changed; only
                          UWAS site records are added.
                        </div>

                        {importLoading && !importPreview && (
                          <div className="text-sm text-muted-foreground py-4 text-center">
                            <RefreshCw className="h-4 w-4 inline animate-spin mr-2" />
                            Reading DNS records from Cloudflare...
                          </div>
                        )}

                        {importPreview && importPreview.zoneId === zone.id && (
                          <>
                            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                              <div>
                                <label className="block text-xs font-medium text-foreground mb-1">
                                  Default site type
                                </label>
                                <select aria-label="Default site type"
                                  value={importType}
                                  onChange={(e) => setImportType(e.target.value as 'static' | 'php')}
                                  className="w-full rounded-md border border-border bg-background px-3 py-2 text-sm text-foreground focus:outline-none focus:ring-2 focus:ring-ring"
                                >
                                  <option value="static">Static - plain HTML/JS/CSS files (default)</option>
                                  <option value="php">PHP - WordPress, Laravel, and other PHP sites</option>
                                </select>
                              </div>
                              <div>
                                <label className="block text-xs font-medium text-foreground mb-1">
                                  Web root directory
                                </label>
                                <input aria-label="Web root directory"
                                  type="text"
                                  value={importRoot}
                                  onChange={(e) => setImportRoot(e.target.value)}
                                  placeholder={`${webRoot}/{host}/public_html`}
                                  className="w-full rounded-md border border-border bg-background px-3 py-2 text-sm font-mono text-foreground focus:outline-none focus:ring-2 focus:ring-ring"
                                />
                                <p className="text-xs text-muted-foreground mt-1">
                                  <code>{'{host}'}</code> is replaced for each hostname. Leave empty to use
                                  the default: <code>{`${webRoot}/{host}/public_html`}</code>
                                </p>
                              </div>
                            </div>

                            <div>
                              <div className="flex items-center justify-between mb-2">
                                <span className="text-xs font-medium text-foreground">
                                  Hostnames to add
                                  <span className="ml-1 text-muted-foreground font-normal">
                                    ({importPreview.selected.size} / {importPreview.addable.length} selected)
                                  </span>
                                </span>
                                {importPreview.addable.length > 1 && (
                                  <button
                                    onClick={togglePreviewAll}
                                    className="text-xs text-brand hover:underline"
                                  >
                                    {importPreview.selected.size === importPreview.addable.length ? 'Select none' : 'Select all'}
                                  </button>
                                )}
                              </div>
                              {importPreview.addable.length === 0 ? (
                                <div className="text-xs text-muted-foreground italic py-2">
                                  All hostnames in this zone already exist in UWAS.
                                </div>
                              ) : (
                                <div className="max-h-48 overflow-y-auto rounded border border-border bg-background">
                                  {importPreview.addable.map((host) => (
                                    <label
                                      key={host}
                                      className="flex items-center gap-2 px-3 py-1.5 text-sm hover:bg-accent cursor-pointer"
                                    >
                                      <input
                                        type="checkbox"
                                        checked={importPreview.selected.has(host)}
                                        onChange={() => togglePreviewHost(host)}
                                        className="rounded border-border"
                                      />
                                      <span className="font-mono text-foreground">{host}</span>
                                    </label>
                                  ))}
                                </div>
                              )}
                            </div>

                            {importPreview.existing.length > 0 && (
                              <details className="text-xs">
                                <summary className="cursor-pointer text-muted-foreground hover:text-foreground">
                                  {importPreview.existing.length} hostnames already exist in UWAS and will be skipped
                                </summary>
                                <div className="mt-1 space-y-0.5 pl-3 font-mono text-muted-foreground">
                                  {importPreview.existing.map((h) => <div key={h}>- {h}</div>)}
                                </div>
                              </details>
                            )}

                            <div className="flex justify-end gap-2">
                              <button
                                onClick={() => { setImportZoneId(null); setImportPreview(null); }}
                                className="rounded-md border border-border bg-card px-3 py-1.5 text-sm font-medium text-card-foreground transition hover:bg-accent"
                              >
                                Cancel
                              </button>
                              <button
                                onClick={handleCommitImport}
                                disabled={importLoading || importPreview.selected.size === 0}
                                className="inline-flex items-center gap-1.5 rounded-md bg-primary px-3 py-1.5 text-sm font-medium text-primary-foreground transition hover:bg-primary-hover disabled:opacity-50 disabled:cursor-not-allowed"
                              >
                                <Download className={`h-4 w-4 ${importLoading ? 'animate-pulse' : ''}`} />
                                {importLoading
                                  ? 'Adding...'
                                  : `Add ${importPreview.selected.size} site${importPreview.selected.size === 1 ? '' : 's'}`}
                              </button>
                            </div>
                          </>
                        )}
                      </div>
                    )}
                  </div>
                ))
              )}
            </div>
          </div>
        </>
      )}

      <div className="rounded-lg border border-border bg-card">
        <div className="flex flex-wrap items-center justify-between gap-3 border-b border-border p-4">
          <div className="min-w-0 flex-1 basis-72">
            <h2 className="flex items-center gap-2 text-base font-semibold text-card-foreground">
              <Shield className="h-4 w-4 text-muted-foreground" />
              Origin Protection IPs
            </h2>
            <p className="mt-1 text-xs text-muted-foreground">
              Domains with Cloudflare Only enabled accept traffic only from these CIDR ranges and return 421 for direct origin hits.
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <span className="rounded bg-accent px-2 py-1 text-xs text-muted-foreground">
              {ipList?.count ?? 0} ranges
              {ipList?.last_synced ? ` · synced ${new Date(ipList.last_synced).toLocaleString()}` : ''}
            </span>
            <button
              type="button"
              onClick={handleSyncIPs}
              disabled={ipBusy}
              className="inline-flex items-center gap-1.5 rounded-md border border-border bg-card px-3 py-1.5 text-sm font-medium text-card-foreground transition hover:bg-accent disabled:opacity-50"
            >
              <Download className={`h-4 w-4 ${ipBusy ? 'animate-pulse' : ''}`} />
              Sync
            </button>
            <button
              type="button"
              onClick={handleSaveIPs}
              disabled={ipBusy || !ipList}
              className="inline-flex items-center gap-1.5 rounded-md bg-primary px-3 py-1.5 text-sm font-medium text-primary-foreground transition hover:bg-primary-hover disabled:opacity-50"
            >
              <CheckCircle className="h-4 w-4" />
              Save
            </button>
          </div>
        </div>
        <div className="p-4">
          <textarea aria-label="Cloudflare IP ranges"
            value={ipListText}
            onChange={(e) => setIpListText(e.target.value)}
            spellCheck={false}
            className="h-40 w-full resize-y rounded-md border border-border bg-background px-3 py-2 font-mono text-xs text-foreground outline-none focus:border-brand"
            placeholder="173.245.48.0/20&#10;2400:cb00::/32"
          />
        </div>
      </div>
    </div>
  );
}
