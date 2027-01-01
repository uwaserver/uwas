import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import Domains from './Domains';
import { ConfirmContext } from '@/components/useConfirm';

// The proxy handler only tunnels Upgrade requests when proxy.websocket is
// true, but the Add/Edit Domain form had no field for it and built the proxy
// block from upstreams + algorithm only. WebSocket apps (Uptime Kuma, n8n,
// Socket.IO) loaded their page and then failed with 400 on the upgrade, and
// the flag could only be set through the API.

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

type Body = Record<string, Record<string, unknown> & { upstreams?: { address: string }[] }>;

const flush = () => act(async () => {});

const wsBox = () => screen.getByLabelText(/WebSocket/) as HTMLInputElement;

function renderPage() {
  render(
    <MemoryRouter>
      <ConfirmContext.Provider value={confirmValue}>
        <Domains />
      </ConfirmContext.Provider>
    </MemoryRouter>,
  );
}

async function openAddWithTemplate(label: string) {
  renderPage();
  await flush();
  fireEvent.click(screen.getByRole('button', { name: /Add Domain/ }));
  await flush();
  fireEvent.click(screen.getByText(label));
  await flush();
}

async function submitAdd(upstream: string) {
  fireEvent.change(document.getElementById('add-host') as HTMLInputElement, { target: { value: 'app.example.com' } });
  fireEvent.change(screen.getAllByPlaceholderText('http://127.0.0.1:3000')[0], { target: { value: upstream } });
  fireEvent.submit(document.querySelector('form') as HTMLFormElement);
  await flush();
  expect(apiMocks.addDomain).toHaveBeenCalledTimes(1);
  return apiMocks.addDomain.mock.calls[0][0] as Body;
}

async function openEdit(proxy: Record<string, unknown>) {
  apiMocks.fetchDomains.mockResolvedValue([{ host: 'api.example.com', type: 'proxy', aliases: null, ssl: 'auto', root: '' }]);
  apiMocks.fetchDomainDetail.mockResolvedValue({
    host: 'api.example.com',
    type: 'proxy',
    aliases: null,
    ssl: { mode: 'auto', force_ssl: false, cert: '', key: '', min_version: '' },
    root: '',
    canonical_host: 'apex',
    proxy,
  });
  apiMocks.updateDomain.mockResolvedValue({});
  renderPage();
  await flush();
  fireEvent.click(screen.getByTitle('Edit domain'));
  await flush();
}

async function submitEdit() {
  fireEvent.click(screen.getByRole('button', { name: 'Update Domain' }));
  await flush();
  expect(apiMocks.updateDomain).toHaveBeenCalledTimes(1);
  return apiMocks.updateDomain.mock.calls[0][1] as Body;
}

const UPSTREAMS = [{ address: '10.0.0.1:8080', weight: 1 }];

describe('Domain form proxy WebSocket toggle', () => {
  beforeEach(() => {
    Object.values(apiMocks).forEach(fn => {
      if (vi.isMockFunction(fn)) fn.mockReset();
    });
    apiMocks.fetchDomains.mockResolvedValue([]);
    apiMocks.addDomain.mockResolvedValue({});
    apiMocks.fetchCerts.mockResolvedValue([]);
    apiMocks.fetchPHP.mockResolvedValue([]);
    apiMocks.fetchApps.mockResolvedValue([]);
    apiMocks.fetchServerIPs.mockResolvedValue({ ips: [], public_ip: '' });
    apiMocks.fetchDomainHealth.mockResolvedValue([]);
  });

  it('"Reverse Proxy to App" starts with WebSocket on and sends it', async () => {
    await openAddWithTemplate('Reverse Proxy to App');
    expect(wsBox().checked).toBe(true);
    const body = await submitAdd('http://127.0.0.1:3001');
    console.log('EXPECTED: proxy.websocket === true\nACTUAL: ' + JSON.stringify(body.proxy));
    expect(body.proxy.websocket).toBe(true);
  });

  it('plain "Reverse Proxy" starts with WebSocket off', async () => {
    await openAddWithTemplate('Reverse Proxy');
    expect(wsBox().checked).toBe(false);
    const body = await submitAdd('http://127.0.0.1:3000');
    expect(body.proxy.websocket).toBe(false);
  });

  it('turning the toggle on while editing reaches the saved block', async () => {
    await openEdit({ upstreams: UPSTREAMS, algorithm: 'round-robin' });
    expect(wsBox().checked).toBe(false);
    fireEvent.click(wsBox());
    const body = await submitEdit();
    console.log('EXPECTED: proxy.websocket === true\nACTUAL: ' + JSON.stringify(body.proxy));
    expect(body.proxy.websocket).toBe(true);
    expect(body.proxy.upstreams).toEqual(UPSTREAMS);
  });

  it('loads a saved websocket flag and can switch it off', async () => {
    await openEdit({ upstreams: UPSTREAMS, algorithm: 'round-robin', websocket: true, grpc: true });
    expect(wsBox().checked).toBe(true);
    fireEvent.click(wsBox());
    const body = await submitEdit();
    expect(body.proxy.websocket).toBe(false);
    // Control: the other saved settings stay in the block.
    expect(body.proxy.grpc).toBe(true);
  });

  // Control: an untouched toggle keeps a saved "on" flag on edit.
  it('control: editing something else keeps websocket on', async () => {
    await openEdit({ upstreams: UPSTREAMS, algorithm: 'round-robin', websocket: true });
    const body = await submitEdit();
    expect(body.proxy.websocket).toBe(true);
  });
});

describe('Domains: Host header sent to the upstream', () => {
  beforeEach(() => vi.clearAllMocks());

  it('shows the stored value and sends the changed one', async () => {
    await openEdit({ upstreams: [{ address: 'http://127.0.0.1:3000', weight: 1 }], algorithm: 'round-robin', preserve_host: true });
    const box = screen.getByLabelText(/Host header/) as HTMLInputElement;
    expect(box.checked).toBe(true);
    fireEvent.click(box);
    await submitEdit();
    const body = apiMocks.updateDomain.mock.calls[0][1] as Body;
    expect(body.proxy.preserve_host).toBe(false);
  });
});
