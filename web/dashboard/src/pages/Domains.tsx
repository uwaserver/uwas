import { useState, useEffect, useCallback, useRef, type FormEvent, type ReactNode } from 'react';
import { HealthStatus } from '@/components/HealthStatus';
import { healthTitle, healthWord } from '@/lib/health';
import { Link as RouterLink } from 'react-router';
import PinModal from '@/components/PinModal';
import DomainPreviewCard from '@/components/DomainPreviewCard';
import { setPinCode, clearPinCode, bulkImportDomains } from '@/lib/api';
import {
  X, Plus, Trash2, CheckCircle, XCircle, ChevronDown, ChevronRight,
  Shield, Lock, Database, Server, ArrowRight, FileCode, Zap, RefreshCw,
  AlertTriangle, Layers, Settings, Link, Pencil, ExternalLink, Box, Code, Upload, Cloud,
  Archive,
} from 'lucide-react';
import {
  fetchDomains, addDomain, updateDomain, deleteDomain, fetchDomainDetail, fetchCerts, purgeCacheForHost,
  fetchPHP, fetchServerIPs, fetchDomainHealth, fetchApps,
  type DomainData, type DomainDetail, type CertInfo, type PHPInstall, type ServerIPInfo, type DomainHealth,
  type AppInstance,
} from '@/lib/api';
import { usePolling } from '@/hooks/usePolling';
import { useConfirm } from '@/components/useConfirm';

/* ------------------------------------------------------------------ */
/*  Types                                                              */
/* ------------------------------------------------------------------ */

interface DomainFormState {
  host: string;
  ip: string;
  type: string;
  root: string;
  ssl: string;
  forceSSL: boolean;
  cacheEnabled: boolean;
  cacheTTL: string;
  compressionEnabled: boolean;
  compressionMinSize: string;
  compressionAlgorithms: string;
  compressionTypes: string;
  phpFpmAddress: string;
  phpIndexFiles: string;
  // Per-domain upload limit ("64M") and PHP timeout ("5m"); blank = default.
  phpMaxUpload: string;
  phpTimeout: string;
  proxyUpstreams: string;
  proxyAlgorithm: string;
  proxyWebSocket: boolean;
  redirectTarget: string;
  redirectCode: string;
  canonicalHost: 'apex' | 'www';
  // App fields removed from create UI in v0.5.8 — Apps page owns app
  // lifecycle now. The interface stays narrow on purpose so a future
  // accidental "set form.appPort" stops compiling.
  blockedPaths: string;
  wafEnabled: boolean;
  cloudflareOnly: boolean;
  htaccessEnabled: boolean;
}

type TemplateName = 'wordpress' | 'laravel' | 'nodejs' | 'python' | 'static' | 'proxy' | 'custom' | null;

/* ------------------------------------------------------------------ */
/*  Constants                                                          */
/* ------------------------------------------------------------------ */

// type=app and type=redirect are intentionally omitted from the generic
// create UI. App lifecycle lives on Apps; redirects have their own Add
// Redirect flow so they never inherit site-only controls.
// (deploy / start / stop / logs / port allocation) is managed on the Apps
// page now; Domains only routes. To expose a running app on a hostname,
// add a type=proxy domain pointing to the app's apps://<name> endpoint
// (the Reverse Proxy template offers a dropdown of registered apps).
const domainTypes = ['static', 'php', 'proxy'] as const;
const editRedirectDomainTypes = ['redirect'] as const;
const sslModes = ['auto', 'manual', 'off'] as const;
// proxyAlgorithms and redirectCodes are now rendered as visual cards inline

const emptyForm: DomainFormState = {
  host: '',
  ip: '',
  type: 'static',
  root: '',
  ssl: 'auto',
  forceSSL: false,
  cacheEnabled: false,
  cacheTTL: '3600',
  // Compression is on unless the operator turns it off, so the form starts
  // checked and an untouched form sends no compression block at all.
  compressionEnabled: true,
  compressionMinSize: '1024',
  compressionAlgorithms: '',
  compressionTypes: '',
  phpFpmAddress: '',
  phpMaxUpload: '',
  phpTimeout: '',
  phpIndexFiles: 'index.php,index.html',
  proxyUpstreams: '',
  proxyAlgorithm: 'round-robin',
  proxyWebSocket: false,
  redirectTarget: '',
  redirectCode: '301',
  canonicalHost: 'apex',
  blockedPaths: '',
  wafEnabled: false,
  cloudflareOnly: false,
  htaccessEnabled: false,
};

function normalizeAlias(value: string) {
  return value.trim().toLowerCase().replace(/\.$/, '');
}

function stripLeadingWWW(value: string) {
  return value.replace(/^www\./i, '');
}

function appPortOptions(app: AppInstance): number[] {
  const seen = new Set<number>();
  const out: number[] = [];
  for (const port of [app.port, ...(app.ports ?? [])]) {
    if (!port || seen.has(port)) continue;
    seen.add(port);
    out.push(port);
  }
  return out;
}

interface TemplateConfig {
  label: string;
  description: string;
  icon: ReactNode;
  color: string;
  form: Partial<DomainFormState>;
}

const templates: Record<string, TemplateConfig> = {
  wordpress: {
    label: 'WordPress',
    description: 'PHP site with WAF, cache bypass for wp-admin, blocked paths',
    icon: <FileCode size={20} />,
    color: 'text-purple-400 bg-purple-500/15 border-purple-500/30',
    form: {
      type: 'php',
      ssl: 'auto',
      root: '/var/www/html',
      htaccessEnabled: true,
      cacheEnabled: true,
      cacheTTL: '3600',
      phpFpmAddress: '127.0.0.1:9000',
      phpIndexFiles: 'index.php,index.html',
      wafEnabled: true,
      blockedPaths: 'wp-config.php,xmlrpc.php,.env,.git',
    },
  },
  static: {
    label: 'Static Site',
    description: 'Static files with compression and caching',
    icon: <Layers size={20} />,
    color: 'text-blue-400 bg-blue-500/15 border-blue-500/30',
    form: {
      type: 'static',
      ssl: 'auto',
      root: '/var/www/html',
      cacheEnabled: true,
      cacheTTL: '86400',
    },
  },
  proxy: {
    label: 'Reverse Proxy',
    description: 'Forward traffic to an upstream backend',
    icon: <Server size={20} />,
    color: 'text-orange-400 bg-orange-500/15 border-orange-500/30',
    form: {
      type: 'proxy',
      ssl: 'auto',
      proxyUpstreams: 'http://localhost:3000',
      proxyAlgorithm: 'round-robin',
    },
  },
  laravel: {
    label: 'Laravel',
    description: 'PHP with public/ root, .env blocked, OPcache',
    icon: <Code size={20} />,
    color: 'text-red-400 bg-red-500/15 border-red-500/30',
    form: {
      type: 'php',
      ssl: 'auto',
      root: '/var/www/html/public',
      htaccessEnabled: true,
      cacheEnabled: true,
      cacheTTL: '3600',
      phpFpmAddress: '127.0.0.1:9000',
      phpIndexFiles: 'index.php',
      phpMaxUpload: '64M',
      phpTimeout: '5m',
      wafEnabled: true,
      blockedPaths: '.env,.git,composer.json,composer.lock,storage/logs',
    },
  },
  // Node.js / Python app templates were removed in v0.5.8. Apps are now
  // managed independently on the Apps page (deploy → start → port assigned)
  // and a separate Reverse Proxy domain points the public hostname at
  // the app's local endpoint. Decoupling these two concerns eliminated the
  // class of bugs where a domain edit silently corrupted the running
  // app's port/command/env.
  proxy_app: {
    label: 'Reverse Proxy to App',
    description: 'Forward to a managed app you deployed via the Apps page',
    icon: <Box size={20} />,
    color: 'text-green-400 bg-green-500/15 border-green-500/30',
    form: {
      type: 'proxy',
      ssl: 'auto',
      proxyUpstreams: '',
      proxyAlgorithm: 'round-robin',
      // Managed apps (Uptime Kuma, n8n, Socket.IO...) usually need upgrades.
      proxyWebSocket: true,
    },
  },
};

const createTemplates = Object.entries(templates) as [string, TemplateConfig][];

/* ------------------------------------------------------------------ */
/*  Badge helpers                                                      */
/* ------------------------------------------------------------------ */

const typeBadgeStyles: Record<string, string> = {
  static: 'bg-blue-500/15 text-blue-400',
  php: 'bg-purple-500/15 text-purple-400',
  proxy: 'bg-orange-500/15 text-orange-400',
  app: 'bg-green-500/15 text-green-400',
  redirect: 'bg-slate-500/15 text-muted-foreground',
};

function TypeBadge({ type }: { type: string }) {
  return (
    <span className={`rounded-full px-2.5 py-0.5 text-xs font-medium ${typeBadgeStyles[type] ?? 'bg-slate-500/15 text-muted-foreground'}`}>
      {type}
    </span>
  );
}

const sslBadgeStyles: Record<string, string> = {
  auto: 'bg-emerald-500/15 text-emerald-400',
  manual: 'bg-amber-500/15 text-amber-400',
  // Neutral, as on the Certificates page: "off" is a choice, not an error (#156).
  off: 'bg-slate-500/15 text-muted-foreground',
};

function SslBadge({ ssl }: { ssl: string }) {
  return (
    <span className={`rounded-full px-2.5 py-0.5 text-xs font-medium ${sslBadgeStyles[ssl] ?? 'bg-slate-500/15 text-muted-foreground'}`}>
      {ssl}
    </span>
  );
}

/* ------------------------------------------------------------------ */
/*  Small reusable components                                          */
/* ------------------------------------------------------------------ */

function InfoCard({ icon, title, children }: { icon: ReactNode; title: string; children: ReactNode }) {
  return (
    <div className="rounded-lg border border-border bg-background p-4">
      <div className="mb-3 flex items-center gap-2">
        <span className="text-muted-foreground">{icon}</span>
        <h4 className="text-sm font-semibold text-card-foreground">{title}</h4>
      </div>
      <div className="space-y-2 text-sm">{children}</div>
    </div>
  );
}

/** config.Duration marshals to JSON as a Go duration string ("30s", "1m30s") or 0. */
function formatDurationValue(v: string | number | undefined): string {
  if (typeof v === 'number') return v > 0 ? `${v}s` : '--';
  if (!v) return '--';
  if (/^\d+(\.\d+)?$/.test(v)) return Number(v) > 0 ? `${v}s` : '--';
  return /^0+(\.0+)?[a-z]*$/i.test(v) ? '--' : v;
}

/** A stored max_upload (bytes) as an editable value such as "64M". */
function formatUploadInput(n: number | undefined): string {
  if (!n || n <= 0) return '';
  for (const [size, unit] of [[1024 ** 3, 'G'], [1024 ** 2, 'M'], [1024, 'K']] as [number, string][]) {
    if (n % size === 0) return `${n / size}${unit}`;
  }
  return String(n);
}

/** A stored php.timeout ("5m0s", seconds, or 0) as an editable value such as "5m". */
function formatTimeoutInput(v: string | number | undefined): string {
  if (typeof v === 'number') return v > 0 ? `${v}s` : '';
  if (!v || /^0+(\.0+)?[a-z]*$/i.test(v)) return '';
  if (/^\d+(\.\d+)?$/.test(v)) return `${v}s`;
  return v.replace(/(\d)m0s$/, '$1m').replace(/(\d)h0m$/, '$1h');
}

/** config.ByteSize marshals to JSON as a byte count. */
function formatByteSize(n: number | undefined): string {
  if (!n || n <= 0) return '--';
  const units: [number, string][] = [[1024 ** 3, 'GB'], [1024 ** 2, 'MB'], [1024, 'KB']];
  for (const [size, unit] of units) {
    if (n >= size) return `${Number((n / size).toFixed(1))} ${unit}`;
  }
  return `${n} B`;
}

