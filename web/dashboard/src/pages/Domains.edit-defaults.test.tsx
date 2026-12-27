import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import Domains from './Domains';
import { ConfirmContext } from '@/components/useConfirm';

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

const flush = () => act(async () => {});
const confirmValue = { confirmAction: vi.fn(), promptText: vi.fn() };

async function edit(cache: Record<string, unknown>) {
  apiMocks.fetchDomainDetail.mockResolvedValue({
    host: 'x.com', type: 'static', aliases: null, ssl: { mode: 'auto' }, root: '/srv/sites/x', cache,
  });
  render(
    <MemoryRouter>
      <ConfirmContext.Provider value={confirmValue}><Domains /></ConfirmContext.Provider>
    </MemoryRouter>,
  );
  await flush();
  fireEvent.click(screen.getByTitle('Edit domain'));
  await flush();
}

async function save() {
  fireEvent.click(screen.getByRole('button', { name: 'Update Domain' }));
  await flush();
  const body = apiMocks.updateDomain.mock.calls[0][1];
  return JSON.parse(JSON.stringify(body)) as { cache: Record<string, unknown> };
}

describe('Domain edit form keeps server defaults', () => {
  beforeEach(() => {
    Object.values(apiMocks).forEach(fn => fn.mockReset());
    apiMocks.fetchDomains.mockResolvedValue([{ host: 'x.com', type: 'static', aliases: null, ssl: 'auto', root: '/srv/sites/x' }]);
    apiMocks.fetchCerts.mockResolvedValue([]);
    apiMocks.fetchPHP.mockResolvedValue([]);
    apiMocks.fetchServerIPs.mockResolvedValue({ ips: [] });
    apiMocks.fetchDomainHealth.mockResolvedValue([]);
    apiMocks.fetchApps.mockResolvedValue([]);
    apiMocks.updateDomain.mockResolvedValue({});
  });

  it('control: sends a stored TTL back unchanged', async () => {
    await edit({ enabled: true, ttl: 120 });
    expect((await save()).cache).toEqual({ enabled: true, ttl: 120 });
  });

  // F73236: a domain without its own TTL follows global.cache.default_ttl. Any
  // edit used to pin it to 3600.
  it('does not invent a TTL for a domain that uses the server default', async () => {
    await edit({ enabled: true, tags: ['site:x'] });
    expect((await save()).cache).toEqual({ enabled: true, tags: ['site:x'] });
  });

  // F73239: the form named /var/www/<host> whatever the domain's root was.
  it('shows the root the domain really has', async () => {
    await edit({ enabled: false });
    expect(screen.getByText('/srv/sites/x')).toBeTruthy();
    expect(screen.queryByText('/var/www/x.com/public_html/')).toBeNull();
  });
});
