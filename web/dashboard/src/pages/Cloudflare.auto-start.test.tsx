import { it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import Cloudflare from './Cloudflare';
import { ConfirmContext } from '@/components/useConfirm';
import * as api from '@/lib/api';

vi.mock('@/lib/api', async (load) => {
  const real = await load<typeof import('@/lib/api')>();
  return Object.fromEntries(Object.entries(real).map(([k, v]) => [k, typeof v === 'function' ? vi.fn() : v]));
});

const tunnel = { id: 't1', name: 'shop', hostname: 'shop.example', local_target: 'http://localhost:80', running: true, auto_start: true };

beforeEach(() => {
  vi.resetAllMocks();
  vi.mocked(api.fetchCloudflareStatus).mockResolvedValue({ connected: true, cloudflared_installed: true } as never);
  vi.mocked(api.fetchCloudflareZones).mockResolvedValue([]);
  vi.mocked(api.fetchCloudflareIPs).mockResolvedValue({ ranges: [] } as never);
  vi.mocked(api.fetchCloudflareTunnels).mockResolvedValue([tunnel]);
});

async function open() {
  render(
    <MemoryRouter>
      <ConfirmContext.Provider value={{ confirmAction: vi.fn(async () => true), promptText: vi.fn(async () => null) }}><Cloudflare /></ConfirmContext.Provider>
    </MemoryRouter>,
  );
  await act(async () => {});
  return screen.getByRole<HTMLInputElement>('checkbox', { name: /auto-start/i });
}

it('turns auto-start of a tunnel off', async () => {
  vi.mocked(api.setCloudflareTunnelAutoStart).mockResolvedValue({ ...tunnel, auto_start: false });
  const box = await open();
  expect(box.checked).toBe(true);
  fireEvent.click(box);
  await act(async () => {});
  expect(api.setCloudflareTunnelAutoStart).toHaveBeenCalledWith('t1', false);
  expect(box.checked).toBe(false);
});

it('keeps the setting and shows the error when saving fails', async () => {
  vi.mocked(api.setCloudflareTunnelAutoStart).mockRejectedValue(new Error('disk full'));
  const box = await open();
  fireEvent.click(box);
  await act(async () => {});
  expect(box.checked).toBe(true);
  expect(screen.getByText(/disk full/)).toBeTruthy();
});
