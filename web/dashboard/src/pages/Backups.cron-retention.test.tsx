import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import Backups from './Backups';

// #163: a cron schedule shows its expression, next run and the newest archive
// as last backup. #171: a manual backup reports itself and the retention.

const mockFetchBackups = vi.fn();
const mockCreateBackup = vi.fn();
const mockFetchBackupSchedule = vi.fn();

vi.mock('@/lib/api', () => ({
  fetchBackups: (...args: unknown[]) => mockFetchBackups(...args),
  createBackup: (...args: unknown[]) => mockCreateBackup(...args),
  restoreBackup: vi.fn(),
  deleteBackup: vi.fn(),
  fetchBackupSchedule: (...args: unknown[]) => mockFetchBackupSchedule(...args),
  updateBackupSchedule: vi.fn(),
  fetchFeatures: vi.fn().mockResolvedValue({}),
  fetchDomains: vi.fn().mockResolvedValue([]),
  backupDomain: vi.fn(),
  downloadBackup: vi.fn(),
}));

const settle = () => act(async () => {
  for (let i = 0; i < 10; i++) await Promise.resolve();
});

const archive = { name: 'uwas-backup-20261126-030000.tar.gz', size: 2048, created: '2026-11-26T03:00:00Z', provider: 'local' };

describe('Backups cron schedule and retention', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockFetchBackups.mockResolvedValue([archive]);
    mockFetchBackupSchedule.mockResolvedValue({
      enabled: true, interval: '', cron: '0 3 * * *', keep: 7,
      last_backup: '', next_backup: '2026-11-27T03:00:00Z',
    });
  });

  it('shows the cron, the next run and the newest archive as last backup', async () => {
    render(<Backups />);
    await settle();
    expect(screen.getByText('0 3 * * *')).toBeTruthy();
    const keep = screen.getByRole('spinbutton') as HTMLInputElement;
    expect(keep.value).toBe('7');
    const last = screen.getByText('Last Backup').parentElement!.textContent ?? '';
    const next = screen.getByText('Next Backup').parentElement!.textContent ?? '';
    expect(last).not.toContain('--');
    expect(next).not.toContain('--');
  });

  it('keeps the create result on screen with the retention', async () => {
    mockCreateBackup.mockResolvedValue({ ...archive, name: 'uwas-backup-new.tar.gz' });
    render(<Backups />);
    await settle();
    fireEvent.click(screen.getByText('Create Backup Now'));
    await settle();
    expect(screen.getByText(/Backup created: uwas-backup-new\.tar\.gz.*Only the newest 7 backups are kept/)).toBeTruthy();
    expect(mockFetchBackups.mock.calls.length).toBeGreaterThan(1);
  });
});
