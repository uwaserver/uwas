import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import PHP from './PHP';
import { ConfirmContext } from '@/components/useConfirm';

// #127: a domain on the shared system php-fpm pool cannot have php.ini
// settings of its own. The config editor must say so and offer a dedicated
// pool; a dedicated domain can move back.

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
  changeDomainPHPVersion: vi.fn(),
  changeDomainPHPPool: vi.fn(),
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

const row = (over: object) => ({
  domain: 'example.com', version: '8.4.27', listen_addr: 'unix:/run/php/php8.4-fpm.sock',
  running: true, pid: -1, config_overrides: { memory_limit: '512M' }, ...over,
});

async function openConfig() {
  render(
    <ConfirmContext.Provider value={confirmValue}>
      <PHP />
    </ConfirmContext.Provider>,
  );
  await flush();
  fireEvent.click(screen.getByRole('button', { name: 'Config' }));
  await flush();
}

describe('PHP page: dedicated pool (#127)', () => {
  beforeEach(() => {
    Object.values(apiMocks).forEach(fn => {
      if (vi.isMockFunction(fn)) fn.mockReset();
    });
    apiMocks.fetchPHP.mockResolvedValue([{
      version: '8.4.27', binary: '/usr/sbin/php-fpm8.4', config_file: '', extensions: [],
      sapi: 'fpm-fcgi', running: true, listen_addr: '', domain_count: 1,
    }]);
    apiMocks.fetchDomains.mockResolvedValue([]);
    apiMocks.fetchPHPInstallInfo.mockResolvedValue({ distro: 'ubuntu', version: '8.4', commands: [], packages: [], notes: '' });
    apiMocks.fetchPHPInstallStatus.mockResolvedValue({ status: 'idle' });
    apiMocks.fetchDomainPHPConfig.mockResolvedValue({ memory_limit: '512M' });
    apiMocks.changeDomainPHPPool.mockResolvedValue(row({ dedicated: true, dedicated_requested: true }));
  });

  it('warns that overrides do not apply on the shared pool and moves the domain to a dedicated one', async () => {
    apiMocks.fetchDomainPHPInstances.mockResolvedValue([row({ dedicated: false, dedicated_requested: false })]);
    await openConfig();
    expect(screen.getByText(/shared system php-fpm pool, so these settings do not take effect/)).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Use a dedicated pool' }));
    await flush();
    expect(apiMocks.changeDomainPHPPool).toHaveBeenCalledWith('example.com', 'dedicated');
    expect(screen.getByText('example.com now has its own PHP worker')).toBeTruthy();
  });

  it('a dedicated domain can move back to the shared pool', async () => {
    apiMocks.fetchDomainPHPInstances.mockResolvedValue([row({ listen_addr: '127.0.0.1:9002', pid: 42, dedicated: true, dedicated_requested: true })]);
    await openConfig();
    expect(screen.queryByText(/do not take effect/)).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Use the shared pool' }));
    await flush();
    expect(apiMocks.changeDomainPHPPool).toHaveBeenCalledWith('example.com', 'shared');
  });

  it('a domain with its own worker only because there is no system socket has nothing to switch', async () => {
    apiMocks.fetchDomainPHPInstances.mockResolvedValue([row({ listen_addr: '127.0.0.1:9001', pid: 42, dedicated: true, dedicated_requested: false })]);
    await openConfig();
    expect(screen.queryByRole('button', { name: 'Use the shared pool' })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Use a dedicated pool' })).toBeNull();
  });

  it('shows the API error when the worker cannot start', async () => {
    apiMocks.fetchDomainPHPInstances.mockResolvedValue([row({ dedicated: false })]);
    apiMocks.changeDomainPHPPool.mockRejectedValue(new Error('PHP worker could not be started: no binary'));
    await openConfig();
    fireEvent.click(screen.getByRole('button', { name: 'Use a dedicated pool' }));
    await flush();
    expect(screen.getByText('PHP worker could not be started: no binary')).toBeTruthy();
  });
});
