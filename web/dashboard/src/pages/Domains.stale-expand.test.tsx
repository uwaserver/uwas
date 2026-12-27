import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import Domains from './Domains';
import { ConfirmContext } from '@/components/useConfirm';

// F73055: expanding a second domain while the first one's details were still
// loading showed the first one's details under the second row when they arrived
// last. Purge Cache and Website Preview there act on the host in the details.

const apiMocks = vi.hoisted(() => ({
  fetchDomains: vi.fn(), addDomain: vi.fn(), updateDomain: vi.fn(), deleteDomain: vi.fn(),
  fetchDomainDetail: vi.fn(), fetchCerts: vi.fn(), purgeCacheForHost: vi.fn(), fetchPHP: vi.fn(),
  fetchServerIPs: vi.fn(), fetchDomainHealth: vi.fn(), fetchApps: vi.fn(), setPinCode: vi.fn(),
  clearPinCode: vi.fn(), bulkImportDomains: vi.fn(), fetchPreviewLinks: vi.fn(),
  createPreviewLink: vi.fn(), revokePreviewLink: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);

const confirmValue = { confirmAction: vi.fn(), promptText: vi.fn() };
const flush = () => act(async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); });
const row = (host: string) => ({ host, type: 'static', aliases: null, ssl: 'auto', root: `/var/www/${host}` });
const detail = (host: string) => ({ ...row(host), ssl: { mode: 'auto', cert: '', key: '', min_version: '' } });

let answers: Record<string, { ok: () => void; fail: () => void }>;

describe('Domains: details that arrive after another row was expanded', () => {
  beforeEach(async () => {
    vi.clearAllMocks();
    answers = {};
    apiMocks.fetchDomains.mockResolvedValue([row('a.example'), row('b.example')]);
    for (const fn of [apiMocks.fetchCerts, apiMocks.fetchPHP, apiMocks.fetchDomainHealth, apiMocks.fetchApps, apiMocks.fetchPreviewLinks]) fn.mockResolvedValue([]);
    apiMocks.fetchServerIPs.mockResolvedValue({ ips: [], public_ip: '' });
    apiMocks.purgeCacheForHost.mockResolvedValue({ status: 'ok', count: 1 });
    apiMocks.fetchDomainDetail.mockImplementation((host: string) => new Promise((resolve, reject) => {
      answers[host] = { ok: () => resolve(detail(host)), fail: () => reject(new Error('nope')) };
    }));
    render(<MemoryRouter><ConfirmContext.Provider value={confirmValue}><Domains /></ConfirmContext.Provider></MemoryRouter>);
    await flush();
  });

  const expand = async (host: string) => { fireEvent.click(screen.getAllByText(host)[0].closest('tr')!); await flush(); };
  const purge = async () => { fireEvent.click(screen.getByRole('button', { name: /Purge Cache/ })); await flush(); };

  it('control: purges the expanded domain', async () => {
    await expand('b.example');
    answers['b.example'].ok(); await flush();
    await purge();
    expect(apiMocks.purgeCacheForHost).toHaveBeenCalledWith('b.example');
  });

  it.each(['ok', 'fail'] as const)('keeps the second domain when the first one answers late (%s)', async how => {
    await expand('a.example');
    await expand('b.example');
    answers['b.example'].ok(); await flush();
    answers['a.example'][how](); await flush();
    await purge();
    expect(apiMocks.purgeCacheForHost).toHaveBeenCalledWith('b.example');
  });

  it('still shows loading while only the first one has answered', async () => {
    await expand('a.example');
    await expand('b.example');
    answers['a.example'].ok(); await flush();
    expect(screen.queryByText('Loading domain details...')).not.toBeNull();
    expect(screen.queryByRole('button', { name: /Purge Cache/ })).toBeNull();
  });
});
