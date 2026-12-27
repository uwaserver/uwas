import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import PHP from './PHP';
import { ConfirmContext } from '@/components/useConfirm';

const apiMocks = vi.hoisted(() => ({
  fetchPHP: vi.fn(),
  fetchPHPInstallInfo: vi.fn(),
  installPHP: vi.fn(),
  updatePHP: vi.fn(),
  uninstallPHP: vi.fn(),
  fetchPHPInstallStatus: vi.fn(),
  fetchDomains: vi.fn(),
  fetchDomainPHPInstances: vi.fn(),
  assignDomainPHP: vi.fn(),
  unassignDomainPHP: vi.fn(),
  startDomainPHP: vi.fn(),
  stopDomainPHP: vi.fn(),
  fetchDomainPHPConfig: vi.fn(),
  updateDomainPHPConfig: vi.fn(),
  enablePHP: vi.fn(),
  disablePHP: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);
const confirmValue = {
  confirmAction: vi.fn().mockResolvedValue(true),
  promptText: vi.fn().mockResolvedValue(null),
};
const flush = () => act(async () => {});
const mount = async () => {
  render(<ConfirmContext.Provider value={confirmValue}><PHP /></ConfirmContext.Provider>);
  await flush();
};
const tick = (n: number) => act(async () => { await vi.advanceTimersByTimeAsync(2000 * n); });

beforeEach(() => {
  Object.values(apiMocks).forEach(fn => fn.mockReset());
  apiMocks.fetchPHP.mockResolvedValue([]);
  apiMocks.fetchDomains.mockResolvedValue([]);
  apiMocks.fetchDomainPHPInstances.mockResolvedValue([]);
  apiMocks.fetchPHPInstallInfo.mockResolvedValue({ commands: [], notes: '' });
  apiMocks.fetchPHPInstallStatus.mockResolvedValue({ status: 'idle' });
  apiMocks.installPHP.mockResolvedValue({ status: 'started' });
});
afterEach(() => { vi.useRealTimers(); });

// F73175: "Quick WordPress Setup" turned display_errors on for a public site,
// against the panel's own "Off for production".
describe('Quick WordPress Setup', () => {
  it('does not show PHP errors to visitors', async () => {
    apiMocks.fetchPHP.mockResolvedValue([{ version: '8.4.1', sapi: 'fpm-fcgi', binary: '/p' }]);
    apiMocks.fetchDomains.mockResolvedValue([{ host: 'a.example', type: 'php' }]);
    await mount();
    fireEvent.click(screen.getByRole('button', { name: /Quick WordPress Setup/ }));
    await flush(); await flush();
    const sent = Object.fromEntries(apiMocks.updateDomainPHPConfig.mock.calls.map(c => [c[1], c[2]]));
    expect(sent.memory_limit).toBe('256M'); // control
    expect(sent.display_errors).toBe('Off');
  });
});

// F73178: the install panel and a task resumed after a page reload stopped at
// the first failed poll; the install panel also at "queued".
describe('PHP task polling', () => {
  const install = async () => {
    await mount();
    fireEvent.click(screen.getByRole('button', { name: 'Install PHP' }));
    await flush();
    fireEvent.click(screen.getByRole('button', { name: 'Install PHP 8.4' }));
    await flush();
  };
  it('an install goes on through "queued" and a failed poll', async () => {
    vi.useFakeTimers();
    await install();
    apiMocks.fetchPHPInstallStatus.mockReset();
    apiMocks.fetchPHPInstallStatus
      .mockResolvedValueOnce({ status: 'queued', version: '8.4' })
      .mockRejectedValueOnce(new Error('blip'))
      .mockResolvedValue({ status: 'done', version: '8.4' });
    const loads = apiMocks.fetchPHP.mock.calls.length;
    await tick(5);
    expect(apiMocks.fetchPHPInstallStatus).toHaveBeenCalledTimes(3);
    expect(apiMocks.fetchPHP.mock.calls.length).toBe(loads + 1);
  });
  it('a resumed task goes on after a failed poll', async () => {
    vi.useFakeTimers();
    apiMocks.fetchPHPInstallStatus.mockReset();
    apiMocks.fetchPHPInstallStatus
      .mockResolvedValueOnce({ status: 'running', version: '8.4', action: 'install' })
      .mockRejectedValueOnce(new Error('blip'))
      .mockResolvedValue({ status: 'done', version: '8.4' });
    await mount();
    const loads = apiMocks.fetchPHP.mock.calls.length;
    await tick(5);
    expect(apiMocks.fetchPHPInstallStatus).toHaveBeenCalledTimes(3);
    expect(apiMocks.fetchPHP.mock.calls.length).toBe(loads + 1);
  });
  it('control: gives up after repeated failures', async () => {
    vi.useFakeTimers();
    await install();
    apiMocks.fetchPHPInstallStatus.mockReset();
    apiMocks.fetchPHPInstallStatus.mockRejectedValue(new Error('gone'));
    await tick(20);
    expect(apiMocks.fetchPHPInstallStatus.mock.calls.length).toBeLessThanOrEqual(5);
  });
});
