import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import SoftwareLibrary from './SoftwareLibrary';

const apiMocks = vi.hoisted(() => ({
  fetchSoftwareTemplates: vi.fn(), fetchSoftwareInstances: vi.fn(), fetchSoftwareMonitorSummary: vi.fn(),
  fetchSoftwareLogs: vi.fn(), fetchSoftwareMonitor: vi.fn(), fetchSoftwareProcesses: vi.fn(), fetchSoftwareBackups: vi.fn(),
  checkSoftwarePort: vi.fn(), installSoftware: vi.fn(), startSoftware: vi.fn(), stopSoftware: vi.fn(), restartSoftware: vi.fn(),
  updateSoftware: vi.fn(), deleteSoftware: vi.fn(), backupSoftware: vi.fn(), backupAllSoftware: vi.fn(), updateAllSoftware: vi.fn(),
  restoreSoftwareBackup: vi.fn(), deleteSoftwareBackup: vi.fn(), connectSoftwareDomain: vi.fn(), disconnectSoftwareDomain: vi.fn(),
}));
vi.mock('@/lib/api', () => apiMocks);

const flush = () => act(async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); });
const press = async (name: string | RegExp) => { fireEvent.click(screen.getAllByRole('button', { name })[0]); await flush(); };

describe('SoftwareLibrary', () => {
  beforeEach(async () => {
    vi.clearAllMocks();
    apiMocks.fetchSoftwareTemplates.mockResolvedValue([{ id: 'postgres', name: 'PostgreSQL', category: 'Database', description: 'd', has_web: false }]);
    apiMocks.fetchSoftwareInstances.mockResolvedValue([{ name: 'app-a', template: 't', project: 'app-a', status: 'running', has_web: false }]);
    apiMocks.fetchSoftwareMonitorSummary.mockResolvedValue({ container_count: 1 });
    apiMocks.fetchSoftwareMonitor.mockResolvedValue({ total_cpu_percent: 1, total_memory: 1, total_network_input: 0, total_network_output: 0, containers: [], volumes: [] });
    apiMocks.fetchSoftwareProcesses.mockResolvedValue([]);
    apiMocks.fetchSoftwareBackups.mockResolvedValue([{ path: '/b', name: 'backup-1', size: 1, volume_key: 'v', created_at: '2026-01-01T00:00:00Z' }]);
    render(<SoftwareLibrary />);
    await flush();
  });

  // F73249: `docker top` fails for a container that keeps restarting. That one
  // failure closed the dialog, and its backups with Restore could not be reached.
  it('control: the monitor lists the backups', async () => {
    await press('Monitor');
    expect(screen.getByText('backup-1')).toBeTruthy();
  });
  it('keeps the monitor open when the process list fails', async () => {
    apiMocks.fetchSoftwareProcesses.mockRejectedValue(new Error('docker top failed: is restarting'));
    await press('Monitor');
    expect(screen.queryByText('backup-1')).toBeTruthy();
    expect(screen.getByText(/is restarting/)).toBeTruthy();
    expect(screen.queryByText('No container processes reported.')).toBeNull();
  });
  it('a failed Refresh says so', async () => {
    apiMocks.fetchSoftwareInstances.mockRejectedValue(new Error('server gone'));
    await press('Refresh');
    expect(screen.getByText('server gone')).toBeTruthy();
  });

  // F73244
  it('shows the passwords the server generated, until dismissed', async () => {
    apiMocks.installSoftware.mockResolvedValue({ name: 'pg', template: 'PostgreSQL', generated_env: { POSTGRES_PASSWORD: 's3cret-gen' } });
    fireEvent.click(screen.getByText('PostgreSQL'));
    await press('Install');
    expect(apiMocks.installSoftware).toHaveBeenCalledTimes(1);
    expect(screen.getByText('s3cret-gen')).toBeTruthy();
    fireEvent.click(screen.getByLabelText('Dismiss passwords'));
    expect(screen.queryByText('s3cret-gen')).toBeNull();
  });

  // F73320
  it('shows the passwords and the warning when only the domain failed', async () => {
    apiMocks.installSoftware.mockResolvedValue({ name: 'pg', template: 'PostgreSQL', generated_env: { POSTGRES_PASSWORD: 's3cret-gen' }, warning: 'installed, but the domain was not attached: taken' });
    fireEvent.click(screen.getByText('PostgreSQL'));
    await press('Install');
    expect(screen.getByText('s3cret-gen')).toBeTruthy();
    expect(screen.getByText(/the domain was not attached: taken/)).toBeTruthy();
  });

  // F73374: the server reports crash-looping software as "restarting".
  it('shows a restarting instance as such', async () => {
    apiMocks.fetchSoftwareInstances.mockResolvedValue([{ name: 'app-a', template: 't', project: 'app-a', status: 'restarting', has_web: false }]);
    await press('Refresh');
    expect(screen.getByText('restarting').className).toContain('amber');
    expect(screen.queryByText('needs Docker Compose')).toBeNull();
  });
});
