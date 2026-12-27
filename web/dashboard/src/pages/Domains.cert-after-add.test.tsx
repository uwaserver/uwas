import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import Domains from './Domains';
import { ConfirmContext } from '@/components/useConfirm';

// F73264: certificates were read once, when the page opened. A domain added
// afterwards (its certificate follows some minutes later) stayed at "No cert
// info" until the browser page was reloaded.

const apiMocks = vi.hoisted(() => ({
  fetchDomains: vi.fn(), addDomain: vi.fn(), updateDomain: vi.fn(), deleteDomain: vi.fn(),
  fetchDomainDetail: vi.fn(), fetchCerts: vi.fn(), purgeCacheForHost: vi.fn(), fetchPHP: vi.fn(),
  fetchServerIPs: vi.fn(), fetchDomainHealth: vi.fn(), fetchApps: vi.fn(),
  setPinCode: vi.fn(), clearPinCode: vi.fn(), bulkImportDomains: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);
vi.mock('@/components/DomainPreviewCard', () => ({ default: () => null }));

const confirmValue = { confirmAction: vi.fn().mockResolvedValue(true), promptText: vi.fn() };
const flush = () => act(async () => {});

const cert = (host: string) => ({ host, ssl_mode: 'auto', status: 'active', issuer: `CA of ${host}`, expiry: '2027-03-01', days_left: 60 });
const row = (host: string) => ({ host, type: 'static', aliases: null, ssl: 'auto', root: '' });

describe('Domains: certificate info', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    for (const f of [apiMocks.fetchPHP, apiMocks.fetchApps, apiMocks.fetchDomainHealth]) f.mockResolvedValue([]);
    apiMocks.fetchServerIPs.mockResolvedValue({ public_ip: '', ips: [] });
    apiMocks.fetchDomains.mockResolvedValue([row('a.example'), row('b.example')]);
    apiMocks.fetchDomainDetail.mockImplementation(async (host: string) => ({ ...row(host), ssl: { mode: 'auto', cert: '', key: '', min_version: '' } }));
    apiMocks.fetchCerts.mockResolvedValueOnce([cert('a.example')]);
    apiMocks.fetchCerts.mockResolvedValue([cert('a.example'), cert('b.example')]);
  });

  const open = async (host: string) => {
    render(<MemoryRouter><ConfirmContext.Provider value={confirmValue}><Domains /></ConfirmContext.Provider></MemoryRouter>);
    await flush();
    fireEvent.click(screen.getAllByText(host)[0]);
    await flush();
  };

  it('control: shows a certificate that existed when the page opened', async () => {
    await open('a.example');
    expect(screen.getByText('CA of a.example')).toBeTruthy();
  });

  it('shows one issued since the page opened', async () => {
    await open('b.example');
    expect(screen.queryByText('No cert info')).toBeNull();
    expect(screen.getByText('CA of b.example')).toBeTruthy();
  });
});
