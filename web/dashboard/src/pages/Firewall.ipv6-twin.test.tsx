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
const rule = (number: number, port: string, v6 = false) =>
  ({ number, action: 'ALLOW', from: 'Anywhere', to: `${port}/tcp`, port, proto: 'tcp', ...(v6 ? { v6 } : {}) });

async function remove(port: string, question: string) {
  const row = screen.getAllByText(port)[0].closest('tr')!;
  fireEvent.click(within(row).getByRole('button', { name: 'Delete' }));
  expect(within(row).getByText(question)).toBeInTheDocument();
  fireEvent.click(within(row).getByRole('button', { name: 'Yes' }));
  await flush();
}

describe('Firewall: deleting a rule with an IPv6 half', () => {
  beforeEach(async () => {
    Object.values(api).forEach(fn => fn.mockReset());
    api.fetchFirewall.mockResolvedValue({ active: true, backend: 'ufw', rules: [rule(1, '8080'), rule(2, '9090'), rule(3, '8080', true)] });
    api.firewallDeleteRule.mockResolvedValue({ status: 'deleted' });
    render(
      <ConfirmContext.Provider value={{ confirmAction: vi.fn(), promptText: vi.fn() }}>
        <Firewall />
      </ConfirmContext.Provider>,
    );
    await flush();
  });

  it('deletes the hidden half too and says so', async () => {
    await remove('8080', 'Delete, for IPv6 too?');
    expect(api.firewallDeleteRule).toHaveBeenCalledWith(1, expect.objectContaining({ port: '8080' }), true);
  });

  it('deletes only the rule without one, and only the chosen one when both are shown', async () => {
    await remove('9090', 'Delete?');
    expect(api.firewallDeleteRule).toHaveBeenLastCalledWith(2, expect.objectContaining({ port: '9090' }));
    fireEvent.click(screen.getByText(/Show 1 IPv6 rule/));
    await remove('8080', 'Delete?');
    expect(api.firewallDeleteRule).toHaveBeenLastCalledWith(1, expect.objectContaining({ port: '8080' }));
  });
});