function DetailRow({ label, value }: { label: string; value: ReactNode }) {
  return (
    <div className="flex items-start justify-between gap-4">
      <span className="shrink-0 text-xs font-medium uppercase text-muted-foreground">{label}</span>
      <span className="text-right text-xs text-foreground">{value}</span>
    </div>
  );
}

function FormField({ label, htmlFor, children }: { label: string; htmlFor: string; children: ReactNode }) {
  return (
    <div>
      <label htmlFor={htmlFor} className="mb-1.5 block text-sm font-medium text-card-foreground">{label}</label>
      {children}
    </div>
  );
}

const inputCls = 'w-full rounded-md border border-border bg-card px-3 py-2.5 text-sm text-foreground placeholder:text-muted-foreground outline-none transition focus:border-blue-500 focus:ring-1 focus:ring-blue-500';
const selectCls = inputCls;

/* ------------------------------------------------------------------ */
/*  Main component                                                     */
/* ------------------------------------------------------------------ */

export default function Domains() {
  const { promptText } = useConfirm();
  /* list state */
  const [domains, setDomains] = useState<DomainData[]>([]);
  const [loading, setLoading] = useState(true);
  const [status, setStatus] = useState<{ ok: boolean; message: string } | null>(null);

  /* expanded row state */
  const [expandedHost, setExpandedHost] = useState<string | null>(null);
  const [detail, setDetail] = useState<DomainDetail | null>(null);
  const [detailLoading, setDetailLoading] = useState(false);
  // The row whose details are wanted: a late answer for another one must not
  // show here, the panel's actions use the host in the details (F73055).
  const expandSeq = useRef(0);
  const [certMap, setCertMap] = useState<Record<string, CertInfo>>({});

  /* delete confirmation */
  const [confirmDelete, setConfirmDelete] = useState<string | null>(null);

  /* add/edit form state */
  const [showAdd, setShowAdd] = useState(false);
  const [domainSearch, setDomainSearch] = useState('');

  const filteredDomains = domainSearch
    ? domains.filter(d => d.host.toLowerCase().includes(domainSearch.toLowerCase()) || d.type.includes(domainSearch.toLowerCase()))
    : domains;
  const [selectedTemplate, setSelectedTemplate] = useState<TemplateName>(null);
  const [form, setForm] = useState<DomainFormState>({ ...emptyForm });
  const [submitting, setSubmitting] = useState(false);
  const [editingHost, setEditingHost] = useState<string | null>(null);
  // Saved security block captured by startEdit and re-sent on update: the
  // server replaces the whole security block on any patch that carries one
  // (config.MergeDomain), so sending only the three form-managed fields
  // would wipe rate limiting, IP black/whitelist, hotlink protection, and
  // geo rules configured elsewhere (Security page / YAML).
  const editSecurityRef = useRef<DomainDetail['security']>(undefined);
  // Saved cache block captured by startEdit and re-sent on update: besides
  // the two form-managed fields, DomainCache carries rules/tags/esi, and the
  // server replaces the whole block when the patch carries a `cache` key
  // (config.MergeDomain) — a {enabled, ttl}-only block would drop them.
  const editCacheRef = useRef<DomainDetail['cache']>(undefined);
  // Whether the domain being edited has a saved compression block. An untouched
  // add form sends none (the server reads that as "on, built-in defaults"), but
  // on edit a saved block can only be reset to the defaults by sending one, so
  // its presence has to force the block into the payload.
  const editCompressionRef = useRef(false);
  // Saved proxy and redirect blocks, for the same reason: the server replaces
  // the whole proxy block when a patch carries proxy.upstreams and the whole
  // redirect block when it carries redirect.target (config.MergeDomain). The
  // form manages only the upstream addresses + algorithm and target + status,
  // so a block built from those alone reset health checks, sticky sessions,
  // circuit breaker, websocket/gRPC, timeouts, retries, canary and every
  // upstream weight, and dropped preserve_path.
  const editProxyRef = useRef<DomainDetail['proxy']>(undefined);
  const editRedirectRef = useRef<DomainDetail['redirect']>(undefined);
  const editIPRef = useRef('');
  const [showRedirect, setShowRedirect] = useState(false);
  const [redirectForm, setRedirectForm] = useState({ baseHost: '', targetHost: '', code: '301' });

  /* PHP installs for FPM dropdown */
  const [phpInstalls, setPhpInstalls] = useState<PHPInstall[]>([]);
  const [phpCustomInput, setPhpCustomInput] = useState(false);

  /* purge state */
  const [purgingHost, setPurgingHost] = useState<string | null>(null);
  const [forceUpdatingHost, setForceUpdatingHost] = useState<string | null>(null);

  /* last domain-list request failure; an empty list must not look like "no domains" */
  const [loadError, setLoadError] = useState('');

  /* server IPs for IP dropdown */
  const [serverIPs, setServerIPs] = useState<ServerIPInfo[]>([]);

  /* domain health status */
  const [healthMap, setHealthMap] = useState<Record<string, DomainHealth>>({});

  /* running apps (for the Reverse Proxy upstream picker) */
  const [apps, setApps] = useState<AppInstance[]>([]);

  /* -------- data loading -------- */

  const loadDomains = useCallback(() => {
    fetchDomains()
      .then(d => { setDomains(d ?? []); setLoadError(''); })
      .catch((e: Error) => setLoadError(e?.message || 'request failed'))
      .finally(() => setLoading(false));
  }, []);

  const loadCerts = useCallback(() => {
    fetchCerts()
      .then(certs => {
        const map: Record<string, CertInfo> = {};
        for (const c of (certs ?? [])) map[c.host] = c;
        setCertMap(map);
      })
      .catch(() => {});
  }, []);

  const loadPHP = useCallback(() => {
    fetchPHP()
      .then(d => setPhpInstalls(d ?? []))
      .catch(() => {});
  }, []);

  const loadIPs = useCallback(() => {
    fetchServerIPs()
      .then(data => setServerIPs(data?.ips ?? []))
      .catch(() => {});
  }, []);

  const loadHealth = useCallback(() => {
    fetchDomainHealth()
      .then(results => {
        const map: Record<string, DomainHealth> = {};
        for (const h of (results ?? [])) map[normalizeAlias(h.host)] = h;
        setHealthMap(map);
      })
      .catch(() => {});
  }, []);

  // Fetch running apps when the add/edit wizard opens — used by the
  // Reverse Proxy upstream picker so the operator can click an app instead
  // of typing 127.0.0.1:<port> by hand.
  useEffect(() => {
    if (!showAdd) return;
    fetchApps().then(r => setApps(r ?? [])).catch(() => setApps([]));
  }, [showAdd]);

  useEffect(() => {
    loadDomains();
    loadCerts();
    loadPHP();
    loadIPs();
  }, [loadDomains, loadCerts, loadPHP, loadIPs]);
  // Health re-checked every 30s; pauses when the tab is hidden.
  usePolling(loadHealth, 30_000);

  /* -------- expand row -------- */

  const toggleExpand = (host: string) => {
    const seq = ++expandSeq.current;
    if (expandedHost === host) {
      setExpandedHost(null);
      setDetail(null);
      return;
    }
    setExpandedHost(host);
    setDetail(null);
    setDetailLoading(true);
    // A certificate is issued minutes after its domain is added (F73264).
    loadCerts();
    fetchDomainDetail(host)
      .then(d => { if (seq === expandSeq.current) setDetail(d); })
      .catch(() => {
        if (seq !== expandSeq.current) return;
        /* fall back to list-level data */
        const found = domains.find(d => d.host === host);
        if (found) {
          setDetail({ ...found, ssl: { mode: found.ssl, cert: '', key: '', min_version: '' }, cache: undefined, security: undefined, php: undefined, proxy: undefined, redirect: undefined, htaccess: undefined });
        }
      })
      .finally(() => { if (seq === expandSeq.current) setDetailLoading(false); });
  };

  /* -------- delete -------- */

  // Off by default: the cleanup removes the site's files (#165).
  const [cleanupOnDelete, setCleanupOnDelete] = useState(false);
  const [pinModalOpen, setPinModalOpen] = useState(false);
  const [pendingDeleteHost, setPendingDeleteHost] = useState('');
  const [justCreated, setJustCreated] = useState('');

  const handleDelete = async (host: string) => {
    setStatus(null);
    try {
      const res = await deleteDomain(host, cleanupOnDelete);
      // Report what the server removed, not what was asked for (#143).
      let msg = `Domain "${host}" deleted (files kept)`;
      if (cleanupOnDelete) {
        const removed = res?.removed ?? [];
        const kept = res?.kept ?? [];
        msg = `Domain "${host}" deleted with its PHP worker and SFTP user`;
        if (removed.length) msg += `; removed ${removed.join(', ')}`;
        if (kept.length) msg += `; kept ${kept.join(', ')} (shared or outside the site directory)`;
        msg += '. Databases were not touched.';
      }
      setStatus({ ok: true, message: msg });
      setConfirmDelete(null);
      setCleanupOnDelete(false);
      clearPinCode();
      if (expandedHost === host) { setExpandedHost(null); setDetail(null); }
      loadDomains();
    } catch (e) {
      const msg = (e as Error).message;
      if (msg === 'pin_required' || msg === 'invalid_pin') {
        setPendingDeleteHost(host);
        setPinModalOpen(true);
        return;
      }
      setStatus({ ok: false, message: msg });
      setConfirmDelete(null);
      clearPinCode();
    }
  };

  /* -------- purge cache for single domain -------- */

  const handlePurgeDomain = async (host: string) => {
    setPurgingHost(host);
    setStatus(null);
    try {
      const res = await purgeCacheForHost(host);
      setStatus({
        ok: true,
        message: res.count > 0
          ? `Purged ${res.count} ${res.count === 1 ? 'entry' : 'entries'} for ${host}`
          : `Nothing cached for ${host}`,
      });
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
    } finally {
      setPurgingHost(null);
    }
  };

  const handleToggleForceSSL = async (domain: DomainData) => {
    if (domain.ssl === 'off') {
      setStatus({ ok: false, message: 'Force SSL requires SSL mode auto or manual.' });
      return;
    }
    const next = !(domain.force_ssl ?? false);
    setForceUpdatingHost(domain.host);
    setStatus(null);
    try {
      await updateDomain(domain.host, { ssl: { mode: domain.ssl, force_ssl: next } });
      setDomains(prev => prev.map(d => d.host === domain.host ? { ...d, force_ssl: next } : d));
      if (detail?.host === domain.host) {
        setDetail({ ...detail, ssl: { ...detail.ssl, force_ssl: next } });
      }
      setStatus({ ok: true, message: `Force SSL ${next ? 'enabled' : 'disabled'} for ${domain.host}` });
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
    } finally {
      setForceUpdatingHost(null);
    }
  };

  const openRedirectModal = (targetHost?: string) => {
    const target = targetHost || domains.find(d => d.type !== 'redirect')?.host || '';
    setRedirectForm({
      baseHost: '',
      targetHost: target,
      code: '301',
    });
    setStatus(null);
    setShowRedirect(true);
  };

  const handleAddRedirectDomain = async (e: FormEvent) => {
    e.preventDefault();
    const baseHost = stripLeadingWWW(normalizeAlias(redirectForm.baseHost));
    const targetHost = normalizeAlias(redirectForm.targetHost);
    if (!baseHost || !targetHost) return;
    const redirectHost = baseHost;
    const existingRedirect = domains.find(d => normalizeAlias(d.host) === redirectHost);
    if (existingRedirect && existingRedirect.type !== 'redirect') {
      setStatus({ ok: false, message: `"${redirectHost}" is already configured as a ${existingRedirect.type} domain.` });
      return;
    }
    const redirectPayload = {
      type: 'redirect',
      ssl: { mode: 'auto' },
      redirect: {
        target: `https://${targetHost}`,
        status: parseInt(redirectForm.code, 10) || 301,
        preserve_path: true,
      },
    };
    setSubmitting(true);
    setStatus(null);
    try {
      if (existingRedirect) {
        await updateDomain(redirectHost, redirectPayload);
      } else {
        await addDomain({ host: redirectHost, ...redirectPayload });
      }
      setStatus({ ok: true, message: `Redirect "${redirectHost}" ${existingRedirect ? 'updated' : 'added'} to ${targetHost}` });
      setShowRedirect(false);
      loadDomains();
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
    } finally {
      setSubmitting(false);
    }
  };

  /* -------- template selection -------- */

  const selectTemplate = (name: TemplateName) => {
    setSelectedTemplate(name);
    if (name && templates[name]) {
      const tpl = { ...emptyForm, ...templates[name].form };
      // Use detected PHP address instead of hardcoded default
      if (tpl.type === 'php' && phpInstalls.length > 0) {
        const best = phpInstalls.find(p => p.sapi === 'fpm-fcgi') ?? phpInstalls.find(p => p.sapi !== 'cli');
        if (best?.listen_addr) tpl.phpFpmAddress = best.listen_addr;
      }
      setForm(tpl);
    } else {
      setForm({ ...emptyForm });
    }
  };

  const openAddModal = () => {
    setShowAdd(true);
    setEditingHost(null);
    editSecurityRef.current = undefined;
    editCacheRef.current = undefined;
    editCompressionRef.current = false;
    editProxyRef.current = undefined;
    editRedirectRef.current = undefined;
    editIPRef.current = '';
    setSelectedTemplate(null);
    setForm({ ...emptyForm });
    setPhpCustomInput(false);
    setStatus(null);
  };

  const startEdit = async (host: string) => {
    setStatus(null);
    try {
      const d = await fetchDomainDetail(host);
      // Keep the full security + cache blocks for the update round-trip
      // (see editSecurityRef / editCacheRef) — the form manages only three
      // security fields and two cache fields of them.
      editSecurityRef.current = d.security;
      editCacheRef.current = d.cache;
      editCompressionRef.current = !!d.compression;
      editProxyRef.current = d.proxy;
      editRedirectRef.current = d.redirect;
      editIPRef.current = d.ip ?? '';
      const editForm: DomainFormState = {
        host: d.host,
        ip: d.ip ?? '',
        type: d.type,
        root: d.root || '',
        ssl: d.ssl?.mode ?? 'off',
        forceSSL: d.ssl?.force_ssl ?? false,
        cacheEnabled: d.cache?.enabled ?? false,
        cacheTTL: d.cache?.ttl ? String(d.cache.ttl) : d.cache ? '' : '3600',
        compressionEnabled: d.compression?.enabled ?? true,
        compressionMinSize: String(d.compression?.min_size ?? 1024),
        compressionAlgorithms: (d.compression?.algorithms ?? []).join(', '),
        // Round-tripped so editing any other field does not drop it:
        // the server replaces the whole compression block on a patch
        // that touches it, so a list left out of the form is lost.
        compressionTypes: (d.compression?.types ?? []).join(', '),
        phpFpmAddress: d.php?.fpm_address ?? '',
        phpIndexFiles: d.php?.index_files?.join(', ') ?? 'index.php,index.html',
        phpMaxUpload: formatUploadInput(d.php?.max_upload),
        phpTimeout: formatTimeoutInput(d.php?.timeout),
        proxyUpstreams: d.proxy?.upstreams?.map(u => typeof u === 'string' ? u : u.address).join(', ') ?? '',
        proxyAlgorithm: d.proxy?.algorithm ?? 'round-robin',
        proxyWebSocket: d.proxy?.websocket ?? false,
        redirectTarget: d.redirect?.target ?? '',
        redirectCode: String(d.redirect?.status ?? 301),
        canonicalHost: d.canonical_host === 'www' ? 'www' : 'apex',
        blockedPaths: d.security?.blocked_paths?.join(', ') ?? '',
        wafEnabled: d.security?.waf?.enabled ?? false,
        cloudflareOnly: d.security?.cloudflare_only ?? false,
        // Only "import" activates the engine. applyDefaults fills an absent
        // block with mode: "off", which the API returns for every domain — so
        // a truthiness check reported .htaccess as on everywhere it was off.
        htaccessEnabled: d.htaccess?.mode === 'import',
      };
      /* Determine if the PHP address matches a known install */
      const knownAddr = phpInstalls.some(p => p.listen_addr === editForm.phpFpmAddress);
      setPhpCustomInput(!knownAddr && editForm.phpFpmAddress !== '');
      setForm(editForm);
      setEditingHost(host);
      setSelectedTemplate(editForm.type === 'php' ? 'wordpress' : editForm.type === 'proxy' ? 'proxy' : 'static');
      setShowAdd(true);
    } catch (e) {
      setStatus({ ok: false, message: `Failed to load domain details: ${(e as Error).message}` });
    }
  };

  /* -------- add domain -------- */

  const patchField = <K extends keyof DomainFormState>(key: K, value: DomainFormState[K]) => {
    setForm(prev => ({ ...prev, [key]: value }));
  };

  const patchDomainType = (value: string) => {
    // Once the type leaves the chosen template it is no longer that template.
    setSelectedTemplate(prev => (prev && prev !== 'custom' && templates[prev]?.form.type !== value ? 'custom' : prev));
    setForm(prev => {
      if (value !== 'redirect') return { ...prev, type: value };
      return {
        ...prev,
        type: value,
        cacheEnabled: false,
        compressionEnabled: true,
        compressionMinSize: '1024',
        compressionAlgorithms: '',
        compressionTypes: '',
        wafEnabled: false,
        cloudflareOnly: false,
        htaccessEnabled: false,
        blockedPaths: '',
      };
    });
  };

  const handleAdd = async (e: FormEvent) => {
    e.preventDefault();
    if (!form.host.trim()) return;
    setSubmitting(true);
    setStatus(null);

    /* Build API payload — minimal fields, backend fills defaults */
    const payload: Record<string, unknown> = {
      host: stripLeadingWWW(form.host.trim()),
      type: form.type,
      ssl: { mode: form.ssl, force_ssl: form.ssl !== 'off' && form.forceSSL },
    };
    if (form.type !== 'redirect') payload.canonical_host = form.canonicalHost;

    // Empty is sent only to take a saved address away (F73081).
    if (form.ip || (editingHost && editIPRef.current)) payload.ip = form.ip;
    // Only send type-specific fields
    if (form.type === 'proxy' && form.proxyUpstreams.split(',').some(a => a.trim())) {
      // On edit, start from the saved block and keep each upstream's weight.
      const savedProxy = editingHost ? editProxyRef.current : undefined;
      const savedWeights = new Map<string, number>();
      for (const u of savedProxy?.upstreams ?? []) {
        if (typeof u !== 'string' && u.weight > 0) savedWeights.set(u.address, u.weight);
      }
      payload.proxy = {
        ...savedProxy,
        upstreams: form.proxyUpstreams.split(',').map(s => s.trim()).filter(Boolean).map(addr => ({ address: addr, weight: savedWeights.get(addr) ?? 1 })),
        algorithm: form.proxyAlgorithm || 'round-robin',
        websocket: form.proxyWebSocket,
      };
    }

    if (form.type === 'redirect' && form.redirectTarget.trim()) {
      payload.redirect = {
        ...(editingHost ? editRedirectRef.current : undefined),
        target: form.redirectTarget.trim(),
        status: parseInt(form.redirectCode, 10) || 301,
      };
    }

    if (form.type === 'php') {
      const php: Record<string, unknown> = {};
      if (form.phpFpmAddress.trim()) php.fpm_address = form.phpFpmAddress.trim();
      const idx = form.phpIndexFiles.split(',').map(s => s.trim()).filter(Boolean);
      if (idx.length > 0) php.index_files = idx;
      // Blank sends 0 on edit, which resets the value to the default; on
      // create it is simply left out.
      const maxUpload = form.phpMaxUpload.trim();
      if (maxUpload) php.max_upload = maxUpload;
      else if (editingHost) php.max_upload = 0;
      const timeout = form.phpTimeout.trim();
      if (timeout) php.timeout = timeout;
      else if (editingHost) php.timeout = 0;
      if (Object.keys(php).length > 0) payload.php = php;
    }

    // .htaccess import follows the form toggle. The server validates the
    // mode as exactly "import"|"off" and replaces the whole block whenever
    // the key is present (config.MergeDomain), so the operator's choice
    // must be sent: forcing "import" for php sites re-enabled a saved
    // "off" on every edit, and omitting the block for other types made
    // the toggle a no-op.
    if (form.type !== 'redirect') {
      payload.htaccess = { mode: form.htaccessEnabled ? 'import' : 'off' };
    }

    // type=app submission was removed in v0.5.8. The dashboard no longer
    // creates managed app processes via domain create; that's the Apps
    // page's job now.

    // Cache settings. Besides the two form-managed fields, DomainCache
    // carries rules/tags/esi, and the server replaces the whole block when
    // the patch carries a `cache` key (config.MergeDomain), so on edit the
    // saved block is round-tripped — a {enabled, ttl}-only block would
    // silently drop YAML-configured cache rules, tags, and ESI.
    const savedCache = editingHost ? editCacheRef.current : undefined;
    if (form.type !== 'redirect' && (savedCache || form.cacheEnabled || parseInt(form.cacheTTL, 10) > 0)) {
      payload.cache = {
        ...savedCache,
        enabled: form.cacheEnabled,
        // Empty means "no TTL of its own": the server default applies. Any
        // edit used to pin such a domain to 3600 (F73236).
        ttl: parseInt(form.cacheTTL, 10) || undefined,
      };
    }

    // Compression settings. Only sent when the operator moved away from the
    // defaults — an untouched form leaves the block absent, which the server
    // reads as "compression on with built-in defaults". A domain that already
    // has a saved block always sends one, so it can be reset to the defaults.
    const algorithms = form.compressionAlgorithms.split(',').map(s => s.trim()).filter(Boolean);
    const types = form.compressionTypes.split(',').map(s => s.trim()).filter(Boolean);
    const minSize = parseInt(form.compressionMinSize, 10) || 1024;
    const hadCompression = editingHost ? editCompressionRef.current : false;
    if (form.type !== 'redirect' && (hadCompression || !form.compressionEnabled || minSize !== 1024 || algorithms.length > 0 || types.length > 0)) {
      // types must be sent even when the operator did not touch it: the server
      // replaces the whole compression block on any patch that touches it, so
      // omitting a configured list deletes it.
      payload.compression = {
        enabled: form.compressionEnabled,
        min_size: minSize,
        algorithms: algorithms.length > 0 ? algorithms : undefined,
        types: types.length > 0 ? types : undefined,
      };
    }

    // Security settings. The server replaces the whole security block on
    // any patch that carries one (config.MergeDomain), so on edit the saved
    // block is round-tripped and only the three form-managed fields are
    // overridden — a partial block would silently drop rate limiting, IP
    // black/whitelist, hotlink protection, and geo rules.
    const blocked = form.blockedPaths.split(',').map(s => s.trim()).filter(Boolean);
    const savedSecurity = editingHost ? editSecurityRef.current : undefined;
    if (form.type !== 'redirect' && (savedSecurity || form.wafEnabled || form.cloudflareOnly || blocked.length > 0)) {
      payload.security = {
        ...savedSecurity,
        waf: { ...(savedSecurity?.waf ?? {}), enabled: form.wafEnabled },
        cloudflare_only: form.cloudflareOnly,
        blocked_paths: blocked,
      };
    }

    try {
      if (editingHost) {
        await updateDomain(editingHost, payload);
        setStatus({ ok: true, message: `Domain "${editingHost}" updated successfully` });
      } else {
        await addDomain(payload);
        setJustCreated(form.host.trim());
        setStatus({ ok: true, message: `Domain "${form.host.trim()}" added successfully` });
      }
      setForm({ ...emptyForm });
      setSelectedTemplate(null);
      setEditingHost(null);
      editSecurityRef.current = undefined;
      editCacheRef.current = undefined;
      editCompressionRef.current = false;
      editProxyRef.current = undefined;
      editRedirectRef.current = undefined;
      setPhpCustomInput(false);
      setShowAdd(false);
      loadDomains();
    } catch (e) {
      setStatus({ ok: false, message: (e as Error).message });
    } finally {
      setSubmitting(false);
    }
  };

  // The page's own status line lies under the dialogs' overlay (F73355).
  const dialogError = (showAdd || showRedirect) && status && !status.ok ? (
    <p role="alert" className="rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">{status.message}</p>
  ) : null;

  /* ---------------------------------------------------------------- */
  /*  Render                                                           */
  /* ---------------------------------------------------------------- */

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-foreground">Domains</h1>
          <p className="text-sm text-muted-foreground">
            {loading ? 'Loading...' : `${domains.length} domain${domains.length !== 1 ? 's' : ''} configured`}
          </p>
        </div>
        <div className="flex flex-wrap gap-2">
          <button onClick={async () => {
            const input = await promptText({
              title: 'Bulk import domains',
              message: 'Paste one domain per line.',
              placeholder: 'example.com\napi.example.com',
              confirmLabel: 'Import',
              variant: 'info',
              multiline: true,
            });
            if (!input) return;
            const hosts = input.split('\n').map(h => h.trim()).filter(Boolean);
            if (hosts.length === 0) return;
            bulkImportDomains(hosts.map(h => ({ host: h }))).then(res => {
              // An empty list can arrive as null from older servers.
              setStatus({ ok: true, message: `Added ${(res.added ?? []).length}, skipped ${(res.skipped ?? []).length}` });
              loadDomains();
            }).catch(e => setStatus({ ok: false, message: (e as Error).message }));
          }} className="flex items-center gap-1.5 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent">
            <Upload size={14} /> Bulk Import
          </button>
          <button onClick={() => openRedirectModal()}
            className="flex items-center gap-1.5 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent">
            <ArrowRight size={14} /> Add Redirect
          </button>
          <button onClick={openAddModal}
            className="flex items-center gap-2 rounded-md bg-blue-600 px-4 py-2 text-sm font-medium text-white transition hover:bg-blue-700">
            <Plus size={14} /> Add Domain
          </button>
        </div>
      </div>

      {/* Status toast */}
      {status && !dialogError && (
        <div className={`flex items-center gap-2 rounded-md px-4 py-3 text-sm ${status.ok ? 'bg-emerald-500/10 text-emerald-400' : 'bg-red-500/10 text-red-400'}`}>
          {status.ok ? <CheckCircle size={14} /> : <XCircle size={14} />}
          {status.message}
        </div>
      )}

      {/* Next Steps after domain creation */}
      {justCreated && (
        <div className="rounded-lg border border-emerald-500/30 bg-emerald-500/5 p-5">
          <div className="flex items-center justify-between mb-3">
            <h3 className="text-sm font-semibold text-emerald-400">Domain Created: {justCreated}</h3>
            <button onClick={() => setJustCreated('')} className="text-xs text-muted-foreground hover:text-foreground">Dismiss</button>
          </div>
          <p className="text-xs text-muted-foreground mb-3">Complete these steps to get your site live:</p>
          <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
            <div className="flex items-start gap-2 rounded-md bg-background p-3">
              <span className="flex h-5 w-5 items-center justify-center rounded-full bg-blue-500/15 text-[10px] font-bold text-blue-400 shrink-0">1</span>
              <div>
                <p className="text-xs font-medium text-foreground">Point DNS</p>
                <p className="text-[10px] text-muted-foreground">Add an A record for <code className="bg-accent px-1 rounded">{justCreated}</code> pointing to your server IP</p>
              </div>
            </div>
            <div className="flex items-start gap-2 rounded-md bg-background p-3">
              <span className="flex h-5 w-5 items-center justify-center rounded-full bg-purple-500/15 text-[10px] font-bold text-purple-400 shrink-0">2</span>
              <div>
                <p className="text-xs font-medium text-foreground">SSL Certificate</p>
                <p className="text-[10px] text-muted-foreground">Auto-issued via Let's Encrypt once DNS propagates (2-5 min)</p>
              </div>
            </div>
            <div className="flex items-start gap-2 rounded-md bg-background p-3">
              <span className="flex h-5 w-5 items-center justify-center rounded-full bg-emerald-500/15 text-[10px] font-bold text-emerald-400 shrink-0">3</span>
              <div>
                <p className="text-xs font-medium text-foreground">Upload Files</p>
                <p className="text-[10px] text-muted-foreground">Use File Manager, SFTP, or git deploy to upload your site</p>
              </div>
            </div>
          </div>
        </div>
      )}

      {loadError && (
        <div className="flex items-center justify-between gap-3 rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">
          <span>Could not load domains: {loadError}</span>
          <button onClick={loadDomains} className="rounded-md bg-red-500/20 px-2.5 py-1 text-xs hover:bg-red-500/30">Retry</button>
        </div>
      )}

      {/* Domain search + table */}
      {domains.length > 5 && (
        <div className="flex items-center gap-3">
          <input value={domainSearch} onChange={e => setDomainSearch(e.target.value)}
            placeholder="Search domains..." className="flex-1 rounded-md border border-border bg-background px-3 py-2 text-sm text-foreground outline-none focus:border-blue-500/50" />
          <span className="text-xs text-muted-foreground">{filteredDomains.length} of {domains.length}</span>
        </div>
      )}
      <div className="rounded-lg border border-border bg-card shadow-md">
        <div className="overflow-x-auto">
          <table className="w-full text-left text-sm">
            <thead>
              <tr className="border-b border-border text-muted-foreground">
                <th className="w-8 px-3 py-3" />
                <th className="px-5 py-3 font-medium">Host</th>
                <th className="px-5 py-3 font-medium">Type</th>
                <th className="px-5 py-3 font-medium">SSL</th>
                <th className="px-5 py-3 font-medium">IP</th>
                <th className="px-5 py-3 font-medium">Status</th>
                <th className="px-5 py-3 font-medium">Actions</th>
              </tr>
            </thead>
            <tbody>
              {loading && (
                <tr><td colSpan={7} className="px-5 py-8 text-center text-muted-foreground">Loading...</td></tr>
              )}
              {!loading && filteredDomains.length === 0 && (
                <tr><td colSpan={7} className="px-5 py-8 text-center text-muted-foreground">{domainSearch ? 'No domains match search' : 'No domains configured'}</td></tr>
              )}
              {filteredDomains.map(d => {
                const isExpanded = expandedHost === d.host;
                return (
                  <DomainRow
                    key={d.host}
                    domain={d}
                    isExpanded={isExpanded}
                    detail={isExpanded ? detail : null}
                    detailLoading={isExpanded && detailLoading}
                    certInfo={certMap[d.host] ?? null}
                    health={healthMap[normalizeAlias(d.host)] ?? null}
                    aliasHealth={Object.fromEntries((d.aliases ?? []).map(alias => [normalizeAlias(alias), healthMap[normalizeAlias(alias)] ?? null]))}
                    confirmDelete={confirmDelete}
                    purgingHost={purgingHost}
                    cleanupOnDelete={cleanupOnDelete}
                    forceUpdating={forceUpdatingHost === d.host}
                    onToggle={() => toggleExpand(d.host)}
                    onEdit={startEdit}
                    onDelete={handleDelete}
                    onConfirmDelete={(h: string | null) => { setCleanupOnDelete(false); setConfirmDelete(h); }}
                    onPurge={handlePurgeDomain}
                    onToggleForceSSL={handleToggleForceSSL}
                    onAddRedirect={openRedirectModal}
                    onCleanupChange={setCleanupOnDelete}
                  />
                );
              })}
            </tbody>
          </table>
        </div>
      </div>

      {/* ============ Add Domain Modal ============ */}
      {showAdd && (
        <div className="fixed inset-0 z-50 flex items-start justify-center p-3 sm:p-8">
          <div className="absolute inset-0 bg-black/60" onClick={() => { setShowAdd(false); setEditingHost(null); setPhpCustomInput(false); }} />
          <div role="dialog" aria-modal="true" aria-labelledby="domain-dialog-title"
            className="relative z-10 flex max-h-full w-full max-w-2xl flex-col overflow-hidden rounded-xl border border-border bg-background shadow-2xl">
            {/* Modal header */}
            <div className="flex shrink-0 items-center justify-between border-b border-border px-4 py-4 sm:px-6">
              <h2 id="domain-dialog-title" className="text-lg font-semibold tracking-tight text-foreground">{editingHost ? 'Edit Domain' : 'Add Domain'}</h2>
              <button onClick={() => { setShowAdd(false); setEditingHost(null); setPhpCustomInput(false); }} aria-label="Close" className="rounded-md p-1.5 text-muted-foreground hover:bg-accent hover:text-foreground">
                <X size={18} />
              </button>
            </div>

            <div className="min-h-0 overflow-y-auto p-4 sm:p-6">

            {/* Template quick-add (hidden when editing) */}
            {!selectedTemplate && !editingHost && (
              <>
                <p className="mb-4 text-sm text-muted-foreground">Choose a template or start from scratch</p>
                <div className="mb-6 grid grid-cols-1 gap-3 sm:grid-cols-2">
                  {createTemplates.map(([key, tpl]) => {
                    const needsPHP = tpl.form.type === 'php';
                    const phpMissing = needsPHP && phpInstalls.filter(p => p.sapi !== 'cli').length === 0;
                    return (
                      <button
                        key={key}
                        onClick={() => {
                          if (phpMissing) return;
                          selectTemplate(key as TemplateName);
                        }}
                        disabled={phpMissing}
                        className={`flex items-center gap-3 rounded-lg border p-4 text-left transition ${
                          phpMissing
                            ? 'cursor-not-allowed border-border'
                            : 'border-border bg-card hover:border-blue-500'
                        }`}
                      >
                        <span className={`flex h-10 w-10 shrink-0 items-center justify-center rounded-lg ${phpMissing ? 'bg-accent text-muted-foreground' : tpl.color}`}>{tpl.icon}</span>
                        <div>
                          <p className={`text-sm font-semibold ${phpMissing ? 'text-muted-foreground' : 'text-foreground'}`}>{tpl.label}</p>
                          {phpMissing ? (
                            <p className="text-xs text-red-400">PHP not installed — <RouterLink to="/php" className="underline hover:text-red-300" onClick={e => e.stopPropagation()}>Install PHP first</RouterLink></p>
                          ) : (
                            <p className="text-xs text-muted-foreground">{tpl.description}</p>
                          )}
                        </div>
                      </button>
                    );
                  })}
                </div>
                <button
                  onClick={() => { selectTemplate('static'); setSelectedTemplate('custom'); }}
                  className="text-xs text-muted-foreground underline hover:text-card-foreground"
                >
                  Skip template, start with blank form
                </button>
              </>
            )}

            {/* Full form (shown after template selection) */}
            {selectedTemplate !== null && (
              <form onSubmit={handleAdd} className="space-y-5">
                {/* Template indicator */}
                <div className="flex items-center gap-2 rounded-md bg-card px-3 py-2 text-xs text-muted-foreground">
                  <Settings size={12} />
                  {editingHost ? (
                    <>Editing: <span className="font-mono font-medium text-foreground">{editingHost}</span></>
                  ) : (
                    <>Template: <span className="font-medium text-foreground">{templates[selectedTemplate]?.label ?? 'Custom'}</span>
                    <button type="button" onClick={() => { setSelectedTemplate(null); setForm({ ...emptyForm }); }} className="ml-auto text-muted-foreground hover:text-card-foreground">Change</button></>
                  )}
                </div>

                {/* Host */}
                <div className="grid grid-cols-1 gap-4">
                  <FormField label="Host" htmlFor="add-host">
                    <input id="add-host" type="text" value={form.host} onChange={e => patchField('host', stripLeadingWWW(e.target.value))}
                      placeholder="example.com" required autoFocus disabled={!!editingHost}
                      className={`${inputCls}${editingHost ? ' opacity-60 cursor-not-allowed' : ''}`} />
                  </FormField>
                </div>

                {form.type !== 'redirect' && (
                  <div className="grid gap-2 sm:grid-cols-2">
                    {[
                      { value: 'apex', title: form.host ? stripLeadingWWW(normalizeAlias(form.host)) || 'domain.com' : 'domain.com', desc: 'Primary URL without www' },
                      { value: 'www', title: form.host ? `www.${stripLeadingWWW(normalizeAlias(form.host)) || 'domain.com'}` : 'www.domain.com', desc: 'Primary URL with www' },
                    ].map(item => (
                      <button
                        key={item.value}
                        type="button"
                        onClick={() => patchField('canonicalHost', item.value as DomainFormState['canonicalHost'])}
                        className={`rounded-md border px-3 py-2 text-left transition ${
                          form.canonicalHost === item.value ? 'border-blue-500/50 bg-blue-500/10 ring-1 ring-blue-500/30' : 'border-border bg-card hover:border-foreground/20'
                        }`}
                      >
                        <p className={`text-sm font-semibold ${form.canonicalHost === item.value ? 'text-blue-400' : 'text-foreground'}`}>{item.title}</p>
                        <p className="mt-0.5 text-xs text-muted-foreground">{item.desc}</p>
                      </button>
                    ))}
                  </div>
                )}

                {/* Type + SSL + IP row */}
                <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
                  <FormField label="Type" htmlFor="add-type">
                    <select id="add-type" value={form.type} onChange={e => patchDomainType(e.target.value)} disabled={editingHost !== null && form.type === 'redirect'} className={`${selectCls}${editingHost !== null && form.type === 'redirect' ? ' opacity-70 cursor-not-allowed' : ''}`}>
                      {(editingHost && form.type === 'redirect' ? editRedirectDomainTypes : domainTypes).map(t => <option key={t} value={t}>{t}</option>)}
                    </select>
                    {form.type === 'php' && phpInstalls.filter(p => p.sapi !== 'cli').length === 0 && (
                      <p className="mt-1 text-xs text-red-400">
                        No PHP-FPM/CGI installed. <RouterLink to="/php" className="underline">Install PHP</RouterLink> first.
                      </p>
                    )}
                  </FormField>
                  <FormField label="SSL Mode" htmlFor="add-ssl">
                    <select id="add-ssl" value={form.ssl} onChange={e => setForm(prev => ({ ...prev, ssl: e.target.value, forceSSL: e.target.value === 'off' ? false : prev.forceSSL }))} className={selectCls}>
                      {sslModes.map(m => <option key={m} value={m}>{m}</option>)}
                    </select>
                  </FormField>
                  <FormField label="IP Address" htmlFor="add-ip">
                    <select id="add-ip" value={form.ip} onChange={e => patchField('ip', e.target.value)} className={selectCls}>
                      <option value="">Shared (all IPs)</option>
                      {serverIPs.filter(ip => ip.version === 4).map(ip => (
                        <option key={ip.ip} value={ip.ip}>
                          {ip.ip}{ip.primary ? ' (primary)' : ''} — {ip.interface}
                        </option>
                      ))}
                    </select>
                    <p className="mt-1 text-xs text-muted-foreground">
                      A note only: UWAS serves the domain on every IP it listens on.
                    </p>
                  </FormField>
                </div>

                <div className={`flex items-center justify-between rounded-lg border px-4 py-3 ${form.ssl === 'off' ? 'border-border bg-card opacity-70' : 'border-emerald-500/20 bg-emerald-500/5'}`}>
                  <div className="flex items-center gap-2">
                    <Lock size={14} className={form.ssl === 'off' ? 'text-muted-foreground' : 'text-emerald-400'} />
                    <div>
                      <p className="text-sm font-medium text-card-foreground">Force SSL</p>
                      <p className="text-xs text-muted-foreground">HTTP requests redirect to HTTPS with 301 when SSL is enabled.</p>
                    </div>
                  </div>
                  <button
                    type="button"
                    onClick={() => patchField('forceSSL', !form.forceSSL)}
                    disabled={form.ssl === 'off'}
                    className={`relative h-6 w-11 shrink-0 rounded-full transition disabled:cursor-not-allowed ${form.forceSSL && form.ssl !== 'off' ? 'bg-emerald-500' : 'bg-muted-foreground/50'}`}
                    aria-pressed={form.forceSSL && form.ssl !== 'off'}
                    title={form.ssl === 'off' ? 'Enable SSL mode first' : 'Force HTTP to HTTPS'}
                  >
                    <span className={`absolute top-0.5 h-5 w-5 rounded-full bg-white shadow transition ${form.forceSSL && form.ssl !== 'off' ? 'left-[22px]' : 'left-0.5'}`} />
                  </button>
                </div>

                {/* Root — auto-generated for a new domain, shown as info */}
                {form.host.trim() && form.type !== 'proxy' && form.type !== 'redirect' && (
                  <div className="rounded-md bg-card border border-border px-3 py-2.5 text-sm">
                    <span className="text-xs text-muted-foreground">{editingHost && form.root ? 'Web Root' : 'Web Root (auto-created)'}</span>
                    <p className="font-mono text-card-foreground text-xs mt-0.5">{editingHost && form.root ? form.root : `/var/www/${form.host.trim()}/public_html/`}</p>
                  </div>
                )}

                {/* PHP section */}
                {form.type === 'php' && (
                  <div className="rounded-lg border border-purple-500/20 bg-purple-500/5 p-4">
                    <h3 className="mb-3 flex items-center gap-2 text-sm font-semibold text-purple-400"><FileCode size={14} /> PHP Configuration</h3>
                    <div className="space-y-3">
                      <FormField label="FPM Address" htmlFor="add-php-fpm">
                        {phpCustomInput ? (
                          <div className="flex gap-2">
                            <input id="add-php-fpm" type="text" value={form.phpFpmAddress} onChange={e => patchField('phpFpmAddress', e.target.value)}
                              placeholder="127.0.0.1:9000" className={inputCls} />
                            {phpInstalls.length > 0 && (
                              <button type="button" onClick={() => { setPhpCustomInput(false); patchField('phpFpmAddress', phpInstalls[0]?.listen_addr ?? ''); }}
                                className="shrink-0 rounded-md bg-accent px-3 py-2 text-xs font-medium text-card-foreground transition hover:bg-accent-hover">
                                List
                              </button>
                            )}
                          </div>
                        ) : (
                          <select id="add-php-fpm" value={form.phpFpmAddress} onChange={e => {
                            if (e.target.value === '__custom__') {
                              setPhpCustomInput(true);
                              patchField('phpFpmAddress', '');
                            } else {
                              patchField('phpFpmAddress', e.target.value);
                            }
                          }} className={selectCls}>
                            {phpInstalls.length === 0 && <option value="">No PHP detected</option>}
                            {(() => {
                              // Group by major.minor, prefer FPM over CGI
                              const seen = new Map<string, typeof phpInstalls[0]>();
                              for (const p of phpInstalls.filter(p => p.sapi !== 'cli')) {
                                const major = p.version.split('.').slice(0, 2).join('.');
                                const existing = seen.get(major);
                                if (!existing || (p.sapi === 'fpm-fcgi' && existing.sapi !== 'fpm-fcgi')) {
                                  seen.set(major, p);
                                }
                              }
                              return [...seen.entries()].map(([major, p]) => {
                                const addr = p.listen_addr || '127.0.0.1:9000';
                                return (
                                  <option key={major} value={addr}>
                                    PHP {major}{p.sapi === 'fpm-fcgi' ? ' (FPM)' : ''}
                                  </option>
                                );
                              });
                            })()}
                            <option value="__custom__">Custom...</option>
                          </select>
                        )}
                      </FormField>
                      <FormField label="Index Files (comma-separated)" htmlFor="add-php-index">
                        <input id="add-php-index" type="text" value={form.phpIndexFiles} onChange={e => patchField('phpIndexFiles', e.target.value)}
                          placeholder="index.php,index.html" className={inputCls} />
                      </FormField>
                      <div className="grid grid-cols-2 gap-3">
                        <FormField label="Upload Max" htmlFor="add-php-max-upload">
                          <input id="add-php-max-upload" type="text" value={form.phpMaxUpload} onChange={e => patchField('phpMaxUpload', e.target.value)}
                            placeholder="default" className={inputCls} />
                        </FormField>
                        <FormField label="PHP Timeout" htmlFor="add-php-timeout">
                          <input id="add-php-timeout" type="text" value={form.phpTimeout} onChange={e => patchField('phpTimeout', e.target.value)}
                            placeholder="default" className={inputCls} />
                        </FormField>
                      </div>
                      <p className="text-xs text-muted-foreground">
                        Upload Max sets this site&apos;s upload_max_filesize and post_max_size (e.g. 64M, 1G). PHP Timeout limits one request (e.g. 30s, 5m). Leave blank for the server default.
                      </p>
                      <label className="flex items-center gap-2 text-sm text-card-foreground">
                        <input type="checkbox" checked={form.htaccessEnabled} onChange={e => patchField('htaccessEnabled', e.target.checked)}
                          className="rounded border-border bg-card text-blue-600 focus:ring-blue-500" />
                        Import .htaccess rules
                      </label>
                    </div>
                  </div>
                )}

                {/* Proxy section */}
                {form.type === 'proxy' && (
                  <div className="rounded-lg border border-orange-500/20 bg-orange-500/5 p-4 space-y-4">
                    <h3 className="flex items-center gap-2 text-sm font-semibold text-orange-400"><Server size={14} /> Reverse Proxy</h3>

                    {/* Visual routing */}
                    <div className="flex items-center gap-2 rounded-md bg-background/50 border border-border/50 px-3 py-2 text-xs">
                      <span className="font-mono text-foreground">{form.host || 'domain.com'}</span>
                      <ArrowRight size={10} className="text-muted-foreground" />
                      <span className="rounded bg-purple-500/15 px-1.5 py-0.5 text-purple-400 font-medium">UWAS</span>
                      <ArrowRight size={10} className="text-muted-foreground" />
                      <span className="rounded bg-orange-500/15 px-1.5 py-0.5 text-orange-400 font-mono">
                        {form.proxyUpstreams.split(',').filter(Boolean).length || 0} upstream{form.proxyUpstreams.split(',').filter(Boolean).length !== 1 ? 's' : ''}
                      </span>
                    </div>

                    {/* Pick from registered apps. We write `apps://<name>` or
                        `apps://<name>:<port>` so the server resolves the
                        live app target without hardcoding loopback URLs. */}
                    {apps.length > 0 && (
                      <div>
                        <label className="text-xs font-medium text-muted-foreground mb-2 block">Pick from registered apps</label>
                        <div className="grid grid-cols-1 gap-1.5 max-h-32 overflow-auto rounded border border-border/40 p-1.5 bg-background/40">
                          {apps.map(a => {
                            const ports = appPortOptions(a);
                            const current = form.proxyUpstreams.split(',').map(s => s.trim());
                            return ports.map(port => {
                              const defaultAddr = `apps://${a.name}`;
                              const addr = port === a.port ? defaultAddr : `apps://${a.name}:${port}`;
                              const picked = current.includes(addr) || (port === a.port && current.includes(`apps://${a.name}:${port}`));
                              return (
                                <button key={`${a.name}-${port}`} type="button" disabled={picked && current.length === 1}
                                  onClick={() => patchField('proxyUpstreams', addr)}
                                  className={`flex items-center justify-between gap-2 rounded px-2.5 py-1.5 text-xs transition ${
                                    picked ? 'bg-green-500/10 border border-green-500/30' : 'hover:bg-foreground/5 border border-transparent'
                                  }`}>
                                  <span className="flex items-center gap-2">
                                    <span className={`inline-block w-1.5 h-1.5 rounded-full ${a.running ? 'bg-green-500' : 'bg-slate-500'}`} />
                                    <span className="font-medium text-foreground">{a.name}</span>
                                    <span className="text-xs text-muted-foreground">{a.runtime || 'app'}</span>
                                    <span className="rounded bg-background px-1.5 py-0.5 font-mono text-xs text-muted-foreground">:{port}</span>
                                  </span>
                                  <span className="font-mono text-xs text-muted-foreground">{addr}</span>
                                </button>
                              );
                            });
                          })}
                        </div>
                        <p className="mt-1 text-xs text-muted-foreground">Deploy and manage apps on the Apps page; each declared app port can be routed by a different domain.</p>
                      </div>
                    )}

                    {/* Upstream list — row-based */}
                    <div>
                      <label className="text-xs font-medium text-muted-foreground mb-2 block">Upstreams</label>
                      {(() => {
                        // Empty entries are kept in the stored value so that "Add
                        // Upstream" shows a row to fill in; the submit handlers
                        // drop them (split + filter(Boolean)).
                        const ups = form.proxyUpstreams ? form.proxyUpstreams.split(',').map(s => s.trim()) : [];
                        if (ups.length === 0) ups.push('');
                        const update = (newUps: string[]) => patchField('proxyUpstreams', newUps.length === 1 && !newUps[0] ? '' : newUps.join(','));
                        return (
                          <div className="space-y-1.5">
                            {ups.map((u, i) => (
                              <div key={i} className="flex gap-1.5 items-center">
                                <input value={u} onChange={e => { ups[i] = e.target.value; update(ups); }}
                                  placeholder="http://127.0.0.1:3000" className={inputCls + ' font-mono text-xs flex-1'} />
                                <button type="button" onClick={() => { ups.splice(i, 1); if (ups.length === 0) ups.push(''); update(ups); }}
                                  className="rounded p-1.5 text-muted-foreground hover:text-red-400 hover:bg-red-500/10 shrink-0">
                                  <X size={12} />
                                </button>
                              </div>
                            ))}
                            <button type="button" onClick={() => { ups.push(''); update(ups); }}
                              className="flex items-center gap-1 rounded border border-dashed border-border px-2.5 py-1.5 text-xs text-muted-foreground hover:text-foreground hover:border-foreground/30 transition-colors w-full justify-center">
                              <Plus size={10} /> Add Upstream
                            </button>
                          </div>
                        );
                      })()}
                    </div>

                    {/* Algorithm */}
                    <div>
                      <label className="text-xs font-medium text-muted-foreground mb-2 block">Load Balancing</label>
                      <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
                        {[
                          { value: 'round-robin', label: 'Round Robin', desc: 'Rotate evenly' },
                          { value: 'least-conn', label: 'Least Conn', desc: 'Fewest active' },
                          { value: 'ip-hash', label: 'IP Hash', desc: 'Session affinity' },
                          { value: 'random', label: 'Random', desc: 'Power of 2' },
                        ].map(algo => (
                          <button key={algo.value} type="button" onClick={() => patchField('proxyAlgorithm', algo.value)}
                            className={`rounded-lg border p-2 text-center transition ${
                              form.proxyAlgorithm === algo.value
                                ? 'border-orange-500/50 bg-orange-500/10 ring-1 ring-orange-500/30'
                                : 'border-border hover:border-foreground/20'
                            }`}>
                            <p className={`text-xs font-medium ${form.proxyAlgorithm === algo.value ? 'text-orange-400' : 'text-foreground'}`}>{algo.label}</p>
                            <p className="text-xs text-muted-foreground">{algo.desc}</p>
                          </button>
                        ))}
                      </div>
                    </div>

                    <label className="flex items-center gap-2 text-sm text-card-foreground">
                      <input type="checkbox" checked={form.proxyWebSocket} onChange={e => patchField('proxyWebSocket', e.target.checked)}
                        className="rounded border-border bg-card text-blue-600 focus:ring-blue-500" />
                      Forward WebSocket upgrades
                    </label>
                  </div>
                )}

                {/* App configuration section removed in v0.5.8. Apps are
                    managed on the Apps page; this form only routes traffic.
                    Use type=proxy with the upstream pointing at a running
                    app, or pick an app from the proxy picker below. */}

                {/* Redirect section */}
                {form.type === 'redirect' && (
                  <div className="rounded-lg border border-slate-500/20 bg-slate-500/5 p-4 space-y-4">
                    <h3 className="flex items-center gap-2 text-sm font-semibold text-card-foreground"><ArrowRight size={14} /> Redirect</h3>

                    {/* Visual flow */}
                    <div className="flex items-center gap-2 rounded-md bg-background/50 border border-border/50 px-3 py-2 text-xs">
                      <span className="font-mono text-foreground">{form.host || 'domain.com'}</span>
                      <ArrowRight size={10} className="text-muted-foreground" />
                      <span className="rounded bg-blue-500/15 px-1.5 py-0.5 text-blue-400 font-medium">{form.redirectCode}</span>
                      <ArrowRight size={10} className="text-muted-foreground" />
                      <span className="font-mono text-foreground truncate max-w-[200px]">{form.redirectTarget || 'https://...'}</span>
                    </div>

                    <FormField label="Target URL" htmlFor="add-redirect-target">
                      <input id="add-redirect-target" type="url" value={form.redirectTarget} onChange={e => patchField('redirectTarget', e.target.value)}
                        placeholder="https://new-domain.com" className={inputCls} />
                    </FormField>

                    <div>
                      <label className="text-xs font-medium text-muted-foreground mb-2 block">Status Code</label>
                      <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
                        {[
                          { code: '301', label: 'Permanent', desc: 'SEO-friendly move' },
                          { code: '302', label: 'Temporary', desc: 'May change back' },
                          { code: '307', label: 'Temp (strict)', desc: 'Keeps POST method' },
                          { code: '308', label: 'Perm (strict)', desc: 'Keeps POST method' },
                        ].map(r => (
                          <button key={r.code} type="button" onClick={() => patchField('redirectCode', r.code)}
                            className={`rounded-lg border p-2 text-center transition ${
                              form.redirectCode === r.code ? 'border-blue-500/50 bg-blue-500/10 ring-1 ring-blue-500/30' : 'border-border hover:border-foreground/20'
                            }`}>
                            <p className={`text-sm font-bold ${form.redirectCode === r.code ? 'text-blue-400' : 'text-foreground'}`}>{r.code}</p>
                            <p className={`text-xs ${form.redirectCode === r.code ? 'text-blue-400' : 'text-muted-foreground'}`}>{r.label}</p>
                            <p className="text-xs text-muted-foreground">{r.desc}</p>
                          </button>
                        ))}
                      </div>
                    </div>
                  </div>
                )}

                {/* Security section */}
                {form.type !== 'redirect' && (
                <div className="rounded-lg border border-border bg-card p-4 space-y-3">
                  <h3 className="flex items-center gap-2 text-sm font-semibold text-card-foreground"><Shield size={14} /> Security</h3>
                  <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                    <button type="button" onClick={() => patchField('wafEnabled', !form.wafEnabled)}
                      className={`flex items-center gap-3 rounded-lg border p-3 text-left transition ${
                        form.wafEnabled ? 'border-emerald-500/50 bg-emerald-500/10' : 'border-border hover:border-foreground/20'
                      }`}>
                      <Shield size={16} className={form.wafEnabled ? 'text-emerald-400' : 'text-muted-foreground'} />
                      <div>
                        <p className={`text-xs font-medium ${form.wafEnabled ? 'text-emerald-400' : 'text-foreground'}`}>WAF Protection</p>
                        <p className="text-xs text-muted-foreground">SQL injection, XSS, shell detection</p>
                      </div>
                    </button>
                    <button type="button" onClick={() => patchField('cloudflareOnly', !form.cloudflareOnly)}
                      className={`flex items-center gap-3 rounded-lg border p-3 text-left transition ${
                        form.cloudflareOnly ? 'border-orange-500/50 bg-orange-500/10' : 'border-border hover:border-foreground/20'
                      }`}>
                      <Cloud size={16} className={form.cloudflareOnly ? 'text-orange-400' : 'text-muted-foreground'} />
                      <div>
                        <p className={`text-xs font-medium ${form.cloudflareOnly ? 'text-orange-400' : 'text-foreground'}`}>Cloudflare Only</p>
                        <p className="text-xs text-muted-foreground">Reject direct origin hits with 421</p>
                      </div>
                    </button>
                    <button type="button" onClick={() => patchField('htaccessEnabled', !form.htaccessEnabled)}
                      className={`flex items-center gap-3 rounded-lg border p-3 text-left transition ${
                        form.htaccessEnabled ? 'border-blue-500/50 bg-blue-500/10' : 'border-border hover:border-foreground/20'
                      }`}>
                      <FileCode size={16} className={form.htaccessEnabled ? 'text-blue-400' : 'text-muted-foreground'} />
                      <div>
                        <p className={`text-xs font-medium ${form.htaccessEnabled ? 'text-blue-400' : 'text-foreground'}`}>.htaccess Import</p>
                        <p className="text-xs text-muted-foreground">Apache mod_rewrite rules</p>
                      </div>
                    </button>
                  </div>
                  {form.blockedPaths && (
                    <div className="text-xs text-muted-foreground">
                      Blocked: <code className="bg-accent px-1 rounded">{form.blockedPaths}</code>
                    </div>
                  )}
                </div>
                )}

                {/* Rarely needed for a new domain, so folded away then. A field the
                    browser refuses on submit has to be visible to be reported. */}
                {form.type !== 'redirect' && (
                <details open={!!editingHost} onInvalidCapture={e => { e.currentTarget.open = true; }} className="group">
                  <summary className="flex cursor-pointer list-none items-center gap-2 rounded-md py-1 text-sm font-medium text-card-foreground hover:text-foreground">
                    <ChevronRight size={14} className="transition-transform group-open:rotate-90" />
                    Cache and compression
                    <span className="text-xs font-normal text-muted-foreground">
                      Cache {form.cacheEnabled ? 'on' : 'off'} · Compression {form.compressionEnabled ? 'on' : 'off'}
                    </span>
                  </summary>
                  <div className="mt-3 space-y-4">
                {/* Cache */}
                {form.type !== 'redirect' && (
                <div className="rounded-lg border border-border bg-card p-4">
                  <div className="flex items-center justify-between">
                    <span className="flex items-center gap-2 text-sm font-medium text-card-foreground"><Database size={14} /> Cache</span>
                    <label className="relative inline-flex cursor-pointer items-center">
                      <input type="checkbox" checked={form.cacheEnabled} onChange={e => patchField('cacheEnabled', e.target.checked)} className="peer sr-only" />
                      <div className="peer h-5 w-9 rounded-full bg-accent after:absolute after:left-[2px] after:top-[2px] after:h-4 after:w-4 after:rounded-full after:bg-slate-400 after:transition-all peer-checked:bg-blue-600 peer-checked:after:translate-x-full peer-checked:after:bg-white" />
                    </label>
                  </div>
                  {form.cacheEnabled && (
                    <div className="mt-3">
                      <FormField label="TTL (seconds)" htmlFor="add-cache-ttl">
                        <input id="add-cache-ttl" type="number" min="0" value={form.cacheTTL} placeholder="server default" onChange={e => patchField('cacheTTL', e.target.value)} className={inputCls} />
                      </FormField>
                    </div>
                  )}
                </div>
                )}

                {/* Compression. On by default — the toggle starts checked and an
                    untouched form sends no compression block at all. */}
                {form.type !== 'redirect' && (
                <div className="rounded-lg border border-border bg-card p-4">
                  <div className="flex items-center justify-between">
                    <span className="flex items-center gap-2 text-sm font-medium text-card-foreground"><Archive size={14} /> Compression</span>
                    <label className="relative inline-flex cursor-pointer items-center">
                      <input type="checkbox" checked={form.compressionEnabled} onChange={e => patchField('compressionEnabled', e.target.checked)} className="peer sr-only" />
                      <div className="peer h-5 w-9 rounded-full bg-accent after:absolute after:left-[2px] after:top-[2px] after:h-4 after:w-4 after:rounded-full after:bg-slate-400 after:transition-all peer-checked:bg-blue-600 peer-checked:after:translate-x-full peer-checked:after:bg-white" />
                    </label>
                  </div>
                  {form.compressionEnabled && (
                    <div className="mt-3 grid gap-3 sm:grid-cols-2">
                      <FormField label="Min size (bytes)" htmlFor="add-compression-min">
                        <input id="add-compression-min" type="number" min="0" value={form.compressionMinSize} onChange={e => patchField('compressionMinSize', e.target.value)} className={inputCls} />
                      </FormField>
                      <FormField label="Algorithms" htmlFor="add-compression-alg">
                        <input id="add-compression-alg" type="text" placeholder="br, gzip" value={form.compressionAlgorithms} onChange={e => patchField('compressionAlgorithms', e.target.value)} className={inputCls} />
                      </FormField>
                      <FormField label="Types" htmlFor="add-compression-types">
                        <input id="add-compression-types" type="text" placeholder="text/html, text/css, application/javascript" value={form.compressionTypes} onChange={e => patchField('compressionTypes', e.target.value)} className={inputCls} />
                      </FormField>
                      <p className="sm:col-span-2 text-xs text-muted-foreground">
                        Leave algorithms empty for both (brotli preferred). Responses
                        smaller than the minimum size are sent uncompressed.
                      </p>
                    </div>
                  )}
                </div>
                )}
                  </div>
                </details>
                )}

                {/* Submit */}
                <div className="sticky -bottom-4 z-10 -mx-4 -mb-4 space-y-3 border-t border-border bg-background px-4 py-4 sm:-bottom-6 sm:-mx-6 sm:-mb-6 sm:px-6">
                {dialogError}
                <div className="flex justify-end gap-3">
                  <button type="button" onClick={() => { setShowAdd(false); setEditingHost(null); setPhpCustomInput(false); }}
                    className="rounded-md bg-accent px-4 py-2 text-sm font-medium text-card-foreground transition hover:bg-accent-hover">
                    Cancel
                  </button>
                  <button type="submit" disabled={submitting || !form.host.trim() || (form.type === 'php' && phpInstalls.filter(p => p.sapi !== 'cli').length === 0)}
                    className="rounded-md bg-blue-600 px-4 py-2 text-sm font-medium text-white transition hover:bg-blue-700 disabled:cursor-not-allowed disabled:opacity-50">
                    {submitting ? (editingHost ? 'Updating...' : 'Adding...') : (editingHost ? 'Update Domain' : form.type === 'redirect' ? 'Add Redirect' : 'Add Domain')}
                  </button>
                </div>
                </div>
              </form>
            )}
            </div>
          </div>
        </div>
      )}

      {showRedirect && (
        <div className="fixed inset-0 z-50 flex items-start justify-center overflow-y-auto py-10">
          <div className="absolute inset-0 bg-black/60" onClick={() => setShowRedirect(false)} />
          <div className="relative z-10 w-full max-w-lg rounded-xl border border-border bg-background p-6 shadow-2xl">
            <div className="mb-5 flex items-center justify-between">
              <h2 className="text-lg font-bold text-foreground">Add Redirect</h2>
              <button onClick={() => setShowRedirect(false)} className="rounded-md p-1 text-muted-foreground hover:text-foreground">
                <X size={18} />
              </button>
            </div>
            <form onSubmit={handleAddRedirectDomain} className="space-y-4">
              <FormField label="Domain" htmlFor="redirect-base-host">
                <input
                  id="redirect-base-host"
                  value={redirectForm.baseHost}
                  onChange={e => setRedirectForm(prev => ({ ...prev, baseHost: stripLeadingWWW(e.target.value) }))}
                  placeholder="old-domain.com"
                  required
                  autoFocus
                  className={inputCls}
                />
              </FormField>
              <FormField label="Redirect To" htmlFor="redirect-target-host">
                <select
                  id="redirect-target-host"
                  value={redirectForm.targetHost}
                  onChange={e => setRedirectForm(prev => ({ ...prev, targetHost: e.target.value }))}
                  required
                  className={selectCls}
                >
                  <option value="" disabled>Select main domain</option>
                  {domains.filter(d => d.type !== 'redirect').map(d => (
                    <option key={d.host} value={d.host}>{d.host}</option>
                  ))}
                </select>
              </FormField>
              <div>
                <label className="mb-2 block text-xs font-medium text-muted-foreground">Status Code</label>
                <div className="grid grid-cols-2 gap-2">
                  {[
                    { code: '301', label: 'Permanent' },
                    { code: '302', label: 'Temporary' },
                  ].map(item => (
                    <button
                      key={item.code}
                      type="button"
                      onClick={() => setRedirectForm(prev => ({ ...prev, code: item.code }))}
                      className={`rounded-lg border p-3 text-center transition ${redirectForm.code === item.code ? 'border-blue-500/50 bg-blue-500/10 ring-1 ring-blue-500/30' : 'border-border hover:border-foreground/20'}`}
                    >
                      <p className={`text-sm font-bold ${redirectForm.code === item.code ? 'text-blue-400' : 'text-foreground'}`}>{item.code}</p>
                      <p className="text-[10px] text-muted-foreground">{item.label}</p>
                    </button>
                  ))}
                </div>
              </div>
              {dialogError}
              <div className="flex justify-end gap-3 pt-2">
                <button type="button" onClick={() => setShowRedirect(false)}
                  className="rounded-md bg-accent px-4 py-2 text-sm font-medium text-card-foreground transition hover:bg-accent-hover">
                  Cancel
                </button>
                <button type="submit" disabled={submitting || !redirectForm.baseHost.trim() || !redirectForm.targetHost}
                  className="rounded-md bg-blue-600 px-4 py-2 text-sm font-medium text-white transition hover:bg-blue-700 disabled:cursor-not-allowed disabled:opacity-50">
                  {submitting ? 'Adding...' : 'Add Redirect'}
                </button>
              </div>
            </form>
          </div>
        </div>
      )}
      {/* Pin Code Modal */}
      <PinModal
        open={pinModalOpen}
        title="Delete Domain"
        message={`Enter pin code to delete "${pendingDeleteHost}".`}
        onCancel={() => { setPinModalOpen(false); clearPinCode(); }}
        onConfirm={(pin) => {
          setPinModalOpen(false);
          setPinCode(pin);
          handleDelete(pendingDeleteHost);
        }}
      />
    </div>
  );
}

