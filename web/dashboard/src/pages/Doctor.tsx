import { useState, useCallback } from 'react';
import { Stethoscope, Wrench, CheckCircle, AlertTriangle, XCircle, Sparkles } from 'lucide-react';
import { fetchDoctorReport, fetchDoctorFix, type DoctorReport } from '@/lib/api';
import { useConfirm } from '@/components/useConfirm';

const statusIcon = (s: string) => {
  switch (s) {
    case 'ok': return <CheckCircle size={16} className="text-emerald-400" />;
    case 'warn': return <AlertTriangle size={16} className="text-amber-400" />;
    case 'fail': return <XCircle size={16} className="text-red-400" />;
    case 'fixed': return <Sparkles size={16} className="text-blue-400" />;
    default: return null;
  }
};

const statusBg = (s: string) => {
  switch (s) {
    case 'ok': return 'border-emerald-500/20 bg-emerald-500/5';
    case 'warn': return 'border-amber-500/20 bg-amber-500/5';
    case 'fail': return 'border-red-500/20 bg-red-500/5';
    case 'fixed': return 'border-blue-500/20 bg-blue-500/5';
    default: return 'border-border';
  }
};

export default function Doctor() {
  const { confirmAction } = useConfirm();
  const [report, setReport] = useState<DoctorReport | null>(null);
  const [loading, setLoading] = useState(false);
  const [fixing, setFixing] = useState(false);
  const [error, setError] = useState('');

  const runDiagnose = useCallback(async () => {
    setLoading(true);
    setError('');
    try { setReport(await fetchDoctorReport()); }
    catch (e) { setError((e as Error).message); }
    finally { setLoading(false); }
  }, []);

  const runFix = useCallback(async () => {
    // Auto-Fix mutates system state (creates files, fixes permissions,
    // can install packages). One stray click on a remote server is too
    // easy — confirm first.
    const ok = await confirmAction({
      title: 'Run Auto-Fix?',
      message: 'This will modify system state to repair detected issues: creating directories, fixing permissions, and possibly installing packages.',
      confirmLabel: 'Run Auto-Fix',
      variant: 'warning',
    });
    if (!ok) return;
    setFixing(true);
    setError('');
    try { setReport(await fetchDoctorFix()); }
    catch (e) { setError((e as Error).message); }
    finally { setFixing(false); }
  }, [confirmAction]);

  const counts = (report?.checks ?? []).reduce((acc, c) => {
    acc[c.status] = (acc[c.status] || 0) + 1;
    return acc;
  }, {} as Record<string, number>);

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-foreground">System Doctor</h1>
          <p className="text-sm text-muted-foreground">Diagnose issues and auto-fix problems</p>
        </div>
        <div className="flex items-center gap-2">
          <button onClick={runDiagnose} disabled={loading || fixing}
            className="flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent disabled:opacity-50">
            <Stethoscope size={16} className={loading ? 'animate-pulse' : ''} />
            {loading ? 'Scanning...' : 'Diagnose'}
          </button>
          <button onClick={runFix} disabled={fixing || loading}
            className="flex items-center gap-2 rounded-md bg-primary px-3 py-2 text-sm font-medium text-primary-foreground hover:bg-primary-hover disabled:opacity-50">
            <Wrench size={16} className={fixing ? 'animate-spin' : ''} />
            {fixing ? 'Fixing...' : 'Auto-Fix'}
          </button>
        </div>
      </div>

      {error && (
        <div className="rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">{error}</div>
      )}

      {!report && !loading && !error && (
        <div className="rounded-lg border border-border bg-card px-6 py-12 text-center">
          <Stethoscope size={40} className="mx-auto mb-3 text-muted-foreground" />
          <p className="text-sm text-foreground">Click <strong>Diagnose</strong> to scan your system for issues</p>
          <p className="mt-1 text-xs text-muted-foreground">Or <strong>Auto-Fix</strong> to scan and repair automatically</p>
        </div>
      )}

      {report && (
        <>
          {/* Summary bar */}
          <div className="flex flex-wrap items-center gap-x-4 gap-y-2 rounded-lg border border-border bg-card px-5 py-3">
            <span className="text-sm font-medium text-card-foreground">{report.summary}</span>
            <div className="flex flex-wrap gap-3 text-xs sm:ml-auto">
              {counts.ok > 0 && <span className="text-emerald-400">{counts.ok} OK</span>}
              {counts.warn > 0 && <span className="text-amber-400">{counts.warn} Warnings</span>}
              {counts.fail > 0 && <span className="text-red-400">{counts.fail} Failures</span>}
              {counts.fixed > 0 && <span className="text-blue-400">{counts.fixed} Fixed</span>}
            </div>
          </div>

          {/* Checks */}
          <div className="space-y-2">
            {(report.checks ?? []).map((c, i) => (
              <div key={i} className={`rounded-lg border p-4 ${statusBg(c.status)}`}>
                <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                                    {statusIcon(c.status)}
                  <span className="font-medium text-foreground">{c.name}</span>
                  <span className="w-full text-sm text-muted-foreground sm:ml-auto sm:w-auto">{c.message}</span>
                </div>
                {c.how_to && (
                  <div className="mt-2 break-words rounded-md bg-background px-3 py-2 text-xs font-mono text-muted-foreground">
                    {c.how_to}
                  </div>
                )}
                {c.fix && (
                  <div className="mt-2 flex items-center gap-2 text-xs text-blue-400">
                    <Sparkles size={14} />
                    Auto-fixed: {c.fix}
                  </div>
                )}
              </div>
            ))}
          </div>
        </>
      )}
    </div>
  );
}
