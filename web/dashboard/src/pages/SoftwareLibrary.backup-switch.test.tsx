import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import SoftwareLibrary from './SoftwareLibrary';

// F73084: a backup, update or restore refreshed the monitor dialog that was
// open when it began. With another app's dialog open by then, that dialog
// showed the first app's figures and its backups, with Restore and Delete.

const apiMocks = vi.hoisted(() => ({
  fetchSoftwareTemplates: vi.fn(), fetchSoftwareInstances: vi.fn(), fetchSoftwareMonitorSummary: vi.fn(),
  fetchSoftwareLogs: vi.fn(), fetchSoftwareMonitor: vi.fn(), fetchSoftwareProcesses: vi.fn(), fetchSoftwareBackups: vi.fn(),
  checkSoftwarePort: vi.fn(), installSoftware: vi.fn(), startSoftware: vi.fn(), stopSoftware: vi.fn(), restartSoftware: vi.fn(),
  updateSoftware: vi.fn(), deleteSoftware: vi.fn(), backupSoftware: vi.fn(), backupAllSoftware: vi.fn(), updateAllSoftware: vi.fn(),
  restoreSoftwareBackup: vi.fn(), deleteSoftwareBackup: vi.fn(), connectSoftwareDomain: vi.fn(), disconnectSoftwareDomain: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);

const flush = () => act(async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); });

let finish: () => void;
const parked = (value: unknown) => () => new Promise(resolve => { finish = () => resolve(value); });

describe('SoftwareLibrary: a job that ends with another monitor open', () => {
  beforeEach(async () => {
    vi.clearAllMocks();
    vi.spyOn(window, 'confirm').mockReturnValue(true);
    apiMocks.fetchSoftwareTemplates.mockResolvedValue([]);
    apiMocks.fetchSoftwareInstances.mockResolvedValue(['app-a', 'app-b'].map(name => ({ name, template: 't', project: name, status: 'running', has_web: false })));
    apiMocks.fetchSoftwareMonitorSummary.mockResolvedValue({ container_count: 2 });
    apiMocks.fetchSoftwareMonitor.mockResolvedValue({ total_cpu_percent: 1, total_memory: 1, total_network_input: 0, total_network_output: 0, containers: [], volumes: [] });
    apiMocks.fetchSoftwareProcesses.mockResolvedValue([]);
    apiMocks.fetchSoftwareBackups.mockImplementation(async (name: string) => [
      { path: `/b/${name}`, name: `backup-of-${name}`, size: 1, volume_key: 'v', created_at: '2026-01-01T00:00:00Z' },
    ]);
    apiMocks.backupSoftware.mockImplementation(parked({ files: ['f'] }));
    apiMocks.updateSoftware.mockImplementation(parked({ backup_files: ['f'], backup_status: 'ok' }));
    apiMocks.backupAllSoftware.mockImplementation(parked({ created: 1, skipped: 0, failed: 0 }));
    apiMocks.updateAllSoftware.mockImplementation(parked({ updated: 1, failed: 0 }));
    apiMocks.restoreSoftwareBackup.mockImplementation(parked({ status: 'restored' }));
    apiMocks.deleteSoftwareBackup.mockImplementation(parked({ status: 'deleted' }));
    render(<SoftwareLibrary />);
    await flush();
    await monitor(0);
  });

  const press = async (name: string | RegExp, i = 0) => { fireEvent.click(screen.getAllByRole('button', { name })[i]); await flush(); };
  const monitor = (i: number) => press('Monitor', i);
  const inDialog = async (name: string) => {
    const row = screen.getByText('backup-of-app-a').closest('.rounded-md')!;
    fireEvent.click([...row.querySelectorAll('button')].find(b => b.textContent?.trim() === name)!);
    await flush();
  };
  const done = async () => { finish(); await flush(); };
  const listed = () => ['app-a', 'app-b'].filter(n => screen.queryByText(`backup-of-${n}`));

  it('control: refreshes the dialog still open', async () => {
    await press('Backup');
    const before = apiMocks.fetchSoftwareBackups.mock.calls.length;
    await done();
    expect(apiMocks.fetchSoftwareBackups.mock.calls.length).toBe(before + 1);
    expect(listed()).toEqual(['app-a']);
  });

  it.each([
    ['backup', () => press('Backup')],
    ['update', () => press('Update')],
    ['backup all', () => press(/Backup All/i)],
    ['update all', () => press(/Update All/i)],
    ['restore', () => inDialog('Restore')],
    ['delete backup', () => inDialog('Delete')],
  ])('%s: keeps the backups of the app opened since', async (_, start) => {
    await start();
    expect(finish).toBeTruthy();
    fireEvent.click(screen.getByLabelText('Close monitor dialog'));
    await monitor(1);
    await done();
    expect(screen.getByText('app-b monitor')).toBeTruthy();
    expect(listed()).toEqual(['app-b']);
  });
});
