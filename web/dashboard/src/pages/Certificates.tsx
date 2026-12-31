import { useState, useCallback, useEffect } from 'react';
import { Link as RouterLink } from 'react-router';
import {
  Lock, Shield, RefreshCw, CheckCircle, XCircle, Clock, AlertTriangle,
  Calendar, Eye, Upload, X,
} from 'lucide-react';
import { fetchCerts, renewCert, uploadCert, type CertInfo } from '@/lib/api';
import { usePolling } from '@/hooks/usePolling';
import { useLoadEffect } from '@/hooks/useLoadEffect';

function sslModeBadge(mode: string) {
  switch (mode) {
    case 'auto':
      return (
        <span className="rounded-full bg-accent px-2 py-0.5 text-xs font-medium text-card-foreground">
          Auto
        </span>
      );
    case 'manual':
      return (
        <span className="rounded-full bg-accent px-2 py-0.5 text-xs font-medium text-card-foreground">
          Manual
        </span>
      );
    default:
      return (
        <span className="rounded-full bg-accent px-2 py-0.5 text-xs font-medium text-muted-foreground">
          Off
        </span>
      );
  }
}

function statusBadge(status: string) {
  switch (status) {
    case 'active':
      return (
        <span className="flex items-center gap-1 rounded-full bg-emerald-500/15 px-2 py-0.5 text-xs font-medium text-emerald-400">
          <CheckCircle size={14} /> Active
        </span>
      );
    case 'pending':
      return (
        <span className="flex items-center gap-1 rounded-full bg-blue-500/15 px-2 py-0.5 text-xs font-medium text-blue-400">
          <Clock size={14} /> Pending
        </span>
      );
    case 'expiring':
      return (
        <span className="flex items-center gap-1 rounded-full bg-amber-500/15 px-2 py-0.5 text-xs font-medium text-amber-400">
          <AlertTriangle size={14} /> Expiring soon
        </span>
      );
    case 'expired':
      return (
        <span className="flex items-center gap-1 rounded-full bg-red-500/15 px-2 py-0.5 text-xs font-medium text-red-400">
          <XCircle size={14} /> Expired
        </span>
      );
    // A manual certificate whose files did not load (F73082).
    case 'error':
      return (
        <span className="flex items-center gap-1 rounded-full bg-red-500/15 px-2 py-0.5 text-xs font-medium text-red-400">
          <XCircle size={14} /> Load failed
        </span>
      );
    default:
      return (
        <span className="flex items-center gap-1 rounded-full bg-accent px-2 py-0.5 text-xs font-medium text-muted-foreground">
          None
        </span>
      );
  }
}

function expiryColor(days: number | undefined): string {
  if (days === undefined) return 'bg-muted-foreground/50';
  if (days > 30) return 'bg-muted-foreground';
  if (days >= 7) return 'bg-amber-500';
  return 'bg-red-500';
}

function expiryTextColor(days: number | undefined): string {
  if (days === undefined) return 'text-muted-foreground';
  if (days > 30) return 'text-foreground';
  if (days >= 7) return 'text-amber-400';
  return 'text-red-400';
}

function formatExpiry(expiry?: string): string {
  if (!expiry) return '--';
  try {
    return new Date(expiry).toLocaleDateString('en-US', {
      year: 'numeric',
      month: 'short',
      day: 'numeric',
    });
  } catch {
    return expiry;
  }
}

function canonicalDomain(host: string) {
  return host.trim().toLowerCase().replace(/\.$/, '').replace(/^www\./, '');
}

// The API reports days_left 0 for a host without a certificate (SSL off, or
// nothing issued yet); that is no number of days (#156, F73238).
function certDaysLeft(cert: CertInfo | undefined): number | undefined {
  return cert && cert.status !== 'none' && cert.ssl_mode !== 'off' && cert.expiry ? cert.days_left : undefined;
}

function certNeedsAttention(cert: CertInfo) {
  if (cert.ssl_mode === 'off') return false;
  if (cert.status !== 'active') return true;
  return cert.days_left !== undefined && cert.days_left <= 7;
}

type CertGroup = {
  domain: string;
  mainHost: string;
  canonicalHost: 'apex' | 'www';
  certs: CertInfo[];
};

