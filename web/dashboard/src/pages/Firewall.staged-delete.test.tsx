import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act, within } from '@testing-library/react';
import Firewall from './Firewall';
import { ConfirmContext } from '@/components/useConfirm';

const api = vi.hoisted(() => ({
  fetchFirewall: vi.fn(),
  firewallAllow: vi.fn(),
  firewallDeny: vi.fn(),
  firewallDeleteRule: vi.fn(),
  firewallMoveRule: vi.fn(),
  firewallEnable: vi.fn(),
  firewallDisable: vi.fn(),
  firewallConfirm: vi.fn(),
}));
vi.mock('@/lib/api', () => api);
vi.mock('@/components/AutoBlockPanel', () => ({ default: () => null }));

const flush = () => act(async () => {});
const staged = (port: string) => ({ number: 0, action: 'ALLOW', from: '', to: `${port}/tcp`, port, proto: 'tcp' });

// F73218: rules prepared while the firewall is off all have number 0. Delete
// asked "Delete?" on every row, took the first one and was refused.
describe('Firewall staged rules', () => {
  beforeEach(() => {
    Object.values(api).forEach(fn => fn.mockReset());
    api.fetchFirewall.mockResolvedValue({ active: false, staged: true, backend: 'ufw', rules: [staged('22'), staged('8080')] });
    api.firewallDeleteRule.mockResolvedValue({ status: 'deleted' });
  });

  it('deletes the row that was clicked and offers no reordering', async () => {
    render(
      <ConfirmContext.Provider value={{ confirmAction: vi.fn(), promptText: vi.fn() }}>
        <Firewall />
      </ConfirmContext.Provider>,
    );
    await flush();
    const row = screen.getByText('8080').closest('tr')!;
    fireEvent.click(within(row).getByRole('button', { name: 'Delete' }));
    expect(screen.getAllByText('Delete?')).toHaveLength(1);
    fireEvent.click(within(row).getByRole('button', { name: 'Yes' }));
    await flush();
    expect(api.firewallDeleteRule).toHaveBeenCalledTimes(1);
    expect(api.firewallDeleteRule).toHaveBeenCalledWith(0, expect.objectContaining({ port: '8080' }));
    screen.getAllByTitle(/^Move /).forEach(b => expect(b).toBeDisabled());
  });
});
