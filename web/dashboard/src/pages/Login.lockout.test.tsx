import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import Login from './Login';
import { setToken } from '@/lib/api';

// F73319: a client locked out for its failed attempts was told that its (right)
// key or 2FA code was invalid, and so kept trying.

vi.mock('react-router', async orig => ({ ...(await orig<typeof import('react-router')>()), useNavigate: () => vi.fn() }));

const LOCKED = 'too many failed attempts, try again later';
let reply: { status: number; error: string };
const flush = () => act(async () => { await new Promise(r => setTimeout(r, 0)); });
const open = async (path: string) => { render(<MemoryRouter initialEntries={[path]}><Login /></MemoryRouter>); await flush(); };
const submitKey = async () => {
  const input = document.querySelector('input[type="password"]') as HTMLInputElement;
  fireEvent.change(input, { target: { value: 'the-key' } });
  fireEvent.submit(input.closest('form')!);
  await flush();
};
const submitCode = async () => {
  fireEvent.change(screen.getByLabelText('Authenticator Code'), { target: { value: '123456' } });
  fireEvent.click(screen.getByRole('button', { name: 'Verify' }));
  await flush();
};

describe('Login while locked out', () => {
  beforeEach(() => {
    window.history.pushState({}, '', '/_uwas/dashboard/login');
    vi.stubGlobal('fetch', vi.fn(async (url: string) => url.includes('/stats')
      ? new Response(JSON.stringify({ error: reply.error }), { status: reply.status })
      : new Response('{}', { status: 200 })));
  });
  afterEach(() => { vi.unstubAllGlobals(); setToken(''); });

  it('control: a wrong key and a wrong code', async () => {
    reply = { status: 401, error: 'unauthorized' };
    await open('/login');
    await submitKey();
    expect(screen.getByText(/Invalid API key/)).toBeTruthy();
  });
  it('control: a wrong code', async () => {
    reply = { status: 403, error: 'invalid 2FA code' };
    await open('/login?2fa=required');
    await submitCode();
    expect(screen.getByText('Invalid 2FA code')).toBeTruthy();
  });
  it('the API key form names the lockout', async () => {
    reply = { status: 429, error: LOCKED };
    await open('/login');
    await submitKey();
    expect(screen.queryByText(/Invalid API key/)).toBeNull();
    expect(screen.getByText(LOCKED)).toBeTruthy();
  });
  it('the 2FA step names the lockout', async () => {
    reply = { status: 429, error: LOCKED };
    await open('/login?2fa=required');
    await submitCode();
    expect(screen.queryByText('Invalid 2FA code')).toBeNull();
    expect(screen.getByText(LOCKED)).toBeTruthy();
  });
});
