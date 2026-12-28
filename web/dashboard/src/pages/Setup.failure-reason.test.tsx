import { it, expect, vi } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import Setup from './Setup';

// F73351: a failed component said "failed" only; the reason the server gives
// was left out, also when there was no output to read.

const apiMocks = vi.hoisted(() => ({ fetchPackages: vi.fn(), fetchPHP: vi.fn(), fetchTasks: vi.fn(), startSetupInstall: vi.fn() }));
vi.mock('@/lib/api', () => apiMocks);
const flush = () => act(async () => {});

it.each([['done', undefined, false], ['error', 'apt-get not found', true]])('a task that is %s', async (status, error, shown) => {
  apiMocks.fetchPackages.mockResolvedValue([{ id: 'mariadb', name: 'MariaDB', description: '', category: 'Database', installed: false, version: '', required: true, recommended: true }]);
  apiMocks.fetchPHP.mockResolvedValue([]);
  apiMocks.startSetupInstall.mockResolvedValue({ items: [{ type: 'package', id: 'mariadb', name: 'MariaDB', task_id: 't1' }] });
  apiMocks.fetchTasks.mockResolvedValue([{ id: 't1', status, error, output: '' }]);
  render(<Setup />);
  await flush();
  fireEvent.click(screen.getByRole('button', { name: 'Next' }));
  await flush();
  fireEvent.click(screen.getByRole('button', { name: /^Install \d+$/ }));
  await flush(); await flush();
  expect(screen.queryByText('MariaDB')).not.toBeNull();
  expect(!!screen.queryByText(/failed/)).toBe(shown);
  expect(!!screen.queryByText(/apt-get not found/)).toBe(shown);
});
