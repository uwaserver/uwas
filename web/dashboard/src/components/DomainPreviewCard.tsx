import { useCallback, useEffect, useState } from 'react';
import { Eye, Copy, Check, Trash2, ExternalLink } from 'lucide-react';
import { fetchPreviewLinks, createPreviewLink, revokePreviewLink, type PreviewLink } from '@/lib/api';

const LIFETIMES = [
  { hours: 1, label: '1 hour' },
  { hours: 24, label: '24 hours' },
  { hours: 72, label: '3 days' },
  { hours: 168, label: '7 days' },
];

/**
 * Website preview (#124): opens the domain's site on a temporary hostname
 * before its DNS points at this server.
 */
export default function DomainPreviewCard({ host }: { host: string }) {
  const [links, setLinks] = useState<PreviewLink[]>([]);
  const [hours, setHours] = useState(24);
  const [baseDomain, setBaseDomain] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [copied, setCopied] = useState('');

  const load = useCallback(() => {
    fetchPreviewLinks(host).then(setLinks).catch(e => setError(e instanceof Error ? e.message : String(e)));
  }, [host]);
  useEffect(load, [load]);

  const create = async () => {
    setBusy(true);
    setError('');
    try {
      await createPreviewLink(host, hours, baseDomain.trim());
      load();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const revoke = async (token: string) => {
    setError('');
    try {
      await revokePreviewLink(host, token);
      load();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  const copy = (link: PreviewLink) => {
    navigator.clipboard?.writeText(link.url).then(() => {
      setCopied(link.token);
      setTimeout(() => setCopied(''), 1500);
    }).catch(() => {});
  };

  return (
    <div className="rounded-lg border border-border bg-background p-4">
      <div className="mb-2 flex items-center gap-2">
        <span className="text-muted-foreground"><Eye size={16} /></span>
        <h4 className="text-sm font-semibold text-card-foreground">Website Preview</h4>
      </div>
      <p className="mb-3 text-xs text-muted-foreground">
        Open this site, including its admin area, on a temporary address before the domain's DNS points here.
        Anyone with the link can open it until it expires. Links are plain HTTP (there is no certificate for the
        temporary name), so passwords typed there are not encrypted in transit.
      </p>
      <div className="flex flex-wrap items-center gap-2">
        <select
          aria-label="Preview link lifetime"
          value={hours}
          onChange={e => setHours(Number(e.target.value))}
          className="rounded-md border border-border bg-card px-2 py-1.5 text-xs text-card-foreground"
        >
          {LIFETIMES.map(l => <option key={l.hours} value={l.hours}>{l.label}</option>)}
        </select>
        <input
          aria-label="Preview base domain"
          value={baseDomain}
          onChange={e => setBaseDomain(e.target.value)}
          placeholder="Base domain (optional, default sslip.io)"
          className="min-w-[16rem] flex-1 rounded-md border border-border bg-card px-2 py-1.5 text-xs text-card-foreground"
        />
        <button
          onClick={create}
          disabled={busy}
          className="rounded-md bg-blue-600 px-3 py-1.5 text-xs font-medium text-white transition hover:bg-blue-700 disabled:opacity-50"
        >
          {busy ? 'Creating…' : 'Create preview link'}
        </button>
      </div>
      {error && <p role="alert" className="mt-2 text-xs text-red-400">{error}</p>}
      {links.length > 0 && (
        <ul className="mt-3 space-y-2">
          {links.map(link => (
            <li key={link.token} className="flex flex-wrap items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-xs">
              <a href={link.url} target="_blank" rel="noopener noreferrer"
                className="flex min-w-0 items-center gap-1 font-mono text-blue-400 hover:underline">
                <span className="truncate">{link.url}</span><ExternalLink size={12} className="shrink-0" />
              </a>
              <span className="text-muted-foreground">expires {new Date(link.expires).toLocaleString()}</span>
              <span className="ml-auto flex items-center gap-1">
                <button onClick={() => copy(link)} title="Copy link"
                  className="rounded p-1 text-muted-foreground transition hover:bg-accent hover:text-card-foreground">
                  {copied === link.token ? <Check size={14} /> : <Copy size={14} />}
                </button>
                <button onClick={() => revoke(link.token)} title="Revoke link"
                  className="rounded p-1 text-muted-foreground transition hover:bg-red-500/10 hover:text-red-400">
                  <Trash2 size={14} />
                </button>
              </span>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
