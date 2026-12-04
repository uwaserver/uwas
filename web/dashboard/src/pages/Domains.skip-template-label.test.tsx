import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import Domains from './Domains';
import { ConfirmContext } from '@/components/useConfirm';

// "Skip template, start with blank form" called selectTemplate('static'), so
// the form header said "Template: Static Site" for a blank form, and changing
// the Type dropdown never touched the template, so the label stayed stale.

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
  promptText: vi.fn().mockResolvedValue(null),
};

const flush = () => act(async () => {});

async function openAdd() {
  render(
    <MemoryRouter>
      <ConfirmContext.Provider value={confirmValue}>
        <Domains />
      </ConfirmContext.Provider>
    </MemoryRouter>,
  );
  await flush();
  fireEvent.click(screen.getByRole('button', { name: /Add Domain/ }));
  await flush();
}

const templateLabel = () => {
  const row = screen.getByText(/Template:/);
  return row.querySelector('span.font-medium')?.textContent ?? '';
};

describe('Add Domain template label', () => {
  beforeEach(() => {
    Object.values(apiMocks).forEach(fn => {
      if (vi.isMockFunction(fn)) fn.mockReset();
    });
    apiMocks.fetchDomains.mockResolvedValue([]);
    apiMocks.fetchCerts.mockResolvedValue([]);
    apiMocks.fetchPHP.mockResolvedValue([{ version: '8.3', sapi: 'fpm-fcgi', listen_addr: '127.0.0.1:9000' }]);
    apiMocks.fetchApps.mockResolvedValue([]);
    apiMocks.fetchServerIPs.mockResolvedValue({ ips: [], public_ip: '' });
    apiMocks.fetchDomainHealth.mockResolvedValue([]);
  });

  it('skipping the template shows "Custom", not "Static Site"', async () => {
    await openAdd();
    fireEvent.click(screen.getByText(/Skip template/));
    await flush();
    console.log('EXPECTED: "Custom"\nACTUAL: "' + templateLabel() + '"');
    expect(templateLabel()).toBe('Custom');
  });

  it('changing Type away from the chosen template shows "Custom"', async () => {
    await openAdd();
    fireEvent.click(screen.getByText('WordPress'));
    await flush();
    expect(templateLabel()).toBe('WordPress');
    fireEvent.change(document.getElementById('add-type') as HTMLSelectElement, { target: { value: 'static' } });
    await flush();
    console.log('EXPECTED: "Custom"\nACTUAL: "' + templateLabel() + '"');
    expect(templateLabel()).toBe('Custom');
  });

  // Control: relabelling must not change the type the skip path started with.
  it('control: skipping the template still starts with the static type', async () => {
    await openAdd();
    fireEvent.click(screen.getByText(/Skip template/));
    await flush();
    expect((document.getElementById('add-type') as HTMLSelectElement).value).toBe('static');
  });

  // Controls: the label is only reset when the type really leaves the template.
  it('control: a chosen template keeps its label until the type changes', async () => {
    await openAdd();
    fireEvent.click(screen.getByText('Static Site'));
    await flush();
    expect(templateLabel()).toBe('Static Site');
    fireEvent.change(document.getElementById('add-type') as HTMLSelectElement, { target: { value: 'static' } });
    await flush();
    expect(templateLabel()).toBe('Static Site');
  });
});
