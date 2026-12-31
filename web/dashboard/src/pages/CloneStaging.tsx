import { useState, useCallback } from 'react';
import { Copy as CopyIcon, Check, ArrowRight, Loader2 } from 'lucide-react';
import { fetchDomains, cloneSite, type DomainData, type CloneResult } from '@/lib/api';
import { copyText } from '@/lib/clipboard';
import { useLoadEffect } from '@/hooks/useLoadEffect';

export default function CloneStaging() {
  const [domains, setDomains] = useState<DomainData[]>([]);
  const [loading, setLoading] = useState(true);
  const [sourceDomain, setSourceDomain] = useState('');
  const [typedTarget, setTypedTarget] = useState('');
  // True while the target follows the source (staging.<source>); typing a
  // name clears it and emptying the field sets it again, so switching sources
  // re-suggests instead of keeping a stale target that points at the previous
  // site's staging.
  const [targetAuto, setTargetAuto] = useState(true);
  const [cloning, setCloning] = useState(false);
  const [result, setResult] = useState<CloneResult | null>(null);
  const [error, setError] = useState('');

  const load = useCallback(async () => {
    try {
      const d = await fetchDomains();
      setDomains(d ?? []);
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setLoading(false);
    }
  }, []);

  useLoadEffect(load);

  // Auto-suggest staging domain name. Re-suggests when the current target is
  // empty OR was itself auto-suggested — after cloning A and switching to B,
  // the stale 'staging.a.com' must not survive: the server has no target-exists
  // check and would silently overwrite A's staging.
  const targetDomain = targetAuto ? (sourceDomain ? `staging.${sourceDomain}` : '') : typedTarget;

  const handleClone = async () => {
    if (!sourceDomain || !targetDomain) return;
    setCloning(true);
    setError('');
    setResult(null);
    try {
      const res = await cloneSite({
        source_domain: sourceDomain,
        target_domain: targetDomain,
      });
      setResult(res);
      if (res.status === 'error' && res.error) {
        setError(res.error);
      }
      // Refresh the domain list: the clone auto-creates the target domain, and
      // the exists-disable + warning below read this state. Without the
      // refresh a session-created staging host stays invisible to them.
      await load();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setCloning(false);
    }
  };

  const [copied, setCopied] = useState('');
  const copy = async (text: string, label: string) => {
    // A failed clipboard write must not show the success check: the result
    // panel's values go into DNS and operator notes.
    if (!(await copyText(text))) {
      setError('Copy failed — copy the value manually.');
      return;
    }
    setError('');
    setCopied(label);
    setTimeout(() => setCopied(''), 2000);
  };

  return (
    <div className="space-y-6">
      <div>
        <h1 className="text-2xl font-semibold tracking-tight text-foreground">Clone / Staging</h1>
        <p className="mt-1 text-sm text-muted-foreground">
          Clone a site to create a staging environment. Files, database, and WordPress config are duplicated automatically.
        </p>
      </div>

      {error && (
        <div className="rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">{error}</div>
      )}

      {/* Loading state — show above the form so the empty selector is not confusing */}
      {loading && (
        <div className="rounded-lg border border-border bg-card px-4 py-3 text-sm text-muted-foreground">
          Loading domains...
        </div>
      )}

      {/* Clone form */}
      <div className="rounded-lg border border-border bg-card p-5">
        <h2 className="mb-4 text-base font-semibold text-foreground">Create clone</h2>

        <div className="grid grid-cols-1 gap-4 md:grid-cols-[1fr_auto_1fr]">
          {/* Source */}
          <div>
            <label htmlFor="clone-staging-source-domain" className="mb-1.5 block text-xs font-medium text-muted-foreground">Source Domain</label>
            <select id="clone-staging-source-domain"
              value={sourceDomain}
              onChange={e => { setSourceDomain(e.target.value); setResult(null); }}
              disabled={cloning}
              className="w-full rounded-md border border-border bg-background px-3 py-2 text-sm text-foreground outline-none focus:border-brand disabled:opacity-50"
            >
              <option value="">Select source...</option>
              {domains.map(d => (
                <option key={d.host} value={d.host}>{d.host}</option>
              ))}
            </select>
          </div>

          {/* Arrow */}
          <div className="hidden items-end pb-3 md:flex">
            <ArrowRight size={16} className="text-muted-foreground" />
          </div>

          {/* Target */}
          <div>
            <label htmlFor="clone-staging-target-domain" className="mb-1.5 block text-xs font-medium text-muted-foreground">Target Domain</label>
            <input id="clone-staging-target-domain"
              type="text"
              value={targetDomain}
              onChange={e => { setTypedTarget(e.target.value); setTargetAuto(e.target.value === ''); setResult(null); }}
              // The suggestion is a real value, not a placeholder: select it on
              // focus so typing replaces it instead of appending (#172).
              onFocus={e => { if (targetAuto) e.target.select(); }}
              disabled={cloning}
              placeholder="staging.example.com"
              className="w-full rounded-md border border-border bg-background px-3 py-2 text-sm text-foreground outline-none placeholder:text-muted-foreground focus:border-brand disabled:opacity-50"
            />
          </div>
        </div>

        {/* Info box */}
        <div className="mt-4 text-sm text-muted-foreground">
          <p className="mb-1 font-medium text-foreground">What happens</p>
          <ul className="list-disc pl-4 space-y-0.5">
            <li>Files are copied via rsync to the target directory</li>
            <li>Database is cloned (dump + import to new DB)</li>
            <li>WordPress wp-config.php is updated with new domain and DB credentials</li>
            <li>File permissions are fixed (www-data ownership)</li>
          </ul>
        </div>

        <div className="mt-4 flex items-center gap-3 flex-wrap">
          <button
            onClick={handleClone}
            disabled={
              cloning ||
              !sourceDomain ||
              !targetDomain ||
              sourceDomain === targetDomain ||
              domains.some(d => d.host === targetDomain)
            }
            className="flex items-center gap-2 rounded-md bg-primary px-3 py-2 text-sm font-medium text-primary-foreground hover:bg-primary-hover disabled:opacity-50"
          >
            {cloning ? (
              <>
                <Loader2 size={14} className="animate-spin" />
                Cloning...
              </>
            ) : (
              <>
                <CopyIcon size={16} />
                                Clone Site
              </>
            )}
          </button>
          {sourceDomain === targetDomain && sourceDomain && (
            <span className="text-xs text-red-400">Source and target cannot be the same</span>
          )}
          {/* Not for the clone just made: the refreshed list contains it, and
              the warning showed next to "Clone Complete" (#172). */}
          {targetDomain && sourceDomain !== targetDomain && domains.some(d => d.host === targetDomain) && result?.target_domain !== targetDomain && (
            <span className="text-xs text-red-400">
              {targetDomain} already exists in UWAS. Pick a different target hostname.
            </span>
          )}
        </div>
      </div>

      {/* Result */}
      {result && result.status === 'done' && (
        <div className="space-y-4 rounded-lg border border-border bg-card p-5">
          <h3 className="text-base font-semibold text-foreground">Clone Complete</h3>
          {result.error && (
            <div role="alert" className="rounded-md bg-amber-500/10 px-4 py-3 text-sm text-amber-400">
              {result.error}
            </div>
          )}

          <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
            {([
              ['Source', result.source_domain],
              ['Target', result.target_domain],
              ['Target Root', result.target_root],
              ...(result.target_db ? [['Target Database', result.target_db] as const] : []),
              ...(result.duration ? [['Duration', result.duration] as const] : []),
            ] as const).map(([label, value]) => (
              <div key={label} className="flex items-center justify-between rounded-md bg-background px-3 py-2">
                <div>
                  <span className="text-xs text-muted-foreground">{label}</span>
                  <p className="break-all font-mono text-sm text-foreground">{value}</p>
                </div>
                <button aria-label={`Copy ${label}`}
                  onClick={() => copy(String(value), String(label))}
                  className="ml-2 shrink-0 rounded-md p-2 text-muted-foreground hover:bg-accent hover:text-foreground"
                >
                  {copied === label ? <Check size={16} className="text-emerald-400" /> : <CopyIcon size={16} />}
                </button>
              </div>
            ))}
          </div>

          <p className="text-xs text-muted-foreground">
            <code className="font-mono text-foreground/70">{result.target_domain}</code> was added to Domains. Next steps: point its DNS at this server and check its SSL setting.
          </p>
        </div>
      )}

      {/* Operation log */}
      {result && result.output && (
        <div className="rounded-lg border border-border bg-card p-5">
          <h3 className="mb-3 text-base font-semibold text-foreground">Operation log</h3>
          <pre className="max-h-64 overflow-auto rounded bg-background p-4 font-mono text-xs text-muted-foreground whitespace-pre-wrap">
            {result.output}
          </pre>
        </div>
      )}

    </div>
  );
}
