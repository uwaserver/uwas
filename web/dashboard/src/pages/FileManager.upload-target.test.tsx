import { beforeEach, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import FileManager from './FileManager';
import { ConfirmContext } from '@/components/useConfirm';

// F73750: the server's "path" is the folder an upload goes into; the page sent
// the folder plus the file name. "logo.png" was stored as "logo.png/logo.png",
// in a new folder of that name, and replacing an existing file always failed.

const api = vi.hoisted(() => ({
  fetchFileWorkspaces: vi.fn(), fetchFiles: vi.fn(), fetchDiskUsage: vi.fn(),
  readFile: vi.fn(), writeFile: vi.fn(), deleteFile: vi.fn(), createDir: vi.fn(), uploadFile: vi.fn(),
  getAuthHeaders: () => ({}), checkAuthFailure: vi.fn(), BASE: '',
}));
vi.mock('@/lib/api', () => api);

const flush = () => act(async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); });
const dir = { name: 'sub', path: 'sub', is_dir: true, size: 1, mod_time: '2026-01-01T00:00:00Z', mode: 'drwxr-xr-x' };
// What the upload handler does: filepath.Join(path, base name of the file).
const storedAs = () => {
  const [, path, file] = api.uploadFile.mock.calls[0] as [string, string, File];
  return [path || '.', file.name].join('/').replace(/^\.\//, '');
};
const pick = (file: File) => fireEvent.change(document.querySelector('input[type=file]')!, { target: { files: [file] } });

beforeEach(async () => {
  vi.clearAllMocks();
  api.fetchFileWorkspaces.mockResolvedValue([{ id: 'a.example', label: 'a.example', kind: 'domain' }]);
  api.fetchDiskUsage.mockResolvedValue({ bytes: 1, human: '1 B', root: '' });
  api.fetchFiles.mockImplementation(async (_ws: string, path: string) => (path === '.' ? { items: [dir], total: 1 } : { items: [], total: 0 }));
  api.uploadFile.mockResolvedValue({ status: 'uploaded' });
  render(<ConfirmContext.Provider value={{ confirmAction: vi.fn(async () => true), promptText: vi.fn() }}><FileManager /></ConfirmContext.Provider>);
  await flush();
});

it('stores an upload in the top folder under its own name', async () => {
  pick(new File(['x'], 'logo.png'));
  await waitFor(() => expect(api.uploadFile).toHaveBeenCalled());
  expect(storedAs()).toBe('logo.png');
});

it('stores an upload in the open folder under its own name', async () => {
  fireEvent.click(screen.getByRole('button', { name: 'sub' }));
  await flush();
  pick(new File(['x'], 'logo.png'));
  await waitFor(() => expect(api.uploadFile).toHaveBeenCalled());
  expect(storedAs()).toBe('sub/logo.png');
});

// F73767: over the server's limit the connection is cut after a long transfer.
it('refuses a file over the server limit before sending it', async () => {
  const big = new File(['x'], 'big.zip');
  Object.defineProperty(big, 'size', { value: 50 * 1024 * 1024 + 1 });
  pick(big);
  await flush();
  expect(api.uploadFile).not.toHaveBeenCalled();
  expect(screen.getByText(/big\.zip.*50 MB/)).toBeTruthy();
});
