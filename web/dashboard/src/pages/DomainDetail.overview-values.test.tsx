import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, act } from '@testing-library/react';
import { MemoryRouter, Routes, Route } from 'react-router';
import DomainDetail from './DomainDetail';

// What the overview says must match the domain's settings and the API's units.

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

async function open(extra: Record<string, unknown>) {
  apiMocks.fetchDomainDetail.mockResolvedValue({
    host: 'a.example', type: 'static', aliases: null, ssl: { mode: 'auto' }, root: '/var/www/a',
    security: { waf: { enabled: false } }, ...extra,
  });
  const view = render(
    <MemoryRouter initialEntries={['/domains/a.example']}>
      <Routes><Route path="/domains/:host" element={<DomainDetail />} /></Routes>
    </MemoryRouter>,
  );
  await settle();
  return view;
}

const visitHref = () => screen.getByRole('link', { name: /Visit Site/ }).getAttribute('href');

describe('DomainDetail overview values', () => {
  beforeEach(() => {
    Object.values(apiMocks).forEach(fn => fn.mockReset());
    apiMocks.fetchDomainStats.mockResolvedValue({});
    apiMocks.fetchDomainAnalytics.mockResolvedValue(null);
    apiMocks.fetchDiskUsage.mockResolvedValue({ bytes: 0, human: '—' });
    apiMocks.fetchWPSites.mockResolvedValue([]);
    apiMocks.previewCacheControl.mockResolvedValue({});
  });

  it('control: links an SSL site over https and shows a stored TTL', async () => {
    const { container } = await open({ cache: { enabled: true, ttl: 120 } });
    expect(visitHref()).toBe('https://a.example');
    expect(container.textContent).toContain('120s');
  });

  // F73235: nothing answers https for a domain whose SSL mode is off.
  it('links a site without SSL over http', async () => {
    await open({ ssl: { mode: 'off' } });
    expect(visitHref()).toBe('http://a.example');
  });

  // F73236: the API leaves ttl out when the domain uses the server default.
  it('names the server default when the cache has no TTL of its own', async () => {
    const { container } = await open({ cache: { enabled: true } });
    expect(container.textContent).not.toContain('undefined');
    expect(container.textContent).toContain('server default');
  });

  // F73234: hourly_views[i] is the clock hour i, not "i hours ago".
  it('labels the traffic bars by clock hour', async () => {
    const hourly = Array(24).fill(0);
    hourly[9] = 42;
    apiMocks.fetchDomainAnalytics.mockResolvedValue({ host: 'a.example', hourly_views: hourly });
    const { container } = await open({});
    expect(screen.queryByText('now')).toBeNull();
    expect(screen.queryByText('24h ago')).toBeNull();
    expect(container.querySelector('[title="09:00 — 42 views"]')).toBeTruthy();
  });

  // F73239: the limit applies per configured window.
  it('shows the rate limit with its own window', async () => {
    await open({ security: { waf: { enabled: false }, rate_limit: { requests: 100, window: '10s' } } });
    expect(screen.getByText('Rate: 100/10s')).toBeTruthy();
  });
});
