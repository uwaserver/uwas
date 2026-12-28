import { it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import Cloudflare from './Cloudflare';
import { ConfirmContext } from '@/components/useConfirm';

const apiMocks = vi.hoisted(() => ({
  fetchCloudflareStatus: vi.fn(), connectCloudflare: vi.fn(), disconnectCloudflare: vi.fn(), purgeCloudflareCache: vi.fn(),
  fetchCloudflareZones: vi.fn(), importCloudflareZone: vi.fn(), fetchCloudflareTunnels: vi.fn(), createCloudflareTunnel: vi.fn(),
  deleteCloudflareTunnel: vi.fn(), startCloudflareTunnel: vi.fn(), stopCloudflareTunnel: vi.fn(), setCloudflareTunnelAutoStart: vi.fn(),
  fetchCloudflareTunnelLogs: vi.fn(), installCloudflared: vi.fn(), fetchCloudflareIPs: vi.fn(), updateCloudflareIPs: vi.fn(), syncCloudflareIPs: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);
const flush = () => act(async () => {});
const mount = async () => {
  render(
    <MemoryRouter>
      <ConfirmContext.Provider value={{ confirmAction: vi.fn(async () => true), promptText: vi.fn(async () => null) }}><Cloudflare /></ConfirmContext.Provider>
    </MemoryRouter>,
  );
  await flush();
};

beforeEach(() => {
  Object.values(apiMocks).forEach(fn => fn.mockReset().mockResolvedValue([]));
  apiMocks.fetchCloudflareStatus.mockResolvedValue({ connected: true, email: 'a@example.com', cloudflared_installed: true });
  apiMocks.fetchCloudflareIPs.mockResolvedValue({ ip_ranges: ['192.0.2.0/24'], count: 1 });
  apiMocks.fetchCloudflareTunnels.mockResolvedValue([{ id: 't1', name: 'web', hostname: 'a.example', local_target: 'http://localhost:8080', running: false, auto_start: false }]);
});

// F73507: a purge left the message of the one before it standing, so the page
// said "purged" and "failed" at the same time.
it.each([['success then failure', false], ['failure then success', true]])('purge: %s', async (_, failFirst) => {
  const fail = () => apiMocks.purgeCloudflareCache.mockRejectedValueOnce(new Error('zone not found'));
  const ok = () => apiMocks.purgeCloudflareCache.mockResolvedValueOnce({});
  if (failFirst) { fail(); ok(); } else { ok(); fail(); }
  await mount();
  for (let i = 0; i < 2; i++) {
    fireEvent.change(screen.getByPlaceholderText(/https:\/\/example\.com/), { target: { value: 'https://a.example/x' } });
    fireEvent.click(screen.getByRole('button', { name: /purge/i }));
    await flush();
  }
  expect(apiMocks.purgeCloudflareCache).toHaveBeenCalledTimes(2);
  expect(!!screen.queryByText(/zone not found/)).toBe(!failFirst);
  expect(!!screen.queryByText(/Cache purged for/)).toBe(failFirst);
});

// F73508: starting a tunnel reloads the page's data, which threw away unsaved
// edits of the origin IP list.
it('keeps unsaved IP list edits when a tunnel is started', async () => {
  await mount();
  const box = screen.getByDisplayValue('192.0.2.0/24');
  fireEvent.change(box, { target: { value: '192.0.2.0/24\n198.51.100.0/24' } });
  fireEvent.click(screen.getByRole('button', { name: /^start/i }));
  await flush();
  expect(apiMocks.startCloudflareTunnel).toHaveBeenCalled();
  expect((box as HTMLTextAreaElement).value).toContain('198.51.100.0/24');
});
