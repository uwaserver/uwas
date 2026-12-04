import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, act, fireEvent } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import Domains from './Domains';
import { ConfirmContext } from '@/components/useConfirm';

// Bulk import: an older server answers with JSON null for an empty list
// ({"added":[...],"skipped":null}). Reading .length on it threw, the error
// banner replaced the result and the domain list was never reloaded.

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
  promptText: vi.fn().mockResolvedValue('fresh-one.org\nfresh-two.org'),
};

const flush = () => act(async () => {});

describe('Domains bulk import with null lists', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    apiMocks.fetchDomains.mockResolvedValue([]);
    apiMocks.fetchCerts.mockResolvedValue([]);
    apiMocks.fetchPHP.mockResolvedValue([]);
    apiMocks.fetchServerIPs.mockResolvedValue({ ips: [] });
    apiMocks.fetchDomainHealth.mockResolvedValue([]);
    apiMocks.fetchApps.mockResolvedValue([]);
    confirmValue.promptText.mockResolvedValue('fresh-one.org\nfresh-two.org');
  });

  async function runImport(response: unknown) {
    apiMocks.bulkImportDomains.mockResolvedValue(response);
    render(
      <MemoryRouter>
        <ConfirmContext.Provider value={confirmValue}>
          <Domains />
        </ConfirmContext.Provider>
      </MemoryRouter>,
    );
    await flush();
    const callsBefore = apiMocks.fetchDomains.mock.calls.length;
    fireEvent.click(screen.getByText('Bulk Import'));
    await flush();
    await flush();
    return callsBefore;
  }

  it('shows the counts and reloads the list when skipped is null', async () => {
    const callsBefore = await runImport({ added: ['fresh-one.org', 'fresh-two.org'], skipped: null });
    const text = document.body.textContent ?? '';
    console.log('EXPECTED: "Added 2, skipped 0" and a list reload');
    console.log('ACTUAL: reloaded=' + (apiMocks.fetchDomains.mock.calls.length > callsBefore) + ' text=' + (text.match(/Added \d+, skipped \d+|Cannot read[^.]*/)?.[0] ?? 'none'));
    expect(screen.getByText('Added 2, skipped 0')).toBeTruthy();
    expect(apiMocks.fetchDomains.mock.calls.length).toBeGreaterThan(callsBefore);
  });

  it('shows the counts and reloads the list when added is null', async () => {
    const callsBefore = await runImport({ added: null, skipped: ['existing.org'] });
    expect(screen.getByText('Added 0, skipped 1')).toBeTruthy();
    expect(apiMocks.fetchDomains.mock.calls.length).toBeGreaterThan(callsBefore);
  });

  it('control: arrays keep working', async () => {
    await runImport({ added: ['fresh-one.org'], skipped: [] });
    expect(screen.getByText('Added 1, skipped 0')).toBeTruthy();
  });
});
