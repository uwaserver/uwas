import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import { useEffect } from 'react';
import { MemoryRouter, Routes, Route, useNavigate } from 'react-router';
import DomainDetail from './DomainDetail';

// F73265: the page reloads the domain after an action on another tab. The reload
// put the stored values into the Security form, so edits the tab itself lists as
// "Unsaved changes" were gone without a word.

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

const page = () => (
  <MemoryRouter initialEntries={['/domains/a.example']}>
    <Routes><Route path="/domains/:host" element={<DomainDetail />} /></Routes>
  </MemoryRouter>
);
const stored = { waf: { enabled: false }, ip_blacklist: ['198.51.100.1'] } as Record<string, unknown>;
const openTab = async (name: RegExp) => { fireEvent.click(screen.getByRole('button', { name })); await settle(); };
const addBlacklistIP = async (ip: string) => {
  const input = screen.getByPlaceholderText('10.0.0.0/8');
  fireEvent.change(input, { target: { value: ip } });
  fireEvent.keyDown(input, { key: 'Enter' });
  await settle();
};

describe('unsaved Security edits', () => {
  beforeEach(() => {
    Object.values(apiMocks).forEach(fn => fn.mockReset());
    apiMocks.fetchDomainStats.mockResolvedValue({});
    apiMocks.fetchDomainAnalytics.mockResolvedValue(null);
    apiMocks.fetchDiskUsage.mockResolvedValue({ bytes: 0, human: '—' });
    apiMocks.fetchWPSites.mockResolvedValue([]);
    apiMocks.updateDomain.mockResolvedValue({ status: 'ok' });
    apiMocks.fetchDomainDetail.mockImplementation(async (host: string) => ({
      host, type: 'static', aliases: null, ssl: { mode: 'auto' }, root: '/var/www/a', security: { ...stored },
    }));
  });

  it.each(['15m0s', '45s'])('displays the stored rate window %s', async (window) => {
    apiMocks.fetchDomainDetail.mockResolvedValue({
      host: 'a.example', type: 'static', aliases: null, ssl: { mode: 'auto' }, root: '/var/www/a',
      security: { rate_limit: { requests: 10, window, by: 'ip' } },
    });
    render(page());
    await settle();
    await openTab(/^\s*Security/);
    expect(screen.getByText('Window').parentElement!.querySelector('select')!.value).toBe(window);
  });

  it('control: without edits a reload shows the stored values', async () => {
    render(page());
    await settle();
    apiMocks.fetchDomainDetail.mockResolvedValue({
      host: 'a.example', type: 'static', aliases: null, ssl: { mode: 'auto' }, root: '/var/www/a', security: { ip_blacklist: ['203.0.113.77'] },
    });
    await openTab(/^\s*Settings/);
    fireEvent.click(screen.getByTitle('Require Cloudflare origin IPs'));
    await settle();
    await openTab(/^\s*Security/);
    expect(screen.getByText('203.0.113.77')).toBeTruthy();
    expect(screen.queryByText('Unsaved changes')).toBeNull();
  });

  it('survive an action on the Settings tab and can still be saved', async () => {
    render(page());
    await settle();
    await openTab(/^\s*Security/);
    await addBlacklistIP('203.0.113.9');
    expect(screen.getByText('Unsaved changes')).toBeTruthy();
    await openTab(/^\s*Settings/);
    fireEvent.click(screen.getByTitle('Require Cloudflare origin IPs'));
    await settle();
    await openTab(/^\s*Security/);
    expect(screen.queryByText('203.0.113.9')).toBeTruthy();
    expect(screen.getByText('Unsaved changes')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: /Save Security Settings/ }));
    await settle();
    expect(apiMocks.updateDomain.mock.calls.at(-1)![1]).toMatchObject({
      security: { cloudflare_only: true, ip_blacklist: ['198.51.100.1', '203.0.113.9'] },
    });
    expect(screen.queryByText('Unsaved changes')).toBeNull();
  });

  it('are not carried to another domain', async () => {
    let go: (to: string) => void = () => {};
    const Nav = () => { const nav = useNavigate(); useEffect(() => { go = nav; }, [nav]); return null; };
    render(
      <MemoryRouter initialEntries={['/domains/a.example']}>
        <Nav />
        <Routes><Route path="/domains/:host" element={<DomainDetail />} /></Routes>
      </MemoryRouter>,
    );
    await settle();
    await openTab(/^\s*Security/);
    await addBlacklistIP('203.0.113.9');
    act(() => go('/domains/b.example'));
    await settle();
    expect(screen.queryByText('203.0.113.9')).toBeNull();
    expect(screen.queryByText('Unsaved changes')).toBeNull();
  });
});
