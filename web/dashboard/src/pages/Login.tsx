import { useState, useEffect, type FormEvent } from 'react';
import { useNavigate, useSearchParams } from 'react-router';
import { KeyRound, AlertCircle, ShieldCheck, User } from 'lucide-react';
import {
  setToken, setTOTPCode, fetchStats, loginUser, bootstrapFirstAdmin, fetchBranding,
  useRecoveryCode as redeemRecoveryCode, // not a hook
  type BrandingConfig,
} from '@/lib/api';

type Tab = 'apikey' | 'user';
type Step = 'login' | 'totp' | 'recovery';

export default function Login() {
  const [tab, setTab] = useState<Tab>('apikey');
  // A redirect with ?2fa=required (session needs a TOTP code) opens on the
  // TOTP step.
  const [searchParams] = useSearchParams();
  const twoFARequired = searchParams.get('2fa') === 'required';
  const [step, setStep] = useState<Step>(twoFARequired ? 'totp' : 'login');
  const [branding, setBranding] = useState<BrandingConfig>({});

  useEffect(() => {
    fetchBranding().then(setBranding).catch(() => {});
  }, []);

  // API key auth
  const [key, setKey] = useState('');

  // Username/password auth
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [email, setEmail] = useState('');
  const [bootstrapMode, setBootstrapMode] = useState(false);

  // TOTP
  const [totp, setTotp] = useState('');
  const [recovery, setRecovery] = useState('');

  const [error, setError] = useState(twoFARequired ? '2FA verification required' : '');
  const [loading, setLoading] = useState(false);
  const navigate = useNavigate();

  const handleAPIKeySubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (!key.trim()) return;
    setLoading(true);
    setError('');
    setToken(key.trim(), 'api_key');
    try {
      await fetchStats();
      navigate('/');
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : '';
      if (msg === '2FA required') {
        setStep('totp');
        setError('');
      } else {
        // Anything but a refused key, e.g. a lockout, says itself what it is (F73319).
        setError(!msg || msg === 'Unauthorized' ? 'Invalid API key or server unavailable' : msg);
        setToken('');
      }
    } finally {
      setLoading(false);
    }
  };

  const handleUserSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (!username.trim() || !password) return;
    setLoading(true);
    setError('');
    try {
      const result = bootstrapMode
        ? await bootstrapFirstAdmin(username.trim(), password, email.trim() || undefined)
        : await loginUser(username.trim(), password);
      setToken(result.token, 'session');
      navigate('/');
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : 'Login failed';
      setError(msg);
    } finally {
      setLoading(false);
    }
  };

  const handleTOTPSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (totp.length !== 6) return;
    setLoading(true);
    setError('');
    setTOTPCode(totp.trim());
    try {
      await fetchStats();
      navigate('/');
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : '';
      setError(!msg || msg === 'invalid 2FA code' ? 'Invalid 2FA code' : msg);
      // Reset both the API-helper-stored code and the visible digits.
      // Without resetting `totp`, the form keeps the rejected 6 digits
      // and the next submit posts the same value — TOTP windows are
      // 30s, so retrying an already-failed code is always wrong.
      setTOTPCode('');
      setTotp('');
    } finally {
      setLoading(false);
    }
  };

  // A recovery code turns 2FA off on the server, so the first factor alone signs
  // in afterwards (F73225).
  const handleRecoverySubmit = async (e: FormEvent) => {
    e.preventDefault();
    const code = recovery.trim();
    if (!code) return;
    setLoading(true);
    setError('');
    try {
      await redeemRecoveryCode(code);
      navigate('/');
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : '';
      if (msg === 'invalid recovery code') {
        setError('Invalid recovery code');
      } else if (msg === 'Unauthorized') {
        // The first factor itself is no longer accepted.
        setStep('login');
        setError('Your sign-in has expired. Sign in again.');
      } else {
        setError(msg || 'Could not check the recovery code');
      }
    } finally {
      setLoading(false);
    }
  };

  return (
    <div className="flex min-h-screen items-center justify-center bg-background px-4">
      <div className="w-full max-w-sm">
        {/* Logo */}
        <div className="mb-8 text-center">
          {branding.logo_url ? (
            <img src={branding.logo_url} alt={branding.name || 'Dashboard'} className="mx-auto mb-4 h-14" />
          ) : (
            <div className="mx-auto mb-4 flex h-14 w-14 items-center justify-center rounded-2xl bg-blue-600 text-xl font-semibold sm:text-2xl text-white"
              style={branding.primary_color ? { backgroundColor: branding.primary_color } : undefined}>
              {(branding.name || 'UWAS')[0]}
            </div>
          )}
          <h1 className="text-2xl font-semibold tracking-tight text-foreground">{branding.name || 'UWAS Dashboard'}</h1>
          <p className="mt-1 text-sm text-muted-foreground">
            {step === 'totp' ? 'Enter your 2FA code' : step === 'recovery' ? 'Enter a recovery code' : 'Sign in to manage your server'}
          </p>
        </div>

        {/* Form */}
        <div className="rounded-xl border border-border bg-card p-6">
          {error && (
            <div className="mb-4 flex items-center gap-2 rounded-md bg-red-500/10 px-3 py-2 text-sm text-red-400">
              <AlertCircle size={16} className="shrink-0" />
              {error}
            </div>
          )}

          {step === 'totp' ? (
            <form onSubmit={handleTOTPSubmit}>
              <label htmlFor="totpCode" className="mb-1.5 block text-sm font-medium text-card-foreground">
                Authenticator Code
              </label>
              <div className="relative">
                <ShieldCheck size={16} className="absolute top-1/2 left-3 -translate-y-1/2 text-muted-foreground" />
                <input id="totpCode" type="text" inputMode="numeric" maxLength={6}
                  value={totp} onChange={e => setTotp(e.target.value.replace(/\D/g, ''))}
                  placeholder="000000" autoFocus
                  className="w-full rounded-md border border-border bg-background py-2.5 pr-3 pl-10 text-center text-lg font-mono tracking-widest text-foreground outline-none transition focus:border-blue-500 focus:ring-1 focus:ring-blue-500" />
              </div>
              <p className="mt-2 text-xs text-muted-foreground">Enter the 6-digit code from your authenticator app</p>
              <button type="submit" disabled={loading || totp.length !== 6}
                className="mt-4 w-full rounded-md bg-blue-600 py-2.5 text-sm font-medium text-white transition hover:bg-blue-700 disabled:opacity-50">
                {loading ? 'Verifying...' : 'Verify'}
              </button>
              <button type="button" onClick={() => { setStep('recovery'); setError(''); setTotp(''); }}
                className="mt-3 w-full text-sm text-muted-foreground hover:text-card-foreground">
                Use a recovery code
              </button>
              <button type="button" onClick={() => { setStep('login'); setError(''); setTotp(''); }}
                className="mt-2 w-full text-sm text-muted-foreground hover:text-card-foreground">
                Back
              </button>
            </form>
          ) : step === 'recovery' ? (
            <form onSubmit={handleRecoverySubmit}>
              <label htmlFor="recoveryCode" className="mb-1.5 block text-sm font-medium text-card-foreground">
                Recovery Code
              </label>
              <input id="recoveryCode" type="text" value={recovery} onChange={e => setRecovery(e.target.value)}
                autoComplete="off" autoCapitalize="none" spellCheck={false} autoFocus
                className="w-full rounded-md border border-border bg-background px-3 py-2.5 text-center font-mono text-sm text-foreground outline-none transition focus:border-blue-500 focus:ring-1 focus:ring-blue-500" />
              <p className="mt-2 text-xs text-muted-foreground">
                One of the codes generated in Settings. It works once and turns 2FA off; set 2FA up again afterwards.
              </p>
              <button type="submit" disabled={loading || !recovery.trim()}
                className="mt-4 w-full rounded-md bg-blue-600 py-2.5 text-sm font-medium text-white transition hover:bg-blue-700 disabled:opacity-50">
                {loading ? 'Verifying...' : 'Verify'}
              </button>
              <button type="button" onClick={() => { setStep('totp'); setError(''); setRecovery(''); }}
                className="mt-3 w-full text-sm text-muted-foreground hover:text-card-foreground">
                Use an authenticator code
              </button>
            </form>
          ) : (
            <>
              {/* Tabs */}
              <div className="mb-4 flex border-b border-border">
                <button onClick={() => { setTab('apikey'); setError(''); }}
                  className={`flex-1 border-b-2 px-3 py-2.5 text-sm font-medium transition ${tab === 'apikey' ? 'border-blue-500 text-foreground' : 'border-transparent text-muted-foreground hover:text-foreground'}`}>
                  API Key
                </button>
                <button onClick={() => { setTab('user'); setError(''); }}
                  className={`flex-1 border-b-2 px-3 py-2.5 text-sm font-medium transition ${tab === 'user' ? 'border-blue-500 text-foreground' : 'border-transparent text-muted-foreground hover:text-foreground'}`}>
                  Username
                </button>
              </div>

              {tab === 'apikey' ? (
                <form onSubmit={handleAPIKeySubmit}>
                  <label htmlFor="apiKey" className="mb-1.5 block text-sm font-medium text-card-foreground">API Key</label>
                  <div className="relative">
                    <KeyRound size={16} className="absolute top-1/2 left-3 -translate-y-1/2 text-muted-foreground" />
                    <input id="apiKey" type="password" value={key} onChange={e => setKey(e.target.value)}
                      placeholder="Enter API Key" autoFocus
                      className="w-full rounded-md border border-border bg-background py-2.5 pr-3 pl-10 text-sm text-foreground outline-none transition focus:border-blue-500 focus:ring-1 focus:ring-blue-500" />
                  </div>
                  <button type="submit" disabled={loading || !key.trim()}
                    className="mt-4 w-full rounded-md bg-blue-600 py-2.5 text-sm font-medium text-white transition hover:bg-blue-700 disabled:opacity-50">
                    {loading ? 'Verifying...' : 'Sign In'}
                  </button>
                </form>
              ) : (
                <form onSubmit={handleUserSubmit}>
                  <div className="space-y-3">
                    <div className="flex border-b border-border">
                      <button type="button" onClick={() => { setBootstrapMode(false); setError(''); }}
                        className={`flex-1 border-b-2 px-3 py-2.5 text-sm font-medium transition ${!bootstrapMode ? 'border-blue-500 text-foreground' : 'border-transparent text-muted-foreground hover:text-foreground'}`}>
                        Sign In
                      </button>
                      <button type="button" onClick={() => { setBootstrapMode(true); setError(''); }}
                        className={`flex-1 border-b-2 px-3 py-2.5 text-sm font-medium transition ${bootstrapMode ? 'border-blue-500 text-foreground' : 'border-transparent text-muted-foreground hover:text-foreground'}`}>
                        First Admin
                      </button>
                    </div>
                    <div>
                      <label htmlFor="username" className="mb-1.5 block text-sm font-medium text-card-foreground">Username</label>
                      <div className="relative">
                        <User size={16} className="absolute top-1/2 left-3 -translate-y-1/2 text-muted-foreground" />
                        <input id="username" type="text" value={username} onChange={e => setUsername(e.target.value)}
                          placeholder="admin" autoFocus
                          className="w-full rounded-md border border-border bg-background py-2.5 pr-3 pl-10 text-sm text-foreground outline-none transition focus:border-blue-500 focus:ring-1 focus:ring-blue-500" />
                      </div>
                    </div>
                    {bootstrapMode && (
                      <div>
                        <label htmlFor="email" className="mb-1.5 block text-sm font-medium text-card-foreground">Email</label>
                        <input id="email" type="email" value={email} onChange={e => setEmail(e.target.value)}
                          placeholder="admin@example.com"
                          className="w-full rounded-md border border-border bg-background px-3 py-2.5 text-sm text-foreground outline-none transition focus:border-blue-500 focus:ring-1 focus:ring-blue-500" />
                      </div>
                    )}
                    <div>
                      <label htmlFor="password" className="mb-1.5 block text-sm font-medium text-card-foreground">Password</label>
                      <div className="relative">
                        <KeyRound size={16} className="absolute top-1/2 left-3 -translate-y-1/2 text-muted-foreground" />
                        <input id="password" type="password" value={password} onChange={e => setPassword(e.target.value)}
                          placeholder="Password"
                          className="w-full rounded-md border border-border bg-background py-2.5 pr-3 pl-10 text-sm text-foreground outline-none transition focus:border-blue-500 focus:ring-1 focus:ring-blue-500" />
                      </div>
                    </div>
                  </div>
                  <button type="submit" disabled={loading || !username.trim() || !password}
                    className="mt-4 w-full rounded-md bg-blue-600 py-2.5 text-sm font-medium text-white transition hover:bg-blue-700 disabled:opacity-50">
                    {loading ? (bootstrapMode ? 'Creating...' : 'Signing in...') : (bootstrapMode ? 'Create Admin' : 'Sign In')}
                  </button>
                </form>
              )}
            </>
          )}
        </div>
      </div>
    </div>
  );
}
