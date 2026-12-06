import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, act } from '@testing-library/react';
import AdminUsers from './AdminUsers';

// The Domains column printed "all" for every user with an empty domain list.
// The server only gives that access to admins (CanManageDomain): a reseller or
// user with no assigned domains can manage none, so "all" was wrong for them.

const api = vi.hoisted(() => ({
  fetchAdminUsers: vi.fn(), createAdminUser: vi.fn(), updateAdminUser: vi.fn(),
  deleteAdminUser: vi.fn(), regenAdminApiKey: vi.fn(),
}));
vi.mock('@/lib/api', () => api);
vi.mock('@/components/useConfirm', () => ({ useConfirm: () => ({ confirmAction: vi.fn() }) }));

const flush = () => act(async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); });

const user = (username: string, role: string, domains: string[]) =>
  ({ username, role, email: '', domains, created_at: '2026-01-01T00:00:00Z' });

function domainsCell(username: string): string {
  const row = screen.getByText(username).closest('tr') as HTMLElement;
  return row.querySelectorAll('td')[3].textContent ?? '';
}

describe('AdminUsers domains column', () => {
  beforeEach(() => { vi.clearAllMocks(); });

  it('does not claim "all" for a reseller or user without domains', async () => {
    api.fetchAdminUsers.mockResolvedValue([
      user('boss', 'admin', []),
      user('shop', 'reseller', []),
      user('guest', 'user', []),
    ]);
    render(<AdminUsers />); await flush();
    console.log('EXPECTED: admin=all, reseller=none assigned, user=none assigned');
    console.log(`ACTUAL: admin=${domainsCell('boss')}, reseller=${domainsCell('shop')}, user=${domainsCell('guest')}`);
    expect(domainsCell('boss')).toBe('all');
    expect(domainsCell('shop')).toBe('none assigned');
    expect(domainsCell('guest')).toBe('none assigned');
  });

  it('control: assigned domains are listed for every role', async () => {
    api.fetchAdminUsers.mockResolvedValue([
      user('shop', 'reseller', ['a.example', 'b.example']),
      user('boss', 'admin', ['c.example']),
    ]);
    render(<AdminUsers />); await flush();
    expect(domainsCell('shop')).toBe('a.example, b.example');
    expect(domainsCell('boss')).toBe('c.example');
  });
});
