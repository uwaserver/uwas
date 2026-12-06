import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, act, fireEvent } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import Domains from './Domains';
import { ConfirmContext } from '@/components/useConfirm';

// #165: the destructive "also delete files" option must start unchecked.
// #143: the success message reports what the server removed and kept.

const apiMocks = vi.hoisted(() => ({
  fetchDomains: vi.fn(),
  addDomain: vi.fn(),
  updateDomain: vi.fn(),
  deleteDomain: vi.fn(),
  fetchDomainDetail: vi.fn(),
  fetchCerts: vi.fn(),
  purgeCacheForHost: vi.fn(),
  fetchPHP: vi.fn(),
  fetchServerIPs: vi.fn(),
  fetchDomainHealth: vi.fn(),
  fetchApps: vi.fn(),
  setPinCode: vi.fn(),
  clearPinCode: vi.fn(),
  bulkImportDomains: vi.fn(),
}));

vi.mock('@/lib/api', () => apiMocks);

const confirmValue = {
  confirmAction: vi.fn().mockResolvedValue(true),
  promptText: vi.fn().mockResolvedValue(''),
};

const flush = () => act(async () => {});

const domain = {
  host: 'site.example', aliases: [], type: 'php', ssl: 'off', root: '/var/www/site.example/public_html',
  status: 'active', force_ssl: false,
};

async function openConfirm() {
  render(
    <MemoryRouter>
      <ConfirmContext.Provider value={confirmValue}>
        <Domains />
      </ConfirmContext.Provider>
    </MemoryRouter>,
  );
  await flush();
  fireEvent.click(screen.getByTitle('Delete domain'));
  await flush();
  return screen.getByRole('checkbox', { name: /Also delete/ }) as HTMLInputElement;
}

describe('Domains delete cleanup', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    apiMocks.fetchDomains.mockResolvedValue([domain]);
    apiMocks.fetchCerts.mockResolvedValue([]);
    apiMocks.fetchPHP.mockResolvedValue([]);
    apiMocks.fetchServerIPs.mockResolvedValue({ ips: [] });
    apiMocks.fetchDomainHealth.mockResolvedValue([]);
    apiMocks.fetchApps.mockResolvedValue([]);
  });

  it('starts unchecked, names the directory and deletes without cleanup', async () => {
    const box = await openConfirm();
    expect(box.checked).toBe(false);
    expect(box.closest('label')?.textContent).toContain('/var/www/site.example');
    apiMocks.deleteDomain.mockResolvedValue({ status: 'deleted' });
    fireEvent.click(screen.getByText('Delete'));
    await flush();
    expect(apiMocks.deleteDomain).toHaveBeenCalledWith('site.example', false);
    expect(screen.getByText(/deleted \(files kept\)/)).toBeTruthy();
  });

  it('reports the removed directory when cleanup is chosen', async () => {
    const box = await openConfirm();
    fireEvent.click(box);
    apiMocks.deleteDomain.mockResolvedValue({ status: 'deleted', removed: ['/var/www/site.example'], kept: [] });
    fireEvent.click(screen.getByText('Delete'));
    await flush();
    expect(apiMocks.deleteDomain).toHaveBeenCalledWith('site.example', true);
    expect(screen.getByText(/removed \/var\/www\/site\.example/)).toBeTruthy();
    expect(screen.getByText(/Databases were not touched/)).toBeTruthy();
  });
});