/* ------------------------------------------------------------------ */
/*  Domain row + inline detail                                         */
/* ------------------------------------------------------------------ */

interface DomainRowProps {
  domain: DomainData;
  isExpanded: boolean;
  detail: DomainDetail | null;
  detailLoading: boolean;
  certInfo: CertInfo | null;
  health: DomainHealth | null;
  aliasHealth: Record<string, DomainHealth | null>;
  confirmDelete: string | null;
  purgingHost: string | null;
  cleanupOnDelete: boolean;
  forceUpdating: boolean;
  onToggle: () => void;
  onEdit: (host: string) => void;
  onDelete: (host: string) => void | Promise<void>;
  onConfirmDelete: (host: string | null) => void;
  onPurge: (host: string) => void | Promise<void>;
  onToggleForceSSL: (domain: DomainData) => void | Promise<void>;
  onAddRedirect: (targetHost?: string) => void;
  onCleanupChange: (value: boolean) => void;
}

function DomainRow({
  domain: d,
  isExpanded,
  detail,
  detailLoading,
  certInfo,
  health,
  aliasHealth,
  confirmDelete,
  purgingHost,
  cleanupOnDelete,
  forceUpdating,
  onToggle,
  onEdit,
  onDelete,
  onConfirmDelete,
  onPurge,
  onToggleForceSSL,
  onAddRedirect,
  onCleanupChange,
}: DomainRowProps) {
  const isHealthy = health?.status === 'up';
  const mainHost = d.main_host || (d.canonical_host === 'www' ? `www.${d.host}` : d.host);

  return (
    <>
      {/* Main row */}
      <tr
        onClick={onToggle}
        className={`cursor-pointer border-b border-border/50 text-card-foreground transition hover:bg-accent/30 ${isExpanded ? 'bg-accent/20' : ''}`}
      >
        <td className="px-3 py-3 text-muted-foreground">
          {isExpanded ? <ChevronDown size={14} /> : <ChevronRight size={14} />}
        </td>
        <td className="px-5 py-3">
          <div className="flex items-center gap-2">
            {health ? (
              <span className={`inline-block h-2.5 w-2.5 rounded-full shrink-0 ${
                isHealthy ? 'bg-emerald-400' : healthWord(health) === 'Error' ? 'bg-amber-400' : 'bg-red-400 animate-pulse'
              }`} title={healthTitle(health)} />
            ) : (
              <span className="inline-block h-2.5 w-2.5 rounded-full bg-slate-500 shrink-0" title="Health unknown" />
            )}
            <div className="min-w-0">
              <span className="block font-medium">{d.host}</span>
              {d.type !== 'redirect' && mainHost !== d.host && (
                <span className="block truncate text-xs text-muted-foreground">
                  Main: <span className="font-mono">{mainHost}</span>
                </span>
              )}
            </div>
            <RouterLink to={`/domains/${encodeURIComponent(d.host)}`} onClick={e => e.stopPropagation()}
              className="rounded px-1.5 py-0.5 text-xs font-medium text-blue-400 hover:bg-blue-500/10 flex items-center gap-0.5"
              title="Manage domain">
              Manage <ExternalLink size={11} />
            </RouterLink>
          </div>
        </td>
        <td className="px-5 py-3"><TypeBadge type={d.type} /></td>
        <td className="px-5 py-3">
          <div className="flex items-center gap-1.5">
            <SslBadge ssl={d.ssl} />
            {d.cloudflare_only && (
              <span className="inline-flex items-center gap-1 rounded-full bg-orange-500/15 px-2 py-0.5 text-[10px] font-medium text-orange-400" title="Only Cloudflare IP ranges can reach this origin">
                <Cloud size={10} /> CF only
              </span>
            )}
            <button
              onClick={e => { e.stopPropagation(); onToggleForceSSL(d); }}
              disabled={d.ssl === 'off' || forceUpdating}
              className={`relative h-5 w-9 rounded-full transition disabled:cursor-not-allowed disabled:opacity-50 ${d.force_ssl && d.ssl !== 'off' ? 'bg-emerald-500' : 'bg-muted-foreground/50'}`}
              title={d.ssl === 'off' ? 'Enable SSL mode first' : 'Force SSL'}
              aria-pressed={d.force_ssl && d.ssl !== 'off'}
            >
              <span className={`absolute top-0.5 h-4 w-4 rounded-full bg-white shadow transition ${d.force_ssl && d.ssl !== 'off' ? 'left-[18px]' : 'left-0.5'}`} />
            </button>
            <span className={`text-xs ${d.force_ssl && d.ssl !== 'off' ? 'text-emerald-400' : 'text-muted-foreground'}`}>Force</span>
          </div>
        </td>
        <td className="px-5 py-3 font-mono text-xs text-muted-foreground">{d.ip || 'shared'}</td>
        <td className="px-5 py-3">
          {health ? (
            <div className="flex items-center gap-1.5">
              <HealthStatus health={health} />
            </div>
          ) : (
            <span className="inline-block h-2 w-2 rounded-full bg-slate-600" title="Checking..." />
          )}
        </td>
        <td className="px-5 py-3">
          {confirmDelete === d.host ? (
            <div className="flex flex-col items-end gap-1.5" onClick={e => e.stopPropagation()}>
              <label className="flex items-center gap-1.5 text-[10px] text-muted-foreground">
                <input type="checkbox" checked={cleanupOnDelete} onChange={e => onCleanupChange(e.target.checked)}
                  className="rounded border-border bg-card text-red-600" />
                Also delete {d.root ? <span className="font-mono">{d.root.replace(/\/public_html\/?$/, '')}</span> : 'site files'}, PHP worker and SFTP user (databases are kept)
              </label>
              <div className="flex items-center gap-2">
                <button onClick={() => onDelete(d.host)} className="rounded bg-red-600 px-2 py-1 text-xs font-medium text-white transition hover:bg-red-700">Delete</button>
                <button onClick={() => onConfirmDelete(null)} className="rounded bg-accent px-2 py-1 text-xs font-medium text-card-foreground transition hover:bg-accent-hover">Cancel</button>
              </div>
            </div>
          ) : (
            <div className="flex items-center gap-1">
              {d.type !== 'redirect' && (
                <button
                  onClick={e => { e.stopPropagation(); onAddRedirect(d.host); }}
                  className="rounded p-1.5 text-muted-foreground transition hover:bg-blue-500/10 hover:text-blue-400"
                  title="Add www redirect"
                >
                  <ArrowRight size={14} />
                </button>
              )}
              <button
                onClick={e => { e.stopPropagation(); onEdit(d.host); }}
                className="rounded p-1.5 text-muted-foreground transition hover:bg-blue-500/10 hover:text-blue-400"
                title="Edit domain"
              >
                <Pencil size={14} />
              </button>
              {!/^(localhost|127\.0\.0\.1)(:\d+)?$/.test(d.host) && (
                <button
                  onClick={e => { e.stopPropagation(); onConfirmDelete(d.host); }}
                  className="rounded p-1.5 text-muted-foreground transition hover:bg-red-500/10 hover:text-red-400"
                  title="Delete domain"
                >
                  <Trash2 size={14} />
                </button>
              )}
            </div>
          )}
        </td>
      </tr>

      {/* Expanded detail panel */}
      {isExpanded && (
        <tr>
          <td colSpan={7} className="border-b border-border bg-background/60 p-0">
            <div className="px-6 py-5">
              {detailLoading ? (
                <div className="flex items-center gap-2 py-6 text-sm text-muted-foreground">
                  <RefreshCw size={14} className="animate-spin" />
                  Loading domain details...
                </div>
              ) : detail ? (
                <DomainDetailPanel detail={detail} aliasHealth={aliasHealth} certInfo={certInfo} purgingHost={purgingHost} onPurge={onPurge} onDelete={onDelete} onConfirmDelete={onConfirmDelete} confirmDelete={confirmDelete} />
              ) : (
                <p className="py-4 text-sm text-muted-foreground">Could not load domain details.</p>
              )}
            </div>
          </td>
        </tr>
      )}
    </>
  );
}

