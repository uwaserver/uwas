import { useEffect, useState, type FormEvent } from 'react';
import { KeyRound } from 'lucide-react';
import { fetchAdminPinStatus, changeAdminPin, type AdminPinStatus } from '@/lib/api';

/**
 * Settings card for the admin PIN that guards destructive operations (#142):
 * shows whether one is set and where it is stored, and changes it. Changing a
 * set PIN prompts for the current one.
 */
export default function AdminPinCard() {
  const [status, setStatus] = useState<AdminPinStatus | null>(null);
  const [pin, setPin] = useState('');
  const [confirm, setConfirm] = useState('');
  const [busy, setBusy] = useState(false);
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);

  useEffect(() => {
    fetchAdminPinStatus().then(setStatus).catch(() => setStatus(null));
  }, []);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setMsg(null);
    if (!/^\d{4,12}$/.test(pin)) { setMsg({ ok: false, text: 'The PIN must be 4 to 12 digits.' }); return; }
    if (pin !== confirm) { setMsg({ ok: false, text: 'The two PINs do not match.' }); return; }
    setBusy(true);
    try {
      await changeAdminPin(pin);
      setPin(''); setConfirm('');
      setStatus(s => (s ? { ...s, configured: true } : s));
      setMsg({ ok: true, text: 'PIN saved. If the uwas CLI reads UWAS_ADMIN_PIN from an .env file, update it there too.' });
    } catch (err) {
      const m = (err as Error).message;
      setMsg({ ok: false, text: m === 'invalid_pin' ? 'The current PIN was wrong.' : m });
    } finally {
      setBusy(false);
    }
  };

  if (!status) return null;
  const inputCls = 'w-full rounded-md border border-border bg-background px-3 py-2 text-sm text-foreground outline-none focus:border-blue-500';
  return (
    <div className="mt-5 border-t border-border pt-5" data-testid="admin-pin-card">
      <h3 className="mb-2 flex items-center gap-2 text-xs font-semibold uppercase tracking-wider text-muted-foreground">
        <KeyRound size={14} />
        Admin PIN
        {status.configured ? (
          <span className="rounded bg-emerald-500/20 px-1.5 py-0.5 text-[10px] font-medium normal-case text-emerald-400">Set</span>
        ) : (
          <span className="rounded bg-amber-500/20 px-1.5 py-0.5 text-[10px] font-medium normal-case text-amber-400">Not set</span>
        )}
      </h3>
      <p className="mb-3 text-xs text-muted-foreground">
        Asked before destructive operations (delete, terminal, ...). Stored as {status.source}
        {status.config_path ? <> (<span className="font-mono">{status.config_path}</span>)</> : null}.
        {status.configured ? ' Changing it asks for the current PIN. Lost it? As root, edit pin_code in that file and restart UWAS.' : ''}
      </p>
      <form onSubmit={submit} className="flex flex-wrap items-end gap-2">
        <div>
          <label htmlFor="admin-pin-new" className="mb-1 block text-xs text-muted-foreground">New PIN</label>
          <input id="admin-pin-new" type="password" inputMode="numeric" autoComplete="new-password" value={pin}
            onChange={e => setPin(e.target.value.trim())} className={inputCls} />
        </div>
        <div>
          <label htmlFor="admin-pin-confirm" className="mb-1 block text-xs text-muted-foreground">Repeat</label>
          <input id="admin-pin-confirm" type="password" inputMode="numeric" autoComplete="new-password" value={confirm}
            onChange={e => setConfirm(e.target.value.trim())} className={inputCls} />
        </div>
        <button type="submit" disabled={busy || !pin}
          className="rounded-md bg-blue-600 px-4 py-2 text-sm font-medium text-white hover:bg-blue-700 disabled:opacity-50">
          {busy ? 'Saving...' : status.configured ? 'Change PIN' : 'Set PIN'}
        </button>
      </form>
      {msg && <p className={`mt-2 text-xs ${msg.ok ? 'text-emerald-400' : 'text-red-400'}`}>{msg.text}</p>}
    </div>
  );
}
