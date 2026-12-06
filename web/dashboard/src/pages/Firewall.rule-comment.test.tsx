import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import Firewall from './Firewall';
import { ConfirmContext } from '@/components/useConfirm';

// #139: rule comments are shown, and Add Rule sends one.
const api = vi.hoisted(() => ({
  fetchFirewall: vi.fn(), firewallAllow: vi.fn(), firewallDeny: vi.fn(),
  firewallDeleteRule: vi.fn(), firewallMoveRule: vi.fn(), firewallEnable: vi.fn(),
  firewallDisable: vi.fn(), firewallConfirm: vi.fn(),
}));
vi.mock('@/lib/api', () => api);
vi.mock('@/components/AutoBlockPanel', () => ({ default: () => null }));
const confirmValue = { confirmAction: vi.fn().mockResolvedValue(true), promptText: vi.fn().mockResolvedValue(null) };

describe('Firewall rule comments', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    api.fetchFirewall.mockResolvedValue({
      active: true, backend: 'ufw',
      rules: [{ number: 1, action: 'ALLOW', from: '', to: '', port: '22', proto: 'tcp', comment: 'SSH' }],
    });
    api.firewallAllow.mockResolvedValue({ status: 'allowed' });
  });

  it('shows the comment column and sends a new comment', async () => {
    render(<ConfirmContext.Provider value={confirmValue}><Firewall /></ConfirmContext.Provider>);
    await waitFor(() => expect(screen.getByTestId('fw-rule-comment').textContent).toBe('SSH'));
    fireEvent.change(screen.getByPlaceholderText('empty = any port'), { target: { value: '9443' } });
    fireEvent.change(screen.getByLabelText('Comment'), { target: { value: 'Docker -> dashboard' } });
    const add = screen.getAllByRole('button').find(b => /add rule/i.test(b.textContent ?? ''));
    expect(add).toBeTruthy();
    fireEvent.click(add!);
    await waitFor(() => expect(api.firewallAllow).toHaveBeenCalledWith('9443', 'tcp', undefined, 'Docker -> dashboard'));
  });
});
