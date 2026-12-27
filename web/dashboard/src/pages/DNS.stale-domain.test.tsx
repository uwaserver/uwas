import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import DNS from './DNS';
import { ConfirmContext } from '@/components/useConfirm';

// F73083: answers for the domain selected before were shown under the one
// selected now. Edit and Delete in that list then addressed the other
// domain's records.

const apiMocks = vi.hoisted(() => ({
  fetchDomains: vi.fn(), checkDNS: vi.fn(), fetchDNSRecords: vi.fn(), createDNSRecord: vi.fn(),
  updateDNSRecord: vi.fn(), deleteDNSRecord: vi.fn(), syncDNS: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);

const flush = () => act(async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); });
const record = (host: string) => ({ id: `id-${host}`, type: 'A', name: host, content: `content of ${host}`, ttl: 300, proxied: false });

type Settle = (v: unknown) => void;
let gates: Record<string, Settle>;
const park = (kind: string) => (host: string) => new Promise((resolve, reject) => {
  gates[`${kind}:${host}`] = v => (v instanceof Error ? reject(v) : resolve(v));
});

describe('DNS: answers for a domain no longer selected', () => {
  beforeEach(async () => {
    vi.clearAllMocks();
    gates = {};
    window.history.replaceState({}, '', '/dns');
    apiMocks.fetchDomains.mockResolvedValue(['a.example', 'b.example'].map(host => ({ host, type: 'static', ssl: 'off' })));
    apiMocks.fetchDNSRecords.mockImplementation(park('records'));
    apiMocks.checkDNS.mockImplementation(park('check'));
    apiMocks.syncDNS.mockImplementation(park('sync'));
    apiMocks.createDNSRecord.mockImplementation(park('create'));
    render(
      <MemoryRouter>
        <ConfirmContext.Provider value={{ confirmAction: vi.fn().mockResolvedValue(true), promptText: vi.fn() }}><DNS /></ConfirmContext.Provider>
      </MemoryRouter>,
    );
    await flush();
  });

  const press = async (name: string) => { fireEvent.click(screen.getByRole('button', { name })); await flush(); };
  const toB = async () => { fireEvent.change(screen.getAllByRole('combobox')[0], { target: { value: 'b.example' } }); await flush(); };
  const answer = async (key: string, v: unknown) => { gates[key](v); await flush(); };
  const shown = () => ['a.example', 'b.example'].filter(h => screen.queryByText(`content of ${h}`));

  it('control: shows the records of the selected domain', async () => {
    await press('Load Records');
    await answer('records:a.example', { records: [record('a.example')] });
    expect(shown()).toEqual(['a.example']);
  });

  it('drops the records of the domain selected before', async () => {
    await press('Load Records');
    await toB();
    await answer('records:a.example', { records: [record('a.example')] });
    expect(shown()).toEqual([]);
  });

  it('keeps the new records when the old ones answer last', async () => {
    await press('Load Records');
    await toB();
    // Load Records must be usable at once for the new domain.
    await press('Load Records');
    expect(Object.keys(gates)).toContain('records:b.example');
    await answer('records:b.example', { records: [record('b.example')] });
    await answer('records:a.example', { records: [record('a.example')] });
    expect(shown()).toEqual(['b.example']);
  });

  it('does not report the old domain\'s failure', async () => {
    await press('Load Records');
    await toB();
    await answer('records:a.example', new Error('zone lookup failed'));
    expect(screen.queryByText('zone lookup failed')).toBeNull();
  });

  it('a sync finished late neither claims nor loads anything here', async () => {
    await press('Sync A Record');
    await toB();
    await answer('sync:a.example', { ip: '192.0.2.1' });
    expect(screen.queryByText('A record synced to 192.0.2.1')).toBeNull();
    expect(apiMocks.fetchDNSRecords).not.toHaveBeenCalled();
  });

  it('drops a late check result', async () => {
    await press('Check DNS');
    await toB();
    await answer('check:a.example', { domain: 'a.example', points_here: true, server_ips: [] });
    expect(screen.queryByText('Points to this server')).toBeNull();
  });
});
