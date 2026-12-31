import { useState, useEffect, useCallback } from 'react';
import {
  Clock,
  Plus,
  Trash2,
  RefreshCw,
  Terminal,
  Globe,
  Activity,
  Play,
  CheckCircle,
  XCircle,
} from 'lucide-react';
import {
  fetchCronJobs,
  addCronJob,
  deleteCronJob,
  fetchDomains,
  fetchCronMonitor,
  executeCron,
  fetchFeatures,
  type CronJob,
  type CronJobStatus,
  type DomainData,
  type FeatureStatus,
} from '@/lib/api';
import FeatureBanner from '@/components/FeatureBanner';
import { useConfirm } from '@/components/useConfirm';
import { useLoadEffect } from '@/hooks/useLoadEffect';

const SCHEDULE_PRESETS = [
  { label: 'Every 5 minutes', value: '*/5 * * * *' },
  { label: 'Every 15 minutes', value: '*/15 * * * *' },
  { label: 'Every 30 minutes', value: '*/30 * * * *' },
  { label: 'Hourly', value: '0 * * * *' },
  { label: 'Daily at midnight', value: '0 0 * * *' },
  { label: 'Daily at 3 AM', value: '0 3 * * *' },
  { label: 'Weekly (Sunday)', value: '0 0 * * 0' },
  { label: 'Monthly (1st)', value: '0 0 1 * *' },
  { label: 'Custom', value: '' },
];

