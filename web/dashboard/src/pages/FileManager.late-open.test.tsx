import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import FileManager from './FileManager';
import { ConfirmContext } from '@/components/useConfirm';

// F73053: the editor saves to the selected workspace. A file whose content
// arrived after the operator had switched to another site opened there anyway,
// and Save wrote one site's file (wp-config.php, say) into the other.

const apiMocks = vi.hoisted(() => ({
  fetchFileWorkspaces: vi.fn(), fetchFiles: vi.fn(), fetchDiskUsage: vi.fn(),
  readFile: vi.fn(), writeFile: vi.fn(), deleteFile: vi.fn(), createDir: vi.fn(), uploadFile: vi.fn(),
  getAuthHeaders: () => ({}), checkAuthFailure: vi.fn(), BASE: '',
}));
vi.mock('@/lib/api', () => apiMocks);

const confirmValue = { confirmAction: vi.fn().mockResolvedValue(true), promptText: vi.fn() };
const flush = () => act(async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); });
const entry = (name: string, is_dir = false) => ({ name, path: name, is_dir, size: 1, mod_time: '2026-01-01T00:00:00Z', mode: '-rw-r--r--' });

let answers: Record<string, (r: { content: string } | Error) => void>;

describe('FileManager: a file read that answers late', () => {
  beforeEach(async () => {
    vi.clearAllMocks();
    answers = {};
    confirmValue.confirmAction.mockResolvedValue(true);
    apiMocks.fetchFileWorkspaces.mockResolvedValue([
      { id: 'a.example', label: 'a.example', kind: 'domain' },
      { id: 'b.example', label: 'b.example', kind: 'domain' },
    ]);
    apiMocks.fetchDiskUsage.mockResolvedValue({ bytes: 1, human: '1 B', root: '' });
    apiMocks.fetchFiles.mockResolvedValue({ items: [entry('sub', true), entry('wp-config.php'), entry('two.txt')], total: 3 });
    apiMocks.writeFile.mockResolvedValue({ status: 'ok' });
    apiMocks.readFile.mockImplementation((ws: string, path: string) => new Promise((resolve, reject) => {
      answers[`${ws}:${path}`] = r => (r instanceof Error ? reject(r) : resolve(r));
    }));
    render(<ConfirmContext.Provider value={confirmValue}><FileManager /></ConfirmContext.Provider>);
    await flush();
  });

  const open = async (name: string) => { fireEvent.click(screen.getByRole('button', { name })); await flush(); };
  const answer = async (key: string, r: { content: string } | Error) => { answers[key](r); await flush(); };
  const switchTo = async (id: string) => { fireEvent.change(screen.getByRole('combobox'), { target: { value: id } }); await flush(); };
  const editor = () => screen.queryByLabelText('Save file');

  it('control: opens and saves in the workspace it was read from', async () => {
    await open('wp-config.php');
    await answer('a.example:wp-config.php', { content: 'site a' });
    fireEvent.change(screen.getByDisplayValue('site a'), { target: { value: 'site a, edited' } });
    fireEvent.click(editor()!);
    await flush();
    expect(apiMocks.writeFile).toHaveBeenCalledWith('a.example', 'wp-config.php', 'site a, edited');
  });

  it('does not open in the workspace selected since', async () => {
    await open('wp-config.php');
    await switchTo('b.example');
    await answer('a.example:wp-config.php', { content: 'site a' });
    expect(screen.queryByDisplayValue('site a')).toBeNull();
    expect(editor()).toBeNull();
  });

  it('does not open after moving to another directory', async () => {
    await open('wp-config.php');
    await open('sub');
    await answer('a.example:wp-config.php', { content: 'site a' });
    expect(editor()).toBeNull();
  });

  it('opens the file clicked last', async () => {
    await open('wp-config.php');
    await open('two.txt');
    await answer('a.example:two.txt', { content: 'second' });
    await answer('a.example:wp-config.php', { content: 'first' });
    expect(screen.queryByDisplayValue('second')).not.toBeNull();
  });

  it('does not report a late failure under the other workspace', async () => {
    await open('wp-config.php');
    await switchTo('b.example');
    await answer('a.example:wp-config.php', new Error('read failed'));
    expect(screen.queryByText('read failed')).toBeNull();
  });
});
