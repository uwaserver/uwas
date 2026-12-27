import { it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import Cloudflare from './Cloudflare';
import { ConfirmContext } from '@/components/useConfirm';

const apiMocks = vi.hoisted(() => ({
  fetchCloudflareStatus: vi.fn(),
  connectCloudflare: vi.fn(),
  disconnectCloudflare: vi.fn(),
  purgeCloudflareCache: vi.fn(),
  fetchCloudflareZones: vi.fn(),
  importCloudflareZone: vi.fn(),
  fetchCloudflareTunnels: vi.fn(),
  createCloudflareTunnel: vi.fn(),
  deleteCloudflareTunnel: vi.fn(),
  startCloudflareTunnel: vi.fn(),
  stopCloudflareTunnel: vi.fn(),
  fetchCloudflareTunnelLogs: vi.fn(),
  installCloudflared: vi.fn(),
  fetchCloudflareIPs: vi.fn(),
  updateCloudflareIPs: vi.fn(),
  syncCloudflareIPs: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);

beforeEach(() => {
  Object.values(apiMocks).forEach(fn => fn.mockReset().mockResolvedValue([]));
  apiMocks.fetchCloudflareStatus.mockResolvedValue({ connected: true, email: 'a@example.com', cloudflared_installed: true });
});

// F73201: Disconnect stops every tunnel (Handler.Disconnect), but the dialog
// promised "Existing tunnels keep running".
it('says that Disconnect stops the tunnels', async () => {
  const confirmAction = vi.fn(async (_: { message?: unknown }) => false);
  render(
    <MemoryRouter>
      <ConfirmContext.Provider value={{ confirmAction, promptText: vi.fn(async () => null) }}><Cloudflare /></ConfirmContext.Provider>
    </MemoryRouter>,
  );
  await act(async () => {});
  fireEvent.click(screen.getByRole('button', { name: /disconnect/i }));
  await act(async () => {});
  const { message } = confirmAction.mock.calls[0][0];
  expect(String(message)).toMatch(/token/); // control: this is the dialog
  expect(apiMocks.disconnectCloudflare).not.toHaveBeenCalled();
  console.log('CONTROL OK\nEXPECTED: tunnels are stopped ACTUAL: ' + message);
  expect(String(message)).not.toMatch(/keep running/i);
  expect(String(message)).toMatch(/stops? .*tunnel/i);
});
