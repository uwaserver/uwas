import { beforeEach, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen } from '@testing-library/react';
import AdminUsers from './AdminUsers';
import * as api from '@/lib/api';

// F73436: signed in with your own API key, replacing that key made the next
// request a 401: back to the login page, with the new key never seen.

vi.mock('@/components/useConfirm', () => ({ useConfirm: () => ({ confirmAction: vi.fn(async () => true) }) }));
vi.mock('@/lib/api', async (orig) => ({
  ...await orig<typeof import('@/lib/api')>(),
  fetchAdminUsers: vi.fn(), regenAdminApiKey: vi.fn(),
}));

const flush = () => act(async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); });
let tokenAtLoad: string | null;

beforeEach(() => {
  vi.mocked(api.fetchAdminUsers).mockReset().mockImplementation(async () => {
    tokenAtLoad = sessionStorage.getItem('uwas_token');
    return ['alice', 'bob'].map(username => ({ username, role: 'admin', email: '', domains: [], created_at: '' }));
  });
  vi.mocked(api.regenAdminApiKey).mockReset().mockImplementation(async (user, pw) => {
    if (user === 'alice' && !pw) throw new Error('current_password required');
    return { api_key: 'new-key' };
  });
});

const regen = async (row: number) => {
  render(<AdminUsers />);
  await flush();
  fireEvent.click(screen.getAllByTitle('Regenerate API key')[row]);
  await flush();
  if (row === 0) {
    fireEvent.change(screen.getByPlaceholderText('Current password'), { target: { value: 'hunter2-hunter2' } });
    fireEvent.click(screen.getByText('Regenerate'));
    await flush();
  }
};

it('goes on with the new key after replacing the one in use', async () => {
  api.setToken('old-key', 'api_key');
  await regen(0);
  expect(tokenAtLoad).toBe('new-key');
  expect(api.getAuthMode()).toBe('api_key');
});

it('control: a password session is left alone', async () => {
  api.setToken('session-1', 'session');
  await regen(0);
  expect(tokenAtLoad).toBe('session-1');
  expect(api.getAuthMode()).toBe('session');
});

it('control: replacing another account\'s key does not switch accounts', async () => {
  api.setToken('old-key', 'api_key');
  await regen(1);
  expect(tokenAtLoad).toBe('old-key');
});
