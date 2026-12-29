import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen } from '@testing-library/react';
import PHP from './PHP';
import { ConfirmContext } from '@/components/useConfirm';

const api = vi.hoisted(() => ({
  fetchPHP: vi.fn(), fetchPHPInstallInfo: vi.fn(), installPHP: vi.fn(), updatePHP: vi.fn(), uninstallPHP: vi.fn(),
  fetchPHPInstallStatus: vi.fn(), fetchDomains: vi.fn(), fetchDomainPHPInstances: vi.fn(), assignDomainPHP: vi.fn(),
  unassignDomainPHP: vi.fn(), changeDomainPHPVersion: vi.fn(), changeDomainPHPPool: vi.fn(), startDomainPHP: vi.fn(),
  stopDomainPHP: vi.fn(), fetchDomainPHPConfig: vi.fn(), updateDomainPHPConfig: vi.fn(), enablePHP: vi.fn(), disablePHP: vi.fn(),
}));
vi.mock('@/lib/api', () => api);
const flush = () => act(async () => { for (let i = 0; i < 20; i++) await Promise.resolve(); });
const mount = async () => {
  render(<ConfirmContext.Provider value={{ confirmAction: vi.fn(async () => true), promptText: vi.fn() }}><PHP /></ConfirmContext.Provider>);
  await flush();
};
const site = { domain: 'a.example', version: '8.4.1', listen_addr: '127.0.0.1:9001', running: true, pid: 1, config_overrides: {}, dedicated: true };

beforeEach(() => {
  Object.values(api).forEach(fn => fn.mockReset());
  api.fetchPHP.mockResolvedValue([{ version: '8.4.1', sapi: 'cgi-fcgi', binary: '/p' }, { version: '8.3.9', sapi: 'cgi-fcgi', binary: '/q' }]);
  api.fetchDomains.mockResolvedValue([{ host: 'a.example', type: 'php' }]);
  api.fetchDomainPHPInstances.mockResolvedValue([]);
  api.fetchPHPInstallStatus.mockResolvedValue({ status: 'idle' });
  api.updateDomainPHPConfig.mockResolvedValue({ status: 'updated' });
});
afterEach(() => { vi.useRealTimers(); });

// F73752: the site was left without PHP while the page reported success.
it('says that the worker did not start after a version change', async () => {
  api.fetchDomainPHPInstances.mockResolvedValue([site]);
  await mount();
  const pick = async (answer: object) => {
    api.changeDomainPHPVersion.mockResolvedValueOnce(answer);
    fireEvent.change(screen.getByLabelText('PHP version for a.example'), { target: { value: '8.3.9' } });
    await flush();
  };
  await pick({ ...site, version: '8.3.9' });
  expect(screen.getByText('a.example now runs PHP 8.3.9')).toBeTruthy(); // control
  await pick({ ...site, version: '8.3.9', start_error: 'no php-cgi here' });
  expect(screen.queryByText('a.example now runs PHP 8.3.9')).toBeNull();
  expect(screen.getByText(/did not start.*no php-cgi here/)).toBeTruthy();
});

// F73768: assigning starts the worker, and the server refuses to start a
// running one: a setup in which every step had worked ended in that error.
it('Quick WordPress Setup reports the setup that worked', async () => {
  api.assignDomainPHP.mockResolvedValue(site);
  api.startDomainPHP.mockRejectedValue(new Error('PHP for domain a.example is already running'));
  await mount();
  fireEvent.click(screen.getByRole('button', { name: /Quick WordPress Setup/ }));
  await flush();
  expect(api.updateDomainPHPConfig).toHaveBeenCalledWith('a.example', 'memory_limit', '256M'); // control
  expect(screen.queryByText(/already running/)).toBeNull();
  expect(screen.getByText(/WordPress PHP setup complete for a\.example/)).toBeTruthy();
});

// F73754: closing the settings of a domain and opening them again threw away
// what was typed and not saved.
it('keeps typed settings when the panel is closed and opened again', async () => {
  api.fetchDomainPHPInstances.mockResolvedValue([site]);
  api.fetchDomainPHPConfig.mockResolvedValue({ memory_limit: '128M' });
  await mount();
  const toggle = async () => { fireEvent.click(screen.getByRole('button', { name: 'Config' })); await flush(); };
  await toggle();
  fireEvent.change(screen.getByDisplayValue('128M'), { target: { value: '512M' } });
  await toggle();
  expect(screen.queryByDisplayValue('512M')).toBeNull(); // control: closed
  await toggle();
  expect(screen.getByDisplayValue('512M')).toBeTruthy();
  expect((screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(false);
});

// F73755: a status answer that took longer than the next one put a finished
// task back to "running" for good.
it('a slow status answer does not undo a finished task', async () => {
  vi.useFakeTimers();
  api.fetchPHPInstallStatus.mockReset();
  api.fetchPHPInstallStatus.mockResolvedValueOnce({ status: 'running', version: '8.4', action: 'update' });
  await mount();
  let slow!: (v: object) => void;
  api.fetchPHPInstallStatus
    .mockImplementationOnce(() => new Promise(r => { slow = r; }))
    .mockResolvedValue({ status: 'done', version: '8.4', action: 'update' });
  const tick = () => act(async () => { await vi.advanceTimersByTimeAsync(2000); });
  await tick();
  await tick();
  await act(async () => { slow({ status: 'running', version: '8.4', action: 'update' }); });
  await tick();
  await tick();
  expect(api.fetchPHP.mock.calls.length).toBeGreaterThan(1); // control: the end was seen
  expect(screen.queryByText(/Updating PHP 8\.4/)).toBeNull();
  expect(screen.getByText(/PHP 8\.4 updated/)).toBeTruthy();
});