/* ------------------------------------------------------------------ */
/*  Domain detail panel (rendered inside expanded row)                  */
/* ------------------------------------------------------------------ */

interface DomainDetailPanelProps {
  detail: DomainDetail;
  aliasHealth: Record<string, DomainHealth | null>;
  certInfo: CertInfo | null;
  purgingHost: string | null;
  onPurge: (host: string) => void;
  onDelete: (host: string) => void;
  onConfirmDelete: (host: string | null) => void;
  confirmDelete: string | null;
}

function DomainDetailPanel({ detail, aliasHealth, certInfo, purgingHost, onPurge }: DomainDetailPanelProps) {
  return (
    <div className="space-y-4">
      {/* Quick actions bar */}
      <div className="flex items-center gap-3">
        {detail.type !== 'redirect' && (
          <button
            onClick={() => onPurge(detail.host)}
            disabled={purgingHost === detail.host}
            className="flex items-center gap-1.5 rounded-md bg-amber-600/15 px-3 py-1.5 text-xs font-medium text-amber-400 transition hover:bg-amber-600/25 disabled:opacity-50"
          >
            <Zap size={12} />
            {purgingHost === detail.host ? 'Purging...' : 'Purge Cache'}
          </button>
        )}
        <span className="text-xs text-muted-foreground">Host: <span className="font-mono text-card-foreground">{detail.host}</span></span>
        {detail.type !== 'redirect' && detail.aliases && detail.aliases.length > 0 && (
          <div className="flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
            <span>Extra hosts:</span>
            {detail.aliases.map(alias => {
              const h = aliasHealth[normalizeAlias(alias)];
              const up = h?.status === 'up';
              return (
                <span
                  key={alias}
                  className="inline-flex items-center gap-1 rounded bg-accent px-1.5 py-0.5 font-mono text-[10px] text-card-foreground"
                  title={h ? (up ? `Up (${h.ms}ms)` : `Down: ${h.error || h.status}`) : 'Health pending'}
                >
                  <span className={`h-1.5 w-1.5 rounded-full ${h ? (up ? 'bg-emerald-400' : 'bg-red-400') : 'bg-slate-500'}`} />
                  {alias}
                  {h && <span className="text-muted-foreground">{h.ms}ms</span>}
                </span>
              );
            })}
          </div>
        )}
      </div>

      {detail.type !== 'redirect' && !detail.host.startsWith('*.') && <DomainPreviewCard host={detail.host} />}

      {/* Info cards grid */}
      <div className="grid grid-cols-1 gap-4 md:grid-cols-2 lg:grid-cols-3">

        {/* SSL card */}
        <InfoCard icon={<Lock size={16} />} title="SSL / TLS">
          <DetailRow label="Mode" value={<SslBadge ssl={detail.ssl?.mode ?? 'off'} />} />
          <DetailRow label="Force SSL" value={
            detail.ssl?.force_ssl && detail.ssl?.mode !== 'off'
              ? <span className="text-emerald-400">301 to HTTPS</span>
              : <span className="text-muted-foreground">Off</span>
          } />
          {certInfo ? (
            <>
              <DetailRow label="Status" value={
                <span className={`inline-flex items-center gap-1 text-xs ${certInfo.status === 'active' ? 'text-emerald-400' : 'text-amber-400'}`}>
                  {certInfo.status === 'active' ? <CheckCircle size={10} /> : <AlertTriangle size={10} />}
                  {certInfo.status}
                </span>
              } />
              <DetailRow label="Issuer" value={certInfo.issuer || '--'} />
            </>
          ) : (
            <DetailRow label="Certificate" value={<span className="text-muted-foreground">No cert info</span>} />
          )}
        </InfoCard>

        {detail.type !== 'redirect' && (
          <>
            {/* Cache card */}
            <InfoCard icon={<Database size={16} />} title="Cache">
              {detail.cache ? (
                <>
                  <DetailRow label="Enabled" value={
                    <span className={`inline-flex items-center gap-1 text-xs ${detail.cache.enabled ? 'text-emerald-400' : 'text-muted-foreground'}`}>
                      {detail.cache.enabled ? <CheckCircle size={10} /> : <XCircle size={10} />}
                      {detail.cache.enabled ? 'Yes' : 'No'}
                    </span>
                  } />
                  <DetailRow label="TTL" value={detail.cache.ttl ? `${detail.cache.ttl}s` : 'server default'} />
                  {detail.cache.rules && detail.cache.rules.length > 0 && (
                    <div className="mt-2 space-y-1">
                      <span className="text-xs font-medium uppercase text-muted-foreground">Rules</span>
                      {detail.cache.rules.map((r, i) => (
                        <div key={i} className="flex items-center gap-2 text-xs">
                          <span className="font-mono text-muted-foreground">{r.match}</span>
                          {r.bypass ? (
                            <span className="rounded bg-red-500/15 px-1.5 py-0.5 text-red-400">bypass</span>
                          ) : (
                            <span className="rounded bg-emerald-500/15 px-1.5 py-0.5 text-emerald-400">{r.ttl ? `TTL:${r.ttl}s` : r.cache_control || 'default TTL'}</span>
                          )}
                        </div>
                      ))}
                    </div>
                  )}
                </>
              ) : (
                <p className="text-xs text-muted-foreground">Not configured</p>
              )}
            </InfoCard>

            {/* Security card */}
            <InfoCard icon={<Shield size={16} />} title="Security">
              {detail.security ? (
                <>
                  <DetailRow label="WAF" value={
                    <span className={`inline-flex items-center gap-1 text-xs ${detail.security.waf?.enabled ? 'text-emerald-400' : 'text-muted-foreground'}`}>
                      {detail.security.waf?.enabled ? <CheckCircle size={10} /> : <XCircle size={10} />}
                      {detail.security.waf?.enabled ? 'Enabled' : 'Disabled'}
                    </span>
                  } />
                  {detail.security.rate_limit && (
                    <DetailRow label="Rate Limit" value={`${detail.security.rate_limit.requests}/${detail.security.rate_limit.window}`} />
                  )}
                  {detail.security.blocked_paths && detail.security.blocked_paths.length > 0 && (
                    <div className="mt-2 space-y-1">
                      <span className="text-xs font-medium uppercase text-muted-foreground">Blocked Paths</span>
                      <div className="flex flex-wrap gap-1">
                        {detail.security.blocked_paths.map(p => (
                          <span key={p} className="rounded bg-red-500/15 px-1.5 py-0.5 font-mono text-xs text-red-400">{p}</span>
                        ))}
                      </div>
                    </div>
                  )}
                </>
              ) : (
                <p className="text-xs text-muted-foreground">Not configured</p>
              )}
            </InfoCard>
          </>
        )}

        {/* PHP card (only for php type) */}
        {detail.type === 'php' && detail.php && (
          <InfoCard icon={<FileCode size={16} />} title="PHP / FPM">
            <DetailRow label="FPM Address" value={<span className="font-mono">{detail.php.fpm_address}</span>} />
            <DetailRow label="Timeout" value={formatDurationValue(detail.php.timeout)} />
            <DetailRow label="Upload Max" value={formatByteSize(detail.php.max_upload)} />
            {detail.php.index_files && detail.php.index_files.length > 0 && (
              <DetailRow label="Index Files" value={detail.php.index_files.join(', ')} />
            )}
            {detail.htaccess && (
              <DetailRow label=".htaccess" value={
                <span className={`text-xs ${detail.htaccess.mode === 'import' ? 'text-emerald-400' : 'text-muted-foreground'}`}>
                  {detail.htaccess.mode === 'import' ? 'Enabled' : 'Disabled'}
                </span>
              } />
            )}
          </InfoCard>
        )}

        {/* Proxy card (only for proxy type) */}
        {detail.type === 'proxy' && detail.proxy && (
          <InfoCard icon={<Link size={16} />} title="Reverse Proxy">
            <DetailRow label="Algorithm" value={detail.proxy.algorithm || '--'} />
            {detail.proxy.health_check && (
              <>
                <DetailRow label="Health Path" value={detail.proxy.health_check.path || '--'} />
                <DetailRow label="Check Interval" value={detail.proxy.health_check.interval || '--'} />
              </>
            )}
            {detail.proxy.upstreams && detail.proxy.upstreams.length > 0 && (
              <div className="mt-2 space-y-1">
                <span className="text-xs font-medium uppercase text-muted-foreground">Upstreams</span>
                {detail.proxy.upstreams.map((u, i) => (
                  <div key={i} className="flex items-center gap-2 text-xs">
                    <Server size={10} className="text-orange-400" />
                    <span className="font-mono text-card-foreground">{u.address}</span>
                  </div>
                ))}
              </div>
            )}
          </InfoCard>
        )}

        {/* Redirect card (only for redirect type) */}
        {detail.type === 'redirect' && detail.redirect && (
          <InfoCard icon={<ArrowRight size={16} />} title="Redirect">
            <DetailRow label="Target" value={<span className="font-mono">{detail.redirect.target}</span>} />
            <DetailRow label="Status Code" value={
              <span className="rounded bg-slate-500/15 px-1.5 py-0.5 font-mono text-xs text-card-foreground">{detail.redirect.status}</span>
            } />
          </InfoCard>
        )}
      </div>
    </div>
  );
}
