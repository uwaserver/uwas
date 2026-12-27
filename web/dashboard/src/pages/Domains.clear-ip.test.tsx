import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import Domains from './Domains';
import { ConfirmContext } from '@/components/useConfirm';

// F73081: choosing "Shared (all IPs)" for a domain with its own address left
// the field out of the request, so the edit said it worked and the address
// stayed.

const apiMocks = vi.hoisted(() => ({
  fetchDomains: vi.fn(), addDomain: vi.fn(), updateDomain: vi.fn(), deleteDomain: vi.fn(),
  fetchDomainDetail: vi.fn(), fetchCerts: vi.fn(), purgeCacheForHost: vi.fn(), fetchPHP: vi.fn(),
  fetchServerIPs: vi.fn(), fetchDomainHealth: vi.fn(), fetchApps: vi.fn(),
  setPinCode: vi.fn(), clearPinCode: vi.fn(), bulkImportDomains: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);

const confirmValue = { confirmAction: vi.fn().mockResolvedValue(true), promptText: vi.fn() };
const flush = () => act(async () => {});

async function submit(savedIP: string | undefined, choose?: string) {
  apiMocks.fetchDomainDetail.mockResolvedValue({
    host: 'a.example', type: 'static', aliases: null, root: '', canonical_host: 'apex', ip: savedIP,
    ssl: { mode: 'auto', force_ssl: false, cert: '', key: '', min_version: '' },
  });
  render(<MemoryRouter><ConfirmContext.Provider value={confirmValue}><Domains /></ConfirmContext.Provider></MemoryRouter>);
  await flush();
  fireEvent.click(screen.getByTitle('Edit domain'));
  await flush();
  if (choose !== undefined) fireEvent.change(screen.getByLabelText('IP Address'), { target: { value: choose } });
  fireEvent.click(screen.getByRole('button', { name: 'Update Domain' }));
  await flush();
  return apiMocks.updateDomain.mock.calls[0][1] as Record<string, unknown>;
}

describe('Domains: the IP address of an edited domain', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    apiMocks.fetchDomains.mockResolvedValue([{ host: 'a.example', type: 'static', aliases: null, ssl: 'auto', root: '' }]);
    apiMocks.updateDomain.mockResolvedValue({});
    apiMocks.fetchCerts.mockResolvedValue([]);
    apiMocks.fetchPHP.mockResolvedValue([]);
    apiMocks.fetchApps.mockResolvedValue([]);
    apiMocks.fetchDomainHealth.mockResolvedValue([]);
    apiMocks.fetchServerIPs.mockResolvedValue({
      public_ip: '', ips: ['10.0.0.5', '10.0.0.6'].map(ip => ({ ip, version: 4, interface: 'eth0', primary: false })),
    });
  });

  it('control: sends a newly chosen address', async () => {
    expect((await submit('10.0.0.5', '10.0.0.6')).ip).toBe('10.0.0.6');
  });

  it('control: leaves the field out for a shared domain', async () => {
    expect(await submit(undefined)).not.toHaveProperty('ip');
  });

  it('sends an empty address when changed to shared', async () => {
    expect((await submit('10.0.0.5', '')).ip).toBe('');
  });
});
