import { Fragment, useState, useCallback } from 'react';
import { Link as RouterLink } from 'react-router';
import { UserPlus, Trash2, RefreshCw, Copy, Check, Key, Shield, Lock, Globe, X } from 'lucide-react';
import { fetchAdminUsers, createAdminUser, deleteAdminUser, changeAdminPassword, regenAdminApiKey, setAdminUserDomains, getAuthMode, setToken, type AdminUser } from '@/lib/api';
import { useConfirm } from '@/components/useConfirm';
import { copyText } from '@/lib/clipboard';
import { useLoadEffect } from '@/hooks/useLoadEffect';

const parseDomains = (text: string) => text.split(/[\s,]+/).filter(Boolean);

export default function AdminUsers() {
  const { confirmAction } = useConfirm();
  const [users, setUsers] = useState<AdminUser[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  // Separate from `error` (shared with action failures): the empty-list hint
  // is hidden only while the list itself is unknown.
  const [loadFailed, setLoadFailed] = useState(false);
  const [status, setStatus] = useState('');
  const [showForm, setShowForm] = useState(false);
  const [form, setForm] = useState({ username: '', password: '', role: 'user', email: '', domains: '' });
  const [creating, setCreating] = useState(false);
  const [created, setCreated] = useState<{ username: string; password: string; api_key: string } | null>(null);
  const [copied, setCopied] = useState('');
  // Clipboard failures must be visible: this panel holds ONE-TIME secrets
  // (created password, API key) — a check icon on a failed copy would claim
  // the secret is on the clipboard when it is not, and the operator
  // dismisses the panel into an unrecoverable state.
  const [copyError, setCopyError] = useState('');
  const [regenResult, setRegenResult] = useState<{ username: string; api_key: string } | null>(null);
  const [confirmDelete, setConfirmDelete] = useState<string | null>(null);
  const [pwUser, setPwUser] = useState<string | null>(null);
  const [newPw, setNewPw] = useState('');
  // Required by the server only when changing your OWN password.
  const [curPw, setCurPw] = useState('');
  // Same for replacing your OWN API key: the row asks for the password only
  // after the server says it needs one.
  const [keyUser, setKeyUser] = useState<string | null>(null);
  const [keyPw, setKeyPw] = useState('');
  const [domainsUser, setDomainsUser] = useState<string | null>(null);
  const [domainsText, setDomainsText] = useState('');
  const [actionLoading, setActionLoading] = useState('');

  // The server's answer while global.users.enabled is off.
  const disabled = loadFailed && /multi-user auth not enabled/i.test(error);

  const load = useCallback(async () => {
    try {
      const data = await fetchAdminUsers();
      setUsers(data ?? []);
      setError('');
      setLoadFailed(false);
    } catch (e) { setError((e as Error).message); setLoadFailed(true); }
    finally { setLoading(false); }
  }, []);

  useLoadEffect(load);

  const copy = async (text: string, label: string) => {
    if (!(await copyText(text))) {
      setCopyError('Copy failed — select the value and copy it manually.');
      return;
    }
    setCopyError('');
    setCopied(label);
    setTimeout(() => setCopied(''), 2000);
  };

  const handleCreate = async () => {
    if (!form.username || !form.password) return;
    setCreating(true); setError('');
    try {
      const { domains, ...account } = form;
      // An admin manages every domain; the others only assigned ones (F73253).
      const res = await createAdminUser(form.role === 'admin' ? account : { ...account, domains: parseDomains(domains) });
      setCreated({ username: res.username, password: form.password, api_key: res.api_key });
      setForm({ username: '', password: '', role: 'user', email: '', domains: '' });
      setShowForm(false);
      await load();
    } catch (e) { setError((e as Error).message); }
    finally { setCreating(false); }
  };

  const [deleting, setDeleting] = useState(false);
  const handleDelete = async (username: string) => {
    setDeleting(true);
    setError('');
    try {
      await deleteAdminUser(username);
      setConfirmDelete(null);
      setStatus(`User ${username} deleted`);
      await load();
    } catch (e) { setError((e as Error).message); }
    finally { setDeleting(false); }
  };

  // Auto-dismiss status — page has no polling so without this the toast would
  // sit until the next action overwrote it. Functional setState avoids
  // clobbering a newer message scheduled in between.
  const showStatus = useCallback((msg: string) => {
    setStatus(msg);
    setTimeout(() => setStatus(s => (s === msg ? '' : s)), 5000);
  }, []);

  const handleChangePw = async (username: string) => {
    if (!newPw) return;
    setActionLoading('pw-' + username);
    setError(''); // of an earlier try (F73769)
    try {
      await changeAdminPassword(username, newPw, curPw);
      setPwUser(null); setNewPw(''); setCurPw('');
      showStatus(`Password changed for ${username}`);
    } catch (e) { setError((e as Error).message); }
    finally { setActionLoading(''); }
  };

  const handleSetDomains = async (username: string) => {
    setActionLoading('domains-' + username);
    try {
      await setAdminUserDomains(username, parseDomains(domainsText));
      setDomainsUser(null);
      showStatus(`Domains changed for ${username}`);
      await load();
    } catch (e) { setError((e as Error).message); }
    finally { setActionLoading(''); }
  };

  const runRegenKey = async (username: string, currentPassword?: string) => {
    setActionLoading('key-' + username);
    try {
      const res = await regenAdminApiKey(username, currentPassword);
      // The server asks for the password only for your own key. If this session
      // runs on that key, go on with the new one: the old is dead (F73436).
      if (currentPassword && getAuthMode() === 'api_key') setToken(res.api_key, 'api_key');
      setRegenResult({ username, api_key: res.api_key });
      setKeyUser(null); setKeyPw('');
      showStatus(`API key regenerated for ${username}. Copy it now — it won't be shown again.`);
      await load();
    } catch (e) {
      const msg = (e as Error).message;
      // Replacing your own key proves the password: ask for it in the row.
      if (msg === 'current_password required') {
        setKeyUser(username);
        setKeyPw('');
      } else {
        setError(msg);
      }
    } finally { setActionLoading(''); }
  };

  const handleRegenKey = async (username: string) => {
    // Regenerating invalidates any external script/integration using the old
    // key. No undo, no way to recover the previous key.
    const ok = await confirmAction({
      title: `Regenerate API key for ${username}?`,
      message: 'The old key stops working immediately. Any scripts or integrations using it will break until updated.',
      confirmLabel: 'Regenerate key',
      variant: 'warning',
    });
    if (!ok) return;
    await runRegenKey(username);
  };

  const roleBadge = (role: string) => (
    <span className={`rounded-full px-2 py-0.5 text-xs font-medium ${role === 'admin' ? 'bg-blue-500/10 text-blue-400' : 'bg-muted text-muted-foreground'}`}>{role}</span>
  );
  const domainsOf = (u: AdminUser) => u.domains?.length ? u.domains.join(', ') : u.role === 'admin' ? 'all' : 'none assigned';

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-foreground">Admin Users</h1>
          <p className="mt-1 text-sm text-muted-foreground">Manage dashboard users and API access (admin, reseller, user roles)</p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {!showForm && !disabled && (
            <button onClick={() => setShowForm(true)} className="flex items-center gap-2 rounded-md bg-primary px-3 py-2 text-sm font-medium text-primary-foreground hover:bg-primary-hover">
              <UserPlus size={16} /> Add User
            </button>
          )}
          <button onClick={load} className="flex items-center gap-2 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent">
            <RefreshCw size={16} /> Refresh
          </button>
        </div>
      </div>

      {error && !disabled && <div className="rounded-md bg-red-500/10 px-4 py-3 text-sm text-red-400">{error}</div>}
      {disabled && (
        <div className="rounded-lg border border-border bg-card px-6 py-12 text-center">
          <Shield size={40} className="mx-auto mb-3 text-muted-foreground" />
          <p className="font-medium text-foreground">Panel users are turned off</p>
          <p className="mx-auto mt-1 max-w-md text-sm text-muted-foreground">
            Everyone signs in with the API key. To give people their own accounts, turn on Multi-User Auth
            in <RouterLink to="/settings" className="text-brand hover:underline">Settings</RouterLink>, Security tab, and restart UWAS.
          </p>
        </div>
      )}
      {copyError && (
        <div className="rounded-md bg-amber-500/10 px-4 py-3 text-sm text-amber-400">{copyError}</div>
      )}
      {status && <div className="rounded-md bg-emerald-500/10 px-4 py-3 text-sm text-emerald-400">{status}</div>}

      {/* Regenerated API key — show once, copy-only */}
      {regenResult && (
        <div className="rounded-lg border border-amber-500/30 bg-amber-500/5 p-5">
          <h2 className="mb-3 text-base font-semibold text-foreground">New API key for {regenResult.username}</h2>
          <div className="flex items-center justify-between rounded bg-background px-3 py-2">
            <div>
              <span className="text-xs text-muted-foreground">API Key</span>
              <p className="font-mono text-sm text-foreground">{'•'.repeat(8)}...{regenResult.api_key.slice(-8)}</p>
            </div>
            <button onClick={() => copy(regenResult.api_key, 'regen-key')} title="Copy API key" aria-label="Copy API key" className="ml-2 rounded-md p-2 text-muted-foreground hover:bg-accent hover:text-foreground">
              {copied === 'regen-key' ? <Check size={16} className="text-emerald-400" /> : <Copy size={16} />}
            </button>
          </div>
          <p className="mt-3 text-xs text-amber-400">Copy this key now. It will not be shown again.</p>
          <button onClick={() => setRegenResult(null)} className="mt-3 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent">Dismiss</button>
        </div>
      )}

      {/* Created credentials */}
      {created && (
        <div className="rounded-lg border border-emerald-500/30 bg-emerald-500/5 p-5">
          <h2 className="mb-3 text-base font-semibold text-foreground">User created</h2>
          <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
            {[
              { label: 'Username', value: created.username, masked: false },
              { label: 'Password', value: created.password, masked: true },
              { label: 'API Key', value: created.api_key, masked: true },
            ].map(({ label, value, masked }) => (
              <div key={label} className="flex items-center justify-between rounded bg-background px-3 py-2">
                <div>
                  <span className="text-xs text-muted-foreground">{label}</span>
                  <p className="font-mono text-sm text-foreground">
                    {masked ? '•'.repeat(Math.min(value.length, 12)) : value}
                  </p>
                </div>
                <button onClick={() => copy(value, label)} className="ml-2 rounded-md p-2 text-muted-foreground hover:bg-accent hover:text-foreground" title={`Copy ${label}`} aria-label={`Copy ${label}`}>
                  {copied === label ? <Check size={16} className="text-emerald-400" /> : <Copy size={16} />}
                </button>
              </div>
            ))}
          </div>
          <p className="mt-3 text-xs text-amber-400">Save these credentials now.</p>
          <button onClick={() => setCreated(null)} className="mt-3 rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent">Dismiss</button>
        </div>
      )}

      {/* Create form */}
      {showForm && (
        <div className="rounded-lg border border-border bg-card p-5">
          <h2 className="mb-4 text-base font-semibold text-foreground">New user</h2>
          <div className="space-y-4">
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
              <div>
                <label htmlFor="new-user-username" className="mb-1.5 block text-xs font-medium text-muted-foreground">Username</label>
                <input id="new-user-username" type="text" value={form.username} onChange={e => setForm({ ...form, username: e.target.value })}
                  className="w-full rounded-md border border-border bg-background px-3 py-2.5 text-sm text-foreground outline-none focus:border-brand" />
              </div>
              <div>
                <label htmlFor="new-user-password" className="mb-1.5 block text-xs font-medium text-muted-foreground">Password</label>
                <input id="new-user-password" type="password" value={form.password} onChange={e => setForm({ ...form, password: e.target.value })}
                  className="w-full rounded-md border border-border bg-background px-3 py-2.5 text-sm text-foreground outline-none focus:border-brand" />
              </div>
              <div>
                <label htmlFor="new-user-role" className="mb-1.5 block text-xs font-medium text-muted-foreground">Role</label>
                <select id="new-user-role" value={form.role} onChange={e => setForm({ ...form, role: e.target.value })}
                  className="w-full rounded-md border border-border bg-background px-3 py-2.5 text-sm text-foreground outline-none focus:border-brand">
                  <option value="admin">Admin</option>
                  <option value="reseller">Reseller</option>
                  <option value="user">User</option>
                </select>
                {form.role === 'user' && (
                  <p className="mt-1 text-xs text-muted-foreground">
                    Read-only: sees the domains below but cannot change anything in them. Choose Reseller for that.
                  </p>
                )}
                {form.role === 'reseller' && (
                  <p className="mt-1 text-xs text-muted-foreground">
                    Requires Settings → Multi-User Auth → Allow Resellers.
                  </p>
                )}
              </div>
              <div>
                <label htmlFor="new-user-email" className="mb-1.5 block text-xs font-medium text-muted-foreground">Email</label>
                <input id="new-user-email" type="email" value={form.email} onChange={e => setForm({ ...form, email: e.target.value })} placeholder="Optional"
                  className="w-full rounded-md border border-border bg-background px-3 py-2.5 text-sm text-foreground outline-none placeholder:text-muted-foreground focus:border-brand" />
              </div>
            </div>
            {form.role !== 'admin' && (
              <div>
                <label htmlFor="new-user-domains" className="mb-1.5 block text-xs font-medium text-muted-foreground">Domains</label>
                <input id="new-user-domains" type="text" value={form.domains} onChange={e => setForm({ ...form, domains: e.target.value })} placeholder="example.com, shop.example.com"
                  className="w-full rounded-md border border-border bg-background px-3 py-2.5 text-sm text-foreground outline-none placeholder:text-muted-foreground focus:border-brand" />
                <p className="mt-1 text-xs text-muted-foreground">{form.role === 'user' ? 'The only domains this user can see.' : 'The only domains this user can manage.'} Separate them with commas.</p>
              </div>
            )}
            <div className="flex gap-2">
              <button onClick={handleCreate} disabled={creating || !form.username || !form.password}
                className="flex items-center gap-1.5 rounded-md bg-primary px-4 py-2 text-sm font-medium text-primary-foreground hover:bg-primary-hover disabled:opacity-50">
                {creating ? <RefreshCw size={14} className="animate-spin" /> : <UserPlus size={14} />} Create
              </button>
              <button onClick={() => setShowForm(false)} className="rounded-md border border-border bg-card px-3 py-2 text-sm text-card-foreground hover:bg-accent">Cancel</button>
            </div>
          </div>
        </div>
      )}

      {/* User list */}
      {loading ? (
        <div className="text-center text-sm text-muted-foreground py-12">Loading...</div>
      ) : users.length === 0 && loadFailed ? null : users.length === 0 ? (
        <div className="rounded-lg border border-border bg-card px-6 py-12 text-center">
          <Shield size={40} className="mx-auto mb-3 text-muted-foreground" />
          <p className="text-card-foreground font-medium">No admin users</p>
          <p className="text-sm text-muted-foreground mt-1">Multi-user auth may not be enabled. Check Settings.</p>
        </div>
      ) : (
        <div className="overflow-x-auto rounded-lg border border-border bg-card">
          <table className="w-full text-sm">
            <thead>
              <tr className="border-b border-border text-left text-xs text-muted-foreground">
                <th className="px-4 py-3 font-medium">Username</th>
                <th className="px-4 py-3 font-medium">Role</th>
                <th className="hidden px-4 py-3 font-medium lg:table-cell">Email</th>
                <th className="hidden px-4 py-3 font-medium md:table-cell">Domains</th>
                <th className="px-4 py-3 text-right font-medium">Actions</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-border">
              {users.map(u => {
                const editing = domainsUser === u.username ? 'domains' : keyUser === u.username ? 'key' : pwUser === u.username ? 'password' : null;
                return (
                  <Fragment key={u.username}>
                    <tr className="hover:bg-accent/40">
                      <td className="px-4 py-3">
                        <span className="break-all font-medium text-foreground">{u.username}</span>
                        <p className="mt-0.5 text-xs text-muted-foreground md:hidden">Domains: {domainsOf(u)}</p>
                      </td>
                      <td className="px-4 py-3">{roleBadge(u.role)}</td>
                      <td className="hidden px-4 py-3 text-muted-foreground lg:table-cell">{u.email || '-'}</td>
                      <td className="hidden max-w-xs truncate px-4 py-3 text-muted-foreground md:table-cell" title={domainsOf(u)}>{domainsOf(u)}</td>
                      <td className="px-4 py-3">
                        {!editing && (
                          <div className="flex items-center justify-end gap-1">
                            {u.role !== 'admin' && confirmDelete !== u.username && (
                              <button onClick={() => { setDomainsUser(u.username); setDomainsText((u.domains ?? []).join(', ')); }} className="rounded-md p-2 text-muted-foreground hover:bg-accent hover:text-foreground disabled:opacity-50" title="Assign domains" aria-label={`Assign domains to ${u.username}`}><Globe size={16} /></button>
                            )}
                            {confirmDelete !== u.username && (
                              <>
                                <button onClick={() => { setPwUser(u.username); setNewPw(''); setCurPw(''); }} className="rounded-md p-2 text-muted-foreground hover:bg-accent hover:text-foreground disabled:opacity-50" title="Change password" aria-label={`Change password of ${u.username}`}><Lock size={16} /></button>
                                <button disabled={actionLoading === 'key-' + u.username} onClick={() => handleRegenKey(u.username)} className="rounded-md p-2 text-muted-foreground hover:bg-accent hover:text-foreground disabled:opacity-50" title="Regenerate API key" aria-label={`Regenerate API key of ${u.username}`}><Key size={16} /></button>
                              </>
                            )}
                            {confirmDelete === u.username ? (
                              <span className="flex items-center gap-1">
                                <span className="text-xs text-red-400">Delete?</span>
                                <button onClick={() => handleDelete(u.username)} disabled={deleting} className="rounded-md bg-red-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-red-700 disabled:opacity-50">{deleting ? '...' : 'Yes'}</button>
                                <button onClick={() => setConfirmDelete(null)} className="rounded-md border border-border px-3 py-1.5 text-xs text-card-foreground hover:bg-accent">No</button>
                              </span>
                            ) : (
                              <button onClick={() => setConfirmDelete(u.username)} className="rounded-md p-2 text-red-400 hover:bg-red-500/10" title="Delete user" aria-label={`Delete ${u.username}`}><Trash2 size={16} /></button>
                            )}
                          </div>
                        )}
                      </td>
                    </tr>
                    {editing && (
                      <tr className="bg-muted/40">
                        <td colSpan={5} className="px-4 py-4">
                          <div className="flex flex-wrap items-center gap-2">
                            {editing === 'domains' && (
                              <>
                                <input type="text" aria-label={`Domains for ${u.username}`} value={domainsText} onChange={e => setDomainsText(e.target.value)} placeholder="example.com, shop.example.com"
                                  className="w-full rounded-md border border-border bg-background px-3 py-2 text-sm text-foreground outline-none placeholder:text-muted-foreground focus:border-brand sm:w-96" />
                                <button disabled={actionLoading === 'domains-' + u.username} onClick={() => handleSetDomains(u.username)}
                                  className="rounded-md bg-primary px-3 py-2 text-sm font-medium text-primary-foreground hover:bg-primary-hover disabled:opacity-50">Save</button>
                                <button onClick={() => setDomainsUser(null)} title="Cancel" aria-label="Cancel" className="rounded-md p-2 text-muted-foreground hover:bg-accent hover:text-foreground disabled:opacity-50"><X size={16} /></button>
                              </>
                            )}
                            {editing === 'key' && (
                              <>
                                <p className="w-full text-xs text-muted-foreground">This is your own account: enter your current password to replace its API key.</p>
                                <input type="password" aria-label="Current password" value={keyPw} onChange={e => setKeyPw(e.target.value)} placeholder="Current password"
                                  className="w-full rounded-md border border-border bg-background px-3 py-2 text-sm text-foreground outline-none placeholder:text-muted-foreground focus:border-brand sm:w-64" />
                                <button disabled={!keyPw || actionLoading === 'key-' + u.username} onClick={() => runRegenKey(u.username, keyPw)}
                                  className="rounded-md bg-primary px-3 py-2 text-sm font-medium text-primary-foreground hover:bg-primary-hover disabled:opacity-50">Regenerate</button>
                                <button onClick={() => { setKeyUser(null); setKeyPw(''); }} title="Cancel" aria-label="Cancel" className="rounded-md p-2 text-muted-foreground hover:bg-accent hover:text-foreground disabled:opacity-50"><X size={16} /></button>
                              </>
                            )}
                            {editing === 'password' && (
                              <>
                                <p className="w-full text-xs text-muted-foreground">New password for {u.username}. The current password is needed only for your own account.</p>
                                <input type="password" aria-label="Current password (own account)" value={curPw} onChange={e => setCurPw(e.target.value)} placeholder="Current (own account)"
                                  className="w-full rounded-md border border-border bg-background px-3 py-2 text-sm text-foreground outline-none placeholder:text-muted-foreground focus:border-brand sm:w-64" />
                                <input type="password" aria-label="New password" value={newPw} onChange={e => setNewPw(e.target.value)} placeholder="New password"
                                  className="w-full rounded-md border border-border bg-background px-3 py-2 text-sm text-foreground outline-none placeholder:text-muted-foreground focus:border-brand sm:w-64" />
                                <button disabled={!newPw || actionLoading === 'pw-' + u.username} onClick={() => handleChangePw(u.username)}
                                  className="rounded-md bg-primary px-3 py-2 text-sm font-medium text-primary-foreground hover:bg-primary-hover disabled:opacity-50">Save</button>
                                <button onClick={() => { setPwUser(null); setNewPw(''); setCurPw(''); }} title="Cancel" aria-label="Cancel" className="rounded-md p-2 text-muted-foreground hover:bg-accent hover:text-foreground disabled:opacity-50"><X size={16} /></button>
                              </>
                            )}
                          </div>
                        </td>
                      </tr>
                    )}
                  </Fragment>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}
