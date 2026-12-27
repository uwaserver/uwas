import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act, waitFor } from '@testing-library/react';
import FileManager from './FileManager';
import { ConfirmContext } from '@/components/useConfirm';

// F73079: upload, New Folder and Delete refreshed the list they were started
// from. After a switch to another site that list replaced the new site's, and
// its Delete buttons removed same-named files of the site selected now.

const apiMocks = vi.hoisted(() => ({
  fetchFileWorkspaces: vi.fn(), fetchFiles: vi.fn(), fetchDiskUsage: vi.fn(),
  readFile: vi.fn(), writeFile: vi.fn(), deleteFile: vi.fn(), createDir: vi.fn(), uploadFile: vi.fn(),
  getAuthHeaders: () => ({}), checkAuthFailure: vi.fn(), BASE: '',
}));
vi.mock('@/lib/api', () => apiMocks);

const confirmValue = { confirmAction: vi.fn().mockResolvedValue(true), promptText: vi.fn() };
const flush = () => act(async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); });
const entry = (name: string, is_dir = false) => ({ name, path: name, is_dir, size: 1, mod_time: '2026-01-01T00:00:00Z', mode: '-rw-r--r--' });

let finish: () => void;
const parked = () => new Promise(resolve => { finish = () => resolve({ status: 'ok' }); });

describe('FileManager: a change that finishes after moving elsewhere', () => {
  beforeEach(async () => {
    vi.clearAllMocks();
    apiMocks.fetchFileWorkspaces.mockResolvedValue([
      { id: 'a.example', label: 'a.example', kind: 'domain' },
      { id: 'b.example', label: 'b.example', kind: 'domain' },
    ]);
    apiMocks.fetchDiskUsage.mockResolvedValue({ bytes: 1, human: '1 B', root: '' });
    apiMocks.fetchFiles.mockImplementation(async (ws: string, path: string) => {
      const items = path === '.' ? [entry('sub', true), entry(`only-in-${ws}.txt`)] : [entry(`in-${path}.txt`)];
      return { items, total: items.length };
    });
    apiMocks.uploadFile.mockImplementation(parked);
    apiMocks.createDir.mockImplementation(parked);
    apiMocks.deleteFile.mockImplementation(parked);
    render(<ConfirmContext.Provider value={confirmValue}><FileManager /></ConfirmContext.Provider>);
    await flush();
  });

  const upload = async () => {
    const input = document.querySelector('input[type=file]')!;
    fireEvent.change(input, { target: { files: [new File(['x'], 'new.txt')] } });
    await waitFor(() => expect(apiMocks.uploadFile).toHaveBeenCalled());
  };
  const mkdir = async () => {
    fireEvent.click(screen.getByRole('button', { name: 'New Folder' }));
    fireEvent.change(screen.getByPlaceholderText('Folder name...'), { target: { value: 'dir' } });
    fireEvent.click(screen.getByRole('button', { name: 'Create' }));
    await flush();
  };
  const remove = async () => {
    fireEvent.click(screen.getAllByRole('button', { name: 'Delete' })[1]);
    fireEvent.click(screen.getByRole('button', { name: 'Yes' }));
    await flush();
  };
  const toB = async () => { fireEvent.change(screen.getByRole('combobox'), { target: { value: 'b.example' } }); await flush(); };
  const done = async () => { finish(); await flush(); };
  const listed = () => ['only-in-a.example.txt', 'only-in-b.example.txt', 'in-sub.txt'].filter(n => screen.queryByText(n));

  it('control: refreshes the list of the place it was started from', async () => {
    await upload();
    const before = apiMocks.fetchFiles.mock.calls.length;
    await done();
    expect(apiMocks.fetchFiles.mock.calls.length).toBe(before + 1);
    expect(listed()).toEqual(['only-in-a.example.txt']);
  });

  it.each([['upload', upload], ['new folder', mkdir], ['delete', remove]])('%s: keeps the files of the site selected since', async (_, start) => {
    await start();
    await toB();
    await done();
    expect(listed()).toEqual(['only-in-b.example.txt']);
  });

  it('keeps the files of the directory opened since', async () => {
    await upload();
    fireEvent.click(screen.getByRole('button', { name: 'sub' }));
    await flush();
    await done();
    expect(listed()).toEqual(['in-sub.txt']);
  });
});
