import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import Backups from './Backups';

// ── Mocks ───────────────────────────────────────────────────────────────────

const mockFetchBackups = vi.fn();
const mockCreateBackup = vi.fn();
const mockRestoreBackup = vi.fn();
const mockDeleteBackup = vi.fn();
const mockFetchBackupSchedule = vi.fn();
const mockUpdateBackupSchedule = vi.fn();
const mockFetchFeatures = vi.fn();

vi.mock('@/lib/api', () => ({
  fetchBackups: (...args: unknown[]) => mockFetchBackups(...args),
  createBackup: (...args: unknown[]) => mockCreateBackup(...args),
  restoreBackup: (...args: unknown[]) => mockRestoreBackup(...args),
  deleteBackup: (...args: unknown[]) => mockDeleteBackup(...args),
  fetchBackupSchedule: (...args: unknown[]) => mockFetchBackupSchedule(...args),
  updateBackupSchedule: (...args: unknown[]) => mockUpdateBackupSchedule(...args),
  fetchFeatures: (...args: unknown[]) => mockFetchFeatures(...args),
  fetchDomains: () => Promise.resolve([]),
  backupDomain: vi.fn(),
  downloadBackup: vi.fn(),
}));

// Drain the async load chain inside act.
const settle = () => act(async () => {
  for (let i = 0; i < 10; i++) await Promise.resolve();
});

function intervalSelect(): HTMLSelectElement {
  // The site-backup domain picker is the other combobox on the page.
  return screen.getAllByRole('combobox').find(el => el.getAttribute('aria-label') !== 'Site to back up') as HTMLSelectElement;
}

describe('Backups schedule form', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockFetchFeatures.mockResolvedValue({});
    mockFetchBackups.mockResolvedValue([]);
    mockUpdateBackupSchedule.mockResolvedValue({ status: 'ok' });
  });

  it('represents a stored custom interval as Custom... with the value prefilled', async () => {
    mockFetchBackupSchedule.mockResolvedValue({
      enabled: true, interval: '90m', keep: 7, last_backup: '', next_backup: '',
    });
    render(<Backups />);
    await settle();

    // "90m" matches no preset option, so the select must fall back to
    // Custom... and show the stored value in the input. Unmatched, the
    // dropdown renders blank and the configured interval is invisible.
    expect(intervalSelect().value).toBe('__custom__');
    const input = screen.getByPlaceholderText('e.g. 3h, 90m, 2d, 240h') as HTMLInputElement;
    expect(input.value).toBe('90m');
  });

  it('represents a day-shorthand schedule stored as 48h as Custom... too', async () => {
    mockFetchBackupSchedule.mockResolvedValue({
      enabled: true, interval: '48h', keep: 7, last_backup: '', next_backup: '',
    });
    render(<Backups />);
    await settle();

    // "2d" is stored as "48h" after conversion — also not a preset.
    expect(intervalSelect().value).toBe('__custom__');
    const input = screen.getByPlaceholderText('e.g. 3h, 90m, 2d, 240h') as HTMLInputElement;
    expect(input.value).toBe('48h');
  });

  // Control: the select works unchanged for stored preset intervals.
  it('still selects the matching option for stored preset intervals', async () => {
    mockFetchBackupSchedule.mockResolvedValue({
      enabled: true, interval: '24h', keep: 7, last_backup: '', next_backup: '',
    });
    render(<Backups />);
    await settle();

    expect(intervalSelect().value).toBe('24h');
  });

  it('round-trips a custom day interval through the backend duration format', async () => {
    mockFetchBackupSchedule.mockResolvedValue({
      enabled: false, interval: '24h', keep: 7, last_backup: '', next_backup: '',
    });
    render(<Backups />);
    await settle();

    // Enable auto-backup so the interval controls render. The toggle button
    // has no accessible name of its own (its label is a sibling span), so
    // target it via that label's container.
    const toggle = screen
      .getByText(/auto-backup disabled/i)
      .parentElement!.querySelector('button') as HTMLButtonElement;
    fireEvent.click(toggle);
    fireEvent.change(intervalSelect(), { target: { value: '__custom__' } });
    const input = screen.getByPlaceholderText('e.g. 3h, 90m, 2d, 240h');
    fireEvent.change(input, { target: { value: '2d' } });
    fireEvent.click(screen.getByRole('button', { name: /save schedule/i }));
    await settle();

    expect(mockUpdateBackupSchedule).toHaveBeenCalledWith(
      expect.objectContaining({ enabled: true, interval: '48h' }),
    );
  });

  // F70000: the server reports a 90m schedule as "1h30m0s" (Go's Duration
  // string). The form rejected that prefilled value as "Invalid format", so
  // the schedule could not be saved at all, not even to change only "keep".
  it('saves a keep-only change with the multi-unit interval the server reports', async () => {
    for (const reported of ['1h30m0s', '36h30m0s']) {
      mockUpdateBackupSchedule.mockClear();
      mockFetchBackupSchedule.mockResolvedValue({
        enabled: true, interval: reported, keep: 7, last_backup: '', next_backup: '',
      });
      const view = render(<Backups />);
      await settle();
      fireEvent.change(screen.getByRole('spinbutton'), { target: { value: '9' } });
      fireEvent.click(screen.getByRole('button', { name: /save schedule/i }));
      await settle();

      expect(screen.queryByText(/invalid format/i)).toBeNull();
      expect(mockUpdateBackupSchedule).toHaveBeenCalledWith(
        expect.objectContaining({ enabled: true, interval: reported, keep: 9 }),
      );
      view.unmount();
    }
  });
});

// F29402: every refresh (after a backup is created, restored or deleted) reset
// the schedule form from the server, silently discarding edits the user had
// made but not saved yet.
describe('Backups schedule form keeps unsaved edits across refreshes', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockFetchFeatures.mockResolvedValue({});
    mockFetchBackups.mockResolvedValue([]);
    mockCreateBackup.mockResolvedValue({ name: 'b1.tar.gz', size: 1, provider: 'local', created: '2026-01-01T00:00:00Z' });
    mockUpdateBackupSchedule.mockResolvedValue({ status: 'ok' });
    mockFetchBackupSchedule.mockResolvedValue({
      enabled: false, interval: '24h', keep: 7, last_backup: '', next_backup: '',
    });
  });

  it('does not reset an edited toggle when a backup is created', async () => {
    render(<Backups />);
    await settle();
    const toggle = screen
      .getByText(/auto-backup disabled/i)
      .parentElement!.querySelector('button') as HTMLButtonElement;
    fireEvent.click(toggle);
    expect(screen.getByText(/auto-backup enabled/i)).toBeTruthy();

    fireEvent.click(screen.getAllByRole('button', { name: /create backup/i })[0]);
    await settle();

    expect(mockCreateBackup).toHaveBeenCalled();
    expect(screen.getByText(/auto-backup enabled/i)).toBeTruthy();
  });

  // Control: saving the schedule still syncs the form from the server.
  it('still syncs the form after the schedule is saved', async () => {
    render(<Backups />);
    await settle();
    const toggle = screen
      .getByText(/auto-backup disabled/i)
      .parentElement!.querySelector('button') as HTMLButtonElement;
    fireEvent.click(toggle);
    mockFetchBackupSchedule.mockResolvedValue({
      enabled: true, interval: '12h', keep: 7, last_backup: '', next_backup: '',
    });
    fireEvent.click(screen.getByRole('button', { name: /save schedule/i }));
    await settle();

    expect(intervalSelect().value).toBe('12h');
  });
});
