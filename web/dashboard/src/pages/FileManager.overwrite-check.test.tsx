import { beforeEach, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen } from '@testing-library/react';
import FileManager from './FileManager';
import { ConfirmContext } from '@/components/useConfirm';

// F73439: the question before an overwrite looked at the first 50 names that
// contain the uploaded one. "z.jpg" sorts after a-z.jpg, b-z.jpg, ... and was
// replaced without being asked about.

const api = vi.hoisted(() => ({
  fetchFileWorkspaces: vi.fn(), fetchFiles: vi.fn(), fetchDiskUsage: vi.fn(),
  readFile: vi.fn(), writeFile: vi.fn(), deleteFile: vi.fn(), createDir: vi.fn(), uploadFile: vi.fn(),
  getAuthHeaders: () => ({}), checkAuthFailure: vi.fn(), BASE: '',
}));
vi.mock('@/lib/api', () => api);
const confirm = { confirmAction: vi.fn(), promptText: vi.fn() };
const flush = () => act(async () => { for (let i = 0; i < 30; i++) await Promise.resolve(); });
const entry = (name: string) => ({ name, path: name, is_dir: false, size: 1, mod_time: '2026-01-01T00:00:00Z', mode: '-rw-r--r--' });

// Same rules as the server: substring match, sorted, 50 a page, 500 at most.
const serve = (names: string[]) => api.fetchFiles.mockImplementation(async (_ws: string, _path: string, o?: { limit?: number; offset?: number; q?: string }) => {
  const hits = names.filter(n => n.includes(o?.q ?? '')).sort();
  const offset = o?.offset ?? 0;
  const limit = Math.min(o?.limit || 50, 500);
  return { items: hits.slice(offset, offset + limit).map(entry), total: hits.length, limit, offset };
});

beforeEach(() => {
  vi.clearAllMocks();
  confirm.confirmAction.mockResolvedValue(false);
  api.fetchFileWorkspaces.mockResolvedValue([{ id: 'a.example', label: 'a.example', kind: 'domain' }]);
  api.fetchDiskUsage.mockResolvedValue({ bytes: 1, human: '1 B', root: '' });
  api.uploadFile.mockResolvedValue({ status: 'ok' });
});

const many = (n: number) => Array.from({ length: n }, (_, i) => `a${String(i).padStart(4, '0')}-z.jpg`);
it.each([
  ['60 similar names', [...many(60), 'z.jpg'], true],
  ['more than one full page of 500', [...many(620), 'z.jpg'], true],
  ['control: few names', [...many(3), 'z.jpg'], true],
  ['control: no such file', many(620), false],
])('%s', async (_n, names, asks) => {
  serve(names);
  const { container } = render(<ConfirmContext.Provider value={confirm}><FileManager /></ConfirmContext.Provider>);
  await flush();
  fireEvent.change(container.querySelector('input[type=file]')!, { target: { files: [new File(['x'], 'z.jpg')] } });
  await flush();
  expect(confirm.confirmAction).toHaveBeenCalledTimes(asks ? 1 : 0);
  expect(api.uploadFile).toHaveBeenCalledTimes(asks ? 0 : 1);
  expect(screen.queryByText(/failed/i)).toBeNull();
});
