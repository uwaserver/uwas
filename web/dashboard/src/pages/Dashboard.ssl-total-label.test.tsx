import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, act } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import Dashboard from './Dashboard';

// The SSL card printed certs.length under the label "Total domains". The
// certs endpoint returns one row per hostname (apex + www), so two domains
// showed as 4. The count and its label must describe the same unit.

const apiMocks = vi.hoisted(() => ({
  fetchDomains: vi.fn(),
  fetchCerts: vi.fn(),
  fetchSecurityStats: vi.fn(),
  fetchPHP: vi.fn(),
  fetchSystem: vi.fn(),
  fetchDomainHealth: vi.fn(),
}));

vi.mock('@/lib/api', () => apiMocks);
vi.mock('@/hooks/useStats', () => ({
  useStats: () => ({ stats: null, health: null, history: [], error: null }),
}));

const flush = () => act(async () => {});

const cert = (host: string, domain: string) => ({
  host, domain, ssl_mode: 'auto', status: 'active', issuer: '', expiry: '', days_left: 60,
});

describe('Dashboard SSL card total', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    apiMocks.fetchDomains.mockResolvedValue([{ host: 'a.test' }, { host: 'b.test' }]);
    apiMocks.fetchCerts.mockResolvedValue([
      cert('a.test', 'a.test'), cert('www.a.test', 'a.test'),
      cert('b.test', 'b.test'), cert('www.b.test', 'b.test'),
    ]);
    apiMocks.fetchSecurityStats.mockResolvedValue(null);
    apiMocks.fetchPHP.mockResolvedValue([]);
    apiMocks.fetchSystem.mockResolvedValue(null);
    apiMocks.fetchDomainHealth.mockResolvedValue([]);
  });

  it('labels the 4 cert rows of 2 domains as hostnames, not domains', async () => {
    render(<MemoryRouter><Dashboard /></MemoryRouter>);
    await flush();
    const labelEl = screen.getAllByText(/^Total (domains|hostnames)$/)[0];
    const label = labelEl.textContent ?? '';
    const value = labelEl.parentElement?.lastElementChild?.textContent ?? '';
    console.log('EXPECTED: "Total hostnames"=4 (or "Total domains"=2)');
    console.log(`ACTUAL: "${label}"=${value}`);
    const ok = (/hostnames/i.test(label) && value === '4') || (/domains/i.test(label) && value === '2');
    expect(ok).toBe(true);
  });

  it('control: Active and Pending counts are unchanged', async () => {
    apiMocks.fetchCerts.mockResolvedValue([
      cert('a.test', 'a.test'), { ...cert('www.a.test', 'a.test'), status: 'pending' },
    ]);
    render(<MemoryRouter><Dashboard /></MemoryRouter>);
    await flush();
    const row = (name: string) => screen.getByText(name).parentElement?.lastElementChild?.textContent;
    expect(row('Active')).toBe('1');
    expect(row('Pending')).toBe('1');
  });
});
