import { expect, it, vi } from 'vitest';
import { act, render, screen } from '@testing-library/react';
import IPManagement from './IPManagement';
import { ConfirmContext } from '@/components/useConfirm';

// F73432: a domain assigned to an address the server no longer has was shown
// as "Default", which also made Default impossible to choose.

const api = vi.hoisted(() => ({ fetchServerIPs: vi.fn(), fetchDomains: vi.fn(), updateDomain: vi.fn() }));
vi.mock('@/lib/api', () => api);

it.each([
  ['198.51.100.7', /198\.51\.100\.7.*not on this server/i],
  ['10.0.0.5', /^10\.0\.0\.5 \(IPv4 - eth0\)$/], // control
  ['', /^Default$/], // control
])('a domain on "%s" shows that address', async (ip, label) => {
  api.fetchServerIPs.mockResolvedValue({ ips: [{ ip: '10.0.0.5', version: 4, interface: 'eth0', primary: true }] });
  api.fetchDomains.mockResolvedValue([{ host: 'a.example', type: 'static', ssl: 'off', ip }]);
  render(
    <ConfirmContext.Provider value={{ confirmAction: vi.fn(async () => true), promptText: vi.fn(async () => null) }}>
      <IPManagement />
    </ConfirmContext.Provider>,
  );
  await act(async () => {});
  const select = screen.getByRole<HTMLSelectElement>('combobox');
  expect(select.selectedOptions[0]?.textContent?.trim()).toMatch(label);
});
