import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, act, fireEvent } from '@testing-library/react';
import Firewall from './Firewall';
import { ConfirmContext } from '@/components/useConfirm';

// #174: an active firewall without a 443/tcp allow made HTTPS unreachable with
// no hint in the panel. The page names the port and offers to allow it.

const apiMocks = vi.hoisted(() => ({
  fetchFirewall: vi.fn(), firewallAllow: vi.fn(), firewallDeny: vi.fn(),
  firewallDeleteRule: vi.fn(), firewallMoveRule: vi.fn(), firewallEnable: vi.fn(),
  firewallDisable: vi.fn(), firewallConfirm: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);
vi.mock('@/components/AutoBlockPanel', () => ({ default: () => null }));

const confirmValue = { confirmAction: vi.fn().mockResolvedValue(true), promptText: vi.fn().mockResolvedValue(null) };
const flush = () => act(async () => {});
const renderPage = () => render(<ConfirmContext.Provider value={confirmValue}><Firewall /></ConfirmContext.Provider>);

describe('Firewall missing web ports', () => {
  beforeEach(() => { vi.clearAllMocks(); });

  it('offers to allow the missing HTTPS port', async () => {
    apiMocks.fetchFirewall.mockResolvedValue({
      active: true, backend: 'ufw', missing_web_ports: ['443/tcp'],
      rules: [{ number: 1, action: 'ALLOW', from: 'Anywhere', to: '80/tcp', port: '80', proto: 'tcp' }],
    });
    apiMocks.firewallAllow.mockResolvedValue({ status: 'ok' });
    renderPage(); await flush();
    const button = screen.getByRole('button', { name: 'Allow 443/tcp' });
    fireEvent.click(button);
    await flush();
    expect(apiMocks.firewallAllow).toHaveBeenCalledWith('443', 'tcp');
  });

  it('shows nothing when all web ports are allowed', async () => {
    apiMocks.fetchFirewall.mockResolvedValue({ active: true, backend: 'ufw', rules: [] });
    renderPage(); await flush();
    expect(screen.queryByRole('button', { name: /^Allow \d/ })).toBeNull();
  });
});
