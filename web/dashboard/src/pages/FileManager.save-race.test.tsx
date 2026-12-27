import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import FileManager from './FileManager';
import { ConfirmContext } from '@/components/useConfirm';

// F73080: a save that finished marked whatever the editor held by then as
// saved: text typed meanwhile, or another file opened since. Save was off and
// leaving the editor dropped the edits without the usual question.

const apiMocks = vi.hoisted(() => ({
  fetchFileWorkspaces: vi.fn(), fetchFiles: vi.fn(), fetchDiskUsage: vi.fn(),
  readFile: vi.fn(), writeFile: vi.fn(), deleteFile: vi.fn(), createDir: vi.fn(), uploadFile: vi.fn(),
  getAuthHeaders: () => ({}), checkAuthFailure: vi.fn(), BASE: '',
}));
vi.mock('@/lib/api', () => apiMocks);

const confirmValue = { confirmAction: vi.fn(), promptText: vi.fn() };
const flush = () => act(async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); });
const entry = (name: string) => ({ name, path: name, is_dir: false, size: 1, mod_time: '2026-01-01T00:00:00Z', mode: '-rw-r--r--' });

let settle: (err?: Error) => void;

describe('FileManager: editing while a save is running', () => {
  beforeEach(async () => {
    vi.clearAllMocks();
    confirmValue.confirmAction.mockResolvedValue(true);
    apiMocks.fetchFileWorkspaces.mockResolvedValue([{ id: 'a.example', label: 'a.example', kind: 'domain' }]);
    apiMocks.fetchDiskUsage.mockResolvedValue({ bytes: 1, human: '1 B', root: '' });
    apiMocks.fetchFiles.mockResolvedValue({ items: [entry('one.txt'), entry('two.txt')], total: 2 });
    apiMocks.readFile.mockImplementation(async (_: string, path: string) => ({ content: `text of ${path}` }));
    apiMocks.writeFile.mockImplementation(() => new Promise((resolve, reject) => {
      settle = err => (err ? reject(err) : resolve({ status: 'ok' }));
    }));
    render(<ConfirmContext.Provider value={confirmValue}><FileManager /></ConfirmContext.Provider>);
    await flush();
    await open('one.txt');
    type('version 1');
    fireEvent.click(screen.getByLabelText('Save file'));
    await flush();
  });

  const open = async (name: string) => { fireEvent.click(screen.getByRole('button', { name })); await flush(); };
  const type = (value: string) => fireEvent.change(document.querySelector('textarea')!, { target: { value } });
  const done = async (err?: Error) => { settle(err); await flush(); };
  const state = () => ({
    modified: !!screen.queryByText('(modified)'),
    canSave: !(screen.getByLabelText('Save file') as HTMLButtonElement).disabled,
    saved: !!screen.queryByText('Saved'),
    failed: !!screen.queryByText('Save failed'),
  });
  const openTwo = async () => {
    fireEvent.click(screen.getByTitle('Home'));
    await flush();
    await open('two.txt');
  };

  it('control: an untouched file is saved', async () => {
    await done();
    expect(state()).toEqual({ modified: false, canSave: false, saved: true, failed: false });
  });

  it('control: a failed save keeps the edits', async () => {
    await done(new Error('disk full'));
    expect(state()).toEqual({ modified: true, canSave: true, saved: false, failed: true });
  });

  it('text typed during the save stays unsaved', async () => {
    type('version 2');
    await done();
    expect(state()).toEqual({ modified: true, canSave: true, saved: false, failed: false });
    fireEvent.click(screen.getByLabelText('Save file'));
    expect(apiMocks.writeFile).toHaveBeenLastCalledWith('a.example', 'one.txt', 'version 2');
  });

  it('another file edited since stays unsaved', async () => {
    await openTwo();
    type('edited two');
    await done();
    expect(state()).toEqual({ modified: true, canSave: true, saved: false, failed: false });
  });

  it('a late failure is reported, but not as the other file\'s', async () => {
    await openTwo();
    await done(new Error('disk full'));
    expect(state().failed).toBe(false);
    expect(screen.getByText('disk full')).toBeTruthy();
  });
});
