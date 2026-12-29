import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, expect, it, vi } from 'vitest';

const api = vi.hoisted(() => ({ readFile: vi.fn(), writeFile: vi.fn() }));

vi.mock('@/lib/api', async importOriginal => ({
  ...(await importOriginal<typeof import('@/lib/api')>()),
  ...api,
  fetchFileWorkspaces: vi.fn(async () => [{ id: 'a.test', label: 'a.test', kind: 'domain', root: '/var/www' }]),
  fetchDiskUsage: vi.fn(async () => ({ bytes: 1, human: '1 B', root: '/var/www' })),
  fetchFiles: vi.fn(async () => {
    const items = ['old.php', 'new.php'].map(name => ({ name, path: name, is_dir: false, size: 1, mod_time: '2026-01-01T00:00:00Z', mode: '-rw-r--r--' }));
    return { items, total: 2, limit: 50, offset: 0 };
  }),
}));

import { ConfirmContext } from '@/components/useConfirm';
import FileManager from './FileManager';

beforeEach(() => {
  api.writeFile.mockReset().mockResolvedValue({ status: 'written' });
  api.readFile.mockReset().mockImplementation(async (_w: string, path: string) =>
    path === 'old.php' ? { content: '\ufffdifre', read_only: 'This file is not UTF-8 text' } : { content: 'text' });
});

// F73801: such a file could be saved, which replaced its special letters.
it('opens a file that is not UTF-8 read-only, and the next one normally', async () => {
  const user = userEvent.setup();
  render(
    <ConfirmContext.Provider value={{ confirmAction: vi.fn(async () => true), confirmPin: vi.fn(async () => null) } as never}>
      <FileManager />
    </ConfirmContext.Provider>,
  );

  await user.click(await screen.findByText('old.php'));
  const locked = await screen.findByDisplayValue('\ufffdifre');
  expect(screen.getByText('This file is not UTF-8 text')).toBeInTheDocument();
  await user.type(locked, 'x');
  await user.keyboard('{Control>}s{/Control}');
  expect(locked).toHaveValue('\ufffdifre');
  expect(screen.getByRole('button', { name: 'Save file' })).toBeDisabled();
  expect(api.writeFile).not.toHaveBeenCalled();

  await user.click(screen.getByRole('button', { name: 'Save file' }).nextElementSibling as HTMLElement);
  await user.click(await screen.findByText('new.php'));
  await user.type(await screen.findByDisplayValue('text'), '!');
  expect(screen.queryByText('This file is not UTF-8 text')).not.toBeInTheDocument();
  await user.click(screen.getByRole('button', { name: 'Save file' }));
  await waitFor(() => expect(api.writeFile).toHaveBeenCalledWith('a.test', 'new.php', 'text!'));
});
