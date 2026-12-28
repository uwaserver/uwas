import { it, expect, vi } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import PHP from './PHP';
import { ConfirmContext } from '@/components/useConfirm';

// F73359: when a domain's PHP settings could not be read, the editor showed
// them all empty, as if the domain had none, without a word about the error.

const apiMocks = vi.hoisted(() => ({
  fetchPHP: vi.fn(), fetchPHPInstallInfo: vi.fn(), installPHP: vi.fn(), updatePHP: vi.fn(), uninstallPHP: vi.fn(),
  fetchPHPInstallStatus: vi.fn(), fetchDomains: vi.fn(), fetchDomainPHPInstances: vi.fn(), assignDomainPHP: vi.fn(),
  unassignDomainPHP: vi.fn(), changeDomainPHPVersion: vi.fn(), changeDomainPHPPool: vi.fn(), startDomainPHP: vi.fn(),
  stopDomainPHP: vi.fn(), fetchDomainPHPConfig: vi.fn(), updateDomainPHPConfig: vi.fn(), enablePHP: vi.fn(), disablePHP: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);
const flush = () => act(async () => {});

it.each([['read', false], ['not readable', true]])('settings that are %s', async (_, fails) => {
  apiMocks.fetchPHP.mockResolvedValue([{ version: '8.4.27', binary: '', config_file: '', extensions: [], sapi: 'fpm-fcgi', running: true, listen_addr: '', domain_count: 1 }]);
  apiMocks.fetchDomains.mockResolvedValue([]);
  apiMocks.fetchPHPInstallInfo.mockResolvedValue({ distro: 'ubuntu', version: '8.4', commands: [], packages: [], notes: '' });
  apiMocks.fetchPHPInstallStatus.mockResolvedValue({ status: 'idle' });
  apiMocks.fetchDomainPHPInstances.mockResolvedValue([{ domain: 'a.example', version: '8.4.27', listen_addr: '', running: true, pid: 1, config_overrides: {}, dedicated: true }]);
  if (fails) apiMocks.fetchDomainPHPConfig.mockRejectedValue(new Error('gateway timeout'));
  else apiMocks.fetchDomainPHPConfig.mockResolvedValue({ memory_limit: '512M' });
  render(<ConfirmContext.Provider value={{ confirmAction: vi.fn(), promptText: vi.fn() }}><PHP /></ConfirmContext.Provider>);
  await flush();
  fireEvent.click(screen.getByRole('button', { name: 'Config' }));
  await flush();
  expect(!!screen.queryByDisplayValue('512M')).toBe(!fails);
  expect(!!screen.queryByText(/a\.example.*gateway timeout/)).toBe(fails);
  // An editor of blanks invites saving over settings nobody saw.
  expect(!!screen.queryByRole('button', { name: 'Reset to defaults' })).toBe(!fails);
});
