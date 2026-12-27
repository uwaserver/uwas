import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import { MemoryRouter, Routes, Route } from 'react-router';
import DomainDetail from './DomainDetail';

// F73052: a location needs no target: password protection, a rate limit or
// response headers for a path work on their own (server_dispatch.go), and a
// disabled basic_auth exempts a path from the site's password. "Save Routes"
// dropped every location without a target, and the server replaces the whole
// list, so saving any route removed that protection and reported success.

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

function openPage() {
  render(
    <MemoryRouter initialEntries={['/domains/a.example']}>
      <Routes>
        <Route path="/domains/:host" element={<DomainDetail />} />
      </Routes>
    </MemoryRouter>,
  );
  return settle();
}

function resetMocks() {
  Object.values(apiMocks).forEach(fn => fn.mockReset());
  apiMocks.fetchDomainStats.mockResolvedValue({});
  apiMocks.fetchDomainAnalytics.mockResolvedValue(null);
  apiMocks.fetchDiskUsage.mockResolvedValue({ bytes: 0, human: '—' });
  apiMocks.fetchWPSites.mockResolvedValue([]);
  apiMocks.updateDomain.mockResolvedValue({ status: 'ok' });
}

async function saveRoutes(locations: unknown[], edit?: () => void) {
  apiMocks.fetchDomainDetail.mockResolvedValue({
    host: 'a.example', type: 'static', aliases: null, ssl: { mode: 'auto' }, root: '/var/www/a', locations,
  });
  await openPage();
  fireEvent.click(screen.getByRole('button', { name: /Routes/ }));
  await settle();
  edit?.();
  await settle();
  fireEvent.click(screen.getByRole('button', { name: /Save Routes/ }));
  await settle();
  return (apiMocks.updateDomain.mock.calls[0][1] as { locations: unknown[] }).locations;
}

const PROXY = { match: '/api/', proxy_pass: 'http://127.0.0.1:4000', strip_prefix: false };

describe('Save Routes keeps locations without a target', () => {
  beforeEach(resetMocks);

  it('control: a route with a target is saved unchanged', async () => {
    expect(await saveRoutes([PROXY])).toEqual([PROXY]);
  });

  it('control: an empty new route is still left out', async () => {
    const saved = await saveRoutes([PROXY], () => fireEvent.click(screen.getByRole('button', { name: /Add Route/ })));
    expect(saved).toEqual([PROXY]);
  });

  it.each([
    ['a password', { match: '/admin/', basic_auth: { enabled: true, realm: 'Staff', users: { ada: '$2a$10$hash' } } }],
    ['a rate limit', { match: '/wp-login.php', rate_limit: { requests: 5, window: '1m0s', by: 'ip' } }],
    ['response headers', { match: '/embed/', headers: { 'X-Frame-Options': 'DENY' } }],
    ['an exemption from the site password', { match: '/hook/', basic_auth: { enabled: false } }],
    ['a proxied exemption', { ...PROXY, match: '/hook/', basic_auth: { enabled: false } }],
  ])('keeps a location that only carries %s', async (_what, location) => {
    expect(await saveRoutes([PROXY, location])).toEqual([PROXY, location]);
  });
});
