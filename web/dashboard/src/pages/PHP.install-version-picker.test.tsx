import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import PHP from './PHP';
import { ConfirmContext } from '@/components/useConfirm';

// #150: the "Install PHP" version picker was a hardcoded 8.2–8.5, so PHP 8.6
// (which the backend installs fine) could not be chosen from the dashboard.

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

async function openInstallPanel() {
  render(
    <ConfirmContext.Provider value={confirmValue}>
      <PHP />
    </ConfirmContext.Provider>,
  );
  await flush();
  fireEvent.click(screen.getByRole('button', { name: 'Install PHP' }));
  await flush();
}

// The version buttons are the ones whose label starts with a "8.x" number.
const versionButtons = () =>
  screen.getAllByRole('button').filter(b => /^8\.\d+/.test(b.textContent ?? ''));

describe('PHP install version picker', () => {
  beforeEach(() => {
    Object.values(apiMocks).forEach(fn => {
      if (vi.isMockFunction(fn)) fn.mockReset();
    });
    apiMocks.fetchPHP.mockResolvedValue([]);
    apiMocks.fetchDomains.mockResolvedValue([]);
    apiMocks.fetchDomainPHPInstances.mockResolvedValue([]);
    apiMocks.fetchPHPInstallInfo.mockResolvedValue({
      distro: 'ubuntu',
      version: '8.4',
      commands: [],
      packages: [],
      notes: '',
    });
    apiMocks.fetchPHPInstallStatus.mockResolvedValue({ status: 'idle' });
  });

  it('offers 8.2 through 8.6', async () => {
    await openInstallPanel();
    const labels = versionButtons().map(b => (b.textContent ?? '').replace(/new$/, ''));
    expect(labels).toEqual(['8.2', '8.3', '8.4', '8.5', '8.6']);
  });

  it('marks only the newest version, 8.6, as new', async () => {
    await openInstallPanel();
    const marked = versionButtons()
      .filter(b => (b.textContent ?? '').endsWith('new'))
      .map(b => (b.textContent ?? '').replace(/new$/, ''));
    expect(marked).toEqual(['8.6']);
  });

  it('selecting 8.6 loads its install info and installs 8.6', async () => {
    apiMocks.installPHP.mockResolvedValue({ status: 'ok' });
    await openInstallPanel();

    fireEvent.click(versionButtons().find(b => /^8\.6/.test(b.textContent ?? ''))!);
    await flush();
    expect(apiMocks.fetchPHPInstallInfo).toHaveBeenLastCalledWith('8.6');

    fireEvent.click(screen.getByRole('button', { name: 'Install PHP 8.6' }));
    await flush();
    expect(apiMocks.installPHP).toHaveBeenCalledWith('8.6');
  });

  // Control: the versions that were already offered still work.
  it('still installs 8.4, the default selection', async () => {
    apiMocks.installPHP.mockResolvedValue({ status: 'ok' });
    await openInstallPanel();
    fireEvent.click(screen.getByRole('button', { name: 'Install PHP 8.4' }));
    await flush();
    expect(apiMocks.installPHP).toHaveBeenCalledWith('8.4');
  });
});
