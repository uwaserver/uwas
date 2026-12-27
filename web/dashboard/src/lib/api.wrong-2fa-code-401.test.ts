import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { disable2FA, getToken, setToken, useRecoveryCode as redeemRecoveryCode, verify2FA } from './api';

// F73229: the server answers a mistyped 2FA or recovery code with 401. The
// session is still good, so the operator must stay signed in and see why.
describe('wrong 2FA code', () => {
  const reply = (error: string) => vi.stubGlobal('fetch', vi.fn(async () =>
    new Response(JSON.stringify({ error }), { status: 401, headers: { 'Content-Type': 'application/json' } })));

  beforeEach(() => {
    window.history.replaceState(null, '', '/login'); // no navigation in jsdom
    setToken('tok', 'api_key');
  });
  afterEach(() => vi.unstubAllGlobals());

  it('control: an expired session still signs out', async () => {
    reply('unauthorized');
    await expect(verify2FA('123456')).rejects.toThrow('Unauthorized');
    expect(getToken()).toBeFalsy();
  });

  it.each([
    ['verify', () => verify2FA('000000'), 'invalid code'],
    ['disable', () => disable2FA('000000'), 'invalid code'],
    ['recover', () => redeemRecoveryCode('nope'), 'invalid recovery code'],
  ])('%s keeps the session and gives the reason', async (_name, call, error) => {
    reply(error);
    await expect(call()).rejects.toThrow(error);
    expect(getToken()).toBe('tok');
  });
});
