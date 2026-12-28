import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import Domains from './Domains';
import { ConfirmContext } from '@/components/useConfirm';

// F73355: a refused add or edit was reported at the top of the page only,
// under the dialog's dark overlay, so the button seemed to do nothing.

const apiMocks = vi.hoisted(() => ({
  fetchDomains: vi.fn(), addDomain: vi.fn(), updateDomain: vi.fn(), deleteDomain: vi.fn(),
  fetchDomainDetail: vi.fn(), fetchCerts: vi.fn(), purgeCacheForHost: vi.fn(), fetchPHP: vi.fn(),
  fetchServerIPs: vi.fn(), fetchDomainHealth: vi.fn(), fetchApps: vi.fn(),
  setPinCode: vi.fn(), clearPinCode: vi.fn(), bulkImportDomains: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);
const confirmValue = { confirmAction: vi.fn().mockResolvedValue(true), promptText: vi.fn() };
const flush = () => act(async () => {});
const page = async () => {
  render(<MemoryRouter><ConfirmContext.Provider value={confirmValue}><Domains /></ConfirmContext.Provider></MemoryRouter>);
  await flush();
};
const refused = () => screen.getAllByText(/domain already exists/);
const click = async (name: string | RegExp) => { fireEvent.click(screen.getAllByRole('button', { name })[0]); await flush(); };

describe('Domains: an error while a dialog is open', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    apiMocks.fetchDomains.mockResolvedValue([{ host: 'a.example', type: 'static', aliases: null, ssl: 'auto', root: '' }]);
    for (const f of ['fetchCerts', 'fetchPHP', 'fetchApps', 'fetchDomainHealth'] as const) apiMocks[f].mockResolvedValue([]);
    apiMocks.fetchServerIPs.mockResolvedValue({ public_ip: '', ips: [] });
    for (const f of ['addDomain', 'updateDomain', 'fetchDomainDetail'] as const) apiMocks[f].mockRejectedValue(new Error('domain already exists'));
  });

  it('control: without a dialog it is on the page', async () => {
    await page();
    fireEvent.click(screen.getByTitle('Edit domain')); await flush();
    expect(refused()).toHaveLength(1);
  });

  it('add domain', async () => {
    await page();
    await click('Add Domain');
    await click(/Skip template/);
    const host = screen.getByLabelText('Host');
    fireEvent.change(host, { target: { value: 'b.example' } });
    fireEvent.submit(host.closest('form')!); await flush();
    expect(refused()).toHaveLength(1);
    expect(host.closest('form')!.contains(refused()[0])).toBe(true);
  });

  it('add redirect', async () => {
    await page();
    await click('Add Redirect');
    const host = screen.getByPlaceholderText('old-domain.com');
    fireEvent.change(host, { target: { value: 'b.example' } });
    fireEvent.submit(host.closest('form')!); await flush();
    expect(refused()).toHaveLength(1);
    expect(host.closest('form')!.contains(refused()[0])).toBe(true);
  });
});
