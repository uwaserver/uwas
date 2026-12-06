import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import { MemoryRouter, Routes, Route } from 'react-router';
import DomainDetail from './DomainDetail';

// #170: a toggled Security switch is only local state until Save, so the tab
// must say so instead of looking stored.

const apiMocks = vi.hoisted(() => ({
  fetchDomainDetail: vi.fn(),
  updateDomain: vi.fn(),
  fetchDomainStats: vi.fn(),
  fetchDiskUsage: vi.fn(),
  fetchDomainAnalytics: vi.fn(),
  fetchWPSites: vi.fn(),
  wpSecurityStatus: vi.fn(),
  wpHarden: vi.fn(),
  wpListUsers: vi.fn(),
  wpChangePassword: vi.fn(),
  wpUpdateCore: vi.fn(),
  wpUpdatePlugins: vi.fn(),
  wpFixPermissions: vi.fn(),
  wpToggleDebug: vi.fn(),
  wpErrorLog: vi.fn(),
  wpOptimizeDB: vi.fn(),
  wpPluginAction: vi.fn(),
  previewCacheControl: vi.fn(),
}));

vi.mock('@/lib/api', () => apiMocks);

const settle = () => act(async () => {
  for (let i = 0; i < 20; i++) await Promise.resolve();
});

describe('Security tab unsaved state', () => {
  beforeEach(() => {
    Object.values(apiMocks).forEach(fn => fn.mockReset());
    apiMocks.fetchDomainStats.mockResolvedValue({});
    apiMocks.fetchDomainAnalytics.mockResolvedValue(null);
    apiMocks.fetchDiskUsage.mockResolvedValue({ bytes: 0, human: '—' });
    apiMocks.fetchWPSites.mockResolvedValue([]);
    apiMocks.updateDomain.mockResolvedValue({ status: 'ok' });
    apiMocks.fetchDomainDetail.mockResolvedValue({
      host: 'a.example', type: 'static', aliases: null, ssl: { mode: 'auto' }, root: '/var/www/a',
      security: { waf: { enabled: false } },
    });
  });

  it('flags a toggled WAF as unsaved until it is saved', async () => {
    render(
      <MemoryRouter initialEntries={['/domains/a.example']}>
        <Routes>
          <Route path="/domains/:host" element={<DomainDetail />} />
        </Routes>
      </MemoryRouter>,
    );
    await settle();
    fireEvent.click(screen.getByRole('button', { name: /Security/ }));
    await settle();
    expect(screen.queryByText('Unsaved changes')).toBeNull();

    const wafToggle = screen.getByText('WAF', { selector: 'p' }).parentElement!.parentElement!.querySelector('button')!;
    fireEvent.click(wafToggle);
    await settle();
    expect(screen.getByText('Unsaved changes')).toBeTruthy();
    expect(screen.getByText(/not stored until you press Save Security Settings/)).toBeTruthy();

    fireEvent.click(wafToggle);
    await settle();
    expect(screen.queryByText('Unsaved changes')).toBeNull();

    fireEvent.click(wafToggle);
    await settle();
    fireEvent.click(screen.getByRole('button', { name: /Save Security Settings/ }));
    await settle();
    expect(apiMocks.updateDomain).toHaveBeenCalledTimes(1);
    expect(screen.queryByText('Unsaved changes')).toBeNull();
  });
});
