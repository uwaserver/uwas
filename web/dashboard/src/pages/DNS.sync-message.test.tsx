import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import DNS from './DNS';
import { ConfirmContext } from '@/components/useConfirm';

// F73255: the result of a sync was cleared by the reload right after it, so
// nothing was shown; and other A records of the name, which keep sending
// visitors elsewhere, were not mentioned.

const apiMocks = vi.hoisted(() => ({
  fetchDomains: vi.fn(), checkDNS: vi.fn(), fetchDNSRecords: vi.fn(), createDNSRecord: vi.fn(),
  updateDNSRecord: vi.fn(), deleteDNSRecord: vi.fn(), syncDNS: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);

const flush = () => act(async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); });

describe('DNS: result of a sync', () => {
  beforeEach(async () => {
    vi.clearAllMocks();
    window.history.replaceState({}, '', '/dns');
    apiMocks.fetchDomains.mockResolvedValue([{ host: 'a.example', type: 'static', ssl: 'off' }]);
    apiMocks.fetchDNSRecords.mockResolvedValue({ records: [{ id: '1', type: 'A', name: 'a.example', content: 'loaded', ttl: 300, proxied: false }] });
    render(
      <MemoryRouter>
        <ConfirmContext.Provider value={{ confirmAction: vi.fn(), promptText: vi.fn() }}><DNS /></ConfirmContext.Provider>
      </MemoryRouter>,
    );
    await flush();
  });
  const sync = async () => { fireEvent.click(screen.getByRole('button', { name: /^Sync/ })); await flush(); };

  it('stays visible after the records are reloaded', async () => {
    apiMocks.syncDNS.mockResolvedValue({ status: 'synced', ip: '203.0.113.10' });
    await sync();
    expect(screen.getByText('loaded')).toBeTruthy(); // control
    expect(screen.getByText('A record synced to 203.0.113.10')).toBeTruthy();
  });

  it('names the record type of an IPv6 sync (F73533)', async () => {
    apiMocks.syncDNS.mockResolvedValue({ status: 'synced', type: 'AAAA', ip: '2001:db8::10', other_records: ['2001:db8::1'] });
    await sync();
    expect(screen.getByText('AAAA record synced to 2001:db8::10')).toBeTruthy();
    expect(screen.getByText(/also has AAAA records.*2001:db8::1/)).toBeTruthy();
  });

  it('names the other A records', async () => {
    apiMocks.syncDNS.mockResolvedValue({ status: 'synced', ip: '203.0.113.10', other_records: ['198.51.100.9'] });
    await sync();
    expect(screen.getByText('loaded')).toBeTruthy();
    expect(screen.getByText(/also has A records.*198\.51\.100\.9/)).toBeTruthy();
  });
});