function groupCerts(certs: CertInfo[]): CertGroup[] {
  const groups = new Map<string, CertGroup>();
  for (const cert of certs) {
    const domain = cert.domain || canonicalDomain(cert.host);
    const canonicalHost = cert.canonical_host === 'www' ? 'www' : 'apex';
    const mainHost = cert.main_host || (canonicalHost === 'www' ? `www.${domain}` : domain);
    const group = groups.get(domain) || { domain, mainHost, canonicalHost, certs: [] };
    group.certs.push(cert);
    group.mainHost = mainHost;
    group.canonicalHost = canonicalHost;
    groups.set(domain, group);
  }
  return Array.from(groups.values()).sort((a, b) =>
    // What needs attention comes first.
    Number(b.certs.some(certNeedsAttention)) - Number(a.certs.some(certNeedsAttention)) || a.domain.localeCompare(b.domain));
}

// The card status must agree with the hostname rows below it: an active
// certificate that merely expires within 7 days was summarised as "Pending"
// next to rows that all read Active (#178). Name the hostnames, too.
function groupSummary(group: CertGroup) {
  const actionable = group.certs.filter(certNeedsAttention);
  if (group.certs.every(c => c.ssl_mode === 'off')) return { status: 'none', label: 'SSL off' };
  const names = (cs: CertInfo[]) => cs.map(c => c.host).join(', ');
  const expired = actionable.filter(c => c.status === 'expired');
  if (expired.length > 0) return { status: 'expired', label: `Expired: ${names(expired)}` };
  const failed = actionable.filter(c => c.status === 'error');
  if (failed.length > 0) return { status: 'error', label: `Certificate files not loaded: ${names(failed)}` };
  const notActive = actionable.filter(c => c.status !== 'active');
  if (notActive.length > 0) return { status: 'pending', label: `Not issued yet: ${names(notActive)}` };
  if (actionable.length > 0) return { status: 'expiring', label: `Expires within 7 days: ${names(actionable)}` };
  return { status: 'active', label: 'Apex + www healthy' };
}

function CertGroupCard({
  group,
  onViewDetails,
  onRenew,
  renewingHost,
}: {
  group: CertGroup;
  onViewDetails: (host: string) => void;
  onRenew: (host: string) => void;
  renewingHost: string | null;
}) {
  const summary = groupSummary(group);
  const primary = group.certs.find(c => c.host === group.mainHost) || group.certs[0];
  const daysLeft = certDaysLeft(primary);
  const progressPercent = daysLeft !== undefined
    ? Math.min(100, Math.max(0, (daysLeft / 90) * 100))
    : 0;

  return (
    <div className="flex flex-col rounded-lg border border-border bg-card p-5">
      <div className="mb-3 flex items-start justify-between gap-2">
        <div className="flex min-w-0 items-center gap-2">
          <Lock size={16} className="shrink-0 text-muted-foreground" />
          <div className="min-w-0">
            <h2 className="truncate text-base font-semibold text-foreground">{group.domain}</h2>
            <p className="mt-0.5 text-xs text-muted-foreground">
              Main: <span className="font-mono">{group.mainHost}</span>
            </p>
          </div>
        </div>
        <span className="shrink-0">{statusBadge(summary.status)}</span>
      </div>

      <div className="mb-4 space-y-2.5">
        <div className="flex items-start justify-between gap-3 text-xs">
          <span className="text-muted-foreground">Summary</span>
          <span className={`min-w-0 break-words text-right ${group.certs.some(certNeedsAttention) ? 'text-amber-400' : 'text-card-foreground'}`}>
            {summary.label}
          </span>
        </div>
        <div className="flex items-center justify-between text-xs">
          <span className="text-muted-foreground">Primary Expires</span>
          <span className={expiryTextColor(daysLeft)}>
            {formatExpiry(primary?.expiry)}
          </span>
        </div>
        {daysLeft !== undefined && (
          <div>
            <div className="mb-1 flex items-center justify-between text-xs">
              <span className="text-muted-foreground">Days Remaining</span>
              <span className={`font-medium ${expiryTextColor(daysLeft)}`}>
                {daysLeft}d
              </span>
            </div>
            <div className="h-1.5 w-full overflow-hidden rounded-full bg-accent">
              <div
                className={`h-full rounded-full transition-all ${expiryColor(daysLeft)}`}
                style={{ width: `${progressPercent}%` }}
              />
            </div>
          </div>
        )}
        <div className="space-y-1.5 pt-1">
          {group.certs.map(cert => {
            const attention = certNeedsAttention(cert);
            const renewing = renewingHost === cert.host;
            return (
              <div key={cert.host} className={`flex items-center gap-2 rounded-md border px-2 py-1.5 text-xs ${attention ? 'border-amber-500/30 bg-amber-500/5' : 'border-border/60 bg-background/50'}`}>
                <span className="min-w-0 flex-1 truncate font-mono text-card-foreground">{cert.host}</span>
                {cert.status === 'active'
                  ? <span className="shrink-0 text-muted-foreground" title="Active" aria-label="Active" role="img"><CheckCircle size={14} /></span>
                  : statusBadge(cert.status)}
                {cert.ssl_mode === 'auto' && attention && (
                  <button
                    onClick={() => onRenew(cert.host)}
                    disabled={renewing}
                    className="flex shrink-0 items-center gap-1 rounded-md px-2.5 py-1.5 text-xs font-medium text-brand hover:bg-brand/15 disabled:opacity-50"
                  >
                    <RefreshCw size={14} className={renewing ? 'animate-spin' : ''} />
                    Force Renew
                  </button>
                )}
              </div>
            );
          })}
        </div>
      </div>

      <div className="mt-auto flex flex-wrap gap-2 border-t border-border pt-3">
        <button
          onClick={() => onViewDetails(primary?.host || group.domain)}
          className="flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent"
        >
          <Eye size={14} /> View Details
        </button>
        {primary?.ssl_mode === 'auto' && (
          <button
            onClick={() => onRenew(primary.host)}
            disabled={renewingHost === primary.host}
            className="flex items-center gap-2 rounded-md px-3 py-2 text-sm text-brand hover:bg-brand/15 disabled:opacity-50"
          >
            <RefreshCw size={14} className={renewingHost === primary.host ? 'animate-spin' : ''} />
            {renewingHost === primary.host ? 'Renewing...' : 'Renew Primary'}
          </button>
        )}
      </div>
    </div>
  );
}

