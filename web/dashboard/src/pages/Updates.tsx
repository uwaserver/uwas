import { useState, useCallback } from 'react';
import {
  Download,
  RefreshCw,
  CheckCircle,
  XCircle,
  ArrowRight,
  ExternalLink,
  Package,
  Tag,
  Calendar,
} from 'lucide-react';
import {
  checkUpdate,
  performUpdate,
  type UpdateInfo,
} from '@/lib/api';
import { useConfirm } from '@/components/useConfirm';

function formatDate(dateStr: string): string {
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

export default function Updates() {
  const { confirmAction } = useConfirm();
  const [info, setInfo] = useState<UpdateInfo | null>(null);
  const [checking, setChecking] = useState(false);
  const [updating, setUpdating] = useState(false);
  const [error, setError] = useState('');
  const [updateResult, setUpdateResult] = useState<{ from: string; to: string; message: string } | null>(null);

  const handleCheck = useCallback(async () => {
    setChecking(true);
    setError('');
    setUpdateResult(null);
    try {
      const result = await checkUpdate();
      setInfo(result);
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setChecking(false);
    }
  }, []);

  const handleUpdate = async () => {
    // Self-update restarts the server. Every active session drops, in-
    // flight requests die, terminal/SFTP/log streams break. Surprise the
    // operator at your peril — confirm first.
    if (!info?.update_available) return;
    const ok = await confirmAction({
      title: `Install ${info.latest_version}?`,
      message: 'The server will replace its binary and restart. All active sessions (dashboard, terminal, SFTP) will drop and you will need to log in again.',
      confirmLabel: 'Install update',
      variant: 'warning',
    });
    if (!ok) return;
    setUpdating(true);
    setError('');
    try {
      const result = await performUpdate();
      if (result.status === 'updated') {
        // Not checked again here: until the restart the old process answers,
        // and it still reports this version as available (F73277).
        setUpdateResult(result);
        setInfo(prev => prev && { ...prev, current_version: result.to, update_available: false });
      } else {
        setInfo(await checkUpdate());
      }
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setUpdating(false);
    }
  };

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-foreground">Updates</h1>
          <p className="text-sm text-muted-foreground">Check for and install UWAS updates</p>
        </div>
      </div>

      {error && (
        <div className="flex items-center gap-2 rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">
          <XCircle size={14} /> {error}
        </div>
      )}

      {updateResult && (
        <div className="flex items-center gap-2 rounded-md bg-emerald-500/10 px-4 py-3 text-sm text-emerald-400">
          <CheckCircle size={14} />
          <span>
            Updated from <code className="font-mono">{updateResult.from}</code> to{' '}
            <code className="font-mono">{updateResult.to}</code>. {updateResult.message}
          </span>
        </div>
      )}

      {/* Check for updates */}
      {!info && (
        <div className="rounded-lg border border-border bg-card px-6 py-12 text-center">
          <Download size={32} className="mx-auto mb-3 text-muted-foreground opacity-60" />
          <h2 className="text-base font-semibold text-foreground mb-1">Check for Updates</h2>
          <p className="text-sm text-muted-foreground mb-6">
            Verify if a newer version of UWAS is available.
          </p>
          <button
            onClick={handleCheck}
            disabled={checking}
            className="inline-flex items-center gap-2 rounded-md bg-primary px-4 py-2 text-sm font-medium text-primary-foreground hover:bg-primary-hover disabled:opacity-50"
          >
            {checking ? (
              <RefreshCw size={16} className="animate-spin" />
            ) : (
              <RefreshCw size={16} />
            )}
            {checking ? 'Checking...' : 'Check for Updates'}
          </button>
        </div>
      )}

      {/* Update info display */}
      {info && (
        <>
          {/* Update status + action */}
          <div className={`rounded-lg border p-5 ${
            info.update_available
              ? 'border-brand/30 bg-brand/5'
              : 'border-emerald-500/30 bg-emerald-500/5'
          }`}>
            <div className="flex flex-wrap items-center justify-between gap-4">
              <div className="flex items-center gap-3">
                {info.update_available ? (
                  <>
                    <Download size={24} className="text-brand" />
                    <div>
                      <p className="text-sm font-semibold text-brand">Update Available</p>
                      <p className="text-xs text-muted-foreground">
                        {info.current_version} <ArrowRight size={14} className="inline" /> {info.latest_version}
                      </p>
                    </div>
                  </>
                ) : (
                  <>
                    <CheckCircle size={24} className="text-emerald-400" />
                    <div>
                      <p className="text-sm font-semibold text-emerald-400">Up to Date</p>
                      <p className="text-xs text-muted-foreground">
                        You are running the latest version.
                      </p>
                    </div>
                  </>
                )}
              </div>
              <div className="flex items-center gap-3">
                <button
                  onClick={handleCheck}
                  disabled={checking}
                  className="flex items-center gap-1.5 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent disabled:opacity-50"
                >
                  {checking ? <RefreshCw size={14} className="animate-spin" /> : <RefreshCw size={14} />}
                  Re-check
                </button>
                {info.update_available && (
                  <button
                    onClick={handleUpdate}
                    disabled={updating}
                    className="flex items-center gap-2 rounded-md bg-primary px-4 py-2 text-sm font-medium text-primary-foreground hover:bg-primary-hover disabled:opacity-50"
                  >
                    {updating ? (
                      <RefreshCw size={14} className="animate-spin" />
                    ) : (
                      <Download size={14} />
                    )}
                    {updating ? 'Updating...' : 'Install Update'}
                  </button>
                )}
              </div>
            </div>
            {/* Was nested inside the flex row above with mt-3 — but flex
                children don't get vertical margin in a horizontal layout,
                so the "downloading" message rendered next to the button
                instead of below the row. Pulled out as a sibling. */}
            {updating && (
              <div className="mt-3 flex items-center gap-2 rounded-md bg-brand/10 px-4 py-3 text-sm text-brand">
                <RefreshCw size={14} className="animate-spin" />
                Downloading and replacing binary. Server will restart automatically. This may take a minute.
              </div>
            )}
          </div>

          {/* Version cards */}
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
            <div className="rounded-lg border border-border bg-card p-5">
              <div className="flex items-center gap-2 text-muted-foreground mb-2">
                <Package size={16} />
                <span className="text-xs font-medium">Current Version</span>
              </div>
              <p className="text-xl font-semibold text-foreground font-mono">{info.current_version}</p>
            </div>

            <div className="rounded-lg border border-border bg-card p-5">
              <div className="flex items-center gap-2 text-muted-foreground mb-2">
                <Tag size={16} />
                <span className="text-xs font-medium">Latest Version</span>
              </div>
              <p className="text-xl font-semibold text-foreground font-mono">{info.latest_version}</p>
            </div>

            <div className="rounded-lg border border-border bg-card p-5">
              <div className="flex items-center gap-2 text-muted-foreground mb-2">
                <Calendar size={16} />
                <span className="text-xs font-medium">Published</span>
              </div>
              <p className="text-xl font-semibold text-foreground">{formatDate(info.published_at)}</p>
            </div>
          </div>

          {/* Release notes */}
          {info.release_notes && (
            <div className="rounded-lg border border-border bg-card">
              <div className="flex items-center justify-between border-b border-border px-5 py-4">
                <h2 className="text-base font-semibold text-foreground">Release Notes</h2>
                {info.release_url && (
                  <a
                    href={info.release_url}
                    target="_blank"
                    rel="noopener noreferrer"
                    className="flex items-center gap-1 text-xs text-brand hover:underline"
                  >
                    View on GitHub <ExternalLink size={14} />
                  </a>
                )}
              </div>
              <div className="px-5 py-4">
                <pre className="whitespace-pre-wrap break-words font-sans text-sm leading-relaxed text-card-foreground">
                  {info.release_notes}
                </pre>
              </div>
            </div>
          )}
        </>
      )}
    </div>
  );
}
