import { expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen } from '@testing-library/react';
import IPManagement from './IPManagement';
import { ConfirmContext } from '@/components/useConfirm';

// F73453: the server never used the assigned IP, but the page promised that it
// controls where the domain is served and warned of an outage.

const api = vi.hoisted(() => ({ fetchServerIPs: vi.fn(), fetchDomains: vi.fn(), updateDomain: vi.fn() }));
vi.mock('@/lib/api', () => api);

it('says that the assigned IP is a note', async () => {
  api.fetchServerIPs.mockResolvedValue({ ips: [{ ip: '10.0.0.5', version: 4, interface: 'eth0', primary: true }] });
  api.fetchDomains.mockResolvedValue([{ host: 'a.example', type: 'static', ssl: 'off', ip: '' }]);
  const confirmAction = vi.fn(async (_: { message?: unknown }) => false);
  render(
    <ConfirmContext.Provider value={{ confirmAction, promptText: vi.fn(async () => null) }}>
      <IPManagement />
    </ConfirmContext.Provider>,
  );
  await act(async () => {});
  expect(document.body.textContent).toMatch(/note for your own records/);
  expect(document.body.textContent).not.toMatch(/control which network interface/);
  await act(async () => {
    fireEvent.change(screen.getByRole('combobox'), { target: { value: '10.0.0.5' } });
  });
  expect(String(confirmAction.mock.calls[0][0].message)).toMatch(/only updates the note/);
});
