import { useState, useEffect, useCallback, useRef } from 'react';
import {
  ShieldCheck,
  ShieldOff,
  Plus,
  Trash2,
  RefreshCw,
  CheckCircle,
  XCircle,
  Power,
  ArrowUp,
  ArrowDown,
} from 'lucide-react';
import {
  fetchFirewall,
  firewallAllow,
  firewallDeny,
  firewallDeleteRule,
  firewallMoveRule,
  firewallEnable,
  firewallDisable,
  firewallConfirm,
  type FirewallStatus,
  type FirewallRule,
} from '@/lib/api';
import { useConfirm } from '@/components/useConfirm';
import AutoBlockPanel from '@/components/AutoBlockPanel';
import { useLoadEffect } from '@/hooks/useLoadEffect';

/** Autoblock denys are managed in AutoBlockPanel — hide them from the rules table. */
function isAutoblockRule(r: FirewallRule): boolean {
  return (r.from || '').includes('uwas-autoblock') || (r.comment || '').includes('uwas-autoblock');
}

/** True when a and b are the same rule — identity fields, number excluded
 *  (numbers are list positions that renumber whenever the list changes). */
function sameFirewallRule(a: FirewallRule, b: FirewallRule): boolean {
  return a.action === b.action && a.from === b.from && a.to === b.to
    && a.port === b.port && a.proto === b.proto && (a.v6 ?? false) === (b.v6 ?? false);
}

