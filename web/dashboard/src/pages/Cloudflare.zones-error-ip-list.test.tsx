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
const mount = async () => {
  render(
    <MemoryRouter>
      <ConfirmContext.Provider value={{ confirmAction: vi.fn(async () => true), promptText: vi.fn(async () => null) }}><Cloudflare /></ConfirmContext.Provider>
    </MemoryRouter>,
  );
  await act(async () => {});
};
const saveButton = () => screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement;

beforeEach(() => {
  Object.values(apiMocks).forEach(fn => fn.mockReset().mockResolvedValue([]));
  apiMocks.fetchCloudflareStatus.mockResolvedValue({ connected: true, email: 'a@example.com', cloudflared_installed: true });
  apiMocks.fetchCloudflareIPs.mockResolvedValue({ ip_ranges: ['192.0.2.0/24'], count: 1 });
  apiMocks.updateCloudflareIPs.mockResolvedValue({ ip_ranges: ['192.0.2.0/24'], count: 1 });
});

// F73734: the zone list comes from Cloudflare, the IP list from this server.
// A revoked token failed both, and the empty box with "0 ranges" invited a Save
// that wiped the list; every "Cloudflare Only" site then answers 421.
it('shows the stored IP list when the zones cannot be fetched', async () => {
  apiMocks.fetchCloudflareZones.mockRejectedValue(new Error('failed to fetch zones (page 1)'));
  await mount();
  expect(screen.getByText('failed to fetch zones (page 1)')).toBeTruthy();
  expect(screen.getByText(/^1 ranges/)).toBeTruthy();
  fireEvent.click(saveButton());
  await act(async () => {});
  expect(apiMocks.updateCloudflareIPs).toHaveBeenCalledWith(['192.0.2.0/24']);
});

it('does not offer to save a list that was never loaded', async () => {
  apiMocks.fetchCloudflareIPs.mockRejectedValue(new Error('upstream 502'));
  await mount();
  expect(screen.getByText('upstream 502')).toBeTruthy();
  expect(saveButton().disabled).toBe(true);
});

it('control: a loaded list can be saved', async () => {
  await mount();
  expect(saveButton().disabled).toBe(false);
  fireEvent.click(saveButton());
  await act(async () => {});
  expect(apiMocks.updateCloudflareIPs).toHaveBeenCalledWith(['192.0.2.0/24']);
});