export default function CronJobs() {
  const { confirmAction } = useConfirm();
  const [jobs, setJobs] = useState<CronJob[]>([]);
  const [domains, setDomains] = useState<DomainData[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  // last list-load failure; an empty list must not read as "no cron jobs"
  const [loadFailed, setLoadFailed] = useState(false);
  const [status, setStatus] = useState('');
  const [monitorData, setMonitorData] = useState<CronJobStatus[]>([]);
  const [showMonitor, setShowMonitor] = useState(false);
  const [executing, setExecuting] = useState('');

  // Form state
  const [preset, setPreset] = useState(SCHEDULE_PRESETS[0].value);
  const [customSchedule, setCustomSchedule] = useState('');
  const [command, setCommand] = useState('');
  const [domain, setDomain] = useState('');
  const [comment, setComment] = useState('');
  const [adding, setAdding] = useState(false);

  // Delete confirmation
  const [confirmDelete, setConfirmDelete] = useState<CronJob | null>(null);
  const [deleting, setDeleting] = useState(false);
  const [monitorFeature, setMonitorFeature] = useState<FeatureStatus | null>(null);

  // Status toasts auto-dismiss after 4s. Without this they stayed forever
  // and stacked up alongside later errors / messages from unrelated actions.
  const showStatus = (msg: string) => {
    setStatus(msg);
    window.setTimeout(() => setStatus(s => s === msg ? '' : s), 4000);
  };

  const load = useCallback(async () => {
    try {
      const [j, d] = await Promise.all([fetchCronJobs(), fetchDomains()]);
      setJobs(j ?? []);
      setDomains(d ?? []);
      setError('');
      setLoadFailed(false);
      fetchCronMonitor().then(m => setMonitorData(m ?? [])).catch(() => {});
    } catch (e) {
      setError((e as Error).message);
      setLoadFailed(true);
    } finally {
      setLoading(false);
    }
  }, []);

  useLoadEffect(load);
  useEffect(() => {
    fetchFeatures().then(f => setMonitorFeature(f.cron_monitor ?? null)).catch(() => {});
  }, []);

  const schedule = preset === '' ? customSchedule : preset;

  const handleAdd = async () => {
    if (!schedule.trim() || !command.trim()) return;
    setAdding(true);
    setError('');
    setStatus('');
    try {
      await addCronJob({
        schedule: schedule.trim(),
        command: command.trim(),
        domain: domain || undefined,
        comment: comment || undefined,
      });
      setCommand('');
      setComment('');
      showStatus('Cron job added successfully.');
      await load();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setAdding(false);
    }
  };

  const handleDelete = async (job: CronJob) => {
    setDeleting(true);
    setError('');
    setStatus('');
    try {
      await deleteCronJob(job.schedule, job.command);
      setConfirmDelete(null);
      showStatus('Cron job deleted.');
      await load();
    } catch (e) {
      // The job may be gone already: show the list as it is now (F73226).
      setConfirmDelete(null);
      await load();
      setError((e as Error).message);
    } finally {
      setDeleting(false);
    }
  };

  if (loading) {
    return (
      <div className="flex h-96 items-center justify-center text-muted-foreground">Loading cron jobs...</div>
    );
  }

  return (
    <div className="space-y-6">
      <FeatureBanner feature="cron_monitor" status={monitorFeature} label="Cron execution monitor" />
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-foreground">Cron Jobs</h1>
          <p className="text-sm text-muted-foreground">Manage scheduled tasks ({jobs.length} jobs)</p>
        </div>
        <button
          onClick={load}
          className="flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent"
        >
          <RefreshCw size={14} /> Refresh
        </button>
      </div>

      {error && (
        <div className="rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">{error}</div>
      )}
      {status && (
        <div className="rounded-md bg-emerald-500/10 px-4 py-3 text-sm text-emerald-400">{status}</div>
      )}

      {/* Add cron job form */}
      <div className="rounded-lg border border-border bg-card p-5">
        <div className="mb-4 flex items-center gap-2">
          <Plus size={16} className="text-muted-foreground" />
          <h2 className="text-base font-semibold text-foreground">Add Cron Job</h2>
        </div>

        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
          {/* Schedule preset */}
          <div>
            <label htmlFor="cron-jobs-schedule" className="mb-1.5 block text-xs font-medium text-muted-foreground">Schedule</label>
            <select id="cron-jobs-schedule"
              value={preset}
              onChange={e => setPreset(e.target.value)}
              className="w-full rounded-md border border-border bg-background px-3 py-2.5 text-sm text-foreground outline-none focus:border-brand"
            >
              {SCHEDULE_PRESETS.map(p => (
                <option key={p.label} value={p.value}>{p.label}</option>
              ))}
            </select>
          </div>

          {/* Custom schedule input */}
          {preset === '' && (
            <div>
              <label htmlFor="cron-jobs-cron-expression" className="mb-1.5 block text-xs font-medium text-muted-foreground">Cron Expression</label>
              <input id="cron-jobs-cron-expression"
                type="text"
                value={customSchedule}
                onChange={e => setCustomSchedule(e.target.value)}
                placeholder="* * * * *"
                className="w-full rounded-md border border-border bg-background px-3 py-2.5 font-mono text-sm text-foreground outline-none focus:border-brand"
              />
            </div>
          )}

          {/* Command */}
          <div className={preset === '' ? '' : 'lg:col-span-2'}>
            <label htmlFor="cron-jobs-command" className="mb-1.5 block text-xs font-medium text-muted-foreground">Command</label>
            <input id="cron-jobs-command"
              type="text"
              value={command}
              onChange={e => setCommand(e.target.value)}
              placeholder="/usr/bin/php /home/user/cron.php"
              className="w-full rounded-md border border-border bg-background px-3 py-2.5 text-sm text-foreground outline-none focus:border-brand"
            />
          </div>

          {/* Domain */}
          <div>
            <label htmlFor="cron-jobs-domain" className="mb-1.5 block text-xs font-medium text-muted-foreground">Domain (optional)</label>
            <select id="cron-jobs-domain"
              value={domain}
              onChange={e => setDomain(e.target.value)}
              className="w-full rounded-md border border-border bg-background px-3 py-2.5 text-sm text-foreground outline-none focus:border-brand"
            >
              <option value="">Global</option>
              {domains.map(d => (
                <option key={d.host} value={d.host}>{d.host}</option>
              ))}
            </select>
          </div>
        </div>

        {/* Comment + submit */}
        <div className="mt-4 flex flex-col gap-4 sm:flex-row sm:items-end">
          <div className="flex-1">
            <label htmlFor="cron-jobs-comment" className="mb-1.5 block text-xs font-medium text-muted-foreground">Comment (optional)</label>
            <input id="cron-jobs-comment"
              type="text"
              value={comment}
              onChange={e => setComment(e.target.value)}
              placeholder="Daily backup cleanup..."
              className="w-full rounded-md border border-border bg-background px-3 py-2.5 text-sm text-foreground outline-none focus:border-brand"
            />
          </div>
          <button
            onClick={handleAdd}
            disabled={adding || !schedule.trim() || !command.trim()}
            className="flex items-center justify-center gap-1.5 rounded-md bg-primary px-4 py-2.5 text-sm font-medium text-primary-foreground hover:bg-primary-hover disabled:opacity-50"
          >
            {adding ? <RefreshCw size={14} className="animate-spin" /> : <Plus size={14} />}
            {adding ? 'Adding...' : 'Add Job'}
          </button>
        </div>

        {/* Schedule hint */}
        <p className="mt-3 text-xs text-muted-foreground">
          Format: minute hour day-of-month month day-of-week (e.g. <code className="text-muted-foreground">0 3 * * *</code> = daily at 3 AM)
        </p>
      </div>

      {/* Jobs table */}
      <div className="rounded-lg border border-border bg-card">
        <div className="border-b border-border px-5 py-4">
          <h2 className="text-base font-semibold text-foreground">Active Jobs ({jobs.length})</h2>
        </div>
        <div className="overflow-x-auto">
          <table className="w-full text-left text-sm">
            <thead>
              <tr className="border-b border-border text-xs text-muted-foreground">
                <th className="px-5 py-3 font-medium">Schedule</th>
                <th className="px-5 py-3 font-medium">Command</th>
                <th className="hidden px-5 py-3 font-medium md:table-cell">Domain</th>
                <th className="hidden px-5 py-3 font-medium md:table-cell">Comment</th>
                <th className="px-5 py-3 font-medium text-right">Actions</th>
              </tr>
            </thead>
            <tbody>
              {jobs.map((job, i) => (
                <tr
                  key={`${job.schedule}|${job.command}|${job.domain ?? ''}|${i}`}
                  className="border-b border-border/50 text-card-foreground transition hover:bg-accent/30"
                >
                  <td className="px-5 py-3">
                    <div className="flex items-center gap-2">
                      <Clock size={14} className="text-muted-foreground shrink-0" />
                      <code className="whitespace-nowrap font-mono text-xs text-foreground">{job.schedule}</code>
                    </div>
                  </td>
                  <td className="px-5 py-3">
                    <div className="flex max-w-xs items-center gap-2">
                      <Terminal size={14} className="hidden shrink-0 text-muted-foreground md:block" />
                      <span className="break-all font-mono text-xs text-card-foreground md:truncate" title={job.command}>{job.command}</span>
                    </div>
                    <p className="mt-1 wrap-anywhere font-sans text-xs text-muted-foreground md:hidden">{`${job.domain || 'Global'}${job.comment ? ` · ${job.comment}` : ''}`}</p>
                  </td>
                  <td className="hidden px-5 py-3 md:table-cell">
                    {job.domain ? (
                      <span className="flex items-center gap-1 text-xs text-muted-foreground">
                        <Globe size={14} />
                        {job.domain}
                      </span>
                    ) : (
                      <span className="text-xs text-muted-foreground">Global</span>
                    )}
                  </td>
                  <td className="hidden max-w-xs truncate px-5 py-3 text-xs text-muted-foreground md:table-cell" title={job.comment || undefined}>
                    {job.comment || '--'}
                  </td>
                  <td className="px-5 py-3 text-right">
                    {confirmDelete === job ? (
                      <span className="flex items-center justify-end gap-2">
                        <span className="text-xs text-red-400">Delete?</span>
                        <button
                          onClick={() => handleDelete(job)}
                          disabled={deleting}
                          className="rounded-md bg-red-600 px-2.5 py-1.5 text-xs text-white hover:bg-red-700 disabled:opacity-50"
                        >
                          {deleting ? '...' : 'Yes'}
                        </button>
                        <button
                          onClick={() => setConfirmDelete(null)}
                          className="rounded bg-accent px-2 py-1 text-xs text-card-foreground"
                        >
                          No
                        </button>
                      </span>
                    ) : (
                      <button
                        onClick={() => setConfirmDelete(job)}
                        className="inline-flex items-center gap-1 rounded-md px-2.5 py-1.5 text-xs font-medium text-red-400 hover:bg-red-500/15"
                      >
                        <Trash2 size={14} /> <span className="sr-only sm:not-sr-only">Delete</span>
                      </button>
                    )}
                  </td>
                </tr>
              ))}
              {jobs.length === 0 && !loadFailed && (
                <tr>
                  <td colSpan={5} className="px-5 py-12 text-center text-muted-foreground">
                    <Clock size={32} className="mx-auto mb-3 opacity-40" />
                    No cron jobs configured. Add one above.
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
      </div>

      {/* Execution Monitor */}
      <div className="rounded-lg border border-border bg-card">
        <div className="border-b border-border px-5 py-4 flex items-center justify-between gap-3">
          <h2 className="flex items-center gap-2 text-base font-semibold text-foreground">
            <Activity size={16} className="text-muted-foreground" /> Execution Monitor
          </h2>
          <button onClick={() => { setShowMonitor(!showMonitor); if (!showMonitor) fetchCronMonitor().then(m => setMonitorData(m ?? [])).catch(() => {}); }}
            aria-expanded={showMonitor}
            className="rounded-md px-2.5 py-1.5 text-sm text-muted-foreground hover:bg-accent hover:text-foreground">{showMonitor ? 'Hide' : 'Show'}</button>
        </div>
        {showMonitor && (
          monitorData.length > 0 ? (
            <div className="divide-y divide-border">
              {monitorData.map((job, i) => (
                <div key={i} className="px-5 py-3">
                  <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
                    <div className="flex min-w-0 items-center gap-2">
                      {job.consecutive_fail > 0 ? <XCircle size={14} className="shrink-0 text-red-400" /> : <CheckCircle size={14} className="shrink-0 text-emerald-400" />}
                      <span className="font-mono text-xs text-foreground truncate max-w-md" title={job.command}>{job.command}</span>
                      <span className="text-xs text-muted-foreground">{job.domain}</span>
                    </div>
                    <div className="flex items-center gap-3 text-xs text-muted-foreground">
                      <span>{job.success_count} ok</span>
                      <span className={job.consecutive_fail > 0 ? 'text-red-400' : ''}>{job.failure_count} failed</span>
                      <button disabled={!!executing} onClick={async () => {
                        const ok = await confirmAction({
                          title: 'Run cron job now?',
                          message: <span>Run <code>{job.command}</code> on {job.domain} now?</span>,
                          confirmLabel: 'Run now',
                          variant: 'info',
                        });
                        if (!ok) return;
                        (async () => {
                          setExecuting(job.command);
                          setError('');
                          try {
                            const run = await executeCron(job.domain, job.schedule, job.command);
                            // A job that failed is still a 200 answer (F73206).
                            if (run.success) showStatus('Executed: ' + job.command);
                            else setError(`${job.command} failed (exit ${run.exit_code}): ${(run.output || run.error || 'no output').trim().slice(-300)}`);
                            fetchCronMonitor().then(m => setMonitorData(m ?? [])).catch(() => {});
                          } catch (e) { setError((e as Error).message); }
                          finally { setExecuting(''); }
                        })();
                      }} className="flex items-center gap-1 rounded-md bg-accent/50 px-2.5 py-1.5 font-medium text-card-foreground hover:bg-accent disabled:opacity-50">
                        {executing === job.command ? <RefreshCw size={14} className="animate-spin" /> : <Play size={14} />} Run
                      </button>
                    </div>
                  </div>
                  {job.last_run && (
                    <p className="text-xs text-muted-foreground">
                      Last: {new Date(job.last_run.started_at).toLocaleString()} — exit {job.last_run.exit_code} — {Math.round(job.last_run.duration / 1e6)}ms
                    </p>
                  )}
                </div>
              ))}
            </div>
          ) : (
            <div className="px-5 py-8 text-center text-sm text-muted-foreground">
              No execution history yet. Cron jobs will appear here after they run.
            </div>
          )
        )}
      </div>
    </div>
  );
}
