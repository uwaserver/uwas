import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, act, fireEvent } from '@testing-library/react';
import Firewall from './Firewall';
import { ConfirmContext } from '@/components/useConfirm';

// F73050: enabling the firewall also allows the ports sshd is configured to
// listen on (F73006), but the confirmation promised "SSH 22" only, which reads
// as a lockout to an operator whose sshd listens elsewhere.

const apiMocks = vi.hoisted(() => ({
  fetchFirewall: vi.fn(), firewallAllow: vi.fn(), firewallDeny: vi.fn(),
  firewallDeleteRule: vi.fn(), firewallMoveRule: vi.fn(), firewallEnable: vi.fn(),
  firewallDisable: vi.fn(), firewallConfirm: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);
vi.mock('@/components/AutoBlockPanel', () => ({ default: () => null }));

const confirmAction = vi.fn();
const flush = () => act(async () => {});

describe('Firewall enable confirmation', () => {
  beforeEach(async () => {
    vi.clearAllMocks();
    confirmAction.mockResolvedValue(false);
    apiMocks.fetchFirewall.mockResolvedValue({ active: false, backend: 'ufw', rules: [] });
    render(
      <ConfirmContext.Provider value={{ confirmAction, promptText: vi.fn() }}><Firewall /></ConfirmContext.Provider>,
    );
    await flush();
    fireEvent.click(screen.getByRole('button', { name: 'Enable Firewall' }));
    await flush();
  });

  it('control: asks before enabling and does nothing when refused', () => {
    expect(confirmAction).toHaveBeenCalledTimes(1);
    expect(confirmAction.mock.calls[0][0].message).toContain('60-second');
    expect(apiMocks.firewallEnable).not.toHaveBeenCalled();
  });

  it('names the other ports sshd listens on', () => {
    expect(confirmAction.mock.calls[0][0].message).toMatch(/SSH 22 and any other port sshd is configured on/);
  });
});
