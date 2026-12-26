import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import DNS from './DNS';
import { ConfirmContext } from '@/components/useConfirm';

// F72989: saving an MX record without its priority made the API store 0, so a
// backup mail server became the preferred one. The add form had no priority
// field at all.

const apiMocks = vi.hoisted(() => ({
  fetchDomains: vi.fn(),
  checkDNS: vi.fn(),
  fetchDNSRecords: vi.fn(),
  createDNSRecord: vi.fn(),
  updateDNSRecord: vi.fn(),
  deleteDNSRecord: vi.fn(),
  syncDNS: vi.fn(),
}));

vi.mock('@/lib/api', () => apiMocks);

const flush = () => act(async () => {});

const MX = { id: 'r1', type: 'MX', name: 'x.com', content: 'backup.x.com', ttl: 300, proxied: false, priority: 20 };

describe('DNS record priority', () => {
  beforeEach(async () => {
    Object.values(apiMocks).forEach(fn => fn.mockReset());
    apiMocks.fetchDomains.mockResolvedValue([{ id: 'd1', host: 'x.com', type: 'static', ssl: 'off' }]);
    apiMocks.fetchDNSRecords.mockResolvedValue({ records: [MX] });
    apiMocks.updateDNSRecord.mockImplementation((_d: string, id: string, rec: object) => Promise.resolve({ ...rec, id }));
    apiMocks.createDNSRecord.mockImplementation((_d: string, rec: object) => Promise.resolve({ ...rec, id: 'r2' }));
    window.history.replaceState({}, '', '/dns?domain=x.com');
    render(
      <MemoryRouter initialEntries={['/dns?domain=x.com']}>
        <ConfirmContext.Provider value={{ confirmAction: vi.fn(), promptText: vi.fn() }}>
          <DNS />
        </ConfirmContext.Provider>
      </MemoryRouter>,
    );
    await flush();
    await flush();
  });

  afterEach(() => {
    window.history.replaceState({}, '', '/');
  });

  it('keeps the priority when a record is edited', async () => {
    fireEvent.click(screen.getByRole('button', { name: /^edit$/i }));
    fireEvent.change(screen.getByDisplayValue('300'), { target: { value: '600' } });
    fireEvent.click(screen.getByRole('button', { name: /^save$/i }));
    await flush();
    expect(apiMocks.updateDNSRecord).toHaveBeenCalledWith('x.com', 'r1', expect.objectContaining({ content: 'backup.x.com', ttl: 600 }));
    expect(apiMocks.updateDNSRecord.mock.calls[0][2].priority).toBe(20);
  });

  it('asks for the priority of a new MX record, and only there', async () => {
    fireEvent.click(screen.getByRole('button', { name: /add record/i }));
    expect(screen.queryByLabelText('Priority')).toBeNull();
    fireEvent.change(screen.getByDisplayValue('A'), { target: { value: 'MX' } });
    fireEvent.change(screen.getByLabelText('Priority'), { target: { value: '30' } });
    fireEvent.change(screen.getByPlaceholderText('@ or subdomain'), { target: { value: '@' } });
    fireEvent.change(screen.getByPlaceholderText('IP address or value'), { target: { value: 'mail2.x.com' } });
    fireEvent.click(screen.getByRole('button', { name: /create record/i }));
    await flush();
    expect(apiMocks.createDNSRecord).toHaveBeenCalledWith('x.com', expect.objectContaining({ type: 'MX', priority: 30 }));
  });
});
