import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import FileManager from './FileManager';
import { ConfirmContext } from '@/components/useConfirm';

// F73095: an open "Delete?" question is keyed by path only. Switching to
// another site kept it, so that site's file of the same name came up already
// asking, one click from being deleted, though nobody had pressed Delete there.

const apiMocks = vi.hoisted(() => ({
  fetchFileWorkspaces: vi.fn(), fetchFiles: vi.fn(), fetchDiskUsage: vi.fn(),
  readFile: vi.fn(), writeFile: vi.fn(), deleteFile: vi.fn(), createDir: vi.fn(), uploadFile: vi.fn(),
  getAuthHeaders: () => ({}), checkAuthFailure: vi.fn(), BASE: '',
}));
vi.mock('@/lib/api', () => apiMocks);

const confirmValue = { confirmAction: vi.fn().mockResolvedValue(true), promptText: vi.fn() };
const flush = () => act(async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); });

describe('FileManager: open delete question', () => {
  beforeEach(async () => {
    vi.clearAllMocks();
    apiMocks.fetchFileWorkspaces.mockResolvedValue([
      { id: 'a.example', label: 'a.example', kind: 'domain' },
      { id: 'b.example', label: 'b.example', kind: 'domain' },
    ]);
    apiMocks.fetchDiskUsage.mockResolvedValue({ bytes: 1, human: '1 B', root: '' });
    apiMocks.fetchFiles.mockResolvedValue({
      items: [{ name: 'index.php', path: 'index.php', is_dir: false, size: 1, mod_time: '2026-01-01T00:00:00Z', mode: '-rw-r--r--' }],
      total: 1,
    });
    apiMocks.deleteFile.mockResolvedValue({ status: 'ok' });
    render(<ConfirmContext.Provider value={confirmValue}><FileManager /></ConfirmContext.Provider>);
    await flush();
    fireEvent.click(screen.getByRole('button', { name: 'Delete' }));
  });

  it('control: Yes deletes the file of the site the question was asked on', async () => {
    expect(screen.getByText('Delete?')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Yes' }));
    await flush();
    expect(apiMocks.deleteFile).toHaveBeenCalledWith('a.example', 'index.php');
  });

  it('is closed by switching to another site', async () => {
    fireEvent.change(screen.getByRole('combobox'), { target: { value: 'b.example' } });
    await flush();
    expect(apiMocks.fetchFiles).toHaveBeenLastCalledWith('b.example', '.', expect.anything());
    expect(screen.getByText('index.php')).toBeTruthy();
    expect(screen.queryByText('Delete?')).toBeNull();
    expect(screen.getByRole('button', { name: 'Delete' })).toBeTruthy();
  });
});