export default function Firewall() {
  const { confirmAction } = useConfirm();
  const [fw, setFw] = useState<FirewallStatus | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [status, setStatus] = useState('');
  const [toggling, setToggling] = useState(false);

  // Add rule form
  const [port, setPort] = useState('');
  const [proto, setProto] = useState('tcp');
  const [from, setFrom] = useState('');
  // Why the rule exists, stored as the ufw rule comment (#139).
  const [comment, setComment] = useState('');
  const [action, setAction] = useState<'allow' | 'deny'>('allow');
  const [adding, setAdding] = useState(false);
  const [moving, setMoving] = useState<number | null>(null);

  // Delete confirmation
  const [confirmDelete, setConfirmDelete] = useState<FirewallRule | null>(null);
  const [deleting, setDeleting] = useState(false);
  const [showV6, setShowV6] = useState(false);

  // Requests overlap (1s rollback poll vs. post-action refresh); a response
  // older than one already applied is dropped so stale state cannot come back.
  const reqSeq = useRef(0);
  const appliedSeq = useRef(0);

  const load = useCallback(async () => {
    const seq = ++reqSeq.current;
    try {
      const result = await fetchFirewall();
      if (seq < appliedSeq.current) return;
      appliedSeq.current = seq;
      setFw(result);
      setError('');
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setLoading(false);
    }
  }, []);

  useLoadEffect(load);

  useEffect(() => {
    if (!fw?.rollback_pending) return;
    const id = window.setInterval(load, 1000);
    return () => window.clearInterval(id);
  }, [fw?.rollback_pending, load]);

  useEffect(() => {
    if (!status) return;
    const id = window.setTimeout(() => setStatus(s => s === status ? '' : s), 4000);
    return () => window.clearTimeout(id);
  }, [status]);

  const handleToggle = async () => {
    if (!fw) return;

    if (fw.active) {
      const ok = await confirmAction({
        title: 'Disable the firewall?',
        message: 'Every listening service on this server will be reachable from the internet, including SSH, databases, and any internal admin ports. This is rarely what you want on a production server.',
        confirmLabel: 'Disable firewall',
        variant: 'danger',
      });
      if (!ok) {
        return;
      }
    } else {
      const rules = fw.rules ?? [];
      const hasSSH = rules.some(r =>
        r.action.toLowerCase() === 'allow' &&
        (r.port === '22' || r.port === '22/tcp' || /\b22\b/.test(r.port || '')),
      );
      if (!hasSSH) {
        const ok = await confirmAction({
          title: 'Enable the firewall?',
          message: 'UWAS will first allow its own ports (SSH 22 and any other port sshd is configured on, HTTP 80, HTTPS 443/tcp + 443/udp for QUIC, and the admin port), set default incoming deny (policy — not a numbered rule), then turn the firewall on with a 60-second safety timer. Duplicate allow rules are skipped.',
          confirmLabel: 'Enable firewall',
        });
        if (!ok) {
          return;
        }
      }
    }

    setToggling(true);
    setError('');
    setStatus('');
    try {
      if (fw.active) {
        await firewallDisable();
        setStatus('Firewall disabled.');
      } else {
        const res = await firewallEnable();
        setStatus(
          res.rollback_seconds
            ? `Firewall enabled. Auto-disables in ${res.rollback_seconds}s unless you confirm access below.`
            : 'Firewall enabled.',
        );
      }
      await load();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setToggling(false);
    }
  };

  const handleConfirmRollback = async () => {
    try {
      await firewallConfirm();
      setStatus('Firewall confirmed — it will stay enabled.');
      await load();
    } catch (e) {
      setError((e as Error).message);
    }
  };

  const handleAddRule = async () => {
    const p = port.trim();
    const src = from.trim();
    if (!p && !src && action === 'allow') {
      // Allow any/any opens the host completely — require an explicit source or port.
      setError('Specify a port and/or source IP for allow rules (empty both = open everything)');
      return;
    }
    if (p) {
      const portRangeRe = /^(\d{1,5})(:\d{1,5})?$/;
      const match = p.match(portRangeRe);
      if (match) {
        const num = parseInt(match[1]);
        if (num < 1 || num > 65535) { setError('Port must be between 1 and 65535'); return; }
        if (match[2]) {
          const end = parseInt(match[2].slice(1));
          if (end < 1 || end > 65535 || end <= num) { setError('Invalid port range'); return; }
        }
      } else if (!/^(any|all|\*)$/i.test(p)) {
        setError('Port must be a number, range, or empty/any');
        return;
      }
    }
    if (src && !/^[\d.:a-fA-F/]+$/.test(src)) {
      setError('Source must be an IP or CIDR (e.g. 203.0.113.10 or 10.0.0.0/8)');
      return;
    }
    setAdding(true);
    setError('');
    setStatus('');
    try {
      const protoParam = proto === 'both' ? undefined : proto;
      const portParam = !p || /^(any|all|\*)$/i.test(p) ? '' : p;
      if (action === 'allow') {
        await firewallAllow(portParam, protoParam, src || undefined, comment.trim() || undefined);
      } else {
        await firewallDeny(portParam, protoParam, src || undefined, comment.trim() || undefined);
      }
      setPort('');
      setFrom('');
      setComment('');
      setStatus(`Rule added: ${action} ${portParam || 'any'}/${portParam ? proto : 'any'}${src ? ` from ${src}` : ''}`);
      await load();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setAdding(false);
    }
  };

  // One click for the UWAS web ports the active firewall does not allow
  // (#174): HTTPS timed out from outside with no hint in the panel.
  const [allowingWeb, setAllowingWeb] = useState(false);
  const handleAllowWebPorts = async () => {
    const missing = fw?.missing_web_ports ?? [];
    if (missing.length === 0) return;
    setAllowingWeb(true);
    setError('');
    setStatus('');
    try {
      for (const spec of missing) {
        const [p, pr] = spec.split('/');
        await firewallAllow(p, pr || 'tcp');
      }
      setStatus(`Allowed ${missing.join(', ')}`);
      await load();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setAllowingWeb(false);
    }
  };

  // ufw adds each rule for any source twice, for IPv4 and IPv6, and the IPv6 half
  // is hidden at first. Deleting the visible half alone left the port open there.
  const hasHiddenIPv6 = (r: FirewallRule, list: FirewallRule[]) =>
    !showV6 && !r.v6 && r.number > 0 && list.some(x => sameFirewallRule({ ...r, v6: true }, x));

  const handleDeleteRule = async (loaded: FirewallRule) => {
    // Rules staged while the firewall is off all have number 0; those are
    // found by their content (F73218).
    const num = loaded.number;
    const label = num > 0 ? `Rule #${num}` : 'Rule';
    setDeleting(true);
    setError('');
    setStatus('');
    try {
      // Firewall rule numbers are list POSITIONS — they renumber whenever a
      // rule above is added or removed — and this page loads the list once
      // and never polls. A stale number (second tab, CLI firewall change;
      // the PIN prompt widens the window) would delete whatever rule now
      // sits at that number. Verify the number still maps to the same rule
      // right before deleting; refuse and refresh when it does not.
      const fresh = await fetchFirewall();
      const freshRule = fresh.rules?.find(r => r.number === num && (num > 0 || sameFirewallRule(loaded, r)));
      const same = !!freshRule && sameFirewallRule(loaded, freshRule);
      if (!same) {
        setConfirmDelete(null);
        setStatus(`${label} changed — list refreshed, review and try again.`);
        await load();
        return;
      }
      if (hasHiddenIPv6(loaded, fresh.rules ?? [])) await firewallDeleteRule(num, freshRule, true);
      else await firewallDeleteRule(num, freshRule);
      setConfirmDelete(null);
      setStatus(`${label} deleted.`);
      await load();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setDeleting(false);
    }
  };

  const handleMove = async (num: number, direction: 'up' | 'down') => {
    setMoving(num);
    setError('');
    try {
      // Same positional-number hazard as handleDeleteRule: rule numbers
      // renumber when the list changes and this page does not poll — a
      // stale number moves whichever rule now holds it, reordering
      // first-match filtering precedence. Verify, then act.
      const loaded = (fw?.rules ?? []).find(r => r.number === num);
      const fresh = await fetchFirewall();
      const freshRule = fresh.rules?.find(r => r.number === num);
      if (!loaded || !freshRule || !sameFirewallRule(loaded, freshRule)) {
        setStatus(`Rule #${num} changed — list refreshed, review and try again.`);
        await load();
        return;
      }
      await firewallMoveRule(num, direction, freshRule);
      await load();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setMoving(null);
    }
  };

  const rules: FirewallRule[] = fw?.rules ?? [];
  const filteredRules = rules.filter(r => (showV6 || !r.v6) && !isAutoblockRule(r));
  const v6Count = rules.filter(r => r.v6 && !isAutoblockRule(r)).length;
  const autoblockHidden = rules.filter(r => !r.v6 && isAutoblockRule(r)).length;

  if (loading) {
    return (
      <div className="flex h-96 items-center justify-center text-muted-foreground">Loading firewall status...</div>
    );
  }

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-foreground">Firewall</h1>
          <p className="text-sm text-muted-foreground">
            Manage firewall rules{fw?.backend ? ` (backend: ${fw.backend})` : ''} — allows above port denies; use arrows to reorder
          </p>
        </div>
        <button
          onClick={load}
          className="flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent"
        >
          <RefreshCw size={14} /> Refresh
        </button>
      </div>

      {error && (
        <div className="flex items-center gap-2 rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">
          <XCircle size={14} /> {error}
        </div>
      )}
      {status && (
        <div className="flex items-center gap-2 rounded-md bg-emerald-500/10 px-4 py-3 text-sm text-emerald-400">
          <CheckCircle size={14} /> {status}
        </div>
      )}

      {fw?.rollback_pending && (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-md border border-amber-500/40 bg-amber-500/10 px-4 py-3">
          <div className="flex items-center gap-2 text-sm text-amber-400">
            <Power size={16} />
            <span>
              Firewall just enabled. It will <strong>auto-disable in {fw.rollback_seconds ?? 0}s</strong> unless you
              confirm you still have access — so a lockout fixes itself.
            </span>
          </div>
          <button
            onClick={handleConfirmRollback}
            className="flex items-center gap-1.5 rounded-md bg-primary px-3 py-2 text-sm font-medium text-primary-foreground hover:bg-primary-hover"
          >
            <CheckCircle size={14} /> I still have access — keep it on
          </button>
        </div>
      )}

      <div className="flex flex-wrap items-center justify-between gap-4 rounded-lg border border-border bg-card p-5">
        <div className="flex items-center gap-4">
          {fw?.active ? (
            <div className="flex items-center gap-2">
              <ShieldCheck size={24} className="text-emerald-400" />
              <div>
                <p className="text-sm font-semibold text-emerald-400">Firewall Active</p>
                <p className="text-xs text-muted-foreground">
                  {filteredRules.length} rules shown
                  {v6Count > 0 && !showV6 ? ` (${v6Count} IPv6 hidden)` : ''}
                  {autoblockHidden > 0 ? ` (${autoblockHidden} auto-block in the panel below)` : ''}
                </p>
              </div>
            </div>
          ) : !fw ? (
            <div className="flex items-center gap-2">
              <ShieldOff size={24} className="text-muted-foreground" />
              <div>
                <p className="text-sm font-semibold text-muted-foreground">Firewall status unavailable</p>
                <p className="text-xs text-muted-foreground">The status request failed — press Refresh to retry.</p>
              </div>
            </div>
          ) : (
            <div className="flex items-center gap-2">
              <ShieldOff size={24} className="text-amber-400" />
              <div>
                <p className="text-sm font-semibold text-amber-400">Firewall Inactive</p>
                <p className="text-xs text-muted-foreground">
                  {fw?.staged
                    ? `${filteredRules.length} rule(s) staged — applied when you enable`
                    : 'No rules are being enforced'}
                  {v6Count > 0 && !showV6 ? ` (${v6Count} IPv6 hidden)` : ''}
                  {autoblockHidden > 0 ? ` (${autoblockHidden} auto-block in the panel below)` : ''}
                </p>
              </div>
            </div>
          )}
        </div>
        <button
          onClick={handleToggle}
          disabled={toggling || !fw}
          className={`flex items-center gap-2 rounded-md px-4 py-2 text-sm font-medium transition disabled:opacity-50 ${
            fw?.active
              ? 'text-red-400 hover:bg-red-500/15'
              : 'bg-primary text-primary-foreground hover:bg-primary-hover'
          }`}
        >
          {toggling ? (
            <RefreshCw size={14} className="animate-spin" />
          ) : (
            <Power size={14} />
          )}
          {fw?.active ? 'Disable Firewall' : 'Enable Firewall'}
        </button>
      </div>

      {fw?.active && (fw.missing_web_ports?.length ?? 0) > 0 && (
        <div className="flex flex-col gap-3 rounded-md border border-amber-500/30 bg-amber-500/10 px-4 py-3 text-sm text-amber-400 sm:flex-row sm:items-center sm:justify-between">
          <span>
            UWAS serves sites on <span className="font-mono">{fw.missing_web_ports!.join(', ')}</span>, but the firewall has no
            rule allowing {fw.missing_web_ports!.length === 1 ? 'it' : 'them'} from anywhere. Visitors cannot reach those ports.
          </span>
          <button onClick={handleAllowWebPorts} disabled={allowingWeb}
            className="shrink-0 rounded-md bg-primary px-3 py-2 text-sm font-medium text-primary-foreground hover:bg-primary-hover disabled:opacity-50">
            {allowingWeb ? 'Allowing...' : `Allow ${fw.missing_web_ports!.join(', ')}`}
          </button>
        </div>
      )}

      <div className="rounded-lg border border-border bg-card p-5">
        <div className="mb-4 flex items-center gap-2">
          <Plus size={16} className="text-muted-foreground" />
          <h2 className="text-base font-semibold text-foreground">Add Rule</h2>
        </div>

        <div className="flex flex-col gap-4">
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
            <div>
              <label htmlFor="firewall-port" className="mb-1.5 block text-xs font-medium text-muted-foreground">Port</label>
              <input id="firewall-port"
                type="text"
                value={port}
                onChange={e => setPort(e.target.value)}
                placeholder="empty = any port"
                className="w-full rounded-md border border-border bg-background px-3 py-2.5 text-sm text-foreground outline-none focus:border-brand"
              />
            </div>

            <div>
              <label htmlFor="firewall-source-ip-cidr" className="mb-1.5 block text-xs font-medium text-muted-foreground">Source IP / CIDR</label>
              <input id="firewall-source-ip-cidr"
                type="text"
                value={from}
                onChange={e => setFrom(e.target.value)}
                placeholder="Anywhere (leave empty) or 203.0.113.10"
                className="w-full rounded-md border border-border bg-background px-3 py-2.5 text-sm font-mono text-foreground outline-none focus:border-brand"
              />
            </div>

            <div>
              <label htmlFor="fw-comment" className="mb-1.5 block text-xs font-medium text-muted-foreground">Comment</label>
              <input
                id="fw-comment"
                type="text"
                value={comment}
                maxLength={120}
                onChange={e => setComment(e.target.value)}
                placeholder="Why this rule exists (optional)"
                className="w-full rounded-md border border-border bg-background px-3 py-2.5 text-sm text-foreground outline-none focus:border-brand"
              />
            </div>

          </div>

          <div className="flex flex-wrap items-end gap-4">
            <div>
              <label className="mb-1.5 block text-xs font-medium text-muted-foreground">Protocol</label>
              <div className="flex gap-1 rounded-lg bg-background p-1">
                {(['tcp', 'udp', 'both'] as const).map(p => (
                  <button
                    key={p}
                    onClick={() => setProto(p)}
                    className={`rounded-md px-4 py-2 text-sm font-medium transition ${
                      proto === p
                        ? 'bg-primary text-primary-foreground shadow'
                        : 'text-muted-foreground hover:text-foreground'
                    }`}
                  >
                    {p.toUpperCase()}
                  </button>
                ))}
              </div>
            </div>

            <div>
              <label className="mb-1.5 block text-xs font-medium text-muted-foreground">Action</label>
              <div className="flex gap-1 rounded-lg bg-background p-1">
                <button
                  onClick={() => setAction('allow')}
                  className={`rounded-md px-4 py-2 text-sm font-medium transition ${
                    action === 'allow'
                      ? 'bg-emerald-600 text-white shadow'
                      : 'text-muted-foreground hover:text-foreground'
                  }`}
                >
                  Allow
                </button>
                <button
                  onClick={() => setAction('deny')}
                  className={`rounded-md px-4 py-2 text-sm font-medium transition ${
                    action === 'deny'
                      ? 'bg-red-600 text-white shadow'
                      : 'text-muted-foreground hover:text-foreground'
                  }`}
                >
                  Deny
                </button>
              </div>
            </div>

            <button
              onClick={handleAddRule}
              disabled={adding}
              className="ml-auto flex items-center gap-1.5 rounded-md bg-primary px-4 py-2.5 text-sm font-medium text-primary-foreground hover:bg-primary-hover disabled:opacity-50"
            >
              {adding ? <RefreshCw size={14} className="animate-spin" /> : <Plus size={14} />}
              {adding ? 'Adding...' : 'Add Rule'}
            </button>
          </div>
          <p className="text-xs text-muted-foreground">
            Empty port = any port. Empty source = anywhere. New allows insert above port denies / default deny. Enable adds a single DENY any→any at the bottom (plus UFW default policy).
          </p>
        </div>
      </div>

      <div className="rounded-lg border border-border bg-card">
        <div className="flex flex-wrap items-center justify-between gap-3 border-b border-border px-5 py-4">
          <h2 className="text-base font-semibold text-foreground">Firewall Rules ({filteredRules.length})</h2>
          {v6Count > 0 && (
            <button
              onClick={() => setShowV6(!showV6)}
              className="rounded-md px-2.5 py-1.5 text-sm text-muted-foreground hover:bg-accent hover:text-foreground"
            >
              {showV6 ? 'Hide' : 'Show'} {v6Count} IPv6 rule{v6Count > 1 ? 's' : ''}
            </button>
          )}
        </div>
        <div className="overflow-x-auto">
          <table className="w-full text-left text-sm">
            <thead>
              <tr className="border-b border-border text-xs text-muted-foreground">
                <th className="hidden px-5 py-3 font-medium md:table-cell">#</th>
                <th className="px-5 py-3 font-medium">Action</th>
                <th className="px-5 py-3 font-medium">Port</th>
                <th className="hidden px-5 py-3 font-medium md:table-cell">Protocol</th>
                <th className="hidden px-5 py-3 font-medium md:table-cell">Source</th>
                <th className="hidden px-5 py-3 font-medium md:table-cell">Comment</th>
                <th className="px-5 py-3 font-medium text-right">Actions</th>
              </tr>
            </thead>
            <tbody>
              {filteredRules.map((rule, i) => (
                <tr
                  key={rule.number > 0 ? `${rule.number}-${rule.v6 ? 'v6' : 'v4'}` : `staged-${i}`}
                  className="border-b border-border/50 text-card-foreground transition hover:bg-accent/30"
                >
                  <td className="hidden px-5 py-3 font-mono text-xs text-muted-foreground md:table-cell">{rule.number > 0 ? rule.number : '–'}</td>
                  <td className="px-5 py-3">
                    <span
                      className={`inline-block rounded-md px-2.5 py-0.5 text-xs font-medium ${
                        rule.action.toLowerCase() === 'allow'
                          ? 'bg-emerald-500/20 text-emerald-400'
                          : 'bg-red-500/20 text-red-400'
                      }`}
                    >
                      {rule.action}
                    </span>
                  </td>
                  <td className="px-5 py-3 font-mono text-sm text-foreground">
                    {rule.port || 'Any'}
                    <p className="mt-1 wrap-anywhere font-sans text-xs text-muted-foreground md:hidden">{`${rule.proto || 'any'} · from ${rule.from || 'anywhere'}${rule.comment ? ` · ${rule.comment}` : ''}`}</p>
                  </td>
                  <td className="hidden px-5 py-3 text-xs text-muted-foreground md:table-cell">{rule.proto || 'any'}</td>
                  <td className="hidden px-5 py-3 font-mono text-xs text-muted-foreground md:table-cell">{rule.from || 'Anywhere'}</td>
                  <td className="hidden px-5 py-3 text-xs text-muted-foreground md:table-cell" data-testid="fw-rule-comment">{rule.comment || ''}</td>
                  <td className="px-5 py-3 text-right">
                    {confirmDelete === rule ? (
                      <span className="flex items-center justify-end gap-2">
                        <span className="text-xs text-red-400">{hasHiddenIPv6(rule, rules) ? 'Delete, for IPv6 too?' : 'Delete?'}</span>
                        <button
                          onClick={() => handleDeleteRule(rule)}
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
                      <span className="flex items-center justify-end gap-1">
                        <button
                          onClick={() => handleMove(rule.number, 'up')}
                          disabled={rule.number <= 0 || moving === rule.number || i === 0}
                          className="rounded-md bg-accent/50 p-1.5 text-muted-foreground hover:bg-accent hover:text-foreground disabled:opacity-30"
                          title="Move up"
                        >
                          <ArrowUp size={14} />
                        </button>
                        <button
                          onClick={() => handleMove(rule.number, 'down')}
                          disabled={rule.number <= 0 || moving === rule.number || i === filteredRules.length - 1}
                          className="rounded-md bg-accent/50 p-1.5 text-muted-foreground hover:bg-accent hover:text-foreground disabled:opacity-30"
                          title="Move down"
                        >
                          <ArrowDown size={14} />
                        </button>
                        <button
                          onClick={() => setConfirmDelete(rule)}
                          className="flex items-center gap-1 rounded-md px-2.5 py-1.5 text-xs font-medium text-red-400 hover:bg-red-500/15"
                        >
                          <Trash2 size={14} /> <span className="sr-only sm:not-sr-only">Delete</span>
                        </button>
                      </span>
                    )}
                  </td>
                </tr>
              ))}
              {filteredRules.length === 0 && !!fw && (
                <tr>
                  <td colSpan={7} className="px-5 py-12 text-center text-muted-foreground">
                    <ShieldCheck size={32} className="mx-auto mb-3 opacity-40" />
                    No firewall rules configured.
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
      </div>

      <AutoBlockPanel />
    </div>
  );
}
