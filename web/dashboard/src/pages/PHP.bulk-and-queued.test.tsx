import { it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import PHP from './PHP';
import { ConfirmContext } from '@/components/useConfirm';

const apiMocks = vi.hoisted(() => ({
  fetchPHP: vi.fn(), fetchPHPInstallInfo: vi.fn(), installPHP: vi.fn(), updatePHP: vi.fn(), uninstallPHP: vi.fn(),
  fetchPHPInstallStatus: vi.fn(), fetchDomains: vi.fn(), fetchDomainPHPInstances: vi.fn(), assignDomainPHP: vi.fn(),
  unassignDomainPHP: vi.fn(), changeDomainPHPVersion: vi.fn(), changeDomainPHPPool: vi.fn(), startDomainPHP: vi.fn(),
  stopDomainPHP: vi.fn(), fetchDomainPHPConfig: vi.fn(), updateDomainPHPConfig: vi.fn(), enablePHP: vi.fn(), disablePHP: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);
const flush = () => act(async () => {});
const inst = (domain: string, running: boolean) => ({ domain, version: '8.4.27', listen_addr: '', running, pid: 1, config_overrides: {}, dedicated: true });
const mount = async () => {
  render(<ConfirmContext.Provider value={{ confirmAction: vi.fn(), promptText: vi.fn() }}><PHP /></ConfirmContext.Provider>);
  await flush();
};

beforeEach(() => {
  Object.values(apiMocks).forEach(fn => fn.mockReset().mockResolvedValue({}));
  apiMocks.fetchPHP.mockResolvedValue([{ version: '8.4.27', binary: '', config_file: '', extensions: [], sapi: 'fpm-fcgi', running: true, listen_addr: '', domain_count: 1 }]);
  apiMocks.fetchDomains.mockResolvedValue([]);
  apiMocks.fetchPHPInstallInfo.mockResolvedValue({ distro: 'ubuntu', version: '8.4', commands: [], packages: [], notes: '' });
  apiMocks.fetchPHPInstallStatus.mockResolvedValue({ status: 'idle' });
});

// F73509: the first failure ended Start All / Stop All: the domains after it
// were never tried, and the list kept the old state of those before it.
it.each([['Start All', false], ['Stop All', true]])('%s goes on after a failure', async (label, running) => {
  apiMocks.fetchDomainPHPInstances.mockResolvedValue(['a.example', 'b.example', 'c.example'].map(d => inst(d, running)));
  const call = running ? apiMocks.stopDomainPHP : apiMocks.startDomainPHP;
  call.mockImplementation(async (d: string) => { if (d === 'b.example') throw new Error('port in use'); });
  await mount();
  const loads = apiMocks.fetchDomainPHPInstances.mock.calls.length;
  fireEvent.click(screen.getByRole('button', { name: label }));
  await flush(); await flush();
  expect(call.mock.calls.map(c => c[0])).toEqual(['a.example', 'b.example', 'c.example']);
  expect(apiMocks.fetchDomainPHPInstances.mock.calls.length).toBe(loads + 1);
  expect(screen.getByText(/b\.example: port in use/)).toBeInTheDocument();
});

// F73510: what was typed while a save was running was replaced by the stored
// settings and never saved.
it('keeps what is typed during a save', async () => {
  apiMocks.fetchDomainPHPInstances.mockResolvedValue([inst('a.example', true)]);
  apiMocks.fetchDomainPHPConfig.mockResolvedValueOnce({ memory_limit: '128M', post_max_size: '8M' }).mockResolvedValue({ memory_limit: '512M', post_max_size: '8M' });
  let release!: (v: unknown) => void;
  apiMocks.updateDomainPHPConfig.mockImplementationOnce(() => new Promise(r => { release = r; }));
  await mount();
  fireEvent.click(screen.getByRole('button', { name: 'Config' }));
  await flush();
  fireEvent.change(screen.getByDisplayValue('128M'), { target: { value: '512M' } });
  fireEvent.click(screen.getByRole('button', { name: 'Save' }));
  await flush();
  fireEvent.change(screen.getByDisplayValue('8M'), { target: { value: '64M' } });
  await act(async () => { release({ status: 'ok' }); });
  await flush();
  expect(screen.getByDisplayValue('512M')).toBeInTheDocument(); // control: saved
  expect(screen.queryByDisplayValue('64M')).not.toBeNull();
  expect(screen.getByRole('button', { name: 'Save' })).toBeEnabled();
});

// F73512: an install waiting behind another task showed nothing at all and
// offered the install button again, which the server then refused.
it.each(['running', 'queued'])('shows an install that is %s', async status => {
  apiMocks.fetchDomainPHPInstances.mockResolvedValue([]);
  apiMocks.fetchPHPInstallStatus.mockResolvedValue({ status, version: '8.5', action: 'install' });
  await mount();
  expect(screen.queryByText(/Installing PHP 8\.5|PHP 8\.5 .*wait/i)).not.toBeNull();
  expect(screen.queryByRole('button', { name: /^Install PHP 8/ })).toBeNull();
});
