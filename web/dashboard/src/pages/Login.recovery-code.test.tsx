import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import Login from './Login';
import { setToken, getToken, getAuthMode } from '@/lib/api';

// F73225: Settings hands out recovery codes "in case you lose access to your
// authenticator app", but the sign-in page took six digits only and nothing in
// the panel called the recovery endpoint.

const navigate = vi.hoisted(() => vi.fn());
vi.mock('react-router', async orig => ({ ...(await orig<typeof import('react-router')>()), useNavigate: () => navigate }));

const GOOD = '0a1b2c3d4e5f6789';
const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
const requests: { path: string; headers: Record<string, string> }[] = [];

const flush = () => act(async () => { await new Promise(r => setTimeout(r, 0)); });
const openTotpStep = async () => {
  render(<MemoryRouter initialEntries={['/login?2fa=required']}><Login /></MemoryRouter>);
  await flush();
};
const enterRecovery = async (code: string) => {
  fireEvent.change(screen.getByLabelText('Recovery Code'), { target: { value: code } });
  fireEvent.click(screen.getByRole('button', { name: 'Verify' }));
  await flush();
};

describe('Login with a recovery code', () => {
  beforeEach(() => {
    navigate.mockReset();
    requests.length = 0;
    window.history.pushState({}, '', '/_uwas/dashboard/login');
    setToken('first-factor', 'session');
    vi.stubGlobal('fetch', vi.fn(async (url: string, init?: RequestInit) => {
      requests.push({ path: url, headers: (init?.headers ?? {}) as Record<string, string> });
      if (url.endsWith('/auth/2fa/recover')) {
        return JSON.parse(String(init?.body)).code === GOOD
          ? json(200, { status: 'ok' }) : json(401, { error: 'invalid recovery code' });
      }
      return json(200, {});
    }));
  });
  afterEach(() => { vi.unstubAllGlobals(); setToken(''); });

  it('control: an authenticator code signs in', async () => {
    await openTotpStep();
    fireEvent.change(screen.getByLabelText('Authenticator Code'), { target: { value: '123456' } });
    fireEvent.click(screen.getByRole('button', { name: 'Verify' }));
    await flush();
    expect(navigate).toHaveBeenCalledWith('/');
  });

  it('a recovery code signs in', async () => {
    await openTotpStep();
    fireEvent.click(screen.getByRole('button', { name: /recovery code/i }));
    await enterRecovery(` ${GOOD} `);
    expect(requests.at(-1)?.path).toContain('/api/v1/auth/2fa/recover');
    expect(navigate).toHaveBeenCalledWith('/');
  });

  it('a mistyped recovery code says so and can be tried again', async () => {
    await openTotpStep();
    fireEvent.click(screen.getByRole('button', { name: /recovery code/i }));
    await enterRecovery('nope');
    expect(screen.getByText('Invalid recovery code')).toBeTruthy();
    expect(navigate).not.toHaveBeenCalled();
    // The first factor was fine: the next try still carries the session.
    expect([getToken(), getAuthMode()]).toEqual(['first-factor', 'session']);
    await enterRecovery(GOOD);
    expect(requests.at(-1)?.headers['X-Session-Token']).toBe('first-factor');
    expect(navigate).toHaveBeenCalledWith('/');
  });

  it('an expired sign-in is not reported as a wrong code', async () => {
    await openTotpStep();
    fireEvent.click(screen.getByRole('button', { name: /recovery code/i }));
    vi.stubGlobal('fetch', vi.fn(async () => json(401, { error: 'unauthorized' })));
    await enterRecovery(GOOD);
    expect(screen.getByText(/sign-in has expired/i)).toBeTruthy();
    expect(screen.queryByLabelText('Recovery Code')).toBeNull();
    expect(getToken()).toBe('');
  });

  it('can go back to the authenticator code', async () => {
    await openTotpStep();
    fireEvent.click(screen.getByRole('button', { name: /recovery code/i }));
    fireEvent.click(screen.getByRole('button', { name: /authenticator code/i }));
    expect(screen.getByLabelText('Authenticator Code')).toBeTruthy();
  });
});