export default function Certificates() {
  const [certs, setCerts] = useState<CertInfo[]>([]);
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(true);
  const [detailHost, setDetailHost] = useState<string | null>(null);
  const [renewingHost, setRenewingHost] = useState<string | null>(null);
  const [renewStatus, setRenewStatus] = useState<{ ok: boolean; message: string } | null>(null);

  const handleRenew = async (host: string) => {
    setRenewingHost(host);
    setRenewStatus(null);
    try {
      await renewCert(host);
      setRenewStatus({ ok: true, message: `Certificate for ${host} renewed` });
      load();
    } catch (e) {
      setRenewStatus({ ok: false, message: `Renewal failed: ${(e as Error).message}` });
    } finally {
      setRenewingHost(null);
    }
  };

  // Upload cert state
  const [uploadHost, setUploadHost] = useState('');
  const [uploadCertPEM, setUploadCertPEM] = useState('');
  const [uploadKeyPEM, setUploadKeyPEM] = useState('');
  const [uploadChain, setUploadChain] = useState('');
  const [uploading, setUploading] = useState(false);

  const handleUploadCert = async () => {
    if (!uploadHost || !uploadCertPEM || !uploadKeyPEM) return;
    setUploading(true);
    try {
      await uploadCert(uploadHost, uploadCertPEM, uploadKeyPEM, uploadChain || undefined);
      setRenewStatus({ ok: true, message: `Certificate uploaded for ${uploadHost}` });
      setUploadHost('');
      setUploadCertPEM('');
      setUploadKeyPEM('');
      setUploadChain('');
      await load();
    } catch (e) { setRenewStatus({ ok: false, message: (e as Error).message }); }
    finally { setUploading(false); }
  };

  const load = useCallback(async () => {
    try {
      const result = await fetchCerts();
      setCerts(result ?? []);
      setError('');
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setLoading(false);
    }
  }, []);

  useLoadEffect(load);

  // Auto-refresh while any cert is pending (ACME issuance in progress).
  // Visibility-aware so the page doesn't keep poking the cert manager when
  // the tab is in the background.
  const hasPending = certs.some(c => c.status === 'pending');
  usePolling(load, hasPending ? 5000 : null);

  useEffect(() => {
    if (!detailHost) return;
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') setDetailHost(null); };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [detailHost]);

  const detailCert = detailHost ? certs.find((c) => c.host === detailHost) : null;
  const certGroups = groupCerts(certs);

  // Upcoming renewals: certs with days_left, sorted ascending
  const upcomingRenewals = certs
    .filter((c) => c.days_left !== undefined && c.status === 'active')
    .sort((a, b) => (a.days_left ?? 0) - (b.days_left ?? 0));

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-foreground">Certificates</h1>
          <p className="text-sm text-muted-foreground">
            SSL/TLS certificate management ({certGroups.length} domains, {certs.length} hostnames)
          </p>
        </div>
        <div className="flex flex-wrap gap-2">
          <button aria-expanded={!!uploadHost} onClick={() => setUploadHost(uploadHost ? '' : '_new')}
            className="flex items-center gap-2 rounded-md bg-primary px-3 py-2 text-sm font-medium text-primary-foreground hover:bg-primary-hover">
            <Upload size={14} /> Upload Certificate
          </button>
          <button onClick={load}
            className="flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent">
            <RefreshCw size={14} /> Refresh
          </button>
        </div>
      </div>

      {/* Upload certificate form */}
      {uploadHost && (
        <div className="space-y-4 rounded-lg border border-border bg-card p-5">
          <h2 className="flex items-center gap-2 text-base font-semibold text-foreground"><Upload size={16} className="text-muted-foreground" /> Upload SSL Certificate</h2>
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div>
              <label htmlFor="cert-host" className="mb-1 block text-xs font-medium text-muted-foreground">Domain</label>
              <select id="cert-host" value={uploadHost === '_new' ? '' : uploadHost} onChange={e => setUploadHost(e.target.value)}
                className="w-full rounded-md border border-border bg-background px-3 py-2 text-sm text-foreground outline-none">
                <option value="">Select domain...</option>
                {certs.map(c => <option key={c.host} value={c.host}>{c.host}</option>)}
              </select>
            </div>
          </div>
          <div>
            <label htmlFor="cert-pem" className="mb-1 block text-xs font-medium text-muted-foreground">Certificate (PEM)</label>
            <textarea id="cert-pem" value={uploadCertPEM} onChange={e => setUploadCertPEM(e.target.value)} rows={4}
              placeholder="-----BEGIN CERTIFICATE-----&#10;...&#10;-----END CERTIFICATE-----"
              className="w-full rounded-md border border-border bg-background px-3 py-2 text-xs font-mono text-foreground outline-none" />
          </div>
          <div>
            <label htmlFor="cert-key" className="mb-1 block text-xs font-medium text-muted-foreground">Private Key (PEM)</label>
            <textarea id="cert-key" value={uploadKeyPEM} onChange={e => setUploadKeyPEM(e.target.value)} rows={4}
              placeholder="-----BEGIN PRIVATE KEY-----&#10;...&#10;-----END PRIVATE KEY-----"
              className="w-full rounded-md border border-border bg-background px-3 py-2 text-xs font-mono text-foreground outline-none" />
          </div>
          <div>
            <label htmlFor="cert-chain" className="mb-1 block text-xs font-medium text-muted-foreground">Chain (optional)</label>
            <textarea id="cert-chain" value={uploadChain} onChange={e => setUploadChain(e.target.value)} rows={2}
              placeholder="Intermediate CA certificate (optional)"
              className="w-full rounded-md border border-border bg-background px-3 py-2 text-xs font-mono text-foreground outline-none" />
          </div>
          <div className="flex gap-2">
            <button onClick={handleUploadCert} disabled={uploading || !uploadHost || uploadHost === '_new' || !uploadCertPEM || !uploadKeyPEM}
              className="flex items-center gap-1.5 rounded-md bg-primary px-4 py-2 text-sm font-medium text-primary-foreground hover:bg-primary-hover disabled:opacity-50">
              {uploading ? <RefreshCw size={14} className="animate-spin" /> : <Upload size={14} />} Upload
            </button>
            <button onClick={() => setUploadHost('')} className="rounded-md px-3 py-2 text-sm text-muted-foreground hover:bg-accent hover:text-foreground">Cancel</button>
          </div>
        </div>
      )}

      {error && (
        <div className="rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">{error}</div>
      )}

      {renewStatus && (
        <div className={`rounded-md px-4 py-3 text-sm ${renewStatus.ok ? 'bg-emerald-500/10 text-emerald-400' : 'bg-red-500/10 text-red-400'}`}>
          {renewStatus.message}
        </div>
      )}

      {loading ? (
        <div className="flex items-center justify-center py-16 text-sm text-muted-foreground">
          Loading certificates...
        </div>
      ) : (
        <>
          {/* Certificate cards grid */}
          <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
            {certGroups.map((group) => (
              <CertGroupCard
                key={group.domain}
                group={group}
                onViewDetails={(host) => setDetailHost(detailHost === host ? null : host)}
                onRenew={handleRenew}
                renewingHost={renewingHost}
              />
            ))}
            {certGroups.length === 0 && !error && (
              <div className="col-span-full rounded-lg border border-dashed border-border bg-card p-10 text-center">
                <Lock size={32} className="mx-auto mb-3 text-muted-foreground opacity-40" />
                <p className="text-sm font-medium text-card-foreground">No certificates configured</p>
                <p className="mt-1 text-xs text-muted-foreground">
                  Add a domain with <code className="rounded bg-accent px-1.5 py-0.5 font-mono text-xs text-foreground">ssl: auto</code> on the{' '}
                  <RouterLink to="/domains" className="text-brand underline">Domains page</RouterLink>{' '}
                  to issue a free Let's Encrypt certificate, or click <strong>Upload Certificate</strong> above to install one manually.
                </p>
              </div>
            )}
          </div>

          {/* Detail panel */}
          {detailCert && (
            <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4" onClick={() => setDetailHost(null)}>
            <div role="dialog" aria-modal="true" aria-label={`Certificate details for ${detailCert.host}`}
              onClick={e => e.stopPropagation()}
              className="max-h-full w-full max-w-lg overflow-y-auto rounded-xl border border-border bg-card p-6 shadow-2xl">
              <div className="mb-4 flex items-start justify-between gap-3">
                <h2 className="flex min-w-0 items-center gap-2 break-all text-base font-semibold text-foreground">
                  <Shield size={16} className="shrink-0 text-muted-foreground" /> {detailCert.host}
                </h2>
                <button
                  onClick={() => setDetailHost(null)}
                  aria-label="Close"
                  autoFocus
                  className="rounded-md p-1 text-muted-foreground hover:bg-accent hover:text-foreground"
                >
                  <X size={16} />
                </button>
              </div>
              <div className="grid grid-cols-2 gap-4 text-sm">
                <div>
                  <span className="text-xs text-muted-foreground">SSL Mode</span>
                  <p className="mt-1">{sslModeBadge(detailCert.ssl_mode)}</p>
                </div>
                <div>
                  <span className="text-xs text-muted-foreground">Status</span>
                  <div className="mt-1 flex">{statusBadge(detailCert.status)}</div>
                </div>
                <div>
                  <span className="text-xs text-muted-foreground">Issuer</span>
                  <p className="text-foreground">{detailCert.issuer || '--'}</p>
                </div>
                <div>
                  <span className="text-xs text-muted-foreground">Expiry Date</span>
                  <p className="text-foreground">{formatExpiry(detailCert.expiry)}</p>
                </div>
                <div>
                  <span className="text-xs text-muted-foreground">Days Remaining</span>
                  <p className={`font-medium ${expiryTextColor(certDaysLeft(detailCert))}`}>
                    {certDaysLeft(detailCert) !== undefined
                      ? `${certDaysLeft(detailCert)} days`
                      : '--'}
                  </p>
                </div>
              </div>
            </div>
            </div>
          )}

          {/* Upcoming renewals timeline */}
          {upcomingRenewals.length > 0 && (
            <div className="rounded-lg border border-border bg-card p-5">
              <h2 className="mb-4 flex items-center gap-2 text-base font-semibold text-foreground">
                <Calendar size={16} className="text-muted-foreground" /> Upcoming Renewals
              </h2>
              <div className="space-y-3">
                {upcomingRenewals.map((cert) => (
                  <div
                    key={cert.host}
                    className="flex items-center gap-4 rounded-md bg-background/50 px-4 py-3"
                  >
                    <div
                      className={`h-3 w-3 shrink-0 rounded-full ${expiryColor(cert.days_left)}`}
                    />
                    <div className="min-w-0 flex-1 truncate">
                      <span className="font-mono text-sm text-foreground">{cert.host}</span>
                    </div>
                    <div className="text-right">
                      <span className={`text-sm font-medium ${expiryTextColor(cert.days_left)}`}>
                        {cert.days_left}d remaining
                      </span>
                      <p className="text-xs text-muted-foreground">{formatExpiry(cert.expiry)}</p>
                    </div>
                    <div className="hidden w-24 sm:block">
                      <div className="h-1.5 w-full overflow-hidden rounded-full bg-accent">
                        <div
                          className={`h-full rounded-full ${expiryColor(cert.days_left)}`}
                          style={{
                            width: `${Math.min(100, Math.max(0, ((cert.days_left ?? 0) / 90) * 100))}%`,
                          }}
                        />
                      </div>
                    </div>
                  </div>
                ))}
              </div>
            </div>
          )}
        </>
      )}
    </div>
  );
}
