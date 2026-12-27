import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import { MemoryRouter, Routes, Route } from 'react-router';
import DomainDetail from './DomainDetail';

// F73051: the server replaces the whole security block (config.MergeDomain),
// and the "Cloudflare Only" switch on the Settings tab rebuilds it from the
// loaded domain. Saving the Security tab did not update that copy, so flipping
// the switch afterwards put the old rules back: a blacklist entry or the WAF
// just saved was gone.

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

type Security = { waf?: { enabled: boolean }; ip_blacklist?: string[]; cloudflare_only?: boolean };
const sentSecurity = (call: number) => (apiMocks.updateDomain.mock.calls[call][1] as { security: Security }).security;

async function toggleCloudflareOnly() {
  fireEvent.click(screen.getByRole('button', { name: /^\s*Settings/ }));
  await settle();
  fireEvent.click(screen.getByTitle('Require Cloudflare origin IPs'));
  await settle();
}

describe('Cloudflare Only after saving the Security tab', () => {
  beforeEach(async () => {
    resetMocks();
    apiMocks.fetchDomainDetail.mockResolvedValue({
      host: 'a.example', type: 'static', aliases: null, ssl: { mode: 'auto' }, root: '/var/www/a',
      security: { waf: { enabled: false }, ip_blacklist: ['198.51.100.1'], geo_block_countries: ['KP'] },
    });
    await openPage();
  });

  it('control: without a save it keeps the loaded rules', async () => {
    await toggleCloudflareOnly();
    expect(sentSecurity(0)).toMatchObject({ cloudflare_only: true, ip_blacklist: ['198.51.100.1'], geo_block_countries: ['KP'] });
  });

  it('keeps the rules that were just saved', async () => {
    fireEvent.click(screen.getByRole('button', { name: /^\s*Security/ }));
    await settle();
    fireEvent.click(screen.getByText('WAF', { selector: 'p' }).parentElement!.parentElement!.querySelector('button')!);
    const input = screen.getByPlaceholderText('10.0.0.0/8');
    fireEvent.change(input, { target: { value: '203.0.113.9' } });
    fireEvent.keyDown(input, { key: 'Enter' });
    await settle();
    fireEvent.click(screen.getByRole('button', { name: /Save Security Settings/ }));
    await settle();
    expect(sentSecurity(0).ip_blacklist).toEqual(['198.51.100.1', '203.0.113.9']);

    await toggleCloudflareOnly();
    expect(sentSecurity(1)).toMatchObject({
      cloudflare_only: true,
      waf: { enabled: true },
      ip_blacklist: ['198.51.100.1', '203.0.113.9'],
      geo_block_countries: ['KP'],
    });
  });
});
